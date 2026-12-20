package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

var permissionPreviewKey = func() [32]byte {
	var key [32]byte
	rand.Read(key[:])
	return key
}()

type permissionChange struct {
	UserID          int64     `json:"userId"`
	UserName        string    `json:"userName"`
	PageID          int64     `json:"pageId"`
	PageTitle       string    `json:"pageTitle"`
	Before          string    `json:"before"`
	After           string    `json:"after"`
	TreeEntry       bool      `json:"treeEntry,omitempty"`
	BeforeAbilities abilities `json:"beforeAbilities,omitempty"`
	AfterAbilities  abilities `json:"afterAbilities,omitempty"`
}

type permissionImpact struct {
	Preview string             `json:"preview"`
	Changed bool               `json:"changed"`
	Changes []permissionChange `json:"changes,omitempty"`
	Kept    []permissionChange `json:"kept,omitempty"`
	shareImpact
}

type permissionScope struct {
	Page, Space, Destination, DestinationParent int64
	Roots                                       []int64 `json:",omitempty"`
}

type permissionPreviewPage struct {
	branch            int64
	ID, Space, Parent int64
	Title, Rules      string
	Roles             map[int64]string
	Custom            map[int64]abilities
	TreeEntries       map[int64]bool
}

type permissionPreviewMember struct {
	ID      int64
	Name    string
	Manager bool
}

type permissionDefaultChange struct {
	before, after string
}

