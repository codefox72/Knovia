package knovia

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMattermostNoReplayAfterRestoringPageAccess(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	root := f.page(1, 0, "Parent")
	p := f.page(1, root.ID, "Private")
	kept := f.page(1, 0, "Other")
	f.exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(2,?,1),(2,?,1)", p.ID, kept.ID)
	f.exec("INSERT INTO activity_alerts(user_id,kind,page_id) VALUES(2,'commentReply',?)", p.ID)
	f.exec("UPDATE mattermost_outbox SET failed=(kind='commentReply'),attempts=1,due=1")
	for _, role := range []string{"none", "view"} {
		f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]string{"defaultRole": role}, nil)
	}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, map[string]any{"action": "retry", "revision": f.revision()}, nil)
	f.count("mattermost_outbox", 1)
	f.deliver()
	f.message("@alice")
	f.count("mattermost_outbox", 0)
	f.quiet()
}

func TestMattermostRejectedRetests(t *testing.T) {
	for _, admin := range []bool{false, true} {
		name := "member"
		if admin {
			name = "administrator"
		}
		t.Run(name, func(t *testing.T) {
			f := mmSetup(t)
			f.authorize()
			f.enable(f.member, "@alice")
			f.enable(f.admin, "@owner")
			f.notify(1)
			f.notify(2)
			f.resetLimit()
			client, path, username := f.member, mmMemberPath, "@alice"
			f.response.Store(400)
			if admin {
				client, path, username = f.admin, mmAdminPath+"/hq", "@control"
				f.response.Store(403)
			}
			f.request(client, "POST", path, 502, map[string]any{"key": "hq", "action": "test", "revision": f.revision(), "username": username}, nil)
			f.message(username)
			if admin {
				f.count("mattermost_connections WHERE key='hq' AND (enabled OR tested)", 0)
				f.count("mattermost_bindings WHERE verified_until>0", 0)
				f.count("mattermost_outbox", 0)
			} else {
				f.count("mattermost_bindings WHERE user_id=2 AND (enabled OR verified_until>0)", 0)
				f.count("mattermost_bindings WHERE user_id=1 AND enabled", 1)
				f.count("mattermost_outbox WHERE user_id=1", 1)
				f.count("mattermost_outbox WHERE user_id=2", 0)
			}
		})
	}
}

func (f *mmFixture) enableSpaceUpdates() {
	f.t.Helper()
	f.authorize()
	settings := f.mmApproval()
	settings["kinds"] = []string{"spaceUpdate"}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, settings, nil)
	f.verify(f.member, mmMemberPath, "@alice")
	f.request(f.member, "POST", mmMemberPath, 200, map[string]any{"action": "save", "key": "hq", "enabled": true, "kinds": []string{"spaceUpdate"}}, nil)
}

func TestMattermostAdminUpdatesStayPrivateAfterResign(t *testing.T) {
	f := mmSetup(t)
	f.enableSpaceUpdates()
	f.exec("INSERT INTO space_administrators(space_id,user_id) VALUES(1,2)")
	for _, detail := range []string{"授权组成员已变动，请在空间最近操作中查看", "有新的加入申请", "未知管理事件", "另一位管理员调整了自己的成员配额"} {
		f.exec("INSERT INTO activity_alerts(user_id,space_id,kind,detail) VALUES(2,1,'spaceUpdate',?)", detail)
	}
	f.exec("DELETE FROM space_administrators WHERE user_id=2")
	for {
		err := f.app.deliverNextMattermost(t.Context(), "hq")
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		f.quiet()
	}
	f.exec("INSERT INTO activity_alerts(user_id,space_id,kind,detail) VALUES(2,1,'spaceUpdate','邀请你加入空间')")
	f.deliver()
	f.quiet()
}

func TestMattermostSpaceUpdatesForNonmembers(t *testing.T) {
	for _, event := range []string{"invite", "open", "private"} {
		t.Run(event, func(t *testing.T) {
			f := mmSetup(t)
			f.enableSpaceUpdates()
			f.request(f.member, "POST", participationURL(1), 200, map[string]string{"action": "leave"}, nil)
			if event == "invite" {
				f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "invite", "user": 2}, nil)
			} else {
				f.updateAccess(1, map[string]any{"action": "profile", "visibility": "approval"})
				f.request(f.member, "POST", participationURL(1), 200, map[string]string{"action": "apply"}, nil)
				f.updateAccess(1, map[string]any{"action": "profile", "visibility": event})
			}
			f.count("mattermost_outbox WHERE user_id=2 AND kind='spaceUpdate'", 1)
			f.deliver()
			if text := f.message("@alice"); text != "You have a new notification." {
				t.Fatal("unexpected space update", text)
			}
			f.count("mattermost_outbox", 0)
			f.count("activity_alerts WHERE user_id=2 AND kind='spaceUpdate' AND seen=0", 1)
		})
	}
}

func TestMattermostSpaceInvitationRechecksEligibility(t *testing.T) {
	for _, revoke := range []string{"cancel", "ban", "trash", "scope"} {
		t.Run(revoke, func(t *testing.T) {
			f := mmSetup(t)
			f.enableSpaceUpdates()
			f.request(f.member, "POST", participationURL(1), 200, map[string]string{"action": "leave"}, nil)
			f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "invite", "user": 2}, nil)
			f.count("mattermost_outbox", 1)
			switch revoke {
			case "cancel":
				var id int64
				if err := f.app.db.QueryRow("SELECT id FROM space_requests WHERE user_id=2 AND space_id=1").Scan(&id); err != nil {
					t.Fatal(err)
				}
				f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "cancel", "request": id}, nil)
				f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "invite", "user": 2}, nil)
				f.count("mattermost_outbox", 1)
				f.deliver()
				f.message("@alice")
			case "ban":
				f.exec("INSERT INTO space_bans VALUES(1,2)")
			case "trash":
				f.exec("INSERT INTO space_trash(space_id) VALUES(1)")
			case "scope":
				f.exec("DELETE FROM mattermost_spaces WHERE id=1")
			}
			if err := f.app.deliverNextMattermost(t.Context(), "hq"); err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			f.quiet()
			f.count("mattermost_outbox", 0)
		})
	}
}

