package knovia

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const answerHistoryURL = askEndpoint + "/history"

type historyListing struct {
	Enabled bool
	Items   []struct{ ID, Created int64 }
	Next    int64
}

func listAnswers(f *fixture, client *http.Client, query string) historyListing {
	f.t.Helper()
	var listing historyListing
	data := f.request(client, "GET", answerHistoryURL+query, 200, nil, &listing)
	if listing.Items == nil || bytes.Contains(data, []byte("question")) || bytes.Contains(data, []byte("source")) || bytes.Contains(data, []byte("quote")) {
		f.t.Fatalf("history list must contain only metadata: %s", data)
	}
	return listing
}

func saveAnswers(f *fixture, client *http.Client, user int64, enabled bool) {
	f.t.Helper()
	var result struct{ Enabled *bool }
	f.request(client, "PUT", answerHistoryURL, 200, map[string]any{"user": user, "enabled": enabled}, &result)
	if result.Enabled == nil || *result.Enabled != enabled {
		f.t.Fatal("preference not acknowledged")
	}
}

func TestAnswerHistoryPrivateOptInAndRestart(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		f.request(reader.client, method, answerHistoryURL, 404, nil, nil)
	}
	answerPage(f, f.page(space.ID, 0, "First"), "Deploy by noon.")
	answerPage(f, f.page(space.ID, 0, "Second"), "Deploy before midnight.")
	answerPage(f, f.page(space.ID, 0, "Third"), "Deploy elsewhere.")
	var calls atomic.Int32
	reply := func(p answerPrompt) string {
		calls.Add(1)
		if p.Question == "Deploy failure" {
			return "bad choice"
		}
		return `{"status":"conflict","ids":[2,1]}`
	}
	withLocalAnswers(f, reply)
	f.request(browser(t), "GET", answerHistoryURL, 401, nil, nil)
	f.request(f.admin, "PUT", answerHistoryURL, 404, map[string]any{"user": reader.id, "enabled": true}, nil)
	f.request(reader.client, "PUT", answerHistoryURL, 400, map[string]any{"user": reader.id}, nil)
	f.request(reader.client, "GET", answerHistoryURL, 404, nil, nil, http.Header{"X-Knovia-Workspace": {"knovia.1."}})
	const question = "Deploy private question"
	in := map[string]any{"user": reader.id, "space": space.ID, "question": question}
	f.request(reader.client, "POST", askEndpoint, 200, in, nil)
	if l := listAnswers(f, reader.client, ""); l.Enabled || len(l.Items) != 0 {
		t.Fatal(l)
	}
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM answer_history").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected default storage: %d %v", count, err)
	}
	saveAnswers(f, reader.client, reader.id, true)
	var original answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, in, &original)
	if original.Status != "conflict" || len(original.Related) != 1 || len(original.Citations) != 2 {
		t.Fatal(original)
	}
	in["question"] = "Deploy failure"
	f.request(reader.client, "POST", askEndpoint, 200, in, nil)
	// Restart with the same model URL. A different provider revokes the space grant.
	opts := Options{LocalAnswers: &LocalAnswersConfig{Endpoint: f.app.answers.endpoint, Model: "reader", TimeoutSeconds: 1}}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	l := listAnswers(f, reader.client, "")
	if !l.Enabled || len(l.Items) != 1 || l.Items[0].Created <= 0 || l.Items[0].ID <= 0 {
		t.Fatal(l)
	}
	path := fmt.Sprintf("%s/%d", answerHistoryURL, l.Items[0].ID)
	if l := listAnswers(f, f.admin, ""); l.Enabled || len(l.Items) != 0 {
		t.Fatal(l)
	}
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.request(f.admin, "DELETE", path, 404, nil, nil)
	f.request(f.admin, "DELETE", answerHistoryURL, 200, nil, nil)
	saveAnswers(f, reader.client, reader.id, false)
	in["question"] = "Deploy after opt-out"
	f.request(reader.client, "POST", askEndpoint, 200, in, nil)
	if l := listAnswers(f, reader.client, ""); l.Enabled || len(l.Items) != 1 {
		t.Fatal(l)
	}
	var reopened struct {
		Question string
		Scope    answerScope
		Result   answerOutput
	}
	f.request(reader.client, "GET", path, 200, nil, &reopened)
	if reopened.Question != question || reopened.Scope.Space != space.ID || reopened.Scope.User != reader.id || !reflect.DeepEqual(reopened.Result, original) || calls.Load() != 4 {
		t.Fatalf("did not reopen exact conflict without inference: %+v, calls=%d", reopened, calls.Load())
	}
	f.request(reader.client, "DELETE", path, 200, nil, nil)
	f.request(reader.client, "GET", path, 404, nil, nil)
	f.request(reader.client, "DELETE", path, 404, nil, nil)
	if l := listAnswers(f, reader.client, ""); len(l.Items) != 0 {
		t.Fatal(l)
	}
}

