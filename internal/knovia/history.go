package knovia

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"strconv"
	"time"
)

const historyIdleMinutes = 5

type historyConfig struct {
	IntervalMinutes int `json:"intervalMinutes"`
	IdleMinutes     int `json:"idleMinutes"`
}

func (s *Server) historySettings(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	settings := historyConfig{IdleMinutes: historyIdleMinutes}
	if err := s.db.QueryRowContext(r.Context(), "SELECT interval_minutes FROM history_settings WHERE singleton=1").Scan(&settings.IntervalMinutes); err != nil {
		return err
	}
	write(w, 200, settings)
	return nil
}

func (s *Server) updateHistorySettings(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var settings historyConfig
	if err := read(w, r, &settings); err != nil {
		return err
	}
	if settings.IntervalMinutes < 1 || settings.IntervalMinutes > 1440 {
		return problem{400, "快照间隔须为 1 至 1440 分钟"}
	}
	if err := s.changeWorkspaceSetting(r, u.ID, "settings.history", "intervalMinutes", "UPDATE history_settings SET interval_minutes=?1 WHERE singleton=1 AND interval_minutes<>?1", settings.IntervalMinutes); err != nil {
		return err
	}
	s.wakeHistory()
	settings.IdleMinutes = historyIdleMinutes
	write(w, 200, settings)
	return nil
}

type snapshotDocument struct {
	title, version string
}

func newestSnapshot(q reader, page int64) (snapshotDocument, error) {
	var snapshot snapshotDocument
	err := q.QueryRow(`SELECT h.title,d.version FROM history h JOIN history_documents d ON d.history_id=h.id
		WHERE h.page_id=? ORDER BY h.id DESC LIMIT 1`, page).Scan(&snapshot.title, &snapshot.version)
	return snapshot, err
}

func (s *Server) sameSnapshot(p Page, snapshot snapshotDocument) (bool, error) {
	if p.Title != snapshot.title {
		return false, nil
	}
	if p.document == snapshot.version {
		return true, nil
	}
	if err := s.loadPage(&p); err != nil {
		return false, err
	}
	content, err := s.loadDocument(p.ID, snapshot.version)
	if err != nil {
		return false, err
	}
	return maps.Equal(p.tasks, content.Tasks) && p.HTML == content.HTML && (p.HTML != "" || p.Body == content.Body), nil
}

// Keep the edits and the document pointer in the same transaction so a restart
// can finish a pending snapshot with the same set of contributors.
func (s *Server) recordHistoryEdit(tx *sql.Tx, previous Page, author int64) error {
	var pending bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM history_pending WHERE page_id=?)", previous.ID).Scan(&pending); err != nil {
		return err
	}
	firstVersion := false
	if pending {
		if _, err := tx.Exec("UPDATE history_pending SET author_id=?,last_edit=unixepoch() WHERE page_id=?", author, previous.ID); err != nil {
			return err
		}
	} else {
		latest, err := newestSnapshot(tx, previous.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		firstVersion = errors.Is(err, sql.ErrNoRows)
		complete := previous.Revision == 0
		if !firstVersion {
			complete, err = s.sameSnapshot(previous, latest)
			if err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`INSERT INTO history_pending(page_id,author_id,first_edit,last_edit,complete)
			VALUES(?,?,unixepoch(),unixepoch(),?)`, previous.ID, author, complete); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO history_pending_editors VALUES(?,?)", previous.ID, author); err != nil {
		return err
	}
	// Bulk imports resolve their complete hierarchy at the end of publication.
	if previous.Space != 0 {
		if err := s.queueGroupEvent(tx, previous.ID, "published"); err != nil {
			return err
		}
		if err := stagePageWatchEdit(tx, previous, pending); err != nil {
			return err
		}
	}
	if firstVersion {
		if err := captureHistory(tx, previous.ID, author); err != nil {
			return err
		}
		return recordPageWatchSnapshot(tx, previous.ID)
	}
	return nil
}

