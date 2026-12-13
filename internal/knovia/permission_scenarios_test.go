package knovia

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type permissionAccount struct {
	id     int64
	client *http.Client
}

func addPermissionAccount(f *fixture, alias string, space int64) permissionAccount {
	f.t.Helper()
	const password = "test password"
	email := alias + "@permissions.example.test"
	f.addTestMember(email, alias, password)
	account := permissionAccount{client: browser(f.t)}
	if err := f.app.db.QueryRow("SELECT id FROM users WHERE email=?", email).Scan(&account.id); err != nil {
		f.t.Fatal(err)
	}
	if space != 0 {
		f.addSpaceMember(space, account.id)
	}
	f.request(account.client, "POST", "/api/login", 200, map[string]string{"email": email, "password": password}, nil)
	return account
}

func permissionScenarioSpace(f *fixture, role string) Space {
	f.t.Helper()
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "财务空间", DefaultRole: role}, &space)
	return space
}

func permissionScenarioGroup(f *fixture, name string, members ...permissionAccount) int64 {
	f.t.Helper()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": name}, nil)
	var id int64
	if err := f.app.db.QueryRow("SELECT id FROM groups WHERE name=?", name).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	for _, account := range members {
		permissionGroupMembership(f, id, account, false)
	}
	return id
}

func permissionGroupMembership(f *fixture, group int64, account permissionAccount, remove bool) {
	f.t.Helper()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "member", "group": group, "user": account.id, "remove": remove,
	}, nil)
}

func setPermissionRows(f *fixture, page Page, role string, grants ...pageGrant) {
	f.t.Helper()
	f.request(f.admin, "PUT", page.api()+"/permissions", 200, map[string]any{
		"defaultRole": role, "restricted": role != "inherit" || len(grants) != 0, "grants": grants,
	}, nil)
}

func expectPagePermission(f *fixture, account permissionAccount, page Page, role string) {
	f.t.Helper()
	if role == "none" {
		f.request(account.client, "GET", page.api(), 404, nil, nil)
		return
	}
	var actual Page
	f.request(account.client, "GET", page.api(), 200, nil, &actual)
	if actual.Writable != (role == "edit") || actual.ManagePermissions {
		f.t.Errorf("account %d on %q: expected %s, got writable=%t manage=%t", account.id, page.Title, role, actual.Writable, actual.ManagePermissions)
	}
}

func TestPermissionScenarioPageDefaultsAndOverlappingInheritedRows(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	li := addPermissionAccount(f, "li", space.ID)
	wang := addPermissionAccount(f, "wang", space.ID)
	staff := addPermissionAccount(f, "staff", space.ID)
	visitor := addPermissionAccount(f, "visitor", 0)
	finance := permissionScenarioGroup(f, "财务组", li, staff, visitor)
	auditors := permissionScenarioGroup(f, "审计组", staff)
	blocked := permissionScenarioGroup(f, "临时限制组", staff)

	root := f.page(space.ID, 0, "薪酬资料")
	child := f.page(space.ID, root.ID, "十二月明细")
	descendant := f.page(space.ID, child.ID, "工资发放表")
	publicToMembers := f.page(space.ID, 0, "报销制度")
	expectPagePermission(f, wang, descendant, "view")
	var spaces []Space
	f.request(visitor.client, "GET", "/api/spaces", 200, nil, &spaces)
	if slices.ContainsFunc(spaces, func(item Space) bool { return item.ID == space.ID }) {
		t.Fatal("unjoined group member received the space")
	}

	setPermissionRows(f, root, "none", pageGrant{User: li.id, Role: "view"},
		pageGrant{Group: finance, Role: "edit"}, pageGrant{Group: auditors, Role: "view"})
	expectPagePermission(f, wang, root, "none")
	expectPagePermission(f, wang, publicToMembers, "view")
	expectPagePermission(f, li, child, "view")
	expectPagePermission(f, staff, child, "edit")
	expectPagePermission(f, visitor, child, "none")

	setPermissionRows(f, child, "inherit", pageGrant{User: wang.id, Role: "edit"},
		pageGrant{Group: finance, Role: "edit"}, pageGrant{Group: blocked, Role: "none"})
	expectPagePermission(f, wang, root, "none")
	expectPagePermission(f, wang, descendant, "edit")
	expectPagePermission(f, li, descendant, "view")
	expectPagePermission(f, staff, descendant, "edit")
	f.request(wang.client, "GET", child.api()+"/permissions", 404, nil, nil)
	f.request(wang.client, "PUT", child.api()+"/permissions", 404, map[string]any{"defaultRole": "edit"}, nil)
	f.request(li.client, "PUT", child.api(), 404, saveInput{Title: "未授权修改"}, nil)

	type inheritedGrant struct {
		User     int64
		Role     string
		SourceID int64
	}
	var policy struct {
		Model            string
		DefaultRole      string
		InheritedDefault struct {
			Role     string
			SourceID int64
		}
		InheritedGrants []inheritedGrant
	}
	f.request(f.admin, "GET", child.api()+"/permissions", 200, nil, &policy)
	if policy.Model != "inherited" || policy.DefaultRole != "inherit" || policy.InheritedDefault.Role != "none" || policy.InheritedDefault.SourceID != root.ID {
		t.Fatalf("unexpected child defaults: %+v", policy)
	}
	if !slices.ContainsFunc(policy.InheritedGrants, func(grant inheritedGrant) bool {
		return grant.User == li.id && grant.Role == "view" && grant.SourceID == root.ID
	}) {
		t.Fatalf("child did not identify the inherited personal setting: %+v", policy.InheritedGrants)
	}

	setPermissionRows(f, child, "inherit", pageGrant{User: li.id, Role: "edit"},
		pageGrant{Group: finance, Role: "none"}, pageGrant{Group: blocked, Role: "none"})
	expectPagePermission(f, li, root, "view")
	expectPagePermission(f, li, descendant, "edit")
	expectPagePermission(f, wang, descendant, "none")
	expectPagePermission(f, staff, descendant, "view")
	permissionGroupMembership(f, auditors, staff, true)
	expectPagePermission(f, staff, descendant, "none")

	setPermissionRows(f, child, "inherit")
	expectPagePermission(f, li, descendant, "view")
	expectPagePermission(f, staff, descendant, "edit")
	setPermissionRows(f, child, "edit", pageGrant{User: li.id, Role: "none"})
	expectPagePermission(f, li, descendant, "none")
	expectPagePermission(f, wang, descendant, "edit")
	setPermissionRows(f, child, "view")
	expectPagePermission(f, wang, descendant, "view")
	settings := fmt.Sprintf("/api/spaces/%d/settings", space.ID)
	f.request(f.admin, "POST", settings, 200, map[string]any{"action": "space", "name": space.Name, "defaultRole": "edit"}, nil)
	expectPagePermission(f, wang, publicToMembers, "edit")
	expectPagePermission(f, wang, root, "none")
	expectPagePermission(f, wang, descendant, "view")
	setPermissionRows(f, root, "inherit", pageGrant{User: li.id, Role: "view"})
	setPermissionRows(f, child, "inherit")
	expectPagePermission(f, wang, descendant, "edit")
	f.request(f.admin, "POST", settings, 200, map[string]any{"action": "space", "name": space.Name, "defaultRole": "none"}, nil)
	expectPagePermission(f, wang, descendant, "none")
	expectPagePermission(f, li, descendant, "view")
}

