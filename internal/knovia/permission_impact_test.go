package knovia

import (
	"fmt"
	"strings"
	"testing"
)

type testPermissionImpact struct {
	Preview      string
	Changed      bool
	RevokedLinks int
	PausedLinks  int
	Changes      []struct {
		UserID, PageID int64
		Before, After  string
		TreeEntry      bool
	}
	Kept []struct {
		UserID, PageID int64
		Before, After  string
	}
}

func TestPermissionImpactPreviewDoesNotWriteAndDetectsStaleChanges(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	parent := f.page(1, 0, "Parent")
	child := f.page(1, parent.ID, "Child")
	f.request(f.admin, "PATCH", parent.api(), 200, map[string]bool{"public": true, "descendants": true}, &parent)
	record := testShare(f, f.admin, parent, true, false)
	selectShareChapters(f, f.admin, record.ID, child.ID)
	request := map[string]any{"restricted": true, "defaultRole": "none", "grants": []pageGrant{}}
	var impact testPermissionImpact
	f.request(f.member, "POST", parent.api()+"/permissions/preview", 404, request, nil)
	f.request(f.admin, "POST", parent.api()+"/permissions/preview", 200, request, &impact)
	if !impact.Changed || len(impact.Changes) != 2 || impact.RevokedLinks != 0 || impact.Changes[0].UserID != member || impact.Changes[0].Before != "view" || impact.Changes[0].After != "none" {
		t.Fatalf("incorrect permission preview: %#v", impact)
	}
	f.request(f.member, "GET", child.api(), 200, nil, &child)
	if child.ShareID != "" {
		t.Fatal("reader received a management token")
	}
	f.request(browser(t), "GET", publicChapterPath(parent.ShareID, child.ID), 200, nil, nil)
	grandchild := f.page(1, child.ID, "Grandchild")
	request["preview"] = impact.Preview
	f.request(f.admin, "PUT", parent.api()+"/permissions", 409, request, nil)
	f.request(f.member, "GET", grandchild.api(), 200, nil, nil)
	f.request(f.admin, "POST", parent.api()+"/permissions/preview", 200, request, &impact)
	request["preview"] = impact.Preview
	f.request(f.admin, "PUT", parent.api()+"/permissions", 200, request, nil)
	f.request(f.member, "GET", grandchild.api(), 404, nil, nil)
	f.request(browser(t), "GET", publicChapterPath(parent.ShareID, child.ID), 200, nil, nil)
}

func TestPermissionMigrationPreviewAndConfirmation(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "none")
	page := f.page(1, 0, "Migration")
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "Editors"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "member", "group": 1, "user": member}, nil)
	if _, err := f.app.db.Exec("INSERT INTO space_permission_legacy(space_id) VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", page.api()+"/permissions", 200, pagePermissions{Restricted: true, Grants: []pageGrant{{User: member, Role: "view"}, {Group: 1, Role: "edit"}}}, nil)
	var shown Page
	f.request(f.member, "GET", page.api(), 200, nil, &shown)
	if !shown.Writable {
		t.Fatal("legacy rules changed before approval")
	}
	const endpoint = "/api/spaces/1/permission-policy"
	var impact testPermissionImpact
	f.request(f.member, "POST", endpoint+"/preview", 404, map[string]any{}, nil)
	f.request(f.admin, "POST", endpoint, 409, map[string]any{}, nil)
	f.request(f.admin, "POST", endpoint+"/preview", 200, map[string]any{}, &impact)
	if len(impact.Changes) != 1 || impact.Changes[0].Before != "edit" || impact.Changes[0].After != "view" {
		t.Fatalf("incorrect migration preview: %#v", impact)
	}
	f.request(f.admin, "POST", endpoint, 200, map[string]string{"preview": impact.Preview}, nil)
	f.request(f.member, "GET", page.api(), 200, nil, &shown)
	if shown.Writable {
		t.Fatal("personal setting should take precedence after migration")
	}
}

