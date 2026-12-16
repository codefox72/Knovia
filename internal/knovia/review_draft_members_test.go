package knovia

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestDraftMemberSettingsUseEffectivePageRights(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	reader := addPermissionAccount(f, "inherited-reader", space.ID)
	hidden := addPermissionAccount(f, "hidden-member", space.ID)
	outsider := addPermissionAccount(f, "nonmember", 0)
	group := permissionScenarioGroup(f, "受邀读者", reader, outsider)
	parent := f.page(space.ID, 0, "上级")
	child := f.page(space.ID, parent.ID, "子页")
	setPermissionRows(f, parent, "none", pageGrant{Group: group, Role: "view"})
	review := child.api() + "/review"
	checkSettings := func(want ...reviewPerson) {
		t.Helper()
		var settings struct{ DraftMembers, DraftMemberCandidates, Candidates []reviewPerson }
		f.request(f.admin, "GET", review+"/settings", 200, nil, &settings)
		if settings.DraftMembers == nil || !slices.Equal(settings.DraftMembers, want) ||
			!slices.Equal(settings.DraftMemberCandidates, []reviewPerson{{ID: reader.id, Name: "inherited-reader"}}) ||
			len(settings.Candidates) != 1 || settings.Candidates[0].ID != 1 {
			t.Fatalf("unexpected review settings: %+v", settings)
		}
	}
	checkSettings()
	member := reviewPerson{ID: reader.id, Name: "inherited-reader"}
	enable := func(ids []int64, code int) {
		t.Helper()
		in := map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": 1}
		if ids != nil {
			in["draftMemberIds"] = ids
		}
		f.request(f.admin, "PUT", review, code, in, nil)
	}
	enable([]int64{reader.id}, 200)
	enable(nil, 200)
	for _, ids := range [][]int64{{1}, {outsider.id}, {hidden.id}, {reader.id, reader.id}} {
		enable(ids, 400)
	}
	checkSettings(member)
	enable([]int64{}, 200)
	checkSettings()
	enable([]int64{reader.id}, 200)
	setPermissionRows(f, child, "inherit", pageGrant{User: reader.id, Role: "none"})
	f.request(reader.client, "POST", review+"/draft", 404, nil, nil)
	setPermissionRows(f, child, "inherit")
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": false}, nil)
	enable(nil, 200)
	checkSettings()
	f.request(reader.client, "POST", review+"/draft", 404, nil, nil)
}

