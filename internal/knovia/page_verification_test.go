package knovia

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type verificationResponse struct {
	Status, OwnerName, ConfirmedBy, Date                                string
	Revision, Current, ConfirmedRevision, ConfirmedAt, HistoryID, DueAt int64
	CanConfirm, CanManage                                               bool
	Candidates                                                          []struct{ ID int64 }
}

func (f *fixture) verificationAs(user *http.Client, p Page, status string) verificationResponse {
	f.t.Helper()
	var got verificationResponse
	f.request(user, "GET", p.api()+"/verification", 200, nil, &got)
	if got.Status != status {
		f.t.Fatalf("want %s, got %+v", status, got)
	}
	return got
}

func (f *fixture) verificationNotices(user *http.Client, p Page, want string) {
	f.t.Helper()
	var notices []notification
	f.request(user, "GET", "/api/notifications", 200, nil, &notices)
	var found []string
	for _, notice := range notices {
		if notice.Page == p.ID && notice.Kind == "pageVerification" {
			if notice.Title != p.Title {
				f.t.Fatalf("wrong notice title %+v", notice)
			}
			found = append(found, notice.Detail)
		}
	}
	if strings.Join(found, ",") != want {
		f.t.Fatalf("want verification notices %q, got %+v", want, notices)
	}
}

func TestPageVerificationRightsHandoverAndAudit(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	outside := addPermissionAccount(f, "outside", 0)
	if _, err := f.app.db.Exec("UPDATE users SET admin=1 WHERE id=?", outside.id); err != nil {
		t.Fatal(err)
	}
	p := f.page(space.ID, 0, "私有页面")
	path := p.api() + "/verification"
	if got := f.verificationAs(f.admin, p, "off"); !got.CanManage || got.CanConfirm {
		t.Fatal(got)
	}
	f.request(outside.client, "GET", path, 404, nil, nil)
	f.request(owner.client, "GET", path+"?candidates=1", 404, nil, nil)
	assign := map[string]any{"userId": owner.id, "action": "assign", "ownerId": owner.id, "days": 30, "revision": 0}
	f.request(owner.client, "PUT", path, 404, assign, nil)
	f.request(f.admin, "PUT", path, 404, assign, nil)
	assign["userId"] = 1
	assign["ownerId"] = outside.id
	f.request(f.admin, "PUT", path, 400, assign, nil)
	assign["ownerId"] = owner.id
	f.request(f.admin, "PUT", path, 200, assign, nil)
	f.request(f.admin, "PUT", path, 409, assign, nil)
	f.verificationNotices(owner.client, p, "assigned")
	got := f.verificationAs(owner.client, p, "pending")
	if !got.CanConfirm || got.CanManage || got.OwnerName != "owner" {
		t.Fatal(got)
	}
	confirm := map[string]any{"action": "confirm", "userId": 1, "revision": got.Revision, "current": 0}
	f.request(f.admin, "PUT", path, 404, confirm, nil)
	confirm["userId"] = owner.id
	f.request(owner.client, "PUT", path, 200, confirm, nil)
	f.request(owner.client, "PUT", path, 409, confirm, nil)
	f.verificationNotices(owner.client, p, "")
	valid := f.verificationAs(owner.client, p, "valid")
	if valid.ConfirmedAt == 0 || valid.ConfirmedBy != "owner" || valid.DueAt != valid.ConfirmedAt+30*86400 || valid.HistoryID == 0 {
		t.Fatal(valid)
	}
	setPermissionRows(f, p, "view")
	if f.verificationAs(owner.client, p, "handover").CanConfirm {
		t.Fatal("lost edit but can confirm")
	}
	confirm["revision"] = valid.Revision
	f.request(owner.client, "PUT", path, 404, confirm, nil)
	f.verificationNotices(f.admin, p, "handover")
	var eligible verificationResponse
	f.request(f.admin, "GET", path+"?candidates=1", 200, nil, &eligible)
	if len(eligible.Candidates) != 1 || eligible.Candidates[0].ID != 1 {
		t.Fatal(eligible)
	}
	assign["revision"] = valid.Revision
	f.request(f.admin, "PUT", path, 400, assign, nil)
	assign["ownerId"] = 1
	f.request(f.admin, "PUT", path, 200, assign, nil)
	next := f.verificationAs(f.admin, p, "valid")
	if next.ConfirmedBy != "owner" || !next.CanConfirm || next.DueAt != valid.DueAt {
		t.Fatal(next)
	}
	if body := f.request(outside.client, "GET", "/api/notifications", 200, nil, nil); strings.Contains(string(body), p.Title) {
		t.Fatal("leaked title")
	}
	f.request(owner.client, "PUT", path, 404, map[string]any{"userId": owner.id, "action": "disable", "revision": next.Revision}, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "disable", "revision": next.Revision}, nil)
	f.verificationAs(f.admin, p, "off")
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action LIKE 'verification.%' AND object_id=? AND space_id=? AND result='success'", p.ID, p.Space).Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
}

