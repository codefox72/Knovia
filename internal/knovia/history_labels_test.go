package knovia

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

type namedSnapshot struct {
	ID, Revision int64
	HTML         string
	Label        struct {
		Name, Description string
		Revision          int64
		Retained          bool
	}
}

func TestHistoryLabelPermissionsAndIdentity(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.addSpaceMember(1, id)
	p := f.page(1, 0, "交付")
	other := f.page(1, 0, "另一页")
	path := p.api() + "/history/label"
	change := map[string]any{"userId": id, "current": p.Revision, "name": " 现场验收 ", "description": " 重要说明 "}
	f.request(f.member, "PUT", path, 404, change, nil) // History alone.
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(9,1,'Custom','','["properties"]');
 UPDATE spaces SET default_role='set:9' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "PUT", path, 404, change, nil) // Properties alone.
	if _, err := f.app.db.Exec(`UPDATE permission_sets SET abilities='["properties","history"]' WHERE id=9`); err != nil {
		t.Fatal(err)
	}
	var created namedSnapshot
	f.request(f.member, "PUT", path, 200, change, &created)
	if created.ID == 0 || created.Label.Revision != 1 {
		t.Fatal(created)
	}
	link := fmt.Sprintf("%s/history?version=%d", p.api(), created.ID)
	for _, invalid := range []string{"0", "-1", "not-a-number", "999999999999999999999999999", "1&version=2"} {
		f.request(f.admin, "GET", p.api()+"/history?version="+invalid, 404, nil, nil)
	}
	var versions []namedSnapshot
	f.request(f.admin, "GET", link, 200, nil, &versions)
	if len(versions) != 1 || versions[0].Label.Name != "现场验收" || versions[0].Label.Description != "重要说明" {
		t.Fatal(versions)
	}
	rename := map[string]any{"userId": id, "id": created.ID, "labelRevision": 1, "name": "交付", "retain": true}
	f.request(f.member, "PUT", path, 404, rename, nil)
	f.request(f.member, "PUT", other.api()+"/history/label", 404, rename, nil)
	f.request(f.member, "PUT", other.api()+"/history/label", 200, change, nil)
	delete(rename, "retain")
	var result namedSnapshot
	f.request(f.member, "PUT", path, 200, rename, &result)
	if result.ID != created.ID || result.Label.Name != "交付" {
		t.Fatal(result)
	}
	f.request(f.member, "PUT", path, 409, rename, nil)
	for _, bad := range []string{"  ", strings.Repeat("界", 81), "x\ny"} {
		f.request(f.admin, "PUT", path, 400, map[string]any{"userId": 1, "id": created.ID, "labelRevision": 2, "name": bad}, nil)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>新内容</p>", Revision: p.Revision}, &p)
	f.request(f.member, "PUT", path, 409, change, nil) // Official page advanced.
	f.request(f.member, "PUT", path, 409, map[string]any{"userId": id, "current": p.Revision, "name": " 交付 "}, nil)
	f.request(f.member, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 || versions[0].Label.Name != "交付" {
		t.Fatal("duplicate left a snapshot", versions)
	}
	if _, err := f.app.db.Exec(`UPDATE permission_sets SET abilities='["properties"]' WHERE id=9`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "GET", link, 404, nil, nil)
	f.request(f.member, "PUT", path, 404, rename, nil)
	var failures int
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE actor_id=? AND action='history.label.update' AND result='rejected'`, id).Scan(&failures); err != nil || failures != 1 {
		t.Fatal(failures, err)
	}
}

func TestHistoryLabelUsesOnlyOfficialContent(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "正式页")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>正式内容</p>"}, &p)
	reviewer := f.addAccountTestMember()
	f.allowDefaultPages(reviewer, "edit")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft struct {
		Page
		DraftID int64
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "草稿标题", "html": "<p>私有草稿</p>"}, &draft)
	var saved namedSnapshot
	f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"userId": 1, "current": p.Revision, "name": "交付", "html": draft.HTML}, &saved)
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 || versions[0].ID != saved.ID || versions[0].HTML != p.HTML || versions[0].Title != p.Title {
		t.Fatal(versions)
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	if draft.HTML != "<p>私有草稿</p>" {
		t.Fatal(draft.HTML)
	}
}

func TestHistoryLabelRetentionAndPermalinkBeyondLatestHundred(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "保留")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "说明.txt", []byte("record")), &file)
	save := func(html string) {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html, Revision: p.Revision, Epoch: p.Epoch}, &p)
	}
	save("<p>开始</p>")
	save(`<p><a href="` + file["url"] + `">验收文件</a></p>`)
	path := p.api() + "/history/label"
	var saved namedSnapshot
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "current": p.Revision, "name": "首发", "retain": true}, &saved)
	save("<p>以后</p>")
	if _, err := f.app.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<100)
 INSERT INTO history(page_id,author_id,title,html,body,state,revision)
 SELECT ?,1,'later','','','',?+n FROM seq`, p.ID, p.Revision); err != nil {
		t.Fatal(err)
	}
	var listed struct{ Versions, OlderLabels []namedSnapshot }
	f.request(f.admin, "GET", p.api()+"/history?compare=1", 200, nil, &listed)
	if len(listed.Versions) != 100 || len(listed.OlderLabels) != 1 || listed.OlderLabels[0].ID != saved.ID || listed.OlderLabels[0].HTML != "" {
		t.Fatal("lost lightweight link to older named version")
	}
	link := fmt.Sprintf("%s/history?version=%d", p.api(), saved.ID)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "id": saved.ID, "labelRevision": 1, "remove": true}, nil)
	settings := f.usage().Settings
	settings.HistoryDays = 1
	f.saveStorage(map[string]any{"settings": settings})
	expire := func() {
		if err := f.app.expireHistory(time.Now().Add(72 * time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	var versions []namedSnapshot
	f.request(f.admin, "GET", link, 200, nil, &versions)
	if len(versions) != 1 || !versions[0].Label.Retained || versions[0].Label.Name != "" || !strings.Contains(versions[0].HTML, "验收文件") {
		t.Fatal(versions)
	}
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
	if _, err := f.app.db.Exec("INSERT INTO page_watches VALUES(?,1,?)", p.ID, saved.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "id": saved.ID, "labelRevision": 2, "retain": false}, nil)
	expire()
	f.request(f.admin, "GET", link, 200, nil, nil)
	if _, err := f.app.db.Exec("DELETE FROM page_watches"); err != nil {
		t.Fatal(err)
	}
	expire()
	f.request(f.admin, "GET", link, 404, nil, nil)
}

func TestHistoryLabelAuditAndSnapshotAtomicity(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "审计")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>正式版</p>"}, &p)
	f.request(f.admin, "PUT", p.api()+"/watch", 200, pageWatchStatus{Watching: true}, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>正式修订</p>", Revision: p.Revision}, &p)
	path := p.api() + "/history/label"
	change := map[string]any{"userId": 1, "current": p.Revision, "name": "sensitive", "description": "sensitive", "retain": true}
	if _, err := f.app.db.Exec(`CREATE TRIGGER fail_history_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'offline'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", path, 500, change, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM history_pending WHERE page_id=?", p.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err := f.app.db.Exec("DROP TRIGGER fail_history_audit"); err != nil {
		t.Fatal(err)
	}
	var v namedSnapshot
	f.request(f.admin, "PUT", path, 200, change, &v)
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE actor_id=1 AND space_id=1 AND source='web'
 AND object_type='history' AND object_id=? AND action='history.label.update' AND result='success'
 AND fields='name,description,retention' AND request_id<>''`, v.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "id": v.ID, "labelRevision": 1, "name": "renamed"}, nil)
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_digests WHERE to_history_id=?", v.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("watch should only record the official content change", count, err)
	}
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 2 || len(versions[0].Editors) != 1 || versions[0].HTML != "<p>正式修订</p>" {
		t.Fatal(versions)
	}
}

