package knovia

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func settingsURL(id int64) string      { return fmt.Sprintf("/api/spaces/%d/settings", id) }
func participationURL(id int64) string { return fmt.Sprintf("/api/spaces/%d/participation", id) }
func (f *fixture) acceptRequest(space int64, client *http.Client) {
	f.t.Helper()
	var directory struct{ Available []struct{ ID, Request int64 } }
	f.request(client, "GET", "/api/spaces/directory", 200, nil, &directory)
	for _, sp := range directory.Available {
		if sp.ID == space && sp.Request > 0 {
			f.request(client, "POST", participationURL(space), 200, map[string]any{"action": "accept", "request": sp.Request}, nil)
			return
		}
	}
	f.t.Fatal("missing invitation")
}

func (f *fixture) inviteManager(space int64, member permissionAccount) {
	f.t.Helper()
	f.addSpaceMember(space, member.id)
	f.request(f.admin, "POST", settingsURL(space), 200, map[string]any{"action": "manager", "user": member.id}, nil)
	f.acceptRequest(space, member.client)
}

func (f *fixture) updateAccess(space int64, change map[string]any) {
	f.t.Helper()
	var preview permissionImpact
	path := settingsURL(space)
	f.request(f.admin, "POST", path+"/preview", 200, change, &preview)
	if preview.Preview == "" {
		f.t.Fatal("no confirmation token")
	}
	change["preview"] = preview.Preview
	f.request(f.admin, "POST", path, 200, change, nil)
}

func TestDirectoryAndDualManagers(t *testing.T) {
	f := setupFixture(t)
	a := addPermissionAccount(f, "anna", 0)
	b := addPermissionAccount(f, "bob", 0)
	var sp Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "Research"}, &sp)
	if sp.Sharing || sp.DefaultRole != "view" || sp.Visibility != "private" {
		t.Fatal(sp)
	}
	path := participationURL(sp.ID)
	cfg := settingsURL(sp.ID)
	if strings.Contains(string(f.request(a.client, "GET", "/api/spaces/directory", 200, nil, nil)), sp.Name) {
		t.Fatal("private listing")
	}
	post := func(client *http.Client, action string, status int) {
		t.Helper()
		f.request(client, "POST", path, status, map[string]any{"action": action}, nil)
	}
	post(a.client, "join", 404)
	f.updateAccess(sp.ID, map[string]any{"action": "profile", "visibility": "approval"})
	post(a.client, "join", 404)
	post(a.client, "apply", 200)
	var details struct{ Requests []struct{ ID int64 } }
	f.request(f.admin, "GET", cfg, 200, nil, &details)
	if len(details.Requests) != 1 {
		t.Fatal(details)
	}
	f.request(f.admin, "POST", cfg, 200, map[string]any{"action": "approve", "request": details.Requests[0].ID}, nil)
	post(f.admin, "resign", 409)
	f.request(f.admin, "POST", cfg, 200, map[string]any{"action": "manager", "user": a.id}, nil)
	f.request(a.client, "GET", cfg, 404, nil, nil)
	f.acceptRequest(sp.ID, a.client)
	f.request(a.client, "GET", cfg, 200, nil, nil)
	post(a.client, "leave", 409)
	f.updateAccess(sp.ID, map[string]any{"action": "profile", "visibility": "open"})
	post(b.client, "join", 200)
	f.request(a.client, "POST", cfg, 409, map[string]any{"action": "manager", "user": b.id}, nil)
	post(b.client, "leave", 200)
	post(b.client, "join", 200)
	f.request(a.client, "POST", cfg, 200, map[string]any{"action": "ban", "user": b.id}, nil)
	post(b.client, "join", 404)
	post(a.client, "resign", 200)
	f.request(a.client, "GET", cfg, 404, nil, nil)
	post(a.client, "leave", 200)
}

