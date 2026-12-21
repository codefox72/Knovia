package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"
)

// A missing row is unrestricted. Installing the table never rewrites a link.
const sharePolicySchema = `
CREATE TABLE IF NOT EXISTS space_share_policies (
 space_id INTEGER PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 max_days INTEGER NOT NULL CHECK(max_days BETWEEN 0 AND 3650),
 require_password INTEGER NOT NULL CHECK(require_password IN (0,1))
);`

type sharePolicy struct {
	MaxDays         int64 `json:"maxDays"`
	RequirePassword bool  `json:"requirePassword"`
	Revision        int64 `json:"revision"`
}

func readSharePolicy(q reader, space int64) (sharePolicy, error) {
	var policy sharePolicy
	err := q.QueryRow("SELECT max_days,require_password,revision FROM space_share_policies WHERE space_id=?", space).Scan(&policy.MaxDays, &policy.RequirePassword, &policy.Revision)
	if err == sql.ErrNoRows {
		return policy, nil
	}
	return policy, err
}

func (policy sharePolicy) validate(at int64, protected bool) error {
	if policy.MaxDays > 0 && (at == 0 || at > time.Now().Unix()+policy.MaxDays*86400) {
		return problem{400, "请在空间允许的最长有效期内设置截止时间"}
	}
	if policy.RequirePassword && !protected {
		return problem{400, "此空间要求访问密码，请通过 HTTPS 设置密码"}
	}
	return nil
}

// Omitted fields keep the stored settings. A legacy creation starts
// permanent and unprotected and must satisfy the same rules as a new client.
func (change shareChange) validatePolicy(policy sharePolicy, deadline *int64, previous int64, hash []byte) error {
	if deadline != nil {
		previous = *deadline
	}
	if change.nextHash != nil {
		hash = change.nextHash
	}
	return policy.validate(previous, len(hash) > 0)
}

type sharePolicyRequest struct {
	UserID, Expires                int64
	Revision, MaxDays              *int64
	RequirePassword, ApplyExisting *bool
	Preview                        string
	ConfirmRevocation              bool
}

type sharePolicyImpact struct {
	Preview   string `json:"preview"`
	Expires   int64  `json:"expires"`
	Deadline  int64  `json:"deadline"`
	Shorten   int    `json:"shorten"`
	Revoke    int    `json:"revoke"`
	Unchanged int    `json:"unchanged"`
	shorten   []int64
	revoke    []shareRecord
	earliest  int64
}

var staleSharePolicy = problem{409, "分享规则、链接或权限已变化，或预览已过期。请刷新后重新预览"}

const sharePolicyPreviewLifetime = 300

// Sign only server-derived state. Recompute the same absolute deadline from
// the expiry of the preview so reviewing a change never extends a link.
func (s *Server) inspectSharePolicy(tx *sql.Tx, space int64, in sharePolicyRequest, policy sharePolicy) (sharePolicyImpact, error) {
	out := sharePolicyImpact{Expires: in.Expires}
	if policy.MaxDays > 0 {
		out.Deadline = in.Expires - sharePolicyPreviewLifetime + policy.MaxDays*86400
	}
	var sharing bool
	if err := tx.QueryRow("SELECT sharing FROM space_profiles WHERE space_id=?", space).Scan(&sharing); err != nil {
		return out, err
	}
	mac := hmac.New(sha256.New, s.visitorKey)
	enc := json.NewEncoder(mac)
	if err := enc.Encode([]any{"space.sharePolicy", s.restoreGeneration, space, sharing, in.UserID, policy, *in.ApplyExisting, in.Expires}); err != nil {
		return out, err
	}
	links, err := listShares(tx, "WHERE x.space_id=? AND (x.expires_at=0 OR x.expires_at>?) ORDER BY x.id", space, time.Now().Unix())
	if err != nil {
		return out, err
	}
	for _, link := range links {
		if !link.eligible {
			continue
		}
		ops, manager, err := memberAbilities(tx, User{ID: link.CreatorID}, link.PageID, space)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return out, err
		}
		if !ops.Has("share") {
			continue
		}
		if link.ExpiresAt != 0 && (out.earliest == 0 || link.ExpiresAt < out.earliest) {
			out.earliest = link.ExpiresAt
		}
		if err = enc.Encode([]any{link.ID, link.PageID, link.CreatorID, link.ExpiresAt, link.AccessGeneration, link.PasswordProtected, link.Descendants, link.SelectedOnly, link.AutoNewChildren, link.Fixed, link.Prepared, manager, ops}); err != nil {
			return out, err
		}
		switch {
		case *in.ApplyExisting && policy.RequirePassword && !link.PasswordProtected:
			out.revoke = append(out.revoke, link)
		case *in.ApplyExisting && out.Deadline > 0 && (link.ExpiresAt == 0 || link.ExpiresAt > out.Deadline):
			out.shorten = append(out.shorten, link.ID)
		default:
			out.Unchanged++
			continue
		}
		if err = link.signPolicyScope(batchPageSnapshot{tx: tx}, enc, ops.Has("download")); err != nil {
			return out, err
		}
	}
	out.Shorten, out.Revoke = len(out.shorten), len(out.revoke)
	out.Preview = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

