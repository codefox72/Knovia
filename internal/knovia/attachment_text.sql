-- Derived data only. The existing reverse references are durable candidates
-- for both new publications and backfill, including documents saved offline.
CREATE TABLE IF NOT EXISTS attachment_text_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL DEFAULT 1,
 max_mib INTEGER NOT NULL DEFAULT 20 CHECK(max_mib BETWEEN 1 AND 20),
 revision INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO attachment_text_settings(id) VALUES(1);

CREATE TABLE IF NOT EXISTS attachment_text_policy (
 id INTEGER PRIMARY KEY CHECK(id=1), exclusions TEXT NOT NULL
);
INSERT OR IGNORE INTO attachment_text_policy(id,exclusions)
 VALUES(1,'.env
.env.*
*.key
*.pem');

-- Keep the revision even when all local rules have been cleared, so an
-- older editor or a batch discovered under old rules cannot restore them.
CREATE TABLE IF NOT EXISTS attachment_text_space_policy (
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 exclusions TEXT NOT NULL, revision INTEGER NOT NULL
);

-- The retention index also tracks literal strings and remote URLs. Only
-- direct local links in the immutable current document qualify for search.
CREATE TABLE IF NOT EXISTS attachment_text_links (
 page_id INTEGER NOT NULL, version TEXT NOT NULL, file_id TEXT NOT NULL, direct INTEGER NOT NULL,
 PRIMARY KEY(page_id,version,file_id),
 FOREIGN KEY(page_id,version,file_id) REFERENCES document_attachment_refs ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS attachment_text_by_file ON attachment_text_links(file_id,page_id,version) WHERE direct=1;

CREATE VIEW IF NOT EXISTS current_attachment_text AS
 SELECT r.file_id,p.id AS source,f.page_id AS owner,p.space_id
 FROM attachment_text_links r
 JOIN page_documents d USING(page_id,version)
 JOIN pages p ON p.id=d.page_id
 JOIN active_spaces s ON s.id=p.space_id
 JOIN files f ON f.id=r.file_id
 JOIN pages o ON o.id=f.page_id AND o.space_id=p.space_id
 WHERE r.direct=1 AND p.deleted=0 AND o.deleted=0
 AND p.id NOT IN (SELECT page_id FROM page_archives)
 AND o.id NOT IN (SELECT page_id FROM page_archives);

CREATE TABLE IF NOT EXISTS attachment_text_jobs (
 id INTEGER PRIMARY KEY AUTOINCREMENT, file_id TEXT NOT NULL UNIQUE REFERENCES files ON DELETE CASCADE,
 parser INTEGER NOT NULL, digest TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'pending', reason TEXT NOT NULL DEFAULT '',
 attempts INTEGER NOT NULL DEFAULT 0, lease INTEGER NOT NULL DEFAULT 0,
 body TEXT NOT NULL DEFAULT '', marks TEXT NOT NULL DEFAULT '', bytes INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS attachment_text_pending ON attachment_text_jobs(lease,id) WHERE status='pending';

-- Never reference the virtual table from triggers. Offline verification and
-- backup readers run with trusted_schema=OFF. A purged file's former rowid
-- cannot be reused, and the worker reclaims orphaned postings incrementally.
CREATE VIRTUAL TABLE IF NOT EXISTS attachment_text_fts USING fts5(
 value, tokenize='trigram', detail=none, content='', contentless_delete=1
);
