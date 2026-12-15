package knovia

import (
	"fmt"
	"net/http"
	"testing"
)

func TestSpaceCreatorCanManageOnlyTheirSpaces(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("manager@example.test", "测试主管", "manager secret")
	f.addTestMember("reader@example.test", "测试成员", "reader secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]any{"email": "manager@example.test", "password": "manager secret"}, nil)
	member := browser(t)
	f.request(member, "POST", "/api/login", 200, map[string]any{"email": "reader@example.test", "password": "reader secret"}, nil)

	var private, created Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "其他私有空间"}, &private)
	f.request(browser(t), "POST", "/api/spaces", 401, Space{Name: "未登录空间"}, nil)
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: " 成员创建的私有空间 "}, &created)
	if created.Name != "成员创建的私有空间" || !created.Writable || !created.Manageable {
		t.Fatalf("created space does not name its owner as a manager: %+v", created)
	}
	current := fmt.Sprintf("/api/spaces/%d/settings", created.ID)
	outside := fmt.Sprintf("/api/spaces/%d/settings", private.ID)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "查看组"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "member", "group": 1, "user": 3}, nil)
	var scoped map[string][]map[string]any
	f.request(f.member, "GET", current, 200, nil, &scoped)
	if len(scoped["spaces"]) != 1 || scoped["spaces"][0]["admin_id"] != float64(2) ||
		len(scoped["usersAccess"]) != 0 || len(scoped["groupsAccess"]) != 0 || len(scoped["members"]) != 0 {
		t.Fatalf("settings snapshot had the wrong scope: %+v", scoped)
	}
	for _, person := range scoped["users"] {
		if _, ok := person["email"]; ok {
			t.Fatal("the scoped grant directory returned a member's email address")
		}
	}

	f.request(f.member, "GET", "/api/spaces/1/settings", 404, nil, nil)
	f.request(f.member, "GET", outside, 404, nil, nil)
	f.request(member, "GET", current, 404, nil, nil)
	f.request(f.member, "GET", "/api/admin", 403, nil, nil)
	f.request(f.member, "POST", "/api/admin", 403, map[string]any{"action": "spaceAdmin", "space": created.ID, "user": 3}, nil)
	f.request(f.member, "GET", "/api/admin/smtp", 403, nil, nil)
	f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/%d", created.ID), 403, nil, nil)
	f.request(f.member, "POST", current, 403, map[string]any{"action": "spaceAdmin", "user": 3}, nil)
	f.request(f.member, "POST", current, 403, map[string]any{"action": "member", "group": 1, "user": 2}, nil)
	f.request(f.member, "POST", current, 404, map[string]any{"action": "space", "space": private.ID, "name": "越权改名"}, nil)
	f.request(f.member, "POST", outside, 404, map[string]any{"action": "access", "user": 3, "role": "edit"}, nil)

	f.request(f.member, "POST", current, 200, map[string]any{
		"action": "space", "space": created.ID, "name": "新空间名称", "open": false,
	}, &scoped)
	if scoped["spaces"][0]["name"] != "新空间名称" {
		t.Fatalf("space rename was not persisted: %+v", scoped["spaces"])
	}
	var page Page
	f.request(f.member, "POST", "/api/pages", 201, Page{Space: created.ID, Title: "管理员可编辑"}, &page)
	f.request(member, "GET", page.api(), 404, nil, nil)
	f.request(f.member, "PUT", page.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{Group: 1, Role: "view"}}}, nil)
	f.request(member, "GET", page.api(), 404, nil, nil)
	f.request(f.member, "POST", current, 200, map[string]any{"action": "spaceMember", "user": 3}, nil)
	f.request(member, "GET", page.api(), 200, nil, &page)
	if page.Writable {
		t.Fatal("a view grant gave edit access")
	}
	f.request(f.member, "PUT", page.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{Group: 1, Role: "view"}, {User: 3, Role: "edit"}}}, nil)
	f.request(member, "GET", page.api(), 200, nil, &page)
	if !page.Writable {
		t.Fatal("the individual edit grant did not apply")
	}
	f.request(f.member, "PUT", page.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{Group: 1, Role: "view"}}}, nil)
	f.request(member, "GET", page.api(), 200, nil, &page)
	if page.Writable {
		t.Fatal("removing the individual edit grant must leave the group view grant")
	}

	var workspace map[string][]map[string]any
	f.request(f.admin, "GET", "/api/admin", 200, nil, &workspace)
	if len(workspace["spaces"]) != 3 {
		t.Fatalf("workspace administrator cannot see all space permissions: %+v", workspace)
	}
	if workspace["spaces"][0]["admin_id"] != float64(1) || workspace["spaces"][1]["admin_id"] != float64(1) {
		t.Fatalf("the workspace administrator did not become manager of their own spaces: %+v", workspace["spaces"])
	}
	assignment := map[string]any{"action": "spaceAdmin", "space": created.ID, "user": 3}
	f.request(f.admin, "POST", "/api/admin", 200, assignment, nil)
	f.request(f.member, "GET", current, 404, nil, nil)
	f.request(f.member, "GET", page.api(), 404, nil, nil)
	f.request(member, "GET", current, 200, nil, &scoped)
	if scoped["spaces"][0]["admin_id"] != float64(3) {
		t.Fatalf("transfer did not replace the previous administrator: %+v", scoped["spaces"])
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": 3, "suspended": true}, nil)
	f.request(member, "GET", current, 401, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 400, assignment, nil)
	assignment["user"] = 0
	f.request(f.admin, "POST", "/api/admin", 200, assignment, nil)
	f.request(f.admin, "GET", current, 200, nil, &scoped)
	if scoped["spaces"][0]["admin_id"] != float64(0) {
		t.Fatal("the workspace administrator could not clear the assignment")
	}
}

