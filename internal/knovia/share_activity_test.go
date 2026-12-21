package knovia

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func shareActivity(f *fixture, client *http.Client, kind string) []notification {
	f.t.Helper()
	var inbox []notification
	f.request(client, "GET", "/api/notifications", 200, nil, &inbox)
	var alerts []notification
	for _, alert := range inbox {
		if alert.Kind == kind {
			alerts = append(alerts, alert)
		}
	}
	return alerts
}

func TestShareActivityPicksNewlyPublicPagesByAuthor(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	editor := addPermissionAccount(f, "editor", space.ID)
	root := shareTestPage(f, writer.client, space.ID, 0, "手册")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "章节")
	foreign := shareTestPage(f, editor.client, space.ID, chapter.ID, "附录")
	own := f.page(space.ID, root.ID, "管理员创建的章节")
	setPermissionRows(f, root, "inherit", pageGrant{User: editor.id, Role: "none"})
	setPermissionRows(f, foreign, "inherit", pageGrant{User: editor.id, Role: "view"})

	path := root.api() + "/share"
	input := map[string]any{"descendants": true, "action": "add", "pages": []int64{foreign.ID}}
	f.request(f.admin, "PUT", path, 409, input, nil)
	if got := shareActivity(f, writer.client, "pageShared"); len(got) != 0 {
		t.Fatalf("rolled back publication notified author: %+v", got)
	}
	input["pages"] = []int64{own.ID, foreign.ID, chapter.ID, chapter.ID}
	var result struct{ Share shareRecord }
	f.request(f.admin, "PUT", path, 200, input, &result)
	f.request(f.admin, "PUT", path, 200, input, nil)
	selectShareChapters(f, f.admin, result.Share.ID, chapter.ID)
	// A second active path does not change the page's public status.
	testShare(f, f.admin, chapter, false, false)
	got := shareActivity(f, writer.client, "pageShared")
	if len(got) != 1 || got[0].Page != root.ID || got[0].Request != result.Share.ID || got[0].Actor != "管理员" || !strings.Contains(got[0].Detail, "2 页") {
		t.Fatalf("expected one batch for the root and chapter: %+v", got)
	}
	got = shareActivity(f, editor.client, "pageShared")
	if len(got) != 1 || got[0].Page != foreign.ID || got[0].Title != foreign.Title {
		t.Fatalf("expected only the editor's own chapter: %+v", got)
	}
	raw := string(f.request(editor.client, "GET", "/api/notifications", 200, nil, nil))
	if strings.Contains(raw, root.Title) || strings.Contains(raw, result.Share.Token) {
		t.Fatalf("notification leaked share source: %s", raw)
	}
	if got := shareActivity(f, f.admin, "pageShared"); len(got) != 0 {
		t.Fatalf("self notification: %+v", got)
	}
	setPermissionRows(f, foreign, "inherit")
	if got := shareActivity(f, editor.client, "pageShared"); len(got) != 0 {
		t.Fatalf("inaccessible chapter still visible: %+v", got)
	}
}

func TestShareActivityLegacyRootAndSeparateSelection(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := shareTestPage(f, writer.client, space.ID, 0, "手册")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "章节")
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": true}, nil)
	record := testShare(f, f.admin, root, true, false)
	operationEvent(f, space.ID, 1, record.ID, "share", "share.create", "success")
	operationEvent(f, space.ID, 1, record.ID, "share", "share.scope", "success")
	selectShareChapters(f, f.admin, record.ID, chapter.ID)
	selectShareChapters(f, f.admin, record.ID, chapter.ID)
	operationEvent(f, space.ID, 1, record.ID, "share", "share.chapters", "success")
	got := shareActivity(f, writer.client, "pageShared")
	if len(got) != 2 || got[0].Page != chapter.ID || got[1].Page != root.ID || got[1].Request != record.ID {
		t.Fatalf("expected one notification for each publication: %+v", got)
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": false}, nil)
	operationEvent(f, space.ID, 1, record.ID, "share", "share.revoke", "success")
}

