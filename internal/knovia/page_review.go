package knovia

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
)

const pageReviewSchema = `
CREATE TABLE IF NOT EXISTS page_review_settings_versions (
	page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
	revision INTEGER NOT NULL,
	generation INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS page_review_settings (
	page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS page_review_reviewers (
	page_id INTEGER PRIMARY KEY REFERENCES page_review_settings(page_id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS page_review_draft_members (
	page_id INTEGER NOT NULL REFERENCES page_review_settings(page_id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (page_id,user_id)
);
CREATE TABLE IF NOT EXISTS page_review_drafts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	reviewer_id INTEGER REFERENCES users(id),
	state TEXT NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','pending','published')),
	base_revision INTEGER NOT NULL,
	revision INTEGER NOT NULL DEFAULT 1,
	epoch INTEGER NOT NULL,
	title TEXT NOT NULL,
	html TEXT NOT NULL,
	body TEXT NOT NULL,
	yjs TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	section TEXT NOT NULL DEFAULT '',
	updated INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS page_review_draft_page ON page_review_drafts(page_id,id DESC);
CREATE TABLE IF NOT EXISTS page_review_participants (
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (draft_id,user_id)
);
CREATE TABLE IF NOT EXISTS page_review_editors (
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (draft_id,user_id)
);
CREATE TABLE IF NOT EXISTS review_draft_cursors (
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	anchor TEXT NOT NULL,
	epoch INTEGER NOT NULL,
	expires INTEGER NOT NULL,
	PRIMARY KEY (draft_id,user_id)
);
CREATE TABLE IF NOT EXISTS page_review_comments (
	id INTEGER PRIMARY KEY,
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	recipient_id INTEGER REFERENCES users(id),
	kind TEXT NOT NULL CHECK (kind IN ('comment','submit','withdraw','return','publish','transfer')),
	revision INTEGER NOT NULL,
	text TEXT NOT NULL,
	section TEXT NOT NULL,
	created INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX IF NOT EXISTS page_review_comment_draft ON page_review_comments(draft_id,id);
CREATE TABLE IF NOT EXISTS review_draft_files (
	id TEXT PRIMARY KEY,
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	mime TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS review_draft_file_draft ON review_draft_files(draft_id);
CREATE TABLE IF NOT EXISTS page_review_alerts (
	id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	actor_id INTEGER NOT NULL REFERENCES users(id),
	kind TEXT NOT NULL CHECK (kind IN ('reviewInvite','reviewRequest','reviewResult')),
	created INTEGER NOT NULL DEFAULT (unixepoch()),
	seen INTEGER NOT NULL DEFAULT 0,
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS page_review_alert_user ON page_review_alerts(user_id,seen,id DESC);
`

func (s *Server) registerPageReviewRoutes() {
	s.route("GET /api/pages/{id}/review", true, s.getPageReview)
	s.route("GET /api/pages/{id}/review/settings", true, s.getPageReviewSettings)
	s.route("PUT /api/pages/{id}/review", true, s.setPageReview)
	s.route("POST /api/pages/{id}/review/draft", true, s.createPageReviewDraft)
	s.route("GET /api/pages/{id}/review/draft", true, s.getPageReviewDraft)
	s.route("PUT /api/pages/{id}/review/draft", true, s.savePageReviewDraft)
	s.rawRoute("GET /api/pages/{id}/review/draft/{draft}/collaboration", true, s.collaboration)
	s.route("POST /api/pages/{id}/review/draft/{draft}/presence", true, s.presence)
	s.route("GET /api/pages/{id}/review/compare", true, s.comparePageReviewDraft)
	s.route("POST /api/pages/{id}/review/actions", true, s.actOnPageReview)
}

func pageReviewEnabled(q reader, pageID int64) (bool, error) {
	var enabled bool
	err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_review_settings WHERE page_id=?)", pageID).Scan(&enabled)
	return enabled, err
}

func requireDirectPageEdit(q reader, pageID int64) error {
	enabled, err := pageReviewEnabled(q, pageID)
	if enabled {
		return problem{409, "此页面须通过审阅发布，请编辑审阅草稿"}
	}
	return err
}

type reviewPerson struct {
	Suspended bool   `json:"suspended,omitempty"`
	ID        int64  `json:"id"`
	Name      string `json:"name"`
}

type reviewDraft struct {
	ID, PageID, AuthorID, ReviewerID, BaseRevision, Revision, Epoch, Updated int64
	InitiatorID                                                              int64
	State, Note, Section                                                     string
}

