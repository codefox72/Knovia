package knovia

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

func taskNoticeVisible(q reader, user User, a *notification) (bool, error) {
	var assignee int64
	var feedback bool
	err := q.QueryRow(`SELECT t.block,t.assignee,EXISTS(SELECT 1 FROM task_feedback WHERE cycle=c.id)
 FROM task_cycles c JOIN published_tasks t ON t.page_id=c.page_id AND t.block=c.block
 JOIN pages p ON p.id=t.page_id WHERE c.active=1 AND c.id=? AND p.id=? AND t.done=0 AND `+taskActive, a.Request, a.Page).Scan(&a.Block, &assignee, &feedback)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !allowed(q, User{ID: assignee}, a.Page, a.Space, "read") {
		return false, nil
	}
	if a.Detail == "feedback" {
		return feedback && allowed(q, user, a.Page, a.Space, "edit"), nil
	}
	return user.ID == assignee, nil
}

// Remove pending mail on access changes even if rights return before the
// worker wakes. The inbox and worker independently authorize against live ACL.
func pruneTaskMail(tx *sql.Tx, space int64) error {
	rows, err := tx.Query(`SELECT n.id,a.user_id,a.request_id,p.id,p.space_id,a.detail
 FROM notification_outbox n JOIN activity_alerts a ON a.id=n.alert_id
 JOIN pages p ON p.id=a.page_id WHERE n.kind='pageTask' AND a.kind=n.kind AND (?1=0 OR p.space_id=?1)`, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	var remove []int64
	for rows.Next() {
		var id int64
		var user User
		var a notification
		if err = rows.Scan(&id, &user.ID, &a.Request, &a.Page, &a.Space, &a.Detail); err != nil {
			return err
		}
		ok, err := taskNoticeVisible(tx, user, &a)
		if err != nil {
			return err
		}
		if !ok {
			remove = append(remove, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range remove {
		if _, err = tx.Exec("DELETE FROM notification_outbox WHERE id=?", id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) taskFeedback(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Block           string
		Revision, Epoch *int64
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if p.Writable || p.ArchivedAt != 0 || !spaceHasManager(tx, p.Space) {
		return sql.ErrNoRows
	}
	if in.Revision == nil || *in.Revision != p.Revision || in.Epoch == nil || *in.Epoch != p.Epoch {
		return staleTask
	}
	var cycle, actor int64
	err = tx.QueryRow(`SELECT c.id,c.actor FROM task_cycles c JOIN published_tasks t ON c.page_id=t.page_id AND c.block=t.block
 WHERE c.active=1 AND t.page_id=? AND t.block=? AND t.assignee=? AND t.done=0`, p.ID, in.Block, u.ID).Scan(&cycle, &actor)
	if err != nil {
		return err
	}
	res, err := tx.Exec("INSERT OR IGNORE INTO task_feedback(cycle,user_id) VALUES(?,?)", cycle, u.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 0 {
		if !allowed(tx, User{ID: actor}, p.ID, p.Space, "edit") {
			if err = tx.QueryRow("SELECT user_id FROM active_managers WHERE space_id=? ORDER BY user_id LIMIT 1", p.Space).Scan(&actor); err != nil {
				return err
			}
		}
		if err = addActivity(tx, activityAlert{User: actor, Page: p.ID, Request: cycle, Kind: "pageTask", Detail: "feedback"}); err != nil {
			return err
		}
		if err = taskAudit(tx, p, u.ID, "feedback"); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"feedback": true})
	return nil
}

// Workspace-local calendar days, including daylight-saving changes. No
// reminders for missed days. Record a skipped day on lost access so it
// cannot replay if permissions are restored later that day.
func (s *Server) processTaskReminders(ctx context.Context, now time.Time) (bool, error) {
	soon := now.AddDate(0, 0, 1).Format(time.DateOnly)
	overdue := now.AddDate(0, 0, -1).Format(time.DateOnly)
	const query = `SELECT t.page_id,p.space_id,t.assignee,t.due,c.id,iif(t.due=?1,'soon','overdue') FROM published_tasks t
 JOIN pages p ON p.id=t.page_id JOIN task_cycles c ON c.page_id=t.page_id AND c.block=t.block AND c.active=1
 WHERE t.remind=1 AND t.done=0 AND t.due IN (?1,?2) AND ` + taskActive + `
 AND NOT EXISTS(SELECT 1 FROM task_reminders r WHERE r.cycle=c.id AND r.due=t.due AND r.detail=iif(t.due=?1,'soon','overdue')) LIMIT 1`
	var a activityAlert
	var due string
	scan := func(q reader) error {
		return q.QueryRow(query, soon, overdue).Scan(&a.Page, &a.Space, &a.User, &due, &a.Request, &a.Detail)
	}
	if err := scan(s.readers); err != nil {
		return false, ignoreMissingTask(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err = scan(tx); err != nil {
		return false, ignoreMissingTask(err)
	}
	if _, err = tx.Exec("INSERT INTO task_reminders(cycle,due,detail) VALUES(?,?,?)", a.Request, due, a.Detail); err != nil {
		return false, err
	}
	if allowed(tx, User{ID: a.User}, a.Page, a.Space, "read") {
		a.Kind = "pageTask"
		if err = addActivity(tx, a); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func ignoreMissingTask(err error) error {
	if err == sql.ErrNoRows {
		return nil
	}
	return err
}
