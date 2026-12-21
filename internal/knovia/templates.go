package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Keep only opaque request identifiers and the result of a successful
// creation. Never cache a preview or a private title for replay.
const templateSchema = `
 CREATE TABLE IF NOT EXISTS template_instances(
  token_hash TEXT PRIMARY KEY, actor_id INTEGER NOT NULL, command_hash TEXT NOT NULL,
  space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE, root_id INTEGER NOT NULL,
  template TEXT NOT NULL, version INTEGER NOT NULL
 );
 CREATE TABLE IF NOT EXISTS deleted_template_receipts(
   token_hash TEXT PRIMARY KEY, expires INTEGER NOT NULL
 );
 CREATE TRIGGER IF NOT EXISTS keep_template_receipt BEFORE DELETE ON template_instances BEGIN
   INSERT OR IGNORE INTO deleted_template_receipts VALUES(old.token_hash,unixepoch()+1800);
 END;`

var invalidTemplate = problem{400, "请检查模板、名称和目标位置"}
var staleTemplate = problem{409, "模板或目标位置已变化，请重新预览"}
var replayTemplate = errors.New("template request already committed")

type templateCommand struct {
	LibrarySpace int64             `json:"librarySpace,omitempty"`
	Version      int64             `json:"version,omitempty"`
	Values       map[string]string `json:"values,omitempty"`
	UserID       int64             `json:"userId"`
	Template     string            `json:"template"`
	Name         string            `json:"name"`
	Space        int64             `json:"space"`
	Parent       int64             `json:"parent"`
	Skip         []string          `json:"skip,omitempty"`
	Introduction string            `json:"introduction,omitempty"`
	Visibility   string            `json:"visibility,omitempty"`
	DefaultRole  string            `json:"defaultRole,omitempty"`
	Sharing      bool              `json:"sharing,omitempty"`
	Token        string            `json:"token,omitempty"`
}

func (c templateCommand) profile() Space {
	return Space{Name: c.Name, DefaultRole: c.DefaultRole, Visibility: c.Visibility, Introduction: c.Introduction, Sharing: c.Sharing}
}

func (c *templateCommand) readRequest(w http.ResponseWriter, r *http.Request, u User) error {
	r.Body = maxRequestBody(w, r.Body, 256<<10)
	if err := read(w, r, c); err != nil {
		return err
	}
	if c.UserID != u.ID {
		return problem{403, "内容不存在或无权访问"}
	}
	c.Name = strings.TrimSpace(c.Name)
	kind, raw, custom := strings.Cut(c.Template, ":")
	if len(c.Token) > 160 || utf8.RuneCountInString(c.Name) > 100 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 || strings.Contains(c.Name, "{{") {
		return invalidTemplate
	}
	if c.LibrarySpace != 0 && (!custom || c.createsSpace() || c.LibrarySpace <= 0 || c.LibrarySpace == c.Space) {
		return invalidTemplate
	}
	if custom {
		if id := parseID(raw); id < 1 || raw != strconv.FormatInt(id, 10) || c.Version < 1 {
			return invalidTemplate
		}
		switch kind {
		case "custom":
			if c.Name != "" || len(c.Skip) != 0 {
				return invalidTemplate
			}
		case "directory", "space":
			if len(c.Skip) > 100 || !templateLine(c.Name, 100) || strings.ContainsAny(c.Name, "{}") {
				return invalidTemplate
			}
		default:
			return invalidTemplate
		}
	} else if c.Version != 0 || c.Values != nil || c.Name == "" || len(c.Skip) > len(projectSections) {
		return invalidTemplate
	}
	if c.createsSpace() {
		if c.Space != 0 || c.Parent != 0 {
			return invalidTemplate
		}
		sp := c.profile()
		if err := validateNewSpace(&sp); err != nil {
			return err
		}
		c.Visibility, c.DefaultRole = sp.Visibility, sp.DefaultRole
	} else if c.Space < 1 || c.Parent < 0 || c.Introduction != "" || c.Visibility != "" || c.DefaultRole != "" || c.Sharing {
		return invalidTemplate
	}
	return nil
}

