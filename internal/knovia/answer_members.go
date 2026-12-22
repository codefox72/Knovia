package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
)

type memberAnswerMeter struct {
	Inherited  bool  `json:"inherited"`
	Disabled   bool  `json:"disabled"`
	Calls      int64 `json:"calls"`
	Tokens     int64 `json:"tokens"`
	UsedCalls  int64 `json:"usedCalls"`
	UsedTokens int64 `json:"usedTokens"`
	Reported   int64 `json:"reported"`
}

type memberAnswerSettings struct {
	Revision string            `json:"revision"`
	Default  memberAnswerMeter `json:"default"`
	Space    answerLimit       `json:"space"`
	Enabled  bool              `json:"enabled"`
}

const memberMeterFields = `a.inherited,a.disabled,a.calls,a.tokens,a.used_calls,a.used_tokens,a.reported`

func (v *memberAnswerMeter) fields() []any {
	return []any{&v.Inherited, &v.Disabled, &v.Calls, &v.Tokens, &v.UsedCalls, &v.UsedTokens, &v.Reported}
}

func memberAnswerSettingsFor(tx *sql.Tx, space int64) (*memberAnswerSettings, error) {
	var v memberAnswerSettings
	var revision, model string
	err := tx.QueryRow(`SELECT coalesce(d.revision,''),coalesce(d.calls,0),coalesce(d.tokens,0),m.revision
 FROM answer_model_state m LEFT JOIN answer_member_defaults d ON d.space_id=?1 WHERE m.tested=1`, space).
		Scan(&revision, &v.Default.Calls, &v.Default.Tokens, &model)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v.Space, err = spaceAnswerLimit(tx, space)
	if err != nil {
		return nil, err
	}
	v.Enabled = v.Space.Enabled
	v.Revision = impactToken(space, revision, model, v.Space.SupportsTokens)
	return &v, nil
}

var errMemberBudget = errors.New("member answer limit reached")
var errMemberDisabled = errors.New("member answers disabled")

func budgetStatus(err error) string {
	switch err {
	case errMemberDisabled:
		return "memberDisabled"
	case errMemberBudget:
		return "memberBudget"
	case errSpaceBudget:
		return "spaceBudget"
	}
	return ""
}

// Filter the search results and recheck under the same write lock as the reservation.
func answerBudget(tx *sql.Tx, space, user int64) error {
	limit, err := spaceAnswerLimit(tx, space)
	if err != nil {
		return err
	}
	var v memberAnswerMeter
	if err = tx.QueryRow("SELECT "+memberMeterFields+" FROM answer_member_meters a WHERE space_id=? AND user_id=?", space, user).Scan(v.fields()...); err != nil {
		return err
	}
	if v.Disabled {
		return errMemberDisabled
	}
	if limit.blocked() {
		return errSpaceBudget
	}
	if v.Calls > 0 && v.UsedCalls >= v.Calls || limit.SupportsTokens && v.Tokens > 0 && v.UsedTokens >= v.Tokens {
		return errMemberBudget
	}
	return nil
}

