package knovia

import (
	"crypto/rand"
	"database/sql"
	"log"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A label is descriptive, not a storage hold. Keep its revision after removal
// so a stale dialog cannot recreate it or overwrite another member's edit.
// Like space_number, the high-water mark survives purges. On upgrade, also
// reserve IDs referenced by audit events whose snapshots no longer exist.
const historyLabelSchema = `
CREATE TABLE IF NOT EXISTS history_number(singleton INTEGER PRIMARY KEY CHECK(singleton=1), latest INTEGER NOT NULL);
INSERT INTO history_number(singleton,latest)
 SELECT 1,coalesce((SELECT max(object_id) FROM audit_events WHERE object_type='history'),0)
 WHERE NOT EXISTS(SELECT 1 FROM history_number);
UPDATE history_number SET latest=max(latest,(SELECT coalesce(max(id),0) FROM history)) WHERE singleton=1;
CREATE TRIGGER IF NOT EXISTS track_history_number AFTER INSERT ON history BEGIN
 UPDATE history_number SET latest=max(latest,new.id) WHERE singleton=1;
END;
CREATE TABLE IF NOT EXISTS history_labels(
 history_id INTEGER PRIMARY KEY REFERENCES history(id) ON DELETE CASCADE,
 page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
 name TEXT NOT NULL, description TEXT NOT NULL, revision INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS history_label_name ON history_labels(page_id,name) WHERE name<>'';
CREATE INDEX IF NOT EXISTS history_labels_page ON history_labels(page_id,history_id);
CREATE TABLE IF NOT EXISTS history_holds(
 history_id INTEGER NOT NULL REFERENCES history(id) ON DELETE CASCADE,
 kind TEXT NOT NULL, reference_id INTEGER NOT NULL,
 PRIMARY KEY(history_id,kind,reference_id)
);`

// Share these checks with expiration. Only the manager sees whether another
// reference exists. No watch identities, private drafts or external IDs leave SQL.
const otherHistoryReferences = `(
 EXISTS(SELECT 1 FROM page_review_drafts d WHERE d.page_id=h.page_id AND d.base_revision=h.revision)
 OR EXISTS(SELECT 1 FROM page_watch_digests WHERE from_history_id=h.id OR to_history_id=h.id)
 OR EXISTS(SELECT 1 FROM page_watches WHERE page_id=h.page_id AND last_history_id=h.id)
 OR EXISTS(SELECT 1 FROM history_holds WHERE history_id=h.id AND (kind<>'manual' OR reference_id<>0)
 AND (kind<>'fixed' OR EXISTS(SELECT 1 FROM external_shares x WHERE x.id=reference_id AND (x.expires_at=0 OR x.expires_at>unixepoch()))))
)`
const manualHistoryHold = `EXISTS(SELECT 1 FROM history_holds WHERE history_id=h.id AND kind='manual' AND reference_id=0)`

type historyLabel struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Revision    int64  `json:"revision"`
	Retained    bool   `json:"retained,omitempty"`
}

type historyLabelChange struct {
	UserID        int64 `json:"userId"`
	ID            int64
	Current       *int64
	LabelRevision int64
	Name          *string
	Description   string
	Remove        bool
	Retain        *bool
}

// Labels outside the normal comparison window can still be selected without
// loading additional document bodies or changing editor attribution ranges.
type olderHistoryLabel struct {
	ID, Revision int64
	Name         string
}

