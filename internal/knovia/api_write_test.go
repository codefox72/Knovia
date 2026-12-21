package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const apiPagesPath = "/api/v1/pages"

func apiWriter(t *testing.T) *fixture {
	t.Helper()
	f := setupFixture(t)
	f.allowDefaultPages(f.addAccountTestMember(), "edit")
	sessionAPI(f, f.admin, "PUT", integrationEndpoint, map[string]any{"enabled": true, "revision": 0}, 200)
	return f
}

func writeRequest(key, method, path, condition string, body any) *http.Request {
	content, ok := body.(payload)
	if !ok {
		content.kind = "application/json"
		content.data, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(content.data))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", content.kind)
	if path == apiPagesPath {
		r.Header.Set("Idempotency-Key", condition)
	} else if condition != "" {
		r.Header.Set("If-Match", condition)
	}
	return r
}

func apiSend(f *fixture, r *http.Request, want int, out any) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, r)
	id := w.Header().Get("X-Request-ID")
	if w.Code != want || id == "" || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("%s %s = %d want %d, request %s: %s", r.Method, r.URL.Path, w.Code, want, id, w.Body.String())
	}
	if want >= 400 {
		var e struct{ Code, RequestID string }
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.RequestID != id || e.Code == "" {
			f.t.Fatal("missing machine-readable error")
		}
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			f.t.Fatal(err)
		}
	}
	return w
}

func apiPagePath(p Page) string { return fmt.Sprintf("%s/%d", apiPagesPath, p.ID) }

func TestAPIWriteCreateOnceAndLoseAccess(t *testing.T) {
	f := apiWriter(t)
	parent := f.page(1, 0, "Manuals")
	f.request(f.admin, "PUT", parent.api()+"/watch", 200, map[string]any{"scope": "tree", "watching": true}, nil)
	key := issueAPIKey(f, "read", "create")
	input := map[string]any{"space": 1, "parent": parent.ID, "title": "Synthetic page", "body": "One & <two>\nThree"}
	request := func() *http.Request { return writeRequest(key.Token, "POST", apiPagesPath, "daily-01", input) }
	// Both callers must observe the same durable page. Only one creates it.
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { w := httptest.NewRecorder(); f.app.ServeHTTP(w, request()); results <- w }()
	}
	first, second := <-results, <-results
	if first.Code == 200 {
		first, second = second, first
	}
	var p, replay Page
	if first.Code != 201 || second.Code != 200 || json.Unmarshal(first.Body.Bytes(), &p) != nil || json.Unmarshal(second.Body.Bytes(), &replay) != nil || p.ID <= 0 || replay.ID != p.ID {
		t.Fatalf("unexpected create responses: %d %s / %d %s", first.Code, first.Body, second.Code, second.Body)
	}
	f.request(f.member, "GET", p.api(), 200, nil, &p)
	if p.Parent != parent.ID || p.Body != input["body"] || p.HTML != "<p>One &amp; &lt;two&gt;</p><p>Three</p>" {
		t.Fatalf("page mismatch: %+v", p)
	}
	tag := machineAPI(f, key.Token, apiPagePath(p), 200).Header().Get("ETag")
	if tag == "" || tag != first.Header().Get("ETag") || tag != second.Header().Get("ETag") {
		t.Fatal("missing or inconsistent ETag")
	}
	var n int
	for _, query := range []string{"SELECT count(*) FROM pages WHERE title='Synthetic page'", "SELECT count(*) FROM page_watch_digests WHERE user_id=1 AND added=1"} {
		if err := f.app.db.QueryRow(query).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s: %v, count %d", query, err, n)
		}
	}
	f.app.Close()
	f.start()
	apiSend(f, request(), 200, &replay)
	if replay.ID != p.ID {
		t.Fatal("replay changed after restart")
	}
	input["body"] = "Changed intent"
	apiSend(f, request(), 409, nil)
	input["body"] = p.Body
	setPermissionRows(f, p, "none")
	apiSend(f, request(), 404, nil)
	setPermissionRows(f, p, "edit")
	setPermissionRows(f, parent, "view")
	apiSend(f, request(), 404, nil)
	apiSend(f, writeRequest(key.Token, "POST", apiPagesPath, "new", input), 404, nil)
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE user_id=2 AND space_id=1"); err != nil {
		t.Fatal(err)
	}
	apiSend(f, request(), 404, nil)
	apiSend(f, writeRequest(key.Token, "POST", apiPagesPath, "root", map[string]any{"space": 1, "title": "No access"}), 404, nil)
}

