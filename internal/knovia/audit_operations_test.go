package knovia

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise the public query, not just the producer's INSERT. Every action
// asserted here has one committed change (or one rate-limited rejection).
func operationEvent(f *fixture, space, actor, id int64, kind, action, result string) auditEvent {
	f.t.Helper()
	path := workspaceAudit
	if space != 0 {
		path = fmt.Sprintf("/api/spaces/%d/audit", space)
	}
	var out auditPage
	q := fmt.Sprintf("?actorId=%d&action=%s&result=%s&objectType=%s&objectId=%d", actor, action, result, kind, id)
	f.request(f.admin, "GET", path+q, 200, nil, &out)
	if len(out.Items) != 1 {
		f.t.Errorf("%s%s got %d events", path, q, len(out.Items))
		return auditEvent{}
	}
	event := out.Items[0]
	if event.SpaceID != space || event.Created == 0 || event.RequestID == "" || event.EventID == "" || event.Fields == "" || event.Source == "" {
		f.t.Fatalf("missing event metadata %+v", event)
	}
	return event
}

func checkAuditRedaction(f *fixture, forbidden ...string) {
	f.t.Helper()
	for _, path := range []string{workspaceAudit, spaceAudit} {
		list := f.request(f.admin, "GET", path, 200, nil, nil)
		data := f.request(f.admin, "POST", path+"/export?userId=1", 200, nil, nil)
		if _, err := csv.NewReader(bytes.NewReader(data)).ReadAll(); err != nil {
			f.t.Fatal(err)
		}
		for _, secret := range forbidden {
			if bytes.Contains(data, []byte(secret)) || bytes.Contains(list, []byte(secret)) {
				f.t.Fatalf("private data %q in %s", secret, path)
			}
		}
	}
}

func TestAuditOperationsAccountChangesAndFailures(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	admin := func(data map[string]any, status int) {
		t.Helper()
		f.request(f.admin, "POST", "/api/admin", status, data, nil)
	}
	for range 3 {
		f.request(browser(t), "POST", "/api/login", 401, map[string]string{"email": "hidden@example.test", "password": "BAD_PRIVATE_PASSWORD"}, nil)
		admin(map[string]any{"action": "role", "user": 1, "role": "member"}, 409)
	}
	admin(map[string]any{"action": "role", "user": id, "role": "admin"}, 200)
	admin(map[string]any{"action": "status", "user": id, "suspended": true}, 200)
	admin(map[string]any{"action": "status", "user": id, "suspended": true}, 200)
	operationEvent(f, 0, 0, 1, "workspace", "account.login", "rejected")
	operationEvent(f, 0, 1, 1, "user", "account.role", "rejected")
	role := operationEvent(f, 0, 1, id, "user", "account.role", "success")
	status := operationEvent(f, 0, 1, id, "user", "account.status", "success")
	if role.Fields != "role:member->admin" || status.Fields != "status:active->suspended" {
		t.Errorf("role/status changes %q %q", role.Fields, status.Fields)
	}
	f.assertOperationRows("audit_events WHERE space_id=1 AND action LIKE 'account.%'", 0)
	checkAuditRedaction(f, "@example.test", "BAD_PRIVATE_PASSWORD", "member secret")
}

