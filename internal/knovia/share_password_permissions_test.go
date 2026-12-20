package knovia

import (
	"fmt"
	"net/http"
	"testing"
)

func unlockProtectedLink(f *fixture, guest *http.Client, link passwordShare) {
	f.t.Helper()
	passwordRequest(f, guest, "POST", "/api/public/"+link.Token+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
}

func TestSharePasswordChildPermissionChanges(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	guest := browser(t)
	create := func(title string) (Page, Page, passwordShare) {
		root := shareTestPage(f, owner.client, space.ID, 0, title)
		child := shareTestPage(f, owner.client, space.ID, root.ID, "chapter")
		link := passwordLink(f, owner.client, root, map[string]any{"descendants": true, "passwordAction": "set", "password": sampleSharePassword})
		unlockProtectedLink(f, guest, link)
		passwordRequest(f, guest, "GET", publicChapterPath(link.Token, child.ID), nil, 200, nil)
		return root, child, link
	}
	root, child, link := create("root")
	_, other, unrelated := create("unrelated")
	path := child.api() + "/permissions"
	restrict := map[string]any{"restricted": true, "grants": []pageGrant{{User: owner.id, Role: "view"}}}
	var preview permissionImpact
	f.request(f.admin, "POST", path+"/preview", 200, restrict, &preview)
	if preview.RemovedLinks != 1 {
		t.Fatal("preview failed to detect narrowed link")
	}
	chapter := publicChapterPath(link.Token, child.ID)
	passwordRequest(f, guest, "GET", chapter, nil, 200, nil)
	restrict["preview"] = preview.Preview
	f.request(f.admin, "PUT", path, 200, restrict, nil)
	passwordRequest(f, guest, "GET", "/api/public/"+link.Token, nil, 401, nil)
	passwordRequest(f, guest, "GET", publicChapterPath(unrelated.Token, other.ID), nil, 200, nil)
	fresh := browser(t)
	unlockProtectedLink(f, fresh, link)
	passwordRequest(f, fresh, "GET", chapter, nil, 404, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"restricted": false}, nil)
	passwordRequest(f, guest, "GET", chapter, nil, 401, nil)
	passwordRequest(f, fresh, "GET", chapter, nil, 200, nil)
	var current passwordResult
	f.request(owner.client, "GET", root.api()+"/share", 200, nil, &current)
	if current.Share.AccessGeneration != link.AccessGeneration+1 {
		t.Fatal("expected one generation change for one narrowing")
	}
}

func TestSharePasswordGroupAndRoleNarrowing(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	root := shareTestPage(f, owner.client, space.ID, 0, "book")
	child := shareTestPage(f, owner.client, space.ID, root.ID, "article")
	group := permissionScenarioGroup(f, "writers", owner)
	setPermissionRows(f, child, "view", pageGrant{Group: group, Role: "edit"})
	link := passwordLink(f, owner.client, root, map[string]any{"descendants": true, "passwordAction": "set", "password": sampleSharePassword})
	guest := browser(t)
	api := "/api/public/" + link.Token
	chapter := publicChapterPath(link.Token, child.ID)
	unlockProtectedLink(f, guest, link)
	passwordRequest(f, guest, "GET", chapter, nil, 200, nil)
	permissionGroupMembership(f, group, owner, true)
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	permissionGroupMembership(f, group, owner, false)
	passwordRequest(f, guest, "GET", chapter, nil, 401, nil)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "publisher", "abilities": []string{"share"}}, nil)
	setPermissionRows(f, child, "set:1")
	unlockProtectedLink(f, guest, link)
	passwordRequest(f, guest, "GET", chapter, nil, 200, nil)
	f.updateAccess(space.ID, map[string]any{"action": "set", "set": 1, "name": "publisher", "abilities": []string{"edit"}})
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
}

func TestSharePasswordAuthorLosesAccess(t *testing.T) {
	for _, action := range []string{"suspend", "leave", "resign", "spaceDefault"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			owner := addPermissionAccount(f, "owner", space.ID)
			author := addPermissionAccount(f, "author", space.ID)
			root := shareTestPage(f, owner.client, space.ID, 0, "book")
			child := shareTestPage(f, author.client, space.ID, root.ID, "article")
			if action == "resign" {
				f.inviteManager(space.ID, author)
				setPermissionRows(f, child, "inherit", pageGrant{User: author.id, Role: "none"})
			}
			if action == "spaceDefault" {
				setPermissionRows(f, root, "inherit", pageGrant{User: owner.id, Role: "edit"})
			}
			link := passwordLink(f, owner.client, root, map[string]any{"descendants": true, "pages": []int64{child.ID}, "passwordAction": "set", "password": sampleSharePassword})
			path := fmt.Sprintf("/api/shares/%d/invitation", link.ID)
			var invite shareInvitationView
			f.request(author.client, "GET", path, 200, nil, &invite)
			f.request(author.client, "PATCH", path, 200, map[string]any{"invitationId": invite.InvitationID, "decisions": []shareDecision{{child.ID, "approved"}}}, nil)
			guest := browser(t)
			unlockProtectedLink(f, guest, link)
			passwordRequest(f, guest, "GET", publicChapterPath(link.Token, child.ID), nil, 200, nil)
			switch action {
			case "suspend":
				f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": author.id, "suspended": true}, nil)
			case "spaceDefault":
				f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "space", "name": "changed", "defaultRole": "none"}, nil)
			default:
				f.request(author.client, "POST", participationURL(space.ID), 200, map[string]any{"action": action}, nil)
			}
			passwordRequest(f, guest, "GET", "/api/public/"+link.Token, nil, 401, nil)
		})
	}
}
