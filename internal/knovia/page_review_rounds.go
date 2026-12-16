package knovia

import (
	"database/sql"
	"errors"
)

const reviewRoundSchema = `
CREATE TABLE IF NOT EXISTS page_review_rounds (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	draft_id INTEGER NOT NULL REFERENCES page_review_drafts(id) ON DELETE CASCADE,
	revision INTEGER NOT NULL,
	author_id INTEGER NOT NULL REFERENCES users(id),
	mode TEXT NOT NULL CHECK(mode IN ('any','all')),
	state TEXT NOT NULL CHECK(state IN ('pending','returned','withdrawn','transferred','published')),
	title TEXT NOT NULL, html TEXT NOT NULL, body TEXT NOT NULL,
	note TEXT NOT NULL, section TEXT NOT NULL,
	created INTEGER NOT NULL DEFAULT(unixepoch()), ended INTEGER NOT NULL DEFAULT 0,
	UNIQUE(draft_id,revision)
);
CREATE UNIQUE INDEX IF NOT EXISTS page_review_pending_round ON page_review_rounds(draft_id) WHERE state='pending';
CREATE TABLE IF NOT EXISTS page_review_round_votes (
	round_id INTEGER NOT NULL REFERENCES page_review_rounds(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id),
	decision TEXT NOT NULL DEFAULT 'pending' CHECK(decision IN ('pending','approved','returned')),
	note TEXT NOT NULL DEFAULT '', section TEXT NOT NULL DEFAULT '', decided INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(round_id,user_id)
);
CREATE TABLE IF NOT EXISTS page_review_alert_rounds (
	alert_id INTEGER PRIMARY KEY REFERENCES page_review_alerts(id) ON DELETE CASCADE,
	round_id INTEGER NOT NULL REFERENCES page_review_rounds(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS page_review_once_results (
	round_id INTEGER PRIMARY KEY REFERENCES page_review_rounds(id) ON DELETE CASCADE
);`