func TestHistoryLabelImportedRevisionCollision(t *testing.T) {
	for _, mode := range []string{"document", "title"} {
		t.Run(mode, func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "正式标题")
			save := func(html string) {
				f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html, Revision: p.Revision, Epoch: p.Epoch}, &p)
			}
			save("<p>导入快照</p>")
			var oldID int64
			if err := f.app.db.QueryRow("SELECT id FROM history WHERE page_id=?", p.ID).Scan(&oldID); err != nil {
				t.Fatal(err)
			}
			save("<p>当前正式正文</p>")
			// Imported document revisions can collide with local counters. A title-only
			// collision can even point to the same stored document as the official page.
			if _, err := f.app.db.Exec("UPDATE history SET revision=? WHERE id=?", p.Revision, oldID); err != nil {
				t.Fatal(err)
			}
			if mode == "title" {
				if _, err := f.app.db.Exec(`UPDATE history SET title='导入时的标题' WHERE id=?1;
  UPDATE history_documents SET version=(SELECT version FROM page_documents WHERE page_id=?2) WHERE history_id=?1`, oldID, p.ID); err != nil {
					t.Fatal(err)
				}
			}
			var comparison struct {
				CurrentSnapshot int64
				Versions        []Version
			}
			f.request(f.admin, "GET", p.api()+"/history?compare=1", 200, nil, &comparison)
			if comparison.CurrentSnapshot != 0 {
				t.Fatal("foreign revision was considered current", comparison)
			}
			var saved namedSnapshot
			f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"userId": 1, "current": p.Revision, "name": "验收版", "retain": true}, &saved)
			f.request(f.admin, "GET", p.api()+"/history?compare=1", 200, nil, &comparison)
			if saved.ID == oldID || comparison.CurrentSnapshot != saved.ID || len(comparison.Versions) != 2 {
				t.Fatal("collision reused historical content", saved, comparison)
			}
			newest, old := comparison.Versions[0], comparison.Versions[1]
			if newest.ID != saved.ID || newest.HTML != p.HTML || newest.Title != p.Title || !newest.Label.Retained || len(newest.Editors) != 1 || old.Label.Name != "" || old.Label.Retained {
				t.Fatal(comparison)
			}
		})
	}
}