func TestPageVerificationOfficialIdentityAndConflict(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原始手册")
	path := p.api() + "/verification"
	save := func(html, state string) {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, Epoch: p.Epoch, HTML: html, State: state}, &p)
	}
	upload := func(data string) string {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "同名.txt", []byte(data)), &file)
		return fmt.Sprintf(`<p><a href="%s">手册</a></p>`, file["url"])
	}
	save(upload("version1"), "")
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "revision": 0}, nil)
	confirm := map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": p.Revision}
	f.request(f.admin, "PUT", path, 200, confirm, nil)
	original := f.verificationAs(f.admin, p, "valid")
	f.request(f.admin, "PATCH", p.api()+"/tags", 200, map[string]any{"name": "说明"}, nil)
	f.request(f.admin, "POST", p.api()+"/comments", 200, Comment{Body: "不改变正式内容"}, nil)
	if got := f.verificationAs(f.admin, p, "valid"); got.ConfirmedRevision != original.ConfirmedRevision || got.ConfirmedAt != original.ConfirmedAt || got.DueAt != 0 {
		t.Fatal(got)
	}
	var hits []struct{ Verification verificationResponse }
	f.request(f.admin, "GET", "/api/search?q=原始手册", 200, nil, &hits)
	if len(hits) != 1 || hits[0].Verification.Status != "valid" || hits[0].Verification.ConfirmedAt == 0 {
		t.Fatal(hits)
	}
	confirm["revision"] = original.Revision
	confirm["current"] = p.Revision
	save(upload("version2"), "")
	f.request(f.admin, "PUT", path, 409, confirm, nil)
	f.verificationAs(f.admin, p, "pending")
	f.verificationNotices(f.admin, p, "changed")
	f.request(f.admin, "POST", p.api()+"/restore", 200, map[string]any{"id": original.HistoryID}, &p)
	f.verificationAs(f.admin, p, "valid")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": "新标题"}, &p)
	f.verificationAs(f.admin, p, "pending")
}

func TestPageVerificationOnlyPublishedDraftInvalidates(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "流程")
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 0}, nil)
	f.request(owner.client, "PUT", path, 200, map[string]any{"userId": owner.id, "action": "confirm", "revision": 1, "current": 0}, nil)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var draft struct {
		Page
		DraftID int64
	}
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title, "html": "<p>待发布</p>"}, &draft)
	f.verificationAs(owner.client, p, "valid")
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{"action": "submit", "draftId": draft.DraftID, "revision": draft.Revision, "user": reviewer.id}, nil)
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, &draft)
	f.request(reviewer.client, "POST", review+"/actions", 200, map[string]any{"action": "publish", "draftId": draft.DraftID, "revision": draft.Revision}, nil)
	f.verificationAs(owner.client, p, "pending")
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": owner.id, "suspended": true}, nil)
	f.verificationAs(f.admin, p, "handover")
	f.verificationNotices(f.admin, p, "handover")
}

func TestPageVerificationFixedDateAndRevokedDelivery(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	p := f.page(space.ID, 0, "发布流程")
	path := p.api() + "/verification"
	f.configureQueuedMail()
	f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	assign := map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 0, "date": "2001-01-01"}
	f.request(f.admin, "PUT", path, 400, assign, nil)
	assign["date"] = time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
	f.request(f.admin, "PUT", path, 200, assign, nil)
	f.request(owner.client, "PUT", path, 200, map[string]any{"userId": owner.id, "action": "confirm", "revision": 1, "current": 0}, nil)
	got := f.verificationAs(owner.client, p, "soon")
	if got.Date != assign["date"] {
		t.Fatal(got)
	}
	f.verificationNotices(owner.client, p, "soon")
	var d delivery
	if err := f.app.db.QueryRow("SELECT id,user_id,kind,alert_id FROM notification_outbox WHERE kind='pageVerification' AND user_id=?", owner.id).Scan(&d.id, &d.user, &d.kind, &d.alert); err != nil {
		t.Fatal(err)
	}
	if _, _, alerts, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(alerts) != 1 {
		t.Fatal(alerts, err)
	}
	setPermissionRows(f, p, "none")
	if _, _, alerts, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(alerts) != 0 {
		t.Fatal(alerts, err)
	}
	f.verificationNotices(owner.client, p, "")
	f.verificationNotices(f.admin, p, "handover")
}

