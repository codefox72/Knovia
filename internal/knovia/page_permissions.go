package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
)

const pageAncestorsByID = `WITH RECURSIVE ancestors(id,parent_id,depth) AS (
 SELECT id,parent_id,0 FROM pages WHERE id=`
const followPageAncestors = `
 UNION ALL SELECT p.id,p.parent_id,a.depth+1 FROM pages p JOIN ancestors a ON p.id=a.parent_id
) `
const pageAncestors = pageAncestorsByID + "?" + followPageAncestors

func pageRestricted(q reader, id int64) (bool, error) {
	var restricted bool
	err := q.QueryRow(pageAncestors+`SELECT EXISTS(SELECT 1 FROM ancestors JOIN page_restrictions ON page_id=id)`, id).Scan(&restricted)
	return restricted, err
}

func pageRights(q reader, u User, page, space int64) (view, edit bool) {
	view, edit, _ = checkedPageRights(q, u, page, space)
	return
}

func checkedPageRights(q reader, u User, page, space int64) (bool, bool, error) {
	defaultCode, manages, err := spaceAccess(q, u, space)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if manages {
		return true, true, nil
	}
	legacy, err := spacePermissionLegacy(q, space)
	if err != nil {
		return false, false, err
	}
	spaceRole := "none"
	switch defaultCode {
	case 1:
		spaceRole = "edit"
	case 2:
		spaceRole = "view"
	}
	role, err := effectivePageRole(q, u.ID, page, spaceRole, legacy)
	return role == "view" || role == "edit", role == "edit", err
}

func spacePermissionLegacy(q reader, space int64) (bool, error) {
	var legacy bool
	err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM space_permission_legacy WHERE space_id=?)", space).Scan(&legacy)
	return legacy, err
}

type permissionSource struct {
	Role          string                  `json:"role"`
	SourceID      int64                   `json:"sourceId"`
	SourceTitle   string                  `json:"sourceTitle"`
	SourceType    string                  `json:"sourceType"`
	PrincipalName string                  `json:"principalName,omitempty"`
	GroupSources  []permissionGroupSource `json:"groupSources,omitempty"`
}

type permissionGroupSource struct {
	SourceID      int64  `json:"sourceId"`
	SourceTitle   string `json:"sourceTitle"`
	PrincipalName string `json:"principalName"`
}

// Inherited rules keep the nearest entry for each subject before applying
// precedence. Legacy rules compare all matching grants at the nearest depth.
var choosePagePermission = choosePagePermissionFor("?")

// pageExpr is a bound placeholder or a column from an enclosing SQL query.
func choosePagePermissionFor(pageExpr string) string {
	return pageAncestorsByID + pageExpr + followPageAncestors + `, entries(source_id,depth,kind,principal,role) AS (
	 SELECT a.id,a.depth,0,g.user_id,g.role FROM ancestors a JOIN page_user_grants g ON g.page_id=a.id WHERE g.user_id=?
	 UNION ALL SELECT a.id,a.depth,1,g.group_id,g.role FROM ancestors a JOIN page_group_grants g ON g.page_id=a.id
	  JOIN group_users gu USING(group_id) WHERE gu.user_id=?
	 UNION ALL SELECT a.id,a.depth,2,0,d.role FROM ancestors a JOIN page_default_permissions d ON d.page_id=a.id
	 UNION ALL SELECT space_id,9223372036854775807,3,0,? FROM pages WHERE id=` + pageExpr + `
	), ranked AS (
	 SELECT *, row_number() OVER (PARTITION BY kind,principal ORDER BY depth) AS nearest,
	  CASE role WHEN 'edit' THEN 2 WHEN 'view' THEN 1 ELSE 0 END AS strength
	 FROM entries
	), chosen AS (
	 SELECT source_id,kind,principal,role,depth FROM ranked
	 WHERE CASE WHEN ? THEN kind<>2 ELSE nearest=1 END
	 ORDER BY CASE WHEN ? THEN depth ELSE kind END,strength DESC,depth,kind,principal LIMIT 1
	) `
}

func effectivePageRole(q reader, userID, pageID int64, spaceRole string, legacy bool) (string, error) {
	var role string
	err := q.QueryRow(choosePagePermission+"SELECT role FROM chosen", pageID, userID, userID, spaceRole, pageID, legacy, legacy).Scan(&role)
	return role, err
}