func TestPermissionScenarioProjectedTreesAndRevokedAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	wang := addPermissionAccount(f, "wang", space.ID)
	financeUser := addPermissionAccount(f, "finance", space.ID)
	finance := permissionScenarioGroup(f, "财务组", financeUser)
	root := f.page(space.ID, 0, "财务文档")
	parent := f.page(space.ID, root.ID, "未公开薪酬目录")
	child := f.page(space.ID, parent.ID, "十二月明细入口")
	descendant := f.page(space.ID, child.ID, "可访问工资发放表")
	sibling := f.page(space.ID, parent.ID, "未公开十一月明细")
	setPermissionRows(f, root, "view")
	setPermissionRows(f, parent, "none", pageGrant{Group: finance, Role: "edit"})
	setPermissionRows(f, child, "inherit", pageGrant{User: wang.id, Role: "edit"})

	list := fmt.Sprintf("/api/pages?space=%d", space.ID)
	var visible []Page
	f.request(wang.client, "GET", list, 200, nil, &visible)
	projected := make(map[int64]int64)
	for _, page := range visible {
		projected[page.ID] = page.Parent
	}
	if !maps.Equal(projected, map[int64]int64{root.ID: 0, child.ID: 0, descendant.ID: child.ID}) {
		t.Fatalf("directly shared descendants should start a normal root: %+v", projected)
	}
	var entry Page
	f.request(wang.client, "GET", child.api(), 200, nil, &entry)
	if entry.Parent != 0 || !entry.Writable {
		t.Fatalf("direct page entry should omit the hidden parent and preserve edit access: %+v", entry)
	}
	editEntry := saveInput{Title: child.Title, Revision: entry.Revision, Epoch: entry.Epoch,
		HTML: "<p>说明</p>", Body: "说明"}
	f.request(wang.client, "PUT", child.api(), 200, editEntry, &entry)
	if entry.Parent != 0 {
		t.Fatalf("successful edit disclosed the hidden parent: %+v", entry)
	}
	f.request(wang.client, "PUT", child.api(), 409, editEntry, &entry)
	if entry.Parent != 0 {
		t.Fatalf("stale revision response disclosed the hidden parent: %+v", entry)
	}
	f.request(financeUser.client, "GET", list, 200, nil, &visible)
	if !slices.ContainsFunc(visible, func(page Page) bool { return page.ID == child.ID && page.Parent == parent.ID }) {
		t.Fatalf("finance lost the real tree hierarchy: %+v", visible)
	}

	var file map[string]string
	f.request(f.admin, "POST", descendant.api()+"/files", 201, uploadBody(t, "payroll.txt", []byte("test statement")), &file)
	f.request(wang.client, "PUT", descendant.api(), 200, saveInput{Title: descendant.Title, HTML: "<p>已核对</p>", Body: "已核对"}, &descendant)
	f.request(wang.client, "GET", file["url"], 200, nil, nil)
	f.request(wang.client, "GET", descendant.api()+"/history", 200, nil, nil)
	f.request(wang.client, "GET", descendant.api()+"/comments", 200, nil, nil)
	for _, path := range []string{parent.api(), sibling.api(), parent.api() + "/history", parent.api() + "/comments", parent.api() + "/export"} {
		f.request(wang.client, "GET", path, 404, nil, nil)
	}
	archive := f.request(wang.client, "GET", fmt.Sprintf("/api/spaces/%d/export?format=markdown", space.ID), 200, nil, nil)
	entries, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, entry := range entries.File {
		paths = append(paths, entry.Name)
	}
	if !slices.Contains(paths, fmt.Sprintf("pages/%d.md", child.ID)) ||
		!slices.Contains(paths, fmt.Sprintf("pages/%d/%d.md", child.ID, descendant.ID)) ||
		slices.ContainsFunc(paths, func(path string) bool { return strings.Contains(path, fmt.Sprintf("/%d/", parent.ID)) }) {
		t.Fatalf("archive paths expose hidden parent or omit the shared tree: %v", paths)
	}
	search := func(query string, count int) {
		t.Helper()
		var pages []Page
		f.request(wang.client, "GET", "/api/search?"+url.Values{"q": {query}}.Encode(), 200, nil, &pages)
		if len(pages) != count {
			t.Fatalf("search %q returned %+v, expected %d results", query, pages, count)
		}
	}
	search(descendant.Title, 1)
	search(parent.Title, 0)
	search(sibling.Title, 0)

	conn := openPermissionCollaboration(f, wang, descendant.api()+"/collaboration")
	var notice revisionNotice
	if err := websocket.JSON.Receive(conn, &notice); err != nil || !notice.Writable {
		t.Fatalf("expected an editable collaboration session: notice=%+v err=%v", notice, err)
	}
	f.request(f.admin, "POST", fmt.Sprintf("/api/spaces/%d/settings", space.ID), 200,
		map[string]any{"action": "spaceMember", "user": wang.id, "remove": true}, nil)
	f.request(f.admin, "PUT", descendant.api(), 200, saveInput{
		Title: descendant.Title, Revision: descendant.Revision, Epoch: descendant.Epoch,
		HTML: "<p>撤权后的改动</p>", Body: "撤权后的改动",
	}, nil)
	if err := websocket.JSON.Receive(conn, &notice); err == nil {
		t.Fatalf("collaboration sent an update after space revocation: %+v", notice)
	} else if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		t.Fatalf("collaboration remained connected after revocation: %v", err)
	} else if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("unexpected collaboration disconnect: %v", err)
	}
	for _, path := range []string{list, child.api(), descendant.api(), descendant.api() + "/history", descendant.api() + "/comments", file["url"]} {
		f.request(wang.client, "GET", path, 404, nil, nil)
	}
	f.request(wang.client, "PUT", descendant.api(), 404, saveInput{Title: "撤权后尝试修改"}, nil)
	search(descendant.Title, 0)
	f.addSpaceMember(space.ID, wang.id)
	expectPagePermission(f, wang, descendant, "edit")
}

