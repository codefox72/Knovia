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

func TestTagMergeRejectsChangedDestinationAndReconcilesIndex(t *testing.T) {
	f := setupFixture(t)
	target := f.page(1, 0, "Docs")
	mixed := f.page(1, 0, "mixed")
	source := f.page(1, 0, "source")
	set := func(page Page, tags string) {
		f.request(f.admin, "PATCH", page.api(), 200, map[string]string{"tags": tags}, nil)
	}
	set(target, "Docs")
	set(mixed, "docs, old")
	set(source, "old")
	f.request(f.admin, "GET", manageTags, 200, nil, nil)
	if _, err := f.app.db.Exec("DELETE FROM page_tag_links WHERE page_id=? AND tag_key='old'", mixed.ID); err != nil {
		t.Fatal(err)
	}
	action := map[string]any{"from": "old", "to": "docs", "userId": 1}
	var p struct {
		Token           string
		Affected, Total int
	}
	f.request(f.admin, "POST", manageTags, 200, action, &p)
	if p.Total != 3 || p.Affected != 2 {
		t.Errorf("preview %+v", p)
	}
	action["token"] = p.Token
	set(f.page(1, 0, "added"), "Docs")
	f.request(f.admin, "PUT", manageTags, 409, action, nil)
	f.request(f.admin, "PUT", manageTags, 409, action, nil)
	var rejected int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE result='rejected' AND fields='tags'").Scan(&rejected); err != nil || rejected != 1 {
		t.Errorf("rejected %d: %v", rejected, err)
	}
	f.request(f.admin, "POST", manageTags, 200, action, &p)
	action["token"] = p.Token
	f.request(f.admin, "PUT", manageTags, 200, action, nil)
	f.request(f.admin, "GET", mixed.api(), 200, nil, &mixed)
	if mixed.Tags != "Docs" {
		t.Fatalf("display %q", mixed.Tags)
	}
}

func TestTagReusingRetiredNameAfterTrash(t *testing.T) {
	f := setupFixture(t)
	for _, remove := range []bool{true, false} {
		name := "old"
		command := map[string]any{"userId": 1, "remove": remove, "from": name}
		if !remove {
			command["to"] = "Next"
		}
		p := f.page(1, 0, "first")
		f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"tags": name}, nil)
		var preview struct{ Token string }
		f.request(f.admin, "POST", manageTags, 200, command, &preview)
		command["token"] = preview.Token
		f.request(f.admin, "PUT", manageTags, 200, command, nil)
		later := f.page(1, 0, "reused")
		f.request(f.admin, "PATCH", later.api()+"/tags", 200, map[string]string{"name": name}, nil)
		f.request(f.admin, "PATCH", later.api(), 200, map[string]bool{"deleted": true}, nil)
		f.request(f.admin, "PATCH", later.api(), 200, map[string]bool{"deleted": false}, &later)
		if later.Tags != name {
			t.Fatalf("new tags changed after restore: %q", later.Tags)
		}
	}
}

func TestTagChangesRequireAuditAndCombinePendingTrashChanges(t *testing.T) {
	f := setupFixture(t)
	active := f.page(1, 0, "active")
	trash := f.page(1, 0, "trash")
	for _, p := range []Page{active, trash} {
		f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"tags": "old"}, nil)
	}
	f.request(f.admin, "PATCH", trash.api(), 200, map[string]bool{"deleted": true}, nil)
	change := func(from, to string, status int) {
		action := map[string]any{"from": from, "to": to, "userId": 1}
		var preview struct {
			Token      string
			TrashCount int
		}
		f.request(f.admin, "POST", manageTags, 200, action, &preview)
		if preview.TrashCount != 1 {
			t.Fatalf("pending pages %d", preview.TrashCount)
		}
		action["token"] = preview.Token
		f.request(f.admin, "PUT", manageTags, status, action, nil)
	}
	if _, err := f.app.db.Exec(`CREATE TRIGGER fail_tag_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	change("old", "cancelled", 500)
	if _, err := f.app.db.Exec("DROP TRIGGER fail_tag_audit"); err != nil {
		t.Fatal(err)
	}
	change("old", "Middle", 200)
	change("Middle", "Final", 200)
	f.request(f.admin, "PATCH", trash.api(), 200, map[string]bool{"deleted": false}, &trash)
	f.request(f.admin, "GET", active.api(), 200, nil, &active)
	if active.Tags != "Final" || trash.Tags != active.Tags {
		t.Fatalf("changes not applied: %+v %+v", active.Tags, trash.Tags)
	}
}
