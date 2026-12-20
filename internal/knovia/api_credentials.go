package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Additive and disabled by default. Even a restore performed by an earlier
// restore-aware binary invalidates credentials when it replaces the generation.
const apiSchema = `
CREATE TABLE IF NOT EXISTS api_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO api_settings(id) VALUES(1);
CREATE TABLE IF NOT EXISTS api_tokens (
 id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 digest TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, purpose TEXT NOT NULL,
 spaces TEXT NOT NULL, actions TEXT NOT NULL, expires_at INTEGER NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1, last_used INTEGER NOT NULL DEFAULT 0,
 window_at INTEGER NOT NULL DEFAULT 0, calls INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS api_credentials_by_member ON api_tokens(user_id);
CREATE TABLE IF NOT EXISTS api_page_creations (
 token_id INTEGER NOT NULL REFERENCES api_tokens ON DELETE CASCADE,
 key_digest TEXT NOT NULL, payload_digest TEXT NOT NULL, page_id INTEGER NOT NULL,
 PRIMARY KEY(token_id,key_digest)
);
CREATE TRIGGER IF NOT EXISTS reset_restored_api AFTER INSERT ON restore_generation BEGIN
 DELETE FROM api_tokens;
 UPDATE api_settings SET enabled=0,revision=revision+1;
END;
`

type apiSettings struct {
	Enabled  bool  `json:"enabled"`
	Revision int64 `json:"revision"`
}

type apiSpace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type apiScope struct {
	Spaces  []int64   `json:"spaces"`
	Actions abilities `json:"actions"`
}
type apiCredentialInput struct {
	apiScope
	Purpose   string `json:"purpose"`
	ExpiresAt int64  `json:"expiresAt"`
}
type apiCredential struct {
	apiCredentialInput
	ID       int64  `json:"id"`
	Prefix   string `json:"prefix"`
	Revision int64  `json:"revision"`
	LastUsed int64  `json:"lastUsed"`
}

var credentialValue = regexp.MustCompile(`(?i)knv_[a-f0-9]{64}`)
var staleCredential = problem{409, "API 设置或凭证已变化，请刷新后重试"}
var disabledAPI = problem{403, "工作区未启用开放 API"}

func readAPIMutation(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Header.Get("X-Knovia-Workspace") == "" {
		return sql.ErrNoRows
	}
	decoder := json.NewDecoder(maxRequestBody(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return problem{400, "请求格式无效"}
	}
	return nil
}

func apiAudit(tx *sql.Tx, actor, id int64, source, action, result, requestID, field string) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,0,?,?,'api',?,?,?,?,?)`, rand.Text(), actor, source, id, action, result, requestID, field)
	return err
}

// Never copy purpose, prefixes, user-provided URLs or request headers into
// account activity. Collapse repeated failures on the same credential.
func apiNotice(tx *sql.Tx, user, id int64, kind, detail string, expires int64) error {
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,kind,request_id,detail,title)
 SELECT ?1,?2,?3,?4,?5 WHERE ?2<>'apiFailure' OR NOT EXISTS(
 SELECT 1 FROM activity_alerts WHERE user_id=?1 AND kind=?2 AND request_id=?3 AND created>unixepoch()-300)`, user, kind, id, detail, expires)
	return err
}

