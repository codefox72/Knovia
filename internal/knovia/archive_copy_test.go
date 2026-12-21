package knovia

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
)

func BenchmarkArchiveSmallFile(b *testing.B) {
	path := b.TempDir() + "/attachment"
	if err := os.WriteFile(path, bytes.Repeat([]byte{'a'}, 512), 0600); err != nil {
		b.Fatal(err)
	}
	input, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer input.Close()
	target := struct{ io.Writer }{io.Discard}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := input.Seek(0, io.SeekStart); err != nil {
			b.Fatal(err)
		}
		n, err := copyArchiveData(b.Context(), target, input)
		if err != nil || n != 512 {
			b.Fatal(n, err)
		}
	}
}

func TestArchiveCopyDoesNotAppendOldBytesAndHonorsCancel(t *testing.T) {
	var out bytes.Buffer
	for _, size := range []int{69001, 0, 17, 1, 32768, 86} {
		out.Reset()
		payload := bytes.Repeat([]byte{byte(size)}, size)
		n, err := copyArchiveData(t.Context(), &out, bytes.NewReader(payload))
		if err != nil || n != int64(size) || !bytes.Equal(out.Bytes(), payload) {
			t.Fatalf("%d copied %d: %v", size, n, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n, err := copyArchiveData(ctx, &out, bytes.NewReader([]byte("never written"))); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
}