func TestAnswerHistoryConsentDuringInference(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Policy"), "Deploy only once.")
	withLocalAnswers(f, func(p answerPrompt) string {
		switch p.Question {
		case "Deploy opt-in":
			saveAnswers(f, f.admin, 1, true)
		case "Deploy toggle":
			saveAnswers(f, f.admin, 1, false)
			saveAnswers(f, f.admin, 1, true)
		case "Deploy clear":
			f.request(f.admin, "DELETE", answerHistoryURL, 200, nil, nil)
		case "Deploy opt-out":
			saveAnswers(f, f.admin, 1, false)
		}
		return `{"status":"answer","ids":[1]}`
	})
	for _, change := range []string{"opt-in", "toggle", "clear", "opt-out"} {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "Deploy " + change}, &out)
		if out.Status != "answer" || len(listAnswers(f, f.admin, "").Items) != 0 {
			t.Fatalf("wrong in-flight result after %s: %+v", change, out)
		}
	}
}

func TestAnswerHistoryRechecksEverySource(t *testing.T) {
	for _, change := range []string{"citation", "related", "version", "archived", "expiry", "membership", "folder", "deleted"} {
		t.Run(change, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "view")
			reader := addPermissionAccount(f, "reader", space.ID)
			root := f.page(space.ID, 0, "Folder")
			related := answerPage(f, f.page(space.ID, root.ID, "Other policy"), "Deploy tomorrow.")
			cited := answerPage(f, f.page(space.ID, root.ID, "Current policy"), "Deploy today.")
			if change == "expiry" {
				f.handoverPlan(cited, 1)
				f.request(f.admin, "PUT", cited.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": cited.Revision}, nil)
			}
			var calls atomic.Int32
			withLocalAnswers(f, func(p answerPrompt) string { calls.Add(1); return `{"status":"answer","ids":[1]}` })
			saveAnswers(f, reader.client, reader.id, true)
			scope := map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID}
			in := map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID, "question": "Deploy secret?"}
			var out answerOutput
			f.request(reader.client, "POST", askEndpoint, 200, in, &out)
			if len(out.Citations) != 1 || len(out.Related) != 1 || out.Related[0].ID != related.ID {
				t.Fatal(out)
			}
			l := listAnswers(f, reader.client, "")
			if len(l.Items) != 1 {
				t.Fatal(l)
			}
			id := l.Items[0].ID
			path := fmt.Sprintf("%s/%d", answerHistoryURL, id)
			var original struct{ Result answerOutput }
			f.request(reader.client, "GET", path, 200, nil, &original)
			if !reflect.DeepEqual(original.Result, out) {
				t.Fatal(original)
			}
			check := func(want bool) {
				var response struct{ Current *bool }
				sources := []map[string]any{{"id": cited.ID, "reference": out.Citations[0].Reference}, {"id": related.ID, "reference": out.Related[0].Reference}}
				f.request(reader.client, "POST", askEndpoint+"/current", 200, map[string]any{"scope": scope, "historyId": id, "sources": sources}, &response)
				if response.Current == nil || *response.Current != want {
					t.Fatalf("current should be %v", want)
				}
			}
			check(true)
			switch change {
			case "citation":
				setPermissionRows(f, cited, "none")
			case "related":
				setPermissionRows(f, related, "none")
			case "version":
				answerPage(f, related, "Deploy next week.")
			case "archived":
				archivePages(f, related, false, false, 1)
			case "expiry":
				if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1"); err != nil {
					t.Fatal(err)
				}
			case "membership":
				if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE user_id=?", reader.id); err != nil {
					t.Fatal(err)
				}
			case "folder":
				if _, err := f.app.db.Exec("UPDATE pages SET parent_id=NULL WHERE id=?", related.ID); err != nil {
					t.Fatal(err)
				}
			case "deleted":
				f.request(reader.client, "DELETE", path, 200, nil, nil)
			}
			check(false)
			if change != "deleted" {
				assertHiddenHistory(f, reader.client, path)
				f.request(reader.client, "DELETE", path, 200, nil, nil)
			}
			if calls.Load() != 1 {
				t.Fatal("replayed inference")
			}
		})
	}
}

