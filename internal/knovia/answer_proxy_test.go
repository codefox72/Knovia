package knovia

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnswerProxyValidation(t *testing.T) {
	for _, raw := range []string{"http://proxy.lan:7890/", "socks5h://[::1]:1080", "socks5h://user:p%40ss@127.0.0.1:1080"} {
		if proxy, err := parseAnswerProxy(raw); err != nil || proxy == nil {
			t.Errorf("valid proxy rejected: %v", err)
		}
	}
	for _, raw := range []string{
		"proxy:8080", "https://proxy:8080", "socks5://proxy:1080", "ftp://proxy:21",
		"http://:8080", "http://proxy", "http://proxy:0", "http://proxy:65536", "http://proxy:80/path",
		"http://proxy:80?", "http://proxy:80#fragment", "http://user@proxy:80", "http://user:p%0Ass@proxy:80",
		"socks5h://user:" + strings.Repeat("x", 256) + "@proxy:1080",
	} {
		if _, err := parseAnswerProxy(raw); err == nil || strings.Contains(err.Error(), raw) {
			t.Errorf("invalid proxy accepted or disclosed: %v", err)
		}
	}
	cfg := answerSettings{Mode: "local", Endpoint: "http://127.0.0.1:11434/v1/chat/completions", Model: "reader", TimeoutSeconds: 5, Proxy: "http://proxy:8080"}
	if _, err := cfg.build(""); err == nil {
		t.Fatal("local model accepted a proxy")
	}
}

func TestAnswerHTTPProxyLifecycle(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Runbook"), "Deploy at noon.")
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "http://model.invalid/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+externalToken ||
			r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("proxy-user:proxy-pass")) {
			t.Error("incorrect HTTP proxy destination or authorization")
		}
		calls.Add(1)
		externalReply(w)
	}))
	defer proxy.Close()
	var view answerSettingsView
	f.request(f.admin, "GET", answerSettingsAPI, 200, nil, &view)
	in := map[string]any{"mode": "external", "endpoint": "http://model.invalid", "model": "reader", "timeoutSeconds": 3,
		"secret": externalToken, "password": "admin secret", "revision": view.Revision, "proxy": "http://proxy-user:proxy-pass@" + proxy.Listener.Addr().String()}
	raw := f.request(f.admin, "PUT", answerSettingsAPI, 200, in, &view)
	if strings.Contains(string(raw), "proxy-user") || strings.Contains(string(raw), "proxy-pass") || !view.HasProxyAuth || view.Proxy != proxy.URL {
		t.Fatal("proxy credentials disclosed or address missing")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	in["revision"], in["proxy"] = view.Revision, view.Proxy
	delete(in, "secret")
	var probe answerProbe
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, &probe)
	if !probe.Active {
		t.Fatal("saved proxy or credentials lost on restart")
	}
	policy := func(id int) externalPreview {
		var p externalPreview
		raw := f.request(f.admin, "GET", fmt.Sprintf("%s?space=%d", externalURL, id), 200, nil, &p)
		if strings.Contains(string(raw), "proxy") || strings.Contains(string(raw), proxy.Listener.Addr().String()) {
			t.Fatal("proxy exposed in model disclosure")
		}
		return p
	}
	for _, id := range []int{0, 1} {
		f.request(f.admin, "PUT", externalURL, 200, map[string]any{"space": id, "revision": policy(id).Revision, "allowed": true}, nil)
	}
	var out answerOutput
	f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": policy(1).Disclosure}, &out)
	if out.Status != "answer" || calls.Load() != 3 {
		t.Fatalf("proxied answer: %s, calls %d", out.Status, calls.Load())
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("credentials forwarded to a different proxy")
		}
		externalReply(w)
	}))
	defer other.Close()
	in["proxy"] = other.URL
	f.request(f.admin, "POST", answerSettingsAPI+"/models", 400, in, nil)
	in["secret"] = externalToken
	f.request(f.admin, "POST", answerSettingsAPI+"/test", 200, in, &probe)
	if probe.Active || !policy(1).SpaceAllowed {
		t.Fatal("a draft proxy was treated as the active configuration")
	}
	f.request(f.admin, "PUT", answerSettingsAPI, 200, in, nil)
	if policy(0).WorkspaceAllowed || policy(1).SpaceAllowed {
		t.Fatal("proxy change retained sharing approvals")
	}
}

func TestAnswerProxyNoDirectFallback(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("contacted model directly")
	}))
	defer target.Close()
	offline := httptest.NewServer(http.NotFoundHandler())
	offline.Close()
	for _, scheme := range []string{"http", "socks5h"} {
		cfg := answerSettings{Mode: "external", Endpoint: target.URL + "/v1/chat/completions", Model: "reader", TimeoutSeconds: 2, Proxy: scheme + "://" + offline.Listener.Addr().String()}
		model, err := cfg.build("")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testAnswerModel(httptest.NewRequest("POST", "/", nil), model, "zh-CN"); err == nil || !strings.Contains(err.Error(), "代理") {
			t.Fatal("offline proxy did not return a proxy diagnostic")
		}
	}
}

