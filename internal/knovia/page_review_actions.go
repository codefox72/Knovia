package knovia

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

type pageReviewAction struct {
	Action      string  `json:"action"`
	User        int64   `json:"user"`
	DraftID     int64   `json:"draftId"`
	Revision    int64   `json:"revision"`
	RoundID     int64   `json:"roundId"`
	ReviewerIDs []int64 `json:"reviewerIds"`
	Mode        string  `json:"mode"`
	Note        string  `json:"note"`
	Text        string  `json:"text"`
	Section     string  `json:"section"`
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
	page, user, draft, err := s.accessPageReviewDraft(tx, r, u)
	if errors.Is(err, sql.ErrNoRows) {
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

	role, err := pageReviewRole(tx, user, draft)
	if err != nil {
		return err
	}
	var recipients []int64
	published := false
	switch in.Action {
	case "submit":
		err = s.submitPageReview(tx, page, user, draft, role, in)
	case "withdraw", "return", "publish":
		var round *reviewRound
		round, err = readReviewRound(tx, draft.ID, 0)
		if err != nil {
			return err
		}
		if draft.State != "pending" || round == nil || round.State != "pending" || round.Revision != draft.Revision || in.RoundID != 0 && in.RoundID != round.ID {
			return problem{409, "审阅轮次已变化，请刷新页面"}
		}
		published, err = decideReviewRound(tx, page, user, draft, role, round, in)
		if err == nil && published {
			page, recipients, err = s.publishPageReview(tx, page, user, draft, round.ID, in)
		}
	case "discard":
		err = s.discardReviewDraft(tx, page, user, draft, in)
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
	switch in.Action {
	case "publish", "return":
		action := "review.return"
		if published {
			action = "review.publish"
		} else if in.Action == "publish" {
			action = "review.approve"
		}
		if err = recordOperation(tx, user.ID, page.Space, page.ID, "page", action, "decision"); err != nil {
			return err
		}
	}
	if published || in.Action == "return" {
		if err = s.queueGroupEvent(tx, page.ID, "review"); err != nil {
			return err
		}
	}
	if published {
		if err = s.queueGroupEvent(tx, page.ID, "published"); err != nil {
			return err
		}
	}
	finished := published || in.Action == "discard"
	if finished {
		// Closing here releases this page's draft-member grants in the same transaction.
		if err = closeReviewSettings(tx, page.ID, true); err != nil {
			return err
		}
	}
	if finished || in.Action == "withdraw" {
		if err = clearReviewBlock(tx, page.ID); err != nil {
			return err
		}
	}
	if err = writePageReviewStatus(w, tx, page, user, 200); err != nil {
		return err
	}
	s.draftCollab.publish(draft.ID, revisionNotice{})
	if finished {
		s.collab.publish(page.ID, revisionNotice{Revision: page.Revision, Epoch: page.Epoch})
		s.cleanupDeletedSpaceFiles()
	}
	if len(recipients) > 0 {
		go s.mailPageMentions(page, user, recipients)
	}
	return nil
}

func (s *Server) submitPageReview(tx *sql.Tx, p Page, u User, draft reviewDraft, role reviewRole, in pageReviewAction) error {
	if !role.author {
		return problem{403, "只有草稿发起人可以送审"}
	}
	if draft.State != "draft" {
		return problem{409, "当前草稿已送审"}
	}
	policy, err := configuredReviewPolicy(tx, p.ID)
	if err != nil {
		return err
	}
	eligibility, err := reviewSubmissionEligibility(tx, draft, policy)
	if err != nil {
		return err
	}
	if eligibility.SubmitIssue != "" {
		return problem{409, eligibility.SubmitIssue}
	}
	reviewers := eligibility.EligibleReviewers
	ids := make([]int64, len(reviewers))
	for i, reviewer := range reviewers {
		ids[i] = reviewer.ID
	}
	slices.Sort(ids)
	slices.Sort(in.ReviewerIDs)
	if in.Mode != "" && in.Mode != policy.Mode || in.ReviewerIDs != nil && !slices.Equal(in.ReviewerIDs, ids) ||
		in.User != 0 && (len(reviewers) != 1 || in.User != reviewers[0].ID) {
		return problem{409, "页面审阅人已变化，请重新打开提交审阅窗口确认"}
	}
	draft.ReviewerID = reviewers[0].ID
	err = tx.QueryRow(`UPDATE page_review_drafts SET state='pending',reviewer_id=?,note=?,section=?,
		revision=revision+1,updated=unixepoch() WHERE id=? RETURNING revision`, draft.ReviewerID, in.Note, in.Section, draft.ID).Scan(&draft.Revision)
	if err != nil {
		return err
	}
	var roundID, size int64
	err = tx.QueryRow(`INSERT INTO page_review_rounds(draft_id,revision,author_id,mode,state,title,html,body,note,section)
		SELECT id,revision,author_id,?,'pending',title,html,body,note,section FROM page_review_drafts WHERE id=? RETURNING id,
        length(CAST(title AS BLOB))+length(CAST(html AS BLOB))+length(CAST(body AS BLOB))`,
		policy.Mode, draft.ID).Scan(&roundID, &size)
	if err != nil {
		return err
	}
	if err = s.storeInline(tx, "round", roundID, p.ID, p.Space, 0, size); err != nil {
		return err
	}
	if err = addReviewComment(tx, draft, u.ID, "submit", in.Note, in.Section); err != nil {
		return err
	}
	for _, person := range reviewers {
		if _, err = tx.Exec("INSERT INTO page_review_round_votes(round_id,user_id) VALUES(?,?)", roundID, person.ID); err != nil {
			return err
		}
		if err = addPageReviewAlert(tx, draft, person.ID, u.ID, "reviewRequest", roundID); err != nil {
			return err
		}
	}
	return nil
}

func decideReviewRound(tx *sql.Tx, page Page, user User, draft reviewDraft, role reviewRole, round *reviewRound, in pageReviewAction) (bool, error) {
	if in.Action == "withdraw" {
		if !role.author {
			return false, problem{403, "只有草稿发起人可以撤回"}
		}
		return false, reopenPageReview(tx, user, draft, round.ID, in)
	}
	if !page.Writable || !role.reviewer {
		return false, problem{403, "只有本轮指定的审阅人可以处理"}
	}
	if !role.pendingVote || role.author || role.contributor {
		return false, problem{409, "当前不能再次处理本轮审阅"}
	}
	if in.Action == "return" && in.Note == "" {
		return false, problem{400, "请输入退回意见"}
	}
	if in.Action == "publish" && page.Revision != draft.BaseRevision {
		return false, problem{409, "正式版本已经变化，无法批准此草稿"}
	}
	if err := recordReviewVote(tx, round.ID, user.ID, in); err != nil {
		return false, err
	}
	if in.Action == "return" {
		return false, reopenPageReview(tx, user, draft, round.ID, in)
	}
	if round.Mode == "any" {
		return true, nil
	}
	for _, v := range round.Reviewers {
		if v.ID != user.ID && v.Decision != "approved" {
			_, err := tx.Exec("UPDATE page_review_drafts SET updated=unixepoch() WHERE id=?", draft.ID)
			return false, err
		}
	}
	for _, v := range round.Reviewers {
		reason, err := reviewerExclusion(tx, draft, v.ID)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return false, problem{409, fmt.Sprintf(user.lang.text("%s：%s，请撤回并重新送审。"), v.Name, user.lang.text(reason))}
		}
	}
	return true, nil
}

func recordReviewVote(tx *sql.Tx, roundID, userID int64, in pageReviewAction) error {
	decision := "approved"
	if in.Action == "return" {
		decision = "returned"
	}
	result, err := tx.Exec(`UPDATE page_review_round_votes SET decision=?,note=?,section=?,decided=unixepoch()
		WHERE round_id=? AND user_id=? AND decision='pending'`, decision, in.Note, in.Section, roundID, userID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return problem{409, "你已处理本轮审阅"}
	}
	_, err = tx.Exec(`UPDATE page_review_alerts SET seen=1 WHERE kind='reviewRequest' AND user_id=?
		AND id IN(SELECT alert_id FROM page_review_alert_rounds WHERE round_id=?)`, userID, roundID)
	return err
}

func reopenPageReview(tx *sql.Tx, u User, draft reviewDraft, roundID int64, in pageReviewAction) error {
	state := "withdrawn"
	if in.Action == "return" {
		state = "returned"
	}
	if _, err := tx.Exec("UPDATE page_review_rounds SET state=?,ended=unixepoch() WHERE id=?", state, roundID); err != nil {
		return err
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
		draft.State = "draft"
		if err := refreshBlockedReview(tx, draft); err != nil {
			return err
		}
		return addPageReviewAlert(tx, draft, draft.AuthorID, u.ID, "reviewResult", roundID)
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
	if _, err = currentDraftParticipant(tx, page.ID, draft.AuthorID); err == nil {
		return problem{409, "原负责人仍可参与本页草稿"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	recipient, err := currentDraftParticipant(tx, page.ID, in.User)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{400, "请选择当前可以参与本页草稿的接手人"}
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
	if _, err = tx.Exec("UPDATE page_review_rounds SET state='transferred',ended=unixepoch() WHERE draft_id=? AND state='pending'", draft.ID); err != nil {
		return err
	}
	if err = clearPageReviewRequest(tx, draft.ID); err != nil {
		return err
	}
	if err = recordOperation(tx, manager.ID, page.Space, page.ID, "page", "review.transfer", fmt.Sprintf("owner:%d->%d", draft.AuthorID, recipient.ID)); err != nil {
		return err
	}
	draft.AuthorID = recipient.ID
	draft.Revision++
	if err = clearReviewBlock(tx, page.ID); err != nil {
		return err
	}
	if err = addReviewComment(tx, draft, manager.ID, "transfer", in.Note, in.Section); err != nil {
		return err
	}
	if manager.ID != recipient.ID {
		if err = addPageReviewAlert(tx, draft, recipient.ID, manager.ID, "reviewInvite", 0); err != nil {
			return err
		}
	}
	if err = writePageReviewStatus(w, tx, page, manager, 200); err == nil {
		s.draftCollab.publish(draft.ID, revisionNotice{})
	}
	return err
}

func (s *Server) publishPageReview(tx *sql.Tx, page Page, u User, draft reviewDraft, roundID int64, in pageReviewAction) (Page, []int64, error) {
	if page.Revision != draft.BaseRevision {
		return page, nil, problem{409, "正式版本已经变化，无法发布此草稿"}
	}
	var data Page
	err := tx.QueryRow("SELECT title,html,body FROM page_review_rounds WHERE id=? AND draft_id=? AND state='pending'", roundID, draft.ID).Scan(&data.Title, &data.HTML, &data.Body)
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
	// Retain line breaks and whitespace only when the submitted plain text
	// reproduces that HTML exactly. Discard unreviewed text and Yjs state.
	page.Title, page.HTML, page.Body, page.State = data.Title, data.HTML, data.Body, ""
	if page.HTML != "" && page.HTML != apiParagraphs(page.Body) {
		page.Body = plain(page.HTML)
	}
	// Publication clears the draft payload below. Release its space in this
	// transaction before checking the replacement document.
	page.tasks, err = readDraftTasks(tx, draft.ID)
	if err != nil {
		return page, nil, err
	}
	if err = s.replacePageTasks(tx, page, page, u.ID); err != nil {
		return page, nil, err
	}
	if err = storeDraftTasks(tx, draft.ID, nil); err != nil {
		return page, nil, err
	}
	if err = s.storeInline(tx, "draft", draft.ID, page.ID, page.Space, 0, int64(len(page.Title))); err != nil {
		return page, nil, err
	}
	if err = s.storePage(tx, page); err != nil {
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
	if err = stagePageWatchEdit(tx, page, false); err != nil {
		return page, nil, err
	}
	if err = publishVerification(tx, page, nil); err != nil {
		return page, nil, err
	}
	if err = captureReviewPublication(tx, page.ID, draft.ID, u.ID); err != nil {
		return page, nil, err
	}
	if _, err = tx.Exec(`UPDATE page_review_drafts SET state='published',revision=revision+1,
		html='',body='',yjs='',updated=unixepoch() WHERE id=?`, draft.ID); err != nil {
		return page, nil, err
	}
	if _, err = tx.Exec("UPDATE page_review_rounds SET state='published',ended=unixepoch() WHERE id=?", roundID); err != nil {
		return page, nil, err
	}
	if err = clearPageReviewRequest(tx, draft.ID); err != nil {
		return page, nil, err
	}
	draft.Revision++
	if err = addReviewComment(tx, draft, u.ID, "publish", in.Note, in.Section); err != nil {
		return page, nil, err
	}
	if err = addPageReviewAlert(tx, draft, draft.AuthorID, u.ID, "reviewResult", roundID); err != nil {
		return page, nil, err
	}
	if err = rememberTemporaryAuthor(tx, draft, roundID); err != nil {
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
	return pruneDraftAttachments(tx, draft.ID)
}

func addReviewComment(tx *sql.Tx, draft reviewDraft, authorID int64, kind, text, section string) error {
	var recipientID int64
	switch kind {
	case "submit":
		recipientID = draft.ReviewerID
	case "transfer":
		recipientID = draft.AuthorID
	}
	result, err := tx.Exec(`INSERT INTO page_review_comments(draft_id,author_id,recipient_id,kind,revision,text,section)
		VALUES(?,?,nullif(?,0),?,?,?,?)`, draft.ID, authorID, recipientID, kind, draft.Revision, text, section)
	if err != nil || kind != "comment" || authorID == draft.AuthorID {
		return err
	}
	if _, err = currentDraftParticipant(tx, draft.PageID, draft.AuthorID); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	return addActivity(tx, activityAlert{User: draft.AuthorID, Actor: authorID, Page: draft.PageID,
		Draft: draft.ID, Request: commentID, Kind: "reviewComment"})
}

func addPageReviewAlert(tx *sql.Tx, draft reviewDraft, userID, actorID int64, kind string, roundID int64) error {
	result, err := tx.Exec(`INSERT INTO page_review_alerts(user_id,page_id,actor_id,kind,draft_id)
		VALUES(?,?,?,?,?)`, userID, draft.PageID, actorID, kind, draft.ID)
	if err != nil || roundID == 0 {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO page_review_alert_rounds(alert_id,round_id) VALUES(?,?)", id, roundID)
	return err
}

func clearPageReviewRequest(tx *sql.Tx, draftID int64) error {
	_, err := tx.Exec("UPDATE page_review_alerts SET seen=1 WHERE draft_id=? AND kind='reviewRequest' AND seen=0", draftID)
	return err
}

func canReadPageReviewAlert(q reader, u User, pageID, draftID int64, kind string) bool {
	user, page, err := currentReviewUser(q, pageID, u.ID)
	if err != nil || requireReviewContent(q, page, user.ID) != nil {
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
		if !page.Writable {
			return false
		}
		var assigned bool
		return q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_rounds r JOIN page_review_round_votes v ON r.id=v.round_id
			WHERE r.draft_id=? AND v.user_id=?)`, draft.ID, user.ID).Scan(&assigned) == nil && assigned
	case "reviewInvite":
		var active bool
		return draft.State != "published" && (role.author || role.invited) && q.QueryRow("SELECT abandoned_at IS NULL FROM page_review_drafts WHERE id=?", draft.ID).Scan(&active) == nil && active
	case "reviewResult":
		if role.author || role.reviewer || role.contributor || role.invited {
			return true
		}
		var involved bool
		return q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_rounds r WHERE r.draft_id=? AND
			(r.author_id=? OR EXISTS(SELECT 1 FROM page_review_round_votes v WHERE v.round_id=r.id AND v.user_id=?)))`,
			draft.ID, user.ID, user.ID).Scan(&involved) == nil && involved
	default:
		return false
	}
}
