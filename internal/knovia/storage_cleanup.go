package knovia

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const storageManifest = `
 SELECT 'document' AS kind,version AS oid,l.page_id,p.space_id FROM (` + liveDocuments + `) l JOIN pages p ON p.id=l.page_id
 UNION ALL SELECT 'upload',f.id,f.page_id,p.space_id FROM files f JOIN pages p ON p.id=f.page_id
 UNION ALL SELECT 'upload',f.id,d.page_id,p.space_id FROM review_draft_files f JOIN page_review_drafts d ON d.id=f.draft_id JOIN pages p ON p.id=d.page_id
 WHERE NOT EXISTS (SELECT 1 FROM files WHERE id=f.id)
 UNION ALL SELECT 'upload',id,0,space_id FROM retained_files
 UNION ALL SELECT 'upload',id,0,0 FROM detached_files`

type storedObject struct {
	kind, id          string
	page, space, size int64
}

// Recheck the immutable files at startup and daily. A missing file does not
// erase the known owner or prevent the rest of the workspace from opening.
func (s *Server) reconcileStorage(startup bool) error {
	q := s.readers
	if startup {
		q = s.db
	}
	rows, err := q.Query(storageManifest)
	if err != nil {
		return err
	}
	var objects []storedObject
	for rows.Next() {
		var o storedObject
		if err = rows.Scan(&o.kind, &o.id, &o.page, &o.space); err != nil {
			rows.Close()
			return err
		}
		if documentVersion.MatchString(o.id) {
			objects = append(objects, o)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for i := range objects {
		o := &objects[i]
		if o.kind == "upload" {
			var info os.FileInfo
			info, err = os.Stat(filepath.Join(s.uploads, o.id))
			if err == nil {
				o.size = info.Size()
			}
		} else {
			o.size, err = s.documentSize(o.page, o.id)
		}
		if errors.Is(err, os.ErrNotExist) {
			o.size = -1
			continue
		}
		if err != nil {
			return err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if startup {
		if _, err = tx.Exec("DELETE FROM storage_objects WHERE kind IN ('reserved','retired')"); err != nil {
			return err
		}
	}
	// Re-read the live set under the write lock. During the stat pass a page
	// may have moved, been purged, or acquired a new current version.
	if _, err = tx.Exec(`CREATE TEMP TABLE storage_live AS ` + storageManifest + `;
 CREATE UNIQUE INDEX storage_live_key ON storage_live("kind","oid");`); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM storage_objects WHERE kind IN ('upload','document')
 AND NOT EXISTS(SELECT 1 FROM storage_live l WHERE l.kind=storage_objects.kind AND l.oid=storage_objects.oid)
 AND NOT EXISTS(SELECT 1 FROM deleted_space_files f WHERE f.kind=storage_objects.kind
 AND f.id=CASE WHEN f.kind='document' THEN CAST(storage_objects.page_id AS TEXT) ELSE storage_objects.oid END)`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO storage_objects SELECT kind,oid,page_id,space_id,0,?3 FROM storage_live WHERE kind=?1 AND oid=?2
 ON CONFLICT(kind,oid) DO UPDATE SET page_id=excluded.page_id,space_id=excluded.space_id,bytes=excluded.bytes
 WHERE page_id<>excluded.page_id OR space_id<>excluded.space_id OR bytes<>excluded.bytes`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, o := range objects {
		if o.size < 0 {
			continue
		}
		if _, err = stmt.Exec(o.kind, o.id, o.size); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`DROP TABLE storage_live;
 INSERT INTO storage_objects SELECT 'avatar',CAST(user_id AS TEXT),0,0,user_id,coalesce(length(avatar),0) FROM account_details WHERE true
 ON CONFLICT(kind,oid) DO UPDATE SET bytes=excluded.bytes WHERE bytes<>excluded.bytes;
 INSERT INTO storage_objects SELECT 'draft',CAST(d.id AS TEXT),d.page_id,p.space_id,0,
 length(CAST(d.title AS BLOB))+length(CAST(d.html AS BLOB))+length(CAST(d.body AS BLOB))+length(CAST(d.yjs AS BLOB))
 +coalesce((SELECT length(CAST(plans AS BLOB)) FROM draft_tasks WHERE draft_id=d.id),0)
 FROM page_review_drafts d JOIN pages p ON p.id=d.page_id WHERE true
 ON CONFLICT(kind,oid) DO UPDATE SET bytes=excluded.bytes,space_id=excluded.space_id WHERE bytes<>excluded.bytes OR space_id<>excluded.space_id;
 INSERT INTO storage_objects SELECT 'round',CAST(r.id AS TEXT),d.page_id,p.space_id,0,
 length(CAST(r.title AS BLOB))+length(CAST(r.html AS BLOB))+length(CAST(r.body AS BLOB))
 FROM page_review_rounds r JOIN page_review_drafts d ON d.id=r.draft_id JOIN pages p ON p.id=d.page_id WHERE true
 ON CONFLICT(kind,oid) DO UPDATE SET bytes=excluded.bytes,space_id=excluded.space_id WHERE bytes<>excluded.bytes OR space_id<>excluded.space_id;
 UPDATE storage_total SET bytes=(SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE kind IN ('upload','document','retired','reserved'));`); err != nil {
		return err
	}
	return tx.Commit()
}

// Keep the latest snapshot, review baselines and watch comparisons. No
// snapshot expires until an administrator explicitly opts into retention.
func (s *Server) expireHistory(now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM fixed_share_pages WHERE share_id IN (
 SELECT id FROM external_shares WHERE expires_at>0 AND expires_at<=?)`, now.Unix()); err != nil {
		return err
	}
	if c.HistoryDays > 0 {
		if _, err = tx.Exec(`DELETE FROM history WHERE id IN (
 SELECT h.id FROM history h WHERE h.created<? AND h.id NOT IN (SELECT max(id) FROM history GROUP BY page_id)
 AND NOT `+manualHistoryHold+` AND NOT `+otherHistoryReferences+`
 LIMIT 1000)`, now.AddDate(0, 0, -c.HistoryDays).Unix()); err != nil {
			return err
		}
	}
	if err = s.enqueueUnusedFiles(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Only collect interrupted uploads with our own staging marker. Metadata-less
// files from other sources may be needed for recovery and are never guessed at.
func (s *Server) cleanUploadStages(cutoff time.Time) error {
	if !s.reclamation.begin() {
		return nil
	}
	defer s.reclamation.end()
	entries, err := os.ReadDir(s.uploads)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), ".upload-")
		if !ok || !documentVersion.MatchString(id) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !cutoff.IsZero() && !info.ModTime().Before(cutoff) {
			continue
		}
		var keep bool
		if err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM files WHERE id=?1 UNION ALL SELECT 1 FROM review_draft_files WHERE id=?1
 UNION ALL SELECT 1 FROM retained_files WHERE id=?1 UNION ALL SELECT 1 FROM detached_files WHERE id=?1)`, id).Scan(&keep); err != nil {
			return err
		}
		if !keep {
			final := filepath.Join(s.uploads, id)
			if other, err := os.Lstat(final); err == nil && os.SameFile(info, other) {
				if err = os.Remove(final); err != nil {
					return err
				}
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err = os.Remove(filepath.Join(s.uploads, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) maintainStorage(now time.Time, daily bool) bool {
	// Queue behind current file preparations so a steady stream of new
	// uploads cannot starve cleanup. Do not hold a database connection here.
	s.storageWork.Lock()
	defer s.storageWork.Unlock()
	cutoff := now.Add(-30 * time.Minute)
	s.documentWrites.Lock()
	err := s.expireHistory(now)
	if err == nil {
		err = s.pruneVersions(cutoff)
	}
	s.cleanupDeletedSpaceFiles()
	s.documentWrites.Unlock()
	if err == nil {
		err = s.cleanUploadStages(cutoff)
	}
	// Failed bulk installs deferred by a backup leave recovery markers.
	// storageWork excludes in-progress batches during this pass.
	if err == nil {
		err = s.recoverBulkUploads()
	}
	if err == nil && daily {
		err = s.reconcileStorage(false)
	}
	if err != nil {
		log.Printf("storage maintenance: %v", err)
	}
	return err == nil
}
