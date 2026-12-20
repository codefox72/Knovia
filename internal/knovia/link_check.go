package knovia

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	linkPageLimit      = 16
	linkReferenceLimit = 64
	linkAnchorLimit    = 8
	// Cap the DOM expansion of unusually large or malformed documents.
	linkHTMLLimit  = 2 << 20
	linkBatchBytes = 4 << 20
)

type linkIssue struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Revision int64  `json:"revision"`
	Position int    `json:"position"`
	Block    string `json:"block,omitempty"`
	Kind     string `json:"kind"`
	Reason   string `json:"reason"`
}

type linkReport struct {
	Items      []linkIssue `json:"items"`
	Pages      int         `json:"pages"`
	References int         `json:"references"`
	CheckedAt  int64       `json:"checkedAt"`
	Next       string      `json:"next"`
}

type linkCursor struct {
	id, revision int64
	offset       int
}

func (c linkCursor) String() string { return fmt.Sprintf("%d.%d.%d", c.id, c.revision, c.offset) }

type linkBatch struct {
	s        *Server
	ctx      context.Context
	space    int64
	site     pageLinkSite
	bytes    int
	anchors  map[int64]map[string]bool
	statuses map[linkReference]string
}

// Space managers have read and download on all pages in this space. A
// target outside this boundary is indistinguishable from a purged target.
func (b *linkBatch) fileStatus(id string) (string, error) {
	var local bool
	err := b.s.readers.QueryRowContext(b.ctx, `SELECT EXISTS(
 SELECT 1 FROM files f JOIN pages p ON p.id=f.page_id WHERE f.id=?1 AND p.space_id=?2
 UNION ALL SELECT 1 FROM retained_files WHERE id=?1 AND space_id=?2)`, id, b.space).Scan(&local)
	if err != nil || !local {
		return "unavailable", err
	}
	info, err := os.Lstat(filepath.Join(b.s.uploads, id))
	if os.IsNotExist(err) {
		return "missingAttachment", nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "unavailable", nil
	}
	return "", nil
}

var linkBatchFull = errors.New("link batch full")

func (b *linkBatch) check(ref linkReference) (string, error) {
	ref.block = ""
	if reason, ok := b.statuses[ref]; ok {
		return reason, nil
	}
	reason, err := b.resolve(ref)
	if err == nil {
		b.statuses[ref] = reason
	}
	return reason, err
}

func (b *linkBatch) read(p *Page) bool {
	if err := b.s.loadPage(p); err != nil {
		// A decode failure can follow a full file read without returning any
		// content to measure. Resume further documents in the next batch.
		b.bytes = linkBatchBytes
		return false
	}
	b.bytes += len(p.HTML) + len(p.Body) + len(p.State)
	return len(p.HTML) <= linkHTMLLimit
}

func (b *linkBatch) resolve(ref linkReference) (string, error) {
	switch ref.kind {
	case "web":
		if ref.malformed {
			return "invalidURL", nil
		}
		return "", nil
	case "attachment":
		return b.fileStatus(ref.file)
	}
	var p Page
	p.ID = ref.page
	var retained bool
	err := b.s.readers.QueryRowContext(b.ctx, `SELECT p.deleted,p.epoch,(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=p.id AND a.epoch=p.epoch),coalesce(d.version,''),
 CASE WHEN d.page_id IS NULL AND ?3 THEN p.html ELSE '' END,
 coalesce(t.expires_at>unixepoch(),1)
 FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id LEFT JOIN page_trash t ON t.page_id=p.id
 WHERE p.id=?1 AND p.space_id=?2`, ref.page, b.space, ref.kind == "anchor").Scan(&p.Deleted, &p.Epoch, &p.blockEpoch, &p.document, &p.HTML, &retained)
	if errors.Is(err, sql.ErrNoRows) {
		return "unavailable", nil
	}
	if err != nil {
		return "", err
	}
	if p.Deleted {
		if retained {
			return "trash", nil
		}
		return "deleted", nil
	}
	if ref.kind == "page" {
		return "", nil
	}
	if ref.malformed {
		return "missingAnchor", nil
	}
	anchors, cached := b.anchors[p.ID]
	if !cached {
		if len(b.anchors) >= linkAnchorLimit {
			return "", linkBatchFull
		}
		if b.read(&p) {
			anchors, err = linkAnchors(p)
			if err != nil {
				anchors = nil
			}
		}
		b.anchors[p.ID] = anchors
	}
	if anchors == nil {
		return "unavailable", nil
	}
	if !anchors[ref.anchor] {
		return "missingAnchor", nil
	}
	return "", nil
}