func openPermissionCollaboration(f *fixture, account permissionAccount, path string) *websocket.Conn {
	f.t.Helper()
	server := httptest.NewServer(f.app)
	f.t.Cleanup(server.Close)
	config, err := websocket.NewConfig(strings.Replace(server.URL, "http", "ws", 1)+path, server.URL)
	if err != nil {
		f.t.Fatal(err)
	}
	address, err := url.Parse("http://knovia.test")
	if err != nil {
		f.t.Fatal(err)
	}
	cookies := account.client.Jar.Cookies(address)
	if len(cookies) == 0 {
		f.t.Fatal("missing collaboration credentials")
	}
	var request http.Request
	request.Header = http.Header{}
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	config.Header.Set("Cookie", request.Header.Get("Cookie"))
	conn, err := websocket.DialConfig(config)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		f.t.Fatal(err)
	}
	return conn
}

func TestPermissionScenarioAuthorShareSurvivesExplicitDefault(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	root := f.page(space.ID, 0, "公开入口")
	child := f.page(space.ID, root.ID, "公开入口下的页面")
	public := browser(t)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, &root)
	record := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, record.ID, child.ID)
	f.request(f.admin, "GET", child.api(), 200, nil, &child)
	f.request(public, "GET", publicChapterPath(root.ShareID, child.ID), 200, nil, nil)
	setPermissionRows(f, root, "none")
	f.request(public, "GET", "/api/public/"+root.ShareID, 200, nil, nil)
	f.request(public, "GET", publicChapterPath(root.ShareID, child.ID), 200, nil, nil)
	f.request(f.admin, "PATCH", child.api(), 200, map[string]bool{"public": true}, nil)
	setPermissionRows(f, root, "inherit")
	f.request(public, "GET", publicChapterPath(root.ShareID, child.ID), 200, nil, nil)
}
