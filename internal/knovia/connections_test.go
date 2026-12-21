package knovia

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const connectionAPI = "/api/admin/connections"

func TestManagedIdentityLifecycle(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	in := map[string]string{"action": "create", "kind": "identity", "platform": "github", "key": "internal", "site": testSite, "clientId": "app", "name": "Company", "secret": "private-identity-secret", "password": "admin secret"}
	f.call(f.member, "PUT", connectionAPI, 403, in, nil)
	in["password"] = "wrong password"
	f.call(f.admin, "PUT", connectionAPI, 400, in, nil)
	in["password"] = "admin secret"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	read := func() string {
		var entries []struct {
			Key, Callback, ConfigVersion, Name string
			Ready, Enabled, Tested             bool
		}
		w := f.call(f.admin, "GET", "/api/admin/providers", 200, nil, &entries)
		if strings.Contains(w.Body.String(), "private-identity-secret") || len(entries) != 2 || entries[0].ConfigVersion != "" {
			t.Fatal("credentials leaked or host provider changed")
		}
		p := entries[1]
		if !p.Ready || p.Enabled || p.Tested || p.Callback != testSite+"/auth/callback/internal" || p.ConfigVersion == "" || p.Name != in["name"] {
			t.Fatalf("unexpected provider %+v", p)
		}
		return p.ConfigVersion
	}
	version := read()
	f.open(githubFixture())
	if read() != version {
		t.Fatal("configuration lost after restart")
	}
	in["action"], in["configVersion"], in["secret"], in["name"] = "update", version, "", "Renamed"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
	in["configVersion"], in["action"] = read(), "delete"
	in["key"] = "github-com"
	f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
	in["key"] = "internal"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	f.open(githubFixture())
	if got := f.providers(); len(got) != 1 || got[0].Key != "github-com" {
		t.Fatal(got)
	}
}

func TestManagedWebhookLifecycle(t *testing.T) {
	f := newIdentityFixture(t)
	in := map[string]string{"action": "create", "kind": "direct", "platform": "mattermost", "key": "staff", "name": "Staff", "url": "https://chat.example.test/hooks/privateStaffToken", "password": "admin secret"}
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	in["kind"], in["key"] = "group", "releases"
	in["url"] = "https://other.example.test/hooks/privateStaffToken"
	f.call(f.admin, "PUT", connectionAPI, 400, in, nil)
	in["url"] = "https://other.example.test/hooks/privateGroupToken"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	type item struct {
		Key, ConfigVersion string
		Revision           int64
		Enabled, Tested    bool
	}
	read := func(path, key string) item {
		var out struct{ Connections []item }
		w := f.call(f.admin, "GET", "/api/admin/"+path, 200, nil, &out)
		if strings.Contains(w.Body.String(), "fingerprint") || strings.Contains(w.Body.String(), "Token") || strings.Contains(w.Body.String(), "https://") || len(out.Connections) != 1 {
			t.Fatal("unexpected connection response")
		}
		c := out.Connections[0]
		if c.Key != key || c.ConfigVersion == "" || c.Enabled || c.Tested {
			t.Fatal(c)
		}
		return c
	}
	g, d := read("group-hooks", "releases"), read("mattermost", "staff")
	f.open()
	if g != read("group-hooks", "releases") || d != read("mattermost", "staff") {
		t.Fatal("lost connections on restart")
	}
	if _, err := f.server.db.Exec("UPDATE group_hooks SET tested=1,enabled=1"); err != nil {
		t.Fatal(err)
	}
	in["action"], in["configVersion"], in["url"] = "update", g.ConfigVersion, "https://other.example.test/hooks/privateNewToken"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	next := read("group-hooks", "releases")
	if next.Revision == g.Revision || next.ConfigVersion == g.ConfigVersion {
		t.Fatal("stale grants still valid")
	}
	f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
	in["action"], in["configVersion"] = "delete", next.ConfigVersion
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	f.open()
	if d != read("mattermost", "staff") {
		t.Fatal("changed unrelated configuration")
	}
	var out struct{ Connections []item }
	f.call(f.admin, "GET", "/api/admin/group-hooks", 200, nil, &out)
	if len(out.Connections) != 0 {
		t.Fatal("deleted connection came back")
	}
	dir := filepath.Join(filepath.Dir(f.dbPath), "connections")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("expected one protected credential", err)
	}
	info, err := files[0].Info()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("credential permissions", err)
	}
	for _, name := range []string{f.dbPath, f.dbPath + "-wal"} {
		b, err := os.ReadFile(name)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("privateStaffToken")) || bytes.Contains(b, []byte("privateGroupToken")) || bytes.Contains(b, []byte("privateNewToken")) {
			t.Fatal("webhook credential in database")
		}
	}
}

