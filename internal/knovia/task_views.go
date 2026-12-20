package knovia

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type taskView struct {
	cycle int64
	taskPlan
	taskBody
	PageID      int64  `json:"pageId"`
	SpaceID     int64  `json:"spaceId"`
	Revision    int64  `json:"revision"`
	Epoch       int64  `json:"epoch"`
	Title       string `json:"title"`
	Block       string `json:"block"`
	CanCheck    bool   `json:"canCheck"`
	CanFeedback bool   `json:"canFeedback,omitempty"`
	Feedback    bool   `json:"feedback"`
	Name        string `json:"name,omitempty"`
	Action      string `json:"action,omitempty"`
	Review      bool   `json:"review,omitempty"`
}

type taskMember struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	CanCheck bool   `json:"canCheck"`
}

const taskActive = `p.deleted=0 AND NOT EXISTS(SELECT 1 FROM page_archives WHERE page_id=p.id)
 AND EXISTS(SELECT 1 FROM active_spaces WHERE id=p.space_id)`

func (s *Server) myPageTasks(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	result, err := assignedTasks(tx, u)
	if err != nil {
		return err
	}
	write(w, 200, map[string]any{"items": result, "count": len(result), "today": time.Now().Format(time.DateOnly)})
	return nil
}

func assignedTasks(tx *sql.Tx, u User) ([]taskView, error) {
	rows, err := tx.Query(`SELECT c.id,p.id,p.space_id,p.title,p.revision,p.epoch,t.block,t.text,t.due,t.remind,
 f.cycle IS NOT NULL, EXISTS(SELECT 1 FROM page_review_settings WHERE page_id=p.id)
 FROM published_tasks t JOIN pages p ON p.id=t.page_id
 JOIN task_cycles c ON c.page_id=t.page_id AND c.block=t.block AND c.active=1
 LEFT JOIN task_feedback f ON f.cycle=c.id
 WHERE t.assignee=? AND t.done=0 AND `+taskActive+` ORDER BY t.due='',t.due,p.id,t.block`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Rights are identical for every assignment on a page within this
	// authenticated read transaction. Never retain them across snapshots.
	type access struct{ read, edit, feedback bool }
	checked := map[int64]access{}
	result := []taskView{}
	for rows.Next() {
		var v taskView
		if err = rows.Scan(&v.cycle, &v.PageID, &v.SpaceID, &v.Title, &v.Revision, &v.Epoch, &v.Block, &v.Text, &v.Due, &v.Remind, &v.Feedback, &v.Review); err != nil {
			return nil, err
		}
		rights, ok := checked[v.PageID]
		if !ok {
			rights.read, rights.edit, err = checkedPageRights(tx, u, v.PageID, v.SpaceID)
			if err != nil {
				return nil, err
			}
			rights.feedback = rights.read && !rights.edit && spaceHasManager(tx, v.SpaceID)
			checked[v.PageID] = rights
		}
		if !rights.read {
			continue
		}
		v.CanCheck, v.CanFeedback = rights.edit, rights.feedback
		v.Assignee = u.ID
		result = append(result, v)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func taskMembers(tx *sql.Tx, p Page) ([]taskMember, error) {
	rows, err := tx.Query("SELECT u.id,u.name FROM space_memberships m JOIN users u ON u.id=m.user_id WHERE m.space_id=? ORDER BY u.name,u.id", p.Space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []taskMember{}
	for rows.Next() {
		var m taskMember
		if err = rows.Scan(&m.ID, &m.Name); err != nil {
			return nil, err
		}
		read, edit, err := checkedPageRights(tx, User{ID: m.ID}, p.ID, p.Space)
		if err != nil {
			return nil, err
		}
		if read {
			m.CanCheck = edit
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func taskPreview(tx *sql.Tx, p Page, plans taskPlans, facts taskFacts) ([]taskView, error) {
	out := []taskView{}
	for id, a := range plans {
		v := taskView{taskPlan: a, taskBody: facts[id], Block: id, PageID: p.ID, SpaceID: p.Space, Revision: p.Revision, Epoch: p.Epoch}
		read, edit, err := checkedPageRights(tx, User{ID: a.Assignee}, p.ID, p.Space)
		if err != nil {
			return nil, err
		}
		if read {
			v.CanCheck = edit
			if err = tx.QueryRow("SELECT name FROM users WHERE id=?", a.Assignee).Scan(&v.Name); err != nil {
				return nil, err
			}
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_feedback f JOIN task_cycles c ON f.cycle=c.id
    WHERE c.active=1 AND c.page_id=? AND c.block=? AND f.user_id=?)`, p.ID, id, a.Assignee).Scan(&v.Feedback); err != nil {
				return nil, err
			}
		} else {
			v.Assignee = 0
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b taskView) int { return strings.Compare(a.Block, b.Block) })
	return out, nil
}

func (s *Server) pageTasks(w http.ResponseWriter, r *http.Request, u User) error {
	// Pin the current version before taking the snapshot, then release
	// before enumerating members. Draft content lives entirely in SQLite.
	draftView := r.URL.Query().Has("draftId")
	release := sync.OnceFunc(s.documentWrites.RUnlock)
	if !draftView {
		s.documentWrites.RLock()
		defer release()
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	if draftView {
		draft, err := activePageReviewDraft(tx, p.ID)
		if err != nil {
			return err
		}
		if draft.ID != parseID(r.URL.Query().Get("draftId")) {
			return sql.ErrNoRows
		}
		data, err := readReviewPage(tx, p, u, draft)
		if err != nil {
			return err
		}
		p = data.Page
		p.tasks, err = readDraftTasks(tx, draft.ID)
		if err != nil {
			return err
		}
	} else {
		if err = s.loadPage(&p); err != nil {
			return err
		}
		release()
	}
	facts, err := taskBlocks(p.HTML)
	if err != nil {
		return err
	}
	items, err := taskPreview(tx, p, p.tasks, facts)
	if err != nil {
		return err
	}
	members, err := taskMembers(tx, p)
	if err != nil {
		return err
	}
	write(w, 200, map[string]any{"items": items, "members": members, "revision": p.Revision, "epoch": p.Epoch, "review": p.ReviewEnabled})
	return nil
}

type taskRestore struct {
	ID              int64
	PreviewTasks    bool
	Revision, Epoch *int64
	TaskFormat      int
}

func (s *Server) previewTaskRestore(tx *sql.Tx, w http.ResponseWriter, p Page, in taskRestore, content documentContent) error {
	if err := s.loadPage(&p); err != nil {
		return err
	}
	items, err := taskImpact(tx, p, content)
	if err != nil {
		return err
	}
	write(w, 200, map[string]any{"items": items, "revision": p.Revision, "epoch": p.Epoch})
	return nil
}

func taskImpact(tx *sql.Tx, p Page, content documentContent) ([]taskView, error) {
	if len(p.tasks)+len(content.Tasks) == 0 {
		return []taskView{}, nil
	}
	old, err := taskBlocks(p.HTML)
	if err != nil {
		return nil, err
	}
	next, err := taskBlocks(content.HTML)
	if err != nil {
		return nil, err
	}
	plans := taskPlans{}
	for id, a := range p.tasks {
		if _, ok := content.Tasks[id]; !ok {
			plans[id] = a
			next[id] = old[id]
		}
	}
	for id, a := range content.Tasks {
		if p.tasks[id] != a || old[id] != next[id] {
			plans[id] = a
		}
	}
	items, err := taskPreview(tx, p, plans, next)
	if err != nil {
		return nil, err
	}
	for i, v := range items {
		action := "update"
		if _, ok := content.Tasks[v.Block]; !ok {
			action = "remove"
		} else if _, ok = p.tasks[v.Block]; !ok {
			action = "assign"
		}
		items[i].Action = action
	}
	return items, nil
}
