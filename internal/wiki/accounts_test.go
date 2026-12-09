package wiki

import (
	"net/http"
	"testing"
)

func (f *fixture) addAccountTestMember() int64 {
	f.t.Helper()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "user", "email": "member@example.test", "name": "成员", "password": "member secret",
	}, nil)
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

func TestAdminPasswordResetRevokesMemberSessions(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	reset := map[string]any{"action": "resetPassword", "user": member, "password": "short"}
	f.request(f.admin, "POST", "/api/admin", 400, reset, nil)
	f.request(f.member, "GET", "/api/spaces", 200, nil, nil)

	reset["password"] = "replacement secret"
	f.request(f.member, "POST", "/api/admin", 403, reset, nil)
	f.request(f.admin, "POST", "/api/admin", 200, reset, nil)
	f.request(f.member, "GET", "/api/spaces", 401, nil, nil)
	f.request(f.member, "POST", "/api/login", 401, map[string]string{
		"email": "member@example.test", "password": "member secret",
	}, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{
		"email": "member@example.test", "password": "replacement secret",
	}, nil)

	var data struct{ Users []map[string]any }
	f.request(f.admin, "GET", "/api/admin", 200, nil, &data)
	for _, user := range data.Users {
		if _, ok := user["password"]; ok {
			t.Fatal("the member list exposes a password hash")
		}
	}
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
