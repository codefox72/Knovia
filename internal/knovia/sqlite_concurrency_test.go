package knovia

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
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
	for _, scenario := range []string{"permissions request", "page response", "review response", "conflict response", "zip download"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			editor := addPermissionAccount(f, "independent-editor", space.ID)
			p := f.page(space.ID, 0, "Slow")
			other := f.page(space.ID, 0, "Independent")
			waiting, resume := make(chan struct{}), make(chan struct{})
			pause := func() { close(waiting); <-resume }
			recorder := httptest.NewRecorder()
			var w http.ResponseWriter = recorder
			wantStatus := http.StatusOK
			var req *http.Request
			switch scenario {
			case "permissions request":
				req = workspaceRequest(f, f.admin, "PUT", p.api()+"/permissions", &pausedReader{Reader: strings.NewReader(`{"defaultRole":"inherit"}`), pause: pause})
			case "page response":
				req = workspaceRequest(f, f.admin, "GET", p.api(), nil)
			case "review response":
				f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"enabled": true, "expectedSettingsRevision": 0, "reviewer": editor.id}, nil)
				f.request(f.admin, "POST", p.api()+"/review/draft", 201, nil, nil)
				req = workspaceRequest(f, f.admin, "GET", p.api()+"/review/draft", nil)
			case "conflict response":
				wantStatus = http.StatusConflict
				req = workspaceRequest(f, f.admin, "PUT", p.api(), strings.NewReader(`{"revision":-1}`))
			case "zip download":
				req = workspaceRequest(f, editor.client, "GET", p.api()+"/export?zip=1", nil)
			}
			if scenario != "permissions request" {
				w = &pausedResponse{ResponseRecorder: recorder, pause: pause}
			}
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req) }()
			defer func() {
				close(resume)
				<-done
				if recorder.Code != wantStatus {
					t.Errorf("paused request returned %d, want %d: %s", recorder.Code, wantStatus, recorder.Body)
					return
				}
				switch scenario {
				case "page response", "conflict response", "review response":
					var data reviewDraftPage
					err := json.Unmarshal(recorder.Body.Bytes(), &data)
					if err != nil || data.ID != p.ID || data.Title != p.Title || (scenario == "review response" && data.DraftID == 0) {
						t.Errorf("unexpected page response: %s (%v)", recorder.Body, err)
					}
				case "zip download":
					archive, err := zip.NewReader(bytes.NewReader(recorder.Body.Bytes()), int64(recorder.Body.Len()))
					if err != nil || len(archive.File) == 0 {
						t.Errorf("missing ZIP contents: %v", err)
					}
				}
			}()
			select {
			case <-waiting:
			case <-time.After(4 * time.Second):
				t.Fatal("request did not reach network I/O")
			}
			result := make(chan int, 1)
			go func() {
				if scenario != "zip download" {
					code := workspaceStatus(f, editor.client, "PUT", other.api(), saveInput{Title: "saved", Body: "saved"})
					if code != http.StatusOK || scenario == "permissions request" || scenario == "review response" {
						result <- code
						return
					}
				}
				// Both page saves take a shared document lock. A permission update also
				// verifies that a paused response has released that shared lock.
				result <- workspaceStatus(f, f.admin, "PUT", other.api()+"/permissions", map[string]any{"defaultRole": "inherit"})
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
	operations := []string{"save", "presence", "tags", "comments", "search", "share status"}
	latency := make(map[string][]time.Duration, len(operations))
	for _, operation := range operations {
		latency[operation] = make([]time.Duration, users*rounds)
	}
	before := f.app.db.Stats()
	for i := range users {
		wg.Go(func() {
			<-start
			for j := range rounds {
				call := func(operation, method, path string, body any) {
					start := time.Now()
					if code := workspaceStatus(f, members[i].client, method, path, body); code != 200 {
						t.Errorf("%s %s: %d", method, path, code)
					}
					latency[operation][i*rounds+j] = time.Since(start)
				}
				note := fmt.Sprintf("note-%d-%d", i, j)
				call("save", "PUT", pages[i].api(), saveInput{Revision: int64(j), Title: pages[i].Title, HTML: "<p>" + note + "</p>", Body: note})
				call("presence", "POST", shared.api()+"/presence", cursorInput{Anchor: fmt.Sprint(i)})
				call("tags", "PATCH", shared.api()+"/tags", map[string]string{"name": note})
				call("comments", "POST", shared.api()+"/comments", Comment{Body: note})
				call("search", "GET", fmt.Sprintf("/api/search?q=note&space=%d", space.ID), nil)
				call("share status", "GET", shared.api()+"/share-status", nil)
			}
		})
	}
	close(start)
	wg.Wait()
	after := f.app.db.Stats()
	for _, operation := range operations {
		samples := latency[operation]
		slices.Sort(samples)
		t.Logf("%s: %d requests, p95=%s p99=%s", operation, len(samples), samples[len(samples)*95/100], samples[len(samples)*99/100])
	}
	t.Logf("%d requests, writer waits=%d wait=%s", users*rounds*len(operations), after.WaitCount-before.WaitCount, after.WaitDuration-before.WaitDuration)
	var comments int
	var tags string
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM comments WHERE page_id=?),tags FROM pages WHERE id=?", shared.ID, shared.ID).Scan(&comments, &tags); err != nil {
		t.Fatal(err)
	}
	if comments != users*rounds || len(pageTags(tags)) != users*rounds {
		t.Fatalf("comments=%d tags=%d", comments, len(pageTags(tags)))
	}
	tagSet := make(map[string]bool)
	for _, tag := range pageTags(tags) {
		tagSet[tag] = true
	}
	for i, page := range pages {
		var revision int64
		if err := f.app.db.QueryRow("SELECT revision FROM pages WHERE id=?", page.ID).Scan(&revision); err != nil || revision != rounds {
			t.Errorf("page %d revision=%d: %v", page.ID, revision, err)
		}
		for j := range rounds {
			tag := fmt.Sprintf("note-%d-%d", i, j)
			if !tagSet[tag] {
				t.Errorf("missing tag %q", tag)
			}
		}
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
	f.request(member.client, "POST", p.api()+"/comments", 404, Comment{ID: own, Resolved: true}, nil)
	setPermissionRows(f, p, "edit")
	f.request(member.client, "POST", p.api()+"/comments", 200, Comment{ID: own, Resolved: true}, &comments)
	if comments[0].Resolved || !comments[1].Resolved {
		t.Fatal("unexpected resolution")
	}
}

