package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"slices"
)

type answerLimit struct {
	Space          int64  `json:"space"`
	Name           string `json:"name"`
	Inherited      bool   `json:"inherited"`
	Calls          int64  `json:"calls"`
	Tokens         int64  `json:"tokens"`
	UsedCalls      int64  `json:"usedCalls"`
	UsedTokens     int64  `json:"usedTokens"`
	Reported       int64  `json:"reported"`
	SupportsTokens bool   `json:"supportsTokens"`
}

var errSpaceBudget = errors.New("space answer limit reached")

func (v answerLimit) blocked() bool {
	return v.Calls > 0 && v.UsedCalls >= v.Calls || v.SupportsTokens && v.Tokens > 0 && v.UsedTokens >= v.Tokens
}

const meterQuery = "SELECT space_id,name,inherited,calls,tokens,used_calls,used_tokens,reported,supports_tokens FROM answer_space_meters"

func scanAnswerLimit(row scanner) (answerLimit, error) {
	var v answerLimit
	err := row.Scan(&v.Space, &v.Name, &v.Inherited, &v.Calls, &v.Tokens, &v.UsedCalls, &v.UsedTokens, &v.Reported, &v.SupportsTokens)
	return v, err
}

func spaceAnswerLimit(tx *sql.Tx, space int64) (answerLimit, error) {
	return scanAnswerLimit(tx.QueryRow(meterQuery+" WHERE space_id=?", space))
}

// Reserve once per distinct space contributing input to the model, even
// when several passages or attachments were selected from the same space.
func contributingSpaces(candidates []answerCitation) []int64 {
	ids := make([]int64, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.Space)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func reserveSpaceCalls(tx *sql.Tx, day string, user int64, spaces []int64) error {
	for _, id := range spaces {
		if err := answerBudget(tx, id, user); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO answer_member_usage(day,space_id,user_id,calls) VALUES(?,?,?,1) ON CONFLICT(day,space_id,user_id) DO UPDATE SET calls=calls+1", day, id, user); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO answer_space_usage(day,space_id,calls) VALUES(?,?,1)
   ON CONFLICT(day,space_id) DO UPDATE SET calls=calls+1`, day, id); err != nil {
			return err
		}
	}
	return nil
}

type answerLimitSettings struct {
	Revision       string        `json:"revision"`
	Calls          int64         `json:"calls"`
	Tokens         int64         `json:"tokens"`
	SupportsTokens bool          `json:"supportsTokens"`
	Spaces         []answerLimit `json:"spaces"`
}

func (s *Server) answerLimits(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Space    *int64 `json:"space"`
		Inherit  bool   `json:"inherit"`
		Calls    int64  `json:"calls"`
		Tokens   *int64 `json:"tokens"`
		Revision string `json:"revision"`
	}
	update := r.Method == "PUT"
	db := s.readers
	invalid := problem{400, "请求格式无效"}
	if update {
		db = s.db
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
		const maxValue = 1<<53 - 1
		if in.Space == nil || *in.Space < 0 || *in.Space == 0 && in.Inherit || in.Calls < 0 || in.Calls > maxValue || in.Tokens != nil && (*in.Tokens < 0 || *in.Tokens > maxValue) {
			return invalid
		}
	}
	tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	d := answerLimitSettings{Spaces: []answerLimit{}}
	if err = tx.QueryRow(`SELECT revision,calls,tokens,coalesce((SELECT supports_tokens FROM answer_model_state),0) FROM answer_default_limits`).Scan(&d.Revision, &d.Calls, &d.Tokens, &d.SupportsTokens); err != nil {
		return err
	}
	if update {
		if in.Revision != d.Revision {
			return changedConnection
		}
		id := *in.Space
		tokens := d.Tokens
		if id != 0 {
			prior, err := spaceAnswerLimit(tx, id)
			if err != nil {
				return err
			}
			tokens = prior.Tokens
		}
		// Preserve dormant limits across temporary changes to a model without usage reports.
		if d.SupportsTokens {
			tokens = 0
		}
		if !in.Inherit && in.Tokens != nil {
			if !d.SupportsTokens && *in.Tokens != 0 {
				return problem{400, "当前模型未返回 token 用量，只能限制调用次数"}
			}
			tokens = *in.Tokens
		}
		d.Revision = rand.Text()
		switch {
		case id == 0:
			d.Calls, d.Tokens = in.Calls, tokens
		case in.Inherit:
			_, err = tx.Exec("DELETE FROM answer_space_limits WHERE space_id=?", id)
		default:
			_, err = tx.Exec("INSERT OR REPLACE INTO answer_space_limits(space_id,calls,tokens) VALUES(?,?,?)", id, in.Calls, tokens)
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE answer_default_limits SET revision=?,calls=?,tokens=?", d.Revision, d.Calls, d.Tokens); err != nil {
			return err
		}
		if err = recordAuditAction(tx, u.ID, id, "answers.limits", "calls,tokens"); err != nil {
			return err
		}
	}
	rows, err := tx.Query(meterQuery + " ORDER BY name COLLATE NOCASE,space_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanAnswerLimit(rows)
		if err != nil {
			return err
		}
		d.Spaces = append(d.Spaces, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, d)
	return nil
}
