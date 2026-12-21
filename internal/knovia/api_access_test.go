package knovia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	tokenEndpoint       = "/api/account/tokens"
	integrationEndpoint = "/api/admin/integrations"
)

type issuedAPIKey struct {
	ID, Revision int64
	Token        string
}

func (i issuedAPIKey) endpoint() string { return fmt.Sprintf("%s/%d", tokenEndpoint, i.ID) }

// Keep single-use values out of test diagnostics even after a status regression.
func sessionAPI(f *fixture, user *http.Client, method, path string, body any, status int) []byte {
	f.t.Helper()
	data, _ := json.Marshal(body)
	r := workspaceRequest(f, user, method, path, bytes.NewReader(data))
	id := 1
	if user == f.member {
		id = 2
	}
	r.Header.Set("X-Knovia-Workspace", fmt.Sprintf("knovia.%d.%s", id, f.app.restoreGeneration))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("%s %s = %d, want %d", method, path, w.Code, status)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("cacheable credential response")
	}
	return w.Body.Bytes()
}

func machineAPI(f *fixture, key, path string, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("machine request = %d, want %d", w.Code, status)
	}
	id := w.Header().Get("X-Request-ID")
	if id == "" || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("missing request id or cache protection")
	}
	if status >= 400 {
		var e struct{ Code, RequestID string }
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.RequestID != id || e.Code == "" {
			f.t.Fatal("missing error code or request id")
		}
	}
	return w
}

func enableAPI(f *fixture) {
	f.t.Helper()
	f.allowDefaultPages(f.addAccountTestMember(), "view")
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": true, "revision": 0}, 200)
}

func apiIssueInput(actions ...string) map[string]any {
	return map[string]any{"spaces": []int{1}, "actions": actions, "purpose": "Synthetic nightly publication", "expiresAt": time.Now().Add(24 * time.Hour).Unix()}
}

func issueAPIKey(f *fixture, actions ...string) issuedAPIKey {
	f.t.Helper()
	var issued issuedAPIKey
	if json.Unmarshal(sessionAPI(f, f.member, "POST", tokenEndpoint, apiIssueInput(actions...), 201), &issued) != nil || len(issued.Token) < 48 || issued.ID < 1 {
		f.t.Fatal("missing API credential")
	}
	return issued
}

func TestAPICredentialLifetime(t *testing.T) {
	f := setupFixture(t)
	f.allowDefaultPages(f.addAccountTestMember(), "view")
	state := sessionAPI(f, f.admin, "GET", integrationEndpoint, nil, 200)
	if !bytes.Contains(state, []byte(`"enabled":false`)) {
		t.Fatal("integration should start disabled")
	}
	sessionAPI(f, f.member, "PUT", integrationEndpoint, map[string]any{"enabled": true, "revision": 0}, 403)
	sessionAPI(f, f.member, "POST", tokenEndpoint, apiIssueInput("read"), 403)
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": true, "revision": 0}, 200)
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": false, "revision": 0}, 409)
	if workspaceStatus(f, f.member, "POST", tokenEndpoint, apiIssueInput("read")) != 404 {
		t.Fatal("missing workspace header accepted")
	}
	for k, v := range map[string]any{"purpose": "  ", "actions": []string{"read", "edit"}, "spaces": []int{}, "expiresAt": time.Now().Unix()} {
		in := apiIssueInput("read")
		in[k] = v
		sessionAPI(f, f.member, "POST", tokenEndpoint, in, 400)
	}
	in := apiIssueInput("read")
	in["spaces"] = []int{1, 99}
	sessionAPI(f, f.member, "POST", tokenEndpoint, in, 404)
	original := issueAPIKey(f, "read")
	f.app.Close()
	f.start()
	machineAPI(f, original.Token, "/api/v1/spaces", 200)
	var stored, prefix string
	if err := f.app.db.QueryRow("SELECT digest,prefix FROM api_tokens WHERE id=?", original.ID).Scan(&stored, &prefix); err != nil || stored != digest(original.Token) || len(prefix) < 6 || len(prefix) > 16 || !strings.HasPrefix(original.Token, prefix) {
		t.Fatal("expected digest and short recognizable prefix")
	}
	listed := sessionAPI(f, f.member, "GET", tokenEndpoint, nil, 200)
	if !bytes.Contains(listed, []byte(prefix)) || bytes.Contains(listed, []byte(original.Token)) || bytes.Contains(listed, []byte(stored)) || bytes.Contains(listed, []byte(`"lastUsed":0`)) {
		t.Fatal("list should show prefix and usage only")
	}
	rotate := map[string]any{"revision": original.Revision, "action": "rotate"}
	sessionAPI(f, f.admin, "POST", original.endpoint(), rotate, 404)
	var current issuedAPIKey
	if json.Unmarshal(sessionAPI(f, f.member, "POST", original.endpoint(), rotate, 200), &current) != nil || current.ID != original.ID || current.Token == original.Token || current.Revision <= original.Revision {
		t.Fatal("rotation failed")
	}
	sessionAPI(f, f.member, "POST", original.endpoint(), rotate, 409)
	machineAPI(f, original.Token, "/api/v1/spaces", 401)
	machineAPI(f, current.Token, "/api/v1/spaces", 200)
	sessionAPI(f, f.member, "POST", current.endpoint(), map[string]any{"revision": current.Revision, "action": "revoke"}, 200)
	machineAPI(f, current.Token, "/api/v1/spaces", 401)
	expired := issueAPIKey(f, "read")
	if _, err := f.app.db.Exec("UPDATE api_tokens SET expires_at=unixepoch() WHERE id=?", expired.ID); err != nil {
		t.Fatal(err)
	}
	machineAPI(f, expired.Token, "/api/v1/spaces", 401)
	sessionAPI(f, f.member, "POST", expired.endpoint(), map[string]any{"action": "rotate", "revision": expired.Revision}, 409)
	another := issueAPIKey(f, "read")
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": false, "revision": 1}, 200)
	machineAPI(f, another.Token, "/api/v1/spaces", 401)
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": true, "revision": 2}, 200)
	machineAPI(f, another.Token, "/api/v1/spaces", 401)
}

