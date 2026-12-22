package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type accessTestItem struct {
	ID, Page, Space, Requester, Created, ExpiresAt  int64
	Title, Name, Purpose, Reason, Operation, Status string
	CanHandle                                       bool
	Abilities, Original                             abilities
	Source                                          permissionSource
}

func (item accessTestItem) path() string { return fmt.Sprintf("/api/access-requests/%d", item.ID) }
func (f *fixture) accessItems(client *http.Client, query string) []accessTestItem {
	f.t.Helper()
	var response struct{ Items []accessTestItem }
	f.request(client, "GET", "/api/access-requests"+query, 200, nil, &response)
	return response.Items
}
func (f *fixture) accessSubmit(client *http.Client, p Page, operation string) []byte {
	f.t.Helper()
	data := f.request(client, "POST", p.api()+"/access-requests", 202, map[string]string{"operation": operation, "purpose": "  research note  "}, nil)
	if string(bytes.TrimSpace(data)) != `{"accepted":true}` {
		f.t.Fatal(string(data))
	}
	return data
}
func (f *fixture) accessAlert(client *http.Client, p Page, kind, detail string) notification {
	f.t.Helper()
	var alerts []notification
	f.request(client, "GET", "/api/notifications", 200, nil, &alerts)
	var result notification
	for _, a := range alerts {
		if strings.HasPrefix(a.Kind, "pageAccess") && a.Page == p.ID {
			if result.ID != 0 || a.Kind != kind || a.Detail != detail || a.Title != p.Title {
				f.t.Fatal(alerts)
			}
			result = a
		}
	}
	if result.Kind != kind {
		f.t.Fatal(alerts)
	}
	return result
}
func TestPageAccessOpaqueReceiptAndWithdrawal(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", space.ID)
	b := addPermissionAccount(f, "other", space.ID)
	p := f.page(space.ID, 0, "Secret")
	child := f.page(space.ID, p.ID, "Secret child")
	outside := f.page(1, 0, "Other private space")
	missing := Page{ID: 9999}
	path := p.api() + "/access-requests"
	input := map[string]string{"operation": "read", "purpose": "why"}
	f.request(browser(t), "POST", path, 401, input, nil)
	f.request(a.client, "POST", path, 404, input, nil, http.Header{"X-Knovia-Workspace": {"knovia.1."}})
	for _, bad := range []map[string]string{{"operation": "share", "purpose": "test"}, {"operation": "read", "purpose": " "}, {"operation": "read", "purpose": strings.Repeat("字", 501)}} {
		f.request(a.client, "POST", path, 400, bad, nil)
	}
	for _, target := range []Page{p, child, outside, missing, p} {
		f.accessSubmit(a.client, target, "read")
		f.accessSubmit(a.client, target, "edit")
		expectPagePermission(f, a, target, "none")
	}
	for _, target := range []Page{p, missing} {
		f.request(a.client, "POST", target.api()+"/access-requests", 429, input, nil)
	}
	items := f.accessItems(f.admin, "")
	if len(items) != 2 || items[0].Operation != "read" || items[0].Name != "reader" || items[0].Purpose != "research note" || items[0].ExpiresAt-items[0].Created != 604800 || !items[0].CanHandle {
		t.Fatal(items)
	}
	for _, user := range []permissionAccount{a, b} {
		if got := f.accessItems(user.client, ""); len(got) > 0 {
			t.Fatal(got)
		}
		f.request(user.client, "GET", fmt.Sprintf("/api/access-requests?id=%d", items[0].ID), 404, nil, nil)
		f.request(user.client, "POST", items[0].path()+"/preview", 404, map[string]string{}, nil)
		f.request(user.client, "POST", items[0].path()+"/decision", 404, map[string]string{"decision": "declined", "reason": "unauthorized"}, nil)
	}
	f.accessAlert(f.admin, p, "pageAccessRequest", "read")
	f.request(f.admin, "POST", items[0].path()+"/decision", 200, map[string]string{"decision": "declined", "reason": "private denial"}, nil)
	for _, target := range []Page{p, child, outside, missing} {
		data := f.request(a.client, "DELETE", target.api()+"/access-requests?operation=read", 202, nil, nil)
		if string(bytes.TrimSpace(data)) != `{"accepted":true}` {
			t.Fatal(string(data))
		}
		f.accessAlert(a.client, target, "", "")
		f.accessAlert(f.admin, target, "", "")
	}
	if len(f.accessItems(a.client, "")) != 0 || len(f.accessItems(f.admin, "")) != 0 {
		t.Fatal("hidden results or pending actions leaked")
	}
}

