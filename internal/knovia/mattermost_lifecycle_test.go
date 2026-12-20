package knovia

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (f *mmFixture) notify(user int64) {
	f.t.Helper()
	f.exec("INSERT INTO activity_alerts(user_id,kind) VALUES(?,'personalQuota')", user)
}
func (f *mmFixture) quiet() {
	f.t.Helper()
	if len(f.messages) != 0 {
		f.t.Fatal("unexpected delivery")
	}
}
func (f *mmFixture) resetLimit() {
	f.exec("DELETE FROM mattermost_throttle")
}
func TestMattermostGrantLifecycle(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.notify(2)
	next := mmApproval()
	next["revision"] = 2
	next["members"] = []int{1, 2}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, next, nil)
	f.exec("DELETE FROM group_users WHERE user_id=2")
	f.deliver()
	f.message("@alice")
	f.notify(2)
	next["members"] = []int{1}
	next["revision"] = 3
	next["action"] = "preview"
	var preview struct{ Members, Cancelled int }
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, next, &preview)
	if preview.Members != 1 || preview.Cancelled != 1 {
		t.Fatal("inconsistent preview", preview)
	}
	f.count("mattermost_outbox", 1)
	next["action"] = "save"
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, next, nil)
	f.count("mattermost_outbox", 0)
	f.request(f.admin, "POST", mmAdminPath+"/hq", 409, next, nil)
	f.exec("INSERT INTO group_users VALUES(1,2)")
	f.notify(2)
	f.count("mattermost_outbox", 0)
	f.request(f.member, "POST", mmMemberPath, 409, map[string]any{"action": "save", "enabled": true, "key": "hq", "kinds": []string{"mention"}}, nil)
	f.resetLimit()
	f.enable(f.member, "@alice")
	f.notify(2)
	f.exec("DELETE FROM group_users;INSERT INTO group_users VALUES(1,2)")
	f.notify(2)
	f.count("mattermost_outbox", 0)
	f.resetLimit()
	f.enable(f.member, "@alice")
	f.notify(2)
	f.exec("INSERT INTO suspended_users VALUES(2);DELETE FROM suspended_users")
	f.notify(2)
	f.count("mattermost_outbox", 0)
	f.quiet()
}

func TestMattermostPauseUnbindAndExpiration(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.notify(2)
	in := map[string]any{"action": "save", "key": "hq", "enabled": false}
	f.request(f.member, "POST", mmMemberPath, 200, in, nil)
	f.notify(2)
	in["enabled"] = true
	in["kinds"] = []string{"personalQuota"}
	f.request(f.member, "POST", mmMemberPath, 200, in, nil)
	f.count("mattermost_outbox", 0)
	f.notify(2)
	f.exec("UPDATE mattermost_bindings SET verified_until=unixepoch()")
	f.resetLimit()
	f.verify(f.member, mmMemberPath, "@alice")
	f.count("mattermost_outbox", 0)
	f.count("mattermost_bindings WHERE enabled", 0)
	f.request(f.member, "POST", mmMemberPath, 200, in, nil)
	f.notify(2)
	f.resetLimit()
	code := f.test(f.member, mmMemberPath, "@bob")
	f.count("mattermost_outbox", 0)
	f.request(f.member, "POST", mmMemberPath, 200, map[string]string{"action": "unbind"}, nil)
	f.request(f.member, "POST", mmMemberPath, 400, map[string]string{"action": "verify", "code": code, "key": "hq"}, nil)
	f.count("mattermost_bindings", 0)
	f.quiet()
}

func TestMattermostRetryRevocationAndSavedLocale(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	p := f.page(1, 0, "Title")
	f.exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(2,?,1)", p.ID)
	f.response.Store(429)
	f.deliver()
	f.message("@alice")
	f.count("mattermost_outbox WHERE attempts=1 AND due>=unixepoch()+245", 1)
	f.exec("UPDATE mattermost_cooldowns SET until=1; UPDATE mattermost_outbox SET due=1; UPDATE spaces SET default_role='none'")
	f.response.Store(0)
	f.deliver()
	f.quiet()
	f.count("mattermost_outbox", 0)
	f.exec("UPDATE workspace_language SET language='zh-CN';UPDATE smtp_settings SET base_url='https://site.test'")
	f.notify(2)
	f.app.basePath = "/wiki"
	f.deliver()
	if text := f.message("@alice"); text != "你有一条新通知。\nhttps://site.test/wiki/?notifications=1" {
		t.Fatal(text)
	}
}

