package knovia

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Archive is orthogonal to trash, publication and history retention. A single
// row survives trash and restore and is removed only on unarchive or purge.
const pageArchiveSchema = `
CREATE TABLE IF NOT EXISTS workspace_schema(
 id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL,min_reader INTEGER NOT NULL
);
INSERT OR IGNORE INTO workspace_schema VALUES(1,2,2);
CREATE TABLE IF NOT EXISTS page_archives(
 page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE,
 batch_id TEXT NOT NULL,archived_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS page_archive_epochs(
 page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE,
 epoch INTEGER NOT NULL, block_epoch INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS archive_share_exclusions(
 share_id INTEGER NOT NULL REFERENCES external_shares ON DELETE CASCADE,
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 PRIMARY KEY(share_id,page_id)
);
CREATE INDEX IF NOT EXISTS excluded_archive_page ON archive_share_exclusions(page_id);
CREATE TABLE IF NOT EXISTS archive_restore_locations(
 page_id INTEGER PRIMARY KEY REFERENCES trash_batches(page_id) ON DELETE CASCADE
);
-- The previous reader unconditionally attempted this seed on every open.
-- Guard that first write before it can bypass the archive and share rules.
CREATE TRIGGER IF NOT EXISTS require_archive_reader BEFORE INSERT ON backup_identity
 WHEN EXISTS(SELECT 1 FROM backup_identity) AND
 (EXISTS(SELECT 1 FROM page_archives) OR EXISTS(SELECT 1 FROM archive_share_exclusions)
 OR EXISTS(SELECT 1 FROM page_archive_epochs) OR EXISTS(SELECT 1 FROM archive_restore_locations)) BEGIN
 SELECT raise(ABORT,'Knovia data requires an archive-aware version');
END;
`

// Check both workspace startup and offline backup verification before running
// migrations. Older databases have none of these tables. Partial archive
// metadata must never be silently replaced by empty tables.
func checkWorkspaceReader(ctx context.Context, db *sql.DB) error {
	var tables int
	var locations bool
	var taskTables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('published_tasks','draft_tasks','task_cycles','task_feedback','task_reminders','task_documents','task_usage')`).Scan(&taskTables); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='archive_restore_locations')
 FROM sqlite_schema WHERE type='table' AND name IN ('workspace_schema','page_archives','page_archive_epochs','archive_share_exclusions')`).Scan(&tables, &locations); err != nil {
		return err
	}
	if tables == 0 && !locations && taskTables == 0 {
		return nil
	}
	var reader int
	if tables != 4 || db.QueryRowContext(ctx, "SELECT min_reader FROM workspace_schema WHERE id=1 AND version>=min_reader").Scan(&reader) != nil ||
		!((reader == 1 && !locations || reader == 2 && locations) && taskTables == 0 || reader == 3 && locations && taskTables == 7) {
		return errors.New("unsupported Knovia workspace schema")
	}
	return nil
}

