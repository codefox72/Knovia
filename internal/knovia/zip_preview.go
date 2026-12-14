package knovia

import (
	"archive/zip"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"unicode/utf8"
)

const maxZipPreviewEntries = 5000

var errZipDirectoryLimit = problem{422, "ZIP 目录过大，无法在线预览。可下载原文件查看。"}

type zipEntry struct {
	Name      string `json:"name,omitempty"`
	RawName   []byte `json:"rawName,omitempty"`
	Directory bool   `json:"directory,omitempty"`
	Size      uint64 `json:"size"`
}

// zip.NewReader builds its index before returning. Bound the metadata it can
// read, including archives with an incorrect entry count in the footer.
type zipDirectoryReader struct {
	io.ReaderAt
	remaining int
}

func (r *zipDirectoryReader) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) > r.remaining {
		return 0, errZipDirectoryLimit
	}
	n, err := r.ReaderAt.ReadAt(p, offset)
	r.remaining -= n
	return n, err
}

func zipEntryName(f *zip.File) string {
	// Info-ZIP's Unicode Path field records the UTF-8 name alongside a legacy name.
	for extra := f.Extra; len(extra) >= 4; {
		tag, size := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if size > len(extra)-4 {
			break
		}
		data := extra[4 : 4+size]
		if tag == 0x7075 && len(data) > 5 && data[0] == 1 && binary.LittleEndian.Uint32(data[1:]) == crc32.ChecksumIEEE([]byte(f.Name)) && utf8.Valid(data[5:]) {
			return string(data[5:])
		}
		extra = extra[4+size:]
	}
	return f.Name
}

func (s *Server) zipDirectory(w http.ResponseWriter, r *http.Request, u User) error {
	id := r.PathValue("id")
	if !documentVersion.MatchString(id) {
		return sql.ErrNoRows
	}
	attachment, err := s.attachmentAccess(s.readers, id, u)
	if err != nil {
		return err
	}
	file, info, meta, err := s.openAttachment(attachment)
	if err != nil {
		return err
	}
	defer file.Close()
	if meta.Preview != "zip" {
		return problem{422, "此附件不是可预览的 ZIP 文件。"}
	}
	if info.Size() > maxFile {
		return errZipDirectoryLimit
	}
	z, err := zip.NewReader(&zipDirectoryReader{file, 2 << 20}, info.Size())
	if errors.Is(err, errZipDirectoryLimit) {
		return err
	}
	// Names are display text. No entry is opened and no path is used on disk.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return problem{422, "无法读取 ZIP 目录，文件可能不完整或格式不受支持。"}
	}
	if len(z.File) > maxZipPreviewEntries {
		return errZipDirectoryLimit
	}
	entries := make([]zipEntry, 0, len(z.File))
	for _, f := range z.File {
		name := zipEntryName(f)
		entry := zipEntry{Directory: f.FileInfo().IsDir(), Size: f.UncompressedSize64}
		if utf8.ValidString(name) {
			entry.Name = name
		} else {
			entry.RawName = []byte(name)
		}
		entries = append(entries, entry)
	}
	write(w, http.StatusOK, entries)
	return nil
}