func TestMattermostRetryLimitAndFaultIsolation(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.enable(f.admin, "@owner")
	f.notify(2)
	f.response.Store(503)
	for i, delay := range []int{250, 300, 1800, 0} {
		f.exec("UPDATE mattermost_outbox SET due=1")
		f.deliver()
		f.message("@alice")
		if i < 3 {
			f.count(fmt.Sprintf("mattermost_outbox WHERE failed=0 AND attempts=%d AND due>=unixepoch()+%d", i+1, delay-5), 1)
		}
	}
	f.count("mattermost_outbox WHERE failed=1", 1)
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, map[string]any{"action": "retry", "revision": 2}, nil)
	f.response.Store(400)
	f.deliver()
	f.message("@alice")
	f.count("mattermost_bindings WHERE enabled AND user_id=1", 1)
	f.count("mattermost_bindings WHERE enabled AND user_id=2", 0)
	f.notify(2)
	f.notify(1)
	f.response.Store(403)
	f.deliver()
	f.message("@owner")
	f.count("mattermost_outbox", 0)
	f.count("mattermost_connections WHERE key='hq' AND enabled=0 AND tested=0", 1)
	f.count("activity_alerts WHERE kind='mattermostFailure' AND user_id=1", 1)
	f.count("activity_alerts WHERE kind='mattermostFailure' AND user_id=2", 0)
	f.quiet()
}

func TestMattermostOnlyEligibleScopeAndCategories(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	other := permissionScenarioSpace(f.fixture, "view")
	f.addSpaceMember(other.ID, 2)
	p := f.page(other.ID, 0, "Private title")
	f.exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(2,?,1)", p.ID)
	f.exec("INSERT INTO activity_alerts(user_id,kind,space_id) VALUES(2,'spaceMember',1),(2,'spaceDeletion',1),(2,'commentResolved',1),(2,'identityLinked',1),(2,'mention',0)")
	f.count("mattermost_outbox", 0)
	for _, k := range []string{"signupApproval", "identityUnlinked", "providerDisabled", "backupFailure", "mattermostFailure", "spaceDeletion", "unknown"} {
		body := mmApproval()
		body["revision"] = 2
		body["kinds"] = []string{k}
		f.request(f.admin, "POST", mmAdminPath+"/hq", 400, body, nil)
	}
	f.request(f.member, "POST", mmMemberPath, 400, map[string]any{"action": "save", "key": "hq", "enabled": true, "kinds": []string{"reviewComment"}}, nil)
	body := mmApproval()
	body["revision"] = 2
	body["enabled"] = false
	f.notify(2)
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, body, nil)
	body["revision"] = 3
	body["enabled"] = true
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, body, nil)
	f.notify(2)
	f.count("mattermost_outbox", 0)
}

func TestMattermostBatchAndUnsubscribe(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	p := f.page(1, 0, "Discussion")
	f.exec("INSERT INTO activity_alerts(user_id,kind,page_id,request_id) VALUES(2,'commentReply',?,1),(2,'commentReply',?,1),(2,'commentReply',?,2)", p.ID, p.ID, p.ID)
	f.count("mattermost_outbox WHERE due>unixepoch()", 3)
	f.exec("UPDATE mattermost_outbox SET due=1 WHERE id=(SELECT MIN(id) FROM mattermost_outbox)")
	f.deliver()
	f.message("@alice")
	f.count("mattermost_outbox", 1)
	f.exec("DELETE FROM activity_alerts WHERE kind='commentReply'")
	watchScope(f.fixture, p, "page", true)
	f.exec("INSERT INTO page_watch_digests(user_id,page_id,day,available_at) VALUES(2,?,'2026-12-20',unixepoch()+3600)", p.ID)
	f.count("mattermost_outbox WHERE due>unixepoch()+3500", 1)
	f.exec("UPDATE page_watch_digests SET available_at=unixepoch()-1")
	f.response.Store(503)
	f.deliver()
	f.message("@alice")
	watchScope(f.fixture, p, "page", false)
	f.count("mattermost_outbox", 0)
	watchScope(f.fixture, p, "page", true)
	f.count("mattermost_outbox", 0)
	f.quiet()
}

