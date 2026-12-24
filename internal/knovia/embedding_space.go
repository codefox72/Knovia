package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
)

type embeddingPage struct {
	ID       int64  `json:"id"`
	Parent   int64  `json:"parent"`
	Title    string `json:"title"`
	Selected bool   `json:"selected"`
}
type embeddingSpaceView struct {
	Revision string          `json:"revision"`
	Enabled  bool            `json:"enabled"`
	Retained bool            `json:"retained"`
	Paused   bool            `json:"paused"`
	Files    bool            `json:"files"`
	Pages    []embeddingPage `json:"pages"`
	Target   string          `json:"target"`
	External bool            `json:"external"`
	Meter    embeddingMeter  `json:"meter"`
	Reports  bool            `json:"reports"`
	Waiting  string          `json:"waiting"`
	Counts   map[string]int  `json:"counts"`
	Failed   []string        `json:"failed"`
}
type embeddingTarget struct {
	Page, Owner int64
	File, Stamp string
}

func (v *embeddingService) spaceView(tx *sql.Tx, space int64) (embeddingSpaceView, error) {
	out := embeddingSpaceView{Counts: map[string]int{}, Pages: []embeddingPage{}}
	if v == nil {
		return out, nil
	}
	out.Target = v.model.model + " · " + v.model.endpoint
	out.External = v.model.external != nil
	out.Reports = v.Reports
	var rev string
	err := tx.QueryRow("SELECT revision,paused,enabled,include_files FROM embedding_spaces WHERE space_id=?", space).Scan(&rev, &out.Paused, &out.Enabled, &out.Files)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Retained = rev != "" && !out.Enabled
	out.Revision = digest(fmt.Sprintf("%s/%d/%s", v.conn.ref, space, rev))
	if out.Meter, _, err = v.meter(tx, space); err != nil {
		return out, err
	}
	if out.Waiting, err = v.budget(tx, space, true); err != nil {
		return out, err
	}
	rows, err := tx.Query(`SELECT p.id,coalesce(p.parent_id,0),p.title,j.id IS NOT NULL
 FROM pages p JOIN page_documents d ON d.page_id=p.id
 LEFT JOIN embedding_jobs j ON j.page_id=p.id AND j.file='' AND j.space_id=p.space_id
 WHERE p.space_id=? AND p.deleted=0 AND p.id NOT IN(SELECT page_id FROM page_archives) ORDER BY p.sort,p.id`, space)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var row embeddingPage
		if err = rows.Scan(&row.ID, &row.Parent, &row.Title, &row.Selected); err != nil {
			return out, err
		}
		out.Pages = append(out.Pages, row)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.Query(`SELECT CASE WHEN j.stamp!=j.current_stamp THEN 'pending' ELSE j.status END,coalesce(f.name,p.title)
 FROM embedding_current j JOIN pages p ON p.id=j.page_id LEFT JOIN files f ON f.id=j.file WHERE j.space_id=?`, space)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var status, title string
		if err = rows.Scan(&status, &title); err != nil {
			return out, err
		}
		out.Counts[status]++
		if status == "failed" && len(out.Failed) < 20 {
			out.Failed = append(out.Failed, title)
		}
	}
	return out, rows.Err()
}

