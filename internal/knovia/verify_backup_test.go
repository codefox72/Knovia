package knovia

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func backupVariant(t *testing.T, original string, transform func(string, []byte) (string, []byte)) string {
	t.Helper()
	src, err := zip.OpenReader(original)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	var output bytes.Buffer
	writer := zip.NewWriter(&output)
	for _, item := range src.File {
		in, err := item.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
		name, data := transform(item.Name, content)
		if name == "" {
			continue
		}
		out, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = out.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "variant.zip")
	if err = os.WriteFile(file, output.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestVerifyBackup(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "private page")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "secret.png", []byte("upload")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Body: "private body", HTML: `<p>private body</p><img src="` + file["url"] + `">`}, &p)
	archive := filepath.Join(t.TempDir(), "test.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	report, err := VerifyBackup(archive)
	if err != nil || report.Status != "verified" || report.Pages != 1 || report.Uploads != 1 || report.Versions < 1 || report.Site == "" {
		t.Fatalf("%+v: %v", report, err)
	}
	after, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("verification changed archive")
	}
	for _, scenario := range []string{"legacy", "lost upload", "lost markdown", "bad state", "corrupt database", "swapped file", "changed reading", "traversal", "duplicate", "unsupported"} {
		t.Run(scenario, func(t *testing.T) {
			candidate := backupVariant(t, archive, func(name string, data []byte) (string, []byte) {
				if name == "manifest.json" {
					switch scenario {
					case "legacy", "lost upload", "lost markdown", "bad state", "corrupt database":
						return "", nil
					case "traversal":
						return "../escape", data
					case "duplicate":
						return "data/knovia.db", data
					case "unsupported":
						return name, []byte(`{"format":777}`)
					}
				}
				switch {
				case scenario == "lost upload" && name == "data/uploads/"+file["id"]:
					return "", nil
				case scenario == "lost markdown" && strings.HasSuffix(name, "/page.md"):
					return "", nil
				case scenario == "bad state" && strings.HasSuffix(name, "/state.json"):
					return name, []byte(`{"format":999}`)
				case scenario == "corrupt database" && name == "data/knovia.db":
					return name, []byte("corrupt")
				case scenario == "swapped file" && name == "data/uploads/"+file["id"]:
					return name, []byte("change")
				case scenario == "changed reading" && strings.HasPrefix(name, "reading/pages/"):
					return name, []byte("changed")
				}
				return name, data
			})
			got, err := VerifyBackup(candidate)
			if scenario == "legacy" {
				if err != nil || got.Status != "partial" || got.Pages != 1 {
					t.Fatalf("legacy: %+v: %v", got, err)
				}
				return
			}
			if err == nil || got.Status != "failed" {
				t.Fatalf("unexpected validation %+v: %v", got, err)
			}
			if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret.png") {
				t.Fatal("reported confidential data")
			}
		})
	}
	if err = f.app.Backup(archive); err == nil {
		t.Fatal("overwrote good backup")
	}
}

func TestBackupRejectsMissingVersionBeforePublication(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "missing markdown")
	var version string
	if err := f.app.db.QueryRow("SELECT version FROM page_documents WHERE page_id=?", p.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.app.documents, "1", version, "page.md")); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(t.TempDir(), "unverified.zip")
	if err := f.app.Backup(filename); err == nil {
		t.Fatal("published broken backup")
	}
	if _, err := os.Stat(filename); !os.IsNotExist(err) {
		t.Fatal("left partial backup")
	}
}

func TestVerifyBackupFlagsMissingLocalLinks(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "legacy links")
	id := strings.Repeat("b", 64)
	html := "<p><a href=\"/files/" + id + "\">missing</a> <a href=\"https://example.test/files/" + id + "\">external</a> /files/" + id + "</p>"
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html, Body: "legacy links"}, &p)
	archive := filepath.Join(t.TempDir(), "links.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	report, err := VerifyBackup(archive)
	if err != nil || report.MissingLinks != 1 {
		t.Fatalf("got %+v %v", report, err)
	}
}

