package knovia

import (
	"database/sql"
	"net/http"
	"strings"
	"unicode/utf8"
)

func (s *Server) apiDraft(w http.ResponseWriter, r *http.Request, a *apiRequest, id int64) error {
	var in struct {
		Action            string
		DraftID, Revision *int64
		Body, Note        *string
	}
	if err := readAPIJSON(w, r, map[string]any{
		"action": &in.Action, "draftId": &in.DraftID, "revision": &in.Revision, "body": &in.Body, "note": &in.Note,
	}); err != nil {
		return err
	}
	if in.Action != "create" && (in.DraftID == nil || *in.DraftID < 1 || in.Revision == nil || *in.Revision < 1) {
		return apiInvalid
	}
	status := http.StatusOK
	var note string
	switch in.Action {
	case "create":
		if in.DraftID != nil || in.Revision != nil || in.Note != nil {
			return apiInvalid
		}
		status = http.StatusCreated
	case "save":
		if in.Body == nil || in.Note != nil {
			return apiInvalid
		}
	case "submit":
		if in.Body != nil {
			return apiInvalid
		}
		if in.Note != nil {
			note = strings.TrimSpace(*in.Note)
			if utf8.RuneCountInString(note) > 4000 {
				return apiInvalid
			}
		}
	default:
		return apiInvalid
	}
	var save saveInput
	if in.Body != nil {
		html, err := apiText(*in.Body)
		if err != nil {
			return err
		}
		save = saveInput{Body: *in.Body, HTML: html, rawHTML: html}
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = a.active(tx); err != nil {
		return err
	}
	p, err := s.apiWritePage(tx, a, id, false)
	if err != nil {
		return err
	}
	if err = requireReviewContent(tx, p, a.user.ID); err != nil {
		return err
	}
	if err = apiCheckTag(r, p); err != nil {
		return err
	}
	if !p.ReviewEnabled {
		return apiConflict
	}
	if in.Action == "create" {
		if err = s.startReviewDraft(tx, p, a.user); err != nil {
			return err
		}
	}
	draft, err := activePageReviewDraft(tx, id)
	if err != nil {
		return err
	}
	if draft.BaseRevision != p.Revision || draft.State != "draft" || in.Action != "create" && (draft.ID != *in.DraftID || draft.Revision != *in.Revision) {
		return apiConflict
	}
	var notice revisionNotice
	var changed bool
	if in.Body != nil {
		data, err := readReviewPage(tx, p, a.user, draft)
		if err != nil {
			return err
		}
		data.tasks, err = readDraftTasks(tx, draft.ID)
		if err != nil {
			return err
		}
		if !apiPlainPage(data.Page) {
			return apiUnsupported
		}
		save.Title = data.Title
		changed, err = s.reviseReviewDraft(tx, p, a.user, draft, &data, save)
		if err != nil {
			return err
		}
		notice = savedRevisionNotice(data.Page, save)
	} else if in.Action == "submit" {
		role, err := pageReviewRole(tx, a.user, draft)
		if err != nil {
			return err
		}
		if err = s.submitPageReview(tx, p, a.user, draft, role, pageReviewAction{Action: "submit", Note: note}); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		draft, err = activePageReviewDraft(tx, id)
		if err == sql.ErrNoRows {
			return apiConflict
		}
		if err != nil {
			return err
		}
	}
	result := map[string]any{"id": id, "draftId": draft.ID, "revision": draft.Revision, "baseRevision": draft.BaseRevision, "state": draft.State}
	if err = a.commitWrite(tx, status, result); err != nil {
		return err
	}
	if changed {
		s.draftCollab.publish(draft.ID, notice)
	}
	return nil
}