func TestMattermostRateLimitPerConnectionAcrossRestart(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.exec("UPDATE mattermost_connections SET tested=1,enabled=1,personal=1,kinds='[\"personalQuota\"]' WHERE key='branch'; INSERT INTO mattermost_members VALUES('branch',1)")
	f.exec("INSERT INTO mattermost_bindings(user_id,key,username,enabled,kinds,version,verified_until) VALUES(1,'branch','owner',1,'[\"personalQuota\"]','binding',unixepoch()+500)")
	f.notify(2)
	f.notify(2)
	f.response.Store(429)
	f.deliver()
	f.message("@alice")
	f.response.Store(0)
	f.notify(2)
	f.notify(1)
	if err := f.app.deliverNextMattermost(t.Context(), "branch"); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-f.messages:
		if msg["path"] != "/hooks/privatebranch" || msg["channel"] != "@owner" {
			t.Fatal("wrong connection")
		}
	default:
		t.Fatal("healthy connection blocked")
	}
	blocked := func() {
		t.Helper()
		if err := f.app.deliverNextMattermost(t.Context(), "hq"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("cooldown allowed queued delivery: %v", err)
		}
		f.quiet()
	}
	blocked()
	f.resetLimit()
	f.request(f.member, "POST", mmMemberPath, 429, map[string]any{"action": "test", "key": "hq", "username": "@alice"}, nil)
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
	blocked()
	f.count("mattermost_cooldowns WHERE key='hq' AND until>=unixepoch()+230", 1)
	f.count("mattermost_outbox WHERE key='hq'", 3)
	f.exec("UPDATE mattermost_cooldowns SET until=unixepoch()-1")
	f.deliver()
	f.message("@alice")
}

func TestMattermostFailureDoesNotExhaustFreshRetries(t *testing.T) {
	for _, kind := range []string{"pageWatch", "commentReply"} {
		t.Run(kind, func(t *testing.T) {
			f := mmSetup(t)
			f.authorize()
			f.enable(f.member, "@alice")
			p := f.page(1, 0, "Batch")
			switch kind {
			case "pageWatch":
				watchScope(f.fixture, p, "page", true)
				f.exec("INSERT INTO page_watch_digests(user_id,page_id,day,available_at) VALUES(2,?,'first',1),(2,?,'second',1)", p.ID, p.ID)
			case "commentReply":
				f.exec("INSERT INTO activity_alerts(user_id,kind,page_id,request_id) VALUES(2,'commentReply',?,1),(2,'commentReply',?,1)", p.ID, p.ID)
			}
			f.exec("UPDATE mattermost_outbox SET due=1, attempts=CASE WHEN id=(SELECT min(id) FROM mattermost_outbox) THEN 3 ELSE 0 END")
			f.response.Store(503)
			f.deliver()
			f.message("@alice")
			f.count("mattermost_outbox WHERE failed=1", 1)
			f.count("mattermost_outbox WHERE attempts=0 AND failed=0", 1)
			f.deliver()
			f.message("@alice")
			f.count("mattermost_outbox WHERE attempts=1 AND failed=0", 1)
		})
	}
}

// Hold the simulated transport response until revocation has committed.
type delayedDM struct{ ready, release chan struct{} }

func (d delayedDM) RoundTrip(r *http.Request) (*http.Response, error) {
	close(d.ready)
	<-d.release
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
}

func TestMattermostLateResultPreservesRevocation(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.notify(2)
	gate := delayedDM{make(chan struct{}), make(chan struct{})}
	f.app.mattermost["hq"].client.Transport = gate
	done := make(chan error, 1)
	go func() { done <- f.app.deliverNextMattermost(t.Context(), "hq") }()
	<-gate.ready
	f.count("mattermost_outbox WHERE attempts=1 AND due>unixepoch()", 1)
	f.exec("DELETE FROM group_users WHERE user_id=2")
	close(gate.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data := string(f.request(f.member, "GET", mmMemberPath, 200, nil, nil))
	if !strings.Contains(data, "\"result\":\"revoked\"") || strings.Contains(data, "alice") || strings.Contains(data, "\"hq\"") {
		t.Fatal("stale result exposed revoked binding", data)
	}
}

func TestMattermostBulkReadAfterDemotion(t *testing.T) {
	f := mmSetup(t)
	role := func(role string) {
		f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "role", "user": 2, "role": role}, nil)
	}
	role("admin")
	f.exec("INSERT INTO activity_alerts(user_id,kind,title) VALUES(2,'mattermostFailure','Private')")
	role("member")
	f.request(f.member, "POST", "/api/notifications", 200, nil, nil)
	role("admin")
	var alerts []notification
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	for _, alert := range alerts {
		if alert.Kind == "mattermostFailure" && !alert.Seen {
			return
		}
	}
	t.Fatal("bulk read consumed an inaccessible incident")
}

func TestMattermostPersonalOnlyRequiresQuota(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	body := f.mmApproval()
	body["spaces"] = []int{}
	body["kinds"] = []string{"mention"}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 400, body, nil)
	body["kinds"] = []string{"personalQuota"}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, body, nil)
}