func previewMembers(q reader, scope permissionScope) ([]permissionPreviewMember, map[int64]map[int64]bool, error) {
	rows, err := q.Query(`SELECT u.id,u.name,m.space_id,EXISTS(SELECT 1 FROM active_managers a WHERE a.user_id=m.user_id AND a.space_id=m.space_id) FROM space_memberships m JOIN users u ON u.id=m.user_id
		WHERE (m.space_id=? OR m.space_id=?)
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
		if err := rows.Scan(&user.ID, &user.Name, &space, &user.Manager); err != nil {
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
	// Simulate all disjoint branches together. Keep each root for the
	// comparison of inherited rules and retained child exceptions.
	if len(scope.Roots) != 0 {
		var pages []permissionPreviewPage
		branch := scope
		branch.Roots = nil
		for _, id := range scope.Roots {
			branch.Page = id
			part, err := permissionPreviewPages(q, branch, users, membership)
			if err != nil {
				return nil, err
			}
			pages = append(pages, part...)
		}
		return pages, nil
	}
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
	var base string
	if err := q.QueryRow("SELECT default_role FROM spaces WHERE id=?", scope.Space).Scan(&base); err != nil {
		return nil, err
	}
	sets := map[string]abilities{}
	for i := range pages {
		page := &pages[i]
		page.branch = scope.Page
		page.Roles = make(map[int64]string)

		for _, user := range users {
			if !membership[user.ID][page.Space] {
				continue
			}
			if user.Manager {
				page.Roles[user.ID] = "edit"
				continue
			}
			role, err := effectivePageRole(q, user.ID, page.ID, base)
			if err != nil {
				return nil, err
			}
			page.Roles[user.ID] = role
			if strings.HasPrefix(role, "set:") {
				if _, ok := sets[role]; !ok {
					ops, e := roleAbilities(q, page.Space, role)
					if e != nil {
						return nil, e
					}
					slices.Sort(ops)
					sets[role] = ops
				}
				if page.Custom == nil {
					page.Custom = make(map[int64]abilities)
				}
				page.Custom[user.ID] = sets[role]
			}
			if page.ID == scope.Page && page.Parent != 0 && role != "none" {
				parentRole, err := effectivePageRole(q, user.ID, page.Parent, base)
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

func comparePermissions(users []permissionPreviewMember, before, after []permissionPreviewPage, defaults permissionDefaultChange) permissionImpact {
	var impact permissionImpact
	previous := make(map[int64]permissionPreviewPage, len(before))
	for _, page := range before {
		previous[page.ID] = page
	}
	roots := make(map[int64]map[int64]string)
	for _, page := range after {
		if page.ID == page.branch {
			roots[page.ID] = page.Roles
		}
	}
	// Only list surviving exceptions when the root permission being revoked
	// would otherwise suggest the person lost access to its entire branch.
	for _, page := range after {
		rootBefore, rootAfter := previous[page.branch].Roles, roots[page.branch]
		prior := previous[page.ID]
		for _, user := range users {
			change := permissionChange{
				UserID: user.ID, UserName: user.Name, PageID: page.ID, PageTitle: page.Title,
				Before: previewRole(prior.Roles, user.ID), After: previewRole(page.Roles, user.ID),
				TreeEntry: page.TreeEntries[user.ID] && !prior.TreeEntries[user.ID],
			}
			change.BeforeAbilities, change.AfterAbilities = prior.Custom[user.ID], page.Custom[user.ID]
			if change.Before != change.After || !slices.Equal(change.BeforeAbilities, change.AfterAbilities) {
				impact.Changes = append(impact.Changes, change)
				continue
			}
			keepsPageAccess := page.branch != 0 && page.ID != page.branch && keepsHigherPermission(previewRole(rootBefore, user.ID), previewRole(rootAfter, user.ID), change.After)
			keepsSpaceAccess := defaults.before != "" && !user.Manager && keepsHigherPermission(defaults.before, defaults.after, change.After)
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
	// A set or the space default can change even in a space with no pages.
	args := []any{scope.Space}
	state, err := readSettings(tx, map[string]settingsQuery{
		"sets":  {"SELECT id,name,description,abilities FROM permission_sets WHERE space_id=? ORDER BY id", args},
		"space": {"SELECT default_role,visibility,sharing,introduction FROM spaces JOIN space_profiles ON space_id=id WHERE id=?", args},
	})
	if err != nil {
		return permissionImpact{}, err
	}
	before, err := permissionPreviewPages(tx, scope, users, membership)
	if err != nil {
		return permissionImpact{}, err
	}
	region, err := selectSharePreviewRegion(tx, scope, before)
	if err != nil {
		return permissionImpact{}, err
	}
	sharesBefore, err := previewShareScopes(tx, scope, region)
	if err != nil {
		return permissionImpact{}, err
	}
	if _, err = tx.Exec("SAVEPOINT permission_preview"); err != nil {
		return permissionImpact{}, err
	}
	var after []permissionPreviewPage
	var defaults permissionDefaultChange
	if kind == "space default" {
		err = tx.QueryRow("SELECT default_role FROM spaces WHERE id=?", scope.Space).Scan(&defaults.before)
	}
	if err == nil {
		err = apply()
	}
	if err == nil && defaults.before != "" {
		err = tx.QueryRow("SELECT default_role FROM spaces WHERE id=?", scope.Space).Scan(&defaults.after)
	}
	if err == nil {
		after, err = permissionPreviewPages(tx, scope, users, membership)
	}
	var sharesAfter map[int64]previewShare
	if err == nil {
		sharesAfter, err = previewShareScopes(tx, scope, region)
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
	impact := comparePermissions(users, before, after, defaults)
	impact.shareImpact = compareShareScopes(sharesBefore, sharesAfter)
	impact.Changed = impact.Changed || impact.shareImpact != (shareImpact{})
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	if err = json.NewEncoder(mac).Encode([]any{actor.ID, kind, scope, mutation, state, users, before, after, defaults.before, defaults.after, sharesBefore, sharesAfter, impact}); err != nil {
		return permissionImpact{}, err
	}
	impact.Preview = hex.EncodeToString(mac.Sum(nil))
	return impact, nil
}

var errPermissionImpactChanged = problem{409, "权限影响已变化，请重新确认"}

func confirmPermissionImpact(preview string, impact permissionImpact) error {
	if !hmac.Equal([]byte(preview), []byte(impact.Preview)) {
		return errPermissionImpactChanged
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
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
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

func spaceDefaultImpact(tx *sql.Tx, actor User, space int64, role string) (permissionImpact, error) {
	if !validSpaceRole(tx, space, role) {
		return permissionImpact{}, problem{400, "无效的授权"}
	}
	return permissionImpactPreview(tx, actor, "space default", permissionScope{Space: space}, role, func() error {
		_, err := tx.Exec("UPDATE spaces SET default_role=? WHERE id=?", role, space)
		return err
	})
}

func (s *Server) previewSpaceDefault(w http.ResponseWriter, r *http.Request, actor User) error {
	var change spaceSettingsChange
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	space := pageID(r)
	if err := requireSpaceManagement(tx, actor, space); err != nil {
		return err
	}
	var impact permissionImpact
	if settingsNeedsPreview(change) {
		impact, err = settingsImpact(tx, actor, space, change)
	} else if change.Action == "" || change.Action == "space" {
		impact, err = spaceDefaultImpact(tx, actor, space, change.DefaultRole)
	} else {
		return problem{400, "无效的操作"}
	}
	if err != nil {
		return err
	}
	write(w, 200, impact)
	return nil
}

func movePermissionImpact(tx *sql.Tx, actor User, page Page, space, parent int64) (permissionImpact, error) {
	scope := permissionScope{Page: page.ID, Space: page.Space, Destination: space, DestinationParent: parent}
	return permissionImpactPreview(tx, actor, "move", scope, [2]int64{space, parent}, func() error {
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
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err := verifyAccountSession(tx, r, actor.ID, actor.Admin); err != nil {
		return err
	}
	page, err := s.live(tx, actor, pageID(r), false)
	if err != nil {
		return err
	}
	// Match PATCH: body editing is independent of moving and sorting.
	// A no-op destination must not grant a reader an impact preview.
	reordering := change.Sort != nil || change.Before != 0 || change.After != 0
	if !page.Abilities.Has("move") && !(reordering && page.Abilities.Has("sort")) {
		return sql.ErrNoRows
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
	var archived bool
	if err := tx.QueryRow(`SELECT space_id,EXISTS(SELECT 1 FROM page_archives WHERE page_id=pages.id)
		FROM pages WHERE id=? AND deleted=0`, page).Scan(&space, &archived); err != nil {
		return err
	}
	manager := canManagePagePermissions(tx, actor, space)
	if !manager && (actor.ID != request.User || !allowed(tx, actor, page, space, "read")) {
		return sql.ErrNoRows
	}
	var user User
	err = tx.QueryRow(`SELECT u.id,u.admin FROM users u WHERE u.id=? AND
		(EXISTS(SELECT 1 FROM space_memberships m WHERE m.space_id=? AND m.user_id=u.id))
		AND NOT EXISTS(SELECT 1 FROM suspended_users su WHERE su.user_id=u.id)`, request.User, space).Scan(&user.ID, &user.Admin)
	if err != nil {
		return err
	}
	spaceRole, manages, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	var source permissionSource
	if manages {
		source.Role, source.SourceType = "edit", "administrator"
	} else {
		source, err = effectivePagePermission(tx, user.ID, page, spaceRole)
		if err != nil {
			return err
		}
	}
	ops, _, err := memberAbilities(tx, user, page, space)
	if err != nil {
		return err
	}
	if !manager {
		source = permissionSource{Role: source.Role, SourceType: source.SourceType}
	}
	// An archived reader can have exactly the same abilities as a live reader.
	// Report eligibility from this snapshot. Submission still checks it again.
	canRequestEdit := !archived && wantsAccess(ops, "edit") && spaceHasManager(tx, space)
	write(w, 200, map[string]any{"role": source.Role, "source": source, "abilities": ops, "canRequestEdit": canRequestEdit})
	return nil
}
