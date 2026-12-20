package knovia

import (
	"context"
	"database/sql"
	"errors"
)

// skip >= 0 scans the source, -1 leaves only ordinary incoming work,
// and -2 resumes the bounded repair of anchors after a read failure.
const recoveringAnchors = -2

type linkWork struct {
	Page
	generation, after int64
	skip              int
}

// Read one source and a bounded window of incoming source IDs. HTML is
// immutable by document version and may be reclaimed after a newer commit.
// A matching queue generation is required before publishing any results.
func (s *Server) linkStep(ctx context.Context) (bool, error) {
	var job linkWork
	err := s.readers.QueryRowContext(ctx, `SELECT q.page_id,q.generation,q.after_source,q.skip,
 coalesce(p.space_id,0),coalesce(p.deleted,1),coalesce(p.revision,0),coalesce(p.epoch,0),
 (SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=p.id AND a.epoch=p.epoch),
 coalesce(d.version,''),CASE WHEN d.page_id IS NULL THEN coalesce(p.html,'') ELSE '' END
 FROM link_queue q LEFT JOIN pages p ON p.id=q.page_id LEFT JOIN page_documents d ON d.page_id=p.id
 ORDER BY q.served,q.page_id LIMIT 1`).Scan(&job.ID, &job.generation, &job.after, &job.skip, &job.Space, &job.Deleted, &job.Revision, &job.Epoch, &job.blockEpoch, &job.document, &job.HTML)
	if errors.Is(err, sql.ErrNoRows) {
		return s.dispatchLinkRun(ctx)
	}
	if err != nil {
		return false, err
	}
	if job.Deleted {
		job.skip = -1
	}
	var batch linkBatch
	var report linkReport
	if job.skip >= 0 {
		site, err := s.pageLinkSite(s.readers, nil)
		if err != nil {
			return false, err
		}
		batch = linkBatch{s: s, ctx: ctx, space: job.Space, site: site, anchors: make(map[int64]map[string]bool), statuses: make(map[linkReference]string)}
		if err = batch.inspect(job.Page, job.skip, &report); errors.Is(err, errBulkChanged) {
			return true, nil
		} else if err != nil {
			return false, err
		}
	}
	return true, s.publishLinkBatch(ctx, job, batch, report.Next != "")
}

func (s *Server) publishLinkBatch(ctx context.Context, job linkWork, batch linkBatch, partial bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM link_queue WHERE page_id=? AND generation=?)", job.ID, job.generation).Scan(&current); err != nil || !current {
		return err
	}
	if err = verifyLinkTargets(tx, job.Space, batch.targets); err != nil {
		if errors.Is(err, errBulkChanged) {
			return nil
		}
		return err
	}
	if job.after >= 0 {
		if err = job.enqueueIncoming(tx); err != nil {
			return err
		}
	}
	if batch.unreadable {
		// This attempt has no trustworthy end position. Preserve all evidence
		// and retry separately so a corrupt file cannot block unrelated scans.
		_, err = tx.Exec(`INSERT INTO link_failures(page_id,space_id,retry_at) VALUES(?,?,unixepoch()+2)
   ON CONFLICT(page_id) DO UPDATE SET retry_at=unixepoch()+min(delay*2,300),delay=min(delay*2,300)`, job.ID, job.Space)
		if err != nil {
			return err
		}
		job.skip = -1
	}
	if job.skip >= 0 {
		if len(batch.checked) > 0 {
			stmt, err := tx.Prepare(`INSERT OR REPLACE INTO link_references
    (page_id,revision,epoch,version,position,block,kind,target_id,anchor,file_id,reason,checked_at)
    VALUES(?,?,?,?,?,?,?,?,?,?,?,unixepoch())`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, ref := range batch.checked {
				job.skip++
				if _, err = stmt.Exec(job.ID, job.Revision, job.Epoch, job.document, job.skip, ref.block, ref.kind, ref.page, ref.anchor, ref.file, ref.reason); err != nil {
					return err
				}
			}
		}
		if !partial {
			// A replacement can shrink a page with thousands of references. Trim
			// obsolete positions a batch at a time, outside the save transaction.
			result, err := tx.Exec(`DELETE FROM link_references WHERE rowid IN
    (SELECT rowid FROM link_references WHERE page_id=? AND position>? ORDER BY position LIMIT ?)`, job.ID, job.skip, linkReferenceLimit)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n < linkReferenceLimit {
				cleared, err := tx.Exec("DELETE FROM link_failures WHERE page_id=?", job.ID)
				if err != nil {
					return err
				}
				recovered, err := cleared.RowsAffected()
				if err != nil {
					return err
				}
				job.skip = -1
				// Only a failed -> readable transition starts this work.
				// Ordinary incoming checks must not bounce between peers.
				if recovered > 0 && job.after < 0 {
					job.skip, job.after = recoveringAnchors, 0
				}
			}
		}
	}
	if job.skip < 0 && job.after < 0 {
		_, err = tx.Exec("DELETE FROM link_queue WHERE page_id=?", job.ID)
	} else {
		_, err = tx.Exec("UPDATE link_queue SET skip=?,after_source=?,served=(SELECT max(served)+1 FROM link_queue) WHERE page_id=?", job.skip, job.after, job.ID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (job *linkWork) enqueueIncoming(tx *sql.Tx) error {
	// A private target's edits must not change another space's pending
	// state. Revisit a previously local target even after a move or purge.
	query := `SELECT l.page_id,p.space_id=? OR l.reason<>'unavailable'
 FROM link_references l JOIN pages p ON p.id=l.page_id
 WHERE l.target_id>0 AND l.target_id=? AND l.page_id>?`
	if job.skip == recoveringAnchors {
		// Filter before LIMIT: one source may contain many ordinary links to
		// the same target before the first affected paragraph reference.
		query += " AND l.kind='anchor' AND l.reason='unavailable'"
	}
	rows, err := tx.Query(query+" ORDER BY l.page_id LIMIT ?", job.Space, job.ID, job.after, linkPageLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	var sources []int64
	var last int64
	count := 0
	for rows.Next() {
		var relevant bool
		if err = rows.Scan(&last, &relevant); err != nil {
			return err
		}
		count++
		if relevant {
			sources = append(sources, last)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range sources {
		if id != job.ID && id != job.after {
			if _, err = tx.Exec(`INSERT INTO link_queue(page_id,after_source) VALUES(?,-1)
    ON CONFLICT(page_id) DO UPDATE SET skip=0,generation=generation+1`, id); err != nil {
				return err
			}
		}
		job.after = id
	}
	job.after = last
	if count < linkPageLimit {
		job.after = -1
	}
	return nil
}