func TestAPIWritePreconditionsAndHistory(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "update")
	p := f.page(1, 0, "Original")
	path := apiPagePath(p)
	tag := machineAPI(f, key.Token, path, 200).Header().Get("ETag")
	if len(tag) < 3 || !strings.HasPrefix(tag, `"`) || !strings.HasSuffix(tag, `"`) {
		t.Fatal("missing strong ETag")
	}
	put := func(match string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return apiSend(f, writeRequest(key.Token, "PUT", path, match, map[string]string{"body": "Changed", "title": "Renamed"}), status, nil)
	}
	put("", 428)
	put("*", 412)
	put("W/"+tag, 412)
	next := put(tag, 200).Header().Get("ETag")
	if next == "" || next == tag || machineAPI(f, key.Token, path, 200).Header().Get("ETag") != next {
		t.Fatal("version was not advanced")
	}
	w := apiSend(f, writeRequest(key.Token, "PUT", path, tag, map[string]string{"body": "Lost update"}), 412, nil)
	if !strings.Contains(w.Body.String(), "precondition_failed") {
		t.Fatal("wrong conflict code")
	}
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	if p.Body != "Changed" || p.Title != "Renamed" || p.Revision != 1 {
		t.Fatalf("stale write applied: %+v", p)
	}
	var events string
	if err := f.app.db.QueryRow("SELECT group_concat(action || result || fields || request_id) FROM audit_events WHERE source='api'").Scan(&events); err != nil || !strings.Contains(events, "api.update") || !strings.Contains(events, "success200") || !strings.Contains(events, "rejected412"+w.Header().Get("X-Request-ID")) || strings.Contains(events, "Changed") {
		t.Fatalf("incorrect audit: %s %v", events, err)
	}
	var editor int
	if err := f.app.db.QueryRow("SELECT author_id FROM history WHERE page_id=? AND revision=1", p.ID).Scan(&editor); err != nil || editor != 2 {
		t.Fatalf("missing history: %v, editor %d", err, editor)
	}
	apiSend(f, writeRequest(key.Token, "PUT", path, next, map[string]string{"body": "Another update"}), 200, nil)
	sessionAPI(f, f.member, "POST", key.endpoint(), map[string]any{"action": "revoke", "revision": key.Revision}, 200)
	put(next, 401)
}

func TestAPIWriteRejectsLossyReplacement(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "update", "draft")
	for _, form := range []saveInput{
		{Title: "Diagram", HTML: "<p><strong>text</strong></p>", Body: "text"},
		{Title: "Collaboration", HTML: "<p>text</p>", Body: "text", State: "AQ=="},
		{Title: "Linked", HTML: `<p><a href="https://example.test">text</a></p>`, Body: "text"},
	} {
		p := f.page(1, 0, form.Title)
		f.request(f.admin, "PUT", p.api(), 200, form, &p)
		path := apiPagePath(p)
		tag := machineAPI(f, key.Token, path, 200).Header().Get("ETag")
		apiSend(f, writeRequest(key.Token, "PUT", path, tag, map[string]string{"body": "overwrite"}), 422, nil)
		f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
		tag = machineAPI(f, key.Token, path, 200).Header().Get("ETag")
		apiSend(f, writeRequest(key.Token, "POST", path+"/drafts", tag, map[string]string{"action": "create", "body": "overwrite"}), 422, nil)
		var current Page
		f.request(f.admin, "GET", p.api(), 200, nil, &current)
		if current.State != p.State || current.HTML != p.HTML || current.Revision != p.Revision {
			t.Fatal("lost rich content")
		}
		f.request(f.admin, "GET", p.api()+"/review/draft", 404, nil, nil)
	}
}

