package knovia

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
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
