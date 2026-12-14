package knovia

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveAttachmentDirectory(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "archive-reader", space.ID)
	outsider := addPermissionAccount(f, "archive-outsider", 0)
	page := f.page(space.ID, 0, "压缩包目录")
	upload := func(name string, payload []byte) string {
		t.Helper()
		var attachment map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, name, payload), &attachment)
		return attachment["id"]
	}
	sample := func(name string) []byte {
		t.Helper()
		payload, err := os.ReadFile(filepath.Join("testdata", "archive", name))
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}

	_, toolErr := exec.LookPath("lsar")
	for _, name := range []string{"structure.7z", "structure4.rar", "structure5.rar", "content.7z"} {
		t.Run(name, func(t *testing.T) {
			payload := sample(name)
			id := upload(strings.ToUpper(name), payload)
			if _, err := f.app.db.Exec("UPDATE files SET mime='application/octet-stream' WHERE id=?", id); err != nil {
				t.Fatal(err)
			}
			var files []fileMetadata
			f.request(reader.client, "POST", "/api/files/metadata", 200, []string{id}, &files)
			wantPreview := "archive"
			if toolErr != nil {
				wantPreview = ""
			}
			if len(files) != 1 || files[0].Preview != wantPreview || files[0].MIME != archiveMIMEs[filepath.Ext(name)] {
				t.Fatalf("metadata: %+v", files)
			}
			path := "/api/files/" + id + "/archive"
			f.request(browser(t), "GET", path, 401, nil, nil)
			f.request(outsider.client, "GET", path, 404, nil, nil)
			for _, query := range []string{"?preview=1", "?download=1"} {
				r := httptest.NewRequest(http.MethodGet, "http://knovia.test/files/"+id+query, nil)
				for _, cookie := range reader.client.Jar.Cookies(r.URL) {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				f.app.ServeHTTP(w, r)
				if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || !bytes.Equal(w.Body.Bytes(), payload) {
					t.Fatal("expected original attachment download")
				}
			}
			if toolErr != nil {
				f.request(reader.client, "GET", path, 422, nil, nil)
				t.Skip("install unar to test directory contents")
			}
			var entries []archiveEntry
			f.request(reader.client, "GET", path, 200, nil, &entries)
			dir, file := "空目录", "资料/说明.txt"
			if name == "structure4.rar" {
				dir, file = "empty", "docs/readme.txt"
			}
			var foundDir, foundFile bool
			for _, e := range entries {
				foundDir = foundDir || (e.Name == dir && e.Directory)
				foundFile = foundFile || (e.Name == file && !e.Directory && e.Size == 5)
			}
			if !foundDir || !foundFile {
				t.Fatalf("unexpected directory: %+v", entries)
			}
		})
	}

	// The archive-volume flag lives in the main header, before any entry data.
	split4 := sample("structure4.rar")
	split4[10] |= 1
	split5 := sample("structure5.rar")
	split5[15] |= 1
	for _, tc := range []struct {
		name    string
		data    []byte
		status  int
		message string
	}{
		{"split4.rar", split4, 422, "分卷 RAR"},
		{"split5.rar", split5, 422, "分卷 RAR"},
		{"empty.7z", sample("empty.7z"), 200, "[]"},
		{"empty.rar", sample("empty.rar"), 200, "[]"},
		{"locked.7z", sample("locked.7z"), 422, "文件名已加密"},
		{"damaged.rar", sample("structure5.rar")[:16], 422, "无法读取"},
		{"damaged.7z", sample("structure.7z")[:24], 422, "无法读取"},
		{"fake.rar", sample("structure.7z"), 422, "不支持"},
	} {
		if toolErr != nil && tc.name != "fake.rar" {
			continue
		}
		id := upload(tc.name, tc.data)
		got := f.request(reader.client, "GET", "/api/files/"+id+"/archive", tc.status, nil, nil)
		if !bytes.Contains(got, []byte(tc.message)) {
			t.Errorf("%s: %s", tc.name, got)
		}
	}

	t.Setenv("PATH", t.TempDir())
	var emptyZip bytes.Buffer
	if err := zip.NewWriter(&emptyZip).Close(); err != nil {
		t.Fatal(err)
	}
	zipID := upload("内置.zip", emptyZip.Bytes())
	f.request(reader.client, "GET", "/api/files/"+zipID+"/archive", 200, nil, nil)
	for _, name := range []string{"structure5.rar", "structure.7z", "empty.7z"} {
		id := upload(name, sample(name))
		var files []fileMetadata
		f.request(reader.client, "POST", "/api/files/metadata", 200, []string{id}, &files)
		if len(files) != 1 || files[0].Preview != "" {
			t.Fatalf("preview offered without lsar: %+v", files)
		}
		f.request(reader.client, "GET", "/api/files/"+id+"/archive", 422, nil, nil)
		f.request(reader.client, "GET", "/files/"+id+"?download=1", 200, nil, nil)
	}
}
