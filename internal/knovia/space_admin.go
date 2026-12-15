package knovia

import (
	"database/sql"
	"net/http"
	"strings"
)

const spacesWithAdministrator = `SELECT s.id,s.name,s.open=1 AS open,` + spaceRoleSQL + ` AS defaultRole,coalesce(a.user_id,0) AS admin_id
	FROM active_spaces s LEFT JOIN space_administrators a ON a.space_id=s.id`

type spaceSettingsChange struct {
	Action, Name, DefaultRole string
	Preview                   string
	Space, User               int64
	Open, Remove, NameOnly    bool
}

func requireSpaceManagement(q reader, user User, space int64) error {
	var manager int64
	err := q.QueryRow(`SELECT coalesce(a.user_id,0) FROM active_spaces s
		LEFT JOIN space_administrators a ON a.space_id=s.id WHERE s.id=?`, space).Scan(&manager)
	if err != nil {
		return err
	}
	if !user.Admin && (user.ID == 0 || manager != user.ID) {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Server) spaceSettings(w http.ResponseWriter, r *http.Request, u User) error {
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
		if err = applySpaceSettingsWithPreview(tx, u, space, change); err != nil {
			return err
		}
	}
	args := []any{space}
	data, err := readSettings(tx, map[string]settingsQuery{
		"spaces": {spacesWithAdministrator + " WHERE s.id=?", args},
		"users": {statement: `SELECT u.id,u.name,su.user_id IS NOT NULL AS suspended
			FROM users u LEFT JOIN suspended_users su ON su.user_id=u.id ORDER BY u.id`},
		"groups":         {statement: "SELECT id,name FROM groups ORDER BY id"},
		"spaceMembers":   {"SELECT space_id,user_id FROM space_memberships WHERE space_id=?", args},
		"spaceDeletions": {spaceDeletionDetails + " WHERE d.space_id=?", args},
	})
	if err != nil {
		return err
	}
	data["members"] = []map[string]any{}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, data)
	return nil
}

func (s *Server) changeWorkspaceSpace(r *http.Request, u User, space int64, change spaceSettingsChange) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	if err = requireSpaceManagement(tx, u, space); err != nil {
		return err
	}
	if change.Action == "spaceAdmin" {
		err = assignSpaceAdministrator(tx, u.ID, space, change.User)
		if err == nil {
			err = refreshBlockedReviews(tx, space)
		}
	} else {
		err = applySpaceSettingsWithPreview(tx, u, space, change)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func assignSpaceAdministrator(tx *sql.Tx, actor, space, user int64) error {
	if user == 0 {
		_, err := tx.Exec("DELETE FROM space_administrators WHERE space_id=?", space)
		return err
	}
	result, err := tx.Exec(`INSERT INTO space_administrators(space_id,user_id)
		SELECT ?,u.id FROM users u WHERE u.id=? AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)
		ON CONFLICT(space_id) DO UPDATE SET user_id=excluded.user_id`, space, user)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return problem{400, "请选择有效且未停用的成员"}
	}
	return addSpaceMember(tx, actor, space, user)
}

func applySpaceSettingsWithPreview(tx *sql.Tx, actor User, space int64, change spaceSettingsChange) error {
	if change.Action == "space" && !change.NameOnly && change.Preview != "" {
		impact, err := spaceDefaultImpact(tx, actor, space, change.DefaultRole, change.Open)
		if err != nil {
			return err
		}
		if err := confirmPermissionImpact(change.Preview, impact); err != nil {
			return err
		}
	}
	if err := applySpaceSettings(tx, actor.ID, space, change); err != nil {
		return err
	}
	if change.NameOnly && change.Action == "space" {
		return nil
	}
	return refreshBlockedReviews(tx, space)
}

func applySpaceSettings(tx *sql.Tx, actor, space int64, change spaceSettingsChange) error {
	switch change.Action {
	case "spaceMember":
		return changeSpaceMember(tx, actor, space, change.User, change.Remove)
	case "space":
		name := strings.TrimSpace(change.Name)
		if name == "" {
			return problem{400, "请输入空间名称"}
		}
		if change.NameOnly {
			_, err := tx.Exec("UPDATE spaces SET name=? WHERE id=?", name, space)
			return err
		}
		code, err := spacePermissionCode(change.DefaultRole, change.Open)
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE spaces SET name=?,open=? WHERE id=?", name, code, space)
		return err
	default:
		return problem{403, "此处仅可修改当前空间设置"}
	}
}
