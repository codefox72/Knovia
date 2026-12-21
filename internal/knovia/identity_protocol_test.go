package knovia

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"modernc.org/sqlite"
)

// A local transport keeps code exchange, signed ID token verification, GitHub
// profile fetching and all application boundaries real without any network.
type identityTransport struct {
	signing    *rsa.PrivateKey
	requests   map[string]url.Values
	githubID   int64
	claims     map[string]any
	fail       string
	onExchange func()
}

func (f *identityFixture) issuer() *identityTransport {
	f.Helper()
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		f.Fatal(err)
	}
	provider := &identityTransport{signing: signing, githubID: 123456, requests: map[string]url.Values{}}
	for _, instance := range f.server.providers {
		instance.initProtocol(provider)
	}
	return provider
}

func (p *identityTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	out := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Request: r}
	respond := func(body any) (*http.Response, error) {
		data, err := json.Marshal(body)
		out.Body = io.NopCloser(strings.NewReader(string(data)))
		return out, err
	}
	switch r.URL.String() {
	case "https://api.github.com/user":
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer transient-token" {
			return nil, fmt.Errorf("expected bearer")
		}
		return respond(map[string]any{"id": p.githubID, "login": "renamed", "email": "member@example.test"})
	case "https://id.example.test/keys":
		return respond(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.signing.PublicKey, Algorithm: "RS256", Use: "sig"}}})
	case "https://github.com/login/oauth/access_token", "https://id.example.test/token":
		if p.onExchange != nil {
			p.onExchange()
		}
		if p.fail == "timeout" {
			return nil, context.DeadlineExceeded
		}
		if p.fail == "invalid_client" || p.fail == "invalid_grant" || p.fail == "bad_verification_code" || p.fail == "access_denied" {
			if p.fail != "bad_verification_code" {
				out.StatusCode = http.StatusBadRequest
			}
			return respond(map[string]any{"error": p.fail, "error_description": "private-grant-detail"})
		}
		if p.fail == "redirect" {
			out.StatusCode = 307
			out.Header.Set("Location", "https://id.example.test/token")
			p.fail = ""
			return respond(nil)
		}
		if r.Method != "POST" || r.ParseForm() != nil {
			return nil, fmt.Errorf("missing form")
		}
		code := r.PostForm.Get("code_verifier")
		challenge := sha256.Sum256([]byte(code))
		req := p.requests[base64.RawURLEncoding.EncodeToString(challenge[:])]
		if code == "" || req == nil ||
			r.PostForm.Get("code") != "ephemeral-code" || r.PostForm.Get("redirect_uri") != req.Get("redirect_uri") {
			return nil, fmt.Errorf("wrong exchange")
		}
		creds := map[string]any{"access_token": "transient-token", "refresh_token": "never-store", "token_type": "bearer"}
		if r.URL.Host == "github.com" {
			if r.PostForm.Get("client_id") != "public-client" || r.PostForm.Get("client_secret") != "temporary-test-value" {
				return nil, fmt.Errorf("invalid github client")
			}
			return respond(creds)
		}
		id, secret, ok := r.BasicAuth()
		if !ok || id != "staff-client" || secret != "temporary-test-value" {
			return nil, fmt.Errorf("invalid oidc client")
		}
		claims := map[string]any{"iss": "https://id.example.test", "aud": "staff-client", "sub": "staff-42", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "nonce": req.Get("nonce"), "email": "member@example.test"}
		for k, v := range p.claims {
			claims[k] = v
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.signing}, nil)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(claims)
		if err != nil {
			return nil, err
		}
		signed, err := signer.Sign(raw)
		if err != nil {
			return nil, err
		}
		token, err := signed.CompactSerialize()
		if err != nil {
			return nil, err
		}
		if p.fail == "signature" {
			token = token[:strings.LastIndex(token, ".")] + ".ZmFrZQ"
		}
		creds["id_token"] = token
		return respond(creds)
	}
	return nil, fmt.Errorf("unexpected endpoint")
}

func (f *identityFixture) start(p *identityTransport, client *http.Client, key, purpose string) string {
	f.Helper()
	in := map[string]any{"action": purpose, "password": "admin secret"}
	path := "/api/admin/providers/" + key
	if purpose == "link" {
		path = "/api/account/identities/" + key
		if client == f.member {
			in["password"] = "member secret"
		}
	}
	if purpose == "login" {
		path = "/api/login/" + key
		in = map[string]any{"returnTo": "/?page=93&comment=4"}
	}
	var out struct{ URL string }
	f.call(client, "POST", path, 200, in, &out)
	auth, err := url.Parse(out.URL)
	if err != nil {
		f.Fatal(err)
	}
	q := auth.Query()
	if q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("state") == "" ||
		q.Get("redirect_uri") != testSite+"/auth/callback/"+key || q.Get("response_type") != "code" || strings.Contains(out.URL, "temporary-test-value") {
		f.Fatal("invalid authorization parameters")
	}
	if key == "staff" {
		if auth.Host != "id.example.test" || q.Get("nonce") == "" || q.Get("scope") != "openid" {
			f.Fatal("missing OIDC request constraints")
		}
	} else if auth.Host != "github.com" || q.Get("scope") != "" {
		f.Fatal("GitHub must request no additional scopes")
	}
	p.requests[q.Get("code_challenge")] = q
	return "/auth/callback/" + key + "?state=" + q.Get("state")
}

