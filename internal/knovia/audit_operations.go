package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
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

func auditPermissionChanges(tx *sql.Tx, actor, space, id int64, before map[string]string, request string) error {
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
	return recordWebAudit(tx, actor, space, id, "page", "page.permissions", strings.Join(fields, ","), request)
}

type exportManifest struct {
	files   []exportFile
	targets map[int64][]int64 // visible link targets by space, excluding cached export pages
}

// Batch each space's targets through the same resolver as direct page reads.
// Archival and frozen status can restrict editing, but preserve read access.
func checkExportTargets(tx *sql.Tx, user User, space int64, ids []int64) error {
	base, manager, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT CASE WHEN ? THEN 'edit' ELSE (`+choosePagePermissionFor("target.id")+`
 SELECT role FROM chosen) END FROM json_each(?) ids JOIN pages target ON target.id=ids.value
 WHERE target.space_id=? AND target.deleted=0`, manager, user.ID, base, string(data), space)
	if err != nil {
		return err
	}
	defer rows.Close()
	roles := map[string]bool{}
	count := 0
	for rows.Next() {
		var role string
		if err = rows.Scan(&role); err != nil {
			return err
		}
		roles[role] = true
		count++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if count != len(ids) {
		return sql.ErrNoRows
	}
	for role := range roles {
		ops, err := roleAbilities(tx, space, role)
		if err != nil {
			return err
		}
		if !ops.Has("read") {
			return sql.ErrNoRows
		}
	}
	return nil
}

// Commit the release decision after rendering (including ZIP finalization),
// before setting download headers. Never hold the writer while streaming.
func (s *Server) auditContentExport(r *http.Request, user User, space, root int64, pages []Page, manifest exportManifest) error {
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
	// Each non-inventory file was resolved from an actual link. Bind its
	// release to that exact formal version, even for cross-page links.
	sources := map[int64]bool{}
	for _, file := range manifest.files {
		if file.source == 0 {
			if !manager {
				return sql.ErrNoRows
			}
			continue
		}
		sources[file.source] = true
	}
	rootChecked := root == 0
	for _, page := range pages {
		if page.ID == root {
			rootChecked = true
		}
		var current publishedVersion
		if err = tx.QueryRow(`SELECT p.epoch,p.revision,coalesce(d.version,'') FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
 WHERE p.id=? AND p.space_id=? AND p.deleted=0`, page.ID, space).Scan(&current.epoch, &current.revision, &current.document); err != nil {
			return err
		}
		if !manager {
			ops, _, err := memberAbilities(tx, user, page.ID, space)
			if err != nil {
				return err
			}
			if !ops.Has("export") || sources[page.ID] && !ops.Has("download") {
				return sql.ErrNoRows
			}
		}
		if sources[page.ID] {
			if current != versionOfPublishedPage(page) {
				return sql.ErrNoRows
			}
			delete(sources, page.ID)
		}
	}
	if !rootChecked || len(sources) != 0 {
		return sql.ErrNoRows
	}
	for targetSpace, ids := range manifest.targets {
		if err = checkExportTargets(tx, user, targetSpace, ids); err != nil {
			return err
		}
	}
	for _, file := range manifest.files {
		current, err := s.resolveAttachment(tx, file.id, user, false)
		if err != nil {
			return err
		}
		if current != file.attachment {
			return sql.ErrNoRows
		}
	}
	if r.Method == http.MethodHead {
		return nil
	}
	kind, id := "page", root
	if root == 0 {
		kind, id = "space", space
	}
	fields := fmt.Sprintf("pages:%d,attachments:%d", len(pages), len(manifest.files))
	if err = recordOperation(tx, user.ID, space, id, kind, kind+".export", fields); err != nil {
		return err
	}
	return tx.Commit()
}
