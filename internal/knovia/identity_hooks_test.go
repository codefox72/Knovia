package knovia

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (f *identityFixture) inbox(client *http.Client, kinds ...string) []notification {
	f.Helper()
	var items []notification
	w := f.call(client, "GET", "/api/notifications", 200, nil, &items)
	if len(items) != len(kinds) {
		f.Fatalf("inbox = %s, want %v", w.Body, kinds)
	}
	for i, kind := range kinds {
		a := items[i]
		if a.Kind != kind || a.Title != "GitHub" || a.Page != 0 || a.Space != 0 || a.Created <= 0 || a.Actor != "" || a.Request != 0 || a.Detail != "" {
			f.Fatalf("bad notice %+v, want %s", a, kind)
		}
	}
	return items
}

func (f *identityFixture) unread(client *http.Client, want bool) {
	f.Helper()
	var result struct{ Unread bool }
	f.call(client, "GET", "/api/notifications/unread", 200, nil, &result)
	if result.Unread != want {
		f.Fatalf("unread = %t, want %t", result.Unread, want)
	}
}

func (f *identityFixture) exec(query string, args ...any) {
	f.Helper()
	if _, err := f.server.db.Exec(query, args...); err != nil {
		f.Fatal(err)
	}
}

func TestIdentitySelfNotices(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.inbox(f.admin)
	f.inbox(f.member)
	binding := f.link(p, cfg.Key)
	f.inbox(f.admin)
	linked := f.inbox(f.member, "identityLinked")[0]
	f.unread(f.member, true)
	path := fmt.Sprintf("/api/notifications/identityLinked/%d", linked.ID)
	f.call(f.admin, "GET", path, 404, nil, nil)
	f.call(f.admin, "POST", path+"/read", 404, nil, nil)
	f.unread(f.member, true)
	f.call(f.member, "GET", path, 200, nil, nil)
	f.call(f.member, "POST", path+"/read", 200, nil, nil)
	f.unread(f.member, false)
	f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	if f.userID(f.guest) != 2 {
		t.Fatal("login failed")
	}
	f.inbox(f.guest, "identityLinked")
	f.unread(f.guest, false)
	unlink := map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 200, unlink, nil)
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 409, unlink, nil)
	f.inbox(f.member, "identityUnlinked", "identityLinked")
	f.unread(f.member, true)
	f.call(f.member, "POST", "/api/notifications", 200, nil, nil)
	f.unread(f.member, false)
	f.link(p, cfg.Key)
	f.inbox(f.member, "identityLinked", "identityUnlinked", "identityLinked")
	f.inbox(f.admin)
}

func TestIdentityDisableNoticesOnlyForActiveLinks(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.link(p, cfg.Key)
	f.exec(`INSERT INTO users(id,email,name,password) VALUES(3,'away@example.test','Away',''),(4,'active@example.test','Active','');
        INSERT INTO identity_links(provider,realm,subject,user_id) SELECT id,realm,'other',3 FROM identity_providers;
        INSERT INTO identity_links(provider,realm,subject,user_id) SELECT id,realm,'active',4 FROM identity_providers;
        INSERT INTO suspended_users VALUES(3)`)
	in := map[string]any{"action": "disable", "password": "admin secret", "members": 2, "sessions": 0}
	f.call(f.admin, "POST", "/api/admin/providers/"+cfg.Key, 200, in, nil)
	f.call(f.admin, "POST", "/api/admin/providers/"+cfg.Key, 409, in, nil)
	f.inbox(f.member, "providerDisabled", "identityLinked")
	f.inbox(f.admin)
	var users string
	if err := f.server.db.QueryRow("SELECT group_concat(user_id,',' ORDER BY user_id) FROM activity_alerts WHERE kind='providerDisabled'").Scan(&users); err != nil || users != "2,4" {
		t.Fatal("wrong disable recipients", users, err)
	}
	// A change to the operator configuration also disables a live provider,
	// once. Merely opening the workspace again must not replay the event.
	f.activate(p, cfg.Key)
	f.open()
	f.open()
	f.inbox(f.member, "providerDisabled", "providerDisabled", "identityLinked")
}

func TestIdentityProviderFailureLifecycle(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.exec(`INSERT INTO users(id,email,name,password,admin) VALUES(3,'away@example.test','Away','',1);
        INSERT INTO suspended_users VALUES(3)`)
	fail := func() {
		t.Helper()
		p.fail = "timeout"
		if got := f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login")); !strings.Contains(got, "unavailable") {
			t.Fatal(got)
		}
	}
	fail()
	f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login")+"&error=access_denied")
	f.inbox(f.admin)
	fail()
	alert := f.inbox(f.admin, "providerFailure")[0]
	f.unread(f.admin, true)
	f.inbox(f.member)
	var count int
	if err := f.server.db.QueryRow("SELECT count(*) FROM activity_alerts WHERE kind='providerFailure'").Scan(&count); err != nil || count != 1 {
		t.Fatal("notified inactive admins", count, err)
	}
	path := fmt.Sprintf("/api/notifications/providerFailure/%d", alert.ID)
	f.call(f.admin, "GET", path, 200, nil, nil)
	f.call(f.admin, "POST", path+"/read", 200, nil, nil)
	fail()
	if item := f.inbox(f.admin, "providerFailure")[0]; item.ID != alert.ID || !item.Seen {
		t.Fatal("replayed fault", item)
	}
	f.exec("UPDATE users SET admin=0 WHERE id=1")
	f.inbox(f.admin)
	f.call(f.admin, "GET", path, 404, nil, nil)
	f.call(f.admin, "POST", path+"/read", 404, nil, nil)
	f.exec("UPDATE users SET admin=1 WHERE id=1")
	p.fail = ""
	f.callback(f.admin, f.start(p, f.admin, cfg.Key, "test"))
	f.inbox(f.admin)
	fail()
	f.inbox(f.admin)
	fail()
	f.inbox(f.admin, "providerFailure")
	f.call(f.admin, "POST", "/api/admin/providers/"+cfg.Key, 200, map[string]any{"action": "disable", "password": "admin secret", "members": 0, "sessions": 0}, nil)
	f.inbox(f.admin)
}

