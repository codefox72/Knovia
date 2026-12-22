package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Page struct {
	tasks                      taskPlans
	ArchivedAt                 int64     `json:"archivedAt,omitempty"`
	Abilities                  abilities `json:"abilities,omitempty"`
	CanMove                    bool      `json:"canMove,omitempty"`
	CanDelete                  bool      `json:"canDelete,omitempty"`
	CanPurgeDirectly           bool      `json:"canPurgeDirectly,omitempty"`
	ID                         int64     `json:"id"`
	Space                      int64     `json:"space"`
	Parent                     int64     `json:"parent"`
	Title                      string    `json:"title"`
	Sort                       int64     `json:"sort"`
	Deleted                    bool      `json:"deleted"`
	Public                     bool      `json:"public,omitempty"`
	Descendants                bool      `json:"descendants,omitempty"`
	Indexable                  bool      `json:"indexable,omitempty"`
	Tags                       string    `json:"tags"`
	HTML                       string    `json:"html,omitempty"`
	BlockSeed                  string    `json:"blockSeed,omitempty"`
	HTMLBase                   int64     `json:"htmlBase,omitempty"`
	Body                       string    `json:"body,omitempty"`
	State                      string    `json:"state,omitempty"`
	Revision                   int64     `json:"revision"`
	Epoch                      int64     `json:"epoch"`
	Updated                    int64     `json:"updated"`
	Created                    int64     `json:"created,omitempty"`
	Creator                    string    `json:"creator,omitempty"`
	CreatorSuspended           bool      `json:"creatorSuspended,omitempty"`
	DeletedBySuspended         bool      `json:"deletedBySuspended,omitempty"`
	CreatorHasAvatar           bool      `json:"creatorHasAvatar,omitempty"`
	ShareID                    string    `json:"shareId,omitempty"`
	DeletedBy                  string    `json:"deletedBy,omitempty"`
	DeletedAt                  int64     `json:"deletedAt,omitempty"`
	RequiresRestoreDestination bool      `json:"requiresRestoreDestination,omitempty"`
	TrashRoot                  int64     `json:"trashRoot,omitempty"`
	TrashExpiresAt             int64     `json:"trashExpiresAt,omitempty"`
	OriginalPath               string    `json:"originalPath,omitempty"`
	Writable                   bool      `json:"writable"`
	ManagePermissions          bool      `json:"managePermissions,omitempty"`
	Restricted                 bool      `json:"restricted,omitempty"`
	CanManageReview            bool      `json:"canManageReview,omitempty"`
	HasReviewRecords           bool      `json:"hasReviewRecords,omitempty"`
	ReviewEnabled              bool      `json:"reviewEnabled,omitempty"`
	document                   string
	blockEpoch                 sql.NullInt64

	Verification *pageVerification `json:"verification,omitempty"`
}

const trashFields = `CASE WHEN deleted THEN coalesce((SELECT path FROM trash_paths WHERE page_id=pages.id),'') ELSE '' END,
	CASE WHEN deleted THEN coalesce((SELECT expires_at FROM page_trash WHERE page_id=pages.id),0) ELSE 0 END`
const creationFields = `coalesce((SELECT created FROM page_creation WHERE page_id=pages.id),0),
	coalesce((SELECT u.name FROM page_creation c JOIN users u ON u.id=c.creator_id WHERE c.page_id=pages.id),''),
	EXISTS(SELECT 1 FROM page_creation c JOIN account_details a ON a.user_id=c.creator_id WHERE c.page_id=pages.id AND a.avatar IS NOT NULL),
	EXISTS(SELECT 1 FROM page_creation c JOIN suspended_users s ON s.user_id=c.creator_id WHERE c.page_id=pages.id)`
const archivedField = ",coalesce((SELECT archived_at FROM page_archives WHERE page_id=pages.id),0)"
const pageFields = "id,space_id,coalesce(parent_id,0),title,sort,deleted,tags,html,body,state,revision,epoch,updated,coalesce((SELECT version FROM page_documents WHERE page_id=pages.id),'')," + trashFields + "," + creationFields + archivedField + ",(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=pages.id AND a.epoch=pages.epoch)"
const listFields = "id,space_id,coalesce(parent_id,0),title,sort,deleted,tags,'','','',revision,epoch,updated,''," + trashFields + ",0,'',0,0" + archivedField + ",NULL"

type scanner interface{ Scan(...any) error }
type reader interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

func scanPage(row scanner) (Page, error) {
	var p Page
	err := row.Scan(&p.ID, &p.Space, &p.Parent, &p.Title, &p.Sort, &p.Deleted, &p.Tags, &p.HTML, &p.Body, &p.State, &p.Revision, &p.Epoch, &p.Updated, &p.document, &p.OriginalPath, &p.TrashExpiresAt, &p.Created, &p.Creator, &p.CreatorHasAvatar, &p.CreatorSuspended, &p.ArchivedAt, &p.blockEpoch)
	return p, err
}

func (s *Server) loadPage(p *Page) error {
	if p.document == "" {
		return nil
	}
	content, err := s.loadDocument(p.ID, p.document)
	if err != nil {
		return err
	}
	p.tasks = content.Tasks
	p.HTML, p.Body, p.State, p.HTMLBase = content.HTML, content.Body, content.State, content.HTMLBase
	return nil
}

