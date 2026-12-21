package knovia

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

const mmAdminPath = "/api/admin/mattermost"
const mmMemberPath = "/api/account/mattermost"

func TestMattermostDefaults(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("user@example.test", "Member", "private secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "user@example.test", "password": "private secret"}, nil)
	f.request(f.member, "GET", mmAdminPath, 403, nil, nil)
	f.request(f.member, "POST", mmAdminPath+"/hq", 403, map[string]string{"action": "test"}, nil)
	for _, c := range []*http.Client{f.admin, f.member} {
		var result struct {
			Connections       []any
			Enabled, Verified bool
		}
		f.request(c, "GET", mmMemberPath, 200, nil, &result)
		if result.Connections == nil || len(result.Connections) != 0 || result.Enabled || result.Verified {
			t.Fatal("unconfigured forwarding", result)
		}
		f.request(c, "POST", mmMemberPath, 404, map[string]string{"action": "test", "key": "hq", "username": "@alice"}, nil)
	}
}

type mmFixture struct {
	*fixture
	configs  []MattermostWebhook
	hqPath   string
	endpoint *httptest.Server
	messages chan map[string]string
	response atomic.Int32
}

func mmSetup(t *testing.T) *mmFixture {
	f := &mmFixture{fixture: setupLanguageFixture(t, "en"), messages: make(chan map[string]string, 32), hqPath: "/hooks/privatehq"}
	f.addTestMember("user@example.test", "Member", "private secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "user@example.test", "password": "private secret"}, nil)
	f.allowDefaultPages(2, "view")
	f.endpoint = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got map[string]string
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&got) != nil || len(got) != 2 || !strings.HasPrefix(got["channel"], "@") {
			t.Error("unsafe request")
		}
		got["path"] = r.URL.Path
		f.messages <- got
		switch code := int(f.response.Load()); code {
		case 0:
			w.Write([]byte("ok"))
		case 200:
			w.Write([]byte("error"))
		case 307:
			http.Redirect(w, r, "/credentials", 307)
		default:
			w.Header().Set("Retry-After", "250")
			w.WriteHeader(code)
			w.Write([]byte("private diagnostic"))
		}
	}))
	t.Cleanup(f.endpoint.Close)
	for _, key := range []string{"hq", "branch"} {
		env := "KNOVIA_MM_" + strings.ToUpper(key)
		t.Setenv(env, f.endpoint.URL+"/hooks/private"+key)
		f.configs = append(f.configs, MattermostWebhook{Key: key, Name: "Test " + key, Host: strings.TrimPrefix(f.endpoint.URL, "https://"), PrivateIP: "127.0.0.1", URLEnv: env})
	}
	f.configure()
	return f
}
func (f *mmFixture) configure() {
	f.t.Helper()
	if err := f.app.configureWebhooks(Options{MattermostWebhooks: f.configs}); err != nil {
		f.t.Fatal(err)
	}
	for _, h := range f.app.mattermost {
		h.client.Transport.(*http.Transport).TLSClientConfig = f.endpoint.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	}
}
func (f *mmFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.app.db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}
func (f *mmFixture) count(q string, want int) {
	f.t.Helper()
	var got int
	if err := f.app.db.QueryRow("SELECT count(*) FROM " + q).Scan(&got); err != nil || got != want {
		f.t.Fatalf("count %s = %d want %d (%v)", q, got, want, err)
	}
}
func (f *mmFixture) message(channel string) string {
	f.t.Helper()
	select {
	case d := <-f.messages:
		if d["channel"] != channel || d["path"] != f.hqPath {
			f.t.Fatal("misdirected DM")
		}
		return d["text"]
	default:
		f.t.Fatal("missing DM")
		return ""
	}
}
func (f *mmFixture) revision() int64 {
	f.t.Helper()
	var data struct{ Connections []mmSettings }
	f.request(f.admin, "GET", mmAdminPath, 200, nil, &data)
	for _, c := range data.Connections {
		if c.Key == "hq" && c.Revision > 0 && c.Revision < 1<<53 {
			return c.Revision
		}
	}
	f.t.Fatal("missing or unsafe hq revision")
	return 0
}
func (f *mmFixture) test(c *http.Client, path, username string) string {
	f.t.Helper()
	b := map[string]any{"action": "test", "username": username, "key": "hq"}
	if path != mmMemberPath {
		b["revision"] = f.revision()
	}
	data := f.request(c, "POST", path, 200, b, nil)
	text := f.message(strings.ToLower(username))
	code := regexp.MustCompile(`[0-9]{6}`).FindString(text)
	if code == "" || strings.Contains(string(data), code) || strings.Contains(text, "https://") {
		f.t.Fatal("unsafe code or missing challenge")
	}
	return code
}
func (f *mmFixture) verify(c *http.Client, path, username string) {
	f.t.Helper()
	code := f.test(c, path, username)
	b := map[string]any{"action": "verify", "code": code, "key": "hq"}
	if path != mmMemberPath {
		b["revision"] = f.revision()
	}
	f.request(c, "POST", path, 200, b, nil)
	f.request(c, "POST", path, 400, b, nil)
}
func (f *mmFixture) authorize() {
	f.t.Helper()
	f.verify(f.admin, mmAdminPath+"/hq", "@admin.test")
	f.exec("INSERT INTO groups(id,name) VALUES(1,'engineering'); INSERT INTO group_users VALUES(1,2)")
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, f.mmApproval(), nil)
}
func (f *mmFixture) mmApproval() map[string]any {
	return map[string]any{"action": "save", "revision": f.revision(), "enabled": true, "members": []int{1}, "groups": []int{1}, "spaces": []int{1}, "personal": true, "kinds": []string{"mention", "commentReply", "pageWatch", "personalQuota", "commentResolved", "spaceMember", "reviewRequest"}}
}
func (f *mmFixture) enable(c *http.Client, username string) {
	f.t.Helper()
	f.verify(c, mmMemberPath, username)
	f.request(c, "POST", mmMemberPath, 200, map[string]any{"action": "save", "enabled": true, "key": "hq", "kinds": []string{"mention", "commentReply", "pageWatch", "personalQuota"}}, nil)
}

