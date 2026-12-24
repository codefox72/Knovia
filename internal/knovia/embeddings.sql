-- Approved snapshots are deliberately independent of answer_space grants.
CREATE TABLE IF NOT EXISTS embedding_spaces(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 authorizer INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 revision TEXT NOT NULL, paused INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 0,
 include_files INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS embedding_jobs(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 space_id INTEGER NOT NULL REFERENCES embedding_spaces ON DELETE CASCADE,
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 file TEXT NOT NULL DEFAULT '', owner INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 stamp TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending',
 UNIQUE(page_id,file)
);
CREATE INDEX IF NOT EXISTS embedding_space_jobs ON embedding_jobs(space_id,status);
CREATE TABLE IF NOT EXISTS embedding_parts(
 job INTEGER NOT NULL REFERENCES embedding_jobs ON DELETE CASCADE,
 part TEXT NOT NULL, vector BLOB NOT NULL, stamp TEXT NOT NULL,
 PRIMARY KEY(job,part)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS embedding_usage(
 day TEXT NOT NULL, space_id INTEGER NOT NULL, background INTEGER NOT NULL,
 calls INTEGER NOT NULL DEFAULT 0, tokens INTEGER NOT NULL DEFAULT 0, reported INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(day,space_id,background)
);
CREATE TABLE IF NOT EXISTS embedding_limits(
 space_id INTEGER PRIMARY KEY REFERENCES spaces ON DELETE CASCADE,
 calls INTEGER NOT NULL, tokens INTEGER NOT NULL
);
CREATE VIEW IF NOT EXISTS embedding_current AS
 SELECT j.id,j.page_id,j.space_id,j.file,j.owner,e.authorizer,e.revision,e.paused,
 d.version||'/'||p.revision||'/'||coalesce(t.id,0)||'/'||coalesce(t.digest,'') AS current_stamp,
 j.status,j.stamp
 FROM embedding_jobs j JOIN embedding_spaces e USING(space_id)
 JOIN active_spaces a ON a.id=e.space_id
 JOIN active_managers m ON m.space_id=e.space_id AND m.user_id=e.authorizer
 JOIN pages p ON p.id=j.page_id AND p.space_id=j.space_id AND p.deleted=0
 JOIN page_documents d ON d.page_id=p.id
 LEFT JOIN attachment_text_jobs t ON t.file_id=j.file AND t.status='success'
 WHERE p.id NOT IN (SELECT page_id FROM page_archives)
 AND (j.file='' OR (t.id IS NOT NULL AND (SELECT enabled FROM attachment_text_settings)
  AND EXISTS(SELECT 1 FROM current_attachment_text c WHERE c.source=p.id AND c.file_id=j.file AND c.owner=j.owner)
  AND EXISTS(SELECT 1 FROM embedding_jobs o WHERE o.page_id=j.owner AND o.file='' AND o.space_id=j.space_id)));

-- Keep the approved selection and cached parts when the switch is off.
-- Only this view can supply work or answer candidates.
CREATE VIEW IF NOT EXISTS active_embedding_jobs AS
 SELECT c.* FROM embedding_current c JOIN embedding_spaces s ON s.space_id=c.space_id
 WHERE s.enabled=1;

-- A moved subtree or a removed grant must never start sending data again
-- because a page or administrator happens to return later.
CREATE TRIGGER IF NOT EXISTS embedding_move AFTER UPDATE OF parent_id,deleted,space_id ON pages
 WHEN (new.parent_id IS NOT old.parent_id OR new.deleted!=old.deleted OR new.space_id!=old.space_id)
 AND EXISTS(SELECT 1 FROM embedding_spaces WHERE space_id=old.space_id)
 BEGIN
 DELETE FROM embedding_jobs WHERE page_id IN (
  WITH RECURSIVE branch(id) AS(SELECT old.id UNION SELECT p.id FROM pages p JOIN branch b ON p.parent_id=b.id) SELECT id FROM branch);
END;
CREATE TRIGGER IF NOT EXISTS embedding_detach AFTER DELETE ON embedding_jobs WHEN old.file='' BEGIN
 DELETE FROM embedding_jobs WHERE owner=old.page_id AND file!='';
END;
CREATE TRIGGER IF NOT EXISTS embedding_trash AFTER INSERT ON space_trash BEGIN
 DELETE FROM embedding_spaces WHERE space_id=new.space_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_manager AFTER DELETE ON space_administrators BEGIN
 DELETE FROM embedding_spaces WHERE space_id=old.space_id AND authorizer=old.user_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_leave AFTER DELETE ON space_memberships BEGIN
 DELETE FROM embedding_spaces WHERE space_id=old.space_id AND authorizer=old.user_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_suspend AFTER INSERT ON suspended_users BEGIN
 DELETE FROM embedding_spaces WHERE authorizer=new.user_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_ban AFTER INSERT ON space_bans BEGIN
 DELETE FROM embedding_spaces WHERE space_id=new.space_id AND authorizer=new.user_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_archived AFTER INSERT ON page_archives BEGIN
 DELETE FROM embedding_jobs WHERE page_id=new.page_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_file_removed AFTER DELETE ON attachment_text_jobs BEGIN
 DELETE FROM embedding_jobs WHERE file=old.file_id;
END;
CREATE TRIGGER IF NOT EXISTS embedding_disconnect AFTER DELETE ON managed_connections WHEN old.kind='embeddings' BEGIN
 DELETE FROM embedding_spaces;
END;