type templatePlan struct {
	FileCount          int   `json:"fileCount,omitempty"`
	FileBytes          int64 `json:"fileBytes,omitempty"`
	files              []templateFile
	targets            map[int64]int
	StarterPages       []string `json:"starterPages,omitempty"`
	StarterDirectories []string `json:"starterDirectories,omitempty"`
	starters           starterTemplates
	Pages              []templateNode `json:"pages"`
	Destination        string         `json:"destination"`
	Shared             bool           `json:"shared"`
	Visibility         string         `json:"visibility"`
	Sharing            bool           `json:"sharing"`
	DefaultRole        string         `json:"defaultRole"`
	Restricted         bool           `json:"restricted"`
	Token              string         `json:"token"`
}

type templateResult struct {
	Space int64 `json:"space"`
	Root  int64 `json:"root"`
}

// The token covers the exact rendered content, inherited permission rules,
// destination and automatic shares. The response never includes those grants.
func (s *Server) planTemplate(tx *sql.Tx, r *http.Request, u User, c templateCommand, nonce string, issued time.Time) (templatePlan, error) {
	var plan templatePlan
	var scope string
	var shares []shareRecord
	space := c.Name
	if c.createsSpace() {
		if err := checkNewSpace(tx, u); err != nil {
			return plan, err
		}
		plan.Destination = c.Name
		plan.Visibility, plan.DefaultRole, plan.Sharing = c.Visibility, c.DefaultRole, c.Sharing
		if c.Template == "ops" {
			plan.addStarters(opsStarters(u))
		}
	} else {
		parent, err := s.bulkTarget(tx, u, bulkDestination{Space: c.Space, Parent: c.Parent})
		if err != nil {
			return plan, err
		}
		if err = tx.QueryRow(pageAncestors+`SELECT s.name,p.visibility,p.sharing,s.default_role,
    EXISTS(SELECT 1 FROM ancestors JOIN page_restrictions ON page_id=id),
    json_array(default_role,
    (SELECT json_group_array(json_array(m.user_id,a.user_id IS NOT NULL) ORDER BY m.user_id)
       FROM space_memberships m LEFT JOIN active_managers a USING(space_id,user_id)
       WHERE m.space_id=s.id AND m.user_id NOT IN (SELECT user_id FROM suspended_users)
       AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=m.space_id AND b.user_id=m.user_id)),
    (SELECT json_group_array(json_array(g.group_id,g.user_id) ORDER BY g.group_id,g.user_id)
       FROM group_users g JOIN space_memberships m USING(user_id) WHERE m.space_id=s.id
       AND g.group_id IN (SELECT group_id FROM page_group_grants JOIN ancestors ON page_id=id)),
    (SELECT json_group_array(json_array(id,parent_id) ORDER BY depth) FROM ancestors),
    (SELECT json_group_array(json_array(page_id,user_id,role) ORDER BY page_id,user_id) FROM page_user_grants JOIN ancestors ON id=page_id),
    (SELECT json_group_array(json_array(page_id,group_id,role) ORDER BY page_id,group_id) FROM page_group_grants JOIN ancestors ON id=page_id),
    (SELECT json_group_array(json_array(page_id,role) ORDER BY page_id) FROM page_default_permissions JOIN ancestors ON id=page_id),
    (SELECT json_group_array(json_array(id,abilities) ORDER BY id) FROM permission_sets WHERE space_id=s.id))
    FROM active_spaces s JOIN space_profiles p ON s.id=p.space_id WHERE s.id=?`, c.Parent, c.Space).
			Scan(&space, &plan.Visibility, &plan.Sharing, &plan.DefaultRole, &plan.Restricted, &scope); err != nil {
			return plan, err
		}
		if strings.HasPrefix(plan.DefaultRole, "set:") {
			plan.DefaultRole = "custom"
		}
		plan.Destination = space
		if c.Parent != 0 {
			plan.Destination += " / " + parent.Title
		}
		shares, err = newChapterShares(tx, c.Space, c.Parent, u.ID)
		if err != nil {
			return plan, err
		}
		plan.Shared = len(shares) > 0
	}
	if c.LibrarySpace != 0 {
		if err := requireSpaceManagement(tx, u, c.LibrarySpace); err != nil {
			return plan, err
		}
		if err := requireSpaceManagement(tx, u, c.Space); err != nil {
			return plan, err
		}
	}
	var pages []templateNode
	var err error
	if c.Version != 0 && (c.directory() || c.createsSpace()) {
		pages, err = s.treePages(tx, u, c, templateDate(issued), space, &plan)
	} else {
		pages, err = s.templatePages(tx, u, c, templateDate(issued), space)
	}
	if err != nil {
		return plan, err
	}
	// Starter templates must also fit the actual space and author names
	// before showing a preview. The creation transaction validates again.
	if c.createsSpace() {
		if _, err := plan.starters.validate(tx, u, space, templateDate(issued), len(pages)); err != nil {
			return plan, err
		}
	}
	if c.directory() {
		rows, err := tx.Query("SELECT id FROM pages WHERE space_id=? AND parent_id IS nullif(?,0) AND deleted=0 AND title=?", c.Space, c.Parent, pages[0].Title)
		if err != nil {
			return plan, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				return plan, err
			}
			if visible, _ := pageRights(tx, u, id, c.Space); visible {
				return plan, problem{409, "该位置已有同名目录，请修改名称"}
			}
		}
		if err = rows.Err(); err != nil {
			return plan, err
		}
	}
	for i := range pages {
		pages[i].HTML, err = s.cleanPageHTML(pages[i].HTML)
		if err != nil {
			return plan, err
		}
	}
	plan.Pages = pages
	if err = s.prepareTemplate(tx, r, u, c.library(), &plan); err != nil {
		return plan, err
	}
	if plan.FileCount > 0 && !allowed(tx, u, c.Parent, c.Space, "upload") {
		return plan, sql.ErrNoRows
	}
	c.Token = ""
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	if err = json.NewEncoder(mac).Encode([]any{"template.v1", nonce, c, plan, scope, shares, plan.starters}); err != nil {
		return plan, err
	}
	plan.Token = nonce + "." + hex.EncodeToString(mac.Sum(nil))
	return plan, nil
}