func TestMattermostChallengeScope(t *testing.T) {
	f := mmSetup(t)
	f.request(f.admin, "POST", mmAdminPath+"/hq", 409, f.mmApproval(), nil)
	f.request(f.member, "POST", mmMemberPath, 404, map[string]string{"key": "hq", "action": "test", "username": "@alice"}, nil)
	f.authorize()
	var list struct {
		Connections []struct {
			Key   string
			Kinds []string
		}
	}
	raw := string(f.request(f.member, "GET", mmMemberPath, 200, nil, &list))
	if len(list.Connections) != 1 || list.Connections[0].Key != "hq" || len(list.Connections[0].Kinds) != 7 || strings.Contains(raw, "private") || strings.Contains(raw, "127.0") || strings.Contains(raw, "branch") {
		t.Fatal("unexpected member choices", raw)
	}
	for _, v := range []string{"@here", "@ALL", "@channel", "@engineering", "@team", "@group", "@alice,alice", "@alice @bob", "@alice\n@here", "https://private", "#general", "@@alice", ""} {
		f.request(f.member, "POST", mmMemberPath, 400, map[string]string{"action": "test", "key": "hq", "username": v}, nil)
	}
	f.request(f.member, "POST", mmMemberPath, 400, map[string]string{"action": "test", "key": "hq", "username": "@alice", "url": "https://unsafe", "text": "text"}, nil)
	code := f.test(f.member, mmMemberPath, "@ALIce")
	operationEvent(f.fixture, 0, 1, 1, "workspace", "mattermost.test", "success")
	operationEvent(f.fixture, 0, 2, 1, "workspace", "mattermost.test", "success")
	checkAuditRedaction(f.fixture, "@alice", "@ALIce", "privatehq")
	f.request(f.member, "POST", mmMemberPath, 429, map[string]string{"action": "test", "key": "hq", "username": "bob"}, nil)
	f.request(f.admin, "POST", mmMemberPath, 400, map[string]string{"action": "verify", "key": "hq", "code": code}, nil)
	f.request(f.member, "POST", mmMemberPath, 409, map[string]any{"action": "save", "enabled": true, "key": "hq", "kinds": []string{"mention"}}, nil)
	for i := 0; i < 5; i++ {
		f.request(f.member, "POST", mmMemberPath, 400, map[string]string{"action": "verify", "key": "hq", "code": "0000000"}, nil)
	}
	f.request(f.member, "POST", mmMemberPath, 400, map[string]string{"action": "verify", "key": "hq", "code": code}, nil)
	if len(f.messages) != 0 {
		t.Fatal("invalid request sent a DM")
	}
}

func TestMattermostDelivery(t *testing.T) {
	f := mmSetup(t)
	p := f.page(1, 0, "Private title")
	mention := func() { f.exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(2,?,1)", p.ID) }
	mention()
	f.authorize()
	f.enable(f.admin, "@owner")
	f.enable(f.member, "@alice")
	f.count("mattermost_outbox", 0)
	mention()
	f.exec("INSERT INTO activity_alerts(user_id,kind) VALUES(2,'identityLinked'),(2,'signupApproval'),(2,'futureKind'),(2,'personalQuota')")
	f.count("notification_outbox", 0)
	f.count("mattermost_outbox", 2)
	f.deliver()
	if text := f.message("@alice"); text != "You have a new notification." {
		t.Fatal("unexpected DM", text)
	}
	f.exec("UPDATE smtp_settings SET base_url='https://kb.test'; INSERT OR REPLACE INTO account_languages(user_id,language) VALUES(2,'zh-TW')")
	f.deliver()
	if text := f.message("@alice"); text != "你有一則新通知。\nhttps://kb.test/?notifications=1" {
		t.Fatal("wrong language or link", text)
	}
	f.count("notifications WHERE seen=0 AND user_id=2", 2)
	f.count("mattermost_outbox", 0)
}
func (f *mmFixture) deliver() {
	f.t.Helper()
	if err := f.app.deliverNextMattermost(f.t.Context(), "hq"); err != nil {
		f.t.Fatal(err)
	}
}
