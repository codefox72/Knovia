package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const shareUnavailable = "此分享链接已失效或页面不可访问"

func upgradeExternalShares(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var installed bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='external_shares')").Scan(&installed); err != nil {
		return err
	}
	// Old tokens had no known owner. Use a disjoint token format so an old
	// anonymous address can never identify a newly created record.
	if !installed {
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
	}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='share_page_consents')").Scan(&installed); err != nil {
		return err
	}
	// Only a recorded formal-page author may retain an old root token.
	// Earlier subtree opt-ins excluded restricted pages and had no author consent.
	if !installed {
		_, err = tx.Exec(`DELETE FROM external_shares WHERE NOT EXISTS(
		SELECT 1 FROM page_creation c WHERE c.page_id=external_shares.page_id AND c.creator_id=external_shares.user_id);
		UPDATE external_shares SET descendants=0 WHERE descendants;
		CREATE TABLE share_page_consents (
			share_id INTEGER NOT NULL REFERENCES external_shares(id) ON DELETE CASCADE,
			page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
			author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			state TEXT NOT NULL CHECK(state IN ('pending','approved','declined','withdrawn')),
			PRIMARY KEY(share_id,page_id)
		);
		CREATE INDEX share_consents_author ON share_page_consents(author_id,share_id);
		CREATE TABLE share_invite_alerts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			share_id INTEGER NOT NULL REFERENCES external_shares(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			seen INTEGER NOT NULL DEFAULT 0,
			created INTEGER NOT NULL DEFAULT(unixepoch()),
			UNIQUE(share_id,user_id)
		);`)
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS share_invite_alerts_recipient ON share_invite_alerts(user_id,seen,created DESC,id DESC)"); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('external_shares') WHERE name='selected_only')").Scan(&installed); err != nil {
		return err
	}
	if !installed {
		if _, err = tx.Exec("ALTER TABLE external_shares ADD COLUMN selected_only INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('external_shares') WHERE name='auto_new_children')").Scan(&installed); err != nil {
		return err
	}
	if !installed {
		if _, err = tx.Exec("ALTER TABLE external_shares ADD COLUMN auto_new_children INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('external_shares') WHERE name='expires_at')").Scan(&installed); err != nil {
		return err
	}
	if !installed {
		if _, err = tx.Exec("ALTER TABLE external_shares ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('external_shares') WHERE name='password_hash')").Scan(&installed); err != nil {
		return err
	}
	if !installed {
		if _, err := tx.Exec(`ALTER TABLE external_shares ADD COLUMN password_hash BLOB NOT NULL DEFAULT X'';
  ALTER TABLE external_shares ADD COLUMN access_generation INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(sharePolicySchema + `CREATE TABLE IF NOT EXISTS share_selected_chapters (
		share_id INTEGER NOT NULL REFERENCES external_shares(id) ON DELETE CASCADE,
		page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
		PRIMARY KEY(share_id,page_id)
	); CREATE INDEX IF NOT EXISTS share_selected_by_page ON share_selected_chapters(page_id);
	DROP INDEX IF EXISTS protected_share_space;
	DROP INDEX IF EXISTS protected_share_creator;
	CREATE INDEX IF NOT EXISTS password_share_space ON external_shares(space_id,page_id) WHERE length(password_hash)>0;
	CREATE INDEX IF NOT EXISTS password_share_creator ON external_shares(user_id) WHERE length(password_hash)>0;
 CREATE INDEX IF NOT EXISTS share_auto_children ON external_shares(space_id,page_id) WHERE auto_new_children AND descendants`); err != nil {
		return err
	}
	// Retire the old per-link opt-in without replacing tokens or chapter grants.
	if _, err := tx.Exec("UPDATE external_shares SET indexable=0 WHERE indexable<>0"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) registerExternalShareRoutes() {
	s.route("GET /api/pages/{id}/delivery", true, s.fixedDelivery)
	s.route("POST /api/pages/{id}/delivery", true, s.fixedDelivery)
	s.route("GET /api/pages/{id}/share", true, s.ownShare)
	s.route("POST /api/pages/{id}/share/preview", true, s.sharePreview)
	s.route("GET /api/pages/{id}/share-status", true, s.pageShareStatus)
	s.route("PUT /api/pages/{id}/share", true, s.ownShare)
	s.route("GET /api/shares/{id}/candidates", true, s.shareCandidates)
	s.route("POST /api/shares/{id}/candidates", true, s.shareCandidates)
	s.route("GET /api/shares/{id}/invitation", true, s.shareInvitation)
	s.route("PATCH /api/shares/{id}/invitation", true, s.shareInvitation)
	s.route("GET /api/share-invitations", true, s.myShareInvitations)
	s.route("POST /api/spaces/{id}/share-policy/preview", true, s.changeSharePolicy(true))
	s.route("POST /api/spaces/{id}/share-policy", true, s.changeSharePolicy(false))
	s.route("GET /api/spaces/{id}/shares", true, s.manageSpaceShares)
	s.route("DELETE /api/spaces/{id}/shares/{record}", true, s.manageSpaceShares)
	s.route("POST /api/public/{token}/unlock", false, s.unlockShare)
	s.route("GET /api/public/{token}", false, s.publicPage)
	s.route("GET /api/public/{token}/{chapter}", false, s.publicPage)
	s.rawRoute("GET /api/public/{token}/{chapter}/files/{file}", false, s.publicFile)
}

type shareRecord struct {
	Fixed                           bool   `json:"fixed,omitempty"`
	Prepared                        bool   `json:"prepared,omitempty"`
	ID                              int64  `json:"id"`
	PageID                          int64  `json:"pageId,omitempty"`
	Title                           string `json:"title"`
	CreatorID                       int64  `json:"creatorId"`
	CreatorName                     string `json:"creatorName"`
	Created                         int64  `json:"created"`
	ExpiresAt                       int64  `json:"expiresAt"`
	PasswordProtected               bool   `json:"passwordProtected"`
	AccessGeneration                int64  `json:"accessGeneration"`
	Expired                         bool   `json:"expired"`
	Pending                         bool   `json:"pending,omitempty"`
	Descendants                     bool   `json:"descendants"`
	AutoNewChildren                 bool   `json:"autoNewChildren"`
	Indexable                       bool   `json:"indexable"`
	Paused                          bool   `json:"paused"`
	Token                           string `json:"token,omitempty"`
	space                           int64
	SelectedOnly                    bool `json:"selectedOnly,omitempty"`
	creatorAdmin, manager, eligible bool
}

// Recheck the entire path to the root even when a token names an individual
// chapter. Permanent revocation is performed in the tree mutation transaction.
const invalidShareAncestor = pageAncestorsByID + "p.id" + followPageAncestors + ` SELECT 1 FROM ancestors a JOIN pages parent ON parent.id=a.id
	WHERE parent.deleted OR parent.space_id<>p.space_id`

const shareManager = `(EXISTS(SELECT 1 FROM active_managers a WHERE a.space_id=p.space_id AND a.user_id=u.id))`
const shareableRoot = `EXISTS(SELECT 1 FROM space_profiles WHERE space_id=p.space_id AND sharing=1)
	AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)
	AND NOT EXISTS(` + invalidShareAncestor + `)`

const shareColumns = `SELECT x.id,x.page_id,x.space_id,x.user_id,x.token,x.created,x.expires_at,length(x.password_hash)>0,x.access_generation,x.descendants,x.auto_new_children,x.indexable,p.title,u.name,u.admin,x.selected_only,fs.share_id IS NOT NULL,coalesce(fs.prepared,0),` + shareManager + `,
	p.space_id=x.space_id AND ` + shareableRoot
const shareTables = ` FROM external_shares x JOIN users u ON u.id=x.user_id JOIN pages p ON p.id=x.page_id LEFT JOIN fixed_shares fs ON fs.share_id=x.id `

// Only the management list needs a pending-consent lookup.
const selectShare = shareColumns + ",0" + shareTables
const selectManagedShare = shareColumns + `,EXISTS(SELECT 1 FROM share_page_consents c WHERE c.share_id=x.id AND c.state='pending')` + shareTables

func scanShare(row scanner) (shareRecord, error) {
	var item shareRecord
	err := row.Scan(&item.ID, &item.PageID, &item.space, &item.CreatorID, &item.Token, &item.Created, &item.ExpiresAt, &item.PasswordProtected, &item.AccessGeneration, &item.Descendants, &item.AutoNewChildren, &item.Indexable, &item.Title, &item.CreatorName, &item.creatorAdmin, &item.SelectedOnly, &item.Fixed, &item.Prepared, &item.manager, &item.eligible, &item.Pending)
	return item, err
}

func (item shareRecord) active(q reader) bool {
	return !shareDeadlinePassed(item.ExpiresAt) && item.creatorCanShare(q) && item.fixedRootActive(q)
}

func (item shareRecord) creatorAbilities(q reader) abilities {
	if !item.eligible {
		return nil
	}
	ops, _, err := memberAbilities(q, User{ID: item.CreatorID}, item.PageID, item.space)
	if err != nil {
		return nil
	}
	return ops
}

func (item shareRecord) creatorCanShare(q reader) bool {
	return item.creatorAbilities(q).Has("share")
}

func (item shareRecord) forManager(q reader, u User) shareRecord {
	item.Expired = shareDeadlinePassed(item.ExpiresAt)
	item.Paused = item.Expired || !item.creatorCanShare(q) || (!item.Prepared && !item.fixedRootActive(q))
	if item.Paused || item.Prepared || item.CreatorID != u.ID {
		item.Token = ""
	}
	if view, _ := pageRights(q, u, item.PageID, item.space); !view {
		item.Title = u.lang.text("已无权查看的页面")
		item.PageID = 0
		item.Token = ""
	}
	return item
}

// The caller checks authenticated read access in the same transaction.
func canCreateShare(q reader, page, user int64) (bool, error) {
	var space int64
	err := q.QueryRow("SELECT coalesce((SELECT p.space_id FROM pages p JOIN users u ON u.id=? WHERE p.id=? AND "+shareableRoot+"),0)", user, page).Scan(&space)
	return space != 0 && allowed(q, User{ID: user}, page, space, "share"), err
}

func saveOwnShare(tx *sql.Tx, p Page, u User, descendants, autoNewChildren *bool, create bool) error {
	policy, err := readSharePolicy(tx, p.Space)
	if err != nil {
		return err
	}
	if _, err := (&shareChange{}).checkCurrent(tx, p.ID, u.ID, nil, policy); err != nil {
		return err
	}
	request := rand.Text()
	id, err := writeShareSettings(tx, p, u, descendants, autoNewChildren, create, nil, request)
	if err != nil || id == 0 {
		return err
	}
	item := shareRecord{ID: id, PageID: p.ID, CreatorID: u.ID, space: p.Space}
	if err = item.auditSummary(tx, u.ID, "share.create", "scope", request); err != nil || !p.ManagePermissions {
		return err
	}
	return item.notifyPublished(tx, []int64{p.ID})
}

// Return the new link ID only on insertion, so the form can combine a newly
// public root and its selected chapters into a single batch.
func writeShareSettings(tx *sql.Tx, p Page, u User, descendants, autoNewChildren *bool, create bool, deadline *int64, request string) (int64, error) {
	if autoNewChildren != nil && *autoNewChildren && !p.ManagePermissions {
		return 0, problem{403, "只有工作区管理员和本空间管理员可以自动加入新增子页面"}
	}
	var id int64
	if create {
		err := tx.QueryRow("INSERT INTO external_shares(page_id,space_id,user_id) VALUES(?,?,?) ON CONFLICT(page_id,user_id) DO NOTHING RETURNING id", p.ID, p.Space, u.ID).Scan(&id)
		if err != nil && err != sql.ErrNoRows {
			return 0, err
		}
	}
	enabled := false
	if id == 0 && (descendants != nil || autoNewChildren != nil) {
		var link int64
		var oldChildren, oldAuto bool
		err := tx.QueryRow("SELECT id,descendants,auto_new_children FROM external_shares WHERE page_id=? AND user_id=?", p.ID, u.ID).Scan(&link, &oldChildren, &oldAuto)
		if err != nil && err != sql.ErrNoRows {
			return 0, err
		}
		if err == nil {
			children, auto := oldChildren, oldAuto
			if descendants != nil {
				children = *descendants
			}
			if autoNewChildren != nil {
				auto = *autoNewChildren
			}
			auto = auto && children
			if oldChildren != children || oldAuto != auto {
				fields := fmt.Sprintf("descendants:%t->%t,autoNewChildren:%t->%t", oldChildren, children, oldAuto, auto)
				item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", link))
				if err != nil {
					return 0, err
				}
				enabled = !oldChildren && children
				if oldChildren && !children {
					if err = item.auditLiveScope(tx, u.ID, false, "removed", request); err != nil {
						return 0, err
					}
				}
				if err = item.auditSummary(tx, u.ID, "share.scope", fields, request); err != nil {
					return 0, err
				}
			}
		}
	}
	if descendants != nil && !*descendants {
		const reset = " WHERE share_id IN (SELECT id FROM external_shares WHERE page_id=? AND user_id=? AND descendants=1)"
		for _, table := range []string{"share_page_consents", "share_invite_alerts", "share_selected_chapters"} {
			if _, err := tx.Exec("DELETE FROM "+table+reset, p.ID, u.ID); err != nil {
				return 0, err
			}
		}
	}
	_, err := tx.Exec(`UPDATE external_shares SET
  access_generation=access_generation+(length(password_hash)>0 AND (
   (descendants AND coalesce(?,descendants)=0) OR
   (coalesce(?,0)>0 AND (expires_at=0 OR ?<expires_at)))),
  selected_only=CASE WHEN descendants=0 AND ?=1 THEN ? ELSE selected_only END,
		auto_new_children=CASE WHEN coalesce(?,descendants) THEN coalesce(?,auto_new_children) ELSE 0 END,
		descendants=coalesce(?,descendants),expires_at=coalesce(?,expires_at) WHERE page_id=? AND user_id=?`,
		descendants, deadline, deadline, descendants, p.ManagePermissions, descendants, autoNewChildren, descendants, deadline, p.ID, u.ID)
	if err == nil && (id != 0 || enabled) {
		item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", p.ID, u.ID))
		if err != nil {
			return 0, err
		}
		return id, item.auditLiveScope(tx, u.ID, id != 0, "published", request)
	}
	return id, err
}

type shareSettings struct {
	Descendants, Indexable, AutoNewChildren bool
}

type shareChange struct {
	sharePasswordChange
	shareExpiryChange
	shareSelection
	ID                           *int64
	Descendants, AutoNewChildren *bool
	Expected                     *shareSettings
	ExpectedAbsent               bool
	ExpectedPolicyRevision       *int64
}

func (s *Server) ownShare(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	started := time.Now().UnixMilli()
	var options shareChange
	var request string
	var created, previous int64
	var deadline *int64
	db := s.readers
	if r.Method == http.MethodPut {
		db = s.db
		if err := read(w, r, &options); err != nil {
			return err
		}
		if err := options.prepare(s, r, u); err != nil {
			return err
		}
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	id := pageID(r)
	page, err := s.live(tx, u, id, false)
	if err != nil {
		return err
	}
	allowed, err := canCreateShare(tx, id, u.ID)
	if err != nil {
		return err
	}
	var policy sharePolicy
	if allowed {
		policy, err = readSharePolicy(tx, page.Space)
		if err != nil {
			return err
		}
	}
	if r.Method == http.MethodPut {
		if !allowed {
			return problem{403, "站外分享未开启或你没有分享权限"}
		}
		defer s.auditRejectedChange(r, tx, &failure, u.ID, page.Space, id, "page", "share.settings", "share")
		if options.ExpectedPolicyRevision != nil && *options.ExpectedPolicyRevision != policy.Revision {
			return problem{409, shareSettingsChanged}
		}
		deadline, err = options.deadline()
		if err != nil {
			return err
		}
		previous, err = options.checkCurrent(tx, id, u.ID, deadline, policy)
		if err != nil {
			return err
		}
		request = rand.Text()
		created, err = writeShareSettings(tx, page, u, options.Descendants, options.AutoNewChildren, options.ID == nil || options.ReplaceExpired, deadline, request)
		if err != nil {
			return err
		}
		if options.nextHash != nil {
			if _, err = tx.Exec("UPDATE external_shares SET password_hash=?,access_generation=access_generation+1 WHERE page_id=? AND user_id=?", options.nextHash, id, u.ID); err != nil {
				return err
			}
		}
	}
	var result struct {
		pageShareSources
		SharePolicy  *sharePolicy     `json:"sharePolicy,omitempty"`
		ServerTimeMs int64            `json:"serverTimeMs"`
		Share        *shareRecord     `json:"share"`
		CanShare     bool             `json:"canShare"`
		Direct       bool             `json:"canAddChapters"`
		Pages        []shareCandidate `json:"pages,omitempty"`
	}
	result.ServerTimeMs = started
	result.CanShare = allowed
	result.Direct = allowed && page.ManagePermissions
	if allowed {
		result.SharePolicy = &policy
		item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", id, u.ID))
		switch {
		case err == nil:
			item = item.forManager(tx, u)
			result.Share = &item
		case errors.Is(err, sql.ErrNoRows):
			item = shareRecord{PageID: id, space: page.Space, manager: result.Direct}
		default:
			return err
		}
		preview := r.Method == http.MethodGet && r.URL.Query().Get("candidates") == "1"
		var published []int64
		if preview && item.Fixed {
			return problem{409, shareSettingsChanged}
		}
		if preview || options.Action != "" || len(options.Pages) > 0 {
			if item.Paused || !preview && !item.Descendants {
				return problem{409, "请重新确认当前分享范围"}
			}
			if preview || len(options.Pages) > 0 {
				scope := item
				// Enabling descendants takes the sharer's current selection mode.
				if !scope.Descendants {
					scope.SelectedOnly = result.Direct
				}
				result.Pages, err = readShareCandidates(tx, scope, u)
				if err != nil {
					return err
				}
			}
			if !preview {
				published, err = options.apply(tx, item, result.Pages, request)
				if err != nil {
					return err
				}
			}
		}
		if created != 0 && item.manager {
			published = append([]int64{id}, published...)
		}
		if r.Method == http.MethodPut && (created != 0 || deadline != nil && *deadline != previous) {
			if err := planShareReminder(tx, item.ID, item.ExpiresAt); err != nil {
				return err
			}
			action := "share.expiry"
			if options.ReplaceExpired {
				action = "share.replace"
			} else if created != 0 {
				action = "share.create"
			}
			if err := item.auditSummary(tx, u.ID, action, "expiresAt", request); err != nil {
				return err
			}
		}
		if options.PasswordAction == "set" || options.PasswordAction == "change" || options.PasswordAction == "remove" {
			if err := item.auditSummary(tx, u.ID, "share.password", "passwordProtected", request); err != nil {
				return err
			}
		}
		if err := item.notifyPublished(tx, published); err != nil {
			return err
		}
	}
	result.pageShareSources, err = readPageShareSources(tx, id, page.Space, u)
	if err != nil {
		return err
	}
	// A large chapter selection may have crossed the original deadline.
	if r.Method == http.MethodPut && (result.Share == nil || shareDeadlinePassed(previous) || shareDeadlinePassed(result.Share.ExpiresAt)) {
		return problem{409, shareExpired}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

func (s *Server) pageShareStatus(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	id := pageID(r)
	var space int64
	if err := tx.QueryRow("SELECT space_id FROM pages WHERE id=? AND deleted=0", id).Scan(&space); err != nil {
		return err
	}
	view, _, err := checkedPageRights(tx, u, id, space)
	if err != nil {
		return err
	}
	if !view {
		return sql.ErrNoRows
	}
	details := r.URL.Query().Get("details") == "1"
	items, err := activePageShares(tx, id, space, !details)
	if err != nil {
		return err
	}
	result := struct {
		Shared  bool              `json:"shared"`
		Sources *shareSourceTrail `json:"sources,omitempty"`
	}{Shared: len(items) > 0}
	if details {
		result.Sources, err = visibleShareSourceTrail(tx, u, id, space, items)
		if err != nil {
			return err
		}
	}
	write(w, http.StatusOK, result)
	return nil
}

// Test only roots and chapters on the path to this page, using the same
// rules that admit chapters to an anonymous reader's view.
func sharesOnPagePath(q reader, page, space int64) (string, []shareRecord, error) {
	var path string
	if err := q.QueryRow(pageAncestors+"SELECT json_group_array(id ORDER BY depth) FROM ancestors", page).Scan(&path); err != nil {
		return "", nil, err
	}
	items, err := listShares(q, `JOIN json_each(?) branch ON branch.value=x.page_id
		WHERE p.space_id=? AND (x.page_id=? OR x.descendants) ORDER BY branch.key,x.id`, path, space, page)
	return path, items, err
}

func activePageShares(q reader, page, space int64, firstOnly bool) ([]shareRecord, error) {
	path, items, err := sharesOnPagePath(q, page, space)
	if err != nil {
		return nil, err
	}
	var active []shareRecord
	for _, item := range items {
		included, err := item.includesChapter(q, page, path)
		if err != nil {
			return nil, err
		}
		if included {
			active = append(active, item)
			if firstOnly {
				break
			}
		}
	}
	return active, nil
}

type shareSourceStep struct {
	Title      string `json:"title,omitempty"`
	SharedHere bool   `json:"sharedHere,omitempty"`
}

type shareSourceTrail struct {
	Trail      []shareSourceStep `json:"trail,omitempty"`
	Restricted bool              `json:"restricted,omitempty"`
}

// All sources lie on the same path. Return that path once without any public
// tokens, marking only the roots whose active links include the requested page.
func visibleShareSourceTrail(q reader, u User, page, space int64, items []shareRecord) (*shareSourceTrail, error) {
	result := &shareSourceTrail{}
	if len(items) == 0 {
		return result, nil
	}
	roots := make(map[int64]bool, len(items))
	for _, item := range items {
		roots[item.PageID] = true
	}
	// sharesOnPagePath orders roots from nearest to farthest.
	rows, err := q.Query(pageAncestors+`SELECT p.id,p.title FROM ancestors a JOIN pages p ON p.id=a.id
		WHERE a.depth <= (SELECT depth FROM ancestors WHERE id=?) ORDER BY a.depth DESC`, page, items[len(items)-1].PageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		view, _, err := checkedPageRights(q, u, id, space)
		if err != nil {
			return nil, err
		}
		if !view {
			result.Restricted = result.Restricted || roots[id]
			// Collapse consecutive unreadable steps, including their count.
			if n := len(result.Trail); n > 0 && result.Trail[n-1].Title != "" {
				result.Trail = append(result.Trail, shareSourceStep{})
			}
		} else if roots[id] || len(result.Trail) > 0 {
			result.Trail = append(result.Trail, shareSourceStep{Title: u.lang.pageTitle(title), SharedHere: roots[id]})
		}
	}
	return result, rows.Err()
}

type ancestorShare struct {
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Title     string `json:"title,omitempty"`
	Token     string `json:"token,omitempty"`
}

type pageShareSources struct {
	AncestorShares   []ancestorShare `json:"ancestorShares,omitempty"`
	OtherDirectShare bool            `json:"otherDirectShare,omitempty"`
}

func readPageShareSources(q reader, page, space int64, viewer User) (pageShareSources, error) {
	var result pageShareSources
	items, err := activePageShares(q, page, space, false)
	if err != nil {
		return result, err
	}
	// Several people can share the same root. Show the root once, with a
	// chapter link only when this viewer's own share actually includes it.
	byRoot := map[int64]int{}
	for _, item := range items {
		if item.PageID == page {
			result.OtherDirectShare = result.OtherDirectShare || item.CreatorID != viewer.ID
			continue
		}
		view, _, err := checkedPageRights(q, viewer, item.PageID, space)
		if err != nil {
			return result, err
		}
		key := item.PageID
		var source ancestorShare
		if view {
			source.Title = viewer.lang.pageTitle(item.Title)
			if item.CreatorID == viewer.ID {
				source.Token = item.Token
				source.ExpiresAt = item.ExpiresAt
			}
		} else {
			// Report coverage without revealing inaccessible ancestors or their count.
			key = 0
		}
		if index, seen := byRoot[key]; !seen {
			byRoot[key] = len(result.AncestorShares)
			result.AncestorShares = append(result.AncestorShares, source)
		} else if source.Token != "" {
			result.AncestorShares[index] = source
		}
	}
	return result, nil
}

func (item shareRecord) includesChapter(q reader, page int64, path string) (bool, error) {
	if !item.eligible {
		return false, nil
	}
	if !item.active(q) {
		return false, nil
	}
	if item.PageID == page {
		return true, nil
	}
	chapters, err := item.chaptersInScope(q, path)
	if err != nil {
		return false, err
	}
	for _, chapter := range chapters {
		if chapter.ID == page {
			return true, nil
		}
	}
	return false, nil
}

func listShares(q reader, where string, args ...any) ([]shareRecord, error) {
	return queryShares(q, selectShare+where, args...)
}

func queryShares(q reader, query string, args ...any) ([]shareRecord, error) {
	rows, err := q.Query(query, args...)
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

// Pass a nonzero author when predicting exposure. Personal links can include
// their author's new chapters even without an explicit manager selection.
func newChapterShares(tx *sql.Tx, space, parent, author int64) ([]shareRecord, error) {
	if parent == 0 {
		return nil, nil
	}
	items, err := listShares(tx, `WHERE x.space_id=? AND x.descendants
		AND x.page_id IN (`+pageAncestors+` SELECT id FROM ancestors)
		AND ((x.auto_new_children AND `+shareManager+`) OR (x.user_id=? AND NOT x.selected_only))
		ORDER BY x.id`, space, parent, author)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	var path string
	if err := tx.QueryRow(pageAncestors+"SELECT json_group_array(id) FROM ancestors", parent).Scan(&path); err != nil {
		return nil, err
	}
	var result []shareRecord
	for _, item := range items {
		included, err := item.includesChapter(tx, parent, path)
		if err != nil {
			return nil, err
		}
		if included {
			result = append(result, item)
		}
	}
	return result, nil
}

// All pages in a creation batch are new and are attached below the same
// destination parent. Record grants at creation so enabling the option later
// or moving an existing page cannot retroactively add it to a link.
func shareNewChapters(tx *sql.Tx, space, parent, author int64, pages []int64) error {
	if parent == 0 || len(pages) == 0 {
		return nil
	}
	items, err := newChapterShares(tx, space, parent, author)
	if err != nil || len(items) == 0 {
		return err
	}
	ids, err := json.Marshal(pages)
	if err != nil {
		return err
	}
	// New pages share one creator and inherit the destination's permissions.
	// A copied subtree's root need not have the smallest allocated ID.
	var root int64
	err = tx.QueryRow(`SELECT p.id FROM json_each(?) batch
		JOIN pages p ON p.id=batch.value
		WHERE p.parent_id=? LIMIT 1`, string(ids), parent).Scan(&root)
	if err != nil {
		return err
	}
	request := rand.Text()
	var source shareRecord
	for _, item := range items {
		// Implicit personal links already include the new author's pages.
		if item.AutoNewChildren && item.manager {
			if _, err = tx.Exec("INSERT INTO share_selected_chapters(share_id,page_id) SELECT ?,value FROM json_each(?)", item.ID, string(ids)); err != nil {
				return err
			}
		}
		if err = item.auditChapters(tx, author, pages, "automatic", request); err != nil {
			return err
		}
		if source.ID == 0 && item.CreatorID != author {
			source = item
		}
	}
	if source.ID != 0 {
		return source.notifyAuthor(tx, author, root, len(pages))
	}
	return nil
}

func (item shareRecord) revoke(tx *sql.Tx, actor int64, request string) error {
	// Deleting the link cascades to the manifest needed by active.
	kind := "shareResult"
	if item.CreatorID != actor && item.active(tx) {
		kind = "shareRevoked"
	}
	if item.Fixed {
		versions, err := item.auditVersions(tx)
		if err != nil {
			return err
		}
		for page, history := range versions {
			if err = item.auditPage(tx, actor, page, history, "revoked", request); err != nil {
				return err
			}
		}
	} else if err := item.auditLiveScope(tx, actor, true, "revoked", request); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM external_shares WHERE id=?", item.ID); err != nil {
		return err
	}
	if err := item.auditSummary(tx, actor, "share.revoke", "token", request); err != nil {
		return err
	}
	if item.CreatorID != actor {
		return item.notifyCreator(tx, actor, kind, "管理员已撤销链接")
	}
	return nil
}

func (s *Server) manageSpaceShares(w http.ResponseWriter, r *http.Request, u User) error {
	started := time.Now().UnixMilli()
	db := s.readers
	if r.Method == http.MethodDelete {
		db = s.db
	}
	tx, err := db.BeginTx(r.Context(), nil)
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
		item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.space_id=? AND x.id=? AND (x.user_id=? OR ?)", space, parseID(r.PathValue("record")), u.ID, manager))
		if err != nil {
			return err
		}
		if err := item.revoke(tx, u.ID, rand.Text()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		write(w, 200, nil)
		return nil
	}
	items, err := queryShares(tx, selectManagedShare+"WHERE x.space_id=? AND (x.user_id=? OR ?) ORDER BY x.created DESC,x.id DESC", space, u.ID, manager)
	if err != nil {
		return err
	}
	for i := range items {
		items[i] = items[i].forManager(tx, u)
		if items[i].Pending {
			items[i].Pending, err = items[i].hasPendingInvitation(tx)
			if err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"shares": items, "serverTimeMs": started})
	return nil
}

// Before moving or removing a branch, retire only visitor sessions on
// password-protected ancestors that currently include its first chapter.
func retireChapterVisitors(tx *sql.Tx, page int64) error {
	return retireBranchVisitors(tx, page, nil)
}

func retireBranchVisitors(tx *sql.Tx, page int64, retired map[int64]bool) error {
	items, err := listShares(tx, `WHERE x.page_id IN (`+pageAncestors+`SELECT id FROM ancestors WHERE depth>0)
 AND x.descendants AND length(x.password_hash)>0`, page)
	if err != nil || len(items) == 0 {
		return err
	}
	var path string
	if err := tx.QueryRow(pageAncestors+"SELECT json_group_array(id) FROM ancestors", page).Scan(&path); err != nil {
		return err
	}
	for _, item := range items {
		if retired[item.ID] {
			continue
		}
		included, err := item.includesChapter(tx, page, path)
		if err != nil {
			return err
		}
		if included {
			if err := retireShareVisitors(tx, item.ID); err != nil {
				return err
			}
			if retired != nil {
				retired[item.ID] = true
			}
		}
	}
	return nil
}

func revokeSubtreeShares(tx *sql.Tx, id int64) error {
	if err := retireChapterVisitors(tx, id); err != nil {
		return err
	}
	// A trashed chapter or a cross-space move also retires its individual
	// approvals on links rooted elsewhere.
	for _, table := range []string{"fixed_share_pages", "share_page_consents", "share_selected_chapters"} {
		if _, err := tx.Exec(subtree+"DELETE FROM "+table+" WHERE page_id IN (SELECT id FROM tree)", id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM share_invite_alerts AS a WHERE NOT EXISTS(
		SELECT 1 FROM share_page_consents c WHERE c.share_id=a.share_id AND c.author_id=a.user_id)`); err != nil {
		return err
	}
	_, err := tx.Exec(subtree+"DELETE FROM external_shares WHERE page_id IN (SELECT id FROM tree)", id)
	return err
}

type publicChapter struct {
	ID     int64  `json:"id"`
	Parent int64  `json:"parent"`
	Title  string `json:"title"`
}

type shareScope struct {
	shareRecord
	current  publicChapter
	chapters []publicChapter
	byID     map[int64]publicChapter
}

// Recheck the sharer's current authority and admit chapters through visible parents.
// Manager selections and author consents are independent grants.
func (item shareRecord) chaptersInScope(q reader, pageIDs string) ([]publicChapter, error) {
	return item.collectChapters(q, pageIDs, nil)
}

// A permission-change snapshot can also record download rights by admitted
// owner page, reusing the decisions for each explicit rule and its descendants.
func (item shareRecord) collectChapters(q reader, pageIDs string, downloads map[int64]bool) ([]publicChapter, error) {
	if item.Fixed {
		return item.fixedChapters(q, downloads)
	}
	return item.liveChapters(q, pageIDs, downloads, "")
}

// Proposed manager selections are read only for an authenticated preview.
// Existing selections, consent and path checks stay identical to public reads.
func (item shareRecord) liveChapters(q reader, pageIDs string, downloads map[int64]bool, proposed string) ([]publicChapter, error) {
	root := publicChapter{ID: item.PageID, Title: item.Title}
	chapters := []publicChapter{root}
	if !item.Descendants {
		return chapters, nil
	}
	grants := "share_selected_chapters"
	args := []any{item.PageID, item.space, item.CreatorID, item.ID, pageIDs, item.manager, item.SelectedOnly}
	if proposed != "" {
		grants = "(SELECT share_id,page_id FROM share_selected_chapters WHERE share_id=?4 UNION SELECT ?4,value FROM json_each(?8))"
		args = append(args, proposed)
	}
	// Visit each parent first so SQLite can seek its (space_id,parent_id)
	// children without repeatedly scanning every page in the space.
	rows, err := q.Query(`WITH RECURSIVE branches(id,depth,direct) AS (
		SELECT ?1,0,0
		UNION ALL SELECT p.id,b.depth+1,?6 AND g.page_id IS NOT NULL
		FROM branches b CROSS JOIN pages p ON p.parent_id=b.id AND p.space_id=?2 AND p.deleted=0
		LEFT JOIN page_creation pc ON pc.page_id=p.id
		LEFT JOIN `+grants+` g ON g.share_id=?4 AND g.page_id=p.id
		WHERE p.id NOT IN (SELECT page_id FROM page_archives) AND (?5='' OR p.id IN (SELECT value FROM json_each(nullif(?5,''))))
		AND ((?6 AND g.page_id IS NOT NULL) OR (
			pc.creator_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM suspended_users su WHERE su.user_id=pc.creator_id)
			AND ((pc.creator_id=?3 AND (g.page_id IS NOT NULL OR (NOT ?7 AND NOT EXISTS(SELECT 1 FROM archive_share_exclusions WHERE share_id=?4 AND page_id=p.id)))) OR EXISTS(
				SELECT 1 FROM share_page_consents c WHERE c.share_id=?4 AND c.page_id=p.id AND c.author_id=pc.creator_id AND c.state='approved'))))
	) SELECT p.id,p.parent_id,p.title,coalesce(u.id,0),coalesce(u.admin,0),b.direct,EXISTS(SELECT 1 FROM page_restrictions WHERE page_id=p.id)
	FROM branches b JOIN pages p ON p.id=b.id LEFT JOIN page_creation pc ON pc.page_id=p.id
	LEFT JOIN users u ON u.id=pc.creator_id WHERE depth>0 ORDER BY depth,p.sort,p.id`, args...)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		publicChapter
		author             User
		direct, localRules bool
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.ID, &c.Parent, &c.Title, &c.author.ID, &c.author.Admin, &c.direct, &c.localRules); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Each admitted page inherits its nearest explicit rules, falling back to
	// the root's effective rules. Siblings with the same author can reuse that
	// author's read decision within this snapshot.
	ruleSource := map[int64]int64{item.PageID: item.PageID}
	type authorRule struct{ author, page int64 }
	authorReads := map[authorRule]bool{}
	owner := User{ID: item.CreatorID, Admin: item.creatorAdmin}
	for _, c := range candidates {
		source, admitted := ruleSource[c.Parent]
		if !admitted {
			continue
		}
		// Without a local rule, the owner's effective role is inherited
		// from the parent we just admitted.
		download := downloads[source]
		if c.localRules {
			ops, _, err := memberAbilities(q, owner, c.ID, item.space)
			if err != nil {
				return nil, err
			}
			if !ops.Has("share") {
				continue
			}
			source = c.ID
			download = downloads != nil && ops.Has("download")
		}
		if !c.direct && c.author.ID != owner.ID {
			key := authorRule{c.author.ID, source}
			view, checked := authorReads[key]
			if !checked {
				view, _, err = checkedPageRights(q, c.author, source, item.space)
				if err != nil {
					return nil, err
				}
				authorReads[key] = view
			}
			if !view {
				continue
			}
		}
		ruleSource[c.ID] = source
		if downloads != nil {
			downloads[c.ID] = download
		}
		chapters = append(chapters, c.publicChapter)
	}
	return chapters, nil
}

func readShareScope(q reader, token, chapter string, visitor ...shareVisitor) (shareScope, error) {
	var scope shareScope
	item, err := scanShare(q.QueryRow(selectShare+"WHERE x.token=?", token))
	if err != nil {
		return scope, err
	}
	if !item.active(q) {
		return scope, sql.ErrNoRows
	}
	if item.PasswordProtected && (len(visitor) == 0 || !visitor[0].valid(item)) {
		return scope, errShareLocked
	}
	scope.shareRecord = item
	id := item.PageID
	if chapter != "" {
		id, err = strconv.ParseInt(chapter, 10, 64)
		if err != nil || id <= 0 {
			return scope, sql.ErrNoRows
		}
	}
	scope.chapters, err = item.chaptersInScope(q, "")
	if err != nil {
		return scope, err
	}
	scope.byID = make(map[int64]publicChapter, len(scope.chapters))
	for _, page := range scope.chapters {
		scope.byID[page.ID] = page
	}
	if page, ok := scope.byID[id]; ok && !shareDeadlinePassed(item.ExpiresAt) {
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
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = readShareScope(tx, parts[0], chapter, shareVisitor{s, r})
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
	ResumedLinks int `json:"resumedLinks,omitempty"`
	RemovedLinks int `json:"removedLinks,omitempty"`
	AddedLinks   int `json:"addedLinks,omitempty"`
}

type previewShare struct {
	Active     bool
	Chapters   map[int64]bool
	Generation int64 `json:",omitempty"`
	Expires    int64 `json:",omitempty"`
}

type sharePreviewRegion struct {
	pages   string
	subtree map[int64]bool
}

// Compute both paths before simulating a move. The two snapshots then include
// the same possible roots, even when the old and new branches are disjoint.
func selectSharePreviewRegion(q reader, scope permissionScope, pages []permissionPreviewPage) (sharePreviewRegion, error) {
	var region sharePreviewRegion
	if scope.Page == 0 && len(scope.Roots) == 0 {
		return region, nil
	}
	region.subtree = make(map[int64]bool, len(pages))
	for _, p := range pages {
		region.subtree[p.ID] = true
	}
	if len(scope.Roots) != 0 {
		// One union, so a link covering multiple moved chapters counts once.
		ids := make([]int64, 0, len(pages)+1)
		for _, page := range pages {
			ids = append(ids, page.ID)
		}
		ids = append(ids, scope.DestinationParent)
		data, err := json.Marshal(ids)
		if err != nil {
			return region, err
		}
		err = q.QueryRow(`WITH RECURSIVE region(id) AS (
			SELECT value FROM json_each(?) WHERE value<>0
			UNION SELECT parent_id FROM pages p JOIN region r ON p.id=r.id WHERE parent_id IS NOT NULL
		) SELECT json_group_array(id) FROM region`, string(data)).Scan(&region.pages)
		return region, err
	}
	err := q.QueryRow(subtree+`, ancestors(id,parent) AS (
		SELECT id,parent_id FROM pages WHERE id IN (?,?)
		UNION SELECT p.id,p.parent_id FROM ancestors a JOIN pages p ON p.id=a.parent
	) SELECT json_group_array(id) FROM (SELECT id FROM tree UNION SELECT id FROM ancestors)`,
		scope.Page, scope.Page, scope.DestinationParent).Scan(&region.pages)
	return region, err
}

// Snapshot the actual public chapter IDs so permission and tree changes
// count each affected link once, including links whose roots stay readable.
func previewShareScopes(q reader, scope permissionScope, region sharePreviewRegion) (map[int64]previewShare, error) {
	where := "WHERE x.space_id IN (?,?)"
	args := []any{scope.Space, scope.Destination}
	if region.pages != "" {
		where += " AND x.page_id IN (SELECT value FROM json_each(?))"
		args = append(args, region.pages)
	}
	items, err := listShares(q, where, args...)
	if err != nil {
		return nil, err
	}
	snapshot := make(map[int64]previewShare, len(items))
	for _, item := range items {
		if shareDeadlinePassed(item.ExpiresAt) {
			continue
		}
		if region.subtree != nil && !region.subtree[item.PageID] && !item.Descendants {
			continue
		}
		state := previewShare{Active: item.active(q)}
		// A destination link can lose its password or have its deadline
		// extended without changing a single chapter ID. Bind both to the
		// batch confirmation, including when it would add a new chapter.
		if len(scope.Roots) != 0 {
			state.Generation, state.Expires = item.AccessGeneration, item.ExpiresAt
		}
		if state.Active {
			chapters, err := item.chaptersInScope(q, region.pages)
			if err != nil {
				return nil, err
			}
			state.Chapters = make(map[int64]bool, len(chapters))
			for _, chapter := range chapters {
				if region.subtree == nil || region.subtree[chapter.ID] {
					state.Chapters[chapter.ID] = true
				}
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
			result.RevokedLinks++
		case !prev.Active && curr.Active:
			result.ResumedLinks++
		case prev.Active && curr.Active:
			for chapter := range prev.Chapters {
				if !curr.Chapters[chapter] {
					result.RemovedLinks++
					break
				}
			}
			for chapter := range curr.Chapters {
				if !prev.Chapters[chapter] {
					result.AddedLinks++
					break
				}
			}
		}
	}
	return result
}
