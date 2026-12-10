package knovia

import (
	"database/sql"
	"errors"
	"net/http"
)

type userPreferences struct {
	Theme     string `json:"theme"`
	FullWidth bool   `json:"fullWidth"`
	EditMode  bool   `json:"editMode"`
	Toolbar   bool   `json:"toolbar"`
}

func (s *Server) accountPreferences(w http.ResponseWriter, r *http.Request, user User) error {
	var preferences userPreferences
	err := s.db.QueryRowContext(r.Context(), "SELECT theme,full_width,edit_mode,toolbar FROM account_preferences WHERE user_id=?", user.ID).
		Scan(&preferences.Theme, &preferences.FullWidth, &preferences.EditMode, &preferences.Toolbar)
	if errors.Is(err, sql.ErrNoRows) {
		write(w, http.StatusOK, nil)
		return nil
	}
	if err != nil {
		return err
	}
	write(w, http.StatusOK, preferences)
	return nil
}

func (s *Server) saveAccountPreferences(w http.ResponseWriter, r *http.Request, user User) error {
	var preferences userPreferences
	if err := read(w, r, &preferences); err != nil {
		return err
	}
	switch preferences.Theme {
	case "light", "dark", "system":
	default:
		return problem{400, "请选择有效的主题"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO account_preferences VALUES(?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET theme=excluded.theme,full_width=excluded.full_width,
		edit_mode=excluded.edit_mode,toolbar=excluded.toolbar`, user.ID, preferences.Theme,
		preferences.FullWidth, preferences.EditMode, preferences.Toolbar)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, preferences)
	return nil
}
