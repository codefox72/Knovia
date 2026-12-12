package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

type pageReviewAction struct {
	Action   string `json:"action"`
	User     int64  `json:"user"`
	DraftID  int64  `json:"draftId"`
	Revision int64  `json:"revision"`
	Note     string `json:"note"`
	Text     string `json:"text"`
	Section  string `json:"section"`
}

func (s *Server) actOnPageReview(w http.ResponseWriter, r *http.Request, u User) error {
	var in pageReviewAction
	if err := read(w, r, &in); err != nil {
		return err
	}
	in.Note = strings.TrimSpace(in.Note)
	in.Text = strings.TrimSpace(in.Text)
	in.Section = strings.TrimSpace(in.Section)
	if utf8.RuneCountInString(in.Note) > 4000 || utf8.RuneCountInString(in.Text) > 4000 || utf8.RuneCountInString(in.Section) > 240 {
		return problem{400, "请缩短审阅意见或段落名称"}
	}
	if in.DraftID <= 0 || in.Revision <= 0 {
		return problem{400, "请指定审阅草稿和版本"}
	}
	if in.Action == "publish" {
		s.documentWrites.RLock()
		defer s.documentWrites.RUnlock()
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if in.Action == "transfer" {
		return s.transferPageReview(w, r, tx, u, in)
	}
	page, user, draft, role, err := s.accessPageReviewDraft(tx, r, u)
	if errors.Is(err, sql.ErrNoRows) && page.Writable {
		if canReadPageReviewAlert(tx, user, page.ID, in.DraftID, "reviewResult") {
			return problem{409, "该审阅草稿已处理，请刷新页面"}
		}
	}
	if err != nil {
		return err
	}
	if draft.ID != in.DraftID || draft.Revision != in.Revision {
		return problem{409, "审阅草稿已变化，请刷新后重试"}
	}

	var recipients []int64
	switch in.Action {
	case "invite":
		err = inviteReviewParticipant(tx, page, user, draft, role, in.User)
	case "submit":
		err = submitPageReview(tx, page, user, draft, role, in)
	case "withdraw", "return":
		err = reopenPageReview(tx, user, draft, role, in)
	case "publish":
		if !role.reviewer {
			return problem{403, "只有此稿的审阅人可以批准发布"}
		}
		if draft.State != "pending" || role.author || role.collaborator {
			return problem{409, "此稿当前不可批准发布"}
		}
		page, recipients, err = s.publishPageReview(tx, page, user, draft, role, in)
	case "comment":
		if in.Text == "" {
			return problem{400, "请输入审阅留言"}
		}
		err = addReviewComment(tx, draft, user.ID, "comment", in.Text, in.Section)
	default:
		return problem{400, "未知的审阅操作"}
	}
	if err != nil {
		return err
	}
	if err = writePageReviewStatus(w, tx, page, user, 200); err != nil {
		return err
	}
	if in.Action == "publish" {
		s.collab.publish(page.ID, revisionNotice{Revision: page.Revision, Epoch: page.Epoch})
		if len(recipients) > 0 {
			go s.mailPageMentions(page, user, recipients)
		}
		s.cleanupDeletedSpaceFiles()
	}
	return nil
}

func inviteReviewParticipant(tx *sql.Tx, p Page, u User, draft reviewDraft, role reviewRole, id int64) error {
	if !role.author {
		return problem{403, "只有草稿发起人可以邀请协作者"}
	}
	if draft.State != "draft" {
		return problem{409, "待审草稿暂不可邀请协作者"}
	}
	if id == draft.AuthorID {
		return problem{400, "当前发起人已经可以编辑草稿"}
	}
	if _, err := currentReviewEditor(tx, p.ID, id); errors.Is(err, sql.ErrNoRows) {
		return problem{400, "请选择当前可以编辑此页面的成员"}
	} else if err != nil {
		return err
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO page_review_participants VALUES(?,?)", draft.ID, id)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	return addPageReviewAlert(tx, draft, id, u.ID, "reviewInvite")
}

func submitPageReview(tx *sql.Tx, p Page, u User, draft reviewDraft, role reviewRole, in pageReviewAction) error {
	if !role.author {
		return problem{403, "只有草稿发起人可以送审"}
	}
	if draft.State != "draft" {
		return problem{409, "当前草稿已送审"}
	}
	reviewer, err := currentReviewEditor(tx, p.ID, in.User)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{400, "请选择当前可以编辑此页面的审阅人"}
	}
	if err != nil {
		return err
	}
	reviewerRole, err := pageReviewRole(tx, reviewer, draft)
	if err != nil {
		return err
	}
	var contributed bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM page_review_editors WHERE draft_id=? AND user_id=?)",
		draft.ID, reviewer.ID).Scan(&contributed); err != nil {
		return err
	}
	if reviewerRole.author || reviewerRole.collaborator || contributed {
		return problem{400, "审阅人须独立于草稿发起人和协作者"}
	}
	if _, err = tx.Exec(`UPDATE page_review_drafts SET state='pending',reviewer_id=?,note=?,section=?,
		revision=revision+1,updated=unixepoch() WHERE id=?`, reviewer.ID, in.Note, in.Section, draft.ID); err != nil {
		return err
	}
	draft.Revision++
	draft.ReviewerID = reviewer.ID
	if err = addReviewComment(tx, draft, u.ID, "submit", in.Note, in.Section); err != nil {
		return err
	}
	return addPageReviewAlert(tx, draft, reviewer.ID, u.ID, "reviewRequest")
}

