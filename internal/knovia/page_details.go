package knovia

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type pagePerson struct {
	Suspended bool `json:"suspended,omitempty"`
	id        int64
	Name      string `json:"name"`
	HasAvatar bool   `json:"hasAvatar,omitempty"`
}

type linkedPage struct {
	ID        int64    `json:"id"`
	Title     string   `json:"title"`
	SpaceName string   `json:"spaceName"`
	Path      []string `json:"path"`
}

func recordPageUpdate(tx *sql.Tx, page, user int64) error {
	_, err := tx.Exec(`INSERT INTO page_updates(page_id,user_id) VALUES(?,?)
		ON CONFLICT(page_id) DO UPDATE SET user_id=excluded.user_id`, page, user)
	return err
}

func pagePersonFor(q reader, p Page, role string) (pagePerson, error) {
	identity := "SELECT creator_id FROM page_creation WHERE page_id=?1"
	switch role {
	case "creator":
	case "editor":
		// Older databases only have history attribution. Use it when it can
		// be matched to the currently saved page.
		identity = `SELECT CASE WHEN EXISTS(SELECT 1 FROM page_updates WHERE page_id=?1)
			THEN (SELECT user_id FROM page_updates WHERE page_id=?1)
			ELSE coalesce(
				(SELECT author_id FROM history_pending WHERE page_id=?1 AND last_edit=?2),
				(SELECT author_id FROM history WHERE page_id=?1 AND revision=?3 ORDER BY id DESC LIMIT 1),
				(SELECT creator_id FROM page_creation WHERE page_id=?1 AND created=?2 AND ?3=0)
			) END`
	default:
		return pagePerson{}, sql.ErrNoRows
	}
	args := []any{p.ID}
	if role == "editor" {
		args = append(args, p.Updated, p.Revision)
	}
	var person pagePerson
	err := q.QueryRow(`SELECT u.id,u.name,a.avatar IS NOT NULL,u.id IN (SELECT user_id FROM suspended_users) FROM users u
		LEFT JOIN account_details a ON a.user_id=u.id WHERE u.id=(`+identity+")", args...).
		Scan(&person.id, &person.Name, &person.HasAvatar, &person.Suspended)
	if err == sql.ErrNoRows {
		err = nil
	}
	return person, err
}

func (s *Server) pageDetails(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	verification, err := readVerification(tx, p, u.ID, time.Now().Unix())
	if err != nil {
		return err
	}
	creator, err := pagePersonFor(tx, p, "creator")
	if err != nil {
		return err
	}
	editor, err := pagePersonFor(tx, p, "editor")
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	incoming, err := linkedPages(tx, u, p.ID, true, site)
	if err != nil {
		return err
	}
	outgoing, err := linkedPages(tx, u, p.ID, false, site)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{
		"userId": u.ID, "verification": verification, "creator": creator, "lastUpdatedBy": editor, "created": p.Created, "updated": p.Updated,
		"tags": pageTags(p.Tags), "writable": p.Abilities.Has("properties"), "incoming": incoming, "outgoing": outgoing,
	})
	return nil
}

func (s *Server) pageDetailsAvatar(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	person, err := pagePersonFor(tx, p, r.PathValue("person"))
	if err != nil {
		return err
	}
	if !person.HasAvatar {
		return sql.ErrNoRows
	}
	data, mime, err := loadAccountAvatar(tx, person.id)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return writeAccountAvatar(w, data, mime)
}

