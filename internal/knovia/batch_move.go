package knovia

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

var moveConflict = problem{409, "页面、权限或分享范围已变化，请重新预览移动操作"}

type batchMoveRequest struct {
	UserID, Expires      int64
	Space, Parent        *int64
	PageIDs, ExpectedIDs []int64
	Confirm, LargeBranch bool
	Preview              string
}

type moveItem struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Root    int64  `json:"root"`
	Changed bool   `json:"changed"`
	Draft   bool   `json:"draft,omitempty"`
}

type batchMovePlan struct {
	permissionImpact
	Batches []archiveBatch `json:"batches,omitempty"`
	Items   []moveItem     `json:"items,omitempty"`
	Count   int            `json:"count"`
	Tasks   int            `json:"tasks"`
	Drafts  int            `json:"drafts"`
	Bytes   int64          `json:"bytes"`
	Target  string         `json:"target,omitempty"`
	Expires int64          `json:"expires"`

	nodes   []archiveNode
	roots   []int64
	states  []batchPageState
	manager bool
}

func (in batchMoveRequest) branches() archiveRequest {
	return archiveRequest{PageIDs: in.PageIDs, ExpectedIDs: in.ExpectedIDs, Branch: true, LargeBranch: in.LargeBranch}
}

// Check every branch before exposing even an unsigned split. In particular,
// a hidden or archived descendant cannot be inferred from the count.
func (s *Server) readMoveBatch(tx *sql.Tx, r *http.Request, u User, space int64, in batchMoveRequest) (batchMovePlan, error) {
	var out batchMovePlan
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return out, err
	}
	_, manager, err := spaceAccess(tx, u, space)
	if err != nil {
		return out, err
	}
	out.manager = manager
	if *in.Parent != 0 {
		target, err := readBatchPage(tx, space, *in.Parent, u.ID)
		if err != nil {
			return out, err
		}
		out.Target = target.Title
		out.states = append(out.states, target)
	}
	branch := in.branches()
	nodes, err := branch.readNodes(tx, space)
	if err != nil {
		return out, err
	}
	for _, node := range nodes {
		if node.Batch != "" {
			return out, sql.ErrNoRows
		}
	}
	// Compare the caller's expected IDs only after authorization. Otherwise
	// a guessed split could distinguish a hidden child from a missing page.
	branch.ExpectedIDs = nil
	covering, batches, err := branch.selection(nodes)
	if err == archiveConflict {
		return out, moveConflict
	}
	if err != nil {
		return out, err
	}
	moved := make(map[int64]bool)
	for _, node := range nodes {
		if covering[node.ID] != node.ID {
			continue
		}
		p, err := s.live(tx, u, node.ID, false)
		if err != nil {
			return out, err
		}
		if _, _, err = s.checkMoveDestination(tx, u, p, pageChange{Parent: in.Parent}, true); err != nil {
			return out, err
		}
		out.roots = append(out.roots, node.ID)
		moved[node.ID] = node.Parent != *in.Parent
	}
	if in.LargeBranch && (len(nodes) <= 100 || len(in.ExpectedIDs) == 0) {
		return out, moveConflict
	}
	if in.ExpectedIDs != nil {
		if len(in.ExpectedIDs) != len(nodes) {
			return out, moveConflict
		}
		for i, node := range nodes {
			if in.ExpectedIDs[i] != node.ID {
				return out, moveConflict
			}
		}
	}
	out.nodes = nodes
	if len(batches) != 0 {
		out.Count = len(nodes)
		out.Batches = batches
		return out, nil
	}
	for _, node := range nodes {
		state, err := readBatchPage(tx, space, node.ID, u.ID)
		if err != nil {
			return out, err
		}
		out.states = append(out.states, state)
		root := covering[node.ID]
		item := moveItem{ID: node.ID, Title: node.Title, Root: root, Changed: moved[root]}
		if item.Changed {
			if state.Draft != 0 {
				if !manager {
					return out, sql.ErrNoRows
				}
				item.Draft = true
				out.Drafts++
			}
			out.Count++
			out.Bytes += node.Bytes
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// The selection and file versions are frozen before parsing any document.
// Use the same published-task counter as archive, outside the writer.
func (s *Server) moveSnapshot(r *http.Request, u User, space int64, in batchMoveRequest) (batchMovePlan, error) {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return batchMovePlan{}, err
	}
	defer tx.Rollback()
	out, err := s.readMoveBatch(tx, r, u, space, in)
	if err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	var tasks archivePlan
	states := out.states[len(out.states)-len(out.Items):]
	for i, item := range out.Items {
		if item.Changed {
			tasks.Items = append(tasks.Items, archiveItem{ID: item.ID, version: states[i].Version})
		}
	}
	if err = s.countArchiveTasks(r, &tasks); err != nil {
		return out, err
	}
	out.Tasks = tasks.Tasks
	return out, nil
}

// Reuse the move permission savepoint, including the combined scope of
// overlapping ancestor links. The private state is signed, never serialized
// to the caller. A fresh nonce distinguishes a deliberate move after undo.
func (p *batchMovePlan) sign(tx *sql.Tx, u User, space int64, in batchMoveRequest) error {
	members, err := batchMembers(tx, space)
	if err != nil {
		return err
	}
	nonce, _, _ := strings.Cut(in.Preview, ".")
	in.Confirm = false
	in.Preview = nonce
	scope := permissionScope{Space: space, Destination: space, DestinationParent: *in.Parent, Roots: p.roots}
	mutation := []any{in, members, p.nodes, p.states}
	impact, err := permissionImpactPreview(tx, u, "page.move", scope, mutation, func() error {
		for _, item := range p.Items {
			if item.ID != item.Root || !item.Changed {
				continue
			}
			if _, err := tx.Exec("UPDATE pages SET parent_id=nullif(?,0) WHERE id=?", *in.Parent, item.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !p.manager {
		impact.Changes, impact.Kept = nil, nil
	}
	impact.Preview = nonce + "." + impact.Preview
	p.permissionImpact = impact
	p.Expires = in.Expires
	return nil
}

func (s *Server) batchMove(preview bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, u User) (failure error) {
		var in batchMoveRequest
		w.Header().Set("Cache-Control", "private, no-store")
		r.Body = maxRequestBody(w, r.Body, 1<<20)
		if err := read(w, r, &in); err != nil {
			return err
		}
		space := pageID(r)
		if space <= 0 || in.UserID != u.ID {
			return sql.ErrNoRows
		}
		if in.Space != nil && *in.Space != space {
			return problem{409, "不支持跨空间移动"}
		}
		if in.Parent == nil || *in.Parent < 0 {
			return problem{400, "无效的上级页面"}
		}
		branch := in.branches()
		if err := branch.normalize(); err != nil {
			if err == archiveConflict {
				return moveConflict
			}
			return err
		}
		in.PageIDs = branch.PageIDs
		var snapshot batchMovePlan
		if preview {
			var err error
			snapshot, err = s.moveSnapshot(r, u, space, in)
			if err != nil {
				return err
			}
			in.Preview = rand.Text()
			in.Expires = time.Now().Unix() + 300
		} else if !in.Confirm || in.Preview == "" {
			return moveConflict
		}
		tx, finish, err := s.timedWrite(r)
		if err != nil {
			return err
		}
		defer finish()
		out, err := s.readMoveBatch(tx, r, u, space, in)
		if !preview && canEnterSpace(tx, u, space) {
			defer s.auditRejectedChange(r, tx, &failure, u.ID, space, space, "space", "page.move", "parent")
		}
		if err != nil {
			if issue, ok := err.(problem); err == sql.ErrNoRows || ok && (issue.code == 400 || issue.code == 409) {
				return moveConflict
			}
			return err
		}
		var batch string
		if preview {
			if !slices.Equal(snapshot.nodes, out.nodes) || !slices.Equal(snapshot.states, out.states) || snapshot.manager != out.manager {
				return moveConflict
			}
			out.Tasks = snapshot.Tasks
			if len(out.Batches) != 0 {
				finish()
				write(w, 200, out)
				return nil
			}
		} else {
			// Recheck current authority even on a network retry. Audit and changes
			// are committed together, so a receipt cannot duplicate side effects.
			data, err := json.Marshal([]any{"page.move", space, in})
			if err != nil {
				return err
			}
			digest := sha256.Sum256(data)
			batch = hex.EncodeToString(digest[:])
			var count int
			if err = tx.QueryRow("SELECT count(*) FROM audit_events WHERE space_id=? AND actor_id=? AND request_id=? AND action='page.move' AND result='success' AND batch_id=request_id", space, u.ID, batch).Scan(&count); err != nil {
				return err
			}
			if count != 0 {
				finish()
				write(w, 200, map[string]any{"count": count, "batchId": batch})
				return nil
			}
			if len(out.Batches) != 0 || out.Count == 0 || out.Drafts != 0 || in.Expires <= time.Now().Unix() {
				return moveConflict
			}
		}
		if err = out.sign(tx, u, space, in); err != nil {
			return err
		}
		if preview {
			finish()
			write(w, 200, out)
			return nil
		}
		if confirmPermissionImpact(in.Preview, out.permissionImpact) != nil || in.Expires <= time.Now().Unix() {
			return moveConflict
		}
		if err = out.apply(tx, u.ID, space, *in.Parent, batch); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, map[string]any{"count": out.Count, "batchId": batch})
		return nil
	}
}

func (p batchMovePlan) apply(tx *sql.Tx, actor, space, parent int64, batch string) error {
	// Capture and retire visitors before changing any path. Refresh permission
	// dependents once against the final tree, never intermediate moves.
	before, err := (shareAccessChange{space: space}).capture(tx)
	if err != nil {
		return err
	}
	retired := make(map[int64]bool)
	for i, item := range p.Items {
		if item.ID == item.Root && item.Changed && p.nodes[i].Parent != 0 {
			if err = retireBranchVisitors(tx, item.ID, retired); err != nil {
				return err
			}
		}
	}
	for i, item := range p.Items {
		if !item.Changed {
			continue
		}
		fields := "path"
		if item.Root == item.ID {
			fields = fmt.Sprintf("parent:%d->%d", p.nodes[i].Parent, parent)
			if _, err = tx.Exec("UPDATE pages SET parent_id=nullif(?,0),updated=unixepoch() WHERE id=?", parent, item.ID); err != nil {
				return err
			}
			if err = recordPageUpdate(tx, item.ID, actor); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields)
 VALUES(?,?,?,'web','page',?,'page.move','success',?,?,?)`, rand.Text(), space, actor, item.ID, batch, batch, fields); err != nil {
			return err
		}
	}
	if err = revokeChangedShares(tx, space, before); err != nil {
		return err
	}
	return refreshAccessDependents(tx, space)
}

// Only the member picker needs ownership and inherited restrictions. A
// single query covers the whole tree. Never attach a hidden page or infer
// the presence of an inaccessible child from its parent's eligibility.
func projectBatchMoves(tx *sql.Tx, user, space int64, pages []Page) error {
	rows, err := tx.Query(`WITH RECURSIVE restricted(id) AS (
 SELECT p.id FROM pages p JOIN page_restrictions r ON r.page_id=p.id WHERE p.space_id=?1
 UNION SELECT p.id FROM restricted r CROSS JOIN pages p ON p.space_id=?1 AND p.parent_id=r.id
 )
 SELECT p.id,coalesce(c.creator_id=?2,0),r.id IS NOT NULL FROM pages p
 LEFT JOIN page_creation c ON c.page_id=p.id LEFT JOIN restricted r ON r.id=p.id
 WHERE p.space_id=?1 AND p.deleted=0`, space, user)
	if err != nil {
		return err
	}
	defer rows.Close()
	visible := make(map[int64]*Page, len(pages))
	for i := range pages {
		visible[pages[i].ID] = &pages[i]
	}
	for rows.Next() {
		var id int64
		var own, restricted bool
		if err = rows.Scan(&id, &own, &restricted); err != nil {
			return err
		}
		if page := visible[id]; page != nil {
			page.Restricted = restricted
			page.CanMove = own && !restricted && page.Abilities.Has("move") && page.ArchivedAt == 0
		}
	}
	return rows.Err()
}
