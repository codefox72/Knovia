package knovia

import (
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

const askEndpoint = "/api/search/ask"

type answerOutput struct {
	Status             string
	Citations, Related []struct {
		ID, Space, Revision                                   int64
		Title, Version, Quote, Block, Verification, Reference string
		Expired                                               bool
		Attachment                                            *documentSearchAttachment
		Match                                                 *documentSearchMatch
	}
}

type answerPrompt struct {
	Question string
	Sources  []struct {
		ID          int
		Title, Text string
	}
}

func withLocalAnswers(f *fixture, reply func(answerPrompt) string) {
	f.t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var envelope struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		var prompt answerPrompt
		if r.Method != "POST" || r.RequestURI != "/v1/chat/completions" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Model != "reader" || len(envelope.Messages) != 2 || envelope.Messages[0].Role != "system" || envelope.Messages[1].Role != "user" || json.Unmarshal([]byte(envelope.Messages[1].Content), &prompt) != nil {
			f.t.Error("inference request must be a credential-free local JSON chat request")
			w.WriteHeader(400)
			return
		}
		content := reply(prompt)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, content)
	}))
	f.t.Cleanup(model.Close)
	if err := f.app.Close(); err != nil {
		f.t.Fatal(err)
	}
	var opts Options
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"LocalAnswers":{"endpoint":"%s/v1/chat/completions","model":"reader","timeout_seconds":1}}`, model.URL)), &opts); err != nil {
		f.t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, opts)
	if err != nil {
		f.t.Fatal(err)
	}
	f.app = app
	enableFixtureAnswers(f, true)
}

func answerPage(f *fixture, p Page, text string) Page {
	f.t.Helper()
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, Epoch: p.Epoch, HTML: "<p>" + text + "</p>", Body: text}, &p)
	return p
}

func TestLocalAnswersOffAndLocalOnly(t *testing.T) {
	f := setupFixture(t)
	if raw := f.request(f.admin, "GET", "/api/session", 200, nil, nil); strings.Contains(string(raw), "localAnswers") {
		t.Fatal("advertised while disabled")
	}
	f.request(f.admin, "POST", askEndpoint, 404, map[string]any{"question": "anything", "user": 1}, nil)
	for _, endpoint := range []string{"http://example.test:9000", "http://localhost:9000", "http://192.0.2.1:9000", "http://127.0.0.1", "http://u:p@127.0.0.1:9000", "http://127.0.0.1:9000/?key=secret", "file:///model", "http://[::1]:0"} {
		var opts Options
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"LocalAnswers":{"endpoint":%q,"model":"test"}}`, endpoint)), &opts); err != nil {
			t.Fatal(err)
		}
		app, err := OpenWithOptions(filepath.Join(t.TempDir(), "db"), nil, opts)
		if err == nil {
			app.Close()
			t.Errorf("accepted endpoint %s", endpoint)
		}
	}
}