func olderHistoryLabels(tx *sql.Tx, page, before int64) ([]olderHistoryLabel, error) {
	rows, err := tx.Query(`SELECT h.id,h.revision,l.name FROM history_labels l JOIN history h ON h.id=l.history_id AND h.page_id=l.page_id
 WHERE l.page_id=? AND l.history_id<? AND (l.name<>'' OR `+manualHistoryHold+`) ORDER BY l.history_id DESC`, page, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []olderHistoryLabel
	for rows.Next() {
		var label olderHistoryLabel
		if err := rows.Scan(&label.ID, &label.Revision, &label.Name); err != nil {
			return nil, err
		}
		out = append(out, label)
	}
	return out, rows.Err()
}

func (s *Server) updateHistoryLabel(w http.ResponseWriter, r *http.Request, u User) error {
	var change historyLabelChange
	r.Body = maxRequestBody(w, r.Body, 16<<10)
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if change.UserID != u.ID {
		return sql.ErrNoRows
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if !p.Abilities.Has("history") || !p.Abilities.Has("properties") {
		return sql.ErrNoRows
	}
	reject := func(reason error) error {
		tx.Rollback()
		// Rejections are rate-limited and identify only the authorized page.
		_, err := s.db.ExecContext(r.Context(), `INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
   SELECT ?1,?2,?3,'web','page',?4,'history.label.update','rejected',?5,'label'
   WHERE NOT EXISTS(SELECT 1 FROM audit_events WHERE space_id=?2 AND actor_id=?3 AND created>unixepoch()-60
    AND action='history.label.update' AND result='rejected')`, rand.Text(), p.Space, u.ID, p.ID, rand.Text())
		if err != nil && r.Context().Err() == nil {
			log.Print("failed to record history label rejection")
		}
		return reason
	}
	if change.Retain != nil && !p.ManagePermissions {
		return reject(sql.ErrNoRows)
	}
	if change.Current != nil {
		if change.ID != 0 || change.Name == nil || change.Remove {
			return reject(problem{400, "请求格式无效"})
		}
		if p.Revision != *change.Current {
			return reject(problem{409, "正式版本已变化，请重新打开版本历史"})
		}
		// Snapshot only the persisted official document, never the source editor or
		// a private review draft. Preserve existing attribution and watch semantics.
		if err := s.pinHistorySnapshot(tx, p, u.ID); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT ("+officialHistoryID+") FROM pages WHERE id=?", p.ID).Scan(&change.ID); err != nil {
			return err
		}
	}
	var label historyLabel
	err = tx.QueryRow(`SELECT coalesce(l.name,''),coalesce(l.description,''),coalesce(l.revision,0),`+manualHistoryHold+`
  FROM history h JOIN history_documents d ON d.history_id=h.id LEFT JOIN history_labels l ON l.history_id=h.id
  WHERE h.id=? AND h.page_id=?`, change.ID, p.ID).Scan(&label.Name, &label.Description, &label.Revision, &label.Retained)
	if err != nil {
		return err
	}
	originalName := label.Name
	if change.LabelRevision != label.Revision {
		return reject(problem{409, "版本信息已变化，请重新打开版本历史"})
	}
	if change.Name != nil {
		label.Name = strings.TrimSpace(*change.Name)
		label.Description = strings.TrimSpace(change.Description)
		if change.Remove || label.Name == "" || utf8.RuneCountInString(label.Name) > 80 || strings.IndexFunc(label.Name, unicode.IsControl) >= 0 {
			return reject(problem{400, "请填写不超过 80 字的单行版本名称"})
		}
		if utf8.RuneCountInString(label.Description) > 300 {
			return reject(problem{400, "说明不能超过 300 字"})
		}
		var duplicate bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM history_labels WHERE page_id=? AND name=? AND history_id<>?)", p.ID, label.Name, change.ID).Scan(&duplicate); err != nil {
			return err
		}
		if duplicate {
			return reject(problem{409, "本页已有同名版本"})
		}
	} else if change.Remove {
		label.Name, label.Description = "", ""
	} else if change.Retain == nil || change.Description != "" {
		return reject(problem{400, "请求格式无效"})
	}
	label.Revision++
	_, err = tx.Exec(`INSERT INTO history_labels(history_id,page_id,name,description,revision) VALUES(?,?,?,?,?)
  ON CONFLICT(history_id) DO UPDATE SET name=excluded.name,description=excluded.description,revision=excluded.revision`, change.ID, p.ID, label.Name, label.Description, label.Revision)
	if err != nil {
		return err
	}
	if label.Name != "" && label.Name != originalName {
		if err = s.queueGroupEvent(tx, p.ID, "version"); err != nil {
			return err
		}
	}
	fields := "name,description"
	if change.Retain != nil {
		fields = "name,description,retention"
		if change.Name == nil && !change.Remove {
			fields = "retention"
		}
		label.Retained = *change.Retain
		if label.Retained {
			_, err = tx.Exec("INSERT OR IGNORE INTO history_holds VALUES(?,'manual',0)", change.ID)
		} else {
			_, err = tx.Exec("DELETE FROM history_holds WHERE history_id=? AND kind='manual' AND reference_id=0", change.ID)
		}
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
  VALUES(?,?,?,'web','history',?,'history.label.update','success',?,?)`, rand.Text(), p.Space, u.ID, change.ID, rand.Text(), fields)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"id": change.ID, "label": label})
	return nil
}
