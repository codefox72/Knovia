package knovia

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

type memberMethod struct {
	Key, Name, Subject, Pending string
	Binding                     int64
	Enabled                     bool
}

func (f *identityFixture) method(client *http.Client, key string) memberMethod {
	f.Helper()
	var entries []memberMethod
	f.call(client, "GET", "/api/account/identities", 200, nil, &entries)
	for _, entry := range entries {
		if entry.Key == key {
			return entry
		}
	}
	f.Fatalf("missing method %s", key)
	return memberMethod{}
}

func (f *identityFixture) userID(client *http.Client) int64 {
	f.Helper()
	var result struct{ User User }
	f.call(client, "GET", "/api/session", 200, nil, &result)
	return result.User.ID
}

func (f *identityFixture) activate(p *identityTransport, key string) {
	f.Helper()
	if got := f.callback(f.admin, f.start(p, f.admin, key, "test")); got != "/wiki/?settings=providers" {
		f.Fatalf("test: %v", got)
	}
	f.adminAction(f.admin, key, "enable", "admin secret", 200)
}

func (f *identityFixture) link(p *identityTransport, key string) int64 {
	f.Helper()
	if got := f.callback(f.member, f.start(p, f.member, key, "link")); got != "/wiki/?settings=identities" {
		f.Fatalf("link: %v", got)
	}
	pending := f.method(f.member, key)
	if pending.Pending == "" || pending.Subject == "" || pending.Binding != 0 {
		f.Fatalf("missing confirmation: %+v", pending)
	}
	path := "/api/account/identities/" + key
	confirm := map[string]any{"action": "confirm", "pending": pending.Pending, "user": 1}
	f.call(f.admin, "POST", path, 409, confirm, nil)
	f.call(f.member, "POST", path, 200, confirm, nil)
	f.call(f.member, "POST", path, 409, confirm, nil)
	linked := f.method(f.member, key)
	if linked.Subject != pending.Subject || linked.Binding <= 0 || linked.Pending != "" || f.method(f.admin, key).Subject != "" {
		f.Fatal("wrong account or incomplete link")
	}
	return linked.Binding
}

