package knovia

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenKnoviaDirectoryUsesExistingDatabase(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "已有文档")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(f.dir, "knovia.db")
	previous := filepath.Join(f.dir, "wiki.db")
	if err := os.Rename(current, previous); err != nil {
		t.Fatal(err)
	}
	legacy, err := Open(previous, nil)
	if err != nil {
		t.Fatal(err)
	}
	if another, err := OpenDataDirectory(f.dir, nil, Options{}); err == nil {
		another.Close()
		legacy.Close()
		t.Fatal("opened data directory while the previous database was locked")
	}
	if another, err := Open(current, nil); err == nil {
		another.Close()
		legacy.Close()
		t.Fatal("database filename bypassed the data directory lock")
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	f.app, err = OpenDataDirectory(f.dir, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(current); !os.IsNotExist(err) {
		t.Fatalf("created a second database: %v", err)
	}
	var got Page
	f.request(f.admin, "GET", page.api(), 200, nil, &got)
	if got.Title != page.Title {
		t.Fatalf("opened the wrong database: %+v", got)
	}
}

func TestLegacySessionMaySignOutAfterRename(t *testing.T) {
	f := setupFixture(t)
	address, err := url.Parse("http://knovia.test:8001/")
	if err != nil {
		t.Fatal(err)
	}
	cookies := f.admin.Jar.Cookies(address)
	if len(cookies) != 1 || cookies[0].Name != "knovia_session" {
		t.Fatalf("unexpected login cookies: %v", cookies)
	}
	legacy := browser(t)
	old := &http.Cookie{Name: "wiki_session", Value: cookies[0].Value, Path: "/"}
	legacy.Jar.SetCookies(address, []*http.Cookie{old})
	f.request(legacy, "GET", "/api/spaces", 200, nil, nil)
	f.request(legacy, "POST", "/api/logout", 200, nil, nil)
	legacy.Jar.SetCookies(address, []*http.Cookie{old})
	f.request(legacy, "GET", "/api/spaces", 401, nil, nil)
}
