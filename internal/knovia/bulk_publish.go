package knovia

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

type bulkDestination struct{ Space, Parent int64 }

type bulkPage struct {
	Page
	refs  []string
	links map[scopedPageLink]bool
	files []attachment
	size  int64
}

type bulkDocumentWriter func(int64, string, string, string, string) (string, error)

// Allocating the whole range in a committed transaction makes its on-disk paths
// exclusive to this operation, including when it is cancelled or the server stops.
func reservePageIDs(tx *sql.Tx, count int) (int64, error) {
	var first int64
	err := tx.QueryRow("UPDATE page_number SET latest=latest+? WHERE singleton=1 RETURNING latest-?+1", count, count).Scan(&first)
	return first, err
}

type bulkBatch struct {
	indexTags                       bool
	imported                        bool
	s                               *Server
	pages                           []bulkPage
	stage                           string
	fileReservation, docReservation string
	fileBytes, docBytes             int64
	sizes                           map[string]int64
	// Unknown commit outcomes must leave all files, including the staging links
	// needed by recovery, until SQLite's committed references can be inspected.
	attempted, committed bool
}

func (b *bulkBatch) stagePath(id string) (string, error) {
	if b.stage == "" {
		root := filepath.Join(b.s.uploads, ".bulk-staging")
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", err
		}
		if err := syncDirectory(b.s.uploads); err != nil {
			return "", err
		}
		dir, err := os.MkdirTemp(root, "batch-")
		if err != nil {
			return "", err
		}
		b.stage = dir
		if err := syncDirectory(root); err != nil {
			return "", err
		}
	}
	return filepath.Join(b.stage, id), nil
}

func (p *bulkPage) prepareDocument(write bulkDocumentWriter) error {
	p.refs = attachmentIDs(p.HTML)
	p.links = indexedPageLinks(p.HTML)
	v, err := write(p.ID, p.Title, p.HTML, p.Body, "")
	p.document = v
	return err
}

func (b *bulkBatch) installUploads(ctx context.Context) error {
	if b.stage == "" {
		return nil
	}
	// Persist the staging names before installing a second hard link under each
	// final name. Recovery can identify exactly the files belonging to this batch.
	if err := syncDirectory(b.stage); err != nil {
		return err
	}
	for _, p := range b.pages {
		for _, f := range p.files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := os.Link(filepath.Join(b.stage, f.id), filepath.Join(b.s.uploads, f.id)); err != nil {
				return err
			}
		}
	}
	return syncDirectory(b.s.uploads)
}

func (b *bulkBatch) reserve(r *http.Request, space, user, size int64) error {
	key, total, fileSize := &b.fileReservation, &b.fileBytes, size
	if user == 0 {
		key, total, fileSize = &b.docReservation, &b.docBytes, 0
	}
	if *key == "" {
		id, err := token()
		if err != nil {
			return err
		}
		*key = id
	}
	*total += size
	return b.s.reserveBytes(r, *key, space, user, *total, fileSize, size)
}

func (b *bulkBatch) close() {
	if !b.committed {
		b.s.releaseReservation(b.fileReservation)
		b.s.releaseReservation(b.docReservation)
	}
	if b.attempted && !b.committed {
		return
	}
	if !b.committed {
		for _, p := range b.pages {
			if p.ID > 0 {
				_ = os.RemoveAll(filepath.Join(b.s.documents, strconv.FormatInt(p.ID, 10)))
			}
		}
	}
	if b.stage == "" {
		return
	}
	if b.committed {
		_ = os.RemoveAll(b.stage)
	} else {
		_ = b.s.cleanBulkStage(b.stage)
	}
}

