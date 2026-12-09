package wiki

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
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{
		"action": "user", "email": "editor@example.test", "name": "同事", "password": "editor secret",
	}, nil)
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
