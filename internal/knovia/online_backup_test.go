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
	"testing/synctest"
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
	t.Run("cancel", func(t *testing.T) { testBackupCancellation(t, false) })
	t.Run("close", func(t *testing.T) { testBackupCancellation(t, true) })
}

func testBackupCancellation(t *testing.T, shutdown bool) {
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
	if shutdown {
		closed := make(chan error, 1)
		go func() { closed <- s.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not cancel the waiting backup")
		}
	} else {
		cancel()
	}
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

func TestBackupRejectsTruncatedObjects(t *testing.T) {
	f := setupFixture(t)
	s := f.app
	p := f.page(1, 0, "published")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "note.txt", []byte("content")), &file)
	var version string
	if err := s.db.QueryRow("SELECT version FROM page_documents WHERE page_id=?", p.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "previous.zip")
	if err := s.OnlineBackup(t.Context(), good); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	for kind, path := range map[string]string{
		"upload":   filepath.Join(s.uploads, file["id"]),
		"document": filepath.Join(s.documents, fmt.Sprint(p.ID), version, "page.md"),
	} {
		t.Run(kind, func(t *testing.T) {
			contents, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.WriteFile(path, contents, 0600); err != nil {
					t.Fatal(err)
				}
			}()
			// A legacy package lacks a manifest, but may still carry the storage ledger.
			corrupt := backupVariant(t, good, func(name string, data []byte) (string, []byte) {
				if name == "manifest.json" {
					return "", nil
				}
				if name == "data/uploads/"+file["id"] && kind == "upload" || strings.HasSuffix(name, "/"+version+"/page.md") && kind == "document" {
					return name, data[:1]
				}
				return name, data
			})
			if report, err := VerifyBackup(corrupt); err == nil || report.Stage != "content" {
				t.Errorf("accepted truncated package: %+v %v", report, err)
			}
			if err = os.Truncate(path, 1); err != nil {
				t.Fatal(err)
			}
			for name, backup := range map[string]func(string) error{
				"online":  func(dest string) error { return s.OnlineBackup(t.Context(), dest) },
				"stopped": s.Backup,
			} {
				target := filepath.Join(dir, kind+"-"+name+".zip")
				if err := backup(target); err == nil {
					t.Errorf("%s backup accepted a truncated %s", name, kind)
				}
				if _, err := os.Stat(target); !os.IsNotExist(err) {
					t.Errorf("%s backup published %s with missing bytes", name, kind)
				}
			}
			if current, err := os.ReadFile(good); err != nil || !bytes.Equal(current, original) {
				t.Fatal("previous backup changed")
			}
		})
	}
}

