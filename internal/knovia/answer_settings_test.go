package knovia

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const answerSettingsAPI = "/api/admin/answers"

func TestAnswerSettingsLocalLifecycle(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "asker", 1)
	f.request(member.client, "GET", answerSettingsAPI, 403, nil, nil)
	f.request(member.client, "PUT", answerSettingsAPI, 403, nil, nil)
	f.request(member.client, "POST", answerSettingsAPI+"/test", 403, nil, nil)
	var current struct{ Mode, Revision, Endpoint, Model string }
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &current)
	if current.Mode != "off" || current.Revision == "" {
		t.Fatal(current)
	}
	page := answerPage(f, f.page(1, 0, "归档"), "星河归档需复核。")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" || strings.Contains(string(b), "admin secret") || strings.Contains(string(b), page.Title) {
			t.Error("unexpected test payload")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"status\":\"answer\",\"points\":[{\"text\":\"OK\",\"ids\":[1]}]}"}}]}`)
	}))
	defer server.Close()
	path := server.URL + "/v1/chat/completions"
	in := map[string]any{"mode": "local", "endpoint": path, "model": "reader", "timeoutSeconds": 12, "password": "bad", "revision": current.Revision}
	f.request(f.admin, "PUT", answerSettingsAPI, 400, in, nil)
	in["password"] = "admin secret"
	for _, addr := range []string{"http://localhost:8900/v1/chat/completions", "http://10.1.1.2:9900/v1/chat/completions", server.URL + "/admin", path + "?token=bad"} {
		in["endpoint"] = addr
		f.request(f.admin, "POST", answerSettingsAPI+"/test", 400, in, nil)
	}
	in["endpoint"] = path
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, nil)
	f.request(f.admin, "POST", askEndpoint, 404, nil, nil)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &current)
	f.request(f.admin, "PUT", answerSettingsAPI, 409, in, nil)
	if current.Mode != "local" || current.Endpoint != path {
		t.Fatal(current)
	}
	if raw := f.request(member.client, "GET", "/api/session", 200, nil, nil); !strings.Contains(string(raw), "localAnswers") || strings.Contains(string(raw), server.URL) {
		t.Fatal("incorrect session")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &current)
	if current.Model != "reader" || current.Mode != "local" {
		t.Fatal(current)
	}
	f.request(f.admin, "PUT", answerSettingsAPI, 200, map[string]any{"mode": "off", "password": "admin secret", "revision": current.Revision}, nil)
	f.request(f.admin, "POST", askEndpoint, 404, nil, nil)
	if files, err := os.ReadDir(f.app.connectionDir()); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestAnswerSettingsExternalCredentialsAndConsent(t *testing.T) {
	f := setupFixture(t)
	var current struct {
		Revision  string
		HasSecret bool
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &current)
	in := map[string]any{"revision": current.Revision, "password": "admin secret", "mode": "external", "name": "AI", "secret": externalToken, "model": "reader", "timeoutSeconds": 15, "dailyCalls": 100, "endpoint": "https://127.0.0.1/v1/chat/completions"}
	f.request(f.admin, "PUT", answerSettingsAPI, 400, in, nil)
	in["endpoint"] = "https://model.example.org/v1/chat/completions"
	raw := f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &current)
	if !current.HasSecret || strings.Contains(string(raw), externalToken) {
		t.Fatal("token disclosure")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var policy externalPreview
	f.request(f.admin, "GET", externalURL+"?space=0&directory=0&includeExpired=false", 200, nil, &policy)
	if policy.Host != "model.example.org" || policy.WorkspaceAllowed {
		t.Fatal(policy)
	}
	f.request(f.admin, "PUT", externalURL, 200, map[string]any{"revision": policy.Revision, "space": 0, "allowed": true}, nil)
	delete(in, "secret")
	in["revision"] = current.Revision
	in["endpoint"] = "https://other.example.org/v1/chat/completions"
	f.request(f.admin, "PUT", answerSettingsAPI, 400, in, nil)
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 400, in, nil)
	in["endpoint"] = "https://model.example.org/v1/chat/completions"
	in["model"] = "reader-v2"
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, nil)
	f.request(f.admin, "GET", externalURL+"?space=0&directory=0&includeExpired=false", 200, nil, &policy)
	if policy.WorkspaceAllowed || f.app.answers.external.secret != externalToken {
		t.Fatal("policy or key not updated")
	}
	raw = f.request(f.admin, "GET", answerSettingsAPI, 200, nil, nil)
	if strings.Contains(string(raw), externalToken) {
		t.Fatal("secret in GET")
	}
}

func TestAnswerSettingsCanDisableAndRestoreServerModel(t *testing.T) {
	f := setupFixture(t)
	server, cfg := withExternal(f, 5, func(w http.ResponseWriter, p answerPrompt) {
		if len(p.Sources) != 1 || p.Sources[0].Title != "Connection test" {
			t.Error("test sent more than the fixed sample")
		}
		externalReply(w)
	})
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	var view struct{ Revision, Mode, ServerMode string }
	raw := f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	if view.ServerMode != "external" || view.Mode != "default" || strings.Contains(string(raw), externalToken) || strings.Contains(string(raw), server.URL) || strings.Contains(string(raw), "extractive") {
		t.Fatal("server configuration exposed")
	}
	change := func(mode string) map[string]any {
		return map[string]any{"password": "admin secret", "revision": view.Revision, "mode": mode}
	}
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, change("default"), nil)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, change("off"), &view)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, externalOptions(t, cfg))
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	f.request(f.admin, "POST", askEndpoint, 404, nil, nil)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, change("default"), &view)
	if view.Mode != "default" || previewExternal(f, f.admin, 1, 0, false).WorkspaceAllowed {
		t.Fatal("restored provider kept old approvals")
	}
	f.assertOperationRows("external_answer_spaces", 0)
}
