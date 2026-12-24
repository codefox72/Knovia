package knovia

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAnswerWorkspaceDailyLimits(t *testing.T) {
	for _, mode := range []string{"local", "external"} {
		t.Run(mode, func(t *testing.T) {
			f := setupFixture(t)
			other := permissionScenarioSpace(f, "view")
			answerPage(f, f.page(1, 0, "Deploy"), "Deploy at noon.")
			answerPage(f, f.page(other.ID, 0, "Deploy"), "Deploy the next build.")
			var missing atomic.Bool
			var calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var prompt answerPrompt
				decodeSpacePrompt(t, r, &prompt)
				if prompt.Sources[0].Title != "Connection test" {
					calls.Add(1)
				}
				if missing.Load() {
					externalReply(w)
					return
				}
				fmt.Fprint(w, `{"usage":{"prompt_tokens":8,"completion_tokens":3},"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
			}))
			defer model.Close()
			var view answerSettingsView
			f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
			in := map[string]any{"mode": mode, "endpoint": model.URL, "model": "reader", "timeoutSeconds": 5,
				"password": "admin secret", "dailyCalls": 4, "dailyTokens": 20}
			save := func() {
				t.Helper()
				in["revision"] = view.Revision
				f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
			}
			save()
			if !view.SupportsTokens || view.DailyTokens != 20 || view.DailyCalls != 4 || view.Usage.Calls != 0 {
				t.Fatal(view)
			}
			policy := func(id int64) externalPreview {
				var p externalPreview
				f.request(f.admin, "GET", fmt.Sprintf("%s?space=%d", externalURL, id), 200, nil, &p)
				return p
			}
			if mode == "local" {
				enableFixtureAnswers(f, true)
			} else {
				for _, id := range []int64{0, 1, other.ID} {
					f.request(f.admin, "PUT", externalURL, 200, map[string]any{"space": id, "allowed": true, "revision": policy(id).Revision}, nil)
				}
			}
			ask := func(id int64, want string) {
				t.Helper()
				body := map[string]any{"user": 1, "space": id, "question": "Deploy"}
				if mode == "external" {
					body["disclosure"] = policy(id).Disclosure
				}
				var out answerOutput
				f.request(f.admin, "POST", askEndpoint, 200, body, &out)
				if out.Status != want {
					t.Fatalf("space %d: got %q want %q", id, out.Status, want)
				}
			}
			ask(1, "answer")
			ask(other.ID, "answer") // Total 22, the last call may exceed the limit.
			ask(1, "budget")
			f.assertOperationRows("answer_space_usage WHERE calls=1 AND tokens=11", 2)
			f.assertOperationRows("answer_member_usage WHERE calls=1 AND tokens=11", 2)
			if err := f.app.Close(); err != nil {
				t.Fatal(err)
			}
			f.start()
			ask(other.ID, "budget")
			f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
			if view.DailyTokens != 20 || view.Usage.Total != 22 || view.Usage.Calls != 2 || calls.Load() != 2 {
				t.Fatal(view, calls.Load())
			}
			probe := func(supports bool) {
				t.Helper()
				in["revision"] = view.Revision
				var check answerProbe
				f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, &check)
				if !check.Active || check.SupportsTokens != supports {
					t.Fatal(check)
				}
			}
			missing.Store(true)
			probe(false)
			in["dailyTokens"] = 50
			f.request(f.admin, "PUT", answerSettingsAPI, 400, in, nil)
			delete(in, "dailyTokens")
			save()
			if view.SupportsTokens || view.DailyTokens != 20 {
				t.Fatal("lost paused limit", view)
			}
			// Saving through the unified form migrates the wire mode. A hidden
			// limit and existing space approvals must survive that migration.
			in["mode"] = "service"
			in["trusted"] = mode == "local"
			save()
			if view.DailyTokens != 20 || view.SupportsTokens || view.Trusted != (mode == "local") {
				t.Fatal("legacy settings changed after migration", view)
			}
			ask(1, "answer")
			missing.Store(false)
			probe(true)
			ask(other.ID, "budget")
			in["dailyTokens"] = 0
			save()
			ask(1, "answer")
			ask(1, "budget") // The call cap still applies.
			f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
			if view.DailyTokens != 0 || view.Usage.Calls != 4 || view.Usage.Reported != 3 || view.Usage.Total != 33 || calls.Load() != 4 {
				t.Fatal(view, calls.Load())
			}
			if _, err := f.app.db.Exec("UPDATE answer_token_usage SET day='2000-01-01'; UPDATE external_answer_usage SET day='2000-01-01'"); err != nil {
				t.Fatal(err)
			}
			ask(other.ID, "answer")
		})
	}
}

func TestAnswerWorkspaceLimitsConfiguration(t *testing.T) {
	const maxTokens = 1<<53 - 1
	for _, tokens := range []int64{-1, 0, maxTokens, maxTokens + 1} {
		valid := tokens >= 0 && tokens <= maxTokens
		opts := Options{LocalAnswers: &LocalAnswersConfig{Endpoint: "http://127.0.0.1:9000/v1/chat/completions", Model: "reader", DailyTokens: tokens}}
		model, err := configureAnswers(opts)
		if (err == nil) != valid || valid && model.dailyTokens != tokens {
			t.Fatalf("local limit %d: %v", tokens, err)
		}
		cfg := ExternalAnswersConfig{Key: "reader", Name: "test", Host: "example.com", Model: "reader", DailyTokens: tokens, TimeoutSeconds: 2}
		model, err = buildExternalAnswers(cfg, "https://example.com/v1/chat/completions", externalToken, nil)
		if (err == nil) != valid || valid && model.dailyTokens != tokens {
			t.Fatalf("external limit %d: %v", tokens, err)
		}
	}
}
