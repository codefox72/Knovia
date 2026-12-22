package knovia

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnswerSpaceDefaultAndModelCheck(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "asker", 1)
	const path = "/api/spaces/1/answers"
	f.request(member.client, "GET", path, 404, nil, nil)
	var policy struct {
		Mode, Revision                         string
		Tested, SpaceAllowed, WorkspaceAllowed bool
	}
	get := func() { f.request(f.admin, "GET", path, 200, nil, &policy) }
	put := func(on bool, status int) {
		f.request(f.admin, "PUT", path, status, map[string]any{"space": 1, "allowed": on, "revision": policy.Revision}, nil)
	}
	get()
	if policy.Mode != "off" || policy.SpaceAllowed || policy.Tested {
		t.Fatal(policy)
	}
	space := permissionScenarioSpace(f, "view")
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy checklist.")
	answerPage(f, f.page(space.ID, 0, "Deploy"), "Deploy private material.")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var prompt answerPrompt
		decodeSpacePrompt(t, r, &prompt)
		if len(prompt.Sources) != 1 || strings.Contains(prompt.Sources[0].Text, "private") {
			t.Errorf("mixed disabled space into model input: %+v", prompt)
		}
		externalReply(w)
	}))
	defer server.Close()
	var cfg struct {
		Revision string
		Tested   bool
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &cfg)
	body := map[string]any{"mode": "local", "model": "reader", "password": "admin secret", "endpoint": server.URL, "timeoutSeconds": 5, "revision": cfg.Revision}
	f.request(f.admin, "PUT", answerSettingsAPI, 200, body, &cfg)
	get()
	if !policy.WorkspaceAllowed || !policy.Tested || policy.SpaceAllowed {
		t.Fatal(policy)
	}
	body["revision"] = cfg.Revision
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, body, nil)
	get()
	if policy.Mode != "local" || !policy.Tested || !policy.WorkspaceAllowed || policy.SpaceAllowed {
		t.Fatal(policy)
	}
	ask := func(count int) {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"question": "Deploy", "user": 1}, &out)
		if len(out.Citations) != count || len(out.Related) > 0 {
			t.Fatalf("unexpected evidence %+v", out)
		}
	}
	ask(0)
	f.request(member.client, "PUT", path, 404, map[string]any{"space": 1, "allowed": true, "revision": policy.Revision}, nil)
	put(true, 200)
	put(true, 409)
	ask(1)
	get()
	put(false, 200)
	ask(0)
	get()
	put(true, 200)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	get()
	if !policy.SpaceAllowed {
		t.Fatal("lost active space on restart")
	}
	body["model"] = "other"
	f.request(f.admin, "PUT", answerSettingsAPI, 200, body, &cfg)
	get()
	if policy.SpaceAllowed || !policy.Tested {
		t.Fatal(policy)
	}
	ask(0)
}

func decodeSpacePrompt(t *testing.T, r *http.Request, p *answerPrompt) {
	t.Helper()
	var body struct{ Messages []struct{ Content string } }
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 || json.Unmarshal([]byte(body.Messages[1].Content), p) != nil {
		t.Error("invalid prompt")
	}
}

