package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type feedbackView struct {
	ID, Page, Source, Revision, HistoryID    int64
	Published                                *int64
	Kind, Status, Note, Block, Title, Result string
	Changed, CanHandle                       bool
}

func feedbackRequest(p Page, user int64, kind string) map[string]any {
	return map[string]any{"userId": user, "current": p.Revision, "epoch": p.Epoch, "kind": kind}
}

func (f *fixture) feedbackItems(a permissionAccount, p Page, params string) []feedbackView {
	f.t.Helper()
	path := p.api()
	if p.ID == 0 {
		path = fmt.Sprintf("/api/spaces/%d", p.Space)
	}
	var result struct{ Items []feedbackView }
	f.request(a.client, "GET", fmt.Sprintf("%s/feedback?userId=%d", path, a.id)+params, 200, nil, &result)
	return result.Items
}

func (f *fixture) feedbackNotice(a permissionAccount, p Page, want string) notification {
	f.t.Helper()
	var alerts []notification
	f.request(a.client, "GET", "/api/notifications", 200, nil, &alerts)
	var match notification
	for _, item := range alerts {
		if item.Kind != "pageFeedback" || item.Page != p.ID {
			continue
		}
		if match.ID != 0 || item.Title != p.Title {
			f.t.Fatalf("duplicate or stale notices: %+v", alerts)
		}
		match = item
	}
	if match.Detail != want {
		f.t.Fatalf("want %q, got notices %+v", want, alerts)
	}
	return match
}

func TestPageFeedbackReadOnlyPrivacyAndDedup(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "reader", space.ID)
	b := addPermissionAccount(f, "another", space.ID)
	outside := addPermissionAccount(f, "guest", 0)
	admin := permissionAccount{1, f.admin}
	p := f.page(space.ID, 0, "Reader manual")
	const block = "kb-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p data-knovia-block="` + block + `">Paragraph</p>`}, &p)
	path := p.api() + "/feedback"
	in := feedbackRequest(p, a.id, "outdated")
	in["note"] = "  private note  "
	f.request(browser(t), "POST", path, 401, in, nil)
	f.request(outside.client, "POST", path, 404, feedbackRequest(p, outside.id, "helpful"), nil)
	f.request(b.client, "POST", path, 404, in, nil)
	f.request(b.client, "GET", path+"?userId="+fmt.Sprint(a.id), 404, nil, nil)
	f.request(b.client, "GET", path, 404, nil, nil)
	for key, value := range map[string]any{"current": nil, "epoch": p.Epoch + 1, "kind": "other", "note": strings.Repeat("字", 501), "block": "<tag>"} {
		bad := maps.Clone(in)
		bad[key] = value
		code := 400
		if key == "current" || key == "epoch" {
			code = 409
		}
		f.request(a.client, "POST", path, code, bad, nil)
	}
	var first, again feedbackView
	f.request(a.client, "POST", path, 200, in, &first)
	f.request(a.client, "POST", path, 200, in, &again)
	if first.ID == 0 || first.ID != again.ID || first.Status != "pending" || first.Kind != "outdated" || first.Note != "private note" || first.Source != p.Revision || first.CanHandle {
		t.Fatal(first, again)
	}
	in["kind"] = "incorrect"
	f.request(a.client, "POST", path, 409, in, nil)
	in["block"] = "kb-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	f.request(a.client, "POST", path, 409, in, nil)
	in["block"] = block
	var second feedbackView
	f.request(a.client, "POST", path, 200, in, &second)
	if second.ID == first.ID || second.Block != block {
		t.Fatal(second)
	}
	if got := f.feedbackItems(b, p, ""); len(got) != 0 {
		t.Fatal(got)
	}
	f.request(b.client, "GET", fmt.Sprintf("%s?userId=%d&id=%d", path, b.id, first.ID), 404, nil, nil)
	f.request(b.client, "POST", path, 200, feedbackRequest(p, b.id, "helpful"), nil)
	f.feedbackNotice(b, p, "")
	if got := f.feedbackItems(admin, Page{Space: space.ID}, ""); len(got) != 2 || got[0].Page != p.ID || !got[0].CanHandle {
		t.Fatal(got)
	}
	if got := f.feedbackItems(a, p, ""); len(got) != 2 || got[0].CanHandle {
		t.Fatal(got)
	}
	f.request(a.client, "PUT", p.api(), 404, saveInput{Title: p.Title, HTML: "<p>overwrite</p>", Revision: p.Revision}, nil)
	f.request(a.client, "POST", p.api()+"/comments", 404, Comment{Body: "discussion"}, nil)
	f.request(a.client, "PUT", path, 404, map[string]any{"userId": a.id, "id": first.ID, "revision": first.Revision, "current": p.Revision, "epoch": p.Epoch, "status": "fixed"}, nil)
	var clone Page
	f.request(f.admin, "POST", p.api()+"/copy", 201, map[string]int64{"space": space.ID}, &clone)
	if got := f.feedbackItems(admin, clone, ""); len(got) != 0 {
		t.Fatal(got)
	}
	share := testShare(f, f.admin, p, false, false)
	if data := f.request(browser(t), "GET", "/api/public/"+share.Token, 200, nil, nil); bytes.Contains(data, []byte("private note")) {
		t.Fatal(string(data))
	}
	var official Page
	f.request(a.client, "GET", p.api(), 200, nil, &official)
	if official.Revision != p.Revision || official.HTML != p.HTML {
		t.Fatal(official)
	}
}

