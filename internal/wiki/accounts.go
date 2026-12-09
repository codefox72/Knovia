package wiki

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionDuration = 30 * 24 * time.Hour

const activeSessionQuery = ` FROM users u JOIN sessions t ON t.user_id=u.id
	WHERE t.token=? AND t.expires>unixepoch()
	AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=u.id)`

func validPasswordLength(password string) bool {
	return len(password) >= 10 && len(password) <= 72
}

func hashAccountPassword(password string) ([]byte, error) {
	if !validPasswordLength(password) {
		return nil, problem{400, "请输入 10–72 字节的新密码"}
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func (s *Server) writeSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name: "wiki_session", Value: value, Path: s.basePath + "/", MaxAge: int(sessionDuration.Seconds()),
		HttpOnly: true, Secure: s.secureCookie || r.TLS != nil, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) loginCookie(w http.ResponseWriter, r *http.Request, id int64, verifiedHash []byte) error {
	value, err := token()
	if err != nil {
		return err
	}
	// Check the verified password again when inserting the session in case the account changed during bcrypt.
	result, err := s.db.ExecContext(r.Context(), `INSERT INTO sessions(token,user_id,expires)
		SELECT ?,u.id,? FROM users u WHERE u.id=? AND u.password=?
		AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=u.id)`,
		digest(value), time.Now().Add(sessionDuration).Unix(), id, verifiedHash)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return problem{401, "邮箱或密码错误"}
	}
	s.writeSessionCookie(w, r, value)
	return nil
}

// Recheck the caller's session inside account mutations, after any password hashing.
func verifyAccountSession(tx *sql.Tx, r *http.Request, id int64, requireAdmin bool) error {
	cookie, err := r.Cookie("wiki_session")
	if err != nil {
		return problem{401, "请先登录"}
	}
	var admin bool
	err = tx.QueryRowContext(r.Context(), "SELECT u.admin"+activeSessionQuery+" AND u.id=?", digest(cookie.Value), id).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{401, "请先登录"}
	}
	if err != nil {
		return err
	}
	if requireAdmin && !admin {
		return problem{403, "需要管理员权限"}
	}
	return nil
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, user User) error {
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var currentHash []byte
	if err := s.db.QueryRowContext(ctx, "SELECT password FROM users WHERE id=?", user.ID).Scan(&currentHash); err != nil {
		return err
	}
	if len(in.CurrentPassword) > 72 || bcrypt.CompareHashAndPassword(currentHash, []byte(in.CurrentPassword)) != nil {
		return problem{400, "当前密码错误"}
	}
	nextHash, err := hashAccountPassword(in.NewPassword)
	if err != nil {
		return err
	}
	value, err := token()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE users SET password=? WHERE id=? AND password=?", nextHash, user.ID, currentHash)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return problem{409, "密码已更改，请重新登录"}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", user.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token,user_id,expires) VALUES(?,?,?)",
		digest(value), user.ID, time.Now().Add(sessionDuration).Unix()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.writeSessionCookie(w, r, value)
	write(w, 200, nil)
	return nil
}

func (s *Server) changeMemberAccount(r *http.Request, actor, member int64, password string, suspended *bool) error {
	if member <= 0 {
		return problem{400, "请选择成员"}
	}
	var hash []byte
	var err error
	if suspended == nil {
		hash, err = hashAccountPassword(password)
		if err != nil {
			return err
		}
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var activeAdmin bool
	if err := tx.QueryRowContext(ctx, `SELECT u.admin AND su.user_id IS NULL FROM users u
		LEFT JOIN suspended_users su ON su.user_id=u.id WHERE u.id=?`, member).Scan(&activeAdmin); err != nil {
		return err
	}
	switch {
	case suspended == nil:
		_, err = tx.ExecContext(ctx, "UPDATE users SET password=? WHERE id=?", hash, member)
	case *suspended:
		if activeAdmin {
			var otherAdmin bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u
				WHERE u.admin=1 AND u.id<>? AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=u.id))`,
				member).Scan(&otherAdmin); err != nil {
				return err
			}
			if !otherAdmin {
				return problem{409, "无法停用最后一位启用的管理员"}
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO suspended_users(user_id) VALUES(?)", member)
	default:
		_, err = tx.ExecContext(ctx, "DELETE FROM suspended_users WHERE user_id=?", member)
	}
	if err != nil {
		return err
	}
	if suspended == nil || *suspended {
		if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", member); err != nil {
			return err
		}
	}
	return tx.Commit()
}
