CREATE TABLE IF NOT EXISTS backup_identity(singleton INTEGER PRIMARY KEY CHECK(singleton=1), site TEXT NOT NULL);
INSERT INTO backup_identity SELECT 1,lower(hex(randomblob(16))) WHERE NOT EXISTS(SELECT 1 FROM backup_identity);
CREATE TABLE IF NOT EXISTS restore_generation(singleton INTEGER PRIMARY KEY CHECK(singleton=1), generation TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT NOT NULL, password BLOB NOT NULL, admin INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS sessions(token TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS groups(id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS group_users(group_id INTEGER REFERENCES groups(id) ON DELETE CASCADE, user_id INTEGER REFERENCES users(id) ON DELETE CASCADE, PRIMARY KEY(group_id,user_id));
CREATE TABLE IF NOT EXISTS spaces(id INTEGER PRIMARY KEY, name TEXT NOT NULL, default_role TEXT NOT NULL DEFAULT 'view' CHECK(default_role IN ('view','edit','none') OR default_role GLOB 'set:[0-9]*'));
CREATE TABLE IF NOT EXISTS space_trash(
 space_id INTEGER PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE,
 expires_at INTEGER NOT NULL DEFAULT (unixepoch() + 30 * 86400)
);
CREATE INDEX IF NOT EXISTS space_trash_expiry ON space_trash(expires_at);
CREATE VIEW IF NOT EXISTS active_spaces AS SELECT * FROM spaces WHERE id NOT IN (SELECT space_id FROM space_trash);
CREATE TABLE IF NOT EXISTS space_administrators(space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,PRIMARY KEY(space_id,user_id));
CREATE INDEX IF NOT EXISTS space_administrators_user ON space_administrators(user_id,space_id);
CREATE TABLE IF NOT EXISTS space_deletion_requests(id INTEGER PRIMARY KEY AUTOINCREMENT,space_id INTEGER NOT NULL UNIQUE REFERENCES spaces(id) ON DELETE CASCADE,requested_by INTEGER NOT NULL REFERENCES users(id),requested_at INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE TABLE IF NOT EXISTS space_number(singleton INTEGER PRIMARY KEY CHECK(singleton=1), latest INTEGER NOT NULL);
INSERT OR IGNORE INTO space_number(singleton,latest) VALUES(1,0);
UPDATE space_number SET latest=max(latest,(SELECT coalesce(max(id),0) FROM spaces)) WHERE singleton=1;
CREATE TRIGGER IF NOT EXISTS track_space_number AFTER INSERT ON spaces BEGIN
 UPDATE space_number SET latest=max(latest,new.id) WHERE singleton=1;
END;
CREATE TABLE IF NOT EXISTS pages(id INTEGER PRIMARY KEY, space_id INTEGER NOT NULL REFERENCES spaces(id), parent_id INTEGER REFERENCES pages(id), title TEXT NOT NULL, sort INTEGER NOT NULL DEFAULT 0, deleted INTEGER NOT NULL DEFAULT 0, public INTEGER NOT NULL DEFAULT 0, descendants INTEGER NOT NULL DEFAULT 0, indexable INTEGER NOT NULL DEFAULT 0, tags TEXT NOT NULL DEFAULT '', html TEXT NOT NULL DEFAULT '', body TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 0, epoch INTEGER NOT NULL DEFAULT 0, updated INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE INDEX IF NOT EXISTS live_pages_by_space ON pages(space_id,id) WHERE deleted=0;
CREATE INDEX IF NOT EXISTS pages_space_parent ON pages(space_id,parent_id,sort);
CREATE TABLE IF NOT EXISTS history(id INTEGER PRIMARY KEY,page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, author_id INTEGER NOT NULL REFERENCES users(id), title TEXT NOT NULL, html TEXT NOT NULL, body TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE INDEX IF NOT EXISTS history_page ON history(page_id,id DESC);
CREATE TABLE IF NOT EXISTS comments(id INTEGER PRIMARY KEY,page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id), reply_to INTEGER REFERENCES comments(id) ON DELETE CASCADE, quote TEXT NOT NULL DEFAULT '', body TEXT NOT NULL,resolved INTEGER NOT NULL DEFAULT 0,created INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE INDEX IF NOT EXISTS comments_page ON comments(page_id);
CREATE TABLE IF NOT EXISTS comment_anchors(comment_id INTEGER PRIMARY KEY REFERENCES comments(id) ON DELETE CASCADE, anchor TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files(id TEXT PRIMARY KEY,page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,name TEXT NOT NULL,mime TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS cursors(page_id INTEGER REFERENCES pages(id) ON DELETE CASCADE, user_id INTEGER REFERENCES users(id) ON DELETE CASCADE, anchor TEXT NOT NULL, epoch INTEGER NOT NULL, expires INTEGER NOT NULL, PRIMARY KEY(page_id,user_id));
CREATE TABLE IF NOT EXISTS mentions(page_id INTEGER REFERENCES pages(id) ON DELETE CASCADE, user_id INTEGER REFERENCES users(id) ON DELETE CASCADE, PRIMARY KEY(page_id,user_id));
CREATE TABLE IF NOT EXISTS notifications(id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, actor_id INTEGER NOT NULL REFERENCES users(id), seen INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE INDEX IF NOT EXISTS notifications_user ON notifications(user_id,seen,id DESC);
CREATE TABLE IF NOT EXISTS page_documents(page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE, version TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS history_documents(history_id INTEGER PRIMARY KEY REFERENCES history(id) ON DELETE CASCADE, version TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS capture_history_document AFTER INSERT ON history BEGIN
 INSERT INTO history_documents(history_id,version) SELECT new.id,version FROM page_documents WHERE page_id=new.page_id;
END;
CREATE TABLE IF NOT EXISTS page_number(singleton INTEGER PRIMARY KEY CHECK(singleton=1), latest INTEGER NOT NULL);
INSERT OR IGNORE INTO page_number(singleton,latest) VALUES(1,0);
UPDATE page_number SET latest=max(latest,(SELECT coalesce(max(id),0) FROM pages)) WHERE singleton=1;
CREATE TABLE IF NOT EXISTS retained_files(id TEXT PRIMARY KEY,space_id INTEGER NOT NULL REFERENCES spaces(id),name TEXT NOT NULL,mime TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS detached_files(id TEXT PRIMARY KEY,name TEXT NOT NULL,mime TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS deleted_space_files(kind TEXT NOT NULL CHECK(kind IN ('document','upload')), id TEXT NOT NULL, PRIMARY KEY(kind,id));
CREATE TABLE IF NOT EXISTS page_favorites(user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,page_id INTEGER REFERENCES pages(id) ON DELETE CASCADE,PRIMARY KEY(user_id,page_id));
CREATE TABLE IF NOT EXISTS page_trash(
 page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
 expires_at INTEGER NOT NULL DEFAULT (unixepoch() + 30 * 86400)
);
CREATE INDEX IF NOT EXISTS page_trash_expiry ON page_trash(expires_at);
-- Legacy trash has no reliable deletion time. Grant a full period once on upgrade.
INSERT OR IGNORE INTO page_trash(page_id) SELECT id FROM pages WHERE deleted=1;
CREATE TRIGGER IF NOT EXISTS start_page_retention AFTER UPDATE OF deleted ON pages
 WHEN NEW.deleted=1 AND OLD.deleted=0 BEGIN
 INSERT INTO page_trash(page_id) VALUES(NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS import_page_retention AFTER INSERT ON pages WHEN NEW.deleted=1 BEGIN
 INSERT INTO page_trash(page_id) VALUES(NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS end_page_retention AFTER UPDATE OF deleted ON pages
 WHEN NEW.deleted=0 AND OLD.deleted=1 BEGIN
 DELETE FROM page_trash WHERE page_id=NEW.id;
END;
CREATE TABLE IF NOT EXISTS trash_paths(page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,path TEXT NOT NULL);
WITH RECURSIVE paths(id,path) AS (
 SELECT p.id,s.name || ' / ' || p.title FROM pages p JOIN spaces s ON s.id=p.space_id
 WHERE p.parent_id IS NULL AND p.space_id IN (
  SELECT DISTINCT space_id FROM pages WHERE deleted=1 AND id NOT IN (SELECT page_id FROM trash_paths)
 )
 UNION ALL SELECT p.id,paths.path || ' / ' || p.title FROM paths JOIN pages p ON p.parent_id=paths.id
)
INSERT OR IGNORE INTO trash_paths SELECT paths.id,paths.path FROM paths JOIN pages p ON p.id=paths.id WHERE p.deleted=1;
CREATE TABLE IF NOT EXISTS suspended_users(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS smtp_settings(singleton INTEGER PRIMARY KEY CHECK(singleton=1),host TEXT NOT NULL DEFAULT '',port INTEGER NOT NULL DEFAULT 587,security TEXT NOT NULL DEFAULT 'starttls',username TEXT NOT NULL DEFAULT '',password TEXT NOT NULL DEFAULT '',sender TEXT NOT NULL DEFAULT '',base_url TEXT NOT NULL DEFAULT '',signup_enabled INTEGER NOT NULL DEFAULT 0);
INSERT OR IGNORE INTO smtp_settings(singleton) VALUES(1);
CREATE TABLE IF NOT EXISTS signup_requests(id INTEGER PRIMARY KEY,email TEXT NOT NULL COLLATE NOCASE,token TEXT UNIQUE,issued INTEGER NOT NULL,expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS signup_requests_email ON signup_requests(email,issued);
CREATE INDEX IF NOT EXISTS signup_requests_issued ON signup_requests(issued);
CREATE TABLE IF NOT EXISTS signup_codes(request_id INTEGER PRIMARY KEY REFERENCES signup_requests(id) ON DELETE CASCADE,code_digest TEXT NOT NULL,attempts INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS history_settings(singleton INTEGER PRIMARY KEY CHECK(singleton=1),interval_minutes INTEGER NOT NULL CHECK(interval_minutes BETWEEN 1 AND 1440));
INSERT OR IGNORE INTO history_settings VALUES(1,10);
CREATE TABLE IF NOT EXISTS history_pending(page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,author_id INTEGER NOT NULL REFERENCES users(id),first_edit INTEGER NOT NULL,last_edit INTEGER NOT NULL,complete INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS history_pending_editors(page_id INTEGER REFERENCES history_pending(page_id) ON DELETE CASCADE,user_id INTEGER REFERENCES users(id),PRIMARY KEY(page_id,user_id));
CREATE TABLE IF NOT EXISTS history_attribution(history_id INTEGER PRIMARY KEY REFERENCES history(id) ON DELETE CASCADE,complete INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS history_editors(history_id INTEGER REFERENCES history(id) ON DELETE CASCADE,user_id INTEGER REFERENCES users(id),PRIMARY KEY(history_id,user_id));
CREATE TABLE IF NOT EXISTS page_restrictions(page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS page_default_permissions(page_id INTEGER PRIMARY KEY REFERENCES page_restrictions(page_id) ON DELETE CASCADE,role TEXT NOT NULL CHECK(role IN ('view','edit','none') OR role GLOB 'set:[0-9]*'));
CREATE TABLE IF NOT EXISTS page_user_grants(page_id INTEGER NOT NULL REFERENCES page_restrictions(page_id) ON DELETE CASCADE,user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,role TEXT NOT NULL CHECK(role IN ('view','edit','none') OR role GLOB 'set:[0-9]*'),PRIMARY KEY(page_id,user_id));
CREATE TABLE IF NOT EXISTS page_group_grants(page_id INTEGER NOT NULL REFERENCES page_restrictions(page_id) ON DELETE CASCADE,group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,role TEXT NOT NULL CHECK(role IN ('view','edit','none') OR role GLOB 'set:[0-9]*'),PRIMARY KEY(page_id,group_id));
CREATE TABLE IF NOT EXISTS member_invitations (
  id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE COLLATE NOCASE, token TEXT NOT NULL UNIQUE,
  admin INTEGER NOT NULL, expires INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS invitation_groups (
  invitation_id INTEGER NOT NULL REFERENCES member_invitations(id) ON DELETE CASCADE,
  group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE, PRIMARY KEY(invitation_id,group_id)
);
CREATE TABLE IF NOT EXISTS account_links (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose TEXT NOT NULL CHECK(purpose IN ('reset','email')), email TEXT NOT NULL COLLATE NOCASE,
  token TEXT NOT NULL UNIQUE, expires INTEGER NOT NULL, PRIMARY KEY(user_id,purpose)
);
CREATE TABLE IF NOT EXISTS workspace_language (
  singleton INTEGER PRIMARY KEY CHECK(singleton=1),
  language TEXT NOT NULL CHECK(language IN ('zh-CN','zh-TW','en'))
);
INSERT OR IGNORE INTO workspace_language VALUES(1,'en');
CREATE TABLE IF NOT EXISTS account_languages (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  language TEXT NOT NULL CHECK(language IN ('zh-CN','zh-TW','en'))
);
CREATE TABLE IF NOT EXISTS account_preferences (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  theme TEXT NOT NULL, full_width INTEGER NOT NULL, edit_mode INTEGER NOT NULL, toolbar INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS account_reading_preferences (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  outline INTEGER NOT NULL DEFAULT 0, link_previews INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS account_details (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  job_title TEXT NOT NULL DEFAULT '', bio TEXT NOT NULL DEFAULT '', avatar BLOB, avatar_type TEXT
);
CREATE TABLE IF NOT EXISTS workspace_settings (
  singleton INTEGER PRIMARY KEY CHECK(singleton=1),
  members_can_create_spaces INTEGER NOT NULL DEFAULT 1 CHECK(members_can_create_spaces IN (0,1))
);
INSERT OR IGNORE INTO workspace_settings(singleton) VALUES(1);
CREATE TABLE IF NOT EXISTS space_creation_overrides (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  allowed INTEGER NOT NULL CHECK(allowed IN (0,1))
);
CREATE VIEW IF NOT EXISTS space_creation_access AS
  SELECT u.id AS user_id, ws.members_can_create_spaces AS global_allowed,
    CASE WHEN u.admin THEN 'admin' WHEN o.allowed IS NULL THEN 'inherit'
      WHEN o.allowed THEN 'allow' ELSE 'deny' END AS policy,
    u.admin OR coalesce(o.allowed,ws.members_can_create_spaces) AS allowed
  FROM users u JOIN workspace_settings ws ON ws.singleton=1
  LEFT JOIN space_creation_overrides o ON o.user_id=u.id;
CREATE TABLE IF NOT EXISTS signup_allowed_domains (
  domain TEXT NOT NULL PRIMARY KEY COLLATE NOCASE
);
CREATE TABLE IF NOT EXISTS page_creation (
  page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
  creator_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS page_updates (
  page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
  user_id INTEGER REFERENCES users(id) ON DELETE SET NULL
);
CREATE TABLE IF NOT EXISTS space_deletion_notifications (
  request_id INTEGER NOT NULL REFERENCES space_deletion_requests(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  seen INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(request_id,user_id)
);
CREATE INDEX IF NOT EXISTS space_deletion_notifications_user ON space_deletion_notifications(user_id,seen);
CREATE INDEX IF NOT EXISTS notifications_user_seen ON notifications(user_id,seen);
CREATE TABLE IF NOT EXISTS notification_email_preferences (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  mentions INTEGER NOT NULL DEFAULT 0,
  space_deletions INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS document_attachment_versions(
 page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, version TEXT NOT NULL,
 PRIMARY KEY(page_id,version)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS document_attachment_refs(
 page_id INTEGER NOT NULL, version TEXT NOT NULL, file_id TEXT NOT NULL,
 PRIMARY KEY(page_id,version,file_id),
 FOREIGN KEY(page_id,version) REFERENCES document_attachment_versions(page_id,version) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS document_attachment_by_file ON document_attachment_refs(file_id,page_id,version);
CREATE TRIGGER IF NOT EXISTS forget_obsolete_attachment_version AFTER UPDATE OF version ON page_documents
WHEN OLD.version<>NEW.version BEGIN
 DELETE FROM document_attachment_versions WHERE page_id=OLD.page_id AND version=OLD.version AND NOT EXISTS(
  SELECT 1 FROM history h JOIN history_documents d ON d.history_id=h.id WHERE h.page_id=OLD.page_id AND d.version=OLD.version
 );
END;

CREATE TABLE IF NOT EXISTS space_profiles(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 visibility TEXT NOT NULL DEFAULT 'private' CHECK(visibility IN ('private','open','approval')),
 introduction TEXT NOT NULL DEFAULT '',
 sharing INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS space_defaults AFTER INSERT ON spaces BEGIN
 INSERT INTO space_profiles(space_id) VALUES(new.id);
END;
CREATE TABLE IF NOT EXISTS space_memberships(space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,PRIMARY KEY(space_id,user_id));
CREATE TABLE IF NOT EXISTS space_visits(
 space_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
 visits INTEGER NOT NULL, last_visit INTEGER NOT NULL,
 PRIMARY KEY(space_id,user_id),
 FOREIGN KEY(space_id,user_id) REFERENCES space_memberships(space_id,user_id) ON DELETE CASCADE
);
CREATE VIEW IF NOT EXISTS active_managers AS SELECT a.* FROM space_administrators a
 JOIN space_memberships m USING(space_id,user_id)
 WHERE NOT EXISTS(SELECT 1 FROM suspended_users s WHERE s.user_id=a.user_id);
CREATE TABLE IF NOT EXISTS space_requests(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 actor INTEGER NOT NULL REFERENCES users,
 kind TEXT NOT NULL CHECK(kind IN ('invite','apply','manager')),
 note TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL DEFAULT (unixepoch()),
 UNIQUE(space_id,user_id)
);
CREATE TABLE IF NOT EXISTS space_bans(space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,PRIMARY KEY(space_id,user_id));
CREATE TABLE IF NOT EXISTS permission_sets(
 id INTEGER PRIMARY KEY AUTOINCREMENT,space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 name TEXT NOT NULL,description TEXT NOT NULL,abilities TEXT NOT NULL, UNIQUE(space_id,name)
);
CREATE TABLE IF NOT EXISTS space_events(
 id INTEGER PRIMARY KEY AUTOINCREMENT,space_id INTEGER NOT NULL,actor INTEGER NOT NULL,
 subject INTEGER NOT NULL,action TEXT NOT NULL,detail TEXT NOT NULL DEFAULT '',created INTEGER NOT NULL DEFAULT(unixepoch())
);
CREATE INDEX IF NOT EXISTS space_events_space ON space_events(space_id,id);
CREATE TABLE IF NOT EXISTS space_retention(singleton INTEGER PRIMARY KEY CHECK(singleton=1),immediate INTEGER NOT NULL DEFAULT 0);
INSERT OR IGNORE INTO space_retention VALUES(1,0);
CREATE TABLE IF NOT EXISTS space_trash_info(space_id INTEGER PRIMARY KEY REFERENCES space_trash(space_id) ON DELETE CASCADE,
 actor INTEGER NOT NULL,created INTEGER NOT NULL DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS trash_batches(page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE,root INTEGER NOT NULL,actor INTEGER NOT NULL,created INTEGER NOT NULL DEFAULT(unixepoch()));

-- The host supplies one destination. Only its fingerprint and policy
-- revisions survive a restart. Budgets span destination and policy changes.
CREATE TABLE IF NOT EXISTS answer_model_state(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), fingerprint TEXT NOT NULL,
 revision TEXT NOT NULL, tested INTEGER NOT NULL DEFAULT 0, supports_tokens INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS external_answer_policy(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), fingerprint TEXT NOT NULL,
 revision TEXT NOT NULL, allowed INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS external_answer_spaces(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 revision TEXT NOT NULL, authorizer INTEGER REFERENCES users ON DELETE SET NULL
);
-- One active model (local or external), one explicit grant per space.
CREATE VIEW IF NOT EXISTS enabled_answer_spaces AS
 SELECT a.space_id,a.revision FROM external_answer_spaces a
 JOIN active_managers m ON m.space_id=a.space_id AND m.user_id=a.authorizer
 JOIN answer_model_state s ON s.singleton=1 AND s.tested=1
 WHERE NOT EXISTS(SELECT 1 FROM external_answer_policy WHERE allowed=0);
CREATE TRIGGER IF NOT EXISTS external_answer_trash AFTER INSERT ON space_trash BEGIN
 UPDATE external_answer_spaces SET authorizer=NULL,revision=lower(hex(randomblob(16))) WHERE space_id=new.space_id;
END;
CREATE TRIGGER IF NOT EXISTS external_answer_manager AFTER DELETE ON space_administrators BEGIN
 UPDATE external_answer_spaces SET authorizer=NULL,revision=lower(hex(randomblob(16))) WHERE space_id=old.space_id AND authorizer=old.user_id;
END;
CREATE TRIGGER IF NOT EXISTS external_answer_leave AFTER DELETE ON space_memberships BEGIN
 UPDATE external_answer_spaces SET authorizer=NULL,revision=lower(hex(randomblob(16))) WHERE space_id=old.space_id AND authorizer=old.user_id;
END;
CREATE TRIGGER IF NOT EXISTS external_answer_suspend AFTER INSERT ON suspended_users BEGIN
 UPDATE external_answer_spaces SET authorizer=NULL,revision=lower(hex(randomblob(16))) WHERE authorizer=new.user_id;
END;
CREATE TRIGGER IF NOT EXISTS external_answer_ban AFTER INSERT ON space_bans BEGIN
 UPDATE external_answer_spaces SET authorizer=NULL,revision=lower(hex(randomblob(16))) WHERE space_id=new.space_id AND authorizer=new.user_id;
END;
CREATE TABLE IF NOT EXISTS answer_default_limits(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), calls INTEGER NOT NULL DEFAULT 0,
 tokens INTEGER NOT NULL DEFAULT 0, revision TEXT NOT NULL
);
INSERT OR IGNORE INTO answer_default_limits(singleton,revision) VALUES(1,lower(hex(randomblob(16))));
CREATE TABLE IF NOT EXISTS answer_space_limits(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 calls INTEGER NOT NULL, tokens INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS answer_space_usage(
 day TEXT NOT NULL, space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 calls INTEGER NOT NULL DEFAULT 0, tokens INTEGER NOT NULL DEFAULT 0,
 reported INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(day,space_id)
);
CREATE VIEW IF NOT EXISTS answer_space_meters AS
 SELECT s.id AS space_id,s.name,l.space_id IS NULL AS inherited,coalesce(l.calls,d.calls) AS calls,
 coalesce(l.tokens,d.tokens) AS tokens,coalesce(u.calls,0) AS used_calls,coalesce(u.tokens,0) AS used_tokens,
 coalesce(u.reported,0) AS reported,coalesce(m.supports_tokens,0) AS supports_tokens
 FROM active_spaces s CROSS JOIN answer_default_limits d
 LEFT JOIN answer_model_state m ON m.singleton=1
 LEFT JOIN answer_space_limits l ON l.space_id=s.id
 LEFT JOIN answer_space_usage u ON u.space_id=s.id AND u.day=date('now');
-- A member's own limits and counters survive leaving and rejoining the space.
CREATE TABLE IF NOT EXISTS answer_member_defaults(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 calls INTEGER NOT NULL DEFAULT 0, tokens INTEGER NOT NULL DEFAULT 0, revision TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS answer_member_limits(
 space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 calls INTEGER NOT NULL, tokens INTEGER NOT NULL, disabled INTEGER NOT NULL, PRIMARY KEY(space_id,user_id)
);
CREATE TABLE IF NOT EXISTS answer_member_usage(
 day TEXT NOT NULL, space_id INTEGER NOT NULL REFERENCES spaces ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE, calls INTEGER NOT NULL DEFAULT 0,
 tokens INTEGER NOT NULL DEFAULT 0, reported INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(day,space_id,user_id)
);
CREATE VIEW IF NOT EXISTS answer_member_meters AS
 SELECT m.space_id,m.user_id,l.user_id IS NULL AS inherited,coalesce(l.disabled,0) AS disabled,
 coalesce(l.calls,d.calls,0) AS calls,coalesce(l.tokens,d.tokens,0) AS tokens,
 coalesce(u.calls,0) AS used_calls,coalesce(u.tokens,0) AS used_tokens,coalesce(u.reported,0) AS reported
 FROM space_memberships m
 LEFT JOIN answer_member_defaults d ON d.space_id=m.space_id
 LEFT JOIN answer_member_limits l ON l.space_id=m.space_id AND l.user_id=m.user_id
 LEFT JOIN answer_member_usage u ON u.space_id=m.space_id AND u.user_id=m.user_id AND u.day=date('now');
CREATE TABLE IF NOT EXISTS answer_token_usage(
 day TEXT NOT NULL,external INTEGER NOT NULL,calls INTEGER NOT NULL,
 reported INTEGER NOT NULL,detailed INTEGER NOT NULL,input INTEGER NOT NULL,
 output INTEGER NOT NULL,total INTEGER NOT NULL,PRIMARY KEY(day,external)
);
CREATE TABLE IF NOT EXISTS external_answer_usage(
 day TEXT PRIMARY KEY, calls INTEGER NOT NULL
);

-- Personal questions have independent consent and sequence numbers per user.
CREATE TABLE IF NOT EXISTS answer_preferences(
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 enabled INTEGER NOT NULL DEFAULT 0,
 generation INTEGER NOT NULL DEFAULT 1,
 latest INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS answer_history(
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 id INTEGER NOT NULL,
 created INTEGER NOT NULL DEFAULT (unixepoch()),
 snapshot BLOB NOT NULL CHECK(length(snapshot)<=16384),
 PRIMARY KEY(user_id,id)
);
