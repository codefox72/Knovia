package knovia

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

func reviewAlerts(f *fixture, client *http.Client, kind string) []notification {
	f.t.Helper()
	var alerts []notification
	f.request(client, "GET", "/api/notifications", 200, nil, &alerts)
	return slices.DeleteFunc(alerts, func(n notification) bool { return n.Kind != kind })
}

func TestDraftMemberAlertOnlyForNewGrants(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	other := addPermissionAccount(f, "other", space.ID)
	page := f.page(space.ID, 0, "正式页")
	review := page.api() + "/review"
	configure := func(ids ...int64) {
		t.Helper()
		f.request(f.admin, "PUT", review, 200, map[string]any{
			"enabled": true, "expectedSettingsRevision": f.settingsRevision(review),
			"draftMemberIds": ids, "reviewer": 1,
		}, nil)
	}
	configure(reader.id)
	configure(reader.id, other.id)
	configure(other.id, reader.id)
	for _, member := range []permissionAccount{reader, other} {
		alerts := reviewAlerts(f, member.client, "draftMember")
		if len(alerts) != 1 || alerts[0].Page != page.ID || alerts[0].Actor != "管理员" || alerts[0].Seen {
			t.Fatalf("member %d invitations: %+v", member.id, alerts)
		}
	}
	f.request(reader.client, "POST", "/api/notifications", 200, nil, nil)
	configure(reader.id, other.id)
	if alerts := reviewAlerts(f, reader.client, "draftMember"); len(alerts) != 1 || !alerts[0].Seen {
		t.Fatalf("unchanged grant reset the read state: %+v", alerts)
	}
	configure(other.id)
	if alerts := reviewAlerts(f, reader.client, "draftMember"); len(alerts) != 0 {
		t.Fatalf("revoked grant still visible: %+v", alerts)
	}
	configure(other.id, reader.id)
	if alerts := reviewAlerts(f, reader.client, "draftMember"); len(alerts) != 1 || alerts[0].Seen {
		t.Fatalf("renewed grant should have one current alert: %+v", alerts)
	}
}

func TestStandaloneReviewCommentNotifiesOnlyCurrentDraftOwner(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "draft-owner", space.ID)
	page := f.page(space.ID, 0, "正式页")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{
		"enabled": true, "expectedSettingsRevision": 0, "draftMemberIds": []int64{owner.id}, "reviewer": 1,
	}, nil)
	var state pageReviewStatus
	f.request(owner.client, "POST", review+"/draft", 201, nil, &state)
	id := state.Draft.ID
	act := func(client *http.Client, action string) {
		t.Helper()
		f.request(client, "POST", review+"/actions", 200, pageReviewAction{
			DraftID: id, Revision: state.Draft.Revision, Action: action, Text: "单独意见", Note: "请补充证据",
		}, &state)
	}
	act(owner.client, "comment")
	act(owner.client, "submit")
	act(f.admin, "comment")
	comment := state.Draft.Comments[len(state.Draft.Comments)-1]
	act(f.admin, "return")
	alerts := reviewAlerts(f, owner.client, "reviewComment")
	if len(alerts) != 1 || alerts[0].Page != page.ID || alerts[0].Draft != id || alerts[0].Request != comment.ID ||
		alerts[0].Actor != "管理员" || alerts[0].Title != page.Title {
		t.Fatalf("expected one link to the standalone comment, got %+v", alerts)
	}
	if got := reviewAlerts(f, f.admin, "reviewComment"); len(got) > 0 {
		t.Fatalf("reviewer received comment alert: %+v", got)
	}
	f.request(f.admin, "PUT", review, 200, map[string]any{
		"enabled": true, "expectedSettingsRevision": 1, "draftMemberIds": []int64{}, "reviewer": 1,
	}, nil)
	if got := reviewAlerts(f, owner.client, "reviewComment"); len(got) > 0 {
		t.Fatalf("revoked owner sees private comment alert: %+v", got)
	}
	if got := reviewAlerts(f, f.admin, "reviewBlocked"); len(got) != 1 || got[0].Draft != id {
		t.Fatalf("manager missing transfer notice after owner lost eligibility: %+v", got)
	}
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		DraftID: id, Revision: state.Draft.Revision, Action: "transfer", User: 1,
	}, nil)
	if got := reviewAlerts(f, f.admin, "reviewBlocked"); len(got) != 0 {
		t.Fatalf("stale transfer notice: %+v", got)
	}
}

func TestReadOnlyOncePublicationRetainsOnlyOfficialPageNotice(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "once-owner", space.ID)
	page := f.page(space.ID, 0, "正式页")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{
		"enabled": true, "duration": "once", "expectedSettingsRevision": 0, "reviewer": 1, "draftMemberIds": []int64{owner.id},
	}, nil)
	var state pageReviewStatus
	f.request(owner.client, "POST", review+"/draft", 201, nil, &state)
	id := state.Draft.ID
	act := func(client *http.Client, action string) {
		t.Helper()
		f.request(client, "POST", review+"/actions", 200, pageReviewAction{
			DraftID: id, Revision: state.Draft.Revision, Action: action, Note: "内部意见", Text: "内部留言",
		}, &state)
	}
	act(owner.client, "submit")
	act(f.admin, "return")
	if got := reviewAlerts(f, owner.client, "reviewResult"); len(got) != 1 || got[0].Round == 0 || got[0].Detail != "returned" {
		t.Fatalf("missing returned round before publication: %+v", got)
	}
	act(owner.client, "submit")
	act(f.admin, "comment")
	act(f.admin, "publish")
	var alerts []notification
	f.request(owner.client, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 1 || alerts[0].Kind != "reviewResult" || alerts[0].Page != page.ID || alerts[0].Title != page.Title ||
		alerts[0].Draft != 0 || alerts[0].Round != 0 || alerts[0].Actor != "" || alerts[0].Detail != "published" {
		t.Fatalf("expected only the public result with no review identifiers: %+v", alerts)
	}
	expectPagePermission(f, owner, page, "view")
	f.request(owner.client, "GET", fmt.Sprintf("%s/records/%d", review, id), 404, nil, nil)
	f.request(owner.client, "GET", review+"/draft", 404, nil, nil)
	setPermissionRows(f, page, "none")
	if got := reviewAlerts(f, owner.client, "reviewResult"); len(got) != 0 {
		t.Fatalf("result survived loss of page access: %+v", got)
	}
}

