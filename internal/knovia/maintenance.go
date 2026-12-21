package knovia

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

type maintenanceItem struct {
	linkPosition int64
	ID           int64    `json:"id"`
	Title        string   `json:"title"`
	Updated      int64    `json:"updated"`
	Owner        string   `json:"owner,omitempty"`
	Due          int64    `json:"due,omitempty"`
	Reasons      []string `json:"reasons"`
}
type maintenancePage struct {
	LinkPending bool              `json:"linkPending,omitempty"`
	Items       []maintenanceItem `json:"items"`
	Next        int64             `json:"next"`
}

// Only formatting wrappers around whitespace are known to be empty.
// Unknown content (including diagrams and embedded files) is kept.
func maintenanceBlank(source string) bool {
	t := html.NewTokenizer(strings.NewReader(source))
	for {
		switch t.Next() {
		case html.ErrorToken:
			return t.Err() == io.EOF
		case html.TextToken:
			if len(strings.TrimSpace(string(t.Text()))) != 0 {
				return false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := t.TagName()
			switch string(tag) {
			case "p", "br", "span", "strong", "em", "b", "i", "u", "s", "div", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote":
			default:
				return false
			}
			for more {
				key, _, next := t.TagAttr()
				if strings.HasPrefix(string(key), "data-") && string(key) != "data-knovia-block" && string(key) != "data-knovia-merged" {
					return false
				}
				more = next
			}
		}
	}
}

func (s *Server) maintenance(w http.ResponseWriter, r *http.Request, u User) error {
	q := r.URL.Query()
	space := pageID(r)
	if space <= 0 || u.ID != parseID(q.Get("userId")) {
		return sql.ErrNoRows
	}
	reason := q.Get("reason")
	switch reason {
	case "", "attention", "handover", "pending", "soon", "expired", "owned", "all", "missing", "stale", "empty", "archived", "links":
	default:
		return invalidSearchFilters
	}
	cursor, dir, before := parseID(q.Get("cursor")), parseID(q.Get("directory")), parseID(q.Get("before"))
	if q.Has("cursor") && cursor <= 0 || q.Has("directory") && dir <= 0 || q.Has("before") && before <= 0 {
		return invalidSearchFilters
	}
	owner, tag := searchKey(q.Get("owner")), normalizePageTag(q.Get("tag"))
	ctx := r.Context()
	var release func()
	if r.Method != http.MethodHead && (reason == "all" || reason == "empty") {
		// Keep the file versions selected by our read transaction alive.
		s.documentWrites.RLock()
		release = sync.OnceFunc(s.documentWrites.RUnlock)
		defer release()
	}
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodHead {
		if err = tx.Commit(); err != nil {
			return err
		}
		return s.recheckManagementScope(r, u, space)
	}
	// Restrict the candidate set by space and ID first. Only inspect the
	// body for blank-page checks. For a branch filter walk up from each
	// candidate, stopping on a missing or deleted parent, even on old data.
	query := `SELECT p.id,p.title,p.updated,p.tags,o.page_id IS NOT NULL,
        CASE WHEN ?2 THEN trim(p.body,char(9,10,11,12,13,32,160,12288))='' ELSE 0 END,
        coalesce(d.version,''),EXISTS(SELECT 1 FROM link_queue q WHERE q.page_id=p.id),
        CASE WHEN NOT EXISTS(SELECT 1 FROM link_queue q WHERE q.page_id=p.id)
          THEN coalesce((SELECT l.position FROM link_references l WHERE ` + currentLinkProblem + ` LIMIT 1),0)
          ELSE 0 END,
        CASE WHEN ?3=0 THEN 1 ELSE EXISTS(
          WITH RECURSIVE ancestors(id,parent_id) AS (
            SELECT p.id,p.parent_id
            UNION SELECT a.id,a.parent_id FROM pages a JOIN ancestors b ON a.id=b.parent_id
              WHERE a.space_id=?1 AND a.deleted=0
          ) SELECT 1 FROM ancestors WHERE id=?3) END
        FROM pages p LEFT JOIN page_owners o ON o.page_id=p.id AND o.enabled=1
        LEFT JOIN page_documents d ON d.page_id=p.id WHERE p.deleted=0 AND p.space_id=?1`
	if reason == "archived" {
		query += " AND p.id IN (SELECT page_id FROM page_archives)"
	} else {
		query += " AND p.id NOT IN (SELECT page_id FROM page_archives)"
	}
	args := []any{space, reason == "all" || reason == "empty", dir}
	if q.Has("selected") {
		// A conflict can leave checked pages beyond the first scan. Recheck
		// only these IDs under the same filters, with the same 50-page cap.
		raw := strings.Split(q.Get("selected"), ",")
		if cursor != 0 || len(raw) > 50 {
			return invalidSearchFilters
		}
		ids := make([]int64, len(raw))
		for i, value := range raw {
			ids[i] = parseID(value)
			if ids[i] <= 0 {
				return invalidSearchFilters
			}
		}
		selected, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		query += " AND p.id IN (SELECT value FROM json_each(?4))"
		args = append(args, string(selected))
	} else if cursor != 0 {
		query += " AND p.id<?4"
		args = append(args, cursor)
	}
	now := time.Now().Unix()
	cutoff := now - 180*86400
	// Put a bound on per-request permissions work and file reads, including
	// when most pages are filtered out. A sparse batch may have no matches.
	rows, err := tx.QueryContext(ctx, query+" ORDER BY p.id DESC LIMIT 51", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	result := maintenancePage{Items: []maintenanceItem{}}
	var last int64
	for n := 0; rows.Next(); n++ {
		if n == 50 {
			result.Next = last
			break
		}
		var item maintenanceItem
		var tags, version string
		var hasOwnerPlan bool
		var blank, inBranch, pending bool
		if err = rows.Scan(&item.ID, &item.Title, &item.Updated, &tags, &hasOwnerPlan, &blank, &version, &pending, &item.linkPosition, &inBranch); err != nil {
			return err
		}
		last = item.ID
		result.LinkPending = result.LinkPending || pending
		if !inBranch || (before > 0 && item.Updated >= before) {
			continue
		}
		if tag != "" && !hasPageTag(pageTags(tags), tag) {
			continue
		}
		if hasOwnerPlan {
			v, err := readVerification(tx, Page{ID: item.ID, Space: space}, u.ID, now)
			if err != nil {
				return err
			}
			item.Owner, item.Due = v.OwnerName, v.DueAt
			if v.Status != "valid" || reason == "owned" {
				item.Reasons = append(item.Reasons, v.Status)
			}
		} else {
			item.Reasons = append(item.Reasons, "missing")
		}
		if owner != "" && !strings.Contains(searchKey(item.Owner), owner) {
			continue
		}
		if reason == "archived" {
			item.linkPosition = 0
			item.Reasons = []string{"archived"}
			result.Items = append(result.Items, item)
			continue
		}
		if item.linkPosition > 0 {
			item.Reasons = append(item.Reasons, "links")
		}
		if item.Updated <= cutoff {
			item.Reasons = append(item.Reasons, "stale")
		}
		if blank && (reason == "empty" || reason == "all") {
			if version != "" {
				content, err := s.loadDocument(item.ID, version)
				if err != nil {
					item.Reasons = append(item.Reasons, "unavailable")
					blank = false
				} else {
					blank = maintenanceBlank(content.HTML) && strings.TrimSpace(content.Body) == ""
				}
			}
			if blank {
				item.Reasons = append(item.Reasons, "empty")
			}
		}
		if reason == "owned" {
			if !hasOwnerPlan {
				continue
			}
		} else if reason == "attention" || reason == "" {
			if item.linkPosition == 0 && !slices.Contains(item.Reasons, "handover") && !slices.Contains(item.Reasons, "expired") {
				continue
			}
		} else if reason != "all" && !slices.Contains(item.Reasons, reason) && !slices.Contains(item.Reasons, "unavailable") {
			continue
		}
		if len(item.Reasons) > 0 {
			result.Items = append(result.Items, item)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if release != nil {
		release()
	}
	if err = s.verifyMaintenanceItems(r, u, space, result.Items); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

// The index is only a candidate list. Never expose the target itself, or
// changes to a page outside this space through the presence of a result.
const currentLinkProblem = `l.page_id=p.id AND l.revision=p.revision
 AND l.epoch=p.epoch AND l.version=d.version AND l.reason NOT IN ('','archived')
 AND NOT EXISTS(SELECT 1 FROM link_queue q JOIN pages target ON target.id=q.page_id
   WHERE q.page_id=l.target_id AND q.after_source>=0 AND target.space_id=p.space_id)`

func (s *Server) verifyMaintenanceItems(r *http.Request, u User, space int64, items []maintenanceItem) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	for _, item := range items {
		// Recheck every returned title against the live scope. Link rows
		// additionally require the same current problem at that position.
		var current bool
		err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pages p
   WHERE p.id=?1 AND p.space_id=?2 AND p.deleted=0 AND p.title=?3
    AND EXISTS(SELECT 1 FROM page_archives a WHERE a.page_id=p.id)=?4
    AND (?5=0 OR (NOT EXISTS(SELECT 1 FROM link_queue q WHERE q.page_id=p.id)
      AND EXISTS(SELECT 1 FROM page_documents d JOIN link_references l ON l.page_id=d.page_id
        WHERE d.page_id=p.id AND l.position=?5 AND `+currentLinkProblem+`))))`,
			item.ID, space, item.Title, slices.Contains(item.Reasons, "archived"), item.linkPosition).Scan(&current)
		if err != nil {
			return err
		}
		if !current {
			return errBulkChanged
		}
	}
	return nil
}