func effectivePagePermission(q reader, userID, pageID int64, spaceRole string, legacy bool) (permissionSource, error) {
	var source permissionSource
	var groups []byte
	err := q.QueryRow(choosePagePermission+`SELECT c.role,c.source_id,coalesce(p.title,s.name,''),
	 CASE c.kind WHEN 0 THEN 'user' WHEN 1 THEN 'group' WHEN 2 THEN 'page' ELSE 'space' END,
	 coalesce(u.name,g.name,''),coalesce((
	  SELECT json_group_array(json_object('sourceId',r.source_id,'sourceTitle',p.title,'principalName',g.name) ORDER BY r.depth,r.principal)
	  FROM ranked r JOIN groups g ON g.id=r.principal JOIN pages p ON p.id=r.source_id
	  WHERE c.kind=1 AND r.kind=1 AND r.role=c.role AND CASE WHEN ? THEN r.depth=c.depth ELSE r.nearest=1 END
	  HAVING count(*)>1
	 ),'[]') FROM chosen c
	 LEFT JOIN pages p ON c.kind<3 AND p.id=c.source_id
	 LEFT JOIN spaces s ON c.kind=3 AND s.id=c.source_id
	 LEFT JOIN users u ON c.kind=0 AND u.id=c.principal
	 LEFT JOIN groups g ON c.kind=1 AND g.id=c.principal`, pageID, userID, userID, spaceRole, pageID, legacy, legacy, legacy).
		Scan(&source.Role, &source.SourceID, &source.SourceTitle, &source.SourceType, &source.PrincipalName, &groups)
	if err != nil {
		return source, err
	}
	return source, json.Unmarshal(groups, &source.GroupSources)
}

// Trash paths contain ancestor titles, including ancestors omitted from a
// user's tree. Hide the entire path if one of those ancestors is inaccessible.
func redactTrashPath(q reader, u User, p *Page) {
	if p.OriginalPath == "" || canManagePagePermissions(q, u, p.Space) {
		return
	}
	rows, err := q.Query(pageAncestors+"SELECT id FROM ancestors WHERE depth>0", p.ID)
	if err != nil {
		p.OriginalPath = ""
		return
	}
	var ancestors []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			rows.Close()
			p.OriginalPath = ""
			return
		}
		ancestors = append(ancestors, id)
	}
	rows.Close()
	if rows.Err() != nil {
		p.OriginalPath = ""
		return
	}
	for _, id := range ancestors {
		if view, _ := pageRights(q, u, id, p.Space); !view {
			p.OriginalPath = ""
			return
		}
	}
}

func permittedPages(q reader, u User, pages []Page) []Page {
	allowed := pages[:0]
	for _, p := range pages {
		if view, edit := pageRights(q, u, p.ID, p.Space); view {
			p.Writable = edit
			redactTrashPath(q, u, &p)
			projectPageParent(q, u, &p)
			allowed = append(allowed, p)
		}
	}
	return allowed
}

func canManagePagePermissions(q reader, u User, space int64) bool {
	if u.Admin {
		return true
	}
	var yes bool
	return q.QueryRow("SELECT EXISTS(SELECT 1 FROM space_administrators WHERE space_id=? AND user_id=?)", space, u.ID).Scan(&yes) == nil && yes
}

type pageGrant struct {
	User  int64  `json:"user,omitempty"`
	Group int64  `json:"group,omitempty"`
	Role  string `json:"role"`
}
type pagePermissions struct {
	Restricted  bool        `json:"restricted"`
	Inherited   bool        `json:"inherited"`
	DefaultRole string      `json:"defaultRole,omitempty"`
	Grants      []pageGrant `json:"grants"`
	Preview     string      `json:"preview,omitempty"`
}

type inheritedPageGrant struct {
	pageGrant
	SourceID    int64  `json:"sourceId"`
	SourceTitle string `json:"sourceTitle"`
}

type permissionPrincipal struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email,omitempty"`
	Eligible    *bool  `json:"eligible,omitempty"`
	MemberCount *int   `json:"memberCount,omitempty"`
}

type pagePermissionDetails struct {
	pagePermissions
	Model            string                `json:"model"`
	InheritedDefault permissionSource      `json:"inheritedDefault"`
	InheritedGrants  []inheritedPageGrant  `json:"inheritedGrants"`
	Users            []permissionPrincipal `json:"users"`
	Groups           []permissionPrincipal `json:"groups"`
}

