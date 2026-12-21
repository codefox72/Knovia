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

type archiveDependencies struct {
	Archived int `json:"archived"`
	Versions int `json:"versions"`
	Retained int `json:"retained"`
	Shares   int `json:"shares"`
}

// Count only archived pages in the actual deletion scope. Bind this scope
// to the complete page set, including any live descendants and new trash.
func archivePurgeScope(tx *sql.Tx, space, root, user int64, trash bool) (archiveDependencies, string, error) {
	var out archiveDependencies
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	enc := json.NewEncoder(mac)
	if err := enc.Encode([]any{"archive.purge", space, root, user, trash}); err != nil {
		return out, "", err
	}
	rows, err := tx.Query(subtree+`SELECT p.id,p.epoch,coalesce(a.batch_id,''),coalesce(h.id,0),`+manualHistoryHold+`,
 (SELECT count(*) FROM external_shares WHERE page_id=p.id),
 (SELECT count(*) FROM fixed_share_pages WHERE page_id=p.id)
 FROM pages p LEFT JOIN page_archives a ON a.page_id=p.id
 LEFT JOIN history h ON h.page_id=a.page_id
 WHERE p.space_id=?2 AND p.deleted=?3 AND (?1=0 OR p.id IN (SELECT id FROM tree)) ORDER BY p.id,h.id`, root, space, trash)
	if err != nil {
		return out, "", err
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		var id, epoch, history int64
		var batch string
		var held bool
		var links, fixed int
		if err = rows.Scan(&id, &epoch, &batch, &history, &held, &links, &fixed); err != nil {
			return out, "", err
		}
		if err = enc.Encode([]any{id, epoch, batch, history, held, links, fixed}); err != nil {
			return out, "", err
		}
		if batch == "" {
			continue
		}
		if id != last {
			out.Archived++
			out.Shares += links + fixed
			last = id
		}
		if history != 0 {
			out.Versions++
		}
		if held {
			out.Retained++
		}
	}
	if err = rows.Err(); err != nil {
		return out, "", err
	}
	return out, hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *Server) previewTrash(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	q := r.URL.Query()
	root := parseID(q.Get("pageId"))
	if space <= 0 || parseID(q.Get("userId")) != u.ID || q.Has("pageId") && root <= 0 {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	if root != 0 {
		var id int64
		if err = tx.QueryRow("SELECT id FROM pages WHERE id=? AND space_id=? AND deleted=1", root, space).Scan(&id); err != nil {
			return err
		}
	}
	impact, preview, err := archivePurgeScope(tx, space, root, u.ID, true)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, u, space); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	write(w, 200, struct {
		archiveDependencies
		Preview string `json:"preview"`
	}{impact, preview})
	return nil
}

func auditArchivePurge(tx *sql.Tx, actor, space, root int64) error {
	kind := "page"
	if root == 0 {
		kind, root = "space", space
	}
	return recordWebAudit(tx, actor, space, root, kind, "page.archive.purge", "archive", rand.Text())
}