func TestAPIWriteScopeAndValidation(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "create", "update", "upload").Token
	readOnly := issueAPIKey(f, "read", "download", "export").Token
	for _, op := range []string{"delete", "share", "admin", "approve"} {
		sessionAPI(f, f.member, "POST", tokenEndpoint, apiIssueInput("read", op), 400)
	}
	p := f.page(1, 0, "Visible")
	path := apiPagePath(p)
	tag := machineAPI(f, key, path, 200).Header().Get("ETag")
	body := map[string]string{"body": "New text"}
	create := map[string]any{"space": 1, "title": "Root"}
	for _, r := range []*http.Request{
		writeRequest(readOnly, "POST", apiPagesPath, "create", create),
		writeRequest(readOnly, "PUT", path, tag, body),
		writeRequest(readOnly, "POST", path+"/drafts", tag, body),
		writeRequest(readOnly, "POST", path+"/files", "", uploadBody(t, "test", []byte("a"))),
		writeRequest(key, "DELETE", path, tag, body),
	} {
		w := apiSend(f, r, 405, nil)
		if r.Method == "DELETE" && w.Header().Get("Allow") != "GET, PUT" {
			t.Fatal("incorrect allowed methods")
		}
	}
	for _, id := range []string{"", "has space", strings.Repeat("a", 129)} {
		apiSend(f, writeRequest(key, "POST", apiPagesPath, id, create), 400, nil)
	}
	apiSend(f, writeRequest(key, "POST", apiPagesPath, "bad", map[string]any{"title": "Missing space"}), 400, nil)
	apiSend(f, writeRequest(key, "PUT", path, tag, map[string]string{"title": "Body omitted"}), 400, nil)
	apiSend(f, writeRequest(key, "PUT", path, tag, map[string]string{"body": "x", "html": "y"}), 400, nil)
	apiSend(f, writeRequest(key, "PUT", path, tag, map[string]string{"body": strings.Repeat("x", 1<<20)}), 413, nil)
	apiSend(f, writeRequest(key, "PUT", path+"?format=markdown", tag, body), 400, nil)
	other := permissionScenarioSpace(f, "edit")
	f.addSpaceMember(other.ID, 2)
	page := f.page(other.ID, 0, "Another space")
	apiSend(f, writeRequest(key, "PUT", apiPagePath(page), tag, body), 404, nil)
	apiSend(f, writeRequest(key, "POST", apiPagesPath, "bad", map[string]any{"space": other.ID, "title": "Bad"}), 404, nil)
	apiSend(f, writeRequest(key, "POST", apiPagesPath, "bad", map[string]any{"space": 1, "parent": page.ID, "title": "Bad"}), 404, nil)
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets(space_id,name,description,abilities) VALUES(1,'custom','','["read","edit"]'); UPDATE spaces SET default_role='set:1' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	apiSend(f, writeRequest(key, "POST", apiPagesPath, "root", create), 404, nil)
	apiSend(f, writeRequest(key, "POST", path+"/files", "", uploadBody(t, "test", []byte("a"))), 404, nil)
	apiSend(f, writeRequest(key, "PUT", path, tag, map[string]string{"body": "test", "title": "Cannot rename"}), 404, nil)
	apiSend(f, writeRequest(key, "PUT", path, tag, body), 200, nil)
}

