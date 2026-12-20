package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
)

// Browsing history stays on the device. Resolve only the labels needed by the
// current account, without recording the lookup as another visit.
func (s *Server) resolveRecentPages(w http.ResponseWriter, r *http.Request, user User) error {
	var query struct {
		User int64   `json:"user"`
		IDs  []int64 `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := read(w, r, &query); err != nil {
		return err
	}
	if query.User != user.ID || len(query.IDs) > 50 {
		return problem{400, "请求格式无效"}
	}
	for _, id := range query.IDs {
		if id <= 0 {
			return problem{400, "请求格式无效"}
		}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	ids, err := json.Marshal(query.IDs)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(r.Context(), `SELECT p.id,p.title,p.space_id,s.name
		FROM (SELECT value AS id,min(key) AS pos FROM json_each(?) GROUP BY value) recent
		JOIN pages p ON p.id=recent.id AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives)
		JOIN spaces s ON s.id=p.space_id ORDER BY recent.pos`, string(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	type label struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Space     int64  `json:"space"`
		SpaceName string `json:"spaceName"`
	}
	result := []label{}
	for rows.Next() {
		var entry label
		if err := rows.Scan(&entry.ID, &entry.Title, &entry.Space, &entry.SpaceName); err != nil {
			return err
		}
		visible, _, err := checkedPageRights(tx, user, entry.ID, entry.Space)
		if err != nil {
			return err
		}
		if visible {
			result = append(result, entry)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}