func TestPagePermissionPreviewIgnoresUnrelatedSharesAndChapters(t *testing.T) {
	f := setupFixture(t)
	f.allowDefaultPages(f.addAccountTestMember(), "edit")
	book := shareTestPage(f, f.member, 1, 0, "已分享的手册")
	chapter := shareTestPage(f, f.member, 1, book.ID, "修改权限的章节")
	unrelated := f.page(1, 0, "独立手册")
	item := testShare(f, f.member, book, true, false)
	var impact permissionImpact
	request := map[string]any{"defaultRole": "none"}
	f.request(f.admin, "POST", chapter.api()+"/permissions/preview", 200, request, &impact)
	if impact.shareImpact != (shareImpact{RemovedLinks: 1}) {
		t.Fatalf("incorrect chapter permission preview: %+v", impact)
	}
	testShare(f, f.admin, unrelated, true, false)
	sibling := shareTestPage(f, f.member, 1, book.ID, "未修改权限的章节")
	request["preview"] = impact.Preview
	f.request(f.admin, "PUT", chapter.api()+"/permissions", 200, request, nil)
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(item.Token, chapter.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(item.Token, sibling.ID), 200, nil, nil)
}

func TestPermissionImpactExplainsSurvivingDescendantAndPermissionSource(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	parent := f.page(1, 0, "Parent")
	child := f.page(1, parent.ID, "Child")
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{
		"restricted": true, "grants": []pageGrant{{User: member, Role: "view"}},
	}, nil)
	request := map[string]any{"restricted": true, "defaultRole": "none", "grants": []pageGrant{}}
	var impact testPermissionImpact
	f.request(f.admin, "POST", parent.api()+"/permissions/preview", 200, request, &impact)
	if len(impact.Changes) != 1 || len(impact.Kept) != 1 || impact.Kept[0].PageID != child.ID || impact.Kept[0].After != "view" {
		t.Fatalf("incorrect surviving descendant preview: %#v", impact)
	}
	request["preview"] = impact.Preview
	f.request(f.admin, "PUT", parent.api()+"/permissions", 200, request, nil)
	var result struct {
		Role   string
		Source struct {
			SourceID    int64
			SourceTitle string
		}
	}
	f.request(f.member, "POST", child.api()+"/permissions/inspect", 404, map[string]int64{"user": member}, nil)
	f.request(f.admin, "POST", child.api()+"/permissions/inspect", 200, map[string]int64{"user": member}, &result)
	if result.Role != "view" || result.Source.SourceID != child.ID || result.Source.SourceTitle != "Child" {
		t.Fatalf("unexpected permission source: %#v", result)
	}
}

func TestPermissionImpactSpaceDefaultAndCrossSpaceMove(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	page := f.page(1, 0, "Move me")
	var target Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "Destination", DefaultRole: "edit"}, &target)
	f.addSpaceMember(target.ID, member)
	settings := fmt.Sprintf("/api/spaces/%d/settings", target.ID)
	f.page(target.ID, 0, "Already there")
	var impact testPermissionImpact
	f.request(f.admin, "POST", settings+"/preview", 200, map[string]string{"defaultRole": "view"}, &impact)
	if len(impact.Changes) != 1 || impact.Changes[0].Before != "edit" || impact.Changes[0].After != "view" {
		t.Fatalf("incorrect space default preview: %#v", impact)
	}
	f.request(f.admin, "POST", settings, 200, map[string]string{"action": "space", "name": target.Name, "defaultRole": "view", "preview": impact.Preview}, nil)
	f.request(f.admin, "POST", settings, 200, map[string]string{"action": "space", "name": target.Name, "defaultRole": "edit"}, nil)
	f.addTestMember("other@example.test", "Other Member", "other secret")
	f.addSpaceMember(1, 3)
	request := map[string]any{"space": target.ID}
	impact = testPermissionImpact{}
	response := f.request(f.member, "POST", page.api()+"/move/preview", 200, request, &impact)
	if !impact.Changed || len(impact.Changes) != 0 || strings.Contains(string(response), "Other Member") {
		t.Fatalf("ordinary editor received an incorrect move preview: %s", response)
	}
	request["preview"] = impact.Preview
	f.request(f.member, "PATCH", page.api(), 200, request, nil)
}