// Only current formal pages selected at preview time may enter the queue.
// An attachment must have both its owner and a direct referring page selected.
func embeddingSelection(tx *sql.Tx, space int64, pages []int64, files bool) ([]embeddingTarget, int64, error) {
	wanted := map[int64]bool{}
	for _, id := range pages {
		wanted[id] = true
	}
	if len(wanted) == 0 {
		return nil, 0, problem{400, "请至少选择一个页面"}
	}
	rows, err := tx.Query(`SELECT p.id,d.version||'/'||p.revision||'/'||coalesce(p.parent_id,0),length(p.title)+length(p.body)
 FROM pages p JOIN page_documents d ON d.page_id=p.id WHERE p.space_id=? AND p.deleted=0
 AND p.id NOT IN(SELECT page_id FROM page_archives) ORDER BY p.id`, space)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var targets []embeddingTarget
	var chars int64
	for rows.Next() {
		var t embeddingTarget
		var size int64
		if err = rows.Scan(&t.Page, &t.Stamp, &size); err != nil {
			return nil, 0, err
		}
		if wanted[t.Page] {
			t.Owner = t.Page
			targets = append(targets, t)
			chars += size
		}
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(targets) != len(wanted) {
		return nil, 0, changedConnection
	}
	if !files {
		return targets, chars, nil
	}
	rows, err = tx.Query(`SELECT c.source,c.owner,c.file_id,j.id||'/'||j.digest,length(j.body)
 FROM current_attachment_text c JOIN attachment_text_jobs j USING(file_id)
 WHERE c.space_id=? AND j.status='success' AND j.parser=? AND (SELECT enabled FROM attachment_text_settings)
 ORDER BY c.file_id,c.source`, space, textParserVersion)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	last := ""
	for rows.Next() {
		var t embeddingTarget
		var size int64
		if err = rows.Scan(&t.Page, &t.Owner, &t.File, &t.Stamp, &size); err != nil {
			return nil, 0, err
		}
		if t.File != last && wanted[t.Page] && wanted[t.Owner] {
			last = t.File
			targets = append(targets, t)
			chars += size
		}
	}
	return targets, chars, rows.Err()
}

func (s *Server) spaceEmbeddings(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	if space <= 0 {
		return sql.ErrNoRows
	}
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Action, Revision, Preview     string
		Pages                         []int64
		Files, Approve, AllowExternal bool
	}
	update := r.Method == "PUT"
	if r.Method != "GET" {
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
	}
	db := s.readers
	if update {
		db = s.db
	}
	tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	v := s.embeddings.Load()
	if !v.current(tx) {
		return changedConnection
	}
	view, err := v.spaceView(tx, space)
	if err != nil {
		return err
	}
	if r.Method == "GET" {
		write(w, 200, view)
		return nil
	}
	if v == nil || in.Revision != view.Revision {
		return changedConnection
	}
	var targets []embeddingTarget
	if !update || in.Action == "enable" {
		var chars int64
		targets, chars, err = embeddingSelection(tx, space, in.Pages, in.Files)
		if err != nil {
			return err
		}
		key := digest(fmt.Sprintf("%s/%d/%t/%#v", in.Revision, u.ID, in.Files, targets))
		if !update {
			n := 0
			for _, t := range targets {
				if t.File != "" {
					n++
				}
			}
			write(w, 200, map[string]any{"pages": len(targets) - n, "files": n, "characters": chars, "preview": key})
			return nil
		}
		if !in.Approve || view.External && !in.AllowExternal || in.Preview != key {
			return changedConnection
		}
	}
	rev := rand.Text()
	switch in.Action {
	case "enable":
		_, err = tx.Exec(`INSERT INTO embedding_spaces(space_id,authorizer,revision,enabled,include_files) VALUES(?,?,?,1,?)
 ON CONFLICT(space_id) DO UPDATE SET authorizer=excluded.authorizer,revision=excluded.revision,enabled=1,
 include_files=excluded.include_files`, space, u.ID, rev, in.Files)
		if err != nil {
			return err
		}
		// Retain the progress of unchanged items, including after a scope reduction.
		if _, err = tx.Exec("CREATE TEMP TABLE IF NOT EXISTS selected_embeddings(page INTEGER,file TEXT,PRIMARY KEY(page,file)) WITHOUT ROWID; DELETE FROM selected_embeddings"); err != nil {
			return err
		}
		for _, t := range targets {
			if _, err = tx.Exec("INSERT INTO selected_embeddings VALUES(?,?)", t.Page, t.File); err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT OR IGNORE INTO embedding_jobs(space_id,page_id,file,owner) VALUES(?,?,?,?)", space, t.Page, t.File, t.Owner); err != nil {
				return err
			}
		}
		_, err = tx.Exec("DELETE FROM embedding_jobs WHERE space_id=? AND (page_id,file) NOT IN (SELECT page,file FROM selected_embeddings)", space)
	case "disable":
		if !view.Enabled {
			return changedConnection
		}
		_, err = tx.Exec("UPDATE embedding_spaces SET enabled=0,paused=0,revision=? WHERE space_id=?", rev, space)
	case "clear":
		if !view.Retained {
			return changedConnection
		}
		_, err = tx.Exec("DELETE FROM embedding_spaces WHERE space_id=?", space)
	case "pause", "resume", "retry":
		if !view.Enabled {
			return changedConnection
		}
		if in.Action == "retry" {
			if _, err = tx.Exec("UPDATE embedding_jobs SET status='pending' WHERE space_id=? AND status='failed'", space); err != nil {
				return err
			}
		}
		_, err = tx.Exec("UPDATE embedding_spaces SET paused=?,revision=? WHERE space_id=?", in.Action == "pause" || in.Action == "retry" && view.Paused, rev, space)
	default:
		return problem{400, "请求格式无效"}
	}
	if err != nil {
		return err
	}
	if err = recordAuditAction(tx, u.ID, space, "embeddings.space", in.Action); err != nil {
		return err
	}
	view, err = v.spaceView(tx, space)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.wakeEmbeddings()
	write(w, 200, view)
	return nil
}
