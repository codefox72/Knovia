package knovia

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestSignupApprovalPolicy(t *testing.T) {
	f := setupFixture(t)
	const path = "/api/admin/signup"
	check := func(method string, input map[string]bool, enabled, approval bool) {
		t.Helper()
		var result map[string]any
		f.request(f.admin, method, path, 200, input, &result)
		if result["signupEnabled"] != enabled || result["signupApprovalRequired"] != approval {
			t.Fatalf("unexpected signup policy: %v", result)
		}
	}
	check("GET", nil, false, true)
	check("PUT", map[string]bool{"signupApprovalRequired": false}, false, false)
	f.configureAccountMail()
	check("PUT", map[string]bool{"signupEnabled": true}, true, false)
	f.configureAccountMail()
	check("GET", nil, true, false)
	check("PUT", map[string]bool{"signupApprovalRequired": true}, true, true)
	check("PUT", map[string]bool{"signupEnabled": false}, false, true)
}

func TestSignupRequiresAdminApproval(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	inbox := f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true}, nil)
	const email, password = "new@example.test", "visitor secret"
	visitor := browser(t)
	f.request(visitor, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	link, code := signupMailCredentials(t, inbox, email)
	complete := map[string]any{"name": " 新成员 ", "email": "NEW@example.test", "password": password, "code": code, "admin": true}
	var response struct{ PendingApproval bool }
	f.request(visitor, "POST", "/api/signup/verify", 202, complete, &response)
	if !response.PendingApproval {
		t.Fatal("approval state missing after signup")
	}
	delete(complete, "code")
	complete["token"] = link
	f.request(visitor, "POST", "/api/signup/verify", 400, complete, nil)
	login := map[string]string{"email": email, "password": password}
	f.request(visitor, "POST", "/api/login", 401, map[string]string{"email": email, "password": "wrong password"}, nil)
	f.request(visitor, "POST", "/api/login", 403, login, nil)
	f.request(visitor, "GET", "/api/spaces", 401, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 409, map[string]string{"action": "invite", "email": "NEW@example.test"}, nil)
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupApprovalRequired": false}, nil)
	if _, err := f.app.db.Exec("UPDATE signup_requests SET issued=unixepoch()-61 WHERE email=?", email); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(visitor, "POST", "/api/login", 403, login, nil)
	f.request(visitor, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	var links int
	if err := f.app.db.QueryRow("SELECT count(token) FROM signup_requests WHERE email=?", email).Scan(&links); err != nil || links != 0 {
		t.Fatalf("pending signup received a new verification link: %d (%v)", links, err)
	}
	var listing struct {
		Users          []struct{ ID int64 }
		PendingSignups []struct {
			ID, Created int64
			Name, Email string
		}
	}
	body := f.request(f.admin, "GET", "/api/admin", 200, nil, &listing)
	if strings.Contains(string(body), "password") || strings.Contains(string(body), password) || len(listing.Users) != 2 || len(listing.PendingSignups) != 1 {
		t.Fatal("pending account missing, active or exposing credentials")
	}
	request := listing.PendingSignups[0]
	if request.ID < 1 || request.Created < 1 || request.Email != email || request.Name != "新成员" {
		t.Fatalf("unexpected request: %+v", request)
	}
	decision := map[string]any{"action": "approveSignup", "signupRequest": request.ID, "role": "admin"}
	f.request(f.member, "POST", "/api/admin", 403, decision, nil)
	f.request(f.admin, "POST", "/api/admin", 200, decision, &listing)
	if len(listing.PendingSignups) != 0 || len(listing.Users) != 3 {
		t.Fatal("approval did not move applicant to member list")
	}
	f.request(f.admin, "POST", "/api/admin", 409, decision, nil)
	checkAccountNotice(t, inbox, email, "注册申请已通过", password)
	operationEvent(f, 0, 0, request.ID, "signup", "signup.request", "success")
	operationEvent(f, 0, 1, request.ID, "signup", "signup.approve", "success")
	checkAuditRedaction(f, email, password, link, request.Name)
	f.request(visitor, "POST", "/api/login", 200, login, nil)
	var session struct{ User User }
	f.request(visitor, "GET", "/api/session", 200, nil, &session)
	if session.User.Name != request.Name || session.User.Admin || session.User.Email != email {
		t.Fatalf("unexpected approved user: %+v", session)
	}
}

func TestInvitationSupersedesUnverifiedSignup(t *testing.T) {
	f := setupFixture(t)
	inbox := f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true}, nil)
	const email = "invited@example.test"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	link := signupMailToken(t, inbox, email)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]string{"action": "invite", "email": "INVITED@example.test"}, nil)
	token := accountMailToken(t, inbox, "INVITED@example.test", "invite")
	credentials := map[string]string{"name": "受邀人", "token": link, "password": "member secret"}
	f.request(f.member, "POST", "/api/signup/verify", 400, credentials, nil)
	credentials["token"] = token
	f.request(f.member, "POST", "/api/account/invitation", 201, credentials, nil)
	operationEvent(f, 0, 2, 1, "invitation", "invitation.accept", "success")
	credentials["token"] = link
	f.request(f.member, "POST", "/api/signup/verify", 400, credentials, nil)
}

func TestSignupDeclineRemovesCredentials(t *testing.T) {
	f := setupFixture(t)
	inbox := f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true}, nil)
	const email, password = "declined@example.test", "declined secret"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	complete := map[string]string{"name": "申请人", "token": signupMailToken(t, inbox, email), "password": password}
	f.request(f.member, "POST", "/api/signup/verify", 202, complete, nil)
	var requestID int64
	if err := f.app.db.QueryRow("SELECT id FROM pending_signups WHERE email=?", email).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "declineSignup", "signupRequest": requestID}, nil)
	checkAccountNotice(t, inbox, email, "注册申请未通过", password)
	operationEvent(f, 0, 1, requestID, "signup", "signup.decline", "success")
	f.request(f.admin, "POST", "/api/admin", 409, map[string]any{"action": "approveSignup", "signupRequest": requestID}, nil)
	f.request(f.member, "POST", "/api/login", 401, map[string]string{"email": email, "password": password}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]string{"action": "invite", "email": email}, nil)
	accountMailToken(t, inbox, email, "invite")
}

func checkAccountNotice(t *testing.T, inbox <-chan receivedSMTPMail, email, expected string, secrets ...string) string {
	t.Helper()
	select {
	case received := <-inbox:
		if received.to != "<"+email+">" {
			t.Fatalf("unexpected recipient %q", received.to)
		}
		message, err := mail.ReadMessage(strings.NewReader(received.data))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), expected) {
			t.Fatalf("unexpected notice %q", body)
		}
		for _, secret := range secrets {
			if strings.Contains(string(body), secret) {
				t.Fatal("notice leaked credentials")
			}
		}
		return string(body)
	case <-time.After(3 * time.Second):
		t.Fatalf("no %q notice", expected)
		return ""
	}
}