func TestPermissionIndependentlySharedChildMetadataAndFavorites(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "none")
	parent := f.page(1, 0, "Hidden Parent")
	child := f.page(1, parent.ID, "Shared Child")
	var impact testPermissionImpact
	f.request(f.admin, "POST", child.api()+"/permissions/preview", 200, pagePermissions{Restricted: true, Grants: []pageGrant{{User: member, Role: "edit"}}}, &impact)
	if len(impact.Changes) != 1 || !impact.Changes[0].TreeEntry {
		t.Fatalf("missing new entry in permission preview: %#v", impact)
	}
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, pagePermissions{Restricted: true, Grants: []pageGrant{{User: member, Role: "edit"}}}, nil)
	f.request(f.member, "POST", child.api()+"/favorite", 200, nil, nil)
	var favorites []Page
	f.request(f.member, "GET", "/api/favorites", 200, nil, &favorites)
	if len(favorites) != 1 || favorites[0].Parent != 0 {
		t.Errorf("favorite exposes hidden parent: %#v", favorites)
	}
	var renamed Page
	f.request(f.member, "PATCH", child.api(), 200, map[string]string{"title": "Renamed Child"}, &renamed)
	if renamed.Title != "Renamed Child" || renamed.Parent != 0 {
		t.Fatalf("rename response exposes hidden parent or did not update: %#v", renamed)
	}
	f.request(f.member, "PATCH", child.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.member, "PATCH", child.api(), 200, map[string]bool{"deleted": false}, &renamed)
	if renamed.Deleted || renamed.Parent != 0 {
		t.Fatalf("restored child changed logical projection: %#v", renamed)
	}
	f.request(f.member, "PATCH", child.api(), 404, map[string]int64{"parent": 0}, nil)
}

func TestPermissionImpactSpaceKeepsOverridesAndNameOnlySave(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	f.page(1, 0, "Default")
	kept := f.page(1, 0, "Explicit")
	f.request(f.admin, "PUT", kept.api()+"/permissions", 200, map[string]any{"defaultRole": "view"}, nil)
	var impact testPermissionImpact
	f.request(f.admin, "POST", "/api/spaces/1/settings/preview", 200, map[string]string{"defaultRole": "none"}, &impact)
	if len(impact.Changes) != 1 || len(impact.Kept) != 1 || impact.Kept[0].PageID != kept.ID {
		t.Fatalf("incorrect space scope preview: %#v", impact)
	}
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{
		"action": "space", "name": "Renamed", "defaultRole": "none", "preview": impact.Preview,
	}, nil)
	var result struct {
		Spaces []struct{ Name, DefaultRole string }
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "space", "space": 1, "name": "Name only", "nameOnly": true, "defaultRole": "view",
	}, &result)
	if len(result.Spaces) != 1 || result.Spaces[0].Name != "Name only" || result.Spaces[0].DefaultRole != "none" {
		t.Fatalf("name-only save changed the default: %#v", result.Spaces)
	}
}

func TestPermissionImpactRestrictedDestinationPausesAuthorLink(t *testing.T) {
	f := setupFixture(t)
	f.allowDefaultPages(f.addAccountTestMember(), "edit")
	publicPage := shareTestPage(f, f.member, 1, 0, "Public")
	target := f.page(1, 0, "Restricted")
	f.request(f.member, "PATCH", publicPage.api(), 200, map[string]bool{"public": true}, &publicPage)
	f.request(f.admin, "PUT", target.api()+"/permissions", 200, map[string]any{"defaultRole": "none"}, nil)
	publicPath := "/api/public/" + publicPage.ShareID
	f.request(browser(t), "GET", publicPath, 200, nil, nil)
	var impact testPermissionImpact
	f.request(f.admin, "POST", publicPage.api()+"/move/preview", 200, map[string]int64{"parent": target.ID}, &impact)
	if impact.PausedLinks != 1 || impact.RevokedLinks != 0 || !impact.Changed {
		t.Fatalf("incorrect public link impact: %#v", impact)
	}
	f.request(f.admin, "PATCH", publicPage.api(), 400, map[string]any{"parent": target.ID, "preview": impact.Preview, "deleted": true}, nil)
	f.request(f.admin, "PATCH", publicPage.api(), 200, map[string]any{"parent": target.ID, "preview": impact.Preview}, nil)
	f.request(browser(t), "GET", publicPath, 404, nil, nil)
	f.request(f.admin, "PUT", target.api()+"/permissions", 200, map[string]any{"defaultRole": "inherit"}, nil)
	f.request(browser(t), "GET", publicPath, 200, nil, nil)
}