func TestAuditOperationsMembershipAndQuotas(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	const participate = "/api/spaces/1/participation"
	accept := func(action string) {
		t.Helper()
		f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": action, "user": id, "note": "PRIVATE_REQUEST"}, nil)
		var request int64
		if err := f.app.db.QueryRow("SELECT id FROM space_requests WHERE user_id=?", id).Scan(&request); err != nil {
			t.Fatal(err)
		}
		f.request(f.member, "POST", participate, 200, map[string]any{"action": "accept", "request": request}, nil)
	}
	accept("invite")
	accept("manager")
	f.request(f.member, "POST", participate, 200, map[string]string{"action": "resign"}, nil)
	f.memberLimit(id, 12345)
	f.quota("space", 1, 45678)
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "remove", "user": id}, nil)
	for _, a := range []string{"space.member.invite", "space.manager.invite", "space.member.remove"} {
		operationEvent(f, 1, 1, id, "user", a, "success")
	}
	for _, a := range []string{"space.member.join", "space.manager.accept", "space.manager.resign"} {
		operationEvent(f, 1, id, id, "user", a, "success")
	}
	local := operationEvent(f, 1, 1, id, "user", "quota.update", "success")
	global := operationEvent(f, 0, 1, 1, "space", "quota.update", "success")
	space := operationEvent(f, 1, 1, 1, "space", "quota.update", "success")
	if !strings.Contains(local.Fields, "-1->12345") || !strings.Contains(global.Fields, "-1->45678") || space.RequestID != global.RequestID {
		t.Errorf("wrong quota summaries %+v %+v %+v", local, global, space)
	}
	f.assertOperationRows("audit_events WHERE space_id=0 AND (object_type='user' OR action LIKE 'space.member.%')", 0)
	checkAuditRedaction(f, "PRIVATE_REQUEST", "member@example.test")
}

func TestAuditOperationsPageLifecycleAndExports(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "PRIVATE_TITLE")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>PRIVATE_BODY</p>", Body: "PRIVATE_BODY"}, nil)
	f.request(f.admin, "GET", p.api(), 200, nil, nil)
	f.request(f.admin, "GET", p.api()+"/permissions", 200, nil, nil)
	f.assertOperationRows("audit_events", 0)
	for range 2 {
		f.request(f.admin, "PUT", p.api()+"/permissions", 400, map[string]string{"defaultRole": "PRIVATE_ROLE"}, nil)
	}
	f.request(f.admin, "PUT", p.api()+"/permissions", 200, map[string]string{"defaultRole": "view"}, nil)
	for _, options := range []string{"", "?format=markdown&children=1&layout=combined", "?zip=1"} {
		f.request(f.admin, "GET", p.api()+"/export"+options, 200, nil, nil)
	}
	f.request(f.admin, "GET", "/api/spaces/1/export", 200, nil, nil)
	for _, deleted := range []bool{true, false, true} {
		f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": deleted}, nil)
	}
	f.request(f.admin, "DELETE", p.api(), 200, nil, nil)
	f.assertOperationRows("pages", 0)
	operationEvent(f, 1, 1, p.ID, "page", "page.permissions", "rejected")
	acl := operationEvent(f, 1, 1, p.ID, "page", "page.permissions", "success")
	if !strings.Contains(acl.Fields, "inherit->view") {
		t.Errorf("missing default role change: %+v", acl)
	}
	for _, a := range []string{"page.restore", "page.purge"} {
		operationEvent(f, 1, 1, p.ID, "page", a, "success")
	}
	operationEvent(f, 1, 1, 1, "space", "space.export", "success")
	f.assertOperationRows("audit_events WHERE space_id=1 AND object_type='page' AND action='page.export' AND result='success'", 3)
	f.assertOperationRows("audit_events WHERE space_id=1 AND object_type='page' AND action='page.trash' AND result='success'", 2)
	f.assertOperationRows("audit_events WHERE space_id=0", 0)
	checkAuditRedaction(f, "PRIVATE_TITLE", "PRIVATE_BODY", "PRIVATE_ROLE")
}

