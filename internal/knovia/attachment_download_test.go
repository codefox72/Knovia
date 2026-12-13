package knovia

import (
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestImageAttachmentDownload(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "附件下载")
	const name = "示例 图片.png"
	image := []byte("\x89PNG\r\n\x1a\n")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", http.StatusCreated, uploadBody(t, name, image), &file)
	fileURL := file["url"]
	downloadURL := fileURL + "?download=1"

	check := func(client *http.Client, path string, status int, disposition string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://knovia.test"+path, nil)
		for _, cookie := range client.Jar.Cookies(request.URL) {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		f.app.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("GET %s returned %d, want %d", path, response.Code, status)
		}
		if status != http.StatusOK {
			return
		}
		header := response.Header().Get("Content-Disposition")
		mode, params, err := mime.ParseMediaType(header)
		if err != nil || mode != disposition || params["filename"] != name {
			t.Fatalf("GET %s disposition = %q, want %s with filename %q", path, header, disposition, name)
		}
		if response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), image) {
			t.Fatalf("GET %s did not return the original PNG", path)
		}
	}

	check(f.admin, fileURL, http.StatusOK, "inline")
	check(f.member, downloadURL, http.StatusUnauthorized, "")
	check(f.admin, downloadURL, http.StatusOK, "attachment")
	f.request(f.admin, "PATCH", page.api(), http.StatusOK, map[string]bool{"public": true}, &page)
	public := publicChapterPath(page.ShareID, page.ID) + fileURL
	check(f.member, public, http.StatusNotFound, "")
	check(f.member, downloadURL, http.StatusUnauthorized, "")
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p><img src="` + fileURL + `"></p>`}, nil)
	check(f.member, public, http.StatusOK, "inline")
	check(f.member, public+"?download=1", http.StatusOK, "attachment")
}
