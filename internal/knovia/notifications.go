package knovia

import (
	"database/sql"
	"net/http"
)

type notification struct {
	ID, Page, Space, Request, Created int64
	Title, Actor, Kind                string
	Seen                              bool
}

func (s *Server) listNotifications(user User, unreadOnly bool) ([]notification, error) {
	limit := 100
	if unreadOnly {
		// Older unread entries still need to light up the badge.
		limit = -1
	}
	rows, err := s.db.Query(`SELECT n.id,p.id,p.space_id,0,n.created,p.title,a.name,'mention',n.seen
		FROM notifications n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
		WHERE n.user_id=? AND p.deleted=0 AND (NOT ? OR n.seen=0)
		UNION ALL
		SELECT d.id,0,d.space_id,d.id,d.requested_at,s.name,a.name,'spaceDeletion',n.seen
		FROM space_deletion_notifications n JOIN space_deletion_requests d ON d.id=n.request_id
		JOIN spaces s ON s.id=d.space_id JOIN users a ON a.id=d.requested_by
		WHERE n.user_id=? AND ? AND (NOT ? OR n.seen=0)
		ORDER BY 9, 5 DESC, 1 DESC LIMIT ?`, user.ID, unreadOnly, user.ID, user.Admin, unreadOnly, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alerts := []notification{}
	for rows.Next() {
		var alert notification
		if err = rows.Scan(&alert.ID, &alert.Page, &alert.Space, &alert.Request, &alert.Created, &alert.Title,
			&alert.Actor, &alert.Kind, &alert.Seen); err != nil {
			return nil, err
		}
		alerts = append(alerts, alert)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	visible := alerts[:0]
	for _, alert := range alerts {
		if alert.Kind == "mention" {
			if allowed, _ := pageRights(s.db, user, alert.Page, alert.Space); !allowed {
				continue
			}
		}
		visible = append(visible, alert)
		if unreadOnly {
			break
		}
	}
	return visible, nil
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
		} {
			if _, err = tx.Exec(query, user.ID); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	alerts, err := s.listNotifications(user, false)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, alerts)
	return nil
}

func (s *Server) unreadNotifications(w http.ResponseWriter, _ *http.Request, user User) error {
	alerts, err := s.listNotifications(user, true)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]bool{"unread": len(alerts) > 0})
	return nil
}

func (s *Server) readNotification(w http.ResponseWriter, r *http.Request, user User) error {
	id := pageID(r)
	var query string
	switch r.PathValue("kind") {
	case "mention":
		query = "UPDATE notifications SET seen=1 WHERE id=? AND user_id=?"
	case "spaceDeletion":
		if !user.Admin {
			return sql.ErrNoRows
		}
		query = "UPDATE space_deletion_notifications SET seen=1 WHERE request_id=? AND user_id=?"
	default:
		return sql.ErrNoRows
	}
	if id <= 0 {
		return sql.ErrNoRows
	}
	if _, err := s.db.ExecContext(r.Context(), query, id, user.ID); err != nil {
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
