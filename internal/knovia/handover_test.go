package knovia

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

type handoverResult struct {
	Preview, BatchID string
	Expires          int64
	Count            int
	Items            []struct {
		ID, OwnerID, DueAt   int64
		Title, Owner, Status string
		Draft                bool
	}
}

func handoverPath(space int64) string { return fmt.Sprintf("/api/spaces/%d/handover", space) }

func (f *fixture) handoverPreview(space, owner int64, ids ...int64) (map[string]any, handoverResult) {
	f.t.Helper()
	in := map[string]any{"userId": 1, "ownerId": owner, "pageIds": ids}
	var out handoverResult
	now := time.Now().Unix()
	f.request(f.admin, "POST", handoverPath(space)+"/preview", 200, in, &out)
	if out.Preview == "" || out.Expires < now+299 || out.Expires > time.Now().Unix()+300 {
		f.t.Fatal(out)
	}
	in["preview"], in["expires"] = out.Preview, out.Expires
	return in, out
}

func (f *fixture) handoverPlan(p Page, owner int64) {
	f.t.Helper()
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "ownerId": owner, "action": "assign", "revision": 0, "days": 30}, nil)
}

func TestHandoverSelectedOnlyKeepsHistoryAndDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	old := addPermissionAccount(f, "departing", space.ID)
	next := addPermissionAccount(f, "successor", space.ID)
	parent := f.page(space.ID, 0, "运行手册")
	selected := f.page(space.ID, parent.ID, "选中的页面")
	untouched := f.page(space.ID, parent.ID, "普通子页")
	for _, p := range []Page{parent, selected, untouched} {
		f.handoverPlan(p, old.id)
	}
	f.request(old.client, "PUT", parent.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": old.id, "revision": 1, "current": 0}, nil)
	var list maintenancePage
	f.request(f.admin, "GET", fmt.Sprintf("/api/spaces/%d/maintenance?userId=1&reason=owned", space.ID), 200, nil, &list)
	if len(list.Items) != 3 || list.Items[2].ID != parent.ID {
		t.Fatal(list)
	}
	if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1 WHERE page_id=?", parent.ID); err != nil {
		t.Fatal(err)
	}
	before := f.verificationAs(old.client, parent, "expired")
	review := selected.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": next.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	draft, err := activePageReviewDraft(f.app.db, selected.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{"action": "submit", "draftId": draft.ID, "revision": draft.Revision, "user": next.id}, nil)
	draft, err = activePageReviewDraft(f.app.db, selected.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": old.id, "suspended": true}, nil)
	f.verificationNotices(f.admin, parent, "handover")
	in, preview := f.handoverPreview(space.ID, next.id, selected.ID, parent.ID, selected.ID)
	if len(preview.Items) != 2 || preview.Items[0].DueAt != before.DueAt || preview.Items[0].OwnerID != old.id || preview.Items[0].Status != "expired" || preview.Items[0].Draft || !preview.Items[1].Draft {
		t.Fatal(preview)
	}
	f.verificationAs(f.admin, parent, "handover")
	var a, b handoverResult
	f.request(f.admin, "POST", handoverPath(space.ID), 200, in, &a)
	f.request(f.admin, "POST", handoverPath(space.ID), 200, in, &b)
	if a.Count != 2 || a.BatchID == "" || a.BatchID != b.BatchID {
		t.Fatal(a, b)
	}
	after := f.verificationAs(next.client, parent, "expired")
	if after.OwnerName != "successor" || !after.CanConfirm || after.ConfirmedAt != before.ConfirmedAt || after.ConfirmedBy != "departing" || after.DueAt != before.DueAt || after.HistoryID != before.HistoryID || after.Revision != 3 {
		t.Fatal(before, after)
	}
	f.verificationNotices(f.admin, parent, "")
	f.verificationAs(f.admin, untouched, "handover")
	if changed, err := activePageReviewDraft(f.app.db, selected.ID); err != nil || changed != draft {
		t.Fatal(changed, draft, err)
	}
	for query, want := range map[string]int{
		"SELECT count(*) FROM audit_events WHERE action='verification.handover' AND batch_id=?":                                              1,
		"SELECT count(*) FROM verification_transfers WHERE batch_id=? AND previous_owner_id=" + fmt.Sprint(old.id):                           2,
		"SELECT count(*) FROM page_creation WHERE creator_id=1 AND page_id IN (SELECT page_id FROM verification_transfers WHERE batch_id=?)": 2,
	} {
		var got int
		if err := f.app.db.QueryRow(query, a.BatchID).Scan(&got); err != nil || got != want {
			t.Fatal(query, got, err)
		}
	}
	expectPagePermission(f, next, parent, "edit")
}