func TestIdentityExplicitLinkAndSignIn(t *testing.T) {
	for _, cfg := range []IdentityProvider{githubFixture(), oidcFixture()} {
		t.Run(cfg.Type, func(t *testing.T) {
			f := newIdentityFixture(t, cfg)
			p := f.issuer()
			key := cfg.Key
			f.activate(p, key)
			path := "/api/account/identities/" + key
			f.call(f.member, "POST", path, 400, map[string]any{"action": "link", "password": "bad"}, nil)
			if result := f.callback(f.guest, f.start(p, f.guest, key, "login")); !strings.Contains(result, "unlinked") || f.userID(f.guest) != 0 {
				t.Fatal("same email must not auto-link")
			}
			old := f.start(p, f.guest, key, "login")
			binding := f.link(p, key)
			if result := f.callback(f.guest, old); !strings.Contains(result, "unlinked") {
				t.Fatal("old callback used newer binding")
			}
			if result := f.callback(f.admin, f.start(p, f.admin, key, "link")); !strings.Contains(result, "conflict") {
				t.Fatal("subject already linked")
			}
			if result := f.callback(f.guest, f.start(p, f.guest, key, "login")); result != "/wiki/?page=93&comment=4" || f.userID(f.guest) != 2 {
				t.Fatalf("failed to return to page: %v", result)
			}
			f.call(f.guest, "GET", "/api/admin", 403, nil, nil)
			f.call(f.guest, "GET", "/api/pages/93", 404, nil, nil)
			var ttl int64
			if err := f.server.db.QueryRow("SELECT expires-unixepoch() FROM sessions JOIN identity_sessions USING(token) WHERE binding=?", binding).Scan(&ttl); err != nil || ttl <= 0 || ttl > 28800 {
				t.Fatalf("bad TTL %v %v", ttl, err)
			}
			f.call(f.admin, "POST", path, 409, map[string]any{"action": "unlink", "binding": binding, "password": "admin secret"}, nil)
			f.call(f.member, "POST", path, 400, map[string]any{"action": "unlink", "binding": binding, "password": "bad"}, nil)
			f.call(f.member, "POST", path, 200, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
			if f.userID(f.member) != 2 || f.userID(f.guest) != 0 {
				t.Fatal("unlink should revoke only external sessions")
			}
			w := f.call(f.admin, "GET", "/api/admin/audit", 200, nil, nil)
			for _, event := range []string{"identity.login", "identity.link", "identity.unlink"} {
				if !strings.Contains(w.Body.String(), event) {
					t.Errorf("missing audit %s", event)
				}
			}
			if strings.Contains(w.Body.String(), "transient-token") || strings.Contains(w.Body.String(), "ephemeral-code") || strings.Contains(w.Body.String(), "member@example.test") {
				t.Fatal("unsafe audit payload")
			}
		})
	}
}

func TestIdentityInstanceAndConditionalRevocation(t *testing.T) {
	other := githubFixture()
	other.Key = "another"
	f := newIdentityFixture(t, githubFixture(), other)
	p := f.issuer()
	const key = "github-com"
	f.activate(p, key)
	f.activate(p, other.Key)
	f.link(p, key)
	path := f.start(p, f.guest, key, "login")
	if got := f.callback(f.guest, strings.Replace(path, key, other.Key, 1)); !strings.Contains(got, "expired") {
		t.Fatal("cross-provider callback")
	}
	if got := f.callback(f.guest, f.start(p, f.guest, other.Key, "login")); !strings.Contains(got, "unlinked") {
		t.Fatal("same numeric ID across instances")
	}
	p.githubID = 124
	if got := f.callback(f.guest, f.start(p, f.guest, key, "login")); !strings.Contains(got, "unlinked") {
		t.Fatal("same email different subject")
	}
	p.githubID = 123456
	f.callback(f.guest, f.start(p, f.guest, key, "login"))
	pending := browser(t)
	path = f.start(p, pending, key, "login")
	if view := f.providers()[0]; view.Members != 1 || view.Sessions != 1 {
		t.Fatalf("impact %+v", view)
	}
	in := map[string]any{"action": "disable", "password": "admin secret", "members": 1, "sessions": 0}
	f.call(f.admin, "POST", "/api/admin/providers/"+key, 409, in, nil)
	in["members"] = -1
	f.call(f.admin, "POST", "/api/admin/providers/"+key, 409, in, nil)
	in["members"] = 1
	in["sessions"] = 1
	f.call(f.admin, "POST", "/api/admin/providers/"+key, 200, in, nil)
	if f.userID(f.member) != 2 || f.userID(f.guest) != 0 || f.method(f.member, key).Enabled {
		t.Fatal("disable must selectively revoke")
	}
	if got := f.callback(pending, path); !strings.Contains(got, "expired") {
		t.Fatal("old callback survived disable")
	}
	f.call(f.guest, "POST", "/api/login/"+key, 404, map[string]any{}, nil)
}

func TestIdentitySuspendRestoreAndProviderReplacement(t *testing.T) {
	cfg := oidcFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.link(p, cfg.Key)
	f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	another := browser(t)
	started := f.start(p, another, cfg.Key, "login")
	duringSuspension := browser(t)
	var interrupted string
	for _, suspended := range []bool{true, false} {
		f.call(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": 2, "suspended": suspended}, nil)
		if suspended {
			interrupted = f.start(p, duringSuspension, cfg.Key, "login")
			f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
			if f.userID(f.guest) != 0 {
				t.Fatal("suspended login")
			}
		}
	}
	f.callback(duringSuspension, interrupted)
	if f.userID(duringSuspension) != 0 {
		t.Fatal("callback started while suspended was accepted after restoration")
	}
	f.callback(another, started)
	if f.userID(another) != 0 || f.userID(f.guest) != 0 {
		t.Fatal("old sessions or callbacks resurrected")
	}
	f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	if f.userID(f.guest) != 2 {
		t.Fatal("fresh login after restore")
	}
	cfg.ClientID = "replacement"
	f.open(cfg)
	if f.userID(f.guest) != 0 || f.providers()[0].Tested || f.providers()[0].Enabled || f.userID(f.admin) != 1 {
		t.Fatal("config replacement failed to invalidate")
	}
	f.server.Close()
	cfg.Issuer = "https://different.example.test"
	if opened, err := OpenWithOptions(f.dbPath, nil, identityOptions(t, testSite, cfg)); err == nil {
		opened.Close()
		t.Fatal("issuer replacement accepted")
	}
}

func TestIdentityCancelExpireAndSessionChange(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	const key = "github-com"
	f.activate(p, key)
	path := "/api/account/identities/" + key
	f.callback(f.member, f.start(p, f.member, key, "link"))
	pending := f.method(f.member, key).Pending
	f.call(f.member, "POST", path, 200, map[string]any{"action": "cancel", "pending": pending}, nil)
	f.call(f.member, "POST", path, 409, map[string]any{"action": "confirm", "pending": pending}, nil)
	start := f.start(p, f.member, key, "link")
	f.call(f.member, "POST", "/api/logout", 200, nil, nil)
	f.call(f.member, "POST", "/api/login", 200, credentials{Email: "member@example.test", Password: "member secret"}, nil)
	if result := f.callback(f.member, start); !strings.Contains(result, "expired") {
		t.Fatal("login session changed")
	}
	f.call(f.guest, "POST", "/api/login/"+key, 400, map[string]any{"returnTo": "//outside.example.test"}, nil)
	start = f.start(p, f.guest, key, "login")
	flows := &f.server.identityFlows
	flows.Lock()
	for id, flow := range flows.active {
		flow.expires = time.Now().Add(-time.Second)
		flows.active[id] = flow
	}
	flows.Unlock()
	if result := f.callback(f.guest, start); !strings.Contains(result, "expired") {
		t.Fatal("expiry ignored")
	}
}

func TestIdentityUnlinkRevokesOutstandingConfirmation(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	const key = "github-com"
	f.activate(p, key)
	f.callback(f.member, f.start(p, f.member, key, "link"))
	pending := f.method(f.member, key).Pending
	other := f.member
	f.member = browser(t)
	f.call(f.member, "POST", "/api/login", 200, credentials{Email: "member@example.test", Password: "member secret"}, nil)
	binding := f.link(p, key)
	path := "/api/account/identities/" + key
	f.call(f.member, "POST", path, 200, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
	f.call(other, "POST", path, 409, map[string]any{"action": "confirm", "pending": pending}, nil)
}

func TestIdentityPendingSignupDoesNotLoginOrChangeApproval(t *testing.T) {
	f := newIdentityFixture(t, oidcFixture())
	p := f.issuer()
	const key = "staff"
	f.activate(p, key)
	if _, err := f.server.db.Exec("INSERT INTO pending_signups(email,name,password) VALUES('pending@example.test','Pending',x'')"); err != nil {
		t.Fatal(err)
	}
	p.claims = map[string]any{"email": "pending@example.test", "email_verified": true}
	result := f.callback(f.guest, f.start(p, f.guest, key, "login"))
	if !strings.Contains(result, "unlinked") || f.userID(f.guest) != 0 {
		t.Fatal("pending signup allowed")
	}
	var count int
	if err := f.server.db.QueryRow("SELECT count(*) FROM pending_signups").Scan(&count); err != nil || count != 1 {
		t.Fatal("approval queue changed")
	}
}

func TestIdentityCannotUnlinkWithoutLocalAccess(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	const key = "github-com"
	f.activate(p, key)
	binding := f.link(p, key)
	if _, err := f.server.db.Exec("UPDATE users SET password=x'' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	f.call(f.member, "POST", "/api/account/identities/"+key, 409, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
	if f.method(f.member, key).Binding != binding {
		t.Fatal("lost last method")
	}
}
