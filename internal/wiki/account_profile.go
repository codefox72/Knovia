package wiki

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validateAccountName(value string) error {
	name := strings.TrimSpace(value)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(name, unicode.IsControl) {
		return problem{400, "请输入 1–100 个字符的姓名"}
	}
	return nil
}

func (s *Server) addMember(r *http.Request, actor int64, c credentials) error {
	hash, err := password(c)
	if err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO users(email,name,password) VALUES(?,?,?)",
		strings.TrimSpace(c.Email), strings.TrimSpace(c.Name), hash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) updateAccountProfile(w http.ResponseWriter, r *http.Request, user User) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := validateAccountName(in.Name); err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	user.Name = strings.TrimSpace(in.Name)
	if _, err = tx.ExecContext(ctx, "UPDATE users SET name=? WHERE id=?", user.Name, user.ID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]any{"user": user})
	return nil
}
