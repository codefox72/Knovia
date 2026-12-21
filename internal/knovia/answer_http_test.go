package knovia

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAnswerHTTPSettingsAndRevocation(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy at noon.")
	var view struct {
		Revision, Endpoint string
		HasSecret          bool
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	in := map[string]any{"mode": "external", "name": "LAN", "model": "reader", "timeoutSeconds": 5, "dailyCalls": 8, "password": "admin secret", "revision": view.Revision}
	var calls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			t.Error("wrong LAN request")
		}
		var prompt answerPrompt
		decodeSpacePrompt(t, r, &prompt)
		if prompt.Sources[0].Title != "Connection test" {
			calls.Add(1)
		}
		externalReply(w)
	}))
	defer fixture.Close()
	in["endpoint"] = fixture.URL + "/v1/"
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
	if view.HasSecret || view.Endpoint != fixture.URL+"/v1/chat/completions" {
		t.Fatal("unexpected settings")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	if f.app.answers == nil || f.app.answers.external == nil {
		t.Fatal("LAN model lost after restart")
	}
	policy := func(space int64) externalPreview {
		path := externalURL + "?space=0"
		if space != 0 {
			path = externalURL + "?space=1"
		}
		var p externalPreview
		raw := f.request(f.admin, "GET", path, 200, nil, &p)
		if !strings.Contains(string(raw), `"plainHTTP":true`) || p.Host != fixture.Listener.Addr().String() {
			t.Fatalf("missing HTTP disclosure: %s", raw)
		}
		return p
	}
	allow := func(id int64, value bool) {
		f.request(f.admin, "PUT", externalURL, 200, map[string]any{"space": id, "allowed": value, "revision": policy(id).Revision}, nil)
	}
	tr := f.app.answers.client.Transport.(*http.Transport)
	if tr.Proxy != nil || !tr.DisableKeepAlives {
		t.Fatal("unsafe transport")
	}
	var revoke atomic.Bool
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
		if revoke.Load() {
			allow(1, false)
		}
		return conn, err
	}
	ask := func(want string) {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": policy(1).Disclosure}, &out)
		if out.Status != want {
			t.Fatalf("got %s, want %s", out.Status, want)
		}
	}
	ask("stale")
	allow(0, true)
	ask("stale")
	allow(1, true)
	ask("answer")
	revoke.Store(true)
	ask("stale")
	if calls.Load() != 1 {
		t.Fatal("sent before approval or after revocation")
	}
}

func TestAnswerHTTPAddressesAndKeyHandling(t *testing.T) {
	f := setupFixture(t)
	var view struct {
		Revision, Endpoint string
		HasSecret          bool
	}
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	in := map[string]any{"mode": "external", "name": "Test", "model": "reader", "timeoutSeconds": 5, "dailyCalls": 8, "password": "admin secret"}
	save := func(url string) {
		t.Helper()
		in["endpoint"] = url
		in["revision"] = view.Revision
		f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
		if view.Endpoint != url+"/v1/chat/completions" {
			t.Fatal(view.Endpoint)
		}
	}
	// Parsing accepts both domains and IP addresses without requiring private DNS.
	for _, host := range []string{"203.0.113.6", "[2001:db8::1]", "model.example.invalid:9000", "office.lan:8888"} {
		cfg := answerSettings{Mode: "external", Endpoint: "http://" + host, Model: "reader", TimeoutSeconds: 5, DailyCalls: 8}
		if err := cfg.normalizeEndpoint(); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.build(""); err != nil {
			t.Fatal(err)
		}
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+externalToken || r.RequestURI != "/v1/chat/completions" {
			t.Error("wrong HTTP test request")
		}
		externalReply(w)
	}))
	defer fixture.Close()
	in["secret"] = externalToken
	in["endpoint"] = fixture.URL
	in["revision"] = view.Revision
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, nil)
	save(fixture.URL)
	delete(in, "secret")
	in["revision"] = view.Revision
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, nil)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("reused old key")
		}
		externalReply(w)
	}))
	defer other.Close()
	save(other.URL)
	if view.HasSecret {
		t.Fatal("key followed changed destination")
	}
}