func (f *identityFixture) callback(client *http.Client, path string) string {
	f.Helper()
	if !strings.Contains(path, "&error=") {
		path += "&code=ephemeral-code"
	}
	w := f.call(client, "GET", path, 303, nil, nil)
	location := w.Header().Get("Location")
	if !strings.HasPrefix(location, "/wiki/") || strings.Contains(location, "ephemeral") || strings.Contains(location, "state=") || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
		f.Fatal("unsafe callback response")
	}
	return location
}

func (f *identityFixture) adminAction(client *http.Client, key, action, password string, status int) {
	f.Helper()
	f.call(client, "POST", "/api/admin/providers/"+key, status, map[string]any{"action": action, "password": password}, nil)
}

func TestIdentityAdminTestBeforeEnable(t *testing.T) {
	for _, cfg := range []IdentityProvider{githubFixture(), oidcFixture()} {
		t.Run(cfg.Type, func(t *testing.T) {
			f := newIdentityFixture(t, cfg)
			p := f.issuer()
			f.adminAction(f.member, cfg.Key, "test", "member secret", 403)
			f.adminAction(f.admin, cfg.Key, "test", "wrong", 400)
			f.adminAction(f.admin, cfg.Key, "enable", "admin secret", 409)
			f.call(f.guest, "POST", "/api/login/"+cfg.Key, 404, map[string]any{}, nil)
			for _, mode := range []string{"cancel", "timeout", "redirect", "success"} {
				p.fail = mode
				path := f.start(p, f.admin, cfg.Key, "test")
				if mode == "cancel" {
					path += "&error=access_denied&error_description=private-text"
				}
				if mode == "success" {
					if got := f.callback(f.guest, path); !strings.Contains(got, "expired") {
						t.Fatal("wrong browser accepted")
					}
				}
				result := f.callback(f.admin, path)
				if mode == "success" && result != "/wiki/?settings=providers" {
					t.Fatalf("test result %q", result)
				}
				if strings.Contains(result, "private-text") || f.providers()[0].Tested != (mode == "success") {
					t.Fatalf("%s accepted or leaked data", mode)
				}
				if got := f.callback(f.admin, path); !strings.Contains(got, "expired") {
					t.Fatal("replayed callback")
				}
			}
			f.adminAction(f.admin, cfg.Key, "enable", "admin secret", 200)
			w := f.call(f.guest, "GET", "/api/session", 200, nil, nil)
			if !strings.Contains(w.Body.String(), cfg.Name) || strings.Contains(w.Body.String(), cfg.ClientID) {
				t.Fatal("wrong public fields")
			}
			var bound int
			if err := f.server.db.QueryRow("SELECT count(*) FROM identity_links").Scan(&bound); err != nil || bound != 0 {
				t.Fatal("test may not bind")
			}
		})
	}
}

func TestIdentityOIDCRequiresSignedClaims(t *testing.T) {
	f := newIdentityFixture(t, oidcFixture())
	p := f.issuer()
	for _, k := range []string{"iss", "aud", "exp", "nonce", "sub", "azp", "signature", "untrusted"} {
		p.claims = map[string]any{k: "invalid"}
		if k == "untrusted" {
			p.claims = map[string]any{"aud": []string{"staff-client", "other"}, "azp": "staff-client"}
		}
		if k == "exp" {
			p.claims[k] = time.Now().Unix() - 60
		}
		if k == "sub" {
			p.claims[k] = ""
		}
		p.fail = k
		f.callback(f.admin, f.start(p, f.admin, "staff", "test"))
		if f.providers()[0].Tested {
			t.Fatalf("invalid %s accepted", k)
		}
	}
}

