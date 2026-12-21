package knovia

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

const testSite = "https://kb.example.test/wiki"

func githubFixture() IdentityProvider {
	return IdentityProvider{Key: "github-com", Type: "github", Name: "GitHub", ClientID: "public-client", SecretEnv: "KNOVIA_TEST_IDENTITY"}
}

func oidcFixture() IdentityProvider {
	return IdentityProvider{Key: "staff", Type: "oidc", Name: "Staff", ClientID: "staff-client", SecretEnv: "KNOVIA_TEST_IDENTITY", Issuer: "https://id.example.test", AuthorizationURL: "https://id.example.test/auth", TokenURL: "https://id.example.test/token", JWKSURL: "https://id.example.test/keys"}
}

func identityOptions(t *testing.T, site string, configs ...IdentityProvider) Options {
	t.Helper()
	return Options{BasePath: "/wiki", SecureCookie: true, IdentitySite: site, IdentityProviders: configs}
}

func TestIdentityRequiresTrustedDestinations(t *testing.T) {
	github, oidc := githubFixture(), oidcFixture()
	override := github
	override.TokenURL = "https://elsewhere.example.test"
	insecure := oidc
	insecure.JWKSURL = "http://id.example.test/keys"
	invalid := github
	invalid.Key = "../other"
	for i, options := range []Options{
		identityOptions(t, "", github), identityOptions(t, "https://kb.example.test/other", github),
		identityOptions(t, "http://kb.example.test/wiki", github), identityOptions(t, testSite, github, github),
		identityOptions(t, testSite, override), identityOptions(t, testSite, insecure), identityOptions(t, testSite, invalid),
	} {
		s, err := OpenWithOptions(filepath.Join(t.TempDir(), "knovia.db"), nil, options)
		if err == nil {
			s.Close()
			t.Errorf("invalid configuration %d accepted", i)
		}
	}
}

type identityFixture struct {
	*testing.T
	server               *Server
	dbPath               string
	admin, member, guest *http.Client
}

func newIdentityFixture(t *testing.T, configs ...IdentityProvider) *identityFixture {
	t.Helper()
	t.Setenv("KNOVIA_TEST_IDENTITY", "temporary-test-value")
	f := &identityFixture{T: t, dbPath: filepath.Join(t.TempDir(), "knovia.db"), admin: browser(t), member: browser(t), guest: browser(t)}
	f.open(configs...)
	t.Cleanup(func() { f.server.Close() })
	f.call(f.admin, "POST", "/api/setup", 201, credentials{Name: "Operator", Email: "admin@example.test", Password: "admin secret"}, nil)
	(&fixture{app: f.server, t: t}).addTestMember("member@example.test", "Member", "member secret")
	f.call(f.member, "POST", "/api/login", 200, credentials{Email: "member@example.test", Password: "member secret"}, nil)
	return f
}

func (f *identityFixture) open(configs ...IdentityProvider) {
	f.Helper()
	if f.server != nil {
		f.server.Close()
	}
	var err error
	f.server, err = OpenWithOptions(f.dbPath, nil, identityOptions(f.T, testSite, configs...))
	if err != nil {
		f.Fatal(err)
	}
}

func (f *identityFixture) call(client *http.Client, method, path string, status int, body, out any) *httptest.ResponseRecorder {
	f.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		f.Fatal(err)
	}
	r := httptest.NewRequest(method, testSite+path, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	for _, cookie := range client.Jar.Cookies(r.URL) {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	client.Jar.SetCookies(r.URL, w.Result().Cookies())
	if w.Code != status {
		f.Fatalf("%s %s returned %d, want %d: %s", method, r.URL.Path, w.Code, status, w.Body)
	}
	if out != nil {
		if err = json.Unmarshal(w.Body.Bytes(), out); err != nil {
			f.Fatalf("invalid response %s: %v", w.Body, err)
		}
	}
	return w
}

type providerView struct {
	Key, Name, Type, Callback string
	Enabled, Ready, Tested    bool
	Members, Sessions         int
}

func (f *identityFixture) providers() []providerView {
	f.Helper()
	var list []providerView
	w := f.call(f.admin, "GET", "/api/admin/providers", 200, nil, &list)
	if strings.Contains(w.Body.String(), "temporary-test-value") {
		f.Fatal("client secret disclosed")
	}
	return list
}

func TestIdentityDefaultOffAndAdminOnlySetup(t *testing.T) {
	f := newIdentityFixture(t, githubFixture(), oidcFixture())
	f.call(f.guest, "GET", "/api/admin/providers", 401, nil, nil)
	f.call(f.member, "GET", "/api/admin/providers", 403, nil, nil)
	for _, client := range []*http.Client{f.guest, f.member} {
		w := f.call(client, "GET", "/api/session", 200, nil, nil)
		if strings.Contains(w.Body.String(), "GitHub") {
			t.Fatal("published before activation")
		}
	}
	providers := f.providers()
	if len(providers) != 2 {
		t.Fatalf("configured providers = %+v", providers)
	}
	for _, p := range providers {
		u, err := url.Parse(p.Callback)
		if err != nil || u.String() != testSite+"/auth/callback/"+p.Key || p.Enabled || p.Tested || !p.Ready {
			t.Fatalf("unexpected status %+v", p)
		}
	}
	t.Setenv("KNOVIA_TEST_IDENTITY", "")
	f.open(githubFixture())
	if p := f.providers()[0]; p.Ready || p.Enabled {
		t.Fatal("missing secret must disable provider")
	}
	f.call(f.admin, "GET", "/api/admin", 200, nil, nil)
}

func TestIdentityBackupPreservesSourceAndRestoreRequiresRetest(t *testing.T) {
	cfg := oidcFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.link(p, cfg.Key)
	f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	f.server.Close()
	offline, err := OpenWithOptions(f.dbPath, nil, Options{BackupOnly: true, Version: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "test.zip")
	err = offline.Backup(archive)
	offline.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ResolveRestoredMail(t.Context(), filepath.Dir(f.dbPath), "discard"); err != nil {
		t.Fatal(err)
	}
	if _, err = DrillBackupContext(t.Context(), archive, "dev"); err != nil {
		t.Fatal(err)
	}
	f.open(cfg)
	if f.userID(f.guest) != 2 || !f.providers()[0].Enabled {
		t.Fatal("offline operations altered live access")
	}
	target := filepath.Join(t.TempDir(), "copy")
	if _, err = RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
		t.Fatal(err)
	}
	f.dbPath = filepath.Join(target, "data", databaseName)
	f.open(cfg)
	if f.userID(f.guest) != 0 {
		t.Fatal("restored session accepted")
	}
	f.call(f.admin, "POST", "/api/login", 200, credentials{Email: "admin@example.test", Password: "admin secret"}, nil)
	if status := f.providers()[0]; status.Enabled || status.Tested || status.Members != 1 {
		t.Fatalf("restored provider %+v", status)
	}
}
