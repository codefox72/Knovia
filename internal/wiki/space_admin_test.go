package wiki

import (
	"fmt"
	"testing"
)

func TestSpaceCreatorCanManageOnlyTheirSpaces(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "user", "email": "manager@example.test", "name": "测试主管", "password": "manager secret",
	}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "user", "email": "reader@example.test", "name": "测试成员", "password": "reader secret",
	}, nil)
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
