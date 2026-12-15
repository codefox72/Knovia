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
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE workspace_settings SET members_can_create_spaces=? WHERE singleton=1", *input.Enabled); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, settings{Enabled: *input.Enabled})
	return nil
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
	if err = tx.QueryRow("SELECT admin FROM users WHERE id=?", member).Scan(&admin); err != nil {
		return err
	}
	if admin {
		return problem{400, "工作区管理员始终可以创建空间"}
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
