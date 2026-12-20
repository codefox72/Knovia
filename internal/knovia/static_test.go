package knovia

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestStaticVariants(t *testing.T) {
	files := fstest.MapFS{
		"static.json":    {Data: []byte(`{"assets/file.js":{"tag":"plain","gzip":"encoded","immutable":true}}`)},
		"assets/file.js": {Data: []byte("original")},
		"gzip/encoded":   {Data: []byte("zipped")},
	}
	serve := staticFiles(files)
	for _, tt := range []struct {
		method, encoding, span string
		status                 int
		body, codec, length    string
	}{
		{"GET", "GZIP;Q=1.0", "", 200, "zipped", "gzip", "6"},
		{"GET", "*", "", 200, "zipped", "gzip", "6"},
		{"GET", "gzip;q=abc", "", 200, "original", "", "8"},
		{"GET", "br, gzip;q=0", "", 200, "original", "", "8"},
		{"GET", "br, gzip;q=0.5", "", 200, "zipped", "gzip", "6"},
		{"GET", "gzip", "bytes=1-3", 206, "rig", "", "3"},
		{"HEAD", "gzip", "", 200, "", "gzip", "6"},
	} {
		r := httptest.NewRequest(tt.method, "/assets/file.js", nil)
		r.Header.Set("Accept-Encoding", tt.encoding)
		if tt.span != "" {
			r.Header.Set("Range", tt.span)
		}
		w := httptest.NewRecorder()
		serve.ServeHTTP(w, r)
		if w.Code != tt.status || w.Body.String() != tt.body || w.Header().Get("Content-Encoding") != tt.codec || w.Header().Get("Content-Length") != tt.length {
			t.Errorf("%v: got %d, %q, %v", tt, w.Code, w.Body.String(), w.Header())
		}
	}
	precondition := httptest.NewRequest(http.MethodGet, "/assets/file.js", nil)
	precondition.Header.Set("Accept-Encoding", "gzip")
	precondition.Header.Set("If-Match", `"old"`)
	res := httptest.NewRecorder()
	serve.ServeHTTP(res, precondition)
	if res.Code != 412 || res.Header().Get("Content-Length") != "" || res.Header().Get("Content-Encoding") != "" {
		t.Errorf("empty precondition response: %d %v", res.Code, res.Header())
	}
	delete(files, "gzip/encoded")
	r := httptest.NewRequest(http.MethodGet, "/assets/file.js", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	serve.ServeHTTP(w, r)
	if w.Body.String() != "original" || w.Header().Get("Content-Encoding") != "" {
		t.Fatal("missing variant should fall back to original")
	}
}