func TestPermissionSetsGroupResolutionAndRemoval(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "none")
	member := addPermissionAccount(f, "member", sp.ID)
	a := permissionScenarioGroup(f, "A", member)
	b := permissionScenarioGroup(f, "B", member)
	c := permissionScenarioGroup(f, "C", member)
	root := f.page(sp.ID, 0, "Root")
	child := f.page(sp.ID, root.ID, "Child")
	for i, op := range []string{"comment", "export"} {
		f.request(f.admin, "POST", settingsURL(sp.ID), 200, map[string]any{"action": "set", "name": fmt.Sprint(i), "abilities": []string{op}}, nil)
	}
	rowA := pageGrant{Group: a, Role: "set:1"}
	rowB := pageGrant{Group: b, Role: "set:2"}
	setPermissionRows(f, root, "inherit", rowA, rowB)
	check := func(status int, ops ...string) {
		t.Helper()
		var p Page
		f.request(member.client, "GET", child.api(), status, nil, &p)
		var tree []Page
		f.request(member.client, "GET", fmt.Sprintf("/api/pages?space=%d", sp.ID), 200, nil, &tree)
		idx := slices.IndexFunc(tree, func(item Page) bool { return item.ID == child.ID })
		if (idx >= 0) != (status == 200) || idx >= 0 && !slices.Equal(tree[idx].Abilities, p.Abilities) {
			t.Fatalf("tree differs from direct access after grant change: %v, want %d %v", tree, status, p.Abilities)
		}
		for _, key := range ops {
			if !p.Abilities.Has(key) {
				t.Fatalf("missing %s in %v", key, p.Abilities)
			}
		}
	}
	check(200, "read", "comment", "export")
	f.request(member.client, "POST", child.api()+"/comments", 200, Comment{Body: "hello"}, nil)
	f.request(member.client, "PUT", child.api(), 404, saveInput{Title: "test"}, nil)
	setPermissionRows(f, root, "inherit", rowA, rowB, pageGrant{Group: c, Role: "none"})
	check(404)
	setPermissionRows(f, root, "inherit", rowA, pageGrant{Group: b, Role: "view"}, pageGrant{Group: c, Role: "none"})
	check(200, "export", "download")
	f.request(member.client, "POST", child.api()+"/comments", 404, Comment{Body: "no"}, nil)
	setPermissionRows(f, child, "inherit", rowA)
	f.updateAccess(sp.ID, map[string]any{"action": "deleteSet", "set": 1})
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_group_grants WHERE group_id=?", a).Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	check(200, "export", "download")
	setPermissionRows(f, root, "inherit")
	check(404)
	setPermissionRows(f, root, "inherit", rowB)
	check(200, "export")
	setPermissionRows(f, child, "inherit", pageGrant{User: member.id, Role: "none"})
	check(404)
}

func TestSpaceDefaultAndPageOnlyOverrides(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "reader", sp.ID)
	group := permissionScenarioGroup(f, "Editors", member)
	cfg := settingsURL(sp.ID)
	var data map[string]any
	f.request(f.admin, "GET", cfg, 200, nil, &data)
	if _, ok := data["grants"]; ok {
		t.Fatal("unexpected space grants")
	}
	change := map[string]any{"action": "grant", "group": group, "role": "edit"}
	f.request(f.admin, "POST", cfg+"/preview", 400, change, nil)
	f.request(f.admin, "POST", cfg, 403, change, nil)
	root := f.page(sp.ID, 0, "Handbook")
	child := f.page(sp.ID, root.ID, "Chapter")
	sibling := f.page(sp.ID, 0, "Other")
	setPermissionRows(f, root, "inherit", pageGrant{Group: group, Role: "edit"})
	expectPagePermission(f, member, child, "edit")
	expectPagePermission(f, member, sibling, "view")
	f.request(member.client, "POST", "/api/pages", 404, Page{Space: sp.ID, Title: "Root"}, nil)
	f.request(member.client, "POST", "/api/pages", 201, Page{Space: sp.ID, Parent: root.ID, Title: "New chapter"}, nil)
	setPermissionRows(f, root, "inherit")
	expectPagePermission(f, member, child, "view")
	f.updateAccess(sp.ID, map[string]any{"action": "space", "name": sp.Name, "defaultRole": "edit"})
	expectPagePermission(f, member, child, "edit")
	f.request(member.client, "POST", "/api/pages", 201, Page{Space: sp.ID, Title: "Root"}, nil)
}

