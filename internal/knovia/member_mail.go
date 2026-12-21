package knovia

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

type invitationDeliveryError struct{ error }

var invalidAccountLink = problem{400, "链接已失效，请重新申请"}

func linkKey(value string) (string, error) {
	if len(value) == 64 {
		if _, err := hex.DecodeString(value); err == nil {
			return digest(value), nil
		}
	}
	return "", invalidAccountLink
}

func (s *Server) accountSMTP(ctx context.Context) (smtpConfig, error) {
	config, err := scanSMTPSettings(s.db.QueryRowContext(ctx, smtpSettingsQuery))
	if err == nil && (config.Host == "" || config.From == "" || config.BaseURL == "") {
		err = problem{400, "请先在工作区设置中配置 SMTP、发件人邮箱和站点地址"}
	}
	return config, err
}

// Account and security notices are independent of collaboration preferences.
func (s *Server) accountNotice(email, subject, message string) {
	ctx := context.Background()
	config, err := s.accountSMTP(ctx)
	if err != nil || !validMailbox(email) {
		return
	}
	lang := s.mailLanguage(email)
	if err = sendSMTPMail(ctx, config, email, lang.text(subject), lang.text(message)+"\r\n\r\n"+config.BaseURL+s.basePath+"/\r\n"); err != nil {
		log.Print("account notice: SMTP delivery failed")
	}
}

func (s *Server) inviteMember(r *http.Request, actor int64, email, role string, groups []int64) error {
	email = strings.TrimSpace(email)
	if !validMailbox(email) || (role != "" && role != "member" && role != "admin") {
		return problem{400, "请选择有效的邮箱和角色"}
	}
	ctx := r.Context()
	value, err := token()
	if err != nil {
		return err
	}
	key := digest(value)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM member_invitations WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO member_invitations(email,token,admin,expires)
		SELECT ?,?,?,unixepoch()+604800 WHERE NOT EXISTS(SELECT 1 FROM users WHERE email=?)
		AND NOT EXISTS(SELECT 1 FROM pending_signups WHERE email=?)
		ON CONFLICT(email) DO NOTHING RETURNING id`, email, key, role == "admin", email, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{409, "此邮箱已有账号、待审批的注册申请或有效邀请"}
	}
	if err != nil {
		return err
	}
	selected := make(map[int64]bool, len(groups))
	for _, group := range groups {
		if selected[group] {
			continue
		}
		selected[group] = true
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO invitation_groups(invitation_id,group_id)
			SELECT ?,id FROM groups WHERE id=?`, id, group)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return problem{400, "请选择有效的用户组"}
		}
	}
	if role == "" {
		role = "member"
	}
	if err = recordOperation(tx, actor, 0, id, "invitation", "invitation.issue", fmt.Sprintf("role:%s,groups:%d", role, len(selected))); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	config, err := s.accountSMTP(ctx)
	if err != nil {
		return invitationDeliveryError{err}
	}
	link := config.BaseURL + s.basePath + "/#invite=" + value
	lang := s.mailLanguage(email)
	if err = sendSMTPMail(ctx, config, email, lang.text("加入 Knovia 的邀请"), lang.text("打开以下链接填写姓名和设置密码。邀请七天内有效。\r\n\r\n")+link+"\r\n"); err != nil {
		return invitationDeliveryError{err}
	}
	return nil
}

func (s *Server) revokeInvitation(r *http.Request, actor, id int64) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	result, err := tx.Exec("DELETE FROM member_invitations WHERE id=?", id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err = recordOperation(tx, actor, 0, id, "invitation", "invitation.revoke", "invitation"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) acceptInvitation(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct{ Token, Name, Password string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	key, err := linkKey(in.Token)
	if err != nil {
		return err
	}
	if err = validateAccountName(in.Name); err != nil {
		return err
	}
	ctx := r.Context()
	var invitation int64
	err = s.db.QueryRowContext(ctx, "SELECT id FROM member_invitations WHERE token=? AND expires>unixepoch()", key).Scan(&invitation)
	if errors.Is(err, sql.ErrNoRows) {
		return invalidAccountLink
	}
	if err != nil {
		return err
	}
	hash, err := s.auth.hash(in.Password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var stillValid bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM member_invitations WHERE id=? AND token=?)", invitation, key).Scan(&stillValid); err != nil {
		return err
	}
	if !stillValid {
		return invalidAccountLink
	}
	user, err := createInvitedAccount(tx, invitation, in.Name, hash)
	if err != nil {
		var conflict problem
		if errors.As(err, &conflict) && conflict.code == 409 {
			return invalidAccountLink
		}
		return err
	}
	if err = recordOperation(tx, user, 0, invitation, "invitation", "invitation.accept", fmt.Sprintf("user#%d", user)); err != nil {
		return err
	}
	if err = recordVerifiedMailbox(tx, user); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusCreated, nil)
	return nil
}