func (s *Server) setAnswerMemberLimit(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	if space <= 0 {
		return sql.ErrNoRows
	}
	var in struct {
		User     *int64 `json:"user"`
		Revision string `json:"revision"`
		Mode     string `json:"mode"`
		Calls    int64  `json:"calls"`
		Tokens   *int64 `json:"tokens"`
	}
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	cfg, err := memberAnswerSettingsFor(tx, space)
	if err != nil {
		return err
	}
	if cfg == nil || in.Revision != cfg.Revision {
		return quotaConflict()
	}
	// Both member defaults (user 0) and individual overrides belong to the
	// space. Workspace limits are managed separately in answerLimits.
	if !cfg.Enabled {
		return problem{409, "空间 AI 未开启，暂时无法修改成员配额"}
	}
	invalid := problem{400, "AI 配额设置无效"}
	const max = 1<<53 - 1
	if in.User == nil || *in.User < 0 || in.Calls < 0 || in.Calls > max || in.Tokens != nil && (*in.Tokens < 0 || *in.Tokens > max) {
		return invalid
	}
	id := *in.User
	prior := cfg.Default
	if id != 0 {
		if err = tx.QueryRow("SELECT "+memberMeterFields+" FROM answer_member_meters a WHERE space_id=? AND user_id=?", space, id).Scan(prior.fields()...); err != nil {
			return err
		}
	}
	tokens := int64(0)
	if in.Tokens != nil {
		tokens = *in.Tokens
	}
	if tokens > 0 && !cfg.Space.SupportsTokens {
		return problem{400, "当前模型未返回 token 用量，只能限制调用次数"}
	}
	switch in.Mode {
	case "limit":
		if !cfg.Space.SupportsTokens && in.Tokens == nil {
			tokens = prior.Tokens
		}
	case "inherit", "disabled", "unlimited":
		if id == 0 && in.Mode != "unlimited" || in.Calls != 0 || tokens != 0 {
			return invalid
		}
	default:
		return invalid
	}
	callsDefault, tokensDefault := cfg.Default.Calls, cfg.Default.Tokens
	if id == 0 {
		callsDefault, tokensDefault = in.Calls, tokens
	} else if in.Mode == "inherit" {
		_, err = tx.Exec("DELETE FROM answer_member_limits WHERE space_id=? AND user_id=?", space, id)
	} else {
		_, err = tx.Exec(`INSERT INTO answer_member_limits(space_id,user_id,calls,tokens,disabled) VALUES(?,?,?,?,?)
   ON CONFLICT(space_id,user_id) DO UPDATE SET calls=excluded.calls,tokens=excluded.tokens,disabled=excluded.disabled`, space, id, in.Calls, tokens, in.Mode == "disabled")
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO answer_member_defaults(space_id,calls,tokens,revision) VALUES(?,?,?,?)
  ON CONFLICT(space_id) DO UPDATE SET calls=excluded.calls,tokens=excluded.tokens,revision=excluded.revision`, space, callsDefault, tokensDefault, rand.Text())
	if err != nil {
		return err
	}
	kind, object := "space", space
	if id != 0 {
		kind, object = "user", id
	}
	if err = recordWebAudit(tx, u.ID, space, object, kind, "answers.memberLimits", "mode,calls,tokens", rand.Text()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"saved": true})
	return nil
}

// Personal reports include only current memberships and the signed-in user's counters.
func (s *Server) myAnswerLimits(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "no-store")
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	type entry struct {
		memberAnswerMeter
		Space          int64  `json:"space"`
		Name           string `json:"name"`
		Enabled        bool   `json:"enabled"`
		SupportsTokens bool   `json:"supportsTokens"`
		SpaceBlocked   bool   `json:"spaceBlocked"`
	}
	rows, err := tx.Query(`SELECT `+memberMeterFields+`,s.space_id,s.name,
 EXISTS(SELECT 1 FROM enabled_answer_spaces WHERE space_id=s.space_id),s.supports_tokens,
 (s.calls>0 AND s.used_calls>=s.calls OR s.supports_tokens AND s.tokens>0 AND s.used_tokens>=s.tokens)
 FROM answer_member_meters a JOIN answer_space_meters s ON s.space_id=a.space_id
 WHERE a.user_id=? AND (a.used_calls>0 OR EXISTS(SELECT 1 FROM answer_model_state WHERE tested=1))
 AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=s.space_id AND b.user_id=a.user_id)
 ORDER BY s.name,s.space_id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	spaces := []entry{}
	for rows.Next() {
		var item entry
		if err = rows.Scan(append(item.fields(), &item.Space, &item.Name, &item.Enabled, &item.SupportsTokens, &item.SpaceBlocked)...); err != nil {
			return err
		}
		spaces = append(spaces, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"spaces": spaces})
	return nil
}
