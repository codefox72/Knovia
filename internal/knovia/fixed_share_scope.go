package knovia

import (
	"database/sql"
	"encoding/json"
)

// Keep the link kind separate from its rows. Even if every held snapshot is
// removed, the token can never fall back to following the current page.
const fixedShareSchema = `
CREATE TABLE IF NOT EXISTS fixed_shares(
 share_id INTEGER PRIMARY KEY REFERENCES external_shares(id) ON DELETE CASCADE,
 prepared INTEGER NOT NULL CHECK(prepared IN (0,1))
);
CREATE TABLE IF NOT EXISTS fixed_share_pages(
 share_id INTEGER NOT NULL REFERENCES fixed_shares ON DELETE CASCADE,
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 parent INTEGER NOT NULL, position INTEGER NOT NULL,
 author_id INTEGER NOT NULL, history_id INTEGER NOT NULL REFERENCES history ON DELETE CASCADE,
 version TEXT NOT NULL, epoch INTEGER NOT NULL, named INTEGER NOT NULL,
 PRIMARY KEY(share_id,page_id)
);
CREATE INDEX IF NOT EXISTS fixed_share_page ON fixed_share_pages(page_id);
CREATE INDEX IF NOT EXISTS fixed_share_history ON fixed_share_pages(history_id);
CREATE TABLE IF NOT EXISTS fixed_share_files(
 share_id INTEGER NOT NULL, page_id INTEGER NOT NULL, file_id TEXT NOT NULL,
 owner INTEGER NOT NULL, name TEXT NOT NULL, mime TEXT NOT NULL,
 PRIMARY KEY(share_id,page_id,file_id),
 FOREIGN KEY(share_id,page_id) REFERENCES fixed_share_pages ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS fixed_share_owner ON fixed_share_files(share_id,owner);
CREATE TRIGGER IF NOT EXISTS release_fixed_page AFTER DELETE ON fixed_share_pages BEGIN
 DELETE FROM history_holds WHERE history_id=OLD.history_id AND kind='fixed' AND reference_id=OLD.share_id;
 DELETE FROM fixed_share_files WHERE share_id=OLD.share_id AND owner=OLD.page_id;
END;

`

// Only the hierarchy, identity and current rights come from live pages. No
// manager selection, future descendant or live title can enter this projection.
type fixedEntry struct {
	CurrentRevision int64 `json:"currentRevision,omitempty"`
	currentVersion  string
	intact          bool
	position        int
	publicChapter
	HistoryID                  int64       `json:"historyId"`
	Revision                   int64       `json:"revision"`
	State                      string      `json:"state"`
	Author                     string      `json:"author"`
	Files                      []fixedFile `json:"files,omitempty"`
	CanHistory                 bool        `json:"canHistory"`
	Named                      bool        `json:"named"`
	author, epoch              int64
	version                    string
	download, current, present bool
}

type fixedFile struct {
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	id, mime string
	owner    int64
}

