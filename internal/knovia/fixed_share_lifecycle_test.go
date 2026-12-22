package knovia

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFixedRevocationNotifiesCreator(t *testing.T) {
	for _, mode := range []string{"individual", "policy", "opt-out", "pending", "expired"} {
		t.Run(mode, func(t *testing.T) {
			f := setupFixture(t)
			member := f.addAccountTestMember()
			f.allowDefaultPages(member, "edit")
			p := shareTestPage(f, f.member, 1, 0, "creator root")
			f.configureQueuedMail()
			f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailShareRevoked": mode != "opt-out"}, nil)
			d := prepareDelivery(f, f.member, p)
			var published deliveryResult
			if mode != "pending" {
				f.request(f.member, "POST", p.api()+"/delivery", 200, d.publish(), &published)
				f.request(browser(t), "GET", "/api/public/"+published.Share.Token, 200, nil, nil)
			}
			if mode == "expired" {
				if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch() WHERE id=?", d.Share.ID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "policy" {
				commit, _ := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 0, true, true))
				commit["confirmRevocation"] = true
				f.request(f.admin, "POST", policyEndpoint(1), 200, commit, nil)
			} else {
				f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", d.Share.ID), 200, nil, nil)
			}
			if mode != "pending" {
				f.request(browser(t), "GET", "/api/public/"+published.Share.Token, 404, nil, nil)
			}
			expected := "shareRevoked"
			if mode == "pending" || mode == "expired" {
				expected = "shareResult"
			}
			alerts := shareActivity(f, f.member, expected)
			if len(alerts) != 1 || alerts[0].Request != d.Share.ID {
				t.Fatalf("expected one %s, got %v", expected, alerts)
			}
			var mailCount int
			if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='shareRevoked' AND alert_id=?", alerts[0].ID).Scan(&mailCount); err != nil {
				t.Fatal(err)
			}
			if expected == "shareResult" || mode == "opt-out" {
				if mailCount != 0 {
					t.Fatalf("unexpected mail count %d", mailCount)
				}
				return
			}
			if mailCount != 1 {
				t.Fatalf("expected one queued revocation, got %d", mailCount)
			}
			subject, body := language("en").notificationMessage("https://example.test/", alerts)
			if strings.Contains(subject+body+alerts[0].Detail, published.Share.Token) || !strings.Contains(body, "?notice=shareRevoked-") {
				t.Fatalf("expected only an internal revocation notice, got %s", body)
			}
			setPermissionRows(f, p, "none")
			if len(shareActivity(f, f.member, "shareRevoked")) != 0 {
				t.Fatal("notice visible after loss of read access")
			}
		})
	}
}

func TestFixedReminderSurvivesPublication(t *testing.T) {
	for _, shortened := range []bool{false, true} {
		t.Run(fmt.Sprintf("policy=%t", shortened), func(t *testing.T) {
			f := setupFixture(t)
			member := f.addAccountTestMember()
			f.allowDefaultPages(member, "edit")
			p := shareTestPage(f, f.member, 1, 0, "root")
			f.configureQueuedMail()
			f.request(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailShareExpiry": true}, nil)
			deadline := time.Now().Unix() + 7*86400
			if shortened {
				deadline += 23 * 86400
			}
			var d deliveryResult
			f.request(f.member, "POST", p.api()+"/delivery", 200, map[string]any{"action": "prepare", "expiresAt": deadline}, &d)
			if shortened {
				commit, impact := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 1, false, true))
				f.request(f.admin, "POST", policyEndpoint(1), 200, commit, nil)
				deadline = impact.Deadline
				f.request(f.member, "GET", p.api()+"/delivery", 200, nil, &d)
			} else {
				if more, err := f.app.processShareReminders(t.Context(), deadline-86401); err != nil || more {
					t.Fatal("early reminder", more, err)
				}
				if more, err := f.app.processShareReminders(t.Context(), deadline-86400); err != nil || !more {
					t.Fatal("missing scheduled reminder", more, err)
				}
			}
			check := func() int64 {
				t.Helper()
				alerts := shareActivity(f, f.member, "shareExpiry")
				if len(alerts) != 1 || alerts[0].Request != d.Share.ID || alerts[0].To != deadline {
					t.Fatalf("expected one reminder at %d, got %v", deadline, alerts)
				}
				var n int
				if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='shareExpiry' AND alert_id=?", alerts[0].ID).Scan(&n); err != nil || n != 1 {
					t.Fatal("queued reminder", n, err)
				}
				return alerts[0].ID
			}
			prior := check()
			f.request(f.member, "POST", p.api()+"/delivery", 200, d.publish(), nil)
			if more, err := f.app.processShareReminders(t.Context(), deadline-1); err != nil || more {
				t.Fatal("duplicate reminder", more, err)
			}
			if check() != prior {
				t.Fatal("publication replaced alert")
			}
		})
	}
}

