package knovia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const taskFirst = "kb-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const taskSecond = "kb-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const taskChild = "kb-cccccccccccccccccccccccccccccccc"
const taskHTML = `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p data-knovia-block="` + taskFirst + `">same</p></li><li data-type="taskItem" data-checked="false"><p data-knovia-block="` + taskSecond + `">same</p><ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p data-knovia-block="` + taskChild + `">nested</p></li></ul></li></ul>`
const taskDate = "2034-04-23"

type taskResult struct {
	Count int
	Items []struct {
		PageID, SpaceID, Assignee, Revision, Epoch int64
		Title, Block, Text, Due                    string
		CanCheck, Feedback, Remind, Done           bool
	}
	Members []struct {
		ID       int64
		CanCheck bool
	}
	Revision, Epoch int64
}

func taskInput(p Page, source string, user int64) map[string]any {
	in := map[string]any{"revision": p.Revision, "epoch": p.Epoch, "title": p.Title, "html": source, "body": "same same nested", "taskFormat": 1}
	if user > 0 {
		in["taskChanges"] = []any{map[string]any{"block": taskSecond, "assignee": user, "due": taskDate, "remind": true}}
	}
	return in
}

func myTasks(f *fixture, c *http.Client, want int) taskResult {
	f.t.Helper()
	var out taskResult
	f.request(c, "GET", "/api/tasks", 200, nil, &out)
	if len(out.Items) != want || out.Count != want {
		f.t.Fatalf("want %d, got %+v", want, out)
	}
	return out
}

func expectTaskAlerts(f *fixture, c *http.Client, details ...string) {
	f.t.Helper()
	var alerts []notification
	f.request(c, "GET", "/api/notifications", 200, nil, &alerts)
	var got []string
	for _, a := range alerts {
		if a.Kind == "pageTask" {
			got = append(got, a.Detail)
		}
	}
	if strings.Join(got, ",") != strings.Join(details, ",") {
		f.t.Fatalf("want task notices %v, got %+v", details, alerts)
	}
}

func TestPageTaskDuplicateCompletionAndReassignment(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "reader", space.ID)
	b := addPermissionAccount(f, "another", space.ID)
	p := f.page(space.ID, 0, "Tasks")
	in := taskInput(p, taskHTML, a.id)
	f.request(f.admin, "PUT", p.api(), 200, in, &p)
	got := myTasks(f, a.client, 1).Items[0]
	if got.PageID != p.ID || got.Block != taskSecond || got.Text != "same" || got.Due != taskDate || !got.Remind || got.CanCheck || got.Feedback {
		t.Fatal(got)
	}
	expectTaskAlerts(f, a.client, "assigned")
	myTasks(f, b.client, 0)
	f.request(b.client, "GET", p.api()+"/tasks", 404, nil, nil)
	var info taskResult
	f.request(f.admin, "GET", p.api()+"/tasks", 200, nil, &info)
	if len(info.Items) != 1 || info.Items[0].Assignee != a.id || len(info.Members) != 3 {
		t.Fatal(info)
	}
	path := p.api() + "/tasks/feedback"
	feedback := map[string]any{"revision": p.Revision, "epoch": p.Epoch, "block": taskSecond}
	f.request(b.client, "POST", path, 404, feedback, nil)
	for range 2 {
		f.request(a.client, "POST", path, 200, feedback, nil)
	}
	expectTaskAlerts(f, f.admin, "feedback")
	if !myTasks(f, a.client, 1).Items[0].Feedback {
		t.Fatal("feedback not retained")
	}
	firstDone := strings.Replace(taskHTML, `data-checked="false"`, `data-checked="true"`, 1)
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, firstDone, 0), &p)
	if !myTasks(f, a.client, 1).Items[0].Feedback {
		t.Fatal("unrelated checkbox acknowledged feedback")
	}
	f.request(a.client, "POST", path, 409, feedback, nil)
	both := strings.Replace(firstDone, `data-checked="false"`, `data-checked="true"`, 1)
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, both, 0), &p)
	myTasks(f, a.client, 0)
	expectTaskAlerts(f, f.admin)
	expectTaskAlerts(f, a.client)
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, firstDone, 0), &p)
	if myTasks(f, a.client, 1).Items[0].Feedback {
		t.Fatal("reopen reused stale feedback")
	}
	old := taskInput(p, firstDone, a.id)
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, firstDone, b.id), &p)
	f.request(f.admin, "PUT", p.api(), 409, old, nil)
	myTasks(f, a.client, 0)
	expectTaskAlerts(f, a.client)
	myTasks(f, b.client, 1)
	expectTaskAlerts(f, b.client, "reassigned")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, "<p>removed</p>", 0), &p)
	myTasks(f, b.client, 0)
	expectTaskAlerts(f, b.client)
	var count int
	if err := f.app.db.QueryRow("SELECT count(DISTINCT action) FROM audit_events WHERE action IN ('task.assign','task.feedback','task.complete','task.reopen','task.reassign','task.remove')").Scan(&count); err != nil || count != 6 {
		t.Fatal(count, err)
	}
}