// Tests that inject offline, slow or deliberately broken model responses
// start from the state after a successful workspace connection check.
func enableFixtureAnswers(f *fixture, local bool) {
	f.t.Helper()
	if _, err := f.app.db.Exec("UPDATE answer_model_state SET tested=1,supports_tokens=1"); err != nil {
		f.t.Fatal(err)
	}
	if local {
		if _, err := f.app.db.Exec(`INSERT OR IGNORE INTO external_answer_spaces(space_id,authorizer,revision)
   SELECT space_id,min(user_id),lower(hex(randomblob(16))) FROM active_managers GROUP BY space_id`); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestAnswerTokenReporting(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy at noon.")
	usages := []string{`{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25}`, `{"prompt_tokens":4,"completion_tokens":2}`, `{"total_tokens":8}`, `null`, `{"total_tokens":-1}`}
	withExternal(f, 5, func(w http.ResponseWriter, p answerPrompt) {
		fmt.Fprintf(w, `{"usage":%s,"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`, usages[0])
		usages = usages[1:]
	})
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	p := previewExternal(f, f.admin, 1, 0, false)
	for i := 0; i < 5; i++ {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": p.Disclosure}, &out)
		if out.Status != "answer" {
			t.Fatal(out.Status)
		}
	}
	var view struct {
		Usage struct{ Calls, Reported, Detailed, Input, Output, Total int }
	}
	raw := f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	u := view.Usage
	if u.Calls != 5 || u.Reported != 3 || u.Detailed != 2 || u.Input != 24 || u.Output != 7 || u.Total != 39 {
		t.Fatalf("wrong totals %s", raw)
	}
}

func TestAnswerSpaceLimitsAndReporting(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "reader", 1)
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy at noon.")
	calls := 0
	withExternal(f, 0, func(w http.ResponseWriter, p answerPrompt) {
		calls++
		fmt.Fprint(w, `{"usage":{"total_tokens":12},"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
	})
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	const path = "/api/admin/answers/limits"
	f.request(member.client, "GET", path, 403, nil, nil)
	f.request(member.client, "PUT", path, 403, nil, nil)
	var d struct{ Revision string }
	f.request(f.admin, "GET", path, 200, nil, &d)
	set := func(id, calls, tokens int, inherit bool) {
		f.request(f.admin, "PUT", path, 200, map[string]any{"space": id, "calls": calls, "tokens": tokens, "inherit": inherit, "revision": d.Revision}, &d)
	}
	check := func(want string) {
		p := previewExternal(f, f.admin, 1, 0, false)
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": p.Disclosure}, &out)
		if out.Status != want {
			t.Fatalf("got %s want %s", out.Status, want)
		}
	}
	set(0, 1, 0, false)
	check("answer")
	check("spaceBudget")
	set(1, 5, 24, false)
	check("answer")
	check("spaceBudget")
	var p struct {
		Limit struct {
			Calls, Tokens, UsedCalls, UsedTokens int
			Inherited                            bool
		}
	}
	f.request(f.admin, "GET", "/api/spaces/1/answers", 200, nil, &p)
	if p.Limit.UsedCalls != 2 || p.Limit.UsedTokens != 24 || p.Limit.Inherited || p.Limit.Calls != 5 || p.Limit.Tokens != 24 {
		t.Fatal(p)
	}
	set(1, 0, 0, true)
	check("spaceBudget")
	set(0, 0, 0, false)
	check("answer")
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestAnswerModelsAndSaveCapabilities(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "member", 1)
	var view struct {
		Revision               string
		Tested, SupportsTokens bool
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	var probes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+externalToken {
			t.Error("missing credential")
		}
		switch r.URL.Path {
		case "/prefix/v1/models":
			if r.Method != "GET" {
				t.Error("wrong method")
			}
			fmt.Fprint(w, `{"data":[{"id":"chat-b"},{"id":"chat-a"},{"id":"chat-a"},{"id":""},{"id":"bad\nname"}]}`)
		case "/prefix/v1/chat/completions":
			probes++
			if probes == 1 {
				fmt.Fprint(w, `{"usage":{"total_tokens":21},"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
			} else if probes == 2 {
				externalReply(w)
			} else {
				w.WriteHeader(503)
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	in := map[string]any{"mode": "external", "password": "admin secret", "revision": view.Revision, "secret": externalToken, "endpoint": srv.URL + "/prefix/v1", "timeoutSeconds": 5, "dailyCalls": 8}
	var list struct{ Models []string }
	f.request(member.client, "POST", answerSettingsAPI+"/models", 403, nil, nil)
	f.request(f.admin, "POST", answerSettingsAPI+"/models", 200, in, &list)
	if strings.Join(list.Models, ",") != "chat-a,chat-b" || probes != 0 {
		t.Fatal(list)
	}
	in["model"] = "custom-name"
	in["costMicros"] = 123
	raw := f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
	if !view.Tested || !view.SupportsTokens || probes != 1 || strings.Contains(string(raw), "costMicros") {
		t.Fatal(string(raw))
	}
	delete(in, "secret")
	in["revision"] = view.Revision
	f.request(f.admin, "POST", answerSettingsAPI+"/models", 200, in, &list)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
	if !view.Tested || view.SupportsTokens || probes != 2 {
		t.Fatal(view)
	}
	var limits struct{ Revision string }
	f.request(f.admin, "GET", answerSettingsAPI+"/limits", 200, nil, &limits)
	f.request(f.admin, "PUT", answerSettingsAPI+"/limits", 400, map[string]any{"revision": limits.Revision, "space": 0, "calls": 7, "tokens": 500}, nil)
	in["revision"] = view.Revision
	f.request(f.admin, "PUT", answerSettingsAPI, 400, in, nil)
	prior := view.Revision
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	if view.Revision != prior || view.SupportsTokens || !view.Tested {
		t.Fatal(view)
	}
}

func TestAnswerSpaceSharedQuestion(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy the first build.")
	answerPage(f, f.page(1, 0, "Deploy today"), "Deploy a second build.")
	answerPage(f, f.page(space.ID, 0, "Deploy"), "Deploy from another space.")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"usage":{"prompt_tokens":8,"completion_tokens":3},"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
	}))
	defer model.Close()
	var cfg answerSettingsView
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &cfg)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, map[string]any{"mode": "local", "endpoint": model.URL, "model": "reader", "timeoutSeconds": 5, "password": "admin secret", "revision": cfg.Revision}, &cfg)
	if cfg.Usage.Calls != 0 || cfg.Usage.Total != 0 || !cfg.SupportsTokens {
		t.Fatal(cfg)
	}
	enableFixtureAnswers(f, true)
	const path = answerSettingsAPI + "/limits"
	var d answerLimitSettings
	f.request(f.admin, "GET", path, 200, nil, &d)
	set := map[string]any{"revision": d.Revision, "space": 1, "calls": 2, "tokens": 5}
	f.request(f.admin, "PUT", path, 200, set, &d)
	f.request(f.admin, "PUT", path, 409, set, nil)
	ask := func() {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "Deploy"}, &out)
		if out.Status != "answer" {
			t.Fatal(out.Status)
		}
	}
	ask()
	ask()
	f.request(f.admin, "GET", path, 200, nil, &d)
	got := map[int64]answerLimit{}
	for _, item := range d.Spaces {
		got[item.Space] = item
	}
	var personal struct{ Spaces []answerLimit }
	f.request(f.admin, "GET", myAnswersPath, 200, nil, &personal)
	if len(personal.Spaces) != 2 {
		t.Fatal(personal)
	}
	for _, row := range personal.Spaces {
		if row.UsedCalls != got[row.Space].UsedCalls || row.UsedTokens != got[row.Space].UsedTokens || row.Reported != row.UsedCalls {
			t.Fatalf("member and space splits disagree: %+v, %+v", row, got)
		}
	}
	if got[1].UsedCalls != 1 || got[1].UsedTokens != 6 || got[space.ID].UsedCalls != 2 || got[space.ID].UsedTokens != 16 {
		t.Fatalf("unexpected split: %+v", got)
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &cfg)
	if cfg.Usage.Calls != 2 || cfg.Usage.Total != 22 {
		t.Fatal(cfg.Usage)
	}
	f.request(f.admin, "PUT", path, 200, map[string]any{"revision": d.Revision, "space": 1}, &d)
	ask()
}

