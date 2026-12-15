package knovia

import (
	"database/sql"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const spaceDeletionDetails = `SELECT d.id,d.space_id,d.requested_by,d.requested_at,u.name AS requester
	FROM space_deletion_requests d JOIN users u ON u.id=d.requested_by`

type spaceDeletionRequest struct {
	ID          int64  `json:"id"`
	Space       int64  `json:"space_id"`
	RequestedBy int64  `json:"requested_by"`
	RequestedAt int64  `json:"requested_at"`
	Requester   string `json:"requester"`
}

func (s *Server) requestSpaceDeletion(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	_, manages, err := spaceAccess(tx, u, space)
	if err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO space_deletion_requests(space_id,requested_by) VALUES(?,?)
		ON CONFLICT(space_id) DO NOTHING`, space, u.ID)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	var pending spaceDeletionRequest
	if err = tx.QueryRow(spaceDeletionDetails+" WHERE d.space_id=?", space).
		Scan(&pending.ID, &pending.Space, &pending.RequestedBy, &pending.RequestedAt, &pending.Requester); err != nil {
		return err
	}
	if inserted == 1 {
		if _, err = tx.Exec(`INSERT INTO space_deletion_notifications(request_id,user_id)
			SELECT ?,u.id FROM users u WHERE u.admin=1 AND u.id<>?
			AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)`, pending.ID, u.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if inserted == 1 {
		go s.mailSpaceDeletion(pending)
	}
	if !manages && pending.RequestedBy != u.ID {
		// Ordinary members can see the pending status, not another applicant's details.
		write(w, http.StatusAccepted, map[string]bool{"pending": true})
		return nil
	}
	write(w, http.StatusAccepted, pending)
	return nil
}

func (s *Server) cancelSpaceDeletion(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	space, request := pageID(r), parseID(r.PathValue("request"))
	if space <= 0 || request <= 0 {
		return sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	if err = spaceDeletionOutcome(tx, request, space, u.ID, "spaceDeletionCancelled"); err != nil {
		return err
	}
	result, err := tx.Exec("DELETE FROM space_deletion_requests WHERE id=? AND space_id=?", request, space)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return problem{409, "删除申请已变更，请刷新后再操作"}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

func (s *Server) deleteSpace(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	space := pageID(r)
	if space <= 0 {
		return sql.ErrNoRows
	}
	var approval int64
	if query := r.URL.Query(); query.Has("deletionRequest") {
		var err error
		approval, err = strconv.ParseInt(query.Get("deletionRequest"), 10, 64)
		if err != nil || approval <= 0 {
			return problem{400, "删除申请编号无效"}
		}
	}
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	var pendingID int64
	if err = tx.QueryRow(`SELECT coalesce((SELECT id FROM space_deletion_requests WHERE space_id=spaces.id),0)
		FROM active_spaces spaces WHERE id=?`, space).Scan(&pendingID); err != nil {
		return err
	}
	// Check the exact request in the same transaction as moving the space into trash.
	if approval != pendingID {
		return problem{409, "删除申请已变更，请刷新后再操作"}
	}

	if approval != 0 {
		if err = spaceDeletionOutcome(tx, approval, space, u.ID, "spaceTrashed"); err != nil {
			return err
		}
	}
	// As with page trash, a restore must never silently reactivate public links.
	for _, statement := range []string{
		"INSERT INTO space_trash(space_id) VALUES(?)",
		"DELETE FROM external_shares WHERE space_id=?",
		"DELETE FROM space_deletion_requests WHERE space_id=?",
	} {
		if _, err = tx.Exec(statement, space); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

func (s *Server) restoreSpace(w http.ResponseWriter, r *http.Request, u User) error {
	return s.manageTrashedSpace(w, r, u, false)
}

func (s *Server) purgeSpace(w http.ResponseWriter, r *http.Request, u User) error {
	return s.manageTrashedSpace(w, r, u, true)
}

func (s *Server) manageTrashedSpace(w http.ResponseWriter, r *http.Request, u User, purge bool) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	space := pageID(r)
	var expired bool
	if err = tx.QueryRow("SELECT expires_at<=unixepoch() FROM space_trash WHERE space_id=?", space).Scan(&expired); err != nil {
		return err
	}
	if purge {
		if err = deleteSpaceData(tx, space); err != nil {
			return err
		}
		if err = s.enqueueUnusedFiles(tx); err != nil {
			return err
		}
	} else {
		if expired {
			return problem{409, "空间已过保留期，无法恢复"}
		}
		if _, err = tx.Exec("DELETE FROM space_trash WHERE space_id=?", space); err != nil {
			return err
		}
		if err = refreshBlockedReviews(tx, space); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if purge {
		s.cleanupDeletedSpaceFiles()
	}
	write(w, http.StatusOK, nil)
	return nil
}

func deleteSpaceData(tx *sql.Tx, space int64) error {
	// Keep only attachments referenced by surviving documents or their history.
	// Without the source space's permissions, those attachments are admin-only.
	if _, err := tx.Exec(`INSERT INTO detached_files(id,name,mime)
		SELECT f.id,f.name,f.mime FROM files f JOIN pages p ON p.id=f.page_id WHERE p.space_id=?
		UNION ALL SELECT id,name,mime FROM retained_files WHERE space_id=?`, space, space); err != nil {
		return err
	}
	for _, statement := range []string{
		"INSERT INTO deleted_space_files(kind,id) SELECT 'document',id FROM pages WHERE space_id=?",
		"DELETE FROM pages WHERE space_id=?",
		"DELETE FROM retained_files WHERE space_id=?",
	} {
		if _, err := tx.Exec(statement, space); err != nil {
			return err
		}
	}
	if err := tx.QueryRow("DELETE FROM spaces WHERE id=? RETURNING id", space).Scan(&space); err != nil {
		return err
	}
	return nil
}

// Cleanup is safe to retry after a failed removal or a process restart.
func (s *Server) cleanupDeletedSpaceFiles() {
	rows, err := s.db.Query("SELECT kind,id FROM deleted_space_files")
	if err != nil {
		log.Printf("read pending space file cleanup: %v", err)
		return
	}
	type entry struct{ kind, id string }
	var pending []entry
	for rows.Next() {
		var item entry
		if err = rows.Scan(&item.kind, &item.id); err != nil {
			rows.Close()
			log.Printf("read pending space file cleanup: %v", err)
			return
		}
		pending = append(pending, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		log.Printf("read pending space file cleanup: %v", err)
		return
	}
	for _, item := range pending {
		if item.kind == "document" {
			err = os.RemoveAll(filepath.Join(s.documents, item.id))
		} else {
			err = os.Remove(filepath.Join(s.uploads, item.id))
		}
		if err != nil && !os.IsNotExist(err) {
			log.Printf("remove space %s file %s: %v", item.kind, item.id, err)
			continue
		}
		if _, err = s.db.Exec("DELETE FROM deleted_space_files WHERE kind=? AND id=?", item.kind, item.id); err != nil {
			log.Printf("clear space file cleanup for %s %s: %v", item.kind, item.id, err)
		}
	}
}

// Preserve the application outcome after the request and its admin alerts disappear.
func spaceDeletionOutcome(tx *sql.Tx, request, space, actor int64, kind string) error {
	a := activityAlert{Actor: actor, Request: request, Kind: kind}
	err := tx.QueryRow(`SELECT r.requested_by,s.name FROM space_deletion_requests r JOIN spaces s ON s.id=r.space_id
        WHERE r.id=? AND r.space_id=?`, request, space).Scan(&a.User, &a.Title)
	if err == sql.ErrNoRows {
		return problem{409, "删除申请已变更，请刷新后再操作"}
	}
	if err != nil {
		return err
	}
	return addActivity(tx, a)
}