func TestPageTaskValidationAndRestore(t *testing.T) {
	f := setupFixture(t)
	a := f.addAccountTestMember()
	f.allowDefaultPages(a, "view")
	p := f.page(1, 0, "Meeting")
	for _, change := range []map[string]any{
		{"block": taskFirst, "assignee": a, "due": "2034-02-30"},
		{"block": taskFirst, "assignee": a, "remind": true},
		{"block": "kb-dddddddddddddddddddddddddddddddd", "assignee": a},
		{"block": taskFirst, "assignee": 98765},
	} {
		in := taskInput(p, taskHTML, 0)
		in["taskChanges"] = []any{change}
		f.request(f.admin, "PUT", p.api(), 400, in, nil)
	}
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, a), &p)
	var history []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &history)
	legacy := taskInput(p, "<p>lost</p>", 0)
	delete(legacy, "taskFormat")
	f.request(f.admin, "PUT", p.api(), 409, legacy, nil)
	in := taskInput(p, "<p>lost</p>", 0)
	in["source"] = true
	f.request(f.admin, "PUT", p.api(), 409, in, nil)
	in["confirmTaskLoss"] = []string{taskSecond}
	f.request(f.admin, "PUT", p.api(), 200, in, &p)
	myTasks(f, f.member, 0)
	restore := map[string]any{"id": history[0].ID}
	f.request(f.admin, "POST", p.api()+"/restore", 409, restore, nil)
	preview := maps.Clone(restore)
	preview["previewTasks"] = true
	var info taskResult
	f.request(f.admin, "POST", p.api()+"/restore", 200, preview, &info)
	if len(info.Items) != 1 || info.Items[0].Block != taskSecond || info.Revision != p.Revision {
		t.Fatal(info)
	}
	restore["taskFormat"], restore["revision"], restore["epoch"] = 1, info.Revision, info.Epoch
	f.request(f.admin, "POST", p.api()+"/restore", 200, restore, &p)
	myTasks(f, f.member, 1)
	f.request(f.admin, "POST", p.api()+"/restore", 409, restore, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": "Renamed"}, &p)
	if myTasks(f, f.member, 1).Items[0].Title != "Renamed" {
		t.Fatal("stale title")
	}
	if _, err := f.app.db.Exec("DELETE FROM published_tasks"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	myTasks(f, f.member, 1)
	expectTaskAlerts(f, f.member, "assigned")
	backup := filepath.Join(t.TempDir(), "tasks.zip")
	if err := f.app.Backup(backup); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(backup); err != nil {
		t.Fatal(err)
	}
}

func TestPageTaskProjectionAndRevocation(t *testing.T) {
	f := setupFixture(t)
	a := f.addAccountTestMember()
	f.allowDefaultPages(a, "view")
	p := f.page(1, 0, "Meeting")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, a), &p)
	check := func(data []byte) {
		t.Helper()
		if strings.Contains(string(data), taskDate) || strings.Contains(string(data), "assignee") || strings.Contains(string(data), "remind") {
			t.Fatal("assignment leaked", string(data))
		}
	}
	check(f.request(f.member, "GET", p.api(), 200, nil, nil))
	check(f.request(f.admin, "GET", p.api()+"/export?format=markdown&source=1", 200, nil, nil))
	check(f.request(f.admin, "GET", fmt.Sprintf("%s?userId=1&source=%d", templateLibraryPath, p.ID), 200, nil, nil))
	var copy Page
	check(f.request(f.admin, "POST", p.api()+"/copy", 201, map[string]any{"space": 1}, &copy))
	if strings.Contains(copy.HTML, taskSecond) {
		t.Fatal("copy reused original identity")
	}
	myTasks(f, f.member, 1)
	link := testShare(f, f.admin, p, false, false)
	guest := browser(t)
	url := "/api/public/" + link.Token
	check(f.request(guest, "GET", url, 200, nil, nil))
	passwordLink(f, f.admin, p, map[string]any{"id": link.ID, "expectedAccessGeneration": link.AccessGeneration, "passwordAction": "set", "password": sampleSharePassword})
	passwordRequest(f, guest, "GET", url, nil, 401, nil)
	passwordRequest(f, guest, "POST", url+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	check(passwordRequest(f, guest, "GET", url, nil, 200, nil).Body.Bytes())
	archivePages(f, p, false, false, 1)
	myTasks(f, f.member, 0)
	expectTaskAlerts(f, f.member)
	archivePages(f, p, false, true, 1)
	myTasks(f, f.member, 1)
	setPermissionRows(f, p, "none")
	myTasks(f, f.member, 0)
	expectTaskAlerts(f, f.member)
	setPermissionRows(f, p, "edit")
	if !myTasks(f, f.member, 1).Items[0].CanCheck {
		t.Fatal("lost current edit ability")
	}
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE space_id=1 AND user_id=?", a); err != nil {
		t.Fatal(err)
	}
	myTasks(f, f.member, 0)
	expectTaskAlerts(f, f.member)
}

