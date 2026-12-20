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
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	day TEXT NOT NULL,
	available_at INTEGER NOT NULL,
	from_history_id INTEGER REFERENCES history(id) ON DELETE CASCADE,
	to_history_id INTEGER REFERENCES history(id) ON DELETE CASCADE,
	seen INTEGER NOT NULL DEFAULT 0,
	added INTEGER NOT NULL DEFAULT 0,
	updates INTEGER NOT NULL DEFAULT 1,
	batch INTEGER NOT NULL DEFAULT 0,
	retained INTEGER NOT NULL DEFAULT 0,
	UNIQUE(user_id,page_id,day),
	CHECK(from_history_id<to_history_id)
);
CREATE INDEX IF NOT EXISTS page_watch_digests_user ON page_watch_digests(user_id,seen,available_at);
CREATE INDEX IF NOT EXISTS page_watch_digests_page ON page_watch_digests(page_id);
CREATE INDEX IF NOT EXISTS page_watch_digests_from ON page_watch_digests(from_history_id);
CREATE INDEX IF NOT EXISTS page_watch_digests_to ON page_watch_digests(to_history_id);
`

func (s *Server) registerPageWatchRoutes() {
	s.route("GET /api/pages/{id}/watch", true, s.getPageWatch)
	s.route("PUT /api/pages/{id}/watch", true, s.setPageWatch)
}

// Older single-page clients omit userId. A scoped menu binds both the read
// and the write to the account which opened it, even if the cookie changes.
func verifyWatchSession(tx *sql.Tx, r *http.Request, user User, expected *int64) error {
	if expected != nil && *expected != user.ID {
		return sql.ErrNoRows
	}
	if ids, ok := r.URL.Query()["userId"]; ok && (len(ids) != 1 || parseID(ids[0]) != user.ID) {
		return sql.ErrNoRows
	}
	return verifyAccountSession(tx, r, user.ID, user.Admin)
}

func (s *Server) getPageWatch(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyWatchSession(tx, r, user, nil); err != nil {
		return err
	}
	page, err := s.live(tx, user, pageID(r), false)
	if err != nil {
		return err
	}
	status, err := watchStatus(tx, page, user)
	if err != nil {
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
		UserID   *int64 `json:"userId"`
		Watching *bool  `json:"watching"`
		Muted    *bool  `json:"muted"`
		Scope    string `json:"scope"`
	}
	if err := read(w, r, &input); err != nil {
		return err
	}
	if input.Watching == nil && input.Muted != nil && input.Scope == "" {
		input.Watching, input.Scope = input.Muted, "mute"
	}
	if input.Watching == nil {
		return problem{400, "请选择是否关注页面"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyWatchSession(tx, r, user, input.UserID); err != nil {
		return err
	}
	page, err := s.live(tx, user, pageID(r), false)
	if err != nil {
		return err
	}
	if page.ArchivedAt != 0 {
		return sql.ErrNoRows
	}
	var start, stop string
	target := page.ID
	switch input.Scope {
	case "", "page":
		stop = "DELETE FROM page_watches WHERE page_id=? AND user_id=?"
	case "tree":
		start = "INSERT OR IGNORE INTO page_tree_watches VALUES(?,?)"
		stop = "DELETE FROM page_tree_watches WHERE page_id=? AND user_id=?"
	case "space":
		target = page.Space
		start = "INSERT OR IGNORE INTO space_watches VALUES(?,?)"
		stop = "DELETE FROM space_watches WHERE space_id=? AND user_id=?"
	case "mute":
		start = "INSERT OR IGNORE INTO page_watch_mutes VALUES(?,?)"
		stop = "DELETE FROM page_watch_mutes WHERE page_id=? AND user_id=?"
	default:
		return problem{400, "请选择有效的关注范围"}
	}
	switch {
	case !*input.Watching:
		_, err = tx.Exec(stop, target, user.ID)
	case start != "":
		_, err = tx.Exec(start, target, user.ID)
	default:
		err = s.startPageWatch(tx, page, user.ID)
	}
	if err != nil {
		return err
	}
	removing := !*input.Watching
	if input.Scope == "mute" {
		removing = *input.Watching
	}
	if removing {
		target := watchPruneTarget{space: page.Space, page: page.ID, user: user.ID, scope: input.Scope}
		if err = pruneWatchDeliveries(tx, target); err != nil {
			return err
		}
	}
	status, err := watchStatus(tx, page, user)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, status)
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
		if err = captureHistory(tx, page.ID, userID); err != nil {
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
	var to, created int64
	var from sql.NullInt64
	err := tx.QueryRow(`WITH versions AS (
        SELECT h.id,h.created FROM history h JOIN history_documents d ON d.history_id=h.id
        WHERE h.page_id=?1 ORDER BY h.id DESC LIMIT 2
    ) SELECT v.id,v.created,(SELECT id FROM versions WHERE id<v.id) FROM versions v
      WHERE EXISTS(SELECT 1 FROM page_watch_pending WHERE page_id=?1) ORDER BY v.id DESC LIMIT 1`, pageID).Scan(&to, &created, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	day, availableAt := pageWatchDay(created)
	if _, err = tx.Exec(`INSERT INTO page_watch_digests(page_id,user_id,day,available_at,from_history_id,to_history_id)
        SELECT page_id,user_id,?,?,CASE WHEN compare THEN ? END,? FROM page_watch_pending
        WHERE page_id=? AND EXISTS(SELECT 1 FROM pages WHERE id=? AND deleted=0)
        ON CONFLICT(user_id,page_id,day) DO UPDATE SET
        to_history_id=excluded.to_history_id,updates=updates+1,
        from_history_id=CASE WHEN excluded.from_history_id=page_watch_digests.to_history_id THEN page_watch_digests.from_history_id END
        WHERE coalesce(page_watch_digests.to_history_id,0)<excluded.to_history_id`,
		day, availableAt, from, to, pageID, pageID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE page_watches SET last_history_id=? WHERE page_id=? AND last_history_id<?", to, pageID, to); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM page_watch_pending WHERE page_id=?", pageID)
	return err
}

func recordNewPageWatches(tx *sql.Tx, p Page, created, batch int64) error {
	recipients, err := pageWatchRecipients(tx, p)
	if err != nil {
		return err
	}
	day, due := pageWatchDay(created)
	for _, user := range recipients {
		if _, err = tx.Exec(`INSERT INTO page_watch_digests(page_id,user_id,day,available_at,added,batch)
            VALUES(?,?,?,?,1,?)`, p.ID, user, day, due, batch); err != nil {
			return err
		}
	}
	return nil
}

// Resolve ancestry only after all pages and their parent links are present.
// The first allocated page ID identifies the import, including after a restart.
func recordBulkPageWatches(tx *sql.Tx, pages []bulkPage, space, created int64, imported bool) error {
	var batch int64
	if imported && len(pages) > 0 {
		batch = pages[0].ID
	}
	for _, p := range pages {
		p.Space = space
		if err := recordNewPageWatches(tx, p.Page, created, batch); err != nil {
			return err
		}
	}
	return nil
}
