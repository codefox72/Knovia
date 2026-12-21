package knovia

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const externalURL = askEndpoint + "/external"
const externalToken = "synthetic-test-token"

type externalPreview struct {
	Key, Name, Host, Revision, WorkspaceRevision, Disclosure, SpaceName, DirectoryName string
	WorkspaceAllowed, SpaceAllowed, CanManageWorkspace, CanManageSpace                 bool
}

func previewExternal(f *fixture, client *http.Client, space, directory int64, expired bool) externalPreview {
	f.t.Helper()
	var p externalPreview
	data := f.request(client, "GET", fmt.Sprintf("%s?space=%d&directory=%d&includeExpired=%t", externalURL, space, directory, expired), 200, nil, &p)
	if p.Name != "Fixture" || p.Key != "reader" || !strings.HasPrefix(p.Host, "127.0.0.1:") || strings.Contains(string(data), externalToken) || strings.Contains(string(data), "completions") {
		f.t.Fatalf("bad disclosure %s", data)
	}
	return p
}

func changeExternal(f *fixture, space int64, allowed bool) {
	f.t.Helper()
	p := previewExternal(f, f.admin, space, 0, false)
	if p.Revision == "" || !p.CanManageWorkspace || space != 0 && !p.CanManageSpace {
		f.t.Fatal(p)
	}
	f.request(f.admin, "PUT", externalURL, 200, map[string]any{"revision": p.Revision, "space": space, "allowed": allowed}, nil)
}

func externalOptions(t *testing.T, config map[string]any) Options {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"ExternalAnswers": config})
	var opts Options
	if err := json.Unmarshal(data, &opts); err != nil {
		t.Fatal(err)
	}
	return opts
}

func restartExternal(f *fixture, model *httptest.Server, config map[string]any) {
	f.t.Helper()
	if err := f.app.Close(); err != nil {
		f.t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, externalOptions(f.t, config))
	if err != nil {
		f.t.Fatal(err)
	}
	f.app = app
	enableFixtureAnswers(f, false)
	if app.answers == nil {
		f.t.Fatal("external provider is not configured")
	}
	// Trust only the loopback fixture certificate, preserving normal TLS validation.
	app.answers.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: model.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
}

func withExternal(f *fixture, daily int, handler func(http.ResponseWriter, answerPrompt)) (*httptest.Server, map[string]any) {
	f.t.Helper()
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var envelope struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		var prompt answerPrompt
		if r.Method != "POST" || r.RequestURI != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+externalToken || r.Header.Get("Cookie") != "" ||
			json.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Model != "extractive" || len(envelope.Messages) != 2 || envelope.Messages[0].Role != "system" || envelope.Messages[1].Role != "user" ||
			json.Unmarshal([]byte(envelope.Messages[1].Content), &prompt) != nil {
			f.t.Error("invalid external inference request")
			w.WriteHeader(400)
			return
		}
		handler(w, prompt)
	}))
	f.t.Cleanup(model.Close)
	f.t.Setenv("KNOVIA_FIXTURE_URL", model.URL+"/v1/chat/completions")
	f.t.Setenv("KNOVIA_FIXTURE_KEY", externalToken)
	config := map[string]any{"key": "reader", "name": "Fixture", "host": strings.TrimPrefix(model.URL, "https://"), "private_ip": "127.0.0.1", "url_env": "KNOVIA_FIXTURE_URL", "secret_env": "KNOVIA_FIXTURE_KEY", "model": "extractive", "timeout_seconds": 1, "daily_calls": daily, "cost_micros": 500}
	restartExternal(f, model, config)
	return model, config
}

func externalReply(w http.ResponseWriter) {
	fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
}

