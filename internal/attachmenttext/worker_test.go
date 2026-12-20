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
		{".docm", []byte("ignored"), "unsupported"},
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