func (s *Server) pagePermissions(w http.ResponseWriter, r *http.Request, u User) error {
	var change pagePermissions
	if r.Method == http.MethodPut {
		if err := read(w, r, &change); err != nil {
			return err
		}
		s.documentWrites.Lock()
		defer s.documentWrites.Unlock()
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
	var space, parent int64
	if err := tx.QueryRow("SELECT space_id,coalesce(parent_id,0) FROM pages WHERE id=? AND deleted=0", id).Scan(&space, &parent); err != nil {
		return err
	}
	if !canManagePagePermissions(tx, u, space) {
		return sql.ErrNoRows
	}
	if r.Method == http.MethodPut {
		if change.Preview != "" {
			if err := s.checkPagePermissionPreview(tx, u, id, space, change); err != nil {
				return err
			}
		}
		if err := applyPagePermissions(tx, id, space, change); err != nil {
			return err
		}
	}
	result, err := readPagePermissions(tx, u, id, space, parent)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

func validPageRole(role string) bool {
	return role == "view" || role == "edit" || role == "none"
}

func applyPagePermissions(tx *sql.Tx, id, space int64, change pagePermissions) error {
	legacy, err := spacePermissionLegacy(tx, space)
	if err != nil {
		return err
	}
	if change.DefaultRole != "" && change.DefaultRole != "inherit" && (legacy || !validPageRole(change.DefaultRole)) {
		return problem{400, "请选择有效的页面默认权限"}
	}
	if (legacy || change.DefaultRole == "") && !change.Restricted && len(change.Grants) > 0 {
		return problem{400, "继承权限时不能设置页面授权"}
	}
	// Clients using the original endpoint shape update the grant rows only.
	defaultRole := change.DefaultRole
	if defaultRole == "" {
		if err := tx.QueryRow("SELECT coalesce((SELECT role FROM page_default_permissions WHERE page_id=?),'inherit')", id).Scan(&defaultRole); err != nil {
			return err
		}
	}
	seen := map[[2]int64]bool{}
	for _, grant := range change.Grants {
		key := [2]int64{grant.User, grant.Group}
		if grant.User < 0 || grant.Group < 0 || (grant.User == 0) == (grant.Group == 0) || !validPageRole(grant.Role) || seen[key] {
			return problem{400, "页面授权无效或重复"}
		}
		seen[key] = true
		var exists bool
		if grant.Group != 0 {
			err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM groups WHERE id=?)", grant.Group).Scan(&exists)
		} else if legacy || change.DefaultRole == "" {
			err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE id=?)", grant.User).Scan(&exists)
		} else {
			err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM space_memberships m WHERE m.space_id=? AND m.user_id=?
			 AND NOT EXISTS(SELECT 1 FROM suspended_users s WHERE s.user_id=m.user_id)) OR
			 EXISTS(SELECT 1 FROM page_user_grants WHERE page_id=? AND user_id=? AND role=?)`,
				space, grant.User, id, grant.User, grant.Role).Scan(&exists)
		}
		if err != nil {
			return err
		}
		if !exists {
			return problem{400, "授权对象不存在或不属于此空间"}
		}
	}
	if _, err := tx.Exec("DELETE FROM page_restrictions WHERE page_id=?", id); err != nil {
		return err
	}
	if defaultRole == "inherit" && len(change.Grants) == 0 {
		return nil
	}
	if _, err := tx.Exec("INSERT INTO page_restrictions VALUES(?)", id); err != nil {
		return err
	}
	if defaultRole != "inherit" {
		if _, err := tx.Exec("INSERT INTO page_default_permissions VALUES(?,?)", id, defaultRole); err != nil {
			return err
		}
	}
	for _, grant := range change.Grants {
		if grant.Group != 0 {
			_, err = tx.Exec("INSERT INTO page_group_grants VALUES(?,?,?)", id, grant.Group, grant.Role)
		} else {
			_, err = tx.Exec("INSERT INTO page_user_grants VALUES(?,?,?)", id, grant.User, grant.Role)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readPagePermissions(q reader, u User, id, space, parent int64) (pagePermissionDetails, error) {
	result := pagePermissionDetails{
		pagePermissions: pagePermissions{Grants: []pageGrant{}},
		Model:           "inherited", InheritedGrants: []inheritedPageGrant{},
	}
	legacy, err := spacePermissionLegacy(q, space)
	if err != nil {
		return result, err
	}
	if legacy {
		result.Model = "legacy"
	}
	err = q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_restrictions WHERE page_id=?),
	 coalesce((SELECT role FROM page_default_permissions WHERE page_id=?),'inherit')`, id, id).Scan(&result.Restricted, &result.DefaultRole)
	if err != nil {
		return result, err
	}
	result.Inherited, err = pageRestricted(q, parent)
	if err != nil {
		return result, err
	}
	result.InheritedDefault, err = readInheritedDefault(q, space, parent)
	if err != nil {
		return result, err
	}
	if err := readGrantRows(q, id, legacy, &result); err != nil {
		return result, err
	}
	result.Users, result.Groups, err = readPermissionPrincipals(q, u, id, space, legacy)
	return result, err
}

