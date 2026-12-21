package knovia

import (
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func (f *fixture) addAccountTestMember() int64 {
	f.t.Helper()
	f.addTestMember("member@example.test", "成员", "member secret")
	var user User
	f.request(f.member, "POST", "/api/login", 200, map[string]string{
		"email": "member@example.test", "password": "member secret",
	}, &user)
	return user.ID
}

func TestMemberCanChangeOnlyTheirOwnName(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	var session struct{ User User }

	f.request(browser(t), "POST", "/api/account/profile", 401, map[string]string{"name": "别人"}, nil)
	f.request(f.member, "POST", "/api/account/profile", 400, map[string]string{"name": "　　"}, nil)
	f.request(f.member, "POST", "/api/account/profile", 200, map[string]any{
		"name": " 李四 ", "id": 1,
	}, &session)
	if session.User.Name != "李四" || session.User.ID != id || session.User.Email != "member@example.test" {
		t.Fatalf("profile update returned unexpected identity: %+v", session.User)
	}
	var adminList struct{ Users []struct{ Name string } }
	f.request(f.admin, "GET", "/api/admin", 200, nil, &adminList)
	if len(adminList.Users) != 2 || adminList.Users[0].Name != "管理员" || adminList.Users[1].Name != "李四" {
		t.Fatalf("member list returned unexpected profiles: %+v", adminList.Users)
	}
}

func TestAdminResetSendsOnlyToMember(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	reset := map[string]any{"action": "resetPassword", "user": member}
	f.request(f.member, "POST", "/api/admin", 403, reset, nil)
	f.request(f.admin, "POST", "/api/admin", 400, reset, nil)
	mail := f.configureAccountMail()
	dataSent := f.request(f.admin, "POST", "/api/admin", 200, reset, nil)
	code := accountMailToken(t, mail, "member@example.test", "reset")
	if strings.Contains(string(dataSent), code) || strings.Contains(string(dataSent), "password") {
		t.Fatal("credential sent to admin")
	}
	f.request(f.member, "GET", "/api/spaces", 200, nil, nil)
	f.request(browser(t), "POST", "/api/account/reset", 200, map[string]string{"token": code, "password": "new-password"}, nil)
	f.request(f.member, "GET", "/api/spaces", 401, nil, nil)
	var data struct{ Users []map[string]any }
	f.request(f.admin, "GET", "/api/admin", 200, nil, &data)
	for _, user := range data.Users {
		if _, ok := user["password"]; ok {
			t.Fatal("the member list exposes a password hash")
		}
	}
}

func checkGeneratedPassword(t *testing.T, value string) {
	t.Helper()
	if len(value) != 20 || strings.ContainsAny(value, "01OolILiZz2Ss5Gg6Bb8") {
		t.Fatal("the generated password has an incorrect length or ambiguous characters")
	}
}

func TestMemberRecoversOwnPasswordViaEmail(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	messages := f.configureAccountMail()
	f.request(f.member, "POST", "/api/account/reset/request", 202, map[string]string{"email": "member@example.test"}, nil)
	value := accountMailToken(t, messages, "member@example.test", "reset")
	redeem := map[string]string{"token": value, "password": "short"}
	f.request(f.member, "POST", "/api/account/reset", 400, redeem, nil)
	redeem["password"] = "replacement secret"
	f.request(f.member, "POST", "/api/account/reset", 200, redeem, nil)
	f.request(f.member, "POST", "/api/account/reset", 400, redeem, nil)
	f.request(f.member, "GET", "/api/spaces", 401, nil, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": redeem["password"]}, nil)
}

func TestAdminCannotBypassCurrentPasswordForOwnAccount(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "POST", "/api/admin", 400, map[string]any{
		"action": "resetPassword", "user": 1, "password": "replacement secret",
	}, nil)
	f.request(f.admin, "GET", "/api/admin", 200, nil, nil)
}

func TestSuspendedAccountCannotUseAnExistingSessionOrSignIn(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	status := map[string]any{"action": "status", "user": member, "suspended": true}
	var data struct {
		Users []struct {
			ID        int64
			Suspended *bool
		}
	}
	f.request(f.member, "POST", "/api/admin", 403, status, nil)
	f.request(f.admin, "POST", "/api/admin", 200, status, &data)
	if len(data.Users) != 2 || data.Users[1].ID != member || data.Users[1].Suspended == nil || !*data.Users[1].Suspended {
		t.Fatalf("suspension is missing from the member list: %+v", data.Users)
	}
	f.request(f.member, "GET", "/api/spaces", 401, nil, nil)
	login := map[string]string{"email": "member@example.test", "password": "member secret"}
	f.request(f.member, "POST", "/api/login", 401, login, nil)

	status["suspended"] = false
	f.request(f.admin, "POST", "/api/admin", 200, status, &data)
	if len(data.Users) != 2 || data.Users[1].ID != member || data.Users[1].Suspended == nil || *data.Users[1].Suspended {
		t.Fatalf("the enabled member still appears suspended: %+v", data.Users)
	}
	f.request(f.member, "GET", "/api/spaces", 401, nil, nil)
	f.request(f.member, "POST", "/api/login", 200, login, nil)
}

func TestCannotSuspendLastActiveAdministrator(t *testing.T) {
	f := setupFixture(t)
	other := f.addAccountTestMember()
	if _, err := f.app.db.Exec("UPDATE users SET admin=1 WHERE id=?", other); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "status", "user": other, "suspended": true,
	}, nil)
	f.request(f.admin, "POST", "/api/admin", http.StatusConflict, map[string]any{
		"action": "status", "user": 1, "suspended": true,
	}, nil)
	f.request(f.admin, "GET", "/api/admin", 200, nil, nil)
}

