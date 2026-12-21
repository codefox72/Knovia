package knovia

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"time"
)

// The normal save path probes one primary key. Only confirmed pages need
// a digest. No attachment bytes or history files are read on publication.
func publishVerification(tx *sql.Tx, p Page, prepared []byte) error {
	var identity []byte
	var matches bool
	err := tx.QueryRow(`SELECT l.identity,o.matches FROM page_owners o JOIN verification_log l ON l.page_id=o.page_id AND l.sequence=o.confirmed
 WHERE o.page_id=? AND o.enabled=1`, p.ID).Scan(&identity, &matches)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if prepared == nil {
		prepared = verificationIdentity(p)
	}
	same := bytes.Equal(identity, prepared)
	if same == matches {
		return nil
	}
	if _, err = tx.Exec("UPDATE page_owners SET matches=? WHERE page_id=?", same, p.ID); err != nil {
		return err
	}
	v, err := readVerification(tx, p, 0, time.Now().Unix())
	if err != nil {
		return err
	}
	// Only a transition away from the confirmed version supersedes the
	// assignment. A refresh while already pending must keep its read state.
	if !same && !v.renewalRequired && v.Status == "pending" {
		if _, err = tx.Exec(`DELETE FROM activity_alerts WHERE page_id=? AND kind='pageVerification' AND detail='assigned'`, p.ID); err != nil {
			return err
		}
	}
	return refreshVerificationNotice(tx, p, v, false)
}

func verificationNoticeVisible(q reader, user User, a notification) (bool, error) {
	p := Page{ID: a.Page, Space: a.Space}
	var archived bool
	if err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_archives WHERE page_id=?)", p.ID).Scan(&archived); err != nil || archived {
		return false, err
	}
	v, err := readVerification(q, p, user.ID, time.Now().Unix())
	if err != nil || v.Status == "off" || a.Request != v.Revision {
		return false, err
	}
	if v.Status == "handover" {
		_, manager, err := spaceAccess(q, user, p.Space)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return a.Detail == "handover" && manager, err
	}
	if v.OwnerID != user.ID {
		return false, nil
	}
	switch a.Detail {
	case "assigned":
		return true, nil
	case "changed":
		return v.Status == "pending", nil
	case "soon", "expired":
		return v.Status == a.Detail, nil
	}
	return false, nil
}

// A same-owner schedule edit keeps the current assignment or pending
// review, including the read flag and the original outbox reference.
func rescheduleVerificationNotice(tx *sql.Tx, page int64, v pageVerification, previousDue int64) error {
	if previousDue > 0 && v.DueAt != previousDue && v.matches && !v.renewalRequired {
		// A new owner inside the warning window received a single "soon"
		// notice. Revert it to "assigned" only if the last change of owner
		// or deadline was that individual assignment. Ignore edits that
		// changed the schedule format while keeping the exact same date.
		if _, err := tx.Exec(`UPDATE activity_alerts SET detail='assigned'
 WHERE page_id=?1 AND user_id=?2 AND kind='pageVerification' AND detail='soon' AND request_id=?3
 AND NOT EXISTS(SELECT 1 FROM activity_alerts WHERE page_id=?1 AND kind='pageVerification' AND detail='assigned')
 AND (SELECT l.action='assign' AND l.owner_id IS NOT prev.owner_id AND l.due_at<=l.created+?4
 FROM verification_log l JOIN verification_log prev ON prev.page_id=l.page_id AND prev.sequence=l.sequence-1
 WHERE l.page_id=?1 AND l.sequence>?5
 AND (l.action<>'assign' OR l.owner_id IS NOT prev.owner_id OR l.due_at<>prev.due_at)
 ORDER BY l.sequence DESC LIMIT 1)`, page, v.OwnerID, v.Revision-1, verificationWarning, v.confirmed); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`UPDATE activity_alerts SET request_id=? WHERE page_id=? AND user_id=?
 AND kind='pageVerification' AND detail IN ('assigned','changed') AND request_id=?`, v.Revision, page, v.OwnerID, v.Revision-1)
	return err
}

