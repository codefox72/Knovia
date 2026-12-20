package knovia

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"
)

// These are derived facts. There is intentionally no FK from target_id to
// pages: purging a target must not erase the need to repair the source.
// Version 1 of the index is additive and needs no new workspace reader.
const linkIndexSchema = `
CREATE TABLE IF NOT EXISTS link_references(
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 revision INTEGER NOT NULL, epoch INTEGER NOT NULL, version TEXT NOT NULL,
 position INTEGER NOT NULL, block TEXT NOT NULL, kind TEXT NOT NULL,
 target_id INTEGER NOT NULL, anchor TEXT NOT NULL, file_id TEXT NOT NULL,
 reason TEXT NOT NULL, checked_at INTEGER NOT NULL,
 PRIMARY KEY(page_id,position)
);
CREATE INDEX IF NOT EXISTS link_incoming ON link_references(target_id,page_id) WHERE target_id>0;
CREATE INDEX IF NOT EXISTS link_unavailable_anchors ON link_references(target_id,page_id)
 WHERE kind='anchor' AND reason='unavailable';
CREATE INDEX IF NOT EXISTS link_problems ON link_references(page_id) WHERE reason NOT IN ('','archived');

-- One constant-size enqueue per change. Fan-out to incoming links belongs
-- to the idle worker. An entry for a purged page lives until fan-out ends.
CREATE TABLE IF NOT EXISTS link_queue(
 page_id INTEGER PRIMARY KEY, skip INTEGER NOT NULL DEFAULT 0,
 after_source INTEGER NOT NULL DEFAULT 0, generation INTEGER NOT NULL DEFAULT 0,
 served INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS link_rotation ON link_queue(served,page_id);
CREATE TRIGGER IF NOT EXISTS link_new AFTER INSERT ON page_documents BEGIN
 INSERT INTO link_queue(page_id) VALUES(new.page_id)
 ON CONFLICT(page_id) DO UPDATE SET skip=0,after_source=0,served=0,generation=generation+1;
END;
CREATE TRIGGER IF NOT EXISTS link_changed AFTER UPDATE OF version ON page_documents WHEN old.version<>new.version BEGIN
 INSERT INTO link_queue(page_id) VALUES(new.page_id)
 ON CONFLICT(page_id) DO UPDATE SET skip=0,after_source=0,served=0,generation=generation+1;
END;
CREATE TRIGGER IF NOT EXISTS link_moved AFTER UPDATE OF revision,epoch,deleted,space_id ON pages
 WHEN old.revision<>new.revision OR old.epoch<>new.epoch OR old.deleted<>new.deleted OR old.space_id<>new.space_id BEGIN
 INSERT INTO link_queue(page_id) VALUES(new.id)
 ON CONFLICT(page_id) DO UPDATE SET skip=0,after_source=0,served=0,generation=generation+1;
END;
CREATE TRIGGER IF NOT EXISTS link_purged AFTER DELETE ON pages BEGIN
 INSERT INTO link_queue(page_id,skip) VALUES(old.id,-1)
 ON CONFLICT(page_id) DO UPDATE SET skip=-1,after_source=0,generation=generation+1;
END;

CREATE TABLE IF NOT EXISTS link_runs(
 space_id INTEGER PRIMARY KEY, manager INTEGER NOT NULL, status TEXT NOT NULL,
 cursor INTEGER NOT NULL DEFAULT 0, checked_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS link_pending ON link_runs(space_id) WHERE status IN ('queued','running');
CREATE TRIGGER IF NOT EXISTS forget_link_run AFTER DELETE ON spaces BEGIN
 DELETE FROM link_runs WHERE space_id=old.id;
END;
-- A failed read must not discard references or hold up the regular queue.
CREATE TABLE IF NOT EXISTS link_failures(
 page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE, space_id INTEGER NOT NULL,
 retry_at INTEGER NOT NULL, delay INTEGER NOT NULL DEFAULT 2
);
CREATE INDEX IF NOT EXISTS link_retry ON link_failures(retry_at);
CREATE INDEX IF NOT EXISTS link_incomplete ON link_failures(space_id);
CREATE TRIGGER IF NOT EXISTS link_failure_moved AFTER UPDATE OF space_id,deleted ON pages
 WHEN old.space_id<>new.space_id OR new.deleted=1 BEGIN
 DELETE FROM link_failures WHERE page_id=new.id;
END;
-- Only the dispatcher can confirm that all queued references have been
-- rechecked. Older indexes acknowledged recovery as soon as the file read.
DROP TRIGGER IF EXISTS link_recovered;
CREATE TRIGGER IF NOT EXISTS link_resume_run AFTER DELETE ON link_failures BEGIN
 UPDATE link_runs SET status='running',checked_at=0
 WHERE space_id=old.space_id AND status='incomplete'
 AND NOT EXISTS(SELECT 1 FROM link_failures WHERE space_id=old.space_id);
 UPDATE link_runs SET status='running',checked_at=0
 WHERE space_id=0 AND status='incomplete' AND NOT EXISTS(SELECT 1 FROM link_failures);
END;
-- Space zero is the one-time, resumable backfill. No synchronous page walk.
INSERT OR IGNORE INTO link_runs(space_id,manager,status) VALUES(0,0,'queued');
`

