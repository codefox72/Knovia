package knovia

import (
	"database/sql"
	"net/http"
)

type reviewOverviewItem struct {
	DraftID    int64        `json:"draftId"`
	PageID     int64        `json:"pageId"`
	Title      string       `json:"title"`
	State      string       `json:"state"`
	Author     reviewPerson `json:"author"`
	Updated    int64        `json:"updated"`
	Approved   int          `json:"approved"`
	Waiting    int          `json:"waiting"`
	AwaitingMe bool         `json:"awaitingMe"`
	IApproved  bool         `json:"iApproved"`
}

type reviewOverview struct {
	CanEdit bool                 `json:"canEdit"`
	Total   int                  `json:"total"`
	Drafts  []reviewOverviewItem `json:"drafts"`
}

func (s *Server) reviewDraftOverview(w http.ResponseWriter, r *http.Request, u User) error {
	scope := r.URL.Query().Get("scope")
	limit := -1
	filter := ""
	switch scope {
	case "", "recent":
		limit = 5
	case "all":
	case "mine":
		filter = " AND coalesce(d.initiator_id,d.author_id)=?"
	case "awaiting":
		filter = ` AND d.state='pending' AND EXISTS(SELECT 1 FROM page_review_round_votes mine
			WHERE mine.round_id=r.id AND mine.user_id=? AND mine.decision='pending')`
	default:
		return problem{400, "未知的草稿筛选条件"}
	}

	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	user, err := activeReviewUser(tx, u.ID)
	if err != nil {
		return err
	}
	space := pageID(r)
	spaceRole, manages, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	accessLevel := func(pageColumn string) string {
		if manages {
			return "2"
		}
		return "(" + choosePagePermissionFor(pageColumn) + `SELECT CASE
			WHEN role='edit' OR EXISTS(SELECT 1 FROM permission_sets ps JOIN json_each(ps.abilities) a
 WHERE instr(','||chosen.role||',',',set:'||ps.id||',')>0 AND a.value='edit') THEN 2
			WHEN role<>'none' AND EXISTS(SELECT 1 FROM page_review_draft_members WHERE page_id=` + pageColumn + ` AND user_id=?) THEN 1
			ELSE 0 END FROM chosen)`
	}
	var permissionArgs []any
	if !manages {

		permissionArgs = []any{user.ID, spaceRole, user.ID}
	}
	args := append(permissionArgs, space)
	if filter != "" {
		args = append(args, user.ID)
	}
	minAccess := 1
	if scope == "awaiting" {
		minAccess = 2
	}
	args = append(args, minAccess, limit, user.ID, user.ID)
	// Restrict the count and preview before joining votes. A shared child is
	// resolved independently of its parent's visibility, as in the page tree.
	rows, err := tx.QueryContext(r.Context(), `WITH matching AS (
		SELECT d.id,listed.id AS page_id,listed.title,coalesce(d.initiator_id,d.author_id) AS author_id,d.state,d.updated,
			r.id AS round_id,r.state AS round_state,`+accessLevel("listed.id")+` AS access
		FROM pages listed JOIN page_review_settings enabled ON enabled.page_id=listed.id
		JOIN page_review_drafts d ON d.page_id=listed.id
		LEFT JOIN page_review_rounds r ON r.id=(
			SELECT id FROM page_review_rounds WHERE draft_id=d.id ORDER BY revision DESC LIMIT 1)
		WHERE listed.space_id=? AND listed.deleted=0 AND d.abandoned_at IS NULL
			AND d.state<>'published'`+filter+`
	), selected AS (
		SELECT *,count(*) OVER () AS total FROM matching WHERE access>=?
		ORDER BY updated DESC,id DESC LIMIT ?
	)
	SELECT s.id,s.page_id,s.title,s.author_id,u.name,u.id IN (SELECT user_id FROM suspended_users),s.updated,s.total,
		CASE WHEN s.state='draft' AND coalesce((
			SELECT kind FROM page_review_comments WHERE draft_id=s.id
				AND kind IN ('return','withdraw','submit','transfer','publish')
				ORDER BY id DESC LIMIT 1),s.round_state) IN ('return','returned')
			THEN 'returned' ELSE s.state END,
		count(*) FILTER (WHERE v.decision='approved'),count(*) FILTER (WHERE v.decision='pending'),
		count(*) FILTER (WHERE s.access=2 AND v.user_id=? AND v.decision='pending'),
		count(*) FILTER (WHERE v.user_id=? AND v.decision='approved')
	FROM selected s JOIN users u ON u.id=s.author_id
	LEFT JOIN page_review_round_votes v ON v.round_id=s.round_id AND s.state='pending'
	GROUP BY s.id ORDER BY s.updated DESC,s.id DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	result := reviewOverview{Drafts: []reviewOverviewItem{}}
	for rows.Next() {
		var item reviewOverviewItem
		if err := rows.Scan(&item.DraftID, &item.PageID, &item.Title, &item.Author.ID, &item.Author.Name, &item.Author.Suspended,
			&item.Updated, &result.Total, &item.State, &item.Approved, &item.Waiting, &item.AwaitingMe, &item.IApproved); err != nil {
			return err
		}
		result.Drafts = append(result.Drafts, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	result.CanEdit = manages || len(result.Drafts) > 0
	if !result.CanEdit {
		args := append([]any{space}, permissionArgs...)
		// In a new space, members with root creation rights can start its first draft.
		args = append(args, allowed(tx, user, 0, space, "create"), space)
		err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(
			SELECT 1 FROM pages listed WHERE listed.space_id=? AND listed.deleted=0 AND `+accessLevel("listed.id")+`>0)
			OR (? AND NOT EXISTS(SELECT 1 FROM pages WHERE space_id=? AND deleted=0))`, args...).Scan(&result.CanEdit)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}
