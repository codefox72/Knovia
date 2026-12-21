package knovia

import (
	"context"
	"crypto/rand"
	"log"
	"time"
)

func (s *Server) runTrashCleanup(ctx context.Context) {
	defer close(s.trashDone)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	nextGC, nextCheck := time.Now().Add(30*time.Minute), time.Now().Add(24*time.Hour)
	var nextAudit time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.auth.clean(now)
			s.apiLimits.clean(now)
			if !now.Before(nextAudit) {
				if err := pruneAuditEvents(s.db); err != nil {
					log.Printf("prune audit events: %v", err)
				} else {
					nextAudit = now.Add(24 * time.Hour)
				}
			}
			s.sweepTrash()
			if !now.Before(nextGC) && s.maintainStorage(now, !now.Before(nextCheck)) {
				nextGC = now.Add(30 * time.Minute)
				if !now.Before(nextCheck) {
					nextCheck = now.Add(24 * time.Hour)
				}
			}
		}
	}
}

// Run once before serving and retry failed removals on each tick.
func (s *Server) sweepTrash() {
	s.documentWrites.Lock()
	defer s.documentWrites.Unlock()
	if err := s.expireTrash(); err != nil {
		log.Printf("expire trash: %v", err)
	}
	s.cleanupDeletedSpaceFiles()
}

func (s *Server) expireTrash() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Use one cutoff for the permissions, file retention and deletion queries.
	var cutoff int64
	var pagesDue bool
	if err = tx.QueryRow("SELECT unixepoch(), EXISTS(SELECT 1 FROM page_trash WHERE expires_at<=unixepoch())").Scan(&cutoff, &pagesDue); err != nil {
		return err
	}
	rows, err := tx.Query("SELECT space_id FROM space_trash WHERE expires_at<=?", cutoff)
	if err != nil {
		return err
	}
	var spaces []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		spaces = append(spaces, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if len(spaces) == 0 && !pagesDue {
		return nil
	}
	request := rand.Text()
	for _, space := range spaces {
		if err = recordSpaceChange(tx, 0, space, "space.purge", "expired", request); err != nil {
			return err
		}
		if err = deleteSpaceData(tx, space); err != nil {
			return err
		}
	}
	// The page retention clock is paused while the entire space is in trash.
	if pagesDue {
		// A later child deadline (for example after an import) must not shorten
		// its retention or cause a parent FK failure to block the entire sweep.
		const due = `WITH RECURSIVE due(id) AS (
			SELECT page_id FROM page_trash JOIN pages ON pages.id=page_id WHERE expires_at<=? AND space_id NOT IN (SELECT space_id FROM space_trash)
		), blocked(id) AS (
			SELECT d.id FROM due d JOIN pages c ON c.parent_id=d.id WHERE c.id NOT IN (SELECT id FROM due)
			UNION SELECT p.parent_id FROM pages p JOIN blocked b ON p.id=b.id WHERE p.parent_id IS NOT NULL
		) `
		const expired = "deleted=1 AND id IN (SELECT id FROM due EXCEPT SELECT id FROM blocked)"
		if err = purgePages(tx, due, expired, cutoff, nil); err != nil {
			return err
		}
	}
	if err = s.enqueueUnusedFiles(tx); err != nil {
		return err
	}
	return tx.Commit()
}