func TestLocalAnswersScopesCurrentTextAndSession(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	root := f.page(space.ID, 0, "文件夹")
	page := answerPage(f, f.page(space.ID, root.ID, "回滚清单"), "回滚旧版编号")
	const quote = "回滚前要确认备份完成，并在值班记录登记编号。"
	page = answerPage(f, page, quote)
	answerPage(f, f.page(1, 0, page.Title), "回滚另一个空间")
	answerPage(f, f.page(space.ID, 0, page.Title), "回滚其他目录")
	hidden := answerPage(f, f.page(space.ID, root.ID, page.Title), "回滚保密")
	setPermissionRows(f, hidden, "none")
	archived := answerPage(f, f.page(space.ID, root.ID, page.Title), "回滚归档")
	archivePages(f, archived, false, false, 1)
	withLocalAnswers(f, func(p answerPrompt) string {
		if p.Question != "回滚前要确认什么" || len(p.Sources) != 1 || p.Sources[0].ID != 1 || p.Sources[0].Text != quote || p.Sources[0].Title != page.Title {
			t.Errorf("unauthorized or stale context: %+v", p)
		}
		return `{"status":"answer","ids":[1]}`
	})
	var session struct{ LocalAnswers bool }
	f.request(reader.client, "GET", "/api/session", 200, nil, &session)
	if !session.LocalAnswers {
		t.Fatal("local answers missing in authenticated session")
	}
	var out answerOutput
	in := map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID, "question": "回滚前要确认什么"}
	f.request(reader.client, "POST", askEndpoint, 200, in, &out)
	if out.Status != "answer" || len(out.Citations) != 1 {
		t.Fatalf("missing answer %+v", out)
	}
	c := out.Citations[0]
	if c.ID != page.ID || c.Space != space.ID || c.Title != page.Title || c.Revision != page.Revision || !documentVersion.MatchString(c.Version) || !blockID.MatchString(c.Block) || c.Quote != quote || c.Expired || c.Verification != "off" {
		t.Fatalf("unlocatable citation %+v", c)
	}
	f.request(browser(t), "POST", askEndpoint, 401, in, nil)
	f.request(f.admin, "POST", askEndpoint, 404, in, nil)
	f.request(reader.client, "POST", askEndpoint, 404, in, nil, http.Header{"X-Knovia-Workspace": {"knovia.1."}})
	for _, question := range []string{"   ", strings.Repeat("界", 513)} {
		in["question"] = question
		f.request(reader.client, "POST", askEndpoint, 400, in, nil)
	}
	in["question"] = "absentterm"
	out = answerOutput{}
	f.request(reader.client, "POST", askEndpoint, 200, in, &out)
	if out.Status != "unknown" || len(out.Citations)+len(out.Related) != 0 {
		t.Fatal(out)
	}
}

func TestLocalAnswersModelChoicesAndFailure(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Policy A"), "Deploy requires review.")
	space := permissionScenarioSpace(f, "none")
	answerPage(f, f.page(space.ID, 0, "Policy B"), "Deploy skips review.")
	replies := make(chan string, 1)
	withLocalAnswers(f, func(p answerPrompt) string {
		if len(p.Sources) != 2 {
			t.Errorf("expected both permitted spaces, got %+v", p)
		}
		reply := <-replies
		if reply == "timeout" {
			time.Sleep(1200 * time.Millisecond)
		}
		return reply
	})
	for _, tc := range []struct {
		content, status string
		citations       int
	}{
		{`{"status":"conflict","ids":[2,1]}`, "conflict", 2},
		{`{"status":"unknown","ids":[]}`, "unknown", 0},
		{`{"status":"answer","ids":[1,3]}`, "unavailable", 0},
		{`{"status":"answer","ids":[]}`, "unavailable", 0},
		{`{"status":"answer","ids":[1],"text":"untrusted"}`, "unavailable", 0},
		{`{"status":"conflict","ids":[1,1]}`, "unavailable", 0},
		{`{"status":"answer","ids":[1]} {}`, "unavailable", 0},
		{`{"status":"answer","ids":[999],"ids":[1]}`, "unavailable", 0},
		{strings.Repeat("untrusted", 3000), "unavailable", 0},
		{"timeout", "timeout", 0},
	} {
		replies <- tc.content
		var out answerOutput
		data := f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "How do we deploy?"}, &out)
		if strings.Contains(string(data), "untrusted") || out.Status != tc.status || len(out.Citations) != tc.citations || len(out.Citations)+len(out.Related) != 2 {
			t.Fatalf("expected %s, got %s", tc.status, data)
		}
		if tc.citations > 0 && out.Citations[0].Space == out.Citations[1].Space {
			t.Fatalf("missing conflicting evidence %s", data)
		}
	}
}

