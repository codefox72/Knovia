package knovia

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func createInvitationPage(f *fixture, client *http.Client, space, parent int64, title string) Page {
	f.t.Helper()
	var page Page
	f.request(client, "POST", "/api/pages", 201, Page{Space: space, Parent: parent, Title: title}, &page)
	return page
}

func TestShareInvitationsGroupRetryAndIsolateDecisions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "writer", space.ID)
	outsider := addPermissionAccount(f, "outsider", space.ID)
	book := createInvitationPage(f, owner.client, space.ID, 0, "手册")
	root := createInvitationPage(f, owner.client, space.ID, book.ID, "分册")
	own := createInvitationPage(f, owner.client, space.ID, root.ID, "作者简介")
	a := createInvitationPage(f, writer.client, space.ID, root.ID, "第一章")
	b := createInvitationPage(f, writer.client, space.ID, own.ID, "第二章")
	c := createInvitationPage(f, writer.client, space.ID, root.ID, "新增章节")
	first := testShare(f, owner.client, root, true, false)
	second := testShare(f, owner.client, book, true, false)
	path := func(item shareRecord) string { return fmt.Sprintf("/api/shares/%d", item.ID) }
	candidates := path(first) + "/candidates"
	invitation := path(first) + "/invitation"
	selectPages := func(ids ...int64) any { return map[string]any{"pages": ids} }

	var batch struct{ Pages []shareCandidate }
	f.request(owner.client, "GET", candidates, 200, nil, &batch)
	states := map[int64]string{}
	for _, page := range batch.Pages {
		states[page.ID] = page.State
		if page.Author != "writer" {
			t.Fatalf("incorrect author: %+v", page)
		}
		if page.ID == b.ID && page.ParentTitle != own.Title {
			t.Fatalf("missing readable parent of nested candidate: %+v", page)
		}
	}
	if len(states) != 3 || states[a.ID] != "available" || states[b.ID] != "available" || states[c.ID] != "available" {
		t.Fatalf("unexpected candidates: %+v", batch)
	}
	f.request(f.admin, "POST", candidates, 404, selectPages(a.ID), nil)
	f.request(owner.client, "POST", candidates, 404, selectPages(own.ID), nil)
	f.request(owner.client, "POST", candidates, 404, selectPages(a.ID, book.ID), nil)
	f.request(writer.client, "GET", invitation, 404, nil, nil)
	f.request(owner.client, "POST", candidates, 200, selectPages(a.ID, b.ID, a.ID), nil)
	f.request(outsider.client, "GET", invitation, 404, nil, nil)
	var alerts []notification
	f.request(writer.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 1 || alerts[0].Kind != "shareInvite" || alerts[0].Request != first.ID || alerts[0].Actor != "owner" || alerts[0].Seen {
		t.Fatalf("incorrect grouped notification: %+v", alerts)
	}
	alert := alerts[0]
	f.request(writer.client, "POST", fmt.Sprintf("/api/notifications/shareInvite/%d/read", alert.ID), 200, nil, nil)
	f.request(owner.client, "POST", candidates, 200, selectPages(a.ID, b.ID), nil)
	f.request(writer.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 1 || alerts[0].ID != alert.ID || !alerts[0].Seen {
		t.Fatalf("duplicate request replaced the existing notification: %+v", alerts)
	}
	var view shareInvitationView
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	if view.InvitationID != alert.ID || len(view.Pages) != 2 || view.Title != root.Title || view.Sharer != "owner" || view.Indexable {
		t.Fatalf("incorrect recipient view: %+v", view)
	}
	decide := func(id int64, choices ...shareDecision) any {
		return map[string]any{"invitationId": id, "decisions": choices}
	}
	approve := shareDecision{a.ID, "approved"}
	decline := shareDecision{b.ID, "declined"}
	f.request(owner.client, "POST", candidates, 200, selectPages(c.ID), nil)
	f.request(writer.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 1 || alerts[0].ID <= alert.ID || alerts[0].Seen {
		t.Fatalf("expanded batch must become unread: %+v", alerts)
	}
	f.request(writer.client, "PATCH", invitation, 409, decide(view.InvitationID, approve), nil)
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	f.request(outsider.client, "PATCH", invitation, 404, decide(view.InvitationID, approve), nil)
	f.request(writer.client, "PATCH", invitation, 404, decide(view.InvitationID, approve, shareDecision{own.ID, "approved"}), nil)
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(first.Token, a.ID), 404, nil, nil)
	f.request(owner.client, "POST", path(second)+"/candidates", 200, selectPages(a.ID), nil)
	f.request(writer.client, "PATCH", invitation, 200, decide(view.InvitationID, approve, decline), &view)
	f.request(writer.client, "PATCH", invitation, 200, decide(view.InvitationID, approve, decline), nil)
	for page, status := range map[int64]int{a.ID: 200, b.ID: 404, c.ID: 404} {
		f.request(guest, "GET", publicChapterPath(first.Token, page), status, nil, nil)
	}
	f.request(guest, "GET", publicChapterPath(second.Token, a.ID), 404, nil, nil)
	var other shareInvitationView
	f.request(writer.client, "GET", path(second)+"/invitation", 200, nil, &other)
	f.request(writer.client, "PATCH", path(second)+"/invitation", 200, decide(other.InvitationID, approve), nil)
	f.request(writer.client, "PATCH", invitation, 200, decide(view.InvitationID, shareDecision{a.ID, "withdrawn"}), nil)
	f.request(writer.client, "PATCH", invitation, 409, decide(view.InvitationID, approve), nil)
	f.request(writer.client, "PATCH", invitation, 409, decide(view.InvitationID, shareDecision{b.ID, "approved"}), nil)
	f.request(owner.client, "POST", candidates, 200, selectPages(a.ID, b.ID), &batch)
	for _, p := range batch.Pages {
		if p.ID == a.ID && p.State != "withdrawn" || p.ID == b.ID && p.State != "declined" || p.ID == c.ID && p.State != "pending" {
			t.Fatalf("repeat selection overwrote a decision: %+v", p)
		}
	}
	f.request(guest, "GET", publicChapterPath(first.Token, a.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(second.Token, a.ID), 200, nil, nil)
	var list struct{ Invitations []shareInvitationView }
	f.request(writer.client, "GET", fmt.Sprintf("/api/share-invitations?space=%d", space.ID), 200, nil, &list)
	if len(list.Invitations) != 2 {
		t.Fatalf("missing consent history: %+v", list)
	}
	f.request(writer.client, "GET", "/api/share-invitations?space=1", 200, nil, &list)
	if len(list.Invitations) != 0 {
		t.Fatal("space filter included another space's invitations")
	}
	d := createInvitationPage(f, outsider.client, space.ID, root.ID, "另一位作者的章节")
	f.request(owner.client, "PUT", root.api()+"/share", 200, map[string]any{"id": first.ID, "indexable": true}, nil)
	f.request(owner.client, "POST", candidates, 200, selectPages(c.ID, d.ID), nil)
	f.request(writer.client, "PATCH", invitation, 409, decide(view.InvitationID, shareDecision{c.ID, "approved"}), nil)
	for client, expected := range map[*http.Client]int64{writer.client: c.ID, outsider.client: d.ID} {
		f.request(client, "GET", invitation, 200, nil, &view)
		if !view.Indexable || len(view.Pages) != 1 || view.Pages[0].ID != expected {
			t.Fatalf("multi-author invitation exposed the wrong pages: %+v", view)
		}
	}
}

func TestShareInvitationRedactsUnreadableTitlesAndAllowsWithdrawOnPause(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "sharer", space.ID)
	writer := addPermissionAccount(f, "chapter", space.ID)
	root := createInvitationPage(f, owner.client, space.ID, 0, "保密根标题")
	page := createInvitationPage(f, writer.client, space.ID, root.ID, "我的章节")
	hidden := createInvitationPage(f, writer.client, space.ID, root.ID, "不可见的章节")
	nested := createInvitationPage(f, writer.client, space.ID, hidden.ID, "不可见路径上的孙章节")
	setPermissionRows(f, root, "none", pageGrant{User: owner.id, Role: "view"})
	setPermissionRows(f, page, "inherit", pageGrant{User: writer.id, Role: "view"})
	setPermissionRows(f, hidden, "inherit", pageGrant{User: owner.id, Role: "none"})
	setPermissionRows(f, nested, "inherit", pageGrant{User: owner.id, Role: "view"})
	expectPagePermission(f, writer, root, "none")
	expectPagePermission(f, owner, nested, "view")
	item := testShare(f, owner.client, root, true, false)
	candidates := fmt.Sprintf("/api/shares/%d/candidates", item.ID)
	invitation := fmt.Sprintf("/api/shares/%d/invitation", item.ID)
	body := f.request(owner.client, "GET", candidates, 200, nil, nil)
	for _, p := range []Page{hidden, nested} {
		if strings.Contains(string(body), p.Title) {
			t.Errorf("candidate listing disclosed %q", p.Title)
		}
		f.request(owner.client, "POST", candidates, 404, map[string]any{"pages": []int64{p.ID}}, nil)
	}
	f.request(owner.client, "POST", candidates, 200, map[string]any{"pages": []int64{page.ID}}, nil)
	var view shareInvitationView
	for _, path := range []string{"/api/notifications", "/api/share-invitations", invitation} {
		body := f.request(writer.client, "GET", path, 200, nil, nil)
		if strings.Contains(string(body), root.Title) || strings.Contains(string(body), item.Token) || !strings.Contains(string(body), "站外分享") {
			t.Fatalf("incorrect title redaction on %s: %s", path, body)
		}
	}
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	decide := func(state string) any {
		return map[string]any{"invitationId": view.InvitationID, "decisions": []shareDecision{{page.ID, state}}}
	}
	setPermissionRows(f, page, "inherit")
	f.request(writer.client, "PATCH", invitation, 404, decide("approved"), nil)
	var alerts []notification
	f.request(writer.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) > 0 {
		t.Fatalf("inaccessible invitation visible as notification: %+v", alerts)
	}
	setPermissionRows(f, page, "inherit", pageGrant{User: writer.id, Role: "view"})
	f.request(writer.client, "PATCH", invitation, 200, decide("approved"), nil)
	f.request(browser(t), "GET", publicChapterPath(item.Token, page.ID), 200, nil, nil)
	setPermissionRows(f, root, "none")
	f.request(owner.client, "GET", candidates, 404, nil, nil)
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	if len(view.Pages) != 1 || view.Pages[0].State != "approved" {
		t.Fatalf("original author cannot revisit approval: %+v", view)
	}
	f.request(writer.client, "PATCH", invitation, 200, decide("withdrawn"), nil)
	setPermissionRows(f, root, "none", pageGrant{User: owner.id, Role: "view"})
	f.request(browser(t), "GET", publicChapterPath(item.Token, page.ID), 404, nil, nil)
}

func TestShareWithdrawalWhileChapterHiddenOrMoved(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "handbook", space.ID)
	writer := addPermissionAccount(f, "contributor", space.ID)
	root := createInvitationPage(f, owner.client, space.ID, 0, "发行手册")
	hidden := createInvitationPage(f, writer.client, space.ID, root.ID, "保密章节")
	moved := createInvitationPage(f, writer.client, space.ID, root.ID, "已移动章节")
	item := testShare(f, owner.client, root, true, false)
	path := fmt.Sprintf("/api/shares/%d", item.ID)
	f.request(owner.client, "POST", path+"/candidates", 200, map[string]any{"pages": []int64{hidden.ID, moved.ID}}, nil)
	var view shareInvitationView
	f.request(writer.client, "GET", path+"/invitation", 200, nil, &view)
	decide := func(state string) any {
		return map[string]any{"invitationId": view.InvitationID, "decisions": []shareDecision{{hidden.ID, state}, {moved.ID, state}}}
	}
	f.request(writer.client, "PATCH", path+"/invitation", 200, decide("approved"), nil)
	setPermissionRows(f, hidden, "inherit", pageGrant{User: writer.id, Role: "none"})
	f.request(f.admin, "PATCH", moved.api(), 200, map[string]any{"parent": 0}, nil)
	got := f.request(writer.client, "GET", path+"/invitation", 200, nil, &view)
	if strings.Contains(string(got), hidden.Title) || !strings.Contains(string(got), moved.Title) || len(view.Pages) != 2 {
		t.Fatalf("withdrawal history exposed a hidden title or lost an approval: %s", got)
	}
	for _, p := range view.Pages {
		if p.Unreadable != (p.ID == hidden.ID) {
			t.Fatalf("incorrect internal link availability: %+v", p)
		}
	}
	f.request(writer.client, "PATCH", path+"/invitation", 200, decide("withdrawn"), nil)
	f.request(writer.client, "PATCH", path+"/invitation", 200, decide("withdrawn"), nil)
	setPermissionRows(f, hidden, "inherit")
	f.request(f.admin, "PATCH", moved.api(), 200, map[string]any{"parent": root.ID}, nil)
	for _, p := range []Page{hidden, moved} {
		f.request(browser(t), "GET", publicChapterPath(item.Token, p.ID), 404, nil, nil)
	}
}