func TestAPIWriteDraftReviewAndFiles(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "update", "upload", "draft", "download").Token
	p := f.page(1, 0, "Needs review")
	path := apiPagePath(p)
	f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
	tag := machineAPI(f, key, path, 200).Header().Get("ETag")
	apiSend(f, writeRequest(key, "PUT", path, tag, map[string]string{"body": "Direct"}), 409, nil)
	input := map[string]any{"action": "create", "body": "Draft"}
	var draft struct {
		ID, DraftID, Revision, BaseRevision int64
		State                               string
	}
	post := func(want int) {
		t.Helper()
		apiSend(f, writeRequest(key, "POST", path+"/drafts", tag, input), want, &draft)
	}
	post(201)
	if draft.ID != p.ID || draft.DraftID <= 0 || draft.Revision < 1 || draft.State != "draft" || draft.BaseRevision != p.Revision {
		t.Fatalf("wrong draft: %+v", draft)
	}
	post(409)
	upload := uploadBody(t, "private.txt", []byte("draft file"))
	apiSend(f, writeRequest(key, "POST", path+"/files", "", upload), 409, nil)
	filePath := fmt.Sprintf("%s/files?draftId=%d", path, draft.DraftID)
	var file map[string]string
	apiSend(f, writeRequest(key, "POST", filePath, "", upload), 201, &file)
	machineAPI(f, key, "/api/v1/files/"+file["id"], 404)
	const revised = "  RevisedDraft\tA\n\n\tB & <text>  "
	input = map[string]any{"action": "save", "body": revised, "draftId": draft.DraftID, "revision": draft.Revision}
	post(200)
	post(409)
	var visible reviewDraftPage
	f.request(f.admin, "GET", p.api()+"/review/draft", 200, nil, &visible)
	if visible.Body != revised || visible.Revision != draft.Revision {
		t.Fatal("draft save did not reach reviewers")
	}
	input = map[string]any{"action": "publish", "draftId": draft.DraftID, "revision": draft.Revision}
	post(400)
	input["action"] = "submit"
	post(200)
	if draft.State != "pending" {
		t.Fatal("submission not pending")
	}
	apiSend(f, writeRequest(key, "POST", filePath, "", upload), 409, nil)
	var alerts []notification
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
	var notified bool
	for _, a := range alerts {
		if a.Kind == "reviewRequest" && a.Page == p.ID && a.Draft == draft.DraftID {
			notified = true
		}
	}
	if !notified {
		t.Fatal("missing review request")
	}
	for _, url := range []string{path, "/api/v1/search?q=RevisedDraft"} {
		if strings.Contains(machineAPI(f, key, url, 200).Body.String(), "RevisedDraft") {
			t.Fatal("draft appeared in published results")
		}
	}
	f.request(f.admin, "POST", p.api()+"/review/actions", 200, pageReviewAction{
		Action: "publish", DraftID: draft.DraftID, Revision: draft.Revision,
	}, nil)
	published := machineAPI(f, key, path, 200)
	var current Page
	if err := json.Unmarshal(published.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	if current.Body != revised {
		t.Errorf("approved text changed: got %q, want %q", current.Body, revised)
	}
	next := published.Header().Get("ETag")
	if next == "" || next == tag {
		t.Fatal("approval did not advance the published ETag")
	}
	apiSend(f, writeRequest(key, "PUT", path, next, map[string]string{"body": "Next revision"}), 200, nil)
}