func (s *Server) apiIntegration(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Enabled  *bool
		Revision *int64
	}
	if r.Method == "PUT" {
		if err := readAPIMutation(w, r, &in); err != nil {
			return err
		}
		if in.Enabled == nil || in.Revision == nil {
			return problem{400, "请求格式无效"}
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	var out apiSettings
	if err = tx.QueryRow("SELECT enabled,revision FROM api_settings").Scan(&out.Enabled, &out.Revision); err != nil {
		return err
	}
	if in.Enabled != nil {
		if out.Revision != *in.Revision || out.Enabled == *in.Enabled {
			return staleCredential
		}
		out.Revision++
		out.Enabled = *in.Enabled
		action := "api.enable"
		if !out.Enabled {
			action = "api.disable"
			if _, err = tx.Exec(`INSERT INTO activity_alerts(user_id,kind,request_id,title) SELECT user_id,'apiRevoked',id,expires_at FROM api_tokens WHERE expires_at>unixepoch(); DELETE FROM api_tokens;`); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("UPDATE api_settings SET enabled=?,revision=?", out.Enabled, out.Revision); err != nil {
			return err
		}
		if err = apiAudit(tx, u.ID, 0, "web", action, "success", rand.Text(), "enabled"); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}

func (scope *apiScope) decode(spaces, actions string) error {
	if err := json.Unmarshal([]byte(spaces), &scope.Spaces); err != nil {
		return err
	}
	return json.Unmarshal([]byte(actions), &scope.Actions)
}

func apiMemberSpaces(tx *sql.Tx, u User) ([]apiSpace, error) {
	rows, err := tx.Query(`SELECT s.id,s.name FROM active_spaces s JOIN space_memberships m ON s.id=m.space_id
 WHERE m.user_id=? AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=s.id AND b.user_id=m.user_id)
 ORDER BY s.name,s.id`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	spaces := []apiSpace{}
	for rows.Next() {
		var item apiSpace
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			return nil, err
		}
		spaces = append(spaces, item)
	}
	return spaces, rows.Err()
}

func (s *Server) apiCredentials(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	var enabled bool
	if err = tx.QueryRow("SELECT enabled FROM api_settings").Scan(&enabled); err != nil {
		return err
	}
	spaces, err := apiMemberSpaces(tx, u)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT id,prefix,purpose,spaces,actions,expires_at,revision,last_used FROM api_tokens WHERE user_id=? ORDER BY id DESC", u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	tokens := []apiCredential{}
	for rows.Next() {
		var c apiCredential
		var ids, ops string
		if err = rows.Scan(&c.ID, &c.Prefix, &c.Purpose, &ids, &ops, &c.ExpiresAt, &c.Revision, &c.LastUsed); err != nil {
			return err
		}
		if err = c.decode(ids, ops); err != nil {
			return err
		}
		tokens = append(tokens, c)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"enabled": enabled, "spaces": spaces, "tokens": tokens})
	return nil
}

func (in *apiCredentialInput) validate(tx *sql.Tx, u User) error {
	now := time.Now().Unix()
	in.Purpose = strings.TrimSpace(in.Purpose)
	invalid := problem{400, "请填写用途，选择 1–30 个空间、读取权限及一年内的到期时间"}
	if in.Purpose == "" || utf8.RuneCountInString(in.Purpose) > 100 || strings.ContainsFunc(in.Purpose, unicode.IsControl) || credentialValue.MatchString(in.Purpose) ||
		in.ExpiresAt <= now || in.ExpiresAt > now+365*86400 || len(in.Spaces) < 1 || len(in.Spaces) > 30 || !in.Actions.Has("read") {
		return invalid
	}
	for i, op := range in.Actions {
		if !slices.Contains([]string{"read", "download", "export", "create", "update", "draft", "upload"}, op) || slices.Contains(in.Actions[:i], op) {
			return invalid
		}
	}
	for i, id := range in.Spaces {
		if id < 1 || slices.Contains(in.Spaces[:i], id) {
			return invalid
		}
		if _, _, err := spaceAccess(tx, u, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) changeAPICredential(w http.ResponseWriter, r *http.Request, u User) error {
	var in apiCredentialInput
	var change struct {
		Action   string
		Revision int64
	}
	id := pageID(r)
	if r.PathValue("id") == "" {
		if err := readAPIMutation(w, r, &in); err != nil {
			return err
		}
	} else {
		if id <= 0 {
			return sql.ErrNoRows
		}
		if err := readAPIMutation(w, r, &change); err != nil {
			return err
		}
		if change.Action != "rotate" && change.Action != "revoke" {
			return problem{400, "请求格式无效"}
		}
	}
	if change.Action != "revoke" {
		if wait := s.apiLimits.take(fmt.Sprint("issue:", u.ID), 3*time.Second, 20, time.Now()); wait > 0 {
			return retryAuth(w, wait)
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	var enabled bool
	if err = tx.QueryRow("SELECT enabled FROM api_settings").Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return disabledAPI
	}
	if id != 0 {
		var rev int64
		// Rotation replaces only the secret. Keep the stored scope even
		// after a membership change and check live access on every request.
		if err = tx.QueryRow("SELECT revision,expires_at FROM api_tokens WHERE id=? AND user_id=?", id, u.ID).Scan(&rev, &in.ExpiresAt); err != nil {
			return err
		}
		if rev != change.Revision || change.Action == "rotate" && in.ExpiresAt <= time.Now().Unix() {
			return staleCredential
		}
	} else if err = in.validate(tx, u); err != nil {
		return err
	}
	status := 200
	var result any
	action, kind := "api.revoke", "apiRevoked"
	if change.Action == "revoke" {
		if _, err = tx.Exec("DELETE FROM api_tokens WHERE id=?", id); err != nil {
			return err
		}
	} else {
		raw, err := token()
		if err != nil {
			return err
		}
		value := "knv_" + raw
		if id == 0 {
			action, kind = "api.create", "apiCreated"
			if _, err = tx.Exec("DELETE FROM api_tokens WHERE user_id=? AND expires_at<=unixepoch()", u.ID); err != nil {
				return err
			}
			var count int
			if err = tx.QueryRow("SELECT count(*) FROM api_tokens WHERE user_id=?", u.ID).Scan(&count); err != nil {
				return err
			}
			if count >= 10 {
				return problem{409, "每个账号最多可有 10 个有效 API 凭证"}
			}
			ids, _ := json.Marshal(in.Spaces)
			actions, _ := json.Marshal(in.Actions)
			if err = tx.QueryRow(`INSERT INTO api_tokens(user_id,digest,prefix,purpose,spaces,actions,expires_at)
 VALUES(?,?,?,?,?,?,?) RETURNING id`, u.ID, digest(value), value[:12], in.Purpose, string(ids), string(actions), in.ExpiresAt).Scan(&id); err != nil {
				return err
			}
			status = 201
		} else {
			action, kind = "api.rotate", "apiRotated"
			if _, err = tx.Exec("UPDATE api_tokens SET digest=?,prefix=?,last_used=0,revision=revision+1 WHERE id=?", digest(value), value[:12], id); err != nil {
				return err
			}
		}
		result = map[string]any{"id": id, "revision": change.Revision + 1, "token": value}
	}
	if err = apiAudit(tx, u.ID, id, "web", action, "success", rand.Text(), "credential"); err != nil {
		return err
	}
	if err = apiNotice(tx, u.ID, id, kind, "", in.ExpiresAt); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, status, result)
	return nil
}
