package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const embeddingAPI = "/api/admin/embeddings"
const spaceIndex = "/api/spaces/1/embeddings"

type vectorMock struct {
	requests atomic.Int32
	fail     atomic.Bool
	url      string
}

func setupVectorMock(f *fixture, mode string, background int) *vectorMock {
	f.t.Helper()
	mock := &vectorMock{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string
			Model string
		}
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Cookie") != "" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "index" || len(in.Input) == 0 {
			f.t.Error("invalid embedding request")
			w.WriteHeader(400)
			return
		}
		if in.Input[0] != "Knovia" {
			mock.requests.Add(1)
		}
		if mock.fail.Load() {
			w.WriteHeader(503)
			return
		}
		rows := []any{}
		for i, item := range in.Input {
			vector := []int{3, 4}
			if strings.Contains(item, "其他") {
				vector = []int{-4, 3}
			}
			rows = append([]any{map[string]any{"index": i, "embedding": vector}}, rows...)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows, "usage": map[string]int{"total_tokens": 11}})
	}))
	mock.url = model.URL
	f.t.Cleanup(model.Close)
	var current struct {
		Mode, Revision string
		Dimensions     int
	}
	f.request(f.admin, "GET", embeddingAPI, 200, nil, &current)
	in := map[string]any{"password": "admin secret", "mode": mode, "model": "index", "endpoint": model.URL, "timeoutSeconds": 5, "batch": 2, "background": embeddingLimits{Calls: background}, "revision": current.Revision, "approve": true}
	f.request(f.admin, "PUT", embeddingAPI, 200, in, &current)
	if current.Dimensions != 2 || current.Mode != mode {
		f.t.Fatal(current)
	}
	return mock
}

func approveIndex(f *fixture, files bool, ids ...int64) embeddingSpaceView {
	f.t.Helper()
	var state embeddingSpaceView
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	in := map[string]any{"revision": state.Revision, "pages": ids, "files": files}
	var preview struct {
		Preview      string
		Pages, Files int
	}
	f.request(f.admin, "POST", spaceIndex+"/preview", 200, in, &preview)
	if preview.Pages != len(ids) || preview.Preview == "" || !files && preview.Files != 0 {
		f.t.Fatal(preview)
	}
	in["action"] = "enable"
	in["preview"] = preview.Preview
	f.request(f.admin, "PUT", spaceIndex, 409, in, nil)
	in["approve"] = true
	if state.External {
		f.request(f.admin, "PUT", spaceIndex, 409, in, nil)
		in["allowExternal"] = true
	}
	f.request(f.admin, "PUT", spaceIndex, 200, in, &state)
	if state.Files != files {
		f.t.Fatal("attachment preference did not match the confirmed scope", state)
	}
	return state
}

func waitIndex(f *fixture, status string, n int) embeddingSpaceView {
	f.t.Helper()
	var state embeddingSpaceView
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		state = embeddingSpaceView{}
		f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
		if state.Counts[status] == n {
			return state
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.t.Fatalf("waiting for %d %s, last state %+v", n, status, state)
	return state
}

func TestEmbeddingHybridQuestion(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	other := answerPage(f, f.page(1, 0, "其他"), "其他资料")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	mock := setupVectorMock(f, "local", 0)
	saveAnswers(f, f.admin, 1, true)
	approveIndex(f, false, p.ID)
	state := waitIndex(f, "done", 1)
	if state.Meter.Used != 1 || state.Meter.Consumed != 11 {
		t.Fatal(state.Meter)
	}
	in := map[string]any{"user": 1, "space": 1, "question": "上线失败怎么恢复", "directory": other.ID}
	ask := func(status string) {
		t.Helper()
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, in, &out)
		if out.Status != status || status == "answer" && (len(out.Citations) != 1 || out.Citations[0].ID != p.ID) {
			t.Fatalf("%+v", out)
		}
	}
	ask("unknown")
	if mock.requests.Load() != 1 {
		t.Fatal("question sent with no readable index")
	}
	delete(in, "directory")
	ask("answer")
	if mock.requests.Load() != 2 {
		t.Fatal("no query vector")
	}
	history := listAnswers(f, f.admin, "")
	var restored struct {
		Status  string
		Current bool
		Result  answerOutput
	}
	raw := f.request(f.admin, "GET", fmt.Sprintf("%s/%d", answerHistoryURL, history.Items[0].ID), 200, nil, &restored)
	if !strings.Contains(string(raw), "回滚流程") || mock.requests.Load() != 2 {
		t.Fatal(string(raw))
	}
	opts := Options{LocalAnswers: &LocalAnswersConfig{Endpoint: f.app.answers.endpoint, Model: "reader", TimeoutSeconds: 1}}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	in["space"] = 0
	ask("answer")
	mock.fail.Store(true)
	in["question"] = "回滚流程"
	ask("answer")
	if mock.requests.Load() != 4 {
		t.Fatal(mock.requests.Load())
	}
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "disable", "revision": state.Revision}, nil)
	ask("answer")
	if mock.requests.Load() != 4 {
		t.Fatal("disabled service used")
	}
}