const reviewDraftFields = "id,page_id,author_id,coalesce(reviewer_id,0),base_revision,revision,epoch,updated,state,note,section,coalesce(initiator_id,author_id)"

func scanReviewDraft(row scanner) (reviewDraft, error) {
	var draft reviewDraft
	err := row.Scan(&draft.ID, &draft.PageID, &draft.AuthorID, &draft.ReviewerID, &draft.BaseRevision,
		&draft.Revision, &draft.Epoch, &draft.Updated, &draft.State, &draft.Note, &draft.Section, &draft.InitiatorID)
	return draft, err
}

func activePageReviewDraft(q reader, pageID int64) (reviewDraft, error) {
	return scanReviewDraft(q.QueryRow("SELECT "+reviewDraftFields+" FROM page_review_drafts WHERE page_id=? AND state<>'published' AND abandoned_at IS NULL", pageID))
}

type reviewRole struct {
	author, invited, contributor, reviewer, pendingVote bool
}

func pageReviewRole(q reader, u User, draft reviewDraft) (reviewRole, error) {
	role := reviewRole{author: draft.AuthorID == u.ID}
	err := q.QueryRow(`WITH latest AS (SELECT id FROM page_review_rounds WHERE draft_id=?1 ORDER BY id DESC LIMIT 1)
		SELECT EXISTS(SELECT 1 FROM page_review_participants WHERE draft_id=?1 AND user_id=?2),
			EXISTS(SELECT 1 FROM page_review_editors WHERE draft_id=?1 AND user_id=?2),
			EXISTS(SELECT 1 FROM page_review_round_votes WHERE round_id IN (SELECT id FROM latest) AND user_id=?2)
				OR (NOT EXISTS(SELECT 1 FROM latest) AND ?3=?2),
			EXISTS(SELECT 1 FROM page_review_round_votes WHERE round_id IN (SELECT id FROM latest) AND user_id=?2 AND decision='pending')`,
		draft.ID, u.ID, draft.ReviewerID).Scan(&role.invited, &role.contributor, &role.reviewer, &role.pendingVote)
	return role, err
}

func activeReviewUser(q reader, userID int64) (User, error) {
	var user User
	err := q.QueryRow(`SELECT id,name,admin FROM users WHERE id=?
		AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=users.id)`, userID).Scan(&user.ID, &user.Name, &user.Admin)
	return user, err
}

func reviewDraftFileAccess(q reader, u User, draftID int64, edit bool) (int64, error) {
	draft, err := scanReviewDraft(q.QueryRow(`SELECT `+reviewDraftFields+` FROM page_review_drafts
		WHERE id=? AND state<>'published' AND abandoned_at IS NULL AND page_id IN (SELECT page_id FROM page_review_settings)`, draftID))
	if err != nil {
		return 0, err
	}
	if _, err = currentDraftParticipant(q, draft.PageID, u.ID); err != nil {
		return 0, err
	}
	if edit && draft.State != "draft" {
		return 0, problem{409, "当前审阅草稿不可编辑"}
	}
	return draft.PageID, nil
}

func reviewDraftUploadAccess(q reader, u User, pageID, draftID int64) error {
	actualPage, err := reviewDraftFileAccess(q, u, draftID, true)
	if err == nil && actualPage != pageID {
		return sql.ErrNoRows
	}
	return err
}

type reviewComment struct {
	ID        int64         `json:"id"`
	Author    reviewPerson  `json:"author"`
	Reviewer  *reviewPerson `json:"reviewer,omitempty"`
	Recipient *reviewPerson `json:"recipient,omitempty"`
	Text      string        `json:"text"`
	Section   string        `json:"section"`
	Kind      string        `json:"kind"`
	Revision  int64         `json:"revision"`
	Created   int64         `json:"created"`
}

type reviewDraftStatus struct {
	Round        *reviewRound    `json:"round,omitempty"`
	ID           int64           `json:"id"`
	Revision     int64           `json:"revision"`
	BaseRevision int64           `json:"baseRevision"`
	State        string          `json:"state"`
	Author       reviewPerson    `json:"author"`
	Reviewer     *reviewPerson   `json:"reviewer,omitempty"`
	Participants []reviewPerson  `json:"participants"`
	CanEdit      bool            `json:"canEdit"`
	CanSubmit    bool            `json:"canSubmit"`
	CanReview    bool            `json:"canReview"`
	CanWithdraw  bool            `json:"canWithdraw"`
	CanComment   bool            `json:"canComment"`
	Note         string          `json:"note"`
	Section      string          `json:"section"`
	Comments     []reviewComment `json:"comments"`
}