func linkedPages(tx *sql.Tx, u User, id int64, incoming bool, site pageLinkSite) ([]linkedPage, error) {
	relation := "SELECT target_id FROM links WHERE page_id=?"
	if incoming {
		relation = "SELECT page_id FROM links WHERE target_id=?"
	}
	rows, err := tx.Query(`SELECT p.id,p.title,p.space_id,coalesce(p.parent_id,0),s.name FROM pages p JOIN spaces s ON s.id=p.space_id
		WHERE p.deleted=0 AND p.id<>? AND p.id IN (`+relation+" AND site IN (SELECT value FROM json_each(?))) ORDER BY p.updated DESC,p.id DESC", id, id, site.indexQualifiers())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pages := []linkedPage{}
	for rows.Next() {
		var page linkedPage
		var space, parent int64
		if err := rows.Scan(&page.ID, &page.Title, &space, &parent, &page.SpaceName); err != nil {
			return nil, err
		}
		if allowed, _ := pageRights(tx, u, page.ID, space); allowed {
			page.Path, err = documentSearchPath(tx, u, Page{ID: page.ID, Space: space, Parent: parent}, page.SpaceName)
			if err != nil {
				return nil, err
			}
			pages = append(pages, page)
		}
	}
	return pages, rows.Err()
}

func normalizePageTag(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), "-"))
}

func pageTags(raw string) []string {
	tags := []string{}
	seen := map[string]bool{}
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
		if name := strings.TrimSpace(item); name != "" && !seen[normalizePageTag(name)] {
			tags = append(tags, name)
			seen[normalizePageTag(name)] = true
		}
	}
	return tags
}

func hasPageTag(tags []string, key string) bool {
	return slices.ContainsFunc(tags, func(name string) bool { return normalizePageTag(name) == key })
}

func (s *Server) pageTagSuggestions(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	query := normalizePageTag(r.URL.Query().Get("q"))
	rows, err := tx.Query("SELECT id,space_id,tags FROM pages WHERE deleted=0 AND id<>? AND id NOT IN (SELECT page_id FROM page_archives) AND tags<>'' ORDER BY id", p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[string]string{}
	applied := pageTags(p.Tags)
	for rows.Next() {
		var id, space int64
		var raw string
		if err := rows.Scan(&id, &space, &raw); err != nil {
			return err
		}
		matches := pageTags(raw)
		matches = slices.DeleteFunc(matches, func(name string) bool {
			key := normalizePageTag(name)
			return found[key] != "" || !strings.Contains(key, query) || hasPageTag(applied, key)
		})
		if len(matches) == 0 {
			continue
		}
		if allowed, _ := pageRights(tx, u, id, space); allowed {
			for _, name := range matches {
				found[normalizePageTag(name)] = name
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	keys := make([]string, 0, len(found))
	for key := range found {
		if key != query {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	tags := []string{}
	if found[query] != "" {
		tags = append(tags, found[query])
	}
	for _, key := range keys[:min(len(keys), 20-len(tags))] {
		tags = append(tags, found[key])
	}
	write(w, 200, tags)
	return nil
}

func checkedPageTag(raw string, remove bool) (string, error) {
	name := normalizePageTag(raw)
	if name == "" || !remove && (utf8.RuneCountInString(name) > 100 ||
		strings.ContainsAny(name, ",，") || strings.ContainsFunc(raw, unicode.IsControl)) {
		return "", problem{400, "请输入 1–100 个字符的标签名称，且不能包含逗号或控制字符"}
	}
	return name, nil
}

func updatePageTags(raw, name string, remove bool) ([]string, bool) {
	tags := pageTags(raw)
	exists := hasPageTag(tags, name)
	if remove && exists {
		tags = slices.DeleteFunc(tags, func(tag string) bool { return normalizePageTag(tag) == name })
	}
	if !remove && !exists {
		tags = append(tags, name)
	}
	return tags, remove == exists
}

func (s *Server) changePageTag(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Name   string
		Remove bool
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	name, err := checkedPageTag(in.Name, in.Remove)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), false)
	if err == nil && !p.Abilities.Has("properties") {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	tags, changed := updatePageTags(p.Tags, name, in.Remove)
	if changed {
		if _, err = tx.Exec("UPDATE pages SET tags=? WHERE id=?", strings.Join(tags, ", "), p.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, tags)
	return nil
}