func TestPageTaskReviewPublication(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "assignee", space.ID)
	b := addPermissionAccount(f, "next", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "Review")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, a.id), &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var d reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &d)
	in := taskInput(d.Page, d.HTML, b.id)
	in["draftId"] = d.DraftID
	f.request(f.admin, "PUT", review+"/draft", 200, in, &d)
	var info taskResult
	f.request(f.admin, "GET", fmt.Sprintf("%s/tasks?draftId=%d", p.api(), d.DraftID), 200, nil, &info)
	if len(info.Items) != 1 || info.Items[0].Assignee != b.id {
		t.Fatal(info)
	}
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{"action": "submit", "draftId": d.DraftID, "revision": d.Revision}, nil)
	var preview struct {
		TaskImpact []struct {
			Block    string
			Assignee int64
		}
	}
	f.request(reviewer.client, "GET", review+"/compare", 200, nil, &preview)
	if len(preview.TaskImpact) != 1 || preview.TaskImpact[0].Assignee != b.id || preview.TaskImpact[0].Block != taskSecond {
		t.Fatal(preview)
	}
	myTasks(f, a.client, 1)
	expectTaskAlerts(f, a.client, "assigned")
	myTasks(f, b.client, 0)
	expectTaskAlerts(f, b.client)
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, &d)
	f.request(reviewer.client, "POST", review+"/actions", 200, map[string]any{"action": "publish", "draftId": d.DraftID, "revision": d.Revision}, nil)
	myTasks(f, a.client, 0)
	expectTaskAlerts(f, a.client)
	myTasks(f, b.client, 1)
	expectTaskAlerts(f, b.client, "reassigned")
}

func TestPageTaskReminderCalendarOutbox(t *testing.T) {
	f := setupFixture(t)
	a := f.addAccountTestMember()
	f.allowDefaultPages(a, "view")
	p := f.page(1, 0, "Meeting")
	var prefs map[string]bool
	endpoint := "/api/account/notification-preferences"
	f.request(f.member, "GET", endpoint, 200, nil, &prefs)
	if enabled, ok := prefs["emailPageTask"]; !ok || enabled {
		t.Fatal(prefs)
	}
	f.configureQueuedMail()
	f.request(f.member, "PUT", endpoint, 200, map[string]any{"emailPageTask": true}, &prefs)
	if !prefs["emailPageTask"] {
		t.Fatal(prefs)
	}
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, a), &p)
	count := func(want int) {
		t.Helper()
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='pageTask'").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	count(1)
	run := func(date string, want bool) {
		t.Helper()
		when, _ := time.ParseInLocation(time.DateOnly, date, time.Local)
		more, err := f.app.processTaskReminders(t.Context(), when)
		if err != nil || more != want {
			t.Fatal(more, err, date)
		}
	}
	run("2034-04-21", false)
	run("2034-04-22", true)
	run("2034-04-22", false)
	count(2)
	expectTaskAlerts(f, f.member, "soon", "assigned")
	in := taskInput(p, taskHTML, 0)
	in["taskChanges"] = []any{map[string]any{"block": taskSecond, "assignee": a, "due": "2034-05-02", "remind": true}}
	f.request(f.admin, "PUT", p.api(), 200, in, &p)
	count(1)
	run("2034-04-24", false)
	archivePages(f, p, false, false, 1)
	count(0)
	run("2034-05-01", false)
	archivePages(f, p, false, true, 1)
	run("2034-05-02", false)
	run("2034-05-03", true)
	run("2034-05-03", false)
	count(1)
	expectTaskAlerts(f, f.member, "overdue", "assigned")
	setPermissionRows(f, p, "none")
	count(0)
	expectTaskAlerts(f, f.member)
}

