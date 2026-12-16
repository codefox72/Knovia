package knovia

import "database/sql"

func spaceAccess(q reader, user User, space int64) (role string, manages bool, err error) {
	if user.ID == 0 {
		return "", false, sql.ErrNoRows
	}
	err = q.QueryRow(`SELECT s.default_role, EXISTS(SELECT 1 FROM active_managers WHERE space_id=s.id AND user_id=m.user_id)
 FROM active_spaces s JOIN space_memberships m ON m.space_id=s.id AND m.user_id=?
 WHERE s.id=? AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=m.user_id)
 AND NOT EXISTS(SELECT 1 FROM space_bans WHERE space_id=s.id AND user_id=m.user_id)`, user.ID, space).Scan(&role, &manages)
	return
}

func changeSpaceMember(tx *sql.Tx, actor, space, user int64, remove bool) error {
	var allowed bool
	if remove {
		if err := tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM space_administrators WHERE space_id=? AND user_id=?)", space, user).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return problem{409, "请先退出空间管理"}
		}
		_, err := tx.Exec("DELETE FROM space_memberships WHERE space_id=? AND user_id=?", space, user)
		return err
	}
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=?
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id))`, user).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return problem{400, "请选择有效且未停用的工作区成员"}
	}
	return addSpaceMember(tx, actor, space, user)
}

func addSpaceMember(tx *sql.Tx, actor, space, user int64) error {
	result, err := tx.Exec("INSERT OR IGNORE INTO space_memberships VALUES(?,?)", space, user)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	return addActivity(tx, activityAlert{User: user, Actor: actor, Space: space, Kind: "spaceMember"})
}
