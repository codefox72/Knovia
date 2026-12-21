package knovia

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const shortcutPath = "/api/spaces/1/shortcuts"

type shortcutResponse struct {
	UserID     int64
	Manageable bool
	Revision   int64
	Items      []struct {
		PageID     int64
		Title, URL string
		Broken     bool
	}
}

func shortcutChange(revision int, items ...map[string]any) map[string]any {
	return map[string]any{"userId": 1, "revision": revision, "items": items}
}

func TestSpaceShortcutsPermissions(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	first := f.page(1, 0, "Duplicate")
	parent := f.page(1, 0, "Restricted parent")
	second := f.page(1, parent.ID, "Duplicate")
	var copy Page
	f.request(f.admin, "POST", first.api()+"/copy", 201, map[string]int{"space": 1}, &copy)
	entry := func(page Page) map[string]any { return map[string]any{"pageId": page.ID} }
	link := map[string]any{"title": "Staff", "url": "https://intranet.test:8443/staff"}
	save := shortcutChange(0, entry(second), link, entry(first), entry(copy))
	f.request(browser(t), "GET", shortcutPath, 401, nil, nil)
	f.request(f.member, "GET", shortcutPath, 404, nil, nil)
	f.allowDefaultPages(member, "edit")
	save["userId"] = member
	f.request(f.member, "PUT", shortcutPath, 404, save, nil)
	f.request(f.admin, "PUT", shortcutPath, 400, save, nil)
	save["userId"] = 1
	var manager shortcutResponse
	f.request(f.admin, "PUT", shortcutPath, 200, save, &manager)
	if !manager.Manageable || manager.Revision != 1 || len(manager.Items) != 4 || manager.Items[3].PageID != copy.ID {
		t.Fatalf("bad manager state %+v", manager)
	}
	f.request(f.admin, "PUT", shortcutPath, 409, save, nil)
	f.request(f.admin, "PATCH", second.api(), 200, map[string]string{"title": "Private title"}, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var reader shortcutResponse
	f.request(f.member, "GET", shortcutPath, 200, nil, &reader)
	if reader.UserID != member || reader.Manageable || len(reader.Items) != 4 || reader.Items[0].Title != "Private title" || reader.Items[0].PageID != second.ID || reader.Items[1].URL != link["url"] {
		t.Fatalf("lost order, identity or current title %+v", reader)
	}
	f.request(f.admin, "PUT", parent.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	f.request(f.admin, "PATCH", first.api(), 200, map[string]bool{"deleted": true}, nil)
	reader = shortcutResponse{}
	data := f.request(f.member, "GET", shortcutPath, 200, nil, &reader)
	if len(reader.Items) != 2 || reader.Items[0].Title != "Staff" || reader.Items[1].PageID != copy.ID || strings.Contains(string(data), "Private title") || strings.Contains(string(data), "broken") {
		t.Fatalf("inaccessible entries exposed %s", data)
	}
	manager = shortcutResponse{}
	f.request(f.admin, "GET", shortcutPath, 200, nil, &manager)
	if !manager.Items[2].Broken || manager.Items[2].Title != "" {
		t.Fatalf("missing repair marker %+v", manager)
	}
	f.request(f.admin, "PATCH", first.api(), 200, map[string]bool{"deleted": false}, nil)
	f.request(f.member, "GET", shortcutPath, 200, nil, &reader)
	if len(reader.Items) != 3 || reader.Items[1].PageID != first.ID {
		t.Fatalf("restore %+v", reader)
	}
	f.request(f.admin, "PATCH", first.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", first.api(), 200, nil, nil)
	manager = shortcutResponse{}
	f.request(f.admin, "PUT", shortcutPath, 200, shortcutChange(1, entry(first), link), &manager)
	if !manager.Items[0].Broken {
		t.Fatal("lost repair marker after purge and reorder")
	}
	manager = shortcutResponse{}
	f.request(f.admin, "PUT", shortcutPath, 200, shortcutChange(2, link), &manager)
	if len(manager.Items) != 1 || manager.Items[0].Title != "Staff" {
		t.Fatalf("repair %+v", manager)
	}
	f.request(f.admin, "PUT", shortcutPath, 400, shortcutChange(3, entry(first)), nil)
}

func TestSpaceShortcutsValidation(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	var space Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "Private"}, &space)
	var private Page
	f.request(f.member, "POST", "/api/pages", 201, Page{Space: space.ID, Title: "Another space"}, &private)
	f.request(f.admin, "PUT", fmt.Sprintf("/api/spaces/%d/shortcuts", space.ID), 404, shortcutChange(0, map[string]any{"pageId": private.ID}), nil)
	f.request(f.admin, "PUT", shortcutPath, 400, shortcutChange(0, map[string]any{"pageId": private.ID}), nil)
	target := f.page(1, 0, "Live page")
	for _, raw := range []string{"javascript:alert(1)", "data:text/html,test", "//example.test", "https:///no-host",
		"https://user:secret@example.test/", "https://@example.test", "https://example.test:65536/",
		"http://bad host/", "https://example.test\\@other.test", "https://example.test/\nfoo"} {
		f.request(f.admin, "PUT", shortcutPath, 400, shortcutChange(0, map[string]any{"url": raw, "title": "Bad"}), nil)
	}
	f.request(f.admin, "PUT", shortcutPath, 400, shortcutChange(0, map[string]any{"pageId": target.ID, "url": "https://example.test", "title": "Bad"}), nil)
	var calls atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer external.Close()
	f.app.basePath = "/team/kb"
	for _, route := range []string{"?page=01", "?page=1e0", "index.html?page=01", "?page=0x01", "?page=01&page=1"} {
		f.request(f.admin, "PUT", "/team/kb"+shortcutPath, 400, shortcutChange(0,
			map[string]any{"url": "http://knovia.test:8001/team/kb/" + route, "title": "Private page"}), nil)
	}
	var result shortcutResponse
	f.request(f.admin, "PUT", "/team/kb"+shortcutPath, 200, shortcutChange(0,
		map[string]any{"url": external.URL + "/welcome", "title": " Welcome "},
		map[string]any{"url": fmt.Sprintf("http://knovia.test:8001/team/kb/?page=%d", target.ID), "title": "Stale label"}), &result)
	if len(result.Items) != 2 || result.Items[0].Title != "Welcome" || result.Items[1].PageID != target.ID || result.Items[1].Title != "Live page" || result.Items[1].URL != "" {
		t.Fatalf("expected URL and normalized internal target %+v", result)
	}
	f.request(f.admin, "GET", "/team/kb"+shortcutPath, 200, nil, nil)
	if calls.Load() != 0 {
		t.Fatal("server fetched shortcut")
	}
}