// A deadline transition atomically cancels the previous reminder. The
// original assignment stays actionable until reassignment, a content
// change requiring review, or confirmation.
func refreshVerificationNotice(tx *sql.Tx, p Page, v pageVerification, assigned bool) error {
	var detail string
	var next int64
	switch v.Status {
	case "valid":
		if assigned {
			detail = "assigned"
		}
		if v.DueAt > 0 {
			next = v.DueAt - verificationWarning
		}
	case "soon":
		detail = "soon"
		next = v.DueAt
	case "expired", "handover":
		detail = v.Status
	case "pending":
		detail = "changed"
		if assigned || v.confirmed == 0 {
			detail = "assigned"
		}
	}
	if _, err := tx.Exec("UPDATE page_owners SET remind_at=? WHERE page_id=? AND remind_at<>?", next, p.ID, next); err != nil {
		return err
	}
	// A batch already announced this assignment and its current deadline.
	// ACL refreshes must not emit a second individual notice. A subsequent
	// change of verification status (including the next deadline) still does.
	if detail != "" && detail != "handover" {
		var covered bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM verification_transfers t JOIN page_owners o ON o.page_id=t.page_id
 WHERE t.page_id=? AND t.status=? AND t.alert_id IS NOT NULL AND `+currentTransfer+`
 AND (t.status NOT IN ('soon','expired') OR o.due_at=(SELECT due_at FROM verification_log
 WHERE page_id=t.page_id AND sequence=t.sequence)))`, p.ID, v.Status).Scan(&covered); err != nil {
			return err
		}
		if covered {
			_, err := tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND kind='pageVerification'", p.ID)
			return err
		}
	}
	// A content change or temporary loss of eligibility pauses the deadline
	// notice. Keep it hidden for this assignment so a later recheck cannot
	// turn a previously read reminder into a new notification or email.
	paused := v.Status == "pending" || v.Status == "handover"
	if paused && v.DueAt != 0 && v.confirmed != 0 {
		if _, err := tx.Exec(`DELETE FROM notification_outbox WHERE (user_id,kind,alert_id) IN
   (SELECT user_id,kind,id FROM activity_alerts WHERE page_id=? AND kind='pageVerification' AND detail IN ('soon','expired'))`, p.ID); err != nil {
			return err
		}
	}
	if detail == "handover" {
		if _, err := tx.Exec(`DELETE FROM activity_alerts WHERE page_id=? AND kind='pageVerification'
   AND (request_id<>? OR NOT ((detail='handover' AND user_id IN (SELECT user_id FROM active_managers WHERE space_id=?))
    OR (detail IN ('soon','expired') AND user_id=?)))`, p.ID, v.Revision, p.Space, v.OwnerID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,page_id,kind,request_id,detail)
   SELECT user_id,?1,'pageVerification',?2,'handover' FROM active_managers WHERE space_id=?3
   EXCEPT SELECT user_id,page_id,kind,request_id,detail FROM activity_alerts WHERE page_id=?1 AND kind='pageVerification'`, p.ID, v.Revision, p.Space)
		return err
	}
	if detail == "" {
		// Do not discard an assignment that is still current on unrelated ACL changes.
		_, err := tx.Exec(`DELETE FROM activity_alerts WHERE page_id=? AND kind='pageVerification'
   AND (detail<>'assigned' OR request_id<>? OR user_id<>?)`, p.ID, v.Revision, v.OwnerID)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM activity_alerts WHERE page_id=? AND kind='pageVerification'
  AND (request_id<>? OR user_id<>? OR (detail<>? AND detail<>'assigned' AND NOT (? AND detail IN ('soon','expired'))))`, p.ID, v.Revision, v.OwnerID, detail, paused); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,page_id,kind,request_id,detail)
 SELECT ?,?,'pageVerification',?,? WHERE NOT EXISTS(SELECT 1 FROM activity_alerts WHERE page_id=? AND kind='pageVerification' AND (detail=? OR (?='changed' AND detail='assigned')))`, v.OwnerID, p.ID, v.Revision, detail, p.ID, detail, detail)
	return err
}