func TestEmbeddingExternalQueryConsent(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	mock := setupVectorMock(f, "external", 0)
	approveIndex(f, false, p.ID)
	waitIndex(f, "done", 1)
	in := map[string]any{"user": 1, "space": 1, "question": "上线失败怎么恢复"}
	var preview struct {
		Consent, Host string
		PlainHTTP     bool
	}
	f.request(f.admin, "POST", askEndpoint+"/embeddings", 200, in, &preview)
	if preview.Consent == "" || !preview.PlainHTTP {
		t.Fatal(preview)
	}
	f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	in["vectorConsent"] = preview.Consent
	in["question"] = "different"
	f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	if mock.requests.Load() != 1 {
		t.Fatal("external disclosure without confirmation")
	}
	in["question"] = "上线失败怎么恢复"
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, in, &out)
	f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	if out.Status != "answer" || mock.requests.Load() != 2 {
		t.Fatal(out, mock.requests.Load())
	}
}

func TestEmbeddingBackgroundBudget(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "一"), "第一段")
	q := answerPage(f, f.page(1, 0, "二"), "第二段")
	mock := setupVectorMock(f, "local", 1)
	approveIndex(f, false, p.ID, q.ID)
	state := waitIndex(f, "done", 1)
	if state.Waiting != "background" || state.Counts["pending"] != 1 {
		t.Fatal(state)
	}
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "pause", "revision": state.Revision}, &state)
	if !state.Paused {
		t.Fatal(state)
	}
	if _, err := f.app.db.Exec("UPDATE embedding_usage SET day=date('now','-1 day')"); err != nil {
		t.Fatal(err)
	}
	mock.fail.Store(true)
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "resume", "revision": state.Revision}, &state)
	state = waitIndex(f, "failed", 1)
	if _, err := f.app.db.Exec("UPDATE embedding_usage SET day=date('now','-2 day') WHERE day=date('now')"); err != nil {
		t.Fatal(err)
	}
	mock.fail.Store(false)
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "retry", "revision": state.Revision}, nil)
	waitIndex(f, "done", 2)
	if mock.requests.Load() != 3 {
		t.Fatal(mock.requests.Load())
	}
}
func TestEmbeddingFileChoiceWithoutEligibleFiles(t *testing.T) {
	f := setupFixture(t)
	page := answerPage(f, f.page(1, 0, "Guide"), "Deployment notes")
	setupVectorMock(f, "local", 0)
	approveIndex(f, true, page.ID)
	waitIndex(f, "done", 1)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var state embeddingSpaceView
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	if !state.Files || !state.Enabled {
		t.Fatal("lost the saved attachment choice on restart", state)
	}
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "late.txt", []byte("New attachment.")), &file)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Revision: page.Revision, Epoch: page.Epoch, HTML: `<p><a href="` + file["url"] + `">late</a></p>`}, &page)
	awaitTextIndex(f, 1)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM embedding_jobs WHERE file!=''").Scan(&n); err != nil || n != 0 {
		t.Fatal("new attachment entered queue without approval", n, err)
	}
	approveIndex(f, true, page.ID)
	waitIndex(f, "done", 2)
	approveIndex(f, false, page.ID)
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	if state.Files || state.Counts["done"] != 1 {
		t.Fatal("attachment choice was not cleared", state)
	}
}