func reopenPageReview(tx *sql.Tx, u User, draft reviewDraft, role reviewRole, in pageReviewAction) error {
	if in.Action == "withdraw" && !role.author {
		return problem{403, "只有草稿发起人可以撤回"}
	}
	if in.Action == "return" && !role.reviewer {
		return problem{403, "只有此稿的审阅人可以退回"}
	}
	if draft.State != "pending" {
		return problem{409, "此稿当前未在审阅中"}
	}
	if in.Action == "return" && in.Note == "" {
		return problem{400, "请输入退回意见"}
	}
	if _, err := tx.Exec(`UPDATE page_review_drafts SET state='draft',revision=revision+1,epoch=epoch+1,
		updated=unixepoch() WHERE id=?`, draft.ID); err != nil {
		return err
	}
	if err := clearPageReviewRequest(tx, draft.ID); err != nil {
		return err
	}
	draft.Revision++
	if err := addReviewComment(tx, draft, u.ID, in.Action, in.Note, in.Section); err != nil {
		return err
	}
	if in.Action == "return" {
		return addPageReviewAlert(tx, draft, draft.AuthorID, u.ID, "reviewResult")
	}
	return nil
}

func (s *Server) transferPageReview(w http.ResponseWriter, r *http.Request, tx *sql.Tx, u User, in pageReviewAction) error {
	page, manager, err := s.reviewPage(tx, r, u, false)
	if err != nil {
		return err
	}
	if !page.ManagePermissions {
		return problem{403, "只有工作区或空间管理员可以转交审阅草稿"}
	}
	if !page.ReviewEnabled {
		return problem{409, "此页面尚未启用审阅"}
	}
	draft, err := activePageReviewDraft(tx, page.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{409, "此页面当前没有可转交的草稿"}
	}
	if err != nil {
		return err
	}
	if draft.ID != in.DraftID || draft.Revision != in.Revision {
		return problem{409, "审阅草稿已变化，请刷新后重试"}
	}
	if _, err = currentReviewEditor(tx, page.ID, draft.AuthorID); err == nil {
		return problem{409, "原作者仍可编辑此页面"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	recipient, err := currentReviewEditor(tx, page.ID, in.User)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{400, "请选择当前可以编辑此页面的接手人"}
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE page_review_drafts SET author_id=?,reviewer_id=NULL,state='draft',note='',section='',
		revision=revision+1,epoch=epoch+1,updated=unixepoch() WHERE id=?`, recipient.ID, draft.ID); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM page_review_participants WHERE draft_id=? AND user_id=?", draft.ID, recipient.ID); err != nil {
		return err
	}
	if err = clearPageReviewRequest(tx, draft.ID); err != nil {
		return err
	}
	draft.AuthorID = recipient.ID
	draft.Revision++
	if err = addReviewComment(tx, draft, manager.ID, "transfer", in.Note, in.Section); err != nil {
		return err
	}
	if manager.ID != recipient.ID {
		if err = addPageReviewAlert(tx, draft, recipient.ID, manager.ID, "reviewInvite"); err != nil {
			return err
		}
	}
	return writePageReviewStatus(w, tx, page, manager, 200)
}

func (s *Server) publishPageReview(tx *sql.Tx, page Page, u User, draft reviewDraft, role reviewRole, in pageReviewAction) (Page, []int64, error) {
	if page.Revision != draft.BaseRevision {
		return page, nil, problem{409, "正式版本已经变化，无法发布此草稿"}
	}
	data, err := readReviewPage(tx, page, u, draft, role)
	if err != nil {
		return page, nil, err
	}
	if err = captureHistory(tx, page.ID, u.ID); err != nil {
		return page, nil, err
	}
	if err = promoteReviewFiles(tx, draft, data.HTML); err != nil {
		return page, nil, err
	}
	// The editor seeds the new epoch from the exact HTML shown in review.
	// Client-provided Yjs and text can differ from that representation.
	page.Title, page.HTML, page.Body, page.State = data.Title, data.HTML, data.Body, ""
	if page.HTML != "" {
		page.Body = plain(page.HTML)
	}
	if err = s.storePage(tx, page.ID, page.Title, page.HTML, page.Body, page.State); err != nil {
		return page, nil, err
	}
	err = tx.QueryRow(`UPDATE pages SET title=?,body=?,revision=revision+1,epoch=epoch+1,updated=unixepoch()
		WHERE id=? RETURNING revision,epoch,updated`, page.Title, page.Body, page.ID).
		Scan(&page.Revision, &page.Epoch, &page.Updated)
	if err != nil {
		return page, nil, err
	}
	if err = recordPageUpdate(tx, page.ID, u.ID); err != nil {
		return page, nil, err
	}
	if err = updateLinks(tx, page.ID, page.HTML); err != nil {
		return page, nil, err
	}
	recipients, err := saveMentions(tx, page, u.ID, page.HTML)
	if err != nil {
		return page, nil, err
	}
	if err = captureReviewPublication(tx, page.ID, draft.ID, u.ID); err != nil {
		return page, nil, err
	}
	if _, err = tx.Exec(`UPDATE page_review_drafts SET state='published',revision=revision+1,
		html='',body='',yjs='',updated=unixepoch() WHERE id=?`, draft.ID); err != nil {
		return page, nil, err
	}
	if err = clearPageReviewRequest(tx, draft.ID); err != nil {
		return page, nil, err
	}
	draft.Revision++
	if err = addReviewComment(tx, draft, u.ID, "publish", in.Note, in.Section); err != nil {
		return page, nil, err
	}
	if err = addPageReviewAlert(tx, draft, draft.AuthorID, u.ID, "reviewResult"); err != nil {
		return page, nil, err
	}
	return page, recipients, nil
}

func captureReviewPublication(tx *sql.Tx, pageID, draftID, authorID int64) error {
	if _, err := tx.Exec(`INSERT INTO history_pending(page_id,author_id,first_edit,last_edit,complete)
		VALUES(?,?,unixepoch(),unixepoch(),1)`, pageID, authorID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO history_pending_editors(page_id,user_id)
		SELECT ?,user_id FROM page_review_editors WHERE draft_id=?`, pageID, draftID); err != nil {
		return err
	}
	if err := captureHistory(tx, pageID, authorID); err != nil {
		return err
	}
	return recordPageWatchSnapshot(tx, pageID)
}

func promoteReviewFiles(tx *sql.Tx, draft reviewDraft, source string) error {
	ids := map[string]bool{}
	_, err := rewriteReferences(source, func(ref string) (string, error) {
		u, err := url.Parse(ref)
		if err == nil && u.Host == "" && u.Scheme == "" && strings.HasPrefix(u.Path, "/") {
			if id := attachmentReference(u); id != "" {
				ids[id] = true
			}
		}
		return ref, nil
	})
	if err != nil {
		return err
	}
	for id := range ids {
		if _, err := tx.Exec(`INSERT INTO files(id,page_id,name,mime)
			SELECT id,?,name,mime FROM review_draft_files WHERE id=? AND draft_id=?`, draft.PageID, id, draft.ID); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM review_draft_files WHERE draft_id=?", draft.ID)
	return err
}

func addReviewComment(tx *sql.Tx, draft reviewDraft, authorID int64, kind, text, section string) error {
	var recipientID int64
	switch kind {
	case "submit":
		recipientID = draft.ReviewerID
	case "transfer":
		recipientID = draft.AuthorID
	}
	_, err := tx.Exec(`INSERT INTO page_review_comments(draft_id,author_id,recipient_id,kind,revision,text,section)
		VALUES(?,?,nullif(?,0),?,?,?,?)`, draft.ID, authorID, recipientID, kind, draft.Revision, text, section)
	return err
}

func addPageReviewAlert(tx *sql.Tx, draft reviewDraft, userID, actorID int64, kind string) error {
	_, err := tx.Exec(`INSERT INTO page_review_alerts(user_id,page_id,actor_id,kind,draft_id)
		VALUES(?,?,?,?,?)`, userID, draft.PageID, actorID, kind, draft.ID)
	return err
}

func clearPageReviewRequest(tx *sql.Tx, draftID int64) error {
	_, err := tx.Exec("DELETE FROM page_review_alerts WHERE draft_id=? AND kind='reviewRequest'", draftID)
	return err
}

func canReadPageReviewAlert(q reader, u User, pageID, draftID int64, kind string) bool {
	user, err := currentReviewEditor(q, pageID, u.ID)
	if err != nil {
		return false
	}
	draft, err := scanReviewDraft(q.QueryRow("SELECT "+reviewDraftFields+" FROM page_review_drafts WHERE id=? AND page_id=?",
		draftID, pageID))
	if err != nil {
		return false
	}
	role, err := pageReviewRole(q, user, draft)
	if err != nil {
		return false
	}
	switch kind {
	case "reviewRequest":
		return draft.State == "pending" && role.reviewer
	case "reviewInvite":
		return draft.State != "published" && (role.author || role.collaborator)
	case "reviewResult":
		return role.canRead()
	default:
		return false
	}
}
