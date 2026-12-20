package knovia

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectoryRevalidation(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	p := f.page(1, 0, "visible")
	get := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://knovia.test/api/pages?space=1&trash=0", nil)
		r.Header.Set("If-None-Match", tag)
		for _, c := range f.member.Jar.Cookies(r.URL) {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Error("directory must stay private")
		}
		return w
	}
	first := get("")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || !strings.Contains(first.Body.String(), "visible") {
		t.Fatalf("missing private directory validator: %d %s", first.Code, first.Body)
	}
	if same := get(tag); same.Code != 304 || same.Body.Len() != 0 || same.Header().Get("ETag") != tag {
		t.Fatalf("unchanged directory: %d %s", same.Code, same.Body)
	}
	f.page(1, 0, "added")
	changed := get(tag)
	if changed.Code != 200 || changed.Header().Get("ETag") == tag || !strings.Contains(changed.Body.String(), "added") {
		t.Fatal("new entry did not invalidate list")
	}
	f.request(f.admin, "PUT", p.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	hidden := get(changed.Header().Get("ETag"))
	if hidden.Code != 200 || strings.Contains(hidden.Body.String(), "visible") || !strings.Contains(hidden.Body.String(), "added") {
		t.Fatalf("revocation used old list: %d %s", hidden.Code, hidden.Body)
	}
	if _, err := f.app.db.Exec("DELETE FROM sessions WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	if denied := get(hidden.Header().Get("ETag")); denied.Code != 401 || denied.Header().Get("ETag") != "" {
		t.Fatalf("expected revoked session, got %d", denied.Code)
	}
}
