package knovia

import (
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestSpaceDeletionNotifiesAdminsOnce(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	mailbox := f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/account/notification-preferences", 200,
		map[string]bool{"emailSpaceDeletion": true}, nil)

	var space Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "申请通知测试"}, &space)
	path := fmt.Sprintf("/api/spaces/%d/deletion", space.ID)
	var pending pendingSpaceDeletion
	f.request(f.member, "POST", path, 202, nil, &pending)
	f.request(f.member, "POST", path, 202, nil, nil)

	var alerts []struct {
		Kind    string
		Space   int64
		Request int64
		Seen    bool
	}
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 1 || alerts[0].Kind != "spaceDeletion" || alerts[0].Space != space.ID ||
		alerts[0].Request != pending.ID || alerts[0].Seen {
		t.Fatalf("unexpected approval notifications: %+v", alerts)
	}
	f.request(f.member, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 0 {
		t.Fatalf("approval notices leaked to member: %+v", alerts)
	}
	assertNotificationMail(t, mailbox, "admin@example.test",
		fmt.Sprintf("https://docs.example.test/?settings=spaces&deletionRequest=%d", pending.ID))

	var summary struct{ Unread bool }
	f.request(f.admin, "GET", "/api/notifications/unread", 200, nil, &summary)
	if !summary.Unread {
		t.Fatal("new deletion request must be unread")
	}
	f.request(f.admin, "POST", fmt.Sprintf("/api/notifications/spaceDeletion/%d/read", pending.ID), 200, nil, nil)
	f.request(f.admin, "GET", "/api/notifications/unread", 200, nil, &summary)
	if summary.Unread {
		t.Fatal("read deletion request still flagged as unread")
	}
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d?deletionRequest=%d", space.ID, pending.ID), 200, nil, nil)
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 0 {
		t.Fatalf("resolved request left a stale notification: %+v", alerts)
	}
}

func TestMentionEmailIsOptIn(t *testing.T) {
	f := setupFixture(t)
	memberID := f.addAccountTestMember()
	f.allowDefaultPages(memberID, "view")
	mailbox := f.configureAccountMail()

	var preferences struct{ EmailMentions bool }
	f.request(f.member, "GET", "/api/account/notification-preferences", 200, nil, &preferences)
	if preferences.EmailMentions {
		t.Fatal("mention emails should start disabled")
	}
	first := f.page(1, 0, "仅站内提醒")
	mention := fmt.Sprintf(`<p><span data-mention="%d">@成员</span></p>`, memberID)
	f.request(f.admin, "PUT", first.api(), 200, saveInput{Title: first.Title, HTML: mention}, nil)
	select {
	case <-mailbox:
		t.Fatal("mention sent email without opt-in")
	case <-time.After(100 * time.Millisecond):
	}

	f.request(f.member, "PUT", "/api/account/notification-preferences", 200,
		map[string]bool{"emailMentions": true}, &preferences)
	if !preferences.EmailMentions {
		t.Fatal("mention email preference was not saved")
	}
	second := f.page(1, 0, "邮件提醒")
	f.request(f.admin, "PUT", second.api(), 200, saveInput{Title: second.Title, HTML: mention}, nil)
	assertNotificationMail(t, mailbox, "member@example.test", fmt.Sprintf("https://docs.example.test/?page=%d", second.ID))
}

func assertNotificationMail(t *testing.T, mailbox <-chan receivedSMTPMail, recipient, link string) {
	t.Helper()
	select {
	case received := <-mailbox:
		if received.to != "<"+recipient+">" {
			t.Fatalf("wrong notification recipient: %s", received.to)
		}
		message, err := mail.ReadMessage(strings.NewReader(received.data))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), link) {
			t.Fatalf("notification mail missing link: %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("notification email did not reach the test mailbox")
	}
}
