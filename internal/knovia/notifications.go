package knovia

import (
	"context"
	"database/sql"
	"net/http"
)

type notification struct {
	ID, Page, Space, Request, Created int64
	Title, Actor, Kind                string
	Seen                              bool
	From                              int64  `json:",omitempty"`
	To                                int64  `json:",omitempty"`
	Day                               string `json:",omitempty"`
	Draft                             int64  `json:",omitempty"`
	Round                             int64  `json:",omitempty"`
}

func (s *Server) listNotifications(ctx context.Context, user User, unreadOnly bool) ([]notification, error) {
	limit := 100
	if unreadOnly {
		limit = 1
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT admin FROM users WHERE id=?
		AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=users.id)`, user.ID).Scan(&user.Admin); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.id,p.id,p.space_id,0,n.created,p.title,a.name,'mention',n.seen,0,0,'',0,0
		FROM notifications n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
		WHERE n.user_id=? AND p.deleted=0 AND (NOT ? OR n.seen=0)
		UNION ALL
		SELECT d.id,0,d.space_id,d.id,d.requested_at,s.name,a.name,'spaceDeletion',n.seen,0,0,'',0,0
		FROM space_deletion_notifications n JOIN space_deletion_requests d ON d.id=n.request_id
		JOIN spaces s ON s.id=d.space_id JOIN users a ON a.id=d.requested_by
		WHERE n.user_id=? AND ? AND (NOT ? OR n.seen=0)
		UNION ALL
		SELECT n.id,p.id,p.space_id,0,n.available_at,p.title,'','pageWatch',n.seen,n.from_history_id,n.to_history_id,n.day,0,0
		FROM page_watch_digests n JOIN pages p ON p.id=n.page_id
		WHERE n.user_id=? AND p.deleted=0 AND n.available_at<=unixepoch() AND (NOT ? OR n.seen=0)
		UNION ALL
		SELECT n.id,p.id,p.space_id,0,n.created,p.title,a.name,n.kind,n.seen,0,0,'',n.draft_id,coalesce(ar.round_id,0)
		FROM page_review_alerts n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
		LEFT JOIN page_review_alert_rounds ar ON ar.alert_id=n.id
		WHERE n.user_id=? AND p.deleted=0 AND (NOT ? OR n.seen=0)
		UNION ALL
		SELECT n.id,0,0,x.id,n.created,'',u.name,'shareInvite',n.seen,0,0,'',0,0
		FROM share_invite_alerts n JOIN external_shares x ON x.id=n.share_id JOIN users u ON u.id=x.user_id
		WHERE n.user_id=? AND (NOT ? OR n.seen=0)
		ORDER BY 9, 5 DESC, 1 DESC`, user.ID, unreadOnly, user.ID, user.Admin, unreadOnly,
		user.ID, unreadOnly, user.ID, unreadOnly, user.ID, unreadOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alerts := []notification{}
	for rows.Next() {
		var alert notification
		if err = rows.Scan(&alert.ID, &alert.Page, &alert.Space, &alert.Request, &alert.Created, &alert.Title,
			&alert.Actor, &alert.Kind, &alert.Seen, &alert.From, &alert.To, &alert.Day, &alert.Draft, &alert.Round); err != nil {
			return nil, err
		}
		if alert.Kind == "shareInvite" {
			item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", alert.Request))
			if err != nil {
				return nil, err
			}
			invitation, err := readShareInvitation(tx, item, user, true)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return nil, err
			}
			alert.Title = invitation.Title
		} else if !notificationVisible(tx, user, alert) {
			continue
		}
		alerts = append(alerts, alert)
		if len(alerts) == limit {
			break
		}
	}
	return alerts, rows.Err()
}

func notificationVisible(q reader, user User, alert notification) bool {
	switch alert.Kind {
	case "mention", "pageWatch":
		allowed, _ := pageRights(q, user, alert.Page, alert.Space)
		return allowed
	case "reviewInvite", "reviewRequest", "reviewResult":
		return canReadPageReviewAlert(q, user, alert.Page, alert.Draft, alert.Kind)
	case "spaceDeletion":
		return user.Admin
	default:
		return false
	}
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request, user User) error {
	if r.Method == http.MethodPost {
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
			return err
		}
		for _, query := range []string{
			"UPDATE notifications SET seen=1 WHERE user_id=? AND seen=0",
			"UPDATE space_deletion_notifications SET seen=1 WHERE user_id=? AND seen=0",
			"UPDATE page_watch_digests SET seen=1 WHERE user_id=? AND seen=0 AND available_at<=unixepoch()",
			"UPDATE page_review_alerts SET seen=1 WHERE user_id=? AND seen=0",
			"UPDATE share_invite_alerts SET seen=1 WHERE user_id=? AND seen=0",
		} {
			if _, err = tx.Exec(query, user.ID); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	alerts, err := s.listNotifications(r.Context(), user, false)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, alerts)
	return nil
}

func (s *Server) unreadNotifications(w http.ResponseWriter, r *http.Request, user User) error {
	alerts, err := s.listNotifications(r.Context(), user, true)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]bool{"unread": len(alerts) > 0})
	return nil
}

func (s *Server) readNotification(w http.ResponseWriter, r *http.Request, user User) error {
	id := pageID(r)
	kind := r.PathValue("kind")
	args := []any{id, user.ID}
	var query string
	switch kind {
	case "mention":
		query = "UPDATE notifications SET seen=1 WHERE id=? AND user_id=?"
	case "spaceDeletion":
		if !user.Admin {
			return sql.ErrNoRows
		}
		query = "UPDATE space_deletion_notifications SET seen=1 WHERE request_id=? AND user_id=?"
	case "pageWatch":
		query = "UPDATE page_watch_digests SET seen=1 WHERE id=? AND user_id=? AND available_at<=unixepoch()"
	case "reviewInvite", "reviewRequest", "reviewResult":
		query = "UPDATE page_review_alerts SET seen=1 WHERE id=? AND user_id=? AND kind=?"
		args = append(args, kind)
	case "shareInvite":
		query = "UPDATE share_invite_alerts SET seen=1 WHERE id=? AND user_id=?"
	default:
		return sql.ErrNoRows
	}
	if id <= 0 {
		return sql.ErrNoRows
	}
	if _, err := s.db.ExecContext(r.Context(), query, args...); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

type notificationPreferences struct {
	EmailMentions      bool `json:"emailMentions"`
	EmailSpaceDeletion bool `json:"emailSpaceDeletion"`
}

func (s *Server) notificationPreferences(w http.ResponseWriter, r *http.Request, user User) error {
	var preferences notificationPreferences
	if r.Method == http.MethodGet {
		err := s.db.QueryRowContext(r.Context(), "SELECT mentions,space_deletions FROM notification_email_preferences WHERE user_id=?", user.ID).
			Scan(&preferences.EmailMentions, &preferences.EmailSpaceDeletion)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		preferences.EmailSpaceDeletion = user.Admin && preferences.EmailSpaceDeletion
	} else {
		if err := read(w, r, &preferences); err != nil {
			return err
		}
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
			return err
		}
		preferences.EmailSpaceDeletion = user.Admin && preferences.EmailSpaceDeletion
		if _, err = tx.Exec(`INSERT INTO notification_email_preferences(user_id,mentions,space_deletions) VALUES(?,?,?)
			ON CONFLICT(user_id) DO UPDATE SET mentions=excluded.mentions,space_deletions=excluded.space_deletions`,
			user.ID, preferences.EmailMentions, preferences.EmailSpaceDeletion); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	write(w, http.StatusOK, preferences)
	return nil
}