func (b *linkBatch) inspect(p Page, skip int, result *linkReport) error {
	issue := func(ref linkReference, position int, reason string) {
		result.Items = append(result.Items, linkIssue{p.ID, p.Title, p.Revision, position, ref.block, ref.kind, reason})
	}
	left := linkReferenceLimit - result.References
	var links []linkReference
	var err error
	readable := b.read(&p)
	if readable {
		links, err = b.s.versionLinks(b.site, p, skip, left+1)
	}
	if !readable || err != nil {
		issue(linkReference{kind: "source"}, 0, "unreadable")
	}
	for i, ref := range links {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		// Always make progress even if the source alone consumed the byte
		// budget. Further page, web and file checks need no document reads.
		if i == left || i > 0 && ref.kind == "anchor" && b.bytes >= linkBatchBytes {
			result.Next = linkCursor{p.ID, p.Revision, skip + i}.String()
			return nil
		}
		reason, err := b.check(ref)
		if err == linkBatchFull {
			result.Next = linkCursor{p.ID, p.Revision, skip + i}.String()
			return nil
		}
		if err != nil {
			return err
		}
		result.References++
		if reason != "" {
			issue(ref, skip+i+1, reason)
		}
	}
	result.Pages++
	return nil
}

func (s *Server) linkCheck(w http.ResponseWriter, r *http.Request, u User) error {
	q, space := r.URL.Query(), pageID(r)
	if space <= 0 || q.Get("userId") != strconv.FormatInt(u.ID, 10) {
		return sql.ErrNoRows
	}
	cursor := linkCursor{id: math.MaxInt64}
	if q.Has("cursor") {
		raw := q.Get("cursor")
		_, err := fmt.Sscanf(raw, "%d.%d.%d", &cursor.id, &cursor.revision, &cursor.offset)
		if err != nil || cursor.id <= 0 || cursor.revision < 0 || cursor.offset < 0 ||
			cursor.offset > linkHTMLLimit || raw != cursor.String() {
			return invalidSearchFilters
		}
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodHead {
		return s.recheckManagementScope(r, u, space)
	}
	select {
	case s.linkCheckSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	release := sync.OnceFunc(func() { <-s.linkCheckSlot })
	defer release()
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	// Seek on live_pages_by_space. Release the read transaction before
	// touching files or parsing any HTML. No save or cleanup lock is held.
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.title,p.revision,p.epoch,(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=p.id AND a.epoch=p.epoch),coalesce(d.version,''),CASE WHEN d.page_id IS NULL THEN p.html ELSE '' END
 FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
 WHERE p.space_id=? AND p.deleted=0 AND p.id<=? ORDER BY p.id DESC LIMIT ?`, space, cursor.id, linkPageLimit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	var sources []Page
	for rows.Next() {
		var p Page
		if err = rows.Scan(&p.ID, &p.Title, &p.Revision, &p.Epoch, &p.blockEpoch, &p.document, &p.HTML); err != nil {
			return err
		}
		sources = append(sources, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	batch := linkBatch{
		s: s, ctx: ctx, space: space, site: site,
		anchors: make(map[int64]map[string]bool), statuses: make(map[linkReference]string),
	}
	result := linkReport{Items: []linkIssue{}}
	for i, p := range sources {
		if err = ctx.Err(); err != nil {
			return err
		}
		if i == linkPageLimit || batch.bytes >= linkBatchBytes || result.References == linkReferenceLimit {
			result.Next = linkCursor{p.ID, p.Revision, 0}.String()
			sources = sources[:i]
			break
		}
		skip := 0
		if p.ID == cursor.id && p.Revision == cursor.revision {
			skip = cursor.offset
		}
		if err = batch.inspect(p, skip, &result); err != nil {
			return err
		}
		if result.Next != "" {
			sources = sources[:i+1]
			break
		}
	}
	release()
	if err = s.verifyLinkSources(r, u, space, sources); err != nil {
		return err
	}
	result.CheckedAt = time.Now().Unix()
	write(w, 200, result)
	return nil
}

// A concurrent save, move, purge or loss of authority must never release
// stale source content. This final snapshot only does bounded point reads.
func (s *Server) verifyLinkSources(r *http.Request, u User, space int64, sources []Page) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	for _, p := range sources {
		var current bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
  WHERE p.id=? AND p.space_id=? AND p.deleted=0 AND p.revision=? AND coalesce(d.version,'')=?)`, p.ID, space, p.Revision, p.document).Scan(&current); err != nil {
			return err
		}
		if !current {
			return errBulkChanged
		}
	}
	return nil
}
