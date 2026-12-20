package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Keep the compatibility column authoritative. Invalidate associations even
// when an older API, an import or a restore changes that column directly.
const tagSchema = `
CREATE TABLE IF NOT EXISTS page_tag_links (
 page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
 tag_key TEXT NOT NULL, display TEXT NOT NULL, PRIMARY KEY(page_id,tag_key)
);
CREATE TRIGGER IF NOT EXISTS invalidate_page_tags AFTER UPDATE OF tags ON pages
WHEN old.tags<>new.tags BEGIN DELETE FROM page_tag_links WHERE page_id=new.id; END;
CREATE TABLE IF NOT EXISTS trash_tag_updates (
 page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
 tags TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS space_tag_redirects (
 space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
 tag_key TEXT NOT NULL, target_key TEXT NOT NULL, display TEXT NOT NULL,
 PRIMARY KEY(space_id,tag_key)
);
CREATE INDEX IF NOT EXISTS tag_redirect_by_key ON space_tag_redirects(tag_key,space_id);`

type tagSummary struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type tagCommand struct {
	UserID int64  `json:"userId"`
	From   string `json:"from"`
	To     string `json:"to"`
	Remove bool   `json:"remove"`
	Token  string `json:"token"`
}

type tagPage struct {
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
	Title    string `json:"title"`
	Tags     string `json:"-"`
}

type tagPreview struct {
	Total      int `json:"total"`
	TrashCount int `json:"trashCount"`
	pending    map[int64]string
	From       string    `json:"from"`
	To         string    `json:"to"`
	Affected   int       `json:"affected"`
	Duplicates int       `json:"duplicates"`
	Operation  string    `json:"operation"`
	Token      string    `json:"token"`
	Pages      []tagPage `json:"pages"`
}