func TestSpaceCreationPolicyDefaultsToMembersAndCanBeRestricted(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()

	const settingsPath = "/api/admin/space-creation"
	var settings struct{ MembersCanCreateSpaces bool }
	f.request(f.admin, "GET", settingsPath, 200, nil, &settings)
	if !settings.MembersCanCreateSpaces {
		t.Fatal("members should be allowed to create spaces by default")
	}
	f.request(f.member, "POST", "/api/spaces", 201, map[string]string{"name": "成员空间"}, nil)

	restricted := map[string]bool{"membersCanCreateSpaces": false}
	f.request(f.member, "PUT", settingsPath, 403, restricted, nil)
	f.request(f.admin, "PUT", settingsPath, 200, restricted, &settings)
	if settings.MembersCanCreateSpaces {
		t.Fatal("space creation policy was not saved")
	}
	f.request(f.member, "POST", "/api/spaces", 403, map[string]string{"name": "禁止创建"}, nil)
	f.request(f.admin, "POST", "/api/spaces", 201, map[string]string{"name": "管理员空间"}, nil)

	var session struct{ CanCreateSpace bool }
	f.request(f.member, "GET", "/api/session", 200, nil, &session)
	if session.CanCreateSpace {
		t.Fatal("restricted member should not see a create button")
	}
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	if !session.CanCreateSpace {
		t.Fatal("administrator should still see a create button")
	}
	f.request(f.admin, "PUT", settingsPath, 200, map[string]bool{"membersCanCreateSpaces": true}, nil)
	f.request(f.member, "POST", "/api/spaces", 201, map[string]string{"name": "恢复创建"}, nil)
}

func TestSpaceCreationMemberOverridesAndInheritance(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	other := addPermissionAccount(f, "other", 1)
	override := func(policy string) map[string]any {
		return map[string]any{"action": "spaceCreation", "user": member, "spaceCreation": policy}
	}
	global := func(value bool) {
		t.Helper()
		f.request(f.admin, "PUT", "/api/admin/space-creation", 200, map[string]bool{"membersCanCreateSpaces": value}, nil)
	}
	check := func(policy string, defaultAllowed, want bool) {
		t.Helper()
		var data struct {
			Users []struct {
				ID                     int64
				SpaceCreation          string
				MembersCanCreateSpaces bool
			}
		}
		f.request(f.admin, "GET", "/api/admin", 200, nil, &data)
		found := false
		for _, account := range data.Users {
			if account.ID == member {
				found = true
				if account.SpaceCreation != policy || account.MembersCanCreateSpaces != defaultAllowed {
					t.Fatalf("member policy = %+v, want %s, default=%v", account, policy, defaultAllowed)
				}
			}
		}
		if !found {
			t.Fatal("member missing")
		}
		var session struct{ CanCreateSpace bool }
		for _, tc := range []struct {
			client  *http.Client
			allowed bool
		}{{f.member, want}, {other.client, defaultAllowed}, {f.admin, true}, {browser(t), false}} {
			f.request(tc.client, "GET", "/api/session", 200, nil, &session)
			if session.CanCreateSpace != tc.allowed {
				t.Fatalf("policy=%s global=%v, session allowed=%v want %v", policy, defaultAllowed, session.CanCreateSpace, tc.allowed)
			}
		}
		status := 403
		if want {
			status = 201
		}
		f.request(f.member, "POST", "/api/spaces", status, Space{Name: "权限测试"}, nil)
	}
	check("inherit", true, true)
	f.request(f.member, "POST", "/api/admin", 403, override("allow"), nil)
	f.request(f.admin, "POST", "/api/admin", 400, override("invalid"), nil)
	f.request(f.admin, "POST", "/api/admin", 400, map[string]any{"action": "spaceCreation", "user": member}, nil)
	f.request(f.admin, "POST", "/api/admin", 404, map[string]any{"action": "spaceCreation", "user": 99999, "spaceCreation": "deny"}, nil)
	f.request(f.admin, "POST", "/api/admin", 400, map[string]any{"action": "spaceCreation", "user": 1, "spaceCreation": "deny"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, override("deny"), nil)
	check("deny", true, false)
	global(false)
	check("deny", false, false)
	f.request(f.admin, "POST", "/api/admin", 200, override("allow"), nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	check("allow", false, true)
	global(true)
	check("allow", true, true)
	global(false)
	f.request(f.admin, "POST", "/api/admin", 200, override("inherit"), nil)
	check("inherit", false, false)
	global(true)
	check("inherit", true, true)
	f.request(f.admin, "POST", "/api/admin", 200, override("deny"), nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "role": "admin", "user": member}, nil)
	check("admin", true, true)
	f.request(f.admin, "POST", "/api/admin", 400, override("deny"), nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "role": "member", "user": member}, nil)
	check("deny", true, false)
}