func TestAPIMachineBoundaryAndLimits(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	issued := issueAPIKey(f, "read")
	const path = "/api/v1/spaces"
	machineAPI(f, "", path, 401)
	machineAPI(f, "", path+"?token="+issued.Token, 401)
	if workspaceStatus(f, f.member, "GET", path, nil) != 401 {
		t.Fatal("session authenticated v1")
	}
	r := httptest.NewRequest("GET", tokenEndpoint, nil)
	r.Header.Set("Authorization", "Bearer "+issued.Token)
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("bearer authenticated a session route")
	}
	for _, s := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/v1/pages", "", 405}, {"PUT", "/api/v1/pages/1", "", 405}, {"HEAD", path, "", 405}, {"GET", path, "{}", 413}, {"GET", "/api/v1/admin", "", 404},
	} {
		r := httptest.NewRequest(s.method, s.path, strings.NewReader(s.body))
		r.Header.Set("Authorization", "Bearer "+issued.Token)
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Code != s.status || w.Header().Get("X-Request-ID") == "" {
			t.Fatalf("%s returned %d", s.method, w.Code)
		}
	}
	second := issueAPIKey(f, "read")
	for range 60 {
		machineAPI(f, second.Token, path, 200)
	}
	if machineAPI(f, second.Token, path, 429).Header().Get("Retry-After") == "" {
		t.Fatal("missing retry hint")
	}
	machineAPI(f, issued.Token, path, 200)
}

