package knovia

import (
	"crypto/rand"
	"database/sql"
)

// A logical event gets one opaque ID across all matching destinations.
// Keep each publication even if one receiver is still waiting to send a
// prior one. All receivers must see the same sequence of event IDs.
func (s *Server) queueGroupEvent(tx *sql.Tx, page int64, kind string) error {
	if len(s.groupHooks) == 0 {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO group_outbox(key,subscription,revision,event,kind,page_id)
 SELECT c.key,c.id,c.revision,?1,?2,p.id FROM pages p JOIN group_active c ON c.space_id=p.space_id
 WHERE p.id=?3 AND p.deleted=0 AND ?2 IN (SELECT value FROM json_each(c.kinds))
 AND ?2 IN(SELECT value FROM json_each(c.approved)) AND `+groupInScope, rand.Text(), kind, page)
	return err
}
