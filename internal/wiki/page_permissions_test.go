package wiki

import (
	"strings"
	"testing"
)

func TestPagePermissionsInheritedAndPublic(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "user", "name": "Member", "email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	root := f.page(1, 0, "Public root")
	child := f.page(1, root.ID, "Restricted child")
	descendant := f.page(1, child.ID, "Secret descendant")
	var file map[string]string
	f.request(f.admin, "POST", descendant.api()+"/files", 201, uploadBody(t, "private.txt", []byte("secret")), &file)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, nil)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []map[string]any{{"user": 2, "role": "none"}}}, nil)
	f.request(f.member, "GET", descendant.api(), 404, nil, nil)
	f.request(f.member, "GET", file["url"], 404, nil, nil)
	f.request(browser(t), "GET", "/api/public/"+descendant.ShareID, 404, nil, nil)
	f.request(f.member, "GET", "/api/public/"+child.ShareID, 404, nil, nil)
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
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "user", "name": "Member", "email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "space", "space": 1, "name": "Wiki", "defaultRole": "view"}, nil)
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
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "user", "name": "Member", "email": "member@example.test", "password": "member secret"}, nil)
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