func TestAPIScopeAndCurrentPrivileges(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "ExcludedScope", DefaultRole: "view"}, &space)
	f.addSpaceMember(space.ID, 2)
	hidden := f.page(space.ID, 0, "ExcludedTitle")
	published := f.page(1, 0, "Published")
	f.request(f.admin, "PUT", published.api(), 200, saveInput{Title: published.Title, HTML: fmt.Sprintf(`<p><strong>Visible</strong><span data-page-ref="%d">ExcludedTitle</span></p>`, hidden.ID), Body: "Visible"}, &published)
	f.request(f.admin, "PUT", hidden.api()+"/aliases", 200, searchAliases{Aliases: []string{"InvisibleAlias"}}, nil)
	f.request(f.admin, "PUT", published.api()+"/aliases", 200, searchAliases{Aliases: []string{"VisibleAlias"}}, nil)
	key := issueAPIKey(f, "read").Token
	elevated := issueAPIKey(f, "read", "export").Token
	page := fmt.Sprintf("/api/v1/pages/%d", published.ID)
	if w := machineAPI(f, key, "/api/v1/spaces", 200); strings.Contains(w.Body.String(), "Excluded") || !strings.Contains(w.Body.String(), "知识库") {
		t.Fatal("spaces did not intersect credential")
	}
	machineAPI(f, key, fmt.Sprintf("/api/v1/pages/%d", hidden.ID), 404)
	machineAPI(f, key, page+"?format=markdown", 404)
	for _, q := range []string{"?q=InvisibleAlias", "?q=Excluded", "?kind=attachment"} {
		if got := machineAPI(f, key, "/api/v1/search"+q, 200).Body.String(); !strings.Contains(got, `"results":[]`) {
			t.Fatal("search scope leaked a match")
		}
	}
	machineAPI(f, key, "/api/v1/search?options=directory", 400)
	machineAPI(f, key, fmt.Sprintf("/api/v1/search?space=1&space=%d", space.ID), 404)
	for _, q := range []string{"?q=VisibleAlias&kind=page", "?space=1&kind=page&from=1&sort=updated"} {
		if got := machineAPI(f, key, "/api/v1/search"+q, 200).Body.String(); !strings.Contains(got, "Published") || strings.Contains(got, "Excluded") {
			t.Fatal("wrong search projection")
		}
	}
	for _, format := range []string{"", "?format=markdown"} {
		got := machineAPI(f, elevated, page+format, 200).Body.String()
		if strings.Contains(got, "Excluded") || strings.Contains(got, `"state"`) || !strings.Contains(got, "Visible") || !strings.Contains(got, fmt.Sprintf(`"revision":%d`, published.Revision)) {
			t.Fatal("missing revision or excessive page detail")
		}
	}
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets(space_id,name,description,abilities) VALUES(1,'custom','','["read"]'); UPDATE spaces SET default_role='set:1' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	machineAPI(f, elevated, page+"?format=markdown", 404)
	machineAPI(f, key, page, 200)
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE user_id=2 AND space_id=1"); err != nil {
		t.Fatal(err)
	}
	machineAPI(f, key, page, 404)
	if got := machineAPI(f, key, "/api/v1/search", 200).Body.String(); !strings.Contains(got, `"results":[]`) {
		t.Fatal("empty intersection became global search")
	}
	if _, err := f.app.db.Exec("INSERT INTO suspended_users(user_id) VALUES(2)"); err != nil {
		t.Fatal(err)
	}
	machineAPI(f, key, "/api/v1/spaces", 401)
}

func TestAPIFilesAndAttachmentText(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	owner := f.page(1, 0, "Owner")
	source := f.page(1, 0, "Source")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "FileMarker.txt", []byte("ExcerptMarker")), &file)
	f.request(f.admin, "PUT", owner.api()+"/files/"+file["id"]+"/aliases", 200, searchAliases{Aliases: []string{"AliasMarker"}}, nil)
	key := issueAPIKey(f, "read").Token
	download := issueAPIKey(f, "read", "download")
	path := "/api/v1/files/" + file["id"]
	machineAPI(f, download.Token, path, 404)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: `<p><a href="` + file["url"] + `">guide</a></p>`}, &source)
	awaitTextIndex(f, 1)
	machineAPI(f, key, path, 404)
	if w := machineAPI(f, download.Token, path, 200); w.Body.String() != "ExcerptMarker" || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("wrong download")
	}
	check := func(token string, visible bool) {
		t.Helper()
		for _, q := range []string{"FileMarker", "AliasMarker", "ExcerptMarker"} {
			got := machineAPI(f, token, "/api/v1/search?q="+q, 200).Body.String()
			if strings.Contains(got, "FileMarker") != visible || !visible && !strings.Contains(got, `"results":[]`) || visible && q == "ExcerptMarker" && !strings.Contains(got, "attachmentContent") {
				t.Fatalf("unexpected attachment visibility for %s", q)
			}
		}
	}
	check(key, false)
	check(download.Token, true)
	f.request(f.admin, "PUT", source.api()+"/permissions", 200, map[string]any{"defaultRole": "none"}, nil)
	check(download.Token, false)
	machineAPI(f, download.Token, path, 404)
	f.request(f.admin, "PUT", source.api()+"/permissions", 200, map[string]any{"defaultRole": "inherit"}, nil)
	machineAPI(f, download.Token, path, 200)
	sessionAPI(f, f.member, "POST", download.endpoint(), map[string]any{"action": "revoke", "revision": download.Revision}, 200)
	machineAPI(f, download.Token, path, 401)
}

