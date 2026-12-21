package knovia

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const groupAdmin = "/api/admin/group-hooks"
const groupSpace = "/api/spaces/1/group-hooks"

func TestGroupHooksOptIn(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	for _, path := range []string{groupAdmin, groupSpace} {
		var result struct{ Connections []any }
		f.request(f.admin, "GET", path, 200, nil, &result)
		if result.Connections == nil || len(result.Connections) != 0 {
			t.Fatal("unexpected connections", result)
		}
		f.request(f.admin, "POST", path+"/missing", 404, map[string]any{"action": "test", "revision": 1}, nil)
		status := 403
		if path == groupSpace {
			status = 404
		}
		f.request(f.member, "GET", path, status, nil, nil)
		f.request(f.member, "POST", path+"/missing", status, map[string]any{"action": "test", "revision": 1}, nil)
	}
	f.request(f.admin, "POST", groupAdmin+"/missing", 400, map[string]string{"action": "test", "url": "https://example.test"}, nil)
}

func TestGroupWebhookPurposeIsolation(t *testing.T) {
	const addr = "https://bot.example.test/hooks/not-a-real-key"
	t.Setenv("URL_G", addr)
	t.Setenv("URL_D", addr)
	t.Setenv("URL_COPY", addr)
	t.Setenv("KEY_G", "short")
	for _, tc := range []struct{ key, platform, url, secret string }{
		{"dm", "mattermost", "https://bot.example.test/hooks/different-key", ""},
		{"ops", "mattermost", "https://bot.example.test/another/hooks/not-a-real-key", ""},
		{"ops", "generic", addr, "KEY_G"},
		{"ops", "mattermost", "https://bot.example.test/hooks/different-key", "KEY_G"},
		{"ops", "feishu", "https://bot.example.test/hooks/different-key", ""},
		{"ops", "generic", "https://bot.example.test/events", "KEY_G"},
		{"ops", "generic", "https://bot.example.test/events", "URL_D"},
		{"ops", "generic", "https://bot.example.test/events", "URL_COPY"},
		{"ops", "feishu", "https://bot.example.test/open-apis/bot/v2/hook/group-key", "URL_D"},
		{"ops", "feishu", "https://bot.example.test/open-apis/bot/v2/hook/group-key", "URL_COPY"},
		{"ops", "generic", "https://bot.example.test/events", ""},
		{"ops", "dm", "https://bot.example.test/events", ""},
		{"ops", "mattermost", "https://elsewhere.example.test/hooks/different-key", ""},
	} {
		t.Setenv("URL_G", tc.url)
		var opts Options
		raw, _ := json.Marshal(map[string]any{
			"GroupWebhooks":      []map[string]string{{"key": tc.key, "name": "Ops", "platform": tc.platform, "url_env": "URL_G", "host": "bot.example.test", "secret_env": tc.secret}},
			"MattermostWebhooks": []MattermostWebhook{{Key: "dm", Name: "DM", URLEnv: "URL_D", Host: "bot.example.test"}},
		})
		if err := json.Unmarshal(raw, &opts); err != nil {
			t.Fatal(err)
		}
		app, err := OpenWithOptions(filepath.Join(t.TempDir(), "workspace.db"), nil, opts)
		if app != nil {
			app.Close()
		}
		if !errors.Is(err, invalidWebhook) {
			t.Errorf("accepted ambiguous or invalid %s hook or returned sensitive details", tc.platform)
		}
	}
}

func TestGroupWebhookSharedMattermostDelivery(t *testing.T) {
	f := groupSetup(t)
	f.options.MattermostWebhooks = []MattermostWebhook{{Key: "inbox", Name: "Inbox", URLEnv: "GROUP_URL_chat",
		Host: strings.TrimPrefix(f.endpoint.URL, "https://"), PrivateIP: "127.0.0.1"}}
	f.setupHooks()
	dm := f.app.directHook("inbox")
	dm.client.Transport = f.endpoint.Client().Transport
	if result := dm.sendDM(t.Context(), "alex", "direct"); result.status != "sent" {
		t.Fatal(result)
	}
	private := f.take()
	f.approve("chat")
	if result := f.app.groupHook("chat").send(t.Context(), groupEvent{ID: "example", Kind: "published"}, "en", "", ""); result.status != "sent" {
		t.Fatal(result)
	}
	channel := f.take()
	if private.path != channel.path || !strings.Contains(private.body, `"channel":"@alex"`) || strings.Contains(channel.body, `"channel"`) || strings.Contains(channel.body, "direct") {
		t.Fatal("received unexpected channel or private message")
	}
}

func TestGroupHooksManagerExportGuard(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.addTestMember("manager@example.test", "Manager", "manager secret")
	f.addSpaceMember(1, 2)
	f.exec("INSERT INTO space_administrators(space_id,user_id) VALUES(1,2)")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "manager@example.test", "password": "manager secret"}, nil)
	c := f.entry(groupSpace, "alpha")
	path := fmt.Sprintf("%s/alpha?revision=%d", groupSpace, c.Revision)
	f.request(f.member, "HEAD", path, 200, nil, nil)
	f.request(f.member, "HEAD", groupAdmin+"/alpha?revision=1", 403, nil, nil)
	f.request(f.member, "HEAD", groupSpace+"/alpha?revision=1", 409, nil, nil)
	change := groupSubscription("en")
	change["authorizer"] = 2
	change["revision"] = c.Revision
	f.request(f.member, "POST", groupSpace+"/alpha", 200, change, nil)
	f.request(f.member, "HEAD", path, 409, nil, nil)
	f.page(1, 0, "Secret")
	f.exec("DELETE FROM space_administrators WHERE user_id=2")
	f.request(f.member, "HEAD", path, 404, nil, nil)
	f.count("group_outbox", 0)
}

