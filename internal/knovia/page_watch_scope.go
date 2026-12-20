package knovia

import (
	"database/sql"
	"errors"
)

const watchScopeSchema = `
CREATE TABLE IF NOT EXISTS page_tree_watches (
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 PRIMARY KEY(page_id,user_id)
);
CREATE INDEX IF NOT EXISTS page_tree_watches_user ON page_tree_watches(user_id);
CREATE TABLE IF NOT EXISTS space_watches (
 space_id INTEGER NOT NULL, user_id INTEGER NOT NULL, PRIMARY KEY(space_id,user_id),
 FOREIGN KEY(space_id,user_id) REFERENCES space_memberships ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS page_watch_mutes (
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 PRIMARY KEY(page_id,user_id)
);
-- Recipients of official edits awaiting a history snapshot. The capture
-- transaction removes history_pending before writing the digest.
CREATE TABLE IF NOT EXISTS page_watch_pending (
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 compare INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(page_id,user_id)
);
CREATE INDEX IF NOT EXISTS page_watch_pending_user ON page_watch_pending(user_id);
CREATE INDEX IF NOT EXISTS page_watch_batches ON page_watch_digests(user_id,batch) WHERE batch<>0;
CREATE INDEX IF NOT EXISTS page_watch_delivery ON page_watch_digests(available_at);
CREATE TRIGGER IF NOT EXISTS leave_space_watches AFTER DELETE ON space_memberships BEGIN
 DELETE FROM page_watches WHERE user_id=OLD.user_id AND page_id IN (SELECT id FROM pages WHERE space_id=OLD.space_id);
 DELETE FROM page_tree_watches WHERE user_id=OLD.user_id AND page_id IN (SELECT id FROM pages WHERE space_id=OLD.space_id);
 DELETE FROM page_watch_mutes WHERE user_id=OLD.user_id AND page_id IN (SELECT id FROM pages WHERE space_id=OLD.space_id);
 DELETE FROM page_watch_pending WHERE user_id=OLD.user_id AND page_id IN (SELECT id FROM pages WHERE space_id=OLD.space_id);
 DELETE FROM page_watch_digests WHERE user_id=OLD.user_id AND page_id IN (SELECT id FROM pages WHERE space_id=OLD.space_id);
END;
CREATE TRIGGER IF NOT EXISTS trash_page_watches AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM page_watch_pending WHERE page_id=NEW.id;
 DELETE FROM page_watch_digests WHERE page_id=NEW.id AND available_at>unixepoch();
 DELETE FROM notification_outbox WHERE kind='pageWatch' AND alert_id IN (SELECT id FROM page_watch_digests WHERE page_id=NEW.id);
END;
CREATE TRIGGER IF NOT EXISTS trash_space_watches AFTER INSERT ON space_trash BEGIN
 DELETE FROM page_watch_pending WHERE page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id);
 DELETE FROM page_watch_digests WHERE available_at>unixepoch() AND page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id);
 DELETE FROM notification_outbox WHERE kind='pageWatch' AND alert_id IN
 (SELECT id FROM page_watch_digests WHERE page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id));
END;
`