func TestAPIAuditAndRestore(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	key := issueAPIKey(f, "read")
	w := machineAPI(f, key.Token, "/api/v1/search?q=SensitiveQuery", 200)
	machineAPI(f, key.Token, "/api/v1/pages/99891", 404)
	var details string
	if err := f.app.db.QueryRow(`SELECT group_concat(action||fields||source||request_id||object_type||result) FROM audit_events`).Scan(&details); err != nil || !strings.Contains(details, w.Header().Get("X-Request-ID")) || !strings.Contains(details, "api.search") || !strings.Contains(details, "rejected") {
		t.Fatal("missing structured audit")
	}
	for _, secret := range []string{"SensitiveQuery", key.Token, digest(key.Token), "Synthetic nightly publication"} {
		if strings.Contains(details, secret) {
			t.Fatal("audit leaked protected value")
		}
	}
	var notices []notification
	f.request(f.member, "GET", "/api/notifications", 200, nil, &notices)
	if len(notices) < 2 || notices[0].Kind != "apiFailure" || notices[1].Kind != "apiCreated" {
		t.Fatal("missing account notices")
	}
	archive := filepath.Join(t.TempDir(), "api.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restored")
	if _, err := RestoreBackupContext(t.Context(), archive, dest, "dev"); err != nil {
		t.Fatal(err)
	}
	app, err := Open(filepath.Join(dest, "data", databaseName), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	restored := &fixture{t: t, app: app}
	machineAPI(restored, key.Token, "/api/v1/spaces", 401)
	var enabled bool
	var count int
	if err := app.db.QueryRow("SELECT enabled,(SELECT count(*) FROM api_tokens) FROM api_settings").Scan(&enabled, &count); err != nil || enabled || count != 0 {
		t.Fatal("restore retained credentials")
	}
	machineAPI(f, key.Token, "/api/v1/spaces", 200)
}

func TestAPIReferenceRemovalAndIndexDisabled(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"userId": 1, "revision": 0, "action": "clear"}, nil)
	source := f.page(1, 0, "Source")
	owner := f.page(1, 0, "Owner")
	hidden := f.page(1, 0, "Private directory")
	setPermissionRows(f, hidden, "none")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "PublishedFile.txt", []byte("PrivateIndexText")), &file)
	key := issueAPIKey(f, "read", "download").Token
	path := "/api/v1/files/" + file["id"]
	save := func(html string) {
		t.Helper()
		f.request(f.admin, "GET", source.api(), 200, nil, &source)
		f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, Revision: source.Revision, Epoch: source.Epoch, HTML: html}, &source)
	}
	move := func(parent int64) {
		t.Helper()
		var preview permissionImpact
		f.request(f.admin, "POST", source.api()+"/move/preview", 200, map[string]int64{"parent": parent}, &preview)
		f.request(f.admin, "PATCH", source.api(), 200, map[string]any{"parent": parent, "preview": preview.Preview}, nil)
	}
	check := func(status int) {
		t.Helper()
		machineAPI(f, key, path, status)
		w := machineAPI(f, key, "/api/v1/search?kind=attachment&q=PublishedFile", 200)
		if strings.Contains(w.Body.String(), "PublishedFile") != (status == 200) {
			t.Fatal("filename and download eligibility diverged")
		}
		if got := machineAPI(f, key, "/api/v1/search?q=PrivateIndexText", 200).Body.String(); !strings.Contains(got, `"results":[]`) {
			t.Fatal("disabled attachment index still searchable")
		}
	}
	save(`<p><a href="` + file["url"] + `">guide</a></p>`)
	check(200)
	move(hidden.ID)
	check(404)
	move(0)
	check(200)
	save(`<p>Removed. Literal ` + file["url"] + `</p>`)
	check(404)
}

func TestAPISearchPaginationAndInputLimits(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	key := issueAPIKey(f, "read").Token
	other := issueAPIKey(f, "read").Token
	for i := range 31 {
		f.page(1, 0, fmt.Sprintf("Match-%d", i))
	}
	const path = "/api/v1/search?q=Match"
	var page struct {
		Results    []Page
		NextCursor string
	}
	if json.Unmarshal(machineAPI(f, key, path, 200).Body.Bytes(), &page) != nil || len(page.Results) != 30 || page.NextCursor == "" {
		t.Fatal("missing first page")
	}
	next := "&cursor=" + page.NextCursor
	machineAPI(f, other, path+next, 400)
	machineAPI(f, key, path+"&sort=updated"+next, 400)
	if json.Unmarshal(machineAPI(f, key, path+next, 200).Body.Bytes(), &page) != nil || len(page.Results) != 1 || page.NextCursor != "" {
		t.Fatal("missing second page")
	}
	for _, q := range []string{"&space=0", "&kind=draft", "&titleOnly=all", "&exactTag=all", "&options=creator", "&options=tag", "&hint=private", "&from=100&until=80", "&q=double"} {
		machineAPI(f, key, path+q, 400)
	}
	machineAPI(f, key, path+strings.Repeat("x", 8192), 413)
}

func TestAPINeverPersistCredentialInPurpose(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	key := issueAPIKey(f, "read").Token
	in := apiIssueInput("read")
	in["purpose"] = "copy " + key
	sessionAPI(f, f.member, "POST", tokenEndpoint, in, 400)
	if bytes.Contains(sessionAPI(f, f.member, "GET", tokenEndpoint, nil, 200), []byte(key)) {
		t.Fatal("credential persisted as purpose")
	}
}

