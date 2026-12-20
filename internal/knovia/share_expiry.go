package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const shareSettingsChanged = "分享设置已变化，请刷新后重新确认"
const shareExpired = "链接已到期，请重新生成"
const invalidShareExpiry = "请选择有效的分享期限或未来的截止时间"

// Deadlines are absolute Unix seconds. Zero is reserved for permanent links,
// including links created before expiry settings were introduced.
func shareDeadlinePassed(expiresAt int64) bool {
	return expiresAt != 0 && time.Now().Unix() >= expiresAt
}

type shareExpiryChange struct {
	// Distinguish omission by legacy clients from an invalid explicit null.
	ExpiresAt, ExpiresInDays json.RawMessage
	ExpectedExpiresAt        *int64
	ReplaceExpired           bool
}

func (change shareExpiryChange) deadline() (*int64, error) {
	invalid := problem{400, invalidShareExpiry}
	if change.ExpiresInDays != nil {
		var days int64
		if change.ExpiresAt != nil || json.Unmarshal(change.ExpiresInDays, &days) != nil || (days != 1 && days != 7 && days != 30) {
			return nil, invalid
		}
		deadline := time.Now().Unix() + days*86400
		return &deadline, nil
	}
	if change.ExpiresAt == nil {
		return nil, nil
	}
	// The last representable second in a four-digit year. Reject accidental
	// millisecond timestamps instead of silently creating a very long link.
	var at *int64
	if json.Unmarshal(change.ExpiresAt, &at) != nil || at == nil || shareDeadlinePassed(*at) || *at > 253402300799 {
		return nil, invalid
	}
	return at, nil
}

// Edits name the current record. Scope-only clients can omit the deadline
// entirely and keep its stored value. Never extend another author's consent.
func (change *shareChange) checkCurrent(tx *sql.Tx, page, user int64, deadline *int64, policy sharePolicy) (int64, error) {
	var id, previous, generation int64
	var hash []byte
	var saved shareSettings
	err := tx.QueryRow("SELECT id,descendants,indexable,auto_new_children,expires_at,access_generation,password_hash FROM external_shares WHERE page_id=? AND user_id=?", page, user).
		Scan(&id, &saved.Descendants, &saved.Indexable, &saved.AutoNewChildren, &previous, &generation, &hash)
	conflict := problem{409, shareSettingsChanged}
	if errors.Is(err, sql.ErrNoRows) {
		if change.ID != nil || change.Expected != nil || change.ExpectedExpiresAt != nil || change.ReplaceExpired {
			return 0, conflict
		}
		if err := change.checkPassword(0, 0, nil); err != nil {
			return 0, err
		}
		return 0, change.validatePolicy(policy, deadline, 0, nil)
	}
	if err != nil {
		return 0, err
	}
	var fixed bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM fixed_shares WHERE share_id=?)", id).Scan(&fixed); err != nil {
		return 0, err
	}
	if fixed && (change.ID == nil || change.ReplaceExpired || change.Action != "" || len(change.Pages) > 0 || change.Descendants != nil || change.AutoNewChildren != nil || deadline == nil && change.nextHash == nil) {
		return 0, conflict
	}
	if change.ExpectedAbsent || (change.ID != nil && *change.ID != id) ||
		(change.Expected != nil && (change.ID == nil || *change.Expected != saved)) ||
		(change.ExpectedExpiresAt != nil && *change.ExpectedExpiresAt != previous) {
		return 0, conflict
	}
	if err := change.checkPassword(id, generation, hash); err != nil {
		return 0, err
	}
	if err := change.validatePolicy(policy, deadline, previous, hash); err != nil {
		return 0, err
	}
	if change.ReplaceExpired {
		if change.ID == nil || deadline == nil || !shareDeadlinePassed(previous) {
			return 0, conflict
		}
		// Cascading deletes retire the old token, chapter selections, author
		// decisions and invitations together. A later failure rolls it back.
		_, err := tx.Exec("DELETE FROM external_shares WHERE id=?", id)
		return 0, err
	}
	if shareDeadlinePassed(previous) {
		return 0, problem{409, shareExpired}
	}
	if deadline != nil && (change.ID == nil || change.ExpectedExpiresAt == nil) {
		return 0, conflict
	}
	extending := deadline != nil && previous != 0 && (*deadline == 0 || *deadline > previous)
	if (extending || change.PasswordAction == "remove") && (saved.Descendants || fixed) && (change.Descendants == nil || *change.Descendants) {
		var consent bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM share_page_consents WHERE share_id=? AND state IN ('approved','pending'))", id).Scan(&consent); err != nil {
			return 0, err
		}
		if consent {
			if change.PasswordAction == "remove" {
				return 0, problem{409, "移除密码前，请先改为仅当前页面，保存后重新邀请其他作者"}
			}
			return 0, problem{409, "延长期限前，请先改为仅当前页面，保存后重新邀请其他作者"}
		}
	}
	return previous, nil
}

func auditShareChange(tx *sql.Tx, space, actor, id int64, action, fields string) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
        VALUES(?,?,?,'web','share',?,?,'success',?,?)`, rand.Text(), space, actor, id, action, rand.Text(), fields)
	return err
}
