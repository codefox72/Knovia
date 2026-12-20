package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type docmostRow map[string]json.RawMessage

func (r docmostRow) str(key string) string {
	var value string
	_ = json.Unmarshal(r[key], &value)
	return value
}

func (r docmostRow) date(key string) int64 {
	t, err := time.Parse(time.RFC3339Nano, r.str(key))
	if err != nil {
		return 0
	}
	return t.Unix()
}

type DocmostImportReport struct {
	Users, Groups, Spaces, Pages, Files, Comments, History int
	SkippedAttachments, DisabledPublicShares, LockedPages  int
	RestrictedPages, PageGrants                            int
	UnsupportedNodes                                       map[string]int
}

// ImportDocmost creates a new data directory from a Docmost JSON stream and an
// optional offline Knovia backup. The caller owns the resulting directory.
func ImportDocmost(source io.Reader, base, output string, roots []string, sourceHost ...string) (report DocmostImportReport, err error) {
	report.UnsupportedNodes = map[string]int{}
	tables := map[string][]docmostRow{}
	finished := false
	decoder := json.NewDecoder(source)
	for {
		var entry []json.RawMessage
		if err = decoder.Decode(&entry); errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return report, fmt.Errorf("read Docmost export: %w", err)
		}
		if len(entry) != 2 {
			return report, errors.New("invalid Docmost export row")
		}
		var table string
		var row docmostRow
		if json.Unmarshal(entry[0], &table) != nil || json.Unmarshal(entry[1], &row) != nil || row == nil {
			return report, errors.New("invalid Docmost export row")
		}
		if finished {
			return report, errors.New("unexpected row after Docmost export end")
		}
		if table == "_end" {
			finished = true
			continue
		}
		tables[table] = append(tables[table], row)
	}
	if !finished {
		return report, errors.New("incomplete Docmost export")
	}
	if len(tables["users"]) == 0 {
		return report, errors.New("Docmost export contains no users")
	}
	if len(tables["workspaces"]) > 1 || len(tables["user_mfa"]) > 0 {
		return report, errors.New("multiple workspaces or active MFA require manual mapping")
	}
	report.DisabledPublicShares = len(tables["shares"])
	var baseDatabase string
	if base != "" {
		base, err = filepath.Abs(base)
		if err != nil {
			return report, err
		}
		output, err = filepath.Abs(output)
		if err != nil {
			return report, err
		}
		base, err = filepath.EvalSymlinks(base)
		if err != nil {
			return report, err
		}
		parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(output))
		if resolveErr != nil {
			return report, resolveErr
		}
		rel, relErr := filepath.Rel(base, filepath.Join(parent, filepath.Base(output)))
		if relErr != nil {
			return report, relErr
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return report, errors.New("output must be outside the base directory")
		}
		baseDatabase, err = dataDatabasePath(base)
		if err != nil {
			return report, err
		}
		if info, statErr := os.Stat(baseDatabase); statErr != nil || !info.Mode().IsRegular() {
			return report, errors.New("base must contain a Knovia database")
		}
	}
	if err = os.Mkdir(output, 0700); err != nil {
		return report, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(output)
		}
	}()
	if base != "" {
		if err = os.CopyFS(output, os.DirFS(base)); err != nil {
			return report, err
		}
		if filepath.Base(baseDatabase) == previousDatabase {
			if err = renameImportedDatabase(output); err != nil {
				return report, err
			}
		}
	}
	s, err := Open(filepath.Join(output, databaseName), nil)
	if err != nil {
		return report, err
	}
	defer s.Close()
	tx, err := s.db.Begin()
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	importer := docmostImporter{s: s, tx: tx, report: &report, users: map[string]int64{}, groups: map[string]int64{}, spaces: map[string]int64{}, pages: map[string]int64{}, pageLinks: map[string]int64{}, files: map[string]docmostFile{}, roots: roots}
	if len(sourceHost) > 0 {
		importer.sourceHost = sourceHost[0]
	}
	if err = importer.run(tables); err != nil {
		return report, err
	}
	if err = tx.Commit(); err != nil {
		return report, err
	}
	if err = s.Close(); err != nil {
		return report, err
	}
	complete = true
	return report, nil
}

