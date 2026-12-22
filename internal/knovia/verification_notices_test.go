package knovia

import (
	"fmt"
	"testing"
	"time"
)

func verificationNoticeFixture(t *testing.T) (*fixture, Page, permissionAccount) {
	t.Helper()
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	<-f.app.verificationDone
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "next", space.ID)
	f.configureAccountMail()
	f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	p := f.page(space.ID, 0, "交接手册")
	f.handoverPlan(p, 1)
	return f, p, owner
}

// Check both the inbox and the recipient's actual delivery snapshot.
func (f *fixture) verificationMail(owner permissionAccount, detail string, seen bool) delivery {
	f.t.Helper()
	var alerts []notification
	f.request(owner.client, "GET", "/api/notifications", 200, nil, &alerts)
	var d delivery
	var count int
	if err := f.app.db.QueryRow(`SELECT count(*) OVER (),id,user_id,kind,alert_id FROM notification_outbox
 WHERE user_id=? AND kind='pageVerification'`, owner.id).Scan(&count, &d.id, &d.user, &d.kind, &d.alert); err != nil || count != 1 {
		f.t.Fatalf("expected one queued %s, got %d (%v), inbox %+v", detail, count, err, alerts)
	}
	var n int
	for _, a := range alerts {
		if a.Kind == d.kind {
			n++
			if a.ID != d.alert || a.Detail != detail || a.Seen != seen {
				f.t.Fatalf("want %s seen=%v, got %+v", detail, seen, a)
			}
		}
	}
	_, _, mail, err := f.app.deliveryBatch(f.t.Context(), d)
	if err != nil || n != 1 || len(mail) != 1 || mail[0].ID != d.alert || mail[0].Detail != detail {
		f.t.Fatalf("expected one %s, inbox %+v, mail %+v, err %v", detail, alerts, mail, err)
	}
	return d
}

func TestHandoverPendingPageIndividuallyReassigned(t *testing.T) {
	f, p, owner := verificationNoticeFixture(t)
	interim := addPermissionAccount(f, "interim", p.Space)
	f.request(interim.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	in, _ := f.handoverPreview(p.Space, interim.id, p.ID)
	f.request(f.admin, "POST", handoverPath(p.Space), 200, in, nil)
	batch := f.verificationMail(interim, "batch", false)
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 2, "days": 30}, nil)
	f.request(interim.client, "GET", fmt.Sprintf("/api/notifications/pageVerification/%d", batch.alert), 404, nil, nil)
	if _, _, items, err := f.app.deliveryBatch(t.Context(), batch); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	d := f.verificationMail(owner, "assigned", false)
	setPermissionRows(f, p, "edit")
	if got := f.verificationMail(owner, "assigned", false); got != d {
		t.Fatal("ACL refresh replaced the assignment")
	}
}

func TestPageVerificationChangeAfterReadAssignment(t *testing.T) {
	f, p, owner := verificationNoticeFixture(t)
	path := p.api() + "/verification"
	f.request(f.admin, "PUT", path, 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": 0}, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 2, "days": 30}, nil)
	d := f.verificationMail(owner, "assigned", false)
	f.request(owner.client, "POST", fmt.Sprintf("/api/notifications/pageVerification/%d/read", d.alert), 200, nil, nil)
	setPermissionRows(f, p, "edit")
	if got := f.verificationMail(owner, "assigned", true); got != d {
		t.Fatal("ACL refresh replaced the assignment")
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Body: "第二版"}, &p)
	change := f.verificationMail(owner, "changed", false)
	if change.alert == d.alert || change.id == d.id {
		t.Fatal("content change reused the read assignment")
	}
	f.request(owner.client, "POST", fmt.Sprintf("/api/notifications/pageVerification/%d/read", change.alert), 200, nil, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, Body: "第三版"}, nil)
	setPermissionRows(f, p, "inherit")
	f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 3, "days": 90}, nil)
	if got := f.verificationMail(owner, "changed", true); got != change {
		t.Fatal("refresh replaced the read content change")
	}
	setPermissionRows(f, p, "none")
	f.verificationNotices(owner.client, p, "")
	if _, _, items, err := f.app.deliveryBatch(t.Context(), change); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestPageVerificationRescheduleCombinedDeadline(t *testing.T) {
	for _, state := range []string{"unread", "read", "delivered"} {
		t.Run(state, func(t *testing.T) {
			f, p, owner := verificationNoticeFixture(t)
			path := p.api() + "/verification"
			f.request(f.admin, "PUT", path, 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": 0}, nil)
			date := time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
			f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 2, "date": date}, nil)
			d := f.verificationMail(owner, "soon", false)
			notice := fmt.Sprintf("/api/notifications/pageVerification/%d", d.alert)
			if state != "unread" {
				f.request(owner.client, "POST", notice+"/read", 200, nil, nil)
			}
			if state == "delivered" {
				if _, err := f.app.db.Exec("DELETE FROM notification_outbox WHERE id=?", d.id); err != nil {
					t.Fatal(err)
				}
			}
			f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 3, "days": 30}, nil)
			if state == "delivered" {
				var a notification
				f.request(owner.client, "GET", notice, 200, nil, &a)
				var queued int
				if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='pageVerification'").Scan(&queued); err != nil || queued != 0 || !a.Seen || a.Detail != "assigned" {
					t.Fatal(queued, a, err)
				}
			} else if got := f.verificationMail(owner, "assigned", state == "read"); got != d {
				t.Fatal("reschedule replaced the assignment")
			}
			// The next real warning still has its own unread notice and mail.
			if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()+86400,remind_at=unixepoch()-1 WHERE page_id=?", p.ID); err != nil {
				t.Fatal(err)
			}
			if more, err := f.app.processVerificationReminders(t.Context(), time.Now().Unix()); err != nil || !more {
				t.Fatal(more, err)
			}
			f.verificationNotices(owner.client, p, "soon,assigned")
			var count int
			if err := f.app.db.QueryRow(`SELECT count(*) FROM activity_alerts a JOIN notification_outbox b
 ON b.alert_id=a.id AND b.user_id=a.user_id AND b.kind=a.kind
 WHERE a.page_id=? AND a.kind='pageVerification' AND a.detail='soon' AND a.seen=0 AND a.id<>?`, p.ID, d.alert).Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestPageVerificationRescheduleStandaloneDeadline(t *testing.T) {
	for _, origin := range []string{"confirmation", "batch"} {
		t.Run(origin, func(t *testing.T) {
			f, p, owner := verificationNoticeFixture(t)
			path := p.api() + "/verification"
			var batch delivery
			if origin == "batch" {
				f.request(f.admin, "PUT", path, 200, map[string]any{"action": "confirm", "userId": 1, "revision": 1, "current": 0}, nil)
				in, _ := f.handoverPreview(p.Space, owner.id, p.ID)
				f.request(f.admin, "POST", handoverPath(p.Space), 200, in, nil)
				batch = f.verificationMail(owner, "batch", false)
			} else {
				f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 1, "days": 30}, nil)
				f.request(owner.client, "PUT", path, 200, map[string]any{"action": "confirm", "userId": owner.id, "revision": 2, "current": 0}, nil)
			}
			date := time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
			f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 3, "date": date}, nil)
			f.verificationNotices(owner.client, p, "soon")
			f.request(f.admin, "PUT", path, 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "revision": 4, "days": 30}, nil)
			f.verificationNotices(owner.client, p, "")
			if origin == "batch" && f.verificationMail(owner, "batch", false) != batch {
				t.Fatal("reschedule replaced the batch")
			}
		})
	}
}
