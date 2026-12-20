package knovia

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

// Reserve the cumulative byte count, not a client-supplied Content-Length.
// A reservation and a committed object never count at the same time.
func (s *Server) reserveBytes(r *http.Request, id string, space, user, total, fileSize, extra int64) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkFileSize(tx, fileSize); err != nil {
		return err
	}
	if err = putObject(tx, "reserved", id, 0, space, user, total); err != nil {
		return err
	}
	var pending int64
	if err = tx.QueryRow("SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE kind='reserved'").Scan(&pending); err != nil {
		return err
	}
	if pending > maxStaging {
		return problem{507, "临时存储空间不足，请稍后重试"}
	}
	if err = s.checkStorage(tx, space, user, 0, false); err != nil {
		return err
	}
	if err = s.diskRoom(extra); err != nil {
		return err
	}
	return tx.Commit()
}

func checkFileSize(q reader, n int64) error {
	var limit int64
	if err := q.QueryRow("SELECT file_bytes FROM storage_settings").Scan(&limit); err != nil {
		return err
	}
	if n > limit {
		return problem{413, "附件超过管理员设置的大小上限"}
	}
	return nil
}

func (s *Server) releaseReservation(id string) {
	if id == "" {
		return
	}
	if _, err := s.db.Exec("DELETE FROM storage_objects WHERE kind='reserved' AND oid=?", id); err != nil {
		log.Printf("release storage reservation: %v", err)
	}
}

func (s *Server) receiveAttachment(w http.ResponseWriter, r *http.Request, u User, page, draft int64, api *apiRequest) error {
	space, err := s.uploadTarget(s.readers, u, page, draft, api)
	if err != nil {
		return err
	}
	select {
	case s.transfers <- struct{}{}:
		defer func() { <-s.transfers }()
	default:
		return problem{503, "上传服务繁忙，请稍后重试"}
	}
	r.Body = maxRequestBody(w, r.Body, maxFile+65536)
	reader, err := r.MultipartReader()
	if err != nil {
		return problem{400, "请选择一个文件"}
	}
	part, err := reader.NextPart()
	if err != nil || part.FileName() == "" || len(part.FileName()) > 1024 || api != nil && part.FormName() != "file" {
		return problem{400, "请选择一个文件"}
	}
	id, err := token()
	if err != nil {
		return err
	}
	s.storageWork.RLock()
	defer s.storageWork.RUnlock()
	stage, final := filepath.Join(s.uploads, ".upload-"+id), filepath.Join(s.uploads, id)
	out, err := os.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	committed, attempted, linked := false, false, false
	defer func() {
		_ = out.Close()
		if !committed {
			s.releaseReservation(id)
		}
		// On ambiguous COMMIT leave the marker for reference-aware recovery.
		if attempted && !committed {
			return
		}
		if linked && !committed {
			if !s.reclamation.begin() {
				// Preserve both names for cleanUploadStages.
				return
			}
			defer s.reclamation.end()
			_ = os.Remove(final)
		}
		_ = os.Remove(stage)
	}()
	buf := make([]byte, 1<<20)
	var size int64
	kind := ""
	for {
		// Preserve multipart's unexpected EOF on interrupted transfers.
		n := 0
		var readErr error
		for n < len(buf) && readErr == nil {
			var count int
			count, readErr = part.Read(buf[n:])
			n += count
		}
		eof := readErr == io.EOF
		if api != nil && (size+int64(n) > maxFile || errors.As(readErr, new(*http.MaxBytesError))) {
			return problem{413, ""}
		}
		if readErr != nil && !eof || size+int64(n) > maxFile {
			return problem{400, "附件最大 20 MiB"}
		}
		if size == 0 {
			kind = attachmentMIME(buf[:n], part.FileName())
		}
		if n > 0 {
			size += int64(n)
			if err = s.reserveBytes(r, id, space, u.ID, size, size, int64(n)); err != nil {
				return err
			}
			if _, err = out.Write(buf[:n]); err != nil {
				return err
			}
		}
		if eof {
			break
		}
	}
	if api != nil {
		if _, err = reader.NextPart(); err != io.EOF {
			return apiInvalid
		}
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = syncDirectory(s.uploads); err != nil {
		return err
	}
	if err = os.Link(stage, final); err != nil {
		return err
	}
	linked = true
	if err = syncDirectory(s.uploads); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if api != nil {
		if err = api.active(tx); err != nil {
			return err
		}
	} else if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if space, err = s.uploadTarget(tx, u, page, draft, api); err != nil {
		return err
	}
	if err = checkFileSize(tx, size); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM storage_objects WHERE kind='reserved' AND oid=?", id); err != nil {
		return err
	}
	if draft != 0 {
		_, err = tx.Exec("INSERT INTO review_draft_files(id,draft_id,name,mime) VALUES(?,?,?,?)", id, draft, part.FileName(), kind)
	} else {
		_, err = tx.Exec("INSERT INTO files VALUES(?,?,?,?)", id, page, part.FileName(), kind)
	}
	if err != nil {
		return err
	}
	if err = putObject(tx, "upload", id, page, space, u.ID, size); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO file_uploads(file_id,uploader_id) VALUES(?,?)", id, u.ID); err != nil {
		return err
	}
	if size > 0 {
		if err = s.checkStorage(tx, space, u.ID, 0, true); err != nil {
			return err
		}
	}
	if api != nil {
		if err = api.auditWrite(tx, http.StatusCreated); err != nil {
			return err
		}
	}
	attempted = true
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	if api != nil {
		api.committed = http.StatusCreated
		api.data = map[string]string{"id": id, "name": part.FileName(), "mime": kind}
		return nil
	}
	write(w, 201, map[string]string{"id": id, "url": "/files/" + id, "name": part.FileName(), "mime": kind})
	return nil
}
