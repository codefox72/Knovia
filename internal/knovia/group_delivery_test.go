package knovia

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const groupSecret = "abcdefghijklmnopqrstuvwxyz0123456789"

type groupRequest struct {
	body   string
	path   string
	header http.Header
}
type groupFixture struct {
	*mmFixture
	options  Options
	sent     chan groupRequest
	status   atomic.Int32
	business atomic.Value
	block    atomic.Pointer[chan struct{}]
}

func groupSetup(t *testing.T) *groupFixture {
	f := &groupFixture{mmFixture: &mmFixture{fixture: setupFixture(t)}, sent: make(chan groupRequest, 20)}
	f.endpoint = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || len(b) > 20000 || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid POST")
		}
		f.sent <- groupRequest{string(b), r.URL.Path, r.Header}
		if ch := f.block.Load(); ch != nil && strings.HasSuffix(r.URL.Path, "alpha") {
			<-*ch
			if f.status.Load() == 0 {
				w.WriteHeader(403)
				return
			}
		}
		w.Header().Set("Retry-After", "250")
		if code := f.status.Load(); code != 0 {
			w.Header().Set("Location", "/unexpected")
			w.WriteHeader(int(code))
			w.Write([]byte("secret diagnostic"))
			return
		}
		if body, ok := f.business.Load().(string); ok && body != "" {
			w.Write([]byte(body))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/hooks/") {
			w.Write([]byte("ok"))
			return
		}
		w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(f.endpoint.Close)
	t.Setenv("GROUP_KEY", groupSecret)
	for _, row := range [][]string{
		{"alpha", "feishu", "/open-apis/bot/v2/hook/private-alpha", "GROUP_KEY"},
		{"beta", "feishu", "/open-apis/bot/v2/hook/private-beta", ""},
		{"chat", "mattermost", "/hooks/private-group", ""},
		{"sync", "generic", "/events", "GROUP_KEY"},
	} {
		env := "GROUP_URL_" + row[0]
		t.Setenv(env, f.endpoint.URL+row[2])
		f.options.GroupWebhooks = append(f.options.GroupWebhooks, GroupWebhook{Key: row[0], Name: "Group " + row[0], Platform: row[1], Host: strings.TrimPrefix(f.endpoint.URL, "https://"), PrivateIP: "127.0.0.1", URLEnv: env, SecretEnv: row[3]})
	}
	f.setupHooks()
	f.exec("UPDATE smtp_settings SET base_url='https://site.test'")
	return f
}
func (f *groupFixture) setupHooks() {
	f.t.Helper()
	if err := f.app.configureWebhooks(f.options); err != nil {
		f.t.Fatal(err)
	}
	for _, h := range f.app.groupHooks {
		h.client.Transport.(*http.Transport).TLSClientConfig = f.endpoint.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	}
}

type groupEntry struct {
	Key, Name, Result string
	Revision          int64
	Enabled, Tested   bool
	Pending, Failed   int
}

func (f *groupFixture) entry(path, key string) groupEntry {
	f.t.Helper()
	var data struct{ Connections []groupEntry }
	raw := string(f.request(f.admin, "GET", path, 200, nil, &data))
	for _, part := range []string{"private", "127.0", "secret diagnostic", groupSecret, "GROUP_URL"} {
		if strings.Contains(raw, part) {
			f.t.Fatal("leaked secret in settings")
		}
	}
	for _, c := range data.Connections {
		if c.Key == key {
			return c
		}
	}
	return groupEntry{}
}
func (f *groupFixture) post(path, key string, status int, body map[string]any) {
	f.t.Helper()
	body["revision"] = f.entry(path, key).Revision
	f.request(f.admin, "POST", path+"/"+key, status, body, nil)
}
func (f *groupFixture) take() groupRequest {
	f.t.Helper()
	select {
	case msg := <-f.sent:
		return msg
	default:
		f.t.Fatal("no webhook sent")
		return groupRequest{}
	}
}
func (f *groupFixture) approve(key string) {
	f.t.Helper()
	f.post(groupAdmin, key, 200, map[string]any{"action": "test"})
	msg := f.take()
	if strings.Contains(msg.body, "site.test") || strings.Contains(msg.body, "private") {
		f.t.Fatal("test contained real data")
	}
	c := f.entry(groupAdmin, key)
	if !c.Tested || c.Enabled {
		f.t.Fatal("test did not keep approval opt-in", c)
	}
	f.post(groupAdmin, key, 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1}, "kinds": []string{"published", "review", "comment", "version"}})
}
func groupSubscription(lang string, roots ...int64) map[string]any {
	return map[string]any{"action": "save", "name": "Local", "enabled": true, "authorizer": 1, "roots": roots, "language": lang, "template": "standard", "retries": 3, "kinds": []string{"published", "comment", "review", "version"}}
}
func (f *groupFixture) subscribe(key, lang string, roots ...int64) {
	f.t.Helper()
	f.approve(key)
	f.post(groupSpace, key, 200, groupSubscription(lang, roots...))
}