type pageReviewStatus struct {
	Enabled   bool `json:"enabled"`
	CanManage bool `json:"canManage"`
	CanCreate bool `json:"canCreate"`
	HasDraft  bool `json:"hasDraft"`
	reviewPolicy
	reviewEligibility
	Draft         *reviewDraftStatus `json:"draft,omitempty"`
	LastPublished *reviewDraftStatus `json:"lastPublished,omitempty"`
	Transfer      *reviewTransfer    `json:"transfer,omitempty"`
}

type reviewTransfer struct {
	DraftID    int64          `json:"draftId"`
	Revision   int64          `json:"revision"`
	Candidates []reviewPerson `json:"candidates"`
}

func reviewComments(q reader, draftID int64) ([]reviewComment, error) {
	rows, err := q.Query(`SELECT c.id,u.id,u.name,u.id IN (SELECT user_id FROM suspended_users),c.text,c.section,c.kind,c.revision,c.created,
		coalesce(v.id,0),coalesce(v.name,''),EXISTS(SELECT 1 FROM suspended_users WHERE user_id=v.id) FROM page_review_comments c JOIN users u ON u.id=c.author_id
		LEFT JOIN users v ON v.id=c.recipient_id WHERE c.draft_id=? ORDER BY c.id`, draftID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []reviewComment{}
	for rows.Next() {
		var comment reviewComment
		var recipient reviewPerson
		if err := rows.Scan(&comment.ID, &comment.Author.ID, &comment.Author.Name, &comment.Author.Suspended, &comment.Text,
			&comment.Section, &comment.Kind, &comment.Revision, &comment.Created, &recipient.ID, &recipient.Name, &recipient.Suspended); err != nil {
			return nil, err
		}
		switch comment.Kind {
		case "submit":
			comment.Reviewer = &recipient
		case "transfer":
			comment.Recipient = &recipient
		}
		result = append(result, comment)
	}
	return result, rows.Err()
}

func reviewParticipants(q reader, draftID int64) ([]reviewPerson, error) {
	rows, err := q.Query(`SELECT u.id,u.name,u.id IN (SELECT user_id FROM suspended_users) FROM page_review_editors p JOIN users u ON u.id=p.user_id
		WHERE p.draft_id=? ORDER BY u.name,u.id`, draftID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []reviewPerson{}
	for rows.Next() {
		var person reviewPerson
		if err = rows.Scan(&person.ID, &person.Name, &person.Suspended); err != nil {
			return nil, err
		}
		result = append(result, person)
	}
	return result, rows.Err()
}

func describeReviewDraft(q reader, draft reviewDraft, role reviewRole, pageEditor bool) (*reviewDraftStatus, error) {
	status := &reviewDraftStatus{
		ID: draft.ID, Revision: draft.Revision, BaseRevision: draft.BaseRevision, State: draft.State,
		CanEdit:   draft.State == "draft",
		CanSubmit: role.author && draft.State == "draft", CanReview: pageEditor && role.pendingVote && !role.author && !role.contributor && draft.State == "pending",
		CanWithdraw: role.author && draft.State == "pending", CanComment: draft.State != "published",
		Note: draft.Note, Section: draft.Section, Author: reviewPerson{ID: draft.AuthorID},
	}
	if err := q.QueryRow("SELECT name,id IN (SELECT user_id FROM suspended_users) FROM users WHERE id=?", draft.AuthorID).Scan(&status.Author.Name, &status.Author.Suspended); err != nil {
		return nil, err
	}
	if draft.ReviewerID != 0 {
		status.Reviewer = &reviewPerson{ID: draft.ReviewerID}
		if err := q.QueryRow("SELECT name,id IN (SELECT user_id FROM suspended_users) FROM users WHERE id=?", draft.ReviewerID).Scan(&status.Reviewer.Name, &status.Reviewer.Suspended); err != nil {
			return nil, err
		}
	}
	var err error
	if status.Round, err = readReviewRound(q, draft.ID, 0); err != nil {
		return nil, err
	}
	if status.Participants, err = reviewParticipants(q, draft.ID); err != nil {
		return nil, err
	}
	status.Comments, err = reviewComments(q, draft.ID)
	return status, err
}

func getReviewStatus(q *sql.Tx, page Page, u User) (pageReviewStatus, error) {
	enabled, err := pageReviewEnabled(q, page.ID)
	status := pageReviewStatus{
		Enabled: enabled, CanManage: canManagePageReview(q, page, u),
		reviewPolicy:      reviewPolicy{Mode: "any", Reviewers: []reviewPerson{}},
		reviewEligibility: reviewEligibility{EligibleReviewers: []reviewPerson{}, Exclusions: []reviewExclusion{}},
	}
	if err != nil {
		return status, err
	}
	if err = requireReviewContent(q, page, u.ID); errors.Is(err, sql.ErrNoRows) {
		return status, nil
	} else if err != nil {
		return status, err
	}
	if enabled {
		if status.reviewPolicy, err = configuredReviewPolicy(q, page.ID); err != nil {
			return status, err
		}
		draft, err := activePageReviewDraft(q, page.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			status.CanCreate = true
		case err != nil:
			return status, err
		default:
			status.HasDraft = true
			role, err := pageReviewRole(q, u, draft)
			if err != nil {
				return status, err
			}
			if status.Draft, err = describeReviewDraft(q, draft, role, page.Writable); err != nil {
				return status, err
			}
			if draft.State == "draft" {
				if status.reviewEligibility, err = reviewSubmissionEligibility(q, draft, status.reviewPolicy); err != nil {
					return status, err
				}
				status.SubmitIssue = u.lang.text(status.SubmitIssue)
				for i := range status.Exclusions {
					e := &status.Exclusions[i]
					e.Reason = u.lang.text(e.Reason)
				}
			}
			if page.ManagePermissions {
				_, err = currentDraftParticipant(q, page.ID, draft.AuthorID)
				if errors.Is(err, sql.ErrNoRows) {
					status.Transfer = &reviewTransfer{DraftID: draft.ID, Revision: draft.Revision}
				} else if err != nil {
					return status, err
				}
			}
		}
		if status.Transfer != nil {
			candidates, err := pageReviewCandidates(q, page)
			if err != nil {
				return status, err
			}
			status.Transfer.Candidates = candidates.participants
		}
	}
	latest, err := scanReviewDraft(q.QueryRow(`SELECT `+reviewDraftFields+` FROM page_review_drafts d
		WHERE state='published' AND `+reviewRecordVisibility+` ORDER BY id DESC LIMIT 1`, page.ID, u.ID, status.CanManage))
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.LastPublished, err = describeReviewDraft(q, latest, reviewRole{}, false)
	return status, err
}

func (s *Server) reviewPage(tx *sql.Tx, r *http.Request, u User, requireDraftAccess bool) (Page, User, error) {
	if err := verifyAccountSession(tx, r, u.ID, false); err != nil {
		return Page{}, User{}, err
	}
	user, err := activeReviewUser(tx, u.ID)
	user.lang = u.lang
	if err != nil {
		return Page{}, User{}, err
	}
	page, err := s.live(tx, user, pageID(r), false)
	if err == nil && r.Method != http.MethodGet && (page.ArchivedAt != 0 || !spaceHasManager(tx, page.Space)) {
		return Page{}, User{}, sql.ErrNoRows
	}
	if err == nil && requireDraftAccess {
		err = requireReviewContent(tx, page, user.ID)
	}
	return page, user, err
}

func writePageReviewStatus(w http.ResponseWriter, tx *sql.Tx, p Page, u User, code int) error {
	status, err := getReviewStatus(tx, p, u)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, code, status)
	return nil
}

func (s *Server) getPageReview(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, false)
	if err != nil {
		return err
	}
	return writePageReviewStatus(w, tx, page, user, 200)
}

