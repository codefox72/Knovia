package knovia

import (
	"encoding/json"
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

func (s *Server) recordAnswerUsage(day string, external bool, user int64, spaces []int64, usage answerUsage) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO answer_token_usage(day,external,calls,reported,detailed,input,output,total)
 VALUES(?,?,1,?,?,?,?,?) ON CONFLICT(day,external) DO UPDATE SET
 calls=calls+1,reported=reported+excluded.reported,detailed=detailed+excluded.detailed,
 input=input+excluded.input,output=output+excluded.output,total=total+excluded.total`,
		day, external, usage.Reported, usage.Detailed, usage.Input, usage.Output, usage.Total); err != nil {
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
	if external {
		view.DailyCalls = s.answers.external.DailyCalls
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