func refreshTagLinks(tx *sql.Tx, space int64) error {
	rows, err := tx.Query(`SELECT p.id,p.tags,
    (SELECT json_group_object(tag_key,display) FROM page_tag_links WHERE page_id=p.id)
    FROM pages p WHERE space_id=? AND deleted=0 AND (tags<>'' OR EXISTS(SELECT 1 FROM page_tag_links WHERE page_id=p.id))`, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []tagPage
	for rows.Next() {
		var item tagPage
		var encoded string
		if err = rows.Scan(&item.ID, &item.Tags, &encoded); err != nil {
			return err
		}
		normalized := map[string]string{}
		for _, tag := range pageTags(item.Tags) {
			normalized[normalizePageTag(tag)] = tag
		}
		var indexed map[string]string
		if json.Unmarshal([]byte(encoded), &indexed) != nil || !maps.Equal(indexed, normalized) {
			pending = append(pending, item)
		}
	}
	if err = rows.Err(); err != nil || len(pending) == 0 {
		return err
	}
	statement, err := tx.Prepare("INSERT INTO page_tag_links VALUES(?,?,?)")
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, p := range pending {
		if _, err = tx.Exec("DELETE FROM page_tag_links WHERE page_id=?", p.ID); err != nil {
			return err
		}
		tags := pageTags(p.Tags)
		for _, name := range tags {
			if _, err = statement.Exec(p.ID, normalizePageTag(name), name); err != nil {
				return err
			}
		}
		var count int
		if err = tx.QueryRow("SELECT count(*) FROM page_tag_links WHERE page_id=?", p.ID).Scan(&count); err != nil {
			return err
		}
		if count != len(tags) {
			return tagConflict()
		}
	}
	return nil
}

func listSpaceTags(tx *sql.Tx, space int64) ([]tagSummary, error) {
	rows, err := tx.Query(`SELECT display,count(*),min(page_id) FROM page_tag_links
 JOIN pages p ON p.id=page_id WHERE p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) GROUP BY tag_key ORDER BY tag_key`, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []tagSummary{}
	for rows.Next() {
		var t tagSummary
		var first int64
		if err = rows.Scan(&t.Name, &t.Count, &first); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func tagConflict() error { return problem{409, "标签或关联页面已变化，请重新预览"} }

func previewSpaceTags(tx *sql.Tx, space int64, in tagCommand) (tagPreview, error) {
	out := tagPreview{From: strings.TrimSpace(in.From), To: strings.TrimSpace(in.To), Operation: "rename"}
	source, target := normalizePageTag(in.From), normalizePageTag(in.To)
	if source == "" || in.Remove && in.To != "" || !in.Remove && (target == "" || utf8.RuneCountInString(out.To) > 100 || strings.ContainsAny(in.To, ",，") || strings.ContainsFunc(in.To, unicode.IsControl)) {
		return out, problem{400, "请输入 1–100 个字符的标签名称，且不能包含逗号或控制字符"}
	}
	if in.Remove {
		out.Operation = "remove"
	} else if source != target {
		err := tx.QueryRow(`SELECT display FROM page_tag_links JOIN pages ON pages.id=page_id
   WHERE space_id=? AND deleted=0 AND pages.id NOT IN (SELECT page_id FROM page_archives) AND tag_key=? ORDER BY page_id LIMIT 1`, space, target).Scan(&out.To)
		if err == nil {
			out.Operation = "merge"
		} else if err != sql.ErrNoRows {
			return out, err
		}
	}
	rows, err := tx.Query(`SELECT p.id,p.revision,p.title,p.tags,t.display FROM page_tag_links t JOIN pages p ON p.id=t.page_id
  WHERE p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND t.tag_key=? ORDER BY p.id`, space, source)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var previous []string
	for rows.Next() {
		var page tagPage
		var display string
		if err = rows.Scan(&page.ID, &page.Revision, &page.Title, &page.Tags, &display); err != nil {
			return out, err
		}
		if len(out.Pages) == 0 {
			out.From = display
		}
		if source != target && hasPageTag(pageTags(page.Tags), target) {
			out.Duplicates++
		}
		out.Pages = append(out.Pages, page)
		previous = append(previous, page.Tags)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if len(out.Pages) == 0 {
		return out, tagConflict()
	}
	out.Affected = len(out.Pages)
	var destination string
	if !in.Remove {
		var existing int
		if err = tx.QueryRow(`SELECT count(*),json_group_array(page_id ORDER BY page_id) FROM page_tag_links
	     JOIN pages p ON p.id=page_id WHERE p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND tag_key=?`, space, target).Scan(&existing, &destination); err != nil {
			return out, err
		}
		out.Total = out.Affected
		if target != source {
			out.Total += existing - out.Duplicates
		}
	}
	out.pending, err = pendingTrashTags(tx, space, source, out.To)
	if err != nil {
		return out, err
	}
	out.TrashCount = len(out.pending)
	out.Token = impactToken(space, in.UserID, out, previous, destination, out.pending)
	return out, nil
}

func mappedTags(raw string, targets map[string]string) string {
	seen := map[string]bool{}
	var updated []string
	for _, name := range pageTags(raw) {
		if next, ok := targets[normalizePageTag(name)]; ok {
			name = next
		}
		key := normalizePageTag(name)
		if key != "" && !seen[key] {
			updated = append(updated, name)
			seen[key] = true
		}
	}
	return strings.Join(updated, ", ")
}

func applySpaceTags(tx *sql.Tx, space, actor int64, plan tagPreview) error {
	from, to := normalizePageTag(plan.From), normalizePageTag(plan.To)
	targets := map[string]string{from: plan.To, to: plan.To}
	for id, tags := range plan.pending {
		if _, err := tx.Exec(`INSERT INTO trash_tag_updates(page_id,tags) VALUES(?,?)
	   ON CONFLICT(page_id) DO UPDATE SET tags=excluded.tags`, id, tags); err != nil {
			return err
		}
	}
	for _, p := range plan.Pages {
		if _, err := tx.Exec("UPDATE pages SET tags=? WHERE id=? AND space_id=? AND deleted=0", mappedTags(p.Tags, targets), p.ID, space); err != nil {
			return err
		}
	}
	// Flatten chains so a later rename or removal also applies to older filters.
	if _, err := tx.Exec("DELETE FROM space_tag_redirects WHERE space_id=? AND tag_key=?", space, to); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE space_tag_redirects SET target_key=?,display=? WHERE space_id=? AND target_key=?", to, plan.To, space, from); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO space_tag_redirects VALUES(?,?,?,?)
 ON CONFLICT(space_id,tag_key) DO UPDATE SET target_key=excluded.target_key,display=excluded.display`, space, from, to, plan.To); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,?,?,'web','space',?,?,'success',?,'tags')`, rand.Text(), space, actor, space, "space.tags."+plan.Operation, rand.Text())
	return err
}

func (s *Server) spaceTags(w http.ResponseWriter, r *http.Request, user User) error {
	space := pageID(r)
	var in tagCommand
	if r.Method != http.MethodGet {
		r.Body = maxRequestBody(w, r.Body, 16<<10)
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	_, manager, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	if !manager {
		return sql.ErrNoRows
	}
	if err = refreshTagLinks(tx, space); err != nil {
		return err
	}
	var result any
	if r.Method == http.MethodGet {
		items, err := listSpaceTags(tx, space)
		if err != nil {
			return err
		}
		result = map[string]any{"items": items, "userId": user.ID}
	} else {
		if in.UserID != user.ID {
			return sql.ErrNoRows
		}
		reject := func(reason error) error {
			if _, ok := reason.(problem); ok && r.Method == http.MethodPut {
				tx.Rollback()
				auditSpaceRejection(r.Context(), s.db, user.ID, space, "space.tags.update", "tags")
			}
			return reason
		}
		preview, err := previewSpaceTags(tx, space, in)
		if err != nil {
			return reject(err)
		}
		if r.Method == http.MethodPut {
			if in.Token != preview.Token {
				return reject(tagConflict())
			}
			if err = applySpaceTags(tx, space, user.ID, preview); err != nil {
				return err
			}
		}
		result = preview
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

// Snapshot pending changes only for pages in the trash at preview time.
// Reusing a retired tag name on a new page must not replay old remaps.
func pendingTrashTags(tx *sql.Tx, space int64, source, target string) (map[int64]string, error) {
	rows, err := tx.Query(`SELECT p.id,coalesce(t.tags,p.tags) FROM pages p LEFT JOIN trash_tag_updates t ON t.page_id=p.id
 WHERE p.space_id=? AND p.deleted=1 AND p.tags<>''`, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	updates := map[int64]string{}
	targets := map[string]string{source: target, normalizePageTag(target): target}
	for rows.Next() {
		var id int64
		var tags string
		if err = rows.Scan(&id, &tags); err != nil {
			return nil, err
		}
		if hasPageTag(pageTags(tags), source) {
			updates[id] = mappedTags(tags, targets)
		}
	}
	return updates, rows.Err()
}

func restoreSpaceTags(tx *sql.Tx, space, root int64) error {
	if _, err := tx.Exec(restoreBranch+`UPDATE pages SET tags=t.tags FROM trash_tag_updates t
  WHERE pages.id=t.page_id AND pages.space_id=? AND pages.id IN (SELECT id FROM tree)`, root, space); err != nil {
		return err
	}
	_, err := tx.Exec(restoreBranch+`DELETE FROM trash_tag_updates WHERE page_id IN (SELECT id FROM tree)`, root)
	return err
}

type tagRedirects map[int64]map[string]string

func searchTagRedirects(tx *sql.Tx, keys []string) (tagRedirects, error) {
	aliases := tagRedirects{}
	for _, key := range keys {
		old := normalizePageTag(key)
		if old == "" {
			continue
		}
		rows, err := tx.Query("SELECT space_id,target_key FROM space_tag_redirects WHERE tag_key=? AND target_key<>''", old)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var space int64
			var target string
			if err = rows.Scan(&space, &target); err != nil {
				rows.Close()
				return nil, err
			}
			if aliases[space] == nil {
				aliases[space] = map[string]string{}
			}
			aliases[space][old] = target
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return aliases, nil
}

func (a tagRedirects) matches(space int64, tags []string, key string) bool {
	return hasPageTag(tags, key) || a[space][key] != "" && hasPageTag(tags, a[space][key])
}