func TestShareActivityAutoNewAndCopiedTree(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "手册")
	private := f.page(space.ID, root.ID, "私有目录")
	var result struct{ Share shareRecord }
	f.request(f.admin, "PUT", root.api()+"/share", 200, map[string]bool{"descendants": true, "autoNewChildren": true}, &result)
	shareTestPage(f, writer.client, space.ID, private.ID, "未加入")
	fresh := shareTestPage(f, writer.client, space.ID, root.ID, "新章节")
	source := f.page(space.ID, 0, "其他作者的原件")
	f.page(space.ID, source.ID, "副页")
	var copied Page
	f.request(writer.client, "POST", source.api()+"/copy", 201, bulkDestination{space.ID, fresh.ID}, &copied)
	got := shareActivity(f, writer.client, "pageShared")
	if len(got) != 2 || got[0].Page != copied.ID || !strings.Contains(got[0].Detail, "2 页") || got[1].Page != fresh.ID || got[1].Request != result.Share.ID {
		t.Fatalf("expected new page and copy batch under published parent: %+v", got)
	}
}

func TestShareActivityConsentResultsAndRevocation(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "writer", space.ID)
	root := shareTestPage(f, owner.client, space.ID, 0, "手册")
	first := shareTestPage(f, writer.client, space.ID, root.ID, "第一章")
	second := shareTestPage(f, writer.client, space.ID, root.ID, "第二章")
	record := testShare(f, owner.client, root, true, false)
	path := fmt.Sprintf("/api/shares/%d", record.ID)
	f.request(owner.client, "POST", path+"/candidates", 200, map[string]any{"pages": []int64{first.ID, second.ID}}, nil)
	var view shareInvitationView
	f.request(writer.client, "GET", path+"/invitation", 200, nil, &view)
	decide := func(choices ...shareDecision) {
		t.Helper()
		input := map[string]any{"invitationId": view.InvitationID, "decisions": choices}
		f.request(writer.client, "PATCH", path+"/invitation", 200, input, nil)
		f.request(writer.client, "PATCH", path+"/invitation", 200, input, nil)
	}
	decide(shareDecision{first.ID, "approved"}, shareDecision{second.ID, "declined"}, shareDecision{first.ID, "approved"})
	got := shareActivity(f, owner.client, "shareResult")
	if len(got) != 1 || got[0].Page != root.ID || got[0].Request != record.ID || got[0].Actor != "writer" ||
		!strings.Contains(got[0].Detail, "同意 1 页") || !strings.Contains(got[0].Detail, "拒绝 1 页") {
		t.Fatalf("expected one consent summary for the link creator: %+v", got)
	}
	if got := shareActivity(f, writer.client, "pageShared"); len(got) != 0 {
		t.Fatalf("author approved own page: %+v", got)
	}
	decide(shareDecision{first.ID, "withdrawn"})
	operationEvent(f, space.ID, writer.id, record.ID, "share", "share.decision", "success")
	operationEvent(f, space.ID, writer.id, record.ID, "share", "share.withdraw", "success")
	got = shareActivity(f, owner.client, "shareRevoked")
	if len(got) != 1 || got[0].Request != record.ID || !strings.Contains(got[0].Detail, "撤回 1 页") {
		t.Fatalf("expected an effective withdrawal: %+v", got)
	}
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", space.ID, record.ID), 200, nil, nil)
	got = shareActivity(f, owner.client, "shareRevoked")
	if len(got) < 1 || got[0].Actor != "管理员" || got[0].Request != record.ID || !strings.Contains(got[0].Detail, "撤销") {
		t.Fatalf("missing administrator revocation: %+v", got)
	}
	newLink := testShare(f, owner.client, root, false, false)
	f.request(owner.client, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", space.ID, newLink.ID), 200, nil, nil)
	if self := shareActivity(f, owner.client, "shareRevoked"); len(self) != len(got) {
		t.Fatalf("owner received own link cancellation: %+v", self)
	}
}

func TestShareActivityMailChecksThePublishingLink(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "根页")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "章节")
	link := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, link.ID, chapter.ID)
	alert := notification{Page: chapter.ID, Space: space.ID, Request: link.ID, Kind: "pageShared"}
	if !pageSharedActive(f.app.db, alert) {
		t.Fatal("missing active source")
	}
	testShare(f, writer.client, chapter, false, false)
	testShare(f, f.admin, root, false, false)
	if pageSharedActive(f.app.db, alert) {
		t.Fatal("a separate link kept a stale notification eligible for email")
	}
}

