package knovia

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const auditExportLimit = 5000

type auditEvent struct {
	EventID     string `json:"eventId"`
	Created     int64  `json:"created"`
	SpaceID     int64  `json:"spaceId"`
	ActorID     int64  `json:"actorId"`
	Source      string `json:"source"`
	ObjectType  string `json:"objectType"`
	ObjectID    int64  `json:"objectId"`
	Action      string `json:"action"`
	Result      string `json:"result"`
	RequestID   string `json:"requestId"`
	BatchID     string `json:"batchId"`
	Fields      string `json:"fields"`
	BackupState string `json:"backupState,omitempty"`
}

type auditPage struct {
	UserID   int64        `json:"userId"`
	Earliest int64        `json:"earliest"`
	Days     int          `json:"days,omitempty"`
	Items    []auditEvent `json:"items"`
	Next     string       `json:"next,omitempty"`
}

// Zero is reserved for workspace facts. A malformed space path must never
// select that scope, even when the caller is a workspace administrator.
func verifyManagementScope(tx *sql.Tx, r *http.Request, user User, space int64) error {
	if err := verifyAccountSession(tx, r, user.ID, space == 0); err != nil {
		return err
	}
	if space != 0 {
		_, manager, err := spaceAccess(tx, user, space)
		if err != nil {
			return err
		}
		if !manager {
			return sql.ErrNoRows
		}
	}
	return nil
}

// The materialized list may have been read while a manager was being
// removed. Check the live session in a new snapshot on the writer after any
// queued permission edit, without holding a writer during the list scan.
func (s *Server) recheckManagementScope(r *http.Request, user User, space int64) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return verifyManagementScope(tx, r, user, space)
}

func (s *Server) auditCenter(w http.ResponseWriter, r *http.Request, user User) error {
	space := pageID(r)
	if r.PathValue("id") != "" && space < 1 {
		return sql.ErrNoRows
	}
	export := r.Method == http.MethodPost
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return problem{400, "请求格式无效"}
	}
	if (export || q.Has("userId")) && q.Get("userId") != strconv.FormatInt(user.ID, 10) {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, user, space); err != nil {
		return err
	}
	if r.Method == http.MethodHead {
		write(w, 200, nil)
		return nil
	}
	out := auditPage{UserID: user.ID, Items: []auditEvent{}}
	if !export {
		if err = tx.QueryRow("SELECT coalesce(min(created),0) FROM audit_events WHERE space_id=?", space).Scan(&out.Earliest); err != nil {
			return err
		}
		if space == 0 {
			if err = tx.QueryRow("SELECT days FROM audit_retention WHERE id=1").Scan(&out.Days); err != nil {
				return err
			}
		}
	}
	if err = out.query(r, tx, q, space, export); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if !export {
		if err = s.recheckManagementScope(r, user, space); err != nil {
			return err
		}
		write(w, 200, out)
		return nil
	}

	// Query and encode on the read side. Reserve the single writer only for
	// rechecking the live session and committing the export event.
	data, err := auditCSV(out.Items)
	if err != nil {
		return err
	}
	writer, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer writer.Rollback()
	if err = verifyManagementScope(writer, r, user, space); err != nil {
		return err
	}
	if err = recordAuditAction(writer, user.ID, space, "audit.export", "csv"); err != nil {
		return err
	}
	if err = writer.Commit(); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
	_, _ = w.Write(data)
	return nil
}

var auditColumns = map[string]string{
	"action": "action", "result": "result", "actorId": "actor_id", "objectType": "object_type",
	"objectId": "object_id", "requestId": "request_id", "batchId": "batch_id",
}