type accessTestImpact struct {
	permissionImpact
	Role string
}

func (f *fixture) accessPreview(client *http.Client, item accessTestItem) accessTestImpact {
	f.t.Helper()
	var preview accessTestImpact
	f.request(client, "POST", item.path()+"/preview", 200, map[string]string{}, &preview)
	if preview.Preview == "" {
		f.t.Fatal(preview)
	}
	return preview
}
func (p accessTestImpact) approve() map[string]string {
	return map[string]string{"decision": "approved", "role": p.Role, "preview": p.Preview, "reason": "approved rationale"}
}
func TestPageAccessMinimalGrantAndPreviewScope(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", space.ID)
	other := addPermissionAccount(f, "other", space.ID)
	peer := addPermissionAccount(f, "peer", space.ID)
	f.inviteManager(space.ID, peer)
	group := permissionScenarioGroup(f, "team", a)
	for i, ops := range [][]string{{"download"}, {"edit"}, {"edit", "download"}} {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": fmt.Sprintf("Role %d", i), "abilities": ops}, nil)
	}
	p := f.page(space.ID, 0, "Guidelines")
	child := f.page(space.ID, p.ID, "Handbook")
	private := f.page(space.ID, p.ID, "Separate boundary")
	setPermissionRows(f, p, "none", pageGrant{Group: group, Role: "set:1"}, pageGrant{User: other.id, Role: "view"})
	setPermissionRows(f, private, "none")
	f.accessSubmit(a.client, p, "edit")
	item := f.accessItems(f.admin, "")[0]
	if item.Source.SourceType != "group" || !item.Original.Has("download") || item.Original.Has("comment") {
		t.Fatal(item)
	}
	mine := f.accessItems(a.client, "")[0]
	if mine.CanHandle || mine.Source.SourceTitle != "" || mine.Status != "pending" {
		t.Fatal(mine)
	}
	f.request(a.client, "POST", p.api()+"/comments", 404, Comment{Body: "no comment"}, nil)
	impact := f.accessPreview(f.admin, item)
	if impact.Role != "set:3" || len(impact.Changes) != 2 {
		t.Fatal(impact)
	}
	for _, c := range impact.Changes {
		if c.UserID != a.id || c.Before != "set:1" || c.After != "set:3" || !c.AfterAbilities.Has("download") || !c.AfterAbilities.Has("edit") || c.AfterAbilities.Has("comment") {
			t.Fatal(c)
		}
	}
	expectPagePermission(f, a, p, "view")
	path := item.path() + "/decision"
	f.request(peer.client, "POST", path, 409, impact.approve(), nil)
	for _, key := range []string{"preview", "role"} {
		body := impact.approve()
		body[key] = "edit"
		f.request(f.admin, "POST", path, 409, body, nil)
	}
	f.request(f.admin, "POST", item.path()+"/preview", 400, map[string]string{"role": "set:2"}, nil)
	setPermissionRows(f, child, "view")
	f.request(f.admin, "POST", path, 409, impact.approve(), nil)
	expectPagePermission(f, a, p, "view")
	fresh := f.accessPreview(f.admin, item)
	if len(fresh.Changes) != 1 {
		t.Fatal(fresh)
	}
	if _, err := f.app.db.Exec(`CREATE TRIGGER abort_access BEFORE INSERT ON audit_events WHEN NEW.action='access.approve' BEGIN SELECT RAISE(ABORT,'failure'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 500, fresh.approve(), nil)
	expectPagePermission(f, a, p, "view")
	f.accessAlert(f.admin, p, "pageAccessRequest", "edit")
	if _, err := f.app.db.Exec("DROP TRIGGER abort_access"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 200, fresh.approve(), nil)
	f.assertOperationRows("audit_events a JOIN audit_events p ON p.request_id=a.request_id AND p.object_id=a.object_id WHERE a.action='access.approve' AND p.action='page.permissions'", 1)
	var doc Page
	f.request(a.client, "GET", p.api(), 200, nil, &doc)
	if !doc.Writable || !doc.Abilities.Has("download") || doc.Abilities.Has("share") {
		t.Fatal(doc)
	}
	expectPagePermission(f, a, child, "view")
	expectPagePermission(f, a, private, "none")
	expectPagePermission(f, other, p, "view")
	var rules pagePermissionDetails
	f.request(f.admin, "GET", p.api()+"/permissions", 200, nil, &rules)
	if len(rules.Grants) != 3 || rules.DefaultRole != "none" {
		t.Fatal(rules)
	}
	f.accessAlert(peer.client, p, "", "")
	f.accessAlert(a.client, p, "pageAccessResult", "approved")
	if got := f.accessItems(a.client, ""); len(got) != 1 || got[0].Status != "approved" || got[0].Reason != "approved rationale" {
		t.Fatal(got)
	}
	var count int
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action IN ('access.request','access.approve') AND space_id=? AND object_id=? AND fields NOT LIKE '%rationale%'`, space.ID, p.ID).Scan(&count); err != nil || count != 2 {
		t.Fatal(err, count)
	}
	setPermissionRows(f, p, "none")
	f.accessAlert(a.client, p, "", "")
	if len(f.accessItems(a.client, "")) != 0 {
		t.Fatal("revoked result visible")
	}
}
func TestPageAccessConcurrentManagersAndCrossRequestReplay(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", space.ID)
	peer := addPermissionAccount(f, "peer", space.ID)
	p := f.page(space.ID, 0, "Unreadable")
	f.accessSubmit(a.client, p, "read")
	f.inviteManager(space.ID, peer)
	f.accessAlert(peer.client, p, "pageAccessRequest", "read")
	old := f.accessPreview(f.admin, f.accessItems(f.admin, "")[0])
	f.request(a.client, "DELETE", p.api()+"/access-requests?operation=read", 202, nil, nil)
	f.accessSubmit(a.client, p, "read")
	item := f.accessItems(f.admin, "")[0]
	f.request(f.admin, "POST", item.path()+"/decision", 409, old.approve(), nil)
	current := f.accessPreview(f.admin, item)
	if current.Role != "view" || len(current.Changes) != 1 || len(current.Changes[0].AfterAbilities) != 4 {
		t.Fatal(current)
	}
	results := make(chan int, 2)
	start := make(chan struct{})
	for _, actor := range []*http.Client{f.admin, peer.client} {
		data, _ := json.Marshal(f.accessPreview(actor, item).approve())
		req := workspaceRequest(f, actor, "POST", item.path()+"/decision", bytes.NewReader(data))
		go func() { <-start; rec := httptest.NewRecorder(); f.app.ServeHTTP(rec, req); results <- rec.Code }()
	}
	close(start)
	got := []int{<-results, <-results}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatal(got)
	}
	expectPagePermission(f, a, p, "view")
	f.accessAlert(f.admin, p, "", "")
	f.accessAlert(peer.client, p, "", "")
	f.accessAlert(a.client, p, "pageAccessResult", "approved")
}
func TestPageAccessExpiryAndMailEligibility(t *testing.T) {
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "reader", space.ID)
	peer := addPermissionAccount(f, "peer", space.ID)
	const prefs = "/api/account/notification-preferences"
	var defaults map[string]bool
	f.request(peer.client, "GET", prefs, 200, nil, &defaults)
	if v, ok := defaults["emailPageAccessRequests"]; !ok || v {
		t.Fatal(defaults)
	}
	f.configureAccountMail()
	f.request(peer.client, "PUT", prefs, 200, map[string]bool{"emailPageAccessRequests": true}, nil)
	p := f.page(space.ID, 0, "Restricted")
	f.accessSubmit(a.client, p, "edit")
	f.inviteManager(space.ID, peer)
	alert := f.accessAlert(peer.client, p, "pageAccessRequest", "edit")
	var count int
	checkQueue := func(want int) {
		t.Helper()
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='pageAccessRequest' AND user_id=?", peer.id).Scan(&count); err != nil || count != want {
			t.Fatal(err, count)
		}
	}
	checkQueue(1)
	for lang, want := range map[language]string{"zh-CN": "页面访问申请待审批", "zh-TW": "頁面存取申請待審核", "en": "Page access request awaiting review"} {
		subject, body := lang.notificationMessage("https://example.test/", []notification{alert})
		if !strings.Contains(subject, want) || !strings.Contains(body, "?notice=pageAccessRequest-") || strings.Contains(body, p.Title) {
			t.Fatal(subject, body)
		}
	}
	preview := f.accessPreview(peer.client, f.accessItems(peer.client, "")[0])
	if !preview.Changes[0].AfterAbilities.Has("share") || !preview.Changes[0].AfterAbilities.Has("download") {
		t.Fatal(preview)
	}
	f.request(peer.client, "POST", participationURL(space.ID), 200, map[string]string{"action": "resign"}, nil)
	checkQueue(0)
	f.accessAlert(peer.client, p, "", "")
	f.request(peer.client, "GET", fmt.Sprintf("/api/notifications/pageAccessRequest/%d", alert.ID), 404, nil, nil)
	f.request(peer.client, "POST", fmt.Sprintf("/api/access-requests/%d/decision", alert.Request), 404, preview.approve(), nil)
	if _, err := f.app.db.Exec("UPDATE page_access_requests SET expires_at=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	f.accessAlert(f.admin, p, "", "")
	if got := f.accessItems(a.client, ""); len(got) != 1 || got[0].Status != "expired" {
		t.Fatal(got)
	}
	f.accessAlert(a.client, p, "pageAccessResult", "expired")
	f.accessSubmit(a.client, p, "edit")
	setPermissionRows(f, p, "edit")
	setPermissionRows(f, p, "view")
	if got := f.accessItems(f.admin, ""); len(got) != 0 {
		t.Fatal("already obtained access resurrected", got)
	}
	f.accessSubmit(a.client, p, "edit")
	f.request(a.client, "POST", participationURL(space.ID), 200, map[string]string{"action": "leave"}, nil)
	f.addSpaceMember(space.ID, a.id)
	if got := f.accessItems(f.admin, ""); len(got) != 0 {
		t.Fatal("request survived leaving space", got)
	}
	f.accessSubmit(a.client, p, "edit")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": false}, nil)
	if got := f.accessItems(f.admin, ""); len(got) != 0 {
		t.Fatal("request survived trash", got)
	}
}