func TestExternalAnswersConfiguration(t *testing.T) {
	t.Setenv("KNOVIA_FIXTURE_KEY", externalToken)
	t.Setenv("KNOVIA_FIXTURE_URL", "https://127.0.0.1:9000/v1/chat/completions")
	t.Setenv("KNOVIA_INSECURE_URL", "http://127.0.0.1:9000/v1/chat/completions")
	t.Setenv("KNOVIA_QUERY_URL", "https://127.0.0.1:9000/v1/chat/completions?key=private")
	t.Setenv("KNOVIA_BAD_KEY", "bad\nheader")
	cfg := map[string]any{"key": "reader", "name": "Fixture", "host": "127.0.0.1:9000", "private_ip": "127.0.0.1", "url_env": "KNOVIA_FIXTURE_URL", "secret_env": "KNOVIA_FIXTURE_KEY", "model": "extractive", "daily_calls": 10}
	for _, change := range []map[string]any{{"host": "127.0.0.1:9001"}, {"private_ip": ""}, {"private_ip": "127.0.0.2"}, {"url_env": "KNOVIA_INSECURE_URL"}, {"url_env": "KNOVIA_QUERY_URL"}, {"secret_env": "KNOVIA_BAD_KEY"}, {"secret_env": ""}, {"model": ""}, {"key": "invalid key"}, {"daily_calls": -1}, {"timeout_seconds": 31}, nil} {
		c := maps.Clone(cfg)
		maps.Copy(c, change)
		opts := externalOptions(t, c)
		if change == nil {
			opts.LocalAnswers = &LocalAnswersConfig{Endpoint: "http://127.0.0.1:9001", Model: "local"}
		}
		app, err := OpenWithOptions(filepath.Join(t.TempDir(), "db"), nil, opts)
		if err == nil {
			app.Close()
			t.Errorf("accepted invalid external setup %v", change)
		} else if strings.Contains(err.Error(), externalToken) || strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatal(err)
		}
	}
}