func TestBackupChecksCancelQueuedQuery(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for name, check := range map[string]func(context.Context) error{
		"tree":     func(ctx context.Context) error { return checkBackupTree(ctx, db) },
		"database": func(ctx context.Context) error { return checkBackupDatabase(ctx, db, &BackupReport{}) },
		"content":  func(ctx context.Context) error { return checkBackupContent(ctx, db, nil, &BackupReport{}) },
	} {
		t.Run(name, func(t *testing.T) {
			held, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			before := db.Stats().WaitCount
			done := make(chan error, 1)
			go func() { done <- check(ctx) }()
			timeout := time.After(2 * time.Second)
			for db.Stats().WaitCount == before {
				select {
				case <-timeout:
					t.Fatal("query never queued")
				case <-time.After(time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("query ignored cancellation while waiting for the only connection")
			}
		})
	}
}

func TestBackupReadingRetainedAttachment(t *testing.T) {
	f := setupFixture(t)
	f.allowDefaultPages(f.addAccountTestMember(), "edit")
	var private Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "private"}, &private)
	owner := f.page(private.ID, 0, "owner")
	page := f.page(1, 0, "link")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "retained.txt", []byte("kept")), &file)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<a href="` + file["url"] + `#section">read</a>`, Body: "read"}, &page)
	f.request(f.admin, "PATCH", owner.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", owner.api(), 200, nil, nil)
	var retained bool
	if err := f.app.db.QueryRow("SELECT EXISTS(SELECT 1 FROM retained_files WHERE id=?)", file["id"]).Scan(&retained); err != nil || !retained {
		t.Fatal("not retained", err)
	}
	// An ordinary export of the referring page still requires download
	// rights in the private space where the retained file originated.
	name := "files/" + file["id"] + "/retained.txt"
	f.request(f.member, "GET", file["url"], 404, nil, nil)
	data := f.request(f.member, "GET", page.api()+"/export?format=markdown&zip=1&attachments=1", 200, nil, nil)
	ordinary, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fs.Stat(ordinary, name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ordinary export leaked private file: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "retained.zip")
	if err := f.app.OnlineBackup(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	md, err := fs.ReadFile(z, fmt.Sprintf("reading/pages/%d.md", page.ID))
	if err != nil || !strings.Contains(string(md), "../"+name+"#section") {
		t.Errorf("reading link %q: %v", md, err)
	}
	content, err := fs.ReadFile(z, "reading/"+name)
	if err != nil || string(content) != "kept" {
		t.Errorf("retained bytes %q: %v", content, err)
	}
}

func TestBackupReadingKeepsOnlyMetadata(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "title")
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Body: "text", HTML: "<p>text</p>", State: strings.Repeat("YWFh", 64<<10)}, &page)
	pages, err := backupReadingPages(f.app.db)
	if err != nil || len(pages) != 1 || pages[0].document == "" {
		t.Fatal("missing reading metadata", err)
	}
	if pages[0].HTML != "" || pages[0].Body != "" || pages[0].State != "" {
		t.Fatal("reading inventory retained page content")
	}
	dest := filepath.Join(t.TempDir(), "reading.zip")
	if err := f.app.OnlineBackup(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	md, err := fs.ReadFile(z, fmt.Sprintf("reading/pages/%d.md", page.ID))
	if err != nil || !strings.Contains(string(md), "text") {
		t.Fatalf("reading content %q: %v", md, err)
	}
}

// Keep a live reader busy outside the synthetic clock. A short deadline
// during that load must stop the online job before it publishes anything.
func TestOnlineBackupYieldsToForeground(t *testing.T) {
	f := setupFixture(t)
	f.page(1, 0, "foreground")
	reader, err := f.app.readers.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	dir := t.TempDir()
	target := filepath.Join(dir, "yield.zip")
	synctest.Test(t, func(t *testing.T) {
		// The shutdown watcher must select on channels in the same clock.
		s := &Server{db: f.app.db, readers: f.app.readers, database: f.app.database,
			uploads: f.app.uploads, documents: f.app.documents, closed: make(chan struct{})}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := s.OnlineBackup(ctx, target); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("online backup did not yield to a busy workspace: %v", err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("unexpected publication after cancellation: %v, %v", files, err)
		}
		if !s.reclamation.begin() {
			t.Fatal("cancelled backup still blocking file reclamation")
		}
		s.reclamation.end()
	})
}

// Model the file-sync part of a save when neither pool is in use. A pause
// at job startup alone cannot protect edits arriving after staging starts.
func TestOnlineBackupYieldsDuringCopyAndPublication(t *testing.T) {
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	stage := t.TempDir()
	file, err := os.CreateTemp(t.TempDir(), "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for name, work := range map[string]func(context.Context) error{
		"stage": func(ctx context.Context) error {
			_, err := stageBackupFile(ctx, source, stage, "sample")
			return err
		},
		"archive": func(ctx context.Context) error {
			w := backupWriter{ctx: ctx, file: file}
			_, err := w.Write([]byte("sample"))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				live := &Server{db: pool, readers: pool}
				ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
				defer cancel()
				ctx = context.WithValue(ctx, backupPaceKey{}, &backupPace{live: live})
				live.documentSyncs.Add(1)
				if err := work(ctx); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("backup ignored document sync: %v", err)
				}
			})
		})
	}
}

// A long-running query should not turn a short backup into a timeout.
// Drive enough separate batches to expose cumulative delays.
func TestOnlineBackupProgressUnderContinuousLoad(t *testing.T) {
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	held, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	file, err := os.CreateTemp(t.TempDir(), "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		live := &Server{db: pool, readers: pool}
		w := backupWriter{ctx: context.WithValue(ctx, backupPaceKey{}, &backupPace{live: live}), file: file}
		for i := range 25 {
			time.Sleep(4 * time.Millisecond) // time spent preparing the next output
			if _, err := w.Write([]byte("data")); err != nil {
				t.Fatalf("only %d batches written under continuous load: %v", i, err)
			}
		}
	})
}

func TestOnlineBackupCleanupStaysInsideStage(t *testing.T) {
	stage, other := t.TempDir(), t.TempDir()
	kept := filepath.Join(other, "kept")
	if err := os.WriteFile(kept, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(stage, "uploads")); err != nil {
		t.Fatal(err)
	}
	if err := removeBackupStage(t.Context(), stage); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("stage was not removed")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("cleanup followed a link outside the stage: %v", err)
	}
}
