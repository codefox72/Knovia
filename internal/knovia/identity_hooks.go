package knovia

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The provider instance and the originating mutation identify one event.
// Keep both internal. Only the display name belongs in the member's inbox.
const identityNoticeSchema = `
CREATE UNIQUE INDEX IF NOT EXISTS identity_notice_event ON activity_alerts(user_id,kind,detail,request_id)
 WHERE kind IN ('identityLinked','identityUnlinked','providerDisabled','providerFailure');
-- No backfill. An active account does not establish who received its mail.
CREATE TABLE IF NOT EXISTS verified_mailboxes(
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 email TEXT NOT NULL
);
-- The first proof must never release legacy deliveries, including held mail.
-- Re-verifying the same address leaves legitimate pending retries intact.
CREATE TRIGGER IF NOT EXISTS identity_mailbox_verified AFTER INSERT ON verified_mailboxes BEGIN
 DELETE FROM notification_email_events WHERE user_id=NEW.user_id
 AND kind IN ('identityLinked','identityUnlinked','providerDisabled');
END;
CREATE TRIGGER IF NOT EXISTS identity_mailbox_changed AFTER UPDATE OF email ON users
 WHEN NEW.email COLLATE BINARY <> OLD.email BEGIN
 DELETE FROM verified_mailboxes WHERE user_id=NEW.id;
 DELETE FROM notification_email_events WHERE user_id=NEW.id
 AND kind IN ('identityLinked','identityUnlinked','providerDisabled');
END;
-- Security events are mandatory outbox kinds. They are never exposed or
-- updated by the preference API. queue_activity checks mailbox eligibility.
CREATE TRIGGER IF NOT EXISTS identity_security_mail BEFORE INSERT ON activity_alerts
 WHEN NEW.kind IN ('identityLinked','identityUnlinked','providerDisabled') BEGIN
 INSERT INTO notification_email_events(user_id,kind) VALUES(NEW.user_id,NEW.kind)
 ON CONFLICT DO NOTHING;
END;
CREATE TRIGGER IF NOT EXISTS identity_cancel_mail AFTER INSERT ON suspended_users BEGIN
 DELETE FROM notification_email_events WHERE user_id=NEW.user_id
 AND kind IN ('identityLinked','identityUnlinked','providerDisabled');
END;
CREATE TABLE IF NOT EXISTS identity_provider_failures(
 instance TEXT PRIMARY KEY REFERENCES identity_providers(instance) ON DELETE CASCADE,
 failed_at INTEGER NOT NULL, repeated INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS identity_health_reset AFTER UPDATE OF revision ON identity_providers BEGIN
 DELETE FROM identity_provider_failures WHERE instance=NEW.instance;
END;
CREATE TRIGGER IF NOT EXISTS identity_health_resolved AFTER DELETE ON identity_provider_failures BEGIN
 DELETE FROM activity_alerts WHERE kind='providerFailure' AND detail=OLD.instance;
END;
`

func identitySecurityNotice(kind string) bool {
	return kind == "identityLinked" || kind == "identityUnlinked" || kind == "providerDisabled"
}

// The caller owns the transaction. A link or unlink is a security event even
// when the person who performed the operation is also its only recipient.
func identityNotice(tx *sql.Tx, userID int64, kind, providerKey, providerName string) error {
	if !identitySecurityNotice(kind) {
		return errors.New("invalid identity notice")
	}
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,kind,title,detail,request_id)
 SELECT ?1,?2,?3,p.instance,CASE ?2
  WHEN 'identityLinked' THEN (SELECT id FROM identity_links WHERE user_id=?1 AND provider=p.id)
  WHEN 'identityUnlinked' THEN (SELECT revision FROM identity_unlinks WHERE user_id=?1 AND provider=p.id)
  ELSE p.revision END
 FROM identity_providers p WHERE p.instance=?4
 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=?1)
 ON CONFLICT DO NOTHING`, userID, kind, providerName, providerKey)
	return err
}

// Two consecutive failures within ten minutes open an incident. Subsequent
// failures can reach newly appointed admins without resetting anyone's read
// status. A successful exchange or a provider revision closes the incident.
func identityProviderHealth(tx *sql.Tx, key, name string, healthy bool) error {
	if healthy {
		_, err := tx.Exec("DELETE FROM identity_provider_failures WHERE instance=?", key)
		return err
	}
	var repeated bool
	if err := tx.QueryRow(`INSERT INTO identity_provider_failures(instance,failed_at) VALUES(?,unixepoch())
 ON CONFLICT(instance) DO UPDATE SET repeated=failed_at>=unixepoch()-600,failed_at=unixepoch()
 RETURNING repeated`, key).Scan(&repeated); err != nil || !repeated {
		return err
	}
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,kind,title,detail)
 SELECT id,'providerFailure',?,? FROM users WHERE admin=1
 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id)
 ON CONFLICT DO NOTHING`, name, key)
	return err
}

func (lang language) identityMail(base string, a notification) (string, string) {
	title := map[string]string{
		"identityLinked":   "已绑定 %s 账号",
		"identityUnlinked": "已解除 %s 绑定",
		"providerDisabled": "%s 登录已停用",
	}[a.Kind]
	name := strings.Join(strings.Fields(a.Title), " ")
	title = fmt.Sprintf(lang.text(title), name)
	when := time.Unix(a.Created, 0).UTC().Format("2006-01-02 15:04:05 MST")
	body := title + "\r\n" + when + "\r\n\r\n"
	if a.Kind == "providerDisabled" {
		body += lang.text("请使用本地邮箱和密码登录。如需重置密码，请打开以下链接。") + "\r\n" + base + "?forgot=1\r\n\r\n"
	} else {
		body += lang.text("如非本人操作，请立即修改密码并联系工作区管理员。") + "\r\n\r\n"
	}
	body += lang.text("查看登录方式") + "\r\n" + base + "?settings=identities\r\n"
	return "Knovia · " + title, body
}
