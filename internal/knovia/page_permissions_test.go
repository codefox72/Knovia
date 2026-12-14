package knovia

import (
	"fmt"
	"strings"
	"testing"
)

func TestInheritedPagePermissionRows(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	root := f.page(1, 0, "薪酬资料")
	child := f.page(1, root.ID, "12 月明细")
	grandchild := f.page(1, child.ID, "工资发放表")
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "财务组"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "其他组"}, nil)
	for _, group := range []int64{1, 2} {
		f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "member", "group": group, "user": member}, nil)
	}
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]any{
		"defaultRole": "none", "restricted": true, "grants": []pageGrant{{User: member, Role: "view"}, {Group: 1, Role: "view"}},
	}, nil)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{
		"defaultRole": "inherit", "restricted": true, "grants": []pageGrant{{Group: 1, Role: "edit"}, {Group: 2, Role: "none"}},
	}, nil)
	var got Page
	f.request(f.member, "GET", grandchild.api(), 200, nil, &got)
	if got.Writable {
		t.Fatal("the inherited personal view must override the nearer group edit")
	}
	var details struct {
		Model            string `json:"model"`
		DefaultRole      string `json:"defaultRole"`
		InheritedDefault struct {
			Role     string `json:"role"`
			SourceID int64  `json:"sourceId"`
		} `json:"inheritedDefault"`
		InheritedGrants []struct {
			pageGrant
			SourceID int64 `json:"sourceId"`
		} `json:"inheritedGrants"`
	}
	f.request(f.admin, "GET", child.api()+"/permissions", 200, nil, &details)
	if details.Model != "inherited" || details.DefaultRole != "inherit" || details.InheritedDefault.Role != "none" || details.InheritedDefault.SourceID != root.ID || len(details.InheritedGrants) != 2 {
		t.Fatalf("child must report the inherited default and original grant rows: %+v", details)
	}
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]any{"defaultRole": "none"}, nil)
	f.request(f.member, "GET", root.api(), 404, nil, nil)
	f.request(f.member, "GET", grandchild.api(), 200, nil, &got)
	if !got.Writable {
		t.Fatal("after removing the personal exception, the strongest group should allow edit")
	}
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{
		"defaultRole": "inherit", "restricted": true, "grants": []pageGrant{{Group: 1, Role: "edit"}, {Group: 2, Role: "edit"}},
	}, nil)
	var inspection struct {
		Role   string `json:"role"`
		Source struct {
			GroupSources []struct {
				Name   string `json:"principalName"`
				PageID int64  `json:"sourceId"`
			} `json:"groupSources"`
		} `json:"source"`
	}
	f.request(f.admin, "POST", grandchild.api()+"/permissions/inspect", 200, map[string]int64{"user": member}, &inspection)
	groups := inspection.Source.GroupSources
	if inspection.Role != "edit" || len(groups) != 2 || groups[0].Name != "财务组" || groups[0].PageID != child.ID || groups[1].Name != "其他组" {
		t.Fatalf("the inspector must expose both groups granting the effective role: %+v", inspection)
	}
	var pages []Page
	f.request(f.member, "GET", fmt.Sprintf("/api/pages?space=%d", root.Space), 200, nil, &pages)
	if len(pages) != 2 || pages[0].ID != child.ID || pages[0].Parent != 0 || pages[1].ID != grandchild.ID || pages[1].Parent != child.ID {
		t.Fatalf("viewable child should appear as a regular root with its descendants: %+v", pages)
	}
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{"defaultRole": "inherit"}, nil)
	f.request(f.member, "GET", grandchild.api(), 404, nil, nil)
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]any{"defaultRole": "inherit"}, nil)
	f.request(f.member, "GET", grandchild.api(), 200, nil, &got)
	if got.Writable {
		t.Fatal("resetting all rows should restore the space default view")
	}
}