func TestEmbeddingAttachmentScopeAndEdit(t *testing.T) {
	f := setupFixture(t)
	reader := addPermissionAccount(f, "viewer", 1)
	owner := f.page(1, 0, "Owner")
	p := f.page(1, 0, "Policy")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "manual.txt", []byte("First line\n\nDeploy to staging.")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, &p)
	awaitTextIndex(f, 1)
	mock := setupVectorMock(f, "local", 0)
	f.request(reader.client, "GET", spaceIndex, 404, nil, nil)
	f.request(reader.client, "POST", spaceIndex+"/preview", 404, map[string]any{}, nil)
	f.request(reader.client, "PUT", embeddingAPI, 403, nil, nil)
	var current embeddingSpaceView
	f.request(f.admin, "GET", spaceIndex, 200, nil, &current)
	var partial struct{ Files int }
	f.request(f.admin, "POST", spaceIndex+"/preview", 200, map[string]any{"revision": current.Revision, "files": true, "pages": []int64{p.ID}}, &partial)
	if partial.Files != 0 {
		t.Fatal("file owner not selected")
	}
	approveIndex(f, true, p.ID, owner.ID)
	state := waitIndex(f, "done", 2)
	if !state.Files || mock.requests.Load() != 2 {
		t.Fatal(state, mock.requests.Load())
	}
	// An updated page loses its old passages immediately, even while paused.
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "pause", "revision": state.Revision}, &state)
	answerPage(f, p, "Replacement")
	if !waitIndex(f, "pending", 1).Files {
		t.Fatal("removing the last attachment reference cleared the preference")
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM embedding_current WHERE stamp=current_stamp AND status='done'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	approveIndex(f, false, p.ID)
	if err := f.app.db.QueryRow("SELECT count(*) FROM embedding_jobs WHERE file!=''").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestEmbeddingSpaceAndWorkspaceQuota(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	mock := setupVectorMock(f, "local", 0)
	approveIndex(f, false, p.ID)
	waitIndex(f, "done", 1)
	var settings struct {
		Revision string
		Total    embeddingMeter
	}
	f.request(f.admin, "GET", embeddingAPI, 200, nil, &settings)
	f.request(f.admin, "PUT", embeddingAPI+"/limits", 200, map[string]any{"revision": settings.Revision, "space": 1, "tokens": 11}, nil)
	var out answerOutput
	in := map[string]any{"user": 1, "space": 1, "question": "回滚流程"}
	f.request(f.admin, "POST", askEndpoint, 200, in, &out)
	if out.Status != "answer" || mock.requests.Load() != 1 {
		t.Fatal(out, mock.requests.Load())
	}
	f.request(f.admin, "PUT", embeddingAPI+"/limits", 200, map[string]any{"revision": settings.Revision, "space": 1, "inherit": true}, nil)
	config := map[string]any{"revision": settings.Revision, "mode": "local", "model": "index", "endpoint": mock.url, "timeoutSeconds": 5, "batch": 4, "password": "admin secret", "dailyCalls": 2}
	f.request(f.admin, "PUT", embeddingAPI, 200, config, &settings)
	if settings.Total.Used != 1 {
		t.Fatal("editing limits reset the meter")
	}
	waitIndex(f, "done", 1)
	f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	if mock.requests.Load() != 2 {
		t.Fatal(mock.requests.Load())
	}
	config["revision"] = settings.Revision
	config["mode"] = "external"
	f.request(f.admin, "PUT", embeddingAPI, http.StatusPreconditionRequired, config, nil)
	if !waitIndex(f, "done", 1).Enabled {
		t.Fatal("unconfirmed replacement revoked the space grant")
	}
	config["approve"] = true
	f.request(f.admin, "PUT", embeddingAPI, 200, config, &settings)
	var state embeddingSpaceView
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	if state.Enabled || len(state.Counts) > 0 || settings.Total.Used != 2 {
		t.Fatal("stale grant or missing usage after destination change")
	}
}

func TestEmbeddingApprovalBoundToModelAndDimensions(t *testing.T) {
	f := setupFixture(t)
	var changed atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vector := []int{3, 4}
		if changed.Load() {
			vector = append(vector, 5)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"index": 0, "embedding": vector}, map[string]any{"index": 1, "embedding": vector},
		}})
	}))
	t.Cleanup(model.Close)
	var settings struct {
		Revision   string
		Dimensions int
	}
	f.request(f.admin, "GET", embeddingAPI, 200, nil, &settings)
	cfg := map[string]any{"revision": settings.Revision, "mode": "service", "model": "index", "endpoint": model.URL, "timeoutSeconds": 5, "password": "admin secret"}
	f.request(f.admin, "PUT", embeddingAPI, http.StatusPreconditionRequired, cfg, nil)
	cfg["approve"] = true
	f.request(f.admin, "PUT", embeddingAPI, 200, cfg, &settings)
	cfg["revision"], cfg["approve"] = settings.Revision, false
	cfg["model"] = "replacement"
	f.request(f.admin, "PUT", embeddingAPI, http.StatusPreconditionRequired, cfg, nil)
	cfg["model"] = "index"
	changed.Store(true)
	f.request(f.admin, "PUT", embeddingAPI, http.StatusPreconditionRequired, cfg, nil)
	f.request(f.admin, "GET", embeddingAPI, 200, nil, &settings)
	if settings.Dimensions != 2 || settings.Revision != cfg["revision"] {
		t.Fatal("rejected changes must leave the approved connection intact")
	}
	cfg["approve"] = true
	f.request(f.admin, "PUT", embeddingAPI, 200, cfg, &settings)
	if settings.Dimensions != 3 {
		t.Fatal("confirmed dimensions not saved")
	}
}