func TestPageAccessReadCannotConferNonReadingActions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", space.ID)
	p := f.page(space.ID, 0, "Restricted")
	f.accessSubmit(a.client, p, "read")
	item := f.accessItems(f.admin, "")[0]
	for _, key := range []string{"share", "move", "comment", "edit"} {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": key, "abilities": []string{key}}, nil)
	}
	impact := f.accessPreview(f.admin, item)
	if impact.Role != "view" {
		t.Fatal(impact)
	}
	f.request(f.admin, "POST", item.path()+"/preview", 400, map[string]string{"role": "set:1"}, nil)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "Read content only", "abilities": []string{}}, nil)
	impact = f.accessPreview(f.admin, item)
	if impact.Role != "set:5" || !slices.Equal(impact.Changes[0].AfterAbilities, abilities{"read"}) {
		t.Fatal(impact)
	}
}

func TestPageAccessRestoreInvalidatesApproval(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", space.ID)
	p := f.page(space.ID, 0, "Hidden before restore")
	if _, err := f.app.db.Exec("UPDATE space_profiles SET sharing=0"); err != nil {
		t.Fatal(err)
	}
	f.accessSubmit(a.client, p, "read")
	item := f.accessItems(f.admin, "")[0]
	old := f.accessPreview(f.admin, item)
	archive := filepath.Join(t.TempDir(), "snapshot.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "workspace")
	if _, err := RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.dir = filepath.Join(target, "data")
	f.start()
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	var session struct{ WorkspaceGeneration string }
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	header := http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}}
	path := item.path() + "/decision"
	f.request(f.admin, "POST", path, 404, old.approve(), nil)
	f.request(f.admin, "POST", path, 404, old.approve(), nil, http.Header{"X-Knovia-Workspace": {"knovia.1."}})
	f.request(f.admin, "POST", path, 409, old.approve(), nil, header)
	var fresh accessTestImpact
	f.request(f.admin, "POST", item.path()+"/preview", 200, map[string]string{}, &fresh, header)
	f.request(f.admin, "POST", path, 200, fresh.approve(), nil, header)
}