func TestChangePasswordKeepsCurrentBrowserAndRevokesOtherSessions(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	other := browser(t)
	login := map[string]string{"email": "member@example.test", "password": "member secret"}
	f.request(other, "POST", "/api/login", 200, login, nil)

	change := map[string]string{"currentPassword": "wrong secret", "newPassword": "replacement secret"}
	f.request(f.member, "POST", "/api/account/password", 400, change, nil)
	f.request(other, "GET", "/api/spaces", 200, nil, nil)
	change["currentPassword"] = "member secret"
	f.request(f.member, "POST", "/api/account/password", 200, change, nil)
	f.request(f.member, "GET", "/api/spaces", 200, nil, nil)
	f.request(other, "GET", "/api/spaces", 401, nil, nil)
	f.request(other, "POST", "/api/login", 401, login, nil)
	login["password"] = "replacement secret"
	f.request(other, "POST", "/api/login", 200, login, nil)
}

func (f *fixture) configureAccountMail() <-chan receivedSMTPMail {
	f.t.Helper()
	port, messages := localSMTPRelay(f.t, "")
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test", "baseURL": "https://docs.example.test",
	}, nil)
	return messages
}

func accountMailToken(t *testing.T, messages <-chan receivedSMTPMail, recipient, purpose string) string {
	t.Helper()
	select {
	case message := <-messages:
		if message.to != fmt.Sprintf("<%s>", recipient) {
			t.Fatalf("unexpected recipient: %s", message.to)
		}
		parsed, err := mail.ReadMessage(strings.NewReader(message.data))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
		if err != nil {
			t.Fatal(err)
		}
		_, suffix, ok := strings.Cut(string(body), "https://docs.example.test/#"+purpose+"=")
		value := strings.TrimSpace(suffix)
		if !ok || len(value) != 64 {
			t.Fatalf("missing %s token", purpose)
		}
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("expected mail did not arrive")
		return ""
	}
}

func TestMemberInvitationRoleGroupsAndRevocation(t *testing.T) {
	f := setupFixture(t)
	messages := f.configureAccountMail()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "设计"}, nil)
	invite := map[string]any{"action": "invite", "email": "invitee@example.test", "role": "admin", "groups": []int{1}}
	var data struct {
		Invitations []struct{ ID int }
		Users       []map[string]any
	}
	f.request(f.admin, "POST", "/api/admin", 200, invite, &data)
	if len(data.Invitations) != 1 || len(data.Users) != 1 {
		t.Fatalf("expected one pending invitation: %+v", data)
	}
	value := accountMailToken(t, messages, "invitee@example.test", "invite")
	redeem := map[string]string{"token": value, "name": "邀请成员", "password": "invitee secret"}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "revokeInvitation", "invitation": data.Invitations[0].ID}, nil)
	operationEvent(f, 0, 1, int64(data.Invitations[0].ID), "invitation", "invitation.revoke", "success")
	f.request(f.member, "POST", "/api/account/invitation", 400, redeem, nil)
	f.request(f.admin, "POST", "/api/admin", 200, invite, nil)
	redeem["token"] = accountMailToken(t, messages, "invitee@example.test", "invite")
	f.request(f.member, "POST", "/api/account/invitation", 201, redeem, nil)
	f.request(f.member, "POST", "/api/account/invitation", 400, redeem, nil)
	var session struct{ User User }
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "invitee@example.test", "password": "invitee secret"}, nil)
	f.request(f.member, "GET", "/api/session", 200, nil, &session)
	user := session.User
	var group int
	if err := f.app.db.QueryRow("SELECT group_id FROM group_users WHERE user_id=?", user.ID).Scan(&group); err != nil || group != 1 || !user.Admin {
		t.Fatalf("invitation did not apply role and group: user=%+v group=%d err=%v", user, group, err)
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "user": user.ID, "role": "member"}, nil)
	f.request(f.member, "GET", "/api/admin", 403, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 409, map[string]any{"action": "role", "user": 1, "role": "member"}, nil)
}

