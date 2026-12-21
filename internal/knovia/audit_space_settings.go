package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// This snapshot stays in the transaction. The summary compares names and
// descriptions but never includes either string in an audit event.
type spaceAuditSettings struct {
	name, role, visibility, introduction string
	sharing                              bool
	ops                                  abilities
}

func readSpaceAuditSettings(tx *sql.Tx, space int64, c spaceSettingsChange) (out spaceAuditSettings, err error) {
	switch c.Action {
	case "space":
		err = tx.QueryRow("SELECT name, default_role FROM spaces WHERE id=?", space).Scan(&out.name, &out.role)
	case "profile":
		err = tx.QueryRow("SELECT visibility,introduction,sharing FROM space_profiles WHERE space_id=?", space).Scan(&out.visibility, &out.introduction, &out.sharing)
	case "set", "deleteSet":
		if c.Set != 0 {
			var raw string
			if err = tx.QueryRow("SELECT name,description,abilities FROM permission_sets WHERE space_id=? AND id=?", space, c.Set).Scan(&out.name, &out.introduction, &raw); err == nil {
				err = json.Unmarshal([]byte(raw), &out.ops)
			}
		}
	}
	return
}

func (old spaceAuditSettings) record(tx *sql.Tx, actor, space int64, c spaceSettingsChange) error {
	kind, id, action := "space", space, "space.settings"
	var fields []string
	switch c.Action {
	case "set", "deleteSet":
		kind, id, action = "permissionSet", c.Set, "permissionSet.update"
		if c.Action == "deleteSet" {
			return recordOperation(tx, actor, space, id, kind, "permissionSet.delete", "abilities,bindings")
		}
		if id == 0 {
			action = "permissionSet.create"
			if err := tx.QueryRow("SELECT id FROM permission_sets WHERE space_id=? AND name=?", space, strings.TrimSpace(c.Name)).Scan(&c.Set); err != nil {
				return err
			}
			id = c.Set
		}
	case "profile":
		action = "space.profile"
	case "space":
	default:
		return nil
	}
	next, err := readSpaceAuditSettings(tx, space, c)
	if err != nil {
		return err
	}
	if old.name != next.name {
		fields = append(fields, "name")
	}
	if old.introduction != next.introduction {
		field := "introduction"
		if kind == "permissionSet" {
			field = "description"
		}
		fields = append(fields, field)
	}
	if old.role != next.role {
		fields = append(fields, "defaultRole:"+old.role+"->"+next.role)
	}
	if old.visibility != next.visibility {
		fields = append(fields, "visibility:"+old.visibility+"->"+next.visibility)
	}
	if old.sharing != next.sharing {
		fields = append(fields, fmt.Sprintf("sharing:%t->%t", old.sharing, next.sharing))
	}
	for _, op := range editAbilities {
		if old.ops.Has(op) != next.ops.Has(op) {
			fields = append(fields, fmt.Sprintf("%s:%t->%t", op, old.ops.Has(op), next.ops.Has(op)))
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return recordOperation(tx, actor, space, id, kind, action, strings.Join(fields, ","))
}
