package knovia

import (
	"database/sql"
	"net/http"
)

func recordTrashPaths(tx *sql.Tx, page int64, deleted bool) error {
	if !deleted {
		var expired bool
		if err := tx.QueryRow(subtree+"SELECT EXISTS(SELECT 1 FROM page_trash WHERE page_id IN (SELECT id FROM tree) AND expires_at<=unixepoch())", page).Scan(&expired); err != nil {
			return err
		}
		if expired {
			return problem{409, "页面或子页面已过保留期，请在自动清理后重试"}
		}
		_, err := tx.Exec(subtree+"DELETE FROM trash_paths WHERE page_id IN (SELECT id FROM tree)", page)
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

func (s *Server) purgePage(w http.ResponseWriter, r *http.Request, u User) error {
	return s.purgeTrash(w, r, u, false)
}

func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request, u User) error {
	return s.purgeTrash(w, r, u, true)
}

func (s *Server) purgeTrash(w http.ResponseWriter, r *http.Request, u User, all bool) error {
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	id := pageID(r)
	prefix := ""
	filter := "space_id=? AND deleted=1"
	if all {
		if !can(tx, u, id, true) {
			return sql.ErrNoRows
		}
		if err := tx.QueryRow("SELECT id FROM spaces WHERE id=?", id).Scan(&id); err != nil {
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
		prefix = subtree
		filter = "id IN (SELECT id FROM tree) AND deleted=1"
	}
	if err = deleteTrashedPages(tx, prefix, filter, id, &u); err != nil {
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

// Automatic expiry has no actor. Manual purges require edit rights for every page.
func deleteTrashedPages(tx *sql.Tx, prefix, filter string, id int64, actor *User) error {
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
	for _, page := range pages {
		if actor != nil {
			if _, edit := pageRights(tx, *actor, page[0], page[1]); !edit {
				return sql.ErrNoRows
			}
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
