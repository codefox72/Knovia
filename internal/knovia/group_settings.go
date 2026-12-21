package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var groupKinds = []string{"published", "review", "version", "comment"}
var badGroup = problem{400, "请检查群推送连接、授权范围和事件"}
var changedGroup = problem{409, "群推送设置已变化或未经测试，请重新检查"}

type groupChange struct {
	Channel                *string
	ExpectedDefault        *string
	Action, Name, Template string
	Language               language
	Revision, Authorizer   int64
	Enabled                bool
	Spaces, Roots          []int64
	Kinds                  []string
	Retries                int
}

func (s *Server) groupSettings(w http.ResponseWriter, r *http.Request, user User) error {
	admin := r.PathValue("id") == ""
	space, key := pageID(r), r.PathValue("key")
	if admin && !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in groupChange
	if r.Method == http.MethodPost {
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
	}
	if !admin && space <= 0 {
		return sql.ErrNoRows
	}
	db := s.db
	if r.Method == http.MethodGet {
		db = s.readers
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, admin); err != nil {
		return err
	}
	if !admin && requireSpaceManagement(tx, user, space) != nil {
		return sql.ErrNoRows
	}
	if r.Method == http.MethodGet {
		return s.listGroupHooks(w, r, user, tx, space)
	}
	h := s.groupHook(key)
	if h == nil {
		return sql.ErrNoRows
	}
	var rev, approval int64
	var tested bool
	var allowed, channel, fallback string
	lang := user.lang
	if admin {
		err = tx.QueryRow("SELECT revision,tested,kinds,default_channel FROM group_hooks WHERE key=?", key).Scan(&rev, &tested, &allowed, &channel)
	} else {
		err = tx.QueryRow(`SELECT c.revision,h.revision,h.kinds,c.retest=0,c.channel,h.default_channel,CASE WHEN c.name='' THEN ? ELSE c.language END
 FROM group_subscriptions c JOIN group_hooks h USING(key) WHERE c.key=? AND c.space_id=? AND h.enabled AND h.tested`, lang, key, space).Scan(&rev, &approval, &allowed, &tested, &channel, &fallback, &lang)
	}
	if err != nil {
		return err
	}
	if r.Method == http.MethodHead {
		if parseID(r.URL.Query().Get("revision")) != rev {
			return changedGroup
		}
		write(w, 200, nil)
		return nil
	}
	if in.Revision != rev {
		return changedGroup
	}
	// Clearing an override in a stale tab must not send to an unseen
	// replacement default. Explicit channels remain independent.
	if in.ExpectedDefault != nil && (admin || *in.ExpectedDefault != fallback) {
		return changedGroup
	}
	savedChannel := channel
	if in.Channel != nil {
		if in.Action != "save" && in.Action != "test" || admin && h.configVersion != "" && in.Action == "save" {
			return badGroup
		}
		channel, err = groupChannel(h.platform, *in.Channel)
		if err != nil {
			return err
		}
	}
	if in.Action == "export" {
		logs, err := groupLogs(tx, key, space)
		if err != nil {
			return err
		}
		if err = h.audit(key, user.ID, space, "groupHook.export", "connection").record(tx, "success"); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, logs)
		return nil
	}
	if in.Action == "save" && in.Enabled && !tested {
		return changedGroup
	}
	if in.Action == "test" {
		return s.testGroupHook(w, r, tx, user, space, key, rev, approval, lang, effectiveChannel(channel, fallback), channel != savedChannel)
	}
	if admin {
		if channel != savedChannel {
			if err = setDefaultChannel(tx, key, channel); err != nil {
				return err
			}
		}
		err = approveGroups(tx, key, in)
	} else {
		err = saveGroupSubscription(tx, key, space, in, allowed, channel)
	}
	if err != nil {
		return err
	}
	if err = h.audit(key, user.ID, space, "groupHook."+in.Action, "connection").record(tx, "success"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func approveGroups(tx *sql.Tx, key string, in groupChange) error {
	switch in.Action {
	case "delete":
		if err := clearGroupAdminNotice(tx, key); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM group_subscriptions WHERE key=?", key); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE group_hooks SET enabled=0,tested=0,revision=revision+1,kinds='[]',result='',updated=unixepoch() WHERE key=?", key)
		return err
	case "pause":
		if _, err := tx.Exec("UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE key=?", key); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE group_hooks SET enabled=0,revision=revision+1 WHERE key=?", key)
		return err
	case "save":
	default:
		return badGroup
	}
	if !mmValidKinds(in.Kinds, groupKinds) || (in.Enabled && (len(in.Kinds) == 0 || len(in.Spaces) == 0)) {
		return badGroup
	}
	spaces, kinds := mmJSON(in.Spaces), mmJSON(in.Kinds)
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM active_spaces WHERE id IN (SELECT value FROM json_each(?))", spaces).Scan(&count); err != nil {
		return err
	}
	if count != len(in.Spaces) {
		return badGroup
	}
	if _, err := tx.Exec("DELETE FROM group_subscriptions WHERE key=? AND space_id NOT IN(SELECT value FROM json_each(?))", key, spaces); err != nil {
		return err
	}
	// Removing an authorized event must never restore that subscription on a later grant.
	if _, err := tx.Exec(`UPDATE group_subscriptions SET revision=revision+1,enabled=0,
 kinds=(SELECT json_group_array(value) FROM json_each(group_subscriptions.kinds) WHERE value IN(SELECT value FROM json_each(?1)))
 WHERE key=?2 AND (NOT ?3 OR EXISTS(SELECT 1 FROM json_each(group_subscriptions.kinds) WHERE value NOT IN(SELECT value FROM json_each(?1))))`, kinds, key, in.Enabled); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO group_subscriptions(key,space_id,retest)
 SELECT ?1,value,EXISTS(SELECT 1 FROM group_refusals WHERE key=?1) FROM json_each(?2)`, key, spaces); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE group_hooks SET enabled=?,kinds=?,revision=revision+1 WHERE key=?", in.Enabled, kinds, key)
	return err
}

func saveGroupSubscription(tx *sql.Tx, key string, space int64, in groupChange, approved, channel string) error {
	switch in.Action {
	case "retry":
		// One explicit attempt per exhausted event, preserving its original ID.
		_, err := tx.Exec("UPDATE group_outbox SET failed=0,due=unixepoch() WHERE id IN(SELECT id FROM group_ready WHERE key=? AND space_id=? AND failed=1)", key, space)
		return err
	case "delete":
		// Keep the operator approval, remove just this space's settings.
		// Recreating a refused subscription still requires a successful test.
		var retest bool
		if err := tx.QueryRow("DELETE FROM group_subscriptions WHERE key=? AND space_id=? RETURNING retest", key, space).Scan(&retest); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO group_subscriptions(key,space_id,retest) VALUES(?,?,?)", key, space, retest)
		return err
	case "pause":
		_, err := tx.Exec("UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE key=? AND space_id=?", key, space)
		return err
	case "save":
	default:
		return badGroup
	}
	var kinds []string
	in.Name = strings.TrimSpace(in.Name)
	if json.Unmarshal([]byte(approved), &kinds) != nil || !mmValidKinds(in.Kinds, kinds) || len(in.Kinds) == 0 ||
		in.Name == "" || utf8.RuneCountInString(in.Name) > 80 || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 ||
		!in.Language.valid() || (in.Template != "standard" && in.Template != "compact") || in.Retries < 0 || in.Retries > 3 ||
		!canManagePagePermissions(tx, User{ID: in.Authorizer}, space) || len(in.Roots) > 100 {
		return badGroup
	}
	roots := mmJSON(in.Roots)
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM pages WHERE space_id=? AND deleted=0 AND id IN (SELECT value FROM json_each(?))", space, roots).Scan(&count); err != nil {
		return err
	}
	if count != len(in.Roots) {
		return badGroup
	}
	_, err := tx.Exec(`UPDATE group_subscriptions SET enabled=?,revision=revision+1,name=?,authorizer=?,roots=?,kinds=?,language=?,template=?,retries=?,channel=?
 WHERE key=? AND space_id=?`, in.Enabled, in.Name, in.Authorizer, roots, mmJSON(in.Kinds), in.Language, in.Template, in.Retries, channel, key, space)
	return err
}

func (s *Server) listGroupHooks(w http.ResponseWriter, r *http.Request, user User, tx *sql.Tx, space int64) error {
	q := settingsQuery{statement: `SELECT key,fingerprint,revision,enabled,tested,kinds,result,updated,cooldown,default_channel AS defaultChannel,
 (SELECT json_group_array(space_id) FROM group_subscriptions c WHERE c.key=h.key) AS spaces
 FROM group_hooks h ORDER BY key`}
	queries := map[string]settingsQuery{}
	available := s.hasGroupHooks()
	if space != 0 && available {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM group_subscriptions JOIN group_hooks USING(key)
 WHERE space_id=? AND group_hooks.enabled AND tested)`, space).Scan(&available); err != nil {
			return err
		}
	}
	if r.URL.Query().Has("picker") {
		if !available {
			return sql.ErrNoRows
		}
		return s.groupPicker(w, r, user, tx, space)
	}
	var options []map[string]any
	var next int64
	var err error
	if available {
		options, next, err = groupChoices(tx, space, "", 0, true)
		if err != nil {
			return err
		}
	}
	if space != 0 {
		q = settingsQuery{`SELECT c.key,h.fingerprint,c.revision,c.enabled,c.retest=0 AS tested,c.kinds,h.kinds AS approved,c.result,c.updated,h.cooldown,
 c.name,c.roots,c.authorizer,c.language,c.template,c.retries,c.channel,h.default_channel AS defaultChannel,
 (SELECT count(*) FROM group_outbox WHERE subscription=c.id AND failed=0) AS pending,
 (SELECT count(*) FROM group_outbox WHERE subscription=c.id AND failed=1) AS failed
 FROM group_subscriptions c JOIN group_hooks h USING(key) WHERE c.space_id=? AND h.enabled AND h.tested ORDER BY c.key`, []any{space}}
		if available {
			queries["managers"] = settingsQuery{"SELECT id,name FROM users JOIN active_managers ON user_id=id WHERE space_id=? ORDER BY id", []any{space}}
			if next != 0 {
				// Only query titles for selected roots outside the first chunk.
				// At most 100 roots per subscription and 32 aliases per space.
				queries["selectedPages"] = settingsQuery{`SELECT id,title FROM pages WHERE space_id=?1 AND deleted=0 AND id>?2
 AND id IN(SELECT j.value FROM group_subscriptions c JOIN group_hooks h USING(key),json_each(c.roots) j
 WHERE c.space_id=?1 AND h.enabled AND h.tested)`, []any{space, next}}
			}
		}
	}
	queries["connections"] = q
	data, err := readSettings(tx, queries)
	if err != nil {
		return err
	}
	if space == 0 {
		data["spaces"] = options
	} else {
		data["pages"] = options
	}
	for _, item := range data["connections"] {
		key := item["key"].(string)
		h := s.groupHook(key)
		if h == nil || item["fingerprint"] != h.fingerprint {
			return changedGroup
		}
		delete(item, "fingerprint")
		item["destination"], item["platform"] = h.name, h.platform
		if space == 0 {
			item["configVersion"] = h.configVersion
			item["name"] = h.name
		}
		item["host"] = h.host[:1] + "•••" + h.host[len(h.host)-1:]
		for _, k := range []string{"kinds", "spaces", "approved", "roots"} {
			if raw, ok := item[k].(string); ok {
				item[k] = json.RawMessage(raw)
			}
		}
		for _, k := range []string{"tested", "enabled"} {
			item[k] = item[k] == int64(1)
		}
		logs, err := groupLogs(tx, key, space)
		if err != nil {
			return err
		}
		item["logs"] = logs
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, user, space); err != nil {
		return err
	}
	write(w, 200, map[string]any{"connections": data["connections"], "kinds": groupKinds, "spaces": data["spaces"], "managers": data["managers"], "pages": data["pages"], "next": next, "selectedPages": data["selectedPages"]})
	return nil
}

