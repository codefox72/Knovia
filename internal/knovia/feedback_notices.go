package knovia

import "database/sql"

func feedbackOwner(q reader, p Page) (int64, error) {
	var owner int64
	err := q.QueryRow("SELECT coalesce(owner_id,0) FROM page_owners WHERE page_id=? AND enabled=1", p.ID).Scan(&owner)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil || owner == 0 {
		return 0, err
	}
	ok, err := verificationEligible(q, User{ID: owner}, p.ID, p.Space)
	if !ok || err != nil {
		return 0, err
	}
	return owner, nil
}

func feedbackNoticeVisible(q reader, u User, a notification) (bool, error) {
	var status string
	var readerID int64
	err := q.QueryRow("SELECT status,reader_id FROM page_feedback WHERE id=? AND page_id=? AND page_id NOT IN (SELECT page_id FROM page_archives)", a.Request, a.Page).Scan(&status, &readerID)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ops, manager, err := memberAbilities(q, u, a.Page, a.Space)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil || !ops.Has("read") {
		return false, err
	}
	switch a.Detail {
	case "pending":
		if status != "pending" && status != "processing" {
			return false, nil
		}
		owner, err := feedbackOwner(q, Page{ID: a.Page, Space: a.Space})
		return owner == u.ID || owner == 0 && manager, err
	case "fixed", "declined":
		return status == a.Detail && readerID == u.ID, nil
	}
	return false, nil
}

// Keep each eligible handler's existing event ID, read state and outbox
// reference. The ordinary activity trigger handles opt-in mail atomically.
func queueFeedback(tx *sql.Tx, p Page, owner, id int64) error {
	_, err := tx.Exec(`WITH handlers(user_id) AS (
 SELECT ?1 WHERE ?1<>0 UNION ALL SELECT user_id FROM active_managers WHERE ?1=0 AND space_id=?2
 )
 INSERT INTO activity_alerts(user_id,page_id,request_id,kind,detail)
 SELECT h.user_id,?3,f.id,'pageFeedback','pending' FROM handlers h CROSS JOIN page_feedback f
 WHERE f.page_id=?3 AND f.summarized=0 AND f.status IN ('pending','processing') AND (?4=0 OR f.id=?4)
 AND NOT EXISTS(SELECT 1 FROM activity_alerts WHERE kind='pageFeedback' AND request_id=f.id AND user_id=h.user_id)`,
		owner, p.Space, p.ID, id)
	return err
}

// The batch alert already covers these reports. Preserve this fact across
// permission refreshes for the same recipient. Future reports use the
// ordinary per-item notification path.
func handoverFeedback(tx *sql.Tx, page, space, owner int64) error {
	if _, err := tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND kind='pageFeedback' AND detail='pending'", page); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE page_feedback SET handler=?,space_id=?,summarized=1 WHERE page_id=?", owner, space, page)
	return err
}

func refreshPageFeedback(tx *sql.Tx, p Page) error {
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM page_feedback WHERE page_id=? AND kind<>'helpful')", p.ID).Scan(&exists); err != nil || !exists {
		return err
	}
	owner, err := feedbackOwner(tx, p)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE page_feedback SET handler=?1,space_id=?2,summarized=0 WHERE page_id=?3 AND (handler<>?1 OR space_id<>?2)`, owner, p.Space, p.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM activity_alerts WHERE kind='pageFeedback' AND page_id=?1 AND detail='pending'
 AND NOT ((?2<>0 AND user_id=?2) OR (?2=0 AND user_id IN (SELECT user_id FROM active_managers WHERE space_id=?3)))`, p.ID, owner, p.Space); err != nil {
		return err
	}
	return queueFeedback(tx, p, owner, 0)
}

// Restrict permission refreshes to the affected branch, member or space.
// Closed results are never reissued after a loss of access.
func refreshFeedbackAccess(tx *sql.Tx, space int64, scope verificationScope) error {
	query := `SELECT DISTINCT p.id,p.space_id FROM page_feedback f JOIN pages p ON p.id=f.page_id JOIN active_spaces s ON s.id=p.space_id
 WHERE p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND f.kind<>'helpful'`
	var args []any
	if space != 0 {
		query += " AND p.space_id=?"
		args = append(args, space)
	}
	if scope.root != 0 {
		query += ` AND f.page_id IN (WITH RECURSIVE branch(id) AS (VALUES(?) UNION ALL
  SELECT child.id FROM branch b CROSS JOIN pages child WHERE child.space_id=? AND child.parent_id=b.id) SELECT id FROM branch)`
		args = append(args, scope.root, space)
	} else if scope.owner != 0 {
		query += ` AND f.page_id IN (SELECT page_id FROM page_owners WHERE enabled=1 AND owner_id=?
  UNION SELECT page_id FROM page_feedback WHERE reader_id=?`
		args = append(args, scope.owner, scope.owner)
		if scope.includeManaged {
			query += " UNION SELECT p.id FROM space_administrators a JOIN pages p ON p.space_id=a.space_id WHERE a.user_id=?"
			args = append(args, scope.owner)
		}
		query += ")"
	} else if space != 0 {
		query += " AND f.space_id=?"
		args = append(args, space)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pages []Page
	for rows.Next() {
		var p Page
		if err = rows.Scan(&p.ID, &p.Space); err != nil {
			return err
		}
		pages = append(pages, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range pages {
		if err = refreshPageFeedback(tx, p); err != nil {
			return err
		}
		readers, err := tx.Query("SELECT DISTINCT user_id FROM activity_alerts WHERE page_id=? AND kind='pageFeedback' AND detail<>'pending'", p.ID)
		if err != nil {
			return err
		}
		var revoked []int64
		for readers.Next() {
			var id int64
			if err = readers.Scan(&id); err != nil {
				readers.Close()
				return err
			}
			read, _, err := checkedPageRights(tx, User{ID: id}, p.ID, p.Space)
			if err != nil {
				readers.Close()
				return err
			}
			if !read {
				revoked = append(revoked, id)
			}
		}
		if err = readers.Err(); err != nil {
			return err
		}
		for _, id := range revoked {
			if _, err = tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND user_id=? AND kind='pageFeedback' AND detail<>'pending'", p.ID, id); err != nil {
				return err
			}
		}
	}
	return nil
}