func TestExternalAnswersPolicy(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "reader", space.ID)
	root := f.page(space.ID, 0, "Folder")
	answerPage(f, f.page(space.ID, root.ID, "Runbook"), "Deploy at noon.")
	var calls atomic.Int32
	model, cfg := withExternal(f, 20, func(w http.ResponseWriter, p answerPrompt) { calls.Add(1); externalReply(w) })
	var session struct{ ExternalAnswers, LocalAnswers bool }
	f.request(member.client, "GET", "/api/session", 200, nil, &session)
	if !session.ExternalAnswers || session.LocalAnswers {
		t.Fatal(session)
	}
	f.request(browser(t), "GET", externalURL+"?space=0", 401, nil, nil)
	f.request(member.client, "GET", externalURL+"?space=1", 404, nil, nil)
	p := previewExternal(f, member.client, space.ID, 0, false)
	if p.WorkspaceAllowed || p.SpaceAllowed || p.CanManageSpace || p.CanManageWorkspace || p.Disclosure != "" {
		t.Fatal(p)
	}
	for _, id := range []int64{0, space.ID} {
		f.request(member.client, "PUT", externalURL, 404, map[string]any{"space": id, "revision": p.Revision, "allowed": true}, nil)
	}
	changeExternal(f, 0, true)
	if p = previewExternal(f, member.client, space.ID, 0, false); !p.WorkspaceAllowed || p.SpaceAllowed || p.Disclosure != "" {
		t.Fatal(p)
	}
	changeExternal(f, space.ID, true)
	p = previewExternal(f, member.client, space.ID, root.ID, false)
	if p.Disclosure == "" || p.SpaceName != space.Name || p.DirectoryName != root.Title || !p.SpaceAllowed {
		t.Fatal(p)
	}
	other := previewExternal(f, f.admin, 1, 0, false)
	if other.SpaceAllowed || other.Disclosure != "" {
		t.Fatal("approval inherited by a different space")
	}
	in := map[string]any{"user": member.id, "space": space.ID, "directory": root.ID, "question": "Deploy", "disclosure": p.Disclosure}
	stale := func(change map[string]any) {
		t.Helper()
		request := maps.Clone(in)
		maps.Copy(request, change)
		var out answerOutput
		f.request(member.client, "POST", askEndpoint, 200, request, &out)
		if out.Status != "stale" || len(out.Related)+len(out.Citations) != 0 || calls.Load() != 0 {
			t.Fatalf("unexpected delivery or exposure: %+v", out)
		}
	}
	for _, change := range []map[string]any{{"disclosure": ""}, {"disclosure": previewExternal(f, f.admin, space.ID, root.ID, false).Disclosure}, {"includeExpired": true}, {"space": 1, "directory": 0}, {"directory": 0}, {"space": 0, "directory": 0}} {
		stale(change)
	}
	if _, err := f.app.db.Exec("UPDATE pages SET title='Renamed' WHERE id=?", root.ID); err != nil {
		t.Fatal(err)
	}
	stale(nil)
	in["disclosure"] = previewExternal(f, member.client, space.ID, root.ID, false).Disclosure
	old := previewExternal(f, f.admin, space.ID, 0, false)
	changeExternal(f, space.ID, false)
	expectExternalRevocations(f, space.ID, 0) // The manual revoke is recorded as a web action.
	stale(nil)
	changeExternal(f, space.ID, true)
	stale(nil)
	f.request(f.admin, "PUT", externalURL, 409, map[string]any{"space": space.ID, "revision": old.Revision, "allowed": false}, nil)
	changeExternal(f, 0, false)
	expectExternalRevocations(f, space.ID, 1)
	changeExternal(f, 0, true)
	expectExternalRevocations(f, space.ID, 1)
	if previewExternal(f, member.client, space.ID, 0, false).SpaceAllowed {
		t.Fatal("workspace re-enable restored a prior space approval")
	}
	changeExternal(f, space.ID, true)
	stale(nil)
	t.Setenv("KNOVIA_FIXTURE_KEY", "rotated-fixture-token")
	restartExternal(f, model, cfg)
	if p = previewExternal(f, f.admin, space.ID, 0, false); p.WorkspaceAllowed || p.SpaceAllowed || p.Disclosure != "" {
		t.Fatal("provider change reused approvals")
	}
	stale(nil)
	expectExternalRevocations(f, space.ID, 2)
	expectExternalRevocations(f, 1, 0)
	var count int
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action LIKE 'answers.%' AND result='success' AND fields NOT LIKE '%127.%' AND fields NOT LIKE '%token%'`).Scan(&count); err != nil || count != 11 {
		t.Fatalf("policy and destination changes not audited: %d, %v", count, err)
	}
}

func TestExternalAnswersBudgetAndFailure(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy by noon.")
	var calls atomic.Int32
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed provider redirect") }))
	defer redirect.Close()
	model, cfg := withExternal(f, 4, func(w http.ResponseWriter, p answerPrompt) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Location", redirect.URL+"/forbidden")
			w.WriteHeader(307)
			fmt.Fprint(w, externalToken)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[2]}"}}]}`)
		case 3:
			time.Sleep(1150 * time.Millisecond)
		default:
			externalReply(w)
		}
	})
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	p := previewExternal(f, f.admin, 1, 0, false)
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	for _, status := range []string{"unknown", "unavailable", "unavailable", "timeout", "answer", "budget"} {
		if status == "budget" {
			restartExternal(f, model, cfg)
		}
		question := "Deploy"
		if status == "unknown" {
			question = "nothingmatches"
		}
		var out answerOutput
		data := f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"space": 1, "user": 1, "question": question, "disclosure": p.Disclosure}, &out)
		if out.Status != status || strings.Contains(string(data), externalToken) || (status == "answer") != (len(out.Citations) == 1) || (status != "answer" && status != "unknown") != (len(out.Related) == 1) {
			t.Fatalf("want %s, got %s", status, data)
		}
	}
	log.SetOutput(previous)
	if strings.Count(logs.String(), "external_answers calls=1 elapsed_ms=") != 4 || !strings.Contains(logs.String(), " status=timeout") || !strings.Contains(logs.String(), " status=budget") || strings.Contains(logs.String(), "estimated_usd") {
		t.Fatal("missing call count, latency or category")
	}
	for _, private := range []string{externalToken, p.Disclosure, "Deploy", "Runbook", p.Host} {
		if strings.Contains(logs.String(), private) {
			t.Fatal("sensitive data in metrics")
		}
	}
	f.assertOperationRows("audit_events WHERE action='answers.reserve'", 4)
	f.assertOperationRows("audit_events WHERE space_id=1 AND actor_id=1 AND action='answers.reserve' AND object_type='space' AND object_id=1 AND fields='call' AND result='success'", 4)
	checkAuditRedaction(f, externalToken, p.Disclosure, "Deploy", "Runbook", p.Host)
	if calls.Load() != 4 || len(listAnswers(f, f.admin, "").Items) != 0 {
		t.Fatal("unexpected inference or saved history")
	}
	var hits []documentSearchHit
	f.request(f.admin, "GET", "/api/search?q=deploy", 200, nil, &hits)
	if len(hits) != 1 {
		t.Fatal("search disabled after budget exhausted")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(f.admin, "GET", externalURL+"?space=1", 404, nil, nil)
	f.request(f.admin, "POST", askEndpoint, 404, nil, nil)
	restartExternal(f, model, cfg)
	if p := previewExternal(f, f.admin, 1, 0, false); p.WorkspaceAllowed || p.SpaceAllowed {
		t.Fatal("off/on revived policy")
	}
}

