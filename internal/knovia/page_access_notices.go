package knovia

import (
	"context"
	"database/sql"
)

func queuePageAccess(tx *sql.Tx, space, id int64) error {
	_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,page_id,actor_id,request_id,kind,detail)
 SELECT m.user_id,r.page_id,r.requester,r.id,'pageAccessRequest',r.operation
 FROM page_access_requests r JOIN active_managers m ON m.space_id=r.space_id JOIN active_spaces s ON s.id=r.space_id
 WHERE (?1=0 OR r.space_id=?1) AND (?2=0 OR r.id=?2) AND r.retired=0 AND r.status='pending'
 AND r.expires_at>unixepoch() AND m.user_id<>r.requester
 AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=r.space_id AND b.user_id=m.user_id)
 AND NOT EXISTS(SELECT 1 FROM activity_alerts a WHERE a.kind='pageAccessRequest' AND a.request_id=r.id AND a.user_id=m.user_id)`, space, id)
	return err
}

// Delivery and inbox materialization use the same live eligibility check,
// independently of any cleanup, including while the expiry worker is idle.
func pageAccessVisible(tx *sql.Tx, u User, a notification) (bool, error) {
	var item pageAccessItem
	err := item.scan(tx.QueryRow(accessItemSQL+` AND r.id=? AND r.page_id=? AND (r.status<>'pending' OR r.expires_at>unixepoch())`, a.Request, a.Page))
	if err == nil {
		err = item.project(tx, u)
	}
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if a.Kind == "pageAccessRequest" {
		return item.CanHandle && a.Detail == item.Operation, nil
	}
	return !item.CanHandle && item.Status == a.Detail && (a.Detail == "approved" || a.Detail == "declined" || a.Detail == "expired"), nil
}

// Preserve read state and mail references for continuing administrators. Lost
// membership, suspension and permission changes close work permanently.
func refreshPageAccess(tx *sql.Tx, space int64, scope verificationScope) error {
	query := `SELECT id,page_id,space_id,requester,operation,status FROM page_access_requests
 WHERE retired=0 AND (?1=0 OR space_id=?1) AND (status='pending' OR status IN ('approved','declined','expired'))`
	args := []any{space}
	if scope.root != 0 {
		query += ` AND page_id IN (` + subtree + `SELECT id FROM tree)`
		args = append(args, scope.root)
	} else if scope.owner != 0 {
		query += ` AND requester=?`
		args = append(args, scope.owner)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var retire []int64
	for rows.Next() {
		var item pageAccessItem
		if err = rows.Scan(&item.ID, &item.Page, &item.Space, &item.Requester, &item.Operation, &item.Status); err != nil {
			return err
		}
		ops, _, err := underlyingAbilities(tx, User{ID: item.Requester}, item.Page, item.Space)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows || item.Status == "pending" && !wantsAccess(ops, item.Operation) ||
			item.Status != "pending" && !ops.Has("read") {
			retire = append(retire, item.ID)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range retire {
		if _, err = tx.Exec("UPDATE page_access_requests SET retired=1 WHERE id=?", id); err != nil {
			return err
		}
	}
	if scope.root != 0 {
		return nil
	}
	if _, err = tx.Exec(`DELETE FROM activity_alerts AS a WHERE kind='pageAccessRequest'
 AND NOT EXISTS(SELECT 1 FROM page_access_requests r JOIN active_managers m ON m.space_id=r.space_id
 WHERE r.id=a.request_id AND m.user_id=a.user_id
 AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=r.space_id AND b.user_id=m.user_id))`); err != nil {
		return err
	}
	return queuePageAccess(tx, space, 0)
}

// On-demand expiry is limited to the submitter. Background sweeps use the
// same transition in small batches and never turn blind read requests into
// observable denial or expiry notifications.
func expirePageAccess(tx *sql.Tx, user, page int64) error {
	rows, err := tx.Query(`SELECT id,requester,page_id,operation FROM page_access_requests
 WHERE status='pending' AND retired=0 AND expires_at<=unixepoch() AND (?1=0 OR requester=?1) AND (?2=0 OR page_id=?2)
 ORDER BY expires_at LIMIT 100`, user, page)
	if err != nil {
		return err
	}
	defer rows.Close()
	var due []pageAccessItem
	for rows.Next() {
		var item pageAccessItem
		if err = rows.Scan(&item.ID, &item.Requester, &item.Page, &item.Operation); err != nil {
			return err
		}
		due = append(due, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, item := range due {
		if _, err = tx.Exec("UPDATE page_access_requests SET status='expired',decided_at=unixepoch() WHERE id=?", item.ID); err != nil {
			return err
		}
		if item.Operation == "edit" {
			if err = addActivity(tx, activityAlert{User: item.Requester, Page: item.Page, Kind: "pageAccessResult", Request: item.ID, Detail: "expired"}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) processPageAccessExpiry(ctx context.Context) error {
	var due bool
	err := s.readers.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM page_access_requests WHERE status='pending' AND retired=0 AND expires_at<=unixepoch())`).Scan(&due)
	if err != nil || !due {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = expirePageAccess(tx, 0, 0); err != nil {
		return err
	}
	return tx.Commit()
}