func TestOversizedSignupClosesHTTPConnection(t *testing.T) {
	f := setupFixture(t)
	server := httptest.NewServer(f.app)
	defer server.Close()
	body := strings.NewReader(`{"email":"` + strings.Repeat("x", 5<<10) + `"}`)
	resp, err := server.Client().Post(server.URL+"/api/signup", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !resp.Close {
		t.Fatalf("oversized HTTP/1 request: status=%d close=%v", resp.StatusCode, resp.Close)
	}
}

func TestCanceledExportReleasesDocumentLock(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "canceled export")
	conn, err := f.app.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := f.app.db.Stats().WaitCount
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := workspaceRequest(f, f.admin, "GET", p.api()+"/export?zip=1", nil).WithContext(ctx)
	req.SetPathValue("id", fmt.Sprint(p.ID))
	done := make(chan error, 1)
	go func() { done <- f.app.exportPage(httptest.NewRecorder(), req, User{ID: 1, Admin: true}) }()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for f.app.db.Stats().WaitCount == before {
		select {
		case <-deadline.C:
			t.Fatal("export did not reach the database")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled export: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled export kept waiting for the database with the document lock held")
	}
	if !f.app.documentWrites.TryLock() {
		t.Fatal("canceled export retained document lock")
	}
	f.app.documentWrites.Unlock()
}

type interruptedDownload struct{ *httptest.ResponseRecorder }

func (w interruptedDownload) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestInterruptedZIPRemovesTemporaryArchive(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "interrupted export")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	req := workspaceRequest(f, f.admin, "GET", p.api()+"/export?zip=1", nil)
	req.SetPathValue("id", fmt.Sprint(p.ID))
	err := f.app.exportPage(interruptedDownload{httptest.NewRecorder()}, req, User{ID: 1, Admin: true})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("interrupted transfer: %v", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary archives after disconnect: %v (%v)", entries, err)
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
