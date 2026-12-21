package knovia

import (
	"encoding/json"
	"slices"
)

// Each boundary stores only explicit overrides. Principal zero is the
// boundary default. The zero boundary holds the space default.
type handoverRules map[int64]map[int64]bool

func (rules handoverRules) canEdit(user int64, path []int64) bool {
	for _, id := range path {
		if edit, ok := rules[id][user]; ok {
			return edit
		}
		if edit, ok := rules[id][0]; ok {
			return edit
		}
	}
	return rules[0][0]
}

// Rank the sparse grants once, rather than resolving a recursive permission
// query for every member/page pair. As in choosePagePermissionFor, direct
// grants take precedence and tied custom group roles combine their abilities.
func handoverPermissions(q reader, space int64, boundaries []int64) (handoverRules, error) {
	data, err := json.Marshal(boundaries)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(`WITH boundaries(id) AS (SELECT value FROM json_each(?1)),
 entries(page,uid,kind,role) AS (
 SELECT 0,0,0,default_role FROM spaces WHERE id=?2
 UNION ALL SELECT page_id,0,0,role FROM boundaries JOIN page_default_permissions ON page_id=id
 UNION ALL SELECT page_id,user_id,0,role FROM boundaries JOIN page_user_grants ON page_id=id
 UNION ALL SELECT page_id,gu.user_id,1,g.role FROM boundaries JOIN page_group_grants g ON g.page_id=id
 JOIN group_users gu USING(group_id) JOIN space_memberships m ON m.user_id=gu.user_id AND m.space_id=?2
 ), ranked AS (
 SELECT *,dense_rank() OVER (PARTITION BY page,uid ORDER BY kind,`+permissionRoleStrength+` DESC) AS priority FROM entries
 )
 SELECT page,uid,max(role='edit' OR (role GLOB 'set:[0-9]*' AND EXISTS(
 SELECT 1 FROM permission_sets s,json_each(s.abilities) a
 WHERE s.id=cast(substr(role,5) AS INTEGER) AND s.space_id=?2 AND a.value='edit')))
 FROM ranked WHERE priority=1 GROUP BY page,uid`, string(data), space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := handoverRules{}
	for rows.Next() {
		var page, uid int64
		var edit bool
		if err = rows.Scan(&page, &uid, &edit); err != nil {
			return nil, err
		}
		if rules[page] == nil {
			rules[page] = map[int64]bool{}
		}
		rules[page][uid] = edit
	}
	return rules, rows.Err()
}

// Management scope has already been checked in this read transaction, so the
// space is live and not frozen. Only distinct restricted paths need checking.
func eligibleHandoverOwners(q reader, space int64, ids []int64) ([]reviewPerson, error) {
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(`SELECT coalesce(o.owner_id,0),o.page_id IS NULL,
 (WITH RECURSIVE ancestors(id,parent_id,depth) AS (
 SELECT p.id,p.parent_id,0`+followPageAncestors+`SELECT json_group_array(id ORDER BY depth)
 FROM ancestors JOIN page_restrictions ON page_id=id)
 FROM pages p LEFT JOIN page_owners o ON o.page_id=p.id AND o.enabled=1
 WHERE p.id IN (SELECT value FROM json_each(?)) AND p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives)`, string(data), space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[int64]bool{}
	paths := map[string][]int64{}
	var boundaries []int64
	missing := false
	count := 0
	for rows.Next() {
		var owner int64
		var key string
		var unowned bool
		if err = rows.Scan(&owner, &unowned, &key); err != nil {
			return nil, err
		}
		count++
		missing = missing || unowned
		owners[owner] = true
		if _, ok := paths[key]; ok {
			continue
		}
		var path []int64
		if err = json.Unmarshal([]byte(key), &path); err != nil {
			return nil, err
		}
		paths[key] = path
		boundaries = append(boundaries, path...)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if count != len(ids) {
		return nil, handoverConflict
	}
	if missing {
		return nil, problem{409, "部分页面未启用复核。设置负责人或取消勾选后，请重新预览。"}
	}
	slices.Sort(boundaries)
	rules, err := handoverPermissions(q, space, slices.Compact(boundaries))
	if err != nil {
		return nil, err
	}
	members, err := q.Query(`SELECT u.id,u.name,EXISTS(SELECT 1 FROM active_managers WHERE space_id=m.space_id AND user_id=m.user_id)
 FROM space_memberships m JOIN users u ON u.id=m.user_id
 WHERE m.space_id=? AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=m.user_id)
 AND NOT EXISTS(SELECT 1 FROM space_bans WHERE space_id=m.space_id AND user_id=m.user_id)
 ORDER BY u.name,u.id`, space)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	people := []reviewPerson{}
	for members.Next() {
		var person reviewPerson
		var manager bool
		if err = members.Scan(&person.ID, &person.Name, &manager); err != nil {
			return nil, err
		}
		if owners[person.ID] {
			continue
		}
		eligible := true
		if !manager {
			for _, path := range paths {
				if !rules.canEdit(person.ID, path) {
					eligible = false
					break
				}
			}
		}
		if eligible {
			people = append(people, person)
		}
	}
	return people, members.Err()
}