func (p *auditPage) query(r *http.Request, tx *sql.Tx, q url.Values, space int64, export bool) error {
	invalid := problem{400, "请检查日期和审计筛选条件"}
	limit := 50
	if export {
		if q.Has("cursor") || q.Has("limit") {
			return invalid
		}
		limit = auditExportLimit
	}
	// No joins to profiles or page records. Resolve only the status code of
	// a workspace backup, never its target, filename or error text.
	query := `SELECT event_id,created,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields,
	 CASE WHEN space_id=0 AND action='backup.run' AND object_type='backup' THEN
	 coalesce((SELECT state FROM backup_runs WHERE id=object_id AND state IN ('verified','failed','destination','rotation','interrupted')),'')
	 ELSE '' END FROM audit_events WHERE space_id=?`
	args := []any{space}
	until := time.Now().Unix() + 1
	from := until - 7*86400
	for key, values := range q {
		v := values[0]
		if len(values) != 1 || v == "" || len(v) > 256 {
			return invalid
		}
		switch key {
		case "userId":
			continue
		case "from", "until", "limit", "actorId", "objectId":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				return invalid
			}
			switch key {
			case "from":
				from = n
			case "until":
				until = n
			case "limit":
				if n < 1 || n > 100 {
					return invalid
				}
				limit = int(n)
			default:
				query += " AND " + auditColumns[key] + "=?"
				args = append(args, n)
			}
		case "cursor":
			stamp, id, ok := strings.Cut(v, ".")
			created, err := strconv.ParseInt(stamp, 10, 64)
			if !ok || err != nil || created < 1 || id == "" {
				return invalid
			}
			query += " AND (created,event_id)<(?,?)"
			args = append(args, created, id)
		default:
			column, ok := auditColumns[key]
			if !ok {
				return invalid
			}
			query += " AND " + column + "=?"
			args = append(args, v)
		}
	}
	if until <= from {
		return invalid
	}
	query += " AND created>=? AND created<? ORDER BY created DESC,event_id DESC LIMIT ?"
	rows, err := tx.QueryContext(r.Context(), query, append(args, from, until, limit+1)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(p.Items) == limit {
			if export {
				return problem{400, "审计记录超过 5000 条，请缩小范围后导出"}
			}
			last := p.Items[limit-1]
			p.Next = strconv.FormatInt(last.Created, 10) + "." + last.EventID
			break
		}
		var e auditEvent
		if err = rows.Scan(&e.EventID, &e.Created, &e.SpaceID, &e.ActorID, &e.Source, &e.ObjectType, &e.ObjectID, &e.Action, &e.Result, &e.RequestID, &e.BatchID, &e.Fields, &e.BackupState); err != nil {
			return err
		}
		p.Items = append(p.Items, e)
	}
	return rows.Err()
}

func auditCSV(events []auditEvent) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"event_id", "time_utc", "space_id", "actor_id", "source", "object_type", "object_id", "action", "result", "request_id", "batch_id", "fields", "backup_state"}); err != nil {
		return nil, err
	}
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	for _, event := range events {
		row := []string{event.EventID, time.Unix(event.Created, 0).UTC().Format(time.RFC3339), number(event.SpaceID), number(event.ActorID), event.Source,
			event.ObjectType, number(event.ObjectID), event.Action, event.Result, event.RequestID, event.BatchID, event.Fields, event.BackupState}
		for i, value := range row {
			trimmed := strings.TrimLeftFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
			if strings.ContainsAny(value, "\r\n\t") || strings.IndexAny(trimmed, "=+-@＝＋－＠") == 0 {
				row[i] = "'" + value
			}
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func recordAuditAction(tx *sql.Tx, actor, space int64, action, fields string) error {
	kind, id := "workspace", int64(1)
	if space != 0 {
		kind, id = "space", space
	}
	return recordWebAudit(tx, actor, space, id, kind, action, fields, rand.Text())
}

func recordWebAudit(tx *sql.Tx, actor, space, id int64, kind, action, fields, request string) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
	VALUES(?,?,?,'web',?,?,?,'success',?,?)`, rand.Text(), space, actor, kind, id, action, request, fields)
	return err
}

func (s *Server) auditRetention(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	var change struct {
		UserID int64  `json:"userId"`
		Days   int    `json:"days"`
		Token  string `json:"token"`
	}
	r.Body = maxRequestBody(w, r.Body, 4<<10)
	if err := read(w, r, &change); err != nil {
		return err
	}
	if change.UserID != user.ID {
		return sql.ErrNoRows
	}
	if change.Days < 1 || change.Days > 3650 {
		return problem{400, "请求格式无效"}
	}
	apply := r.Method == http.MethodPut
	db := s.readers
	if apply {
		db = s.db
	}
	tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !apply})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	var revision, affected int64
	cutoff := time.Now().Unix() - int64(change.Days)*86400
	if err = tx.QueryRowContext(r.Context(), "SELECT revision FROM audit_retention WHERE id=1").Scan(&revision); err != nil {
		return err
	}
	// Daily pruning can remove older rows just as others age into scope.
	// Bind the exact set in index order with constant memory.
	rows, err := tx.QueryContext(r.Context(), "SELECT event_id FROM audit_events WHERE created<? ORDER BY created,event_id", cutoff)
	if err != nil {
		return err
	}
	defer rows.Close()
	sum := sha256.New()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		sum.Write([]byte(strconv.Quote(id)))
		affected++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	token := impactToken("audit.retention", user.ID, revision, change.Days, affected, sum.Sum(nil))
	if apply {
		if change.Token != token {
			return problem{409, "保留期或清理范围已变化，请重新预览"}
		}
		if _, err = tx.Exec("UPDATE audit_retention SET days=?,revision=revision+1 WHERE id=1", change.Days); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM audit_events WHERE created<?", cutoff); err != nil {
			return err
		}
		if err = recordAuditAction(tx, user.ID, 0, "audit.retention", "days"); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if !apply {
		if err = s.recheckManagementScope(r, user, 0); err != nil {
			return err
		}
	}
	write(w, 200, map[string]any{"userId": user.ID, "days": change.Days, "affected": affected, "token": token})
	return nil
}
