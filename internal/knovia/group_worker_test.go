package knovia

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (f *groupFixture) restart() {
	f.t.Helper()
	path := f.app.database
	if err := f.app.Close(); err != nil {
		f.t.Fatal(err)
	}
	s, err := OpenWithOptions(path, nil, f.options)
	if err != nil {
		f.t.Fatal(err)
	}
	f.app = s
	for _, h := range s.groupHooks {
		h.delivery.Lock()
		h.client.Transport.(*http.Transport).TLSClientConfig = f.endpoint.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		h.delivery.Unlock()
	}
}
func (f *groupFixture) receive() groupRequest {
	f.t.Helper()
	select {
	case msg := <-f.sent:
		return msg
	case <-time.After(3 * time.Second):
		f.t.Fatal("timed out waiting for queued event")
		return groupRequest{}
	}
}
func (f *groupFixture) waitGroup(key, result string) {
	f.t.Helper()
	for i := 0; i < 100; i++ {
		var got string
		if err := f.app.db.QueryRow("SELECT result FROM group_subscriptions WHERE key=?", key).Scan(&got); err != nil {
			f.t.Fatal(err)
		}
		if got == result {
			return
		}
		time.Sleep(time.Millisecond * 15)
	}
	f.t.Fatal("no result", key, result)
}

func TestGroupHooksWorkerIsolation(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "zh-CN")
	f.subscribe("beta", "en")
	f.subscribe("chat", "zh-TW")
	f.subscribe("sync", "en")
	f.restart()
	gate := make(chan struct{})
	f.block.Store(&gate)
	defer func() {
		if f.block.Load() != nil {
			close(gate)
		}
	}()
	f.page(1, 0, "Secret Title")
	msgs := map[string]string{}
	var id string
	for i := 0; i < 4; i++ {
		msg := f.receive()
		if msg.path == "/events" {
			id = msg.header.Get("X-Knovia-Event-ID")
		}
		msgs[msg.path] = msg.body
	}
	if id == "" || len(msgs) != 4 {
		t.Fatal("missing fanout or event ID")
	}
	for path, expected := range map[string]string{"/events": "published", "/open-apis/bot/v2/hook/private-alpha": "正式内容已发布", "/open-apis/bot/v2/hook/private-beta": "Published content", "/hooks/private-group": "正式內容已發佈"} {
		body := msgs[path]
		if !strings.Contains(body, id) || strings.Contains(body, "Secret") || !strings.Contains(body, "https://site.test/") || !strings.Contains(body, expected) {
			t.Errorf("unsafe, wrong language or event: %s", body)
		}
	}
	// This write must complete before the slow HTTP operation returns.
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "pause"})
	close(gate)
	f.block.Store(nil)
	h := f.app.groupHooks["alpha"]
	h.delivery.Lock()
	h.delivery.Unlock()
	if c := f.entry(groupAdmin, "alpha"); !c.Tested || c.Result == "connection" {
		t.Fatal("old rejection changed current approvals", c)
	}
	for _, key := range []string{"beta", "chat", "sync"} {
		f.waitGroup(key, "sent")
	}
	f.count("group_outbox", 0)
	f.count("activity_alerts WHERE kind='groupHookFailure'", 0)
}

func TestGroupHooksRateAndRetry(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("sync", "en")
	f.restart()
	f.status.Store(429)
	f.page(1, 0, "Secret")
	id := f.receive().header.Get("X-Knovia-Event-ID")
	f.waitGroup("sync", "retry")
	f.count("group_outbox WHERE due>unixepoch()+200 AND attempts=1", 1)
	f.count("group_hooks WHERE cooldown>unixepoch()+200", 1)
	f.restart()
	f.page(1, 0, "Another")
	f.post(groupAdmin, "sync", 429, map[string]any{"action": "test"})
	f.post(groupSpace, "sync", 429, map[string]any{"action": "test"})
	time.Sleep(time.Second)
	if len(f.sent) > 0 {
		t.Fatal("new delivery escaped cooldown")
	}
	f.status.Store(503)
	f.exec("UPDATE group_hooks SET cooldown=0; UPDATE group_outbox SET due=0,attempts=3 WHERE attempts=1")
	if retry := f.receive().header.Get("X-Knovia-Event-ID"); retry != id {
		t.Fatal("retry ID changed")
	}
	f.waitGroup("sync", "failed")
	if f.entry(groupSpace, "sync").Failed != 1 {
		t.Fatal("no exhausted attempt")
	}
	f.count("activity_alerts WHERE kind='groupHookFailure'", 1)
	f.status.Store(0)
	f.post(groupSpace, "sync", 200, map[string]any{"action": "retry"})
	f.exec("UPDATE group_hooks SET cooldown=0")
	a, b := f.receive(), f.receive()
	if a.header.Get("X-Knovia-Event-ID") != id && b.header.Get("X-Knovia-Event-ID") != id {
		t.Fatal("retry lost event ID")
	}
	f.waitGroup("sync", "sent")
	f.count("activity_alerts WHERE kind='groupHookFailure'", 0)
}

