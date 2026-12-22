package knovia

import "database/sql"

// Page-linked activity always resolves the current title and permission at read time.
// Title is only a fallback for events such as an approved space deletion.
type activityAlert struct {
	User, Actor, Page, Space, Request, Draft int64
	Kind, Title, Detail                      string
}

func addActivity(tx *sql.Tx, a activityAlert) error {
	if a.User == 0 || a.User == a.Actor {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,actor_id,page_id,space_id,request_id,draft_id,kind,title,detail)
        SELECT ?,nullif(?,0),nullif(?,0),?,?,?,?,?,?
        WHERE NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=?)`,
		a.User, a.Actor, a.Page, a.Space, a.Request, a.Draft, a.Kind, a.Title, a.Detail, a.User)
	return err
}

const activitySchema = `
CREATE TABLE IF NOT EXISTS activity_alerts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    actor_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    page_id INTEGER REFERENCES pages(id) ON DELETE CASCADE,
    space_id INTEGER NOT NULL DEFAULT 0, request_id INTEGER NOT NULL DEFAULT 0,
    draft_id INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
    seen INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS activity_by_user ON activity_alerts(user_id,seen,created DESC);
CREATE INDEX IF NOT EXISTS activity_by_page ON activity_alerts(page_id);
CREATE INDEX IF NOT EXISTS activity_by_request ON activity_alerts(kind,request_id);
CREATE TRIGGER IF NOT EXISTS pending_signup_submitted AFTER INSERT ON pending_signups BEGIN
    INSERT INTO activity_alerts(user_id,kind,request_id,title,detail)
        SELECT id,'signupApproval',NEW.id,NEW.name,NEW.email FROM users
        WHERE admin=1 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id);
END;
CREATE TRIGGER IF NOT EXISTS pending_signup_resolved AFTER DELETE ON pending_signups BEGIN
    DELETE FROM activity_alerts WHERE kind='signupApproval' AND request_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS membership_notice_removed AFTER DELETE ON space_memberships BEGIN
    DELETE FROM activity_alerts WHERE kind='spaceMember' AND user_id=OLD.user_id AND space_id=OLD.space_id;
END;
`

// An outbox entry contains only an event reference. The send worker loads
// current titles, recipients, permissions and decisions after commit.
const deliverySchema = `
CREATE TABLE IF NOT EXISTS notification_channel_settings (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    mail_enabled INTEGER NOT NULL DEFAULT 1,
    direct_draft TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS notification_email_events (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    PRIMARY KEY(user_id,kind)
);
CREATE TABLE IF NOT EXISTS notification_outbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, kind TEXT NOT NULL, alert_id INTEGER NOT NULL,
    due INTEGER NOT NULL DEFAULT(unixepoch()), attempts INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY(user_id,kind) REFERENCES notification_email_events(user_id,kind) ON DELETE CASCADE,
    UNIQUE(user_id,kind,alert_id)
);
CREATE TABLE IF NOT EXISTS restored_mail_hold(
    id INTEGER PRIMARY KEY REFERENCES notification_outbox(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS notification_due ON notification_outbox(due);
CREATE TRIGGER IF NOT EXISTS skip_paused_mail BEFORE INSERT ON notification_outbox
 WHEN NEW.kind NOT IN ('identityLinked','identityUnlinked','providerDisabled')
 AND EXISTS(SELECT 1 FROM notification_channel_settings WHERE user_id=NEW.user_id AND NOT mail_enabled)
 BEGIN SELECT RAISE(IGNORE); END;
DROP TRIGGER IF EXISTS queue_activity;
DROP TRIGGER IF EXISTS queue_activity_v2;
CREATE TRIGGER IF NOT EXISTS queue_activity_v3 AFTER INSERT ON activity_alerts BEGIN
    INSERT INTO notification_outbox(user_id,kind,alert_id,due)
        SELECT user_id,kind,NEW.id,unixepoch()+2*(kind='commentReply') FROM notification_email_events
        WHERE user_id=NEW.user_id AND kind=NEW.kind
        AND (kind NOT IN ('identityLinked','identityUnlinked','providerDisabled')
             OR (EXISTS(SELECT 1 FROM smtp_settings WHERE host<>'' AND sender<>'' AND base_url<>'')
                 AND EXISTS(SELECT 1 FROM verified_mailboxes m JOIN users u ON u.id=m.user_id
                            WHERE m.user_id=NEW.user_id AND m.email=u.email)));
END;
CREATE TRIGGER IF NOT EXISTS queue_review AFTER INSERT ON page_review_alerts BEGIN
    INSERT INTO notification_outbox(user_id,kind,alert_id)
        SELECT user_id,kind,NEW.id FROM notification_email_events WHERE user_id=NEW.user_id AND kind=NEW.kind;
END;
CREATE TRIGGER IF NOT EXISTS cancel_review_mail AFTER DELETE ON page_review_alerts BEGIN
    DELETE FROM notification_outbox WHERE user_id=OLD.user_id AND kind=OLD.kind AND alert_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS queue_invite AFTER INSERT ON share_invite_alerts BEGIN
    INSERT INTO notification_outbox(user_id,kind,alert_id)
        SELECT user_id,kind,NEW.id FROM notification_email_events WHERE user_id=NEW.user_id AND kind='shareInvite';
END;
CREATE TRIGGER IF NOT EXISTS queue_digest AFTER INSERT ON page_watch_digests BEGIN
    INSERT INTO notification_outbox(user_id,kind,alert_id,due)
        SELECT user_id,kind,NEW.id,NEW.available_at FROM notification_email_events WHERE user_id=NEW.user_id AND kind='pageWatch';
END;
CREATE TRIGGER IF NOT EXISTS reschedule_digest AFTER UPDATE OF available_at ON page_watch_digests BEGIN
    UPDATE notification_outbox SET due=NEW.available_at WHERE user_id=NEW.user_id AND kind='pageWatch' AND alert_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS cancel_digest_mail AFTER DELETE ON page_watch_digests BEGIN
    DELETE FROM notification_outbox WHERE user_id=OLD.user_id AND kind='pageWatch' AND alert_id=OLD.id;
END;
`