func TestOncePublicationDoesNotRestoreAnExplicitlyRevokedGrant(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	owner := addPermissionAccount(f, "removed-owner", space.ID)
	page := f.page(space.ID, 0, "正式页")
	review := page.api() + "/review"
	setMembers := func(members []int64) {
		t.Helper()
		f.request(f.admin, "PUT", review, 200, map[string]any{
			"enabled": true, "duration": "once", "expectedSettingsRevision": f.settingsRevision(review),
			"reviewer": 1, "draftMemberIds": members,
		}, nil)
	}
	setMembers([]int64{owner.id})
	var state pageReviewStatus
	f.request(owner.client, "POST", review+"/draft", 201, nil, &state)
	f.request(owner.client, "POST", review+"/actions", 200, pageReviewAction{
		DraftID: state.Draft.ID, Revision: state.Draft.Revision, Action: "submit",
	}, &state)
	setMembers([]int64{})
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		DraftID: state.Draft.ID, Revision: state.Draft.Revision, Action: "publish",
	}, nil)
	expectPagePermission(f, owner, page, "view")
	if got := reviewAlerts(f, owner.client, "reviewResult"); len(got) != 0 {
		t.Fatalf("explicitly revoked owner received a result: %+v", got)
	}
	if got := reviewAlerts(f, f.admin, "reviewBlocked"); len(got) != 0 {
		t.Fatalf("publication left a stale transfer notice: %+v", got)
	}
}

func TestBlockedReviewUsesFrozenVotersAndCurrentPermissions(t *testing.T) {
	for _, mode := range []string{"any", "all"} {
		t.Run(mode, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			owner := addPermissionAccount(f, "owner", space.ID)
			alice := addPermissionAccount(f, "alice", space.ID)
			bob := addPermissionAccount(f, "bob", space.ID)
			page := f.page(space.ID, 0, "会签")
			if mode == "any" {
				// Imported pages can have no known creator.
				if _, err := f.app.db.Exec("UPDATE page_creation SET creator_id=NULL WHERE page_id=?", page.ID); err != nil {
					t.Fatal(err)
				}
			}
			review := page.api() + "/review"
			f.request(f.admin, "PUT", review, 200, map[string]any{
				"enabled": true, "mode": mode, "expectedSettingsRevision": f.settingsRevision(review), "reviewers": []int64{alice.id, bob.id},
			}, nil)
			var state pageReviewStatus
			f.request(owner.client, "POST", review+"/draft", 201, nil, &state)
			act := func(client *http.Client, action string) {
				t.Helper()
				f.request(client, "POST", review+"/actions", 200, pageReviewAction{
					Action: action, DraftID: state.Draft.ID, Revision: state.Draft.Revision, Note: "说明",
				}, &state)
			}
			act(owner.client, "submit")
			if mode == "all" {
				act(alice.client, "publish") // Even prior approvers must stay eligible for unanimous publication.
			}
			f.request(f.admin, "PUT", review, 200, map[string]any{
				"enabled": true, "expectedSettingsRevision": f.settingsRevision(review), "reviewer": 1,
			}, nil)
			check := func(client *http.Client, count int) {
				t.Helper()
				alerts := reviewAlerts(f, client, "reviewBlocked")
				if len(alerts) != count || count == 1 && (alerts[0].Page != page.ID || alerts[0].Draft != state.Draft.ID || alerts[0].Request != state.Draft.Round.ID) {
					t.Fatalf("expected %d blocked alerts, got %+v", count, alerts)
				}
			}
			downgrade := []pageGrant{{User: alice.id, Role: "view"}}
			setPermissionRows(f, page, "inherit", downgrade...)
			if mode == "any" {
				check(owner.client, 0)
				downgrade = append(downgrade, pageGrant{User: bob.id, Role: "view"})
				setPermissionRows(f, page, "inherit", downgrade...)
			}
			check(owner.client, 1)
			check(f.admin, 1)
			check(bob.client, 0)
			f.request(owner.client, "POST", "/api/notifications", 200, nil, nil)
			setPermissionRows(f, page, "inherit", downgrade...)
			check(owner.client, 1)
			if got := reviewAlerts(f, owner.client, "reviewBlocked"); !got[0].Seen {
				t.Fatalf("unchanged blockage alerted twice: %+v", got)
			}
			setPermissionRows(f, page, "inherit")
			check(owner.client, 0)
			setPermissionRows(f, page, "inherit", downgrade...)
			check(owner.client, 1)
			if got := reviewAlerts(f, owner.client, "reviewBlocked"); got[0].Seen {
				t.Fatalf("new blockage did not alert again: %+v", got)
			}
			act(owner.client, "withdraw")
			check(owner.client, 0)
			act(owner.client, "discard")
			setPermissionRows(f, page, "inherit")
		})
	}
}
