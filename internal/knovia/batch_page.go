package knovia

import "database/sql"

// Archive branches and overlapping links can refer to the same live page.
// Keep the original state only during the read phase of this transaction.
// The subject affects group rules even when the effective role is unchanged.
type batchPageKey struct{ space, page, subject int64 }

type batchPageSnapshot struct {
	tx    *sql.Tx
	pages map[batchPageKey]batchPageState
}

func newArchivePageSnapshot(tx *sql.Tx) batchPageSnapshot {
	return batchPageSnapshot{tx: tx, pages: make(map[batchPageKey]batchPageState)}
}

func (s batchPageSnapshot) read(space, id, subject int64) (batchPageState, error) {
	key := batchPageKey{space, id, subject}
	if state, ok := s.pages[key]; ok {
		return state, nil
	}
	state, err := readBatchPage(s.tx, space, id, subject)
	if err == nil && s.pages != nil {
		s.pages[key] = state
	}
	return state, err
}

// This state is signed by the caller, never returned as the preview payload.
// Rules contain private ACL entries. A custom role can change in place, so
// include every referenced set along this path, even if another grant wins.
type batchPageState struct {
	ID, Revision, Epoch, Draft  int64
	Title, Tags, Version, Rules string
}

func readBatchPage(q reader, space, id, subject int64) (batchPageState, error) {
	return readBatchPageState(q, space, id, subject, false)
}

func readBatchPageState(q reader, space, id, subject int64, deleted bool) (batchPageState, error) {
	state := batchPageState{ID: id}
	err := q.QueryRow(pageAncestors+`,
 roles(role) AS (
  SELECT default_role FROM spaces WHERE id=?2
  UNION SELECT role FROM page_default_permissions JOIN ancestors ON page_id=id
  UNION SELECT role FROM page_user_grants JOIN ancestors ON page_id=id
  UNION SELECT role FROM page_group_grants JOIN ancestors ON page_id=id
 )
 SELECT p.title,p.tags,p.revision,p.epoch,coalesce(d.version,''),
 coalesce((SELECT id FROM page_review_drafts WHERE page_id=p.id AND state<>'published' AND abandoned_at IS NULL),0),
 json_array(
  (SELECT default_role FROM spaces WHERE id=?2),
  (SELECT json_group_array(json_array(id,abilities) ORDER BY id)
   FROM permission_sets WHERE space_id=?2 AND id IN
   (SELECT cast(substr(role,5) AS INTEGER) FROM roles WHERE role GLOB 'set:[0-9]*')),
  (SELECT json_group_array(json_array(a.id,(SELECT sort FROM pages WHERE id=a.id),
   (SELECT role FROM page_default_permissions WHERE page_id=a.id),
   (SELECT json_group_array(json_array(user_id,role) ORDER BY user_id) FROM page_user_grants WHERE page_id=a.id),
   (SELECT json_group_array(json_array(g.group_id,g.role,
    (SELECT json_group_array(user_id ORDER BY user_id) FROM group_users WHERE group_id=g.group_id
     AND user_id IN (?3,(SELECT owner_id FROM page_owners WHERE page_id=p.id))))
    ORDER BY g.group_id) FROM page_group_grants g WHERE page_id=a.id)
  ) ORDER BY depth) FROM ancestors a))
 FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
 WHERE p.id=?1 AND p.space_id=?2 AND p.deleted=?4`, id, space, subject, deleted).
		Scan(&state.Title, &state.Tags, &state.Revision, &state.Epoch, &state.Version, &state.Draft, &state.Rules)
	return state, err
}

// Include group changes even when another grant masks their current effect.
func batchMembers(tx *sql.Tx, space int64) (string, error) {
	var members string
	err := tx.QueryRow(`SELECT json_group_array(json_array(m.user_id,s.user_id IS NULL,g.user_id IS NOT NULL,
   EXISTS(SELECT 1 FROM space_bans WHERE space_id=m.space_id AND user_id=m.user_id),
   (SELECT json_group_array(group_id ORDER BY group_id) FROM group_users WHERE user_id=m.user_id))
   ORDER BY m.user_id) FROM space_memberships m
   LEFT JOIN suspended_users s ON s.user_id=m.user_id LEFT JOIN active_managers g USING(space_id,user_id)
   WHERE m.space_id=?1`, space).Scan(&members)
	return members, err
}
