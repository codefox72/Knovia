package knovia

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Page struct {
	ID                int64  `json:"id"`
	Space             int64  `json:"space"`
	Parent            int64  `json:"parent"`
	Title             string `json:"title"`
	Sort              int64  `json:"sort"`
	Deleted           bool   `json:"deleted"`
	Public            bool   `json:"public"`
	Descendants       bool   `json:"descendants"`
	Indexable         bool   `json:"indexable"`
	Tags              string `json:"tags"`
	HTML              string `json:"html,omitempty"`
	Body              string `json:"body,omitempty"`
	State             string `json:"state,omitempty"`
	Revision          int64  `json:"revision"`
	Epoch             int64  `json:"epoch"`
	Updated           int64  `json:"updated"`
	Created           int64  `json:"created,omitempty"`
	Creator           string `json:"creator,omitempty"`
	CreatorHasAvatar  bool   `json:"creatorHasAvatar,omitempty"`
	ShareID           string `json:"shareId,omitempty"`
	OriginalPath      string `json:"originalPath,omitempty"`
	Writable          bool   `json:"writable"`
	ManagePermissions bool   `json:"managePermissions,omitempty"`
	Restricted        bool   `json:"restricted,omitempty"`
	document          string
}

const trashPathField = "CASE WHEN deleted THEN coalesce((SELECT path FROM trash_paths WHERE page_id=pages.id),'') ELSE '' END"
const creationFields = `coalesce((SELECT created FROM page_creation WHERE page_id=pages.id),0),
	coalesce((SELECT u.name FROM page_creation c JOIN users u ON u.id=c.creator_id WHERE c.page_id=pages.id),''),
	EXISTS(SELECT 1 FROM page_creation c JOIN account_details a ON a.user_id=c.creator_id WHERE c.page_id=pages.id AND a.avatar IS NOT NULL)`
const pageFields = "id,space_id,coalesce(parent_id,0),title,sort,deleted,public,descendants,indexable,tags,html,body,state,revision,epoch,updated,coalesce((SELECT token FROM shares WHERE page_id=pages.id),''),coalesce((SELECT version FROM page_documents WHERE page_id=pages.id),'')," + trashPathField + "," + creationFields
const listFields = "id,space_id,coalesce(parent_id,0),title,sort,deleted,public,descendants,indexable,tags,'','','',revision,epoch,updated,coalesce((SELECT token FROM shares WHERE page_id=pages.id),''),''," + trashPathField + ",0,'',0"

type scanner interface{ Scan(...any) error }
type reader interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

func scanPage(row scanner) (Page, error) {
	var p Page
	err := row.Scan(&p.ID, &p.Space, &p.Parent, &p.Title, &p.Sort, &p.Deleted, &p.Public, &p.Descendants, &p.Indexable, &p.Tags, &p.HTML, &p.Body, &p.State, &p.Revision, &p.Epoch, &p.Updated, &p.ShareID, &p.document, &p.OriginalPath, &p.Created, &p.Creator, &p.CreatorHasAvatar)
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
	p.HTML, p.Body, p.State = content.HTML, content.Body, content.State
	return nil
}

func (s *Server) writePage(w http.ResponseWriter, status int, q reader, u User, p Page) error {
	if err := s.loadPage(&p); err != nil {
		return err
	}
	projectPageParent(q, u, &p)
	write(w, status, p)
	return nil
}

func parseID(s string) int64       { n, _ := strconv.ParseInt(s, 10, 64); return n }
func pageID(r *http.Request) int64 { return parseID(r.PathValue("id")) }

const spaceRoleSQL = "CASE open WHEN 1 THEN 'edit' WHEN 2 THEN 'view' ELSE 'none' END"

func spacePermissionCode(role string, legacyOpen bool) (int, error) {
	switch role {
	case "edit":
		return 1, nil
	case "view":
		return 2, nil
	case "none":
		return 0, nil
	case "":
		if legacyOpen {
			return 1, nil
		}
		return 0, nil
	default:
		return 0, problem{400, "请选择有效的页面默认权限"}
	}
}

