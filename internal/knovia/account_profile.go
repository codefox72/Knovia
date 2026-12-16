package knovia

import (
	"bytes"
	"database/sql"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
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

type profileDetails struct {
	JobTitle  string `json:"jobTitle"`
	Bio       string `json:"bio"`
	HasAvatar bool   `json:"hasAvatar"`
}

func (s *Server) accountDetails(w http.ResponseWriter, r *http.Request, user User) error {
	var details profileDetails
	err := s.db.QueryRowContext(r.Context(), "SELECT job_title,bio,avatar IS NOT NULL FROM account_details WHERE user_id=?", user.ID).
		Scan(&details.JobTitle, &details.Bio, &details.HasAvatar)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	write(w, http.StatusOK, details)
	return nil
}

func (s *Server) saveAccountDetails(w http.ResponseWriter, r *http.Request, user User) error {
	var details profileDetails
	if err := read(w, r, &details); err != nil {
		return err
	}
	details.JobTitle = strings.TrimSpace(details.JobTitle)
	details.Bio = strings.TrimSpace(details.Bio)
	if utf8.RuneCountInString(details.JobTitle) > 100 || utf8.RuneCountInString(details.Bio) > 500 {
		return problem{400, "职位最多 100 个字符，简介最多 500 个字符"}
	}
	_, err := s.db.ExecContext(r.Context(), `INSERT INTO account_details(user_id,job_title,bio) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET job_title=excluded.job_title,bio=excluded.bio`, user.ID, details.JobTitle, details.Bio)
	if err != nil {
		return err
	}
	return s.accountDetails(w, r, user)
}

func (s *Server) getAccountAvatar(w http.ResponseWriter, r *http.Request, user User) error {
	data, mime, err := loadAccountAvatar(s.db, user.ID)
	if err != nil {
		return err
	}
	return writeAccountAvatar(w, data, mime)
}

func loadAccountAvatar(q reader, id int64) ([]byte, string, error) {
	var data []byte
	var mime string
	err := q.QueryRow("SELECT avatar,avatar_type FROM account_details WHERE user_id=? AND avatar IS NOT NULL", id).
		Scan(&data, &mime)
	return data, mime, err
}

func writeAccountAvatar(w http.ResponseWriter, data []byte, mime string) error {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err := w.Write(data)
	return err
}

func (s *Server) saveAccountAvatar(w http.ResponseWriter, r *http.Request, user User) error {
	var data []byte
	var mime string
	if r.Method == http.MethodPut {
		var err error
		data, err = io.ReadAll(maxRequestBody(w, r.Body, 1<<20))
		if err != nil {
			return problem{400, "头像文件大小不能超过 1 MB"}
		}
		config, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "jpeg" && format != "png") || config.Width > 1024 || config.Height > 1024 {
			return problem{400, "请选择最长边不超过 1024 像素的 PNG 或 JPEG 图片"}
		}
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			return problem{400, "头像文件已损坏"}
		}
		mime = "image/" + format
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	if err = s.storeInline(tx, "avatar", user.ID, 0, 0, user.ID, int64(len(data))); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO account_details(user_id,avatar,avatar_type) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET avatar=excluded.avatar,avatar_type=excluded.avatar_type`, user.ID, data, mime)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.accountDetails(w, r, user)
}