func TestPageFeedbackHandoverResolutionAndHistory(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	old := addPermissionAccount(f, "old-owner", space.ID)
	next := addPermissionAccount(f, "new-owner", space.ID)
	a := addPermissionAccount(f, "reader", space.ID)
	admin := permissionAccount{1, f.admin}
	p := f.page(space.ID, 0, "Runbook")
	path := p.api() + "/feedback"
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "custom", "abilities": []string{"download"}}, nil)
	setPermissionRows(f, p, "edit", pageGrant{User: a.id, Role: "set:1"})
	f.handoverPlan(p, old.id)
	f.request(old.client, "PUT", p.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": old.id, "current": 0, "revision": 1}, nil)
	in := feedbackRequest(p, a.id, "unclear")
	in["note"] = "Missing details"
	var item feedbackView
	f.request(a.client, "POST", path, 200, in, &item)
	alert := f.feedbackNotice(old, p, "pending")
	if alert.Request != item.ID || len(f.feedbackItems(admin, p, "")) != 0 {
		t.Fatal(alert)
	}
	change := map[string]any{"id": item.ID, "revision": item.Revision, "userId": old.id, "current": 0, "epoch": 0, "status": "processing"}
	f.request(old.client, "PUT", path, 200, change, &item)
	f.request(old.client, "PUT", path, 409, change, nil)
	change["revision"] = item.Revision
	handover, _ := f.handoverPreview(space.ID, next.id, p.ID)
	f.request(f.admin, "POST", handoverPath(space.ID), 200, handover, nil)
	f.feedbackNotice(old, p, "")
	f.feedbackNotice(next, p, "") // Covered by the batch handover summary.
	f.request(old.client, "GET", fmt.Sprintf("/api/notifications/pageFeedback/%d", alert.ID), 404, nil, nil)
	f.request(old.client, "PUT", path, 404, change, nil)
	if got := f.feedbackItems(old, p, ""); len(got) > 0 {
		t.Fatal(got)
	}
	if got := f.feedbackItems(next, Page{Space: p.Space}, ""); len(got) != 1 || got[0].Status != "processing" {
		t.Fatal(got)
	}
	p.Title = "New runbook"
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": p.Title}, nil)
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	f.request(a.client, "POST", path, 409, in, nil)
	change["userId"], change["status"], change["link"], change["result"] = next.id, "fixed", true, "Updated steps"
	f.request(next.client, "PUT", path, 409, change, nil)
	if got := f.feedbackItems(next, p, ""); len(got) != 1 || !got[0].Changed || got[0].HistoryID == 0 || got[0].Source != 0 {
		t.Fatal(got)
	}
	change["current"] = p.Revision
	f.request(next.client, "PUT", path, 200, change, &item)
	change["revision"] = item.Revision
	f.request(next.client, "PUT", path, 409, change, nil)
	f.feedbackNotice(next, p, "")
	if got := f.feedbackItems(next, Page{Space: p.Space}, ""); len(got) > 0 {
		t.Fatal(got)
	}
	if got := f.feedbackItems(a, p, ""); len(got) != 1 || got[0].Status != "fixed" || got[0].Published == nil || *got[0].Published != p.Revision || got[0].Result != "Updated steps" || got[0].HistoryID != 0 {
		t.Fatal(got)
	}
	f.request(a.client, "GET", p.api()+"/history", 404, nil, nil)
	f.feedbackNotice(a, p, "fixed")
	setPermissionRows(f, p, "none")
	f.feedbackNotice(a, p, "")
	f.request(a.client, "GET", path+"?userId="+fmt.Sprint(a.id), 404, nil, nil)
}

