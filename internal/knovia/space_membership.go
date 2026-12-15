package knovia

import "database/sql"

func initializeSpaceMemberships(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='space_memberships')").Scan(&exists); err != nil || exists {
		return err
	}
	// Creation and backfill share the permission upgrade transaction. The table
	// marks the upgrade so restarting cannot restore a removed member.
	_, err := tx.Exec(`CREATE TABLE space_memberships (
		space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		PRIMARY KEY(space_id,user_id)
	);
	INSERT OR IGNORE INTO space_memberships
		SELECT s.id,u.id FROM spaces s CROSS JOIN users u WHERE s.open IN (1,2)
		UNION ALL SELECT space_id,user_id FROM space_administrators
		UNION ALL SELECT p.space_id,g.user_id FROM page_user_grants g JOIN pages p ON p.id=g.page_id
			WHERE p.deleted=0 AND g.role IN ('view','edit')
		UNION ALL SELECT p.space_id,gu.user_id FROM page_group_grants g JOIN group_users gu USING(group_id)
			JOIN pages p ON p.id=g.page_id WHERE p.deleted=0 AND g.role IN ('view','edit');`)
	return err
}

func spaceAccess(q reader, user User, space int64) (code int, manages bool, err error) {
	if user.ID == 0 {
		return 0, false, sql.ErrNoRows
	}
	err = q.QueryRow(`SELECT s.open,(? OR coalesce(a.user_id=?,0)) FROM active_spaces s
		LEFT JOIN space_administrators a ON a.space_id=s.id
		WHERE s.id=? AND (? OR EXISTS(SELECT 1 FROM space_memberships m WHERE m.space_id=s.id AND m.user_id=?))`,
		user.Admin, user.ID, space, user.Admin, user.ID).Scan(&code, &manages)
	return
}

func changeSpaceMember(tx *sql.Tx, actor, space, user int64, remove bool) error {
	var allowed bool
	if remove {
		if err := tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM space_administrators WHERE space_id=? AND user_id=?)", space, user).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return problem{409, "请先更换或移除空间管理员"}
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
