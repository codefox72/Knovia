package knovia

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestZIPAttachmentDirectoryUsesExistingAccessAndLeavesDownloadsIntact(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	outsider := addPermissionAccount(f, "outsider", 0)
	page := f.page(space.ID, 0, "ZIP 附件")
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, name := range []string{"资料/章节/说明.txt", "空文件夹/", "资料/归档.zip"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := entry.Write([]byte("data")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	upload := func(name string, data []byte) string {
		t.Helper()
		var file map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, name, data), &file)
		return file["id"]
	}
	id := upload("资料.ZIP", buf.Bytes())
	if _, err := f.app.db.Exec("UPDATE files SET mime='application/octet-stream' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	meta := func(id string) fileMetadata {
		t.Helper()
		var result []fileMetadata
		f.request(reader.client, "POST", "/api/files/metadata", 200, []string{id}, &result)
		return result[0]
	}
	if file := meta(id); file.Preview != "zip" || file.MIME != "application/zip" {
		t.Fatal(file)
	}
	path := "/api/files/" + id + "/zip"
	var entries []archiveEntry
	f.request(reader.client, "GET", path, 200, nil, &entries)
	if len(entries) != 3 || entries[0].Name != "资料/章节/说明.txt" || entries[0].Size != 4 || !entries[1].Directory || entries[2].Name != "资料/归档.zip" {
		t.Fatal(entries)
	}
	for _, query := range []string{"?preview=1", "?download=1"} {
		r := httptest.NewRequest(http.MethodGet, "http://knovia.test/files/"+id+query, nil)
		for _, cookie := range reader.client.Jar.Cookies(r.URL) {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || !bytes.Equal(w.Body.Bytes(), buf.Bytes()) {
			t.Fatal("ZIP download changed")
		}
	}
	f.request(outsider.client, "GET", path, 404, nil, nil)
	f.request(browser(t), "GET", path, 401, nil, nil)

	doc := upload("提案.docx", buf.Bytes())
	if meta(doc).Preview == "zip" {
		t.Fatal("Office file classified as a ZIP attachment")
	}
	f.request(reader.client, "GET", "/api/files/"+doc+"/zip", 422, nil, nil)
	damaged := upload("损坏.zip", buf.Bytes()[:32])
	f.request(reader.client, "GET", "/api/files/"+damaged+"/zip", 422, nil, nil)
	buf.Reset()
	if err := zip.NewWriter(&buf).Close(); err != nil {
		t.Fatal(err)
	}
	empty := upload("empty.zip", buf.Bytes())
	if got := f.request(reader.client, "GET", "/api/files/"+empty+"/zip", 200, nil, nil); strings.TrimSpace(string(got)) != "[]" {
		t.Fatalf("empty directory = %s", got)
	}
	buf.Reset()
	writer = zip.NewWriter(&buf)
	for range maxArchiveEntries + 1 {
		if _, err := writer.Create("folder/"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	large := upload("many.zip", buf.Bytes())
	f.request(reader.client, "GET", "/api/files/"+large+"/zip", 422, nil, nil)
	f.request(reader.client, "GET", "/files/"+large+"?download=1", 200, nil, nil)
}