func (s *Server) writePage(w http.ResponseWriter, r *http.Request, status int, q reader, u User, p Page) error {
	if err := s.loadPage(&p); err != nil {
		return err
	}
	if p.Deleted {
		site, err := s.pageLinkSite(q, r)
		if err != nil {
			return err
		}
		p.HTML, err = newPageTitleLookup(q, u, site).project(p.HTML)
		if err != nil {
			return err
		}
		p.State = ""
	}
	projectPageParent(q, u, &p)
	// Keep the original page-settings response useful to authenticated clients.
	if !p.Deleted && p.ArchivedAt == 0 {
		if err := loadPageVerification(q, &p, u.ID); err != nil {
			return err
		}
		item, err := scanShare(q.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", p.ID, u.ID))
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil && item.active(q) {
			p.Public, p.ShareID, p.Descendants, p.Indexable = true, item.Token, item.Descendants, item.Indexable
		}
	}
	p.BlockSeed = legacyBlockSeed(p)
	write(w, status, p)
	return nil
}

func parseID(s string) int64       { n, _ := strconv.ParseInt(s, 10, 64); return n }
func pageID(r *http.Request) int64 { return parseID(r.PathValue("id")) }

func can(q reader, u User, space int64, edit bool) bool {
	if edit {
		return allowed(q, u, 0, space, "create")
	}
	return allowed(q, u, 0, space, "read")
}

func canEnterSpace(q reader, u User, space int64) bool {
	_, _, err := spaceAccess(q, u, space)
	return err == nil
}

func (s *Server) access(q reader, u User, id int64, edit bool) (Page, error) {
	p, err := scanPage(q.QueryRow("SELECT "+pageFields+" FROM pages WHERE id=?", id))
	if err != nil {
		return p, err
	}
	ops, manager, err := underlyingAbilities(q, u, id, p.Space)
	if !p.Deleted && p.ArchivedAt != 0 {
		ops = limitFrozenAbilities(ops, true)
	}
	if err != nil {
		return p, err
	}
	if !ops.Has("read") || p.Deleted && !manager || edit && !ops.Has("edit") {
		return p, sql.ErrNoRows
	}
	if p.Deleted {
		if err = trashMetadata(q, &p); err != nil {
			return p, err
		}
		ops = readAbilities
	}
	p.Abilities = ops
	p.Writable = ops.Has("edit")
	p.ManagePermissions = manager
	if !p.Deleted && manager && p.ArchivedAt != 0 {
		p.CanDelete = true
	}
	if !p.Deleted && ops.Has("create") {
		var own bool
		if err = q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_creation WHERE page_id=? AND creator_id=?)", id, u.ID).Scan(&own); err != nil {
			return p, err
		}
		p.CanDelete = manager || own
		p.CanPurgeDirectly = manager && own
	}
	redactTrashPath(q, u, &p)
	p.Restricted, err = pageRestricted(q, p.ID)
	if err != nil {
		return p, err
	}
	p.ReviewEnabled, err = pageReviewEnabled(q, p.ID)
	if err == nil && p.Writable && !p.Deleted {
		p.CanManageReview = canManagePageReview(q, p, u)
		if !p.ReviewEnabled {
			p.HasReviewRecords, err = hasClosedReviewRecords(q, p, u)
		}
	}
	return p, err
}
func (s *Server) live(q reader, u User, id int64, edit bool) (Page, error) {
	p, err := s.access(q, u, id, edit)
	if err == nil && p.Deleted {
		return p, sql.ErrNoRows
	}
	return p, err
}

type Space struct {
	Frozen       bool      `json:"frozen,omitempty"`
	Visibility   string    `json:"visibility"`
	Introduction string    `json:"introduction"`
	Sharing      bool      `json:"sharing"`
	Abilities    abilities `json:"abilities"`
	ID           int64     `json:"id"`
	Name         string    `json:"name"`

	DefaultRole     string `json:"defaultRole"`
	Writable        bool   `json:"writable"`
	Manageable      bool   `json:"manageable"`
	Visits          int64  `json:"visits"`
	LastVisit       int64  `json:"lastVisit"`
	DeletionPending bool   `json:"deletionPending,omitempty"`
}