func TestWorkspaceAdministratorMetadataOnly(t *testing.T) {
	f := setupFixture(t)
	owner := addPermissionAccount(f, "owner", 0)
	var sp Space
	f.request(owner.client, "POST", "/api/spaces", 201, Space{Name: "Private space", Sharing: true}, &sp)
	p := shareTestPage(f, owner.client, sp.ID, 0, "restricted content")
	f.request(f.admin, "GET", p.api(), 404, nil, nil)
	f.request(f.admin, "GET", settingsURL(sp.ID), 404, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 403, map[string]any{"action": "spaceAdmin", "space": sp.ID, "user": 1}, nil)
	path := fmt.Sprintf("/api/spaces/%d", sp.ID)
	f.request(f.admin, "DELETE", path, 200, nil, nil)
	data := string(f.request(f.admin, "GET", "/api/admin", 200, nil, nil))
	if !strings.Contains(data, sp.Name) || strings.Contains(data, p.Title) || strings.Contains(data, "spaceMembers") {
		t.Fatal(data)
	}
	f.request(owner.client, "GET", p.api(), 404, nil, nil)
	f.request(f.admin, "POST", fmt.Sprintf("/api/admin/space-trash/%d/restore", sp.ID), 200, nil, nil)
	f.request(owner.client, "GET", p.api(), 200, nil, nil)
	f.request(f.admin, "GET", p.api(), 404, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "retention", "immediate": true}, nil)
	f.request(owner.client, "POST", path+"/deletion", 202, nil, nil)
	f.request(f.admin, "DELETE", path, 403, map[string]string{"name": sp.Name, "password": "invalid"}, nil)
	f.request(f.admin, "DELETE", path, 200, map[string]string{"name": sp.Name, "password": "admin secret"}, nil)
	f.request(owner.client, "GET", p.api(), 404, nil, nil)
	var inbox []notification
	f.request(owner.client, "GET", "/api/notifications", 200, nil, &inbox)
	if len(inbox) == 0 || inbox[0].Kind != "spacePurged" || inbox[0].Title != sp.Name {
		t.Fatalf("missing permanent deletion outcome %v", inbox)
	}
}

func TestCreatorDeletionAndSeparateTrashBatches(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "writer", sp.ID)
	mine := shareTestPage(f, a.client, sp.ID, 0, "My page")
	other := f.page(sp.ID, mine.ID, "A separate contribution")
	trash := map[string]bool{"deleted": true}
	restore := map[string]bool{"deleted": false}
	f.request(a.client, "PATCH", mine.api(), 404, trash, nil)
	f.request(a.client, "PATCH", other.api(), 404, trash, nil)
	f.request(f.admin, "PATCH", other.api(), 200, trash, nil)
	f.request(a.client, "PATCH", mine.api(), 200, trash, nil)
	path := fmt.Sprintf("/api/pages?space=%d&trash=1", sp.ID)
	f.request(a.client, "GET", path, 404, nil, nil)
	f.request(a.client, "GET", mine.api(), 404, nil, nil)
	f.request(a.client, "GET", mine.api()+"/history", 404, nil, nil)
	f.request(a.client, "PATCH", mine.api(), 404, restore, nil)
	var list []Page
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list) != 2 || list[0].DeletedAt == 0 || list[1].DeletedBy == "" {
		t.Fatal(list)
	}
	f.request(f.admin, "GET", mine.api()+"/history", 200, nil, nil)
	f.request(f.admin, "PUT", mine.api(), 404, saveInput{Title: "no"}, nil)
	f.request(f.admin, "PATCH", mine.api(), 200, restore, nil)
	f.request(a.client, "GET", mine.api(), 200, nil, nil)
	f.request(a.client, "GET", other.api(), 404, nil, nil)
	var deleted Page
	f.request(f.admin, "GET", other.api(), 200, nil, &deleted)
	if !deleted.Deleted || deleted.OriginalPath == "" {
		t.Fatal(deleted)
	}
}

