package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

var permissionPreviewKey = func() [32]byte {
	var key [32]byte
	rand.Read(key[:])
	return key
}()

type permissionChange struct {
	UserID    int64  `json:"userId"`
	UserName  string `json:"userName"`
	PageID    int64  `json:"pageId"`
	PageTitle string `json:"pageTitle"`
	Before    string `json:"before"`
	After     string `json:"after"`
	TreeEntry bool   `json:"treeEntry,omitempty"`
}

type permissionImpact struct {
	Preview string             `json:"preview"`
	Changed bool               `json:"changed"`
	Changes []permissionChange `json:"changes,omitempty"`
	Kept    []permissionChange `json:"kept,omitempty"`
	shareImpact
}

type permissionScope struct {
	Page, Space, Destination int64
}

type permissionPreviewPage struct {
	ID, Space, Parent int64
	Title, Rules      string
	Roles             map[int64]string
	TreeEntries       map[int64]bool
}

type permissionPreviewMember struct {
	ID   int64
	Name string
}

type permissionPreviewSpace struct {
	role    string
	legacy  bool
	manager int64
}

type permissionDefaultChange struct {
	before, after string
	manager       int64
}

func previewMembers(q reader, scope permissionScope) ([]permissionPreviewMember, map[int64]map[int64]bool, error) {
	rows, err := q.Query(`SELECT u.id,u.name,m.space_id FROM space_memberships m JOIN users u ON u.id=m.user_id
		WHERE (m.space_id=? OR m.space_id=?) AND u.admin=0
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id) ORDER BY u.id,m.space_id`, scope.Space, scope.Destination)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var users []permissionPreviewMember
	membership := make(map[int64]map[int64]bool)
	for rows.Next() {
		var user permissionPreviewMember
		var space int64
		if err := rows.Scan(&user.ID, &user.Name, &space); err != nil {
			return nil, nil, err
		}
		if membership[user.ID] == nil {
			membership[user.ID] = make(map[int64]bool)
			users = append(users, user)
		}
		membership[user.ID][space] = true
	}
	return users, membership, rows.Err()
}