func TestAuditOperationsFailedInsertRollsBack(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	p := f.page(1, 0, "PRIVATE_CONTENT")
	if _, err := f.app.db.Exec("CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT raise(ABORT,'failed audit'); END"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/admin", 500, map[string]any{"action": "role", "role": "admin", "user": id}, nil)
	f.assertOperationRows("users WHERE admin=1", 1)
	f.request(f.admin, "POST", settingsURL(1), 500, map[string]any{"action": "invite", "user": id}, nil)
	f.assertOperationRows("space_requests", 0)
	f.request(f.admin, "PUT", p.api()+"/permissions", 500, map[string]string{"defaultRole": "none"}, nil)
	f.assertOperationRows("page_default_permissions", 0)
	f.request(f.admin, "PATCH", p.api(), 500, map[string]bool{"deleted": true}, nil)
	f.assertOperationRows("pages WHERE deleted=1", 0)
	for _, path := range []string{p.api() + "/export", p.api() + "/export?zip=1", "/api/spaces/1/export"} {
		if body := f.request(f.admin, "GET", path, 500, nil, nil); bytes.Contains(body, []byte("PRIVATE_CONTENT")) || bytes.HasPrefix(body, []byte("PK")) {
			t.Fatalf("export released before audit: %s", path)
		}
	}
}

func TestAuditOperationsMoveConflictKeepsPriorReceipt(t *testing.T) {
	f := setupFixture(t)
	a, b, dst := f.page(1, 0, "A"), f.page(1, 0, "B"), f.page(1, 0, "Destination")
	const path = "/api/spaces/1/batch-move"
	move := func(p Page) map[string]any {
		in := map[string]any{"userId": 1, "pageIds": []int64{p.ID}, "parent": dst.ID}
		planBatchMove(f, f.admin, 1, in)
		return in
	}
	first := move(a)
	var original, retry moveResponse
	f.request(f.admin, "POST", path, 200, first, &original)
	moved := operationEvent(f, 1, 1, a.ID, "page", "page.move", "success")
	if moved.Fields != fmt.Sprintf("parent:0->%d", dst.ID) {
		t.Errorf("missing parent change %+v", moved)
	}
	second := move(b)
	f.request(f.admin, "PATCH", b.api(), 200, map[string]string{"title": "PRIVATE_CONFLICT"}, nil)
	for range 4 {
		f.request(f.admin, "POST", path, 409, second, nil)
	}
	rejected := operationEvent(f, 1, 1, 1, "space", "page.move", "rejected")
	if rejected.RequestID == original.BatchID || rejected.BatchID != "" {
		t.Fatal("failure resembled a receipt", rejected)
	}
	f.request(f.admin, "POST", path, 200, first, &retry)
	if retry.BatchID != original.BatchID || retry.Count != 1 {
		t.Fatal("lost receipt", retry)
	}
	assertMoveParents(f, map[int64]int64{a.ID: dst.ID, b.ID: 0})
	f.request(f.admin, "POST", path, 200, move(b), nil)
	f.assertOperationRows("audit_events WHERE action='page.move' AND result='success' AND batch_id<>''", 2)
	checkAuditRedaction(f, "PRIVATE_CONFLICT", second["preview"].(string))
}

func (f *fixture) assertOperationRows(table string, want int) {
	f.t.Helper()
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
		f.t.Errorf("%s got %d want %d: %v", table, count, want, err)
	}
}

func TestAuditOperationsSystemSettings(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	settings := map[string]any{"host": "smtp.example.test", "port": 587, "security": "starttls", "username": "PRIVATE_SENDER", "password": "PRIVATE_SMTP", "from": "mail@example.test"}
	for range 2 {
		f.request(f.admin, "PUT", "/api/admin/smtp", 200, settings, nil)
	}
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]any{"signupAllowedDomains": []string{"private.example"}}, nil)
	f.request(f.admin, "PUT", "/api/admin/history", 200, map[string]int{"intervalMinutes": 77}, nil)
	f.request(f.admin, "PUT", "/api/admin/language", 200, map[string]string{"defaultLanguage": "en"}, nil)
	f.request(f.admin, "PUT", "/api/admin/space-creation", 200, map[string]bool{"membersCanCreateSpaces": false}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "retention", "immediate": true}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "spaceCreation", "user": user, "spaceCreation": "deny"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "PRIVATE_GROUP"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "member", "user": user, "group": 1}, nil)
	for action, field := range map[string]string{"settings.smtp": "password", "settings.signup": "signupAllowedDomains", "settings.history": "intervalMinutes", "settings.language": "defaultLanguage", "settings.spaceCreation": "membersCanCreateSpaces", "settings.spaceRetention": "immediate"} {
		item := operationEvent(f, 0, 1, 1, "workspace", action, "success")
		if !strings.Contains(item.Fields, field) || strings.ContainsAny(item.Fields, ":=") {
			t.Errorf("missing or unsafe fields %+v", item)
		}
	}
	operationEvent(f, 0, 1, user, "user", "account.spaceCreation", "success")
	operationEvent(f, 0, 1, 1, "group", "group.create", "success")
	operationEvent(f, 0, 1, 1, "group", "group.add", "success")
	f.assertOperationRows("audit_events WHERE space_id>0", 0)
	checkAuditRedaction(f, "PRIVATE_", "example.test", "private.example")
}