func TestPageVerificationDeadlinesResumeAndDedupe(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "周期手册")
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "days": 30, "revision": 0}, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
	v := f.verificationAs(f.admin, p, "valid")
	f.app.Close()
	f.start()
	if got := f.verificationAs(f.admin, p, "valid"); got.DueAt != v.DueAt {
		t.Fatal(got)
	}
	for _, test := range []struct {
		at      int64
		process bool
		detail  string
	}{
		{v.DueAt - 7*86400 - 1, false, ""},
		{v.DueAt - 7*86400, true, "soon"},
		{v.DueAt - 1, false, "soon"},
		{v.DueAt, true, "expired"},
		{v.DueAt + 1, false, "expired"},
	} {
		changed, err := f.app.processVerificationReminders(t.Context(), test.at)
		if err != nil || changed != test.process {
			t.Fatal(test, changed, err)
		}
		var detail string
		if err = f.app.db.QueryRow("SELECT coalesce(group_concat(detail),'') FROM activity_alerts WHERE kind='pageVerification' AND page_id=?", p.ID).Scan(&detail); err != nil || detail != test.detail {
			t.Fatal(test, detail, err)
		}
	}
}

func TestPageVerificationSaveResponseReflectsPublishedState(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "发布手册")
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "days": 180, "revision": 0}, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
	for _, step := range []struct{ html, state, status string }{
		{"", "", "valid"},
		{"", "AQ==", "pending"},
		{"<p>第二版</p>", "AQ==", "pending"},
		{"<p>第三版</p>", "AQ==", "pending"},
	} {
		var result Page
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: step.html, State: step.state}, &result)
		if result.Verification == nil || result.Verification.Status != step.status || result.Verification.Current != result.Revision {
			t.Fatalf("%+v returned %+v", step, result.Verification)
		}
		p = result
	}
}

func TestPageVerificationFixedRenewalRequiresNewConfirmation(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "固定日期")
	path := p.api() + "/verification"
	assign := map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "date": time.Now().AddDate(0, 0, 8).Format(time.DateOnly), "revision": 0}
	f.request(f.admin, "PUT", path, 200, assign, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
	if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1,fixed_date='2020-01-01' WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	expired := f.verificationAs(f.admin, p, "expired")
	if expired.CanConfirm {
		t.Fatal("fixed date can be renewed by owner")
	}
	f.request(f.admin, "PUT", path, 409, map[string]any{"userId": 1, "action": "confirm", "revision": 2, "current": 0}, nil)
	assign["revision"] = 2
	f.request(f.admin, "PUT", path, 200, assign, nil)
	f.verificationAs(f.admin, p, "pending")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": "临时标题"}, nil)
	f.request(f.admin, "POST", p.api()+"/restore", 200, map[string]any{"id": expired.HistoryID}, &p)
	f.verificationAs(f.admin, p, "pending")
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "confirm", "revision": 3, "current": p.Revision}, nil)
	f.verificationAs(f.admin, p, "valid")
}

func TestPageVerificationRejectsStaleCandidateUser(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "成员隐私")
	f.request(f.admin, "GET", p.api()+"/verification?candidates=1&userId=99", 404, nil, nil)
}

