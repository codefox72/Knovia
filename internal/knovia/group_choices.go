package knovia

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

// Small sites receive all options in one response. Larger directories use
// a stable ID cursor. A lookup for "#123" also matches the exact record ID.
func groupChoices(tx *sql.Tx, space int64, query string, after int64, initial bool) ([]map[string]any, int64, error) {
	const batch = 50
	maxRows := batch
	if initial {
		maxRows = 100
	}
	criteria := "id>?1 AND (?2='' OR '#'||id=?2 OR instr(lower("
	args := []any{after, query, maxRows + 1}
	statement := "SELECT id,name FROM active_spaces WHERE " + criteria + "name),lower(?2))) ORDER BY id LIMIT ?3"
	if space != 0 {
		statement = "SELECT id,title FROM pages WHERE space_id=?4 AND deleted=0 AND " + criteria + "title),lower(?2))) ORDER BY id LIMIT ?3"
		args = append(args, space)
	}
	data, err := readSettings(tx, map[string]settingsQuery{"rows": {statement, args}})
	if err != nil {
		return nil, 0, err
	}
	rows := data["rows"]
	if len(rows) > maxRows {
		return rows[:batch], rows[batch-1]["id"].(int64), nil
	}
	return rows, 0, nil
}

func (s *Server) groupPicker(w http.ResponseWriter, r *http.Request, user User, tx *sql.Tx, space int64) error {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("query"))
	var after int64
	var err error
	if q.Has("after") {
		after, err = strconv.ParseInt(q.Get("after"), 10, 64)
	}
	if err != nil || after < 0 || len(query) > 512 {
		return problem{400, "请求格式无效"}
	}
	rows, next, err := groupChoices(tx, space, query, after, false)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, user, space); err != nil {
		return err
	}
	write(w, 200, map[string]any{"rows": rows, "next": next})
	return nil
}
