package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Keep abandoned submissions for review history while allowing a new active draft.
// SQLite installations predating abandonment have the original partial unique index.
func upgradeReviewAbandonment(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var upgraded bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('page_review_drafts') WHERE name='abandoned_at')").Scan(&upgraded); err != nil {
		return err
	}
	if !upgraded {
		if _, err = tx.Exec(`ALTER TABLE page_review_drafts ADD COLUMN abandoned_at INTEGER;
			ALTER TABLE page_review_drafts ADD COLUMN abandoned_by INTEGER REFERENCES users(id);
			ALTER TABLE page_review_drafts ADD COLUMN abandon_reason TEXT NOT NULL DEFAULT '';
			DROP INDEX IF EXISTS page_review_active_draft;`); err != nil {
			return err
		}
	}
	var hasInitiator bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('page_review_drafts') WHERE name='initiator_id')").Scan(&hasInitiator); err != nil {
		return err
	}
	if !hasInitiator {
		// Before this column existed a transfer replaced author_id. An earlier submission
		// identifies the original owner when the old draft has that evidence.
		if _, err = tx.Exec(`ALTER TABLE page_review_drafts ADD COLUMN initiator_id INTEGER REFERENCES users(id);
			UPDATE page_review_drafts AS d SET initiator_id=COALESCE((
				SELECT s.author_id FROM page_review_comments s WHERE s.draft_id=d.id AND s.kind='submit'
				AND NOT EXISTS(SELECT 1 FROM page_review_comments t WHERE t.draft_id=d.id AND t.kind='transfer' AND t.id<s.id)
				ORDER BY s.id LIMIT 1), d.author_id)`); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS page_review_active_draft ON page_review_drafts(page_id)
		WHERE state<>'published' AND abandoned_at IS NULL`); err != nil {
		return err
	}
	return tx.Commit()
}

const reviewRecordVisibility = `d.page_id=?1 AND (?3 OR d.author_id=?2 OR d.initiator_id=?2 OR d.reviewer_id=?2
	OR EXISTS(SELECT 1 FROM page_review_editors e WHERE e.draft_id=d.id AND e.user_id=?2)
	OR EXISTS(SELECT 1 FROM page_review_participants p WHERE p.draft_id=d.id AND p.user_id=?2)
	OR EXISTS(SELECT 1 FROM page_review_rounds r WHERE r.draft_id=d.id AND (r.author_id=?2 OR EXISTS(
		SELECT 1 FROM page_review_round_votes v WHERE v.round_id=r.id AND v.user_id=?2))))`

const closedReviewRecord = "(d.state='published' OR d.abandoned_at IS NOT NULL)"

func canSeeReviewRecord(q reader, page Page, user User, draftID int64) (bool, error) {
	if page.Deleted {
		return false, nil
	}
	if err := requireReviewContent(q, page, user.ID); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var allowed bool
	err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_review_drafts d WHERE "+reviewRecordVisibility+" AND d.id=?4)",
		page.ID, user.ID, canManagePageReview(q, page, user), draftID).Scan(&allowed)
	return allowed, err
}

func hasClosedReviewRecords(q reader, page Page, user User) (bool, error) {
	var found bool
	err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_review_drafts d WHERE "+closedReviewRecord+" AND "+reviewRecordVisibility+")",
		page.ID, user.ID, page.CanManageReview).Scan(&found)
	return found, err
}

func (s *Server) discardReviewDraft(tx *sql.Tx, page Page, user User, draft reviewDraft, in pageReviewAction) error {
	if draft.AuthorID != user.ID {
		return problem{403, "只有草稿发起人或接手人可以放弃本稿"}
	}
	if draft.State != "draft" {
		return problem{409, "请先撤回送审，再放弃本稿"}
	}
	var submitted bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_rounds WHERE draft_id=?1)
		OR EXISTS(SELECT 1 FROM page_review_comments WHERE draft_id=?1 AND kind='submit')`, draft.ID).Scan(&submitted)
	if err != nil {
		return err
	}
	if !submitted {
		_, err = tx.Exec("DELETE FROM page_review_drafts WHERE id=?", draft.ID)
		return err
	}
	if strings.TrimSpace(in.Note) == "" {
		return problem{400, "请填写放弃本稿的原因"}
	}
	if err = pruneDraftAttachments(tx, draft.ID); err != nil {
		return err
	}
	var remaining int64
	err = tx.QueryRow(`UPDATE page_review_drafts SET abandoned_at=unixepoch(),abandoned_by=?,abandon_reason=?,
		title=COALESCE((SELECT title FROM page_review_rounds WHERE draft_id=? ORDER BY id DESC LIMIT 1),?),
		html='',body='',yjs='',revision=revision+1,updated=unixepoch() WHERE id=? RETURNING length(CAST(title AS BLOB))`, user.ID, in.Note, draft.ID, page.Title, draft.ID).Scan(&remaining)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE storage_objects SET bytes=? WHERE kind='draft' AND oid=CAST(? AS TEXT)", remaining, draft.ID)
	return err
}