func permissionPreviewPages(q reader, scope permissionScope, users []permissionPreviewMember, membership map[int64]map[int64]bool) ([]permissionPreviewPage, error) {
	fields := `SELECT p.id,p.space_id,coalesce(p.parent_id,0),p.title,
	coalesce((SELECT group_concat(user_id||':'||role) FROM
	  (SELECT user_id,role FROM page_user_grants WHERE page_id=p.id ORDER BY user_id)), '')||'/'||
	coalesce((SELECT group_concat(group_id||':'||role) FROM
	  (SELECT group_id,role FROM page_group_grants WHERE page_id=p.id ORDER BY group_id)), '')||'/'||
	coalesce((SELECT role FROM page_default_permissions WHERE page_id=p.id), '')
	FROM pages p `
	query, arg := fields+`WHERE p.space_id=? ORDER BY p.id`, scope.Space
	if scope.Page != 0 {
		query, arg = subtree+fields+`JOIN tree t ON t.id=p.id ORDER BY p.id`, scope.Page
	}
	rows, err := q.Query(query, arg)
	if err != nil {
		return nil, err
	}
	var pages []permissionPreviewPage
	for rows.Next() {
		var page permissionPreviewPage
		if err := rows.Scan(&page.ID, &page.Space, &page.Parent, &page.Title, &page.Rules); err != nil {
			rows.Close()
			return nil, err
		}
		pages = append(pages, page)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	spaces := make(map[int64]permissionPreviewSpace, 2)
	for _, id := range []int64{scope.Space, scope.Destination} {
		if _, exists := spaces[id]; id == 0 || exists {
			continue
		}
		var space permissionPreviewSpace
		err := q.QueryRow(`SELECT `+spaceRoleSQL+`,coalesce(a.user_id,0)
			FROM spaces LEFT JOIN space_administrators a ON a.space_id=spaces.id WHERE spaces.id=?`, id).
			Scan(&space.role, &space.manager)
		if err != nil {
			return nil, err
		}
		space.legacy, err = spacePermissionLegacy(q, id)
		if err != nil {
			return nil, err
		}
		spaces[id] = space
	}
	for i := range pages {
		page := &pages[i]
		page.Roles = make(map[int64]string)
		space := spaces[page.Space]
		for _, user := range users {
			if !membership[user.ID][page.Space] {
				continue
			}
			if user.ID == space.manager {
				page.Roles[user.ID] = "edit"
				continue
			}
			role, err := effectivePageRole(q, user.ID, page.ID, space.role, space.legacy)
			if err != nil {
				return nil, err
			}
			page.Roles[user.ID] = role
			if page.ID == scope.Page && page.Parent != 0 && role != "none" {
				parentRole, err := effectivePageRole(q, user.ID, page.Parent, space.role, space.legacy)
				if err != nil {
					return nil, err
				}
				if parentRole == "none" {
					if page.TreeEntries == nil {
						page.TreeEntries = make(map[int64]bool)
					}
					page.TreeEntries[user.ID] = true
				}
			}
		}
	}
	return pages, nil
}

func previewRole(roles map[int64]string, user int64) string {
	if role := roles[user]; role != "" {
		return role
	}
	return "none"
}

func comparePermissions(scope permissionScope, users []permissionPreviewMember, before, after []permissionPreviewPage, defaults permissionDefaultChange) permissionImpact {
	var impact permissionImpact
	previous := make(map[int64]permissionPreviewPage, len(before))
	for _, page := range before {
		previous[page.ID] = page
	}
	rootAfter := make(map[int64]string)
	for _, page := range after {
		if page.ID == scope.Page {
			rootAfter = page.Roles
			break
		}
	}
	// Only list surviving exceptions when the root permission being revoked
	// would otherwise suggest the person lost access to its entire branch.
	rootBefore := previous[scope.Page].Roles
	for _, page := range after {
		prior := previous[page.ID]
		for _, user := range users {
			change := permissionChange{
				UserID: user.ID, UserName: user.Name, PageID: page.ID, PageTitle: page.Title,
				Before: previewRole(prior.Roles, user.ID), After: previewRole(page.Roles, user.ID),
				TreeEntry: page.TreeEntries[user.ID] && !prior.TreeEntries[user.ID],
			}
			if change.Before != change.After {
				impact.Changes = append(impact.Changes, change)
				continue
			}
			keepsPageAccess := scope.Page != 0 && page.ID != scope.Page && keepsHigherPermission(previewRole(rootBefore, user.ID), previewRole(rootAfter, user.ID), change.After)
			keepsSpaceAccess := defaults.before != "" && user.ID != defaults.manager && keepsHigherPermission(defaults.before, defaults.after, change.After)
			if keepsPageAccess || keepsSpaceAccess {
				impact.Kept = append(impact.Kept, change)
			}
		}
	}
	impact.Changed = len(impact.Changes) != 0
	return impact
}

func keepsHigherPermission(oldRoot, newRoot, retained string) bool {
	return retained != "none" && oldRoot != "none" && (newRoot == "none" || oldRoot == "edit" && newRoot == "view" && retained == "edit")
}

func permissionImpactPreview(tx *sql.Tx, actor User, kind string, scope permissionScope, mutation any, apply func() error) (permissionImpact, error) {
	users, membership, err := previewMembers(tx, scope)
	if err != nil {
		return permissionImpact{}, err
	}
	before, err := permissionPreviewPages(tx, scope, users, membership)
	if err != nil {
		return permissionImpact{}, err
	}
	sharesBefore, err := previewShareScopes(tx, scope)
	if err != nil {
		return permissionImpact{}, err
	}
	if _, err = tx.Exec("SAVEPOINT permission_preview"); err != nil {
		return permissionImpact{}, err
	}
	var after []permissionPreviewPage
	var defaults permissionDefaultChange
	if kind == "space default" {
		err = tx.QueryRow(`SELECT `+spaceRoleSQL+`,coalesce(a.user_id,0) FROM spaces
			LEFT JOIN space_administrators a ON a.space_id=spaces.id WHERE spaces.id=?`, scope.Space).
			Scan(&defaults.before, &defaults.manager)
	}
	if err == nil {
		err = apply()
	}
	if err == nil && defaults.before != "" {
		err = tx.QueryRow("SELECT "+spaceRoleSQL+" FROM spaces WHERE id=?", scope.Space).Scan(&defaults.after)
	}
	if err == nil {
		after, err = permissionPreviewPages(tx, scope, users, membership)
	}
	var sharesAfter map[int64]previewShare
	if err == nil {
		sharesAfter, err = previewShareScopes(tx, scope)
	}
	if _, rollbackErr := tx.Exec("ROLLBACK TO permission_preview"); rollbackErr != nil {
		return permissionImpact{}, rollbackErr
	}
	if _, releaseErr := tx.Exec("RELEASE permission_preview"); releaseErr != nil {
		return permissionImpact{}, releaseErr
	}
	if err != nil {
		return permissionImpact{}, err
	}
	impact := comparePermissions(scope, users, before, after, defaults)
	impact.shareImpact = compareShareScopes(sharesBefore, sharesAfter)
	impact.Changed = impact.Changed || impact.shareImpact != (shareImpact{})
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	if err = json.NewEncoder(mac).Encode([]any{actor.ID, kind, scope, mutation, before, after, defaults.before, defaults.after, sharesBefore, sharesAfter, impact}); err != nil {
		return permissionImpact{}, err
	}
	impact.Preview = hex.EncodeToString(mac.Sum(nil))
	return impact, nil
}

func confirmPermissionImpact(preview string, impact permissionImpact) error {
	if !hmac.Equal([]byte(preview), []byte(impact.Preview)) {
		return problem{409, "权限影响已变化，请重新确认"}
	}
	return nil
}

func (s *Server) checkPagePermissionPreview(tx *sql.Tx, actor User, id, space int64, change pagePermissions) error {
	token := change.Preview
	change.Preview = ""
	impact, err := pagePermissionImpact(tx, actor, id, space, change)
	if err != nil {
		return err
	}
	return confirmPermissionImpact(token, impact)
}

func pagePermissionImpact(tx *sql.Tx, actor User, id, space int64, change pagePermissions) (permissionImpact, error) {
	change.Preview = ""
	return permissionImpactPreview(tx, actor, "page permissions", permissionScope{Page: id, Space: space}, change, func() error {
		return applyPagePermissions(tx, id, space, change)
	})
}

func (s *Server) previewPagePermissions(w http.ResponseWriter, r *http.Request, actor User) error {
	var change pagePermissions
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	id := pageID(r)
	var space int64
	if err := tx.QueryRow("SELECT space_id FROM pages WHERE id=? AND deleted=0", id).Scan(&space); err != nil {
		return err
	}
	if !canManagePagePermissions(tx, actor, space) {
		return sql.ErrNoRows
	}
	impact, err := pagePermissionImpact(tx, actor, id, space, change)
	if err != nil {
		return err
	}
	write(w, 200, impact)
	return nil
}

func spaceDefaultImpact(tx *sql.Tx, actor User, space int64, role string, open bool) (permissionImpact, error) {
	code, err := spacePermissionCode(role, open)
	if err != nil {
		return permissionImpact{}, err
	}
	return permissionImpactPreview(tx, actor, "space default", permissionScope{Space: space}, code, func() error {
		_, err := tx.Exec("UPDATE spaces SET open=? WHERE id=?", code, space)
		return err
	})
}

func (s *Server) previewSpaceDefault(w http.ResponseWriter, r *http.Request, actor User) error {
	var change spaceSettingsChange
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	space := pageID(r)
	if err := requireSpaceManagement(tx, actor, space); err != nil {
		return err
	}
	impact, err := spaceDefaultImpact(tx, actor, space, change.DefaultRole, change.Open)
	if err != nil {
		return err
	}
	write(w, 200, impact)
	return nil
}

func activatePermissionPolicy(tx *sql.Tx, space int64) error {
	_, err := tx.Exec("DELETE FROM space_permission_legacy WHERE space_id=?", space)
	return err
}

func (s *Server) spacePermissionPolicy(w http.ResponseWriter, r *http.Request, actor User) error {
	return s.handleSpacePermissionPolicy(w, r, actor, false)
}

func (s *Server) previewSpacePermissionPolicy(w http.ResponseWriter, r *http.Request, actor User) error {
	return s.handleSpacePermissionPolicy(w, r, actor, true)
}

func (s *Server) handleSpacePermissionPolicy(w http.ResponseWriter, r *http.Request, actor User, preview bool) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	space := pageID(r)
	if err := requireSpaceManagement(tx, actor, space); err != nil {
		return err
	}
	legacy, err := spacePermissionLegacy(tx, space)
	if err != nil {
		return err
	}
	if r.Method == http.MethodGet {
		write(w, 200, map[string]bool{"legacy": legacy})
		return nil
	}
	var change struct{ Preview string }
	if err := read(w, r, &change); err != nil {
		return err
	}
	impact, err := permissionImpactPreview(tx, actor, "space policy", permissionScope{Space: space}, legacy, func() error {
		return activatePermissionPolicy(tx, space)
	})
	if err != nil {
		return err
	}
	if preview {
		write(w, 200, impact)
		return nil
	}
	if err := confirmPermissionImpact(change.Preview, impact); err != nil {
		return err
	}
	if err := activatePermissionPolicy(tx, space); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"legacy": false})
	return nil
}