func TestEmbeddingTrustedModels(t *testing.T) {
	for _, suffix := range []string{"/embeddings", "/chat/completions"} {
		cfg := answerSettings{Mode: "external", Model: "model", Endpoint: "https://model.example.org/v1" + suffix, TimeoutSeconds: 2, Trusted: true, PrivateIP: "10.0.0.5"}
		model, err := cfg.buildModel("test-key", suffix)
		if err != nil || model.external != nil || model.trustedTransport == nil {
			t.Fatalf("invalid private configuration %v", err)
		}
		old := connectionConfig{Secret: "test-key", Answers: &cfg}
		next := modelUpdate{answerSettings: cfg}
		next.Trusted = false
		next.PrivateIP = ""
		if next.prepare(answerSettingsView{}, old) == nil {
			t.Fatal("secret reused across trust boundary")
		}
		cfg.Mode = "service"
		cfg.Trusted = false
		untrusted, err := cfg.buildModel("test-key", suffix)
		if err != nil || untrusted.external == nil || untrusted.identity() == model.identity() {
			t.Fatal("pin should not grant trust", err)
		}
		cfg.Trusted = true
		cfg.Endpoint = "http://10.0.0.5/v1" + suffix
		if _, err = cfg.buildModel("test-key", suffix); err == nil {
			t.Fatal("HTTP must never accept an ignored IP pin")
		}
	}
}
func TestEmbeddingSwitchDefaultOffAndReuse(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	mock := setupVectorMock(f, "local", 0)
	var state embeddingSpaceView
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	if state.Enabled || state.Retained || state.Target == "" {
		t.Fatal("new space must be off even with both models configured", state)
	}
	ask := func(question, want string) {
		t.Helper()
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": question}, &out)
		if out.Status != want {
			t.Fatal(out)
		}
	}
	ask("上线失败怎么恢复", "unknown")
	if mock.requests.Load() != 0 {
		t.Fatal("disabled by default must not call embeddings")
	}
	approveIndex(f, false, p.ID)
	state = waitIndex(f, "done", 1)
	old := state.Revision
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "disable", "revision": old}, &state)
	if state.Enabled || !state.Retained || state.Paused || !state.Pages[0].Selected {
		t.Fatal(state)
	}
	f.request(f.admin, "PUT", spaceIndex, 409, map[string]any{"action": "resume", "revision": state.Revision}, nil)
	f.request(f.admin, "PUT", spaceIndex, 409, map[string]any{"action": "enable", "pages": []int64{p.ID}, "revision": old, "approve": true}, nil)
	ask("上线失败怎么恢复", "unknown")
	ask("回滚流程", "answer")
	if mock.requests.Load() != 1 {
		t.Fatal("query used a disabled index")
	}
	state = approveIndex(f, false, p.ID)
	if !state.Enabled || state.Counts["done"] != 1 || state.Retained {
		t.Fatal("unchanged index should be reusable", state)
	}
	ask("上线失败怎么恢复", "answer")
	if mock.requests.Load() != 2 {
		t.Fatal("unexpected reindex")
	}
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "disable", "revision": state.Revision}, &state)
	answerPage(f, p, "新的文档内容")
	if _, err := nextEmbeddingJob(f.app.readers, f.app.embeddings.Load(), 0); err != sql.ErrNoRows {
		t.Fatal("background worker saw a disabled job", err)
	}
	f.request(f.admin, "PUT", spaceIndex, 200, map[string]any{"action": "clear", "revision": state.Revision}, &state)
	if state.Retained || state.Enabled || state.Pages[0].Selected {
		t.Fatal("clear failed", state)
	}
}

