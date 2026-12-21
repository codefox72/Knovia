package knovia

import (
	"database/sql"
	"net/http"
	"strings"
)

func validVisibility(v string) bool { return v == "private" || v == "open" || v == "approval" }

func logSpaceAction(tx *sql.Tx, space, actor, subject int64, action, detail string) error {
	_, err := tx.Exec("INSERT INTO space_events(space_id,actor,subject,action,detail) VALUES(?,?,?,?,?)", space, actor, subject, action, detail)
	return err
}

func (s *Server) spaceDirectory(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	data, err := readSettings(tx, map[string]settingsQuery{
		"available": {`SELECT s.id,s.name,p.visibility,p.introduction,s.default_role AS defaultRole,
 coalesce(x.id,0) AS request,coalesce(x.kind,'') AS kind,coalesce(a.name,'') AS actor, EXISTS(SELECT 1 FROM suspended_users WHERE user_id=a.id) AS suspended
 FROM active_spaces s JOIN space_profiles p ON s.id=p.space_id
 LEFT JOIN space_requests x ON x.space_id=s.id AND x.user_id=?1 LEFT JOIN users a ON a.id=x.actor
 WHERE (p.visibility<>'private' OR x.id IS NOT NULL)
 AND (x.kind='manager' OR NOT EXISTS(SELECT 1 FROM space_memberships WHERE space_id=s.id AND user_id=?1))
 AND NOT EXISTS(SELECT 1 FROM space_bans WHERE space_id=s.id AND user_id=?1)
 AND EXISTS(SELECT 1 FROM active_managers WHERE space_id=s.id)
 ORDER BY (x.kind='apply') DESC,x.id DESC,s.name`, []any{u.ID}},
	})
	if err != nil {
		return err
	}
	write(w, 200, data)
	return nil
}

