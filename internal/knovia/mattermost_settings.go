package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
)

var badMattermost = problem{400, "请检查私信连接、授权范围和通知类型"}
var changedMattermost = problem{409, "私信设置已变化或未经验证，请重新检查"}

type mmSettings struct {
	Key      string   `json:"key"`
	Enabled  bool     `json:"enabled"`
	Kinds    []string `json:"kinds"`
	Username string   `json:"username"`
	Action   string   `json:"action"`
	Code     string   `json:"code"`
	Revision int64    `json:"revision"`
}
type mmAdminSettings struct {
	mmSettings
	Members  []int64 `json:"members"`
	Groups   []int64 `json:"groups"`
	Spaces   []int64 `json:"spaces"`
	Personal bool    `json:"personal"`
}

func readMattermost(w http.ResponseWriter, r *http.Request, in any) error {
	d := json.NewDecoder(maxRequestBody(w, r.Body, 256<<10))
	d.DisallowUnknownFields()
	if d.Decode(in) != nil || d.Decode(&struct{}{}) != io.EOF {
		return problem{400, "请求格式无效"}
	}
	return nil
}
func mmJSON[T int64 | string](items []T) string {
	if items == nil {
		return "[]"
	}
	v, _ := json.Marshal(items)
	return string(v)
}
func mmValidKinds(items, allowed []string) bool {
	if len(items) > len(allowed) {
		return false
	}
	for i, k := range items {
		if !slices.Contains(allowed, k) || slices.Contains(items[:i], k) {
			return false
		}
	}
	return true
}