// Legacy settings and pages that have never enabled review start at (0, 0).
func reviewSettingsVersion(q reader, pageID int64) (revision, generation int64, err error) {
	err = q.QueryRow("SELECT revision,generation FROM page_review_settings_versions WHERE page_id=?", pageID).Scan(&revision, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return
}

func advanceReviewSettings(tx *sql.Tx, pageID int64, enabling bool) error {
	_, err := tx.Exec(`INSERT INTO page_review_settings_versions(page_id,revision,generation) VALUES(?,1,?)
		ON CONFLICT(page_id) DO UPDATE SET revision=revision+1,generation=generation+excluded.generation`, pageID, enabling)
	return err
}

func closeReviewSettings(tx *sql.Tx, pageID int64, onceOnly bool) error {
	var deleted int64
	err := tx.QueryRow(`DELETE FROM page_review_settings WHERE page_id=? AND (NOT ? OR duration='once') RETURNING page_id`, pageID, onceOnly).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND kind='draftMember'", pageID); err != nil {
		return err
	}
	return advanceReviewSettings(tx, pageID, false)
}

func sameReviewMembers(people []reviewPerson, ids []int64) bool {
	if len(people) != len(ids) {
		return false
	}
	existing := make(map[int64]bool, len(people))
	for _, person := range people {
		existing[person.ID] = true
	}
	for _, id := range ids {
		if !existing[id] {
			return false
		}
		delete(existing, id)
	}
	return true
}

