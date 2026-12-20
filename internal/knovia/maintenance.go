package knovia

import (
	"database/sql"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

type maintenanceItem struct {
	ID      int64    `json:"id"`
	Title   string   `json:"title"`
	Updated int64    `json:"updated"`
	Owner   string   `json:"owner,omitempty"`
	Due     int64    `json:"due,omitempty"`
	Reasons []string `json:"reasons"`
}
type maintenancePage struct {
	Items []maintenanceItem `json:"items"`
	Next  int64             `json:"next"`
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
	case "", "attention", "handover", "pending", "soon", "expired", "all", "missing", "stale", "empty":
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
	// Only live pages in the selected space can enter the recursive set.
	// UNION terminates even if an old import contained a cycle.
	query := `SELECT p.id,p.title,p.updated,p.tags,o.page_id IS NOT NULL,trim(p.body,char(9,10,11,12,13,32,160,12288))='',coalesce(d.version,'')
        FROM pages p LEFT JOIN page_owners o ON o.page_id=p.id AND o.enabled=1
        LEFT JOIN page_documents d ON d.page_id=p.id
        WHERE p.deleted=0 AND p.space_id=?1 AND (?2=0 OR p.id<?2) AND (?3=0 OR p.updated<?3)`
	args := []any{space, cursor, before}
	if dir > 0 {
		query += ` AND p.id IN (WITH RECURSIVE branch(id) AS (
            SELECT id FROM pages WHERE id=?4 AND space_id=?1 AND deleted=0
            UNION SELECT c.id FROM pages c JOIN branch b ON c.parent_id=b.id WHERE c.space_id=?1 AND c.deleted=0
            ) SELECT id FROM branch)`
		args = append(args, dir)
	}
	now := time.Now().Unix()
	cutoff := now - 180*86400
	switch reason {
	case "missing":
		query += " AND o.page_id IS NULL"
	case "stale":
		query += " AND p.updated<=?"
		args = append(args, cutoff)
	case "empty":
		query += " AND trim(p.body,char(9,10,11,12,13,32,160,12288))=''"
	case "all":
	default:
		query += " AND o.page_id IS NOT NULL"
	}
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
		var blank bool
		if err = rows.Scan(&item.ID, &item.Title, &item.Updated, &tags, &hasOwnerPlan, &blank, &version); err != nil {
			return err
		}
		last = item.ID
		if tag != "" && !hasPageTag(pageTags(tags), tag) {
			continue
		}
		if hasOwnerPlan {
			v, err := readVerification(tx, Page{ID: item.ID, Space: space}, u.ID, now)
			if err != nil {
				return err
			}
			item.Owner, item.Due = v.OwnerName, v.DueAt
			if v.Status != "valid" {
				item.Reasons = append(item.Reasons, v.Status)
			}
		} else {
			item.Reasons = append(item.Reasons, "missing")
		}
		if owner != "" && !strings.Contains(searchKey(item.Owner), owner) {
			continue
		}
		if item.Updated <= cutoff {
			item.Reasons = append(item.Reasons, "stale")
		}
		if blank && (reason == "empty" || reason == "all") {
			if version != "" {
				content, err := s.loadDocument(item.ID, version)
				if err != nil {
					return err
				}
				blank = maintenanceBlank(content.HTML) && strings.TrimSpace(content.Body) == ""
			}
			if blank {
				item.Reasons = append(item.Reasons, "empty")
			}
		}
		if reason == "attention" || reason == "" {
			if !slices.Contains(item.Reasons, "handover") && !slices.Contains(item.Reasons, "expired") {
				continue
			}
		} else if reason != "all" && !slices.Contains(item.Reasons, reason) {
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
	if err = s.recheckManagementScope(r, u, space); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}
