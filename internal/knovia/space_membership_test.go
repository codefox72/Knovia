package knovia

import (
	"fmt"
	"testing"
)

func TestSpaceMembershipAndPageGrantsAreIndependent(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "受限空间", DefaultRole: "none"}, &space)
	var existing []Space
	f.request(f.member, "GET", "/api/spaces", 200, nil, &existing)
	for _, item := range existing {
		if item.ID == space.ID {
			t.Fatal("workspace membership exposed a space")
		}
	}
	page := f.page(space.ID, 0, "受限页面")
	pages := fmt.Sprintf("/api/pages?space=%d", space.ID)
	settings := fmt.Sprintf("/api/spaces/%d/settings", space.ID)
	change := map[string]any{"action": "invite", "user": member}
	f.request(f.member, "POST", settings, 404, change, nil)
	f.request(f.admin, "POST", settings, 200, change, nil)
	f.request(f.member, "GET", pages, 404, nil, nil)
	f.acceptRequest(space.ID, f.member)
	var visible []Page
	f.request(f.member, "GET", pages, 200, nil, &visible)
	if len(visible) != 0 {
		t.Fatal("space membership granted access to a page")
	}
	f.request(f.member, "GET", page.api(), 404, nil, nil)
	f.request(f.admin, "PUT", page.api()+"/permissions", 200,
		pagePermissions{Restricted: true, Grants: []pageGrant{{User: member, Role: "view"}}}, nil)
	var granted Page
	f.request(f.member, "GET", page.api(), 200, nil, &granted)
	if granted.Writable {
		t.Fatal("a page view grant gave edit access")
	}
	f.request(f.admin, "PUT", page.api()+"/permissions", 200,
		pagePermissions{Restricted: true, Grants: []pageGrant{{User: member, Role: "edit"}}}, nil)
	f.request(f.member, "GET", page.api(), 200, nil, &granted)
	if !granted.Writable {
		t.Fatal("a page edit grant was not applied")
	}

	change["action"] = "remove"
	f.request(f.admin, "POST", settings, 200, change, nil)
	f.request(f.member, "GET", page.api(), 404, nil, nil)
	f.request(f.member, "GET", pages, 404, nil, nil)
	f.request(f.member, "GET", fmt.Sprintf("/api/spaces/%d/export", space.ID), 404, nil, nil)
	f.request(f.member, "GET", "/api/session", 200, nil, nil)
	f.request(f.member, "GET", "/api/search?q=受限页面", 200, nil, &visible)
	if len(visible) != 0 {
		t.Fatal("search exposed a page after space membership was removed")
	}
}