func TestLocalAnswersRecheckAllEvidence(t *testing.T) {
	for _, change := range []string{"session", "member", "page", "version", "expiry"} {
		t.Run(change, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "view")
			reader := addPermissionAccount(f, "viewer", space.ID)
			p := answerPage(f, f.page(space.ID, 0, "Private policy"), "Deploy with approval.")
			if change == "expiry" {
				f.handoverPlan(p, 1)
				f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": p.Revision}, nil)
			}
			answerPage(f, f.page(space.ID, 0, "Other policy"), "Deploy at noon.")
			ready, done := make(chan struct{}, 1), make(chan struct{})
			withLocalAnswers(f, func(prompt answerPrompt) string {
				if len(prompt.Sources) != 2 {
					t.Errorf("unexpected context %+v", prompt)
				}
				ready <- struct{}{}
				<-done
				if prompt.Sources[0].Title == "Private policy" {
					return `{"status":"answer","ids":[2]}`
				}
				return `{"status":"answer","ids":[1]}`
			})
			go func() {
				defer close(done)
				select {
				case <-ready:
				case <-time.After(2 * time.Second):
					return
				}
				switch change {
				case "session":
					f.request(reader.client, "POST", "/api/logout", 200, nil, nil)
				case "member":
					if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE user_id=?", reader.id); err != nil {
						t.Error(err)
					}
				case "page":
					setPermissionRows(f, p, "none")
				case "version":
					answerPage(f, p, "Correction")
				case "expiry":
					if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1"); err != nil {
						t.Error(err)
					}
				}
			}()
			var out answerOutput
			code := 200
			if change == "session" {
				code = 401
			}
			data := f.request(reader.client, "POST", askEndpoint, code, map[string]any{"user": reader.id, "question": "deploy"}, &out)
			if code == 200 && out.Status != "stale" || len(out.Related)+len(out.Citations) != 0 || strings.Contains(string(data), "policy") {
				t.Fatalf("released changed evidence %s", data)
			}
		})
	}
}

func TestLocalAnswersVerificationAndExpiryOptIn(t *testing.T) {
	f := setupFixture(t)
	p := answerPage(f, f.page(1, 0, "Approved"), "Deploy with approval.")
	f.handoverPlan(p, 1)
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": p.Revision}, nil)
	answerPage(f, f.page(1, 0, "Other"), "Deploy now.")
	withLocalAnswers(f, func(prompt answerPrompt) string {
		return `{"status":"answer","ids":[1]}`
	})
	ask := func(include bool) answerOutput {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "deploy", "includeExpired": include}, &out)
		if out.Status != "answer" || len(out.Citations) != 1 {
			t.Fatalf("no answer: %+v", out)
		}
		return out
	}
	if out := ask(false); out.Citations[0].ID != p.ID || out.Citations[0].Verification != "valid" {
		t.Fatal(out)
	}
	if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	if out := ask(false); out.Citations[0].ID == p.ID || len(out.Related) != 0 {
		t.Fatal(out)
	}
	if out := ask(true); len(out.Related) != 1 || !out.Related[0].Expired || out.Related[0].ID != p.ID {
		t.Fatal(out)
	}
}

func TestLocalAnswersFileLocationAndDownload(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	owner := f.page(space.ID, 0, "Owner")
	p := f.page(space.ID, 0, "Policy")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "policy.txt", []byte("Intro\n\nDeploy to staging.")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, &p)
	awaitTextIndex(f, 1)
	var requests atomic.Int32
	withLocalAnswers(f, func(prompt answerPrompt) string {
		if len(prompt.Sources) != 1 || prompt.Sources[0].Text != "Deploy to staging." {
			t.Errorf("wrong file context %+v", prompt)
		}
		if requests.Add(1) == 2 {
			if _, err := f.app.db.Exec("UPDATE attachment_text_settings SET enabled=0"); err != nil {
				t.Error(err)
			}
		}
		return `{"status":"answer","ids":[1]}`
	})
	ask := func() answerOutput {
		var out answerOutput
		f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "deploy"}, &out)
		return out
	}
	out := ask()
	if out.Status != "answer" || len(out.Citations) != 1 {
		t.Fatal(out)
	}
	c := out.Citations[0]
	if c.ID != p.ID || c.Attachment == nil || c.Attachment.ID != file["id"] || c.Match == nil || c.Match.Line != 3 || c.Match.Source != "attachmentContent" || c.Quote != "Deploy to staging." {
		t.Fatal(c)
	}
	// Excluding a previously cited file must remove its evidence before
	// another question can send those passages to the configured model.
	endpoint := fmt.Sprintf("/api/spaces/%d/attachment-index", space.ID)
	setRules := func(rules string) {
		t.Helper()
		var policy textStatus
		f.request(f.admin, "GET", endpoint, 200, nil, &policy)
		f.request(f.admin, "POST", endpoint, 200, map[string]any{"action": "space-exclude", "spaceId": space.ID, "spaceRevision": policy.SpaceRevision, "revision": policy.Revision, "userId": 1, "exclusions": rules}, nil)
	}
	setRules("*.txt")
	if out := ask(); out.Status != "unknown" || len(out.Related)+len(out.Citations) > 0 || requests.Load() != 1 {
		t.Fatal(out)
	}
	setRules("")
	awaitTextIndex(f, 1)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "仅评论", "abilities": []string{"comment"}}, nil)
	for _, page := range []Page{p, owner} {
		setPermissionRows(f, page, "none", pageGrant{User: reader.id, Role: "set:1"})
		if out := ask(); out.Status != "unknown" || len(out.Related)+len(out.Citations) > 0 {
			t.Fatal(out)
		}
		setPermissionRows(f, page, "view")
	}
	if out := ask(); out.Status != "stale" || len(out.Related)+len(out.Citations) > 0 {
		t.Fatal(out)
	}
}