func TestPageFeedbackOwnerFallbackAndQueue(t *testing.T) {
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	space := permissionScenarioSpace(f, "edit")
	admin := permissionAccount{1, f.admin}
	owner := addPermissionAccount(f, "responsible", space.ID)
	a := addPermissionAccount(f, "reader", space.ID)
	p := f.page(space.ID, 0, "Sensitive")
	path := p.api() + "/feedback"
	const prefs = "/api/account/notification-preferences"
	var defaults map[string]bool
	f.request(f.admin, "GET", prefs, 200, nil, &defaults)
	if value, exists := defaults["emailPageFeedback"]; !exists || value {
		t.Fatal(defaults)
	}
	f.configureAccountMail()
	for _, user := range []permissionAccount{owner, a, admin} {
		f.request(user.client, "PUT", prefs, 200, map[string]bool{"emailPageFeedback": true}, nil)
	}
	checkQueue := func(want int64) {
		t.Helper()
		var count int
		var recipient int64
		if err := f.app.db.QueryRow("SELECT count(*),coalesce(max(user_id),0) FROM notification_outbox WHERE kind='pageFeedback'").Scan(&count, &recipient); err != nil || count > 1 || recipient != want {
			t.Fatalf("wanted %d, got %d mail to %d: %v", want, count, recipient, err)
		}
	}
	var item feedbackView
	f.request(a.client, "POST", path, 200, feedbackRequest(p, a.id, "incorrect"), &item)
	checkQueue(1)
	f.handoverPlan(p, owner.id)
	checkQueue(owner.id)
	f.feedbackNotice(admin, p, "")
	setPermissionRows(f, p, "view")
	checkQueue(1)
	f.feedbackNotice(owner, p, "")
	alert := f.feedbackNotice(admin, p, "pending")
	for lang, want := range map[language]string{"zh-CN": "有新的内容反馈", "zh-TW": "有新的內容回饋", "en": "New page feedback"} {
		subject, body := lang.notificationMessage("https://example.test/", []notification{alert})
		if !strings.Contains(subject, want) || !strings.Contains(body, "?notice=pageFeedback-") {
			t.Fatal(subject, body)
		}
	}
	change := map[string]any{"userId": 1, "id": item.ID, "current": 0, "epoch": 0, "revision": item.Revision, "status": "declined", "result": "Not applicable"}
	f.request(f.admin, "PUT", path, 200, change, nil)
	checkQueue(a.id)
	f.feedbackNotice(a, p, "declined")
	// A delivery must independently check current rights, even if the old alert survived.
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE user_id=? AND space_id=?", a.id, space.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkQueue(0)
	f.feedbackNotice(a, p, "")
}