func TestExternalAnswersExportHistoryAndRechecks(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	root := f.page(space.ID, 0, "Folder")
	page := answerPage(f, f.page(space.ID, root.ID, "Guide"), "Deploy with review.")
	denied := answerPage(f, f.page(space.ID, root.ID, "Restricted"), "Deploy in secret.")
	answerPage(f, f.page(1, 0, "Outside"), "Deploy elsewhere.")
	answerPage(f, f.page(space.ID, 0, "Other folder"), "Deploy somewhere.")
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "No export", "abilities": []string{"download", "edit"}}, nil)
	restrict := func(p Page) { setPermissionRows(f, p, "none", pageGrant{User: reader.id, Role: "set:1"}) }
	restrict(denied)
	var calls atomic.Int32
	withExternal(f, 20, func(w http.ResponseWriter, p answerPrompt) {
		if len(p.Sources) != 1 || p.Sources[0].Title != page.Title || p.Sources[0].Text != "Deploy with review." {
			t.Errorf("unexpected external evidence %+v", p)
		}
		switch calls.Add(1) {
		case 2:
			restrict(page)
		case 3:
			changeExternal(f, space.ID, false)
		}
		externalReply(w)
	})
	changeExternal(f, 0, true)
	changeExternal(f, space.ID, true)
	saveAnswers(f, reader.client, reader.id, true)
	disclosure := previewExternal(f, reader.client, space.ID, root.ID, false).Disclosure
	in := map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID, "disclosure": disclosure, "question": "Deploy"}
	ask := func(want string) {
		t.Helper()
		var out answerOutput
		data := f.request(reader.client, "POST", askEndpoint, 200, in, &out)
		if out.Status != want || len(out.Related) != 0 || (want == "answer") != (len(out.Citations) == 1) || strings.Contains(string(data), "secret") {
			t.Fatalf("want %s, got %s", want, data)
		}
	}
	ask("answer")
	path := answerHistoryURL + "/1"
	var entry struct {
		Question string
		Scope    map[string]any
		Result   answerOutput
	}
	f.request(reader.client, "GET", path, 200, nil, &entry)
	if entry.Question != "Deploy" || len(entry.Result.Citations) != 1 || entry.Scope["disclosure"] != disclosure || calls.Load() != 1 {
		t.Fatal(entry)
	}
	ask("stale")
	ask("unknown")
	if raw := f.request(reader.client, "GET", path, 200, nil, nil); !strings.Contains(string(raw), `"stale":true`) || strings.Contains(string(raw), "Deploy") {
		t.Fatal(string(raw))
	}
	setPermissionRows(f, page, "view")
	ask("stale")
	if calls.Load() != 3 || len(listAnswers(f, reader.client, "").Items) != 2 {
		t.Fatal("unexpected deliveries/history")
	}
	changeExternal(f, space.ID, true)
	for _, id := range []string{"/1", "/2"} {
		raw := f.request(reader.client, "GET", answerHistoryURL+id, 200, nil, nil)
		if !strings.Contains(string(raw), `"stale":true`) || strings.Contains(string(raw), "Deploy") {
			t.Fatal(string(raw))
		}
	}
}

