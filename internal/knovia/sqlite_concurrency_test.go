package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func workspaceRequest(f *fixture, client *http.Client, method, path string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, "http://knovia.test"+path, body)
	for _, cookie := range client.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	return req
}

func workspaceStatus(f *fixture, client *http.Client, method, path string, body any) int {
	content, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, workspaceRequest(f, client, method, path, bytes.NewReader(content)))
	return w.Code
}

type pausedResponse struct {
	*httptest.ResponseRecorder
	once  sync.Once
	pause func()
}

func (w *pausedResponse) Write(p []byte) (int, error) {
	w.once.Do(w.pause)
	return w.ResponseRecorder.Write(p)
}

type pausedReader struct {
	io.Reader
	once  sync.Once
	pause func()
}

func (r *pausedReader) Read(p []byte) (int, error) { r.once.Do(r.pause); return r.Reader.Read(p) }

func TestSlowClientDoesNotBlockSave(t *testing.T) {
	for _, scenario := range []string{"permissions request", "review response", "conflict response", "zip download"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "Slow")
			other := f.page(1, 0, "Independent")
			waiting, resume := make(chan struct{}), make(chan struct{})
			pause := func() { close(waiting); <-resume }
			var w http.ResponseWriter = httptest.NewRecorder()
			var req *http.Request
			switch scenario {
			case "permissions request":
				req = workspaceRequest(f, f.admin, "PUT", p.api()+"/permissions", &pausedReader{Reader: strings.NewReader(`{"defaultRole":"inherit"}`), pause: pause})
			case "review response":
				req = workspaceRequest(f, f.admin, "GET", p.api()+"/review/settings", nil)
			case "conflict response":
				req = workspaceRequest(f, f.admin, "PUT", p.api(), strings.NewReader(`{"revision":-1}`))
			case "zip download":
				req = workspaceRequest(f, f.admin, "GET", p.api()+"/export?zip=1", nil)
			}
			if scenario != "permissions request" {
				w = &pausedResponse{ResponseRecorder: httptest.NewRecorder(), pause: pause}
			}
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req) }()
			defer func() { close(resume); <-done }()
			select {
			case <-waiting:
			case <-time.After(4 * time.Second):
				t.Fatal("request did not reach network I/O")
			}
			result := make(chan int, 1)
			go func() {
				if scenario == "zip download" || scenario == "conflict response" {
					result <- workspaceStatus(f, f.admin, "PUT", other.api()+"/permissions", map[string]any{"defaultRole": "inherit"})
					return
				}
				result <- workspaceStatus(f, f.admin, "PUT", other.api(), saveInput{Title: "saved", Body: "saved"})
			}()
			select {
			case code := <-result:
				if code != 200 {
					t.Fatal(code)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("unrelated operation is waiting on a slow client")
			}
		})
	}
}

func TestConcurrentWorkspaceOperations(t *testing.T) {
	const users, rounds = 16, 6
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	shared := f.page(space.ID, 0, "Shared")
	members := make([]permissionAccount, users)
	pages := make([]Page, users)
	for i := range users {
		members[i] = addPermissionAccount(f, fmt.Sprintf("user%d", i), space.ID)
		pages[i] = f.page(space.ID, 0, fmt.Sprintf("Page%d", i))
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	saveLatency := make([]time.Duration, users*rounds)
	before := f.app.db.Stats()
	for i := range users {
		wg.Go(func() {
			<-start
			call := func(method, path string, body any) {
				if code := workspaceStatus(f, members[i].client, method, path, body); code != 200 {
					t.Errorf("%s %s: %d", method, path, code)
				}
			}
			for j := range rounds {
				note := fmt.Sprintf("note-%d-%d", i, j)
				now := time.Now()
				call("PUT", pages[i].api(), saveInput{Revision: int64(j), Title: pages[i].Title, HTML: "<p>" + note + "</p>", Body: note})
				saveLatency[i*rounds+j] = time.Since(now)
				call("POST", shared.api()+"/presence", cursorInput{Anchor: fmt.Sprint(i)})
				call("PATCH", shared.api()+"/tags", map[string]string{"name": note})
				call("POST", shared.api()+"/comments", Comment{Body: note})
				call("GET", fmt.Sprintf("/api/search?q=note&space=%d", space.ID), nil)
				call("GET", shared.api()+"/share-status", nil)
			}
		})
	}
	close(start)
	wg.Wait()
	after := f.app.db.Stats()
	slices.Sort(saveLatency)
	t.Logf("576 requests, save p95=%v p99=%v writer waits=%d wait=%s", saveLatency[len(saveLatency)*95/100], saveLatency[len(saveLatency)*99/100], after.WaitCount-before.WaitCount, after.WaitDuration-before.WaitDuration)
	var comments, published int
	var tags string
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM comments WHERE page_id=?),tags,(SELECT count(*) FROM pages WHERE revision=?) FROM pages WHERE id=?", shared.ID, rounds, shared.ID).Scan(&comments, &tags, &published); err != nil {
		t.Fatal(err)
	}
	if comments != users*rounds || len(pageTags(tags)) != users*rounds || published != users {
		t.Fatalf("comments=%d tags=%d saved pages=%d", comments, len(pageTags(tags)), published)
	}
}

func TestCommentUsesCurrentPermissions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	member := addPermissionAccount(f, "comment-editor", space.ID)
	p := f.page(space.ID, 0, "Comments")
	var comments []Comment
	f.request(f.admin, "POST", p.api()+"/comments", 200, Comment{Body: "their comment"}, &comments)
	id := comments[0].ID
	f.request(member.client, "POST", p.api()+"/comments", 200, Comment{Body: "my comment"}, &comments)
	own := comments[1].ID
	waiting, resume := make(chan struct{}), make(chan struct{})
	r := workspaceRequest(f, member.client, "POST", p.api()+"/comments", &pausedReader{Reader: strings.NewReader(fmt.Sprintf(`{"ID":%d,"Resolved":true}`, id)), pause: func() { close(waiting); <-resume }})
	done := make(chan int, 1)
	go func() { w := httptest.NewRecorder(); f.app.ServeHTTP(w, r); done <- w.Code }()
	<-waiting
	setPermissionRows(f, p, "view")
	close(resume)
	if code := <-done; code != 404 {
		t.Fatalf("stale editor resolved another user's comment: %d", code)
	}
	f.request(member.client, "POST", p.api()+"/comments", 200, Comment{ID: own, Resolved: true}, &comments)
	if comments[0].Resolved || !comments[1].Resolved {
		t.Fatal("unexpected resolution")
	}
}