// Restrict the expensive per-page eligibility check before reading any plans.
// Suspending or restoring a manager can freeze or unfreeze a whole space and
// changes the recipients of every outstanding handover there.
type verificationScope struct {
	owner, root    int64
	includeManaged bool
}

func refreshVerificationAccess(tx *sql.Tx, space int64, scope verificationScope) error {
	query := `SELECT p.id,p.space_id FROM page_owners o JOIN pages p ON p.id=o.page_id
 JOIN active_spaces s ON s.id=p.space_id WHERE o.enabled=1 AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives)`
	var args []any
	if space != 0 {
		query += " AND p.space_id=?"
		args = append(args, space)
	}
	if scope.root != 0 {
		// Use the (space_id,parent_id) index for each parent, even when
		// only a single leaf in a very large space changed permissions.
		query += ` AND o.page_id IN (WITH RECURSIVE branch(id) AS (VALUES(?) UNION ALL
 SELECT child.id FROM branch b CROSS JOIN pages child WHERE child.space_id=? AND child.parent_id=b.id)
 SELECT id FROM branch)`
		args = append(args, scope.root, space)
	}
	if scope.includeManaged {
		query += ` AND o.page_id IN (SELECT page_id FROM page_owners WHERE owner_id=? AND enabled=1
 UNION SELECT m.id FROM space_administrators a JOIN pages m ON m.space_id=a.space_id WHERE a.user_id=?)`
		args = append(args, scope.owner, scope.owner)
	} else if scope.owner != 0 {
		query += " AND o.owner_id=?"
		args = append(args, scope.owner)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := time.Now().Unix()
	for rows.Next() {
		var p Page
		if err = rows.Scan(&p.ID, &p.Space); err != nil {
			return err
		}
		v, err := readVerification(tx, p, 0, now)
		if err != nil {
			return err
		}
		if err = refreshVerificationNotice(tx, p, v, false); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Server) runVerificationReminders(ctx context.Context) {
	defer close(s.verificationDone)
	for ctx.Err() == nil {
		wait := time.Minute
		now := time.Now().Unix()
		if err := s.processPageAccessExpiry(ctx); err != nil && ctx.Err() == nil {
			log.Printf("page access expiry: %v", err)
		}
		shares, lookupErr := s.processShareReminders(ctx, now)
		if lookupErr != nil && ctx.Err() == nil {
			log.Printf("share reminders: %v", lookupErr)
		} else if shares {
			wait = 100 * time.Millisecond
		}
		tasks, taskErr := s.processTaskReminders(ctx, time.Unix(now, 0))
		if taskErr != nil && ctx.Err() == nil {
			log.Printf("task reminders: %v", taskErr)
		} else if tasks {
			wait = 100 * time.Millisecond
		}
		more, err := s.processVerificationReminders(ctx, now)
		if err != nil && ctx.Err() == nil {
			log.Printf("verification reminders: %v", err)
		} else if more {
			wait = 100 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *Server) processVerificationReminders(ctx context.Context, now int64) (bool, error) {
	// Avoid taking the writer while there is no work. The indexed timestamp
	// is also the restart cursor, advanced in the same transaction as the notice.
	const due = `SELECT o.page_id,p.space_id FROM page_owners o JOIN pages p ON p.id=o.page_id JOIN active_spaces s ON s.id=p.space_id
 WHERE o.remind_at>0 AND o.remind_at<=? AND o.enabled=1 AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) ORDER BY o.remind_at LIMIT 1`
	var p Page
	err := s.readers.QueryRowContext(ctx, due, now).Scan(&p.ID, &p.Space)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(due, now).Scan(&p.ID, &p.Space)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v, err := readVerification(tx, p, 0, now)
	if err != nil {
		return false, err
	}
	if err = refreshVerificationNotice(tx, p, v, false); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