func TestManagedWebhookConflictReasons(t *testing.T) {
	f := newIdentityFixture(t)
	send := func(kind, key, token, want string) {
		t.Helper()
		status := 200
		if want != "" {
			status = 400
		}
		in := map[string]string{"action": "create", "platform": "mattermost", "name": key,
			"key": key, "kind": kind, "url": "https://" + key + ".example.test/hooks/" + token, "password": "admin secret"}
		w := f.call(f.admin, "PUT", connectionAPI, status, in, nil)
		if body := w.Body.String(); !strings.Contains(body, want) || strings.Contains(body, token) || strings.Contains(body, ".example.test") {
			t.Errorf("%s: expected %q without credentials, got %s", key, want, body)
		}
	}
	send("direct", "inbox", "private-token", "")
	send("group", "channel", "private-token", "same Mattermost URL")
	send("direct", "second", "private-token", "already used for direct messages")
	send("group", "channel", "channel-token", "")
	send("direct", "another", "channel-token", "same Mattermost URL")
	send("group", "duplicate", "channel-token", "already used for group notifications")
}

func TestManagedWebhookSharedURL(t *testing.T) {
	for platform, address := range map[string]string{"mattermost": "https://chat.example.test/hooks/shared-token", "rocketchat": rocketTestURL} {
		for _, first := range []string{"group", "direct"} {
			t.Run(platform+"/"+first, func(t *testing.T) {
				f := newIdentityFixture(t)
				in := map[string]string{"action": "create", "platform": platform, "name": "First", "kind": first,
					"key": "first", "url": address, "password": "admin secret"}
				f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
				table := "group_hooks"
				in["kind"] = "direct"
				if first == "direct" {
					table, in["kind"] = "mattermost_connections", "group"
				}
				if _, err := f.server.db.Exec("UPDATE " + table + " SET enabled=1,tested=1"); err != nil {
					t.Fatal(err)
				}
				in["key"], in["name"] = "next", "Next"
				f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
				f.open()
				group, dm := f.server.groupHook("first"), f.server.directHook("next")
				if first == "direct" {
					group, dm = f.server.groupHook("next"), f.server.directHook("first")
				}
				if group == nil || dm == nil || group.address != address || dm.address != address || group.webhook == dm {
					t.Fatal("separate instances must survive restart")
				}
				source, target := group.configVersion, dm.configVersion
				if first == "direct" {
					source, target = target, source
				}
				in["action"], in["configVersion"], in["url"] = "delete", target, ""
				f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
				in["action"], in["configVersion"], in["reuseVersion"] = "create", "", target
				f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
				in["reuseVersion"] = source
				f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
				for _, table := range []string{"group_hooks", "mattermost_connections"} {
					var enabled, tested bool
					var key string
					if err := f.server.db.QueryRow("SELECT key,enabled,tested FROM "+table).Scan(&key, &enabled, &tested); err != nil || enabled != (key == "first") || tested != enabled {
						t.Fatal("sharing a URL must not share test results or authorization", err)
					}
				}
			})
		}
	}
}

func TestManagedRejectsUnsafeConfiguration(t *testing.T) {
	f := newIdentityFixture(t)
	base := map[string]string{"action": "create", "kind": "group", "platform": "generic", "key": "ops", "name": "Operations", "secret": strings.Repeat("x", 32), "password": "admin secret"}
	for _, raw := range []string{"http://example.test/events", "https://127.0.0.1/events", "https://10.1.1.1/events", "https://localhost/events", "https://example.test/hooks/abcdefgh"} {
		base["url"] = raw
		f.call(f.admin, "PUT", connectionAPI, 400, base, nil)
	}
	base["url"] = "https://example.test/events"
	base["private_ip"] = "127.0.0.1"
	f.call(f.admin, "PUT", connectionAPI, 400, base, nil)
	delete(base, "private_ip")
	base["kind"] = "direct"
	f.call(f.admin, "PUT", connectionAPI, 400, base, nil)
	base["kind"] = "group"
	f.call(f.admin, "PUT", connectionAPI, 200, base, nil)
	in := map[string]string{"action": "create", "kind": "identity", "platform": "oidc", "name": "Company", "key": "employees", "site": testSite, "clientId": "one", "issuer": "https://id.example.test", "tokenUrl": "https://id.example.test/token", "authorizationUrl": "https://id.example.test/auth", "jwksUrl": "https://[::1]/keys", "secret": "temporary", "password": "admin secret"}
	f.call(f.admin, "PUT", connectionAPI, 400, in, nil)
	in["jwksUrl"] = "https://id.example.test/keys"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
}