func TestLocalAnswersNoDuplicateHeadingsOrRelated(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Rollback")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<h2>Rollback</h2><p>Rollback requires a backup.</p><p>Rollback needs permission.</p>", Body: "Rollback requires a backup. Rollback needs permission."}, &p)
	withLocalAnswers(f, func(prompt answerPrompt) string {
		if len(prompt.Sources) != 2 || prompt.Sources[0].Text != "Rollback requires a backup." || prompt.Sources[1].Text != "Rollback needs permission." {
			t.Errorf("heading displaced evidence: %+v", prompt)
		}
		return `{"status":"answer","ids":[1]}`
	})
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "rollback"}, &out)
	if len(out.Related) != 0 || len(out.Citations) != 1 || out.Citations[0].Quote != "Rollback requires a backup." {
		t.Fatal(out)
	}
}

func TestLocalAnswersContextBoundAfterPermissions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "member", space.ID)
	denied := f.page(space.ID, 0, "Restricted")
	setPermissionRows(f, denied, "none")
	first := answerPage(f, f.page(space.ID, 0, "Verified"), "Rollback requires a backup.")
	f.handoverPlan(first, 1)
	f.request(f.admin, "PUT", first.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": first.Revision}, nil)
	for i := 0; i < 14; i++ {
		answerPage(f, f.page(space.ID, 0, "Visible"), strings.Repeat("中", 600)+" rollback.")
	}
	for i := 0; i < 25; i++ {
		answerPage(f, f.page(space.ID, denied.ID, "Rollback"), "Never visible rollback")
	}
	withLocalAnswers(f, func(prompt answerPrompt) string {
		if len(prompt.Sources) != 12 || prompt.Sources[0].Title != "Verified" {
			t.Errorf("wrong priority/window: %+v", prompt)
		}
		for _, src := range prompt.Sources {
			if len([]rune(src.Text)) > 480 || strings.Contains(src.Text, "Never visible") {
				t.Errorf("unexpected excerpt: %+v", src)
			}
		}
		return `{"status":"answer","ids":[1]}`
	})
	var out answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "rollback"}, &out)
	if len(out.Related) != 11 || len(out.Citations) != 1 || out.Citations[0].ID != first.ID {
		t.Fatal(out)
	}
}

func TestLocalAnswersRedirectAndThrottle(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Rollback"), "Rollback requires a backup.")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer model.Close()
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, Options{LocalAnswers: &LocalAnswersConfig{Endpoint: model.URL, Model: "demo"}})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	enableFixtureAnswers(f, true)
	var out answerOutput
	in := map[string]any{"user": 1, "question": "rollback"}
	f.request(f.admin, "POST", askEndpoint, 200, in, &out)
	if out.Status != "unavailable" || len(out.Related) != 1 || len(out.Citations) != 0 {
		t.Fatal(out)
	}
	in["question"] = "missingterm"
	for i := 1; i < 12; i++ {
		f.request(f.admin, "POST", askEndpoint, 200, in, nil)
	}
	f.request(f.admin, "POST", askEndpoint, 429, in, nil)
	var hits []documentSearchHit
	f.request(f.admin, "GET", "/api/search?q=rollback", 200, nil, &hits)
	if len(hits) != 1 {
		t.Fatal("throttled keyword search")
	}
}