func TestAPIDownloadWaitingForDocumentLockLeavesReadPoolFree(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"userId": 1, "revision": 0, "action": "clear"}, nil)
	p := f.page(1, 0, "Published")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "File.txt", []byte("Example")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">link</a></p>`}, &p)
	key := issueAPIKey(f, "read", "download")
	r := httptest.NewRequest("GET", "/api/v1/files/"+file["id"], nil)
	r.Header.Set("Authorization", "Bearer "+key.Token)
	w := httptest.NewRecorder()
	f.app.readers.SetMaxOpenConns(1)
	f.app.documentWrites.Lock()
	done := make(chan struct{})
	go func() { defer close(done); f.app.ServeHTTP(w, r) }()
	defer func() {
		f.app.documentWrites.Unlock()
		<-done
		if w.Code != 200 {
			t.Errorf("expected download after lock released, got %d", w.Code)
		}
	}()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		var started bool
		if err := f.app.db.QueryRow("SELECT calls>0 FROM api_tokens WHERE id=?", key.ID).Scan(&started); err != nil {
			t.Fatal(err)
		}
		if started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("download failed to start")
		}
	}
	// The pending transfer must not monopolize the reader required by other
	// operations while an exclusive cleanup waits for those operations.
	for until := time.Now().Add(100 * time.Millisecond); time.Now().Before(until); time.Sleep(time.Millisecond) {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		err := f.app.readers.PingContext(ctx)
		cancel()
		if err != nil {
			t.Fatal("blocked transfer exhausted read pool", err)
		}
	}
}

func TestAPIRotateAfterLeavingOneSpace(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	var other Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "Former", DefaultRole: "view"}, &other)
	f.addSpaceMember(other.ID, 2)
	remaining := fmt.Sprintf("/api/v1/pages/%d", f.page(1, 0, "Current").ID)
	former := fmt.Sprintf("/api/v1/pages/%d", f.page(other.ID, 0, "Previous").ID)
	input := apiIssueInput("read", "export")
	input["spaces"] = []int64{1, other.ID}
	var original issuedAPIKey
	if json.Unmarshal(sessionAPI(f, f.member, "POST", tokenEndpoint, input, 201), &original) != nil {
		t.Fatal("missing issued credential")
	}
	machineAPI(f, original.Token, remaining, 200)
	machineAPI(f, original.Token, former, 200)
	f.request(f.member, "POST", fmt.Sprintf("/api/spaces/%d/participation", other.ID), 200, map[string]string{"action": "leave"}, nil)
	// New grants still require current membership in every selected space.
	sessionAPI(f, f.member, "POST", tokenEndpoint, input, 404)
	var rotated issuedAPIKey
	change := map[string]any{"action": "rotate", "revision": original.Revision}
	if json.Unmarshal(sessionAPI(f, f.member, "POST", original.endpoint(), change, 200), &rotated) != nil || rotated.ID != original.ID || rotated.Token == original.Token {
		t.Fatal("could not rotate the existing credential")
	}
	var list struct {
		Tokens []struct {
			Spaces    []int64
			ExpiresAt int64
			Actions   []string
		}
	}
	if json.Unmarshal(sessionAPI(f, f.member, "GET", tokenEndpoint, nil, 200), &list) != nil || len(list.Tokens) != 1 {
		t.Fatal("expected one credential after rotation")
	}
	item := list.Tokens[0]
	if len(item.Spaces) != 2 || item.Spaces[0] != 1 || item.Spaces[1] != other.ID || item.ExpiresAt != input["expiresAt"] || strings.Join(item.Actions, ",") != "read,export" {
		t.Fatal("rotation changed the original scope or expiration")
	}
	machineAPI(f, original.Token, remaining, 401)
	machineAPI(f, rotated.Token, remaining+"?format=markdown", 200)
	machineAPI(f, rotated.Token, former, 404)
	var visible struct{ Spaces []Space }
	if json.Unmarshal(machineAPI(f, rotated.Token, "/api/v1/spaces", 200).Body.Bytes(), &visible) != nil || len(visible.Spaces) != 1 || visible.Spaces[0].ID != 1 {
		t.Fatal("rotated credential did not respect live membership")
	}
	// Two calls before rotation and three after leave 55 in the same window.
	for range 55 {
		machineAPI(f, rotated.Token, "/api/v1/spaces", 200)
	}
	machineAPI(f, rotated.Token, "/api/v1/spaces", 429)
}
