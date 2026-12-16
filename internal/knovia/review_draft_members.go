package knovia

import (
	"database/sql"
	"errors"
)

// Callers supply a page already verified to be visible to this active user.
// Editors retain access to their archived records after review is disabled.
// The settings foreign key removes the reader grants when review is disabled.
func requireReviewContent(q reader, page Page, userID int64) error {
	if page.Writable {
		return nil
	}
	var id int64
	return q.QueryRow("SELECT user_id FROM page_review_draft_members WHERE page_id=? AND user_id=?", page.ID, userID).Scan(&id)
}

func currentReviewUser(q reader, pageID, userID int64) (User, Page, error) {
	page := Page{ID: pageID}
	if err := q.QueryRow("SELECT space_id FROM pages WHERE id=? AND deleted=0", pageID).Scan(&page.Space); err != nil {
		return User{}, page, err
	}
	user, err := activeReviewUser(q, userID)
	if err != nil {
		return User{}, page, err
	}
	var view bool
	view, page.Writable, err = checkedPageRights(q, user, page.ID, page.Space)
	if err != nil {
		return User{}, page, err
	}
	if !view {
		return User{}, page, sql.ErrNoRows
	}
	return user, page, nil
}

func currentReviewEditor(q reader, pageID, userID int64) (User, error) {
	user, page, err := currentReviewUser(q, pageID, userID)
	if err == nil && !page.Writable {
		return User{}, sql.ErrNoRows
	}
	return user, err
}

func currentDraftParticipant(q reader, pageID, userID int64) (User, error) {
	user, page, err := currentReviewUser(q, pageID, userID)
	if err == nil {
		err = requireReviewContent(q, page, user.ID)
	}
	return user, err
}

func configuredDraftMembers(q reader, pageID int64) ([]reviewPerson, error) {
	rows, err := q.Query(`SELECT u.id,u.name,u.id IN (SELECT user_id FROM suspended_users) FROM page_review_draft_members m JOIN users u ON u.id=m.user_id
		WHERE m.page_id=? ORDER BY u.name,u.id`, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []reviewPerson{}
	for rows.Next() {
		var person reviewPerson
		if err := rows.Scan(&person.ID, &person.Name, &person.Suspended); err != nil {
			return nil, err
		}
		members = append(members, person)
	}
	return members, rows.Err()
}

func replaceDraftMembers(tx *sql.Tx, pageID, actorID int64, previous []reviewPerson, ids []int64) error {
	removed := make(map[int64]bool, len(previous))
	for _, person := range previous {
		removed[person.ID] = true
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return problem{400, "请勿重复选择同一位草稿成员"}
		}
		seen[id] = true
		_, page, err := currentReviewUser(tx, pageID, id)
		if errors.Is(err, sql.ErrNoRows) || page.Writable {
			return problem{400, "请选择对本页有只读权限的有效成员"}
		}
		if err != nil {
			return err
		}
		if removed[id] {
			delete(removed, id)
			continue
		}
		if _, err := tx.Exec("INSERT INTO page_review_draft_members(page_id,user_id) VALUES(?,?)", pageID, id); err != nil {
			return err
		}
		if err := addActivity(tx, activityAlert{User: id, Actor: actorID, Page: pageID, Kind: "draftMember"}); err != nil {
			return err
		}
	}
	for id := range removed {
		if _, err := tx.Exec("DELETE FROM page_review_draft_members WHERE page_id=? AND user_id=?", pageID, id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND user_id=? AND kind='draftMember'", pageID, id); err != nil {
			return err
		}
	}
	return nil
}

type reviewCandidates struct {
	editors, readers, participants []reviewPerson
}

func pageReviewCandidates(q *sql.Tx, page Page) (reviewCandidates, error) {
	result := reviewCandidates{editors: []reviewPerson{}, readers: []reviewPerson{}, participants: []reviewPerson{}}
	rows, err := q.Query(`SELECT u.id,u.name,u.admin,m.user_id IS NOT NULL FROM users u
		LEFT JOIN page_review_draft_members m ON m.user_id=u.id AND m.page_id=?
		WHERE NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)
		AND (EXISTS(SELECT 1 FROM space_memberships WHERE space_id=? AND user_id=u.id))
		ORDER BY u.name,u.id`, page.ID, page.Space)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var user User
		var listed bool
		if err = rows.Scan(&user.ID, &user.Name, &user.Admin, &listed); err != nil {
			return result, err
		}
		view, edit := pageRights(q, user, page.ID, page.Space)
		if !view {
			continue
		}
		person := reviewPerson{ID: user.ID, Name: user.Name}
		if edit {
			result.editors = append(result.editors, person)
		} else {
			result.readers = append(result.readers, person)
		}
		if edit || listed {
			result.participants = append(result.participants, person)
		}
	}
	return result, rows.Err()
}