func TestCustomSetPreviewRejectsStaleBindings(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "view")
	user := addPermissionAccount(f, "tester", sp.ID)
	cfg := settingsURL(sp.ID)
	f.request(f.admin, "POST", cfg, 200, map[string]any{"action": "set", "name": "Tester", "abilities": []string{"export"}}, nil)
	var impact permissionImpact
	deletion := map[string]any{"action": "deleteSet", "set": 1}
	f.request(f.admin, "POST", cfg+"/preview", 200, deletion, &impact)
	f.updateAccess(sp.ID, map[string]any{"action": "space", "name": sp.Name, "defaultRole": "set:1"})
	deletion["preview"] = impact.Preview
	f.request(f.admin, "POST", cfg, 409, deletion, nil)
	p := f.page(sp.ID, 0, "Page")
	edit := map[string]any{"action": "set", "name": "Tester", "set": 1, "abilities": []string{"comment"}}
	impact = permissionImpact{}
	f.request(f.admin, "POST", cfg+"/preview", 200, edit, &impact)
	if len(impact.Changes) != 1 || !impact.Changes[0].BeforeAbilities.Has("export") || !impact.Changes[0].AfterAbilities.Has("comment") {
		t.Fatal(impact)
	}
	edit["preview"] = impact.Preview
	f.request(f.admin, "POST", cfg, 200, edit, nil)
	f.request(user.client, "GET", p.api()+"/history", 404, nil, nil)
	f.request(user.client, "GET", p.api()+"/export", 404, nil, nil)
	f.request(user.client, "POST", p.api()+"/comments", 200, Comment{Body: "yes"}, nil)
}