func assertHiddenHistory(f *fixture, client *http.Client, path string) {
	f.t.Helper()
	var detail map[string]any
	data := f.request(client, "GET", path, 200, nil, &detail)
	if len(detail) != 3 || detail["stale"] != true || detail["id"] == nil || detail["created"] == nil {
		f.t.Fatalf("exposed stale history %s", data)
	}
	data = f.request(client, "GET", answerHistoryURL, 200, nil, nil)
	if strings.Contains(string(data), "Deploy") || strings.Contains(string(data), "policy") || strings.Contains(string(data), "secret") {
		f.t.Fatalf("exposed list %s", data)
	}
}

func TestAnswerHistoryFileAccessAndIntegrity(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	owner := f.page(space.ID, 0, "Owner")
	p := f.page(space.ID, 0, "File policy")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "policy.txt", []byte("Intro\n\nDeploy to staging.")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, &p)
	awaitTextIndex(f, 1)
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	saveAnswers(f, reader.client, reader.id, true)
	var original answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "Deploy secret"}, &original)
	l := listAnswers(f, reader.client, "")
	if len(l.Items) != 1 || len(original.Citations) != 1 || original.Citations[0].Match == nil || original.Citations[0].Match.Line != 3 {
		t.Fatal(l, original)
	}
	path := fmt.Sprintf("%s/%d", answerHistoryURL, l.Items[0].ID)
	available := func() {
		var reopened struct{ Result answerOutput }
		f.request(reader.client, "GET", path, 200, nil, &reopened)
		if !reflect.DeepEqual(original, reopened.Result) {
			t.Fatal(reopened)
		}
	}
	available()
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "Comment", "abilities": []string{"comment"}}, nil)
	for _, page := range []Page{p, owner} {
		setPermissionRows(f, page, "none", pageGrant{User: reader.id, Role: "set:1"})
		assertHiddenHistory(f, reader.client, path)
		setPermissionRows(f, page, "view")
		available()
	}
	if err := os.WriteFile(filepath.Join(f.app.uploads, file["id"]), []byte("Different attachment."), 0600); err != nil {
		t.Fatal(err)
	}
	assertHiddenHistory(f, reader.client, path)
}

