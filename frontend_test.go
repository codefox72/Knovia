package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"local/knovia/internal/knovia"
)

func TestEmbeddedAssets(t *testing.T) {
	assets, err := fs.Sub(frontend, "dist")
	if err != nil {
		t.Fatal(err)
	}
	app, err := knovia.OpenWithOptions(filepath.Join(t.TempDir(), "site.db"), assets, knovia.Options{BasePath: "/wiki"})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	request := func(path, encoding, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/wiki/"+path, nil)
		if encoding != "" {
			r.Header.Set("Accept-Encoding", encoding)
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	index := request("", "gzip", "")
	if index.Code != 200 || index.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(index.Body.String(), `<base href="/wiki/">`) {
		t.Fatal("entry must remain private and localized")
	}
	paths := regexp.MustCompile(`assets/[^" ]+\.(js|css)"`).FindAllString(index.Body.String(), -1)
	if len(paths) < 2 {
		t.Fatal("missing local JS or CSS")
	}
	total := 0
	for _, match := range paths {
		path := strings.TrimSuffix(match, `"`)
		plain, compressed := request(path, "", ""), request(path, "br, gzip", "")
		if plain.Code != 200 || compressed.Code != 200 || compressed.Header().Get("Content-Encoding") != "gzip" || plain.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s: expected gzip and identity variants", path)
		}
		total += compressed.Body.Len()
		for _, r := range []*httptest.ResponseRecorder{plain, compressed} {
			h := r.Header()
			if h.Get("Vary") != "Accept-Encoding" || h.Get("Cache-Control") != "public, max-age=31536000, immutable" || h.Get("ETag") == "" || h.Get("Content-Type") != plain.Header().Get("Content-Type") {
				t.Fatalf("%s headers: %v", path, h)
			}
		}
		tag := compressed.Header().Get("ETag")
		if request(path, "gzip", tag).Code != 304 || request(path, "identity", tag).Code != 200 {
			t.Fatalf("wrong validators for %s", path)
		}
		z, err := gzip.NewReader(compressed.Body)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(z)
		z.Close()
		if err != nil || !bytes.Equal(decoded, plain.Body.Bytes()) {
			t.Fatalf("compressed %s differs: %v", path, err)
		}
		for _, encoding := range []string{"gzip;q=0, *;q=1", "br", "gzip;q=0.1, identity;q=1"} {
			if req := request(path, encoding, ""); !bytes.Equal(req.Body.Bytes(), decoded) {
				t.Fatalf("expected original with %s", encoding)
			}
		}
	}
	if total > 500000 {
		t.Fatalf("entry JS and CSS: %d gzip bytes, limit 500 KB", total)
	}
	t.Logf("entry JS and CSS: %d gzip bytes", total)
	for _, path := range []string{"assets/drawio/?embed=1", "assets/drawio/js/PreConfig.js", "assets/office/viewer.html", "assets/knovia-192.png"} {
		r := request(path, "gzip", "")
		if r.Code != 200 || r.Header().Get("Cache-Control") != "no-cache" || r.Header().Get("ETag") == "" || request(path, "gzip", r.Header().Get("ETag")).Code != 304 {
			t.Fatalf("fixed URL %q must revalidate: %v", path, r.Header())
		}
		if !strings.HasSuffix(path, ".png") && (!strings.Contains(r.Header().Get("Content-Security-Policy"), "sandbox") || r.Header().Get("X-Frame-Options") != "SAMEORIGIN") {
			t.Fatalf("missing preview protections on %s", path)
		}
	}
	for _, path := range []string{"assets/missing-ABCD1234.js", "static.json", "gzip/assets/office/viewer.js"} {
		if r := request(path, "gzip", ""); r.Code != 404 || strings.Contains(r.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("unexpected cache or response for %s", path)
		}
	}
	if r := request("api/session", "gzip", ""); r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("session should not be cached")
	}
}