func upgradePageReviewRounds(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(reviewRoundSchema); err != nil {
		return err
	}
	var hasMode, hasDuration bool
	if err = tx.QueryRow(`SELECT count(*) FILTER (WHERE name='mode'), count(*) FILTER (WHERE name='duration')
		FROM pragma_table_info('page_review_settings')`).Scan(&hasMode, &hasDuration); err != nil {
		return err
	}
	if !hasDuration {
		// Pages that already required review keep their existing publication policy.
		if _, err = tx.Exec(`ALTER TABLE page_review_settings ADD COLUMN duration TEXT NOT NULL DEFAULT 'continuous'
			CHECK(duration IN ('once','continuous'))`); err != nil {
			return err
		}
	}
	if !hasMode {
		_, err = tx.Exec(`ALTER TABLE page_review_settings ADD COLUMN mode TEXT NOT NULL DEFAULT 'any' CHECK(mode IN ('any','all'));
			ALTER TABLE page_review_reviewers RENAME TO page_review_single_reviewer;
			CREATE TABLE page_review_reviewers(
				page_id INTEGER NOT NULL REFERENCES page_review_settings(page_id) ON DELETE CASCADE,
				user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				PRIMARY KEY(page_id,user_id)
			);
			INSERT INTO page_review_reviewers SELECT page_id,user_id FROM page_review_single_reviewer;
			DROP TABLE page_review_single_reviewer;
			INSERT INTO page_review_rounds(draft_id,revision,author_id,mode,state,title,html,body,note,section,created)
				SELECT id,revision,author_id,'any','pending',title,html,body,note,section,updated FROM page_review_drafts
				WHERE state='pending' AND abandoned_at IS NULL AND reviewer_id IS NOT NULL;
			INSERT INTO page_review_round_votes(round_id,user_id)
				SELECT r.id,d.reviewer_id FROM page_review_rounds r JOIN page_review_drafts d ON d.id=r.draft_id
				WHERE r.state='pending';
			INSERT INTO page_review_alert_rounds(alert_id,round_id)
				SELECT a.id,r.id FROM page_review_alerts a JOIN page_review_rounds r ON r.draft_id=a.draft_id
				JOIN page_review_round_votes v ON v.round_id=r.id AND v.user_id=a.user_id
				WHERE a.kind='reviewRequest' AND r.state='pending';`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type reviewVote struct {
	reviewPerson
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
	Section  string `json:"section,omitempty"`
	Decided  int64  `json:"decided,omitempty"`
}

type reviewRound struct {
	ID        int64        `json:"id"`
	Number    int64        `json:"number"`
	Revision  int64        `json:"revision"`
	Mode      string       `json:"mode"`
	State     string       `json:"state"`
	Author    reviewPerson `json:"author"`
	Note      string       `json:"note"`
	Section   string       `json:"section"`
	Created   int64        `json:"created"`
	Ended     int64        `json:"ended,omitempty"`
	Reviewers []reviewVote `json:"reviewers"`
}

func readReviewRound(q reader, draftID, roundID int64) (*reviewRound, error) {
	var round reviewRound
	err := q.QueryRow(`SELECT r.id,(SELECT count(*) FROM page_review_rounds p WHERE p.draft_id=r.draft_id AND p.id<=r.id),
		r.revision,r.mode,r.state,u.id,u.name,u.id IN (SELECT user_id FROM suspended_users),r.note,r.section,r.created,r.ended
		FROM page_review_rounds r JOIN users u ON u.id=r.author_id
		WHERE r.draft_id=? AND (?=0 OR r.id=?) ORDER BY r.id DESC LIMIT 1`, draftID, roundID, roundID).
		Scan(&round.ID, &round.Number, &round.Revision, &round.Mode, &round.State, &round.Author.ID, &round.Author.Name, &round.Author.Suspended,
			&round.Note, &round.Section, &round.Created, &round.Ended)
	if errors.Is(err, sql.ErrNoRows) && roundID == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(`SELECT u.id,u.name,u.id IN (SELECT user_id FROM suspended_users),v.decision,v.note,v.section,v.decided FROM page_review_round_votes v
		JOIN users u ON v.user_id=u.id WHERE v.round_id=? ORDER BY u.name,u.id`, round.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	round.Reviewers = []reviewVote{}
	for rows.Next() {
		var vote reviewVote
		if err = rows.Scan(&vote.ID, &vote.Name, &vote.Suspended, &vote.Decision, &vote.Note, &vote.Section, &vote.Decided); err != nil {
			return nil, err
		}
		round.Reviewers = append(round.Reviewers, vote)
	}
	return &round, rows.Err()
}

func canManagePageReview(q reader, page Page, user User) bool {
	if page.ManagePermissions {
		return true
	}
	if !page.Writable {
		return false
	}
	var creator bool
	return q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_creation WHERE page_id=? AND creator_id=?)", page.ID, user.ID).Scan(&creator) == nil && creator
}

type reviewPolicy struct {
	Duration  string         `json:"duration,omitempty"`
	Mode      string         `json:"mode"`
	Reviewers []reviewPerson `json:"reviewers"`
	Reviewer  *reviewPerson  `json:"reviewer,omitempty"`
}

func configuredReviewPolicy(q reader, pageID int64) (reviewPolicy, error) {
	policy := reviewPolicy{Duration: "once", Mode: "any", Reviewers: []reviewPerson{}}
	err := q.QueryRow("SELECT duration,mode FROM page_review_settings WHERE page_id=?", pageID).Scan(&policy.Duration, &policy.Mode)
	if errors.Is(err, sql.ErrNoRows) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	rows, err := q.Query(`SELECT u.id,u.name,u.id IN (SELECT user_id FROM suspended_users) FROM page_review_reviewers r JOIN users u ON u.id=r.user_id
		WHERE r.page_id=? ORDER BY u.name,u.id`, pageID)
	if err != nil {
		return policy, err
	}
	defer rows.Close()
	for rows.Next() {
		var person reviewPerson
		if err = rows.Scan(&person.ID, &person.Name, &person.Suspended); err != nil {
			return policy, err
		}
		policy.Reviewers = append(policy.Reviewers, person)
	}
	if len(policy.Reviewers) > 0 {
		policy.Reviewer = &policy.Reviewers[0]
	}
	return policy, rows.Err()
}

type reviewExclusion struct {
	reviewPerson
	Reason string `json:"reason"`
}

type reviewEligibility struct {
	EligibleReviewers []reviewPerson    `json:"eligibleReviewers"`
	Exclusions        []reviewExclusion `json:"exclusions"`
	SubmitIssue       string            `json:"submitIssue,omitempty"`
}

func reviewerExclusion(q reader, draft reviewDraft, id int64) (string, error) {
	if id == draft.InitiatorID {
		return "草稿发起人不能审阅本稿", nil
	}
	if id == draft.AuthorID {
		return "当前草稿负责人不能审阅本稿", nil
	}
	_, err := currentReviewEditor(q, draft.PageID, id)
	if errors.Is(err, sql.ErrNoRows) {
		if _, activeErr := activeReviewUser(q, id); errors.Is(activeErr, sql.ErrNoRows) {
			return "帐号已停用", nil
		} else if activeErr != nil {
			return "", activeErr
		}
		return "已无本页编辑权限", nil
	}
	if err != nil {
		return "", err
	}
	var contributor bool
	err = q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_review_editors WHERE draft_id=? AND user_id=?)", draft.ID, id).Scan(&contributor)
	if contributor {
		return "参与过本稿的实际编写", nil
	}
	return "", err
}

func reviewSubmissionEligibility(q reader, draft reviewDraft, policy reviewPolicy) (reviewEligibility, error) {
	result := reviewEligibility{EligibleReviewers: []reviewPerson{}, Exclusions: []reviewExclusion{}}
	for _, person := range policy.Reviewers {
		reason, err := reviewerExclusion(q, draft, person.ID)
		if err != nil {
			return result, err
		}
		if reason != "" {
			result.Exclusions = append(result.Exclusions, reviewExclusion{person, reason})
		} else {
			result.EligibleReviewers = append(result.EligibleReviewers, person)
		}
	}
	switch {
	case len(policy.Reviewers) == 0:
		result.SubmitIssue = "本页尚未指定审阅人，请先设置审阅人。"
	case policy.Mode == "all" && len(result.Exclusions) > 0:
		result.SubmitIssue = "会签需要所有指定审阅人均可审阅，请调整审阅设置。"
	case len(result.EligibleReviewers) == 0:
		result.SubmitIssue = "本稿没有可送交的审阅人，请调整审阅设置。"
	}
	return result, nil
}

type priorReview struct {
	ID       int64  `json:"id"`
	Number   int64  `json:"number"`
	Revision int64  `json:"revision"`
	Title    string `json:"title"`
	HTML     string `json:"html"`
	Decision string `json:"decision"`
	Note     string `json:"note"`
	Section  string `json:"section"`
}

type reviewFeedback struct {
	RoundID int64        `json:"roundId"`
	Author  reviewPerson `json:"author"`
	Text    string       `json:"text"`
	Section string       `json:"section"`
}

func previousReviewComparison(q reader, draftID, roundID, userID int64) (*priorReview, []reviewFeedback, error) {
	var previous priorReview
	err := q.QueryRow(`SELECT r.id,(SELECT count(*) FROM page_review_rounds p WHERE p.draft_id=r.draft_id AND p.id<=r.id),
		r.revision,r.title,r.html,v.decision,v.note,v.section FROM page_review_rounds r
		JOIN page_review_round_votes v ON v.round_id=r.id WHERE r.draft_id=? AND (?=0 OR r.id<?) AND v.user_id=?
		AND v.decision<>'pending' ORDER BY r.id DESC LIMIT 1`, draftID, roundID, roundID, userID).
		Scan(&previous.ID, &previous.Number, &previous.Revision, &previous.Title, &previous.HTML, &previous.Decision, &previous.Note, &previous.Section)
	var prior *priorReview
	if err == nil {
		prior = &previous
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	rows, err := q.Query(`SELECT r.id,u.id,u.name,u.id IN (SELECT user_id FROM suspended_users),v.note,v.section FROM page_review_rounds r
		JOIN page_review_round_votes v ON v.round_id=r.id JOIN users u ON u.id=v.user_id
		WHERE r.draft_id=? AND (?=0 OR r.id<?) AND v.decision='returned' ORDER BY r.id DESC`, draftID, roundID, roundID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	feedback := []reviewFeedback{}
	for rows.Next() {
		var item reviewFeedback
		if err = rows.Scan(&item.RoundID, &item.Author.ID, &item.Author.Name, &item.Author.Suspended, &item.Text, &item.Section); err != nil {
			return nil, nil, err
		}
		feedback = append(feedback, item)
	}
	return prior, feedback, rows.Err()
}
