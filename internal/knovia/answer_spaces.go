package knovia

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
)

// Connection checks and space grants refer to the exact same model. Model
// replacement invalidates old grants, including local-to-local changes.
func (a *answerModel) identity() string {
	if a == nil {
		return ""
	}
	if a.trustedTransport != nil {
		return digest("trusted/" + a.trustedTransport.fingerprint)
	}
	if a.external != nil {
		return a.external.fingerprint
	}
	return digest(fmt.Sprintf("local/%q/%q/%d", a.endpoint, a.model, a.client.Timeout))
}

func syncAnswerModel(tx *sql.Tx, a *answerModel, checked, tokens bool) error {
	var prior string
	if err := tx.QueryRow("SELECT coalesce((SELECT fingerprint FROM answer_model_state),'')").Scan(&prior); err != nil {
		return err
	}
	next := a.identity()
	if prior != next {
		if _, err := tx.Exec(resetExternalAnswerSpaces + " DELETE FROM answer_model_state"); err != nil {
			return err
		}
		if a != nil {
			if _, err := tx.Exec("INSERT INTO answer_model_state(singleton,fingerprint,revision) VALUES(1,?,?)", next, rand.Text()); err != nil {
				return err
			}
		}
	}
	if checked && a != nil {
		if _, err := tx.Exec("UPDATE answer_model_state SET tested=1,supports_tokens=? WHERE fingerprint=?", tokens, next); err != nil {
			return err
		}
	}
	return syncExternalAnswers(tx, a)
}

func (s *Server) spaceAnswers(w http.ResponseWriter, r *http.Request, u User) error {
	space, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || space <= 0 {
		return sql.ErrNoRows
	}
	s.answersMu.RLock()
	defer s.answersMu.RUnlock()
	if r.Method == "PUT" {
		if s.answers == nil {
			return sql.ErrNoRows
		}
		return s.updateExternalAnswers(w, r, u)
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	p := externalAnswerPolicy{Mode: "off"}
	if s.answers != nil {
		p, err = s.answers.policy(tx, u, answerScope{User: u.ID, Space: space})
		if err != nil {
			return err
		}
	}
	limit, err := spaceAnswerLimit(tx, space)
	if err != nil {
		return err
	}
	write(w, 200, struct {
		externalAnswerPolicy
		Limit answerLimit `json:"limit"`
	}{p, limit})
	return nil
}