func TestInvitationExpiry(t *testing.T) {
	f := setupFixture(t)
	messages := f.configureAccountMail()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]string{"action": "invite", "email": "late@example.test"}, nil)
	value := accountMailToken(t, messages, "late@example.test", "invite")
	if _, err := f.app.db.Exec("UPDATE member_invitations SET expires=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", "/api/account/invitation", 400, map[string]string{"token": value, "name": "Late", "password": "long password"}, nil)
	var list struct{ Invitations []map[string]any }
	f.request(f.admin, "GET", "/api/admin", 200, nil, &list)
	if len(list.Invitations) != 0 {
		t.Fatalf("expired invitation visible: %+v", list.Invitations)
	}

}

func TestAdminApprovesInvitationWithoutSMTP(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "审批组"}, nil)
	var data struct {
		Invitations []struct{ ID int64 }
		MailWarning string
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "invite", "email": "no-mail@example.test", "role": "admin", "groups": []int{1},
	}, &data)
	if len(data.Invitations) != 1 || data.MailWarning == "" {
		t.Fatalf("failed mail should preserve the pending invitation: %+v", data)
	}
	approval := map[string]any{"action": "approveInvitation", "invitation": data.Invitations[0].ID, "name": "手动审批"}
	f.request(f.member, "POST", "/api/admin", 403, approval, nil)
	var result struct{ Password string }
	f.request(f.admin, "POST", "/api/admin", 201, approval, &result)
	checkGeneratedPassword(t, result.Password)
	operationEvent(f, 0, 1, data.Invitations[0].ID, "invitation", "invitation.issue", "success")
	operationEvent(f, 0, 1, data.Invitations[0].ID, "invitation", "invitation.approve", "success")
	checkAuditRedaction(f, "no-mail@example.test", result.Password, "手动审批")
	f.request(f.admin, "POST", "/api/admin", 409, approval, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "no-mail@example.test", "password": result.Password}, nil)
	var session struct{ User User }
	f.request(f.member, "GET", "/api/session", 200, nil, &session)
	if !session.User.Admin || session.User.Name != "手动审批" {
		t.Fatalf("approval did not set the invited role or name: %+v", session.User)
	}
	var group int
	if err := f.app.db.QueryRow("SELECT group_id FROM group_users WHERE user_id=?", session.User.ID).Scan(&group); err != nil || group != 1 {
		t.Fatalf("approval did not apply the group: %d %v", group, err)
	}
}

func TestAccountSecurityNotices(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	inbox := f.configureAccountMail()
	const email = "member@example.test"
	const oldPassword, changed, recovered = "member secret", "changed secret", "recovered secret"
	change := map[string]string{"currentPassword": oldPassword, "newPassword": changed}
	f.request(f.member, "POST", "/api/account/password", 200, change, nil)
	checkAccountNotice(t, inbox, email, "密码已修改", oldPassword, changed)

	f.request(f.member, "POST", "/api/account/reset/request", 202, map[string]string{"email": email}, nil)
	token := accountMailToken(t, inbox, email, "reset")
	f.request(f.member, "POST", "/api/account/reset", 200, map[string]string{"token": token, "password": recovered}, nil)
	checkAccountNotice(t, inbox, email, "密码已重置", changed, recovered, token)

	var result struct{ Password string }
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "resetPassword", "user": member}, &result)
	if result.Password != "" {
		t.Fatal("password disclosed")
	}
	accountMailToken(t, inbox, email, "reset")

	status := map[string]any{"action": "status", "user": member, "suspended": true}
	operationEvent(f, 0, member, member, "user", "account.password", "success")
	operationEvent(f, 0, member, member, "user", "account.reset", "success")
	operationEvent(f, 0, 1, member, "user", "account.resetLink", "success")
	checkAuditRedaction(f, token, email, oldPassword, changed, recovered)
	f.request(f.admin, "POST", "/api/admin", 200, status, nil)
	checkAccountNotice(t, inbox, email, "账号已停用", recovered)
	f.request(f.admin, "POST", "/api/admin", 200, status, nil)
	select {
	case <-inbox:
		t.Fatal("suspending an already suspended user sent another notice")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestBlockedDraftTracksWorkspaceAccountAndGroupChanges(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "owner", space.ID)
	group := permissionScenarioGroup(f, "编辑组", owner)
	page := f.page(space.ID, 0, "待审阅")
	setPermissionRows(f, page, "inherit", pageGrant{Group: group, Role: "edit"})
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"enabled": true, "expectedSettingsRevision": 0, "reviewer": 1}, nil)
	var state pageReviewStatus
	f.request(owner.client, "POST", review+"/draft", 201, nil, &state)

	check := func(count int) {
		t.Helper()
		alerts := reviewAlerts(f, f.admin, "reviewBlocked")
		if len(alerts) != count || count == 1 && alerts[0].Draft != state.Draft.ID {
			t.Fatalf("expected %d blocked draft notices, got %+v", count, alerts)
		}
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": owner.id, "suspended": true}, nil)
	check(1)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": owner.id, "suspended": false}, nil)
	check(0)
	permissionGroupMembership(f, group, owner, true)
	check(1)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "user": owner.id, "role": "admin"}, nil)
	check(1)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "user": owner.id, "role": "member"}, nil)
	check(1)
	permissionGroupMembership(f, group, owner, false)
	check(0)
}
