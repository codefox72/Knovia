package knovia

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

const slackChannelTestURL = "https://hooks.slack.com/services/T00000000/B00000000/abcdefg9876543210secret"
const rocketTestURL = "https://team.example.test/chat/hooks/abcde12345/test-rocket-token"
const slackBotTestValue = "xoxb-1234567890-9876543210-testOnlyValue"

type chatReceiver func(*http.Request) (*http.Response, error)

func (f chatReceiver) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func chatResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func TestChatWebhookGroups(t *testing.T) {
	for _, tc := range []struct{ platform, host, url, ok, bad string }{
		{"slack", "hooks.slack.com", slackChannelTestURL, "ok", `{"ok":true}`},
		{"rocketchat", "team.example.test", rocketTestURL, `{"success":true}`, `{"success":false}`},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			cfg := GroupWebhook{Platform: tc.platform, Host: tc.host}
			h, err := buildGroupHook(cfg, tc.url, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = buildGroupHook(cfg, tc.url, "not-needed"); err == nil {
				t.Fatal("accepted extra signing credential")
			}
			if _, err = buildGroupHook(GroupWebhook{Platform: "generic", Host: tc.host}, tc.url, groupSecret); err == nil {
				t.Fatal("accepted platform hook as generic")
			}
			for _, tc2 := range []struct{ payload, want string }{{tc.ok, "sent"}, {tc.bad, "connection"}} {
				h.client.Transport = chatReceiver(func(r *http.Request) (*http.Response, error) {
					var message map[string]any
					if r.Method != "POST" || r.URL.String() != tc.url || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&message) != nil || message["text"] == nil || message["channel"] != nil {
						t.Fatal("unexpected group payload")
					}
					return chatResponse(tc2.payload), nil
				})
				if result := h.send(t.Context(), groupEvent{ID: "event", Kind: "test"}, "en", "", ""); result.status != tc2.want {
					t.Fatal(result)
				}
			}
		})
	}
}

func TestChatWebhookPrivate(t *testing.T) {
	for _, tc := range []struct{ platform, url, secret, user, want, reply string }{
		{"slack", "", slackBotTestValue, "U0USER123", "https://slack.com/api/chat.postMessage", `{"ok":true,"channel":"D1234567"}`},
		{"rocketchat", rocketTestURL, "", "@user.one", rocketTestURL, `{"success":true}`},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			f := &mmFixture{fixture: setupFixture(t)}
			in := map[string]string{"action": "create", "kind": "direct", "name": "Private", "key": "hq", "platform": tc.platform, "url": tc.url, "secret": tc.secret, "password": "admin secret"}
			f.request(f.admin, "PUT", connectionAPI, 200, in, nil)
			f.app.Close()
			f.start()
			var list struct{ Connections []struct{ Platform string } }
			raw := f.request(f.admin, "GET", mmAdminPath, 200, nil, &list)
			if len(list.Connections) != 1 || list.Connections[0].Platform != tc.platform || strings.Contains(string(raw), slackBotTestValue) || strings.Contains(string(raw), "test-rocket-token") {
				t.Fatal("invalid platform or credential disclosure")
			}
			sent := make(chan string, 4)
			h := f.app.directHook("hq")
			h.delivery.Lock()
			h.client.Transport = chatReceiver(func(r *http.Request) (*http.Response, error) {
				var msg map[string]any
				auth := ""
				if tc.platform == "slack" {
					auth = "Bearer " + tc.secret
				}
				if r.URL.String() != tc.want || r.Header.Get("Authorization") != auth || json.NewDecoder(r.Body).Decode(&msg) != nil || msg["channel"] != tc.user {
					t.Error("misdirected private message")
				}
				sent <- msg["text"].(string)
				return chatResponse(tc.reply), nil
			})
			h.delivery.Unlock()
			receive := func() string {
				t.Helper()
				select {
				case text := <-sent:
					return text
				case <-time.After(3 * time.Second):
					t.Fatal("missing direct message")
					return ""
				}
			}
			for _, path := range []string{mmAdminPath + "/hq", mmMemberPath} {
				check := map[string]any{"key": "hq", "action": "test", "username": "#general", "revision": f.revision()}
				f.request(f.admin, "POST", path, 400, check, nil)
				check["username"] = tc.user
				f.request(f.admin, "POST", path, 200, check, nil)
				check["code"] = regexp.MustCompile("[0-9]{6}").FindString(receive())
				check["action"] = "verify"
				f.request(f.admin, "POST", path, 200, check, nil)
				if path != mmMemberPath {
					approval := f.mmApproval()
					delete(approval, "groups")
					f.request(f.admin, "POST", path, 200, approval, nil)
				} else {
					f.request(f.admin, "POST", path, 200, map[string]any{"key": "hq", "username": tc.user, "action": "save", "enabled": true, "kinds": []string{"personalQuota"}}, nil)
				}
			}
			f.notify(1)
			if text := receive(); text == "" || strings.Contains(text, "secret") {
				t.Fatal("bad DM")
			}
		})
	}
}

func TestChatWebhookInvalidDestination(t *testing.T) {
	f := setupFixture(t)
	in := map[string]string{"action": "create", "name": "Bad", "key": "hq", "password": "admin secret"}
	for _, tc := range [][]string{
		{"group", "slack", "https://other.example.test/services/T00000000/B00000000/sensitive", ""},
		{"group", "slack", rocketTestURL, ""},
		{"direct", "slack", slackChannelTestURL, slackBotTestValue},
		{"direct", "slack", "https://other.example.test/events", slackBotTestValue},
		{"direct", "slack", "", "not-a-bot-token"},
		{"direct", "rocketchat", "https://chat.example.test/hooks/not-rocket", ""},
		{"group", "rocketchat", "https://127.0.0.1/hooks/abcdefg123/test-rocket-token", ""},
	} {
		in["kind"], in["platform"], in["url"], in["secret"] = tc[0], tc[1], tc[2], tc[3]
		f.request(f.admin, "PUT", connectionAPI, 400, in, nil)
	}
}

func TestChatWebhookSlackResults(t *testing.T) {
	for _, test := range []struct{ body, status string }{
		{`{"ok":true,"channel":"C0000001"}`, "connection"},
		{`{"ok":false,"error":"invalid_auth"}`, "connection"},
		{`{"ok":false,"error":"channel_not_found"}`, "recipient"},
		{`{"ok":false,"error":"ratelimited"}`, "retry"},
		{"ok", "connection"},
	} {
		result := slackDMResult([]byte(test.body), "14")
		if result.status != test.status || test.status == "retry" && (!result.limited || result.after != 14) {
			t.Fatal(result)
		}
	}
}