func TestGroupHooksApproval(t *testing.T) {
	f := groupSetup(t)
	if f.entry(groupSpace, "alpha").Key != "" {
		t.Fatal("unapproved endpoint listed")
	}
	f.post(groupSpace, "alpha", 404, groupSubscription("en"))
	f.post(groupAdmin, "alpha", 409, map[string]any{"action": "save", "enabled": true, "spaces": []int{1}, "kinds": []string{"published"}})
	f.approve("alpha")
	if c := f.entry(groupSpace, "alpha"); c.Enabled || c.Revision == 0 {
		t.Fatal("subscription should start disabled", c)
	}
	for k, v := range map[string]any{"kinds": []string{"mention"}, "roots": []int{999}, "authorizer": 999, "language": "ja", "retries": 4, "template": "{title}", "channel": "@alice", "url": "https://unsafe"} {
		bad := groupSubscription("en")
		bad[k] = v
		f.post(groupSpace, "alpha", 400, bad)
	}
	save := groupSubscription("en")
	f.post(groupSpace, "alpha", 200, save)
	f.request(f.admin, "POST", groupSpace+"/alpha", 409, save, nil)
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "pause"})
	if f.entry(groupSpace, "alpha").Enabled {
		t.Fatal("pause ignored")
	}
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "delete"})
	if f.entry(groupSpace, "alpha").Name == "Local" {
		t.Fatal("subscription not deleted")
	}
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "delete"})
	if f.entry(groupSpace, "alpha").Key != "" || f.entry(groupAdmin, "alpha").Tested {
		t.Fatal("approval survived deletion")
	}
	f.count("audit_events WHERE action LIKE 'groupHook.%' AND result='success'", 6)
	f.count("audit_events WHERE action='groupHook.test' AND result='attempted'", 1)
}

func TestGroupHooksAdapters(t *testing.T) {
	f := groupSetup(t)
	f.approve("alpha")
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "test"})
	msg := f.take()
	var fs struct {
		Timestamp, Sign string
		MsgType         string `json:"msg_type"`
		Content         struct{ Text string }
	}
	if json.Unmarshal([]byte(msg.body), &fs) != nil || fs.MsgType != "text" || fs.Content.Text == "" || fs.Timestamp == "" || fs.Sign != base64.StdEncoding.EncodeToString(hmac.New(sha256.New, []byte(fs.Timestamp+"\n"+groupSecret)).Sum(nil)) {
		t.Fatal("missing Feishu text or invalid signature")
	}
	f.post(groupAdmin, "chat", 200, map[string]any{"action": "test"})
	msg = f.take()
	var mm map[string]string
	if json.Unmarshal([]byte(msg.body), &mm) != nil || len(mm) != 1 || mm["text"] == "" {
		t.Fatal("unexpected channel override")
	}
	f.post(groupAdmin, "sync", 200, map[string]any{"action": "test"})
	msg = f.take()
	var payload map[string]any
	if json.Unmarshal([]byte(msg.body), &payload) != nil || len(payload) != 4 || payload["kind"] != "test" || payload["link"] != "" || payload["time"] == nil {
		t.Fatal("bad generic body")
	}
	ts, id := msg.header.Get("X-Knovia-Timestamp"), msg.header.Get("X-Knovia-Event-ID")
	mac := hmac.New(sha256.New, []byte(groupSecret))
	mac.Write([]byte(ts + "." + id + "." + msg.body))
	if ts == "" || id == "" || id != payload["id"] || msg.header.Get("X-Knovia-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Fatal("invalid generic signature")
	}
}

func TestGroupHooksStrictReceivers(t *testing.T) {
	f := groupSetup(t)
	for _, tc := range []struct{ key, body string }{
		{"alpha", `{}`}, {"alpha", `{"code":null}`}, {"alpha", `{"code":"0"}`}, {"alpha", `{"code":123}`}, {"alpha", `{"code":0}` + strings.Repeat(" ", 4100)}, {"chat", "not ok"}, {"chat", "OK"},
	} {
		f.business.Store(tc.body)
		f.post(groupAdmin, tc.key, 502, map[string]any{"action": "test"})
		f.take()
		if f.entry(groupAdmin, tc.key).Tested {
			t.Fatal("invalid acknowledgement")
		}
	}
	f.status.Store(307)
	f.post(groupAdmin, "sync", 502, map[string]any{"action": "test"})
	f.take()
	if len(f.sent) != 0 {
		t.Fatal("followed a redirect")
	}
	f.status.Store(0)
	f.business.Store(`{"code":11232}`)
	f.post(groupAdmin, "beta", 502, map[string]any{"action": "test"})
	f.take()
	f.post(groupAdmin, "beta", 429, map[string]any{"action": "test"})
	if len(f.sent) != 0 {
		t.Fatal("did not respect service limit")
	}
}

func TestGroupHooksExportAndRejection(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "Secret")
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "test"})
	f.take()
	var rows []map[string]any
	c := f.entry(groupSpace, "alpha")
	f.request(f.admin, "POST", groupSpace+"/alpha", 200, map[string]any{"action": "export", "revision": c.Revision}, &rows)
	if len(rows) != 1 || len(rows[0]) != 6 || rows[0]["kind"] != "test" || rows[0]["status"] != "sent" {
		t.Fatal("unsafe export", rows)
	}
	f.count("audit_events WHERE action='groupHook.export' AND space_id=1", 1)
	f.status.Store(403)
	f.post(groupSpace, "alpha", 502, map[string]any{"action": "test"})
	f.take()
	if f.entry(groupSpace, "alpha").Enabled {
		t.Fatal("rejected test did not pause delivery")
	}
	f.count("group_outbox", 0)
	f.request(f.admin, "POST", groupSpace+"/alpha", 409, map[string]any{"action": "export", "revision": c.Revision}, nil)
	f.post(groupAdmin, "alpha", 502, map[string]any{"action": "test"})
	f.take()
	if c := f.entry(groupAdmin, "alpha"); c.Tested || c.Enabled {
		t.Fatal("rejected workspace test left approval live")
	}
}
