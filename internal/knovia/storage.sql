CREATE TABLE IF NOT EXISTS storage_settings (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 workspace_bytes INTEGER NOT NULL DEFAULT 0,
 space_bytes INTEGER NOT NULL DEFAULT 21474836480,
 user_bytes INTEGER NOT NULL DEFAULT 5368709120,
 file_bytes INTEGER NOT NULL DEFAULT 20971520,
 warning_percent INTEGER NOT NULL DEFAULT 80,
 history_days INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO storage_settings(singleton) VALUES(1);
CREATE TABLE IF NOT EXISTS storage_limits (
 scope TEXT NOT NULL CHECK(scope IN ('space','user')), id INTEGER NOT NULL,
 bytes INTEGER NOT NULL CHECK(bytes>=0), PRIMARY KEY(scope,id)
);
-- A document version shared by current and historical pointers has one row.
-- User 0 denotes shared content or an upload with unknown provenance.
CREATE TABLE IF NOT EXISTS storage_objects (
 kind TEXT NOT NULL CHECK(kind IN ('upload','document','retired','reserved','draft','round','avatar')),
 oid TEXT NOT NULL, page_id INTEGER NOT NULL, space_id INTEGER NOT NULL,
 user_id INTEGER NOT NULL, bytes INTEGER NOT NULL CHECK(bytes>=0), PRIMARY KEY(kind,oid)
);
-- Billing ownership can change. Only direct uploads (including draft
-- uploads) establish provenance. Copies, imports and legacy files stay unknown.
CREATE TABLE IF NOT EXISTS file_uploads (
 file_id TEXT PRIMARY KEY, kind TEXT NOT NULL DEFAULT 'upload' CHECK(kind='upload'),
 uploader_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
 uploaded INTEGER NOT NULL DEFAULT (unixepoch()),
 FOREIGN KEY(kind,file_id) REFERENCES storage_objects(kind,oid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS storage_by_page ON storage_objects(page_id);
CREATE INDEX IF NOT EXISTS storage_by_space ON storage_objects(space_id,bytes);
CREATE INDEX IF NOT EXISTS storage_by_user ON storage_objects(user_id,bytes);
CREATE INDEX IF NOT EXISTS attachment_by_version ON document_attachment_versions(version);
CREATE INDEX IF NOT EXISTS history_by_version ON history_documents(version);
-- Keep the global sum cheap on the hot path. SQLite already accounts for
-- avatar and review draft bytes in the database and WAL.
CREATE TABLE IF NOT EXISTS storage_total(singleton INTEGER PRIMARY KEY CHECK(singleton=1), bytes INTEGER NOT NULL);
INSERT OR IGNORE INTO storage_total VALUES(1,0);
CREATE TRIGGER IF NOT EXISTS storage_added AFTER INSERT ON storage_objects
WHEN new.kind IN ('upload','document','retired','reserved') BEGIN
 UPDATE storage_total SET bytes=bytes+new.bytes;
END;
CREATE TRIGGER IF NOT EXISTS storage_resized AFTER UPDATE OF bytes ON storage_objects
WHEN new.kind IN ('upload','document','retired','reserved') BEGIN
 UPDATE storage_total SET bytes=bytes+new.bytes-old.bytes;
END;
CREATE TRIGGER IF NOT EXISTS storage_removed AFTER DELETE ON storage_objects
WHEN old.kind IN ('upload','document','retired','reserved') BEGIN
 UPDATE storage_total SET bytes=bytes-old.bytes;
END;
CREATE TRIGGER IF NOT EXISTS storage_moved AFTER UPDATE OF space_id ON pages WHEN new.space_id<>old.space_id BEGIN
 UPDATE storage_objects SET space_id=new.space_id WHERE page_id=new.id AND kind NOT IN ('reserved','retired');
END;
CREATE TRIGGER IF NOT EXISTS storage_detached AFTER INSERT ON detached_files BEGIN
 UPDATE storage_objects SET space_id=0,page_id=0 WHERE kind='upload' AND oid=new.id;
END;
CREATE TRIGGER IF NOT EXISTS storage_space_deleted AFTER DELETE ON spaces BEGIN
 DELETE FROM storage_limits WHERE scope='space' AND id=old.id;
 UPDATE storage_objects SET space_id=0 WHERE space_id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS storage_user_deleted AFTER DELETE ON users BEGIN
 DELETE FROM storage_limits WHERE scope='user' AND id=old.id;
 UPDATE storage_objects SET user_id=0 WHERE user_id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS storage_file_deleted AFTER DELETE ON deleted_space_files BEGIN
 DELETE FROM storage_objects WHERE old.kind='upload' AND kind='upload' AND oid=old.id;
 DELETE FROM storage_objects WHERE old.kind='document' AND kind IN ('document','retired') AND page_id=CAST(old.id AS INTEGER);
END;
-- When the last reference disappears, keep charging the workspace until
-- physical cleanup succeeds. Both kinds contribute to the same total.
CREATE TRIGGER IF NOT EXISTS storage_replaced AFTER UPDATE OF version ON page_documents
WHEN new.version<>old.version AND NOT EXISTS(SELECT 1 FROM history_documents WHERE version=old.version) BEGIN
 UPDATE storage_objects SET kind='retired',space_id=0 WHERE kind='document' AND oid=old.version;
END;
CREATE TRIGGER IF NOT EXISTS storage_history_removed AFTER DELETE ON history_documents
WHEN NOT EXISTS(SELECT 1 FROM history_documents WHERE version=old.version) BEGIN
 DELETE FROM document_attachment_versions WHERE version=old.version
 AND NOT EXISTS(SELECT 1 FROM page_documents WHERE page_id=document_attachment_versions.page_id AND version=old.version);
 UPDATE storage_objects SET kind='retired',space_id=0 WHERE kind='document' AND oid=old.version
 AND NOT EXISTS(SELECT 1 FROM page_documents WHERE page_id=storage_objects.page_id AND version=old.version);
END;
CREATE TRIGGER IF NOT EXISTS storage_draft_removed AFTER DELETE ON page_review_drafts BEGIN
 DELETE FROM storage_objects WHERE kind='draft' AND oid=CAST(old.id AS TEXT);
END;

CREATE TRIGGER IF NOT EXISTS storage_round_removed AFTER DELETE ON page_review_rounds BEGIN
 DELETE FROM storage_objects WHERE kind='round' AND oid=CAST(old.id AS TEXT);
END;

-- Missing overrides inherit. An explicit zero removes only this particular cap.
CREATE TABLE IF NOT EXISTS storage_member_policy (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), bytes INTEGER NOT NULL CHECK(bytes>=0)
);
INSERT OR IGNORE INTO storage_member_policy VALUES(1,0);
CREATE TABLE IF NOT EXISTS storage_member_defaults (
 space_id INTEGER PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE,
 bytes INTEGER NOT NULL CHECK(bytes>=0)
);
CREATE TABLE IF NOT EXISTS storage_member_limits (
 space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 bytes INTEGER NOT NULL CHECK(bytes>=0), PRIMARY KEY(space_id,user_id)
);
CREATE INDEX IF NOT EXISTS storage_by_member ON storage_objects(space_id,user_id,bytes);
CREATE TABLE IF NOT EXISTS storage_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT, created INTEGER NOT NULL DEFAULT(unixepoch()),
 actor INTEGER NOT NULL, space_id INTEGER NOT NULL, scope TEXT NOT NULL, subject INTEGER NOT NULL,
 previous TEXT NOT NULL, current TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS storage_events_scope ON storage_events(space_id,id);

CREATE INDEX IF NOT EXISTS storage_alerts_recent ON activity_alerts(user_id,space_id,kind,created)
 WHERE kind IN ('personalQuota','spaceQuota','memberQuota');
