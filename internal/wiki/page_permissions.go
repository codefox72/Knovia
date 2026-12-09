package wiki

import (
	"database/sql"
	"net/http"
)

const pageAncestors = `WITH RECURSIVE ancestors(id,parent_id,depth) AS (
 SELECT id,parent_id,0 FROM pages WHERE id=?
 UNION ALL SELECT p.id,p.parent_id,a.depth+1 FROM pages p JOIN ancestors a ON p.id=a.parent_id
) `

func pageRestricted(q reader, id int64) (bool, error) {
	var restricted bool
	err := q.QueryRow(pageAncestors+`SELECT EXISTS(SELECT 1 FROM ancestors JOIN page_restrictions ON page_id=id)`, id).Scan(&restricted)
	return restricted, err
}

func pageRights(q reader, u User, page, space int64) (view, edit bool) {
	if canManagePagePermissions(q, u, space) {
		return true, true
	}
	if u.ID == 0 {
		return false, false
	}
	var role int
	err := q.QueryRow(pageAncestors+`, grants(depth,role) AS (
  SELECT a.depth,g.role FROM ancestors a JOIN page_user_grants g ON g.page_id=a.id WHERE g.user_id=?
  UNION ALL
  SELECT a.depth,g.role FROM ancestors a JOIN page_group_grants g ON g.page_id=a.id
   JOIN group_users gu ON gu.group_id=g.group_id WHERE gu.user_id=?
 ) SELECT coalesce((SELECT max(CASE role WHEN 'edit' THEN 2 WHEN 'view' THEN 1 ELSE 0 END)
  FROM grants GROUP BY depth ORDER BY depth LIMIT 1),
  (SELECT CASE open WHEN 1 THEN 2 WHEN 2 THEN 1 ELSE 0 END FROM spaces WHERE id=?),0)`, page, u.ID, u.ID, space).Scan(&role)
	return err == nil && role > 0, err == nil && role == 2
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
			if p.Parent != 0 {
				if parentView, _ := pageRights(q, u, p.Parent, p.Space); !parentView {
					p.Parent = 0
					p.OriginalPath = ""
				}
			}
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
	Restricted bool        `json:"restricted"`
	Inherited  bool        `json:"inherited"`
	Grants     []pageGrant `json:"grants"`
}

func (s *Server) pagePermissions(w http.ResponseWriter, r *http.Request, u User) error {
	if r.Method == http.MethodPut {
		s.documentWrites.Lock()
		defer s.documentWrites.Unlock()
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := pageID(r)
	var space, parent int64
	if err := tx.QueryRow("SELECT space_id,coalesce(parent_id,0) FROM pages WHERE id=? AND deleted=0", id).Scan(&space, &parent); err != nil {
		return err
	}
	if !canManagePagePermissions(tx, u, space) {
		return sql.ErrNoRows
	}
	if r.Method == http.MethodPut {
		var change pagePermissions
		if err := read(w, r, &change); err != nil {
			return err
		}
		if !change.Restricted && len(change.Grants) != 0 {
			return problem{400, "继承权限时不能设置页面授权"}
		}
		if _, err := tx.Exec("DELETE FROM page_restrictions WHERE page_id=?", id); err != nil {
			return err
		}
		if change.Restricted && len(change.Grants) > 0 {
			if _, err := tx.Exec("INSERT INTO page_restrictions VALUES(?)", id); err != nil {
				return err
			}
			seen := map[[2]int64]bool{}
			for _, g := range change.Grants {
				key := [2]int64{g.User, g.Group}
				if g.User < 0 || g.Group < 0 || (g.User == 0) == (g.Group == 0) || (g.Role != "view" && g.Role != "edit" && g.Role != "none") || seen[key] {
					return problem{400, "页面授权无效或重复"}
				}
				seen[key] = true
				var exists bool
				query, subject := "SELECT EXISTS(SELECT 1 FROM users WHERE id=?)", g.User
				insert := "INSERT INTO page_user_grants VALUES(?,?,?)"
				if g.Group != 0 {
					query, subject = "SELECT EXISTS(SELECT 1 FROM groups WHERE id=?)", g.Group
					insert = "INSERT INTO page_group_grants VALUES(?,?,?)"
				}
				if err := tx.QueryRow(query, subject).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return problem{400, "授权对象不存在"}
				}
				if _, err := tx.Exec(insert, id, subject, g.Role); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(subtree+"UPDATE pages SET public=0,descendants=0,indexable=0 WHERE id IN (SELECT id FROM tree)", id); err != nil {
				return err
			}
		}
	}
	result := pagePermissions{Grants: []pageGrant{}}
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM page_restrictions WHERE page_id=?)", id).Scan(&result.Restricted); err != nil {
		return err
	}
	result.Inherited, err = pageRestricted(tx, parent)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT user_id,0,role FROM page_user_grants WHERE page_id=?
 UNION ALL SELECT 0,group_id,role FROM page_group_grants WHERE page_id=? ORDER BY 2,1`, id, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g pageGrant
		if err := rows.Scan(&g.User, &g.Group, &g.Role); err != nil {
			rows.Close()
			return err
		}
		result.Grants = append(result.Grants, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type principal struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email,omitempty"`
	}
	choices := func(query string) ([]principal, error) {
		rows, err := tx.Query(query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		result := []principal{}
		for rows.Next() {
			var p principal
			if err := rows.Scan(&p.ID, &p.Name, &p.Email); err != nil {
				return nil, err
			}
			result = append(result, p)
		}
		return result, rows.Err()
	}
	userQuery := "SELECT id,name,'' FROM users ORDER BY name,id"
	if u.Admin {
		userQuery = "SELECT id,name,email FROM users ORDER BY name,id"
	}
	users, err := choices(userQuery)
	if err != nil {
		return err
	}
	groups, err := choices("SELECT id,name,'' FROM groups ORDER BY name,id")
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, 200, struct {
		pagePermissions
		Users  []principal `json:"users"`
		Groups []principal `json:"groups"`
	}{result, users, groups})
	return nil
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