func (s *Server) adminMattermost(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in mmAdminSettings
	if r.Method == http.MethodPost {
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
		in.Key = r.PathValue("key")
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	if r.Method != http.MethodPost {
		return s.listMattermost(w, tx, user, true)
	}
	hook := s.directHook(in.Key)
	if hook == nil {
		return sql.ErrNoRows
	}
	var revision int64
	var tested bool
	if err = tx.QueryRow("SELECT revision,tested FROM mattermost_connections WHERE key=?", in.Key).Scan(&revision, &tested); err != nil {
		return err
	}
	if in.Revision != revision {
		return changedMattermost
	}
	switch in.Action {
	case "test", "verify":
		return s.checkMattermost(w, r, tx, user, true, in.mmSettings)
	case "preview", "save":
		if in.Enabled && !tested {
			return changedMattermost
		}
		if !mmValidKinds(in.Kinds, mattermostKinds) || (!in.Personal && slices.Contains(in.Kinds, "personalQuota")) ||
			(in.Enabled && (len(in.Members)+len(in.Groups) == 0 || len(in.Kinds) == 0 || (len(in.Spaces) == 0 && (!in.Personal || len(in.Kinds) != 1 || in.Kinds[0] != "personalQuota")))) {
			return badMattermost
		}
		if err = applyMattermost(w, tx, in); err != nil || in.Action == "preview" {
			return err
		}
	case "retry":
		if _, err = tx.Exec("UPDATE mattermost_outbox SET failed=0,attempts=0,due=unixepoch() WHERE key=? AND failed=1 AND revision=?", in.Key, revision); err != nil {
			return err
		}
	default:
		return badMattermost
	}
	if err = hook.audit(in.Key, user.ID, 0, "mattermost."+in.Action, "connection").record(tx, "success"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

// Preview runs the same transition and rolls back. Keep a verified binding
// when one grant disappears but another still applies. Narrowing scope never
// adds subscriptions, even if that scope is granted again later.
func applyMattermost(w http.ResponseWriter, tx *sql.Tx, in mmAdminSettings) error {
	var before, after, members int
	if err := tx.QueryRow("SELECT count(*) FROM mattermost_outbox WHERE key=?", in.Key).Scan(&before); err != nil {
		return err
	}
	for _, set := range []struct {
		table, source string
		ids           []int64
	}{
		{"members", "users", in.Members}, {"groups", "groups", in.Groups}, {"spaces", "active_spaces", in.Spaces},
	} {
		table := "mattermost_" + set.table
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE key=?", in.Key); err != nil {
			return err
		}
		res, err := tx.Exec("INSERT INTO "+table+" SELECT ?,id FROM "+set.source+" WHERE id IN(SELECT value FROM json_each(?))", in.Key, mmJSON(set.ids))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if int(n) != len(set.ids) {
			return badMattermost
		}
	}
	if _, err := tx.Exec(`UPDATE mattermost_connections SET enabled=?,personal=?,kinds=?,revision=revision+1 WHERE key=?`, in.Enabled, in.Personal, mmJSON(in.Kinds), in.Key); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM mattermost_checks WHERE key=?`,
		`UPDATE mattermost_bindings SET enabled=0,verified_until=0,result='revoked',updated=unixepoch()
 WHERE key=?1 AND NOT EXISTS(SELECT 1 FROM mattermost_grants g JOIN mattermost_connections c USING(key) WHERE g.key=?1 AND g.user_id=mattermost_bindings.user_id AND c.enabled)`,
		`UPDATE mattermost_bindings SET kinds=(SELECT json_group_array(value) FROM json_each(mattermost_bindings.kinds)
 WHERE value IN(SELECT value FROM json_each((SELECT kinds FROM mattermost_connections WHERE key=?1)))) WHERE key=?1`,
		`UPDATE mattermost_bindings SET enabled=0 WHERE key=? AND enabled AND kinds='[]'`,
		`DELETE FROM mattermost_outbox WHERE key=?1 AND (kind NOT IN(SELECT value FROM json_each((SELECT kinds FROM mattermost_connections WHERE key=?1)))
 OR (space_id<>0 AND space_id NOT IN (SELECT id FROM mattermost_spaces WHERE key=?1)))`,
		`UPDATE mattermost_outbox SET revision=revision+1 WHERE key=?`,
	} {
		if _, err := tx.Exec(q, in.Key); err != nil {
			return err
		}
	}
	if in.Action == "preview" {
		if err := tx.QueryRow(`SELECT count(DISTINCT user_id),(SELECT count(*) FROM mattermost_outbox WHERE key=?1) FROM mattermost_grants WHERE key=?1 AND user_id NOT IN(SELECT user_id FROM suspended_users) AND ?2`, in.Key, in.Enabled).Scan(&members, &after); err != nil {
			return err
		}
		write(w, 200, map[string]int{"members": members, "cancelled": before - after})
	}
	return nil
}

func (s *Server) accountMattermost(w http.ResponseWriter, r *http.Request, user User) error {
	var in mmSettings
	if r.Method == http.MethodPost {
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	if r.Method != http.MethodPost {
		return s.listMattermost(w, tx, user, false)
	}
	if in.Action == "unbind" {
		if _, err = tx.Exec("DELETE FROM mattermost_checks WHERE admin=0 AND user_id=?", user.ID); err != nil {
			return err
		}
		in.Key = ""
		if err = tx.QueryRow("DELETE FROM mattermost_bindings WHERE user_id=? RETURNING key", user.ID).Scan(&in.Key); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	} else {
		var raw string
		if err = tx.QueryRow(`SELECT revision,kinds FROM mattermost_connections WHERE key=? AND enabled AND tested AND key IN
 (SELECT key FROM mattermost_grants WHERE user_id=?)`, in.Key, user.ID).Scan(&in.Revision, &raw); err != nil {
			return err
		}
		switch in.Action {
		case "test", "verify":
			return s.checkMattermost(w, r, tx, user, false, in)
		case "save":
			var allowed []string
			if err = json.Unmarshal([]byte(raw), &allowed); err != nil {
				return err
			}
			if !mmValidKinds(in.Kinds, allowed) || !mmValidKinds(in.Kinds, mattermostKinds) || (in.Enabled && len(in.Kinds) == 0) {
				return badMattermost
			}
			var current, username string
			var enabled bool
			err = tx.QueryRow(`SELECT username,kinds,enabled FROM mattermost_bindings WHERE user_id=? AND key=? AND verified_until>unixepoch()`, user.ID, in.Key).Scan(&username, &current, &enabled)
			if errors.Is(err, sql.ErrNoRows) {
				return changedMattermost
			}
			if err != nil {
				return err
			}
			hook := s.directHook(in.Key)
			if !hook.allowedRecipient(tx, username) || in.Username != "" && hook.normalizeDM(in.Username) != username {
				return changedMattermost
			}
			if in.Kinds == nil && !in.Enabled {
				if err = json.Unmarshal([]byte(current), &in.Kinds); err != nil {
					return err
				}
			}
			if enabled != in.Enabled || current != mmJSON(in.Kinds) {
				if _, err = tx.Exec(`UPDATE mattermost_bindings SET enabled=?,kinds=?,version=?,result='',updated=unixepoch() WHERE user_id=?`, in.Enabled, mmJSON(in.Kinds), rand.Text(), user.ID); err != nil {
					return err
				}
			}
		default:
			return badMattermost
		}
	}
	if err = s.directHook(in.Key).audit(in.Key, user.ID, 0, "mattermost."+in.Action, "account").record(tx, "success"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) listMattermost(w http.ResponseWriter, tx *sql.Tx, u User, admin bool) error {
	query := `SELECT c.key,c.kinds FROM mattermost_connections c WHERE enabled AND tested AND c.key IN (SELECT key FROM mattermost_grants WHERE user_id=?) ORDER BY c.key`
	if admin {
		query = `SELECT c.key,c.kinds,c.revision,c.tested,c.enabled,c.personal,c.result,c.updated,
 (SELECT json_group_array(id) FROM mattermost_members WHERE key=c.key) AS members,
 (SELECT json_group_array(id) FROM mattermost_groups WHERE key=c.key) AS groups,
 (SELECT json_group_array(id) FROM mattermost_spaces WHERE key=c.key AND id IN (SELECT id FROM active_spaces)) AS spaces,
 (SELECT count(*) FROM mattermost_outbox WHERE key=c.key AND failed=1) AS failed,
 (SELECT count(*) FROM mattermost_outbox WHERE key=c.key AND failed=0) AS pending
 FROM mattermost_connections c WHERE ?<>0 ORDER BY c.key`
	}
	data, err := readSettings(tx, map[string]settingsQuery{"connections": {statement: query, args: []any{u.ID}}})
	if err != nil {
		return err
	}
	result := map[string]any{"connections": data["connections"], "kinds": []string{}}
	for _, c := range data["connections"] {
		h := s.directHook(c["key"].(string))
		if h == nil {
			return changedMattermost
		}
		c["name"] = h.name
		c["platform"] = h.platform
		c["kinds"] = json.RawMessage(c["kinds"].(string))
		if admin {
			c["configVersion"] = h.configVersion
			host := h.host
			c["host"] = host[:1] + "•••" + host[len(host)-1:]
			for _, k := range []string{"members", "groups", "spaces"} {
				c[k] = json.RawMessage(c[k].(string))
			}
			for _, k := range []string{"tested", "enabled", "personal"} {
				c[k] = c[k] == int64(1)
			}
		}
	}
	if admin {
		result["kinds"] = mattermostKinds
	} else {
		var key, username, kinds, status string
		var verified, enabled bool
		var until, updated int64
		err = tx.QueryRow(`SELECT key,username,kinds,verified_until>unixepoch(),enabled,verified_until,result,updated FROM mattermost_bindings WHERE user_id=?`, u.ID).Scan(&key, &username, &kinds, &verified, &enabled, &until, &status, &updated)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if key != "" {
			if status != "revoked" {
				result["key"] = key
				if hook := s.directHook(key); hook != nil && hook.platform == "slack" {
					result["username"] = username
				} else {
					result["username"] = "@" + username
				}
				result["kinds"] = json.RawMessage(kinds)
			}
			result["verified"] = verified
			result["enabled"] = verified && enabled
			result["expires"] = until
			if !verified && status != "revoked" && status != "recipient" {
				status = "expired"
			}
			result["result"] = status
			result["updated"] = updated
		}
	}
	write(w, 200, result)
	return nil
}
