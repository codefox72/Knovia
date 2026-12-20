package knovia

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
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
	t.Setenv("KEY_G", "short")
	for _, tc := range []struct{ key, platform, url, secret string }{
		{"dm", "mattermost", "https://bot.example.test/hooks/different-key", ""},
		{"ops", "mattermost", addr, ""},
		{"ops", "generic", addr, "KEY_G"},
		{"ops", "mattermost", "https://bot.example.test/hooks/different-key", "KEY_G"},
		{"ops", "feishu", "https://bot.example.test/hooks/different-key", ""},
		{"ops", "generic", "https://bot.example.test/events", "KEY_G"},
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
