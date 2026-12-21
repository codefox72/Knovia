package knovia

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Operation fields are assembled solely from fixed names, validated enums
// and numeric identifiers. Never serialize a request or an error here.
func recordOperation(tx *sql.Tx, actor, space, id int64, kind, action, fields string) error {
	return recordWebAudit(tx, actor, space, id, kind, action, fields, rand.Text())
}

// Only workspace-managed facts about a space belong in both scopes. Each
// scope has its own event ID and the same server-generated request ID.
func recordSpaceAdministration(tx *sql.Tx, actor, space int64, action, fields string) error {
	return recordSpaceChange(tx, actor, space, action, fields, rand.Text())
}

func recordSpaceChange(tx *sql.Tx, actor, space int64, action, fields, request string) error {
	for _, scope := range []int64{0, space} {
		if err := recordOperationSource(tx, actor, scope, space, "space", action, fields, request); err != nil {
			return err
		}
	}
	return nil
}

// Background purges have no user session. The cleanup transaction, not
// the original deletion request, determines when data is permanently gone.
func recordOperationSource(tx *sql.Tx, actor, space, id int64, kind, action, fields, request string) error {
	if actor != 0 {
		return recordWebAudit(tx, actor, space, id, kind, action, fields, request)
	}
	_, err := tx.Exec("INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields) VALUES(?,?,0,'server',?,?,?,'success',?,?)", rand.Text(), space, kind, id, action, request, fields)
	return err
}

// Defer after establishing authority. Release the single SQLite writer
// before logging, so the rejection survives rollback and never commits a
// partial change. Authentication errors and unverified objects stay silent.
func (s *Server) auditRejectedChange(r *http.Request, tx *sql.Tx, result *error, actor, space, id int64, kind, action, fields string) {
	if issue, ok := (*result).(problem); ok && (issue.code == 400 || issue.code == 409) {
		tx.Rollback()
		auditObjectRejection(r.Context(), s.db, actor, space, kind, id, action, fields)
	}
}

func auditQuota(tx *sql.Tx, actor, space int64, scope string, id int64, old, current any) error {
	if scope == "settings" {
		a, b := old.(storageSettings), current.(storageSettings)
		return recordAuditAction(tx, actor, 0, "quota.update", changedFields(map[string]bool{
			"workspace": a.Workspace != b.Workspace, "space": a.Space != b.Space, "user": a.User != b.User,
			"member": a.Member != b.Member, "file": a.File != b.File, "warning": a.Warning != b.Warning, "historyDays": a.HistoryDays != b.HistoryDays,
		}))
	}
	fields := fmt.Sprintf("limit:%d->%d", old.(int64), current.(int64))
	if scope == "space" {
		return recordSpaceAdministration(tx, actor, id, "quota.update", fields)
	}
	if id == 0 {
		return recordAuditAction(tx, actor, space, "quota.update", "memberDefault,"+fields)
	}
	return recordOperation(tx, actor, space, id, "user", "quota.update", fields)
}

func changedFields(changes map[string]bool) string {
	var fields []string
	for name, changed := range changes {
		if changed {
			fields = append(fields, name)
		}
	}
	if len(fields) == 0 {
		return "unchanged"
	}
	slices.Sort(fields)
	return strings.Join(fields, ",")
}

// Direct rules only. Inherited rules belong to their own page/space change.
// Cap the detail of a large ACL while still reporting the total changed.
func directAuditRules(tx *sql.Tx, id int64) (map[string]string, error) {
	rows, err := tx.Query(`SELECT 'defaultRole',role FROM page_default_permissions WHERE page_id=?1
	UNION ALL SELECT 'user#'||user_id,role FROM page_user_grants WHERE page_id=?1
	UNION ALL SELECT 'group#'||group_id,role FROM page_group_grants WHERE page_id=?1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := map[string]string{}
	for rows.Next() {
		var key, role string
		if err = rows.Scan(&key, &role); err != nil {
			return nil, err
		}
		if !validPageRole(role) && setID(role) == 0 {
			role = "unknown"
		}
		rules[key] = role
	}
	return rules, rows.Err()
}

func auditPermissionChanges(tx *sql.Tx, actor, space, id int64, before map[string]string) error {
	after, err := directAuditRules(tx, id)
	if err != nil {
		return err
	}
	var keys []string
	for key, role := range before {
		if after[key] != role {
			keys = append(keys, key)
		}
	}
	for key := range after {
		if before[key] == "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	var fields []string
	for _, key := range keys[:min(len(keys), 16)] {
		old, next := before[key], after[key]
		if old == "" {
			old = "inherit"
		}
		if next == "" {
			next = "inherit"
		}
		fields = append(fields, key+":"+old+"->"+next)
	}
	if len(keys) > 16 {
		fields = append(fields, fmt.Sprintf("changes:%d", len(keys)))
	}
	return recordOperation(tx, actor, space, id, "page", "page.permissions", strings.Join(fields, ","))
}

// Commit the release decision after rendering (including ZIP finalization),
// before setting download headers. Never hold the writer while streaming.
func (s *Server) auditContentExport(r *http.Request, user User, space, root int64, pages []Page, files []attachment) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	_, manager, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	// Page archives use the root title in the filename. Even if a visible
	// child survives filtering, the root itself must pass the final check.
	rootChecked := root == 0
	for _, page := range pages {
		if page.ID == root {
			rootChecked = true
		}
		var live bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pages WHERE id=? AND space_id=? AND deleted=0)", page.ID, space).Scan(&live); err != nil {
			return err
		}
		if !live || !manager && !allowed(tx, user, page.ID, space, "export") {
			return sql.ErrNoRows
		}
	}
	if !rootChecked {
		return sql.ErrNoRows
	}
	for _, file := range files {
		if _, err = s.attachmentAccess(tx, file.id, user); err != nil {
			return err
		}
	}
	if r.Method == http.MethodHead {
		return nil
	}
	kind, id := "page", root
	if root == 0 {
		kind, id = "space", space
	}
	fields := fmt.Sprintf("pages:%d,attachments:%d", len(pages), len(files))
	if err = recordOperation(tx, user.ID, space, id, kind, kind+".export", fields); err != nil {
		return err
	}
	return tx.Commit()
}
