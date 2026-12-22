package knovia

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

type scopeWatchResponse struct {
	Watching, Page, Tree, Space, Muted bool
	Inherited                          []struct {
		ID    int64
		Title string
	}
}

func watchScope(f *fixture, p Page, scope string, value bool) scopeWatchResponse {
	f.t.Helper()
	var status scopeWatchResponse
	body := map[string]any{"scope": scope, "watching": value}
	if scope == "mute" {
		body = map[string]any{"muted": value}
	}
	f.request(f.member, "PUT", p.api()+"/watch", 200, body, &status)
	return status
}

func watchInbox(f *fixture) []notification {
	f.t.Helper()
	var alerts []notification
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	return excludingMembershipAlerts(alerts)
}

func releaseWatches(f *fixture) {
	f.t.Helper()
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()-1"); err != nil {
		f.t.Fatal(err)
	}
}

func TestScopeWatchSourcesAndMute(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "关注源")
	child := f.page(1, root.ID, "子页")
	f.request(f.member, "PUT", root.api()+"/watch", 400, map[string]any{"scope": "unknown", "watching": true}, nil)
	if status := watchScope(f, root, "tree", true); !status.Tree || status.Page || !status.Watching {
		t.Fatalf("tree watch: %+v", status)
	}
	watchScope(f, child, "space", true)
	status := watchScope(f, child, "page", true)
	if !status.Space || !status.Page || status.Tree || len(status.Inherited) != 1 || status.Inherited[0].Title != root.Title {
		t.Fatalf("missing sources: %+v", status)
	}
	status = watchScope(f, child, "page", false)
	if !status.Watching || status.Page || !status.Space || len(status.Inherited) != 1 {
		t.Fatalf("lost other sources: %+v", status)
	}
	if status = watchScope(f, child, "mute", true); status.Watching || !status.Muted {
		t.Fatalf("mute didn't override: %+v", status)
	}
	capturePageWatchEdit(f, &child, "静音期间", time.Now())
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 0 {
		t.Fatalf("muted: %+v", got)
	}
	watchScope(f, child, "mute", false)
	watchScope(f, child, "page", true)
	capturePageWatchEdit(f, &child, "解除静音", time.Now())
	capturePageWatchEdit(f, &child, "第二次保存", time.Now())
	releaseWatches(f)
	var alerts []struct {
		Kind                    string
		Page, From, To, Updates int64
	}
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	var seen int
	for _, a := range alerts {
		if a.Kind != "pageWatch" {
			continue
		}
		seen++
		if a.Page != child.ID || a.From == 0 || a.To <= a.From || a.Updates != 2 {
			t.Fatalf("wrong range/count %+v", a)
		}
	}
	if seen != 1 {
		t.Fatalf("duplicate or missing digest: %+v", alerts)
	}
}

func TestScopeWatchAddedAndMovedPages(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "关注根")
	other := f.page(1, 0, "加入目录")
	p := f.page(1, other.ID, "移动前")
	capturePageWatchEdit(f, &p, "已保存", time.Now())
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: "<p>进入前</p>"}, &p)
	watchScope(f, root, "tree", true)
	added := f.page(1, root.ID, "新页")
	f.request(f.admin, "PATCH", other.api(), 200, map[string]any{"parent": root.ID}, nil)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 1 || got[0].Page != added.ID || got[0].Detail != "added" || got[0].From != 0 || got[0].To != 0 {
		t.Fatalf("new page should have no comparison, moved page should have no backfill: %+v", got)
	}
	capturePageWatchEdit(f, &p, "进入后", time.Now())
	f.request(f.admin, "PATCH", other.api(), 200, map[string]any{"parent": 0}, nil)
	capturePageWatchEdit(f, &p, "移出后", time.Now())
	f.request(f.admin, "PATCH", other.api(), 200, map[string]any{"parent": root.ID}, nil)
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 1 || got[0].Page != added.ID {
		t.Fatalf("revived a pending event after rejoining: %+v", got)
	}
	capturePageWatchEdit(f, &p, "再次进入", time.Now())
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 2 || got[0].Page != p.ID || got[0].To == 0 {
		t.Fatalf("missed current event: %+v", got)
	}
}

