package knovia

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageResponseEncoding(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "手册")
	get := func(encoding, scope string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", fmt.Sprintf("http://knovia.test:%d", 8000+f.generation)+p.api(), nil)
		for _, cookie := range f.admin.Jar.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		req.Header.Set("Accept-Encoding", encoding)
		if scope != "" {
			req.Header.Set("X-Knovia-Workspace", scope)
		}
		rec := httptest.NewRecorder()
		f.app.ServeHTTP(rec, req)
		if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(rec.Header())
		}
		return rec
	}
	const scope = "knovia.1."
	if small := get("gzip", scope); small.Code != 200 || small.Header().Get("Content-Encoding") != "" {
		t.Fatal(small.Code, small.Header())
	}
	body := strings.Repeat("重复的长文示例 mixed text\n", 1900)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>" + body + "</p>", Body: body}, nil)
	plain := get("identity", scope)
	if plain.Code != 200 || plain.Body.Len() < 80000 {
		t.Fatal(plain.Code, plain.Body.Len())
	}
	for _, encoding := range []string{"", "gzip;q=0, *", "identity, gzip;q=0.5"} {
		if rec := get(encoding, scope); !bytes.Equal(plain.Body.Bytes(), rec.Body.Bytes()) {
			t.Fatal(encoding, rec.Code)
		}
	}
	for range 2 {
		rec := get("br,gzip", scope)
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Accept-Encoding") || rec.Body.Len() >= plain.Body.Len()/3 {
			t.Fatal(rec.Code, rec.Header(), rec.Body.Len(), plain.Body.Len())
		}
		z, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(z)
		if err != nil || !bytes.Equal(decoded, plain.Body.Bytes()) {
			t.Fatal(err, len(decoded))
		}
		z.Close()
	}
	t.Run("busy encoders fall back immediately", func(t *testing.T) {
		for range cap(pageEncoders) {
			pageEncoders <- struct{}{}
			defer func() { <-pageEncoders }()
		}
		if busy := get("gzip", scope); busy.Header().Get("Content-Encoding") != "" || !bytes.Equal(busy.Body.Bytes(), plain.Body.Bytes()) {
			t.Fatal(busy.Code)
		}
	})
	if legacy := get("gzip", ""); legacy.Header().Get("Content-Encoding") != "" {
		t.Fatal("legacy response compressed")
	}
	if wrong := get("gzip", "knovia.2."); wrong.Code != 404 || wrong.Header().Get("Content-Encoding") != "" {
		t.Fatal(wrong.Code)
	}
	share := testShare(f, f.admin, p, false, false)
	rec := get("gzip", scope)
	if rec.Header().Get("Content-Encoding") != "" || !strings.Contains(rec.Body.String(), share.Token) {
		t.Fatal(rec.Code, rec.Header())
	}
}

func TestPageResponsePreservesExcludedResponses(t *testing.T) {
	for _, tc := range []struct {
		name, method, byteRange, encoding string
		deleted                           bool
	}{
		{name: "range", method: "GET", byteRange: "bytes=0-40"},
		{name: "head", method: "HEAD"},
		{name: "trash", method: "GET", deleted: true},
		{name: "already encoded", method: "GET", encoding: "br"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/pages/1", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			req.Header.Set("X-Knovia-Workspace", "knovia.1.")
			if tc.byteRange != "" {
				req.Header.Set("Range", tc.byteRange)
			}
			w := httptest.NewRecorder()
			if tc.encoding != "" {
				w.Header().Set("Content-Encoding", tc.encoding)
			}
			page := Page{HTML: strings.Repeat("abc", 4096), Deleted: tc.deleted}
			if sendCompressedPage(w, req, page) || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != tc.encoding {
				t.Fatal(w.Header(), w.Body.Len())
			}
		})
	}
}
