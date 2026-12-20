package knovia

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOnlineBackupInventory(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "published")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "original.txt", []byte("original")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p>body</p><a href="` + file["url"] + `">file</a>`, Body: "body"}, &p)
	s := f.app
	// A published draft and a page can refer to the very same upload.
	if _, err := s.db.Exec(`INSERT INTO page_review_drafts(id,page_id,author_id,state,base_revision,epoch,title,html,body,yjs)
 VALUES(71,?,1,'published',1,1,'draft','','','')`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO review_draft_files SELECT id,71,name,mime FROM files;
 INSERT INTO storage_objects VALUES('reserved','pending',0,1,1,4096),('retired','obsolete',0,0,0,42);
 INSERT INTO deleted_space_files VALUES('document','777')`); err != nil {
		t.Fatal(err)
	}
	draft, retained, detached := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	for id, query := range map[string]string{
		draft:    "INSERT INTO review_draft_files VALUES(?,71,'one','text/plain')",
		retained: "INSERT INTO retained_files VALUES(?,1,'two','text/plain')",
		detached: "INSERT INTO detached_files VALUES(?,'three','text/plain')",
	} {
		if _, err := s.db.Exec(query, id); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.uploads, id), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{strings.Repeat("d", 64), ".upload-" + file["id"], ".bulk-staging/batch-one/extra", "untracked.txt"} {
		path := filepath.Join(s.uploads, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("temporary"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	destination := filepath.Join(t.TempDir(), "online.zip")
	if err := s.OnlineBackup(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	report, err := VerifyBackup(destination)
	if err != nil || report.Status != "verified" || report.Uploads != 4 {
		t.Fatalf("report %+v: %v", report, err)
	}
	archive, err := zip.OpenReader(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	var uploads, documents int
	for _, entry := range archive.File {
		if strings.HasPrefix(entry.Name, "data/uploads/") {
			uploads++
		}
		if strings.HasPrefix(entry.Name, "data/documents/") {
			documents++
		}
	}
	if uploads != 4 || documents != report.Versions*2 {
		t.Fatalf("copied unreferenced or duplicate objects: uploads %d documents %d, versions %d", uploads, documents, report.Versions)
	}
	for name, want := range map[string]string{
		"data/uploads/" + file["id"]:                    "original",
		"reading/files/" + file["id"] + "/original.txt": "original",
		fmt.Sprintf("reading/pages/%d.md", p.ID):        "../files/" + file["id"] + "/original.txt",
	} {
		got, err := fs.ReadFile(archive, name)
		if err != nil || !strings.Contains(string(got), want) {
			t.Fatalf("entry %s = %q: %v", name, got, err)
		}
	}
	data, err := fs.ReadFile(archive, "data/"+databaseName)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), databaseName)
	if err = os.WriteFile(snapshot, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for conn, want := range map[*sql.DB]int{db: 0, s.db: 3} {
		var count int
		if err = conn.QueryRow("SELECT (SELECT count(*) FROM deleted_space_files)+(SELECT count(*) FROM storage_objects WHERE kind IN ('reserved','retired') AND oid IN ('pending','obsolete'))").Scan(&count); err != nil || count != want {
			t.Fatalf("cleanup rows = %d, want %d: %v", count, want, err)
		}
	}
}

func TestOnlineBackupDestination(t *testing.T) {
	f := setupFixture(t)
	dir := t.TempDir()
	alias := filepath.Join(dir, "workspace")
	if err := os.Symlink(f.dir, alias); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(wd, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, parent := range []string{f.dir, f.app.uploads, f.app.documents, alias, rel} {
		if err := f.app.OnlineBackup(t.Context(), filepath.Join(parent, "invalid.zip")); err == nil {
			t.Errorf("allowed backup in %q", parent)
		}
	}
	target := filepath.Join(dir, "save.zip")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.app.OnlineBackup(ctx, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled request: %v", err)
	}
	if err := f.app.OnlineBackup(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatalf("unprotected backup: %v %v", info, err)
	}
	before, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.app.OnlineBackup(t.Context(), target); err == nil {
		t.Fatal("replaced a backup")
	}
	after, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("published package changed")
	}
}

func TestOnlineBackupWithActiveWriter(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "committed")
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE pages SET title='uncommitted' WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	target := filepath.Join(t.TempDir(), "writer.zip")
	done := make(chan error, 1)
	go func() { done <- f.app.OnlineBackup(ctx, target) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("backup queued on the occupied writer")
	}
	z, err := zip.OpenReader(target)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	got, err := fs.ReadFile(z, fmt.Sprintf("reading/pages/%d.md", p.ID))
	if err != nil || !strings.HasPrefix(string(got), "# committed\n") {
		t.Fatalf("reading copy: %q %v", got, err)
	}
}

// Advance the live workspace precisely between SQLite export and file copying.
func TestOnlineBackupDuringPurge(t *testing.T) {
	f := setupFixture(t)
	s := f.app
	p := f.page(1, 0, "before")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "file.txt", []byte("kept during backup")), &file)
	stage := t.TempDir()
	dir := t.TempDir()
	snapshot := &Server{database: filepath.Join(stage, databaseName), documents: filepath.Join(stage, "documents"), uploads: filepath.Join(stage, "uploads")}
	<-s.reclamation.pause()
	if err := s.snapshotDatabase(t.Context(), snapshot.database, dir); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: "after", HTML: "<p>after</p>", Body: "after"}, &p)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", p.api(), 200, nil, nil)
	f.request(f.admin, "GET", p.api(), 404, nil, nil)
	if err := s.pruneVersions(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.copyBackupObjects(t.Context(), snapshot); err != nil {
		t.Fatal(err)
	}
	defer snapshot.db.Close()
	s.reclamation.resume()
	s.cleanupDeletedSpaceFiles()
	if _, err := os.Stat(filepath.Join(s.uploads, file["id"])); !os.IsNotExist(err) {
		t.Fatalf("physical deletion not retried: %v", err)
	}
	target := filepath.Join(dir, "point-in-time.zip")
	if err := snapshot.publishBackup(t.Context(), snapshot.database, target, true); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(target)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for name, want := range map[string]string{
		fmt.Sprintf("reading/pages/%d.md", p.ID):    "# before",
		"reading/files/" + file["id"] + "/file.txt": "kept during backup",
	} {
		got, err := fs.ReadFile(z, name)
		if err != nil || !strings.Contains(string(got), want) {
			t.Fatalf("reading copy %s: %q %v", name, got, err)
		}
	}
}