func TestPageTaskDuplicateIDCannotMoveAssignment(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Task")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, 1), &p)
	duplicate := strings.Replace(taskHTML, taskFirst, taskSecond, 1)
	f.request(f.admin, "PUT", p.api(), 409, taskInput(p, duplicate, 0), nil)
	original := taskInput(p, taskHTML, 0)
	delete(original, "taskFormat")
	original["state"] = "AQ=="
	f.request(f.admin, "PUT", p.api(), 200, original, &p)
	original["revision"] = p.Revision
	delete(original, "state")
	f.request(f.admin, "PUT", p.api(), 200, original, &p)
	myTasks(f, f.admin, 1)
}

func TestPageTaskProtectOlderReaderAfterUpgrade(t *testing.T) {
	for _, mode := range []string{"active", "retained", "draft"} {
		t.Run(mode, func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "Existing")
			f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, 0), &p)
			if _, err := f.app.db.Exec(dropTaskSchemaForTest + " UPDATE workspace_schema SET version=2,min_reader=2;"); err != nil {
				t.Fatal(err)
			}
			f.app.Close()
			f.start()
			myTasks(f, f.admin, 0)
			var current Page
			f.request(f.admin, "GET", p.api(), 200, nil, &current)
			if p.Revision != current.Revision || current.HTML != p.HTML {
				t.Fatal("migration rewrote page")
			}
			if mode == "draft" {
				a := f.addAccountTestMember()
				f.allowDefaultPages(a, "edit")
				review := p.api() + "/review"
				f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": a}, nil)
				f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
				var d reviewDraftPage
				f.request(f.admin, "GET", review+"/draft", 200, nil, &d)
				in := taskInput(d.Page, d.HTML, 1)
				in["draftId"] = d.DraftID
				f.request(f.admin, "PUT", review+"/draft", 200, in, nil)
			} else {
				f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, 1), &p)
				if mode == "retained" {
					f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"userId": 1, "current": p.Revision, "name": "Before reset", "retain": true}, nil)
					f.request(f.admin, "PUT", p.api(), 200, taskInput(p, "<p>clear</p>", 0), &p)
				}
			}
			f.app.Close()
			f.start()
			if _, err := f.app.db.Exec("INSERT OR IGNORE INTO backup_identity VALUES(1,lower(hex(randomblob(16))))"); err == nil {
				t.Fatal("legacy reader could bypass task protection")
			}
			if mode == "active" {
				myTasks(f, f.admin, 1)
			} else {
				myTasks(f, f.admin, 0)
			}
		})
	}
}

const dropTaskSchemaForTest = `
DROP TRIGGER IF EXISTS require_task_reader;
DROP TRIGGER IF EXISTS cancel_task_mail;
DROP TRIGGER IF EXISTS trash_task_mail;
DROP TRIGGER IF EXISTS trash_space_task_mail;
DROP TABLE IF EXISTS task_usage;
DROP TABLE task_reminders;
DROP TABLE task_feedback;
DROP TABLE task_cycles;
DROP TABLE published_tasks;
DROP TABLE draft_tasks;
DROP TABLE task_documents;
`

func TestPageTaskEditorHTML(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Existing")
	html := `<ul data-type="taskList"><li data-checked="false" data-type="taskItem"><label><input type="checkbox"><span></span></label><div><p data-knovia-block="` + taskSecond + `">Same</p></div></li></ul>`
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, html, 0), &p)
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, html, 1), &p)
	myTasks(f, f.admin, 1)
	var tplt libraryRecord
	f.request(f.admin, "GET", fmt.Sprintf("%s?userId=1&source=%d", templateLibraryPath, p.ID), 200, nil, &tplt)
	if tplt.Draft.Body != "- Same" {
		t.Fatal(tplt)
	}
}

func TestPageTaskReviewQuotaAndRecipientRecheck(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "reader", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "Review")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, 0), &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var d reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &d)
	in := taskInput(d.Page, d.HTML, a.id)
	in["draftId"] = d.DraftID
	f.request(f.admin, "PUT", review+"/draft", 200, in, &d)
	checkBytes := func() {
		t.Helper()
		var n int
		if err := f.app.db.QueryRow("SELECT bytes FROM storage_objects WHERE kind='draft' AND page_id=?", p.ID).Scan(&n); err != nil || n <= len(d.HTML)+len(d.Body)+len(d.State)+len(d.Title) {
			t.Fatalf("missing draft metadata usage: %d, %v", n, err)
		}
	}
	checkBytes()
	f.app.Close()
	f.start()
	checkBytes()
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{"action": "submit", "draftId": d.DraftID, "revision": d.Revision}, nil)
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, &d)
	setPermissionRows(f, p, "edit", pageGrant{User: a.id, Role: "none"})
	f.request(reviewer.client, "POST", review+"/actions", 400, map[string]any{"action": "publish", "draftId": d.DraftID, "revision": d.Revision}, nil)
	setPermissionRows(f, p, "edit")
	myTasks(f, a.client, 0)
	expectTaskAlerts(f, a.client)
	f.request(reviewer.client, "POST", review+"/actions", 200, map[string]any{"action": "publish", "draftId": d.DraftID, "revision": d.Revision}, nil)
	myTasks(f, a.client, 1)
}

