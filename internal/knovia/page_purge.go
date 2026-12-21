package knovia

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

type pagePurgePreview struct {
	archiveDependencies
	FixedShares int    `json:"fixedShares,omitempty"`
	Title       string `json:"title"`
	Pages       int    `json:"pages"`
	Others      int    `json:"others"`
	Preview     string `json:"preview"`
}

// Only the current space manager who created the root can skip trash.
// The signed list prevents a confirmation from covering a different branch.
func (s *Server) pagePurgeScope(tx *sql.Tx, u User, id int64) (pagePurgePreview, error) {
	var scope pagePurgePreview
	p, err := s.live(tx, u, id, false)
	if err != nil {
		return scope, err
	}
	if !p.CanPurgeDirectly {
		return scope, sql.ErrNoRows
	}
	if err := checkPageRemoval(tx, u, p); err != nil {
		return scope, err
	}
	scope.Title = p.Title
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	encoder := json.NewEncoder(mac)
	if err := encoder.Encode([]any{"purge", u.ID, p.Space, id, p.Title}); err != nil {
		return scope, err
	}
	rows, err := tx.Query(subtree+`SELECT p.id,coalesce(p.parent_id,0),coalesce(c.creator_id,0),p.revision,p.epoch
 FROM tree t JOIN pages p ON p.id=t.id LEFT JOIN page_creation c ON c.page_id=p.id
 WHERE p.deleted=0 ORDER BY p.id`, id)
	if err != nil {
		return scope, err
	}
	defer rows.Close()
	for rows.Next() {
		var row [5]int64
		if err := rows.Scan(&row[0], &row[1], &row[2], &row[3], &row[4]); err != nil {
			return scope, err
		}
		if err := encoder.Encode(row); err != nil {
			return scope, err
		}
		scope.Pages++
		if row[2] != u.ID {
			scope.Others++
		}
	}
	if err := rows.Err(); err != nil {
		return scope, err
	}
	// Bind confirmation to the exact dependencies, including pending manifests.
	var dependencies string
	if err := tx.QueryRow(subtree+`SELECT count(DISTINCT f.share_id),
 json_group_array(json_array(f.share_id,f.history_id,m.prepared) ORDER BY f.share_id,f.history_id)
 FROM fixed_share_pages f JOIN fixed_shares m ON m.share_id=f.share_id
 JOIN external_shares x ON x.id=f.share_id JOIN tree t ON t.id=f.page_id
 WHERE x.expires_at=0 OR x.expires_at>unixepoch()`, id).Scan(&scope.FixedShares, &dependencies); err != nil {
		return scope, err
	}
	if err := encoder.Encode(dependencies); err != nil {
		return scope, err
	}
	impact, archiveState, err := archivePurgeScope(tx, p.Space, id, u.ID, false)
	if err != nil {
		return scope, err
	}
	scope.archiveDependencies = impact
	if err = encoder.Encode(archiveState); err != nil {
		return scope, err
	}
	scope.Preview = hex.EncodeToString(mac.Sum(nil))
	return scope, rows.Err()
}

func (s *Server) previewPagePurge(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	scope, err := s.pagePurgeScope(tx, u, pageID(r))
	if err != nil {
		return err
	}
	write(w, 200, scope)
	return nil
}

func (s *Server) purgeLivePage(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct{ Preview string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	id := pageID(r)
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	scope, err := s.pagePurgeScope(tx, u, id)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(in.Preview), []byte(scope.Preview)) {
		return problem{409, "页面或子页面已变化，请重新确认删除范围"}
	}
	// A branch previously trashed on its own keeps its deadline and original
	// path. A lost restricted ancestor must not broaden access on restore.
	if err = detachTrashedBranches(tx, id); err != nil {
		return err
	}
	if err = revokeSubtreeShares(tx, id); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO space_events(space_id,actor,subject,action) SELECT space_id,?,id,'purgePage' FROM pages WHERE id=?", u.ID, id); err != nil {
		return err
	}
	if scope.Archived > 0 {
		var space int64
		if err = tx.QueryRow("SELECT space_id FROM pages WHERE id=?", id).Scan(&space); err != nil {
			return err
		}
		if err = auditArchivePurge(tx, u.ID, space, id); err != nil {
			return err
		}
	}
	if err = purgePages(tx, subtree, "deleted=0 AND id IN (SELECT id FROM tree)", id, &u); err != nil {
		return err
	}
	if err = s.enqueueUnusedFiles(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.cleanupDeletedSpaceFiles()
	write(w, 200, nil)
	return nil
}

func detachTrashedBranches(tx *sql.Tx, root int64) error {
	rows, err := tx.Query(subtree+`SELECT c.id,p.id FROM pages c JOIN pages p ON c.parent_id=p.id
 WHERE c.deleted=1 AND p.deleted=0 AND p.id IN (SELECT id FROM tree)`, root)
	if err != nil {
		return err
	}
	defer rows.Close()
	var branches [][2]int64
	for rows.Next() {
		var pair [2]int64
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return err
		}
		branches = append(branches, pair)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, branch := range branches {
		child, parent := branch[0], branch[1]
		// A child can be restored separately from its trash batch. Mark
		// every such entry point when this detached tree contains an archive.
		if _, err := tx.Exec(subtree+`INSERT OR IGNORE INTO archive_restore_locations(page_id)
 SELECT page_id FROM trash_batches WHERE page_id IN (SELECT id FROM tree)
 AND EXISTS(SELECT 1 FROM page_archives WHERE page_id IN (SELECT id FROM tree))`, child); err != nil {
			return err
		}
		if pageHasRestrictions(tx, parent) {
			if _, err := tx.Exec("INSERT OR IGNORE INTO page_restrictions VALUES(?)", child); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR IGNORE INTO page_default_permissions VALUES(?,'none')", child); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("UPDATE pages SET parent_id=NULL WHERE id=?", child); err != nil {
			return err
		}
	}
	return nil
}
