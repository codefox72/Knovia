package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"net/http"
)

const restoreBranch = `WITH RECURSIVE tree(id) AS (SELECT page_id FROM trash_batches WHERE page_id=? UNION ALL SELECT b.page_id FROM trash_batches b JOIN pages p ON p.id=b.page_id JOIN tree ON p.parent_id=tree.id JOIN trash_batches a ON a.page_id=tree.id WHERE a.root=b.root) `

func trashMetadata(q reader, p *Page) error {
	return q.QueryRow(`SELECT coalesce(d.name,''),coalesce(t.created,0),coalesce(t.root,p.id),coalesce(c.name,''),
 EXISTS(SELECT 1 FROM suspended_users WHERE user_id=t.actor),EXISTS(SELECT 1 FROM suspended_users WHERE user_id=pc.creator_id),
 EXISTS(SELECT 1 FROM archive_restore_locations WHERE page_id=p.id)
 FROM pages p LEFT JOIN trash_batches t ON t.page_id=p.id LEFT JOIN users d ON d.id=t.actor
 LEFT JOIN page_creation pc ON pc.page_id=p.id LEFT JOIN users c ON c.id=pc.creator_id
 WHERE p.id=? AND p.deleted=1`, p.ID).Scan(&p.DeletedBy, &p.DeletedAt, &p.TrashRoot, &p.Creator, &p.DeletedBySuspended, &p.CreatorSuspended, &p.RequiresRestoreDestination)
}

func recordTrashPaths(tx *sql.Tx, page int64, deleted bool) error {
	if !deleted {
		var expired bool
		if err := tx.QueryRow(restoreBranch+"SELECT EXISTS(SELECT 1 FROM page_trash WHERE page_id IN (SELECT id FROM tree) AND expires_at<=unixepoch())", page).Scan(&expired); err != nil {
			return err
		}
		if expired {
			return problem{409, "页面或子页面已过保留期，请在自动清理后重试"}
		}
		_, err := tx.Exec(restoreBranch+"DELETE FROM trash_paths WHERE page_id IN (SELECT id FROM tree)", page)
		return err
	}
	if err := revokeSubtreeShares(tx, page); err != nil {
		return err
	}
	_, err := tx.Exec(`WITH RECURSIVE
		ancestors(id,parent_id,space_id,path) AS (
			SELECT id,parent_id,space_id,title FROM pages WHERE id=?
			UNION ALL SELECT p.id,p.parent_id,p.space_id,p.title || ' / ' || a.path
			FROM pages p JOIN ancestors a ON p.id=a.parent_id
		),
		paths(id,path) AS (
			SELECT ?,s.name || ' / ' || a.path FROM ancestors a JOIN spaces s ON s.id=a.space_id
			WHERE a.parent_id IS NULL
			UNION ALL SELECT p.id,paths.path || ' / ' || p.title FROM paths JOIN pages p ON p.parent_id=paths.id
		)
		INSERT OR IGNORE INTO trash_paths SELECT id,path FROM paths`, page, page)
	return err
}

func checkPageRemoval(tx *sql.Tx, u User, p Page) error {
	// Space managers may remove mixed-author branches. Other members must
	// have creation rights and be the original creator on every live page.
	if err := checkBranch(tx, u, p.ID, "create", true); err != nil {
		return err
	}
	var reviewing bool
	if err := tx.QueryRow(subtree+`SELECT EXISTS(SELECT 1 FROM page_review_drafts d JOIN pages p ON p.id=d.page_id
 WHERE d.page_id IN (SELECT id FROM tree) AND d.state<>'published' AND d.abandoned_at IS NULL AND p.deleted=0)`, p.ID).Scan(&reviewing); err != nil {
		return err
	}
	if reviewing {
		return problem{409, "此分支有未结束的审阅，暂时无法移除"}
	}
	return nil
}

func (s *Server) purgePage(w http.ResponseWriter, r *http.Request, u User) error {
	return s.purgeTrash(w, r, u, false)
}

func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request, u User) error {
	return s.purgeTrash(w, r, u, true)
}

func (s *Server) purgeTrash(w http.ResponseWriter, r *http.Request, u User, all bool) error {
	var confirm string
	if all {
		if !canManagePagePermissions(s.db, u, pageID(r)) {
			return sql.ErrNoRows
		}
		var e error
		confirm, e = s.confirmDestruction(w, r, u)
		if e != nil {
			return e
		}
	}
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}

	id := pageID(r)
	space, root := id, int64(0)
	prefix := ""
	filter := "space_id=? AND deleted=1"
	if all {
		if !canManagePagePermissions(tx, u, id) {
			return sql.ErrNoRows
		}
		if err := tx.QueryRow("SELECT id FROM spaces WHERE id=? AND name=?", id, confirm).Scan(&id); err != nil {
			return err
		}
	} else {
		page, err := s.access(tx, u, id, true)
		if err != nil {
			return err
		}
		if !page.Deleted {
			return problem{409, "请先移入回收站"}
		}
		space, root = page.Space, id
		prefix = subtree
		filter = "id IN (SELECT id FROM tree) AND deleted=1"
	}
	impact, expected, err := archivePurgeScope(tx, space, root, u.ID, true)
	if err != nil {
		return err
	}
	if preview := r.URL.Query().Get("preview"); (impact.Archived != 0 || preview != "") && !hmac.Equal([]byte(preview), []byte(expected)) {
		return problem{409, "页面或子页面已变化，请重新确认删除范围"}
	}
	if impact.Archived != 0 {
		if err = auditArchivePurge(tx, u.ID, space, root); err != nil {
			return err
		}
	}
	if err = purgePages(tx, prefix, filter, id, &u); err != nil {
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

// Automatic expiry has no actor. Manual purges require management rights for every page.
func purgePages(tx *sql.Tx, prefix, filter string, id int64, actor *User) error {
	rows, err := tx.Query(prefix+"SELECT id,space_id FROM pages WHERE "+filter, id)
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
	actorID := int64(0)
	if actor != nil {
		actorID = actor.ID
	}
	request := rand.Text()
	for _, page := range pages {
		if actor != nil {
			if !canManagePagePermissions(tx, *actor, page[1]) {
				return sql.ErrNoRows
			}
		}
		if err = recordOperationSource(tx, actorID, page[1], page[0], "page", "page.purge", "deleted", request); err != nil {
			return err
		}
		limited, err := pageRestricted(tx, page[0])
		if err != nil {
			return err
		}
		if limited {
			if _, err := tx.Exec("INSERT INTO detached_files SELECT id,name,mime FROM files WHERE page_id=?", page[0]); err != nil {
				return err
			}
		}
	}
	for _, statement := range []string{
		"INSERT INTO retained_files(id,space_id,name,mime) SELECT f.id,p.space_id,f.name,f.mime FROM files f JOIN pages p ON p.id=f.page_id WHERE p.id IN (SELECT id FROM pages WHERE " + filter + ") AND f.id NOT IN (SELECT id FROM detached_files)",
		"INSERT INTO deleted_space_files(kind,id) SELECT 'document',id FROM pages WHERE " + filter,
		"DELETE FROM pages WHERE " + filter,
	} {
		if _, err = tx.Exec(prefix+statement, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) enqueueUnusedFiles(tx *sql.Tx) error {
	unused, err := s.dropUnreferencedFiles(tx)
	if err != nil {
		return err
	}
	for _, file := range unused {
		if _, err = tx.Exec("INSERT INTO deleted_space_files(kind,id) VALUES('upload',?)", file); err != nil {
			return err
		}
	}
	return nil
}