func TestPagePermissionDefaultPreservedForOriginalGrantRequests(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.addSpaceMember(1, member)
	root := f.page(1, 0, "页面级默认")
	endpoint := root.api() + "/permissions"
	f.request(f.admin, "PUT", endpoint, 200, map[string]any{"defaultRole": "view"}, nil)
	f.request(f.admin, "PUT", endpoint, 200, map[string]any{
		"restricted": true, "grants": []pageGrant{{User: member, Role: "edit"}},
	}, nil)
	var updated pagePermissions
	f.request(f.admin, "PUT", endpoint, 200, map[string]any{"restricted": false}, &updated)
	if updated.DefaultRole != "view" || !updated.Restricted || len(updated.Grants) != 0 {
		t.Fatalf("an original grant request should preserve the modern default: %+v", updated)
	}
	var page Page
	f.request(f.member, "GET", root.api(), 200, nil, &page)
	if page.Writable {
		t.Fatal("the explicit default should allow viewing")
	}
}

func TestPagePermissionsInheritedAndPublic(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	root := shareTestPage(f, f.member, 1, 0, "Public root")
	child := shareTestPage(f, f.member, 1, root.ID, "Restricted child")
	descendant := shareTestPage(f, f.member, 1, child.ID, "Secret descendant")
	var file map[string]string
	f.request(f.admin, "POST", descendant.api()+"/files", 201, uploadBody(t, "private.txt", []byte("secret")), &file)
	f.request(f.member, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, &root)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []map[string]any{{"user": 2, "role": "none"}}}, nil)
	f.request(f.member, "GET", descendant.api(), 404, nil, nil)
	f.request(f.member, "GET", file["url"], 404, nil, nil)
	f.request(browser(t), "GET", publicChapterPath(root.ShareID, descendant.ID), 404, nil, nil)
	f.request(f.member, "GET", publicChapterPath(root.ShareID, child.ID), 404, nil, nil)
	pages := f.request(f.member, "GET", "/api/pages?space=1", 200, nil, nil)
	if strings.Contains(string(pages), "Secret descendant") {
		t.Fatal("restricted page leaked")
	}
	f.request(f.member, "POST", root.api()+"/copy", 404, map[string]any{"space": 1}, nil)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []map[string]any{{"user": 1, "role": "edit"}, {"user": 2, "role": "view"}}}, nil)
	f.request(f.member, "GET", descendant.api(), 200, nil, nil)
	f.request(f.member, "PUT", descendant.api(), 404, saveInput{Title: "edit"}, nil)
}

func TestPagePermissionOverridesSpaceDefault(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.addSpaceMember(1, 2)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "space", "space": 1, "name": "Knovia", "defaultRole": "view"}, nil)
	root := f.page(1, 0, "root")
	child := f.page(1, root.ID, "child")
	var got Page
	f.request(f.member, "GET", child.api(), 200, nil, &got)
	if got.Writable {
		t.Fatal("space default view allowed editing")
	}
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{User: 2, Role: "none"}}}, nil)
	f.request(f.member, "GET", child.api(), 404, nil, nil)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{User: 2, Role: "edit"}, {User: 1, Role: "none"}}}, nil)
	f.request(f.member, "GET", child.api(), 200, nil, &got)
	if !got.Writable {
		t.Fatal("child grant failed to override parent denial")
	}
	f.request(f.admin, "GET", child.api(), 200, nil, &got)
	if !got.Writable {
		t.Fatal("admin lost edit access")
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "spaceAdmin", "space": 1, "user": 2}, nil)
	f.request(f.member, "GET", root.api(), 200, nil, &got)
	if !got.Writable {
		t.Fatal("space administrator lost edit access")
	}
	f.request(f.admin, "POST", "/api/admin", 400, map[string]any{"action": "access", "space": 1, "user": 2, "role": "view"}, nil)
}

func TestLegacySpaceGrantsMoveToExistingRootPages(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "Private"}, &space)
	root := f.page(space.ID, 0, "Existing")
	child := f.page(space.ID, root.ID, "Inherited")
	if _, err := f.app.db.Exec("CREATE TABLE space_users(space_id INTEGER,user_id INTEGER,role TEXT); INSERT INTO space_users VALUES(?,2,'view')", space.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var got Page
	f.request(f.member, "GET", child.api(), 200, nil, &got)
	if got.Writable {
		t.Fatal("legacy read grant increased to edit")
	}
	newRoot := f.page(space.ID, 0, "New")
	f.request(f.member, "GET", newRoot.api(), 404, nil, nil)
}