func groupLogs(tx *sql.Tx, key string, space int64) ([]map[string]any, error) {
	logs, err := readSettings(tx, map[string]settingsQuery{"logs": {`SELECT event,kind,created,status,duration,attempt FROM group_delivery_log
 WHERE key=? AND space_id=? ORDER BY id DESC LIMIT 50`, []any{key, space}}})
	return logs["logs"], err
}

func (s *Server) testGroupHook(w http.ResponseWriter, r *http.Request, tx *sql.Tx, user User, space int64, key string, revision, approval int64, lang language, channel string, preview bool) error {
	h := s.groupHook(key)
	if !h.delivery.TryLock() {
		return problem{429, "请求过于频繁，请稍后重试"}
	}
	defer h.delivery.Unlock()
	var limited bool
	if err := tx.QueryRow("SELECT cooldown>unixepoch() FROM group_hooks WHERE key=?", key).Scan(&limited); err != nil {
		return err
	}
	if limited {
		return problem{429, "请求过于频繁，请稍后重试"}
	}
	audit := h.audit(key, user.ID, space, "groupHook.test", "connection")
	if err := audit.record(tx, "attempted"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	start := time.Now()
	e := groupEvent{ID: rand.Text(), Kind: "test", Time: start.Unix()}
	result := h.send(r.Context(), e, lang, "compact", channel)
	duration := time.Since(start).Milliseconds()
	auditErr := audit.outcome(s.db, result)
	if err := s.recordGroupCooldown(key, h, result); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	if space == 0 {
		err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM group_hooks WHERE key=? AND revision=?)", key, revision).Scan(&current)
	} else {
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM group_subscriptions c JOIN group_hooks h USING(key)
 WHERE c.key=? AND c.space_id=? AND c.revision=? AND h.revision=?)`, key, space, revision, approval).Scan(&current)
	}
	if err != nil {
		return err
	}
	if !current {
		return changedGroup
	}
	// A draft channel may be tested before saving. Its result must not
	// enable or pause the previously saved subscription.
	if preview {
		if auditErr != nil {
			return auditErr
		}
		if err = verifyManagementScope(tx, r, user, space); err != nil {
			return err
		}
		if result.status != "sent" {
			return problem{502, "频道测试失败，请检查频道名和 Webhook 的发送权限"}
		}
		write(w, 200, nil)
		return nil
	}
	if result.status == "sent" {
		if auditErr != nil {
			return auditErr
		}
		if err = verifyManagementScope(tx, r, user, space); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM group_refusals WHERE key=?", key); err != nil {
			return err
		}
	}
	if result.status == "sent" && space == 0 {
		if err = clearGroupAdminNotice(tx, key); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE group_hooks SET tested=1 WHERE key=?", key); err != nil {
			return err
		}
	}
	if result.status == "sent" && space != 0 {
		if _, err = tx.Exec("UPDATE group_subscriptions SET retest=0 WHERE key=? AND space_id=?", key, space); err != nil {
			return err
		}
	}
	if result.status == "connection" {
		if space == 0 {
			// Disabled approvals can only be restored by a workspace admin.
			if _, err = tx.Exec(`INSERT INTO activity_alerts(user_id,kind,title,detail)
 SELECT u.id,'groupHookFailure',?1,?2 FROM users u WHERE u.admin=1
 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)
 AND NOT EXISTS(SELECT 1 FROM activity_alerts WHERE user_id=u.id AND kind='groupHookFailure' AND space_id=0 AND detail=?2)
 AND EXISTS(SELECT 1 FROM group_subscriptions WHERE key=?2 AND enabled=1)`, h.name, key); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE group_hooks SET tested=0,enabled=0,revision=revision+1 WHERE key=?", key); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE key=?", key); err != nil {
				return err
			}
		} else {
			if _, err = tx.Exec("UPDATE group_subscriptions SET retest=1,enabled=0,revision=revision+1 WHERE key=? AND space_id=?", key, space); err != nil {
				return err
			}
		}
	}
	if err = logGroupResult(tx, key, space, e, result, duration, 1); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if auditErr != nil {
		return auditErr
	}
	if result.status != "sent" {
		return problem{502, "群推送测试失败，请检查连接和投递记录"}
	}
	write(w, 200, nil)
	return nil
}

func clearGroupAdminNotice(tx *sql.Tx, key string) error {
	_, err := tx.Exec("DELETE FROM activity_alerts WHERE kind='groupHookFailure' AND space_id=0 AND detail=?", key)
	return err
}

func logGroupResult(tx *sql.Tx, key string, space int64, e groupEvent, res webhookResult, duration int64, attempt int) error {
	if _, err := tx.Exec("INSERT INTO group_delivery_log(key,space_id,event,kind,status,duration,attempt) VALUES(?,?,?,?,?,?,?)", key, space, e.ID, e.Kind, res.status, duration, attempt); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_delivery_log WHERE key=?1 AND space_id=?2 AND id<=(SELECT id FROM group_delivery_log
 WHERE key=?1 AND space_id=?2 ORDER BY id DESC LIMIT 1 OFFSET 100)`, key, space); err != nil {
		return err
	}
	if space == 0 {
		_, err := tx.Exec("UPDATE group_hooks SET result=?,updated=unixepoch() WHERE key=?", res.status, key)
		return err
	}
	if err := groupFailureNotice(tx, key, space, res.status); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE group_subscriptions SET result=?,updated=unixepoch() WHERE key=? AND space_id=?", res.status, key, space)
	return err
}
