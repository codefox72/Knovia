package knovia

import (
	"slices"
	"strings"
	"testing"
)

func TestSignupDomainSettings(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	const path = "/api/admin/signup"
	check := func(method string, input any, want ...string) {
		t.Helper()
		var result struct{ SignupAllowedDomains []string }
		f.request(f.admin, method, path, 200, input, &result)
		if result.SignupAllowedDomains == nil || !slices.Equal(result.SignupAllowedDomains, want) {
			t.Fatalf("domains = %v, want %v", result.SignupAllowedDomains, want)
		}
	}
	check("GET", nil)
	config := map[string]any{"signupAllowedDomains": []string{" GMAIL.com ", "@example.test", "gmail.COM"}}
	f.request(f.member, "GET", path, 403, nil, nil)
	f.request(f.member, "PUT", path, 403, config, nil)
	check("PUT", config, "gmail.com", "example.test")
	for _, bad := range []string{"*", "*.test", "gmail.com.", "name@example.test", "https://gmail.com", "a..test", "-bad.test", "127.0.0.1", "x y.test", "   ", "test"} {
		f.request(f.admin, "PUT", path, 400, map[string]any{
			"signupAllowedDomains": []string{"other.test", bad}, "signupApprovalRequired": false,
		}, nil)
	}
	var policy map[string]any
	f.request(f.admin, "GET", path, 200, nil, &policy)
	if policy["signupApprovalRequired"] != true {
		t.Fatal("invalid domain partially updated signup settings")
	}
	check("PUT", map[string]bool{"signupApprovalRequired": false}, "gmail.com", "example.test")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	check("GET", nil, "gmail.com", "example.test")
	check("PUT", map[string]any{"signupAllowedDomains": []string{}})
	check("GET", nil)
}

func TestSignupDomainsEnforcedBeforeMailAndOnVerification(t *testing.T) {
	f := setupFixture(t)
	inbox := f.configureAccountMail()
	const path = "/api/admin/signup"
	f.request(f.admin, "PUT", path, 200, map[string]any{
		"signupEnabled": true, "signupApprovalRequired": false, "signupAllowedDomains": []string{"example.test", "gmail.com"},
	}, nil)
	for _, email := range []string{"user@notgmail.com", "user@mail.gmail.com", "user@gmail.com.other.test", "user@other.test"} {
		body := f.request(f.member, "POST", "/api/signup", 403, map[string]string{"email": email}, nil)
		if !strings.Contains(string(body), "邮箱域名") || strings.Contains(string(body), "gmail.com") {
			t.Fatalf("unexpected public response: %s", body)
		}
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM signup_requests").Scan(&n); err != nil || n != 0 {
		t.Fatalf("blocked registration created requests: %d %v", n, err)
	}
	const email = "visitor+test@GMAIL.com"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	token, code := signupMailCredentials(t, inbox, email)
	f.request(f.admin, "PUT", path, 200, map[string]any{"signupAllowedDomains": []string{"example.test"}}, nil)
	form := map[string]string{"email": email, "code": code, "name": "申请人", "password": "registration secret"}
	f.request(f.member, "POST", "/api/signup/verify", 403, form, nil)
	delete(form, "code")
	form["token"], form["email"] = token, "different@example.test"
	f.request(f.member, "POST", "/api/signup/verify", 403, form, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"signupAllowedDomains": []string{}}, nil)
	f.request(f.member, "POST", "/api/signup/verify", 201, form, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"signupAllowedDomains": []string{"example.test"}}, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": email, "password": form["password"]}, nil)
}

func TestSignupDomainChangesApplyToPendingRequests(t *testing.T) {
	f := setupFixture(t)
	inbox := f.configureAccountMail()
	const path, email = "/api/admin/signup", "new@company.test"
	f.request(f.admin, "PUT", path, 200, map[string]any{
		"signupEnabled": true, "signupAllowedDomains": []string{"gmail.com", "company.test"},
	}, nil)
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	form := map[string]string{"token": signupMailToken(t, inbox, email), "name": "新成员", "password": "registration secret"}
	f.request(f.member, "POST", "/api/signup/verify", 202, form, nil)
	var id int64
	if err := f.app.db.QueryRow("SELECT id FROM pending_signups WHERE email=?", email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", path, 200, map[string]any{"signupAllowedDomains": []string{"gmail.com"}}, nil)
	decision := map[string]any{"action": "approveSignup", "signupRequest": id}
	f.request(f.admin, "POST", "/api/admin", 409, decision, nil)
	f.request(f.member, "POST", "/api/login", 403, map[string]string{"email": email, "password": form["password"]}, nil)
	decision["action"] = "declineSignup"
	f.request(f.admin, "POST", "/api/admin", 200, decision, nil)
	checkAccountNotice(t, inbox, email, "注册申请未通过")
	f.request(f.admin, "POST", "/api/admin", 200, map[string]string{"action": "invite", "email": email}, nil)
	form["token"] = accountMailToken(t, inbox, email, "invite")
	f.request(f.member, "POST", "/api/account/invitation", 201, form, nil)
}