func (s *Server) getPageReviewSettings(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, false)
	if err != nil {
		return err
	}
	if !canManagePageReview(tx, page, user) {
		return problem{403, "你没有管理此页审阅策略的权限"}
	}
	policy, err := configuredReviewPolicy(tx, page.ID)
	if err != nil {
		return err
	}
	candidates, err := pageReviewCandidates(tx, page)
	if err != nil {
		return err
	}
	members, err := configuredDraftMembers(tx, page.ID)
	if err != nil {
		return err
	}
	revision, generation, err := reviewSettingsVersion(tx, page.ID)
	if err != nil {
		return err
	}
	write(w, 200, map[string]any{
		"settingsRevision": revision, "settingsGeneration": generation,
		"enabled": page.ReviewEnabled, "selfId": user.ID, "mode": policy.Mode, "duration": policy.Duration,
		"reviewers": policy.Reviewers, "reviewer": policy.Reviewer, "candidates": candidates.editors,
		"draftMembers": members, "draftMemberCandidates": candidates.readers,
	})
	return nil
}

func (s *Server) setPageReview(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Enabled                  *bool   `json:"enabled"`
		ExpectedSettingsRevision *int64  `json:"expectedSettingsRevision"`
		ExpectedEnabled          *bool   `json:"expectedEnabled"`
		Duration                 *string `json:"duration"`
		Reviewer                 int64   `json:"reviewer"`
		Mode                     string  `json:"mode"`
		Reviewers                []int64 `json:"reviewers"`
		DraftMemberIDs           []int64 `json:"draftMemberIds"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return problem{400, "请选择是否启用正式审阅"}
	}
	if *in.Enabled {
		s.documentWrites.RLock()
		defer s.documentWrites.RUnlock()
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, false)
	if err != nil {
		return err
	}
	if !canManagePageReview(tx, page, user) {
		return problem{403, "你没有管理此页审阅策略的权限"}
	}
	if in.ExpectedSettingsRevision == nil {
		return problem{428, "审阅设置缺少版本号"}
	}
	revision, _, err := reviewSettingsVersion(tx, page.ID)
	if err != nil {
		return err
	}
	if *in.ExpectedSettingsRevision != revision {
		write(w, 409, map[string]string{"code": "review_settings_changed", "error": u.lang.text("审阅设置已变化")})
		return nil
	}
	if in.ExpectedEnabled != nil && *in.ExpectedEnabled != page.ReviewEnabled {
		return problem{409, "审阅状态已变化，请重新打开设置"}
	}
	var notifyDraft int64
	if *in.Enabled {
		if in.Duration != nil && *in.Duration != "once" && *in.Duration != "continuous" {
			return problem{400, "请选择仅本次审阅或持续审阅"}
		}
		if in.Mode == "" {
			in.Mode = "any"
		}
		if in.Mode != "any" && in.Mode != "all" {
			return problem{400, "请选择有效的审阅方式"}
		}
		if in.Reviewers == nil && in.Reviewer > 0 {
			in.Reviewers = []int64{in.Reviewer}
		}
		if len(in.Reviewers) == 0 {
			return problem{400, "请至少选择一位页面审阅人"}
		}
		seen := map[int64]bool{}
		for _, id := range in.Reviewers {
			if seen[id] {
				return problem{400, "请勿重复选择同一位审阅人"}
			}
			seen[id] = true
			if _, err = currentReviewEditor(tx, page.ID, id); errors.Is(err, sql.ErrNoRows) {
				return problem{400, "请选择有本页编辑权限的有效成员作为审阅人"}
			} else if err != nil {
				return err
			}
		}
		old, err := configuredReviewPolicy(tx, page.ID)
		if err != nil {
			return err
		}
		changed := !page.ReviewEnabled || in.Mode != old.Mode || in.Duration != nil && *in.Duration != old.Duration ||
			!sameReviewMembers(old.Reviewers, in.Reviewers)
		if !page.ReviewEnabled {
			if err := s.captureOrdinaryReviewBase(tx, page, user.ID); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`INSERT INTO page_review_settings(page_id,mode,duration) VALUES(?,?,coalesce(?, 'once'))
			ON CONFLICT(page_id) DO UPDATE SET mode=excluded.mode, duration=coalesce(?,page_review_settings.duration)`,
			page.ID, in.Mode, in.Duration, in.Duration); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM page_review_reviewers WHERE page_id=?", page.ID); err != nil {
			return err
		}
		for _, id := range in.Reviewers {
			if _, err = tx.Exec("INSERT INTO page_review_reviewers(page_id,user_id) VALUES(?,?)", page.ID, id); err != nil {
				return err
			}
		}
		if in.DraftMemberIDs != nil {
			members, err := configuredDraftMembers(tx, page.ID)
			if err != nil {
				return err
			}
			changed = changed || !sameReviewMembers(members, in.DraftMemberIDs)
			if err = replaceDraftMembers(tx, page.ID, user.ID, members, in.DraftMemberIDs); err != nil {
				return err
			}
			draft, err := activePageReviewDraft(tx, page.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			notifyDraft = draft.ID
			if notifyDraft != 0 {
				if err = refreshBlockedReview(tx, draft); err != nil {
					return err
				}
			}
		}
		if changed {
			if err = advanceReviewSettings(tx, page.ID, !page.ReviewEnabled); err != nil {
				return err
			}
			if err = recordOperation(tx, user.ID, page.Space, page.ID, "page", "review.settings", "policy"); err != nil {
				return err
			}
		}
	} else {
		_, err = activePageReviewDraft(tx, page.ID)
		if err == nil {
			return problem{409, "请先完成当前草稿的审阅"}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err = closeReviewSettings(tx, page.ID, false)
		if err == nil && page.ReviewEnabled {
			err = recordOperation(tx, user.ID, page.Space, page.ID, "page", "review.disable", "enabled:true->false")
		}
	}
	if err != nil {
		return err
	}
	if err = writePageReviewStatus(w, tx, page, user, 200); err != nil {
		return err
	}
	if notifyDraft != 0 {
		s.draftCollab.publish(notifyDraft, revisionNotice{})
	}
	if *in.Enabled != page.ReviewEnabled {
		s.collab.publish(page.ID, revisionNotice{Revision: page.Revision, Epoch: page.Epoch})
	}
	return nil
}

func (s *Server) captureOrdinaryReviewBase(tx *sql.Tx, page Page, authorID int64) error {
	var pending bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM history_pending WHERE page_id=?)", page.ID).Scan(&pending)
	if err != nil || !pending {
		return err
	}
	return s.pinHistorySnapshot(tx, page, authorID)
}

func (s *Server) createPageReviewDraft(w http.ResponseWriter, r *http.Request, u User) error {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, true)
	if err != nil {
		return err
	}
	if err := s.startReviewDraft(tx, page, user); err != nil {
		return err
	}
	return writePageReviewStatus(w, tx, page, user, 201)
}

func (s *Server) startReviewDraft(tx *sql.Tx, page Page, user User) error {
	enabled, err := pageReviewEnabled(tx, page.ID)
	if err != nil {
		return err
	}
	if !enabled {
		return problem{409, "此页面尚未启用审阅"}
	}
	if _, err = activePageReviewDraft(tx, page.ID); err == nil {
		return problem{409, "此页面已有共享草稿"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = s.loadPage(&page); err != nil {
		return err
	}
	if err = captureHistory(tx, page.ID, user.ID); err != nil {
		return err
	}
	var draftID int64
	err = tx.QueryRow(`INSERT INTO page_review_drafts(page_id,author_id,initiator_id,base_revision,epoch,title,html,body,yjs)
		VALUES(?1,?2,?2,?3,0,?4,?5,?6,?7) RETURNING id`, page.ID, user.ID, page.Revision, page.Title, page.HTML, page.Body, page.State).Scan(&draftID)
	if err != nil {
		return err
	}
	if err = storeDraftTasks(tx, draftID, page.tasks); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE page_review_drafts SET epoch=id WHERE id=?", draftID); err != nil {
		return err
	}
	if err = s.storeInline(tx, "draft", draftID, page.ID, page.Space, 0, int64(len(page.Title)+len(page.HTML)+len(page.Body)+len(page.State))); err != nil {
		return err
	}
	return nil
}

type reviewDraftPage struct {
	Page
	DraftID             int64    `json:"draftId"`
	ProtectedTaskBlocks []string `json:"protectedTaskBlocks,omitempty"`
}

func (s *Server) accessPageReviewDraft(tx *sql.Tx, r *http.Request, u User) (Page, User, reviewDraft, error) {
	page, user, err := s.reviewPage(tx, r, u, true)
	if err != nil {
		return page, user, reviewDraft{}, err
	}
	if !page.ReviewEnabled {
		return page, user, reviewDraft{}, sql.ErrNoRows
	}
	draft, err := activePageReviewDraft(tx, page.ID)
	return page, user, draft, err
}

func readReviewPage(q reader, p Page, u User, draft reviewDraft) (reviewDraftPage, error) {
	// A new draft starts with the published content, including its legacy
	// block identities. Never infer positions from a different revision.
	initial := draft.Revision <= 1 && p.Revision == draft.BaseRevision
	publishedEpoch := p.Epoch
	if p.blockEpoch.Valid {
		publishedEpoch = p.blockEpoch.Int64
		p.blockEpoch = sql.NullInt64{}
	}
	canAssign := p.Writable
	p.Writable = draft.State == "draft"
	p.ReviewEnabled = false
	p.Revision, p.Epoch, p.Updated = draft.Revision, draft.Epoch, draft.Updated
	p.Public, p.Descendants, p.Indexable, p.ShareID = false, false, false, ""
	p.document = ""
	projectPageParent(q, u, &p)
	err := q.QueryRow("SELECT title,html,body,yjs FROM page_review_drafts WHERE id=?", draft.ID).
		Scan(&p.Title, &p.HTML, &p.Body, &p.State)
	if initial {
		p.BlockSeed = legacyBlockSeed(Page{ID: p.ID, Epoch: publishedEpoch, HTML: p.HTML})
	} else {
		p.BlockSeed = legacyBlockSeed(p)
	}
	data := reviewDraftPage{Page: p, DraftID: draft.ID}
	// A guest can edit the draft without page edit permission. Only the
	// protected identities are needed to prevent unsavable local changes.
	if err == nil && p.Writable && !canAssign {
		plans, readErr := readDraftTasks(q, draft.ID)
		if readErr != nil {
			return reviewDraftPage{}, readErr
		}
		data.ProtectedTaskBlocks = slices.Sorted(maps.Keys(plans))
	}
	return data, err
}

func (s *Server) getPageReviewDraft(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, draft, err := s.accessPageReviewDraft(tx, r, u)
	if err != nil {
		return err
	}
	if id := r.URL.Query().Get("draftId"); id != "" && parseID(id) != draft.ID {
		return sql.ErrNoRows
	}
	data, err := readReviewPage(tx, page, user, draft)
	if err != nil {
		return err
	}
	write(w, 200, data)
	return nil
}

func (s *Server) savePageReviewDraft(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		saveInput
		DraftID int64 `json:"draftId"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if raw := r.URL.Query().Get("draftId"); raw != "" {
		queryID := parseID(raw)
		if in.DraftID != 0 && in.DraftID != queryID {
			return problem{400, "草稿编号不一致"}
		}
		in.DraftID = queryID
	}
	if in.DraftID <= 0 {
		return problem{400, "请指定草稿编号"}
	}
	if _, err := base64.StdEncoding.DecodeString(in.State); err != nil {
		return problem{400, "协作状态格式无效"}
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = u.lang.text("未命名页面")
	}
	var err error
	in.rawHTML = in.HTML
	in.HTML, err = s.cleanPageHTML(in.HTML)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, draft, err := s.accessPageReviewDraft(tx, r, u)
	if err != nil {
		return err
	}
	data, err := readReviewPage(tx, page, user, draft)
	if err != nil {
		return err
	}
	if draft.ID != in.DraftID || draft.Revision != in.Revision || draft.Epoch != in.Epoch || draft.State != "draft" {
		write(w, 409, data)
		return nil
	}
	changed, err := s.reviseReviewDraft(tx, page, user, draft, &data, in.saveInput)
	if err != nil {
		return err
	}
	if changed {
		if err = tx.Commit(); err != nil {
			return err
		}
		s.draftCollab.publish(draft.ID, savedRevisionNotice(data.Page, in.saveInput))
	}
	write(w, 200, data)
	return nil
}