func TestGroupHooksBoundedPicker(t *testing.T) {
	f := groupSetup(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.exec(`WITH RECURSIVE nums(n) AS (SELECT 2 UNION ALL SELECT n+1 FROM nums WHERE n<1200)
 INSERT INTO spaces(id,name) SELECT n,printf('Workspace %04d',n) FROM nums;
 WITH RECURSIVE nums(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM nums WHERE n<1200)
 INSERT INTO pages(id,title,space_id) SELECT n,printf('Manual %04d',n),1 FROM nums;
 INSERT INTO pages(id,title,space_id) VALUES(1250,'Other Manual',2);
 UPDATE pages SET deleted=1 WHERE id=1198;`)
	f.request(f.admin, "GET", groupSpace+"?picker=1", 404, nil, nil)
	f.subscribe("alpha", "en", 1150)
	f.subscribe("sync", "en", 1180)
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1, 1170}, "kinds": []string{"published", "comment", "review", "version"}})
	// Revisions can contain the digits of an ID outside the first page.
	f.exec("UPDATE group_hooks SET revision=211903 WHERE key='alpha'")
	f.exec("UPDATE group_subscriptions SET revision=311904 WHERE key='alpha'")
	type row struct {
		ID          int64
		Name, Title string
	}
	type listing struct {
		Pages, Spaces, Rows []row
		Next                int64
		Connections         []struct {
			Key           string
			Roots, Spaces []int64
		}
	}
	outside := func(r row) bool { return r.ID == 1190 }
	for _, path := range []string{groupAdmin, groupSpace} {
		var data listing
		body := string(f.request(f.admin, "GET", path, 200, nil, &data))
		if len(data.Pages)+len(data.Spaces) != 50 || data.Next != 50 ||
			slices.ContainsFunc(data.Pages, outside) || slices.ContainsFunc(data.Spaces, outside) {
			t.Fatalf("directory not bounded (%d pages %d spaces)", len(data.Pages), len(data.Spaces))
		}
		if path == groupSpace && (!strings.Contains(body, "Manual 1150") || !strings.Contains(body, "Manual 1180")) {
			t.Fatal("missing subscribed root labels")
		}
		if path == groupAdmin && !slices.Contains(data.Connections[0].Spaces, int64(1170)) {
			t.Fatal("dropped selected space")
		}
		memberStatus := 404
		if path == groupAdmin {
			memberStatus = 403
		}
		f.request(f.member, "GET", path+"?picker=1&query=1190", memberStatus, nil, nil)
		f.request(browser(t), "GET", path+"?picker=1&query=1190", 401, nil, nil)
		f.request(f.admin, "GET", path+"?picker=1&after=invalid", 400, nil, nil)
		var first, second, byID listing
		f.request(f.admin, "GET", path+"?picker=1&query=11", 200, nil, &first)
		if first.Next == 0 || len(first.Rows) != 50 {
			t.Fatal("missing page cursor", len(first.Rows), first.Next)
		}
		f.request(f.admin, "GET", fmt.Sprintf("%s?picker=1&query=11&after=%d", path, first.Next), 200, nil, &second)
		if len(second.Rows) == 0 || second.Rows[0].ID <= first.Next {
			t.Fatal("cursor repeated or skipped results")
		}
		f.request(f.admin, "GET", path+"?picker=1&query=%231190", 200, nil, &byID)
		if len(byID.Rows) != 1 || byID.Rows[0].ID != 1190 || byID.Next != 0 {
			t.Fatal("cannot search exact ID")
		}
	}
	for _, q := range []string{"other", "1198"} {
		var data listing
		f.request(f.admin, "GET", groupSpace+"?picker=1&query="+q, 200, nil, &data)
		if len(data.Rows) != 0 {
			t.Fatal("leaked other space or trash")
		}
	}
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "delete"})
	f.post(groupAdmin, "sync", 200, map[string]any{"action": "delete"})
	f.request(f.admin, "GET", groupSpace+"?picker=1", 404, nil, nil)
}

func TestGroupHooksInvalidPersonalConfigPreservesSubscriptions(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "Delivered")
	if err := f.app.deliverGroup(t.Context(), "alpha"); err != nil {
		t.Fatal(err)
	}
	f.take()
	f.page(1, 0, "Queued")
	f.exec("UPDATE group_outbox SET due=unixepoch()+3600")
	check := func() {
		t.Helper()
		f.count("group_subscriptions WHERE key='alpha' AND enabled", 1)
		f.count("group_outbox WHERE key='alpha'", 1)
		f.count("group_delivery_log WHERE key='alpha' AND kind='published' AND status='sent'", 1)
	}
	check()
	path := f.app.database
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	// Omitting alpha would normally delete it. An invalid private hook must
	// roll back the entire change so the old configuration remains usable.
	bad := Options{MattermostWebhooks: []MattermostWebhook{{Key: "dm", Name: "DM", Host: "chat.example.test", URLEnv: "KNOVIA_INVALID_DM"}}}
	t.Setenv("KNOVIA_INVALID_DM", "invalid")
	app, err := OpenWithOptions(path, nil, bad)
	if app != nil {
		app.Close()
	}
	if !errors.Is(err, invalidWebhook) {
		t.Fatalf("expected invalid webhook, got %v", err)
	}
	app, err = OpenWithOptions(path, nil, f.options)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	check()
}