func restrictedMoveDestination(q reader, page Page, space, parent int64) (bool, error) {
	if parent == 0 || parent == page.Parent && space == page.Space {
		return false, nil
	}
	return pageRestricted(q, parent)
}

func applyMovedPageSharing(tx *sql.Tx, page Page, space int64, restrictedDestination bool) error {
	if space != page.Space || restrictedDestination {
		if err := revokeSubtreeShares(tx, page.ID); err != nil {
			return err
		}
	}
	if space != page.Space {
		_, err := tx.Exec(subtree+"UPDATE pages SET space_id=? WHERE id IN (SELECT id FROM tree)", page.ID, space)
		return err
	}
	return nil
}

func movePermissionImpact(tx *sql.Tx, actor User, page Page, space, parent int64) (permissionImpact, error) {
	scope := permissionScope{Page: page.ID, Space: page.Space, Destination: space}
	restricted, err := restrictedMoveDestination(tx, page, space, parent)
	if err != nil {
		return permissionImpact{}, err
	}
	return permissionImpactPreview(tx, actor, "move", scope, [2]int64{space, parent}, func() error {
		if err := applyMovedPageSharing(tx, page, space, restricted); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE pages SET parent_id=nullif(?,0) WHERE id=?", parent, page.ID)
		return err
	})
}