func TestPageFeedbackConcurrentDecisionsAndRollback(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "submitter", space.ID)
	p := f.page(space.ID, 0, "FAQ")
	path := p.api() + "/feedback"
	var item feedbackView
	f.request(a.client, "POST", path, 200, feedbackRequest(p, a.id, "incorrect"), &item)
	if _, err := f.app.db.Exec(`CREATE TRIGGER reject_feedback AFTER INSERT ON activity_alerts WHEN NEW.kind='pageFeedback' AND NEW.detail='fixed' BEGIN SELECT RAISE(ABORT,'offline'); END;`); err != nil {
		t.Fatal(err)
	}
	change := map[string]any{"userId": 1, "id": item.ID, "current": 0, "epoch": 0, "revision": item.Revision, "status": "fixed"}
	f.request(f.admin, "PUT", path, 500, change, nil)
	if got := f.feedbackItems(a, p, ""); len(got) != 1 || got[0].Status != "pending" {
		t.Fatal(got)
	}
	if _, err := f.app.db.Exec("DROP TRIGGER reject_feedback"); err != nil {
		t.Fatal(err)
	}
	results := make(chan int, 2)
	for _, status := range []string{"fixed", "declined"} {
		change["status"] = status
		data, _ := json.Marshal(change)
		req := workspaceRequest(f, f.admin, "PUT", path, bytes.NewReader(data))
		go func() { rec := httptest.NewRecorder(); f.app.ServeHTTP(rec, req); results <- rec.Code }()
	}
	got := []int{<-results, <-results}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatal(got)
	}
}

func TestPageFeedbackHandoverSummarizesOldWorkOnly(t *testing.T) {
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	space := permissionScenarioSpace(f, "edit")
	next := addPermissionAccount(f, "new-owner", space.ID)
	a := addPermissionAccount(f, "submitter", space.ID)
	p := f.page(space.ID, 0, "Handbook")
	f.handoverPlan(p, 1)
	f.configureAccountMail()
	f.request(next.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageFeedback": true, "emailPageVerification": true}, nil)
	preview, _ := f.handoverPreview(space.ID, next.id, p.ID)
	f.request(a.client, "POST", p.api()+"/feedback", 200, feedbackRequest(p, a.id, "incorrect"), nil)
	f.request(f.admin, "POST", handoverPath(space.ID), 409, preview, nil)
	for i := 0; i < 4; i++ {
		p.Title = fmt.Sprintf("Handbook %d", i)
		f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": p.Title}, nil)
		f.request(f.admin, "GET", p.api(), 200, nil, &p)
		f.request(a.client, "POST", p.api()+"/feedback", 200, feedbackRequest(p, a.id, "unclear"), nil)
	}
	var impact struct {
		Items   []struct{ Feedback int64 }
		Preview string
		Expires int64
	}
	in := map[string]any{"userId": 1, "ownerId": next.id, "pageIds": []int64{p.ID}}
	f.request(f.admin, "POST", handoverPath(space.ID)+"/preview", 200, in, &impact)
	if len(impact.Items) != 1 || impact.Items[0].Feedback != 5 {
		t.Fatal(impact)
	}
	in["preview"], in["expires"] = impact.Preview, impact.Expires
	f.request(f.admin, "POST", handoverPath(space.ID), 200, in, nil)
	setPermissionRows(f, p, "edit")
	if got := f.feedbackItems(next, Page{Space: space.ID}, ""); len(got) != 5 {
		t.Fatal(got)
	}
	f.feedbackNotice(next, p, "")
	var mails int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=?", next.id).Scan(&mails); err != nil || mails != 1 {
		t.Fatal(mails, err)
	}
	var alerts []notification
	f.request(next.client, "GET", "/api/notifications", 200, nil, &alerts)
	var alertID int64
	for _, a := range alerts {
		if a.Kind == "pageVerification" && a.Detail == "batch" {
			alertID = a.ID
		}
	}
	var detail struct{ Handover []struct{ Feedback int } }
	f.request(next.client, "GET", fmt.Sprintf("/api/notifications/pageVerification/%d", alertID), 200, nil, &detail)
	if len(detail.Handover) != 1 || detail.Handover[0].Feedback != 5 {
		t.Fatal(detail)
	}
	f.request(f.admin, "POST", p.api()+"/feedback", 200, feedbackRequest(p, 1, "outdated"), nil)
	f.feedbackNotice(next, p, "pending")
}

