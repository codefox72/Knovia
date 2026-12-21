package knovia

import (
	"database/sql"
	"net/http"
	"strings"
)

const spaceMetadata = `SELECT s.id,s.name,pr.visibility,
 (SELECT group_concat(u.name,', ') FROM active_managers a JOIN users u ON u.id=a.user_id WHERE a.space_id=s.id) AS managers,
 (SELECT count(*) FROM active_managers WHERE space_id=s.id) AS adminCount,
 (SELECT count(*) FROM space_memberships WHERE space_id=s.id) AS memberCount,
 (SELECT count(*) FROM pages WHERE space_id=s.id AND deleted=0) AS pageCount,
 (SELECT count(*) FROM pages WHERE space_id=s.id AND deleted=1) AS trashCount,
 (SELECT count(*) FROM files f JOIN pages p ON p.id=f.page_id WHERE p.space_id=s.id) AS fileCount,
 (SELECT count(*) FROM external_shares WHERE space_id=s.id) AS shareCount,
 (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE space_id=s.id AND kind<>'retired') AS bytes,
 coalesce((SELECT bytes FROM storage_limits WHERE scope='space' AND id=s.id),(SELECT space_bytes FROM storage_settings)) AS quota`
const spacesWithAdministrator = spaceMetadata + ` FROM active_spaces s JOIN space_profiles pr ON s.id=pr.space_id`
const spaceDetails = spaceMetadata + `,s.default_role AS defaultRole,pr.introduction,pr.sharing
 FROM active_spaces s JOIN space_profiles pr ON s.id=pr.space_id`

type spaceSettingsChange struct {
	Action, Name, DefaultRole                   string
	Set, Request                                int64
	Visibility, Introduction, Description, Note string
	Abilities                                   abilities
	Sharing                                     bool
	Preview                                     string
	Space, User                                 int64
	NameOnly                                    bool
}