func TestGroupHooksRejectPausesAndNotifiesManagers(t *testing.T) {
	f := groupSetup(t)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.subscribe("beta", "en")
	f.restart()
	f.business.Store(`{"code":999,"msg":"secret diagnostic"}`)
	f.page(1, 0, "Secret")
	f.receive()
	f.waitGroup("beta", "connection")
	if f.entry(groupSpace, "beta").Enabled {
		t.Fatal("connection not paused")
	}
	f.count("group_outbox", 0)
	f.count("activity_alerts WHERE kind='groupHookFailure'", 1)
	body := string(f.request(f.admin, "GET", "/api/notifications", 200, nil, nil))
	if !strings.Contains(body, "groupHookFailure") || strings.Contains(body, "private") || strings.Contains(body, "diagnostic") {
		t.Fatal("missing or unsafe failure alert")
	}
	if strings.Contains(string(f.request(f.member, "GET", "/api/notifications", 200, nil, nil)), "groupHookFailure") {
		t.Fatal("failure visible to ordinary member")
	}
	f.business.Store("")
	f.post(groupSpace, "beta", 200, map[string]any{"action": "test"})
	f.take()
	f.count("activity_alerts WHERE kind='groupHookFailure'", 0)
}

func TestGroupHooksRejectSharedDestination(t *testing.T) {
	f := groupSetup(t)
	another := permissionScenarioSpace(f.fixture, "view")
	if another.ID != 2 {
		t.Fatal("unexpected space ID")
	}
	f.subscribe("beta", "en")
	f.post(groupAdmin, "beta", 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1, 2}, "kinds": []string{"published", "review", "version", "comment"}})
	other := "/api/spaces/2/group-hooks"
	f.post(other, "beta", 200, groupSubscription("zh-TW"))
	f.page(1, 0, "First")
	f.page(2, 0, "Second")
	f.status.Store(403)
	f.restart()
	f.receive()
	f.waitGroup("beta", "connection")
	if f.entry(groupSpace, "beta").Enabled || f.entry(other, "beta").Enabled {
		t.Fatal("another subscription can still use rejected hook")
	}
	f.count("group_outbox", 0)
	f.count("activity_alerts WHERE kind='groupHookFailure'", 2)
	f.post(other, "beta", 409, groupSubscription("en"))
	f.status.Store(0)
	f.post(other, "beta", 200, map[string]any{"action": "test"})
	f.take()
	f.post(other, "beta", 200, groupSubscription("en"))
	f.count("activity_alerts WHERE kind='groupHookFailure'", 1)
}

func TestGroupHooksInFlightApprovalChange(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.restart()
	gate := make(chan struct{})
	f.block.Store(&gate)
	defer func() {
		if f.block.Load() != nil {
			close(gate)
		}
	}()
	f.page(1, 0, "Slow")
	f.receive()
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1}, "kinds": []string{"published", "review", "version", "comment"}})
	close(gate)
	f.block.Store(nil)
	h := f.app.groupHooks["alpha"]
	h.delivery.Lock()
	h.delivery.Unlock()
	if c := f.entry(groupSpace, "alpha"); !c.Enabled || c.Pending != 0 || c.Result == "connection" {
		t.Fatal("stale rejection disabled or requeued old work", c)
	}
}

func TestGroupHooksRejectedTargetCannotBeRecreatedToAvoidTest(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("beta", "en")
	f.status.Store(403)
	f.post(groupSpace, "beta", 502, map[string]any{"action": "test"})
	f.post(groupSpace, "beta", 200, map[string]any{"action": "delete"})
	f.post(groupSpace, "beta", 409, groupSubscription("en"))
}

