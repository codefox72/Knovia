package knovia

import (
	"crypto/rand"
	"database/sql"
)

// A logical event gets one opaque ID across all matching destinations.
// Collapse rapid saves only until a delivery is attempted. Retried messages
// must retain their exact original ID even after a subsequent edit.
func (s *Server) queueGroupEvent(tx *sql.Tx, page int64, kind string) error {
	if len(s.groupHooks) == 0 {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO group_outbox(key,subscription,revision,event,kind,page_id)
 SELECT c.key,c.id,c.revision,?1,?2,p.id FROM pages p JOIN group_active c ON c.space_id=p.space_id
 WHERE p.id=?3 AND p.deleted=0 AND ?2 IN (SELECT value FROM json_each(c.kinds))
 AND ?2 IN(SELECT value FROM json_each(c.approved)) AND `+groupInScope+`
 ON CONFLICT(subscription,page_id) WHERE kind='published' AND attempts=0
 DO UPDATE SET event=excluded.event,created=excluded.created`, rand.Text(), kind, page)
	return err
}