func (s *Server) reviseReviewDraft(tx *sql.Tx, page Page, user User, draft reviewDraft, data *reviewDraftPage, in saveInput) (bool, error) {
	taskChanged, err := updateDraftTasks(tx, page, draft, *data, in)
	if err != nil {
		return false, err
	}
	changed := taskChanged || data.Title != in.Title || data.HTML != in.HTML || data.Body != in.Body || data.State != in.State
	if !changed && !in.Source {
		return false, nil
	}
	if in.Source || in.State == "" && (data.State != "" || data.HTML != in.HTML || data.Body != in.Body) {
		draft.Epoch++
	}
	err = tx.QueryRow(`UPDATE page_review_drafts SET title=?,html=?,body=?,yjs=?,epoch=?,revision=revision+1,
		updated=unixepoch() WHERE id=? RETURNING revision,updated`, in.Title, in.HTML, in.Body, in.State, draft.Epoch, draft.ID).
		Scan(&draft.Revision, &draft.Updated)
	if err != nil {
		return false, err
	}
	if changed {
		if err = s.storeInline(tx, "draft", draft.ID, data.ID, data.Space, 0, int64(len(in.Title)+len(in.HTML)+len(in.Body)+len(in.State))); err != nil {
			return false, err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO page_review_editors VALUES(?,?)", draft.ID, user.ID); err != nil {
			return false, err
		}
	}
	data.Title, data.HTML, data.Body, data.State = in.Title, in.HTML, in.Body, in.State
	data.Epoch, data.Revision, data.Updated = draft.Epoch, draft.Revision, draft.Updated
	data.BlockSeed = legacyBlockSeed(data.Page)
	return true, nil
}