func TestEmbeddingSwitchLegacyApproval(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Old page")
	if _, err := f.app.db.Exec(`DROP VIEW active_embedding_jobs;
 ALTER TABLE embedding_spaces DROP COLUMN enabled;
 ALTER TABLE embedding_spaces DROP COLUMN include_files;
 INSERT INTO embedding_spaces(space_id,authorizer,revision) VALUES(1,1,'approved');
 INSERT INTO embedding_jobs(space_id,page_id,file,owner) VALUES(1,?1,'old.txt',?1)`, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.loadEmbeddings(); err != nil {
		t.Fatal(err)
	}
	var enabled, files bool
	if err := f.app.db.QueryRow("SELECT enabled,include_files FROM embedding_spaces WHERE space_id=1").Scan(&enabled, &files); err != nil || !enabled || !files {
		t.Fatal("lost approved space", err)
	}
}
func TestEmbeddingTrustRequiresExplicitChoice(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	mock := setupVectorMock(f, "service", 0)
	state := approveIndex(f, false, p.ID)
	if !state.External {
		t.Fatal("loopback URL granted trust")
	}
	waitIndex(f, "done", 1)
	var settings struct {
		Revision string
		Trusted  bool
	}
	f.request(f.admin, "GET", embeddingAPI, 200, nil, &settings)
	cfg := map[string]any{"mode": "service", "trusted": true, "model": "index", "endpoint": mock.url, "timeoutSeconds": 5, "password": "admin secret", "revision": settings.Revision}
	f.request(f.admin, "PUT", embeddingAPI, http.StatusPreconditionRequired, cfg, nil)
	cfg["approve"] = true
	f.request(f.admin, "PUT", embeddingAPI, 200, cfg, &settings)
	f.request(f.admin, "GET", spaceIndex, 200, nil, &state)
	if !settings.Trusted || state.Enabled || state.External {
		t.Fatalf("unexpected consent after changing trust: %+v", state)
	}
	approveIndex(f, false, p.ID)
	waitIndex(f, "done", 1)
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"question": "上线失败怎么恢复", "user": 1, "space": 1}, &out)
	if out.Status != "answer" || mock.requests.Load() != 3 {
		t.Fatal(out, mock.requests.Load())
	}
}

func TestAnswerTrustSwitchPreservesQuota(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "发布手册"), "发布异常时执行回滚流程")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { externalReply(w) }))
	defer srv.Close()
	var settings answerSettingsView
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &settings)
	in := map[string]any{"mode": "service", "endpoint": srv.URL, "model": "reader", "name": "Demo", "password": "admin secret", "timeoutSeconds": 5, "dailyCalls": 1, "revision": settings.Revision}
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &settings)
	if f.app.answers.external == nil {
		t.Fatal("service was implicitly trusted")
	}
	preview := func(space int) externalPreview {
		var p externalPreview
		f.request(f.admin, "GET", fmt.Sprintf("%s?space=%d&directory=0&includeExpired=false", externalURL, space), 200, nil, &p)
		return p
	}
	for _, space := range []int{0, 1} {
		f.request(f.admin, "PUT", externalURL, 200, map[string]any{"space": space, "allowed": true, "revision": preview(space).Revision}, nil)
	}
	p := preview(1)
	question := map[string]any{"question": "回滚流程", "user": 1, "space": 1}
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, question, &out)
	if out.Status != "stale" {
		t.Fatal(out)
	}
	question["disclosure"] = p.Disclosure
	f.request(f.admin, "POST", askEndpoint, 200, question, &out)
	if out.Status != "answer" {
		t.Fatal(out)
	}
	in["trusted"] = true
	in["revision"] = settings.Revision
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &settings)
	if f.app.answers.external != nil || !settings.Trusted || settings.Usage.Calls != 1 {
		t.Fatal(settings)
	}
	f.assertOperationRows("external_answer_spaces", 0)
	enableFixtureAnswers(f, true)
	delete(question, "disclosure")
	f.request(f.admin, "POST", askEndpoint, 200, question, &out)
	if out.Status != "budget" {
		t.Fatal(out)
	}
	in["revision"] = settings.Revision
	in["dailyCalls"] = 2
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &settings)
	f.request(f.admin, "POST", askEndpoint, 200, question, &out)
	if out.Status != "answer" {
		t.Fatal(out)
	}
	in["trusted"] = false
	in["revision"] = settings.Revision
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, nil)
	f.assertOperationRows("external_answer_spaces", 0)
	if f.app.answers.external == nil || preview(0).WorkspaceAllowed {
		t.Fatal("missing approval after trust revoked")
	}
}
