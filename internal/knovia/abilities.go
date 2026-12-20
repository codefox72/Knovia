package knovia

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Abilities are computed server-side. A custom set grants only the operations
// it lists, even if it includes body editing.
type abilities []string

func (a abilities) Has(key string) bool { return slices.Contains(a, key) }

var readAbilities = abilities{"read", "history", "download", "export"}
var editAbilities = abilities{"read", "history", "download", "export", "comment", "edit", "properties", "upload", "restore", "create", "move", "copy", "sort", "import", "share"}

func setID(role string) int64 {
	if !strings.HasPrefix(role, "set:") {
		return 0
	}
	id := parseID(role[4:])
	if id < 1 || "set:"+strconv.FormatInt(id, 10) != role {
		return 0
	}
	return id
}
func validSpaceRole(q reader, space int64, role string) bool {
	if validPageRole(role) {
		return true
	}
	var n int
	return q.QueryRow("SELECT 1 FROM permission_sets WHERE id=? AND space_id=?", setID(role), space).Scan(&n) == nil
}
func roleAbilities(q reader, space int64, role string) (abilities, error) {
	switch role {
	case "edit":
		return editAbilities, nil
	case "view":
		return readAbilities, nil
	case "none":
		return nil, nil
	}
	out := abilities{"read"}
	for _, key := range strings.Split(role, ",") {
		var raw string
		if err := q.QueryRow("SELECT abilities FROM permission_sets WHERE id=? AND space_id=?", setID(key), space).Scan(&raw); err != nil {
			return nil, err
		}
		var ops abilities
		if err := json.Unmarshal([]byte(raw), &ops); err != nil {
			return nil, err
		}
		for _, op := range ops {
			if !out.Has(op) {
				out = append(out, op)
			}
		}
	}
	return out, nil
}

func spaceHasManager(q reader, space int64) bool {
	var active bool
	return q.QueryRow("SELECT EXISTS(SELECT 1 FROM active_managers WHERE space_id=?)", space).Scan(&active) == nil && active
}

func memberAbilities(q reader, u User, page, space int64) (abilities, bool, error) {
	ops, manager, err := underlyingAbilities(q, u, page, space)
	if err != nil || page == 0 || !ops.Has("read") {
		return ops, manager, err
	}
	var archived bool
	if err = q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_archives WHERE page_id=?)", page).Scan(&archived); err != nil {
		return nil, false, err
	}
	return limitFrozenAbilities(ops, archived), manager, nil
}

// Eligibility and rule inheritance are independent of the archive status
// of the page on which the rule was defined.
func underlyingAbilities(q reader, u User, page, space int64) (abilities, bool, error) {
	base, manager, err := spaceAccess(q, u, space)
	if err != nil {
		return nil, false, err
	}
	if manager {
		return editAbilities, true, nil
	}
	role := base
	if page != 0 {
		role, err = effectivePageRole(q, u.ID, page, base)
	}
	if err != nil {
		return nil, false, err
	}
	ops, err := roleAbilities(q, space, role)
	if err != nil || !ops.Has("read") {
		return nil, false, err
	}
	var frozen bool
	if err = q.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM active_managers WHERE space_id=?)", space).Scan(&frozen); err != nil {
		return nil, false, err
	}
	return limitFrozenAbilities(ops, frozen), false, nil
}

func limitFrozenAbilities(ops abilities, frozen bool) abilities {
	if !frozen {
		return ops
	}
	return slices.DeleteFunc(slices.Clone(ops), func(k string) bool { return !readAbilities.Has(k) })
}
func allowed(q reader, u User, page, space int64, op string) bool {
	a, _, err := memberAbilities(q, u, page, space)
	return err == nil && a.Has(op)
}
func checkBranch(q reader, u User, root int64, op string, own bool) error {
	rows, err := q.Query(subtree+`SELECT p.id,p.space_id,coalesce(c.creator_id,0) FROM tree t JOIN pages p ON p.id=t.id LEFT JOIN page_creation c ON c.page_id=p.id WHERE p.deleted=0`, root)
	if err != nil {
		return err
	}
	var pages [][3]int64
	for rows.Next() {
		var p [3]int64
		if err = rows.Scan(&p[0], &p[1], &p[2]); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, p)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if len(pages) == 0 {
		return sql.ErrNoRows
	}
	for _, p := range pages {
		ops, manager, err := memberAbilities(q, u, p[0], p[1])
		if err != nil || (!ops.Has(op) && !(manager && own && op == "create")) || (own && !manager && p[2] != u.ID) {
			return sql.ErrNoRows
		}
	}
	return nil
}

func exportablePages(q reader, u User, pages []Page) []Page {
	return slices.DeleteFunc(pages, func(p Page) bool { return !allowed(q, u, p.ID, p.Space, "export") })
}
