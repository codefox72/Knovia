package knovia

import (
	"context"
	"crypto/rand"
	"database/sql"
	"log"
)

// Object and actor IDs outlive the referenced records. Descriptive text,
// addresses and request headers must never be copied into an audit event.
const auditSchema = `
CREATE TABLE IF NOT EXISTS audit_events(
    event_id TEXT PRIMARY KEY NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()),
    space_id INTEGER NOT NULL, actor_id INTEGER NOT NULL, source TEXT NOT NULL,
    object_type TEXT NOT NULL, object_id INTEGER NOT NULL, action TEXT NOT NULL,
    result TEXT NOT NULL, request_id TEXT NOT NULL, batch_id TEXT NOT NULL DEFAULT '',
    fields TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_by_time ON audit_events(created,event_id);
CREATE INDEX IF NOT EXISTS audit_by_space ON audit_events(space_id,created,event_id);
CREATE INDEX IF NOT EXISTS audit_by_request ON audit_events(space_id,request_id,created,event_id);
CREATE TABLE IF NOT EXISTS audit_retention(
    id INTEGER PRIMARY KEY CHECK(id=1), days INTEGER NOT NULL DEFAULT 180 CHECK(days BETWEEN 1 AND 3650),
    revision INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO audit_retention(id) VALUES(1);
-- Automatic revocations are visible in the affected space, exactly once
-- even when several membership changes invalidate the same authorization.
CREATE TRIGGER IF NOT EXISTS external_answer_revoked AFTER UPDATE OF authorizer ON external_answer_spaces
 WHEN old.authorizer IS NOT NULL AND new.authorizer IS NULL BEGIN
 INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(lower(hex(randomblob(16))),old.space_id,0,'server','space',old.space_id,'answers.revoke','success',lower(hex(randomblob(16))),'externalAnswers');
END;
`

// One shortcut revision is one request and one event, even when reordering
// several items. Keep the field list fixed and commit it with the revision.
func auditShortcutChange(tx *sql.Tx, actor, space int64) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
        VALUES(?,?,?,'web','space',?,'space.shortcuts.update','success',?,'shortcuts')`, rand.Text(), space, actor, space, rand.Text())
	return err
}

// Record at most one rejected submission per manager and space per minute.
// Never let the diagnostic hide the original validation or conflict response.
func auditSpaceRejection(ctx context.Context, db *sql.DB, actor, space int64, action, fields string) {
	auditObjectRejection(ctx, db, actor, space, "space", space, action, fields)
}

func auditObjectRejection(ctx context.Context, db *sql.DB, actor, space int64, object string, id int64, action, fields string) {
	auditFailure(ctx, db, actor, space, object, id, action, fields, "rejected")
}

func auditFailure(ctx context.Context, db *sql.DB, actor, space int64, object string, id int64, action, fields, result string) {
	_, err := db.ExecContext(ctx, `INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
		SELECT ?1,?2,?3,'web',?7,?8,?5,?9,?4,?6
		WHERE NOT EXISTS(SELECT 1 FROM audit_events WHERE space_id=?2 AND actor_id=?3 AND created>unixepoch()-60
			AND action=?5 AND result=?9)`, rand.Text(), space, actor, rand.Text(), action, fields, object, id, result)
	if err != nil && ctx.Err() == nil {
		log.Print("failed to record an audit failure")
	}
}

func pruneAuditEvents(db *sql.DB) error {
	_, err := db.Exec("DELETE FROM audit_events WHERE created < unixepoch()-(SELECT days FROM audit_retention WHERE id=1)*86400")
	return err
}
