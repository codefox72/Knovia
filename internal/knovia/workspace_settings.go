package knovia

import "net/http"

func (s *Server) spaceCreationSettings(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	type settings struct {
		Enabled bool `json:"membersCanCreateSpaces"`
	}
	var result settings
	if r.Method == http.MethodGet {
		if err := s.db.QueryRowContext(r.Context(), "SELECT members_can_create_spaces FROM workspace_settings WHERE singleton=1").Scan(&result.Enabled); err != nil {
			return err
		}
		write(w, http.StatusOK, result)
		return nil
	}

	var input struct {
		Enabled *bool `json:"membersCanCreateSpaces"`
	}
	if err := read(w, r, &input); err != nil {
		return err
	}
	if input.Enabled == nil {
		return problem{400, "请选择是否允许所有用户创建空间"}
	}
	if err := s.changeWorkspaceSetting(r, user.ID, "settings.spaceCreation", "membersCanCreateSpaces", "UPDATE workspace_settings SET members_can_create_spaces=?1 WHERE singleton=1 AND members_can_create_spaces<>?1", *input.Enabled); err != nil {
		return err
	}
	write(w, http.StatusOK, settings{Enabled: *input.Enabled})
	return nil
}

// Each statement uses a difference predicate. Repeating the same setting
// must not create another event or expose its value.
func (s *Server) changeWorkspaceSetting(r *http.Request, actor int64, action, field, statement string, value any) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	result, err := tx.Exec(statement, value)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err = recordAuditAction(tx, actor, 0, action, field); err != nil {
		return err
	}
	return tx.Commit()
}

// A missing override follows the current workspace setting, including later changes.
func (s *Server) changeMemberSpaceCreation(r *http.Request, actor, member int64, policy string) error {
	if member <= 0 || (policy != "inherit" && policy != "allow" && policy != "deny") {
		return problem{400, "请选择成员和有效的空间创建权限"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var admin bool
	var old string
	if err = tx.QueryRow("SELECT admin,coalesce((SELECT CASE WHEN allowed THEN 'allow' ELSE 'deny' END FROM space_creation_overrides WHERE user_id=users.id),'inherit') FROM users WHERE id=?", member).Scan(&admin, &old); err != nil {
		return err
	}
	if admin {
		return problem{400, "工作区管理员始终可以创建空间"}
	}
	if old == policy {
		return nil
	}
	if err = recordOperation(tx, actor, 0, member, "user", "account.spaceCreation", "spaceCreation:"+old+"->"+policy); err != nil {
		return err
	}
	if policy == "inherit" {
		_, err = tx.Exec("DELETE FROM space_creation_overrides WHERE user_id=?", member)
	} else {
		_, err = tx.Exec(`INSERT INTO space_creation_overrides(user_id,allowed) VALUES(?,?)
			ON CONFLICT(user_id) DO UPDATE SET allowed=excluded.allowed`, member, policy == "allow")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