func TestAuditOperationsSpaceSettingsAndDeletion(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "PRIVATE_SET", "abilities": []string{"export"}}, nil)
	f.updateAccess(1, map[string]any{"action": "set", "set": 1, "name": "PRIVATE_SET", "abilities": []string{"comment"}})
	f.updateAccess(1, map[string]any{"action": "deleteSet", "set": 1})
	f.updateAccess(1, map[string]any{"action": "profile", "visibility": "open", "introduction": "PRIVATE_PROFILE", "sharing": true})
	f.updateAccess(1, map[string]any{"action": "space", "name": "PRIVATE_SPACE", "defaultRole": "none"})
	for _, action := range []string{"permissionSet.create", "permissionSet.update", "permissionSet.delete"} {
		operationEvent(f, 1, 1, 1, "permissionSet", action, "success")
	}
	for _, action := range []string{"space.settings", "space.profile"} {
		operationEvent(f, 1, 1, 1, "space", action, "success")
	}
	f.assertOperationRows("audit_events WHERE space_id=0", 0)
	f.request(f.admin, "POST", "/api/spaces/1/deletion", 202, nil, nil)
	f.request(f.admin, "DELETE", "/api/spaces/1/deletion/1", 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 200, nil, nil)
	for _, action := range []string{"space.deletion.request", "space.deletion.cancel", "space.trash", "space.restore"} {
		a := operationEvent(f, 1, 1, 1, "space", action, "success")
		b := operationEvent(f, 0, 1, 1, "space", action, "success")
		if a.RequestID != b.RequestID {
			t.Fatalf("unrelated lifecycle entries %+v %+v", a, b)
		}
	}
	checkAuditRedaction(f, "PRIVATE_")
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	if _, err := f.app.db.Exec("UPDATE space_trash SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	f.app.sweepTrash()
	if e := operationEvent(f, 0, 0, 1, "space", "space.purge", "success"); e.Source != "server" {
		t.Errorf("wrong source %+v", e)
	}
}

func TestAuditOperationsSettingsFailClosed(t *testing.T) {
	f := setupFixture(t)
	if _, err := f.app.db.Exec("CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT raise(ABORT,'failed audit'); END"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/admin", 500, map[string]string{"action": "group", "name": "private"}, nil)
	f.request(f.admin, "PUT", "/api/admin/history", 500, map[string]int{"intervalMinutes": 77}, nil)
	f.request(f.admin, "PUT", "/api/admin/signup", 500, map[string]any{"signupAllowedDomains": []string{"private.example"}}, nil)
	f.request(f.admin, "DELETE", "/api/spaces/1", 500, nil, nil)
	f.assertOperationRows("groups", 0)
	f.assertOperationRows("history_settings WHERE interval_minutes=77", 0)
	f.assertOperationRows("signup_allowed_domains", 0)
	f.assertOperationRows("space_trash", 0)
}

func TestAuditOperationsIndividualMove(t *testing.T) {
	f := setupFixture(t)
	p, dest := f.page(1, 0, "PRIVATE_PAGE"), f.page(1, 0, "PRIVATE_DEST")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]any{"parent": dest.ID}, nil)
	moved := operationEvent(f, 1, 1, p.ID, "page", "page.reparent", "success")
	if moved.Fields != fmt.Sprintf("parent:0->%d", dest.ID) {
		t.Errorf("wrong movement %+v", moved)
	}
}