func TestMattermostControlPlaneAndWireSafety(t *testing.T) {
	f := mmSetup(t)
	cfg := f.configs[0]
	for _, pair := range [][3]string{
		{"127.0.0.1", "", "https://127.0.0.1/hooks/privatehq"},
		{"chat.example.test", "", "https://other.example.test/hooks/privatehq"},
		{"chat.example.test", "", "http://chat.example.test/hooks/privatehq"},
		{"chat.example.test", "", "https://chat.example.test/hooks/privatehq?unsafe=x"},
		{"chat.example.test", "", "https://staff:secret@chat.example.test/hooks/privatehq"},
		{"chat.example.test", "", "https://chat.example.test/hooks/%2e%2e/privatehq"},
		{"chat.example.test", "169.254.169.254", "https://chat.example.test/hooks/privatehq"},
	} {
		t.Setenv(cfg.URLEnv, pair[2])
		cfg.Host = pair[0]
		cfg.PrivateIP = pair[1]
		if err := f.app.configureMattermost([]MattermostWebhook{cfg}); err == nil || strings.Contains(err.Error(), "privatehq") {
			t.Fatal("invalid or unsafe configuration accepted")
		}
	}
	for _, code := range []int32{307, 200, 403} {
		f.resetLimit()
		f.response.Store(code)
		raw := f.request(f.admin, "POST", mmAdminPath+"/hq", 502, map[string]any{"action": "test", "revision": 1, "username": "user"}, nil)
		f.message("@user")
		f.quiet()
		if strings.Contains(string(raw), "private") {
			t.Fatal("disclosed receiver response")
		}
	}
	f.response.Store(0)
	f.resetLimit()
	f.authorize()
	f.enable(f.member, "@alice")
	data := string(f.request(f.admin, "GET", mmAdminPath, 200, nil, nil))
	for _, secret := range []string{"/hooks/", "KNOVIA_MM", "127.0.0.1", "alice", "private diagnostic"} {
		if strings.Contains(data, secret) {
			t.Fatal("disclosed sensitive data")
		}
	}
	f.count("audit_events WHERE fields LIKE '%alice%' OR fields LIKE '%privatehq%'", 0)
	f.notify(2)
	t.Setenv(cfg.URLEnv, f.endpoint.URL+"/hooks/replacedkey")
	f.configure()
	f.count("mattermost_outbox", 0)
	f.count("mattermost_bindings", 0)
	f.count("mattermost_connections WHERE tested OR enabled", 0)
}

func TestMattermostSurvivesRestartButNotRestore(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.notify(2)
	f.exec("UPDATE mattermost_outbox SET due=unixepoch()+1800,attempts=1")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(f.dir+"/knovia.db", nil, Options{MattermostWebhooks: f.configs})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	f.app.stopHistory()
	f.app.mattermostWorkers.Wait()
	f.configure()
	f.count("mattermost_outbox WHERE attempts=1 AND due>unixepoch()", 1)
	f.exec("UPDATE mattermost_outbox SET due=1")
	f.deliver()
	f.message("@alice")
	f.notify(2)
	if err = quarantineRestore(t.Context(), f.app, &restorePlan{}); err != nil {
		t.Fatal(err)
	}
	f.configure()
	for _, table := range []string{"mattermost_outbox", "mattermost_checks", "mattermost_bindings", "mattermost_groups", "mattermost_spaces", "mattermost_members", "mattermost_connections WHERE enabled OR tested"} {
		f.count(table, 0)
	}
	f.quiet()
}

func TestMattermostConcurrentConsumerAndRevocation(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.notify(2)
	done := make(chan error, 2)
	run := func() { done <- f.app.deliverNextMattermost(context.Background(), "hq") }
	go run()
	go run()
	for range 2 {
		if err := <-done; err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	}
	f.message("@alice")
	f.quiet()
	f.notify(2)
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM group_users WHERE user_id=2"); err != nil {
		t.Fatal(err)
	}
	waiters := f.app.db.Stats().WaitCount
	go run()
	for deadline := time.Now().Add(3 * time.Second); f.app.db.Stats().WaitCount == waiters; {
		if time.Now().After(deadline) {
			t.Fatal("delivery did not wait for writer")
		}
		time.Sleep(time.Millisecond)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	f.quiet()
	f.count("mattermost_outbox", 0)
}