// Pin the current revision before replacing its content or starting a watch.
// Only a visible difference from the preceding version belongs in a digest.
func (s *Server) pinHistorySnapshot(tx *sql.Tx, page Page, authorID int64) error {
	latest, err := newestSnapshot(tx, page.ID)
	changed := false
	if err == nil {
		same, err := s.sameSnapshot(page, latest)
		if err != nil {
			return err
		}
		changed = !same
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := captureHistory(tx, page.ID, authorID); err != nil {
		return err
	}
	if changed {
		return recordPageWatchSnapshot(tx, page.ID)
	}
	_, err = tx.Exec("DELETE FROM page_watch_pending WHERE page_id=?", page.ID)
	return err
}

// Imported history can reuse the local revision counter. Require the exact
// official document and title for both the UI and the snapshot write.
const officialHistoryID = `SELECT h.id FROM history h
 JOIN history_documents d ON d.history_id=h.id
 JOIN page_documents p ON p.page_id=h.page_id AND p.version=d.version
 WHERE h.page_id=pages.id AND h.revision=pages.revision AND h.title=pages.title
 ORDER BY h.id DESC LIMIT 1`

// Pinning a baseline can be triggered by a reader. Prefer the saved official
// attribution and keep the caller as a fallback for older pages without it.
func captureHistory(tx *sql.Tx, page, fallbackAuthor int64) error {
	res, err := tx.Exec(`INSERT INTO history(id,page_id,author_id,title,html,body,state,revision)
		SELECT (SELECT latest+1 FROM history_number WHERE singleton=1),id,coalesce(
			(SELECT author_id FROM history_pending WHERE page_id=pages.id),
			(SELECT user_id FROM page_updates WHERE page_id=pages.id),
			(SELECT creator_id FROM page_creation WHERE page_id=pages.id),?
		),title,'','','',revision
		FROM pages WHERE id=? AND NOT EXISTS(`+officialHistoryID+`)`, fallbackAuthor, page)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count != 0 {
		historyID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO history_attribution SELECT ?,complete FROM history_pending WHERE page_id=?", historyID, page); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO history_editors SELECT ?,user_id FROM history_pending_editors WHERE page_id=?", historyID, page); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM history_pending WHERE page_id=?", page)
	return err
}

const historyDeadline = `SELECT p.page_id,p.author_id,
	min(p.last_edit+rules.idle_seconds, coalesce((SELECT created FROM history
	 WHERE page_id=p.page_id AND created>p.first_edit-rules.idle_seconds ORDER BY id DESC LIMIT 1),p.first_edit)
	 + settings.interval_minutes*60) AS due
	FROM history_pending p CROSS JOIN history_settings settings CROSS JOIN (SELECT ? AS idle_seconds) rules`

func (s *Server) wakeHistory() {
	select {
	case s.historyWake <- struct{}{}:
	default:
	}
}

func (s *Server) runHistory(ctx context.Context) {
	defer close(s.historyDone)
	for ctx.Err() == nil {
		var due sql.NullInt64
		err := s.db.QueryRowContext(ctx, "SELECT min(due) FROM ("+historyDeadline+")", historyIdleMinutes*60).Scan(&due)
		if err == nil && due.Valid && due.Int64 <= time.Now().Unix() {
			err = s.flushHistory(ctx, time.Now().Unix())
			if err == nil {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		var timer *time.Timer
		var deadline <-chan time.Time
		if err != nil {
			log.Printf("save pending page history: %v", err)
			timer = time.NewTimer(10 * time.Second)
		} else if due.Valid {
			timer = time.NewTimer(time.Until(time.Unix(due.Int64, 0)))
		}
		if timer != nil {
			deadline = timer.C
		}
		select {
		case <-ctx.Done():
		case <-s.historyWake:
		case <-deadline:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (s *Server) flushHistory(ctx context.Context, now int64) error {
	rows, err := s.db.QueryContext(ctx, "SELECT page_id FROM ("+historyDeadline+") WHERE due<=?", historyIdleMinutes*60, now)
	if err != nil {
		return err
	}
	var pages []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, page := range pages {
		err = errors.Join(err, s.flushPageHistory(ctx, now, page))
	}
	return err
}

func (s *Server) flushPageHistory(ctx context.Context, now, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var author int64
	err = tx.QueryRowContext(ctx, "SELECT author_id FROM ("+historyDeadline+") WHERE due<=? AND page_id=?", historyIdleMinutes*60, now, id).Scan(&author)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := scanPage(tx.QueryRow("SELECT "+pageFields+" FROM pages WHERE id=?", id))
	if err != nil {
		return err
	}
	snapshot, err := newestSnapshot(tx, id)
	if err != nil {
		return err
	}
	same, err := s.sameSnapshot(p, snapshot)
	if err != nil {
		return err
	}
	if same {
		if _, err = tx.Exec("DELETE FROM page_watch_pending WHERE page_id=?", id); err == nil {
			_, err = tx.Exec("DELETE FROM history_pending WHERE page_id=?", id)
		}
	} else {
		err = captureHistory(tx, id, author)
		if err == nil {
			err = recordPageWatchSnapshot(tx, id)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

type historyEditor struct {
	Suspended bool   `json:"suspended,omitempty"`
	ID        int64  `json:"id"`
	Name      string `json:"name"`
}

type Version struct {
	Label                     historyLabel `json:"label"`
	Referenced                bool         `json:"referenced,omitempty"`
	Latest                    bool         `json:"latest,omitempty"`
	AuthorSuspended           bool         `json:"authorSuspended,omitempty"`
	ID, Revision, Created     int64
	Author, Title, HTML, Body string
	Editors                   []historyEditor
	EditorsComplete           bool
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	p, err := s.access(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if !p.Abilities.Has("history") {
		return sql.ErrNoRows
	}
	from, to := parseID(r.URL.Query().Get("from")), parseID(r.URL.Query().Get("to"))
	if r.URL.Query().Has("from") || r.URL.Query().Has("to") {
		var exists bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_watch_digests WHERE user_id=? AND page_id=?
			AND from_history_id=? AND to_history_id=? AND available_at<=unixepoch())`, u.ID, p.ID, from, to).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
	}
	// An attachment can point to a snapshot older than the latest 100.
	// Select it within the authorized page, independently of watch comparisons.
	var version int64
	if values, ok := r.URL.Query()["version"]; ok {
		if len(values) != 1 || from != 0 || to != 0 {
			return sql.ErrNoRows
		}
		version, err = strconv.ParseInt(values[0], 10, 64)
		if err != nil || version < 1 {
			return sql.ErrNoRows
		}
		from, to = version, version
	}
	versions, err := s.historyVersions(tx, p.ID, from, to, p.ManagePermissions)
	if err != nil {
		return err
	}
	if version != 0 && len(versions) == 0 {
		return sql.ErrNoRows
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	lookup := newPageTitleLookup(tx, u, site)
	for i := range versions {
		versions[i].HTML, err = lookup.project(versions[i].HTML)
		if err != nil {
			return err
		}
	}
	if r.URL.Query().Get("compare") != "1" {
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, versions)
		return nil
	}
	var currentSnapshot int64
	if err := tx.QueryRow("SELECT coalesce(("+officialHistoryID+"),0) FROM pages WHERE id=?", p.ID).Scan(&currentSnapshot); err != nil {
		return err
	}
	var older []olderHistoryLabel
	if from == 0 && len(versions) == 100 {
		older, err = olderHistoryLabels(tx, p.ID, versions[len(versions)-1].ID)
		if err != nil {
			return err
		}
	}
	var editors []historyEditor
	var complete bool
	var data string
	err = tx.QueryRow(`SELECT h.complete,(SELECT json_group_array(json_object('id',u.id,'name',u.name,'suspended',json(iif(u.id IN (SELECT user_id FROM suspended_users),'true','false'))) ORDER BY u.id)
		FROM history_pending_editors e JOIN users u ON u.id=e.user_id WHERE e.page_id=h.page_id)
		FROM history_pending h WHERE h.page_id=?`, p.ID).Scan(&complete, &data)
	if errors.Is(err, sql.ErrNoRows) {
		editors = []historyEditor{}
		snapshot, err := newestSnapshot(tx, p.ID)
		if errors.Is(err, sql.ErrNoRows) {
			complete = p.Revision == 0
		} else if err != nil {
			return err
		} else if complete, err = s.sameSnapshot(p, snapshot); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err = json.Unmarshal([]byte(data), &editors); err != nil {
		return err
	}
	// A permalink loads only its selected snapshot. Pending editors alone
	// cannot account for intervening archived versions in a comparison.
	if version != 0 && !versions[0].Latest {
		complete = false
	}
	if err = s.loadPage(&p); err != nil {
		return err
	}
	p.HTML, err = lookup.project(p.HTML)
	if err != nil {
		return err
	}
	p.State = ""
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{
		"userId": u.ID, "versions": versions, "olderLabels": older, "current": p, "currentSnapshot": currentSnapshot,
		"currentEditors": editors, "currentEditorsComplete": complete,
	})
	return nil
}

func (s *Server) historyVersions(tx *sql.Tx, page, from, to int64, manager bool) ([]Version, error) {
	window := "ORDER BY h.id DESC LIMIT 100"
	args := []any{manager, page}
	if from > 0 {
		window = "AND h.id BETWEEN ? AND ? ORDER BY h.id DESC"
		args = append(args, from, to)
	}
	rows, err := tx.Query(`SELECT h.id,h.revision,h.created,u.name,u.id IN (SELECT user_id FROM suspended_users),h.title,d.version,coalesce(a.complete,0),
		coalesce(l.name,''),coalesce(l.description,''),coalesce(l.revision,0),`+manualHistoryHold+`,
		CASE WHEN ? THEN `+otherHistoryReferences+` ELSE 0 END,h.id=(SELECT max(id) FROM history WHERE page_id=h.page_id),
		(SELECT json_group_array(json_object('id',m.id,'name',m.name,'suspended',json(iif(m.id IN (SELECT user_id FROM suspended_users),'true','false'))) ORDER BY m.id)
		 FROM history_editors e JOIN users m ON m.id=e.user_id WHERE e.history_id=h.id)
		FROM history h JOIN users u ON u.id=h.author_id JOIN history_documents d ON d.history_id=h.id
		LEFT JOIN history_labels l ON l.history_id=h.id
		LEFT JOIN history_attribution a ON a.history_id=h.id WHERE h.page_id=? `+window, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []Version{}
	for rows.Next() {
		var v Version
		var version, editors string
		if err = rows.Scan(&v.ID, &v.Revision, &v.Created, &v.Author, &v.AuthorSuspended, &v.Title, &version, &v.EditorsComplete,
			&v.Label.Name, &v.Label.Description, &v.Label.Revision, &v.Label.Retained, &v.Referenced, &v.Latest, &editors); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(editors), &v.Editors); err != nil {
			return nil, err
		}
		content, err := s.loadDocument(page, version)
		if err != nil {
			return nil, err
		}
		v.HTML, v.Body = content.HTML, content.Body
		versions = append(versions, v)
	}
	return versions, rows.Err()
}
