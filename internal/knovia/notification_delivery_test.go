package knovia

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNotificationDeliveryAfterWaitingForWriter(t *testing.T) {
	for _, change := range []string{"unsubscribe", "verification", "opt-out", "address"} {
		t.Run(change, func(t *testing.T) {
			f := setupFixture(t)
			f.app.stopHistory()
			<-f.app.mailDone // Drive the real worker synchronously against a local SMTP relay.
			user := f.addAccountTestMember()
			f.allowDefaultPages(user, "edit")
			mailbox := f.configureAccountMail()
			p := f.page(1, 0, "OldTitle")
			f.request(f.member, "PUT", "/api/account/notification-preferences", 200,
				map[string]bool{"emailPageWatch": true, "emailPageVerification": true}, nil)
			if change == "verification" {
				f.request(f.admin, "PUT", p.api()+"/verification", 200,
					map[string]any{"userId": 1, "action": "assign", "ownerId": user, "days": 90, "revision": 0}, nil)
			} else {
				watchScope(f, p, "page", true)
				capturePageWatchEdit(f, &p, "revision", time.Now())
				releaseWatches(f)
			}
			if _, err := f.app.db.Exec("UPDATE notification_outbox SET attempts=1,due=unixepoch()-1"); err != nil {
				t.Fatal(err)
			}
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			switch change {
			case "unsubscribe":
				_, err = tx.Exec("DELETE FROM page_watches WHERE user_id=?", user)
				if err == nil {
					err = pruneWatchDeliveries(tx, watchPruneTarget{user: user, page: p.ID})
				}
			case "verification":
				// Leave the assignment queued but revoke the owner's eligibility.
				_, err = tx.Exec("UPDATE spaces SET default_role='view' WHERE id=1")
			case "opt-out":
				_, err = tx.Exec("DELETE FROM notification_email_events WHERE user_id=?", user)
			case "address":
				_, err = tx.Exec("UPDATE users SET email='new@example.test' WHERE id=?", user)
				if err == nil {
					_, err = tx.Exec("UPDATE pages SET title='NewTitle' WHERE id=?", p.ID)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			waiters := f.app.db.Stats().WaitCount
			done := make(chan error, 1)
			go func() { done <- f.app.deliverNextNotification(t.Context()) }()
			for deadline := time.Now().Add(3 * time.Second); f.app.db.Stats().WaitCount == waiters; {
				if time.Now().After(deadline) {
					t.Fatal("delivery did not wait for the writer")
				}
				time.Sleep(time.Millisecond)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err = <-done; err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			select {
			case sent := <-mailbox:
				if change != "address" || sent.to != "<new@example.test>" || !strings.Contains(sent.data, "NewTitle") || strings.Contains(sent.data, "OldTitle") {
					t.Fatalf("sent stale mail after %s to %s", change, sent.to)
				}
			default:
				if change == "address" {
					t.Fatal("missing mail for the current address")
				}
			}
			var queued int
			if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&queued); err != nil || queued != 0 {
				t.Fatal("stale retry", queued, err)
			}
		})
	}
}

func TestNotificationDeliveryFailedHandoverAllowsNextRecipient(t *testing.T) {
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	space := permissionScenarioSpace(f, "edit")
	blocked := addPermissionAccount(f, "blocked", space.ID)
	next := addPermissionAccount(f, "next", space.ID)
	mail := f.configureAccountMail()
	a, b := f.page(space.ID, 0, "Broken"), f.page(space.ID, 0, "Healthy")
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "维护", "abilities": []string{"edit"}}, nil)
	setPermissionRows(f, a, "set:1")
	f.handoverPlan(a, 1)
	for _, owner := range []permissionAccount{blocked, next} {
		f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailPageVerification": true}, nil)
	}
	in, _ := f.handoverPreview(space.ID, blocked.id, a.ID)
	f.request(f.admin, "POST", handoverPath(space.ID), 200, in, nil)
	f.handoverPlan(b, next.id)
	if _, err := f.app.db.Exec("UPDATE permission_sets SET id=2 WHERE id=1; UPDATE notification_outbox SET due=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err == nil {
		t.Fatal("expected missing permission definition")
	}
	if err := f.app.deliverNextNotification(t.Context()); err != nil {
		t.Fatalf("healthy recipient blocked by failed lookup: %v", err)
	}
	assertNotificationMail(t, mail, "next@permissions.example.test", "Healthy")
	var pending int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=? AND attempts=0 AND due>unixepoch()", blocked.id).Scan(&pending); err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	if _, err := f.app.db.Exec("UPDATE permission_sets SET id=1 WHERE id=2; UPDATE notification_outbox SET due=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertNotificationMail(t, mail, "blocked@permissions.example.test", "?notice=pageVerification-")
}

func TestNotificationDeliveryLookupFailureDefersOnlyDueThread(t *testing.T) {
	f := setupFixture(t)
	f.app.stopHistory()
	<-f.app.mailDone
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	p := f.page(1, 0, "讨论页")
	f.configureAccountMail()
	f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailCommentReplies": true}, nil)
	reply := func(thread int64) int64 {
		t.Helper()
		var id int64
		if err := f.app.db.QueryRow("INSERT INTO activity_alerts(user_id,page_id,kind,request_id) VALUES(?,?,'commentReply',?) RETURNING id", user, p.ID, thread).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second, other, future := reply(11), reply(11), reply(12), reply(11)
	if _, err := f.app.db.Exec("UPDATE notification_outbox SET due=CASE WHEN alert_id=? THEN 2147483647 ELSE 1 END", future); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("ALTER TABLE page_review_alert_rounds RENAME TO unavailable_rounds"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err == nil {
		t.Fatal("expected a failed inbox read")
	}
	if _, err := f.app.db.Exec("ALTER TABLE unavailable_rounds RENAME TO page_review_alert_rounds"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{first, second, other, future} {
		var due int64
		if err := f.app.db.QueryRow("SELECT due FROM notification_outbox WHERE alert_id=? AND attempts=0", id).Scan(&due); err != nil {
			t.Fatal(err)
		}
		if id == other && due != 1 || id == future && due != 2147483647 || (id == first || id == second) && due <= time.Now().Unix() {
			t.Fatalf("reply %d has unexpected due %d", id, due)
		}
	}
	// A new reply cannot pull the deferred batch into the next thread digest.
	d := delivery{kind: "commentReply", user: user, alert: reply(11)}
	if err := f.app.db.QueryRow("UPDATE notification_outbox SET due=unixepoch()-1 WHERE alert_id=? RETURNING id", d.alert).Scan(&d.id); err != nil {
		t.Fatal(err)
	}
	if ids, _, items, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(ids) != 1 || ids[0] != d.id || len(items) != 1 {
		t.Fatal(ids, items, err)
	}
}