func (s *Server) spaces(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT s.id,s.name,p.visibility,p.introduction,p.sharing,s.default_role,
        EXISTS(SELECT 1 FROM space_deletion_requests WHERE space_id=s.id),
        coalesce(v.visits,0),coalesce(v.last_visit,0)
        FROM active_spaces s JOIN space_profiles p ON p.space_id=s.id
        JOIN space_memberships m ON m.space_id=s.id AND m.user_id=?
        LEFT JOIN space_visits v ON v.space_id=m.space_id AND v.user_id=m.user_id
        ORDER BY s.name,s.id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	all := []Space{}
	for rows.Next() {
		var sp Space
		if err = rows.Scan(&sp.ID, &sp.Name, &sp.Visibility, &sp.Introduction, &sp.Sharing, &sp.DefaultRole, &sp.DeletionPending, &sp.Visits, &sp.LastVisit); err != nil {
			return err
		}
		all = append(all, sp)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	result := []Space{}
	for _, sp := range all {
		if ops, manages, err := memberAbilities(tx, u, 0, sp.ID); err == nil {
			sp.Frozen = !manages && !spaceHasManager(tx, sp.ID)
			sp.Abilities = ops
			sp.Writable = ops.Has("create")
			sp.Manageable = manages
			result = append(result, sp)
		}
	}
	write(w, 200, result)
	return nil
}

func (s *Server) visitSpace(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if _, _, err = spaceAccess(tx, u, space); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO space_visits(space_id,user_id,visits,last_visit)
 VALUES(?,?,1,cast(unixepoch('subsec')*1000 AS INTEGER))
 ON CONFLICT(space_id,user_id) DO UPDATE SET visits=visits+1,last_visit=excluded.last_visit`, space, u.ID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) createSpace(w http.ResponseWriter, r *http.Request, u User) error {
	var sp Space
	if err := read(w, r, &sp); err != nil {
		return err
	}
	if err := validateNewSpace(&sp); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if err = insertSpace(tx, u, &sp); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	sp.Writable = true
	sp.Manageable = true
	write(w, 201, sp)
	return nil
}

func validateNewSpace(sp *Space) error {
	if sp.Visibility == "" {
		sp.Visibility = "private"
	}
	if sp.DefaultRole == "" {
		sp.DefaultRole = "view"
	}
	if !validVisibility(sp.Visibility) || !validPageRole(sp.DefaultRole) || len([]rune(sp.Introduction)) > 300 {
		return problem{400, "空间信息无效"}
	}
	sp.Name = strings.TrimSpace(sp.Name)
	if sp.Name == "" {
		return problem{400, "请输入空间名称"}
	}
	return nil
}

func checkNewSpace(tx *sql.Tx, u User) error {
	var allowed bool
	if err := tx.QueryRow("SELECT allowed FROM space_creation_access WHERE user_id=?", u.ID).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return problem{403, "你没有创建空间的权限，请联系工作区管理员。"}
	}
	return nil
}

func insertSpace(tx *sql.Tx, u User, sp *Space) error {
	if err := checkNewSpace(tx, u); err != nil {
		return err
	}
	if err := tx.QueryRow(`INSERT INTO spaces(id,name,default_role)
		SELECT latest+1,?,? FROM space_number WHERE singleton=1 RETURNING id`, sp.Name, sp.DefaultRole).Scan(&sp.ID); err != nil {
		return err
	}
	if err := updateSpaceProfile(tx, sp.ID, spaceSettingsChange{Visibility: sp.Visibility, Introduction: sp.Introduction, Sharing: sp.Sharing}); err != nil {
		return err
	}
	sp.Abilities = editAbilities
	if err := assignSpaceAdministrator(tx, u.ID, sp.ID, u.ID); err != nil {
		return err
	}
	return nil
}

func (s *Server) list(q reader, query string, args ...any) ([]Page, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pages := []Page{}
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, err
		}
		if err := s.loadPage(&p); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}
func (s *Server) pages(w http.ResponseWriter, r *http.Request, u User) error {
	space := parseID(r.URL.Query().Get("space"))
	trash := r.URL.Query().Get("trash") == "1"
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
	if trash && !manager {
		return sql.ErrNoRows
	}
	pages, err := s.list(tx, "SELECT "+listFields+" FROM pages WHERE space_id=? AND deleted=? ORDER BY sort,id", space, trash)
	if err != nil {
		return err
	}
	if manager {
		for i := range pages {
			pages[i].Abilities = editAbilities
			pages[i].Writable = !trash
			if trash {
				pages[i].Abilities = readAbilities
				if err = trashMetadata(tx, &pages[i]); err != nil {
					return err
				}
			}
		}
	} else {
		pages, err = permittedPages(tx, u.ID, space, base, pages)
		if err != nil {
			return err
		}
		if r.URL.Query().Get("batch") == "1" {
			if err = projectBatchMoves(tx, u.ID, space, pages); err != nil {
				return err
			}
		}
	}
	// Revalidate only the fully authorized projection, including abilities.
	// The caller serializes it after releasing this read transaction.
	if !trash {
		pages = archiveTree(pages)
	}
	write(w, 200, revalidatableJSON{pages})
	return nil
}
func nextPageID(tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRow("UPDATE page_number SET latest=latest+1 WHERE singleton=1 RETURNING latest").Scan(&id)
	return id, err
}

func recordPageCreation(tx *sql.Tx, id, creator, created int64) error {
	_, err := tx.Exec("INSERT INTO page_creation(page_id,creator_id,created) VALUES(?,nullif(?,0),?)", id, creator, created)
	return err
}

func (s *Server) createPage(w http.ResponseWriter, r *http.Request, u User) error {
	var in Page
	if err := read(w, r, &in); err != nil {
		return err
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	if err = s.authorizePageCreation(tx, u, in.Space, in.Parent); err != nil {
		return err
	}
	// The browser creates an empty page. Editing remains a separate request.
	in = Page{Space: in.Space, Parent: in.Parent, Title: in.Title}
	if err = s.insertNewPage(tx, u, &in); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	created, err := s.live(s.db, u, in.ID, false)
	if err != nil {
		return err
	}
	write(w, 201, created)
	return nil
}

var invalidPageParent = problem{400, "上级页面必须位于同一空间"}

func (s *Server) authorizePageCreation(tx *sql.Tx, u User, space, parentID int64) error {
	if parentID == 0 && !can(tx, u, space, true) {
		return sql.ErrNoRows
	}
	if parentID != 0 {
		parent, err := s.live(tx, u, parentID, false)
		if err != nil {
			return err
		}
		if !parent.Abilities.Has("create") {
			return sql.ErrNoRows
		}
		if parent.Space != space {
			return invalidPageParent
		}
	}
	return nil
}

// Keep display labels out of stored titles, including history and draft snapshots.
// Preserve an explicitly entered title even when it matches a translated placeholder.
func pageTitleValue(title string) string {
	if strings.TrimSpace(title) == "" {
		return ""
	}
	return title
}

func (s *Server) insertNewPage(tx *sql.Tx, u User, in *Page) error {
	in.Title = pageTitleValue(in.Title)
	var err error
	in.ID, err = nextPageID(tx)
	if err != nil {
		return err
	}
	in.Creator, in.Created = u.Name, time.Now().Unix()
	if _, err = tx.Exec(`INSERT INTO pages(id,space_id,parent_id,title,body,sort,updated) VALUES(?,?,nullif(?,0),?,?,?,?)`, in.ID, in.Space, in.Parent, in.Title, in.Body, in.Created, in.Created); err != nil {
		return err
	}
	if err = recordPageCreation(tx, in.ID, u.ID, in.Created); err != nil {
		return err
	}
	if err = s.storePage(tx, *in); err != nil {
		return err
	}
	if err = s.queueGroupEvent(tx, in.ID, "published"); err != nil {
		return err
	}
	if err = recordNewPageWatches(tx, *in, in.Created, 0); err != nil {
		return err
	}
	if err = shareNewChapters(tx, in.Space, in.Parent, u.ID, []int64{in.ID}); err != nil {
		return err
	}
	return nil
}

func (s *Server) getPage(w http.ResponseWriter, r *http.Request, u User) error {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	p, err := s.access(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	return s.writePage(w, r, 200, tx, u, p)
}

func projectPageParent(q reader, u User, p *Page) {
	if p.Parent == 0 {
		return
	}
	if view, _ := pageRights(q, u, p.Parent, p.Space); !view {
		p.Parent = 0
		p.OriginalPath = ""
	}
}

const subtree = `WITH RECURSIVE tree(id) AS (SELECT id FROM pages WHERE id=? UNION ALL SELECT p.id FROM pages p JOIN tree t ON p.parent_id=t.id) `

type pageChange struct {
	UserID, Expires int64
	Title           *string
	Tags            *string
	Space           *int64
	Parent          *int64
	Sort            *int64
	Before, After   int64
	Public          *bool
	Descendants     *bool
	Indexable       *bool
	Deleted         *bool
	Preview         string
}

func (s *Server) meta(w http.ResponseWriter, r *http.Request, u User) error {
	var change pageChange
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	sharing := change.Public != nil || change.Descendants != nil || change.Indexable != nil
	metadata := change
	metadata.Public, metadata.Descendants, metadata.Indexable = nil, nil, nil
	shareOnly := sharing && metadata == (pageChange{})
	p, err := s.access(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if p.RequiresRestoreDestination {
		if change.UserID != 0 && change.UserID != u.ID || s.restoreGeneration != "" && r.Header.Get("X-Knovia-Workspace") == "" {
			return sql.ErrNoRows
		}
		if change.Deleted == nil || *change.Deleted || change.Parent == nil || change.Preview == "" || change.UserID != u.ID || change.Expires <= time.Now().Unix() ||
			change != (pageChange{Deleted: change.Deleted, Parent: change.Parent, Preview: change.Preview, UserID: change.UserID, Expires: change.Expires}) {
			return restoreDestinationConflict
		}
	} else if change.Preview != "" {
		if err := validateMovePreviewChange(change); err != nil {
			return err
		}
	}
	if !p.Deleted && p.ArchivedAt != 0 && (!p.ManagePermissions || change.Deleted == nil || !*change.Deleted || change != (pageChange{Deleted: change.Deleted})) {
		return sql.ErrNoRows
	}
	if !p.ManagePermissions && !spaceHasManager(tx, p.Space) {
		return sql.ErrNoRows
	}
	if p.Deleted && (change.Deleted == nil || *change.Deleted || sharing || change.Tags != nil || change.Title != nil || change.Sort != nil || change.Before != 0 || change.After != 0) {
		return sql.ErrNoRows
	}
	if change.Deleted != nil && (!*change.Deleted && (!p.ManagePermissions || !p.Deleted) || *change.Deleted && (change.Parent != nil || change.Space != nil)) {
		return sql.ErrNoRows
	}
	if (change.Title != nil || change.Tags != nil) && !p.Abilities.Has("properties") {
		return sql.ErrNoRows
	}
	if change.Title != nil {
		*change.Title = pageTitleValue(*change.Title)
		if err := requireDirectPageEdit(tx, p.ID); err != nil {
			return err
		}
	}
	space, parent, err := s.pageMoveDestination(tx, u, p, change)
	if err != nil {
		return err
	}
	if sharing {
		allowed, err := canCreateShare(tx, p.ID, u.ID)
		if err != nil {
			return err
		}
		if !allowed {
			return problem{403, "站外分享未开启或你没有分享权限"}
		}
		if space != p.Space || parent != p.Parent || change.Deleted != nil {
			return problem{400, "请分别保存移动、回收站和分享设置"}
		}
		if change.Public != nil && !*change.Public {
			item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", p.ID, u.ID))
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if err == nil {
				if err = item.revoke(tx, u.ID, rand.Text()); err != nil {
					return err
				}
			}
		} else if err := saveOwnShare(tx, p, u, change.Descendants, nil, change.Public != nil); err != nil {
			return err
		}
		if shareOnly {
			if err := tx.Commit(); err != nil {
				return err
			}
			return s.getPage(w, r, u)
		}
	}
	if p.RequiresRestoreDestination {
		plan, err := previewRestoreAt(tx, u, p, parent, change.Expires)
		if err != nil {
			return err
		}
		if err = plan.confirm(tx, u, p, change.Preview); err != nil {
			return err
		}
	} else if change.Preview != "" {
		impact, err := movePermissionImpact(tx, u, p, space, parent)
		if err != nil {
			return err
		}
		if err := confirmPermissionImpact(change.Preview, impact); err != nil {
			return err
		}
	}
	var before visitorScopes
	if parent != p.Parent && change.Deleted == nil {
		if err = recordOperation(tx, u.ID, space, p.ID, "page", "page.reparent", fmt.Sprintf("parent:%d->%d", p.Parent, parent)); err != nil {
			return err
		}
		if p.Parent != 0 {
			if err := retireChapterVisitors(tx, p.ID); err != nil {
				return err
			}
		}
		// Links rooted inside the branch survive a move, but a new parent
		// can change inherited permissions for their creators and authors.
		before, err = (shareAccessChange{space: space, moved: p.ID}).capture(tx)
		if err != nil {
			return err
		}
	}
	if change.Deleted != nil {
		if *change.Deleted {
			if err = checkPageRemoval(tx, u, p); err != nil {
				return err
			}
			if _, err = tx.Exec(subtree+"INSERT INTO trash_batches(page_id,root,actor) SELECT id,?,? FROM pages WHERE deleted=0 AND id IN (SELECT id FROM tree)", p.ID, p.ID, u.ID); err != nil {
				return err
			}
		}
		event := "restorePage"
		if *change.Deleted {
			event = "trashPage"
		}
		if err = logSpaceAction(tx, space, u.ID, p.ID, event, ""); err != nil {
			return err
		}
		action, fields := "page.restore", "deleted:true->false"
		if *change.Deleted {
			action, fields = "page.trash", "deleted:false->true"
		}
		if err = recordOperation(tx, u.ID, space, p.ID, "page", action, fields); err != nil {
			return err
		}
		if err = recordTrashPaths(tx, p.ID, *change.Deleted); err != nil {
			return err
		}
	}
	if change.Deleted != nil {
		batch := subtree
		if !*change.Deleted {
			batch = restoreBranch
		}
		if _, err = tx.Exec(batch+`INSERT INTO page_updates(page_id,user_id) SELECT id,? FROM pages WHERE id IN (SELECT id FROM tree) AND deleted<>? ON CONFLICT(page_id) DO UPDATE SET user_id=excluded.user_id`, p.ID, u.ID, *change.Deleted); err != nil {
			return err
		}
		if _, err = tx.Exec(batch+"UPDATE pages SET deleted=?,updated=unixepoch() WHERE id IN (SELECT id FROM tree) AND deleted<>?", p.ID, *change.Deleted, *change.Deleted); err != nil {
			return err
		}
		if !*change.Deleted {
			if err = restoreSpaceTags(tx, space, p.ID); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM trash_batches WHERE page_id IN (SELECT id FROM pages WHERE deleted=0)"); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(`UPDATE pages SET parent_id=nullif(?,0), title=coalesce(?,title),tags=coalesce(?,tags),sort=coalesce(?,sort),updated=unixepoch() WHERE id=?`, parent, change.Title, change.Tags, change.Sort, p.ID)
	if err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	if parent != p.Parent || space != p.Space || change.Deleted != nil && !*change.Deleted {
		if err = revokeChangedShares(tx, space, before); err != nil {
			return err
		}
		if err = refreshAffectedAccess(tx, space, verificationScope{root: p.ID}); err != nil {
			return err
		}
	}
	titleChanged := change.Title != nil && *change.Title != p.Title
	if titleChanged {
		if err = s.loadPage(&p); err != nil {
			return err
		}
		next := p
		next.Title = *change.Title
		if err = publishVerification(tx, next, nil); err != nil {
			return err
		}
		if err = s.storePage(tx, next); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE pages SET revision=revision+1 WHERE id=?", p.ID); err != nil {
			return err
		}
		if err = s.recordHistoryEdit(tx, p, u.ID); err != nil {
			return err
		}
	}
	if change.Before != 0 || change.After != 0 {
		if err = orderSiblings(tx, p.ID, space, parent, change.Before, change.After); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if titleChanged {
		s.wakeHistory()
		s.collab.publish(p.ID, revisionNotice{Revision: p.Revision + 1, Epoch: p.Epoch})
	}
	if change.Deleted != nil && *change.Deleted && !p.ManagePermissions {
		write(w, 200, map[string]any{"id": p.ID, "deleted": true})
		return nil
	}
	return s.getPage(w, r, u)
}

func (s *Server) pageMoveDestination(tx *sql.Tx, u User, p Page, change pageChange) (int64, int64, error) {
	return s.checkMoveDestination(tx, u, p, change, false)
}

// A bulk selection must be authorized in full, even for a root already
// at the destination. Ordinary metadata changes retain their own checks.
func (s *Server) checkMoveDestination(tx *sql.Tx, u User, p Page, change pageChange, requireMove bool) (int64, int64, error) {
	space, parent := p.Space, p.Parent
	if change.Space != nil && *change.Space != space {
		space = *change.Space
		parent = 0
	}
	if change.Parent != nil {
		parent = *change.Parent
	}
	moving := requireMove || space != p.Space || parent != p.Parent
	reordering := change.Sort != nil || change.Before != 0 || change.After != 0
	if moving && space != p.Space {
		return 0, 0, problem{409, "不支持跨空间移动"}
	}
	if moving && !p.Deleted {
		if err := checkBranch(tx, u, p.ID, "move", true); err != nil {
			return 0, 0, err
		}
	}
	if reordering && !p.Abilities.Has("sort") {
		return 0, 0, sql.ErrNoRows
	}
	if moving && parent == 0 && !can(tx, u, space, true) {
		return 0, 0, sql.ErrNoRows
	}
	if parent != 0 && (moving || reordering) {
		var cycle bool
		if err := tx.QueryRow(subtree+"SELECT EXISTS(SELECT 1 FROM tree WHERE id=?)", p.ID, parent).Scan(&cycle); err != nil {
			return 0, 0, err
		}
		target, err := s.live(tx, u, parent, false)
		if err != nil {
			return 0, 0, err
		}
		if moving && !target.Abilities.Has("create") {
			return 0, 0, sql.ErrNoRows
		}
		if cycle || target.Space != space || target.Deleted && (change.Deleted == nil || !*change.Deleted) {
			return 0, 0, problem{400, "无效的上级页面"}
		}
	} else if parent != 0 && change.Deleted != nil && !*change.Deleted {
		var valid bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pages WHERE id=? AND space_id=? AND deleted=0)", parent, space).Scan(&valid); err != nil {
			return 0, 0, err
		}
		if !valid {
			return 0, 0, problem{400, "无效的上级页面"}
		}
	}
	if moving {
		restricted, err := subtreeRestricted(tx, p.ID)
		if err != nil {
			return 0, 0, err
		}
		if !p.ManagePermissions && (p.Restricted || restricted || parent != 0 && pageHasRestrictions(tx, parent)) {
			return 0, 0, problem{409, "受限页面或包含受限页面的目录不能移动"}
		}
	}
	return space, parent, nil
}

func orderSiblings(tx *sql.Tx, moving, space, parent, before, after int64) error {
	rows, err := tx.Query("SELECT id FROM pages WHERE space_id=? AND coalesce(parent_id,0)=? AND deleted=0 AND id<>? ORDER BY sort,id", space, parent, moving)
	if err != nil {
		return err
	}
	ids := []int64{}
	found := false
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if id == before {
			ids = append(ids, moving)
			found = true
		}
		ids = append(ids, id)
		if id == after {
			ids = append(ids, moving)
			found = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !found || (before != 0 && after != 0) {
		return problem{400, "排序目标已变化"}
	}
	for i, id := range ids {
		if _, err = tx.Exec("UPDATE pages SET sort=? WHERE id=?", i, id); err != nil {
			return err
		}
	}
	return nil
}

type saveInput struct {
	rawHTML                  string
	TaskFormat               int
	TaskChanges              []taskChange
	ConfirmTaskLoss          []string
	Revision, Epoch          int64
	HTML, Body, State, Title string
	Delta                    string
	Source                   bool
	PreservedAnchors         map[int64]string
}

func (s *Server) save(w http.ResponseWriter, r *http.Request, u User) error {
	var in saveInput
	if err := s.readPageSave(w, r, u, &in); err != nil {
		return err
	}
	if _, err := base64.StdEncoding.DecodeString(in.State); err != nil {
		return problem{400, "协作状态格式无效"}
	}
	return s.savePageVersion(w, r, u, pageID(r), in, nil)
}

// Resolve the authenticated editor at both preflight and commit. Session
// headers are never a fallback when a bearer has been revoked or narrowed.
func (s *Server) savePageVersion(w http.ResponseWriter, r *http.Request, u User, id int64, in saveInput, api *apiRequest) error {
	target := func(tx *sql.Tx) (Page, error) {
		if api != nil {
			if err := api.active(tx); err != nil {
				return Page{}, err
			}
			p, err := s.apiWritePage(tx, api, id, true)
			if err == nil {
				err = apiCheckTag(r, p)
			}
			return p, err
		}
		if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
			return Page{}, err
		}
		return s.live(tx, u, id, true)
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	// Queue once for a consistent, cancelable preflight. The shared document
	// lock keeps this immutable file available after the snapshot is released.
	snapshot, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer snapshot.Rollback()
	p, err := target(snapshot)
	if err != nil {
		return err
	}
	if err = requireDirectPageEdit(snapshot, p.ID); err != nil {
		return err
	}
	if api != nil {
		in.Revision, in.Epoch = p.Revision, p.Epoch
		if in.Title == "" {
			in.Title = p.Title
		}
	} else if p.Revision != in.Revision || p.Epoch != in.Epoch {
		return s.writePage(w, r, 409, snapshot, u, p)
	}
	projectPageParent(snapshot, u, &p)
	if err = loadPageVerification(snapshot, &p, u.ID); err != nil {
		return err
	}
	if err = snapshot.Rollback(); err != nil {
		return err
	}
	in.Title = pageTitleValue(in.Title)
	submitted := in
	in.rawHTML = in.HTML
	in.HTML, err = s.cleanPageHTML(in.HTML)
	if err != nil {
		return err
	}
	if err = s.loadPage(&p); err != nil {
		return err
	}
	if api != nil && !apiPlainPage(p) {
		return apiUnsupported
	}
	previousTasks := p.tasks
	plans, after, err := in.prepareTasks(previousTasks)
	if err != nil {
		return err
	}
	var before taskFacts
	if len(previousTasks) > 0 {
		before, err = taskBlocks(p.HTML)
		if err != nil {
			return err
		}
	}
	contentChanged := !maps.Equal(plans, previousTasks) || p.Title != in.Title || p.HTML != in.HTML || (in.HTML == "" && p.Body != in.Body)
	if !in.Source && !contentChanged && p.Body == in.Body && p.State == in.State {
		if api != nil {
			api.pageResult(p)
			api.recheck = func(tx *sql.Tx) error {
				if _, err := target(tx); err != nil {
					return err
				}
				return requireDirectPageEdit(tx, id)
			}
			return nil
		}
		p.BlockSeed = legacyBlockSeed(p)
		writeSavedPage(w, r, p, submitted)
		return nil
	}
	// Clearing Yjs starts a new epoch. For consecutive HTML-only saves,
	// older clients expect the epoch to stay unchanged. Persist the revision
	// of that HTML base in each subsequent version, even after Yjs returns.
	clearYjs := in.State == "" && p.State != ""
	next := Page{tasks: plans, ID: p.ID, Title: in.Title, HTML: in.HTML, Body: in.Body, State: in.State, HTMLBase: p.HTMLBase}
	if in.Source || clearYjs {
		next.HTMLBase = 0
	} else if in.State == "" && (p.HTML != in.HTML || p.Body != in.Body) {
		next.HTMLBase = p.Revision + 1
	}
	version, err := s.storeDocumentVersion(next)
	if err != nil {
		return err
	}
	// Only this request knows the new immutable name until Commit is attempted.
	// On an uncertain commit leave it for the startup reference check.
	unpublished := true
	newVersionDir := filepath.Join(s.documents, strconv.FormatInt(p.ID, 10), version)
	defer func() {
		if unpublished {
			_ = os.RemoveAll(newVersionDir)
		}
	}()
	refs := attachmentIDs(in.HTML)
	// Hash large editor states before taking the writer. A confirmation
	// created concurrently is detected by the transaction and hashed there.
	var prepared []byte
	if p.Verification != nil && p.Verification.ConfirmedAt != 0 {
		prepared = verificationIdentity(next)
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	p, err = target(tx)
	if err != nil {
		return err
	}
	if err := requireDirectPageEdit(tx, p.ID); err != nil {
		return err
	}
	if p.Revision != in.Revision || p.Epoch != in.Epoch {
		return s.writePage(w, r, 409, tx, u, p)
	}
	if in.Title != p.Title && !p.Abilities.Has("properties") {
		return sql.ErrNoRows
	}
	if err = publishTasks(tx, p, u.ID, previousTasks, plans, before, after); err != nil {
		return err
	}
	if in.Source {
		if err = preserveSourceAnchors(tx, p, in.PreservedAnchors); err != nil {
			return err
		}
	}
	if in.Source || clearYjs {
		if err = s.pinHistorySnapshot(tx, p, u.ID); err != nil {
			return err
		}
		p.Epoch++
		p.blockEpoch = sql.NullInt64{}
	}
	var verifying bool
	if err = tx.QueryRow(`UPDATE pages SET body=?,title=?,revision=revision+1,epoch=?,updated=unixepoch() WHERE id=?
 RETURNING updated, EXISTS(SELECT 1 FROM page_owners WHERE page_id=? AND enabled=1)`, in.Body, in.Title, p.Epoch, p.ID, p.ID).Scan(&p.Updated, &verifying); err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	if err = s.publishDocument(tx, p.ID, version, refs); err != nil {
		return err
	}
	if err = updateLinks(tx, p.ID, in.HTML); err != nil {
		return err
	}
	recipients, err := saveMentions(tx, p, u.ID, in.HTML)
	if err != nil {
		return err
	}
	if contentChanged {
		if err = s.recordHistoryEdit(tx, p, u.ID); err != nil {
			return err
		}
	}
	p.State, p.HTML, p.Body, p.Title, p.HTMLBase = in.State, in.HTML, in.Body, in.Title, next.HTMLBase
	p.BlockSeed = legacyBlockSeed(p)
	p.Revision++
	if verifying {
		if err = publishVerification(tx, p, prepared); err != nil {
			return err
		}
		if err = loadPageVerification(tx, &p, u.ID); err != nil {
			return err
		}
	}
	projectPageParent(tx, u, &p)
	if api != nil {
		if err = api.auditWrite(tx, http.StatusOK); err != nil {
			return err
		}
	}
	unpublished = false
	if err = tx.Commit(); err != nil {
		return err
	}
	finish()
	if len(recipients) > 0 {
		go s.mailPageMentions(p, u, recipients)
	}
	if contentChanged || in.Source {
		s.wakeHistory()
	}
	s.collab.publish(p.ID, savedRevisionNotice(p, in))
	if api != nil {
		p.document = version
		api.pageResult(p)
		api.committed = http.StatusOK
		return nil
	}
	writeSavedPage(w, r, p, submitted)
	return nil
}

func savedRevisionNotice(p Page, in saveInput) revisionNotice {
	notice := revisionNotice{Revision: p.Revision, Epoch: p.Epoch}
	if in.Delta != "" && len(in.Delta) < len(in.State) && len(in.Delta) <= 64<<10 {
		if _, err := base64.StdEncoding.DecodeString(in.Delta); err == nil {
			notice.Delta, notice.StateHash, notice.Title = in.Delta, digest(in.State), p.Title
		}
	}
	return notice
}

func preserveSourceAnchors(tx *sql.Tx, page Page, preserved map[int64]string) error {
	const active = `comment_id IN (SELECT id FROM comments WHERE page_id=?) AND CASE WHEN json_valid(anchor)
		THEN json_type(anchor, '$[0]')='integer' AND json_extract(anchor, '$[0]')=? ELSE 0 END`
	rows, err := tx.Query("SELECT comment_id,anchor FROM comment_anchors WHERE "+active, page.ID, page.Epoch)
	if err != nil {
		return err
	}
	count := 0
	for rows.Next() {
		var id int64
		var anchor string
		if err = rows.Scan(&id, &anchor); err != nil {
			rows.Close()
			return err
		}
		if preserved[id] != anchor {
			rows.Close()
			return problem{422, "选区评论已变化，请重新打开源码再保存"}
		}
		count++
	}
	rows.Close()
	if err = rows.Err(); err != nil || count == 0 {
		return err
	}
	_, err = tx.Exec("UPDATE comment_anchors SET anchor=json_set(anchor,'$[0]',?) WHERE "+active, page.Epoch+1, page.ID, page.Epoch)
	return err
}
func (s *Server) restore(w http.ResponseWriter, r *http.Request, u User) error {
	var in taskRestore
	if err := read(w, r, &in); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	if err := requireDirectPageEdit(tx, p.ID); err != nil {
		return err
	}
	if !p.Abilities.Has("restore") {
		return sql.ErrNoRows
	}
	var title, version string
	if err = tx.QueryRow("SELECT title,version FROM history JOIN history_documents ON history_id=id WHERE id=? AND page_id=?", in.ID, p.ID).Scan(&title, &version); err != nil {
		return err
	}
	content, err := s.loadDocument(p.ID, version)
	if err != nil {
		return err
	}
	if in.PreviewTasks {
		if !p.Abilities.Has("history") {
			return sql.ErrNoRows
		}
		return s.previewTaskRestore(tx, w, p, in, content)
	}
	if err = s.loadPage(&p); err != nil {
		return err
	}
	if in.TaskFormat != 0 || len(p.tasks)+len(content.Tasks) > 0 {
		if in.TaskFormat != 1 || in.Revision == nil || *in.Revision != p.Revision || in.Epoch == nil || *in.Epoch != p.Epoch {
			return staleTask
		}
		if err = s.replacePageTasks(tx, p, Page{HTML: content.HTML, tasks: content.Tasks}, u.ID); err != nil {
			return err
		}
	}
	same, err := s.sameSnapshot(p, snapshotDocument{title: title, version: version})
	if err != nil {
		return err
	}
	if err = s.pinHistorySnapshot(tx, p, u.ID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE pages SET title=?,body=?,revision=revision+1,epoch=epoch+1,updated=unixepoch() WHERE id=?", title, content.Body, p.ID); err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	if err = pointIndexedDocument(tx, p.ID, version, attachmentIDs(content.HTML)); err != nil {
		return err
	}
	if err = updateLinks(tx, p.ID, content.HTML); err != nil {
		return err
	}
	next := p
	next.tasks = content.Tasks
	next.Title, next.HTML, next.Body, next.State = title, content.HTML, content.Body, content.State
	if err = publishVerification(tx, next, nil); err != nil {
		return err
	}
	if !same {
		if err = s.recordHistoryEdit(tx, p, u.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.wakeHistory()
	s.collab.publish(p.ID, revisionNotice{Revision: p.Revision + 1, Epoch: p.Epoch + 1})

	return s.getPage(w, r, u)
}
func (s *Server) backlinks(w http.ResponseWriter, r *http.Request, u User) error {
	if _, err := s.live(s.db, u, pageID(r), false); err != nil {
		return err
	}
	site, err := s.pageLinkSite(s.db, r)
	if err != nil {
		return err
	}
	pages, err := s.list(s.db, "SELECT "+listFields+" FROM pages WHERE deleted=0 AND id IN (SELECT page_id FROM links WHERE target_id=? AND site IN (SELECT value FROM json_each(?)))", pageID(r), site.indexQualifiers())
	if err != nil {
		return err
	}
	result := []Page{}
	for _, p := range pages {
		if allowed, _ := pageRights(s.db, u, p.ID, p.Space); allowed {
			projectPageParent(s.db, u, &p)
			result = append(result, p)
		}
	}
	write(w, 200, result)
	return nil
}

type Comment struct {
	Suspended                  bool `json:"suspended,omitempty"`
	ID, ReplyTo, User, Created int64
	Name, Quote, Body, Anchor  string
	Resolved                   bool
}

func (s *Server) comments(w http.ResponseWriter, r *http.Request, u User) error {
	p, err := s.live(s.db, u, pageID(r), false)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT c.id,coalesce(c.reply_to,0),u.id,u.name,u.id IN (SELECT user_id FROM suspended_users),c.quote,c.body,c.resolved,c.created,coalesce((SELECT anchor FROM comment_anchors WHERE comment_id=c.id),'') FROM comments c JOIN users u ON u.id=c.user_id WHERE c.page_id=? ORDER BY c.id`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	all := []Comment{}
	for rows.Next() {
		var c Comment
		if err = rows.Scan(&c.ID, &c.ReplyTo, &c.User, &c.Name, &c.Suspended, &c.Quote, &c.Body, &c.Resolved, &c.Created, &c.Anchor); err != nil {
			return err
		}
		all = append(all, c)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, all)
	return nil
}
func (s *Server) comment(w http.ResponseWriter, r *http.Request, u User) error {
	var c Comment
	if err := read(w, r, &c); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if !p.Abilities.Has("comment") {
		return sql.ErrNoRows
	}
	if c.ID != 0 {
		var author int64
		var resolved bool
		if err = tx.QueryRow(`SELECT user_id,resolved FROM comments WHERE id=? AND page_id=? AND (user_id=? OR ?=1)`, c.ID, p.ID, u.ID, p.Writable).Scan(&author, &resolved); err != nil {
			return err
		}
		if resolved != c.Resolved {
			if err = s.queueGroupEvent(tx, p.ID, "comment"); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE comments SET resolved=? WHERE id=?", c.Resolved, c.ID); err != nil {
				return err
			}
			kind := "commentReopened"
			if c.Resolved {
				kind = "commentResolved"
			}
			if err = addActivity(tx, activityAlert{User: author, Actor: u.ID, Page: p.ID, Request: c.ID, Kind: kind}); err != nil {
				return err
			}
		}
	} else {
		c.Body = strings.TrimSpace(c.Body)
		if len(c.Body) == 0 || len(c.Body) > 50000 || len(c.Quote) > 50000 {
			return problem{400, "评论长度无效"}
		}
		if c.ReplyTo != 0 {
			var author int64
			if err = tx.QueryRow("SELECT user_id FROM comments WHERE id=? AND page_id=? AND reply_to IS NULL", c.ReplyTo, p.ID).Scan(&author); err != nil {
				return err
			}
			if err = addActivity(tx, activityAlert{User: author, Actor: u.ID, Page: p.ID, Request: c.ReplyTo, Kind: "commentReply"}); err != nil {
				return err
			}
		}
		res, err := tx.Exec("INSERT INTO comments(page_id,user_id,reply_to,quote,body) VALUES(?,?,nullif(?,0),?,?)", p.ID, u.ID, c.ReplyTo, c.Quote, c.Body)
		if err != nil {
			return err
		}
		if err = s.queueGroupEvent(tx, p.ID, "comment"); err != nil {
			return err
		}
		if c.ReplyTo == 0 && c.Anchor != "" {
			if len(c.Anchor) > 2048 {
				return problem{400, "评论选区无效"}
			}
			var anchor []json.RawMessage
			var savedEpoch int64
			if json.Unmarshal([]byte(c.Anchor), &anchor) == nil && len(anchor) == 3 &&
				json.Unmarshal(anchor[0], &savedEpoch) == nil && savedEpoch != p.Epoch {
				return problem{409, "页面已更新，请重新选择评论位置"}
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO comment_anchors VALUES(?,?)", id, c.Anchor); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.comments(w, r, u)
}