func TestFixedPolicyRejectsChangedManifest(t *testing.T) {
	for _, scenario := range []string{"remove", "refresh", "permissions"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupFixture(t)
			member := f.addAccountTestMember()
			f.allowDefaultPages(member, "edit")
			root := shareTestPage(f, f.member, 1, 0, "root")
			child := shareTestPage(f, f.member, 1, root.ID, "chapter")
			d := prepareDelivery(f, f.member, root, child.ID)
			path := root.api() + "/delivery"
			if scenario == "refresh" {
				f.request(f.member, "PUT", child.api(), 200, saveInput{Title: "changed", HTML: "<p>changed</p>"}, nil)
				f.request(f.member, "GET", path, 200, nil, &d)
			}
			confirm := func() map[string]any {
				commit, impact := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 0, true, true))
				if impact.Revoke != 1 {
					t.Fatal(impact)
				}
				commit["confirmRevocation"] = true
				return commit
			}
			stale := confirm()
			var revised deliveryResult
			switch scenario {
			case "permissions":
				f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
				setPermissionRows(f, child, "set:1")
				f.request(f.member, "GET", path, 200, nil, &revised)
			default:
				change := map[string]any{"action": scenario, "confirmation": d.Confirmation, "id": d.Share.ID}
				if scenario == "remove" {
					change["pages"] = []int64{child.ID}
				}
				f.request(f.member, "POST", path, 200, change, &revised)
			}
			if !revised.Ready || scenario == "remove" && len(revised.Chapters) != 1 || scenario == "refresh" && revised.Chapters[1].HistoryID == d.Chapters[1].HistoryID {
				t.Fatal(revised)
			}
			f.request(f.admin, "POST", policyEndpoint(1), 409, stale, nil)
			var preserved deliveryResult
			f.request(f.member, "GET", path, 200, nil, &preserved)
			if preserved.Confirmation != revised.Confirmation || !preserved.Share.Prepared {
				t.Fatal("lost revised selection")
			}
			f.request(f.admin, "POST", policyEndpoint(1), 200, confirm(), nil)
			if len(shareActivity(f, f.member, "shareResult")) != 1 {
				t.Fatal("fresh preview did not revoke prepared share")
			}
		})
	}
}

func TestFixedConsentAdviceAndRevisionZero(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "book")
	chapter := shareTestPage(f, writer.client, space.ID, root.ID, "new")
	var d deliveryResult
	path := root.api() + "/delivery"
	deadline := time.Now().Unix() + 7*86400
	passwordRequest(f, f.admin, "POST", path, map[string]any{"action": "prepare", "passwordAction": "set", "password": sampleSharePassword, "pages": []int64{chapter.ID}, "expiresAt": deadline}, 200, &d)
	var view struct {
		InvitationID int64
		Pages        []struct {
			Revision  *int64
			HistoryID int64
		}
	}
	invitation := fmt.Sprintf("/api/shares/%d/invitation", d.Share.ID)
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	if len(view.Pages) != 1 || view.Pages[0].Revision == nil || *view.Pages[0].Revision != 0 {
		t.Errorf("missing revision zero in invitation: %+v", view)
	}
	f.request(writer.client, "PATCH", invitation, 200, map[string]any{"invitationId": view.InvitationID, "decisions": []any{map[string]any{"pageId": chapter.ID, "state": "approved", "historyId": d.Chapters[1].HistoryID}}}, nil)
	f.request(f.admin, "GET", path, 200, nil, &d)
	f.request(f.admin, "POST", path, 200, d.publish(), nil)
	for _, change := range []map[string]any{
		{"id": d.Share.ID, "expectedExpiresAt": deadline, "expiresInDays": 30},
		{"id": d.Share.ID, "expectedAccessGeneration": 0, "passwordAction": "remove", "confirmPasswordRemoval": true},
	} {
		body := passwordRequest(f, f.admin, "PUT", root.api()+"/share", change, 409, nil).Body.String()
		if !strings.Contains(body, "取消分享") || !strings.Contains(body, "重新") || !strings.Contains(body, "缩短") || strings.Contains(body, "仅当前页面") {
			t.Errorf("not actionable for a fixed link: %s", body)
		}
	}
	passwordRequest(f, f.admin, "PUT", root.api()+"/share", map[string]any{"id": d.Share.ID, "expectedExpiresAt": deadline, "expiresInDays": 1, "expectedAccessGeneration": 0, "passwordAction": "change", "password": "new " + sampleSharePassword}, 200, nil)
}
