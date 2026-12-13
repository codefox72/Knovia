package knovia

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func TestDatabaseFailurePreservesSession(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "GET", "/api/account/preferences", 200, nil, nil)
	f.request(browser(t), "GET", "/api/account/preferences", 401, nil, nil)
	if _, err := f.app.db.Exec("ALTER TABLE sessions RENAME TO unavailable_sessions"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", "/api/account/preferences", 500, nil, nil)
	if _, err := f.app.db.Exec("ALTER TABLE unavailable_sessions RENAME TO sessions"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", "/api/account/preferences", 200, nil, nil)
}

func TestDatabaseFailureBusyAndCancellation(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Queued")
	external, err := sql.Open("sqlite", filepath.Join(f.dir, "knovia.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer external.Close()
	tx, err := external.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE pages SET sort=sort WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.app.db.Exec("PRAGMA busy_timeout(10)"); err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	f.request(f.admin, "POST", p.api()+"/comments", 503, Comment{Body: "must not duplicate"}, &body)
	if body["code"] != "database_busy" {
		t.Fatal(body)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", "/api/account/preferences", 200, nil, nil)

	writer, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCount := f.app.db.Stats().WaitCount
	done := make(chan struct{})
	w := httptest.NewRecorder()
	r := workspaceRequest(f, f.admin, "POST", p.api()+"/comments", strings.NewReader(`{"Body":"queued"}`)).WithContext(ctx)
	go func() { defer close(done); f.app.ServeHTTP(w, r) }()
	until := time.Now().Add(2 * time.Second)
	for f.app.db.Stats().WaitCount == waitCount && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled request still queued")
	}
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	if err = writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = f.app.db.QueryRow("SELECT count(*) FROM comments WHERE page_id=?", p.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected comments %d: %v", n, err)
	}
}

func TestReadPoolAllowsConcurrentSave(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Before")
	tx, err := f.app.readers.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	title := func() string {
		var value string
		if err := tx.QueryRow("SELECT title FROM pages WHERE id=?", page.ID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if title() != "Before" {
		t.Fatal("missing original title")
	}
	if code := workspaceStatus(f, f.admin, "PUT", page.api(), saveInput{Title: "After", Body: "changed"}); code != 200 {
		t.Fatal(code)
	}
	if title() != "Before" {
		t.Fatal("snapshot changed")
	}
	if _, err = tx.Exec("UPDATE pages SET title='bad' WHERE id=?", page.ID); err == nil {
		t.Fatal("read connection accepted a write")
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var sqliteErr *sqlite.Error
	if _, err = f.app.readers.Exec("UPDATE pages SET sort=sort"); !errors.As(err, &sqliteErr) || sqliteErr.Code()&255 != 8 {
		t.Fatalf("expected SQLITE_READONLY, got %v", err)
	}
	var busy, logFrames, checkpointed int
	if err = f.app.db.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointed); err != nil || busy != 0 || logFrames != checkpointed {
		t.Fatalf("checkpoint: %d %d %d %v", busy, logFrames, checkpointed, err)
	}
}

func TestPresenceRenewal(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Cursor")
	position := cursorInput{Anchor: "anchor", Epoch: p.Epoch}
	move := func() { t.Helper(); f.request(f.admin, "POST", p.api()+"/presence", 200, position, nil) }
	move()
	// A trigger counts actual writes independently of SQLite's wall clock.
	if _, err := f.app.db.Exec("CREATE TABLE cursor_updates(n); CREATE TRIGGER trace_updates AFTER UPDATE ON cursors BEGIN INSERT INTO cursor_updates VALUES(1); END"); err != nil {
		t.Fatal(err)
	}
	updates := func() int {
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM cursor_updates").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	move()
	if updates() != 0 {
		t.Fatal("stationary heartbeat wrote to the database")
	}
	position.Anchor = "next"
	move()
	if updates() != 1 {
		t.Fatal("movement was lost")
	}
	if _, err := f.app.db.Exec("UPDATE cursors SET expires=unixepoch()+3"); err != nil {
		t.Fatal(err)
	}
	move()
	if updates() != 3 {
		t.Fatal("presence not renewed")
	}
	position.Epoch++
	move()
	if updates() != 3 {
		t.Fatal("unexpected write from stale epoch")
	}
}