func TestExternalAnswersAttachmentExportAndDownload(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	owner := f.page(space.ID, 0, "Owner")
	source := f.page(space.ID, 0, "Reference")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "policy.txt", []byte("Deploy at noon.")), &file)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, &source)
	awaitTextIndex(f, 1)
	for _, ability := range []string{"download", "export"} {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": ability, "abilities": []string{ability}}, nil)
	}
	var calls atomic.Int32
	withExternal(f, 10, func(w http.ResponseWriter, p answerPrompt) {
		if len(p.Sources) != 1 || p.Sources[0].Text != "Deploy at noon." {
			t.Error(p)
		}
		calls.Add(1)
		externalReply(w)
	})
	changeExternal(f, 0, true)
	changeExternal(f, space.ID, true)
	p := previewExternal(f, reader.client, space.ID, 0, false)
	ask := func(want string) {
		t.Helper()
		var out answerOutput
		f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "Deploy", "disclosure": p.Disclosure}, &out)
		if out.Status != want || (want == "answer") != (len(out.Citations) == 1) || len(out.Related) != 0 {
			t.Fatal(out)
		}
	}
	for _, page := range []Page{owner, source} {
		for _, role := range []string{"set:1", "set:2"} {
			setPermissionRows(f, page, "none", pageGrant{User: reader.id, Role: role})
			ask("unknown")
		}
		setPermissionRows(f, page, "view")
	}
	f.handoverPlan(owner, 1)
	if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1 WHERE page_id=?", owner.ID); err != nil {
		t.Fatal(err)
	}
	ask("unknown")
	var out answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "Deploy", "disclosure": previewExternal(f, reader.client, space.ID, 0, true).Disclosure, "includeExpired": true}, &out)
	if calls.Load() != 1 || len(out.Citations) != 1 || !out.Citations[0].Expired || out.Citations[0].Attachment == nil {
		t.Fatal(out)
	}
}

func TestExternalAnswersRevokedBeforeDispatch(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy at noon.")
	model, _ := withExternal(f, 10, func(w http.ResponseWriter, p answerPrompt) { t.Error("sent evidence after revocation") })
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	p := previewExternal(f, f.admin, 1, 0, false)
	// Revoke between successful TLS verification and the HTTP request.
	var revoked atomic.Bool
	f.app.answers.client.Transport.(*http.Transport).TLSClientConfig.VerifyConnection = func(_ tls.ConnectionState) error {
		changeExternal(f, 1, false)
		revoked.Store(true)
		return nil
	}
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": p.Disclosure}, &out)
	if !revoked.Load() || out.Status != "stale" || len(out.Related)+len(out.Citations) != 0 {
		t.Fatal(out)
	}
	model.CloseClientConnections()
}

func TestExternalAnswersRestored(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy at noon.")
	model, cfg := withExternal(f, 10, func(w http.ResponseWriter, p answerPrompt) { t.Error("sent after restore") })
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	old := previewExternal(f, f.admin, 1, 0, false)
	var original string
	if err := f.app.db.QueryRow("SELECT event_id FROM audit_events WHERE action='answers.allow' AND space_id=1").Scan(&original); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "snapshot.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "copy")
	if _, err := RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
		t.Fatal(err)
	}
	expectExternalRevocations(f, 1, 0)
	f.dir = filepath.Join(target, "data")
	restartExternal(f, model, cfg)
	expectExternalRevocations(f, 1, 1)
	var retained string
	if err := f.app.db.QueryRow("SELECT event_id FROM audit_events WHERE action='answers.allow' AND space_id=1 AND actor_id=1 AND source='web'").Scan(&retained); err != nil || retained != original {
		t.Fatalf("restore changed the original consent event: %v", err)
	}
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	var session struct{ WorkspaceGeneration string }
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	header := http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}}
	var p externalPreview
	f.request(f.admin, "GET", externalURL+"?space=1", 404, nil, nil)
	f.request(f.admin, "GET", externalURL+"?space=1", 200, nil, &p, header)
	if p.WorkspaceAllowed || p.SpaceAllowed || p.Disclosure != "" || p.Revision == old.Revision {
		t.Fatal("restored consent", p)
	}
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": old.Disclosure}, &out, header)
	if out.Status != "stale" {
		t.Fatal(out)
	}
}