// Recovery runs under the exclusive data-directory lock before HTTP starts.
func (s *Server) recoverBulkUploads() error {
	root := filepath.Join(s.uploads, ".bulk-staging")
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "batch-") {
			if err := s.cleanBulkStage(filepath.Join(root, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) cleanBulkStage(dir string) error {
	if !s.reclamation.begin() {
		return nil
	}
	defer s.reclamation.end()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !documentVersion.MatchString(id) {
			continue
		}
		installed := filepath.Join(s.uploads, id)
		dest, err := os.Lstat(installed)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		staged, err := entry.Info()
		if err != nil {
			return err
		}
		if !os.SameFile(staged, dest) {
			continue
		}
		var keep bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM files WHERE id=? UNION ALL SELECT 1 FROM retained_files WHERE id=?
                    UNION ALL SELECT 1 FROM detached_files WHERE id=? UNION ALL SELECT 1 FROM review_draft_files WHERE id=?)`, id, id, id, id).Scan(&keep); err != nil {
			return err
		}
		if keep {
			continue
		}
		if err := os.Remove(installed); err != nil {
			return err
		}
	}
	if err := syncDirectory(s.uploads); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (s *Server) bulkTarget(tx *sql.Tx, u User, d bulkDestination) (Page, error) {
	if d.Parent == 0 {
		var err error
		if !allowed(tx, u, 0, d.Space, "create") {
			err = sql.ErrNoRows
		}
		return Page{}, err
	}
	p, err := s.live(tx, u, d.Parent, false)
	if err == nil && !p.Abilities.Has("create") {
		return Page{}, sql.ErrNoRows
	}
	if err == nil && p.Space != d.Space {
		err = problem{400, "无效的目标空间"}
	}
	return p, err
}

var errBulkChanged = problem{409, "页面或目录已变更，请刷新后重试"}

// All page IDs exist before setting parents and links, even for out-of-order ZIP
// entries or a subtree whose parent has a higher ID than its children.
func (b *bulkBatch) publish(r *http.Request, u User, d bulkDestination, history bool, check func(*sql.Tx, User) error) error {
	return b.publishTo(r, u, &d, history, check)
}

// A space template creates its destination in the same transaction as its pages.
func (b *bulkBatch) publishTo(r *http.Request, u User, d *bulkDestination, history bool, check func(*sql.Tx, User) error) error {
	if err := b.installUploads(r.Context()); err != nil {
		return err
	}
	b.s.documentWrites.RLock()
	defer b.s.documentWrites.RUnlock()
	tx, finish, err := b.s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if err = check(tx, u); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM storage_objects WHERE kind='reserved' AND oid IN (?,?)", b.fileReservation, b.docReservation); err != nil {
		return err
	}
	created := time.Now().Unix()
	for _, p := range b.pages {
		if _, err = tx.Exec("INSERT INTO pages(id,space_id,title,tags,body,sort,updated) VALUES(?,?,?,?,?,?,?)", p.ID, d.Space, p.Title, p.Tags, p.Body, p.Sort, created); err != nil {
			return err
		}
		if err = recordPageCreation(tx, p.ID, u.ID, created); err != nil {
			return err
		}
	}
	for _, p := range b.pages {
		if p.Parent != 0 {
			if _, err = tx.Exec("UPDATE pages SET parent_id=? WHERE id=?", p.Parent, p.ID); err != nil {
				return err
			}
		}
		if err = pointIndexedDocument(tx, p.ID, p.document, p.refs); err != nil {
			return err
		}
		if err = putObject(tx, "document", p.document, p.ID, d.Space, 0, p.size); err != nil {
			return err
		}
		if err = insertPageLinks(tx, p.ID, p.links); err != nil {
			return err
		}
		for _, f := range p.files {
			n := b.sizes[f.id]
			if err = checkFileSize(tx, n); err != nil {
				return err
			}
			if err = putObject(tx, "upload", f.id, p.ID, d.Space, u.ID, n); err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO files(id,page_id,name,mime) VALUES(?,?,?,?)", f.id, p.ID, f.name, f.mime); err != nil {
				return err
			}
		}
		if history {
			if err = b.s.recordHistoryEdit(tx, Page{ID: p.ID}, u.ID); err != nil {
				return err
			}
		}
	}
	if b.indexTags {
		for _, p := range b.pages {
			for _, name := range pageTags(p.Tags) {
				if _, err = tx.Exec("INSERT INTO page_tag_links(page_id,tag_key,display) VALUES(?,?,?)", p.ID, normalizePageTag(name), name); err != nil {
					return err
				}
			}
		}
	}
	if len(b.s.groupHooks) > 0 {
		for _, p := range b.pages {
			if err = b.s.queueGroupEvent(tx, p.ID, "published"); err != nil {
				return err
			}
		}
	}
	if err = recordBulkPageWatches(tx, b.pages, d.Space, created, b.imported); err != nil {
		return err
	}
	if d.Parent != 0 {
		ids := make([]int64, len(b.pages))
		for i, p := range b.pages {
			ids[i] = p.ID
		}
		if err = shareNewChapters(tx, d.Space, d.Parent, u.ID, ids); err != nil {
			return err
		}
	}
	var uploader int64
	if b.fileBytes > 0 {
		uploader = u.ID
	}
	if err = b.s.checkStorage(tx, d.Space, uploader, 0, true); err != nil {
		return err
	}
	b.attempted = true
	err = tx.Commit()
	finish()
	b.committed = err == nil
	return err
}

func (s *Server) publishImport(r *http.Request, u User, space int64, entries []importEntry, assets map[string][]byte, write bulkDocumentWriter) error {
	d := bulkDestination{Space: space}
	check := func(tx *sql.Tx, u User) error {
		if !allowed(tx, u, 0, d.Space, "import") {
			return sql.ErrNoRows
		}
		_, err := s.bulkTarget(tx, u, d)
		return err
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if err := check(tx, u); err != nil {
		return err
	}
	first, err := reservePageIDs(tx, len(entries))
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	finish()
	s.storageWork.RLock()
	defer s.storageWork.RUnlock()
	b := bulkBatch{s: s, imported: true, sizes: map[string]int64{}, pages: make([]bulkPage, len(entries))}
	defer b.close()
	byPath, byStem := map[string]int64{}, map[string]int64{}
	for i, e := range entries {
		if byPath[e.path] != 0 {
			return problem{400, "导入包有同名页面"}
		}
		id := first + int64(i)
		byPath[e.path] = id
		byStem[strings.TrimSuffix(e.path, path.Ext(e.path))] = id
	}
	created := time.Now().Unix()
	for i, e := range entries {
		if err := r.Context().Err(); err != nil {
			return err
		}
		p := &b.pages[i]
		p.Page = Page{ID: byPath[e.path], Parent: byStem[path.Dir(e.path)], Title: e.title, Sort: created}
		local := map[string]string{}
		rendered, err := rewriteReferences(e.html, func(raw string) (string, error) {
			href, err := url.Parse(raw)
			if err != nil || href.Scheme != "" || href.Host != "" || href.Path == "" || strings.HasPrefix(href.Path, "/") {
				return raw, nil
			}
			key := path.Join(path.Dir(e.path), href.Path)
			if id := byPath[key]; id != 0 {
				return fmt.Sprintf("/?page=%d", id), nil
			}
			content, ok := assets[key]
			if !ok {
				return raw, nil
			}
			id, ok := local[key]
			if !ok {
				id, err = token()
				if err != nil {
					return "", err
				}
				dest, err := b.stagePath(id)
				if err != nil {
					return "", err
				}
				b.sizes[id] = int64(len(content))
				if err = b.reserve(r, d.Space, u.ID, b.sizes[id]); err != nil {
					return "", err
				}
				if err := writeDocumentFile(dest, content); err != nil {
					return "", err
				}
				p.files = append(p.files, attachment{id, safeFilename(key), http.DetectContentType(content)})
				local[key] = id
			}
			return "/files/" + id, nil
		})
		if err != nil {
			return err
		}
		p.HTML, err = s.cleanPageHTML(rendered)
		if err != nil {
			return err
		}
		p.Body = plain(p.HTML)
		if err = p.prepareDocument(write); err != nil {
			return err
		}
		p.size, err = s.documentSize(p.ID, p.document)
		if err != nil {
			return err
		}
		if err = b.reserve(r, d.Space, 0, p.size); err != nil {
			return err
		}
	}
	return b.publish(r, u, d, true, check)
}

type copyFile struct {
	owner int64
	attachment
}
type copyManifest struct {
	target   Page
	site     pageLinkSite
	pages    []Page
	files    []copyFile
	excluded []string // IDs for detecting concurrent upload changes only
}

const liveCopyTree = `WITH RECURSIVE tree(id) AS (
    SELECT id FROM pages WHERE id=? AND deleted=0
    UNION ALL SELECT p.id FROM pages p JOIN tree ON p.parent_id=tree.id WHERE p.deleted=0
) `

func (s *Server) copyManifest(tx *sql.Tx, r *http.Request, u User, root int64, d bulkDestination) (copyManifest, error) {
	var m copyManifest
	src, err := s.live(tx, u, root, false)
	if err != nil {
		return m, err
	}
	if err = checkBranch(tx, u, root, "copy", false); err != nil {
		return m, err
	}
	restricted, err := subtreeRestricted(tx, root)
	if err != nil {
		return m, err
	}
	if d.Space != src.Space && (!src.ManagePermissions || !canManagePagePermissions(tx, u, d.Space)) {
		return m, sql.ErrNoRows
	}
	if src.Restricted || restricted {
		return m, problem{409, "受限页面或包含受限页面的目录不能复制"}
	}
	dst, err := s.bulkTarget(tx, u, d)
	if err != nil {
		return m, err
	}
	m.target = Page{ID: dst.ID, Parent: dst.Parent, Space: dst.Space, Title: dst.Title, Tags: dst.Tags, Sort: dst.Sort, Revision: dst.Revision, Epoch: dst.Epoch, document: dst.document, Restricted: dst.Restricted}
	m.site, err = s.pageLinkSite(tx, r)
	if err != nil {
		return m, err
	}
	rows, err := tx.Query(liveCopyTree+`SELECT p.id,p.space_id,coalesce(p.parent_id,0),p.title,p.sort,p.tags,p.revision,p.epoch,(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=p.id AND a.epoch=p.epoch),coalesce(d.version,''),
        CASE WHEN d.version IS NULL THEN p.html ELSE '' END, CASE WHEN d.version IS NULL THEN p.body ELSE '' END
        FROM tree JOIN pages p USING(id) LEFT JOIN page_documents d ON d.page_id=p.id ORDER BY p.id`, root)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.Space, &p.Parent, &p.Title, &p.Sort, &p.Tags, &p.Revision, &p.Epoch, &p.blockEpoch, &p.document, &p.HTML, &p.Body); err != nil {
			return m, err
		}
		m.pages = append(m.pages, p)
	}
	if err = rows.Err(); err != nil {
		return m, err
	}
	rows.Close()
	// Only managers can enumerate all owned uploads. For other copies the
	// reference and the owner must both be inside this live, copyable branch.
	files, err := tx.Query(liveCopyTree+`SELECT f.page_id,f.id,f.name,f.mime,
	  ? OR EXISTS(SELECT 1 FROM document_attachment_refs r JOIN page_documents d USING(page_id,version)
	    WHERE r.file_id=f.id AND r.page_id IN (SELECT id FROM tree))
	FROM files f JOIN tree ON tree.id=f.page_id ORDER BY f.id`, root, src.ManagePermissions)
	if err != nil {
		return m, err
	}
	defer files.Close()
	for files.Next() {
		var f copyFile
		var include bool
		if err := files.Scan(&f.owner, &f.id, &f.name, &f.mime, &include); err != nil {
			return m, err
		}
		if include {
			m.files = append(m.files, f)
		} else {
			m.excluded = append(m.excluded, f.id)
		}
	}
	if err = files.Err(); err != nil {
		return m, err
	}
	if len(m.files) != 0 {
		if !allowed(tx, u, d.Parent, d.Space, "upload") {
			return m, sql.ErrNoRows
		}
		checked := map[int64]bool{}
		for _, file := range m.files {
			if !checked[file.owner] && !allowed(tx, u, file.owner, src.Space, "download") {
				return m, sql.ErrNoRows
			}
			checked[file.owner] = true
		}
	}
	return m, nil
}

func (s *Server) publishCopy(r *http.Request, u User, d bulkDestination, write bulkDocumentWriter) (int64, error) {
	root := pageID(r)
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return 0, err
	}
	defer finish()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return 0, err
	}
	before, err := s.copyManifest(tx, r, u, root, d)
	if err != nil {
		return 0, err
	}
	first, err := reservePageIDs(tx, len(before.pages))
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	finish()
	s.storageWork.RLock()
	defer s.storageWork.RUnlock()
	b := bulkBatch{s: s, sizes: map[string]int64{}, pages: make([]bulkPage, len(before.pages))}
	defer b.close()
	copied := map[int64]int64{}
	for i, src := range before.pages {
		copied[src.ID] = first + int64(i)
	}
	files := map[string]string{}
	for _, src := range before.files {
		if err := r.Context().Err(); err != nil {
			return 0, err
		}
		id, err := token()
		if err != nil {
			return 0, err
		}
		stage, err := b.stagePath(id)
		if err != nil {
			return 0, err
		}
		if err = os.Link(filepath.Join(s.uploads, src.id), stage); err != nil {
			if os.IsNotExist(err) {
				return 0, errBulkChanged
			}
			return 0, err
		}
		info, err := os.Stat(stage)
		if err != nil {
			return 0, err
		}
		b.sizes[id] = info.Size()
		if err = b.reserve(r, d.Space, u.ID, b.sizes[id]); err != nil {
			return 0, err
		}
		fd, err := os.Open(stage)
		if err != nil {
			return 0, err
		}
		err = errors.Join(fd.Sync(), fd.Close())
		if err != nil {
			return 0, err
		}
		owner := &b.pages[copied[src.owner]-first]
		owner.files = append(owner.files, attachment{id, src.name, src.mime})
		files["/files/"+src.id] = "/files/" + id
	}
	for i, src := range before.pages {
		if err := r.Context().Err(); err != nil {
			return 0, err
		}
		if err := s.loadPage(&src); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return 0, errBulkChanged
			}
			return 0, err
		}
		p := &b.pages[i]
		p.Page = Page{ID: copied[src.ID], Parent: copied[src.Parent], Title: src.Title, Sort: src.Sort, Tags: src.Tags, Body: src.Body}
		if src.ID == root {
			p.Parent = d.Parent
			p.Title += u.lang.text("（副本）")
		}
		identified, err := materializeCopyBlocks(src)
		if err != nil {
			return 0, err
		}
		refs, err := copiedAttachmentLinks(identified, files)
		if err != nil {
			return 0, err
		}
		refs, err = normalizeBlockIDs(refs, p.ID)
		if err != nil {
			return 0, err
		}
		p.HTML, err = before.site.copiedPageLinks(refs, copied)
		if err != nil {
			return 0, err
		}
		if err := p.prepareDocument(write); err != nil {
			return 0, err
		}
		p.size, err = s.documentSize(p.ID, p.document)
		if err != nil {
			return 0, err
		}
		if err = b.reserve(r, d.Space, 0, p.size); err != nil {
			return 0, err
		}
	}
	check := func(tx *sql.Tx, u User) error {
		after, err := s.copyManifest(tx, r, u, root, d)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(before.target, after.target) || before.site != after.site || !reflect.DeepEqual(before.pages, after.pages) ||
			!slices.Equal(before.files, after.files) || !slices.Equal(before.excluded, after.excluded) {
			return errBulkChanged
		}
		return nil
	}
	if err = b.publish(r, u, d, false, check); err != nil {
		return 0, err
	}
	return copied[root], nil
}

// Older blocks can carry literal attachment paths in their source payload.
// Also resolve URLs in rendered links and drawing fields, which may be escaped.
func copiedAttachmentLinks(html string, files map[string]string) (string, error) {
	if len(files) == 0 {
		return html, nil
	}
	html = attachmentPath.ReplaceAllStringFunc(html, func(ref string) string {
		if to, ok := files[ref]; ok {
			return to
		}
		return ref
	})
	if !strings.Contains(html, "%") {
		return html, nil
	}
	return rewriteReferences(html, func(ref string) (string, error) {
		u, err := url.Parse(ref)
		if err != nil || u.RawPath == "" {
			return ref, nil
		}
		id := attachmentReference(u)
		to, ok := files["/files/"+id]
		if !ok || !strings.HasSuffix(u.Path, id) {
			return ref, nil
		}
		u.Path = strings.TrimSuffix(u.Path, id) + strings.TrimPrefix(to, "/files/")
		u.RawPath = ""
		return u.String(), nil
	})
}