func TestAPIWriteDraftReviewUsesReviewedHTML(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "update").Token
	p := f.page(1, 0, "Rich draft")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
	f.request(f.member, "POST", review+"/draft", 201, nil, nil)
	var d reviewDraftPage
	f.request(f.member, "GET", review+"/draft", 200, nil, &d)
	f.request(f.member, "PUT", review+"/draft", 200, map[string]any{
		"draftId": d.DraftID, "revision": d.Revision, "epoch": d.Epoch, "title": p.Title,
		"html": "<p><strong>Approved</strong></p>", "body": "Unreviewed text",
	}, &d)
	var pending pageReviewStatus
	f.request(f.member, "POST", review+"/actions", 200, pageReviewAction{Action: "submit", DraftID: d.DraftID, Revision: d.Revision}, &pending)
	if pending.Draft == nil || pending.Draft.State != "pending" {
		t.Fatal("missing pending review")
	}
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{Action: "publish", DraftID: d.DraftID, Revision: pending.Draft.Revision}, nil)
	path := apiPagePath(p)
	published := machineAPI(f, key, path, 200)
	var current Page
	if err := json.Unmarshal(published.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	if current.Body != "Approved" {
		t.Fatalf("expected only the reviewed text, got %q", current.Body)
	}
	apiSend(f, writeRequest(key, "PUT", path, published.Header().Get("ETag"), map[string]string{"body": "Cannot flatten"}), 422, nil)
}

