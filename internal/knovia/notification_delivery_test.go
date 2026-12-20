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