func TestHandoverPreviewBindsSelectionActorAndPrivileges(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	next := addPermissionAccount(f, "next", space.ID)
	other := addPermissionAccount(f, "other", space.ID)
	outside := addPermissionAccount(f, "outsider", 0)
	if _, err := f.app.db.Exec("UPDATE users SET admin=1 WHERE id=?", outside.id); err != nil {
		t.Fatal(err)
	}
	a, b := f.page(space.ID, 0, "机密甲"), f.page(space.ID, 0, "机密乙")
	f.handoverPlan(a, 1)
	f.handoverPlan(b, 1)
	path := handoverPath(space.ID)
	in, preview := f.handoverPreview(space.ID, next.id, a.ID, b.ID)
	for _, acct := range []permissionAccount{next, outside} {
		change := maps.Clone(in)
		change["userId"] = acct.id
		for _, suffix := range []string{"/preview", "/candidates", ""} {
			if body := f.request(acct.client, "POST", path+suffix, 404, change, nil); strings.Contains(string(body), "机密") {
				t.Fatal(string(body))
			}
		}
	}
	for key, value := range map[string]any{"pageIds": []int64{a.ID}, "ownerId": other.id, "expires": preview.Expires + 1, "preview": "invalid"} {
		change := maps.Clone(in)
		change[key] = value
		f.request(f.admin, "POST", path, 409, change, nil)
	}
	f.request(f.admin, "POST", path, 409, map[string]any{"userId": 1, "pageIds": []int64{a.ID}, "ownerId": next.id}, nil)
	if _, err := f.app.db.Exec("INSERT INTO space_administrators(space_id,user_id) VALUES(?,?)", space.ID, other.id); err != nil {
		t.Fatal(err)
	}
	in["userId"] = other.id
	f.request(other.client, "POST", path, 409, in, nil)
	in["userId"] = 1
	setPermissionRows(f, b, "none", pageGrant{User: other.id, Role: "edit"})
	var people []reviewPerson
	f.request(f.admin, "POST", path+"/candidates", 200, in, &people)
	if len(people) != 1 || people[0].ID != other.id {
		t.Fatal(people)
	}
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	f.request(f.admin, "POST", path, 409, in, nil)
	if got := f.verificationAs(f.admin, a, "pending"); got.Revision != 1 {
		t.Fatal(got)
	}
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=? AND user_id=1", space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 404, in, nil)
}