func (s *Server) comparePageReviewDraft(w http.ResponseWriter, r *http.Request, u User) error {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, true)
	if err != nil {
		return err
	}
	query := r.URL.Query()
	var draft reviewDraft
	var round *reviewRound
	if query.Has("roundId") {
		roundID := parseID(query.Get("roundId"))
		if roundID <= 0 {
			return sql.ErrNoRows
		}
		draft, err = scanReviewDraft(tx.QueryRow("SELECT "+reviewDraftFields+` FROM page_review_drafts WHERE page_id=? AND
			id=(SELECT draft_id FROM page_review_rounds WHERE id=?)`, page.ID, roundID))
		if err != nil {
			return err
		}
		round, err = readReviewRound(tx, draft.ID, roundID)
		if err != nil {
			return err
		}
		if round.State != "pending" {
			visible, err := canSeeReviewRecord(tx, page, user, draft.ID)
			if err != nil {
				return err
			}
			if !visible {
				return sql.ErrNoRows
			}
		}
	} else {
		if !page.ReviewEnabled {
			return sql.ErrNoRows
		}
		draft, err = activePageReviewDraft(tx, page.ID)
		if err != nil {
			return err
		}
		if draft.State == "pending" {
			round, err = readReviewRound(tx, draft.ID, 0)
			if err != nil {
				return err
			}
		}
	}
	if id := query.Get("draftId"); id != "" && parseID(id) != draft.ID {
		return sql.ErrNoRows
	}
	var after Page
	if round != nil {
		after.ID, after.Revision = page.ID, round.Revision
		err = tx.QueryRow("SELECT title,html,body FROM page_review_rounds WHERE id=?", round.ID).Scan(&after.Title, &after.HTML, &after.Body)
	} else {
		var data reviewDraftPage
		data, err = readReviewPage(tx, page, user, draft)
		after = data.Page
	}
	if err != nil {
		return err
	}
	before := page
	before.Revision, before.Writable = draft.BaseRevision, false
	err = tx.QueryRow(`SELECT h.title,d.version FROM history h JOIN history_documents d ON d.history_id=h.id
		WHERE h.page_id=? AND h.revision=?`, draft.PageID, draft.BaseRevision).Scan(&before.Title, &before.document)
	if err != nil {
		return err
	}
	if err = s.loadPage(&before); err != nil {
		return err
	}
	before.State, after.State = "", ""
	projectPageParent(tx, user, &before)
	var roundID int64
	if round != nil {
		roundID = round.ID
	}
	previous, feedback, err := previousReviewComparison(tx, draft.ID, roundID, user.ID)
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	lookup := newPageTitleLookup(tx, user, site)
	parts := []*string{&before.HTML, &after.HTML}
	if previous != nil {
		parts = append(parts, &previous.HTML)
	}
	for _, part := range parts {
		*part, err = lookup.project(*part)
		if err != nil {
			return err
		}
	}
	out := map[string]any{"before": before, "after": after, "round": round, "previous": previous, "feedback": feedback}
	// A pending draft cannot be edited. Never combine a historical round
	// with the currently editable draft's assignments.
	if page.Writable && draft.State != "published" && (round == nil || round.State == "pending") {
		plans, err := readDraftTasks(tx, draft.ID)
		if err != nil {
			return err
		}
		changes, err := taskImpact(tx, before, documentContent{HTML: after.HTML, Tasks: plans})
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			out["taskImpact"] = changes
		}
	}
	write(w, 200, out)
	return nil
}
