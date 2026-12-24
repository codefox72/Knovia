package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
)

// Distinguish an unavailable usage report from an explicit zero.
type answerUsage struct {
	Day      string `json:"day"`
	Calls    int64  `json:"calls"`
	Reported int64  `json:"reported"`
	Detailed int64  `json:"detailed"`
	Input    int64  `json:"input"`
	Output   int64  `json:"output"`
	Total    int64  `json:"total"`
}

func reportedUsage(raw json.RawMessage) answerUsage {
	var usage struct {
		Input  *int64 `json:"prompt_tokens"`
		Output *int64 `json:"completion_tokens"`
		Total  *int64 `json:"total_tokens"`
	}
	if json.Unmarshal(raw, &usage) != nil {
		return answerUsage{}
	}
	for _, value := range []*int64{usage.Input, usage.Output, usage.Total} {
		if value != nil && (*value < 0 || *value > 1<<32) {
			return answerUsage{}
		}
	}
	var out answerUsage
	if usage.Input != nil && usage.Output != nil {
		out.Detailed, out.Reported = 1, 1
		out.Input, out.Output = *usage.Input, *usage.Output
		out.Total = out.Input + out.Output
	}
	if usage.Total != nil {
		if *usage.Total < out.Total {
			return answerUsage{}
		}
		out.Total, out.Reported = *usage.Total, 1
	}
	return out
}

var errAnswerBudget = errors.New("workspace answer budget exhausted")

// Reserve once per request in the same transaction as all contributing spaces
// and members. External calls keep their original counter, including attempts
// made before token reporting was available. The model slot is held until the
// response's actual token usage has been recorded.
func (a *answerModel) reserveWorkspaceCall(tx *sql.Tx, day string) error {
	if a.external != nil {
		if err := a.external.reserveCall(tx, day); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`INSERT INTO answer_token_usage(day,external,calls,reported,detailed,input,output,total)
 VALUES(?1,?2,1,0,0,0,0,0) ON CONFLICT(day,external) DO UPDATE SET calls=calls+1
 WHERE (external OR ?3=0 OR calls<?3)
 AND (?4=0 OR total<?4 OR NOT EXISTS(SELECT 1 FROM answer_model_state WHERE supports_tokens=1))`,
		day, a.external != nil, a.dailyCalls, a.dailyTokens)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errAnswerBudget
	}
	return err
}

func (s *Server) recordAnswerUsage(day string, external bool, user int64, spaces []int64, usage answerUsage) error {
	if usage.Reported == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE answer_token_usage SET reported=reported+1,detailed=detailed+?,
 input=input+?,output=output+?,total=total+? WHERE day=? AND external=?`,
		usage.Detailed, usage.Input, usage.Output, usage.Total, day, external); err != nil {
		return err
	}
	// Keep the daily total exact. Assign the remainder in stable space ID order.
	n := int64(len(spaces))
	for i, id := range spaces {
		tokens := usage.Total / n
		if int64(i) < usage.Total%n {
			tokens++
		}
		if _, err = tx.Exec("UPDATE answer_member_usage SET tokens=tokens+?,reported=reported+? WHERE day=? AND space_id=? AND user_id=?", tokens, usage.Reported, day, id, user); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE answer_space_usage SET tokens=tokens+?,reported=reported+? WHERE day=? AND space_id=?", tokens, usage.Reported, day, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Server) writeAnswerSettings(w http.ResponseWriter) error {
	view := s.answerSettingsView()
	u := &view.Usage
	external := s.answers != nil && s.answers.external != nil
	if s.answers != nil {
		view.DailyCalls, view.DailyTokens = s.answers.dailyCalls, s.answers.dailyTokens
	}
	err := s.readers.QueryRow(`SELECT date('now'),COALESCE((SELECT tested FROM answer_model_state),0),COALESCE((SELECT supports_tokens FROM answer_model_state),0),
 CASE WHEN ?1 THEN COALESCE((SELECT calls FROM external_answer_usage WHERE day=date('now')),0) ELSE COALESCE(t.calls,0) END,
 COALESCE(t.reported,0),COALESCE(t.detailed,0),COALESCE(t.input,0),COALESCE(t.output,0),COALESCE(t.total,0)
 FROM (SELECT 1) LEFT JOIN answer_token_usage t ON t.day=date('now') AND t.external=?1`, external).
		Scan(&u.Day, &view.Tested, &view.SupportsTokens, &u.Calls, &u.Reported, &u.Detailed, &u.Input, &u.Output, &u.Total)
	if err != nil {
		return err
	}
	write(w, 200, view)
	return nil
}