func TestShareActivityMixedVisibilityDoesNotCountPrivateChapters(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "管理员手册")
	public := shareTestPage(f, writer.client, space.ID, root.ID, "第一章")
	restricted := shareTestPage(f, writer.client, space.ID, public.ID, "保密章节")
	setPermissionRows(f, restricted, "none")
	link := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, link.ID, public.ID, restricted.ID)
	got := shareActivity(f, writer.client, "pageShared")
	if len(got) != 1 || got[0].Page != public.ID || strings.Contains(got[0].Detail, "2 页") {
		t.Fatalf("inaccessible chapter counted in a visible notification: %+v", got)
	}
}

func TestShareActivityOverlappingAutoAddNotifiesOnceForAnotherSharer(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "根页")
	f.inviteManager(space.ID, writer)
	var result struct{ Share shareRecord }
	for _, client := range []*http.Client{f.admin, writer.client} {
		f.request(client, "PUT", root.api()+"/share", 200, map[string]bool{"descendants": true, "autoNewChildren": true}, &result)
	}
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "新章节")
	got := shareActivity(f, writer.client, "pageShared")
	if len(got) != 1 || got[0].Page != chapter.ID || got[0].Actor != "管理员" {
		t.Fatalf("own link suppressed or duplicated another sharer's notification: %+v", got)
	}
}

func TestShareActivityPausedWithdrawalAndCancellationRedactRoot(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "writer", space.ID)
	root := shareTestPage(f, owner.client, space.ID, 0, "受限手册")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "内部章节")
	record := testShare(f, owner.client, root, true, false)
	path := fmt.Sprintf("/api/shares/%d", record.ID)
	f.request(owner.client, "POST", path+"/candidates", 200, map[string]any{"pages": []int64{chapter.ID}}, nil)
	var view shareInvitationView
	f.request(writer.client, "GET", path+"/invitation", 200, nil, &view)
	decide := func(state string) {
		t.Helper()
		f.request(writer.client, "PATCH", path+"/invitation", 200, map[string]any{"invitationId": view.InvitationID, "decisions": []shareDecision{{chapter.ID, state}}}, nil)
	}
	decide("approved")
	decide("withdrawn")
	setPermissionRows(f, root, "none")
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", space.ID, record.ID), 404, nil, nil)
	raw := string(f.request(owner.client, "GET", "/api/notifications", 200, nil, nil))
	if strings.Contains(raw, root.Title) || strings.Contains(raw, chapter.Title) || strings.Contains(raw, record.Token) {
		t.Fatalf("unsafe or missing history when access was lost: %s", raw)
	}
	if got := shareActivity(f, owner.client, "shareRevoked"); len(got) != 0 {
		t.Fatalf("paused link changes should not trigger optional email: %+v", got)
	}
}

func TestShareEmailsUseAuthenticatedNotificationLinks(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "writer", space.ID)
	box := f.configureAccountMail()
	const prefs = "/api/account/notification-preferences"
	f.request(writer.client, "PUT", prefs, 200, map[string]bool{"emailShareInvites": true, "emailPageShared": true}, nil)
	f.request(owner.client, "PUT", prefs, 200, map[string]bool{"emailShareRevoked": true}, nil)
	root := shareTestPage(f, owner.client, space.ID, 0, "手册")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "章节")
	link := testShare(f, owner.client, root, true, false)
	f.request(owner.client, "POST", fmt.Sprintf("/api/shares/%d/candidates", link.ID), 200, map[string]any{"pages": []int64{chapter.ID}}, nil)
	checkAccountNotice(t, box, "writer@permissions.example.test", "?notice=shareInvite-", link.Token)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", space.ID, link.ID), 200, nil, nil)
	checkAccountNotice(t, box, "owner@permissions.example.test", "?notice=shareRevoked-", link.Token)
	public := testShare(f, f.admin, chapter, false, false)
	checkAccountNotice(t, box, "writer@permissions.example.test", "?notice=pageShared-", public.Token)
}