func upgradePageArchive(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A v1 guard did not protect surviving block epochs. Replace it inside
	// the same transaction that raises the minimum reader.
	var upgrading bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='workspace_schema') AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='archive_restore_locations')").Scan(&upgrading); err != nil {
		return err
	}
	if upgrading {
		if _, err = tx.Exec("DROP TRIGGER IF EXISTS require_archive_reader; UPDATE workspace_schema SET version=max(2,version),min_reader=2 WHERE id=1"); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(pageArchiveSchema + taskSchema); err != nil {
		return err
	}
	if upgrading {
		// A v1 purge detached the branch but retained its original trash
		// path. Require review for ambiguous paths, including renamed spaces.
		if _, err = tx.Exec(`WITH RECURSIVE archived(id) AS (
 SELECT a.page_id FROM page_archives a JOIN pages p ON p.id=a.page_id WHERE p.deleted
 UNION SELECT p.parent_id FROM pages p JOIN archived a ON a.id=p.id WHERE p.parent_id IS NOT NULL
 ), affected(id) AS (
 SELECT p.id FROM pages p JOIN spaces s ON s.id=p.space_id JOIN archived a ON a.id=p.id
 LEFT JOIN trash_paths t ON t.page_id=p.id
 WHERE p.parent_id IS NULL AND p.deleted AND coalesce(t.path,'')<>s.name || ' / ' || p.title
 UNION SELECT p.id FROM pages p JOIN affected a ON p.parent_id=a.id WHERE p.deleted
 ) INSERT INTO archive_restore_locations SELECT page_id FROM trash_batches WHERE page_id IN (SELECT id FROM affected)`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type archiveRequest struct {
	PageIDs, ExpectedIDs     []int64
	LargeBranch              bool
	UserID, PageID, Expires  int64
	Restore, Branch, Confirm bool
	Preview                  string
}

type archiveItem struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Draft           bool   `json:"draft"`
	Tasks           int    `json:"tasks"`
	version         string
	revision, epoch int64
}

type archivePlan struct {
	nodes   []archiveNode
	Batches []archiveBatch `json:"batches,omitempty"`
	Bytes   int64          `json:"bytes"`
	Items   []archiveItem  `json:"items"`
	Count   int            `json:"count"`
	Tasks   int            `json:"tasks"`
	Drafts  int            `json:"drafts"`
	Shares  []archiveShare `json:"shares"`
	implicitSharePlan
	Preview string `json:"preview"`
	Expires int64  `json:"expires"`
}

var archiveConflict = problem{409, "页面、权限或分享范围已变化，请重新预览归档操作"}

// Sign the complete operation, including the original tree and live ACLs.
// No private permission rules, unpublished titles or link tokens leave here.
func planPageArchive(tx *sql.Tx, space int64, in archiveRequest) (archivePlan, error) {
	out := archivePlan{Expires: in.Expires, Shares: []archiveShare{}}
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	enc := json.NewEncoder(mac)
	nodes, err := in.readNodes(tx, space)
	if err != nil {
		return out, err
	}
	covering, batches, err := in.selection(nodes)
	if err != nil {
		return out, err
	}
	out.nodes = nodes
	if len(batches) != 0 {
		out.Batches = batches
		out.Expires = 0
		for _, part := range batches {
			out.Count += part.Count
		}
		return out, nil
	}
	var members string
	err = tx.QueryRow(`SELECT json_group_array(json_array(m.user_id,s.user_id IS NULL,g.user_id IS NOT NULL,
   EXISTS(SELECT 1 FROM space_bans WHERE space_id=m.space_id AND user_id=m.user_id),
   (SELECT json_group_array(group_id ORDER BY group_id) FROM group_users WHERE user_id=m.user_id))
   ORDER BY m.user_id) FROM space_memberships m
   LEFT JOIN suspended_users s ON s.user_id=m.user_id LEFT JOIN active_managers g USING(space_id,user_id)
   WHERE m.space_id=?1`, space).Scan(&members)
	if err != nil {
		return out, err
	}
	if err = enc.Encode([]any{"page.archive", space, in.UserID, in.PageID, in.PageIDs, in.ExpectedIDs, in.LargeBranch, in.Restore, in.Branch, in.Expires, members}); err != nil {
		return out, err
	}
	pages := newArchivePageSnapshot(tx)
	var ids, roots []int64
	for _, node := range nodes {
		id := node.ID
		p, err := pages.read(space, id, in.UserID)
		if err != nil {
			return out, err
		}
		if err = enc.Encode([]any{p, node}); err != nil {
			return out, err
		}
		if covering[id] == 0 {
			continue
		}
		if covering[id] == id {
			roots = append(roots, id)
		}
		out.Bytes += node.Bytes
		if p.Draft != 0 {
			out.Drafts++
		}
		ids = append(ids, id)
		out.Items = append(out.Items, archiveItem{ID: id, Title: p.Title, Draft: p.Draft != 0, version: p.Version, epoch: p.Epoch, revision: p.Revision})
	}
	out.Count = len(out.Items)
	if in.Restore {
		err = out.planExclusions(pages, space, ids, enc)
	} else {
		err = out.planShares(pages, space, roots, ids, enc)
	}
	if err != nil {
		return out, err
	}
	out.Preview = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

// Only published, immutable documents contribute to the preview. Their file
// versions are signed and revalidated without parsing HTML on the writer.
func (s *Server) countArchiveTasks(r *http.Request, out *archivePlan) error {
	for i := range out.Items {
		if err := r.Context().Err(); err != nil {
			return err
		}
		p := &out.Items[i]
		doc, err := s.loadDocument(p.ID, p.version)
		if err != nil {
			return err
		}
		z := html.NewTokenizer(strings.NewReader(doc.HTML))
		for {
			kind := z.Next()
			if kind == html.ErrorToken {
				break
			}
			if kind != html.StartTagToken {
				continue
			}
			name, attr := z.TagName()
			if string(name) != "li" {
				continue
			}
			task, done := false, false
			for attr {
				key, value, next := z.TagAttr()
				switch string(key) {
				case "data-type":
					task = string(value) == "taskItem"
				case "data-checked":
					done = string(value) == "true"
				}
				attr = next
			}
			if task && !done {
				p.Tasks++
				out.Tasks++
			}
		}
	}
	return nil
}

func (s *Server) pageArchive(preview bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, u User) error {
		var in archiveRequest
		w.Header().Set("Cache-Control", "private, no-store")
		r.Body = maxRequestBody(w, r.Body, 1<<20)
		if err := read(w, r, &in); err != nil {
			return err
		}
		space := pageID(r)
		if space <= 0 || in.UserID != u.ID {
			return sql.ErrNoRows
		}
		if err := in.normalize(); err != nil {
			return err
		}
		db := s.db
		if preview {
			db = s.readers
			s.documentWrites.RLock()
			defer s.documentWrites.RUnlock()
		}
		tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: preview})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyManagementScope(tx, r, u, space); err != nil {
			return err
		}
		var batch string
		if preview {
			in.Expires = time.Now().Unix() + 300
		} else {
			if !in.Confirm || in.Preview == "" {
				return archiveConflict
			}
			// A replay after a lost response returns just the receipt. Audit rows
			// are committed atomically with the archive and share transitions.
			data, err := json.Marshal([]any{"page.archive", space, in})
			if err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			batch = hex.EncodeToString(digest[:])
			var count int
			if err = tx.QueryRow(`SELECT count(*) FROM audit_events WHERE space_id=? AND actor_id=? AND request_id=?
   AND action IN ('page.archive','page.unarchive')`, space, u.ID, batch).Scan(&count); err != nil {
				return err
			}
			if count > 0 {
				if err = tx.Commit(); err != nil {
					return err
				}
				write(w, 200, map[string]any{"count": count, "batchId": batch})
				return nil
			}
			if in.Expires <= time.Now().Unix() {
				return archiveConflict
			}
		}
		out, err := planPageArchive(tx, space, in)
		if err != nil {
			return err
		}
		if preview {
			if err = tx.Commit(); err != nil {
				return err
			}
			if err = s.countArchiveTasks(r, &out); err != nil {
				return err
			}
			if err = s.recheckArchivePreview(r, u, space, in, out); err != nil {
				return err
			}
			write(w, 200, out)
			return nil
		}
		if !hmac.Equal([]byte(in.Preview), []byte(out.Preview)) || out.Drafts != 0 || out.Count == 0 || in.Expires <= time.Now().Unix() {
			return archiveConflict
		}
		if err = out.excludeImplicitChapters(tx, u.ID, space, batch); err != nil {
			return err
		}
		for _, link := range out.Shares {
			if err = link.apply(tx, u.ID, batch); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		for _, item := range out.Items {
			if err = item.apply(tx, space, u.ID, batch, now, in.Restore); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		for _, item := range out.Items {
			s.collab.publish(item.ID, revisionNotice{Revision: item.revision, Epoch: item.epoch + 1})
		}
		write(w, 200, map[string]any{"count": out.Count, "batchId": batch})
		return nil
	}
}

func (p archiveItem) apply(tx *sql.Tx, space, actor int64, batch string, now int64, restore bool) error {
	action := "page.archive"
	if restore {
		action = "page.unarchive"
		if _, err := tx.Exec("DELETE FROM page_archives WHERE page_id=?", p.ID); err != nil {
			return err
		}
		page := Page{ID: p.ID, Space: space, Revision: p.revision}
		v, err := readVerification(tx, page, 0, now)
		if err != nil {
			return err
		}
		if v.Status != "off" {
			if err = refreshVerificationNotice(tx, page, v, false); err != nil {
				return err
			}
		}
		if err = refreshPageFeedback(tx, page); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec("INSERT INTO page_archives(page_id,batch_id,archived_at) VALUES(?,?,?)", p.ID, batch, now); err != nil {
			return err
		}
		// Retain subscriptions and delivered verification/feedback receipts, but
		// never replay queued messages or pending digest entries on restore.
		for _, stmt := range []string{
			"UPDATE page_owners SET remind_at=0 WHERE page_id=?",
			"DELETE FROM page_watch_pending WHERE page_id=?",
			"DELETE FROM page_watch_digests WHERE page_id=?",
			"DELETE FROM group_outbox WHERE page_id=?",
			`DELETE FROM notification_outbox WHERE (user_id,kind,alert_id) IN
 (SELECT user_id,kind,id FROM activity_alerts WHERE page_id=? AND kind IN ('pageVerification','pageFeedback','pageTask'))`,
		} {
			if _, err := tx.Exec(stmt, p.ID); err != nil {
				return err
			}
		}
	}
	// The body did not change. Preserve relative comment anchors across the
	// new editing epoch while rejecting every old editor, including source.
	if _, err := tx.Exec(`UPDATE comment_anchors SET anchor=json_set(anchor,'$[0]',?1)
 WHERE comment_id IN (SELECT id FROM comments WHERE page_id=?2)
 AND CASE WHEN json_valid(anchor) THEN json_extract(anchor,'$[0]')=?3 END`, p.epoch+1, p.ID, p.epoch); err != nil {
		return err
	}
	// Carry the legacy anchor namespace only across archive transitions.
	// A real replacement advances the epoch without advancing this mapping.
	if _, err := tx.Exec(`INSERT INTO page_archive_epochs(page_id,epoch,block_epoch) VALUES(?1,?2+1,?2)
 ON CONFLICT(page_id) DO UPDATE SET epoch=excluded.epoch,
 block_epoch=CASE WHEN page_archive_epochs.epoch=?2 THEN page_archive_epochs.block_epoch ELSE ?2 END`, p.ID, p.epoch); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE pages SET epoch=epoch+1 WHERE id=?", p.ID); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields)
 VALUES(?,?,?,'web','page',?,?,'success',?,?,'archived,epoch')`, rand.Text(), space, actor, p.ID, action, batch, batch)
	return err
}

// Run only on the authorized projection. A hidden parent is already severed
// here, so neither the placeholder nor an archived-only leaf reveals its ID.
func archiveTree(pages []Page) []Page {
	parents := map[int64]int64{}
	for _, p := range pages {
		if p.ArchivedAt != 0 {
			parents[p.ID] = p.Parent
		}
	}
	if len(parents) == 0 {
		return pages
	}
	visible := map[int64]bool{}
	for _, p := range pages {
		if p.ArchivedAt != 0 {
			continue
		}
		for id := p.Parent; id != 0 && !visible[id]; id = parents[id] {
			visible[id] = true
		}
	}
	result := pages[:0]
	for _, p := range pages {
		if p.ArchivedAt != 0 {
			if !visible[p.ID] {
				continue
			}
			p = Page{ID: p.ID, Space: p.Space, Parent: p.Parent, ArchivedAt: p.ArchivedAt, Abilities: limitFrozenAbilities(p.Abilities, true)}
		}
		result = append(result, p)
	}
	return result
}