func can(q reader, u User, space int64, edit bool) bool {
	code, manages, err := spaceAccess(q, u, space)
	return err == nil && (manages || code == 1 || !edit && code == 2)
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
	view, writable := pageRights(q, u, p.ID, p.Space)
	if !view || edit && !writable {
		return p, sql.ErrNoRows
	}
	p.Writable = writable
	p.ManagePermissions = canManagePagePermissions(q, u, p.Space)
	redactTrashPath(q, u, &p)
	p.Restricted, err = pageRestricted(q, p.ID)
	if err != nil {
		return p, err
	}
	return p, nil
}
func (s *Server) live(q reader, u User, id int64, edit bool) (Page, error) {
	p, err := s.access(q, u, id, edit)
	if err == nil && p.Deleted {
		return p, sql.ErrNoRows
	}
	return p, err
}
func visible(q reader, id int64) (bool, bool) {
	var shared, indexable bool
	err := q.QueryRow(`WITH RECURSIVE parents(id,parent_id,public,descendants,indexable,deleted) AS (
 SELECT id,parent_id,public,descendants,indexable,deleted FROM pages WHERE id=?
 UNION ALL SELECT p.id,p.parent_id,p.public,p.descendants,p.indexable,p.deleted FROM pages p JOIN parents a ON p.id=a.parent_id)
 SELECT count(*)>0 AND NOT EXISTS(SELECT 1 FROM parents WHERE deleted=1 OR id IN (SELECT page_id FROM page_restrictions)),coalesce(max(indexable),0)
 FROM parents WHERE public=1 AND (id=? OR descendants=1)`, id, id).Scan(&shared, &indexable)
	return err == nil && shared, indexable
}

type Space struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Open        bool   `json:"open"`
	DefaultRole string `json:"defaultRole"`
	Writable    bool   `json:"writable"`
	Manageable  bool   `json:"manageable"`
}

