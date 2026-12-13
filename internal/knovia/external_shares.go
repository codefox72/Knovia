package knovia

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const shareUnavailable = "此分享链接已失效或页面不可访问"

func upgradeExternalShares(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var installed bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='external_shares')").Scan(&installed); err != nil || installed {
		return err
	}
	// Old tokens had no known owner. Use a disjoint token format so an old
	// anonymous address can never identify a newly created record.
	_, err = tx.Exec(`DROP TRIGGER IF EXISTS page_share;
		DROP TABLE IF EXISTS shares;
		UPDATE pages SET public=0,descendants=0,indexable=0 WHERE public OR descendants OR indexable;
		CREATE TABLE external_shares (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
			space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			token TEXT NOT NULL UNIQUE DEFAULT ('s_'||lower(hex(randomblob(32)))),
			created INTEGER NOT NULL DEFAULT (unixepoch()),
			descendants INTEGER NOT NULL DEFAULT 0,
			indexable INTEGER NOT NULL DEFAULT 0,
			UNIQUE(page_id,user_id)
		);
		CREATE INDEX external_shares_space ON external_shares(space_id,user_id);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) registerExternalShareRoutes() {
	s.route("GET /api/pages/{id}/share", true, s.ownShare)
	s.route("PUT /api/pages/{id}/share", true, s.ownShare)
	s.route("GET /api/spaces/{id}/shares", true, s.manageSpaceShares)
	s.route("DELETE /api/spaces/{id}/shares/{record}", true, s.manageSpaceShares)
	s.route("GET /api/public/{token}", false, s.publicPage)
	s.route("GET /api/public/{token}/{chapter}", false, s.publicPage)
	s.route("GET /api/public/{token}/{chapter}/files/{file}", false, s.publicFile)
}

type shareRecord struct {
	ID                     int64  `json:"id"`
	PageID                 int64  `json:"pageId,omitempty"`
	Title                  string `json:"title"`
	CreatorID              int64  `json:"creatorId"`
	CreatorName            string `json:"creatorName"`
	Created                int64  `json:"created"`
	Descendants            bool   `json:"descendants"`
	Indexable              bool   `json:"indexable"`
	Paused                 bool   `json:"paused"`
	Token                  string `json:"token,omitempty"`
	space                  int64
	creatorAdmin, eligible bool
}

// Recheck the entire path to the root even when a token names an individual
// chapter. Permanent revocation is performed in the tree mutation transaction.
const invalidShareAncestor = pageAncestorsByID + "p.id" + followPageAncestors + ` SELECT 1 FROM ancestors a JOIN pages parent ON parent.id=a.id
	LEFT JOIN page_restrictions pr ON pr.page_id=a.id WHERE parent.deleted OR pr.page_id IS NOT NULL OR parent.space_id<>p.space_id`

const selectShare = `SELECT x.id,x.page_id,x.space_id,x.user_id,x.token,x.created,x.descendants,x.indexable,p.title,u.name,u.admin,
	p.space_id=x.space_id AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)
	AND NOT EXISTS(` + invalidShareAncestor + `)
	FROM external_shares x JOIN users u ON u.id=x.user_id JOIN pages p ON p.id=x.page_id `

func scanShare(row scanner) (shareRecord, error) {
	var item shareRecord
	err := row.Scan(&item.ID, &item.PageID, &item.space, &item.CreatorID, &item.Token, &item.Created, &item.Descendants, &item.Indexable, &item.Title, &item.CreatorName, &item.creatorAdmin, &item.eligible)
	return item, err
}

func (item shareRecord) active(q reader) bool {
	// Shareable roots have no page restrictions, so space permissions are
	// exactly the effective official-page permissions, including managers.
	return item.eligible && can(q, User{ID: item.CreatorID, Admin: item.creatorAdmin}, item.space, true)
}

func (item shareRecord) forManager(q reader, u User) shareRecord {
	item.Paused = !item.active(q)
	if item.Paused {
		item.Token = ""
	}
	if view, _ := pageRights(q, u, item.PageID, item.space); !view {
		item.Title = "已无权查看的页面"
		item.PageID = 0
		item.Token = ""
	}
	return item
}

func saveOwnShare(tx *sql.Tx, p Page, u User, descendants, indexable *bool, create bool) error {
	if p.Deleted || p.Restricted {
		return problem{409, "受限或已删除的页面不能公开分享"}
	}
	var clean bool
	if err := tx.QueryRow("SELECT NOT EXISTS("+invalidShareAncestor+") FROM pages p WHERE p.id=?", p.ID).Scan(&clean); err != nil {
		return err
	}
	if !clean {
		return problem{409, "受限或已删除的页面不能公开分享"}
	}
	if create {
		if _, err := tx.Exec("INSERT INTO external_shares(page_id,space_id,user_id) VALUES(?,?,?) ON CONFLICT(page_id,user_id) DO NOTHING", p.ID, p.Space, u.ID); err != nil {
			return err
		}
	}
	_, err := tx.Exec("UPDATE external_shares SET descendants=coalesce(?,descendants),indexable=coalesce(?,indexable) WHERE page_id=? AND user_id=?", descendants, indexable, p.ID, u.ID)
	return err
}

func (s *Server) ownShare(w http.ResponseWriter, r *http.Request, u User) error {
	var options struct {
		ID                     *int64
		Descendants, Indexable *bool
	}
	if r.Method == http.MethodPut {
		if err := read(w, r, &options); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	id := pageID(r)
	page, err := s.live(tx, u, id, r.Method == http.MethodPut)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPut {
		if options.ID != nil {
			var current bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM external_shares WHERE id=? AND page_id=? AND user_id=?)", *options.ID, id, u.ID).Scan(&current); err != nil {
				return err
			}
			if !current {
				return problem{409, "分享链接已变化，请重新打开分享设置"}
			}
		}
		if err := saveOwnShare(tx, page, u, options.Descendants, options.Indexable, options.ID == nil); err != nil {
			return err
		}
	}
	var result struct {
		Share *shareRecord `json:"share"`
	}
	item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", id, u.ID))
	switch {
	case err == nil:
		item = item.forManager(tx, u)
		result.Share = &item
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

func listShares(q reader, where string, args ...any) ([]shareRecord, error) {
	rows, err := q.Query(selectShare+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []shareRecord{}
	for rows.Next() {
		item, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Server) manageSpaceShares(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	space := pageID(r)
	_, manager, err := spaceAccess(tx, u, space)
	if err != nil {
		return err
	}
	if r.Method == http.MethodDelete {
		result, err := tx.Exec("DELETE FROM external_shares WHERE space_id=? AND id=? AND (user_id=? OR ?)", space, parseID(r.PathValue("record")), u.ID, manager)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		write(w, 200, nil)
		return nil
	}
	items, err := listShares(tx, "WHERE x.space_id=? AND (x.user_id=? OR ?) ORDER BY x.created DESC,x.id DESC", space, u.ID, manager)
	if err != nil {
		return err
	}
	for i := range items {
		items[i] = items[i].forManager(tx, u)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"shares": items})
	return nil
}

func revokeSubtreeShares(tx *sql.Tx, id int64) error {
	_, err := tx.Exec(subtree+"DELETE FROM external_shares WHERE page_id IN (SELECT id FROM tree)", id)
	return err
}

type publicChapter struct {
	ID     int64  `json:"id"`
	Parent int64  `json:"parent"`
	Title  string `json:"title"`
}

// The same tree query controls navigation, page references, synced blocks
// and the origin page of every attachment. Traversal stops at a hidden parent.
const shareTree = `WITH RECURSIVE chapters(id,parent,title,sort) AS (
	SELECT id,0,title,sort FROM pages WHERE id=? AND space_id=? AND deleted=0
	UNION ALL SELECT p.id,p.parent_id,p.title,p.sort FROM chapters c JOIN pages p ON p.parent_id=c.id
	WHERE ? AND p.space_id=? AND p.deleted=0 AND NOT EXISTS(SELECT 1 FROM page_restrictions pr WHERE pr.page_id=p.id)
) `

func (item shareRecord) treeArgs() []any {
	return []any{item.PageID, item.space, item.Descendants, item.space}
}

type shareScope struct {
	shareRecord
	current  publicChapter
	chapters []publicChapter
	byID     map[int64]publicChapter
}

func readShareScope(q reader, token, chapter string) (shareScope, error) {
	var scope shareScope
	item, err := scanShare(q.QueryRow(selectShare+"WHERE x.token=?", token))
	if err != nil {
		return scope, err
	}
	if !item.active(q) {
		return scope, sql.ErrNoRows
	}
	scope.shareRecord = item
	id := item.PageID
	if chapter != "" {
		id, err = strconv.ParseInt(chapter, 10, 64)
		if err != nil || id <= 0 {
			return scope, sql.ErrNoRows
		}
	}
	rows, err := q.Query(shareTree+"SELECT id,parent,title FROM chapters ORDER BY sort,id", item.treeArgs()...)
	if err != nil {
		return scope, err
	}
	defer rows.Close()
	scope.byID = make(map[int64]publicChapter)
	for rows.Next() {
		var page publicChapter
		if err := rows.Scan(&page.ID, &page.Parent, &page.Title); err != nil {
			return scope, err
		}
		scope.byID[page.ID] = page
		scope.chapters = append(scope.chapters, page)
	}
	if err := rows.Err(); err != nil {
		return scope, err
	}
	if page, ok := scope.byID[id]; ok {
		scope.current = page
		return scope, nil
	}
	return scope, sql.ErrNoRows
}

func publicError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return problem{404, shareUnavailable}
	}
	return err
}

func (s *Server) shareEntryHeaders(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "no-store")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/share/"), "/")
	if len(parts) > 2 || parts[0] == "" || len(parts) == 2 && parts[1] == "" {
		return sql.ErrNoRows
	}
	chapter := ""
	if len(parts) == 2 {
		chapter = parts[1]
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scope, err := readShareScope(tx, parts[0], chapter)
	if err == nil && scope.Indexable {
		w.Header().Del("X-Robots-Tag")
	}
	return err
}

func (s shareScope) chapterPath(base string, id int64) string {
	root := base + "/share/" + s.Token
	if id == s.PageID {
		return root
	}
	return fmt.Sprintf("%s/%d", root, id)
}

type shareImpact struct {
	RevokedLinks int `json:"revokedLinks,omitempty"`
	PausedLinks  int `json:"pausedLinks,omitempty"`
	RemovedLinks int `json:"removedLinks,omitempty"`
	AddedLinks   int `json:"addedLinks,omitempty"`
}

type previewShare struct {
	Active       bool
	ContainsPage bool
}

// A subtree mutation changes inherited coverage at its entry page. Each
// distinct link is counted once regardless of how many descendants it covers.
func previewShareScopes(q reader, scope permissionScope) (map[int64]previewShare, error) {
	items, err := listShares(q, "WHERE x.space_id IN (?,?)", scope.Space, scope.Destination)
	if err != nil {
		return nil, err
	}
	snapshot := make(map[int64]previewShare, len(items))
	for _, item := range items {
		state := previewShare{Active: item.active(q)}
		if state.Active && scope.Page != 0 {
			args := append(item.treeArgs(), scope.Page)
			if err := q.QueryRow(shareTree+"SELECT EXISTS(SELECT 1 FROM chapters WHERE id=?)", args...).Scan(&state.ContainsPage); err != nil {
				return nil, err
			}
		}
		snapshot[item.ID] = state
	}
	return snapshot, nil
}

func compareShareScopes(before, after map[int64]previewShare) shareImpact {
	var result shareImpact
	for id, prev := range before {
		curr, exists := after[id]
		switch {
		case !exists:
			result.RevokedLinks++
		case prev.Active && !curr.Active:
			result.PausedLinks++
		case prev.Active && curr.Active && prev.ContainsPage && !curr.ContainsPage:
			result.RemovedLinks++
		case prev.Active && curr.Active && !prev.ContainsPage && curr.ContainsPage:
			result.AddedLinks++
		}
	}
	return result
}
