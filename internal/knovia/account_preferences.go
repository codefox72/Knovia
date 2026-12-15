package knovia

import (
	"database/sql"
	"errors"
	"net/http"
)

type userPreferences struct {
	Language     *language `json:"language"`
	Theme        string    `json:"theme"`
	FullWidth    bool      `json:"fullWidth"`
	EditMode     bool      `json:"editMode"`
	Toolbar      bool      `json:"toolbar"`
	Outline      *bool     `json:"outline"`
	LinkPreviews *bool     `json:"linkPreviews"`
}

func (s *Server) accountPreferences(w http.ResponseWriter, r *http.Request, user User) error {
	var preferences userPreferences
	err := s.db.QueryRowContext(r.Context(), `SELECT theme,full_width,edit_mode,toolbar,coalesce(outline,0),coalesce(link_previews,0), coalesce(language,'')
		FROM account_preferences LEFT JOIN account_reading_preferences USING(user_id) LEFT JOIN account_languages USING(user_id) WHERE user_id=?`, user.ID).
		Scan(&preferences.Theme, &preferences.FullWidth, &preferences.EditMode, &preferences.Toolbar, &preferences.Outline, &preferences.LinkPreviews, &preferences.Language)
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
	if preferences.Language != nil && *preferences.Language != "" && !preferences.Language.valid() {
		return problem{400, "请选择有效的语言"}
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
	err = tx.QueryRow(`INSERT INTO account_reading_preferences(user_id,outline,link_previews) VALUES(?,coalesce(?,0),coalesce(?,0))
		ON CONFLICT(user_id) DO UPDATE SET outline=coalesce(?,outline),link_previews=coalesce(?,link_previews)
		RETURNING outline,link_previews`, user.ID, preferences.Outline, preferences.LinkPreviews, preferences.Outline, preferences.LinkPreviews).
		Scan(&preferences.Outline, &preferences.LinkPreviews)
	if err != nil {
		return err
	}
	// Omitted by older clients. An empty string explicitly resumes inheritance.
	if preferences.Language == nil {
		err = tx.QueryRow("SELECT coalesce((SELECT language FROM account_languages WHERE user_id=?),'')", user.ID).Scan(&preferences.Language)
	} else if *preferences.Language == "" {
		_, err = tx.Exec("DELETE FROM account_languages WHERE user_id=?", user.ID)
	} else {
		_, err = tx.Exec(`INSERT INTO account_languages(user_id,language) VALUES(?,?)
			ON CONFLICT(user_id) DO UPDATE SET language=excluded.language`, user.ID, preferences.Language)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, preferences)
	return nil
}