func TestPageTaskDraftGuestProtection(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	guest := addPermissionAccount(f, "guest", space.ID)
	owner := addPermissionAccount(f, "muststayprivate", space.ID)
	p := f.page(space.ID, 0, "Draft tasks")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, owner.id), &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1, "draftMemberIds": []int64{guest.id}}, nil)
	path := review + "/draft"
	f.request(f.admin, "POST", path, 201, nil, nil)
	var d reviewDraftPage
	check := func(raw []byte) {
		t.Helper()
		var view struct {
			Protected []string `json:"protectedTaskBlocks"`
		}
		if err := json.Unmarshal(raw, &view); err != nil || len(view.Protected) != 1 || view.Protected[0] != taskSecond {
			t.Errorf("expected only the protected task ID in draft response, got %v (%v)", view.Protected, err)
		}
		for _, hidden := range []string{"muststayprivate", taskDate, "assignee", "remind", "taskChanges"} {
			if strings.Contains(string(raw), hidden) {
				t.Errorf("draft leaked %s", hidden)
			}
		}
	}
	check(f.request(guest.client, "GET", path, 200, nil, &d))
	f.request(guest.client, "GET", fmt.Sprintf("%s/tasks?draftId=%d", p.api(), d.DraftID), 404, nil, nil)
	if raw := f.request(f.admin, "GET", path, 200, nil, nil); strings.Contains(string(raw), "protectedTaskBlocks") {
		t.Error("page editor received task restrictions")
	}
	f.request(owner.client, "GET", path, 404, nil, nil)
	input := func(html string) map[string]any {
		in := taskInput(d.Page, html, 0)
		in["draftId"] = d.DraftID
		return in
	}
	f.request(guest.client, "PUT", path, 404, input(strings.Replace(taskHTML, "false", "true", 2)), nil)
	f.request(guest.client, "PUT", path, 404, input("<p>removed</p>"), nil)
	old := input(taskHTML)
	check(f.request(guest.client, "PUT", path, 200, input(strings.Replace(taskHTML, "false", "true", 1)+"<p>new text</p>"), &d))
	check(f.request(guest.client, "PUT", path, 409, old, nil))
	f.request(f.admin, "GET", path, 200, nil, &d)
	if !strings.Contains(d.HTML, "new text") || strings.Count(d.HTML, `data-checked="true"`) != 1 {
		t.Fatal(d.HTML)
	}
	setPermissionRows(f, p, "view", pageGrant{User: owner.id, Role: "none"})
	var preview struct{ Items []taskView }
	f.request(f.admin, "GET", fmt.Sprintf("%s/tasks?draftId=%d", p.api(), d.DraftID), 200, nil, &preview)
	if len(preview.Items) != 1 || preview.Items[0].Assignee != 0 || preview.Items[0].Name != "" {
		t.Fatal("revoked recipient is identifiable", preview.Items)
	}
}

func TestPageTaskSnapshotHoldsDocumentLock(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Task snapshot")
	f.app.readers.SetMaxOpenConns(1)
	conn, err := f.app.readers.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := workspaceRequest(f, f.admin, "GET", p.api()+"/tasks", nil).WithContext(ctx)
	req.SetPathValue("id", fmt.Sprint(p.ID))
	wait := f.app.readers.Stats().WaitCount
	done := make(chan error, 1)
	go func() { done <- f.app.pageTasks(httptest.NewRecorder(), req, User{ID: 1, Admin: true}) }()
	deadline := time.After(2 * time.Second)
	for f.app.readers.Stats().WaitCount == wait {
		select {
		case <-deadline:
			t.Fatal("task settings never requested a read snapshot")
		case <-time.After(time.Millisecond):
		}
	}
	if f.app.documentWrites.TryLock() {
		f.app.documentWrites.Unlock()
		t.Error("document cleanup can race the task settings snapshot")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled task settings read kept waiting")
	}
	if !f.app.documentWrites.TryLock() {
		t.Fatal("canceled task settings read kept document lock")
	}
	f.app.documentWrites.Unlock()
}
