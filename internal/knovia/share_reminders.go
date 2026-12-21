package knovia

import (
	"context"
	"database/sql"
	"time"
)

const shareReminderSchema = `
CREATE TABLE IF NOT EXISTS share_reminders(
 share_id INTEGER PRIMARY KEY REFERENCES external_shares ON DELETE CASCADE,
 due INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS share_reminders_due ON share_reminders(due);
CREATE TRIGGER IF NOT EXISTS cancel_expiry_reminder AFTER DELETE ON external_shares BEGIN
 DELETE FROM activity_alerts WHERE kind='shareExpiry' AND request_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS cancel_expiry_reminder_mail AFTER DELETE ON activity_alerts
 WHEN OLD.kind='shareExpiry' BEGIN
 DELETE FROM notification_outbox WHERE user_id=OLD.user_id AND kind=OLD.kind AND alert_id=OLD.id;
END;`

// Reset reminders only on an actual deadline change. Links issued for at
// most one day would otherwise notify their creator as soon as they saved.
func planShareReminder(tx *sql.Tx, id, deadline int64) error {
	if _, err := tx.Exec("DELETE FROM activity_alerts WHERE kind='shareExpiry' AND request_id=?", id); err != nil {
		return err
	}
	if deadline <= time.Now().Unix()+86400 {
		_, err := tx.Exec("DELETE FROM share_reminders WHERE share_id=?", id)
		return err
	}
	_, err := tx.Exec("INSERT INTO share_reminders VALUES(?,?) ON CONFLICT(share_id) DO UPDATE SET due=excluded.due", id, deadline-86400)
	return err
}

// One indexed lookup per tick while idle. Claim and notify in one write
// transaction, so a restart cannot leave a second reminder for this link.
func (s *Server) processShareReminders(ctx context.Context, now int64) (bool, error) {
	const due = `SELECT share_id FROM share_reminders WHERE due<=? ORDER BY due,share_id LIMIT 1`
	var id int64
	err := s.readers.QueryRowContext(ctx, due, now).Scan(&id)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var a activityAlert
	err = tx.QueryRow(`DELETE FROM share_reminders WHERE share_id=(`+due+`) RETURNING share_id`, now).Scan(&a.Request)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var expires int64
	err = tx.QueryRow("SELECT user_id,page_id,space_id,expires_at FROM external_shares WHERE id=?", a.Request).Scan(&a.User, &a.Page, &a.Space, &expires)
	if err != nil {
		return false, err
	}
	if expires > now {
		a.Kind = "shareExpiry"
		if err = addActivity(tx, a); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// Inbox, direct links and email use this same live creator and access check.
func visibleShareReminder(q reader, user User, a *notification) (bool, error) {
	item, err := scanShare(q.QueryRow(selectShare+"WHERE x.id=? AND x.user_id=?", a.Request, user.ID))
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if item.PageID != a.Page || item.space != a.Space || !item.eligible || item.ExpiresAt == 0 || shareDeadlinePassed(item.ExpiresAt) {
		return false, nil
	}
	ops, _, err := memberAbilities(q, user, item.PageID, item.space)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	a.To = item.ExpiresAt
	return ops.Has("read") && ops.Has("share"), nil
}