func createInvitedAccount(tx *sql.Tx, invitation int64, name string, hash []byte) (int64, error) {
	var user int64
	err := tx.QueryRow(`INSERT INTO users(email,name,password,admin)
		SELECT email,?,?,admin FROM member_invitations WHERE id=? AND expires>unixepoch()
		ON CONFLICT(email) DO NOTHING RETURNING id`, strings.TrimSpace(name), hash, invitation).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, problem{409, "邀请已失效或账号已创建"}
	}
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec("INSERT INTO group_users SELECT group_id,? FROM invitation_groups WHERE invitation_id=?", user, invitation); err != nil {
		return 0, err
	}
	_, err = tx.Exec("DELETE FROM member_invitations WHERE id=?", invitation)
	return user, err
}

// Call only in the transaction consuming proof sent to the local address.
func recordVerifiedMailbox(tx *sql.Tx, user int64) error {
	_, err := tx.Exec(`INSERT INTO verified_mailboxes(user_id,email)
		SELECT id,email FROM users WHERE id=? ON CONFLICT(user_id) DO NOTHING`, user)
	return err
}

func (s *Server) sendPasswordReset(r *http.Request, email string, admin int64) error {
	ctx := r.Context()
	config, err := s.accountSMTP(ctx)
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
	var user int64
	err = tx.QueryRowContext(ctx, `SELECT id,email FROM users WHERE email=?
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id)`, email).Scan(&user, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if admin != 0 {
		if err = verifyAccountSession(tx, r, admin, true); err != nil {
			return err
		}
	}
	var limited bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM account_links WHERE user_id=? AND purpose='reset' AND expires>unixepoch()+3540)
		OR (SELECT count(*) FROM account_links WHERE purpose='reset' AND expires>unixepoch()+3540)>=30`, user).Scan(&limited); err != nil || limited {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO account_links(user_id,purpose,email,token,expires)
		VALUES(?,'reset',?,?,unixepoch()+3600)
		ON CONFLICT(user_id,purpose) DO UPDATE SET email=excluded.email,token=excluded.token,expires=excluded.expires`,
		user, email, digest(value)); err != nil {
		return err
	}
	if admin != 0 {
		if err = recordOperation(tx, admin, 0, user, "user", "account.resetLink", "credentials"); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	link := config.BaseURL + s.basePath + "/#reset=" + value
	lang := s.mailLanguage(email)
	message := lang.text("请打开以下链接继续，链接一小时内有效。\r\n\r\n") + link + "\r\n"
	go func() {
		if err := sendSMTPMail(context.Background(), config, email, lang.text("重置 Knovia 密码"), message); err != nil {
			log.Print("password reset: SMTP delivery failed")
		}
	}()
	return nil
}

func (s *Server) requestPasswordReset(w http.ResponseWriter, r *http.Request, _ User) error {
	r.Body = maxRequestBody(w, r.Body, 4<<10)
	var in struct{ Email string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	email := strings.TrimSpace(in.Email)
	if !validMailbox(email) {
		return problem{400, "请输入有效的邮箱地址"}
	}
	if err := s.sendPasswordReset(r, email, 0); err != nil {
		var p problem
		if !errors.As(err, &p) {
			return err
		}
	}
	write(w, http.StatusAccepted, nil)
	return nil
}

func (s *Server) redeemPassword(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct{ Token, Password string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	key, err := linkKey(in.Token)
	if err != nil {
		return err
	}
	ctx := r.Context()
	const lookup = `SELECT l.user_id FROM account_links l JOIN users u ON u.id=l.user_id
		WHERE l.token=? AND l.purpose='reset' AND l.expires>unixepoch()
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=l.user_id)
		AND l.email COLLATE BINARY=u.email`
	var user int64
	if err = s.db.QueryRowContext(ctx, lookup, key).Scan(&user); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return invalidAccountLink
		}
		return err
	}
	hash, err := s.auth.hash(in.Password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, lookup, key).Scan(&user); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return invalidAccountLink
		}
		return err
	}
	var email string
	if err = tx.QueryRow("UPDATE users SET password=? WHERE id=? RETURNING email", hash, user).Scan(&email); err != nil {
		return err
	}
	if err = recordVerifiedMailbox(tx, user); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM account_links WHERE user_id=?", user); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", user); err != nil {
		return err
	}
	if err = recordOperation(tx, user, 0, user, "user", "account.reset", "credentials"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.auth.reset(email)
	go s.accountNotice(email, "Knovia 密码已重置", "你的账号密码已重置。如非本人操作，请立即联系工作区管理员。")
	write(w, http.StatusOK, nil)
	return nil
}