type linkProgress struct {
	Status    string `json:"status"`
	CheckedAt int64  `json:"checkedAt"`
}

func readLinkProgress(tx *sql.Tx, space int64) (linkProgress, error) {
	var p linkProgress
	err := tx.QueryRow("SELECT status,checked_at FROM link_runs WHERE space_id=?", space).Scan(&p.Status, &p.CheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		p.Status = "idle"
		err = nil
	}
	if err == nil && (p.Status == "idle" || p.Status == "done") {
		var failed bool
		err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM link_failures WHERE space_id=?)", space).Scan(&failed)
		if failed {
			p = linkProgress{Status: "incomplete"}
		}
	}
	return p, err
}

func (s *Server) linkJob(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	if space <= 0 || r.URL.Query().Get("userId") != strconv.FormatInt(u.ID, 10) {
		return sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	status := 200
	if r.Method == http.MethodPost {
		status = 202
		_, err = tx.Exec(`INSERT INTO link_runs(space_id,manager,status) VALUES(?,?,'queued')
   ON CONFLICT(space_id) DO UPDATE SET status='queued',manager=excluded.manager,cursor=0,checked_at=0
   WHERE status NOT IN ('queued','running')`, space, u.ID)
		if err != nil {
			return err
		}
	}
	p, err := readLinkProgress(tx, space)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, status, p)
	return nil
}

func (s *Server) runLinkChecks(ctx context.Context) {
	defer close(s.linkIndexDone)
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay := 300 * time.Millisecond
		// Leave busy periods to the editor. Do not queue behind foreground IO,
		// parse a document in a SQL transaction, or hold a file cleanup lock.
		if s.db.Stats().InUse == 0 && s.readers.Stats().InUse == 0 && len(s.linkCheckSlot) == 0 {
			worked, err := s.linkStep(ctx)
			if err != nil && ctx.Err() == nil {
				log.Printf("link index: %v", err)
				delay = 5 * time.Second
			} else if worked {
				delay = 80 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}

// A run dispatches at most one batch when the incremental queue is empty.
// The next dispatch (and the completion receipt) waits for all its chunks.
func (s *Server) dispatchLinkRun(ctx context.Context) (bool, error) {
	var space, manager, cursor int64
	err := s.readers.QueryRowContext(ctx, `SELECT space_id,manager,cursor FROM link_runs
 WHERE status IN ('queued','running') ORDER BY space_id DESC LIMIT 1`).Scan(&space, &manager, &cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return s.retryLinkRead(ctx)
	}
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	query := "SELECT id FROM pages WHERE id>? AND deleted=0"
	args := []any{cursor}
	if space != 0 {
		_, allowed, err := spaceAccess(tx, User{ID: manager}, space)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if !allowed {
			if _, err = tx.Exec("DELETE FROM link_runs WHERE space_id=?", space); err != nil {
				return false, err
			}
			return true, tx.Commit()
		}
		query += " AND space_id=?"
		args = append(args, space)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY id LIMIT ?", append(args, linkPageLimit)...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		if err = rows.Scan(&cursor); err != nil {
			return false, err
		}
		ids = append(ids, cursor)
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err = tx.Exec("INSERT OR IGNORE INTO link_queue(page_id,after_source) VALUES(?,-1)", id); err != nil {
			return false, err
		}
	}
	if len(ids) == 0 {
		var failed bool
		if space == 0 {
			err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM link_failures)").Scan(&failed)
		} else {
			err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM link_failures WHERE space_id=?)", space).Scan(&failed)
		}
		if err != nil {
			return false, err
		}
		if failed {
			_, err = tx.Exec("UPDATE link_runs SET status='incomplete',checked_at=0 WHERE space_id=?", space)
		} else {
			_, err = tx.Exec("UPDATE link_runs SET status='done', checked_at=unixepoch() WHERE space_id=?", space)
		}
	} else {
		_, err = tx.Exec("UPDATE link_runs SET status='running', cursor=? WHERE space_id=?", cursor, space)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Let fresh saves and space scans go first. A retry goes through the normal
// version checks, even if the document changed during the backoff.
func (s *Server) retryLinkRead(ctx context.Context) (bool, error) {
	var page int64
	err := s.readers.QueryRowContext(ctx, `SELECT page_id FROM link_failures WHERE retry_at<=unixepoch()
 ORDER BY retry_at LIMIT 1`).Scan(&page)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO link_queue(page_id,after_source)
 SELECT page_id,-1 FROM link_failures WHERE page_id=?`, page)
	return true, err
}