func TestPageVerificationTrashAndRollback(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "应急手册")
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "days": 365, "revision": 0}, nil)
	f.verificationNotices(f.admin, p, "assigned")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.verificationNotices(f.admin, p, "")
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": false}, nil)
	f.verificationNotices(f.admin, p, "assigned")
	if _, err := f.app.db.Exec(`CREATE TRIGGER fail_verification_audit BEFORE INSERT ON audit_events WHEN NEW.action='verification.confirm'
 BEGIN SELECT raise(ABORT,'verification audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", path, 500, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
	if got := f.verificationAs(f.admin, p, "pending"); got.Revision != 1 || got.ConfirmedAt != 0 {
		t.Fatal(got)
	}
	f.verificationNotices(f.admin, p, "assigned")
	var holds int
	if err := f.app.db.QueryRow("SELECT count(*) FROM history_holds WHERE kind='verification'").Scan(&holds); err != nil || holds != 0 {
		t.Fatal(holds, err)
	}
}

func TestPageVerificationDeliveryRechecksAccessAndLanguage(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	p := f.page(space.ID, 0, "当前标题")
	f.configureQueuedMail()
	f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "days": 90, "revision": 0}, nil)
	var d delivery
	if err := f.app.db.QueryRow("SELECT id,user_id,kind,alert_id FROM notification_outbox WHERE kind='pageVerification' AND user_id=?", owner.id).Scan(&d.id, &d.user, &d.kind, &d.alert); err != nil {
		t.Fatal(err)
	}
	_, _, notices, err := f.app.deliveryBatch(t.Context(), d)
	if err != nil || len(notices) != 1 {
		t.Fatal(notices, err)
	}
	for lang, want := range map[language]string{"en": "You are now the document owner", "zh-TW": "你已成為文件負責人"} {
		subject, body := lang.notificationMessage("https://example.test/", notices)
		if !strings.Contains(subject, want) || !strings.Contains(body, p.Title) || !strings.Contains(body, "?notice=pageVerification-") {
			t.Fatal(subject, body)
		}
	}
	// Bypass normal cancellation to simulate a stale outbox entry.
	if _, err = f.app.db.Exec("UPDATE spaces SET default_role='view' WHERE id=?", space.ID); err != nil {
		t.Fatal(err)
	}
	if ids, _, notices, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(ids) != 1 || len(notices) != 0 {
		t.Fatal(ids, notices, err)
	}
}

// Distinct Y.encodeStateAsUpdate results for the editor's "content" XML
// fragment. The documents contain "old page" and "other page" respectively.
const originalVerificationState = "AQMBAAcBB2NvbnRlbnQDCXBhcmFncmFwaAcAAQAGBAABAQhvbGQgcGFnZQA="
const changedVerificationState = "AQMCAAcBB2NvbnRlbnQDCXBhcmFncmFwaAcAAgAGBAACAQpvdGhlciBwYWdlAA=="

func verifiedRepresentations(t *testing.T) (*fixture, Page, verificationResponse) {
	t.Helper()
	f := setupFixture(t)
	p := f.page(1, 0, "内容表示")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>old page</p>", Body: "old page", State: originalVerificationState}, &p)
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "revision": 0}, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": p.Revision}, nil)
	return f, p, f.verificationAs(f.admin, p, "valid")
}

func TestPageVerificationBindsEveryReadRepresentation(t *testing.T) {
	for _, step := range []struct{ name, body, state string }{
		{"search body only", "other page", originalVerificationState},
		{"collaboration state only", "old page", changedVerificationState},
	} {
		t.Run(step.name, func(t *testing.T) {
			f, p, verified := verifiedRepresentations(t)
			var changed Page
			f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: p.HTML, Body: step.body, State: step.state}, &changed)
			if changed.Verification == nil || changed.Verification.Status != "pending" {
				t.Fatalf("new representation kept confirmation: %+v", changed.Verification)
			}
			var hits []struct{ Verification verificationResponse }
			f.request(f.admin, "GET", "/api/search?q=内容表示", 200, nil, &hits)
			if len(hits) != 1 || hits[0].Verification.Status != "pending" {
				t.Fatal(hits)
			}
			f.verificationNotices(f.admin, p, "changed")
			// HTML is identical. History comparisons may coalesce such changes,
			// verification must still compare the exact restored body and Yjs state.
			f.request(f.admin, "POST", p.api()+"/restore", 200, map[string]int64{"id": verified.HistoryID}, nil)
			f.verificationAs(f.admin, p, "valid")
			f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": "临时名"}, nil)
			f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": p.Title}, nil)
			f.verificationAs(f.admin, p, "valid")
		})
	}
}

func TestPageVerificationRejectsMissingOrInconsistentPointer(t *testing.T) {
	for _, step := range []struct{ name, query string }{
		{"missing", "DELETE FROM page_documents WHERE page_id=?"},
		{"search mismatch", "UPDATE pages SET body='not the stored body' WHERE id=?"},
	} {
		t.Run(step.name, func(t *testing.T) {
			f, p, v := verifiedRepresentations(t)
			if _, err := f.app.db.Exec(step.query, p.ID); err != nil {
				t.Fatal(err)
			}
			f.request(f.admin, "PUT", p.api()+"/verification", 409, map[string]any{"userId": 1, "action": "confirm", "revision": v.Revision, "current": p.Revision}, nil)
		})
	}
}

func TestPageVerificationFixedDateDoesNotReissueReminder(t *testing.T) {
	for _, action := range []string{"repeat confirm", "unchanged schedule", "changed content", "access recovered", "trash restored", "automatic job"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			owner := addPermissionAccount(f, "owner", space.ID)
			p := f.page(space.ID, 0, "固定日期")
			path := p.api() + "/verification"
			f.configureQueuedMail()
			f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
			date := time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
			assign := map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 0, "date": date}
			f.request(f.admin, "PUT", path, 200, assign, nil)
			confirm := map[string]any{"userId": owner.id, "action": "confirm", "revision": 1, "current": 0}
			f.request(owner.client, "PUT", path, 200, confirm, nil)
			var originalID int64
			if err := f.app.db.QueryRow("SELECT id FROM activity_alerts WHERE page_id=? AND kind='pageVerification' AND detail='soon'", p.ID).Scan(&originalID); err != nil {
				t.Fatal(err)
			}
			f.request(owner.client, "POST", fmt.Sprintf("/api/notifications/pageVerification/%d/read", originalID), 200, nil, nil)
			// Simulate consumption by the delivery worker. No later refresh should
			// recreate the same delivery or lose the recipient's read state.
			if _, err := f.app.db.Exec("DELETE FROM notification_outbox WHERE kind='pageVerification'"); err != nil {
				t.Fatal(err)
			}
			assign["revision"], confirm["revision"] = 2, 2
			switch action {
			case "repeat confirm":
				f.request(owner.client, "PUT", path, 409, confirm, nil)
			case "unchanged schedule":
				f.request(f.admin, "PUT", path, 200, assign, nil)
			case "changed content":
				f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Body: "第二版"}, nil)
				f.verificationNotices(owner.client, p, "changed")
				confirm["current"] = 1
				f.request(owner.client, "PUT", path, 200, confirm, nil)
			case "access recovered":
				setPermissionRows(f, p, "view")
				f.verificationNotices(owner.client, p, "")
				setPermissionRows(f, p, "edit")
			case "trash restored":
				f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
				f.verificationNotices(owner.client, p, "")
				f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": false}, nil)
			case "automatic job":
				for range 2 {
					if _, err := f.app.db.Exec("UPDATE page_owners SET remind_at=unixepoch()-1 WHERE page_id=?", p.ID); err != nil {
						t.Fatal(err)
					}
					if _, err := f.app.processVerificationReminders(t.Context(), time.Now().Unix()); err != nil {
						t.Fatal(err)
					}
				}
			}
			var notices []notification
			f.request(owner.client, "GET", "/api/notifications", 200, nil, &notices)
			var count int
			for _, n := range notices {
				if n.Kind != "pageVerification" {
					continue
				}
				count++
				if n.ID != originalID || !n.Seen || n.Detail != "soon" {
					t.Fatalf("reminder replaced: %+v", n)
				}
			}
			var mail int
			if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='pageVerification'").Scan(&mail); err != nil || mail != 0 || count != 1 {
				t.Fatal(mail, count, err)
			}
			v := f.verificationAs(owner.client, p, "soon")
			if v.CanConfirm {
				t.Fatal("repeat confirmation offered despite unchanged fixed date")
			}
			if action != "changed content" && v.Revision != 2 {
				t.Fatalf("no-op created a revision: %+v", v)
			}
			// A real reassignment starts a distinct reminder, even for this date.
			assign["ownerId"], assign["revision"] = 1, v.Revision
			f.request(f.admin, "PUT", path, 200, assign, nil)
			f.verificationNotices(owner.client, p, "")
			f.verificationNotices(f.admin, p, "soon")
		})
	}
}

func TestPageVerificationUpgradeRequiresProofOfMatchingSnapshot(t *testing.T) {
	f, p, _ := verifiedRepresentations(t)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, HTML: p.HTML, Body: p.Body, State: changedVerificationState}, nil)
	// The old 32-byte fingerprint never covered Yjs. The original snapshot
	// still exists, but an older server left matches set after a state-only save.
	if _, err := f.app.db.Exec("UPDATE verification_log SET identity=zeroblob(32) WHERE action='confirm'; UPDATE page_owners SET matches=1"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	f.verificationAs(f.admin, p, "pending")
}

func TestPageVerificationReviewPublicationClearsConfirmedState(t *testing.T) {
	f, p, _ := verifiedRepresentations(t)
	reviewer := addPermissionAccount(f, "reviewer", p.Space)
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "space", "name": "知识库", "defaultRole": "edit"}, nil)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var draft struct {
		Page
		DraftID int64
	}
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{"action": "submit", "draftId": draft.DraftID, "revision": draft.Revision, "user": reviewer.id}, nil)
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, &draft)
	f.request(reviewer.client, "POST", review+"/actions", 200, map[string]any{"action": "publish", "draftId": draft.DraftID, "revision": draft.Revision}, nil)
	var published Page
	f.request(f.admin, "GET", p.api(), 200, nil, &published)
	if published.HTML != p.HTML || published.Body != p.Body || published.State != "" {
		t.Fatalf("expected only Yjs cleared: %+v", published)
	}
	f.verificationAs(f.admin, p, "pending")
}

func TestPageVerificationScheduleKeepsAssignmentAndMail(t *testing.T) {
	for _, kind := range []string{"assigned", "batch"} {
		t.Run(kind, func(t *testing.T) {
			f := setupFixture(t)
			f.app.stopHistory()
			<-f.app.mailDone
			space := permissionScenarioSpace(f, "edit")
			next := addPermissionAccount(f, "next", space.ID)
			p := f.page(space.ID, 0, "已复核的手册")
			path := p.api() + "/verification"
			f.handoverPlan(p, 1)
			f.request(f.admin, "PUT", path, 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": 0}, nil)
			f.configureAccountMail()
			f.request(next.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
			assign := func(revision, owner, days int64) {
				f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "ownerId": owner, "action": "assign", "revision": revision, "days": days}, nil)
			}
			if kind == "batch" {
				in, _ := f.handoverPreview(space.ID, next.id, p.ID)
				f.request(f.admin, "POST", handoverPath(space.ID), 200, in, nil)
			} else {
				assign(2, next.id, 30)
			}
			var d delivery
			if err := f.app.db.QueryRow("SELECT id,user_id,kind,alert_id FROM notification_outbox WHERE kind='pageVerification' AND user_id=?", next.id).Scan(&d.id, &d.user, &d.kind, &d.alert); err != nil {
				t.Fatal(err)
			}
			notice := fmt.Sprintf("/api/notifications/pageVerification/%d", d.alert)
			check := func(seen bool) {
				t.Helper()
				_, _, items, err := f.app.deliveryBatch(t.Context(), d)
				if err != nil || len(items) != 1 || items[0].ID != d.alert || items[0].Detail != kind || items[0].Seen != seen {
					t.Errorf("lost assignment mail: %+v %v", items, err)
				}
				var alerts []notification
				f.request(next.client, "GET", "/api/notifications", 200, nil, &alerts)
				var n int
				for _, a := range alerts {
					if a.Kind == "pageVerification" {
						n++
						if a.ID != d.alert || a.Seen != seen || a.Detail != kind {
							t.Fatal(alerts)
						}
					}
				}
				if n != 1 {
					t.Fatal(alerts)
				}
				if body := string(f.request(next.client, "GET", notice, 200, nil, nil)); !strings.Contains(body, p.Title) {
					t.Fatal(body)
				}
			}
			assign(3, next.id, 90)
			check(false)
			f.request(next.client, "POST", notice+"/read", 200, nil, nil)
			assign(4, next.id, 180)
			check(true)
			f.request(next.client, "PUT", path, 200, map[string]any{"action": "confirm", "userId": next.id, "revision": 5, "current": 0}, nil)
			f.request(next.client, "GET", notice, 404, nil, nil)
			assign(6, 1, 30)
			assign(7, next.id, 90)
			f.request(next.client, "GET", notice, 404, nil, nil)
			f.verificationNotices(next.client, p, "assigned")
		})
	}
}