func TestHistoryLabelExpectedUser(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	p := f.page(1, 0, "用户切换")
	path := p.api() + "/history/label"
	var listing struct{ UserID int64 }
	f.request(f.member, "GET", p.api()+"/history?compare=1", 200, nil, &listing)
	change := map[string]any{"userId": member, "current": p.Revision, "name": "甲"}
	f.request(f.admin, "PUT", path, 404, change, nil)
	f.request(f.member, "PUT", path, 404, map[string]any{"current": p.Revision, "name": "无账号"}, nil)
	if listing.UserID != member {
		t.Fatal(listing)
	}
	var saved namedSnapshot
	f.request(f.member, "PUT", path, 200, change, &saved)
	f.request(f.admin, "PUT", path, 404, map[string]any{"userId": member, "id": saved.ID, "labelRevision": 1, "remove": true}, nil)
}

func TestHistoryLabelIDNeverReused(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "审计历史")
	name := func(page Page) int64 {
		var v namedSnapshot
		f.request(f.admin, "PUT", page.api()+"/history/label", 200, map[string]any{"userId": 1, "current": page.Revision, "name": "验收"}, &v)
		return v.ID
	}
	upgrade := func() {
		t.Helper()
		// Simulate a pre-counter workspace. Upgrade must use both surviving history
		// and audit IDs whose pages have already been purged.
		if _, err := f.app.db.Exec("DROP TRIGGER track_history_number; DROP TABLE history_number"); err != nil {
			t.Fatal(err)
		}
		if err := f.app.Close(); err != nil {
			t.Fatal(err)
		}
		f.start()
	}
	first := name(p)
	if _, err := f.app.db.Exec("DELETE FROM audit_events"); err != nil {
		t.Fatal(err)
	}
	upgrade()
	// A removed snapshot must never let a stale permalink select new content.
	if _, err := f.app.db.Exec("DELETE FROM history WHERE id=?", first); err != nil {
		t.Fatal(err)
	}
	second := name(p)
	if second <= first {
		t.Fatal("reused a history ID on the same page", first, second)
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s/history?version=%d", p.api(), first), 404, nil, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", p.api(), 200, nil, nil)
	upgrade()
	third := name(f.page(1, 0, "新页"))
	if third <= second {
		t.Fatal("reused a purged audit object", second, third)
	}
}

func TestHistoryLabelPermalinkAttribution(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	p := f.page(1, 0, "参与者")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>起始</p>"}, &p)
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	first := versions[0].ID
	f.request(f.member, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>其他人修改</p>", Revision: p.Revision}, &p)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>后续修改</p>", Revision: p.Revision}, &p)
	var result struct {
		Versions               []Version
		CurrentEditors         []historyEditor
		CurrentEditorsComplete bool
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s/history?compare=1&version=%d", p.api(), first), 200, nil, &result)
	if len(result.Versions) != 1 || result.CurrentEditorsComplete {
		t.Fatal("missing intermediate editors", result)
	}
	f.request(f.admin, "GET", p.api()+"/history?compare=1", 200, nil, &result)
	if len(result.Versions) != 2 || !result.CurrentEditorsComplete || len(result.CurrentEditors) != 1 {
		t.Fatal("full comparison attribution changed", result)
	}
}
