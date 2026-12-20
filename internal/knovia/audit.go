package knovia

import (
	"crypto/rand"
	"database/sql"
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
`

// One shortcut revision is one request and one event, even when reordering
// several items. Keep the field list fixed and commit it with the revision.
func auditShortcutChange(tx *sql.Tx, actor, space int64) error {
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
        VALUES(?,?,?,'web','space',?,'space.shortcuts.update','success',?,'shortcuts')`, rand.Text(), space, actor, space, rand.Text())
	return err
}

func pruneAuditEvents(db *sql.DB) error {
	_, err := db.Exec("DELETE FROM audit_events WHERE created < unixepoch()-180*86400")
	return err
}
