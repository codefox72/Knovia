package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func publicChapterIDs(chapters []publicChapter) map[int64]bool {
	ids := make(map[int64]bool, len(chapters))
	for _, chapter := range chapters {
		ids[chapter.ID] = true
	}
	return ids
}

func (item shareRecord) notifyDecisions(tx *sql.Tx, author int64, changed map[string]int, published []publicChapter) error {
	var details []string
	for _, decision := range []struct{ state, label string }{{"approved", "同意"}, {"declined", "拒绝"}, {"withdrawn", "撤回"}} {
		if n := changed[decision.state]; n > 0 {
			details = append(details, fmt.Sprintf("%s %d 页", decision.label, n))
		}
	}
	// A paused link, an out-of-scope chapter or an independent manager
	// grant can make a withdrawal a history-only change.
	kind := "shareResult"
	if changed["withdrawn"] > 0 && len(published) > 0 {
		current, err := item.chaptersInScope(tx, "")
		if err != nil {
			return err
		}
		visible := publicChapterIDs(current)
		for _, chapter := range published {
			if !visible[chapter.ID] {
				kind = "shareRevoked"
				break
			}
		}
	}
	return item.notifyCreator(tx, author, kind, strings.Join(details, "、"))
}

// Consent can be withdrawn and an administrator can retire a link even
// after the creator loses access to the root. Never snapshot a page title.
func (item shareRecord) notifyCreator(tx *sql.Tx, actor int64, kind, detail string) error {
	alert := activityAlert{User: item.CreatorID, Actor: actor, Kind: kind, Request: item.ID, Detail: detail, Title: "站外分享"}
	view, _, err := checkedPageRights(tx, User{ID: item.CreatorID, Admin: item.creatorAdmin}, item.PageID, item.space)
	if err != nil {
		return err
	}
	if view {
		alert.Page, alert.Space = item.PageID, item.space
	}
	return addActivity(tx, alert)
}

// Recheck the exact source when mailing. A different link keeping the same
// page public does not make the original event current.
func pageSharedActive(q reader, alert notification) bool {
	path, items, err := sharesOnPagePath(q, alert.Page, alert.Space)
	if err != nil {
		return false
	}
	for _, item := range items {
		if item.ID == alert.Request {
			included, err := item.includesChapter(q, alert.Page, path)
			return err == nil && included
		}
	}
	return false
}

// The new chapters of one link may already be accessible through other
// links. Walk their combined paths once, even for a large selection.
func (item shareRecord) otherPublicPages(q reader, ids string) (map[int64]bool, error) {
	var paths string
	err := q.QueryRow(`WITH RECURSIVE paths(id) AS (
		SELECT value FROM json_each(?)
		UNION SELECT p.parent_id FROM paths JOIN pages p USING(id) WHERE p.parent_id IS NOT NULL
	) SELECT json_group_array(id) FROM paths`, ids).Scan(&paths)
	if err != nil {
		return nil, err
	}
	items, err := listShares(q, `WHERE x.space_id=? AND x.id<>? AND x.page_id IN (SELECT value FROM json_each(?))`, item.space, item.ID, paths)
	if err != nil {
		return nil, err
	}
	covered := map[int64]bool{}
	for _, other := range items {
		if !other.active(q) {
			continue
		}
		chapters, err := other.chaptersInScope(q, paths)
		if err != nil {
			return nil, err
		}
		for _, chapter := range chapters {
			covered[chapter.ID] = true
		}
	}
	return covered, nil
}

func (item shareRecord) notifyPublished(tx *sql.Tx, pages []int64) error {
	if len(pages) == 0 {
		return nil
	}
	ids, err := json.Marshal(pages)
	if err != nil {
		return err
	}
	covered, err := item.otherPublicPages(tx, string(ids))
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT c.page_id,u.id,u.admin FROM json_each(?) batch
		JOIN page_creation c ON c.page_id=batch.value JOIN users u ON u.id=c.creator_id
		WHERE u.id<>? ORDER BY batch.key`, string(ids), item.CreatorID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type batch struct {
		page  int64
		count int
	}
	batches := make(map[int64]batch)
	for rows.Next() {
		var user User
		var page int64
		if err := rows.Scan(&page, &user.ID, &user.Admin); err != nil {
			return err
		}
		if covered[page] {
			continue
		}
		// A manager may publish another author's unreadable chapter.
		// Don't include it in the batch count or link to it.
		view, _, err := checkedPageRights(tx, user, page, item.space)
		if err != nil {
			return err
		}
		if !view {
			continue
		}
		b := batches[user.ID]
		if b.page == 0 {
			b.page = page
		}
		b.count++
		batches[user.ID] = b
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for author, b := range batches {
		if err := item.notifyAuthor(tx, author, b.page, b.count); err != nil {
			return err
		}
	}
	return nil
}

func (item shareRecord) notifyAuthor(tx *sql.Tx, author, page int64, count int) error {
	alert := activityAlert{User: author, Actor: item.CreatorID, Page: page, Space: item.space, Request: item.ID, Kind: "pageShared"}
	if count > 1 {
		alert.Detail = fmt.Sprintf("共 %d 页", count)
	}
	return addActivity(tx, alert)
}
