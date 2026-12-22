package knovia

import (
	"database/sql"
	"fmt"
)

// Only registered inbox kinds qualify. Security notices, administrator
// approvals, unscoped deletion reports and new event kinds stay local.
var spaceDirectKinds = []string{
	"mention", "commentReply", "commentResolved", "commentReopened",
	"reviewRequest", "reviewInvite", "reviewBlocked", "reviewResult", "reviewComment", "draftMember",
	"shareInvite", "pageShared", "shareResult", "shareRevoked", "pageWatch",
	"pageVerification", "pageTask", "pageFeedback", "shareExpiry", "pageAccessRequest", "pageAccessResult",
	"memberQuota", "spaceQuota", "spaceMember", "spaceUpdate",
}

var mattermostKinds = append(spaceDirectKinds, "personalQuota")

const mattermostSchema = `
CREATE TABLE IF NOT EXISTS mattermost_connections(
 key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL,
 revision INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 0, tested INTEGER NOT NULL DEFAULT 0,
 personal INTEGER NOT NULL DEFAULT 0,kinds TEXT NOT NULL DEFAULT '[]', result TEXT NOT NULL DEFAULT '',updated INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS mattermost_cooldowns(
 key TEXT PRIMARY KEY REFERENCES mattermost_connections ON DELETE CASCADE, until INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mattermost_members(
 key TEXT REFERENCES mattermost_connections ON DELETE CASCADE, id INTEGER REFERENCES users ON DELETE CASCADE, PRIMARY KEY(key,id)
);
CREATE TABLE IF NOT EXISTS mattermost_groups(
 key TEXT REFERENCES mattermost_connections ON DELETE CASCADE,id INTEGER REFERENCES groups ON DELETE CASCADE,PRIMARY KEY(key,id)
);
CREATE TABLE IF NOT EXISTS mattermost_spaces(
 key TEXT REFERENCES mattermost_connections ON DELETE CASCADE,id INTEGER REFERENCES spaces ON DELETE CASCADE,PRIMARY KEY(key,id)
);
CREATE TABLE IF NOT EXISTS mattermost_bindings(
 user_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE,key TEXT NOT NULL REFERENCES mattermost_connections ON DELETE CASCADE,
 username TEXT NOT NULL,verified_until INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 0,
 kinds TEXT NOT NULL DEFAULT '[]',version TEXT NOT NULL UNIQUE, result TEXT NOT NULL DEFAULT '',updated INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS mattermost_users ON mattermost_bindings(key);
CREATE TABLE IF NOT EXISTS mattermost_checks(
 user_id INTEGER REFERENCES users ON DELETE CASCADE, admin INTEGER, key TEXT NOT NULL REFERENCES mattermost_connections ON DELETE CASCADE,
 revision INTEGER NOT NULL, username TEXT NOT NULL,session TEXT NOT NULL,challenge TEXT NOT NULL,proof TEXT NOT NULL DEFAULT '',
 expires INTEGER NOT NULL,tries INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,admin)
);
CREATE TABLE IF NOT EXISTS mattermost_throttle(id TEXT PRIMARY KEY,expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS mattermost_outbox(
 id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES mattermost_bindings ON DELETE CASCADE,
 key TEXT NOT NULL REFERENCES mattermost_connections ON DELETE CASCADE,revision INTEGER NOT NULL,version TEXT NOT NULL,
 kind TEXT NOT NULL,alert_id INTEGER NOT NULL,space_id INTEGER NOT NULL,page_id INTEGER NOT NULL,
 due INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
 UNIQUE(key,version,user_id,kind,alert_id)
);
CREATE INDEX IF NOT EXISTS mattermost_due ON mattermost_outbox(key,failed,due);
CREATE INDEX IF NOT EXISTS mattermost_source ON mattermost_outbox(user_id,kind,alert_id);
CREATE INDEX IF NOT EXISTS mattermost_space ON mattermost_outbox(space_id);
CREATE INDEX IF NOT EXISTS mattermost_page ON mattermost_outbox(page_id);
CREATE VIEW IF NOT EXISTS mattermost_grants AS
 SELECT key,id AS user_id FROM mattermost_members
 UNION ALL SELECT g.key,u.user_id FROM mattermost_groups g JOIN group_users u ON g.id=u.group_id;
CREATE VIEW IF NOT EXISTS mattermost_active AS
 SELECT b.user_id,b.key,b.username,b.version,b.kinds,c.revision,c.personal,c.kinds AS approved
 FROM mattermost_bindings b JOIN mattermost_connections c USING(key)
 WHERE b.enabled AND b.verified_until>unixepoch() AND c.enabled AND c.tested
 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=b.user_id)
 AND EXISTS(SELECT 1 FROM mattermost_grants WHERE key=b.key AND user_id=b.user_id);
`