// Consent can change while the public chapter count stays the same. Include
// both pending decisions and the effective published scope for affected links.
func (link shareRecord) signPolicyScope(pages batchPageSnapshot, enc *json.Encoder, download bool) error {
	tx := pages.tx
	downloads := map[int64]bool{link.PageID: download}
	var chapters []publicChapter
	var err error
	if link.Prepared {
		// A prepared manifest has no public chapters. Bind its complete
		// ordered selection, including self-authored pages without consents.
		entries, err := link.fixedEntries(tx, false)
		if err != nil {
			return err
		}
		for _, p := range entries {
			if err = enc.Encode([]any{p.ID, p.Parent, p.position, p.HistoryID, p.version, p.epoch, p.author, p.Named, p.State, p.present, p.current, p.CanHistory}); err != nil {
				return err
			}
			downloads[p.ID] = p.download
			chapters = append(chapters, p.publicChapter)
		}
	} else {
		chapters, err = link.collectChapters(tx, "", downloads)
		if err != nil {
			return err
		}
	}
	if err = enc.Encode(downloads); err != nil {
		return err
	}
	for _, chapter := range chapters {
		state, err := pages.read(link.space, chapter.ID, link.CreatorID)
		if err != nil {
			return err
		}
		if err = enc.Encode([]any{state.ID, state.Revision, state.Epoch, state.Version, state.Rules}); err != nil {
			return err
		}
	}
	if !link.Descendants && !link.Fixed {
		return nil
	}
	var consents, selections string
	err = tx.QueryRow(`SELECT
 (SELECT json_group_array(json_array(c.page_id,c.author_id,c.state,p.parent_id,p.revision,p.epoch) ORDER BY c.page_id)
 FROM share_page_consents c JOIN pages p ON p.id=c.page_id WHERE c.share_id=?),
 (SELECT json_group_array(page_id ORDER BY page_id) FROM share_selected_chapters WHERE share_id=?)`, link.ID, link.ID).Scan(&consents, &selections)
	if err != nil {
		return err
	}
	return enc.Encode([]string{consents, selections})
}

func (s *Server) changeSharePolicy(preview bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, u User) error {
		w.Header().Set("Cache-Control", "private, no-store")
		var in sharePolicyRequest
		r.Body = maxRequestBody(w, r.Body, 4096)
		if err := read(w, r, &in); err != nil {
			return err
		}
		space := pageID(r)
		if space <= 0 || in.UserID != u.ID {
			return sql.ErrNoRows
		}
		db := s.db
		if preview {
			db = s.readers
		}
		tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: preview})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyManagementScope(tx, r, u, space); err != nil {
			return err
		}
		if in.MaxDays == nil || *in.MaxDays < 0 || *in.MaxDays > 3650 || in.RequirePassword == nil || in.ApplyExisting == nil || in.Revision == nil {
			return problem{400, "请确认分享规则，有效期应为 0 至 3650 的整数天"}
		}
		current, err := readSharePolicy(tx, space)
		if err != nil {
			return err
		}
		if current.Revision != *in.Revision {
			return staleSharePolicy
		}
		now := time.Now().Unix()
		if preview {
			in.Expires = now + sharePolicyPreviewLifetime
		} else if in.Preview == "" || in.Expires <= now || in.Expires > now+sharePolicyPreviewLifetime {
			return staleSharePolicy
		}
		policy := sharePolicy{MaxDays: *in.MaxDays, RequirePassword: *in.RequirePassword, Revision: current.Revision + 1}
		out, err := s.inspectSharePolicy(tx, space, in, policy)
		if err != nil {
			return err
		}
		if !preview {
			if !hmac.Equal([]byte(out.Preview), []byte(in.Preview)) {
				return staleSharePolicy
			}
			if out.Revoke > 0 && !in.ConfirmRevocation {
				return problem{400, "请确认撤销没有访问密码的链接"}
			}
			if err = out.apply(tx, space, u.ID, policy); err != nil {
				return err
			}
		}
		if shareDeadlinePassed(out.Expires) || shareDeadlinePassed(out.earliest) {
			return staleSharePolicy
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if preview {
			if err = s.recheckManagementScope(r, u, space); err != nil {
				return err
			}
			write(w, 200, out)
		} else {
			write(w, 200, map[string]any{"sharePolicy": policy})
		}
		return nil
	}
}

func (out sharePolicyImpact) apply(tx *sql.Tx, space, actor int64, policy sharePolicy) error {
	_, err := tx.Exec(`INSERT INTO space_share_policies(space_id,revision,max_days,require_password) VALUES(?,?,?,?)
 ON CONFLICT(space_id) DO UPDATE SET revision=excluded.revision,max_days=excluded.max_days,require_password=excluded.require_password`, space, policy.Revision, policy.MaxDays, policy.RequirePassword)
	if err != nil {
		return err
	}
	request := rand.Text()
	for _, item := range out.revoke {
		if err := item.revoke(tx, actor, request); err != nil {
			return err
		}
	}
	for _, id := range out.shorten {
		var alert activityAlert
		err := tx.QueryRow("UPDATE external_shares SET expires_at=?,access_generation=access_generation+1 WHERE id=? AND space_id=? RETURNING user_id,page_id", out.Deadline, id, space).Scan(&alert.User, &alert.Page)
		if err != nil {
			return err
		}
		if err = planShareReminder(tx, id, out.Deadline); err != nil {
			return err
		}
		// The manager has seen the deadline. A different creator still needs
		// the one-day reminder when a new cap leaves less than a day.
		if alert.User != actor && out.Deadline <= time.Now().Unix()+86400 {
			alert.Kind, alert.Space, alert.Request = "shareExpiry", space, id
			if err = addActivity(tx, alert); err != nil {
				return err
			}
		}
		item := shareRecord{ID: id, PageID: alert.Page, space: space}
		if err = item.auditSummary(tx, actor, "share.expiry", "expiresAt", request); err != nil {
			return err
		}
	}
	return recordWebAudit(tx, actor, space, space, "space", "space.sharePolicy.update", "maxDays,requirePassword,applyExisting", request)
}
