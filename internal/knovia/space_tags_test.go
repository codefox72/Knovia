package knovia

import (
	"net/url"
	"strings"
	"testing"
)

const manageTags = "/api/spaces/1/tags"

func TestSpaceTagManager(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	a, b, c := f.page(1, 0, "first"), f.page(1, 0, "second"), f.page(1, 0, "restore")
	set := func(page Page, tags string) {
		f.request(f.admin, "PATCH", page.api(), 200, map[string]string{"tags": tags}, nil)
	}
	set(a, "运维，运维手册, Docs, docs")
	set(b, "运维")
	set(c, "运维")
	f.request(f.admin, "PATCH", c.api(), 200, map[string]any{"deleted": true}, nil)
	f.request(f.member, "GET", manageTags, 404, nil, nil)
	var inventory struct {
		Items []struct {
			Name  string
			Count int
		}
	}
	f.request(f.admin, "GET", manageTags, 200, nil, &inventory)
	if len(inventory.Items) != 3 || inventory.Items[0].Name != "Docs" || inventory.Items[0].Count != 1 {
		t.Fatalf("unexpected inventory %+v", inventory)
	}
	action := map[string]any{"from": "运维", "to": "运维手册", "userId": 1}
	var preview struct {
		Token                string
		Affected, Duplicates int
		Pages                []struct{ ID int64 }
	}
	f.request(f.admin, "POST", manageTags, 200, action, &preview)
	if preview.Affected != 2 || len(preview.Pages) != 2 || preview.Duplicates != 1 || preview.Token == "" {
		t.Fatalf("preview %+v", preview)
	}
	action["token"] = preview.Token
	f.request(f.member, "PUT", manageTags, 404, action, nil)
	set(b, "运维,other")
	f.request(f.admin, "PUT", manageTags, 409, action, nil)
	f.request(f.admin, "GET", a.api(), 200, nil, &a)
	if !hasPageTag(pageTags(a.Tags), "运维") {
		t.Fatal("stale action changed a page")
	}
	delete(action, "token")
	f.request(f.admin, "POST", manageTags, 200, action, &preview)
	action["token"] = preview.Token
	f.request(f.admin, "PUT", manageTags, 200, action, nil)
	f.request(f.admin, "GET", a.api(), 200, nil, &a)
	if a.Tags != "运维手册, Docs" {
		t.Fatal(a.Tags)
	}
	f.request(f.admin, "PATCH", c.api(), 200, map[string]any{"deleted": false}, &c)
	if c.Tags != "运维手册" {
		t.Fatal("restore: " + c.Tags)
	}
	var found []documentSearchHit
	q := "/api/search?space=1&exactTag=1&tag=" + url.QueryEscape("运维")
	f.request(f.admin, "GET", q, 200, nil, &found)
	if len(found) != 3 {
		t.Fatalf("old filter matched %d", len(found))
	}
	var paged struct{ Results []documentSearchHit }
	f.request(f.admin, "GET", q+"&paged=1", 200, nil, &paged)
	if len(paged.Results) != 3 {
		t.Fatalf("paged old filter matched %d", len(paged.Results))
	}
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='space.tags.merge' AND fields='tags'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("audit %d: %v", count, err)
	}
}

func TestSpaceTagRenameDeleteAndPermissions(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "scope")
	other := permissionScenarioSpace(f, "none")
	outside := f.page(other.ID, 0, "other")
	for _, page := range []Page{p, outside} {
		f.request(f.admin, "PATCH", page.api(), 200, map[string]string{"tags": "V1,guide"}, nil)
	}
	for _, bad := range []string{"a,b", "a，b", strings.Repeat("a", 101), "\nname", " "} {
		f.request(f.admin, "POST", manageTags, 400, map[string]any{"from": "V1", "to": bad, "userId": 1}, nil)
	}
	for _, action := range []map[string]any{
		{"from": "V1", "to": "Release Notes", "userId": 1},
		{"from": "release-notes", "remove": true, "userId": 1},
	} {
		var preview struct{ Token string }
		f.request(f.admin, "POST", manageTags, 200, action, &preview)
		action["token"] = preview.Token
		f.request(f.admin, "PUT", manageTags, 200, action, nil)
	}
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	f.request(f.admin, "GET", outside.api(), 200, nil, &outside)
	if p.Tags != "guide" || outside.Tags != "V1,guide" {
		t.Fatalf("unexpected tags %q / %q", p.Tags, outside.Tags)
	}
}

func TestTagAdminLossCancelsChange(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "keep")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"tags": "Old"}, nil)
	action := map[string]any{"from": "Old", "to": "New", "userId": 1}
	var preview struct{ Token string }
	f.request(f.admin, "POST", manageTags, 200, action, &preview)
	action["token"] = preview.Token
	action["userId"] = 99
	f.request(f.admin, "PUT", manageTags, 404, action, nil)
	action["userId"] = 1
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=1 AND user_id=1"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", manageTags, 404, action, nil)
	var tags string
	if err := f.app.db.QueryRow("SELECT tags FROM pages WHERE id=?", p.ID).Scan(&tags); err != nil || tags != "Old" {
		t.Fatalf("changed %q: %v", tags, err)
	}
}