func TestAnswerProxyEnvironment(t *testing.T) {
	t.Setenv("ANSWER_URL", "https://example.com/v1/chat/completions")
	t.Setenv("ANSWER_SECRET", externalToken)
	cfg := ExternalAnswersConfig{Key: "reader", Model: "reader", Name: "Test", Host: "example.com",
		URLEnv: "ANSWER_URL", SecretEnv: "ANSWER_SECRET", ProxyEnv: "ANSWER_PROXY"}
	for _, raw := range []string{"", "socks5://example.com:1080", "http://password@proxy:8080"} {
		t.Setenv("ANSWER_PROXY", raw)
		if _, err := configureAnswers(Options{ExternalAnswers: &cfg}); err == nil || strings.Contains(err.Error(), "password") {
			t.Fatal("invalid proxy environment value accepted or disclosed")
		}
	}
	t.Setenv("ANSWER_PROXY", "http://127.0.0.1:8080")
	first, err := configureAnswers(Options{ExternalAnswers: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANSWER_PROXY", "socks5h://127.0.0.1:1080")
	next, err := configureAnswers(Options{ExternalAnswers: &cfg})
	if err != nil || first.identity() == next.identity() {
		t.Fatal("proxy replacement did not invalidate the old approvals")
	}
}

// Terminate each tunnel locally with a certificate for example.com. SOCKS
// must receive the hostname, whereas the pinned CONNECT must receive the IP.
func TestAnswerProxyHTTPS(t *testing.T) {
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	defer cert.Close()
	for _, scheme := range []string{"http", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			proxy, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer proxy.Close()
			t.Setenv("ANSWER_URL", "https://example.com/v1/chat/completions")
			t.Setenv("ANSWER_SECRET", externalToken)
			t.Setenv("ANSWER_PROXY", scheme+"://alice:pass@"+proxy.Addr().String())
			cfg := ExternalAnswersConfig{Key: "reader", Model: "reader", Name: "Test", Host: "example.com",
				URLEnv: "ANSWER_URL", SecretEnv: "ANSWER_SECRET", ProxyEnv: "ANSWER_PROXY", TimeoutSeconds: 3}
			if scheme == "http" {
				cfg.PrivateIP = "127.0.0.1"
			}
			model, err := configureAnswers(Options{ExternalAnswers: &cfg})
			if err != nil {
				t.Fatal(err)
			}
			tr := model.client.Transport.(*http.Transport)
			if tr.TLSClientConfig == nil {
				tr.TLSClientConfig = &tls.Config{}
			}
			tr.TLSClientConfig.RootCAs = cert.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
			done := make(chan error, 1)
			go func() {
				_, err := testAnswerModel(httptest.NewRequest("POST", "/", nil), model, "zh-CN")
				done <- err
			}()
			deadline := time.Now().Add(4 * time.Second)
			proxy.SetDeadline(deadline)
			conn, err := proxy.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(deadline)
			if scheme == "http" {
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil || req.Method != "CONNECT" || req.Host != "127.0.0.1:443" || req.Header.Get("Authorization") != "" ||
					req.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("alice:pass")) {
					t.Fatalf("unexpected CONNECT request: %v", err)
				}
				fmt.Fprint(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
			} else {
				expect := func(want string) {
					t.Helper()
					buf := make([]byte, len(want))
					if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != want {
						t.Fatalf("unexpected SOCKS5h handshake: %v", err)
					}
				}
				expect("\x05\x02\x00\x02")
				conn.Write([]byte{5, 2})
				expect("\x01\x05alice\x04pass")
				conn.Write([]byte{1, 0})
				expect("\x05\x01\x00\x03\x0bexample.com\x01\xbb")
				conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
			}
			tunnel := tls.Server(conn, cert.TLS)
			req, err := http.ReadRequest(bufio.NewReader(tunnel))
			if err != nil || req.Host != "example.com" || tunnel.ConnectionState().ServerName != "example.com" ||
				req.RequestURI != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer "+externalToken ||
				req.Header.Get("Proxy-Authorization") != "" {
				t.Fatalf("unexpected tunneled request: %v", err)
			}
			io.Copy(io.Discard, req.Body)
			req.Body.Close()
			reply := httptest.NewRecorder()
			externalReply(reply)
			if err := reply.Result().Write(tunnel); err != nil {
				t.Fatal(err)
			}
			tunnel.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