func TestIdentityRecheckAfterExchange(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	p.githubID = 0
	f.callback(f.admin, f.start(p, f.admin, "github-com", "test"))
	if f.providers()[0].Tested {
		t.Fatal("missing ID accepted")
	}
	p.githubID = 42
	p.onExchange = func() {
		if _, err := f.server.db.Exec("UPDATE users SET admin=0 WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	}
	location := f.callback(f.admin, f.start(p, f.admin, "github-com", "test"))
	if !strings.Contains(location, "expired") {
		t.Fatal("demotion during exchange ignored")
	}
}

func TestIdentityCallbackErrors(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	for _, tc := range []struct{ code, status string }{
		{"access_denied", "cancelled"}, {"server_error", "unavailable"}, {"temporarily_unavailable", "unavailable"}, {"unknown", "unavailable"},
	} {
		path := f.start(p, f.admin, "github-com", "test") + "&error=" + tc.code + "&error_description=private-details"
		w := f.call(f.admin, "GET", path, 303, nil, nil)
		if got := w.Header().Get("Location"); got != "/wiki/?settings=providers#identity="+tc.status+"&lang=en" {
			t.Errorf("unexpected %s result %s", tc.code, got)
		}
	}
}

// Exercise the real callback and database against a writer failing only at
// commit. No provider detail or database diagnostic belongs in the redirect.
type failedIdentityWriter string

func (failedIdentityWriter) Driver() driver.Driver { return &sqlite.Driver{} }
func (w failedIdentityWriter) Connect(context.Context) (driver.Conn, error) {
	c, err := w.Driver().Open(string(w))
	if err != nil {
		return nil, err
	}
	return failedIdentityConnection{c}, nil
}

type failedIdentityConnection struct{ driver.Conn }

func (c failedIdentityConnection) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.Begin()
	if err != nil {
		return nil, err
	}
	return failedIdentityCommit{tx}, nil
}

type failedIdentityCommit struct{ driver.Tx }

func (tx failedIdentityCommit) Commit() error {
	tx.Rollback()
	return fmt.Errorf("private database diagnostic")
}

func TestIdentityFailedHealthCommit(t *testing.T) {
	f := newIdentityFixture(t, githubFixture())
	p := f.issuer()
	writer := sql.OpenDB(failedIdentityWriter(f.dbPath))
	defer writer.Close()
	s := &Server{db: writer, readers: f.server.readers, auth: f.server.auth, providers: f.server.providers, basePath: "/wiki", mux: http.NewServeMux()}
	s.routes(nil)
	test := &identityFixture{T: t, server: s, admin: f.admin}
	p.fail = "timeout"
	result := test.callback(test.admin, test.start(p, test.admin, "github-com", "test"))
	if result != "/wiki/?settings=providers#identity=internal&lang=en" {
		t.Fatalf("commit failure returned %s", result)
	}
}

func TestIdentityFailedRetestBlocksEnable(t *testing.T) {
	for _, fault := range []string{"invalid_client", "timeout"} {
		t.Run(fault, func(t *testing.T) {
			cfg := githubFixture()
			f := newIdentityFixture(t, cfg)
			p := f.issuer()
			test := func() string { return f.start(p, f.admin, cfg.Key, "test") }
			f.callback(f.admin, test())
			f.call(f.admin, "GET", test()+"&error=access_denied", 303, nil, nil)
			if !f.providers()[0].Tested {
				t.Fatal("cancellation revoked successful test")
			}
			p.fail = fault
			for range 2 {
				if got := f.callback(f.admin, test()); got != "/wiki/?settings=providers#identity=unavailable&lang=en" {
					t.Fatal(got)
				}
				if f.providers()[0].Tested {
					t.Error("provider still passed after failed retest")
				}
			}
			f.adminAction(f.admin, cfg.Key, "enable", "admin secret", 409)
			f.inbox(f.admin, "providerFailure")
			p.fail = ""
			f.callback(f.admin, test())
			f.inbox(f.admin)
			f.adminAction(f.admin, cfg.Key, "enable", "admin secret", 200)
			p.fail = fault
			f.callback(f.admin, test())
			if !f.providers()[0].Enabled {
				t.Fatal("failed test took a live provider offline")
			}
		})
	}
}

func TestIdentityFailedRetestRollsBackWithHealth(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.callback(f.admin, f.start(p, f.admin, cfg.Key, "test"))
	f.exec(`CREATE TRIGGER reject_retest BEFORE UPDATE OF tested ON identity_providers WHEN NEW.tested=0
 BEGIN SELECT RAISE(ABORT,'private database error'); END`)
	p.fail = "timeout"
	if got := f.callback(f.admin, f.start(p, f.admin, cfg.Key, "test")); got != "/wiki/?settings=providers#identity=internal&lang=en" {
		t.Error(got)
	}
	var failures int
	if err := f.server.db.QueryRow("SELECT count(*) FROM identity_provider_failures").Scan(&failures); err != nil || failures != 0 || !f.providers()[0].Tested {
		t.Fatal("partial retest recorded", failures, err)
	}
}

func TestIdentityProxyDefaultHTTPSPort(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	if err := f.server.configureIdentity(identityOptions(t, "https://kb.example.test:443/wiki", cfg)); err != nil {
		t.Fatal(err)
	}
	p := f.issuer()
	var out struct{ URL string }
	f.call(f.admin, "POST", "/api/admin/providers/"+cfg.Key, 200, map[string]string{"action": "test", "password": "admin secret"}, &out)
	auth, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := auth.Query()
	p.requests[q.Get("code_challenge")] = q
	if got := f.callback(f.admin, "/auth/callback/"+cfg.Key+"?state="+q.Get("state")); got != "/wiki/?settings=providers" || !f.providers()[0].Tested {
		t.Fatal(got)
	}
}

func TestIdentityProxyOriginAndPort(t *testing.T) {
	t.Setenv("KNOVIA_TEST_IDENTITY", "temporary-test-value")
	for _, tc := range []struct {
		site, host, origin string
		want               bool
	}{
		{"kb.example.test:443", "kb.example.test", "https://kb.example.test", true},
		{"[2001:db8::1]:443", "[2001:db8::1]", "https://[2001:db8::1]", true},
		{"[2001:db8::1]:8443", "[2001:db8::1]:8443", "https://[2001:db8::1]:8443", true},
		{"[2001:db8::1]:8443", "[2001:db8::1]", "https://[2001:db8::1]", false},
		{"kb.example.test:443", "other.example.test", "https://kb.example.test", false},
		{"kb.example.test:443", "kb.example.test", "https://other.example.test", false},
		{"kb.example.test:443", "kb.example.test", "http://kb.example.test", false},
		{"kb.example.test:443", "kb.example.test:8443", "https://kb.example.test:8443", false},
	} {
		p, err := newIdentityProvider("https://"+tc.site+"/wiki", githubFixture())
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.NewRequest("POST", "https://"+tc.host+"/wiki/api/login/github-com", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", tc.origin)
		if identityOrigin(r, p) != tc.want {
			t.Errorf("origin check failed for %+v", tc)
		}
	}
}

func TestIdentityLoginFallbackPreservesDestination(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	p := f.issuer()
	f.activate(p, cfg.Key)
	for _, tc := range []struct{ fault, status string }{{"", "unlinked"}, {"timeout", "unavailable"}} {
		p.fail = tc.fault
		path := f.start(p, f.guest, cfg.Key, "login")
		if got := f.callback(f.guest, path); got != "/wiki/?page=93&comment=4#identity="+tc.status+"&lang=en" {
			t.Errorf("lost destination on %s: %q", tc.status, got)
		}
		if got := f.callback(f.guest, path); got != "/wiki/#identity=expired&lang=" {
			t.Errorf("replayed callback retained destination: %q", got)
		}
	}
	var out struct{ URL string }
	f.call(f.guest, "POST", "/api/login/"+cfg.Key, 200, map[string]string{"returnTo": "/?notice=reviewRequest-17#section"}, &out)
	auth, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	path := "/auth/callback/" + cfg.Key + "?state=" + auth.Query().Get("state") + "&error=access_denied&error_description=private"
	w := f.call(f.guest, "GET", path, 303, nil, nil)
	if got := w.Header().Get("Location"); got != "/wiki/?notice=reviewRequest-17#identity=cancelled&lang=en" {
		t.Errorf("lost notification or leaked callback: %q", got)
	}
	for _, invalid := range []string{"&code=a&code=b", "&error=access_denied&code=private", "&error="} {
		got := f.call(f.guest, "GET", f.start(p, f.guest, cfg.Key, "login")+invalid, 303, nil, nil).Header().Get("Location")
		if got != "/wiki/#identity=expired&lang=en" {
			t.Errorf("invalid callback retained destination: %q", got)
		}
	}
}

func TestIdentityAdminAuthorizationFaultBlocksEnable(t *testing.T) {
	for _, fault := range []string{"unauthorized_client", "invalid_scope", "unsupported_response_type"} {
		t.Run(fault, func(t *testing.T) {
			cfg := githubFixture()
			f := newIdentityFixture(t, cfg)
			p := f.issuer()
			start := func() string { return f.start(p, f.admin, cfg.Key, "test") }

			f.callback(f.admin, start())
			f.call(f.admin, "GET", start()+"&error="+fault+"&code=x", 303, nil, nil)
			if !f.providers()[0].Tested {
				t.Fatal("malformed callback cleared test")
			}
			f.call(f.admin, "GET", start()+"&error="+fault, 303, nil, nil)
			f.adminAction(f.admin, cfg.Key, "enable", "admin secret", 409)
		})
	}
}