// Keep existing digest IDs, seen flags and queued email references. A newly
// published page has no previous snapshot, so its comparison IDs may be NULL.
func upgradePageWatches(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var upgraded bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('page_watch_digests') WHERE name='batch')").Scan(&upgraded); err != nil {
		return err
	}
	if !upgraded {
		if _, err = tx.Exec(`ALTER TABLE page_watch_digests RENAME TO prior_watch_digests;` + pageWatchSchema + `
        INSERT INTO page_watch_digests(id,page_id,user_id,day,available_at,from_history_id,to_history_id,seen,retained)
        SELECT id,page_id,user_id,day,available_at,from_history_id,to_history_id,seen,available_at<=unixepoch() FROM prior_watch_digests;
        DROP TABLE prior_watch_digests;` + pageWatchSchema + deliverySchema); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(watchScopeSchema); err != nil {
		return err
	}
	if !upgraded {
		if _, err = tx.Exec(`INSERT INTO page_watch_pending(page_id,user_id)
        SELECT w.page_id,w.user_id FROM page_watches w JOIN history_pending p ON p.page_id=w.page_id`); err != nil {
			return err
		}
		if err = pruneWatchDeliveries(tx, watchPruneTarget{}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type pageWatchStatus struct {
	Watching  bool          `json:"watching"`
	Page      bool          `json:"page"`
	Tree      bool          `json:"tree"`
	Space     bool          `json:"space"`
	Muted     bool          `json:"muted"`
	Inherited []watchSource `json:"inherited"`
}

type watchSource struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

func watchStatus(q reader, p Page, user User) (pageWatchStatus, error) {
	status := pageWatchStatus{Inherited: []watchSource{}}
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_watches WHERE page_id=?1 AND user_id=?2),
        EXISTS(SELECT 1 FROM page_tree_watches WHERE page_id=?1 AND user_id=?2),
        EXISTS(SELECT 1 FROM space_watches WHERE space_id=?3 AND user_id=?2),
        EXISTS(SELECT 1 FROM page_watch_mutes WHERE page_id=?1 AND user_id=?2)`, p.ID, user.ID, p.Space).
		Scan(&status.Page, &status.Tree, &status.Space, &status.Muted)
	if err != nil {
		return status, err
	}
	rows, err := q.Query(pageAncestors+`SELECT p.id,p.title FROM ancestors a JOIN page_tree_watches w ON a.id=w.page_id
        JOIN pages p ON a.id=p.id WHERE a.depth>0 AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND w.user_id=? ORDER BY a.depth`, p.ID, user.ID)
	if err != nil {
		return status, err
	}
	defer rows.Close()
	for rows.Next() {
		var source watchSource
		if err = rows.Scan(&source.ID, &source.Title); err != nil {
			return status, err
		}
		// A readable child can have a hidden parent. Neither expose its
		// identity nor use a revoked parent watch as a subscription.
		read, _, err := checkedPageRights(q, user, source.ID, p.Space)
		if err != nil {
			return status, err
		}
		if read {
			status.Inherited = append(status.Inherited, source)
		}
	}
	status.Watching = !status.Muted && (status.Page || status.Tree || status.Space || len(status.Inherited) > 0)
	return status, rows.Err()
}

func activePageWatch(q reader, user User, p Page) (bool, error) {
	if p.Deleted {
		return false, nil
	}
	read, _, err := checkedPageRights(q, user, p.ID, p.Space)
	if err != nil || !read {
		return false, err
	}
	status, err := watchStatus(q, p, user)
	return status.Watching, err
}

// Only active subscribers to this page, an ancestor or this space can
// qualify. UNION deduplicates overlapping subscriptions before permission checks.
func pageWatchRecipients(tx *sql.Tx, p Page) ([]int64, error) {
	rows, err := tx.Query(pageAncestors+`SELECT user_id FROM page_watches WHERE page_id=?1
        UNION SELECT user_id FROM page_tree_watches WHERE page_id IN (SELECT id FROM ancestors)
        UNION SELECT user_id FROM space_watches WHERE space_id=?2
        EXCEPT SELECT user_id FROM page_watch_mutes WHERE page_id=?1`, p.ID, p.Space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		active, err := activePageWatch(tx, User{ID: id}, p)
		if err != nil {
			return nil, err
		}
		if active {
			users = append(users, id)
		}
	}
	return users, rows.Err()
}

func stagePageWatchEdit(tx *sql.Tx, p Page, pending bool) error {
	recipients, err := pageWatchRecipients(tx, p)
	if err != nil {
		return err
	}
	for _, id := range recipients {
		// Joining halfway through a pending snapshot must never expose
		// earlier edits as part of the subscriber's comparison.
		if _, err = tx.Exec(`INSERT OR IGNORE INTO page_watch_pending(page_id,user_id,compare) VALUES(?,?,?)`, p.ID, id, !pending); err != nil {
			return err
		}
	}
	return nil
}

// Permission changes can cover every user in a space, while a subscription
// change applies only to one user and the requested page, branch or space.
type watchPruneTarget struct {
	space, user, page int64
	scope             string
}

func (t watchPruneTarget) condition() (string, []any) {
	if t.user == 0 {
		if t.space == 0 {
			return "1", nil
		}
		return "d.page_id IN (SELECT id FROM pages WHERE space_id=?1)", []any{t.space}
	}
	switch t.scope {
	case "space":
		return "d.user_id=?1 AND d.page_id IN (SELECT id FROM pages WHERE space_id=?2)", []any{t.user, t.space}
	case "tree":
		// Keep the recursive row first so SQLite probes (space_id,parent_id)
		// for the current parent instead of walking the space at every step.
		return `d.user_id=?1 AND d.page_id IN (
            WITH RECURSIVE branch(id) AS (VALUES(?2) UNION ALL
                SELECT p.id FROM branch b CROSS JOIN pages p WHERE p.space_id=?3 AND p.parent_id=b.id)
            SELECT id FROM branch)`, []any{t.user, t.page, t.space}
	default:
		return "d.user_id=?1 AND d.page_id=?2", []any{t.user, t.page}
	}
}

// Filter before each UNION so changing a page does not materialize the
// workspace's pending notifications. Reuse the same bounds for old digests.
func pruneWatchDeliveries(tx *sql.Tx, target watchPruneTarget) error {
	condition, args := target.condition()
	if target.user != 0 {
		// Keep notices already delivered before a voluntary unsubscribe.
		if _, err := tx.Exec(`UPDATE page_watch_digests AS d SET retained=1
            WHERE d.retained=0 AND d.available_at<=unixepoch() AND `+condition, args...); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`WITH targets(page_id,user_id) AS (
        SELECT d.page_id,d.user_id FROM page_watch_pending d WHERE `+condition+`
        UNION SELECT d.page_id,d.user_id FROM page_watch_digests d WHERE d.available_at>unixepoch() AND `+condition+`
        UNION SELECT d.page_id,d.user_id FROM page_watch_digests d JOIN mattermost_outbox o
            ON o.user_id=d.user_id AND o.kind='pageWatch' AND o.alert_id=d.id WHERE `+condition+`
        UNION SELECT d.page_id,d.user_id FROM page_watch_digests d JOIN notification_outbox o
            ON o.user_id=d.user_id AND o.kind='pageWatch' AND o.alert_id=d.id WHERE `+condition+`
    ) SELECT p.id,p.space_id,p.deleted,t.user_id FROM targets t JOIN pages p ON p.id=t.page_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale [][2]int64
	for rows.Next() {
		var p Page
		var id int64
		if err = rows.Scan(&p.ID, &p.Space, &p.Deleted, &id); err != nil {
			return err
		}
		valid, err := activePageWatch(tx, User{ID: id}, p)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !valid {
			stale = append(stale, [2]int64{p.ID, id})
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, item := range stale {
		for _, query := range []string{
			`DELETE FROM page_watch_pending WHERE page_id=? AND user_id=?`,
			`DELETE FROM page_watch_digests WHERE page_id=? AND user_id=? AND available_at>unixepoch()`,
			`DELETE FROM mattermost_outbox WHERE kind='pageWatch' AND user_id=?2 AND alert_id IN
             (SELECT id FROM page_watch_digests WHERE page_id=?1 AND user_id=?2)`,
			`DELETE FROM notification_outbox WHERE kind='pageWatch' AND user_id=?2 AND alert_id IN
             (SELECT id FROM page_watch_digests WHERE page_id=?1 AND user_id=?2)`,
		} {
			if _, err = tx.Exec(query, item[0], item[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Normalize the inbox union's watch fields and enforce read and history
// separately. A batch is represented by one stable notice, never a sample title.
func watchNotification(q reader, user User, a *notification) bool {
	if a.Detail == "import" {
		batch := a.Request
		a.Page, a.From, a.To, a.Request = 0, 0, 0, 0
		if q.QueryRow("SELECT name FROM active_spaces WHERE id=?", a.Space).Scan(&a.Title) != nil {
			return false
		}
		rows, err := q.Query(`SELECT p.id FROM page_watch_digests n JOIN pages p ON p.id=n.page_id
            WHERE n.user_id=? AND n.batch=? AND n.batch<>0 AND p.deleted=0 AND n.available_at<=unixepoch()`, user.ID, batch)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			p := Page{Space: a.Space}
			if rows.Scan(&p.ID) != nil {
				return false
			}
			active, err := activePageWatch(q, user, p)
			if err != nil {
				return false
			}
			if active {
				a.Request++
			}
		}
		return rows.Err() == nil && a.Request > 0
	}
	a.Updates, a.Request = a.Request, 0
	ops, _, err := memberAbilities(q, user, a.Page, a.Space)
	if err != nil || !ops.Has("read") {
		return false
	}
	status, err := watchStatus(q, Page{ID: a.Page, Space: a.Space}, user)
	if err != nil {
		return false
	}
	if !status.Watching {
		var retained bool
		if q.QueryRow("SELECT retained FROM page_watch_digests WHERE id=? AND user_id=?", a.ID, user.ID).Scan(&retained) != nil || !retained {
			return false
		}
	}
	if !ops.Has("history") || a.From == 0 || a.Detail == "added" {
		a.From, a.To = 0, 0
	}
	return true
}