func TestLegacyBackupSchema(t *testing.T) {
	f := setupFixture(t)
	f.page(1, 0, "one")
	archive := filepath.Join(t.TempDir(), "legacy.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, sql, expected string }{
		{"before page reviews", "DROP TABLE page_review_rounds;DROP TABLE page_review_drafts;DROP TABLE review_draft_files", "partial"},
		{"before review rounds", "DROP TABLE page_review_rounds", "partial"},
		{"incomplete review schema", "DROP TABLE review_draft_files", "schema"},
		{"missing current pointer", "DELETE FROM page_documents", "page 1"},
		{"bad tree", "UPDATE pages SET parent_id=id", "page 1"},
		{"unsupported schema", "DROP TABLE page_documents", "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := backupVariant(t, archive, func(name string, data []byte) (string, []byte) {
				if name == "manifest.json" {
					return "", nil
				}
				if name != "data/knovia.db" {
					return name, data
				}
				filename := filepath.Join(t.TempDir(), "old.db")
				if err := os.WriteFile(filename, data, 0600); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", filename)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = db.Exec("DROP TABLE backup_identity;" + tc.sql); err != nil {
					t.Fatal(err)
				}
				if err = db.Close(); err != nil {
					t.Fatal(err)
				}
				data, err = os.ReadFile(filename)
				if err != nil {
					t.Fatal(err)
				}
				return name, data
			})
			report, err := VerifyBackup(candidate)
			if tc.expected == "partial" {
				if err != nil || report.Status != "partial" {
					t.Fatalf("%+v %v", report, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.expected) {
				t.Fatalf("want %s, got %+v %v", tc.expected, report, err)
			}
		})
	}
}

func TestBackupStageFailureIsNotReportedAsCorruption(t *testing.T) {
	input := strings.NewReader("snapshot")
	writer := stageFailure{err: &os.PathError{Op: "write", Path: "/private/path", Err: syscall.ENOSPC}}
	if err := copyBackupEntry(writer, input, 8); !errors.Is(err, errBackupStaging) {
		t.Fatalf("wrong staging error: %v", err)
	}
}

type stageFailure struct{ err error }

func (w stageFailure) Write([]byte) (int, error) { return 0, w.err }

func TestBackupDiagramAndTree(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "example")
	source := `<div data-kind="drawio" data-source="{&quot;file&quot;:&quot;/files/` + strings.Repeat("c", 64) + `&quot;}"></div>`
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: source}, &p)
	archive := filepath.Join(t.TempDir(), "diagram.zip")
	if err := f.app.Backup(archive); err == nil || !strings.Contains(err.Error(), "diagram") {
		t.Fatalf("missing drawing accepted: %v", err)
	}
	if _, err := f.app.db.Exec("UPDATE pages SET parent_id=id"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Backup(archive); err == nil || !strings.Contains(err.Error(), "tree") {
		t.Fatalf("bad page tree accepted: %v", err)
	}
}

