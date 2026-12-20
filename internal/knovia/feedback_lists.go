package knovia

import (
	"database/sql"
	"net/http"
	"strconv"
)

type feedbackList struct {
	Items     []feedbackItem `json:"items"`
	Next      int64          `json:"next"`
	Current   int64          `json:"current"`
	Epoch     int64          `json:"epoch"`
	CanSubmit bool           `json:"canSubmit"`
}

func (s *Server) pageFeedback(w http.ResponseWriter, r *http.Request, u User) error {
	return s.listFeedback(w, r, u, false)
}

func (s *Server) spaceFeedback(w http.ResponseWriter, r *http.Request, u User) error {
	return s.listFeedback(w, r, u, true)
}

// Use the writer for a bounded, fresh snapshot after any queued revocation.
// Never scan unrelated spaces or send titles, counts or cursors from a
// different reader's submissions.
func (s *Server) listFeedback(w http.ResponseWriter, r *http.Request, u User, work bool) error {
	q := r.URL.Query()
	if len(q["userId"]) != 1 || q.Get("userId") != strconv.FormatInt(u.ID, 10) {
		return sql.ErrNoRows
	}
	id, cursor := parseID(q.Get("id")), parseID(q.Get("cursor"))
	if q.Has("cursor") && cursor <= 0 || q.Has("id") && (id <= 0 || work || cursor > 0) {
		return invalidSearchFilters
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	out := feedbackList{Items: []feedbackItem{}}
	var page Page
	var handler bool
	var args []any
	query := "SELECT " + feedbackFields + " FROM page_feedback f WHERE "
	if work {
		space := pageID(r)
		_, manager, err := spaceAccess(tx, u, space)
		if err != nil {
			return err
		}
		// Filter trash *before* the limit. A busy trashed page must never
		// hide older active work in the same space.
		query += `f.space_id=? AND f.handler IN (?,?) AND EXISTS(
         SELECT 1 FROM pages p WHERE p.id=f.page_id AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND p.space_id=f.space_id)`
		fallback := u.ID
		if manager {
			fallback = 0
		}
		args = []any{space, u.ID, fallback}
		switch status := q.Get("status"); status {
		case "":
			query += " AND f.status IN ('pending','processing')"
		case "pending", "processing", "fixed", "declined":
			query += " AND f.status=?"
			args = append(args, status)
		default:
			return invalidSearchFilters
		}
	} else {
		page, err = s.live(tx, u, pageID(r), false)
		if err != nil {
			return err
		}
		owner, err := feedbackOwner(tx, page)
		if err != nil {
			return err
		}
		handler = owner == u.ID || owner == 0 && page.ManagePermissions
		out.Current, out.Epoch = page.Revision, page.Epoch
		out.CanSubmit = page.ArchivedAt == 0 && spaceHasManager(tx, page.Space)
		query += "f.page_id=?"
		args = []any{page.ID}
		if handler {
			query += " AND (f.kind<>'helpful' OR f.reader_id=?)"
		} else {
			query += " AND f.reader_id=?"
		}
		args = append(args, u.ID)
		if id != 0 {
			query += " AND f.id=?"
			args = append(args, id)
		}
	}
	if cursor != 0 {
		query += " AND f.id<?"
		args = append(args, cursor)
	}
	rows, err := tx.QueryContext(r.Context(), query+" ORDER BY f.id DESC LIMIT 51", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	checked := map[int64]Page{}
	for rows.Next() {
		var item feedbackItem
		if err = item.scan(rows); err != nil {
			return err
		}
		if work {
			var ok bool
			page, ok = checked[item.Page]
			if !ok {
				page, err = feedbackWorkPage(tx, u, item.Page, pageID(r))
				if err == sql.ErrNoRows {
					continue
				}
				if err != nil {
					return err
				}
				checked[item.Page] = page
			}
			handler = true
		}
		if len(out.Items) == 50 {
			out.Next = out.Items[len(out.Items)-1].ID
			break
		}
		if err = item.project(tx, page, u.ID, handler); err != nil {
			return err
		}
		out.Items = append(out.Items, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if id != 0 && len(out.Items) == 0 {
		return sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	write(w, http.StatusOK, out)
	return nil
}

// A work-list card needs no body, draft metadata or historical content.
// Recheck ownership and inherited permissions once per distinct page.
func feedbackWorkPage(q reader, u User, id, space int64) (Page, error) {
	p := Page{ID: id, Space: space}
	err := q.QueryRow(`SELECT p.title,p.revision,d.version FROM pages p JOIN page_documents d ON d.page_id=p.id
  WHERE p.id=? AND p.space_id=? AND p.deleted=0`, id, space).Scan(&p.Title, &p.Revision, &p.document)
	if err != nil {
		return p, err
	}
	owner, err := feedbackOwner(q, p)
	if err != nil {
		return p, err
	}
	if owner != u.ID && !(owner == 0 && canManagePagePermissions(q, u, space)) {
		return p, sql.ErrNoRows
	}
	return p, nil
}
