package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

// A split is a proposal only. The caller previews each part separately,
// including the exact descendant IDs, before it can get a confirmation.
type archiveBatch struct {
	PageIDs     []int64 `json:"pageIds"`
	ExpectedIDs []int64 `json:"expectedIds"`
	Count       int     `json:"count"`
	LargeBranch bool    `json:"largeBranch"`
}

type archiveNode struct {
	ID, Parent, Policy, Owner, Bytes int64
	Revision, Epoch, Sort            int64
	Title                            string
	Batch                            string
}

func (in *archiveRequest) normalize() error {
	if in.PageID != 0 {
		if in.PageID < 0 || in.PageIDs != nil || in.ExpectedIDs != nil || in.LargeBranch {
			return sql.ErrNoRows
		}
		return nil
	}
	slices.Sort(in.PageIDs)
	in.PageIDs = slices.Compact(in.PageIDs)
	if len(in.PageIDs) == 0 || in.PageIDs[0] <= 0 {
		return sql.ErrNoRows
	}
	if in.LargeBranch && (!in.Branch || len(in.PageIDs) != 1) {
		return archiveConflict
	}
	slices.Sort(in.ExpectedIDs)
	return nil
}

func (in archiveRequest) roots() []int64 {
	if in.PageID != 0 {
		return []int64{in.PageID}
	}
	return in.PageIDs
}

// Walk the union once, including previously archived intermediates. A
// restore can cross one of them only to reach its own original batch.
// Explicitly checked roots from different archive dates stay independent.
func (in archiveRequest) readNodes(tx *sql.Tx, space int64) ([]archiveNode, error) {
	roots := in.roots()
	data, err := json.Marshal(roots)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`WITH RECURSIVE branch(id) AS (
 SELECT id FROM pages WHERE id IN (SELECT value FROM json_each(?1)) AND space_id=?3 AND deleted=0
 UNION SELECT p.id FROM branch b CROSS JOIN pages p ON p.parent_id=b.id WHERE ?2 AND p.space_id=?3 AND p.deleted=0)
 SELECT b.id,p.title,p.revision,p.epoch,p.sort,coalesce(p.parent_id,0),coalesce(a.batch_id,''),coalesce(v.revision,0),coalesce(o.revision,0),
 (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE page_id=b.id AND space_id=?3)
 FROM branch b JOIN pages p ON p.id=b.id LEFT JOIN page_archives a ON a.page_id=b.id
 LEFT JOIN page_review_settings_versions v ON v.page_id=b.id LEFT JOIN page_owners o ON o.page_id=b.id ORDER BY b.id`,
		string(data), in.Branch, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []archiveNode
	for rows.Next() {
		var node archiveNode
		if err = rows.Scan(&node.ID, &node.Title, &node.Revision, &node.Epoch, &node.Sort, &node.Parent, &node.Batch, &node.Policy, &node.Owner, &node.Bytes); err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return nodes, nil
}

// While walking a path, keep the first selected ancestor for each original
// archive batch. Each node is visited once even when every ancestor is
// checked. Do not rely on ID ordering, since a parent may have moved.
func (in archiveRequest) selection(nodes []archiveNode) (map[int64]int64, []archiveBatch, error) {
	roots := in.roots()
	selected := make(map[int64]bool, len(roots))
	for _, id := range roots {
		selected[id] = true
	}
	present := make(map[int64]bool, len(nodes))
	found := 0
	for _, node := range nodes {
		present[node.ID] = true
		if selected[node.ID] {
			if (node.Batch != "") != in.Restore {
				return nil, nil, archiveConflict
			}
			found++
		}
	}
	if found != len(roots) {
		return nil, nil, sql.ErrNoRows
	}

	children := make(map[int64][]int)
	for i, node := range nodes {
		parent := node.Parent
		if !in.Branch || !present[parent] {
			parent = 0
		}
		children[parent] = append(children[parent], i)
	}
	path := make(map[string]int64)
	covering := make(map[int64]int64, len(nodes))
	var visit func(int64)
	visit = func(parent int64) {
		for _, i := range children[parent] {
			node := &nodes[i]
			start := selected[node.ID] && path[node.Batch] == 0
			if start {
				path[node.Batch] = node.ID
			}
			covering[node.ID] = path[node.Batch]
			visit(node.ID)
			if start {
				delete(path, node.Batch)
			}
		}
	}
	visit(0)
	if len(covering) != len(nodes) {
		return nil, nil, archiveConflict
	}

	grouped := make(map[int64][]int64)
	var affected []int64
	for _, node := range nodes {
		if root := covering[node.ID]; root != 0 {
			grouped[root] = append(grouped[root], node.ID)
			affected = append(affected, node.ID)
		}
	}
	if in.ExpectedIDs != nil && !slices.Equal(in.ExpectedIDs, affected) {
		return nil, nil, archiveConflict
	}
	if len(affected) <= 100 || in.PageID != 0 || in.LargeBranch {
		return covering, nil, nil
	}

	var batches []archiveBatch
	for _, id := range roots {
		ids := grouped[id]
		if len(ids) == 0 {
			continue
		}
		if len(batches) == 0 || batches[len(batches)-1].Count+len(ids) > 100 {
			batches = append(batches, archiveBatch{LargeBranch: len(ids) > 100})
		}
		part := &batches[len(batches)-1]
		part.PageIDs = append(part.PageIDs, id)
		part.ExpectedIDs = append(part.ExpectedIDs, ids...)
		part.Count += len(ids)
	}
	return covering, batches, nil
}

// Task counting can take time. Recheck the returned projection on the writer,
// including unsigned split suggestions, without parsing any documents here.
func (s *Server) recheckArchivePreview(r *http.Request, u User, space int64, in archiveRequest, out archivePlan) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	nodes, err := in.readNodes(tx, space)
	if err != nil {
		return err
	}
	if !slices.Equal(nodes, out.nodes) {
		return archiveConflict
	}
	for _, link := range out.Shares {
		if err = link.recheck(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}