func TestAnswerHistoryRetentionUnknownAndMetrics(t *testing.T) {
	f := setupFixture(t)
	withLocalAnswers(f, func(p answerPrompt) string { t.Error("no model needed"); return "" })
	saveAnswers(f, f.admin, 1, true)
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	for n := 1; n <= 51; n++ {
		// Simulate a sequence of rate windows while keeping the real ask and database paths.
		if n%10 == 0 {
			f.app.answers.rate = authLimits{sources: make(map[string]bucket)}
		}
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": fmt.Sprintf("privatequestion%d", n)}, nil)
	}
	if !strings.Contains(logs.String(), "local_answers calls=0") || strings.Contains(logs.String(), "privatequestion") {
		t.Fatal(logs.String())
	}
	for _, before := range []string{"-1", "0", "junk", "1&before=2"} {
		f.request(f.admin, "GET", answerHistoryURL+"?before="+before, 400, nil, nil)
	}
	var before string
	var seen []int64
	for n := 0; n < 5; n++ {
		l := listAnswers(f, f.admin, before)
		if len(l.Items) != 10 || (l.Next != 0) != (n < 4) {
			t.Fatal(l)
		}
		for _, item := range l.Items {
			if item.ID <= 0 || len(seen) > 0 && item.ID >= seen[len(seen)-1] {
				t.Fatal(l)
			}
			seen = append(seen, item.ID)
		}
		before = fmt.Sprintf("?before=%d", l.Next)
	}
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM answer_history WHERE user_id=1").Scan(&count); err != nil || count != 50 {
		t.Fatal(count, err)
	}
	var last struct {
		Question string
		Result   answerOutput
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s/%d", answerHistoryURL, seen[49]), 200, nil, &last)
	if last.Question != "privatequestion2" || last.Result.Status != "unknown" {
		t.Fatal(last)
	}
	f.request(f.admin, "DELETE", answerHistoryURL, 200, nil, nil)
	if l := listAnswers(f, f.admin, ""); !l.Enabled || len(l.Items) != 0 {
		t.Fatal(l)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM answer_history").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestAnswerHistoryUnknownScopeRevoked(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	root := f.page(space.ID, 0, "Folder")
	withLocalAnswers(f, func(p answerPrompt) string { t.Error("no model needed"); return "" })
	saveAnswers(f, reader.client, reader.id, true)
	in := map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID, "question": "No matching passages"}
	f.request(reader.client, "POST", askEndpoint, 200, in, nil)
	l := listAnswers(f, reader.client, "")
	if len(l.Items) != 1 {
		t.Fatal(l)
	}
	path := fmt.Sprintf("%s/%d", answerHistoryURL, l.Items[0].ID)
	var original struct{ Result answerOutput }
	f.request(reader.client, "GET", path, 200, nil, &original)
	if original.Result.Status != "unknown" {
		t.Fatal(original)
	}
	setPermissionRows(f, root, "none")
	assertHiddenHistory(f, reader.client, path)
}

func TestAnswerHistoryLiveChecksUseOriginalDependencies(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	related := answerPage(f, f.page(space.ID, 0, "Other"), "Deploy later.")
	cited := answerPage(f, f.page(space.ID, 0, "Policy"), "Deploy first.")
	withLocalAnswers(f, func(p answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	saveAnswers(f, reader.client, reader.id, true)
	var out answerOutput
	in := map[string]any{"user": reader.id, "space": space.ID, "question": "Deploy"}
	f.request(reader.client, "POST", askEndpoint, 200, in, &out)
	l := listAnswers(f, reader.client, "")
	if len(l.Items) != 1 || len(out.Related) != 1 || len(out.Citations) != 1 || out.Citations[0].ID != cited.ID {
		t.Fatal(l, out)
	}
	check := map[string]any{
		"scope":     map[string]any{"user": reader.id, "space": space.ID},
		"historyId": l.Items[0].ID,
		"sources":   []map[string]any{{"id": cited.ID, "reference": out.Citations[0].Reference}},
	}
	setPermissionRows(f, related, "none")
	var result struct{ Current *bool }
	f.request(reader.client, "POST", askEndpoint+"/current", 200, check, &result)
	if result.Current == nil || *result.Current {
		t.Fatal("missing dependency allowed a revoked result to stay open")
	}
}