func TestPageFeedbackGroupAccessTrashAndRestore(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "owner", space.ID)
	a := addPermissionAccount(f, "viewer", space.ID)
	admin := permissionAccount{1, f.admin}
	group := permissionScenarioGroup(f, "Editors", owner)
	p := f.page(space.ID, 0, "Guide")
	setPermissionRows(f, p, "view", pageGrant{Group: group, Role: "edit"})
	f.handoverPlan(p, owner.id)
	f.request(a.client, "POST", p.api()+"/feedback", 200, feedbackRequest(p, a.id, "incorrect"), nil)
	f.feedbackNotice(owner, p, "pending")
	permissionGroupMembership(f, group, owner, true)
	f.feedbackNotice(owner, p, "")
	f.feedbackNotice(admin, p, "pending")
	permissionGroupMembership(f, group, owner, false)
	f.feedbackNotice(admin, p, "")
	f.feedbackNotice(owner, p, "pending")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.feedbackNotice(owner, p, "")
	f.request(f.admin, "GET", p.api()+"/feedback?userId=1", 404, nil, nil)
	if got := f.feedbackItems(owner, Page{Space: space.ID}, ""); len(got) != 0 {
		t.Fatal(got)
	}
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": false}, nil)
	f.feedbackNotice(owner, p, "pending")
	if got := f.feedbackItems(owner, Page{Space: space.ID}, ""); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestPageFeedbackPaginationSkipsTrashedReports(t *testing.T) {
	f := setupFixture(t)
	older := f.page(1, 0, "Still visible")
	f.request(f.admin, "POST", older.api()+"/feedback", 200, feedbackRequest(older, 1, "outdated"), nil)
	p := f.page(1, 0, "Trashed later")
	var body strings.Builder
	for i := range 51 {
		fmt.Fprintf(&body, `<p data-knovia-block="kb-%032x">%d</p>`, i, i)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: body.String()}, &p)
	for i := range 51 {
		in := feedbackRequest(p, 1, "incorrect")
		in["block"] = fmt.Sprintf("kb-%032x", i)
		f.request(f.admin, "POST", p.api()+"/feedback", 200, in, nil)
	}
	const path = "/api/spaces/1/feedback?userId=1"
	var first, last struct {
		Items []feedbackView
		Next  int64
	}
	f.request(f.admin, "GET", path, 200, nil, &first)
	if len(first.Items) != 50 || first.Next == 0 {
		t.Fatal(len(first.Items), first.Next)
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s&cursor=%d", path, first.Next), 200, nil, &last)
	if len(last.Items) != 2 || last.Items[1].Page != older.ID || last.Next != 0 {
		t.Fatal(last)
	}
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "GET", path, 200, nil, &first)
	if len(first.Items) != 1 || first.Items[0].Page != older.ID || first.Next != 0 {
		t.Fatal(first)
	}
}

func TestPageFeedbackLegacyMigrationPublishedOnlyAndFreeze(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	p := f.page(space.ID, 0, "Official")
	viewer := addPermissionAccount(f, "reader", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	setPermissionRows(f, p, "edit", pageGrant{User: viewer.id, Role: "view"})
	if _, err := f.app.db.Exec("DROP TABLE page_feedback"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	const block = "kb-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "Hidden title", "html": `<p data-knovia-block="` + block + `">Draft only</p>`}, &draft)
	path := p.api() + "/feedback"
	in := feedbackRequest(p, viewer.id, "unclear")
	in["block"] = block
	f.request(viewer.client, "POST", path, 409, in, nil)
	delete(in, "block")
	var item feedbackView
	f.request(viewer.client, "POST", path, 200, in, &item)
	if item.Title != p.Title || item.Source != 0 || item.Changed {
		t.Fatal(item)
	}
	if got := f.feedbackItems(reviewer, p, ""); len(got) != 0 {
		t.Fatal(got)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	if got := f.feedbackItems(viewer, p, ""); len(got) != 1 || got[0].ID != item.ID || got[0].Title != p.Title {
		t.Fatal(got)
	}
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=?", space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(reviewer.client, "POST", path, 404, feedbackRequest(p, reviewer.id, "outdated"), nil)
	var list struct {
		CanSubmit bool
		Items     []feedbackView
	}
	f.request(viewer.client, "GET", path+"?userId="+fmt.Sprint(viewer.id), 200, nil, &list)
	if list.CanSubmit || len(list.Items) != 1 || list.Items[0].CanHandle {
		t.Fatal(list)
	}
}
