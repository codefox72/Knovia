package knovia

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestShareDeadlineReminderDelivery(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "publisher", space.ID)
	page := shareTestPage(f, author.client, space.ID, 0, "Sensitive external title")
	path := page.api() + "/share"
	var r expiryResult
	f.request(author.client, "PUT", path, 200, map[string]any{"expectedAbsent": true, "expiresInDays": 7}, &r)
	get := func(want int) []notification {
		t.Helper()
		alerts := shareActivity(f, author.client, "shareExpiry")
		if len(alerts) != want {
			t.Fatalf("got %d reminders want %d", len(alerts), want)
		}
		return alerts
	}
	get(0)
	if alerts := shareActivity(f, f.admin, "shareExpiry"); len(alerts) != 0 {
		t.Fatal(alerts)
	}
	queued := func(want int) {
		t.Helper()
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=? AND kind='shareExpiry'", author.id).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	queued(0)
	var due int64
	if err := f.app.db.QueryRow("SELECT due FROM share_reminders WHERE share_id=?", r.Share.ID).Scan(&due); err != nil || due != r.Share.ExpiresAt-86400 {
		t.Fatal(due, err)
	}
	// Simulate reaching the deadline using the saved cursor. Avoid changing
	// the server's wall clock or enabling a real SMTP account.
	trigger := func() {
		t.Helper()
		if _, err := f.app.db.Exec("UPDATE share_reminders SET due=unixepoch() WHERE share_id=?", r.Share.ID); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := f.app.processShareReminders(t.Context(), time.Now().Unix()); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.configureQueuedMail()
	f.request(author.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailShareExpiry": true}, nil)
	trigger()
	alert := get(1)[0]
	queued(1)
	if alert.Page != page.ID || alert.Seen || alert.To != r.Share.ExpiresAt || alert.Request != r.Share.ID {
		t.Fatal(alert)
	}
	for _, lang := range []language{"zh-CN", "zh-TW", "en"} {
		subject, body := lang.notificationMessage("https://example.test/", []notification{alert})
		if !strings.Contains(body, fmt.Sprintf("?notice=shareExpiry-%d", alert.ID)) || strings.Contains(subject+body, r.Share.Token) || strings.Contains(body, page.Title) || subject == "" {
			t.Fatal(subject, body)
		}
	}
	notice := fmt.Sprintf("/api/notifications/shareExpiry/%d", alert.ID)
	f.request(author.client, "POST", notice+"/read", 200, nil, nil)
	if !get(1)[0].Seen {
		t.Fatal("read state")
	}
	f.request(f.admin, "GET", notice, 404, nil, nil)
	f.request(author.client, "PUT", path, 200, map[string]any{"id": r.Share.ID, "expectedExpiresAt": r.Share.ExpiresAt, "expiresInDays": 30}, &r)
	queued(0)
	get(0)
	f.request(author.client, "GET", notice, 404, nil, nil)
	trigger()
	second := get(1)[0]
	if alerts := shareActivity(f, f.admin, "shareExpiry"); len(alerts) != 0 {
		t.Fatal(alerts)
	}
	d := delivery{user: author.id, kind: "shareExpiry", alert: second.ID}
	if err := f.app.db.QueryRow("SELECT id FROM notification_outbox WHERE kind=? AND user_id=? AND alert_id=?", d.kind, d.user, d.alert).Scan(&d.id); err != nil {
		t.Fatal(err)
	}
	if _, user, items, err := f.app.deliveryBatch(t.Context(), d); err != nil || user.ID != author.id || len(items) != 1 || items[0].ID != second.ID {
		t.Fatal(user, items, err)
	}
	setPermissionRows(f, page, "none")
	get(0)
	if _, _, items, err := f.app.deliveryBatch(t.Context(), d); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	f.request(author.client, "GET", fmt.Sprintf("/api/notifications/shareExpiry/%d", second.ID), 404, nil, nil)
	if _, err := f.app.db.Exec("DELETE FROM external_shares WHERE id=?", r.Share.ID); err != nil {
		t.Fatal(err)
	}
	queued(0)
}

func TestShareDeadlineShortLinksDelayedAndOptOut(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "临时操作文档")
	path := page.api() + "/share"
	var r expiryResult
	f.request(f.admin, "PUT", path, 200, map[string]any{"expectedAbsent": true, "expiresInDays": 1}, &r)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM share_reminders").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, days := range []int{7, 30} {
		f.request(f.admin, "PUT", path, 200, map[string]any{"id": r.Share.ID, "expectedExpiresAt": r.Share.ExpiresAt, "expiresInDays": days}, &r)
		now := r.Share.ExpiresAt - 86400
		if days == 30 {
			now = r.Share.ExpiresAt
		}
		if more, err := f.app.processShareReminders(t.Context(), now); err != nil || !more {
			t.Fatal(more, err)
		}
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='shareExpiry'").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		alerts := shareActivity(f, f.admin, "shareExpiry")
		if (len(alerts) == 1) != (days == 7) {
			t.Fatal(alerts)
		}
	}
}