func (item shareRecord) fixedEntries(q reader, rootOnly bool) ([]fixedEntry, error) {
	rows, err := q.Query(`SELECT f.page_id,f.parent,h.title,h.id,h.revision,f.author_id,u.name,
 f.version,f.epoch,f.named,f.position,pd.version,p.revision,d.version IS f.version AND hold.history_id IS NOT NULL,CASE WHEN f.author_id=? THEN 'approved' ELSE coalesce(c.state,'missing') END,
 p.space_id=? AND NOT p.deleted AND (f.parent=0 OR p.parent_id IS f.parent)
 AND coalesce(pc.creator_id,0)=f.author_id ,
 CASE WHEN f.named THEN EXISTS(SELECT 1 FROM history_labels l WHERE l.history_id=h.id AND l.page_id=f.page_id AND l.name<>'')
 ELSE p.epoch=f.epoch AND p.revision=h.revision AND p.title=h.title AND pd.version=f.version END
 FROM fixed_share_pages f JOIN pages p ON p.id=f.page_id JOIN users u ON u.id=f.author_id
 JOIN history h ON h.id=f.history_id AND h.page_id=p.id
 LEFT JOIN history_documents d ON d.history_id=h.id JOIN page_documents pd ON pd.page_id=p.id
 LEFT JOIN page_creation pc ON pc.page_id=p.id
 LEFT JOIN share_page_consents c ON c.share_id=f.share_id AND c.page_id=f.page_id AND c.author_id=f.author_id
 LEFT JOIN history_holds hold ON hold.history_id=f.history_id AND hold.kind='fixed' AND hold.reference_id=f.share_id
 WHERE f.share_id=? AND (NOT ? OR f.page_id=?) ORDER BY f.position`, item.CreatorID, item.space, item.ID, rootOnly, item.PageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []fixedEntry
	visible := map[int64]bool{0: true}
	for rows.Next() {
		var p fixedEntry
		if err := rows.Scan(&p.ID, &p.Parent, &p.Title, &p.HistoryID, &p.Revision, &p.author, &p.Author, &p.version, &p.epoch, &p.Named, &p.position, &p.currentVersion, &p.CurrentRevision, &p.intact, &p.State, &p.present, &p.current); err != nil {
			return nil, err
		}
		if p.present && visible[p.Parent] && (p.Parent == 0) == (p.ID == item.PageID) {
			ops, _, err := memberAbilities(q, User{ID: item.CreatorID}, p.ID, item.space)
			if err != nil && err != sql.ErrNoRows {
				return nil, err
			}
			p.present = ops.Has("share") && (!p.Named || ops.Has("history"))
			p.download = ops.Has("download")
			p.CanHistory = ops.Has("history")
			if p.present && p.author != item.CreatorID {
				ops, _, err = memberAbilities(q, User{ID: p.author}, p.ID, item.space)
				if err != nil && err != sql.ErrNoRows {
					return nil, err
				}
				p.present = ops.Has("read") && (!p.Named || ops.Has("history"))
			}
		} else {
			p.present = false
		}
		if item.Prepared && !p.Named && !p.current {
			if !p.CanHistory {
				p.Title = ""
			}
		} else {
			p.currentVersion = ""
			p.CurrentRevision = 0
		}
		if !p.intact {
			p.State = "missing"
		}
		visible[p.ID] = p.present
		entries = append(entries, p)
	}
	return entries, rows.Err()
}

func (item shareRecord) fixedRootActive(q reader) bool {
	if !item.Fixed {
		return true
	}
	if item.Prepared {
		return false
	}
	entries, err := item.fixedEntries(q, true)
	return err == nil && len(entries) == 1 && entries[0].present && entries[0].State == "approved"
}

func (item shareRecord) fixedChapters(q reader, downloads map[int64]bool) ([]publicChapter, error) {
	entries, err := item.fixedEntries(q, false)
	if err != nil {
		return nil, err
	}
	var chapters []publicChapter
	visible := map[int64]bool{0: true}
	for _, p := range entries {
		if !item.Prepared && visible[p.Parent] && p.present && p.State == "approved" {
			visible[p.ID] = true
			if downloads != nil {
				downloads[p.ID] = p.download
			}
			chapters = append(chapters, p.publicChapter)
		}
	}
	return chapters, nil
}

// Remove an invalid branch in the same transaction as the change to its
// authorization. Moving it back or re-granting a role cannot revive it.
func (item shareRecord) trimFixed(tx *sql.Tx) error {
	return item.trimFixedAfterDecision(tx, 0, "")
}

func (item shareRecord) trimFixedAfterDecision(tx *sql.Tx, author int64, request string) error {
	entries, err := item.fixedEntries(tx, false)
	if err != nil {
		return err
	}
	removed := map[int64]bool{}
	var ids []int64
	for _, p := range entries {
		if removed[p.Parent] || !p.present || (!item.Prepared && p.State != "approved") {
			if request != "" && p.State != "withdrawn" {
				if err := item.auditPage(tx, author, p.ID, p.HistoryID, "removed", request); err != nil {
					return err
				}
			}
			removed[p.ID] = true
			ids = append(ids, p.ID)
		}
	}
	if removed[item.PageID] || len(entries) == 0 {
		_, err = tx.Exec("DELETE FROM external_shares WHERE id=?", item.ID)
		return err
	}
	if len(ids) > 0 {
		return item.removeFixedBranches(tx, ids)
	}
	return nil
}

func (item shareRecord) removeFixedBranches(tx *sql.Tx, ids []int64) error {
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`WITH RECURSIVE removed(id) AS (
 SELECT value FROM json_each(?1) UNION SELECT f.page_id FROM removed m JOIN fixed_share_pages f ON f.parent=m.id AND f.share_id=?2
 ) DELETE FROM fixed_share_pages WHERE share_id=?2 AND page_id IN (SELECT id FROM removed)`, string(data), item.ID)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM share_page_consents AS c WHERE share_id=? AND NOT EXISTS(
 SELECT 1 FROM fixed_share_pages f WHERE f.share_id=c.share_id AND f.page_id=c.page_id)`, item.ID); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM share_invite_alerts AS a WHERE share_id=? AND NOT EXISTS(
 SELECT 1 FROM share_page_consents c WHERE c.share_id=a.share_id AND c.author_id=a.user_id)`, item.ID)
	return err
}

func (item shareRecord) projectedPage(s *Server, q reader, id int64) (Page, error) {
	if !item.Fixed {
		return s.publishedPage(q, id)
	}
	var p Page
	err := q.QueryRow(`SELECT f.page_id,f.epoch,(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=f.page_id AND a.epoch=f.epoch),h.revision,f.version FROM fixed_share_pages f
 JOIN history h ON h.id=f.history_id AND h.page_id=f.page_id JOIN history_documents d ON d.history_id=h.id AND d.version=f.version
 WHERE f.share_id=? AND f.page_id=?`, item.ID, id).Scan(&p.ID, &p.Epoch, &p.blockEpoch, &p.Revision, &p.document)
	if err == nil && s.loadPage(&p) != nil {
		return Page{}, sql.ErrNoRows
	}
	return p, err
}
