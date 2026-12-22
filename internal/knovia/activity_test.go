package knovia

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func excludingMembershipAlerts(alerts []notification) []notification {
	return slices.DeleteFunc(alerts, func(n notification) bool { return n.Kind == "spaceMember" })
}

func TestActivityCommentsAndSpaceMembership(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	f.addSpaceMember(1, user)
	alerts := func() []notification {
		t.Helper()
		var list []notification
		f.request(f.member, "GET", "/api/notifications", 200, nil, &list)
		return list
	}
	if got := alerts(); len(got) != 1 || got[0].Kind != "spaceMember" || got[0].Space != 1 || got[0].Seen {
		t.Fatalf("membership: %+v", got)
	}
	f.request(f.member, "POST", "/api/notifications", 200, nil, nil)
	p := f.page(1, 0, "协作")
	path := p.api() + "/comments"
	var comments []Comment
	f.request(f.member, "POST", path, 200, Comment{Body: "comment"}, &comments)
	id := comments[0].ID
	f.request(f.member, "POST", path, 200, Comment{ReplyTo: id, Body: "my reply"}, nil)
	if got := alerts(); len(got) != 1 || !got[0].Seen {
		t.Fatalf("self reply: %+v", got)
	}
	f.request(f.admin, "POST", path, 200, Comment{ReplyTo: id, Body: "admin reply"}, nil)
	got := alerts()
	if len(got) != 2 || got[0].Kind != "commentReply" || got[0].Page != p.ID || got[0].Request != id || got[0].Seen {
		t.Fatalf("reply: %+v", got)
	}
	f.request(f.member, "POST", fmt.Sprintf("/api/notifications/commentReply/%d/read", got[0].ID), 200, nil, nil)
	if !alerts()[0].Seen {
		t.Fatal("read failed")
	}
	for _, resolved := range []bool{true, true, false} {
		f.request(f.admin, "POST", path, 200, Comment{ID: id, Resolved: resolved}, nil)
	}
	if got := alerts(); len(got) != 4 || got[0].Kind != "commentReopened" || got[1].Kind != "commentResolved" {
		t.Fatalf("resolved: %+v", got)
	}
	setPermissionRows(f, p, "none")
	if got := alerts(); len(got) != 1 || got[0].Kind != "spaceMember" {
		t.Fatalf("lost access: %+v", got)
	}
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "remove", "user": user}, nil)
	if got := alerts(); len(got) != 0 {
		t.Fatalf("lost membership: %+v", got)
	}
}

func TestNotificationPreferencesAndCommentReplyMail(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	mail := f.configureAccountMail()
	var got map[string]bool
	const path = "/api/account/notification-preferences"
	prefs := map[string]bool{"emailMentions": true, "emailCommentReplies": true, "emailReviewRequests": true, "emailReviewResults": true, "emailShareInvites": true, "emailPageShared": true, "emailShareRevoked": true, "emailPageWatch": true, "emailSpaceDeletionResults": true, "emailSpaceDeletion": true, "emailSignupApproval": true}
	f.request(f.admin, "PUT", path, 200, prefs, nil)
	f.request(f.admin, "PUT", path, 200, map[string]bool{"unknown": true}, &got)
	if got["unknown"] {
		t.Error("returned an unrecognized preference")
	}
	f.request(f.admin, "GET", path, 200, nil, &got)
	for key := range prefs {
		if !got[key] {
			t.Errorf("missing preference %s", key)
		}
	}
	f.request(f.member, "PUT", path, 200, prefs, nil)
	f.request(f.member, "GET", path, 200, nil, &got)
	if got["emailSignupApproval"] || got["emailSpaceDeletion"] || !got["emailCommentReplies"] {
		t.Fatalf("member: %+v", got)
	}
	p := f.page(1, 0, "协作")
	var comments []Comment
	f.request(f.member, "POST", p.api()+"/comments", 200, Comment{Body: "root"}, &comments)
	id := comments[0].ID
	for range 2 {
		f.request(f.admin, "POST", p.api()+"/comments", 200, Comment{Body: "reply", ReplyTo: id}, nil)
	}
	assertNotificationMail(t, mail, "member@example.test", fmt.Sprintf("?page=%d&comment=%d", p.ID, id))
	select {
	case <-mail:
		t.Fatal("duplicate mail on same discussion")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestSpaceDeletionReportsOutcomeToApplicant(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	mail := f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailSpaceDeletionResults": true}, nil)
	var s Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "申请空间"}, &s)
	path := fmt.Sprintf("/api/spaces/%d", s.ID)
	for i, action := range []string{"/deletion/%d", "?deletionRequest=%d"} {
		var req pendingSpaceDeletion
		f.request(f.member, "POST", path+"/deletion", 202, nil, &req)
		f.request(f.admin, "DELETE", path+fmt.Sprintf(action, req.ID), 200, nil, nil)
		var alerts []notification
		data := f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
		if len(alerts) != i+1 || alerts[0].Kind != []string{"spaceDeletionCancelled", "spaceTrashed"}[i] || !strings.Contains(string(data), s.Name) {
			t.Fatalf("outcome: %s", data)
		}
		checkAccountNotice(t, mail, "member@example.test", []string{"已撤销", "保留 30 天"}[i], "?settings=spaces")
	}
	f.request(f.admin, "POST", fmt.Sprintf("/api/admin/space-trash/%d/restore", s.ID), 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "retention", "immediate": true}, nil)
	f.request(f.member, "POST", path+"/deletion", 202, nil, nil)
	f.request(f.admin, "DELETE", path, 200, map[string]string{"name": s.Name, "password": "admin secret"}, nil)
	checkAccountNotice(t, mail, "member@example.test", "已永久删除", "保留 30 天", "如需恢复")
}