func TestAPIWriteQuotaAndUploadOwnership(t *testing.T) {
	f := apiWriter(t)
	p := f.page(1, 0, "Files")
	key := issueAPIKey(f, "read", "upload", "download").Token
	path := apiPagePath(p) + "/files"
	upload := uploadBody(t, "example.txt", []byte("1234"))
	f.quota("user", 2, 3)
	apiSend(f, writeRequest(key, "POST", path, "", upload), 413, nil)
	entries, err := os.ReadDir(f.app.uploads)
	if err != nil || len(entries) != 0 || f.usage().Reserved != 0 {
		t.Fatalf("leaked failed upload: %v %v", entries, err)
	}
	f.quota("user", 2, 4)
	var file map[string]string
	apiSend(f, writeRequest(key, "POST", path, "", upload), 201, &file)
	if file["name"] != "example.txt" || file["id"] == "" || file["mime"] == "" || file["url"] != "" {
		t.Fatal("wrong file projection")
	}
	url := "/api/v1/files/" + file["id"]
	machineAPI(f, key, url, 404)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="/files/` + file["id"] + `">test</a></p>`}, nil)
	if got := machineAPI(f, key, url, 200).Body.String(); got != "1234" {
		t.Fatal("attachment content mismatch")
	}
	if got := f.usage(); got.Reserved != 0 || got.Uploads != 4 {
		t.Fatalf("bad storage usage: %+v", got)
	}
}

func TestAPIWriteRejectsAmbiguousJSON(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "create").Token
	for _, input := range []string{
		`{"space":1,"title":"T","body":"First","body":"Second"}`,
		`{"space":1,"title":"T","parent":null}`,
		`{"space":1,"title":"T","body":"X","Body":""}`,
		`{"space":1,"title":"T","body":"X"}{}`,
	} {
		apiSend(f, writeRequest(key, "POST", apiPagesPath, "strict", payload{[]byte(input), "application/json"}), 400, nil)
	}
}

func TestAPIWriteCreateQuotaRetryAndRotation(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "create")
	data := map[string]any{"space": 1, "title": "Root", "body": "Limited"}
	create := func(status int) Page {
		t.Helper()
		var p Page
		apiSend(f, writeRequest(key.Token, "POST", apiPagesPath, "resume", data), status, &p)
		return p
	}
	f.quota("space", 1, 1)
	create(413)
	f.quota("space", 1, -1)
	p := create(201)
	var rotated issuedAPIKey
	if err := json.Unmarshal(sessionAPI(f, f.member, "POST", key.endpoint(), map[string]any{"action": "rotate", "revision": key.Revision}, 200), &rotated); err != nil {
		t.Fatal(err)
	}
	create(401)
	key = rotated
	if replay := create(200); replay.ID != p.ID {
		t.Fatal("rotation dropped receipt")
	}
	key = issueAPIKey(f, "read", "create")
	if other := create(201); other.ID == p.ID {
		t.Fatal("credentials shared a receipt")
	}
}

type revokeOnRead struct {
	io.ReadCloser
	revoke func()
}

func (r *revokeOnRead) Read(p []byte) (int, error) {
	if r.revoke != nil {
		r.revoke()
		r.revoke = nil
	}
	return r.ReadCloser.Read(p)
}

func TestAPIWriteInFlightRevocation(t *testing.T) {
	f := apiWriter(t)
	page := f.page(1, 0, "Target")
	key := issueAPIKey(f, "read", "upload")
	r := writeRequest(key.Token, "POST", apiPagePath(page)+"/files", "", uploadBody(t, "example.txt", []byte("temporary")))
	r.Body = &revokeOnRead{ReadCloser: r.Body, revoke: func() {
		sessionAPI(f, f.member, "POST", key.endpoint(), map[string]any{"action": "revoke", "revision": key.Revision}, 200)
	}}
	apiSend(f, r, 401, nil)
	entries, err := os.ReadDir(f.app.uploads)
	if err != nil || len(entries) != 0 || f.usage().Reserved != 0 || f.usage().Uploads != 0 {
		t.Fatalf("staged upload survived revocation: %v %v", entries, err)
	}
}

func TestAPIWriteDraftMembershipAndBaseline(t *testing.T) {
	f := setupFixture(t)
	enableAPI(f)
	p := f.page(1, 0, "Draft access")
	key := issueAPIKey(f, "read", "draft", "upload").Token
	review := p.api() + "/review"
	allow := func(ids ...int64) {
		t.Helper()
		f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": 1, "draftMemberIds": ids}, nil)
	}
	allow()
	path := apiPagePath(p)
	tag := machineAPI(f, key, path, 200).Header().Get("ETag")
	send := func(body any, status int) {
		t.Helper()
		apiSend(f, writeRequest(key, "POST", path+"/drafts", tag, body), status, nil)
	}
	send(map[string]string{"action": "create"}, 404)
	allow(2)
	tag = machineAPI(f, key, path, 200).Header().Get("ETag")
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	proposal := map[string]any{"action": "save", "draftId": state.Draft.ID, "revision": state.Draft.Revision, "body": "Invited contributor"}
	send(proposal, 200)
	proposal = map[string]any{"action": "submit", "draftId": state.Draft.ID, "revision": state.Draft.Revision + 1}
	send(proposal, 404)
	proposal["action"] = "save"
	proposal["body"] = "Changed"
	if _, err := f.app.db.Exec("UPDATE page_review_drafts SET base_revision=base_revision+1 WHERE id=?", state.Draft.ID); err != nil {
		t.Fatal(err)
	}
	send(proposal, 409)
	allow([]int64{}...)
	send(proposal, 404)
}

func TestAPIWritePlainTextRoundTrip(t *testing.T) {
	f := apiWriter(t)
	key := issueAPIKey(f, "read", "update").Token
	p := f.page(1, 0, "Instructions")
	path := apiPagePath(p)
	current := machineAPI(f, key, path, 200).Header().Get("ETag")
	literal := "& <strong>quoted</strong> 'single' \"double\"\n\n\t中文"
	input := map[string]string{"body": literal}
	tag := apiSend(f, writeRequest(key, "PUT", path, current, input), 200, nil).Header().Get("ETag")
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	if p.Body != literal || strings.Contains(p.HTML, "<strong>") || p.Title != "Instructions" {
		t.Fatalf("unexpected conversion: %+v", p)
	}
	if got := apiSend(f, writeRequest(key, "PUT", path, tag, input), 200, nil).Header().Get("ETag"); got != tag {
		t.Fatal("identical update advanced revision")
	}
	results := make(chan int, 2)
	for _, body := range []string{"First", "Second"} {
		go func() {
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, writeRequest(key, "PUT", path, tag, map[string]string{"body": body}))
			results <- w.Code
		}()
	}
	first, second := <-results, <-results
	if min(first, second) != 200 || max(first, second) != 412 {
		t.Fatalf("competing edits: %d, %d", first, second)
	}
}
