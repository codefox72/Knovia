package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

type accessGrant struct {
	Role      string    `json:"role"`
	Name      string    `json:"name,omitempty"`
	Abilities abilities `json:"abilities"`
}

type accessImpact struct {
	permissionImpact
	Role    string        `json:"role"`
	Options []accessGrant `json:"options"`
	change  pagePermissions
}

// Prefer the smallest sufficient existing role. A custom set can carry
// independent abilities, so editing alone is never sufficient if it would
// replace an existing entitlement. Reading stays within the read-only preset.
func (item pageAccessItem) grants(tx *sql.Tx) ([]accessGrant, error) {
	rows, err := tx.Query("SELECT 'set:'||id,name FROM permission_sets WHERE space_id=? ORDER BY id", item.Space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	preset := "view"
	if item.Operation == "edit" {
		preset = "edit"
	}
	candidates := []accessGrant{{Role: preset}}
	for rows.Next() {
		var grant accessGrant
		if err = rows.Scan(&grant.Role, &grant.Name); err != nil {
			return nil, err
		}
		candidates = append(candidates, grant)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var choices []accessGrant
	for _, grant := range candidates {
		ops, err := roleAbilities(tx, item.Space, grant.Role)
		if err != nil {
			return nil, err
		}
		if !ops.Has(item.Operation) || item.Operation == "read" && !containsAbilities(readAbilities, ops) || !containsAbilities(ops, item.Abilities) {
			continue
		}
		grant.Abilities = ops
		if len(choices) == 0 || len(ops) < len(choices[0].Abilities) {
			choices = []accessGrant{grant}
		} else if len(ops) == len(choices[0].Abilities) {
			choices = append(choices, grant)
		}
	}
	return choices, nil
}

func containsAbilities(ops, required abilities) bool {
	for _, key := range required {
		if !ops.Has(key) {
			return false
		}
	}
	return true
}

var invalidAccessGrant = problem{400, "请选择符合申请范围且保留原权限的集合"}

func (item pageAccessItem) preview(tx *sql.Tx, actor User, role, generation string) (accessImpact, error) {
	var out accessImpact
	choices, err := item.grants(tx)
	if err != nil {
		return out, err
	}
	if len(choices) == 0 {
		return out, invalidAccessGrant
	}
	if role == "" {
		role = choices[0].Role
	}
	if !slices.ContainsFunc(choices, func(g accessGrant) bool { return g.Role == role }) {
		return out, invalidAccessGrant
	}
	out.Role, out.Options = role, choices

	// Read existing grants server-side. Preserve the default and all other
	// principals exactly, including grants made before a member left.
	var data pagePermissionDetails
	if err = readGrantRows(tx, item.Page, &data); err != nil {
		return out, err
	}
	change := pagePermissions{Restricted: true, Grants: data.Grants}
	index := slices.IndexFunc(change.Grants, func(g pageGrant) bool { return g.User == item.Requester })
	if index < 0 {
		change.Grants = append(change.Grants, pageGrant{User: item.Requester, Role: role})
	} else {
		change.Grants[index].Role = role
	}
	out.change = change
	out.permissionImpact, err = permissionImpactPreview(tx, actor, "page access request", permissionScope{Page: item.Page, Space: item.Space},
		[]any{generation, item, change}, func() error { return applyPagePermissions(tx, item.Page, item.Space, change) })
	if err != nil {
		return out, err
	}
	// The common preview omits preset operations. State them explicitly so
	// approving "edit" cannot hide the additional download, sharing, etc.
	for i := range out.Changes {
		c := &out.Changes[i]
		c.BeforeAbilities, err = roleAbilities(tx, item.Space, c.Before)
		if err != nil {
			return out, err
		}
		c.AfterAbilities, err = roleAbilities(tx, item.Space, c.After)
		if err != nil {
			return out, err
		}
		if c.UserID != item.Requester || !containsAbilities(c.AfterAbilities, c.BeforeAbilities) {
			return out, invalidAccessGrant
		}
	}
	return out, nil
}

func (s *Server) reviewPageAccess(w http.ResponseWriter, r *http.Request, actor User) error {
	var in struct{ Decision, Reason, Role, Preview string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	deciding := strings.HasSuffix(r.URL.Path, "/decision")
	if deciding {
		s.documentWrites.Lock()
		defer s.documentWrites.Unlock()
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyAccountSession(tx, r, actor.ID, false); err != nil {
		return err
	}
	var item pageAccessItem
	if err = item.scan(tx.QueryRow(accessItemSQL+" AND r.id=?", pageID(r))); err != nil {
		return err
	}
	if actor.ID == item.Requester || !canManagePagePermissions(tx, actor, item.Space) {
		return sql.ErrNoRows
	}
	if item.Status != "pending" {
		return errPermissionImpactChanged
	}
	if err = item.project(tx, actor); err != nil {
		return err
	}
	if !deciding {
		var active bool
		if err = tx.QueryRow("SELECT ? > unixepoch()", item.ExpiresAt).Scan(&active); err != nil {
			return err
		}
		if !active {
			return errPermissionImpactChanged
		}
		impact, err := item.preview(tx, actor, in.Role, s.restoreGeneration)
		if err != nil {
			return err
		}
		write(w, 200, impact)
		return nil
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || !feedbackText(in.Reason) {
		return problem{400, "请填写审批理由（最多 500 字）"}
	}
	var impact accessImpact
	action := "access.decline"
	switch in.Decision {
	case "approved":
		if in.Preview == "" || in.Role == "" {
			return errPermissionImpactChanged
		}
		impact, err = item.preview(tx, actor, in.Role, s.restoreGeneration)
		if err == invalidAccessGrant {
			return errPermissionImpactChanged
		}
		if err != nil {
			return err
		}
		if err = confirmPermissionImpact(in.Preview, impact.permissionImpact); err != nil {
			return err
		}
		action = "access.approve"
	case "declined":
	default:
		return problem{400, "请求格式无效"}
	}
	// Store only identifiers, roles and actual capabilities. Page and user
	// names are always resolved under the receiving account's current rights.
	for i := range impact.Changes {
		impact.Changes[i].PageTitle, impact.Changes[i].UserName = "", ""
	}
	changes, err := json.Marshal(impact.Changes)
	if err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE page_access_requests SET status=?,reason=?,decided_by=?,decided_at=unixepoch(),changes=?
 WHERE id=? AND status='pending' AND retired=0 AND expires_at>unixepoch()`, in.Decision, in.Reason, actor.ID, string(changes), item.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errPermissionImpactChanged
	}
	request := rand.Text()
	if in.Decision == "approved" {
		if err = commitPagePermissions(tx, actor, item.Page, item.Space, impact.change, request); err != nil {
			return err
		}
	}
	if err = item.audit(tx, actor.ID, action, request); err != nil {
		return err
	}
	if in.Decision == "approved" || item.Operation == "edit" {
		if err = addActivity(tx, activityAlert{User: item.Requester, Actor: actor.ID, Page: item.Page, Kind: "pageAccessResult", Request: item.ID, Detail: in.Decision}); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]string{"status": in.Decision})
	return nil
}