func TestFrozenSpaceAndWorkspaceTrash(t *testing.T) {
	f := setupFixture(t)
	owner := addPermissionAccount(f, "creator", 0)
	a := addPermissionAccount(f, "reader", 0)
	var sp Space
	f.request(owner.client, "POST", "/api/spaces", 201, Space{Name: "Team", DefaultRole: "edit", Visibility: "open"}, &sp)
	p := shareTestPage(f, owner.client, sp.ID, 0, "Published")
	f.request(a.client, "POST", participationURL(sp.ID), 200, map[string]string{"action": "join"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": owner.id, "suspended": true}, nil)
	var page Page
	f.request(a.client, "GET", p.api(), 200, nil, &page)
	if page.Writable || page.Abilities.Has("comment") {
		t.Fatal(page)
	}
	var tree []Page
	f.request(a.client, "GET", fmt.Sprintf("/api/pages?space=%d", sp.ID), 200, nil, &tree)
	if len(tree) != 1 || tree[0].Writable || !slices.Equal(tree[0].Abilities, page.Abilities) {
		t.Fatalf("frozen tree: %+v", tree)
	}
	f.request(a.client, "POST", "/api/pages", 404, Page{Space: sp.ID, Title: "No"}, nil)
	f.request(f.admin, "POST", participationURL(sp.ID), 404, map[string]string{"action": "join"}, nil)
	f.request(f.admin, "GET", settingsURL(sp.ID), 404, nil, nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d", sp.ID), 200, nil, nil)
	var expires int64
	if err := f.app.db.QueryRow("SELECT expires_at FROM space_trash WHERE space_id=?", sp.ID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	data := map[string]string{"name": "stale", "password": "admin secret"}
	f.request(f.admin, "POST", "/api/admin/space-trash/empty", 409, data, nil)
	data["name"] = fmt.Sprintf("%d@%d,", sp.ID, expires)
	f.request(f.admin, "POST", "/api/admin/space-trash/empty", 200, data, nil)
	f.request(f.admin, "POST", fmt.Sprintf("/api/admin/space-trash/%d/restore", sp.ID), 404, nil, nil)
}

func TestGroupChangeNotifiesManagersOncePerSpace(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	peer := addPermissionAccount(f, "peer", space.ID)
	f.inviteManager(space.ID, peer)
	member := addPermissionAccount(f, "member", space.ID)
	outsider := addPermissionAccount(f, "outside", 0)
	group := permissionScenarioGroup(f, "Editors")
	root := f.page(space.ID, 0, "Home")
	child := f.page(space.ID, root.ID, "Subpage")
	grant := pageGrant{Group: group, Role: "view"}
	setPermissionRows(f, root, "inherit", grant)
	setPermissionRows(f, child, "inherit", grant)

	permissionGroupMembership(f, group, outsider, false)
	permissionGroupMembership(f, group, member, false)
	permissionGroupMembership(f, group, member, false)
	f.request(outsider.client, "GET", child.api(), 404, nil, nil)
	f.request(member.client, "GET", child.api(), 200, nil, nil)
	permissionGroupMembership(f, group, member, true)
	f.request(member.client, "GET", child.api(), 404, nil, nil)
	for client, count := range map[*http.Client]int{f.admin: 2, peer.client: 2, member.client: 0, outsider.client: 0} {
		var inbox []notification
		f.request(client, "GET", "/api/notifications", 200, nil, &inbox)
		found := 0
		for _, item := range inbox {
			if item.Kind == "spaceUpdate" && item.Space == space.ID && strings.Contains(item.Detail, "授权组成员") {
				found++
			}
		}
		if found != count {
			t.Fatalf("group notification count %d, want %d", found, count)
		}
	}
}

func TestManagerCanDeleteOwnMixedAuthorBranch(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "edit")
	member := addPermissionAccount(f, "contributor", sp.ID)
	otherManager := addPermissionAccount(f, "co-manager", sp.ID)
	f.inviteManager(sp.ID, otherManager)
	root := f.page(sp.ID, 0, "Guide")
	child := shareTestPage(f, member.client, sp.ID, root.ID, "By another member")
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": true}, nil)
	var page Page
	f.request(f.admin, "GET", child.api(), 200, nil, &page)
	if !page.Deleted {
		t.Fatal("mixed-author branch was not trashed")
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": false}, nil)
	endpoint := root.api() + "/permanent"
	var scope pagePurgePreview
	f.request(f.admin, "GET", endpoint, 200, nil, &scope)
	if scope.Pages != 2 || scope.Others != 1 || scope.Preview == "" {
		t.Fatal(scope)
	}
	for _, who := range []*http.Client{member.client, otherManager.client} {
		f.request(who, "GET", endpoint, 404, nil, nil)
		f.request(who, "DELETE", endpoint, 404, scope, nil)
	}
	f.request(member.client, "GET", child.api()+"/permanent", 404, nil, nil)
	f.request(f.admin, "DELETE", endpoint, 409, map[string]string{}, nil)
	grandchild := shareTestPage(f, member.client, sp.ID, child.ID, "New")
	f.request(f.admin, "DELETE", endpoint, 409, scope, nil)
	f.request(f.admin, "GET", grandchild.api(), 200, nil, nil)
	f.request(f.admin, "GET", endpoint, 200, nil, &scope)
	if scope.Pages != 3 || scope.Others != 2 {
		t.Fatal(scope)
	}
	f.request(f.admin, "DELETE", endpoint, 200, scope, nil)
	for _, p := range []Page{root, child, grandchild} {
		f.request(f.admin, "GET", p.api(), 404, nil, nil)
	}
	f.request(f.admin, "DELETE", endpoint, 404, scope, nil)
}

func TestLivePurgePreservesEarlierTrash(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "edit")
	member := addPermissionAccount(f, "member", sp.ID)
	root := f.page(sp.ID, 0, "Root")
	child := f.page(sp.ID, root.ID, "Trashed earlier")
	setPermissionRows(f, root, "none")
	f.request(f.admin, "PATCH", child.api(), 200, map[string]bool{"deleted": true}, nil)
	var original, remaining Page
	f.request(f.admin, "GET", child.api(), 200, nil, &original)
	var scope pagePurgePreview
	f.request(f.admin, "GET", root.api()+"/permanent", 200, nil, &scope)
	if scope.Pages != 1 {
		t.Fatal(scope)
	}
	f.request(f.admin, "DELETE", root.api()+"/permanent", 200, scope, nil)
	f.request(f.admin, "GET", child.api(), 200, nil, &remaining)
	if !remaining.Deleted || remaining.OriginalPath != original.OriginalPath || remaining.TrashExpiresAt != original.TrashExpiresAt {
		t.Fatal(remaining)
	}
	f.request(f.admin, "PATCH", child.api(), 200, map[string]bool{"deleted": false}, nil)
	f.request(member.client, "GET", child.api(), 404, nil, nil)
}