func TestAuditOperationsRootRevokedWhileFilteringArchive(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "PRIVATE_ROOT")
	child := f.page(1, root.ID, "Visible")
	setPermissionRows(f, child, "view")
	user := User{ID: id}
	req := workspaceRequest(f, f.member, "GET", root.api()+"/export?zip=1", nil)
	// A ZIP still carries its root title in the download name even if a
	// concurrent permission change excluded the root from the page list.
	setPermissionRows(f, root, "none")
	pages := exportablePages(f.app.db, user, []Page{root, child})
	if len(pages) != 1 || pages[0].ID != child.ID {
		t.Fatal("expected only the child to remain visible")
	}
	if err := f.app.auditContentExport(req, user, 1, root.ID, pages, exportManifest{}); err == nil {
		t.Fatal("allowed release with a revoked root")
	}
	f.assertOperationRows("audit_events WHERE action='page.export'", 0)
}

func TestAuditExportRejectsRevokedCrossSpaceTitle(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	other := permissionScenarioSpace(f, "view")
	f.addSpaceMember(other.ID, id)
	p := f.page(1, 0, "Manual")
	target := f.page(other.ID, 0, "PrivateTarget")
	body := strings.Repeat(fmt.Sprintf(`<span data-page-ref="%d"></span>`, target.ID), 2)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>" + body + "</p>"}, nil)
	path := p.api() + "/export?format=markdown&children=1&layout=combined"
	if raw := f.request(f.member, "GET", path, 200, nil, nil); !bytes.Contains(raw, []byte(target.Title)) {
		t.Fatalf("target title never projected: %s", raw)
	}
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Render under the old read snapshot. Membership is lost before the
	// release transaction can acquire the single writer.
	waits := f.app.db.Stats().WaitCount
	req := workspaceRequest(f, f.member, "GET", path, nil)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.ServeHTTP(w, req) }()
	deadline := time.Now().Add(3 * time.Second)
	for f.app.db.Stats().WaitCount == waits {
		select {
		case <-done:
			t.Fatalf("no fresh writer check, status %d", w.Code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("release was never queued")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err = tx.Exec("DELETE FROM space_memberships WHERE space_id=? AND user_id=?", other.ID, id); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	if w.Code != 404 || w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), target.Title) {
		t.Errorf("export retained a revoked title or download headers, status %d", w.Code)
	}
	f.assertOperationRows("audit_events WHERE action='page.export'", 1)
	// Already hidden titles are placeholders and must not prevent a new export.
	for _, suffix := range []string{"", "?zip=1", "?format=markdown&children=1&layout=combined"} {
		raw := f.request(f.member, "GET", p.api()+"/export"+suffix, 200, nil, nil)
		if bytes.Contains(raw, []byte(target.Title)) {
			t.Fatal("leaked a cross-space title")
		}
	}
}

func TestAuditTrashConflictsAreSampledAfterRollback(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	data := map[string]string{"password": "admin secret", "name": "PRIVATE_STALE"}
	for range 2 {
		f.request(f.admin, "DELETE", "/api/admin/space-trash/1", 409, data, nil)
		f.request(f.admin, "POST", "/api/admin/space-trash/empty", 409, data, nil)
	}
	if _, err := f.app.db.Exec("UPDATE space_trash SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 409, nil, nil)
	}
	for _, action := range []string{"space.purge", "space.restore", "space.empty"} {
		kind := "space"
		if action == "space.empty" {
			kind = "workspace"
		}
		operationEvent(f, 0, 1, 1, kind, action, "rejected")
	}
	f.assertOperationRows("space_events WHERE action IN ('restoreSpace','purgeSpace')", 0)
	f.assertOperationRows("audit_events WHERE action IN ('space.restore','space.purge','space.empty') AND result='success'", 0)
	raw := f.request(f.admin, "GET", workspaceAudit, 200, nil, nil)
	if bytes.Contains(raw, []byte(data["password"])) || bytes.Contains(raw, []byte(data["name"])) {
		t.Fatal("audit leaked confirmation")
	}
}