func (s *Server) spaces(w http.ResponseWriter, r *http.Request, u User) error {
	rows, err := s.db.Query("SELECT id,name,open=1," + spaceRoleSQL + " FROM spaces ORDER BY name,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	all := []Space{}
	for rows.Next() {
		var sp Space
		if err = rows.Scan(&sp.ID, &sp.Name, &sp.Open, &sp.DefaultRole); err != nil {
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
		if code, manages, err := spaceAccess(s.db, u, sp.ID); err == nil {
			sp.Writable = manages || code == 1
			sp.Manageable = manages
			result = append(result, sp)
		}
	}
	write(w, 200, result)
	return nil
}
func (s *Server) createSpace(w http.ResponseWriter, r *http.Request, u User) error {
	var sp Space
	if err := read(w, r, &sp); err != nil {
		return err
	}
	code, err := spacePermissionCode(sp.DefaultRole, sp.Open)
	if err != nil {
		return err
	}
	sp.Open = code == 1
	sp.DefaultRole = map[int]string{0: "none", 1: "edit", 2: "view"}[code]
	sp.Name = strings.TrimSpace(sp.Name)
	if sp.Name == "" {
		return problem{400, "请输入空间名称"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	var allowed bool
	if err = tx.QueryRow(`SELECT u.admin OR ws.members_can_create_spaces
		FROM users u CROSS JOIN workspace_settings ws WHERE u.id=? AND ws.singleton=1`, u.ID).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return problem{403, "只有管理员可以创建空间"}
	}
	if err = tx.QueryRow(`INSERT INTO spaces(id,name,open)
		SELECT latest+1,?,? FROM space_number WHERE singleton=1 RETURNING id`, sp.Name, code).Scan(&sp.ID); err != nil {
		return err
	}
	if err = assignSpaceAdministrator(tx, sp.ID, u.ID); err != nil {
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
	if !canEnterSpace(s.db, u, space) {
		return sql.ErrNoRows
	}
	pages, err := s.list(s.db, "SELECT "+listFields+" FROM pages WHERE space_id=? AND deleted=? ORDER BY sort,id", space, r.URL.Query().Get("trash") == "1")
	if err != nil {
		return err
	}
	write(w, 200, permittedPages(s.db, u, pages))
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
	if in.Parent == 0 && !can(tx, u, in.Space, true) {
		return sql.ErrNoRows
	}
	if in.Parent != 0 {
		parent, err := s.live(tx, u, in.Parent, true)
		if err != nil {
			return err
		}
		if parent.Space != in.Space {
			return problem{400, "上级页面必须位于同一空间"}
		}
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = "未命名页面"
	}
	in.ID, err = nextPageID(tx)
	if err != nil {
		return err
	}
	in.Creator, in.Created = u.Name, time.Now().Unix()
	if _, err = tx.Exec(`INSERT INTO pages(id,space_id,parent_id,title,sort,updated) VALUES(?,?,nullif(?,0),?,?,?)`, in.ID, in.Space, in.Parent, in.Title, in.Created, in.Created); err != nil {
		return err
	}
	if err = recordPageCreation(tx, in.ID, u.ID, in.Created); err != nil {
		return err
	}
	if err = s.storePage(tx, in.ID, in.Title, "", "", ""); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 201, in)
	return nil
}
func (s *Server) getPage(w http.ResponseWriter, r *http.Request, u User) error {
	p, err := s.access(s.db, u, pageID(r), false)
	if err != nil {
		return err
	}
	return s.writePage(w, 200, s.db, u, p)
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
func (s *Server) public(key string) (Page, error) {
	p, err := scanPage(s.db.QueryRow("SELECT "+pageFields+" FROM pages WHERE id=(SELECT page_id FROM shares WHERE token=?)", key))
	if err != nil {
		return p, err
	}
	ok, indexable := visible(s.db, p.ID)
	if !ok {
		return Page{}, sql.ErrNoRows
	}
	if err := s.loadPage(&p); err != nil {
		return p, err
	}
	p.State = ""
	p.Creator, p.Created, p.CreatorHasAvatar = "", 0, false
	p.Indexable = indexable
	return p, nil
}
func (s *Server) publicPage(w http.ResponseWriter, r *http.Request, _ User) error {
	p, err := s.public(r.PathValue("id"))
	if err != nil {
		return err
	}
	children, err := s.list(s.db, "SELECT "+listFields+" FROM pages WHERE parent_id=? AND deleted=0 ORDER BY sort,id", p.ID)
	if err != nil {
		return err
	}
	permitted := []Page{}
	for _, child := range children {
		if ok, _ := visible(s.db, child.ID); ok {
			permitted = append(permitted, child)
		}
	}
	write(w, 200, map[string]any{"page": p, "children": permitted})
	return nil
}

const subtree = `WITH RECURSIVE tree(id) AS (SELECT id FROM pages WHERE id=? UNION ALL SELECT p.id FROM pages p JOIN tree t ON p.parent_id=t.id) `

type pageChange struct {
	Title         *string
	Tags          *string
	Space         *int64
	Parent        *int64
	Sort          *int64
	Before, After int64
	Public        *bool
	Descendants   *bool
	Indexable     *bool
	Deleted       *bool
	Preview       string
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
	p, err := s.access(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	space, parent, err := s.pageMoveDestination(tx, u, p, change)
	if err != nil {
		return err
	}
	restrictedDestination, err := restrictedMoveDestination(tx, p, space, parent)
	if err != nil {
		return err
	}
	if (p.Restricted || restrictedDestination) && change.Public != nil && *change.Public {
		return problem{409, "受限页面不能公开分享"}
	}
	if change.Preview != "" {
		if err := validateMovePreviewChange(change); err != nil {
			return err
		}
		if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
			return err
		}
		impact, err := movePermissionImpact(tx, u, p, space, parent)
		if err != nil {
			return err
		}
		if err := confirmPermissionImpact(change.Preview, impact); err != nil {
			return err
		}
	}
	if change.Deleted != nil {
		if err := checkSubtreeRights(tx, u, p.ID, true); err != nil {
			return err
		}
		if err = recordTrashPaths(tx, p.ID, *change.Deleted); err != nil {
			return err
		}
	}
	if err := applyMovedPageSharing(tx, p, space, restrictedDestination); err != nil {
		return err
	}
	if change.Deleted != nil {
		if _, err = tx.Exec(subtree+`INSERT INTO page_updates(page_id,user_id)
			SELECT id,? FROM pages WHERE id IN (SELECT id FROM tree) AND deleted<>?
			ON CONFLICT(page_id) DO UPDATE SET user_id=excluded.user_id`, p.ID, u.ID, *change.Deleted); err != nil {
			return err
		}
		if _, err = tx.Exec(subtree+"UPDATE pages SET deleted=?,updated=unixepoch() WHERE id IN (SELECT id FROM tree) AND deleted<>?", p.ID, *change.Deleted, *change.Deleted); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE pages SET parent_id=nullif(?,0), title=coalesce(?,title),tags=coalesce(?,tags),sort=coalesce(?,sort),public=coalesce(?,public),descendants=coalesce(?,descendants),indexable=coalesce(?,indexable),updated=unixepoch() WHERE id=?`, parent, change.Title, change.Tags, change.Sort, change.Public, change.Descendants, change.Indexable, p.ID)
	if err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	titleChanged := change.Title != nil && *change.Title != p.Title
	if titleChanged {
		if err = s.loadPage(&p); err != nil {
			return err
		}
		if err = s.storePage(tx, p.ID, *change.Title, p.HTML, p.Body, p.State); err != nil {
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
	return s.getPage(w, r, u)
}

func (s *Server) pageMoveDestination(tx *sql.Tx, u User, p Page, change pageChange) (int64, int64, error) {
	space, parent := p.Space, p.Parent
	if change.Space != nil && *change.Space != space {
		space = *change.Space
		parent = 0
	}
	if change.Parent != nil {
		parent = *change.Parent
	}
	moving := space != p.Space || parent != p.Parent
	reordering := change.Sort != nil || change.Before != 0 || change.After != 0
	if moving && !can(tx, u, space, true) {
		return 0, 0, sql.ErrNoRows
	}
	if parent != 0 && (moving || reordering) {
		var cycle bool
		if err := tx.QueryRow(subtree+"SELECT EXISTS(SELECT 1 FROM tree WHERE id=?)", p.ID, parent).Scan(&cycle); err != nil {
			return 0, 0, err
		}
		target, err := s.access(tx, u, parent, true)
		if err != nil {
			return 0, 0, err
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
		if p.Restricted || restricted {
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

var pageLink = regexp.MustCompile(`href="/\?page=([0-9]+)(#[^"]*)?"`)

func updateLinks(tx *sql.Tx, id int64, html string) error {
	if _, err := tx.Exec("DELETE FROM links WHERE page_id=?", id); err != nil {
		return err
	}
	for _, m := range pageLink.FindAllStringSubmatch(html, -1) {
		if _, err := tx.Exec("INSERT OR IGNORE INTO links SELECT ?,id FROM pages WHERE id=?", id, parseID(m[1])); err != nil {
			return err
		}
	}
	return nil
}

type saveInput struct {
	Revision, Epoch          int64
	HTML, Body, State, Title string
	Delta                    string
	Source                   bool
	PreservedAnchors         map[int64]string
}

func (s *Server) save(w http.ResponseWriter, r *http.Request, u User) error {
	var in saveInput
	if err := read(w, r, &in); err != nil {
		return err
	}
	if _, err := base64.StdEncoding.DecodeString(in.State); err != nil {
		return problem{400, "协作状态格式无效"}
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	p, err := s.live(s.db, u, pageID(r), true)
	if err != nil {
		return err
	}
	if p.Revision != in.Revision || p.Epoch != in.Epoch {
		return s.writePage(w, 409, s.db, u, p)
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = "未命名页面"
	}
	in.HTML = s.clean.Sanitize(in.HTML)
	if err = s.loadPage(&p); err != nil {
		return err
	}
	contentChanged := p.Title != in.Title || p.HTML != in.HTML || (in.HTML == "" && p.Body != in.Body)
	if !in.Source && !contentChanged && p.Body == in.Body && p.State == in.State {
		projectPageParent(s.db, u, &p)
		write(w, 200, p)
		return nil
	}
	version, err := s.storeDocument(p.ID, in.Title, in.HTML, in.Body, in.State)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err = s.live(tx, u, p.ID, true)
	if err != nil {
		return err
	}
	if p.Revision != in.Revision || p.Epoch != in.Epoch {
		return s.writePage(w, 409, tx, u, p)
	}
	if in.Source {
		if err = preserveSourceAnchors(tx, p, in.PreservedAnchors); err != nil {
			return err
		}
		if err = captureHistory(tx, p.ID, u.ID); err != nil {
			return err
		}
		p.Epoch++
	}
	if err = tx.QueryRow(`UPDATE pages SET body=?,title=?,revision=revision+1,epoch=?,updated=unixepoch() WHERE id=? RETURNING updated`, in.Body, in.Title, p.Epoch, p.ID).Scan(&p.Updated); err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	if err = pointDocument(tx, p.ID, version); err != nil {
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
	p.State, p.HTML, p.Body, p.Title = in.State, in.HTML, in.Body, in.Title
	p.Revision++
	if err = tx.Commit(); err != nil {
		return err
	}
	if len(recipients) > 0 {
		go s.mailPageMentions(p, u, recipients)
	}
	if contentChanged || in.Source {
		s.wakeHistory()
	}
	notice := revisionNotice{Revision: p.Revision, Epoch: p.Epoch}
	if in.Delta != "" && len(in.Delta) < len(in.State) && len(in.Delta) <= 64<<10 {
		if _, err := base64.StdEncoding.DecodeString(in.Delta); err == nil {
			notice.Delta, notice.StateHash, notice.Title = in.Delta, digest(in.State), p.Title
		}
	}
	s.collab.publish(p.ID, notice)
	projectPageParent(s.db, u, &p)
	write(w, 200, p)
	return nil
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
	var in struct{ ID int64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	var title, version string
	if err = tx.QueryRow("SELECT title,version FROM history JOIN history_documents ON history_id=id WHERE id=? AND page_id=?", in.ID, p.ID).Scan(&title, &version); err != nil {
		return err
	}
	content, err := s.loadDocument(p.ID, version)
	if err != nil {
		return err
	}
	same, err := s.sameSnapshot(p, snapshotDocument{title: title, version: version})
	if err != nil {
		return err
	}
	if err = captureHistory(tx, p.ID, u.ID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE pages SET title=?,body=?,revision=revision+1,epoch=epoch+1,updated=unixepoch() WHERE id=?", title, content.Body, p.ID); err != nil {
		return err
	}
	if err = recordPageUpdate(tx, p.ID, u.ID); err != nil {
		return err
	}
	if err = pointDocument(tx, p.ID, version); err != nil {
		return err
	}
	if err = updateLinks(tx, p.ID, content.HTML); err != nil {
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
func (s *Server) search(w http.ResponseWriter, r *http.Request, u User) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	space := parseID(r.URL.Query().Get("space"))
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	tagFilter := tag
	exactTag := ""
	if r.URL.Query().Get("exactTag") == "1" {
		exactTag = normalizePageTag(tag)
		tagFilter = ""
	}
	titleOnly := r.URL.Query().Get("titleOnly") == "1"
	// Apply access checks before limiting results.
	snippet := `CASE WHEN ?<>'' AND instr(lower(body),lower(?))>29
		THEN '…'||substr(body,instr(lower(body),lower(?))-28,240) ELSE substr(body,1,240) END`
	fields := strings.Replace(listFields, "'','',''", "'',"+snippet+",''", 1)
	pages, err := s.list(s.db, "SELECT "+fields+` FROM pages WHERE deleted=0
		AND (?=0 OR space_id=?) AND (?='' OR instr(lower(title),lower(?))>0 OR (NOT ? AND instr(lower(body),lower(?))>0))
		AND (?='' OR tags<>'') AND (?='' OR instr(lower(tags),lower(?))>0)
		ORDER BY (instr(lower(title),lower(?))>0) DESC,updated DESC,id DESC`,
		q, q, q, space, space, q, q, titleOnly, q, exactTag, tagFilter, tagFilter, q)
	if err != nil {
		return err
	}
	result := []Page{}
	for _, p := range pages {
		if exactTag != "" && !hasPageTag(pageTags(p.Tags), exactTag) {
			continue
		}
		if allowed, _ := pageRights(s.db, u, p.ID, p.Space); allowed {
			projectPageParent(s.db, u, &p)
			result = append(result, p)
			if len(result) == 100 {
				break
			}
		}
	}
	write(w, 200, result)
	return nil
}
func (s *Server) backlinks(w http.ResponseWriter, r *http.Request, u User) error {
	if _, err := s.live(s.db, u, pageID(r), false); err != nil {
		return err
	}
	pages, err := s.list(s.db, "SELECT "+listFields+" FROM pages WHERE deleted=0 AND id IN (SELECT page_id FROM links WHERE target_id=?)", pageID(r))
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

type cursor struct {
	ID           int64
	Name, Anchor string
}

func (s *Server) pageCursors(page, user, epoch int64) ([]cursor, error) {
	rows, err := s.db.Query(`SELECT u.id,u.name,c.anchor FROM users u JOIN cursors c ON c.user_id=u.id
 WHERE c.page_id=? AND c.expires>unixepoch() AND u.id<>? AND c.epoch=? ORDER BY u.name`, page, user, epoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []cursor{}
	for rows.Next() {
		var c cursor
		if err = rows.Scan(&c.ID, &c.Name, &c.Anchor); err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	return all, rows.Err()
}

type cursorInput struct {
	Anchor string
	Epoch  int64
}

func (s *Server) updateCursor(page int64, u User, in cursorInput) (Page, error) {
	if len(in.Anchor) > 1024 {
		return Page{}, problem{400, "光标数据过长"}
	}
	p, err := s.live(s.db, u, page, false)
	if err != nil {
		return p, err
	}
	result, err := s.db.Exec(`INSERT INTO cursors SELECT id,?,?,?,unixepoch()+12
 FROM pages WHERE id=? AND epoch=? AND deleted=0
 ON CONFLICT(page_id,user_id) DO UPDATE SET anchor=excluded.anchor,epoch=excluded.epoch,expires=excluded.expires`,
		u.ID, in.Anchor, in.Epoch, p.ID, in.Epoch)
	if err != nil {
		return p, err
	}
	if changed, err := result.RowsAffected(); err == nil && changed > 0 {
		s.collab.publish(p.ID, revisionNotice{})
	}
	return p, nil
}

func (s *Server) presence(w http.ResponseWriter, r *http.Request, u User) error {
	var in cursorInput
	if err := read(w, r, &in); err != nil {
		return err
	}
	p, err := s.updateCursor(pageID(r), u, in)
	if err != nil {
		return err
	}
	all, err := s.pageCursors(p.ID, u.ID, p.Epoch)
	if err != nil {
		return err
	}
	write(w, 200, all)
	return nil
}

type Comment struct {
	ID, ReplyTo, User, Created int64
	Name, Quote, Body, Anchor  string
	Resolved                   bool
}

func (s *Server) comments(w http.ResponseWriter, r *http.Request, u User) error {
	p, err := s.live(s.db, u, pageID(r), false)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT c.id,coalesce(c.reply_to,0),u.id,u.name,c.quote,c.body,c.resolved,c.created,coalesce((SELECT anchor FROM comment_anchors WHERE comment_id=c.id),'') FROM comments c JOIN users u ON u.id=c.user_id WHERE c.page_id=? ORDER BY c.id`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	all := []Comment{}
	for rows.Next() {
		var c Comment
		if err = rows.Scan(&c.ID, &c.ReplyTo, &c.User, &c.Name, &c.Quote, &c.Body, &c.Resolved, &c.Created, &c.Anchor); err != nil {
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
	p, err := s.live(s.db, u, pageID(r), false)
	if err != nil {
		return err
	}
	var c Comment
	if err = read(w, r, &c); err != nil {
		return err
	}
	if c.ID != 0 {
		res, err := s.db.Exec(`UPDATE comments SET resolved=? WHERE id=? AND page_id=? AND (user_id=? OR ?=1)`, c.Resolved, c.ID, p.ID, u.ID, p.Writable)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
	} else {
		c.Body = strings.TrimSpace(c.Body)
		if len(c.Body) == 0 || len(c.Body) > 50000 || len(c.Quote) > 50000 {
			return problem{400, "评论长度无效"}
		}
		if c.ReplyTo != 0 {
			var id int64
			if err = s.db.QueryRow("SELECT id FROM comments WHERE id=? AND page_id=? AND reply_to IS NULL", c.ReplyTo, p.ID).Scan(&id); err != nil {
				return err
			}
		}
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		current, err := s.live(tx, u, p.ID, false)
		if err != nil {
			return err
		}
		res, err := tx.Exec("INSERT INTO comments(page_id,user_id,reply_to,quote,body) VALUES(?,?,nullif(?,0),?,?)", p.ID, u.ID, c.ReplyTo, c.Quote, c.Body)
		if err != nil {
			return err
		}
		if c.ReplyTo == 0 && c.Anchor != "" {
			if len(c.Anchor) > 2048 {
				return problem{400, "评论选区无效"}
			}
			var anchor []json.RawMessage
			var savedEpoch int64
			if json.Unmarshal([]byte(c.Anchor), &anchor) == nil && len(anchor) == 3 &&
				json.Unmarshal(anchor[0], &savedEpoch) == nil && savedEpoch != current.Epoch {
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
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	return s.comments(w, r, u)
}