func TestPageAccessStaleWithdrawalKeepsReplacement(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "requester", space.ID)
	peer := addPermissionAccount(f, "co-manager", space.ID)
	f.inviteManager(space.ID, peer)
	p := f.page(space.ID, 0, "Manual")
	second := browser(t)
	f.request(second, "POST", "/api/login", 200, map[string]string{"email": "requester@permissions.example.test", "password": "test password"}, nil)
	withdraw := func(client *http.Client, suffix string) {
		t.Helper()
		receipt := f.request(client, "DELETE", p.api()+"/access-requests?operation=edit"+suffix, 202, nil, nil)
		if string(bytes.TrimSpace(receipt)) != `{"accepted":true}` {
			t.Fatalf("withdrawal %q returned %s", suffix, receipt)
		}
	}
	f.accessSubmit(a.client, p, "edit")
	first := f.accessItems(f.admin, "")[0]
	withdraw(second, "")
	f.accessSubmit(second, p, "edit")
	replacement := f.accessItems(f.admin, "")[0]
	if replacement.ID == first.ID {
		t.Fatal("replacement reused the original ID")
	}
	original := f.accessAlert(f.admin, p, "pageAccessRequest", "edit")
	duplicate := f.accessAlert(peer.client, p, "pageAccessRequest", "edit")
	id := fmt.Sprint(replacement.ID)
	for _, value := range []string{fmt.Sprint(first.ID), "", "0", "-1", "invalid", "0" + id, "9999999999999999999999999999", "%ZZ", id + "&id=0", id + "&ignored=1"} {
		withdraw(a.client, "&id="+value)
		if items := f.accessItems(f.admin, ""); len(items) != 1 || items[0].ID != replacement.ID || items[0].Status != "pending" {
			t.Fatalf("id=%q withdrew a different pending request: %+v", value, items)
		}
		if got := f.accessAlert(f.admin, p, "pageAccessRequest", "edit"); got.ID != original.ID || got.Request != replacement.ID {
			t.Fatal(got)
		}
		if got := f.accessAlert(peer.client, p, "pageAccessRequest", "edit"); got.ID != duplicate.ID || got.Request != replacement.ID {
			t.Fatal(got)
		}
	}
	withdraw(a.client, "&id="+id)
	if items := f.accessItems(f.admin, ""); len(items) != 0 {
		t.Fatal(items)
	}
	f.accessAlert(f.admin, p, "", "")
	f.accessAlert(peer.client, p, "", "")
}