func expectExternalRevocations(f *fixture, space int64, want int) {
	f.t.Helper()
	var total, valid int
	err := f.app.db.QueryRow(`SELECT count(*), count(*) FILTER (WHERE object_type='space' AND object_id=space_id
 AND actor_id=0 AND result='success' AND fields='externalAnswers' AND request_id<>'')
 FROM audit_events WHERE action='answers.revoke' AND source='server' AND space_id=?`, space).Scan(&total, &valid)
	if err != nil || total != want || valid != want {
		f.t.Errorf("space %d has %d server revocations (%d valid), want %d: %v", space, total, valid, want, err)
	}
}

func TestExternalAnswersManagerRevocationIsPermanent(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	manager := addPermissionAccount(f, "authorized", space.ID)
	if _, err := f.app.db.Exec("INSERT INTO space_administrators VALUES(?,?)", space.ID, manager.id); err != nil {
		t.Fatal(err)
	}
	withExternal(f, 10, func(w http.ResponseWriter, p answerPrompt) { t.Error("unexpected inference") })
	changeExternal(f, 0, true)
	for i, tc := range []struct{ remove, restore string }{
		{"INSERT INTO suspended_users(user_id) VALUES(?2)", "DELETE FROM suspended_users WHERE user_id=?2"},
		{"INSERT INTO space_bans(space_id,user_id) VALUES(?1,?2)", "DELETE FROM space_bans WHERE space_id=?1 AND user_id=?2"},
		{"DELETE FROM space_memberships WHERE space_id=?1 AND user_id=?2", "INSERT INTO space_memberships VALUES(?1,?2)"},
		{"DELETE FROM space_administrators WHERE space_id=?1 AND user_id=?2", "INSERT INTO space_administrators VALUES(?1,?2)"},
		{"INSERT INTO space_trash(space_id) VALUES(?1)", "DELETE FROM space_trash WHERE space_id=?1"},
	} {
		p := previewExternal(f, manager.client, space.ID, 0, false)
		if !p.CanManageSpace || p.CanManageWorkspace {
			t.Fatal(p)
		}
		f.request(manager.client, "PUT", externalURL, 200, map[string]any{"space": space.ID, "revision": p.Revision, "allowed": true}, nil)
		if !previewExternal(f, f.admin, space.ID, 0, false).SpaceAllowed {
			t.Fatal("manager approval did not take effect")
		}
		expectExternalRevocations(f, space.ID, i)
		for _, query := range []string{tc.remove, tc.restore} {
			if _, err := f.app.db.Exec(query, space.ID, manager.id); err != nil {
				t.Fatal(err)
			}
			expectExternalRevocations(f, space.ID, i+1)
		}
		if current := previewExternal(f, f.admin, space.ID, 0, false); current.SpaceAllowed || current.Disclosure != "" {
			t.Errorf("old consent survived %s", tc.remove)
		}
	}
}

func TestExternalAnswerReservationNeedsAudit(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy by noon.")
	var calls atomic.Int32
	withExternal(f, 1, func(w http.ResponseWriter, p answerPrompt) { calls.Add(1); externalReply(w) })
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	p := previewExternal(f, f.admin, 1, 0, false)
	if _, err := f.app.db.Exec("CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT raise(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", askEndpoint, 500, map[string]any{"space": 1, "user": 1, "question": "Deploy", "disclosure": p.Disclosure}, nil)
	if calls.Load() != 0 {
		t.Fatal("inference dispatched without audit")
	}
	f.assertOperationRows("external_answer_usage", 0)
}
