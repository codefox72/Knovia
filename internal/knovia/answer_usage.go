package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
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

// Trust changes how documents are shared, never the day's remaining quota.
// Keep legacy counters for previous installations, including requests that
// predate token reports. Count each physical call exactly once.
func workspaceAnswerUsage(q reader, day string) (u answerUsage, tested, reports bool, err error) {
	err = q.QueryRow(`SELECT coalesce((SELECT tested FROM answer_model_state),0),
 coalesce((SELECT supports_tokens FROM answer_model_state),0),
 coalesce(sum(CASE WHEN external=0 THEN calls END),0)+coalesce((SELECT calls FROM external_answer_usage WHERE day=?1),0),
 coalesce(sum(reported),0),coalesce(sum(detailed),0),coalesce(sum(input),0),coalesce(sum(output),0),coalesce(sum(total),0)
 FROM answer_token_usage WHERE day=?1`, day).Scan(&tested, &reports, &u.Calls, &u.Reported, &u.Detailed, &u.Input, &u.Output, &u.Total)
	u.Day = day
	return
}

func (a *answerModel) workspaceBudget(tx *sql.Tx, day string) error {
	u, _, reports, err := workspaceAnswerUsage(tx, day)
	if err != nil {
		return err
	}
	if a.dailyCalls > 0 && u.Calls >= int64(a.dailyCalls) || reports && a.dailyTokens > 0 && u.Total >= a.dailyTokens {
		return errAnswerBudget
	}
	return nil
}

func (a *answerModel) reserveWorkspaceCall(tx *sql.Tx, day string) error {
	if err := a.workspaceBudget(tx, day); err != nil {
		return err
	}
	if a.external != nil {
		if err := a.external.reserveCall(tx, day); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO answer_token_usage(day,external,calls,reported,detailed,input,output,total)
 VALUES(?,?,1,0,0,0,0,0) ON CONFLICT(day,external) DO UPDATE SET calls=calls+1`, day, a.external != nil)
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
	if s.answers != nil {
		view.DailyCalls, view.DailyTokens = s.answers.dailyCalls, s.answers.dailyTokens
	}
	var err error
	view.Usage, view.Tested, view.SupportsTokens, err = workspaceAnswerUsage(s.readers, time.Now().UTC().Format(time.DateOnly))
	if err != nil {
		return err
	}
	write(w, 200, view)
	return nil
}