func (s *Server) previewTemplate(w http.ResponseWriter, r *http.Request, u User) error {
	var c templateCommand
	if err := c.readRequest(w, r, u); err != nil {
		return err
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	now := time.Now()
	plan, err := s.planTemplate(tx, r, u, c, strconv.FormatInt(now.Unix(), 10)+"-"+rand.Text(), now)
	if err != nil {
		return err
	}
	if err = plan.previewContent(); err != nil {
		return err
	}
	write(w, 200, plan)
	return nil
}

func (plan *templatePlan) previewContent() error {
	for i, n := range plan.Pages {
		if n.rich {
			body, err := inertTemplateHTML(plan.Pages, i, plan.targets)
			if err != nil {
				return err
			}
			n.HTML = body
		}
		plan.Pages[i].HTML = n.content(plan.Pages, i, 0)
	}
	return nil
}
func (c templateCommand) library() int64 {
	if c.LibrarySpace != 0 {
		return c.LibrarySpace
	}
	return c.Space
}

// The same check runs before reservation and in the final transaction. Two
// racing submissions can stage separate files, but only one publishes them.
func (s *Server) confirmTemplate(tx *sql.Tx, r *http.Request, u User, c templateCommand, out *templateResult) (templatePlan, error) {
	var empty templatePlan
	var hash string
	err := tx.QueryRow("SELECT command_hash,space_id,root_id FROM template_instances WHERE token_hash=? AND actor_id=?", digest(c.Token), u.ID).Scan(&hash, &out.Space, &out.Root)
	if err == nil {
		if hash != impactToken(c) {
			return empty, staleTemplate
		}
		if _, err := s.live(tx, u, out.Root, false); err != nil {
			return empty, err
		}
		return empty, replayTemplate
	}
	if err != sql.ErrNoRows {
		return empty, err
	}
	// A cascading space purge removes the result, but must not make a
	// recently submitted creation request valid again.
	var removed bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM deleted_template_receipts WHERE token_hash=?)", digest(c.Token)).Scan(&removed); err != nil {
		return empty, err
	}
	if removed {
		return empty, staleTemplate
	}
	nonce, _, ok := strings.Cut(c.Token, ".")
	stamp, _, _ := strings.Cut(nonce, "-")
	unix, err := strconv.ParseInt(stamp, 10, 64)
	issued := time.Unix(unix, 0)
	if !ok || err != nil || time.Since(issued) > 30*time.Minute || issued.After(time.Now()) {
		return empty, staleTemplate
	}
	plan, err := s.planTemplate(tx, r, u, c, nonce, issued)
	if err != nil {
		return empty, err
	}
	if !hmac.Equal([]byte(plan.Token), []byte(c.Token)) {
		return empty, staleTemplate
	}
	return plan, nil
}

