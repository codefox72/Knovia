package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

const pageWatchSchema = `
CREATE TABLE IF NOT EXISTS page_watches (
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	last_history_id INTEGER NOT NULL,
	PRIMARY KEY(page_id,user_id)
);
CREATE INDEX IF NOT EXISTS page_watches_user ON page_watches(user_id);
CREATE TABLE IF NOT EXISTS page_watch_digests (
	id INTEGER PRIMARY KEY,
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	day TEXT NOT NULL,
	available_at INTEGER NOT NULL,
	from_history_id INTEGER NOT NULL REFERENCES history(id) ON DELETE CASCADE,
	to_history_id INTEGER NOT NULL REFERENCES history(id) ON DELETE CASCADE,
	seen INTEGER NOT NULL DEFAULT 0,
	UNIQUE(user_id,page_id,day),
	CHECK(from_history_id<to_history_id)
);
CREATE INDEX IF NOT EXISTS page_watch_digests_user ON page_watch_digests(user_id,seen,available_at);
CREATE INDEX IF NOT EXISTS page_watch_digests_page ON page_watch_digests(page_id);
CREATE INDEX IF NOT EXISTS page_watch_digests_from ON page_watch_digests(from_history_id);
CREATE INDEX IF NOT EXISTS page_watch_digests_to ON page_watch_digests(to_history_id);
`

type pageWatchStatus struct {
	Watching bool `json:"watching"`
}

func (s *Server) registerPageWatchRoutes() {
	s.route("GET /api/pages/{id}/watch", true, s.getPageWatch)
	s.route("PUT /api/pages/{id}/watch", true, s.setPageWatch)
}

func (s *Server) getPageWatch(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, err := s.live(tx, user, pageID(r), false)
	if err != nil {
		return err
	}
	var status pageWatchStatus
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_watches WHERE page_id=? AND user_id=?)`,
		page.ID, user.ID).Scan(&status.Watching); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, status)
	return nil
}

func (s *Server) setPageWatch(w http.ResponseWriter, r *http.Request, user User) error {
	var input struct {
		Watching *bool `json:"watching"`
	}
	if err := read(w, r, &input); err != nil {
		return err
	}
	if input.Watching == nil {
		return problem{400, "请选择是否关注页面"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	page, err := s.live(tx, user, pageID(r), false)
	if err != nil {
		return err
	}
	if *input.Watching {
		err = s.startPageWatch(tx, page, user.ID)
	} else {
		_, err = tx.Exec("DELETE FROM page_watches WHERE page_id=? AND user_id=?", page.ID, user.ID)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, pageWatchStatus{Watching: *input.Watching})
	return nil
}

func (s *Server) startPageWatch(tx *sql.Tx, page Page, userID int64) error {
	var watching, hasSnapshot, pending bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_watches WHERE page_id=? AND user_id=?),
		EXISTS(SELECT 1 FROM history h JOIN history_documents d ON d.history_id=h.id WHERE h.page_id=?),
		EXISTS(SELECT 1 FROM history_pending WHERE page_id=?)`,
		page.ID, userID, page.ID, page.ID).Scan(&watching, &hasSnapshot, &pending)
	if err != nil || watching {
		return err
	}
	if !hasSnapshot {
		// A newly created page has no snapshot until its first edit. Preserve
		// the public baseline now so that edit has a version to compare against.
		var recorder int64
		if err = tx.QueryRow(`SELECT coalesce((SELECT user_id FROM page_updates WHERE page_id=?),
			(SELECT creator_id FROM page_creation WHERE page_id=?),?)`, page.ID, page.ID, userID).Scan(&recorder); err != nil {
			return err
		}
		if err = captureHistory(tx, page.ID, recorder); err != nil {
			return err
		}
	} else if pending {
		// Finish any pending edits for existing watchers before adding the new
		// watcher, whose digest should start with the current saved content.
		if err = s.pinHistorySnapshot(tx, page, userID); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO page_watches(page_id,user_id,last_history_id)
		VALUES(?,?,(SELECT max(h.id) FROM history h JOIN history_documents d ON d.history_id=h.id WHERE h.page_id=?))`,
		page.ID, userID, page.ID)
	return err
}

var pageWatchTimeZone = time.FixedZone("Asia/Shanghai", 8*60*60)

func pageWatchDay(created int64) (day string, availableAt int64) {
	local := time.Unix(created, 0).In(pageWatchTimeZone)
	nextMidnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, pageWatchTimeZone)
	return local.Format(time.DateOnly), nextMidnight.Unix()
}

// Called within the public snapshot transaction. The unavailable digest expands
// with each new snapshot until it represents the completed local calendar day.
func recordPageWatchSnapshot(tx *sql.Tx, pageID int64) error {
	var from, to, created int64
	err := tx.QueryRow(`WITH snapshots AS (
		SELECT h.id,h.created FROM history h JOIN history_documents d ON d.history_id=h.id
		WHERE h.page_id=? ORDER BY h.id DESC LIMIT 2
	) SELECT latest.id,latest.created,previous.id FROM snapshots latest JOIN snapshots previous ON previous.id<latest.id
		JOIN pages p ON p.id=? WHERE p.deleted=0 AND EXISTS(SELECT 1 FROM page_watches w
			WHERE w.page_id=p.id AND w.last_history_id<latest.id)`, pageID, pageID).Scan(&to, &created, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	day, availableAt := pageWatchDay(created)
	if _, err = tx.Exec(`INSERT INTO page_watch_digests(page_id,user_id,day,available_at,from_history_id,to_history_id)
		SELECT page_id,user_id,?,?,?,? FROM page_watches WHERE page_id=? AND last_history_id<?
		ON CONFLICT(user_id,page_id,day) DO UPDATE SET to_history_id=excluded.to_history_id
		WHERE page_watch_digests.to_history_id<excluded.to_history_id`, day, availableAt, from, to, pageID, to); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE page_watches SET last_history_id=? WHERE page_id=? AND last_history_id<?`, to, pageID, to)
	return err
}
