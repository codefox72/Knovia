package knovia

import (
	"crypto/rand"
	"database/sql"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const spaceDeletionDetails = `SELECT d.id,d.space_id,d.requested_by,d.requested_at,u.name AS requester,u.id IN (SELECT user_id FROM suspended_users) AS suspended
	FROM space_deletion_requests d JOIN users u ON u.id=d.requested_by`

type spaceDeletionRequest struct {
	ID          int64  `json:"id"`
	Space       int64  `json:"space_id"`
	RequestedBy int64  `json:"requested_by"`
	RequestedAt int64  `json:"requested_at"`
	Requester   string `json:"requester"`
	Suspended   bool   `json:"suspended,omitempty"`
}

// Applicants can see the current deletion policy without gaining access
// to administrator settings or to another member's pending application.
func (s *Server) spaceDeletionPolicy(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if !u.Admin {
		if _, _, err = spaceAccess(tx, u, space); err != nil {
			return err
		}
	}
	var immediate bool
	if err = tx.QueryRow("SELECT immediate FROM space_retention WHERE EXISTS(SELECT 1 FROM active_spaces WHERE id=?)", space).Scan(&immediate); err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]bool{"immediate": immediate})
	return nil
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
		Scan(&pending.ID, &pending.Space, &pending.RequestedBy, &pending.RequestedAt, &pending.Requester, &pending.Suspended); err != nil {
		return err
	}
	if inserted == 1 {
		if err = recordSpaceAdministration(tx, u.ID, space, "space.deletion.request", "deletionRequest"); err != nil {
			return err
		}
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
	if err = recordSpaceAdministration(tx, u.ID, space, "space.deletion.cancel", "deletionRequest"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

func (s *Server) deleteSpace(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	space := pageID(r)
	if space <= 0 {
		return sql.ErrNoRows
	}
	var immediate bool
	if err := s.db.QueryRow("SELECT immediate FROM space_retention").Scan(&immediate); err != nil {
		return err
	}
	// The client describes the confirmation it showed. Only the workspace
	// policy determines the action, and it is checked again in the transaction.
	query := r.URL.Query()
	if query.Has("expectedImmediate") && query.Get("expectedImmediate") != strconv.FormatBool(immediate) {
		return problem{http.StatusPreconditionFailed, "空间删除方式已更改，请刷新后重新确认。"}
	}
	var confirm string
	if immediate {
		var err error
		confirm, err = s.confirmDestruction(w, r, u)
		if err != nil {
			return err
		}
	}
	var approval int64
	if query.Has("deletionRequest") {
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
	var current bool
	var name string
	var pendingID int64
	if err = tx.QueryRow(`SELECT name,(SELECT immediate FROM space_retention),coalesce((SELECT id FROM space_deletion_requests WHERE space_id=spaces.id),0)
		FROM active_spaces spaces WHERE id=?`, space).Scan(&name, &current, &pendingID); err != nil {
		return err
	}
	auditAction := "space.trash"
	if immediate {
		auditAction = "space.purge"
	}
	defer s.auditRejectedChange(r, tx, &failure, u.ID, 0, space, "space", auditAction, "deleted")
	// Check the exact request in the same transaction as moving the space into trash.
	if immediate != current || immediate && confirm != name {
		return problem{409, "请核对空间名和删除方式"}
	}
	if approval != 0 && approval != pendingID {
		return problem{409, "删除申请已变更，请刷新后再操作"}
	}

	action := "trashSpace"
	if immediate {
		action = "purgeSpace"
	}
	if err = logSpaceAction(tx, space, u.ID, 0, action, name); err != nil {
		return err
	}
	if err = recordSpaceAdministration(tx, u.ID, space, auditAction, "deleted"); err != nil {
		return err
	}
	approval = pendingID
	if _, err = tx.Exec(`INSERT INTO activity_alerts(user_id,actor_id,kind,title,detail)
 SELECT user_id,?,'spaceUpdate',?,CASE WHEN ? THEN '空间已永久删除' ELSE '空间已移入回收站' END FROM space_memberships
 WHERE space_id=? AND user_id<>? AND user_id NOT IN (SELECT requested_by FROM space_deletion_requests WHERE id=?)`, u.ID, name, immediate, space, u.ID, approval); err != nil {
		return err
	}

	if approval != 0 {
		outcome := "spaceTrashed"
		if immediate {
			outcome = "spacePurged"
		}
		if err = spaceDeletionOutcome(tx, approval, space, u.ID, outcome); err != nil {
			return err
		}
	}
	// As with page trash, a restore must never silently reactivate public links.
	for _, statement := range []string{
		"INSERT INTO space_trash(space_id) VALUES(?)",
		"DELETE FROM external_shares WHERE space_id=?",
		"DELETE FROM space_deletion_requests WHERE space_id=?",
		"DELETE FROM space_requests WHERE space_id=?",
	} {
		if _, err = tx.Exec(statement, space); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO space_trash_info(space_id,actor) VALUES(?,?)", space, u.ID); err != nil {
		return err
	}
	if immediate {
		if err = deleteSpaceData(tx, space); err != nil {
			return err
		}
		if err = s.enqueueUnusedFiles(tx); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if immediate {
		s.cleanupDeletedSpaceFiles()
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) restoreSpace(w http.ResponseWriter, r *http.Request, u User) error {
	return s.manageTrashedSpace(w, r, u, false)
}

func (s *Server) purgeSpace(w http.ResponseWriter, r *http.Request, u User) error {
	return s.manageTrashedSpace(w, r, u, true)
}

func (s *Server) manageTrashedSpace(w http.ResponseWriter, r *http.Request, u User, purge bool) (failure error) {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var confirm string
	if purge {
		var e error
		confirm, e = s.confirmDestruction(w, r, u)
		if e != nil {
			return e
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
	space := pageID(r)
	var expired bool
	if err = tx.QueryRow("SELECT expires_at<=unixepoch() FROM space_trash WHERE space_id=?", space).Scan(&expired); err != nil {
		return err
	}
	auditAction := "space.restore"
	if purge {
		auditAction = "space.purge"
	}
	defer s.auditRejectedChange(r, tx, &failure, u.ID, 0, space, "space", auditAction, "deleted")
	action := "restoreSpace"
	if purge {
		action = "purgeSpace"
	}
	if _, err = tx.Exec("INSERT INTO space_events(space_id,actor,subject,action,detail) SELECT id,?,0,?,name FROM spaces WHERE id=?", u.ID, action, space); err != nil {
		return err
	}
	if purge {
		var name string
		if err = tx.QueryRow("SELECT name FROM spaces WHERE id=?", space).Scan(&name); err != nil {
			return err
		}
		if name != confirm {
			return problem{409, "空间名称不匹配"}
		}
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
		if _, err = tx.Exec(`UPDATE page_trash SET expires_at=expires_at+max(0,unixepoch()-coalesce((SELECT created FROM space_trash_info WHERE space_id=?),unixepoch()))
 WHERE page_id IN (SELECT id FROM pages WHERE space_id=?)`, space, space); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM space_trash WHERE space_id=?", space); err != nil {
			return err
		}
		if err = refreshAccessDependents(tx, space); err != nil {
			return err
		}
	}
	if err = recordSpaceAdministration(tx, u.ID, space, auditAction, "deleted"); err != nil {
		return err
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
	// Detached files carry no independent download rights.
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
	if !s.reclamation.begin() {
		return
	}
	defer s.reclamation.end()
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

// Verify outside the write transaction, then recheck the session and the
// selected objects while holding the transaction.
func (s *Server) confirmDestruction(w http.ResponseWriter, r *http.Request, u User) (string, error) {
	if r.Body == nil {
		return "", problem{400, "请确认操作"}
	}
	if err := s.guardAuth(w, r, "POST /api/account/password"); err != nil {
		return "", err
	}
	var in struct{ Name, Password string }
	if err := read(w, r, &in); err != nil {
		return "", err
	}
	var hash []byte
	if err := s.db.QueryRow("SELECT password FROM users WHERE id=?", u.ID).Scan(&hash); err != nil {
		return "", err
	}
	ok, err := s.auth.matches(hash, in.Password)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", problem{403, "密码不正确"}
	}
	return in.Name, nil
}

func (s *Server) emptySpaceTrash(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	confirm, err := s.confirmDestruction(w, r, u)
	if err != nil {
		return err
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
	rows, err := tx.Query("SELECT space_id,expires_at FROM space_trash ORDER BY space_id")
	if err != nil {
		return err
	}
	var ids []int64
	var expected string
	for rows.Next() {
		var id, deadline int64
		if err = rows.Scan(&id, &deadline); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
		expected += strconv.FormatInt(id, 10) + "@" + strconv.FormatInt(deadline, 10) + ","
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	defer s.auditRejectedChange(r, tx, &failure, u.ID, 0, 1, "workspace", "space.empty", "deleted")
	if expected != confirm {
		return problem{409, "空间回收站已变化，请重新确认"}
	}
	request := rand.Text()
	for _, id := range ids {
		if _, err = tx.Exec("INSERT INTO space_events(space_id,actor,subject,action,detail) SELECT id,?,0,'purgeSpace',name FROM spaces WHERE id=?", u.ID, id); err != nil {
			return err
		}
		if err = recordSpaceChange(tx, u.ID, id, "space.purge", "deleted", request); err != nil {
			return err
		}
		if err = deleteSpaceData(tx, id); err != nil {
			return err
		}
	}
	if err = s.enqueueUnusedFiles(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.cleanupDeletedSpaceFiles()
	write(w, 200, ids)
	return nil
}