func TestManagedOIDCSignInAndRevocation(t *testing.T) {
	f := newIdentityFixture(t)
	in := map[string]string{"action": "create", "kind": "identity", "platform": "oidc", "name": "Company", "key": "staff", "site": testSite, "clientId": "staff-client", "issuer": "https://id.example.test", "tokenUrl": "https://id.example.test/token", "authorizationUrl": "https://id.example.test/auth", "jwksUrl": "https://id.example.test/keys", "secret": "temporary-test-value", "password": "admin secret"}
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	p := f.issuer()
	f.activate(p, "staff")
	f.link(p, "staff")
	f.open()
	p = f.issuer()
	f.callback(f.guest, f.start(p, f.guest, "staff", "login"))
	if f.userID(f.guest) != 2 {
		t.Fatal("managed provider did not survive restart")
	}
	var entries []struct{ ConfigVersion string }
	f.call(f.admin, "GET", "/api/admin/providers", 200, nil, &entries)
	in["configVersion"], in["action"], in["secret"] = entries[0].ConfigVersion, "update", ""
	f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
	f.call(f.admin, "POST", "/api/admin/providers/staff", 200, map[string]any{"action": "disable", "password": "admin secret", "members": 1, "sessions": 1}, nil)
	if f.userID(f.guest) != 0 {
		t.Fatal("old session still active")
	}
	in["jwksUrl"] = "https://replacement.example.test/keys"
	f.call(f.admin, "PUT", connectionAPI, 409, in, nil)
	in["jwksUrl"] = "https://id.example.test/keys"
	in["tokenUrl"] = "https://replacement.example.test/token"
	f.call(f.admin, "PUT", connectionAPI, 400, in, nil)
	in["tokenUrl"], in["secret"] = "https://id.example.test/token", "replacement-test-value"
	f.call(f.admin, "PUT", connectionAPI, 200, in, nil)
	if got := f.providers()[0]; got.Enabled || got.Tested || got.Members != 1 {
		t.Fatal("invalid state after rotation", got)
	}
}

func TestManagedWebhookPublishesAndCancels(t *testing.T) {
	f := groupSetup(t)
	c := map[string]string{"action": "create", "kind": "group", "platform": "mattermost", "key": "live", "name": "Live", "url": "https://chat.example.test/hooks/managed-channel", "password": "admin secret"}
	f.request(f.admin, "PUT", connectionAPI, 200, c, nil)
	connect := func() {
		// Only the local TLS receiver participates. No network lookup or
		// platform account is required to exercise the real worker.
		h := f.app.groupHook("live")
		h.delivery.Lock()
		defer h.delivery.Unlock()
		h.client.Transport = f.endpoint.Client().Transport
		h.address = f.endpoint.URL + "/hooks/managed-channel"
	}
	connect()
	f.subscribe("live", "en")
	f.page(1, 0, "Never include this title")
	msg := f.receive()
	if msg.path != "/hooks/managed-channel" || strings.Contains(msg.body, "Never include") || strings.Contains(msg.body, "channel") {
		t.Fatal("unexpected channel payload")
	}
	f.waitGroup("live", "sent")
	var data struct {
		Connections []struct{ Key, ConfigVersion string }
	}
	f.request(f.admin, "GET", groupAdmin, 200, nil, &data)
	for _, item := range data.Connections {
		if item.Key == "live" {
			c["configVersion"] = item.ConfigVersion
		} else if item.ConfigVersion != "" {
			t.Fatal("operator hook was editable")
		}
	}
	c["action"] = "delete"
	f.request(f.admin, "PUT", connectionAPI, 200, c, nil)
	if f.entry(groupSpace, "live").Key != "" || f.entry(groupAdmin, "alpha").Key != "alpha" {
		t.Fatal("incorrect grant after deletion")
	}
	checkAuditRedaction(f.fixture, "managed-channel", "chat.example.test")
}

func TestManagedCredentialThrottle(t *testing.T) {
	f := newIdentityFixture(t)
	// Invalid forms cannot trigger a lookup of an arbitrary host secret.
	req := map[string]string{"secret_env": "PATH"}
	for range 10 {
		f.call(f.admin, "PUT", connectionAPI, 400, req, nil)
	}
	w := f.call(f.admin, "PUT", connectionAPI, 429, req, nil)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry interval")
	}
}
