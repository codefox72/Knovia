package knovia

import (
	"testing"
	"time"
)

func TestHistorySettingsAndTimedSnapshots(t *testing.T) {
	f := setupFixture(t)
	var settings historyConfig
	f.request(f.admin, "GET", "/api/admin/history", 200, nil, &settings)
	if settings.IntervalMinutes != 10 || settings.IdleMinutes != 5 {
		t.Fatalf("default history settings: %+v", settings)
	}
	f.request(f.admin, "PUT", "/api/admin/history", 400, historyConfig{IntervalMinutes: 0}, nil)
	f.addTestMember("editor@example.test", "同事", "editor secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, credentials{Email: "editor@example.test", Password: "editor secret"}, nil)
	f.request(f.member, "PUT", "/api/admin/history", 403, historyConfig{IntervalMinutes: 20}, nil)
	page := f.page(1, 0, "版本间隔")
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: "<p>初稿</p>"}, &page)
	var checkpoint int64
	if err := f.app.db.QueryRow("SELECT created FROM history WHERE page_id=?", page.ID).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>第二稿</p>"}, &page)
	f.request(f.member, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>第三稿</p>"}, &page)
	var comparison struct {
		Versions               []Version
		Current                Page
		CurrentEditors         []historyEditor
		CurrentEditorsComplete bool
	}
	f.request(f.admin, "GET", page.api()+"/history?compare=1", 200, nil, &comparison)
	if len(comparison.Versions) != 1 || len(comparison.CurrentEditors) != 2 || !comparison.CurrentEditorsComplete || comparison.Current.Revision != page.Revision {
		t.Fatalf("missing contributors or incorrect current revision: %+v", comparison)
	}

	// Simulate continuous editing past the idle cutoff so the periodic timer wins.
	if _, err := f.app.db.Exec("UPDATE history_pending SET first_edit=?,last_edit=? WHERE page_id=?", checkpoint+1, checkpoint+8*60, page.ID); err != nil {
		t.Fatal(err)
	}
	check := func(at int64, count int) []Version {
		t.Helper()
		if err := f.app.flushHistory(t.Context(), at); err != nil {
			t.Fatal(err)
		}
		var versions []Version
		f.request(f.admin, "GET", page.api()+"/history", 200, nil, &versions)
		if len(versions) != count {
			t.Fatalf("got %d snapshots at %d, want %d", len(versions), at, count)
		}
		return versions
	}
	check(checkpoint+599, 1)
	versions := check(checkpoint+600, 2)
	if versions[0].Revision != page.Revision || !versions[0].EditorsComplete ||
		len(versions[0].Editors) != 2 || versions[0].Editors[0].Name != "管理员" || versions[0].Editors[1].Name != "同事" {
		t.Fatalf("snapshot lost its editors: %+v", versions[0])
	}

	f.request(f.admin, "PUT", "/api/admin/history", 200, historyConfig{IntervalMinutes: 20}, &settings)
	f.request(f.member, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>收尾</p>"}, &page)
	var lastEdit int64
	if err := f.app.db.QueryRow("SELECT last_edit FROM history_pending WHERE page_id=?", page.ID).Scan(&lastEdit); err != nil {
		t.Fatal(err)
	}
	check(lastEdit+299, 2)
	versions = check(lastEdit+300, 3)
	if versions[0].HTML != "<p>收尾</p>" || len(versions[0].Editors) != 1 || versions[0].Editors[0].Name != "同事" {
		t.Fatalf("idle snapshot: %+v", versions[0])
	}
	check(lastEdit+600, 3)

	// If the page returns to the saved version before the deadline, drop the pending snapshot.
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>取消这次改动</p>"}, &page)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>收尾</p>"}, &page)
	check(time.Now().Add(10*time.Minute).Unix(), 3)
}