func TestIdentityFailureEndsOnValidResponseEvenForUnlinkedAccount(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	p.fail = "timeout"
	for range 2 {
		f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	}
	f.inbox(f.admin, "providerFailure")
	p.fail = ""
	if got := f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login")); !strings.Contains(got, "unlinked") {
		t.Fatal(got)
	}
	f.inbox(f.admin)
}

func TestIdentityNoticeAndLinkRollBackTogether(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.callback(f.member, f.start(p, f.member, cfg.Key, "link"))
	in := map[string]any{"action": "confirm", "pending": f.method(f.member, cfg.Key).Pending}
	f.exec(`CREATE TRIGGER reject_notice AFTER INSERT ON activity_alerts WHEN NEW.kind='identityLinked'
        BEGIN SELECT RAISE(ABORT,'fail notice'); END`)
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 500, in, nil)
	if f.method(f.member, cfg.Key).Binding != 0 {
		t.Fatal("committed link without security notice")
	}
	f.inbox(f.member)
}

func TestIdentityConflictDoesNotKeepProviderFailureOpen(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.link(p, cfg.Key)
	p.fail = "timeout"
	for range 2 {
		f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	}
	f.inbox(f.admin, "providerFailure")
	p.fail = ""
	if got := f.callback(f.admin, f.start(p, f.admin, cfg.Key, "link")); !strings.Contains(got, "conflict") {
		t.Fatal(got)
	}
	f.inbox(f.admin)
}

func TestIdentityAvailabilityCallbackIncident(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	fail := func(code, want string) {
		t.Helper()
		path := f.start(p, f.guest, cfg.Key, "login") + "&error=" + code + "&error_description=private-provider-detail"
		w := f.call(f.guest, "GET", path, 303, nil, nil)
		if got := w.Header().Get("Location"); got != "/wiki/?page=93&comment=4#identity="+want+"&lang=en" {
			t.Fatalf("unexpected redirect %q", got)
		}
	}
	fail("access_denied", "cancelled")
	fail("unknown", "unavailable")
	fail("server_error", "unavailable")
	f.inbox(f.admin)
	fail("temporarily_unavailable", "unavailable")
	id := f.inbox(f.admin, "providerFailure")[0].ID
	f.inbox(f.member)
	fail("server_error", "unavailable")
	if f.inbox(f.admin, "providerFailure")[0].ID != id {
		t.Fatal("same provider incident opened twice")
	}
	f.callback(f.admin, f.start(p, f.admin, cfg.Key, "test"))
	f.inbox(f.admin)
}

func TestIdentityStaleAvailabilityCallbackCannotOpenIncident(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	path := f.start(p, f.guest, cfg.Key, "login") + "&error=server_error"
	f.exec("UPDATE identity_providers SET revision=revision+1")
	w := f.call(f.guest, "GET", path, 303, nil, nil)
	if got := w.Header().Get("Location"); got != "/wiki/#identity=expired&lang=en" {
		t.Fatalf("stale callback accepted: %q", got)
	}
	f.call(f.guest, "GET", f.start(p, f.guest, cfg.Key, "login")+"&error=temporarily_unavailable", 303, nil, nil)
	f.inbox(f.admin)
}

func TestIdentityRejectedGrantsDoNotReportProviderFailures(t *testing.T) {
	for _, cfg := range []IdentityProvider{githubFixture(), oidcFixture()} {
		t.Run(cfg.Type, func(t *testing.T) {
			f := newIdentityFixture(t, cfg)
			p := f.issuer()
			f.activate(p, cfg.Key)
			rejected := "invalid_grant"
			if cfg.Type == "github" {
				rejected = "bad_verification_code"
			}
			for _, code := range []string{rejected, rejected, "access_denied", "timeout"} {
				p.fail = code
				if got := f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login")); got != "/wiki/?page=93&comment=4#identity=unavailable&lang=en" {
					t.Fatalf("unsafe or unexpected grant response %q", got)
				}
				f.inbox(f.admin)
			}
			f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
			var items []notification
			f.call(f.admin, "GET", "/api/notifications", 200, nil, &items)
			if len(items) != 1 || items[0].Kind != "providerFailure" || items[0].Title != cfg.Name || items[0].Detail != "" {
				t.Fatalf("expected one transport failure alert, got %+v", items)
			}
		})
	}
}
