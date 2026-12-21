package knovia

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
)

func upgradeSignupApproval(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var upgraded bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('workspace_settings') WHERE name='signup_approval_required')").Scan(&upgraded); err != nil {
		return err
	}
	if !upgraded {
		if _, err = tx.Exec(`ALTER TABLE workspace_settings ADD COLUMN signup_approval_required
			INTEGER NOT NULL DEFAULT 1 CHECK(signup_approval_required IN (0,1))`); err != nil {
			return err
		}
	}
	// A pending request has no user ID, memberships or sessions until approved.
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS pending_signups (
		id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE COLLATE NOCASE,
		name TEXT NOT NULL, password BLOB NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch())
	)`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) reviewSignup(r *http.Request, actor, requestID int64, approve bool) (failure error) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var email string
	err = tx.QueryRow("SELECT email FROM pending_signups WHERE id=?", requestID).Scan(&email)
	stale := problem{409, "注册申请已处理或已失效，请刷新成员列表"}
	if errors.Is(err, sql.ErrNoRows) {
		return stale
	}
	if err != nil {
		return err
	}
	action, fields := "signup.decline", "request"
	if approve {
		action = "signup.approve"
	}
	defer s.auditRejectedChange(r, tx, &failure, actor, 0, requestID, "signup", action, "request")
	if approve {
		if err = checkSignupDomain(tx, email); errors.Is(err, errSignupDomain) {
			return problem{409, "该邮箱域名已不在允许注册的范围内。请先调整注册设置，或拒绝此申请。"}
		} else if err != nil {
			return err
		}
		var user int64
		err = tx.QueryRow(`INSERT INTO users(email,name,password)
			SELECT email,name,password FROM pending_signups p WHERE p.id=?
			AND NOT EXISTS(SELECT 1 FROM member_invitations i WHERE i.email=p.email AND i.expires>unixepoch())
			ON CONFLICT(email) DO NOTHING RETURNING id`, requestID).Scan(&user)
		if errors.Is(err, sql.ErrNoRows) {
			return stale
		}
		if err != nil {
			return err
		}
		fields = fmt.Sprintf("user#%d", user)
		// Only a redeemed local verification code or link creates a pending signup.
		if err = recordVerifiedMailbox(tx, user); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM pending_signups WHERE id=?", requestID); err != nil {
		return err
	}
	if err = recordOperation(tx, actor, 0, requestID, "signup", action, fields); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if approve {
		go s.accountNotice(email, "Knovia 注册申请已通过", "你的注册申请已通过。请使用注册时的邮箱和密码登录。")
	} else {
		go s.accountNotice(email, "Knovia 注册申请未通过", "你的注册申请未通过。如有疑问，请联系工作区管理员。")
	}
	return nil
}
