package knovia

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGroupChannelPriority(t *testing.T) {
	f := groupSetup(t)
	check := func(want string) {
		t.Helper()
		var m map[string]string
		if json.Unmarshal([]byte(f.take().body), &m) != nil {
			t.Fatal("bad payload")
		}
		_, present := m["channel"]
		if m["text"] == "" || present != (want != "") || m["channel"] != want {
			t.Fatalf("got %v, want channel %q", m, want)
		}
	}
	test := func(path, want string) {
		t.Helper()
		f.post(path, "chat", 200, map[string]any{"action": "test"})
		check(want)
	}
	deliver := func(want string) {
		t.Helper()
		f.page(1, 0, "Test")
		if err := f.app.deliverGroup(t.Context(), "chat"); err != nil {
			t.Fatal(err)
		}
		check(want)
	}
	approve := func(channel string) {
		t.Helper()
		f.post(groupAdmin, "chat", 200, map[string]any{"action": "save", "channel": channel, "enabled": true, "spaces": []int{1}, "kinds": groupKinds})
	}
	test(groupAdmin, "")
	approve(" #town-square ")
	test(groupAdmin, "town-square")
	test(groupSpace, "town-square")
	sub := groupSubscription("en")
	f.post(groupSpace, "chat", 200, sub)
	deliver("town-square")
	f.page(1, 0, "Before default changed")
	old := f.entry(groupSpace, "chat").Revision
	approve("team")
	f.count("group_outbox", 0)
	sub["revision"] = old
	f.request(f.admin, "POST", groupSpace+"/chat", 409, sub, nil)
	f.post(groupSpace, "chat", 200, map[string]any{"action": "test", "channel": "#preview"})
	check("preview")
	test(groupSpace, "team")
	sub["channel"] = "release"
	f.post(groupSpace, "chat", 200, sub)
	test(groupSpace, "release")
	f.page(1, 0, "Keep explicitly targeted job")
	approve("another")
	if err := f.app.deliverGroup(t.Context(), "chat"); err != nil {
		t.Fatal(err)
	}
	check("release")
	f.setupHooks()
	test(groupAdmin, "another")
	stale := groupSubscription("en")
	stale["channel"] = ""
	stale["expectedDefault"] = "team"
	f.post(groupSpace, "chat", 409, stale)
	test(groupSpace, "release")
	deliver("release")
	sub["channel"] = ""
	f.post(groupSpace, "chat", 200, sub)
	deliver("another")
	approve("")
	test(groupSpace, "")
	deliver("")
}

func TestGroupChannelValidation(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("chat", "en")
	for _, channel := range []string{"@alice", "#@user", "##channel", "#", "foo,bar", "foo bar", "foo\nbar", "https://example.org", "user__other", strings.Repeat("a", 129)} {
		sub := groupSubscription("en")
		sub["channel"] = channel
		f.post(groupSpace, "chat", 400, sub)
		f.post(groupAdmin, "chat", 400, map[string]any{"action": "test", "channel": channel})
	}
	f.post(groupAdmin, "sync", 400, map[string]any{"action": "test", "channel": "alerts"})
	if len(f.sent) > 0 {
		t.Fatal("invalid channels delivered")
	}
}

func TestGroupChannelManaged(t *testing.T) {
	f := setupFixture(t)
	in := map[string]string{"action": "create", "kind": "group", "platform": "rocketchat", "name": "Alerts", "key": "alerts", "url": rocketTestURL, "password": "admin secret", "defaultChannel": "#builds"}
	f.request(f.admin, "PUT", connectionAPI, 200, in, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	read := func(want string) string {
		t.Helper()
		var data struct {
			Connections []struct{ DefaultChannel, ConfigVersion string }
		}
		f.request(f.admin, "GET", groupAdmin, 200, nil, &data)
		if len(data.Connections) != 1 || data.Connections[0].DefaultChannel != want {
			t.Fatal(data)
		}
		return data.Connections[0].ConfigVersion
	}
	in["action"] = "update"
	in["configVersion"] = read("builds")
	in["url"] = ""
	in["defaultChannel"] = "@person"
	f.request(f.admin, "PUT", connectionAPI, 400, in, nil)
	in["defaultChannel"] = "部署"
	f.request(f.admin, "PUT", connectionAPI, 200, in, nil)
	in["configVersion"] = read("部署")
	in["defaultChannel"] = ""
	f.request(f.admin, "PUT", connectionAPI, 200, in, nil)
	read("")
	in["kind"], in["action"], in["url"], in["key"], in["configVersion"], in["defaultChannel"] = "direct", "create", rocketTestURL, "direct", "", "alerts"
	f.request(f.admin, "PUT", connectionAPI, 400, in, nil)
}

func TestGroupChannelRocketChat(t *testing.T) {
	f := groupSetup(t)
	f.options.GroupWebhooks[2].Platform = "rocketchat"
	t.Setenv("GROUP_URL_chat", f.endpoint.URL+"/hooks/team/rocket-token")
	f.setupHooks()
	f.business.Store(`{"success":true}`)
	f.subscribe("chat", "en")
	sub := groupSubscription("en")
	sub["channel"] = "#alerts"
	f.post(groupSpace, "chat", 200, sub)
	f.page(1, 0, "Not in message")
	if err := f.app.deliverGroup(t.Context(), "chat"); err != nil {
		t.Fatal(err)
	}
	raw := f.take().body
	if !strings.Contains(raw, `"channel":"#alerts"`) || strings.Contains(raw, "Not in message") {
		t.Fatal(raw)
	}
}

func TestGroupChannelRejectionIsolation(t *testing.T) {
	f := groupSetup(t)
	other := permissionScenarioSpace(f.fixture, "view")
	if other.ID != 2 {
		t.Fatal(other.ID)
	}
	f.subscribe("chat", "en")
	f.post(groupAdmin, "chat", 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1, 2}, "kinds": groupKinds})
	sub := groupSubscription("en")
	sub["channel"] = "unavailable"
	path := "/api/spaces/2/group-hooks"
	f.post(path, "chat", 200, sub)
	f.status.Store(403)
	f.post(groupSpace, "chat", 502, map[string]any{"action": "test", "channel": "bad-draft"})
	f.take()
	if !f.entry(groupSpace, "chat").Enabled {
		t.Fatal("failed draft paused subscription")
	}
	f.page(2, 0, "Rejected")
	if err := f.app.deliverGroup(t.Context(), "chat"); err != nil {
		t.Fatal(err)
	}
	f.take()
	if f.entry(path, "chat").Enabled || !f.entry(groupSpace, "chat").Enabled {
		t.Fatal("channel rejection affected the wrong subscription")
	}
	f.status.Store(0)
	f.page(1, 0, "Accepted")
	if err := f.app.deliverGroup(t.Context(), "chat"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.take().body, "channel") {
		t.Fatal("channel leaked to another space")
	}
}
