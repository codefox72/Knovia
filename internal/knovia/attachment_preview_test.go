package knovia

import (
	"archive/zip"
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAttachmentMetadataAndInlinePreviewCheckCurrentAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "reader", space.ID)
	outsider := addPermissionAccount(f, "outsider", 0)
	page := f.page(space.ID, 0, "正文附件")
	var ids []string
	for _, sample := range []struct {
		name, content, preview, kind string
	}{
		{"文档.pdf", "%PDF-1.7\nsample", "pdf", "application/pdf"},
		{"录音.wav", "RIFF\x00\x00\x00\x00WAVEfmt ", "audio", "audio/wav"},
		{"视频.mp4", "\x00\x00\x00\x10ftypmp42\x00\x00\x00\x00", "video", "video/mp4"},
		{"未知.pdf", "<html>unsafe</html>", "", "text/html; charset=utf-8"},
		{"使用说明.TXT", "<html>字面内容</html>", "text", "text/plain"},
		{"交接.md", "# 交接\n\n详情", "markdown", "text/markdown"},
		{"旧笔记.Markdown", "\xff\xfe#\x00 \x00", "markdown", "text/markdown"},
		{"中文.txt", "\xd6\xd0\xce\xc4", "text", "text/plain"},
		{"二进制.txt", "\x00\x01\x02\x03", "", "application/octet-stream"},
		{"其他.log", "some text", "text", "text/plain"},
		{"config.json", "{\"key\":true}", "text", "text/plain"},
		{"no-extension", "plain words", "text", "text/plain"},
		{"script.js", "alert('xss')", "text", "text/plain"},
		{"report.html", "<html><script>alert(1)</script></html>", "text", "text/plain"},
		{"raw.xml", "<?xml version=\"1.0\"?><test/>", "text", "text/plain"},
		{"中文.csv", "\xff\xfe\x2d\x4e\x87\x65", "text", "text/plain"},
	} {
		var file map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, sample.name, []byte(sample.content)), &file)
		ids = append(ids, file["id"])
		var metadata []fileMetadata
		f.request(member.client, "POST", "/api/files/metadata", 200, []string{file["id"], file["id"]}, &metadata)
		if len(metadata) != 1 || metadata[0].Name != sample.name || metadata[0].Size != int64(len(sample.content)) ||
			metadata[0].Preview != sample.preview || metadata[0].MIME != sample.kind {
			t.Fatalf("%s metadata = %+v", sample.name, metadata)
		}
		for _, query := range []string{"?preview=1", "?download=1"} {
			r := httptest.NewRequest(http.MethodGet, "http://knovia.test"+file["url"]+query, nil)
			for _, c := range member.client.Jar.Cookies(r.URL) {
				r.AddCookie(c)
			}
			r.Header.Set("Range", "bytes=0-3")
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, r)
			mode, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
			inline := query == "?preview=1" && sample.preview != ""
			if inline && (sample.preview == "text" || sample.preview == "markdown") && w.Header().Get("Content-Type") != "text/plain" {
				t.Fatalf("%s inline content type = %q", sample.name, w.Header().Get("Content-Type"))
			}
			if err != nil || (mode == "inline") != inline || params["filename"] != sample.name ||
				w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), []byte(sample.content[:4])) {
				t.Fatalf("%s %s %d %q: %v", sample.name, query, w.Code, mode, err)
			}
			if inline && sample.preview == "pdf" && w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
				t.Fatal("PDF iframe denied")
			}
		}
	}
	var metadata []fileMetadata
	f.request(outsider.client, "POST", "/api/files/metadata", 200, ids, &metadata)
	if len(metadata) != 0 {
		t.Fatalf("unauthorized metadata: %+v", metadata)
	}
	for _, id := range ids {
		f.request(outsider.client, "GET", "/files/"+id+"?preview=1", 404, nil, nil)
	}
	f.request(browser(t), "POST", "/api/files/metadata", 401, ids, nil)
	f.request(member.client, "POST", "/api/files/metadata", 200, []string{ids[2], strings.Repeat("a", 64), ids[0], ids[2]}, &metadata)
	if len(metadata) != 2 || metadata[0].ID != ids[2] || metadata[1].ID != ids[0] {
		t.Fatalf("file order: %+v", metadata)
	}
}

func TestOfficePreviewChecksPackageContentsAndSize(t *testing.T) {
	for _, tc := range []struct {
		name  string
		part  string
		size  uint64
		flags uint16
		want  bool
	}{
		{"document", "word/document.xml", 32, 0, true},
		{"renamed workbook", "xl/workbook.xml", 32, 0, false},
		{"encrypted document", "word/document.xml", 32, 1, false},
		{"oversized document", "word/document.xml", 129 << 20, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			writer := zip.NewWriter(&buf)
			for _, part := range []string{"[Content_Types].xml", tc.part} {
				_, err := writer.CreateRaw(&zip.FileHeader{Name: part, UncompressedSize64: tc.size, Flags: tc.flags})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if got := previewableOfficePackage(bytes.NewReader(buf.Bytes()), int64(buf.Len()), "word/document.xml"); got != tc.want {
				t.Fatalf("previewable = %v, want %v", got, tc.want)
			}
		})
	}
}
