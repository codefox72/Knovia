package knovia

import (
	"database/sql"
	"errors"
)

// A one-time review ends its temporary grants at publication. Record exactly
// which published round had a read-only author at that point. An explicitly
// revoked author or an earlier return on the same draft must not qualify.
func rememberTemporaryAuthor(tx *sql.Tx, draft reviewDraft, roundID int64) error {
	var temporary bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_settings s
		JOIN page_review_draft_members m USING(page_id)
		WHERE s.page_id=? AND s.duration='once' AND m.user_id=?)`, draft.PageID, draft.AuthorID).Scan(&temporary)
	if err != nil || !temporary {
		return err
	}
	_, page, err := currentReviewUser(tx, draft.PageID, draft.AuthorID)
	if errors.Is(err, sql.ErrNoRows) || page.Writable {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO page_review_once_results(round_id) VALUES(?)", roundID)
	return err
}

func pageReviewNotificationVisible(q reader, user User, alert *notification) bool {
	if canReadPageReviewAlert(q, user, alert.Page, alert.Draft, alert.Kind) {
		return true
	}
	if alert.Kind != "reviewResult" || alert.Round == 0 {
		return false
	}
	if _, _, err := currentReviewUser(q, alert.Page, user.ID); err != nil {
		return false
	}
	var published bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_once_results o
		JOIN page_review_rounds r ON r.id=o.round_id JOIN page_review_drafts d ON d.id=r.draft_id
		WHERE r.id=? AND d.id=? AND d.page_id=? AND r.author_id=? AND r.state='published')`,
		alert.Round, alert.Draft, alert.Page, user.ID).Scan(&published)
	if err != nil || !published {
		return false
	}
	alert.Draft, alert.Round, alert.Actor = 0, 0, ""
	return true
}

func reviewActivityVisible(q reader, u User, alert notification) bool {
	user, page, err := currentReviewUser(q, alert.Page, u.ID)
	if err != nil || requireReviewContent(q, page, user.ID) != nil {
		return false
	}
	switch alert.Kind {
	case "draftMember":
		return !page.Writable
	case "reviewComment":
		var found bool
		err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_comments
			WHERE id=? AND draft_id=? AND kind='comment')`, alert.Request, alert.Draft).Scan(&found)
		if err != nil || !found {
			return false
		}
		visible, err := canSeeReviewRecord(q, page, user, alert.Draft)
		return err == nil && visible
	case "reviewBlocked":
		draft, err := activePageReviewDraft(q, page.ID)
		if err != nil || draft.ID != alert.Draft || !canResolveReviewBlock(q, user, page, draft.AuthorID, alert.Request) {
			return false
		}
		round, blocked, err := blockedReviewRound(q, draft)
		return err == nil && blocked && round == alert.Request
	default:
		return false
	}
}

// A missing owner requires a manager to transfer the draft (round ID zero).
// For a frozen submission the original voters determine whether it can finish.
// All voters, including previous approvers, must still qualify for unanimity.
func blockedReviewRound(q reader, draft reviewDraft) (int64, bool, error) {
	_, err := currentDraftParticipant(q, draft.PageID, draft.AuthorID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, true, nil
	}
	if err != nil || draft.State != "pending" {
		return 0, false, err
	}
	// Permission changes can cover a whole workspace. Read only the routing
	// fields and stop as soon as a single vote settles eligibility.
	rows, err := q.Query(`SELECT r.id,r.mode,v.user_id FROM page_review_rounds r
		JOIN page_review_round_votes v ON v.round_id=r.id
		WHERE r.draft_id=? AND r.state='pending'`, draft.ID)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	var round, voter int64
	var mode string
	for rows.Next() {
		if err := rows.Scan(&round, &mode, &voter); err != nil {
			return 0, false, err
		}
		_, err = currentReviewEditor(q, draft.PageID, voter)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
		if mode == "any" && err == nil {
			return 0, false, nil
		}
		if mode == "all" && err != nil {
			return round, true, nil
		}
	}
	return round, mode == "any", rows.Err()
}

func canResolveReviewBlock(q reader, user User, page Page, author, round int64) bool {
	if canManagePagePermissions(q, user, page.Space) {
		return true
	}
	return round != 0 && (user.ID == author || canManagePageReview(q, page, user))
}

// Permission and membership writers call this in their existing transaction.
// A zero space denotes a workspace-wide change such as account suspension.
func refreshAccessDependents(tx *sql.Tx, space int64) error {
	return refreshAffectedAccess(tx, space, verificationScope{})
}

func refreshAffectedAccess(tx *sql.Tx, space int64, plans verificationScope) error {
	if err := pruneTaskMail(tx, space); err != nil {
		return err
	}
	if err := pruneWatchDeliveries(tx, watchPruneTarget{space: space}); err != nil {
		return err
	}
	if err := pruneMattermostAccess(tx, space); err != nil {
		return err
	}
	if err := refreshPageAccess(tx, space, plans); err != nil {
		return err
	}
	if err := refreshFeedbackAccess(tx, space, plans); err != nil {
		return err
	}
	if err := refreshVerificationAccess(tx, space, plans); err != nil {
		return err
	}
	return refreshBlockedReviews(tx, space)
}

func refreshBlockedReviews(tx *sql.Tx, space int64) error {
	rows, err := tx.Query(`SELECT d.id,d.page_id,d.author_id,d.state FROM page_review_drafts d JOIN pages p ON p.id=d.page_id
		JOIN active_spaces s ON s.id=p.space_id WHERE d.state<>'published' AND d.abandoned_at IS NULL
		AND p.deleted=0 AND (?=0 OR p.space_id=?)`, space, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var draft reviewDraft
		if err := rows.Scan(&draft.ID, &draft.PageID, &draft.AuthorID, &draft.State); err != nil {
			return err
		}
		if err := refreshBlockedReview(tx, draft); err != nil {
			return err
		}
	}
	return rows.Err()
}

func clearReviewBlock(tx *sql.Tx, pageID int64) error {
	_, err := tx.Exec("DELETE FROM activity_alerts WHERE page_id=? AND kind='reviewBlocked'", pageID)
	return err
}

func refreshBlockedReview(tx *sql.Tx, draft reviewDraft) error {
	round, blocked, err := blockedReviewRound(tx, draft)
	if err != nil {
		return err
	}
	pageID := draft.PageID
	if !blocked {
		return clearReviewBlock(tx, pageID)
	}
	_, err = tx.Exec(`DELETE FROM activity_alerts WHERE page_id=? AND kind='reviewBlocked'
		AND (draft_id<>? OR request_id<>?)`, pageID, draft.ID, round)
	if err != nil {
		return err
	}

	rows, err := tx.Query(`SELECT user_id FROM active_managers WHERE space_id=(SELECT space_id FROM pages WHERE id=?)
		UNION SELECT creator_id FROM page_creation WHERE page_id=? AND creator_id IS NOT NULL AND ?<>0
		UNION SELECT ? WHERE ?<>0
		EXCEPT SELECT user_id FROM activity_alerts WHERE page_id=? AND kind='reviewBlocked'`,
		pageID, pageID, round, draft.AuthorID, round, pageID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		user, page, err := currentReviewUser(tx, pageID, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if canResolveReviewBlock(tx, user, page, draft.AuthorID, round) {
			err = addActivity(tx, activityAlert{User: id, Page: pageID, Draft: draft.ID, Request: round, Kind: "reviewBlocked"})
			if err != nil {
				return err
			}
		}
	}
	return rows.Err()
}