func waitAnswerReferences(f *fixture, id string, count int) {
	f.t.Helper()
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var refs int
		if err := f.app.db.QueryRow("SELECT count(*) FROM current_attachment_text WHERE file_id=?", id).Scan(&refs); err != nil {
			f.t.Fatal(err)
		}
		if refs == count {
			return
		}
		if time.Now().After(until) {
			f.t.Fatalf("expected %d current references, got %d", count, refs)
		}
	}
}

func TestLocalAnswersRecheckAttachmentCitation(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	owner := f.page(space.ID, 0, "Owner")
	root := f.page(space.ID, 0, "Folder")
	p := f.page(space.ID, root.ID, "Original")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "stock.txt", []byte("Inventory check required.")), &file)
	for _, page := range []Page{owner, p} {
		f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, nil)
	}
	awaitTextIndex(f, 1)
	waitAnswerReferences(f, file["id"], 2)
	withLocalAnswers(f, func(prompt answerPrompt) string { return `{"status":"answer","ids":[1]}` })
	in := map[string]any{"user": reader.id, "question": "inventory", "space": space.ID, "directory": root.ID}
	var out answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, in, &out)
	if len(out.Citations) != 1 || out.Citations[0].ID != p.ID {
		t.Fatal(out)
	}
	c := out.Citations[0]
	delete(in, "question")
	in["version"], in["page"], in["file"], in["reference"] = c.Version, c.ID, c.Attachment.ID, c.Reference
	endpoint := askEndpoint + "/attachment"
	var check struct{ Current bool }
	f.request(reader.client, "POST", endpoint, 200, in, &check)
	if !check.Current {
		t.Fatal("valid citation was refused")
	}
	for k, v := range map[string]any{"page": owner.ID, "version": strings.Repeat("a", 64), "directory": 0, "includeExpired": true, "space": 1, "reference": strings.Repeat("f", 64)} {
		saved := in[k]
		in[k] = v
		f.request(reader.client, "POST", endpoint, 404, in, nil)
		in[k] = saved
	}
	f.handoverPlan(p, 1)
	f.request(reader.client, "POST", endpoint, 404, in, nil)
	in = map[string]any{"user": reader.id, "question": "inventory", "space": space.ID, "directory": root.ID}
	f.request(reader.client, "POST", askEndpoint, 200, in, &out)
	in = map[string]any{"user": reader.id, "space": space.ID, "directory": root.ID, "page": p.ID, "version": c.Version, "file": file["id"], "reference": out.Citations[0].Reference}
	f.request(reader.client, "POST", endpoint, 200, in, nil)
	setPermissionRows(f, p, "none")
	f.request(reader.client, "POST", endpoint, 404, in, nil)
	f.request(reader.client, "GET", file["url"]+"?currentText=1", 200, nil, nil)
}

func TestLocalAnswersRepeatedFileCannotDisplaceConflict(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "viewer", space.ID)
	policy := answerPage(f, f.page(space.ID, 0, "Policy"), "库存无需清点。")
	owner := f.page(space.ID, 0, "Owner")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "库存.txt", []byte("库存必须清点。")), &file)
	var best Page
	for i := 0; i < 27; i++ {
		p := f.page(space.ID, 0, "Reference")
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, &p)
		if i == 0 {
			best = p
			f.handoverPlan(p, 1)
			f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": p.Revision}, nil)
		}
		if i == 26 {
			setPermissionRows(f, p, "none")
		}
	}
	awaitTextIndex(f, 1)
	waitAnswerReferences(f, file["id"], 27)
	withLocalAnswers(f, func(prompt answerPrompt) string {
		if len(prompt.Sources) != 2 || prompt.Sources[0].Text != "库存必须清点。" || prompt.Sources[1].Text != "库存无需清点。" {
			t.Errorf("lost conflicting evidence: %+v", prompt)
		}
		return `{"status":"conflict","ids":[1,2]}`
	})
	var out answerOutput
	f.request(reader.client, "POST", askEndpoint, 200, map[string]any{"user": reader.id, "space": space.ID, "question": "库存"}, &out)
	if out.Status != "conflict" || len(out.Citations) != 2 || out.Citations[0].ID != best.ID || out.Citations[1].ID != policy.ID {
		t.Fatal(out)
	}
}