func (s *Server) participate(w http.ResponseWriter, r *http.Request, u User) error {
	var c spaceSettingsChange
	if err := read(w, r, &c); err != nil {
		return err
	}
	space := pageID(r)
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	switch c.Action {
	case "join", "apply", "leave", "resign", "accept", "decline", "withdraw":
	default:
		return sql.ErrNoRows
	}
	c.User = u.ID
	if err = participation(tx, u.ID, space, c); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func participation(tx *sql.Tx, actor, space int64, c spaceSettingsChange) error {
	var name, visibility string
	var member, manager, banned bool
	var seats int
	user := c.User
	var err error
	var kind string
	if c.Request > 0 {
		var target int64
		if err = tx.QueryRow(`SELECT user_id,kind FROM space_requests WHERE id=? AND space_id=?`, c.Request, space).Scan(&target, &kind); err != nil {
			return err
		}
		if user != 0 && user != target {
			return sql.ErrNoRows
		}
		user = target
	}
	if err = tx.QueryRow(`SELECT s.name,p.visibility,
 EXISTS(SELECT 1 FROM space_memberships WHERE space_id=?1 AND user_id=?2),
 EXISTS(SELECT 1 FROM active_managers WHERE space_id=?1 AND user_id=?2),
 EXISTS(SELECT 1 FROM space_bans WHERE space_id=?1 AND user_id=?2),
 (SELECT count(*) FROM active_managers WHERE space_id=?1)
 FROM active_spaces s JOIN space_profiles p ON p.space_id=s.id JOIN users u ON u.id=?2
 WHERE s.id=?1 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=?2)`, space, user).Scan(&name, &visibility, &member, &manager, &banned, &seats); err != nil {
		return err
	}
	if (banned || seats == 0) && c.Action != "unban" && c.Action != "leave" {
		return sql.ErrNoRows
	}
	note := strings.TrimSpace(c.Note)
	if len([]rune(note)) > 300 {
		return problem{400, "说明不能超过 300 字"}
	}
	var before visitorScopes
	switch c.Action {
	case "leave", "remove", "ban", "resign":
		before, err = (shareAccessChange{space: space, user: user}).capture(tx)
		if err != nil {
			return err
		}
	}
	// The request kind is resolved before its row is consumed. In
	// particular an accepted manager invitation does not add a member.
	logChange := func() error {
		if err := logSpaceAction(tx, space, actor, user, c.Action, ""); err != nil {
			return err
		}
		if c.Action == "unban" && !banned {
			return nil
		}
		action, fields := "space.member."+c.Action, "membership"
		switch {
		case c.Action == "manager":
			action, fields = "space.manager.invite", "invitation"
		case c.Action == "resign":
			action, fields = "space.manager.resign", "role:manager->member"
		case c.Action == "accept" && kind == "manager":
			action, fields = "space.manager.accept", "role:member->manager"
		case kind == "manager" && (c.Action == "decline" || c.Action == "cancel"):
			action, fields = "space.manager."+c.Action, "invitation"
		case c.Action == "join" || c.Action == "accept" || c.Action == "approve":
			action, fields = "space.member.join", "membership:absent->member"
		case c.Action == "remove" || c.Action == "leave":
			fields = "membership:member->absent"
		case c.Action == "ban":
			fields = "membership:member->banned"
		case c.Action == "unban":
			fields = "membership:banned->absent"
		default:
			fields = "request"
		}
		return recordOperation(tx, actor, space, user, "user", action, fields)
	}
	join := false
	switch c.Action {
	case "join":
		if visibility != "open" || member {
			return sql.ErrNoRows
		}
		join = true
	case "invite", "apply", "manager":
		if c.Action == "apply" && visibility != "approval" || member != (c.Action == "manager") || manager {
			return sql.ErrNoRows
		}
		if c.Action == "manager" && seats >= 2 {
			return problem{409, "管理员席位已满"}
		}
		result, e := tx.Exec(`INSERT OR IGNORE INTO space_requests(space_id,user_id,actor,kind,note) VALUES(?,?,?,?,?)`, space, user, actor, c.Action, note)
		if e != nil {
			return e
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return problem{409, "已有待处理的申请或邀请"}
		}
		if c.Action == "apply" {
			_, err = tx.Exec(`INSERT INTO activity_alerts(user_id,actor_id,space_id,kind,title,detail)
    SELECT user_id,?,?,'spaceUpdate',?,'有新的加入申请' FROM active_managers WHERE space_id=?`, actor, space, name, space)
		} else {
			detail := "邀请你加入空间"
			if c.Action == "manager" {
				detail = "邀请你共同管理空间"
			}
			err = addActivity(tx, activityAlert{User: user, Actor: actor, Space: space, Kind: "spaceUpdate", Title: name, Detail: detail})
		}
		if err != nil {
			return err
		}
		return logChange()
	case "approve", "reject", "withdraw", "cancel", "accept", "decline":
		if kind == "" || ((c.Action == "approve" || c.Action == "reject" || c.Action == "withdraw") != (kind == "apply")) {
			return sql.ErrNoRows
		}
		if c.Action == "approve" && visibility != "approval" {
			return sql.ErrNoRows
		}
		if c.Action == "accept" && kind == "manager" {
			if !member || manager || seats != 1 {
				return sql.ErrNoRows
			}
			var byManager bool
			if err = tx.QueryRow("SELECT actor IN (SELECT user_id FROM active_managers WHERE space_id=?) FROM space_requests WHERE id=?", space, c.Request).Scan(&byManager); err != nil || !byManager {
				return sql.ErrNoRows
			}
			err = assignSpaceAdministrator(tx, actor, space, user)
		} else if c.Action == "accept" || c.Action == "approve" {
			join = true
		} else if c.Action == "reject" {
			err = addActivity(tx, activityAlert{User: user, Actor: actor, Space: space, Kind: "spaceUpdate", Title: name, Detail: "加入申请未通过 " + note})
		}
	case "resign":
		if actor != user || !manager || seats < 2 {
			return problem{409, "请先邀请另一位空间管理员"}
		}
		if _, err = tx.Exec("DELETE FROM space_requests WHERE space_id=? AND actor=? AND kind IN ('manager','invite')", space, user); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM space_administrators WHERE space_id=? AND user_id=?", space, user)
	case "leave", "remove", "ban":
		if !member || manager {
			return problem{409, "请先退出空间管理"}
		}
		if err = changeSpaceMember(tx, actor, space, user, true); err != nil {
			return err
		}
		if c.Action == "ban" {
			_, err = tx.Exec("INSERT INTO space_bans VALUES(?,?)", space, user)
		}
	case "unban":
		_, err = tx.Exec("DELETE FROM space_bans WHERE space_id=? AND user_id=?", space, user)
	default:
		return problem{400, "无效的成员操作"}
	}
	if err != nil {
		return err
	}
	if join {
		if member {
			return sql.ErrNoRows
		}
		if err = addSpaceMember(tx, actor, space, user); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM space_requests WHERE space_id=? AND user_id=?", space, user); err != nil {
		return err
	}
	// Creating or closing a request alone cannot change any page rights.
	// Keep the full refresh for manager changes, including handover recipients.
	switch c.Action {
	case "withdraw", "reject", "decline", "cancel":
		return logChange()
	}
	plans := verificationScope{owner: user}
	if c.Action == "resign" || c.Action == "accept" && kind == "manager" {
		plans = verificationScope{}
	}
	if err = refreshAffectedAccess(tx, space, plans); err != nil {
		return err
	}
	if err = revokeChangedShares(tx, space, before); err != nil {
		return err
	}
	return logChange()
}

func revokeInvalidShares(tx *sql.Tx, space int64) error {
	return revokeChangedShares(tx, space, visitorScopes{})
}

func revokeChangedShares(tx *sql.Tx, space int64, before visitorScopes) error {
	rows, err := tx.Query(selectShare+" WHERE (?=0 OR x.space_id=?)", space, space)
	if err != nil {
		return err
	}
	var shares []shareRecord
	for rows.Next() {
		item, e := scanShare(rows)
		if e != nil {
			rows.Close()
			return e
		}
		shares = append(shares, item)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, item := range shares {
		// Expiry alone keeps the record available for explicit replacement.
		ops := item.creatorAbilities(tx)
		if !ops.Has("share") {
			if _, err = tx.Exec("DELETE FROM external_shares WHERE id=?", item.ID); err != nil {
				return err
			}
		} else {
			if err := before.retireNarrowed(tx, item, ops.Has("download")); err != nil {
				return err
			}
			if item.Fixed && !shareDeadlinePassed(item.ExpiresAt) {
				if err := item.trimFixed(tx); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