func TestOnlineBackupRejectsDamage(t *testing.T) {
	f := setupFixture(t)
	s := f.app
	p := f.page(1, 0, "page")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "file.txt", []byte("content")), &file)
	dir := t.TempDir()
	target := filepath.Join(dir, "bad.zip")
	fail := func() {
		t.Helper()
		if err := s.OnlineBackup(t.Context(), target); err == nil {
			t.Fatal("published inconsistent package")
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("unexpected destination contents %v %v", files, err)
		}
	}
	path := filepath.Join(s.uploads, file["id"])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fail()
	if err := os.Symlink(s.database, path); err != nil {
		t.Fatal(err)
	}
	fail()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("INSERT INTO deleted_space_files VALUES('upload',?)", file["id"]); err != nil {
		t.Fatal(err)
	}
	fail()
}

func TestOnlineBackupCancelDuringReclamation(t *testing.T) {
	f := setupFixture(t)
	s := f.app
	dir := t.TempDir()
	target := filepath.Join(dir, "blocked.zip")
	if !s.reclamation.begin() {
		t.Fatal("unexpected reclamation pause")
	}
	defer s.reclamation.end()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.OnlineBackup(ctx, target) }()
	for s.reclamation.begin() {
		s.reclamation.end()
		select {
		case err := <-done:
			t.Fatalf("backup did not wait for active removal: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	f.page(1, 0, "concurrent edit")
	if err := s.OnlineBackup(ctx, filepath.Join(dir, "second.zip")); err == nil {
		t.Fatal("concurrent backup succeeded")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backup ignored cancellation")
	}
	if !s.reclamation.begin() {
		t.Fatal("cancellation did not restore reclamation")
	}
	s.reclamation.end()
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected destination contents %v %v", files, err)
	}
}
