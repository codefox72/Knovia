package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionDuration       = 30 * 24 * time.Hour
	sessionCookieName     = "knovia_session"
	previousSessionCookie = "wiki_session"
)

func readSessionCookie(r *http.Request) (*http.Cookie, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if errors.Is(err, http.ErrNoCookie) {
		return r.Cookie(previousSessionCookie)
	}
	return cookie, err
}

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
		Name: sessionCookieName, Value: value, Path: s.basePath + "/", MaxAge: int(sessionDuration.Seconds()),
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
	cookie, err := readSessionCookie(r)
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
	ok, err := s.auth.matches(currentHash, in.CurrentPassword)
	if err != nil {
		return err
	}
	if !ok {
		return problem{400, "当前密码错误"}
	}
	nextHash, err := s.auth.hash(in.NewPassword)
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
	if _, err = tx.ExecContext(ctx, "DELETE FROM account_links WHERE user_id=?", user.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", user.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token,user_id,expires) VALUES(?,?,?)",
		digest(value), user.ID, time.Now().Add(sessionDuration).Unix()); err != nil {
		return err
	}
	if err = recordOperation(tx, user.ID, 0, user.ID, "user", "account.password", "credentials"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.auth.reset(user.Email)
	go s.accountNotice(user.Email, "Knovia 密码已修改", "你的账号密码已修改。如非本人操作，请立即联系工作区管理员。")
	s.writeSessionCookie(w, r, value)
	write(w, 200, nil)
	return nil
}

func requireOtherAdmin(tx *sql.Tx, member int64) error {
	var lastAdmin bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND admin=1
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id))
		AND NOT EXISTS(SELECT 1 FROM users WHERE admin=1 AND id<>?
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id))`, member, member).Scan(&lastAdmin)
	if err == nil && lastAdmin {
		return problem{409, "工作区至少需要一位启用的管理员"}
	}
	return err
}

func (s *Server) changeMemberRole(r *http.Request, actor, member int64, role string) (failure error) {
	if role != "member" && role != "admin" {
		return problem{400, "请选择成员或管理员"}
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
	if admin == (role == "admin") {
		return nil
	}
	defer s.auditRejectedChange(r, tx, &failure, actor, 0, member, "user", "account.role", "role")
	if role == "member" {
		if err = requireOtherAdmin(tx, member); err != nil {
			return err
		}
	}
	result, err := tx.Exec("UPDATE users SET admin=? WHERE id=?", role == "admin", member)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		if err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err = refreshAffectedAccess(tx, 0, verificationScope{owner: member}); err != nil {
		return err
	}
	fields := "role:member->admin"
	if admin {
		fields = "role:admin->member"
	}
	if err = recordOperation(tx, actor, 0, member, "user", "account.role", fields); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) changeMemberStatus(r *http.Request, actor, member int64, suspended bool) (failure error) {
	if member <= 0 {
		return problem{400, "请选择成员"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var email string
	var wasSuspended bool
	if err = tx.QueryRow(`SELECT email,EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id)
		FROM users WHERE id=?`, member).Scan(&email, &wasSuspended); err != nil {
		return err
	}
	defer s.auditRejectedChange(r, tx, &failure, actor, 0, member, "user", "account.status", "status")
	var before visitorScopes
	if wasSuspended == suspended {
		return nil
	}
	if suspended {
		if err = requireOtherAdmin(tx, member); err != nil {
			return err
		}
		before, err = (shareAccessChange{user: member}).capture(tx)
		if err != nil {
			return err
		}
		for _, statement := range []string{
			"INSERT OR IGNORE INTO suspended_users(user_id) VALUES(?)",
			"DELETE FROM sessions WHERE user_id=?",
			"DELETE FROM account_links WHERE user_id=?",
		} {
			if _, err = tx.Exec(statement, member); err != nil {
				return err
			}
		}
	} else if _, err = tx.Exec("DELETE FROM suspended_users WHERE user_id=?", member); err != nil {
		return err
	}
	if suspended {
		if _, err = tx.Exec("DELETE FROM space_requests WHERE user_id=? OR actor=?", member, member); err != nil {
			return err
		}
		if err = revokeChangedShares(tx, 0, before); err != nil {
			return err
		}
	}
	if err = refreshAffectedAccess(tx, 0, verificationScope{owner: member, includeManaged: true}); err != nil {
		return err
	}
	fields := "status:active->suspended"
	if !suspended {
		fields = "status:suspended->active"
	}
	if err = recordOperation(tx, actor, 0, member, "user", "account.status", fields); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if suspended {
		go s.accountNotice(email, "Knovia 账号已停用", "你的账号已停用，当前无法登录。如有疑问，请联系工作区管理员。")
	}
	return nil
}