func TestStoppedBackupDoesNotLaunchWorkers(t *testing.T) {
	dir := t.TempDir()
	app, err := OpenDataDirectory(dir, nil, Options{BackupOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if app.mailDone != nil || app.historyDone != nil || app.trashDone != nil || app.attachmentIndexDone != nil {
		t.Fatal("background worker running during stopped backup")
	}
	if err = app.Backup(filepath.Join(t.TempDir(), "stopped.zip")); err != nil {
		t.Fatal(err)
	}
}

func TestBackupMustNotSynthesizeMissingHistory(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "sample")
	if _, err := f.app.db.Exec("INSERT INTO history(id,page_id,author_id,title,revision,html,body,state) VALUES(10,?,1,'old',1,'','','')", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("DELETE FROM history_documents WHERE history_id=10"); err != nil {
		t.Fatal(err)
	}
	filename := f.app.database
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filename, nil, Options{BackupOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	archive := filepath.Join(t.TempDir(), "broken.zip")
	if err = app.Backup(archive); err == nil || !strings.Contains(err.Error(), "history 10") {
		t.Fatalf("wrong failure: %v", err)
	}
	var count int
	if err = app.db.QueryRow("SELECT count(*) FROM history_documents WHERE history_id=10").Scan(&count); err != nil || count != 0 {
		t.Fatalf("synthesized history %d %v", count, err)
	}
	if _, err = os.Stat(archive); !os.IsNotExist(err) {
		t.Fatal("published archive")
	}
}

func TestRestoreDrillOnVerifiedCopy(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "restricted sample")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "secret.txt", []byte("test original file bytes")), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Body: "sample", HTML: "<p>sample</p><a href=\"" + file["url"] + "\">file</a>"}, &p)
	f.request(f.admin, "POST", p.api()+"/comments", 200, Comment{Body: "private"}, nil)
	archive := filepath.Join(t.TempDir(), "real.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	report, err := DrillBackup(archive, "abc")
	if err != nil || report.Drill == nil || report.Drill.Status != "passed" || report.Pages != 1 || report.Uploads != 1 || report.Versions != 1 || report.Drill.Version != "abc" {
		t.Fatalf("report %+v %v", report, err)
	}
	after, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("modified archive")
	}
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	if p.Body != "sample" {
		t.Fatal(p.Body)
	}
	var n int
	if err = f.app.db.QueryRow("SELECT (SELECT count(*) FROM users)+(SELECT count(*) FROM spaces)+(SELECT count(*) FROM comments)").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	legacy := backupVariant(t, archive, func(name string, data []byte) (string, []byte) {
		if name == "manifest.json" {
			return "", nil
		}
		return name, data
	})
	report, err = DrillBackup(legacy, "abc")
	if err != nil || report.Status != "partial" || report.Drill.Status != "skipped" {
		t.Fatalf("legacy %+v %v", report, err)
	}
	broken := backupVariant(t, archive, func(name string, data []byte) (string, []byte) {
		if strings.HasPrefix(name, "data/uploads/") {
			data[0] ^= 1
		}
		return name, data
	})
	report, err = DrillBackup(broken, "abc")
	if err == nil || report.Status != "failed" || report.Drill.Status != "skipped" {
		t.Fatalf("corrupt %+v %v", report, err)
	}
}

func TestRestoreDrillRejectsIncompatibleStorage(t *testing.T) {
	f := setupFixture(t)
	f.app.version = "26.12.20"
	archive := filepath.Join(t.TempDir(), "mismatch.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	if report, err := DrillBackup(archive, "26.12.21"); err == nil || report.Stage != "drill" || report.Drill.Status != "failed" {
		t.Errorf("mismatched version accepted %+v", report)
	}
	p := f.page(1, 0, "sample")
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "test.txt", []byte("hello")), nil)
	if _, err := f.app.db.Exec("INSERT INTO detached_files SELECT id,name,mime FROM files"); err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(t.TempDir(), "duplicate.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	if report, err := DrillBackup(archive, "26.12.20"); err == nil || report.Stage != "drill" || report.Drill.Status != "failed" {
		t.Fatalf("duplicate registration accepted %+v", report)
	}
}

func TestRestoreDrillDoesNotLogArchiveDiagnostics(t *testing.T) {
	f := setupFixture(t)
	if _, err := f.app.db.Exec("CREATE TRIGGER reject_trial BEFORE INSERT ON comments BEGIN SELECT RAISE(ABORT,'redaction-sentinel'); END"); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "feedback.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&text)
	report, err := DrillBackup(archive, "dev")
	if err == nil || report.Stage != "drill" || strings.Contains(text.String(), "redaction-sentinel") || strings.Contains(err.Error(), "redaction-sentinel") {
		t.Fatal("archive diagnostics not isolated")
	}
}