func (s *Server) previewMovePermissions(w http.ResponseWriter, r *http.Request, actor User) error {
	var change pageChange
	if err := read(w, r, &change); err != nil {
		return err
	}
	if err := validateMovePreviewChange(change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	page, err := s.access(tx, actor, pageID(r), true)
	if err != nil {
		return err
	}
	space, parent, err := s.pageMoveDestination(tx, actor, page, change)
	if err != nil {
		return err
	}
	impact, err := movePermissionImpact(tx, actor, page, space, parent)
	if err != nil {
		return err
	}
	if !canManagePagePermissions(tx, actor, page.Space) || !canManagePagePermissions(tx, actor, space) {
		impact.Changes, impact.Kept = nil, nil
	}
	write(w, 200, impact)
	return nil
}

func validateMovePreviewChange(change pageChange) error {
	if change.Public != nil || change.Descendants != nil || change.Indexable != nil || change.Deleted != nil {
		return problem{400, "请分别保存页面移动和分享或回收站设置"}
	}
	return nil
}

func (s *Server) inspectPagePermission(w http.ResponseWriter, r *http.Request, actor User) error {
	var request struct{ User int64 }
	if err := read(w, r, &request); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	page := pageID(r)
	var space int64
	if err := tx.QueryRow("SELECT space_id FROM pages WHERE id=? AND deleted=0", page).Scan(&space); err != nil {
		return err
	}
	if !canManagePagePermissions(tx, actor, space) {
		return sql.ErrNoRows
	}
	var user User
	err = tx.QueryRow(`SELECT u.id,u.admin FROM users u WHERE u.id=? AND
		(u.admin OR EXISTS(SELECT 1 FROM space_memberships m WHERE m.space_id=? AND m.user_id=u.id))
		AND NOT EXISTS(SELECT 1 FROM suspended_users su WHERE su.user_id=u.id)`, request.User, space).Scan(&user.ID, &user.Admin)
	if err != nil {
		return err
	}
	code, manages, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	var source permissionSource
	if manages {
		source.Role, source.SourceType = "edit", "administrator"
	} else {
		legacy, err := spacePermissionLegacy(tx, space)
		if err != nil {
			return err
		}
		spaceRole := map[int]string{0: "none", 1: "edit", 2: "view"}[code]
		source, err = effectivePagePermission(tx, user.ID, page, spaceRole, legacy)
		if err != nil {
			return err
		}
	}
	write(w, 200, struct {
		Role   string           `json:"role"`
		Source permissionSource `json:"source"`
	}{source.Role, source})
	return nil
}