func TestHandoverRejectsStaleStateAndRollsBack(t *testing.T) {
	for _, change := range []string{"suspended", "plan", "content", "tree", "deleted", "audit", "acl", "reorder", "group"} {
		t.Run(change, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			next := addPermissionAccount(f, "next", space.ID)
			a, b := f.page(space.ID, 0, "甲"), f.page(space.ID, 0, "乙")
			f.handoverPlan(a, 1)
			f.handoverPlan(b, 1)
			var group int64
			if change == "group" {
				group = permissionScenarioGroup(f, "editors", next)
				setPermissionRows(f, b, "edit", pageGrant{Group: group, Role: "edit"})
			}
			in, _ := f.handoverPreview(space.ID, next.id, a.ID, b.ID)
			status := 409
			var err error
			switch change {
			case "suspended":
				f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": next.id, "suspended": true}, nil)
			case "plan":
				f.request(f.admin, "PUT", b.api()+"/verification", 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
			case "content":
				f.request(f.admin, "PUT", b.api(), 200, saveInput{Title: b.Title, HTML: "<p>新</p>"}, nil)
			case "group":
				permissionGroupMembership(f, group, next, true)
			case "reorder":
				_, err = f.app.db.Exec("UPDATE pages SET sort=sort+1 WHERE id=?", b.ID)
			case "tree":
				_, err = f.app.db.Exec("UPDATE pages SET parent_id=? WHERE id=?", a.ID, b.ID)
			case "deleted":
				f.request(f.admin, "PATCH", b.api(), 200, map[string]bool{"deleted": true}, nil)
			case "acl":
				setPermissionRows(f, b, "view", pageGrant{User: next.id, Role: "edit"})
			case "audit":
				status = 500
				_, err = f.app.db.Exec(`CREATE TRIGGER fail_handover BEFORE INSERT ON audit_events WHEN NEW.action='verification.handover' BEGIN SELECT raise(ABORT,'handover audit failure'); END`)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.request(f.admin, "POST", handoverPath(space.ID), status, in, nil)
			if got := f.verificationAs(f.admin, a, "pending"); got.Revision != 1 || !got.CanConfirm {
				t.Fatal(got)
			}
			f.verificationNotices(f.admin, a, "assigned")
			var count int
			if err := f.app.db.QueryRow("SELECT count(*) FROM activity_alerts WHERE user_id=? AND kind='pageVerification'", next.id).Scan(&count); err != nil || count != 0 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestHandoverBoundedToOneSpaceAnd100DistinctPlans(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	next := addPermissionAccount(f, "next", space.ID)
	p := f.page(1, 0, "其他空间")
	f.handoverPlan(p, 1)
	path := handoverPath(space.ID)
	in := map[string]any{"userId": 1, "ownerId": next.id}
	for _, ids := range [][]int64{{}, {0}, {-1}} {
		in["pageIds"] = ids
		f.request(f.admin, "POST", path+"/preview", 400, in, nil)
	}
	in["pageIds"] = []int64{p.ID}
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	ids := []int64{}
	for i := range 101 {
		p = f.page(space.ID, 0, fmt.Sprint(i))
		f.handoverPlan(p, 1)
		ids = append(ids, p.ID)
	}
	in["pageIds"] = ids
	f.request(f.admin, "POST", path+"/preview", 400, in, nil)
	in, out := f.handoverPreview(space.ID, next.id, ids[:100]...)
	if len(out.Items) != 100 {
		t.Fatal(len(out.Items))
	}
	f.request(f.admin, "POST", path, 200, in, nil)
}

func TestHandoverOneInboxAndEmailSummaryRechecksEveryPage(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	next := addPermissionAccount(f, "next", space.ID)
	a, b := f.page(space.ID, 0, "页面甲"), f.page(space.ID, 0, "机密乙")
	for _, p := range []Page{a, b} {
		f.handoverPlan(p, 1)
	}
	f.request(next.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	in, _ := f.handoverPreview(space.ID, next.id, a.ID, b.ID)
	f.request(f.admin, "POST", handoverPath(space.ID), 200, in, nil)
	f.verificationNotices(f.admin, a, "")
	check := func(want int) int64 {
		var alerts []notification
		f.request(next.client, "GET", "/api/notifications", 200, nil, &alerts)
		var id int64
		for _, n := range alerts {
			if n.Kind != "pageVerification" {
				continue
			}
			if id != 0 || n.Detail != "batch" || n.Updates != int64(want) || n.Title != "" || n.Page != 0 {
				t.Fatal(alerts)
			}
			id = n.ID
		}
		if (want == 0) != (id == 0) {
			t.Fatal(alerts)
		}
		return id
	}
	id := check(2)
	var d delivery
	var n int
	if err := f.app.db.QueryRow("SELECT count(*),id,user_id,kind,alert_id FROM notification_outbox WHERE kind='pageVerification' AND user_id=?", next.id).Scan(&n, &d.id, &d.user, &d.kind, &d.alert); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	path := fmt.Sprintf("/api/notifications/pageVerification/%d", id)
	f.request(next.client, "POST", path+"/read", 200, nil, nil)
	setPermissionRows(f, b, "none")
	if check(1) != id {
		t.Fatal("summary replaced")
	}
	if body := string(f.request(next.client, "GET", path, 200, nil, nil)); strings.Contains(body, b.Title) || !strings.Contains(body, a.Title) {
		t.Fatal(body)
	}
	_, _, alerts, err := f.app.deliveryBatch(t.Context(), d)
	if err != nil || len(alerts) != 1 || alerts[0].Updates != 1 {
		t.Fatal(alerts, err)
	}
	for lang, want := range map[language]string{"en": "1 page", "zh-CN": "1 页", "zh-TW": "1 頁"} {
		subject, body := lang.notificationMessage("http://example.test/", alerts)
		if !strings.Contains(subject+body, want) || strings.Contains(body, b.Title) || !strings.Contains(body, "?notice=pageVerification-") {
			t.Fatal(subject, body)
		}
	}
	f.request(next.client, "PUT", a.api()+"/verification", 200, map[string]any{"action": "confirm", "userId": next.id, "revision": 2, "current": 0}, nil)
	check(0)
	f.request(next.client, "GET", path, 404, nil, nil)
	if _, _, alerts, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(alerts) != 0 {
		t.Fatal(alerts, err)
	}
}
