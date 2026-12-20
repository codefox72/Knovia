package knovia

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthLimitBoundaries(t *testing.T) {
	a, err := newAuthLimits("127.0.0.1/32, 2001:db8::1/128")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/login", nil)
	r.Header.Set("X-Real-IP", "192.0.2.3")
	r.RemoteAddr = "192.0.2.4:30000"
	if a.client(r).String() != "192.0.2.4" {
		t.Fatal("untrusted header")
	}
	r.RemoteAddr = "[::ffff:127.0.0.1]:30000"
	if a.client(r).String() != "192.0.2.3" {
		t.Fatal("trusted proxy")
	}
	r.Header.Add("X-Real-IP", "192.0.2.4")
	if !a.client(r).IsLoopback() {
		t.Fatal("ambiguous header")
	}
	now := time.Now()
	for range 5 {
		if a.take("source", 3*time.Second, 5, now) != 0 {
			t.Fatal("unexpected burst rejection")
		}
	}
	if a.take("source", 3*time.Second, 5, now) != 3*time.Second || a.take("source", 3*time.Second, 5, now.Add(3*time.Second)) != 0 {
		t.Fatal("refill")
	}
	for i := 1; i <= 15; i++ {
		a.record("account", false, now)
		want := time.Duration(0)
		switch {
		case i >= 15:
			want = 15 * time.Minute
		case i >= 10:
			want = 5 * time.Minute
		case i >= 7:
			want = 2 * time.Minute
		case i >= 5:
			want = 30 * time.Second
		}
		if got := a.cooldown("account", now); got != want {
			t.Fatalf("failure %d: got %s, want %s", i, got, want)
		}
		now = now.Add(want)
	}
	a.record("account", true, now)
	if len(a.accounts) != 0 {
		t.Fatal("success did not clear limit")
	}
	a.record("account", false, now)
	a.clean(now.Add(time.Hour))
	if len(a.accounts)+len(a.sources) != 0 {
		t.Fatal("stale buckets")
	}
}

func TestAuthLimitRoutes(t *testing.T) {
	f := setupFixture(t)
	post := func(path, body, ip string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = ip + ":8080"
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s returned %d, want %d: %s", path, w.Code, status, w.Body.String())
		}
		if status == 429 || status == 503 {
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("missing retry hint")
			}
		}
		return w
	}
	for i := range 5 {
		post("/api/login", `{"email":" ADMIN@example.test ","password":"invalid"}`, fmt.Sprintf("192.0.2.%d", i+1), 401)
	}
	post("/api/login", `{"email":"admin@example.test","password":"admin secret"}`, "192.0.2.100", 429)
	post("/api/login", `{"email":"`+strings.Repeat("a", 8192)+`"}`, "192.0.2.101", 400)
	for range 5 {
		post("/api/login", "{", "192.0.2.102", 400)
	}
	post("/api/login", "{", "192.0.2.102", 429)
	a := f.app.auth
	for range cap(a.slots) {
		a.slots <- struct{}{}
	}
	defer func() {
		for range cap(a.slots) {
			<-a.slots
		}
	}()
	post("/api/login", `{"email":"unknown@example.test","password":"invalid"}`, "192.0.2.103", 503)
	post("/api/setup", "{}", "192.0.2.103", 409)
	if _, err := a.hash("strong password"); err != errPasswordBusy {
		t.Fatal(err)
	}
}

func TestSetupRequiresLocalPeer(t *testing.T) {
	s, err := OpenWithOptions(filepath.Join(t.TempDir(), "test.db"), nil, Options{LocalSetupOnly: true, TrustedProxies: "127.0.0.1/32"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := httptest.NewRequest("POST", "/api/setup", strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:8080"
	r.Header.Set("X-Real-IP", "192.0.2.2")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestPublicShareUsesOnlyOneReader(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Public")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "test.txt", []byte("hello")), &file)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p><a href="` + file["url"] + `">hello</a></p>`}, nil)
	share := testShare(f, f.admin, page, false, false)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// Hold the only writer and all but one reader. A nested pool acquisition
	// would prevent anonymous and logged-in readers from completing.
	writer, err := f.app.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for range f.app.readers.Stats().MaxOpenConnections - 1 {
		reader, err := f.app.readers.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
	}
	entry := httptest.NewRequestWithContext(ctx, http.MethodGet, "/share/"+share.Token, nil)
	if err = f.app.shareEntryHeaders(httptest.NewRecorder(), entry); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/public/" + share.Token, publicChapterPath(share.Token, page.ID) + file["url"]} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://knovia.test:8001"+path, nil)
		for _, cookie := range f.admin.Jar.Cookies(r.URL) {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Code != 200 || ctx.Err() != nil {
			t.Fatalf("share status %d: %v", w.Code, ctx.Err())
		}
	}
}