func TestAnswerLimitsRequireActiveModelAndSeparateMemberGrants(t *testing.T) {
	f := setupFixture(t)
	const path = answerSettingsAPI + "/limits"
	var limits answerLimitSettings
	f.request(f.admin, "GET", path, 200, nil, &limits)
	set := func(space int, inherit bool, want int) {
		f.request(f.admin, "PUT", path, want, map[string]any{
			"space": space, "calls": 7, "inherit": inherit, "revision": limits.Revision,
		}, &limits)
	}
	set(0, false, 409)
	set(1, false, 409)
	withLocalAnswers(f, func(answerPrompt) string { return "" })
	f.request(f.admin, "GET", path, 200, nil, &limits)
	const settings = "/api/spaces/1/answers"
	toggle := func(allowed bool) {
		var view struct{ Revision string }
		f.request(f.admin, "GET", settings, 200, nil, &view)
		f.request(f.admin, "PUT", settings, 200, map[string]any{"space": 1, "allowed": allowed, "revision": view.Revision}, nil)
	}
	var report localReport
	read := func() {
		f.request(f.admin, "GET", localEndpoint+"?view=members", 200, nil, &report)
		if report.AI == nil {
			t.Fatal("missing AI report")
		}
	}
	member := func(id, want int) {
		f.request(f.admin, "PUT", memberLimitsPath, want, map[string]any{
			"user": id, "mode": "limit", "calls": 3, "revision": report.AI.Revision,
		}, nil)
	}
	read()
	member(0, 200)
	read()
	toggle(false)
	// A previously opened editor cannot bypass the space switch.
	member(0, 409)
	member(1, 409)
	// Workspace caps are independent of the space's grant.
	set(0, false, 200)
	set(1, false, 200)
	read()
	member(0, 409)
	member(1, 409)
	if report.AI.Enabled || report.AI.Default.Calls != 3 || report.AI.Space.Calls != 7 || report.AI.Space.Inherited {
		t.Fatal("changing workspace caps must not enable the space or reset member quotas")
	}
	toggle(true)
	read()
	member(0, 200)
	read()
	member(1, 200)
	read()
	var cfg answerSettingsView
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &cfg)
	f.request(f.admin, "PUT", answerSettingsAPI, 200, map[string]any{
		"mode": "off", "password": "admin secret", "revision": cfg.Revision,
	}, nil)
	set(0, false, 409)
	set(1, true, 409)
	member(0, 409)
	member(1, 409)
	f.request(f.admin, "GET", path, 200, nil, &limits)
	if limits.Calls != 7 || len(limits.Spaces) != 1 || limits.Spaces[0].Inherited {
		t.Fatal("disabled AI must keep the saved defaults and overrides")
	}
}