func TestDraftMembersShareContentAndSeeOnlyTheirReviewRecords(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "writer", space.ID)
	observer := addPermissionAccount(f, "observer", space.ID)
	page := f.page(space.ID, 0, "正式内容")
	child := f.page(space.ID, page.ID, "另一份草稿")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", child.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
	f.request(f.admin, "POST", child.api()+"/review/draft", 201, nil, nil)
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": 1, "draftMemberIds": []int64{owner.id, writer.id, observer.id}}, nil)
	var status pageReviewStatus
	f.request(owner.client, "GET", review, 200, nil, &status)
	if !status.CanCreate || status.CanManage {
		t.Fatalf("reader capabilities: %+v", status)
	}
	expectPagePermission(f, owner, page, "view")
	f.request(owner.client, "PUT", page.api(), 404, saveInput{Title: "越权改写"}, nil)
	f.request(owner.client, "GET", review+"/settings", 403, nil, nil)
	f.request(owner.client, "POST", review+"/draft", 201, nil, &status)
	id := status.Draft.ID
	f.request(writer.client, "GET", child.api()+"/review/draft", 404, nil, nil)
	var overview reviewOverview
	f.request(writer.client, "GET", fmt.Sprintf("/api/spaces/%d/review-drafts", space.ID), 200, nil, &overview)
	if !overview.CanEdit || overview.Total != 1 || len(overview.Drafts) != 1 || overview.Drafts[0].DraftID != id {
		t.Fatalf("incorrect draft overview: %+v", overview)
	}
	var file map[string]string
	upload := fmt.Sprintf("%s/draft/files?draftId=%d", review, id)
	attachment := uploadBody(t, "草稿.txt", []byte("private"))
	f.request(writer.client, "POST", upload, 201, attachment, &file)
	f.request(owner.client, "GET", file["url"], 200, nil, nil)
	f.request(browser(t), "GET", file["url"], 401, nil, nil)
	var doc reviewDraftPage
	f.request(writer.client, "GET", review+"/draft", 200, nil, &doc)
	save := func(html string, code int) {
		t.Helper()
		f.request(writer.client, "PUT", review+"/draft", code, map[string]any{"draftId": id, "revision": doc.Revision, "epoch": doc.Epoch, "title": "合写结果", "html": html}, &doc)
	}
	save(`<a href="`+file["url"]+`">附件</a>`, 200)
	status.Draft.Revision = doc.Revision
	act := func(client *http.Client, action string, code int) {
		t.Helper()
		var next pageReviewStatus
		f.request(client, "POST", review+"/actions", code, pageReviewAction{Action: action, DraftID: id, Revision: status.Draft.Revision, Note: "审阅意见", Text: "留言"}, &next)
		if code == 200 {
			status = next
		}
	}
	act(writer.client, "comment", 200)
	act(writer.client, "submit", 403)
	act(owner.client, "submit", 200)
	round := status.Draft.Round.ID
	act(writer.client, "withdraw", 403)
	save("<p>冻结</p>", 409)
	f.request(writer.client, "POST", upload, 409, attachment, nil)
	act(f.admin, "return", 200)
	var alerts []notification
	f.request(owner.client, "GET", "/api/notifications", 200, nil, &alerts)
	if !slices.ContainsFunc(alerts, func(n notification) bool { return n.Kind == "reviewResult" && n.Round == round }) {
		t.Fatalf("missing review result: %+v", alerts)
	}
	f.request(writer.client, "GET", review+"/draft", 200, nil, &doc)
	save("<p>最终内容</p>", 200)
	status.Draft.Revision = doc.Revision
	act(owner.client, "submit", 200)
	act(f.admin, "publish", 200)
	var official Page
	f.request(observer.client, "GET", page.api(), 200, nil, &official)
	if official.HTML != "<p>最终内容</p>" || official.Writable {
		t.Fatalf("published content or permission: %+v", official)
	}
	detail := fmt.Sprintf("%s/records/%d", review, id)
	compare := fmt.Sprintf("%s/compare?roundId=%d", review, round)
	for _, path := range []string{detail, compare, file["url"]} {
		f.request(writer.client, "GET", path, 200, nil, nil)
		f.request(observer.client, "GET", path, 404, nil, nil)
	}
	var records []reviewRecord
	f.request(writer.client, "GET", review+"/records", 200, nil, &records)
	if len(records) != 1 || records[0].DraftID != id {
		t.Fatalf("writer records: %+v", records)
	}
	f.request(observer.client, "GET", review+"/records", 200, nil, &records)
	if len(records) != 0 {
		t.Fatalf("observer records: %+v", records)
	}
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 1, "enabled": true, "reviewer": 1, "draftMemberIds": []int64{}}, nil)
	for _, path := range []string{detail, compare, file["url"]} {
		f.request(writer.client, "GET", path, 404, nil, nil)
	}
	f.request(owner.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(excludingMembershipAlerts(alerts)) != 0 {
		t.Fatalf("revoked owner notifications: %+v", alerts)
	}
}

func TestDraftMemberRevocationClosesCollaborationAndAllowsTransfer(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "former-owner", space.ID)
	next := addPermissionAccount(f, "next-owner", space.ID)
	page := f.page(space.ID, 0, "转交页面")
	review := page.api() + "/review"
	configure := func(ids ...int64) {
		t.Helper()
		f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": 1, "draftMemberIds": ids}, nil)
	}
	configure(owner.id, next.id)
	var state pageReviewStatus
	f.request(owner.client, "POST", review+"/draft", 201, nil, &state)
	id := state.Draft.ID
	var doc reviewDraftPage
	f.request(owner.client, "GET", review+"/draft", 200, nil, &doc)
	save := map[string]any{"draftId": id, "revision": doc.Revision, "epoch": doc.Epoch, "title": "待转交的改动"}
	f.request(owner.client, "PUT", review+"/draft", 200, save, &doc)
	room := fmt.Sprintf("%s/draft/%d", review, id)
	f.request(owner.client, "POST", room+"/presence", 200, cursorInput{Anchor: "位置", Epoch: doc.Epoch}, nil)
	conn := openPermissionCollaboration(f, owner, room+"/collaboration")
	var notice revisionNotice
	if err := websocket.JSON.Receive(conn, &notice); err != nil || !notice.Writable {
		t.Fatalf("initial notice: %+v, %v", notice, err)
	}
	// The first byte is accepted only after the initial upload permission check.
	attachment := uploadBody(t, "接收中的附件.txt", []byte("private upload"))
	body, send := io.Pipe()
	defer send.Close()
	req := httptest.NewRequest("POST", fmt.Sprintf("http://knovia.test%s/draft/files?draftId=%d", review, id), body)
	req.Header.Set("Content-Type", attachment.kind)
	for _, cookie := range owner.client.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	response := make(chan int, 1)
	go func() {
		defer body.Close()
		recorder := httptest.NewRecorder()
		f.app.ServeHTTP(recorder, req)
		response <- recorder.Code
	}()
	if _, err := send.Write(attachment.data[:1]); err != nil {
		t.Fatal(err)
	}
	configure(next.id)
	if _, err := send.Write(attachment.data[1:]); err != nil {
		t.Fatal(err)
	}
	send.Close()
	if code := <-response; code != 404 {
		t.Fatalf("in-flight upload after removal returned %d", code)
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := websocket.JSON.Receive(conn, &notice); !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected prompt close on removal: %+v, %v", notice, err)
	}
	f.request(owner.client, "GET", review+"/draft", 404, nil, nil)
	f.request(owner.client, "PUT", review+"/draft", 404, save, nil)
	f.request(owner.client, "POST", room+"/presence", 404, cursorInput{Epoch: doc.Epoch}, nil)
	f.request(owner.client, "POST", fmt.Sprintf("%s/draft/files?draftId=%d", review, id), 404, uploadBody(t, "拒绝.txt", []byte("x")), nil)
	f.request(owner.client, "POST", review+"/actions", 404, pageReviewAction{Action: "submit", DraftID: id, Revision: doc.Revision}, nil)
	f.request(f.admin, "GET", review, 200, nil, &state)
	if state.Transfer == nil || !slices.ContainsFunc(state.Transfer.Candidates, func(p reviewPerson) bool { return p.ID == next.id }) {
		t.Fatalf("missing recipient: %+v", state.Transfer)
	}
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{Action: "transfer", DraftID: id, Revision: doc.Revision, User: next.id}, &state)
	f.request(next.client, "GET", review+"/draft", 200, nil, &doc)
	if doc.DraftID != id || doc.Title != "待转交的改动" || state.Draft.Author.ID != next.id {
		t.Fatalf("transferred draft: %+v", doc)
	}
	f.request(next.client, "POST", review+"/actions", 200, pageReviewAction{Action: "submit", DraftID: id, Revision: doc.Revision}, nil)
}

