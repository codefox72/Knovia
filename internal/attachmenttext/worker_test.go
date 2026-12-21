package attachmenttext

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"
	"time"
)

func TestExtractionLimitsRejectWholeDocument(t *testing.T) {
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for _, name := range []string{"word/document.xml", "word/media/other", "[Content_Types].xml"} {
		if _, err := z.CreateRaw(&zip.FileHeader{Name: name, UncompressedSize64: 40 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		format string
		data   []byte
		reason string
	}{
		{".docx", archive.Bytes(), "limit"},
		{".txt", bytes.Repeat([]byte("text\n"), 50_001), "limit"},
		{".pdf", []byte("%PDF-1.7\ntruncated"), "invalid"},
		{".txt", []byte("ordinary text\x00binary"), "encoding"},
		{".docm", []byte("PK\x03\x04ignored"), "unsupported"},
	} {
		got := Extract(t.Context(), tc.format, tc.data)
		if got.Reason != tc.reason || got.Text != "" || len(got.Marks) > 0 {
			t.Fatalf("format %s expected %s, got %s with %d bytes", tc.format, tc.reason, got.Reason, len(got.Text))
		}
	}
}

func TestExtractionWorkerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if got := Extract(ctx, ".pdf", []byte("%PDF-1.7")); got.Reason != "timeout" || got.Text != "" {
		t.Fatalf("expired extraction returned %+v", got)
	}
}

func TestTextDetection(t *testing.T) {
	for _, tt := range []struct{ ext, data, word string }{
		{".json", "\ufeff{\r\n\r\n  \"key\": \"库存\"\r\n}", "库存"},
		{".bin", "some readable text", "readable"},
		{"", "No extension", "extension"},
		{".go", "func main(){}", "main"},
		{".html", "<html><script>x</script></html>", "<script>"},
		{".log", "\xff\xfe\x2d\x4e\x87\x65", "中文"},
		{".yaml", "\xfe\xff\x4e\x2d\x65\x87", "中文"},
		{".csv", "\xd6\xd0\xce\xc4", "中文"},
		{".csv", "a\x00b\x00c\x00d\x00", "abcd"},
	} {
		got := Extract(t.Context(), tt.ext, []byte(tt.data))
		if got.Reason != "" || !bytes.Contains([]byte(got.Text), []byte(tt.word)) || len(got.Marks) == 0 || tt.ext == ".json" && got.Marks[1].Line != 3 {
			t.Errorf("%s: %+v", tt.ext, got)
		}
	}
	for _, data := range []string{"\x00abc\x00foo", "GIF89aNotText", "PK\x03\x04", "\xff\xfe\x00\xd8", "\xef\xbb\xbf\x81", "\x7fELFbinary", "a\x01b", "%PDF-1.7\n", "\xff\x81", "A\x00\x00\x00"} {
		if got := Extract(t.Context(), ".json", []byte(data)); got.Reason == "" || got.Text != "" {
			t.Errorf("accepted non-text %q", data)
		}
	}
}