func readInheritedDefault(q reader, space, parent int64) (permissionSource, error) {
	var source permissionSource
	err := q.QueryRow(pageAncestors+`, defaults(role,id,title,kind,depth) AS (
	 SELECT d.role,p.id,p.title,'page',a.depth FROM ancestors a JOIN page_default_permissions d ON d.page_id=a.id JOIN pages p ON p.id=a.id
	 UNION ALL SELECT `+spaceRoleSQL+`,id,name,'space',9223372036854775807 FROM spaces WHERE id=?
	) SELECT role,id,title,kind FROM defaults ORDER BY depth LIMIT 1`, parent, space).
		Scan(&source.Role, &source.SourceID, &source.SourceTitle, &source.SourceType)
	return source, err
}

func readGrantRows(q reader, page int64, legacy bool, result *pagePermissionDetails) error {
	rows, err := q.Query(pageAncestors+`, entries(user_id,group_id,role,page_id,depth) AS (
	 SELECT g.user_id,0,g.role,a.id,a.depth FROM ancestors a JOIN page_user_grants g ON g.page_id=a.id
	 UNION ALL SELECT 0,g.group_id,g.role,a.id,a.depth FROM ancestors a JOIN page_group_grants g ON g.page_id=a.id
	), ranked AS (
	 SELECT *,row_number() OVER (PARTITION BY user_id,group_id,(depth=0) ORDER BY depth) AS nearest FROM entries
	) SELECT user_id,group_id,role,page_id,p.title,depth FROM ranked JOIN pages p ON p.id=page_id
	 WHERE nearest=1 AND (depth=0 OR NOT ?) ORDER BY depth=0 DESC,group_id,user_id`, page, legacy)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var grant inheritedPageGrant
		var depth int
		if err := rows.Scan(&grant.User, &grant.Group, &grant.Role, &grant.SourceID, &grant.SourceTitle, &depth); err != nil {
			return err
		}
		if depth == 0 {
			result.Grants = append(result.Grants, grant.pageGrant)
		} else {
			result.InheritedGrants = append(result.InheritedGrants, grant)
		}
	}
	return rows.Err()
}

func readPermissionPrincipals(q reader, u User, page, space int64, legacy bool) ([]permissionPrincipal, []permissionPrincipal, error) {
	users := []permissionPrincipal{}
	groups := []permissionPrincipal{}
	rows, err := q.Query(pageAncestors+`, candidates AS (
	 SELECT u.id,u.name,CASE WHEN ? THEN u.email ELSE '' END AS email,
	  m.user_id IS NOT NULL AND s.user_id IS NULL AS eligible
	 FROM users u LEFT JOIN space_memberships m ON m.space_id=? AND m.user_id=u.id
	 LEFT JOIN suspended_users s ON s.user_id=u.id
	) SELECT id,name,email,eligible FROM candidates c WHERE ? OR eligible OR EXISTS(
	 SELECT 1 FROM page_user_grants g JOIN ancestors a ON a.id=g.page_id WHERE g.user_id=c.id
	) ORDER BY name,id`, page, u.Admin, space, legacy)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var user permissionPrincipal
		var eligible bool
		if err := rows.Scan(&user.ID, &user.Name, &user.Email, &eligible); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if !legacy {
			user.Eligible = &eligible
		}
		users = append(users, user)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = q.Query(`SELECT g.id,g.name,(
	 SELECT count(*) FROM group_users gu JOIN space_memberships m ON m.space_id=? AND m.user_id=gu.user_id
	 WHERE gu.group_id=g.id AND NOT EXISTS(SELECT 1 FROM suspended_users s WHERE s.user_id=gu.user_id)
	) FROM groups g ORDER BY g.name,g.id`, space)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var group permissionPrincipal
		var memberCount int
		if err := rows.Scan(&group.ID, &group.Name, &memberCount); err != nil {
			return nil, nil, err
		}
		group.MemberCount = &memberCount
		groups = append(groups, group)
	}
	return users, groups, rows.Err()
}

func subtreeRestricted(q reader, id int64) (bool, error) {
	var restricted bool
	err := q.QueryRow(subtree+"SELECT EXISTS(SELECT 1 FROM tree JOIN page_restrictions ON page_id=id)", id).Scan(&restricted)
	return restricted, err
}

func checkSubtreeRights(q reader, u User, id int64, edit bool) error {
	rows, err := q.Query(subtree+"SELECT pages.id,space_id FROM pages JOIN tree USING(id)", id)
	if err != nil {
		return err
	}
	var pages [][2]int64
	for rows.Next() {
		var page [2]int64
		if err := rows.Scan(&page[0], &page[1]); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, page)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pages {
		if view, writable := pageRights(q, u, p[0], p[1]); !view || edit && !writable {
			return sql.ErrNoRows
		}
	}
	return nil
}
