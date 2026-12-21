package knovia

import (
	"database/sql"
	"fmt"
)

// The share row and its chapter grants disappear on revocation. Keep a
// searchable page event for each decision and a summary on the same request.
func (item shareRecord) auditSummary(tx *sql.Tx, actor int64, action, fields, request string) error {
	return recordWebAudit(tx, actor, item.space, item.ID, "share", action, fmt.Sprintf("root:%d,%s", item.PageID, fields), request)
}

func (item shareRecord) auditPage(tx *sql.Tx, actor, page, history int64, decision, request string) error {
	fields := fmt.Sprintf("share:%d,root:%d,decision:%s", item.ID, item.PageID, decision)
	if history != 0 {
		fields += fmt.Sprintf(",history:%d", history)
	}
	return recordWebAudit(tx, actor, item.space, page, "page", "share.page", fields, request)
}

func (item shareRecord) auditChapters(tx *sql.Tx, actor int64, pages []int64, decision, request string) error {
	for _, page := range pages {
		if err := item.auditPage(tx, actor, page, 0, decision, request); err != nil {
			return err
		}
	}
	return item.auditSummary(tx, actor, "share.chapters", fmt.Sprintf("published:%d", len(pages)), request)
}

// Capture live scope before narrowing it, or immediately after enabling it
// and before explicit additions (which have their own chapter summary).
func (item shareRecord) auditLiveScope(tx *sql.Tx, actor int64, root bool, decision, request string) error {
	chapters, err := item.chaptersInScope(tx, "")
	if err != nil {
		return err
	}
	for _, chapter := range chapters {
		if !root && chapter.ID == item.PageID {
			continue
		}
		if err = item.auditPage(tx, actor, chapter.ID, 0, decision, request); err != nil {
			return err
		}
	}
	return nil
}

// Read only identifiers, even for a paused link or an obsolete version.
func (item shareRecord) auditVersions(tx *sql.Tx) (map[int64]int64, error) {
	rows, err := tx.Query("SELECT page_id,history_id FROM fixed_share_pages WHERE share_id=?", item.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[int64]int64{}
	for rows.Next() {
		var page, history int64
		if err = rows.Scan(&page, &history); err != nil {
			return nil, err
		}
		versions[page] = history
	}
	return versions, rows.Err()
}
