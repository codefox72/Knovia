package knovia

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestPageWatchCollectsOneRangePerUserAndCalendarDay(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	p := f.page(1, 0, "更新记录")
	path := p.api() + "/watch"
	watch := func(client *http.Client, watching bool) {
		t.Helper()
		var status pageWatchStatus
		f.request(client, "PUT", path, 200, pageWatchStatus{Watching: watching}, &status)
		if status.Watching != watching {
			t.Fatalf("watch status %+v, wanted %v", status, watching)
		}
	}
	list := func(client *http.Client) []notification {
		t.Helper()
		var alerts []notification
		f.request(client, "GET", "/api/notifications", 200, nil, &alerts)
		return excludingMembershipAlerts(alerts)
	}
	local := time.Now().In(pageWatchTimeZone)
	day := time.Date(local.Year(), local.Month(), local.Day()-2, 0, 0, 0, 0, pageWatchTimeZone)
	baseline := capturePageWatchEdit(f, &p, "原有正文", day.Add(-time.Second))
	f.request(browser(t), "GET", path, 401, nil, nil)
	f.request(f.member, "GET", path, 404, nil, nil)
	f.request(f.member, "PUT", path, 404, pageWatchStatus{Watching: true}, nil)
	f.allowDefaultPages(member, "view")
	var status pageWatchStatus
	f.request(f.member, "GET", path, 200, nil, &status)
	if status.Watching {
		t.Fatal("viewer started out watching")
	}
	f.request(f.member, "PUT", path, 400, map[string]any{}, nil)
	watch(f.member, true)
	watch(f.member, true)
	if alerts := list(f.member); len(alerts) != 0 {
		t.Fatalf("watching emitted historical activity: %+v", alerts)
	}
	first := capturePageWatchEdit(f, &p, "当天第一次修改", day.Add(time.Hour))
	watch(f.admin, true)
	last := capturePageWatchEdit(f, &p, "当天最后一次修改", day.AddDate(0, 0, 1).Add(-time.Second))
	watch(f.admin, false)
	next := capturePageWatchEdit(f, &p, "次日第一次修改", day.AddDate(0, 0, 1))
	alerts := list(f.member)
	if len(alerts) != 2 {
		t.Fatalf("expected two daily summaries, got %+v", alerts)
	}
	assertRange := func(alert notification, from, to int64, day time.Time) {
		t.Helper()
		if alert.Kind != "pageWatch" || alert.Page != p.ID || alert.Title != p.Title || alert.Day != day.Format(time.DateOnly) ||
			alert.Created != day.AddDate(0, 0, 1).Unix() || alert.From != from || alert.To != to || alert.Seen {
			t.Fatalf("unexpected digest %+v, wanted range %d to %d for %s", alert, from, to, day)
		}
	}
	assertRange(alerts[1], baseline, last, day)
	assertRange(alerts[0], last, next, day.AddDate(0, 0, 1))
	if _, err := f.app.db.Exec(`WITH RECURSIVE extra(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM extra WHERE n<105)
		INSERT INTO history(page_id,author_id,title,html,body,state,revision)
		SELECT p.id,1,p.title,'','','',p.revision+n+100 FROM pages p CROSS JOIN extra WHERE p.id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	var normal []Version
	f.request(f.member, "GET", p.api()+"/history", 200, nil, &normal)
	if len(normal) != 100 || normal[len(normal)-1].ID <= next {
		t.Fatalf("normal history should exclude the old digest range after 105 newer snapshots: %+v", normal)
	}
	var compare struct{ Versions []Version }
	link := fmt.Sprintf("%s/history?compare=1&from=%d&to=%d", p.api(), baseline, last)
	f.request(f.member, "GET", link, 200, nil, &compare)
	if len(compare.Versions) != 3 || compare.Versions[0].ID != last || compare.Versions[1].ID != first || compare.Versions[2].ID != baseline {
		t.Fatalf("digest lost its earlier history interval: %+v", compare.Versions)
	}
	f.request(f.admin, "GET", link, 404, nil, nil)
	f.request(f.member, "GET", fmt.Sprintf("%s/history?compare=1&from=%d&to=%d", p.api(), baseline, next), 404, nil, nil)
	adminAlerts := list(f.admin)
	if len(adminAlerts) != 1 {
		t.Fatalf("unwatch should preserve recorded activity and stop later accumulation: %+v", adminAlerts)
	}
	assertRange(adminAlerts[0], first, last, day)
	watch(f.member, false)
	watch(f.member, false)
	_ = capturePageWatchEdit(f, &p, "取消关注后的修改", day.AddDate(0, 0, 1).Add(time.Hour))
	if current := list(f.member); len(current) != 2 || current[0].To != next {
		t.Fatalf("unwatch extended the digest: %+v", current)
	}
	f.request(f.member, "GET", path, 200, nil, &status)
	if status.Watching {
		t.Fatal("unwatch did not persist")
	}
	var unread struct{ Unread bool }
	f.request(f.member, "GET", "/api/notifications/unread", 200, nil, &unread)
	if !unread.Unread {
		t.Fatal("available watch updates did not light the badge")
	}
	f.request(f.member, "POST", fmt.Sprintf("/api/notifications/pageWatch/%d/read", alerts[0].ID), 200, nil, nil)
	latestAlerts := list(f.member)
	if len(latestAlerts) != 2 || latestAlerts[0].ID != alerts[1].ID || latestAlerts[0].Seen || latestAlerts[1].ID != alerts[0].ID || !latestAlerts[1].Seen {
		t.Fatalf("individual read did not mark just the selected digest: %+v", latestAlerts)
	}
	f.request(f.member, "POST", "/api/notifications", 200, nil, nil)
	f.request(f.member, "GET", "/api/notifications/unread", 200, nil, &unread)
	if unread.Unread {
		t.Fatal("mark all read left an unread digest")
	}
}

func TestTimedPageWatchDigestWaitsAndRespectsCurrentPageRights(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	f.request(f.member, "POST", "/api/notifications", 200, nil, nil)
	p := f.page(1, 0, "页面关注权限")
	f.request(f.member, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>已保存，尚未快照</p>"}, &p)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	var id, storedDate int64
	if err := f.app.db.QueryRow(`SELECT id,available_at FROM page_watch_digests WHERE page_id=? AND user_id=?`, p.ID, member).Scan(&id, &storedDate); err != nil {
		t.Fatal(err)
	}
	local := time.Unix(storedDate, 0).In(pageWatchTimeZone)
	if local.Hour() != 0 || local.Minute() != 0 || local.Second() != 0 {
		t.Fatalf("digest delivery is not midnight Shanghai time: %s", local)
	}
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()+3600 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	check := func(expectVisible bool) {
		t.Helper()
		var alerts []notification
		var unread struct{ Unread bool }
		f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
		alerts = excludingMembershipAlerts(alerts)
		f.request(f.member, "GET", "/api/notifications/unread", 200, nil, &unread)
		if (len(alerts) == 1) != expectVisible || unread.Unread != expectVisible || expectVisible && (alerts[0].ID != id || alerts[0].Seen) {
			t.Fatalf("visible=%v, got %+v, unread=%v", expectVisible, alerts, unread.Unread)
		}
	}
	check(false)
	f.request(f.member, "POST", "/api/notifications", 200, nil, nil)
	f.request(f.member, "POST", fmt.Sprintf("/api/notifications/pageWatch/%d/read", id), 200, nil, nil)
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()-1 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	check(true)
	setPermissionRows(f, p, "none")
	check(false)
	f.request(f.member, "GET", p.api()+"/watch", 404, nil, nil)
	f.request(f.member, "GET", p.api()+"/history?compare=1", 404, nil, nil)
	setPermissionRows(f, p, "view")
	check(true)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	check(false)
}

func TestPageWatchStartsAfterEditsPendingBeforeSubscription(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "view")
	p := f.page(1, 0, "关注前已有编辑")
	baseline := capturePageWatchEdit(f, &p, "已有快照", time.Now())
	path := p.api() + "/watch"
	f.request(f.admin, "PUT", path, 200, pageWatchStatus{Watching: true}, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision,
		HTML: "<p>关注前已经保存</p>"}, &p)
	f.request(f.admin, "PUT", path, 200, pageWatchStatus{Watching: true}, nil)
	var pending bool
	if err := f.app.db.QueryRow("SELECT EXISTS(SELECT 1 FROM history_pending WHERE page_id=?)", p.ID).Scan(&pending); err != nil || !pending {
		t.Fatalf("an existing subscriber's repeated PUT consumed pending history: pending=%v, err=%v", pending, err)
	}
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 || versions[0].ID != baseline {
		t.Fatalf("an existing subscriber's repeated PUT wrote a snapshot: %+v", versions)
	}

	f.request(f.member, "PUT", path, 200, pageWatchStatus{Watching: true}, nil)
	f.request(f.member, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 2 || versions[0].HTML != "<p>关注前已经保存</p>" || versions[1].ID != baseline {
		t.Fatalf("first subscription did not capture the saved baseline once: %+v", versions)
	}
	pinned := versions[0].ID
	if err := f.app.flushHistory(t.Context(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()-1 WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	var alerts []notification
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 1 || alerts[0].From != baseline || alerts[0].To != pinned {
		t.Fatalf("existing subscriber missed the pending changes: %+v", alerts)
	}
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 0 {
		t.Fatalf("new subscriber received edits saved before subscribing: %+v", alerts)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision,
		HTML: "<p>关注后新的保存</p>"}, &p)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(15*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	var from, to int64
	if err := f.app.db.QueryRow(`SELECT from_history_id,to_history_id FROM page_watch_digests WHERE page_id=? AND user_id=?`,
		p.ID, member).Scan(&from, &to); err != nil || from != pinned || to <= pinned {
		t.Fatalf("new subscriber's digest did not start at subscription baseline: from=%d, to=%d, err=%v", from, to, err)
	}
}

func TestPageWatchRecordsReviewPublicationOnly(t *testing.T) {
	f := setupFixture(t)
	reviewer := f.addAccountTestMember()
	f.allowDefaultPages(reviewer, "edit")
	p := f.page(1, 0, "正式文档关注")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>原正式版本</p>"}, &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer}, nil)
	f.request(f.member, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch,
		"title": p.Title, "html": "<p>拟发布修订</p>",
	}, &draft)
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", User: reviewer, DraftID: draft.DraftID, Revision: draft.Revision,
	}, &status)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_digests WHERE page_id=?", p.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("draft activity created %d watch digests: %v", count, err)
	}
	var alerts []notification
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 1 || alerts[0].Kind != "reviewRequest" || alerts[0].Draft != draft.DraftID {
		t.Fatalf("reviewer did not get the request for this draft: %+v", alerts)
	}
	setPermissionRows(f, p, "view")
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 0 {
		t.Fatalf("viewer saw an alert for an inaccessible draft: %+v", alerts)
	}
	setPermissionRows(f, p, "edit")
	f.request(f.member, "POST", review+"/actions", 200, pageReviewAction{
		Action: "publish", DraftID: draft.DraftID, Revision: status.Draft.Revision,
	}, nil)
	if _, err := f.app.db.Exec("UPDATE page_watch_digests SET available_at=unixepoch()-1 WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 2 || alerts[0].Kind != "pageWatch" || alerts[0].Draft != 0 || alerts[0].Seen ||
		alerts[1].Kind != "reviewRequest" || !alerts[1].Seen || alerts[1].Round != status.Draft.Round.ID {
		t.Fatalf("expected one unread official digest and the resolved original request: %+v", alerts)
	}
	var comparison struct{ Versions []Version }
	path := fmt.Sprintf("%s/history?compare=1&from=%d&to=%d", p.api(), alerts[0].From, alerts[0].To)
	f.request(f.member, "GET", path, 200, nil, &comparison)
	if len(comparison.Versions) != 2 || comparison.Versions[0].HTML != "<p>拟发布修订</p>" || comparison.Versions[1].HTML != "<p>原正式版本</p>" {
		t.Fatalf("digest endpoints were not the two official versions: %+v", comparison.Versions)
	}
}

func capturePageWatchEdit(f *fixture, page *Page, body string, created time.Time) int64 {
	f.t.Helper()
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Revision: page.Revision,
		Body: body, HTML: "<p>" + body + "</p>"}, page)
	tx, err := f.app.db.BeginTx(f.t.Context(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback()
	if err = captureHistory(tx, page.ID, 1); err != nil {
		f.t.Fatal(err)
	}
	var id int64
	if err = tx.QueryRow("UPDATE history SET created=? WHERE page_id=? AND revision=? RETURNING id",
		created.Unix(), page.ID, page.Revision).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = recordPageWatchSnapshot(tx, page.ID); err != nil {
			f.t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
	return id
}
