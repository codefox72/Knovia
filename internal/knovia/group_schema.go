package knovia

// Seed revision numbers independently for new credentials. An old approval
// dialog must never target a replacement endpoint with the same alias.
const groupSchema = `
CREATE TABLE IF NOT EXISTS group_hooks(
 key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL,
 revision INTEGER NOT NULL DEFAULT (abs(random()%4503599627370496)+1),
 enabled INTEGER NOT NULL DEFAULT 0, tested INTEGER NOT NULL DEFAULT 0, kinds TEXT NOT NULL DEFAULT '[]',
 result TEXT NOT NULL DEFAULT '', updated INTEGER NOT NULL DEFAULT 0, cooldown INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS group_refusals(
 key TEXT PRIMARY KEY REFERENCES group_hooks ON DELETE CASCADE
);
CREATE TRIGGER IF NOT EXISTS group_clear_admin_alert AFTER DELETE ON group_hooks BEGIN
 DELETE FROM activity_alerts WHERE kind='groupHookFailure' AND space_id=0 AND detail=OLD.key;
END;
CREATE TABLE IF NOT EXISTS group_subscriptions(
 id INTEGER PRIMARY KEY AUTOINCREMENT,key TEXT NOT NULL REFERENCES group_hooks ON DELETE CASCADE,
 space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 revision INTEGER NOT NULL DEFAULT (abs(random()%4503599627370496)+1),
 enabled INTEGER NOT NULL DEFAULT 0, retest INTEGER NOT NULL DEFAULT 0, authorizer INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '',
 roots TEXT NOT NULL DEFAULT '[]', kinds TEXT NOT NULL DEFAULT '[]',
 language TEXT NOT NULL DEFAULT 'zh-CN', template TEXT NOT NULL DEFAULT 'standard', retries INTEGER NOT NULL DEFAULT 3,
 result TEXT NOT NULL DEFAULT '', updated INTEGER NOT NULL DEFAULT 0, UNIQUE(key,space_id)
);
CREATE INDEX IF NOT EXISTS group_space ON group_subscriptions(space_id,enabled);
CREATE TABLE IF NOT EXISTS group_delivery_log(
 id INTEGER PRIMARY KEY AUTOINCREMENT,key TEXT NOT NULL REFERENCES group_hooks ON DELETE CASCADE,space_id INTEGER NOT NULL,
 event TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, duration INTEGER NOT NULL, attempt INTEGER NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch())
);
CREATE INDEX IF NOT EXISTS group_delivery_scope ON group_delivery_log(key,space_id,id);
`

// Scope is evaluated both when the business transaction records the event
// and when the worker claims it. Only current space managers can authorize.
const groupActive = `
CREATE TABLE IF NOT EXISTS group_outbox(
 id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT NOT NULL REFERENCES group_hooks ON DELETE CASCADE,
 subscription INTEGER NOT NULL REFERENCES group_subscriptions ON DELETE CASCADE, revision INTEGER NOT NULL,
 event TEXT NOT NULL,kind TEXT NOT NULL, page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 created INTEGER NOT NULL DEFAULT(unixepoch()),due INTEGER NOT NULL DEFAULT(unixepoch()),
 attempts INTEGER NOT NULL DEFAULT 0,failed INTEGER NOT NULL DEFAULT 0,
 UNIQUE(key,event)
);
CREATE INDEX IF NOT EXISTS group_due ON group_outbox(key,failed,due);
CREATE INDEX IF NOT EXISTS group_page ON group_outbox(page_id);
CREATE INDEX IF NOT EXISTS group_source ON group_outbox(subscription,failed);
DROP INDEX IF EXISTS group_save;
CREATE VIEW IF NOT EXISTS group_active AS
 SELECT c.*,h.kinds AS approved,h.revision AS approval FROM group_subscriptions c
 JOIN group_hooks h USING(key)
 JOIN active_managers m ON m.space_id=c.space_id AND m.user_id=c.authorizer
 JOIN active_spaces s ON s.id=c.space_id
 WHERE h.tested AND h.enabled AND c.enabled AND NOT c.retest AND NOT EXISTS
 (SELECT 1 FROM space_bans b WHERE b.user_id=c.authorizer AND b.space_id=c.space_id);
CREATE VIEW IF NOT EXISTS group_ready AS
 SELECT o.*,c.space_id,c.approval,c.authorizer,c.language,c.template,c.retries
 FROM group_outbox o JOIN group_active c ON c.id=o.subscription AND c.key=o.key AND c.revision=o.revision
 JOIN pages p ON p.id=o.page_id AND p.space_id=c.space_id AND p.deleted=0
 WHERE o.kind IN (SELECT value FROM json_each(c.kinds)) AND o.kind IN(SELECT value FROM json_each(c.approved))
 AND ` + groupInScope + `;
CREATE TRIGGER IF NOT EXISTS group_edit AFTER UPDATE OF revision ON group_subscriptions BEGIN
 DELETE FROM group_outbox WHERE subscription=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS group_drop AFTER DELETE ON group_subscriptions BEGIN
 DELETE FROM activity_alerts WHERE kind='groupHookFailure' AND request_id=OLD.id;
 DELETE FROM group_delivery_log WHERE key=OLD.key AND space_id=OLD.space_id;
END;
CREATE TRIGGER IF NOT EXISTS group_demote AFTER DELETE ON space_administrators BEGIN
 UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE authorizer=OLD.user_id AND space_id=OLD.space_id;
END;
CREATE TRIGGER IF NOT EXISTS group_leave AFTER DELETE ON space_memberships BEGIN
 UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE authorizer=OLD.user_id AND space_id=OLD.space_id;
END;
CREATE TRIGGER IF NOT EXISTS group_suspend AFTER INSERT ON suspended_users BEGIN
 UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE authorizer=NEW.user_id;
END;
CREATE TRIGGER IF NOT EXISTS group_ban AFTER INSERT ON space_bans BEGIN
 UPDATE group_subscriptions SET enabled=0,revision=revision+1 WHERE authorizer=NEW.user_id AND space_id=NEW.space_id;
END;
CREATE TRIGGER IF NOT EXISTS group_trashed AFTER INSERT ON space_trash BEGIN
 DELETE FROM group_subscriptions WHERE space_id=NEW.space_id;
END;
CREATE TRIGGER IF NOT EXISTS group_remove_page AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM group_outbox WHERE page_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS group_move_page AFTER UPDATE OF parent_id,space_id ON pages
 WHEN (NEW.parent_id IS NOT OLD.parent_id OR NEW.space_id<>OLD.space_id) AND EXISTS(SELECT 1 FROM group_outbox) BEGIN
 DELETE FROM group_outbox WHERE page_id IN (WITH RECURSIVE branch(id) AS
 (SELECT OLD.id UNION SELECT p.id FROM pages p JOIN branch ON p.parent_id=branch.id) SELECT id FROM branch)
 AND NOT EXISTS(SELECT 1 FROM group_ready WHERE id=group_outbox.id);
END;
`
const groupInScope = `(c.roots='[]' OR EXISTS(
 WITH RECURSIVE path(id,parent_id) AS (SELECT p.id,p.parent_id
 UNION ALL SELECT a.id,a.parent_id FROM pages a JOIN path ON a.id=path.parent_id
 WHERE a.space_id=c.space_id AND a.deleted=0)
 SELECT 1 FROM path WHERE id IN(SELECT value FROM json_each(c.roots))))`
