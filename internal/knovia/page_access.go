package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Hidden page IDs never appear in a requester's list. Random IDs avoid exposing
// whether an earlier blind submission allocated a request number.
const pageAccessSchema = `
CREATE TABLE IF NOT EXISTS page_access_requests(
 id INTEGER PRIMARY KEY, page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 requester INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 operation TEXT NOT NULL CHECK(operation IN ('read','edit')), purpose TEXT NOT NULL,
 original TEXT NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()),
 expires_at INTEGER NOT NULL DEFAULT (unixepoch()+604800),
 status TEXT NOT NULL DEFAULT 'pending', reason TEXT NOT NULL DEFAULT '',
 decided_by INTEGER, decided_at INTEGER, changes TEXT NOT NULL DEFAULT '[]',
 retired INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS page_access_open ON page_access_requests(requester,page_id,operation)
 WHERE status='pending' AND retired=0;
CREATE INDEX IF NOT EXISTS page_access_due ON page_access_requests(expires_at)
 WHERE status='pending' AND retired=0;
CREATE INDEX IF NOT EXISTS page_access_space ON page_access_requests(space_id,page_id);
CREATE INDEX IF NOT EXISTS page_access_target ON page_access_requests(page_id);
CREATE INDEX IF NOT EXISTS page_access_author ON page_access_requests(requester);
CREATE TABLE IF NOT EXISTS page_access_attempts(
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 created INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS page_access_rate ON page_access_attempts(user_id,created);
CREATE TRIGGER IF NOT EXISTS cancel_access_mail AFTER DELETE ON activity_alerts WHEN OLD.kind='pageAccessRequest' BEGIN
 DELETE FROM notification_outbox WHERE kind=OLD.kind AND alert_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS close_access_alerts AFTER UPDATE OF status,retired ON page_access_requests BEGIN
 DELETE FROM activity_alerts WHERE request_id=NEW.id AND kind IN ('pageAccessRequest','pageAccessResult');
END;
CREATE TRIGGER IF NOT EXISTS close_page_access AFTER UPDATE OF deleted,space_id ON pages
 WHEN NEW.deleted=1 OR NEW.space_id<>OLD.space_id BEGIN
 UPDATE page_access_requests SET retired=1 WHERE page_id=OLD.id AND retired=0;
END;
CREATE TRIGGER IF NOT EXISTS close_space_access AFTER INSERT ON space_trash BEGIN
 UPDATE page_access_requests SET retired=1 WHERE space_id=NEW.space_id AND retired=0;
END;
CREATE TRIGGER IF NOT EXISTS leave_page_access AFTER DELETE ON space_memberships BEGIN
 UPDATE page_access_requests SET retired=1 WHERE space_id=OLD.space_id AND requester=OLD.user_id AND retired=0;
END;
`

type pageAccessItem struct {
	ID        int64             `json:"id"`
	Page      int64             `json:"page"`
	Space     int64             `json:"space"`
	Title     string            `json:"title"`
	Requester int64             `json:"requester"`
	Name      string            `json:"name"`
	Operation string            `json:"operation"`
	Purpose   string            `json:"purpose"`
	Created   int64             `json:"created"`
	ExpiresAt int64             `json:"expiresAt"`
	Status    string            `json:"status"`
	Reason    string            `json:"reason,omitempty"`
	CanHandle bool              `json:"canHandle"`
	Original  abilities         `json:"original,omitempty"`
	Abilities abilities         `json:"abilities,omitempty"`
	Source    *permissionSource `json:"source,omitempty"`
}

const accessItemSQL = `SELECT r.id,r.page_id,r.space_id,p.title,r.requester,u.name,r.operation,r.purpose,r.created,r.expires_at,
 r.status,r.reason,r.original FROM page_access_requests r
 JOIN pages p ON p.id=r.page_id AND p.space_id=r.space_id AND p.deleted=0
 JOIN active_spaces s ON s.id=r.space_id JOIN users u ON u.id=r.requester WHERE r.retired=0`

func (item *pageAccessItem) scan(row scanner) error {
	var original string
	if err := row.Scan(&item.ID, &item.Page, &item.Space, &item.Title, &item.Requester, &item.Name, &item.Operation, &item.Purpose,
		&item.Created, &item.ExpiresAt, &item.Status, &item.Reason, &original); err != nil {
		return err
	}
	return json.Unmarshal([]byte(original), &item.Original)
}

func wantsAccess(ops abilities, op string) bool {
	return op == "read" && !ops.Has("read") || op == "edit" && ops.Has("read") && !ops.Has("edit")
}