func TestGroupHooksStaleRateLimit(t *testing.T) {
	for _, path := range []string{"delivery", groupAdmin, groupSpace} {
		t.Run(path, func(t *testing.T) {
			f := groupSetup(t)
			f.subscribe("alpha", "en")
			gate := make(chan struct{})
			f.block.Store(&gate)
			defer func() {
				if f.block.Load() != nil {
					close(gate)
				}
			}()
			f.status.Store(429)
			done := make(chan error, 1)
			if path == "delivery" {
				f.page(1, 0, "First")
				go func() { done <- f.app.deliverGroup(t.Context(), "alpha") }()
			} else {
				revision := f.entry(path, "alpha").Revision
				req := httptest.NewRequest("POST", "http://knovia.test:8001"+path+"/alpha", strings.NewReader(fmt.Sprintf(`{"action":"test","revision":%d}`, revision)))
				req.Header.Set("Content-Type", "application/json")
				for _, cookie := range f.admin.Jar.Cookies(req.URL) {
					req.AddCookie(cookie)
				}
				go func() {
					w := httptest.NewRecorder()
					f.app.ServeHTTP(w, req)
					if w.Code != 409 {
						done <- fmt.Errorf("stale test status %d", w.Code)
						return
					}
					done <- nil
				}()
			}
			f.receive()
			f.post(groupAdmin, "alpha", 200, map[string]any{"action": "save", "enabled": true, "spaces": []int{1}, "kinds": []string{"published", "comment", "review", "version"}})
			close(gate)
			f.block.Store(nil)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			f.count("group_hooks WHERE key='alpha' AND cooldown>unixepoch()+200", 1)
			if c := f.entry(groupAdmin, "alpha"); !c.Enabled || c.Result != "sent" {
				t.Fatal("old response mutated approval", c)
			}
			f.page(1, 0, "Second")
			f.status.Store(0)
			f.post(groupAdmin, "alpha", 429, map[string]any{"action": "test"})
			f.post(groupSpace, "alpha", 429, map[string]any{"action": "test"})
			if err := f.app.deliverGroup(t.Context(), "alpha"); err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			if len(f.sent) != 0 {
				t.Fatal("delivery escaped receiver cooldown")
			}
		})
	}
}

func TestGroupHooksWorkspaceRefusal(t *testing.T) {
	f := groupSetup(t)
	f.addTestMember("other@example.test", "Manager", "member secret")
	f.addSpaceMember(1, 2)
	f.exec("INSERT INTO space_administrators(space_id,user_id) VALUES(1,2)")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "other@example.test", "password": "member secret"}, nil)
	f.subscribe("alpha", "en")
	f.status.Store(403)
	for range 2 {
		f.post(groupAdmin, "alpha", 502, map[string]any{"action": "test"})
		f.take()
	}
	f.count("activity_alerts WHERE kind='groupHookFailure' AND user_id=1 AND space_id=0", 1)
	f.count("activity_alerts WHERE kind='groupHookFailure' AND user_id=2", 0)
	var id int64
	if err := f.app.db.QueryRow("SELECT id FROM activity_alerts WHERE kind='groupHookFailure' AND user_id=1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/notifications/groupHookFailure/%d", id)
	f.request(f.admin, "GET", path, 200, nil, nil)
	f.exec("UPDATE users SET admin=0 WHERE id=1")
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.request(f.admin, "POST", path+"/read", 404, nil, nil)
	f.request(f.admin, "POST", "/api/notifications", 200, nil, nil)
	f.count("activity_alerts WHERE kind='groupHookFailure' AND seen=0", 1)
	f.exec("UPDATE users SET admin=1 WHERE id=1")
	f.request(f.admin, "POST", path+"/read", 200, nil, nil)
	f.status.Store(0)
	f.post(groupAdmin, "alpha", 200, map[string]any{"action": "test"})
	f.take()
	f.count("activity_alerts WHERE kind='groupHookFailure'", 0)
}

func TestGroupHooksReapproveAfterRejection(t *testing.T) {
	f := groupSetup(t)
	permissionScenarioSpace(f.fixture, "view")
	f.subscribe("alpha", "en")
	f.status.Store(403)
	f.page(1, 0, "Event")
	if err := f.app.deliverGroup(t.Context(), "alpha"); err != nil {
		t.Fatal(err)
	}
	f.take()
	f.status.Store(0)
	for _, spaces := range [][]int{{2}, {1, 2}} {
		f.post(groupAdmin, "alpha", 200, map[string]any{"action": "save", "enabled": true, "spaces": spaces, "kinds": []string{"published", "comment", "review", "version"}})
	}
	f.restart()
	for _, path := range []string{groupSpace, "/api/spaces/2/group-hooks"} {
		f.post(path, "alpha", 409, groupSubscription("en"))
		if f.entry(path, "alpha").Tested {
			t.Fatal("reapproval bypassed retest")
		}
	}
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "test"})
	f.take()
	f.post(groupSpace, "alpha", 200, groupSubscription("en"))
}

func TestGroupHooksWorkerErrors(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "Private")
	f.exec("CREATE TRIGGER reject_claim BEFORE UPDATE OF attempts ON group_outbox BEGIN SELECT RAISE(ABORT,'secret diagnostic'); END")
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	ctx, cancel := context.WithTimeout(t.Context(), 1550*time.Millisecond)
	defer cancel()
	f.app.runGroupHook(ctx, "alpha")
	text := logs.String()
	if strings.Count(text, "group webhook") != 1 || strings.Contains(text, "secret") || strings.Contains(text, "private-") {
		t.Fatal("missing, repeated or sensitive worker diagnostic", text)
	}
}