// Files referenced by a previous submission stay private even if a later edit removes them.
// Promoted files have an ordinary page attachment row and no longer need draft metadata.
func pruneDraftAttachments(tx *sql.Tx, draftID int64) error {
	rows, err := tx.Query("SELECT id FROM review_draft_files WHERE draft_id=?", draftID)
	if err != nil {
		return err
	}
	obsolete := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		obsolete[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(obsolete) == 0 {
		return err
	}
	rows, err = tx.Query("SELECT html FROM page_review_rounds WHERE draft_id=?", draftID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var source string
		if err = rows.Scan(&source); err != nil {
			return err
		}
		_, err = rewriteReferences(source, func(ref string) (string, error) {
			u, err := url.Parse(ref)
			if err == nil && u.Host == "" && u.Scheme == "" && strings.HasPrefix(u.Path, "/") {
				delete(obsolete, attachmentReference(u))
			}
			return ref, nil
		})
		if err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for id := range obsolete {
		if _, err = tx.Exec("DELETE FROM review_draft_files WHERE draft_id=? AND id=?", draftID, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM review_draft_files WHERE draft_id=? AND id IN (SELECT id FROM files)", draftID)
	return err
}

func (s *Server) archivedDraftFileAccess(q reader, u User, draftID int64) error {
	var pageID int64
	if err := q.QueryRow("SELECT page_id FROM page_review_drafts d WHERE d.id=? AND "+closedReviewRecord, draftID).Scan(&pageID); err != nil {
		return err
	}
	p, err := s.live(q, u, pageID, false)
	if err != nil {
		return err
	}
	ok, err := canSeeReviewRecord(q, p, u, draftID)
	if err == nil && !ok {
		return sql.ErrNoRows
	}
	return err
}

type reviewRecord struct {
	AuthorSuspended bool   `json:"authorSuspended,omitempty"`
	ActorSuspended  bool   `json:"actorSuspended,omitempty"`
	DraftID         int64  `json:"draftId"`
	BaseRevision    int64  `json:"baseRevision"`
	State           string `json:"state"`
	Title           string `json:"title"`
	Author          string `json:"author"`
	Updated         int64  `json:"updated"`
	Actor           string `json:"actor,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

const reviewRecordFields = `d.id,d.base_revision,CASE WHEN d.abandoned_at IS NOT NULL THEN 'abandoned' ELSE d.state END,
	d.title,(SELECT name FROM users WHERE id=d.author_id),d.updated,
	coalesce((SELECT name FROM users WHERE id=d.abandoned_by),''),d.abandon_reason,
	d.author_id IN (SELECT user_id FROM suspended_users), EXISTS(SELECT 1 FROM suspended_users WHERE user_id=d.abandoned_by)`

func scanReviewRecord(row scanner) (reviewRecord, error) {
	var r reviewRecord
	err := row.Scan(&r.DraftID, &r.BaseRevision, &r.State, &r.Title, &r.Author, &r.Updated, &r.Actor, &r.Reason, &r.AuthorSuspended, &r.ActorSuspended)
	return r, err
}

type reviewRoundSummary struct {
	ID       int64  `json:"id"`
	State    string `json:"state"`
	Created  int64  `json:"created"`
	Revision int64  `json:"revision"`
}

func (s *Server) reviewRecords(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page, user, err := s.reviewPage(tx, r, u, true)
	if err != nil {
		return err
	}
	args := []any{page.ID, user.ID, canManagePageReview(tx, page, user)}
	base := "SELECT " + reviewRecordFields + " FROM page_review_drafts d WHERE " + reviewRecordVisibility
	if r.PathValue("draft") == "" {
		rows, err := tx.Query(base+" AND "+closedReviewRecord+" ORDER BY d.updated DESC,d.id DESC", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		result := []reviewRecord{}
		for rows.Next() {
			record, err := scanReviewRecord(rows)
			if err != nil {
				return err
			}
			result = append(result, record)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		write(w, 200, result)
		return nil
	}
	draftID := parseID(r.PathValue("draft"))
	record, err := scanReviewRecord(tx.QueryRow(base+" AND d.id=?4", append(args, draftID)...))
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT id,state,created,revision FROM page_review_rounds WHERE draft_id=? ORDER BY id DESC", draftID)
	if err != nil {
		return err
	}
	defer rows.Close()
	rounds := []reviewRoundSummary{}
	for rows.Next() {
		var round reviewRoundSummary
		if err = rows.Scan(&round.ID, &round.State, &round.Created, &round.Revision); err != nil {
			return err
		}
		rounds = append(rounds, round)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	comments, err := reviewComments(tx, draftID)
	if err != nil {
		return err
	}
	result := map[string]any{"record": record, "rounds": rounds, "comments": comments}
	// Older published drafts did not keep per-round snapshots. Their approved content is in version history.
	if len(rounds) == 0 && record.State == "published" {
		var snapshot Page
		snapshot.ID, snapshot.Revision = page.ID, record.BaseRevision+1
		err = tx.QueryRow(`SELECT h.title,coalesce(v.version,''),h.html FROM history h LEFT JOIN history_documents v ON v.history_id=h.id
			WHERE h.page_id=? AND h.revision=?`, page.ID, snapshot.Revision).Scan(&snapshot.Title, &snapshot.document, &snapshot.HTML)
		if err == nil {
			if err = s.loadPage(&snapshot); err != nil {
				return err
			}
			site, err := s.pageLinkSite(tx, r)
			if err != nil {
				return err
			}
			snapshot.HTML, err = newPageTitleLookup(tx, user, site).project(snapshot.HTML)
			if err != nil {
				return err
			}
			snapshot.State = ""
			result["published"] = snapshot
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	write(w, 200, result)
	return nil
}