func TestScopeWatchChecksRightsAtEventAndDelivery(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	p := f.page(1, 0, "仅阅读通知")
	capturePageWatchEdit(f, &p, "基线", time.Now())
	watchScope(f, p, "space", true)
	setPermissionRows(f, p, "none")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: "<p>不可访问</p>"}, &p)
	setPermissionRows(f, p, "view")
	if err := f.app.flushHistory(t.Context(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	releaseWatches(f)
	if alerts := watchInbox(f); len(alerts) > 0 {
		t.Fatalf("event without rights: %+v", alerts)
	}
	f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
	capturePageWatchEdit(f, &p, "撤权前", time.Now())
	setPermissionRows(f, p, "none")
	setPermissionRows(f, p, "view")
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=? AND kind='pageWatch'", id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("queued after revocation %d, %v", n, err)
	}
	releaseWatches(f)
	if alerts := watchInbox(f); len(alerts) > 0 {
		t.Fatalf("revived revoked notice: %+v", alerts)
	}
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": false}, nil)
	capturePageWatchEdit(f, &p, "无历史", time.Now())
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets(space_id,name,description,abilities) VALUES(1,'只读','','["read"]')`); err != nil {
		t.Fatal(err)
	}
	setPermissionRows(f, p, "set:1")
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 1 || got[0].From != 0 || got[0].To != 0 || got[0].Detail == "added" {
		t.Fatalf("history leaked or update lost: %+v", got)
	}
}

func importWatchPages(f *fixture, count int) {
	f.t.Helper()
	t := f.t
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for i := range count {
		part, err := z.Create(fmt.Sprintf("机密页%d.md", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Fprintf(part, "# 机密页%d", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/import?space=1", 201, uploadBody(t, "导入.zip", archive.Bytes()), nil)
}

func TestScopeWatchImportOneVisibleSummaryAndMail(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "空间")
	watchScope(f, root, "space", true)
	box := f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
	importWatchPages(f, 3)
	var pages []Page
	f.request(f.admin, "GET", "/api/pages?space=1", 200, nil, &pages)
	if len(pages) != 4 {
		t.Fatal(pages)
	}
	for _, p := range pages {
		if p.ID != root.ID {
			setPermissionRows(f, p, "none")
			break
		}
	}
	releaseWatches(f)
	alerts := watchInbox(f)
	if len(alerts) != 1 || alerts[0].Page != 0 || alerts[0].Detail != "import" || alerts[0].Request != 2 || alerts[0].Title != "知识库" {
		t.Fatalf("bad import summary %+v", alerts)
	}
	body := checkAccountNotice(t, box, "member@example.test", "知识库", "机密页")
	if strings.Count(body, "?notice=pageWatch-") != 1 || !strings.Contains(body, "2 个页面") {
		t.Fatal(body)
	}
	f.request(f.member, "POST", fmt.Sprintf("/api/notifications/pageWatch/%d/read", alerts[0].ID), 200, nil, nil)
	if got := watchInbox(f); len(got) != 1 || !got[0].Seen {
		t.Fatalf("read import digest: %+v", got)
	}
}

func TestScopeWatchUpgradeKeepsDirectWatchAndQueuedMail(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	p := f.page(1, 0, "历史单页订阅")
	f.request(f.member, "PUT", p.api()+"/watch", 200, map[string]bool{"watching": true}, nil)
	f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
	version := capturePageWatchEdit(f, &p, "升级前已保存", time.Now().Add(24*time.Hour))
	removed := f.page(1, 0, "升级前已删除")
	watchScope(f, removed, "page", true)
	capturePageWatchEdit(f, &removed, "作废", time.Now().Add(24*time.Hour))
	// Restore the original digest shape and triggers as on a prior install.
	if _, err := f.app.db.Exec(`DROP TRIGGER leave_space_watches;
        DROP TRIGGER trash_page_watches; DROP TRIGGER trash_space_watches;
        DROP INDEX page_watch_batches;
        ALTER TABLE page_watch_digests DROP COLUMN retained;
        ALTER TABLE page_watch_digests DROP COLUMN batch;
        ALTER TABLE page_watch_digests DROP COLUMN updates;
        ALTER TABLE page_watch_digests DROP COLUMN added;`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PATCH", removed.api(), 200, map[string]bool{"deleted": true}, nil)
	for range 2 {
		if err := f.app.Close(); err != nil {
			t.Fatal(err)
		}
		f.start()
		var count int
		if err := f.app.db.QueryRow(`SELECT count(*) FROM notification_outbox o JOIN page_watch_digests d ON o.alert_id=d.id AND o.user_id=d.user_id
            WHERE o.kind='pageWatch' AND o.user_id=? AND d.to_history_id=?`, id, version).Scan(&count); err != nil || count != 1 {
			t.Fatalf("lost or duplicate mail: %v count=%d", err, count)
		}
		var status scopeWatchResponse
		f.request(f.member, "GET", p.api()+"/watch", 200, nil, &status)
		if !status.Page || !status.Watching {
			t.Fatalf("lost old watch: %+v", status)
		}
	}
	f.request(f.admin, "PATCH", removed.api(), 200, map[string]bool{"deleted": false}, nil)
	var queued int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='pageWatch' AND user_id=?", id).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("mail revived on restore: %v, queued %d", err, queued)
	}
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": false}, nil)
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 1 || got[0].To != version || got[0].From == 0 {
		t.Fatalf("lost prior version range: %+v", got)
	}
}

func TestScopeWatchHiddenParentAndLifecycle(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	parent := f.page(1, 0, "上级机密")
	child := f.page(1, parent.ID, "可见下级")
	watchScope(f, parent, "tree", true)
	setPermissionRows(f, child, "view")
	setPermissionRows(f, parent, "none")
	var status scopeWatchResponse
	f.request(f.member, "GET", child.api()+"/watch", 200, nil, &status)
	if status.Watching || len(status.Inherited) != 0 {
		t.Fatalf("leaked parent: %+v", status)
	}
	setPermissionRows(f, parent, "view")
	f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
	check := func(count int) {
		t.Helper()
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=? AND kind='pageWatch'", id).Scan(&n); err != nil || n != count {
			t.Fatalf("queued %d expected %d error %v", n, count, err)
		}
	}
	watchScope(f, parent, "space", true)
	capturePageWatchEdit(f, &child, "正式更新", time.Now())
	check(1)
	watchScope(f, parent, "space", false)
	check(1)
	watchScope(f, child, "mute", true)
	check(0)
	watchScope(f, child, "mute", false)
	capturePageWatchEdit(f, &child, "将删除", time.Now())
	check(1)
	f.request(f.admin, "PATCH", child.api(), 200, map[string]bool{"deleted": true}, nil)
	check(0)
	watchScope(f, parent, "space", true)
	f.page(1, parent.ID, "退出前")
	check(1)
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE space_id=1 AND user_id=?", id); err != nil {
		t.Fatal(err)
	}
	check(0)
	f.addSpaceMember(1, id)
	status = scopeWatchResponse{}
	f.request(f.member, "GET", parent.api()+"/watch", 200, nil, &status)
	if status.Watching || status.Space || status.Tree {
		t.Fatalf("rejoined with stale subscriptions %+v", status)
	}
}

func TestScopeWatchDeliveryRejectsStaleQueue(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "目录")
	watchScope(f, root, "tree", true)
	_ = f.page(1, root.ID, "已失效")
	// A stale queue can survive an earlier server version. Delivery itself
	// must check the active scope even when mutation-time cleanup did not run.
	if _, err := f.app.db.Exec("DELETE FROM page_tree_watches WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	releaseWatches(f)
	if got := watchInbox(f); len(got) > 0 {
		t.Fatalf("stale watch reached inbox %+v", got)
	}
}

func TestScopeWatchTemplatePublicationIsNotAnImport(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	parent := f.page(1, 0, "模板的上级")
	watchScope(f, parent, "tree", true)
	cmd := map[string]any{"userId": 1, "space": 1, "parent": parent.ID, "template": "incident", "name": "故障处理"}
	var result templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &result)
	cmd["token"] = result.Token
	f.request(f.admin, "POST", templatePath, 201, cmd, &result)
	releaseWatches(f)
	if alerts := watchInbox(f); len(alerts) != 1 || alerts[0].Page != result.Root || alerts[0].Detail != "added" {
		t.Fatalf("template should be a new child: %+v", alerts)
	}
}

func TestScopeWatchExpectedAccount(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	path := f.page(1, 0, "账号切换").api() + "/watch"
	f.request(f.member, "GET", path+"?userId=1", 404, nil, nil)
	f.request(f.member, "PUT", path, 404, map[string]any{"userId": 1, "scope": "space", "watching": true}, nil)
	var status scopeWatchResponse
	f.request(f.member, "GET", fmt.Sprintf("%s?userId=%d", path, id), 200, nil, &status)
	if status.Watching {
		t.Fatal("stale tab changed the current user")
	}
	f.request(f.member, "PUT", path, 200, map[string]bool{"watching": true}, &status)
	if !status.Page {
		t.Fatal("legacy subscriber without account id failed")
	}
}

func TestScopeWatchRetryImportAfterFirstItemLost(t *testing.T) {
	for _, action := range []string{"delete", "mute", "revoke"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			user := f.addAccountTestMember()
			f.allowDefaultPages(user, "view")
			watchScope(f, f.page(1, 0, "空间"), "space", true)
			f.configureAccountMail()
			f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageWatch": true}, nil)
			importWatchPages(f, 2)
			// The digest has become available but its first SMTP attempt
			// failed. Keep retries off the background worker during this test.
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec(`UPDATE page_watch_digests SET available_at=unixepoch()-1;
                UPDATE notification_outbox SET attempts=1,due=unixepoch()+3600 WHERE kind='pageWatch'`); err != nil {
				t.Fatal(err)
			}
			var first Page
			if err = tx.QueryRow("SELECT page_id FROM page_watch_digests ORDER BY id LIMIT 1").Scan(&first.ID); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			switch action {
			case "delete":
				f.request(f.admin, "PATCH", first.api(), 200, map[string]bool{"deleted": true}, nil)
			case "mute":
				watchScope(f, first, "mute", true)
			case "revoke":
				setPermissionRows(f, first, "none")
			}
			d := delivery{kind: "pageWatch", user: user}
			if err = f.app.db.QueryRow("SELECT id,alert_id FROM notification_outbox WHERE user_id=? AND kind='pageWatch'", user).Scan(&d.id, &d.alert); err != nil {
				t.Fatal(err)
			}
			ids, _, items, err := f.app.deliveryBatch(t.Context(), d)
			if err != nil || len(ids) != 1 || len(items) != 1 || items[0].Request != 1 || items[0].Detail != "import" {
				t.Fatalf("lost retry: ids=%v, alerts=%+v, err=%v", ids, items, err)
			}
			var opened notification
			f.request(f.member, "GET", fmt.Sprintf("/api/notifications/pageWatch/%d", items[0].ID), 200, nil, &opened)
			if opened.Request != 1 || opened.Page != 0 || opened.Title != "知识库" {
				t.Fatalf("invalid retry link %+v", opened)
			}
		})
	}
}

func TestScopeWatchFirstEditOnNextDayIsAnUpdate(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	source := f.page(1, 0, "原文档")
	capturePageWatchEdit(f, &source, "已有正文", time.Now())
	watchScope(f, source, "space", true)
	empty := f.page(1, 0, "新建空页")
	var copied Page
	f.request(f.admin, "POST", source.api()+"/copy", 201, bulkDestination{Space: 1}, &copied)
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET day='2020-01-01',available_at=1"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Page{empty, copied} {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: "<p>首次编辑</p>"}, nil)
	}
	releaseWatches(f)
	alerts := watchInbox(f)
	if len(alerts) != 4 {
		t.Fatal(alerts)
	}
	for _, alert := range alerts {
		if (alert.Day == "2020-01-01") != (alert.Detail == "added") || alert.From != 0 || alert.To != 0 {
			t.Fatalf("unexpected first-edit digest: %+v", alert)
		}
	}
}

func TestScopeWatchPrunesOnlyChangedPageOrBranch(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "view")
	root := f.page(1, 0, "目录")
	watchScope(f, root, "tree", true)
	first := f.page(1, root.ID, "甲")
	_ = f.page(1, root.ID, "乙")
	other := f.page(1, 0, "其他目录")
	watchScope(f, other, "tree", true)
	_ = f.page(1, other.ID, "范围外")
	// A stale row elsewhere in the same space must never be examined or
	// changed by a mute or an unsubscribe in this branch.
	if _, err := f.app.db.Exec("DELETE FROM page_tree_watches WHERE page_id=?", other.ID); err != nil {
		t.Fatal(err)
	}
	check := func(n int) {
		t.Helper()
		var count int
		if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_digests WHERE user_id=?", id).Scan(&count); err != nil || count != n {
			t.Fatalf("unrelated page touched: %v, got %d digests, want %d", err, count, n)
		}
	}
	watchScope(f, first, "mute", true)
	check(2)
	watchScope(f, root, "tree", false)
	check(1)
}