const mattermostTriggers = `
CREATE TRIGGER IF NOT EXISTS mattermost_pause AFTER UPDATE ON mattermost_bindings
 WHEN NEW.enabled=0 OR OLD.version<>NEW.version BEGIN
 DELETE FROM mattermost_outbox WHERE user_id=OLD.user_id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_suspend AFTER INSERT ON suspended_users BEGIN
 DELETE FROM mattermost_checks WHERE user_id=NEW.user_id;
 UPDATE mattermost_bindings SET enabled=0,verified_until=0,result='revoked',updated=unixepoch() WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_lost_group AFTER DELETE ON group_users BEGIN
 DELETE FROM mattermost_checks WHERE user_id=OLD.user_id AND admin=0 AND NOT EXISTS
 (SELECT 1 FROM mattermost_grants g WHERE g.user_id=OLD.user_id AND g.key=mattermost_checks.key);
 UPDATE mattermost_bindings SET enabled=0,verified_until=0,result='revoked',updated=unixepoch()
 WHERE user_id=OLD.user_id AND NOT EXISTS(SELECT 1 FROM mattermost_grants g WHERE g.user_id=OLD.user_id AND g.key=mattermost_bindings.key);
END;
CREATE TRIGGER IF NOT EXISTS mattermost_leave AFTER DELETE ON space_memberships BEGIN
 DELETE FROM mattermost_outbox WHERE user_id=OLD.user_id AND space_id=OLD.space_id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_end_invite AFTER DELETE ON space_requests WHEN OLD.kind='invite' BEGIN
 DELETE FROM mattermost_outbox WHERE user_id=OLD.user_id AND space_id=OLD.space_id AND kind='spaceUpdate'
 AND alert_id IN (SELECT id FROM activity_alerts WHERE user_id=OLD.user_id AND space_id=OLD.space_id AND detail='邀请你加入空间');
END;
CREATE TRIGGER IF NOT EXISTS mattermost_trash AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM mattermost_outbox WHERE page_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_trash_space AFTER INSERT ON space_trash BEGIN
 DELETE FROM mattermost_outbox WHERE space_id=NEW.space_id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_reschedule AFTER UPDATE OF available_at ON page_watch_digests BEGIN
 UPDATE mattermost_outbox SET due=max(NEW.available_at,iif(attempts>0,due,0)) WHERE user_id=NEW.user_id AND kind='pageWatch' AND alert_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS mattermost_remove_alert AFTER DELETE ON mattermost_connections BEGIN
 DELETE FROM activity_alerts WHERE kind='mattermostFailure' AND detail=OLD.key;
END;
`

// Enqueue references in the generating transaction. This deliberately has
// no dependency on notification_outbox, SMTP settings, or mail preferences.
func installMattermost(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(mattermostTriggers); err != nil {
		return err
	}
	const space = "(SELECT space_id FROM pages WHERE id=NEW.page_id)"
	for _, src := range []struct{ table, kind, space, page, due string }{
		{"notifications", "'mention'", space, "NEW.page_id", "unixepoch()"},
		{"activity_alerts", "NEW.kind", "coalesce(" + space + ",NEW.space_id)", "coalesce(NEW.page_id,0)", "unixepoch()+2*(NEW.kind='commentReply')"},
		{"page_review_alerts", "NEW.kind", space, "NEW.page_id", "unixepoch()"},
		{"share_invite_alerts", "'shareInvite'", "(SELECT space_id FROM external_shares WHERE id=NEW.share_id)", "0", "unixepoch()"},
		{"page_watch_digests", "'pageWatch'", space, "NEW.page_id", "NEW.available_at"},
	} {
		oldKind := src.kind
		if oldKind == "NEW.kind" {
			oldKind = "OLD.kind"
		}
		_, err = tx.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS mattermost_add_%[1]s AFTER INSERT ON %[1]s BEGIN
 INSERT INTO mattermost_outbox(user_id,key,revision,version,kind,alert_id,space_id,page_id,due)
 SELECT user_id,key,revision,version,%[2]s,NEW.id,%[3]s,%[4]s,%[5]s
 FROM mattermost_active a WHERE user_id=NEW.user_id AND %[2]s IN (SELECT value FROM json_each(a.kinds))
 AND %[2]s IN (SELECT value FROM json_each(a.approved))
 AND ((%[2]s='personalQuota' AND a.personal AND %[3]s=0)
 OR (%[2]s<>'personalQuota' AND EXISTS(SELECT 1 FROM mattermost_spaces WHERE key=a.key AND id=%[3]s)));
 END;
 CREATE TRIGGER IF NOT EXISTS mattermost_remove_%[1]s AFTER DELETE ON %[1]s BEGIN
 DELETE FROM mattermost_outbox WHERE user_id=OLD.user_id AND kind=%[6]s AND alert_id=OLD.id;
 END;`, src.table, src.kind, src.space, src.page, src.due, oldKind))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