func TestSignupApprovalMailAndPrivateInbox(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	box := f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true}, nil)
	f.request(f.admin, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailSignupApproval": true}, nil)
	const email = "join@example.test"
	visitor := browser(t)
	f.request(visitor, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	f.request(visitor, "POST", "/api/signup/verify", 202, map[string]string{"name": "新人", "password": "new member password", "token": signupMailToken(t, box, email)}, nil)
	var list []notification
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &list)
	if len(list) != 1 || list[0].Kind != "signupApproval" || list[0].Title != "新人" || list[0].Detail != email {
		t.Fatalf("approval: %+v", list)
	}
	alert := list[0]
	assertNotificationMail(t, box, "admin@example.test", fmt.Sprintf("?settings=members&signupRequest=%d", alert.Request))
	f.request(f.member, "GET", "/api/notifications", 200, nil, &list)
	if len(list) > 0 {
		t.Fatal("applicant leaked")
	}
	path := fmt.Sprintf("/api/notifications/signupApproval/%d", alert.ID)
	f.request(f.member, "GET", path, 404, nil, nil)
	f.request(f.admin, "GET", path, 200, nil, nil)
	f.request(f.admin, "POST", path+"/read", 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "approveSignup", "signupRequest": alert.Request}, nil)
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &list)
	if len(list) != 0 {
		t.Fatal("stale registration alert")
	}
}

func TestWatchDigestMailsOneSummaryAfterMidnight(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	box := f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
	for i, title := range []string{"页面甲", "页面乙", "页面丙"} {
		p := f.page(1, 0, title)
		f.request(f.member, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
		capturePageWatchEdit(f, &p, "新内容", time.Now().Add(time.Hour*24))
		if i == 2 {
			setPermissionRows(f, p, "none")
		}
	}
	select {
	case <-box:
		t.Fatal("premature mail")
	case <-time.After(150 * time.Millisecond):
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	body := checkAccountNotice(t, box, "member@example.test", "页面甲", "页面丙")
	if !strings.Contains(body, "页面乙") || strings.Count(body, "?notice=pageWatch-") != 2 {
		t.Fatalf("incomplete digest: %q", body)
	}
	select {
	case <-box:
		t.Fatal("multiple digest emails")
	case <-time.After(900 * time.Millisecond):
	}
}

func TestReviewRequestAndResultMail(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	box := f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailReviewRequests": true}, nil)
	f.request(f.admin, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailReviewResults": true}, nil)
	p := f.page(1, 0, "审阅标题")
	path := p.api() + "/review"
	f.request(f.admin, "PUT", path, 200, map[string]any{"enabled": true, "expectedSettingsRevision": 0, "reviewer": id}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", path+"/draft", 201, nil, &state)
	f.request(f.admin, "POST", path+"/actions", 200, pageReviewAction{Action: "submit", DraftID: state.Draft.ID, Revision: state.Draft.Revision, Note: "秘密正文"}, &state)
	checkAccountNotice(t, box, "member@example.test", "审阅标题", "秘密正文")
	f.request(f.member, "POST", path+"/actions", 200, pageReviewAction{Action: "return", DraftID: state.Draft.ID, Revision: state.Draft.Revision, Note: "秘密意见"}, &state)
	checkAccountNotice(t, box, "admin@example.test", "退回修改", "秘密意见")
}

func TestUnsubscribeCancelsQueuedEmailWithoutRemovingDigest(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	const prefs = "/api/account/notification-preferences"
	subscribe := func(enabled bool) {
		t.Helper()
		f.request(f.member, "PUT", prefs, 200, map[string]bool{"emailPageWatch": enabled}, nil)
	}
	check := func(want int) {
		t.Helper()
		var digests, queued int
		err := f.app.db.QueryRow(`SELECT count(*),(SELECT count(*) FROM notification_outbox WHERE user_id=?1)
			FROM page_watch_digests WHERE user_id=?1`, id).Scan(&digests, &queued)
		if err != nil || digests != 1 || queued != want {
			t.Fatalf("digests=%d queued=%d want=%d err=%v", digests, queued, want, err)
		}
	}
	f.configureAccountMail()
	subscribe(true)
	p := f.page(1, 0, "关注页")
	f.request(f.member, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
	capturePageWatchEdit(f, &p, "更新", time.Now().Add(24*time.Hour))
	check(1)
	f.request(f.member, "PUT", prefs, 200, map[string]bool{"emailMentions": true}, nil)
	check(1)
	subscribe(false)
	check(0)
	subscribe(true)
	check(0)
}

func TestUpgradeOpenRegistrationAndLegacyMailSettings(t *testing.T) {
	f := setupFixture(t)
	f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true}, nil)
	const prefs = "/api/account/notification-preferences"
	f.request(f.admin, "PUT", prefs, 200, map[string]bool{"emailMentions": true, "emailSpaceDeletion": true}, nil)
	if _, err := f.app.db.Exec("ALTER TABLE workspace_settings DROP COLUMN signup_approval_required"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var policy map[string]any
	var settings map[string]bool
	f.request(f.admin, "GET", "/api/admin/signup", 200, nil, &policy)
	f.request(f.admin, "GET", prefs, 200, nil, &settings)
	if policy["signupEnabled"] != true || policy["signupApprovalRequired"] != true || !settings["emailMentions"] ||
		!settings["emailSpaceDeletion"] || settings["emailSignupApproval"] || !settings["mailConfigured"] {
		t.Fatalf("policy=%v settings=%v", policy, settings)
	}
}
