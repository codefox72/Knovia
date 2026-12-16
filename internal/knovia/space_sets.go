package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const setList = `SELECT id,name,description,abilities,
 (SELECT count(*) FROM spaces WHERE id=x.space_id AND default_role='set:'||x.id)+
 (SELECT count(*) FROM page_user_grants WHERE role='set:'||x.id)+
 (SELECT count(*) FROM page_group_grants WHERE role='set:'||x.id)+
 (SELECT count(*) FROM page_default_permissions WHERE role='set:'||x.id) AS refs
 FROM permission_sets x WHERE space_id=? ORDER BY name`

func updateSet(tx *sql.Tx, space int64, c spaceSettingsChange) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || len([]rune(c.Name)) > 64 || len([]rune(c.Description)) > 300 || slices.Contains([]string{"只读", "不可读", "可编辑", "Read only", "Can edit", "No access"}, c.Name) {
		return problem{400, "请选择有效的集合名称"}
	}
	ops := abilities{"read"}
	for _, op := range c.Abilities {
		if !editAbilities.Has(op) {
			return problem{400, "无效的操作"}
		}
		if !ops.Has(op) {
			ops = append(ops, op)
		}
	}
	if (ops.Has("upload") && !ops.Has("edit")) || (ops.Has("import") && !ops.Has("create")) || (ops.Has("restore") && (!ops.Has("edit") || !ops.Has("history") || !ops.Has("properties"))) {
		return problem{400, "请检查权限依赖"}
	}
	slices.Sort(ops)
	raw, _ := json.Marshal(ops)
	var conflict bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM permission_sets WHERE space_id=? AND name=? AND id<>?)", space, c.Name, c.Set).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return problem{409, "此名称已被使用"}
	}
	if c.Set == 0 {
		_, err := tx.Exec("INSERT INTO permission_sets(space_id,name,description,abilities) VALUES(?,?,?,?)", space, c.Name, c.Description, string(raw))
		return err
	}
	return tx.QueryRow("UPDATE permission_sets SET name=?,description=?,abilities=? WHERE id=? AND space_id=? RETURNING id", c.Name, c.Description, string(raw), c.Set, space).Scan(&c.Set)
}

// Delete bindings, never replace them with a preset. Re-evaluate descendants
// including trashed pages and release empty restriction markers.
func deleteSet(tx *sql.Tx, space, id int64) error {
	if err := tx.QueryRow("DELETE FROM permission_sets WHERE space_id=? AND id=? RETURNING id", space, id).Scan(&id); err != nil {
		return err
	}
	role := fmt.Sprintf("set:%d", id)
	for _, table := range []string{"page_user_grants", "page_group_grants", "page_default_permissions"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE role=? AND page_id IN (SELECT id FROM pages WHERE space_id=?)", role, space); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE spaces SET default_role='none' WHERE id=? AND default_role=?", space, role); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM page_restrictions WHERE page_id IN (SELECT id FROM pages WHERE space_id=?)
 AND page_id NOT IN (SELECT page_id FROM page_user_grants) AND page_id NOT IN (SELECT page_id FROM page_group_grants)
 AND page_id NOT IN (SELECT page_id FROM page_default_permissions)`, space)
	return err
}

func updateSpaceProfile(tx *sql.Tx, space int64, c spaceSettingsChange) error {
	if !validVisibility(c.Visibility) || len([]rune(c.Introduction)) > 300 {
		return problem{400, "无效的空间类型或介绍"}
	}
	if c.Visibility != "approval" {
		if _, err := tx.Exec(`INSERT INTO activity_alerts(user_id,space_id,title,kind,detail)
 SELECT r.user_id,r.space_id,s.name,'spaceUpdate',CASE WHEN ?='open' THEN '空间已开放，可自行加入' ELSE '空间已转为私有，申请已结束' END
 FROM space_requests r JOIN spaces s ON s.id=r.space_id WHERE r.space_id=? AND r.kind='apply'`, c.Visibility, space); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM space_requests WHERE space_id=? AND kind='apply'", space); err != nil {
			return err
		}
	}
	if !c.Sharing {
		if _, err := tx.Exec("DELETE FROM external_shares WHERE space_id=?", space); err != nil {
			return err
		}
	}
	_, err := tx.Exec("UPDATE space_profiles SET visibility=?,introduction=?,sharing=? WHERE space_id=?", c.Visibility, strings.TrimSpace(c.Introduction), c.Sharing, space)
	return err
}

func settingsImpact(tx *sql.Tx, actor User, space int64, c spaceSettingsChange) (permissionImpact, error) {
	c.Preview = ""
	return permissionImpactPreview(tx, actor, c.Action, permissionScope{Space: space}, c, func() error { return applySpaceSettings(tx, actor.ID, space, c) })
}

func settingsNeedsPreview(c spaceSettingsChange) bool {
	return c.Action == "deleteSet" || c.Action == "set" && c.Set != 0 || c.Action == "profile"
}