func requireSpaceManagement(q reader, user User, space int64) error {
	if !canManagePagePermissions(q, user, space) {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Server) spaceSettings(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	space := pageID(r)
	update := r.Method == http.MethodPost
	var change spaceSettingsChange
	if update {
		if err := read(w, r, &change); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if err = requireSpaceManagement(tx, u, space); err != nil {
		return err
	}
	if update {
		if change.Space != 0 && change.Space != space {
			return sql.ErrNoRows
		}
		switch change.Action {
		case "space", "profile", "set", "deleteSet", "approve", "reject", "invite", "cancel", "manager", "remove", "ban", "unban":
			defer s.auditRejectedChange(r, tx, &failure, u.ID, space, space, "space", "space.settings", change.Action)
		}
		if err = applySpaceSettingsWithPreview(tx, u, space, change); err != nil {
			return err
		}
	}
	args := []any{space}
	queries := map[string]settingsQuery{
		"spaces": {spaceDetails + " WHERE s.id=?", args},
		"users": {statement: `SELECT u.id,u.name,su.user_id IS NOT NULL AS suspended
			FROM users u LEFT JOIN suspended_users su ON su.user_id=u.id ORDER BY u.id`},
		"admins":         {"SELECT user_id FROM active_managers WHERE space_id=?", args},
		"requests":       {`SELECT r.id,r.user_id,r.kind,r.note,r.created,u.name FROM space_requests r JOIN users u ON u.id=r.user_id WHERE space_id=? ORDER BY r.id DESC`, args},
		"bans":           {"SELECT user_id FROM space_bans WHERE space_id=?", args},
		"sets":           {setList, args},
		"events":         {`SELECT e.id,e.created,e.actor,u.name,e.action,e.subject,e.detail FROM space_events e LEFT JOIN users u ON u.id=e.actor WHERE e.space_id=? ORDER BY e.id DESC LIMIT 50`, args},
		"spaceMembers":   {"SELECT space_id,user_id FROM space_memberships WHERE space_id=?", args},
		"spaceDeletions": {spaceDeletionDetails + " WHERE d.space_id=?", args},
	}
	if u.Admin {
		queries["retention"] = settingsQuery{statement: "SELECT immediate FROM space_retention"}
	}
	data, err := readSettings(tx, queries)
	if err != nil {
		return err
	}
	policy, err := readSharePolicy(tx, space)
	if err != nil {
		return err
	}
	for _, row := range data["spaces"] {
		row["sharePolicy"] = policy
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, data)
	return nil
}

func assignSpaceAdministrator(tx *sql.Tx, actor, space, user int64) error {
	if user <= 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`DELETE FROM space_administrators WHERE space_id=? AND user_id IN (SELECT user_id FROM suspended_users)`, space); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO space_administrators(space_id,user_id) SELECT ?,id FROM users
 WHERE id=? AND id NOT IN (SELECT user_id FROM suspended_users) AND (SELECT count(*) FROM space_administrators WHERE space_id=?)<2`, space, user, space)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return problem{409, "管理员席位不可用"}
	}
	return addSpaceMember(tx, actor, space, user)
}

func applySpaceSettingsWithPreview(tx *sql.Tx, actor User, space int64, change spaceSettingsChange) error {
	// Participation resolves the affected member from the request before
	// deleting it and refreshes dependents only on a real access change.
	switch change.Action {
	case "approve", "reject", "invite", "cancel", "manager", "remove", "ban", "unban":
		return participation(tx, actor.ID, space, change)
	}
	if settingsNeedsPreview(change) {
		impact, err := settingsImpact(tx, actor, space, change)
		if err != nil {
			return err
		}
		if err = confirmPermissionImpact(change.Preview, impact); err != nil {
			return err
		}
	}
	if change.Action == "space" && !change.NameOnly && change.Preview != "" {
		impact, err := spaceDefaultImpact(tx, actor, space, change.DefaultRole)
		if err != nil {
			return err
		}
		if err := confirmPermissionImpact(change.Preview, impact); err != nil {
			return err
		}
	}
	var before visitorScopes
	if change.Action == "space" && !change.NameOnly || change.Action == "set" && change.Set != 0 || change.Action == "deleteSet" {
		var err error
		before, err = (shareAccessChange{space: space}).capture(tx)
		if err != nil {
			return err
		}
	}
	settings, err := readSpaceAuditSettings(tx, space, change)
	if err != nil {
		return err
	}
	if err := applySpaceSettings(tx, actor.ID, space, change); err != nil {
		return err
	}
	switch change.Action {
	case "space", "profile", "set", "deleteSet":
		if err = settings.record(tx, actor.ID, space, change); err != nil {
			return err
		}
		if err := logSpaceAction(tx, space, actor.ID, change.User, change.Action, change.Name); err != nil {
			return err
		}
	}
	if err := revokeChangedShares(tx, space, before); err != nil {
		return err
	}
	if change.NameOnly && change.Action == "space" || change.Action == "profile" || change.Action == "set" && change.Set == 0 {
		return nil
	}
	return refreshAccessDependents(tx, space)
}

func applySpaceSettings(tx *sql.Tx, actor, space int64, change spaceSettingsChange) error {
	switch change.Action {
	case "profile":
		return updateSpaceProfile(tx, space, change)
	case "set":
		return updateSet(tx, space, change)
	case "deleteSet":
		return deleteSet(tx, space, change.Set)
	case "space":
		name := strings.TrimSpace(change.Name)
		if name == "" {
			return problem{400, "请输入空间名称"}
		}
		if change.NameOnly {
			_, err := tx.Exec("UPDATE spaces SET name=? WHERE id=?", name, space)
			return err
		}
		if !validSpaceRole(tx, space, change.DefaultRole) {
			return problem{400, "无效的授权"}
		}
		_, err := tx.Exec("UPDATE spaces SET name=?,default_role=? WHERE id=?", name, change.DefaultRole, space)
		return err
	default:
		return problem{403, "此处仅可修改当前空间设置"}
	}
}