func (item pageAccessItem) audit(tx *sql.Tx, actor int64, action string) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
  VALUES(?,?,?,'web','page',?,?,'success',?,?)`, rand.Text(), item.Space, actor, item.Page, action, rand.Text(), item.Operation)
	return err
}

// The acceptance receipt is deliberately independent of page existence, space
// membership, duplicate status and outcome. Count attempts before target lookup.
func (s *Server) requestPageAccess(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct{ Operation, Purpose string }
	withdraw := r.Method == http.MethodDelete
	var requestID int64
	var invalidWithdrawal bool
	if withdraw {
		// Only a bare operation requests blind cancellation. ParseQuery can
		// return a partial map on bad escapes, so never ignore its error.
		q, err := url.ParseQuery(r.URL.RawQuery)
		in.Operation = q.Get("operation")
		invalidWithdrawal = err != nil || len(q["operation"]) != 1
		if len(q) > 1 {
			requestID = parseID(q.Get("id"))
			invalidWithdrawal = invalidWithdrawal || len(q) != 2 || len(q["id"]) != 1 ||
				requestID <= 0 || strconv.FormatInt(requestID, 10) != q.Get("id")
		}
	} else {
		if err := read(w, r, &in); err != nil {
			return err
		}
		in.Purpose = strings.TrimSpace(in.Purpose)
		if in.Purpose == "" || !feedbackText(in.Purpose) {
			return problem{400, "请填写申请用途（最多 500 字）"}
		}
	}
	if in.Operation != "read" && in.Operation != "edit" {
		return problem{400, "请求格式无效"}
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if !withdraw {
		if _, err = tx.Exec("DELETE FROM page_access_attempts WHERE user_id=? AND created<=unixepoch()-60", u.ID); err != nil {
			return err
		}
		var attempts int
		if err = tx.QueryRow("SELECT count(*) FROM page_access_attempts WHERE user_id=?", u.ID).Scan(&attempts); err != nil {
			return err
		}
		if attempts >= 10 {
			return problem{429, "申请过于频繁，请稍后再试"}
		}
		if _, err = tx.Exec("INSERT INTO page_access_attempts(user_id) VALUES(?)", u.ID); err != nil {
			return err
		}
	}
	if !invalidWithdrawal {
		item := pageAccessItem{ID: requestID, Requester: u.ID, Page: pageID(r), Operation: in.Operation, Purpose: in.Purpose}
		if err = item.submit(tx, withdraw); err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusAccepted, map[string]bool{"accepted": true})
	return nil
}

func (item *pageAccessItem) submit(tx *sql.Tx, withdraw bool) error {
	// Archiving pauses editing without taking away the existing grant.
	if err := tx.QueryRow(`SELECT space_id FROM pages WHERE id=? AND deleted=0
 AND (? OR id NOT IN (SELECT page_id FROM page_archives))`, item.Page, withdraw || item.Operation != "edit").Scan(&item.Space); err != nil {
		return err
	}
	ops, _, err := underlyingAbilities(tx, User{ID: item.Requester}, item.Page, item.Space)
	if err != nil {
		return err
	}
	if err = expirePageAccess(tx, item.Requester, item.Page); err != nil {
		return err
	}
	if withdraw {
		err = tx.QueryRow(`UPDATE page_access_requests SET status='withdrawn',decided_by=requester,decided_at=unixepoch()
   WHERE requester=?1 AND page_id=?2 AND operation=?3 AND status='pending' AND retired=0
   AND (?4=0 OR id=?4) RETURNING id`,
			item.Requester, item.Page, item.Operation, item.ID).Scan(&item.ID)
		if err != nil {
			return err
		}
		return item.audit(tx, item.Requester, "access.withdraw")
	}
	if !wantsAccess(ops, item.Operation) || !spaceHasManager(tx, item.Space) {
		return nil
	}
	original, err := json.Marshal(ops)
	if err != nil {
		return err
	}
	err = tx.QueryRow(`INSERT INTO page_access_requests(id,page_id,space_id,requester,operation,purpose,original)
 VALUES((random() & 4503599627370495)+1,?,?,?,?,?,?)
 ON CONFLICT(requester,page_id,operation) WHERE status='pending' AND retired=0 DO NOTHING RETURNING id`,
		item.Page, item.Space, item.Requester, item.Operation, item.Purpose, string(original)).Scan(&item.ID)
	if err != nil {
		return err
	}
	if err = item.audit(tx, item.Requester, "access.request"); err != nil {
		return err
	}
	return queuePageAccess(tx, item.Space, item.ID)
}

func (s *Server) listPageAccess(w http.ResponseWriter, r *http.Request, u User) error {
	query := r.URL.Query()
	id, page := parseID(query.Get("id")), parseID(query.Get("page"))
	if query.Has("id") && id <= 0 || query.Has("page") && page <= 0 {
		return sql.ErrNoRows
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if err = expirePageAccess(tx, u.ID, page); err != nil {
		return err
	}
	rows, err := tx.Query(accessItemSQL+` AND (?1=0 OR r.id=?1) AND (?2=0 OR r.page_id=?2) AND
 ((r.requester=?3 AND (r.operation='edit' OR r.status='approved')) OR
 (r.status='pending' AND r.expires_at>unixepoch() AND EXISTS(SELECT 1 FROM active_managers m WHERE m.space_id=r.space_id AND m.user_id=?3)))
 ORDER BY r.created DESC,r.id DESC`, id, page, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []pageAccessItem{}
	for rows.Next() {
		var item pageAccessItem
		if err = item.scan(rows); err != nil {
			return err
		}
		if err = item.project(tx, u); err == sql.ErrNoRows {
			continue
		} else if err != nil {
			return err
		}
		items = append(items, item)
		if len(items) == 100 {
			break
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if id != 0 && len(items) == 0 {
		return sql.ErrNoRows
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"items": items})
	return nil
}

func (item *pageAccessItem) project(tx *sql.Tx, actor User) error {
	ops, _, err := underlyingAbilities(tx, User{ID: item.Requester}, item.Page, item.Space)
	if err != nil {
		return err
	}
	if item.Requester == actor.ID {
		if !ops.Has("read") || item.Operation == "read" && item.Status != "approved" {
			return sql.ErrNoRows
		}
		return nil
	}
	if !canManagePagePermissions(tx, actor, item.Space) || item.Status != "pending" || !wantsAccess(ops, item.Operation) {
		return sql.ErrNoRows
	}
	base, _, err := spaceAccess(tx, User{ID: item.Requester}, item.Space)
	if err != nil {
		return err
	}
	source, err := effectivePagePermission(tx, item.Requester, item.Page, base)
	if err != nil {
		return err
	}
	item.CanHandle, item.Abilities, item.Source = true, ops, &source
	return nil
}
