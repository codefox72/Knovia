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
	change := map[string]any{"current": p.Revision, "name": " 现场验收 ", "description": " 重要说明 "}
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
	rename := map[string]any{"id": created.ID, "labelRevision": 1, "name": "交付", "retain": true}
	f.request(f.member, "PUT", path, 404, rename, nil)
	f.request(f.admin, "PUT", other.api()+"/history/label", 404, rename, nil)
	f.request(f.admin, "PUT", other.api()+"/history/label", 200, change, nil)
	delete(rename, "retain")
	var result namedSnapshot
	f.request(f.member, "PUT", path, 200, rename, &result)
	if result.ID != created.ID || result.Label.Name != "交付" {
		t.Fatal(result)
	}
	f.request(f.member, "PUT", path, 409, rename, nil)
	for _, bad := range []string{"  ", strings.Repeat("界", 81), "x\ny"} {
		f.request(f.admin, "PUT", path, 400, map[string]any{"id": created.ID, "labelRevision": 2, "name": bad}, nil)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>新内容</p>", Revision: p.Revision}, &p)
	f.request(f.member, "PUT", path, 409, change, nil) // Official page advanced.
	f.request(f.member, "PUT", path, 409, map[string]any{"current": p.Revision, "name": " 交付 "}, nil)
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
	f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"current": p.Revision, "name": "交付", "html": draft.HTML}, &saved)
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
	f.request(f.admin, "PUT", path, 200, map[string]any{"current": p.Revision, "name": "首发", "retain": true}, &saved)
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
	f.request(f.admin, "PUT", path, 200, map[string]any{"id": saved.ID, "labelRevision": 1, "remove": true}, nil)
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
	f.request(f.admin, "PUT", path, 200, map[string]any{"id": saved.ID, "labelRevision": 2, "retain": false}, nil)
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
	change := map[string]any{"current": p.Revision, "name": "sensitive", "description": "sensitive", "retain": true}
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
	f.request(f.admin, "PUT", path, 200, map[string]any{"id": v.ID, "labelRevision": 1, "name": "renamed"}, nil)
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_digests WHERE to_history_id=?", v.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("watch should only record the official content change", count, err)
	}
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 2 || len(versions[0].Editors) != 1 || versions[0].HTML != "<p>正式修订</p>" {
		t.Fatal(versions)
	}
}
