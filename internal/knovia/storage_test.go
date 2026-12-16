package knovia

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fixture) usage() storageReport {
	f.t.Helper()
	var report storageReport
	f.request(f.admin, "GET", "/api/admin/storage", 200, nil, &report)
	var total int64
	if err := f.app.db.QueryRow("SELECT bytes FROM storage_total").Scan(&total); err != nil {
		f.t.Fatal(err)
	}
	if total+report.Database != report.Used {
		f.t.Fatalf("inconsistent storage total: %d %+v", total, report)
	}
	return report
}

func (f *fixture) quota(scope string, id, limit int64) {
	f.t.Helper()
	f.saveStorage(map[string]any{"scope": scope, "id": id, "limit": limit})
}

func (f *fixture) saveStorage(body map[string]any) {
	f.t.Helper()
	body["revision"] = f.usage().Revision
	body["preview"] = true
	var impact quotaImpact
	f.request(f.admin, "PUT", "/api/admin/storage", 200, body, &impact)
	body["preview"] = false
	body["token"] = impact.Token
	f.request(f.admin, "PUT", "/api/admin/storage", 200, body, nil)
}

func TestStorageQuotaLifecycle(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	f.request(f.member, "GET", "/api/admin/storage", 403, nil, nil)
	f.request(f.member, "PUT", "/api/admin/storage", 403, nil, nil)
	f.request(f.admin, "PUT", "/api/admin/storage", 400, map[string]any{"scope": "user", "id": 1, "limit": -2}, nil)
	f.request(f.admin, "PUT", "/api/admin/storage", 400, map[string]any{"settings": storageSettings{}}, nil)
	page := f.page(1, 0, "Storage")
	body := uploadBody(t, "test.txt", []byte("1234"))
	f.quota("user", 1, 4)
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, body, &file)
	f.request(f.admin, "POST", page.api()+"/files", 413, body, nil)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p><a href="` + file["url"] + `">abc</a></p>`}, nil)
	f.request(f.admin, "POST", page.api()+"/copy", 413, map[string]int{"space": 1}, nil)
	got := f.usage()
	if got.Unknown != 0 || got.Uploads != 4 || got.Reserved != 0 || got.Users[0].Used != 4 || got.Users[0].Limit != 4 || !got.Users[0].Custom {
		t.Fatal(got)
	}
	f.quota("user", 1, -1)
	var copied struct{ ID int64 }
	f.request(f.admin, "POST", page.api()+"/copy", 201, map[string]int{"space": 1}, &copied)
	if got = f.usage(); got.Uploads != 8 || got.Users[0].Custom {
		t.Fatal(got)
	}
	f.request(f.admin, "PATCH", page.api(), 200, map[string]bool{"deleted": true}, nil)
	if got = f.usage(); got.Trash <= 4 || got.Uploads != 8 {
		t.Fatal(got)
	}
	f.request(f.admin, "DELETE", page.api(), 200, nil, nil)
	if got = f.usage(); got.Trash != 0 || got.Uploads != 4 || got.Users[0].Used != 4 {
		t.Fatal(got)
	}
}

func TestStorageMoveAndWorkspaceLimits(t *testing.T) {
	f := setupFixture(t)
	source := f.page(1, 0, "Parent")
	child := f.page(1, source.ID, "Child")
	dest := permissionScenarioSpace(f, "edit")
	body := uploadBody(t, "data.txt", []byte("12345"))
	f.request(f.admin, "POST", child.api()+"/files", 201, body, nil)
	before := f.usage()
	f.quota("space", dest.ID, 1)
	move := map[string]int64{"space": dest.ID}
	f.request(f.admin, "PATCH", source.api(), 409, move, nil)
	if got := f.usage(); got.Spaces[0].ID != 1 || got.Spaces[0].Used != before.Spaces[0].Used {
		t.Fatal(got)
	}
	f.quota("space", 1, before.Spaces[0].Used)
	f.request(f.admin, "POST", child.api()+"/files", 413, body, nil)
	f.request(f.admin, "PUT", child.api(), 413, saveInput{Title: strings.Repeat("big", 1000)}, nil)
	f.quota("space", 1, 0)
	c := before.Settings
	c.File = 4
	f.saveStorage(map[string]any{"settings": c})
	f.request(f.admin, "POST", child.api()+"/files", 413, body, nil)
	c.File, c.Workspace = maxFile, 1
	f.saveStorage(map[string]any{"settings": c})
	f.request(f.admin, "POST", child.api()+"/files", 413, body, nil)
	f.request(f.admin, "POST", "/api/import?space=1", 413, uploadBody(t, "sample.md", []byte("sample")), nil)
	f.request(f.admin, "PATCH", source.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", source.api(), 200, nil, nil)
	if got := f.usage(); got.Reserved+got.Uploads+got.Documents+got.History != 0 {
		t.Fatal(got)
	}
}

func TestStorageInterruptedUploadAndReservations(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Reserved")
	f.quota("user", 1, 1<<20)
	upload := uploadBody(t, "stopped.bin", bytes.Repeat([]byte("a"), (1<<20)+4096))
	in, out := io.Pipe()
	defer out.Close()
	req := httptest.NewRequest("POST", fmt.Sprintf("http://knovia.test:8001%s/files", page.api()), in)
	for _, cookie := range f.admin.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", upload.kind)
	done := make(chan int, 1)
	go func() {
		defer in.Close()
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		done <- w.Code
	}()
	// Leave a partial second chunk and no multipart terminator.
	if _, err := out.Write(upload.data[:len(upload.data)-100]); err != nil {
		t.Fatal(err)
	}
	if got := f.usage(); got.Reserved != 1<<20 || got.Uploads != 0 {
		t.Fatal(got)
	}
	f.request(f.admin, "POST", page.api()+"/files", 413, uploadBody(t, "other.txt", []byte("1")), nil)
	out.Close()
	if code := <-done; code != 400 {
		t.Fatal(code)
	}
	if got := f.usage(); got.Reserved+got.Uploads != 0 {
		t.Fatal(got)
	}
	if entries, err := os.ReadDir(f.app.uploads); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}

func TestStorageMigrationRecoveryAndGC(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Upgrade")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "old.txt", []byte("12345")), &file)
	if _, err := f.app.db.Exec("DELETE FROM storage_objects; INSERT INTO storage_objects VALUES('reserved','interrupted',0,1,1,10)"); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("f", 64)
	stage := filepath.Join(f.app.uploads, ".upload-"+id)
	if err := os.WriteFile(stage, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(stage, filepath.Join(f.app.uploads, id)); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	got := f.usage()
	if got.Unknown != 5 || got.Uploads != 5 || got.Users[0].Used != 0 || got.Documents == 0 || got.Reserved != 0 {
		t.Fatal(got)
	}
	for _, name := range []string{stage, filepath.Join(f.app.uploads, id)} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatal(name, err)
		}
	}
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
	stale, err := f.app.storeDocument(page.ID, "orphan", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.app.documents, fmt.Sprint(page.ID), stale)
	if !f.app.maintainStorage(time.Now(), true) {
		t.Fatal("maintenance")
	}
	if _, err = os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	if !f.app.maintainStorage(time.Now().Add(time.Hour), true) {
		t.Fatal("maintenance")
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", page.api(), 200, nil, nil)
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
}

func TestStorageHistoryRetention(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "History")
	for i := range 3 {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Body: fmt.Sprint(i), Revision: p.Revision, Epoch: p.Epoch, Source: true}, &p)
	}
	if _, err := f.app.db.Exec("UPDATE history SET created=unixepoch()-10*86400"); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM history").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := count()
	if n < 2 {
		t.Fatal(n)
	}
	now := time.Now().Add(time.Hour)
	before := f.usage()
	if !f.app.maintainStorage(now, false) || count() != n || before.History == 0 {
		t.Fatal("history should be retained by default")
	}
	c := before.Settings
	c.HistoryDays = 1
	f.saveStorage(map[string]any{"settings": c})
	if !f.app.maintainStorage(now, false) || count() != 1 {
		t.Fatal("wrong retention", count())
	}
	after := f.usage()
	if after.Documents != before.Documents || after.History >= before.History {
		t.Fatal(before, after)
	}
	f.request(f.admin, "GET", p.api(), 200, nil, nil)
	var version string
	if err := f.app.db.QueryRow("SELECT version FROM history_documents").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.loadDocument(p.ID, version); err != nil {
		t.Fatal(err)
	}
}

func TestStorageAvatarReplacementAndUploadOwnership(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	page := f.page(1, 0, "Team")
	f.request(f.member, "POST", page.api()+"/files", 201, uploadBody(t, "note.txt", []byte("text")), nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	avatar := payload{kind: "image/png", data: buf.Bytes()}
	limit := int64(4 + buf.Len())
	f.quota("user", member, limit-1)
	f.request(f.member, "PUT", "/api/account/avatar", 413, avatar, nil)
	f.quota("user", member, limit)
	for range 2 {
		f.request(f.member, "PUT", "/api/account/avatar", 200, avatar, nil)
	}
	f.app.Close()
	f.start()
	var usage storageEntry
	f.request(f.member, "GET", "/api/account/storage", 200, nil, &usage)
	if usage.Used != limit || usage.Limit != limit {
		t.Fatal(usage)
	}
	got := f.usage()
	if got.Unknown != 0 || got.Users[0].ID != member || got.Uploads != 4 {
		t.Fatal(got)
	}
	f.quota("user", member, 1)
	f.request(f.member, "DELETE", "/api/account/avatar", 200, nil, nil)
	f.request(f.member, "GET", "/api/account/storage", 200, nil, &usage)
	if usage.Used != 4 {
		t.Fatal(usage)
	}
}

func TestStorageRetiredSpaceReleasedOnlyAfterGC(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Edits")
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Body: "version"}, nil)
	r := f.usage()
	if r.Retired == 0 || r.Spaces[0].Used != r.Documents+r.History {
		t.Fatal(r)
	}
	if !f.app.maintainStorage(time.Now(), false) || f.usage().Retired != r.Retired {
		t.Fatal("grace period")
	}
	if !f.app.maintainStorage(time.Now().Add(time.Hour), false) || f.usage().Retired != 0 {
		t.Fatal("retired bytes after GC")
	}
}