func TestDraftMemberFormerReviewerCannotVote(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "former-reviewer", space.ID)
	page := f.page(space.ID, 0, "审批资格")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{Action: "submit", DraftID: state.Draft.ID, Revision: state.Draft.Revision}, &state)
	setPermissionRows(f, page, "view")
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 1, "enabled": true, "reviewer": 1, "draftMemberIds": []int64{reviewer.id}}, nil)
	state = pageReviewStatus{}
	f.request(reviewer.client, "GET", review, 200, nil, &state)
	if state.Draft == nil || state.Draft.CanReview {
		t.Fatalf("former reviewer capabilities: %+v", state)
	}
	for _, action := range []string{"return", "publish"} {
		f.request(reviewer.client, "POST", review+"/actions", 403, pageReviewAction{Action: action, Note: "处理", DraftID: state.Draft.ID, Revision: state.Draft.Revision}, nil)
	}
	var overview reviewOverview
	path := fmt.Sprintf("/api/spaces/%d/review-drafts", space.ID)
	f.request(reviewer.client, "GET", path, 200, nil, &overview)
	if overview.Total != 1 || overview.Drafts[0].AwaitingMe {
		t.Fatalf("former reviewer shown as eligible: %+v", overview)
	}
	f.request(reviewer.client, "GET", path+"?scope=awaiting", 200, nil, &overview)
	if overview.Total != 0 || !overview.CanEdit {
		t.Fatalf("awaiting filter for a draft member: %+v", overview)
	}
}

func TestDraftMemberFirstDraftPreservesOfficialBaselineAuthor(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "draft-author", space.ID)
	editor := addPermissionAccount(f, "official-editor", space.ID)
	checkBaseline := func(page Page, wantAuthor string) {
		t.Helper()
		review := page.api() + "/review"
		f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": 1, "draftMemberIds": []int64{reader.id}}, nil)
		var status pageReviewStatus
		f.request(reader.client, "POST", review+"/draft", 201, nil, &status)
		f.request(reader.client, "POST", review+"/actions", 200, pageReviewAction{Action: "discard", DraftID: status.Draft.ID, Revision: status.Draft.Revision}, nil)
		var versions []Version
		f.request(reader.client, "GET", page.api()+"/history", 200, nil, &versions)
		if len(versions) != 1 || versions[0].Revision != page.Revision || versions[0].Author != wantAuthor {
			t.Errorf("%q baseline after discard: %+v, want official revision %d attributed to %q", page.Title, versions, page.Revision, wantAuthor)
		}
	}
	fresh := f.page(space.ID, 0, "新建页面")
	checkBaseline(fresh, fresh.Creator)

	updated := f.page(space.ID, 0, "已有正式修改")
	setPermissionRows(f, updated, "inherit", pageGrant{User: editor.id, Role: "edit"})
	// Saving collaboration state creates a new official revision without a content snapshot.
	f.request(editor.client, "PUT", updated.api(), 200, saveInput{Title: updated.Title, State: "AQ=="}, &updated)
	checkBaseline(updated, "official-editor")

	legacy := f.page(space.ID, 0, "缺失署名的旧页面")
	if _, err := f.app.db.Exec("DELETE FROM page_creation WHERE page_id=?", legacy.ID); err != nil {
		t.Fatal(err)
	}
	checkBaseline(legacy, "draft-author")
}
