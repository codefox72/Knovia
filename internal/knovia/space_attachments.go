package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

type filePage struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Deleted bool   `json:"deleted,omitempty"`
}

type fileReference struct {
	filePage
	Kind    string `json:"kind"`
	Version int64  `json:"version,omitempty"`
}

type spaceAttachment struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Size       int64           `json:"size"`
	Status     string          `json:"status"`
	Owner      *filePage       `json:"owner,omitempty"`
	References []fileReference `json:"references"`
	Draft      bool            `json:"draft,omitempty"`
	Unused     bool            `json:"unused,omitempty"`
}

// A file's owning page is not necessarily a page that embeds it. Only files
// still owned by this space can be cleaned here. Draft files have a separate
// lifecycle managed by the review workflow.
const ownedSpaceFiles = `SELECT f.id FROM files f JOIN pages p ON p.id=f.page_id WHERE p.space_id=?1
 UNION ALL SELECT id FROM retained_files WHERE space_id=?1`

func (s *Server) spaceAttachments(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	base, manager, err := spaceAccess(tx, u, space)
	if err != nil {
		return err
	}
	pages, err := s.list(tx, "SELECT "+listFields+" FROM pages WHERE space_id=? AND (deleted=0 OR ?)", space, manager)
	if err != nil {
		return err
	}
	if !manager {
		pages, err = permittedPages(tx, u.ID, space, base, pages)
		if err != nil {
			return err
		}
	}
	visible := make(map[int64]Page, len(pages))
	for _, p := range pages {
		visible[p.ID] = p
	}
	retained := manager || allowed(tx, u, 0, space, "download")
	rows, err := tx.Query(`SELECT a.id,a.name,a.page,a.draft,coalesce(o.bytes,-1) FROM (
 SELECT f.id,f.name,f.page_id AS page,0 AS draft FROM files f JOIN pages p ON p.id=f.page_id WHERE p.space_id=?1
 UNION ALL SELECT id,name,0,0 FROM retained_files WHERE space_id=?1
 UNION ALL SELECT f.id,f.name,d.page_id,d.id FROM review_draft_files f JOIN page_review_drafts d ON d.id=f.draft_id
 JOIN pages p ON p.id=d.page_id WHERE p.space_id=?1 AND NOT EXISTS(SELECT 1 FROM files WHERE id=f.id)
 ) a LEFT JOIN storage_objects o ON o.kind='upload' AND o.oid=a.id ORDER BY a.name COLLATE NOCASE,a.id`, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	list := []*spaceAttachment{}
	files := map[string]*spaceAttachment{}
	for rows.Next() {
		var f spaceAttachment
		var owner, draft int64
		if err = rows.Scan(&f.ID, &f.Name, &owner, &draft, &f.Size); err != nil {
			return err
		}
		if !documentVersion.MatchString(f.ID) {
			continue
		}
		if owner != 0 {
			p, ok := visible[owner]
			if !ok || (!manager && !p.Abilities.Has("download")) {
				continue
			}
			f.Owner = &filePage{p.ID, p.Title, p.Deleted}
		} else if !retained {
			continue
		}
		f.Draft = draft != 0
		if f.Draft {
			if _, err = s.attachmentAccess(tx, f.ID, u); errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
		}
		f.References = []fileReference{}
		files[f.ID] = &f
		list = append(list, &f)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if len(files) > 0 {
		if err = spaceFileReferences(tx, space, u, manager, visible, files); err != nil {
			return err
		}
		if manager {
			unused, err := s.unusedAttachments(tx, ownedSpaceFiles, space)
			if err != nil {
				return err
			}
			for id := range unused {
				if f := files[id]; f != nil {
					f.Unused = true
				}
			}
		} else {
			// Download access to an owning page alone must not enumerate
			// unfinished uploads or files referenced only in private content.
			list = slices.DeleteFunc(list, func(f *spaceAttachment) bool { return len(f.References) == 0 })
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// The access check and reference list share one snapshot. Disk checks don't
	// need to hold a database connection. Downloads recheck access independently.
	for _, f := range list {
		if err = r.Context().Err(); err != nil {
			return err
		}
		info, err := os.Lstat(filepath.Join(s.uploads, f.ID))
		switch {
		case os.IsNotExist(err):
			f.Status = "missing"
		case err != nil || !info.Mode().IsRegular():
			f.Status = "unavailable"
		case f.Size >= 0 && info.Size() != f.Size:
			f.Status = "mismatch"
		default:
			f.Status = "ok"
			f.Size = info.Size()
		}
	}
	write(w, 200, map[string]any{"files": list, "manage": manager})
	return nil
}

func spaceFileReferences(tx *sql.Tx, space int64, u User, manager bool, visible map[int64]Page, files map[string]*spaceAttachment) error {
	// Report the most recent matching snapshot per page, not one duplicate per version.
	rows, err := tx.Query(`SELECT r.file_id,p.id,0 FROM pages p JOIN page_documents d ON d.page_id=p.id
 JOIN document_attachment_refs r ON r.page_id=p.id AND r.version=d.version WHERE p.space_id=?1
 UNION ALL SELECT r.file_id,p.id,max(h.id) FROM pages p JOIN history h ON h.page_id=p.id
 JOIN history_documents d ON d.history_id=h.id JOIN document_attachment_refs r ON r.page_id=p.id AND r.version=d.version
 WHERE p.space_id=?1 GROUP BY r.file_id,p.id ORDER BY 3,2`, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var page, version int64
		if err = rows.Scan(&id, &page, &version); err != nil {
			return err
		}
		p, ok := visible[page]
		f := files[id]
		if !ok || f == nil || version != 0 && !manager && !p.Abilities.Has("history") {
			continue
		}
		kind := "current"
		if version != 0 {
			kind = "history"
		}
		f.References = append(f.References, fileReference{filePage{p.ID, p.Title, p.Deleted}, kind, version})
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()

	// References in restricted reviews must protect the file without disclosing
	// the review to a reader who cannot open it.
	reviews, err := tx.Query(`SELECT d.id,d.page_id,`+closedReviewRecord+`,d.html FROM page_review_drafts d
 JOIN pages p ON p.id=d.page_id WHERE p.space_id=?1
 UNION ALL SELECT d.id,d.page_id,`+closedReviewRecord+`,r.html FROM page_review_drafts d
 JOIN pages p ON p.id=d.page_id JOIN page_review_rounds r ON r.draft_id=d.id WHERE p.space_id=?1`, space)
	if err != nil {
		return err
	}
	defer reviews.Close()
	access := map[int64]bool{}
	seen := map[string]map[int64]bool{}
	for reviews.Next() {
		var draft, page int64
		var closed bool
		var html string
		if err = reviews.Scan(&draft, &page, &closed, &html); err != nil {
			return err
		}
		p, ok := visible[page]
		if !ok || p.Deleted {
			continue
		}
		if _, checked := access[draft]; !checked {
			if manager {
				p.Writable = true
				p.ManagePermissions = true
			}
			if closed {
				access[draft], err = canSeeReviewRecord(tx, p, u, draft)
			} else {
				_, err = reviewDraftFileAccess(tx, u, draft, false)
				access[draft] = err == nil
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if !access[draft] {
			continue
		}
		for _, id := range attachmentIDs(html) {
			f := files[id]
			if f == nil || seen[id][page] {
				continue
			}
			if seen[id] == nil {
				seen[id] = map[int64]bool{}
			}
			seen[id][page] = true
			f.References = append(f.References, fileReference{filePage{p.ID, p.Title, false}, "review", 0})
		}
	}
	return reviews.Err()
}

func (s *Server) cleanSpaceAttachments(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	selected := make(map[string]bool, len(in.IDs))
	for _, id := range in.IDs {
		if !documentVersion.MatchString(id) || selected[id] {
			return problem{400, "请求格式无效"}
		}
		selected[id] = true
	}
	if len(selected) == 0 {
		return problem{400, "请确认操作"}
	}
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if !canManagePagePermissions(tx, u, space) {
		return sql.ErrNoRows
	}
	// Never trust a previous listing. Re-evaluate the exact selection under
	// the write transaction, including references the manager cannot inspect.
	encoded, err := json.Marshal(in.IDs)
	if err != nil {
		return err
	}
	unused, err := s.unusedAttachments(tx, "SELECT id FROM ("+ownedSpaceFiles+") WHERE id IN (SELECT value FROM json_each(?2))", space, string(encoded))
	if err != nil {
		return err
	}
	for _, id := range in.IDs {
		if !unused[id] {
			return problem{409, "附件或引用已变化，请刷新后重试"}
		}
	}
	for _, sql := range []string{
		`INSERT INTO deleted_space_files(kind,id) SELECT 'upload',value FROM json_each(?)`,
		`DELETE FROM files WHERE id IN (SELECT value FROM json_each(?))`,
		`DELETE FROM retained_files WHERE id IN (SELECT value FROM json_each(?))`,
	} {
		if _, err = tx.Exec(sql, string(encoded)); err != nil {
			return err
		}
	}
	if err = logSpaceAction(tx, space, u.ID, 0, "cleanAttachments", strconv.Itoa(len(selected))); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.cleanupDeletedSpaceFiles()
	write(w, 200, nil)
	return nil
}