type docmostFile struct {
	id   string
	page int64
}
type docmostImporter struct {
	s                                       *Server
	tx                                      *sql.Tx
	report                                  *DocmostImportReport
	users, groups, spaces, pages, pageLinks map[string]int64
	files                                   map[string]docmostFile
	roots                                   []string
	sourceHost                              string
	err                                     error
}

func (m *docmostImporter) exec(query string, args ...any) int64 {
	if m.err != nil {
		return 0
	}
	result, err := m.tx.Exec(query, args...)
	if err != nil {
		m.err = err
		return 0
	}
	id, _ := result.LastInsertId()
	return id
}

func (m *docmostImporter) run(t map[string][]docmostRow) error {
	var pages int
	if err := m.tx.QueryRow("SELECT count(*) FROM pages").Scan(&pages); err != nil {
		return err
	}
	if pages != 0 {
		return errors.New("base already contains pages")
	}
	for _, r := range t["users"] {
		email := strings.TrimSpace(r.str("email"))
		hash := []byte(r.str("password"))
		if email == "" || r.str("id") == "" {
			return errors.New("source user has no ID or email")
		}
		if len(hash) != 60 || !(strings.HasPrefix(string(hash), "$2a$") || strings.HasPrefix(string(hash), "$2b$") || strings.HasPrefix(string(hash), "$2y$")) {
			return errors.New("source user has no supported bcrypt hash")
		}
		if _, err := bcrypt.Cost(hash); err != nil {
			return errors.New("source user has no supported bcrypt hash")
		}
		admin := r.str("role") == "owner" || r.str("role") == "admin"
		m.exec("INSERT INTO users(email,name,password,admin) VALUES(?,?,?,?) ON CONFLICT(email) DO UPDATE SET name=excluded.name,password=excluded.password,admin=excluded.admin", email, r.str("name"), hash, admin)
		if m.err != nil {
			return m.err
		}
		var id int64
		if err := m.tx.QueryRow("SELECT id FROM users WHERE email=?", email).Scan(&id); err != nil {
			return err
		}
		m.users[r.str("id")] = id
		m.exec("DELETE FROM sessions WHERE user_id=?", id)
		if r.str("deactivated_at") != "" || r.str("deleted_at") != "" {
			m.exec("INSERT OR IGNORE INTO suspended_users VALUES(?)", id)
		}
		m.report.Users++
	}
	for _, r := range t["groups"] {
		if r.str("deleted_at") != "" {
			continue
		}
		m.groups[r.str("id")] = m.exec("INSERT INTO groups(name) VALUES(?)", r.str("name"))
		m.report.Groups++
	}
	for _, r := range t["group_users"] {
		group, user := m.groups[r.str("group_id")], m.users[r.str("user_id")]
		if group != 0 && user != 0 {
			m.exec("INSERT OR IGNORE INTO group_users VALUES(?,?)", group, user)
		}
	}
	for _, r := range t["spaces"] {
		id := m.exec("INSERT INTO spaces(id,name,default_role) SELECT latest+1,?,'none' FROM space_number WHERE singleton=1", r.str("name"))
		m.spaces[r.str("id")] = id
		m.report.Spaces++
	}
	deletedSpaces := map[string]bool{}
	for _, r := range t["spaces"] {
		deletedSpaces[r.str("id")] = r.str("deleted_at") != ""
	}
	if m.err != nil {
		return m.err
	}
	rows := t["pages"]
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].str("position") < rows[j].str("position") })
	pageParents, pageSpaces := map[string]string{}, map[string]string{}
	for i, r := range rows {
		space := m.spaces[r.str("space_id")]
		if space == 0 {
			return errors.New("source page references an unknown space")
		}
		id := m.exec("INSERT INTO pages(space_id,title,sort,deleted,updated) VALUES(?,?,?,?,?)", space, r.str("title"), i, r.str("deleted_at") != "" || deletedSpaces[r.str("space_id")], r.date("updated_at"))
		creator := m.users[r.str("creator_id")]
		created := r.date("created_at")
		if id != 0 && (creator != 0 || created != 0) {
			if err := recordPageCreation(m.tx, id, creator, created); err != nil {
				return err
			}
		}
		if updater := m.users[r.str("last_updated_by_id")]; id != 0 && updater != 0 {
			if err := recordPageUpdate(m.tx, id, updater); err != nil {
				return err
			}
		}
		key := r.str("id")
		if key == "" || m.pages[key] != 0 {
			return errors.New("missing or duplicate page ID")
		}
		m.pages[key] = id
		pageParents[key], pageSpaces[key] = r.str("parent_page_id"), r.str("space_id")
		m.pageLinks[r.str("id")] = id
		if slug := r.str("slug_id"); slug != "" {
			m.pageLinks[slug] = id
		}
		if string(r["is_locked"]) == "true" {
			m.report.LockedPages++
		}
		m.report.Pages++
	}
	for _, r := range rows {
		if parent := r.str("parent_page_id"); parent != "" {
			if m.pages[parent] == 0 || pageSpaces[parent] != r.str("space_id") {
				return errors.New("source page references an unknown parent or a parent in another space")
			}
			for ancestor, distance := parent, 0; ancestor != ""; ancestor, distance = pageParents[ancestor], distance+1 {
				if ancestor == r.str("id") || distance >= len(rows) {
					return errors.New("source page tree contains a cycle")
				}
			}
			m.exec("UPDATE pages SET parent_id=? WHERE id=?", m.pages[parent], m.pages[r.str("id")])
		}
	}
	if m.err != nil {
		return m.err
	}
	if err := m.importPermissions(t, pageParents, pageSpaces, deletedSpaces); err != nil {
		return err
	}
	for _, r := range t["attachments"] {
		page := m.pages[r.str("page_id")]
		if page == 0 || r.str("deleted_at") != "" {
			m.report.SkippedAttachments++
			continue
		}
		if err := m.copyFile(page, r); err != nil {
			return err
		}
	}
	for _, r := range rows {
		id := m.pages[r.str("id")]
		rendered := m.html(r["content"], id)
		if err := m.s.storePage(m.tx, Page{ID: id, Title: r.str("title"), HTML: rendered, Body: plain(rendered)}); err != nil {
			return err
		}
		m.exec("UPDATE pages SET body=? WHERE id=?", plain(rendered), id)
		if err := updateLinks(m.tx, id, rendered); err != nil {
			return err
		}
	}
	m.exec("UPDATE page_number SET latest=max(latest,(SELECT coalesce(max(id),0) FROM pages)) WHERE singleton=1")
	m.exec(`WITH RECURSIVE paths(id,label) AS (
 SELECT p.id,s.name || ' / ' || p.title FROM pages p JOIN spaces s ON s.id=p.space_id WHERE p.parent_id IS NULL
 UNION ALL SELECT p.id,paths.label || ' / ' || p.title FROM pages p JOIN paths ON p.parent_id=paths.id
 ) INSERT OR IGNORE INTO trash_paths SELECT paths.id,paths.label FROM paths JOIN pages p ON p.id=paths.id WHERE p.deleted=1`)
	return m.activity(t)
}

