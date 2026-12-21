package knovia

import (
	"crypto/rand"
	"database/sql"
	"strings"
)

// The request pairs one dispatch with its outcome. The batch groups all
// operations for one configured destination, even after a restart or removal.
// Separate the audit identifier from both the public alias and the credential
// fingerprint. Rotation under the same alias creates a new identity.
type webhookAudit struct {
	actor, space                       int64
	action, field, request, connection string
}

func (h *webhook) audit(key string, actor, space int64, action, field string) webhookAudit {
	a := webhookAudit{actor: actor, space: space, action: action, field: field, request: rand.Text()}
	if h != nil {
		purpose, _, _ := strings.Cut(action, ".")
		a.connection = digest("knovia/webhook-audit/v1\x00" + purpose + "\x00" + key + "\x00" + h.fingerprint)[:32]
	}
	return a
}

func (a webhookAudit) record(q interface {
	Exec(string, ...any) (sql.Result, error)
}, result string) error {
	kind, id, source := "workspace", int64(1), "web"
	if a.space != 0 {
		kind, id = "space", a.space
	}
	if a.actor == 0 {
		source = "server"
	}
	_, err := q.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, rand.Text(), a.space, a.actor, source, kind, id, a.action, result, a.request, a.connection, a.field)
	return err
}

// Persist the receiver's reply independently of mutable subscription state.
// A cancelled request, stale approval or removed binding cannot undo a POST.
func (a webhookAudit) outcome(db *sql.DB, res webhookResult) error {
	result := "failed"
	switch res.status {
	case "sent":
		result = "success"
	case "connection", "recipient", "retry":
	default:
		result, res.status = "unknown", "unknown"
	}
	a.field += ",status:" + res.status
	return a.record(db, result)
}