func TestOverdueHistorySurvivesRestart(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "重启后快照")
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: "<p>已存</p>"}, &page)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Revision: page.Revision, Title: page.Title, HTML: "<p>待生成快照</p>"}, &page)
	if _, err := f.app.db.Exec("UPDATE history_pending SET first_edit=unixepoch()-301,last_edit=unixepoch()-301 WHERE page_id=?", page.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var versions []Version
		f.request(f.admin, "GET", page.api()+"/history", 200, nil, &versions)
		if len(versions) == 2 && versions[0].Revision == page.Revision && len(versions[0].Editors) == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("overdue history was not captured after restart")
}

func TestForcedHistorySnapshotPreservesPendingWatchChanges(t *testing.T) {
	for _, action := range []string{"source", "restore"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "关注与强制快照")
			f.request(f.admin, "PUT", p.api(), 200, saveInput{
				Title: p.Title, HTML: "<p>起始版本</p>", Body: "起始版本",
			}, &p)
			var baseline []Version
			f.request(f.admin, "GET", p.api()+"/history", 200, nil, &baseline)
			f.request(f.admin, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)

			f.request(f.admin, "PUT", p.api(), 200, saveInput{
				Revision: p.Revision, Epoch: p.Epoch, Title: p.Title, HTML: "<p>待快照修改</p>", Body: "待快照修改",
			}, &p)
			pendingRevision := p.Revision
			if action == "source" {
				f.request(f.admin, "PUT", p.api(), 200, saveInput{
					Revision: p.Revision, Epoch: p.Epoch, Title: p.Title, HTML: "<p>源码保存</p>", Body: "源码保存", Source: true,
				}, &p)
			} else {
				f.request(f.admin, "POST", p.api()+"/restore", 200, map[string]int64{"id": baseline[0].ID}, &p)
			}

			assertDigest := func(expectedRevision int64) {
				t.Helper()
				var from, to int64
				err := f.app.db.QueryRow(`SELECT min(prior.revision),max(next.revision) FROM page_watch_digests d
					JOIN history prior ON prior.id=d.from_history_id JOIN history next ON next.id=d.to_history_id
					WHERE d.page_id=? AND d.user_id=1`, p.ID).Scan(&from, &to)
				if err != nil || from != baseline[0].Revision || to != expectedRevision {
					t.Fatalf("wanted digest from %d to %d, got from=%d to=%d err=%v", baseline[0].Revision, expectedRevision, from, to, err)
				}
			}
			assertDigest(pendingRevision)
			if err := f.app.flushHistory(t.Context(), time.Now().Add(15*time.Minute).Unix()); err != nil {
				t.Fatal(err)
			}
			assertDigest(p.Revision)
		})
	}
}

func TestForcedHistorySnapshotKeepsIdenticalRevisionWithoutWatchDigest(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "保留源码保存前的版本")
	original := saveInput{Title: p.Title, HTML: "<p>原文</p>", Body: "原文"}
	f.request(f.admin, "PUT", p.api(), 200, original, &p)
	f.request(f.admin, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
	original.Revision = p.Revision
	original.State = "AQ=="
	f.request(f.admin, "PUT", p.api(), 200, original, &p)
	pinnedRevision := p.Revision
	f.request(f.admin, "PUT", p.api(), 200, saveInput{
		Revision: p.Revision, Epoch: p.Epoch, Title: p.Title, HTML: "<p>源码保存</p>", Body: "源码保存", Source: true,
	}, &p)
	var historyCount, digestCount int
	err := f.app.db.QueryRow(`SELECT (SELECT count(*) FROM history WHERE page_id=? AND revision=?),
		(SELECT count(*) FROM page_watch_digests WHERE page_id=?)`, p.ID, pinnedRevision, p.ID).Scan(&historyCount, &digestCount)
	if err != nil || historyCount != 1 || digestCount != 0 {
		t.Fatalf("equivalent forced checkpoint had history=%d digests=%d err=%v", historyCount, digestCount, err)
	}
}