func (m *docmostImporter) copyFile(page int64, r docmostRow) error {
	key := strings.TrimPrefix(r.str("file_path"), "/")
	if !filepath.IsLocal(key) || key == "." || path.Clean(key) != key {
		return errors.New("invalid Docmost attachment storage path")
	}
	var source *os.File
	for _, root := range m.roots {
		dir, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		found, err := dir.Open(key)
		dir.Close()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if source != nil {
			source.Close()
			found.Close()
			return fmt.Errorf("attachment %s exists in multiple storage roots", r.str("id"))
		}
		source = found
		defer source.Close()
	}
	if source == nil {
		return fmt.Errorf("missing attachment %s", r.str("id"))
	}
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("attachment is not a regular file")
	}
	var expected int64
	if json.Unmarshal(r["file_size"], &expected) == nil && expected > 0 && expected != info.Size() {
		return fmt.Errorf("attachment %s has unexpected size", r.str("id"))
	}
	id, err := token()
	if err != nil {
		return err
	}
	target, err := os.OpenFile(filepath.Join(m.s.uploads, id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	mime := r.str("mime_type")
	if mime == "" {
		mime = "application/octet-stream"
	}
	m.exec("INSERT INTO files VALUES(?,?,?,?)", id, page, r.str("file_name"), mime)
	file := docmostFile{id: id, page: page}
	m.files[r.str("id")] = file
	m.files[key] = file
	m.report.Files++
	return m.err
}

func (m *docmostImporter) activity(t map[string][]docmostRow) error {
	comments := map[string]int64{}
	for _, r := range t["comments"] {
		page, user := m.pages[r.str("page_id")], m.users[r.str("creator_id")]
		if r.str("deleted_at") != "" {
			continue
		}
		if page == 0 || user == 0 {
			return errors.New("comment has no mapped page or author")
		}
		id := m.exec("INSERT INTO comments(page_id,user_id,quote,body,resolved,created) VALUES(?,?,?,?,?,?)", page, user, r.str("selection"), plain(m.html(r["content"], page)), r.str("resolved_at") != "", r.date("created_at"))
		comments[r.str("id")] = id
		m.report.Comments++
	}
	for _, r := range t["comments"] {
		id, parent := comments[r.str("id")], comments[r.str("parent_comment_id")]
		if id != 0 && parent != 0 {
			m.exec("UPDATE comments SET reply_to=? WHERE id=?", parent, id)
		}
	}
	history := t["page_history"]
	sort.SliceStable(history, func(i, j int) bool { return history[i].date("created_at") < history[j].date("created_at") })
	for _, r := range history {
		page, user := m.pages[r.str("page_id")], m.users[r.str("last_updated_by_id")]
		if page == 0 || user == 0 {
			return errors.New("history entry has no mapped page or author")
		}
		if m.err != nil {
			return m.err
		}
		rendered := m.html(r["content"], page)
		body := plain(rendered)
		version, err := m.s.storeDocument(page, r.str("title"), rendered, body, "")
		if err != nil {
			return err
		}
		revision := r["version"]
		var number int
		_ = json.Unmarshal(revision, &number)
		id := m.exec(`INSERT INTO history(id,page_id,author_id,title,html,body,state,revision,created)
 SELECT latest+1,?,?,?,'','','',?,? FROM history_number WHERE singleton=1`, page, user, r.str("title"), number, r.date("created_at"))
		m.exec("INSERT INTO history_documents VALUES(?,?) ON CONFLICT(history_id) DO UPDATE SET version=excluded.version", id, version)
		if err = indexDocumentAttachments(m.tx, page, version, attachmentIDs(rendered)); err != nil {
			return err
		}
		m.report.History++
	}
	return m.err
}

// Move Docmost membership defaults to root page grants. At restricted pages,
// snapshot the source's effective access: Docmost requires both membership and
// access on every restricted ancestor, whereas the destination uses the nearest
// matching grant. Imported grants start on that same legacy policy.
func (m *docmostImporter) importPermissions(t map[string][]docmostRow, parents, spaces map[string]string, deletedSpaces map[string]bool) error {
	type grants struct{ users, groups map[string]int }
	newGrants := func() grants { return grants{map[string]int{}, map[string]int{}} }
	bySpace, byPage := map[string]grants{}, map[string]grants{}
	memberships := map[string][]string{}
	for _, r := range t["group_users"] {
		if m.groups[r.str("group_id")] != 0 {
			memberships[r.str("user_id")] = append(memberships[r.str("user_id")], r.str("group_id"))
		}
	}
	owners := map[string]string{}
	for _, r := range t["spaces"] {
		owners[r.str("id")] = r.str("creator_id")
	}
	effective := func(g grants, user string) int {
		role := g.users[user]
		for _, group := range memberships[user] {
			role = max(role, g.groups[group])
		}
		return role
	}
	addGrant := func(g grants, r docmostRow, role int) error {
		user, group := r.str("user_id"), r.str("group_id")
		if (user == "") == (group == "") {
			return errors.New("Docmost grant has an invalid principal")
		}
		if user != "" {
			if m.users[user] == 0 {
				return errors.New("Docmost grant references an unknown user")
			}
			g.users[user] = max(g.users[user], role)
		} else {
			if m.groups[group] == 0 {
				return errors.New("Docmost grant references an unknown group")
			}
			g.groups[group] = max(g.groups[group], role)
		}
		return nil
	}
	for _, r := range t["space_members"] {
		space := r.str("space_id")
		if r.str("deleted_at") != "" || deletedSpaces[space] {
			continue
		}
		if m.spaces[space] == 0 {
			return errors.New("Docmost membership references an unknown space")
		}
		g, ok := bySpace[space]
		if !ok {
			g = newGrants()
			bySpace[space] = g
		}
		var role int
		switch r.str("role") {
		case "admin", "writer", "editor", "owner":
			role = 2
		case "reader", "viewer":
			role = 1
		default:
			return fmt.Errorf("unsupported Docmost space role %q", r.str("role"))
		}
		if err := addGrant(g, r, role); err != nil {
			return err
		}
		if user := r.str("user_id"); r.str("role") == "admin" && owners[space] == user && user != "" {
			var active bool
			if err := m.tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=?)", m.users[user]).Scan(&active); err != nil {
				return err
			}
			// A source space admin may be restricted by page rules. Keep that access
			// intact when the destination would otherwise bypass the rules.
			if active && len(t["page_access"]) == 0 {
				m.exec("INSERT OR IGNORE INTO space_administrators VALUES(?,?)", m.spaces[space], m.users[user])
			}
		}
	}
	for space, membership := range bySpace {
		for user, destination := range m.users {
			if effective(membership, user) > 0 {
				m.exec("INSERT OR IGNORE INTO space_memberships VALUES(?,?)", m.spaces[space], destination)
			}
		}
	}
	accessPages := map[string]string{}
	for _, r := range t["page_access"] {
		id, page := r.str("id"), r.str("page_id")
		if id == "" || m.pages[page] == 0 || accessPages[id] != "" {
			return errors.New("Docmost page restriction has a missing or duplicate reference")
		}
		if _, exists := byPage[page]; exists {
			return errors.New("Docmost page has duplicate restrictions")
		}
		accessPages[id] = page
		byPage[page] = newGrants()
	}
	for _, r := range t["page_permissions"] {
		page := accessPages[r.str("page_access_id")]
		if page == "" {
			return errors.New("Docmost page grant references an unknown restriction")
		}
		var role int
		switch r.str("role") {
		case "reader":
			role = 1
		case "writer":
			role = 2
		default:
			return fmt.Errorf("unsupported Docmost page grant role %q", r.str("role"))
		}
		if err := addGrant(byPage[page], r, role); err != nil {
			return err
		}
	}
	roles := []string{"none", "view", "edit"}
	for source, id := range m.pages {
		space := spaces[source]
		membership := bySpace[space]
		direct, restricted := byPage[source]
		if !restricted && (parents[source] != "" || len(membership.users)+len(membership.groups) == 0) {
			continue
		}

		m.exec("INSERT INTO page_restrictions VALUES(?)", id)
		if restricted {
			m.report.RestrictedPages++
			for user, destination := range m.users {
				role := effective(direct, user)
				if effective(membership, user) == 0 {
					role = 0
				}
				for ancestor := parents[source]; ancestor != "" && role > 0; ancestor = parents[ancestor] {
					if g, ok := byPage[ancestor]; ok && effective(g, user) == 0 {
						role = 0
					}
				}
				m.exec("INSERT INTO page_user_grants VALUES(?,?,?)", id, destination, roles[role])
				m.report.PageGrants++
			}
			continue
		}
		for user, role := range membership.users {
			m.exec("INSERT INTO page_user_grants VALUES(?,?,?)", id, m.users[user], roles[role])
			m.report.PageGrants++
		}
		for group, role := range membership.groups {
			m.exec("INSERT INTO page_group_grants VALUES(?,?,?)", id, m.groups[group], roles[role])
			m.report.PageGrants++
		}
	}
	return m.err
}
