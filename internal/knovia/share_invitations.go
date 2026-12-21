package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

type shareCandidate struct {
	AuthorSuspended bool     `json:"authorSuspended,omitempty"`
	ID              int64    `json:"id"`
	Parent          int64    `json:"parent"`
	TreeParent      int64    `json:"treeParent"`
	Depth           int      `json:"depth"`
	ParentTitle     string   `json:"parentTitle,omitempty"`
	ParentTrail     []string `json:"parentTrail,omitempty"`
	Title           string   `json:"title"`
	Author          string   `json:"author"`
	State           string   `json:"state"`
	authorID        int64
}

func readShareCandidates(q reader, item shareRecord, user User) ([]shareCandidate, error) {
	rows, err := q.Query(`WITH RECURSIVE tree(id,parent,depth) AS (
		SELECT id,parent_id,1 FROM pages WHERE parent_id=? AND space_id=? AND deleted=0 AND id NOT IN (SELECT page_id FROM page_archives)
		UNION ALL SELECT p.id,p.parent_id,t.depth+1 FROM tree t JOIN pages p ON p.parent_id=t.id
			WHERE p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives)
	)
	SELECT t.id,t.parent,t.depth,p.title,coalesce(u.id,0),coalesce(u.name,''),EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id),CASE WHEN ? AND g.page_id IS NOT NULL THEN 'included' ELSE coalesce(c.state,'available') END
	FROM tree t JOIN pages p ON p.id=t.id
	LEFT JOIN page_creation pc ON pc.page_id=p.id LEFT JOIN users u ON u.id=pc.creator_id
	LEFT JOIN share_selected_chapters g ON g.share_id=? AND g.page_id=p.id
	LEFT JOIN share_page_consents c ON c.share_id=? AND c.page_id=p.id AND c.author_id=u.id
	ORDER BY t.depth,p.sort,p.id`, item.PageID, item.space, item.space, item.manager, item.ID, item.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type visiblePage struct {
		parent, listedAncestor int64
		title                  string
	}
	visible := map[int64]visiblePage{item.PageID: {listedAncestor: item.PageID}}
	pages := []shareCandidate{}
	for rows.Next() {
		var p shareCandidate
		if err := rows.Scan(&p.ID, &p.Parent, &p.Depth, &p.Title, &p.authorID, &p.Author, &p.AuthorSuspended, &p.State); err != nil {
			return nil, err
		}
		parent, ok := visible[p.Parent]
		if !ok {
			continue
		}
		if !item.manager {
			view, _, err := checkedPageRights(q, user, p.ID, item.space)
			if err != nil {
				return nil, err
			}
			if !view {
				continue
			}
		}
		p.TreeParent = parent.listedAncestor
		if (!item.manager && p.authorID == 0) || (p.authorID == user.ID && (!item.manager || !item.SelectedOnly)) {
			visible[p.ID] = visiblePage{p.Parent, p.TreeParent, p.Title}
			continue
		}
		visible[p.ID] = visiblePage{p.Parent, p.ID, p.Title}
		p.ParentTitle = parent.title
		for id := p.Parent; id != p.TreeParent; id = visible[id].parent {
			p.ParentTrail = append(p.ParentTrail, visible[id].title)
		}
		slices.Reverse(p.ParentTrail)
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

func requestShareConsents(tx *sql.Tx, shareID int64, candidates []shareCandidate, selected []int64) error {
	byID := make(map[int64]*shareCandidate, len(candidates))
	for i := range candidates {
		byID[candidates[i].ID] = &candidates[i]
	}
	recipients := map[int64]bool{}
	for _, id := range selected {
		p, ok := byID[id]
		if !ok {
			return sql.ErrNoRows
		}
		if p.State != "available" {
			continue
		}
		_, err := tx.Exec(`INSERT INTO share_page_consents(share_id,page_id,author_id,state) VALUES(?,?,?,'pending')`, shareID, id, p.authorID)
		if err != nil {
			return err
		}
		p.State = "pending"
		recipients[p.authorID] = true
	}
	for user := range recipients {
		// Replacing the grouped alert gives the expanded batch a fresh generation.
		// A retry that adds no new page preserves both its ID and its read status.
		if _, err := tx.Exec("DELETE FROM share_invite_alerts WHERE share_id=? AND user_id=?", shareID, user); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO share_invite_alerts(share_id,user_id) VALUES(?,?)", shareID, user); err != nil {
			return err
		}
	}
	return nil
}

func addSelectedChapters(tx *sql.Tx, item shareRecord, pages []shareCandidate, selected []int64, expectedAvailable bool) ([]int64, error) {
	before, err := item.chaptersInScope(tx, "")
	if err != nil {
		return nil, err
	}
	candidates := make(map[int64]*shareCandidate, len(pages))
	for i := range pages {
		candidates[pages[i].ID] = &pages[i]
	}
	for _, id := range selected {
		p := candidates[id]
		if p == nil {
			return nil, sql.ErrNoRows
		}
		if p.State == "included" {
			continue
		}
		if expectedAvailable && p.State != "available" {
			return nil, problem{409, "子页面的分享状态已变化，请重新加载后选择"}
		}
		if _, err := tx.Exec("INSERT INTO share_selected_chapters(share_id,page_id) VALUES(?,?)", item.ID, id); err != nil {
			return nil, err
		}
		p.State = "included"
	}
	chapters, err := item.chaptersInScope(tx, "")
	if err != nil {
		return nil, err
	}
	visible := publicChapterIDs(chapters)
	for _, id := range selected {
		if !visible[id] {
			return nil, problem{409, "请同时选择尚未分享的上级页面，或从该子页单独创建链接"}
		}
	}
	for _, p := range before {
		delete(visible, p.ID)
	}
	var published []int64
	for _, p := range chapters {
		if visible[p.ID] {
			published = append(published, p.ID)
		}
	}
	return published, nil
}

type shareSelection struct {
	Pages             []int64
	Action            string
	ExpectedAvailable bool `json:"expectedAvailable,omitempty"`
}

func (in shareSelection) apply(tx *sql.Tx, item shareRecord, pages []shareCandidate, request string) ([]int64, error) {
	switch in.Action {
	case "add":
		if !item.manager {
			return nil, problem{403, "需要工作区管理员或本空间管理员权限"}
		}
		if len(in.Pages) > 0 {
			published, err := addSelectedChapters(tx, item, pages, in.Pages, in.ExpectedAvailable)
			if err == nil && len(published) > 0 {
				err = item.auditChapters(tx, item.CreatorID, published, "published", request)
			}
			return published, err
		}
	case "", "invite":
		if item.manager {
			return nil, problem{409, "当前身份可以直接加入子页面，请重新打开分享设置"}
		}
		return nil, requestShareConsents(tx, item.ID, pages, in.Pages)
	default:
		return nil, problem{400, "子页分享操作无效"}
	}
	return nil, nil
}

func (s *Server) shareCandidates(w http.ResponseWriter, r *http.Request, user User) error {
	var in struct {
		shareSelection
		ExpectedIndexable *bool
	}
	if r.Method == http.MethodPost {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=? AND x.user_id=?", pageID(r), user.ID))
	if err != nil {
		return err
	}
	if item.Fixed || !item.Descendants || !item.active(tx) {
		return sql.ErrNoRows
	}
	pages, err := readShareCandidates(tx, item, user)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPost {
		policy, err := readSharePolicy(tx, item.space)
		if err != nil {
			return err
		}
		if err = policy.validate(item.ExpiresAt, item.PasswordProtected); err != nil {
			return err
		}
		if in.ExpectedIndexable != nil && *in.ExpectedIndexable != item.Indexable {
			return problem{409, "分享的索引设置已变化，请重新打开分享设置"}
		}
		published, err := in.apply(tx, item, pages, rand.Text())
		if err != nil {
			return err
		}
		if err := item.notifyPublished(tx, published); err != nil {
			return err
		}
	}
	if shareDeadlinePassed(item.ExpiresAt) {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]any{"pages": pages})
	return nil
}

type shareInvitationPage struct {
	HistoryID  int64  `json:"historyId,omitempty"`
	Revision   int64  `json:"revision"`
	CanHistory bool   `json:"canHistory"`
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	State      string `json:"state"`
	Unreadable bool   `json:"unreadable,omitempty"`
}

type shareInvitationView struct {
	Fixed             bool                  `json:"fixed,omitempty"`
	PasswordProtected bool                  `json:"passwordProtected"`
	ExpiresAt         int64                 `json:"expiresAt"`
	ShareID           int64                 `json:"shareId"`
	InvitationID      int64                 `json:"invitationId"`
	Title             string                `json:"title"`
	Sharer            string                `json:"sharer"`
	Indexable         bool                  `json:"indexable"`
	Pages             []shareInvitationPage `json:"pages"`
}

// New approvals require a current descendant path readable by the sharer.
func invitationPageInScope(q reader, item shareRecord, page int64, needSharerRead bool) (bool, error) {
	rows, err := q.Query(pageAncestors+`SELECT p.id,p.space_id,p.deleted FROM ancestors a JOIN pages p ON p.id=a.id
		WHERE a.depth <= (SELECT depth FROM ancestors WHERE id=?)`, page, item.PageID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	sharer := User{ID: item.CreatorID, Admin: item.creatorAdmin}
	inScope := false
	for rows.Next() {
		var id, space int64
		var deleted bool
		if err := rows.Scan(&id, &space, &deleted); err != nil {
			return false, err
		}
		if deleted || space != item.space {
			return false, nil
		}
		if needSharerRead {
			if view, _ := pageRights(q, sharer, id, space); !view {
				return false, nil
			}
		}
		inScope = true
	}
	return inScope, rows.Err()
}

// Check only records prefiltered by the management query. A raw pending
// decision can survive a temporary access loss or a move out of the branch.
// Keep that decision for extension checks, but show it only if actionable.
func (item shareRecord) hasPendingInvitation(q reader) (bool, error) {
	if (!item.Descendants && !item.Fixed) || item.Paused || item.PageID == 0 || shareDeadlinePassed(item.ExpiresAt) {
		return false, nil
	}
	if item.Fixed {
		entries, err := item.fixedEntries(q, false)
		if err != nil {
			return false, err
		}
		for _, p := range entries {
			if p.State == "pending" && p.present && p.current {
				return true, nil
			}
		}
		return false, nil
	}
	rows, err := q.Query(`SELECT p.id,c.author_id FROM share_page_consents c
        JOIN pages p ON p.id=c.page_id
        JOIN page_creation pc ON pc.page_id=p.id AND pc.creator_id=c.author_id
        JOIN share_invite_alerts a ON a.share_id=c.share_id AND a.user_id=c.author_id
        WHERE c.share_id=? AND c.state='pending' AND p.space_id=? AND p.id<>? AND p.deleted=0`, item.ID, item.space, item.PageID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var page, author int64
		if err := rows.Scan(&page, &author); err != nil {
			return false, err
		}
		read, _, err := checkedPageRights(q, User{ID: author}, page, item.space)
		if err != nil {
			return false, err
		}
		if !read {
			continue
		}
		live, err := invitationPageInScope(q, item, page, true)
		if err != nil || live {
			return live, err
		}
	}
	return false, rows.Err()
}

func readShareInvitation(q reader, item shareRecord, user User, firstPageOnly bool) (shareInvitationView, error) {
	view := shareInvitationView{PasswordProtected: item.PasswordProtected, ExpiresAt: item.ExpiresAt, ShareID: item.ID, Sharer: item.CreatorName, Title: user.lang.text("站外分享"), Indexable: item.Indexable, Pages: []shareInvitationPage{}}
	if (!item.Descendants && !item.Fixed) || shareDeadlinePassed(item.ExpiresAt) {
		return view, sql.ErrNoRows
	}
	if err := q.QueryRow("SELECT id FROM share_invite_alerts WHERE share_id=? AND user_id=?", item.ID, user.ID).Scan(&view.InvitationID); err != nil {
		return view, err
	}
	if allowed, _ := pageRights(q, user, item.PageID, item.space); allowed {
		view.Title = item.Title
	}
	if item.Fixed {
		view.Fixed = true
		entries, err := item.fixedEntries(q, false)
		if err != nil {
			return view, err
		}
		active := item.creatorCanShare(q)
		for _, p := range entries {
			if p.author != user.ID || !p.present || p.State == "missing" || (p.State == "pending" && (!active || !p.current)) {
				continue
			}
			ops, _, err := memberAbilities(q, user, p.ID, item.space)
			if err != nil {
				return view, err
			}
			canHistory := ops.Has("history")
			page := shareInvitationPage{ID: p.ID, HistoryID: p.HistoryID, Title: p.Title, Revision: p.Revision, State: p.State, CanHistory: canHistory}
			if !canHistory && !p.current {
				page.Title = user.lang.text("已无权查看的页面")
				page.Unreadable = true
			}
			view.Pages = append(view.Pages, page)
			if firstPageOnly {
				break
			}
		}
		if len(view.Pages) == 0 {
			return view, sql.ErrNoRows
		}
		return view, nil
	}
	active := item.active(q)
	rows, err := q.Query(`SELECT p.id,p.title,c.state FROM share_page_consents c JOIN pages p ON p.id=c.page_id
		JOIN page_creation pc ON pc.page_id=p.id AND pc.creator_id=c.author_id
		WHERE c.share_id=? AND c.author_id=? AND p.space_id=? AND p.id<>? AND p.deleted=0
		ORDER BY p.sort,p.id`, item.ID, user.ID, item.space, item.PageID)
	if err != nil {
		return view, err
	}
	defer rows.Close()
	for rows.Next() {
		var p shareInvitationPage
		if err := rows.Scan(&p.ID, &p.Title, &p.State); err != nil {
			return view, err
		}
		allowed, _ := pageRights(q, user, p.ID, item.space)
		switch p.State {
		case "approved", "withdrawn":
			// An author can retract an existing grant even while the page is
			// outside the shared tree or the author's read access is paused.
			if !allowed {
				p.Unreadable = true
				p.Title = user.lang.text("已无权查看的页面")
			}
		default:
			pending := p.State == "pending"
			if !allowed || (pending && !active) {
				continue
			}
			inScope, err := invitationPageInScope(q, item, p.ID, pending)
			if err != nil {
				return view, err
			}
			if !inScope {
				continue
			}
		}
		view.Pages = append(view.Pages, p)
		if firstPageOnly {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return view, err
	}
	if len(view.Pages) == 0 {
		return view, sql.ErrNoRows
	}
	return view, nil
}

type shareDecision struct {
	PageID int64  `json:"pageId"`
	State  string `json:"state"`
}

func decideShareConsents(tx *sql.Tx, item shareRecord, view *shareInvitationView, author int64, decisions []shareDecision) error {
	pages := make(map[int64]*shareInvitationPage, len(view.Pages))
	for i := range view.Pages {
		pages[view.Pages[i].ID] = &view.Pages[i]
	}
	submitted := make(map[int64]string, len(decisions))
	request := rand.Text()
	changed := make(map[string]int)
	var published []publicChapter
	if slices.ContainsFunc(decisions, func(d shareDecision) bool { return d.State == "withdrawn" }) && item.active(tx) {
		var err error
		published, err = item.chaptersInScope(tx, "")
		if err != nil {
			return err
		}
	}
	for _, d := range decisions {
		p := pages[d.PageID]
		if p == nil {
			return sql.ErrNoRows
		}
		var requiredState string
		switch d.State {
		case "approved", "declined":
			requiredState = "pending"
		case "withdrawn":
			requiredState = "approved"
		default:
			return problem{400, "请选择有效的分享授权操作"}
		}
		if previous, exists := submitted[d.PageID]; exists && previous != d.State {
			return problem{400, "同一页面只能提交一个决定"}
		}
		submitted[d.PageID] = d.State
		if p.State == d.State {
			continue
		}
		if p.State != requiredState {
			return problem{409, "授权状态已变化，请刷新后再试"}
		}
		if _, err := tx.Exec(`UPDATE share_page_consents SET state=?
			WHERE share_id=? AND page_id=? AND author_id=? AND state=?`, d.State, view.ShareID, p.ID, author, p.State); err != nil {
			return err
		}
		if err := item.auditPage(tx, author, p.ID, p.HistoryID, d.State, request); err != nil {
			return err
		}
		p.State = d.State
		changed[d.State]++
	}
	if len(changed) == 0 {
		return nil
	}
	if changed["withdrawn"] > 0 && item.PasswordProtected {
		if _, err := tx.Exec("UPDATE external_shares SET access_generation=access_generation+1 WHERE id=?", item.ID); err != nil {
			return err
		}
	}
	if err := item.notifyDecisions(tx, author, changed, published); err != nil {
		return err
	}
	if item.Fixed {
		if err := item.auditSummary(tx, author, "share.consent", "historyId,state", request); err != nil {
			return err
		}
		if !item.Prepared && changed["withdrawn"] > 0 {
			return item.trimFixedAfterDecision(tx, author, request)
		}
		return nil
	}
	if changed["approved"]+changed["declined"] > 0 {
		fields := fmt.Sprintf("approved:%d,declined:%d", changed["approved"], changed["declined"])
		if err := item.auditSummary(tx, author, "share.decision", fields, request); err != nil {
			return err
		}
	}
	if n := changed["withdrawn"]; n > 0 {
		return item.auditSummary(tx, author, "share.withdraw", fmt.Sprintf("withdrawn:%d", n), request)
	}
	return nil
}

func (s *Server) shareInvitation(w http.ResponseWriter, r *http.Request, user User) error {
	var in struct {
		InvitationID int64 `json:"invitationId"`
		Decisions    []struct {
			shareDecision
			HistoryID int64 `json:"historyId"`
		} `json:"decisions"`
	}
	if r.Method == http.MethodPatch {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", pageID(r)))
	if err != nil {
		return err
	}
	view, err := readShareInvitation(tx, item, user, false)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPatch {
		if in.InvitationID != view.InvitationID {
			return problem{409, "分享邀请已更新，请刷新后再试"}
		}
		decisions := make([]shareDecision, len(in.Decisions))
		versions := map[int64]int64{}
		for _, page := range view.Pages {
			versions[page.ID] = page.HistoryID
		}
		for i, d := range in.Decisions {
			if item.Fixed && (d.HistoryID == 0 || d.HistoryID != versions[d.PageID]) {
				return staleDelivery
			}
			decisions[i] = d.shareDecision
		}
		if err := decideShareConsents(tx, item, &view, user.ID, decisions); err != nil {
			return err
		}
	}
	if shareDeadlinePassed(item.ExpiresAt) {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, view)
	return nil
}

func (s *Server) myShareInvitations(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	where := "WHERE x.id IN (SELECT share_id FROM share_invite_alerts WHERE user_id=?)"
	args := []any{user.ID}
	if r.URL.Query().Has("space") {
		space := parseID(r.URL.Query().Get("space"))
		if space <= 0 {
			return problem{400, "请选择有效的空间"}
		}
		where += " AND x.space_id=?"
		args = append(args, space)
	}
	items, err := listShares(tx, where+" ORDER BY x.created DESC,x.id DESC", args...)
	if err != nil {
		return err
	}
	invitations := []shareInvitationView{}
	for _, item := range items {
		view, err := readShareInvitation(tx, item, user, false)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		invitations = append(invitations, view)
	}
	write(w, http.StatusOK, map[string]any{"invitations": invitations})
	return nil
}
