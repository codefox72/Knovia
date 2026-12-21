package knovia

import (
	"net/http"
	"strings"
	"testing"
)

func TestGroupHooksEvents(t *testing.T) {
	f := groupSetup(t)
	root := f.page(1, 0, "Root")
	nested := f.page(1, root.ID, "Nested")
	f.subscribe("alpha", "zh-CN")
	f.subscribe("beta", "en", root.ID, nested.ID)
	f.subscribe("chat", "zh-TW", nested.ID)
	s := groupSubscription("en", root.ID)
	s["kinds"] = []string{"comment", "version"}
	f.approve("sync")
	f.post(groupSpace, "sync", 200, s)
	other := f.page(1, 0, "Other")
	p := f.page(1, nested.ID, "Private")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>private content</p>", Body: "private content"}, &p)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>more</p>", Body: "more", Revision: p.Revision}, &p)
	f.request(f.admin, "POST", p.api()+"/comments", 200, map[string]string{"body": "private comment"}, nil)
	f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"userId": 1, "current": p.Revision, "name": "private version"}, nil)
	f.exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(1,?,1)", other.ID)
	for key, n := range map[string]int{"alpha": 6, "beta": 5, "chat": 5, "sync": 2} {
		if got := f.entry(groupSpace, key).Pending; got != n {
			t.Fatalf("%s pending=%d want %d", key, got, n)
		}
	}
	f.count("(SELECT event FROM group_outbox WHERE kind='published' GROUP BY event HAVING count(*)=3)", 3)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": 0}, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": nested.ID}, nil)
	if f.entry(groupSpace, "beta").Pending != 0 || f.entry(groupSpace, "alpha").Pending != 6 {
		t.Fatal("deferred events survived leaving scope or lost unaffected delivery")
	}
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "pause"})
	f.post(groupSpace, "alpha", 200, groupSubscription("en"))
	f.count("group_outbox", 0)
}

func TestGroupHooksReview(t *testing.T) {
	f := groupSetup(t)
	f.addTestMember("member@example.test", "Reviewer", "member secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	p := f.page(1, 0, "Secret")
	f.subscribe("alpha", "en")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 2}, nil)
	var state struct{ Draft struct{ ID, Revision int64 } }
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	act := func(c *http.Client, action string) {
		f.request(c, "POST", review+"/actions", 200, map[string]any{"action": action, "draftId": state.Draft.ID, "revision": state.Draft.Revision, "note": "private note", "text": "private text"}, &state)
	}
	act(f.admin, "submit")
	act(f.member, "comment")
	if f.entry(groupSpace, "alpha").Pending != 0 {
		t.Fatal("draft activity forwarded")
	}
	act(f.member, "return")
	if f.entry(groupSpace, "alpha").Pending != 1 {
		t.Fatal("missing review event")
	}
	act(f.admin, "submit")
	act(f.member, "publish")
	f.count("group_outbox WHERE kind='review'", 2)
	f.count("group_outbox WHERE kind='published'", 1)
}

func TestGroupHooksRevocation(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "Secret")
	if f.entry(groupSpace, "alpha").Pending != 1 {
		t.Fatal("no pending work")
	}
	f.exec("DELETE FROM space_administrators WHERE user_id=1; INSERT INTO space_administrators(space_id,user_id) VALUES(1,1)")
	if c := f.entry(groupSpace, "alpha"); c.Enabled || c.Pending != 0 {
		t.Fatal("manager regrant resurrected work")
	}
	f.post(groupSpace, "alpha", 200, groupSubscription("en"))
	f.page(1, 0, "Another")
	f.exec("INSERT INTO suspended_users VALUES(1); DELETE FROM suspended_users")
	if c := f.entry(groupSpace, "alpha"); c.Enabled || c.Pending != 0 {
		t.Fatal("suspension did not revoke subscription")
	}
	f.post(groupSpace, "alpha", 200, groupSubscription("en"))
	f.page(1, 0, "Another")
	old := f.entry(groupAdmin, "alpha")
	t.Setenv("GROUP_KEY", groupSecret+"rotation")
	f.setupHooks()
	f.count("group_outbox", 0)
	if f.entry(groupSpace, "alpha").Key != "" || f.entry(groupAdmin, "alpha").Tested {
		t.Fatal("secret rotation retained approval")
	}
	f.request(f.admin, "POST", groupAdmin+"/alpha", 409, map[string]any{"action": "test", "revision": old.Revision}, nil)
	f.subscribe("beta", "en")
	f.page(1, 0, "Another")
	if err := quarantineRestore(t.Context(), f.app, nil); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"group_hooks", "group_subscriptions", "group_outbox", "group_delivery_log"} {
		f.count(table, 0)
	}
}

func TestGroupHooksPreservePublicationIDs(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("sync", "en")
	f.subscribe("alpha", "en")
	f.exec("UPDATE group_hooks SET cooldown=unixepoch()+90 WHERE key='alpha'")
	p := f.page(1, 0, "Book")
	var ids []string
	for i := 0; i < 3; i++ {
		if i > 0 {
			f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": []string{"", "Second", "Third"}[i]}, &p)
		}
		if err := f.app.deliverGroup(t.Context(), "sync"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, f.take().header.Get("X-Knovia-Event-ID"))
	}
	f.count("group_outbox WHERE key='alpha' AND attempts=0", 3)
	f.exec("UPDATE group_hooks SET cooldown=0")
	for _, id := range ids {
		if err := f.app.deliverGroup(t.Context(), "alpha"); err != nil {
			t.Fatal(err)
		}
		if id == "" || !strings.Contains(f.take().body, id) {
			t.Fatal("late delivery changed publication ID")
		}
	}
}