func (s *Server) createTemplateInstance(w http.ResponseWriter, r *http.Request, u User) error {
	var c templateCommand
	if err := c.readRequest(w, r, u); err != nil {
		return err
	}
	var out templateResult
	err := s.instantiate(r, u, c, &out)
	if err == replayTemplate {
		write(w, 200, out)
		return nil
	}
	if err != nil {
		return err
	}
	write(w, 201, out)
	return nil
}

func (s *Server) instantiate(r *http.Request, u User, c templateCommand, out *templateResult) error {
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	plan, err := s.confirmTemplate(tx, r, u, c, out)
	if err != nil {
		return err
	}
	first, err := reservePageIDs(tx, len(plan.Pages))
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	finish()
	s.storageWork.RLock()
	defer s.storageWork.RUnlock()
	b := bulkBatch{s: s, indexTags: c.createsSpace() || c.directory() && c.Version != 0, pages: make([]bulkPage, len(plan.Pages))}
	defer b.close()
	if err = plan.materialize(r, &b, c.Space, u.ID, first); err != nil {
		return err
	}
	created := time.Now().Unix()
	for i, n := range plan.Pages {
		if err = r.Context().Err(); err != nil {
			return err
		}
		parent := c.Parent
		if n.parent >= 0 {
			parent = first + int64(n.parent)
		}
		p := &b.pages[i]
		p.Page = Page{ID: first + int64(i), Parent: parent, Title: n.Title, Tags: n.Tags, Sort: created, HTML: n.content(plan.Pages, i, first)}
		p.Body = plain(p.HTML)
		if err = p.prepareDocument(s.storeDocument); err != nil {
			return err
		}
		if p.size, err = s.documentSize(p.ID, p.document); err != nil {
			return err
		}
		if err = b.reserve(r, c.Space, 0, p.size); err != nil {
			return err
		}
	}
	d := bulkDestination{Space: c.Space, Parent: c.Parent}
	return b.publishTo(r, u, &d, true, func(tx *sql.Tx, u User) error {
		if _, err := s.confirmTemplate(tx, r, u, c, out); err != nil {
			return err
		}
		if c.createsSpace() {
			sp := c.profile()
			if err := insertSpace(tx, u, &sp); err != nil {
				return err
			}
			d.Space = sp.ID
			if err := s.installStarters(tx, u, d.Space, plan.starters); err != nil {
				return err
			}
		}
		out.Root, out.Space = first, d.Space
		if _, err := tx.Exec("DELETE FROM deleted_template_receipts WHERE expires<unixepoch()"); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO template_instances VALUES(?,?,?,?,?,?,?)", digest(c.Token), u.ID, impactToken(c), d.Space, first, c.Template, max(c.Version, 1)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
    VALUES(?,?,?,'web','page',?,'template.create','success',?,'template,version')`, rand.Text(), d.Space, u.ID, first, rand.Text())
		return err
	})
}
