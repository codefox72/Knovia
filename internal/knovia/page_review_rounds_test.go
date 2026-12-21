package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestPageReviewAllRoundsKeepDecisionsAndPersonalComparison(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	alice := addPermissionAccount(f, "alice-reviewer", space.ID)
	bob := addPermissionAccount(f, "bob-reviewer", space.ID)
	chris := addPermissionAccount(f, "chris-reviewer", space.ID)
	other := addPermissionAccount(f, "other-editor", space.ID)
	page := f.page(space.ID, 0, "正式稿")
	review := page.api() + "/review"
	policy := func(ids ...int64) {
		f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "mode": "all", "reviewers": ids}, nil)
	}
	policy(alice.id, bob.id)
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	draftID := state.Draft.ID
	edit := func(title string) {
		var version reviewDraftPage
		f.request(f.admin, "GET", review+"/draft", 200, nil, &version)
		f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draftID, "revision": version.Revision, "epoch": version.Epoch,
			"title": title, "html": "<p>" + title + "</p>", "body": title}, &version)
		state.Draft.Revision = version.Revision
	}
	action := func(client *http.Client, operation, note string, roundID int64, expected int) {
		input := pageReviewAction{Action: operation, Note: note, RoundID: roundID, DraftID: draftID, Revision: state.Draft.Revision}
		var next pageReviewStatus
		f.request(client, "POST", review+"/actions", expected, input, &next)
		if expected == 200 {
			state = next
		}
	}
	edit("第一次送审")
	action(f.admin, "submit", "第一轮", 0, 200)
	first := state.Draft.Round.ID
	policy(chris.id, alice.id, bob.id)
	action(alice.client, "publish", "第一轮同意", first, 200)
	operationEvent(f, space.ID, alice.id, page.ID, "page", "review.approve", "success")
	f.assertOperationRows("audit_events WHERE action='review.publish'", 0)
	if !state.Enabled || state.Duration != "once" || state.Draft == nil || state.Draft.CanReview || len(state.Draft.Round.Reviewers) != 2 || state.Draft.Round.Mode != "all" || state.Draft.Round.State != "pending" {
		t.Fatalf("partial approval changed frozen routing or ended the draft: %+v", state)
	}
	action(alice.client, "publish", "重复", first, 409)
	action(chris.client, "return", "未指派", first, 403)
	action(bob.client, "return", "补充证明", first, 200)
	if state.Draft.Round.State != "returned" {
		t.Fatalf("round did not close: %+v", state.Draft.Round)
	}
	edit("其他人重新编辑后的版本")
	action(f.admin, "submit", "第二轮", 0, 200)
	second := state.Draft.Round.ID
	if first == second || state.Draft.Round.Number != 2 || len(state.Draft.Round.Reviewers) != 3 {
		t.Fatalf("unexpected second round: %+v", state.Draft.Round)
	}
	for _, v := range state.Draft.Round.Reviewers {
		if v.Decision != "pending" {
			t.Fatalf("old vote reused: %+v", v)
		}
	}
	action(bob.client, "publish", "旧轮次", first, 409)
	type comparison struct {
		Before, After Page
		Previous      *priorReview
		Feedback      []reviewFeedback
		Round         reviewRound
	}
	url := fmt.Sprintf("%s/compare?draftId=%d&roundId=%d", review, draftID, second)
	for _, test := range []struct {
		actor          permissionAccount
		decision, note string
	}{{alice, "approved", "第一轮同意"}, {bob, "returned", "补充证明"}, {chris, "", ""}} {
		var compared comparison
		f.request(test.actor.client, "GET", url, 200, nil, &compared)
		if test.decision == "" {
			if compared.Previous != nil {
				t.Fatalf("new reviewer got previous decision: %+v", compared.Previous)
			}
		} else if compared.Previous == nil || compared.Previous.ID != first || compared.Previous.Title != "第一次送审" || compared.Previous.HTML != "<p>第一次送审</p>" || compared.Previous.Decision != test.decision || compared.Previous.Note != test.note {
			t.Fatalf("incorrect personal baseline for %d: %+v", test.actor.id, compared)
		}
		if compared.Before.Title != "正式稿" || compared.After.Title != "其他人重新编辑后的版本" || len(compared.Feedback) != 1 || compared.Feedback[0].Text != "补充证明" {
			t.Fatalf("incorrect comparison: %+v", compared)
		}
	}
	action(bob.client, "publish", "同意", second, 200)
	action(chris.client, "publish", "同意", second, 200)
	setPermissionRows(f, page, "edit", pageGrant{User: bob.id, Role: "view"})
	action(alice.client, "publish", "同意", second, 409)
	setPermissionRows(f, page, "inherit")
	action(alice.client, "publish", "同意", second, 200)
	if state.Enabled || state.CanCreate || state.Draft != nil || state.LastPublished == nil || state.LastPublished.Round.State != "published" {
		t.Fatalf("all approvals did not release: %+v", state)
	}
	var published Page
	f.request(f.admin, "GET", page.api(), 200, nil, &published)
	if published.Title != "其他人重新编辑后的版本" || published.Revision != page.Revision+1 {
		t.Fatalf("wrong publication: %+v", published)
	}
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 3, "enabled": false}, nil)
	if got := f.settingsRevision(review); got != 3 {
		t.Fatalf("one-time publication and already-disabled save left settingsRevision %d, want 3", got)
	}
	var old comparison
	url = fmt.Sprintf("%s/compare?draftId=%d&roundId=%d", review, draftID, first)
	f.request(alice.client, "GET", url, 200, nil, &old)
	if old.Round.State != "returned" || old.After.Title != "第一次送审" {
		t.Fatalf("old link lost its round: %+v", old)
	}
	f.request(other.client, "GET", url, 404, nil, nil)
	var alerts []notification
	f.request(alice.client, "GET", "/api/notifications", 200, nil, &alerts)
	var received []int64
	for _, a := range alerts {
		if a.Kind == "reviewRequest" {
			if !a.Seen {
				t.Fatalf("resolved request remains unread: %+v", a)
			}
			received = append(received, a.Round)
		}
	}
	slices.Sort(received)
	if !slices.Equal(received, []int64{first, second}) {
		t.Fatalf("old requests did not retain individual rounds: %+v", alerts)
	}
	setPermissionRows(f, page, "edit", pageGrant{User: alice.id, Role: "view"})
	f.request(alice.client, "GET", url, 404, nil, nil)
	alerts = nil
	f.request(alice.client, "GET", "/api/notifications", 200, nil, &alerts)
	if len(excludingMembershipAlerts(alerts)) != 0 {
		t.Fatalf("removed editor sees private review alerts: %+v", alerts)
	}
}

func TestSingleDraftReviewClosesOnDiscardAndClearsGrants(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	author := addPermissionAccount(f, "one-draft-author", space.ID)
	page := f.page(space.ID, 0, "临时修订")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 400, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1, "duration": "unknown"}, nil)
	policy := map[string]any{"expectedSettingsRevision": 0, "enabled": true, "expectedEnabled": false, "reviewer": 1, "duration": "once", "draftMemberIds": []int64{author.id}}
	f.request(f.admin, "PUT", review, 200, policy, nil)
	var state pageReviewStatus
	f.request(author.client, "POST", review+"/draft", 201, nil, &state)
	id := state.Draft.ID
	action := func(name, note string, code int) pageReviewStatus {
		t.Helper()
		var next pageReviewStatus
		f.request(author.client, "POST", review+"/actions", code, pageReviewAction{
			Action: name, Note: note, DraftID: id, Revision: state.Draft.Revision,
		}, &next)
		return next
	}
	state = action("submit", "", 200)
	state = action("withdraw", "", 200)
	if !state.Enabled || !state.Draft.CanEdit {
		t.Fatal("withdrawing the submission closed the page's review")
	}
	action("discard", "", 400)
	state = action("discard", "修订已取消", 200)
	if state.Enabled || state.HasDraft || state.CanCreate {
		t.Fatalf("discard left temporary access: %+v", state)
	}
	if got := f.settingsRevision(review); got != 2 {
		t.Fatalf("one-time discard left settingsRevision %d, want 2", got)
	}
	f.request(f.admin, "PUT", review, 409, map[string]any{"expectedSettingsRevision": 2, "enabled": true, "expectedEnabled": true, "reviewer": 1}, nil)
	var settings struct {
		Enabled      bool
		Duration     string
		DraftMembers []reviewPerson
	}
	f.request(f.admin, "GET", review+"/settings", 200, nil, &settings)
	if settings.Enabled || settings.Duration != "once" || len(settings.DraftMembers) != 0 {
		t.Fatalf("unexpected settings after discard: %+v", settings)
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s/records/%d", review, id), 200, nil, nil)
	var official Page
	f.request(author.client, "GET", page.api(), 200, nil, &official)
	if official.Title != page.Title || official.Revision != page.Revision || official.Writable || official.ReviewEnabled {
		t.Fatalf("discard affected the official version or its permissions: %+v", official)
	}
}

func TestPageReviewCreatorPolicyAndAnyRoundRace(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	creator := addPermissionAccount(f, "page-creator", space.ID)
	writer := addPermissionAccount(f, "round-writer", space.ID)
	alice := addPermissionAccount(f, "round-alice", space.ID)
	bob := addPermissionAccount(f, "round-bob", space.ID)
	revoked := addPermissionAccount(f, "round-revoked", space.ID)
	var page Page
	f.request(creator.client, "POST", "/api/pages", 201, Page{Space: space.ID, Title: "多人审阅"}, &page)
	review := page.api() + "/review"
	set := func(mode string, code int, ids ...int64) {
		f.request(creator.client, "PUT", review, code, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "mode": mode, "reviewers": ids}, nil)
	}
	set("bad", 400, alice.id)
	set("all", 400, alice.id, alice.id)
	set("any", 400)
	set("all", 200, creator.id, writer.id, alice.id, bob.id, revoked.id)
	var settings struct {
		SelfID    int64
		Mode      string
		Reviewers []reviewPerson
	}
	f.request(creator.client, "GET", review+"/settings", 200, nil, &settings)
	if settings.SelfID != creator.id || settings.Mode != "all" || len(settings.Reviewers) != 5 {
		t.Fatalf("creator settings: %+v", settings)
	}
	f.request(creator.client, "GET", page.api()+"/permissions", 404, nil, nil)
	var state pageReviewStatus
	f.request(creator.client, "POST", review+"/draft", 201, nil, &state)
	draftID := state.Draft.ID
	var version reviewDraftPage
	f.request(writer.client, "GET", review+"/draft", 200, nil, &version)
	f.request(writer.client, "PUT", review+"/draft", 200, map[string]any{"draftId": draftID, "revision": version.Revision, "epoch": version.Epoch, "title": "修改", "html": "<p>新稿</p>"}, &version)
	setPermissionRows(f, page, "edit", pageGrant{User: revoked.id, Role: "view"})
	f.request(creator.client, "GET", review, 200, nil, &state)
	if len(state.Exclusions) != 3 || len(state.EligibleReviewers) != 2 || state.SubmitIssue == "" {
		t.Fatalf("missing all-mode submission blockers: %+v", state)
	}
	input := pageReviewAction{Action: "submit", DraftID: draftID, Revision: version.Revision}
	f.request(creator.client, "POST", review+"/actions", 409, input, nil)
	// Configure while the member is eligible, then remove the right again before submitting.
	setPermissionRows(f, page, "inherit")
	set("any", 200, creator.id, writer.id, alice.id, bob.id, revoked.id)
	setPermissionRows(f, page, "edit", pageGrant{User: revoked.id, Role: "view"})
	input.ReviewerIDs = []int64{alice.id, bob.id, revoked.id}
	f.request(creator.client, "POST", review+"/actions", 409, input, nil)
	input.ReviewerIDs = []int64{alice.id, bob.id}
	f.request(creator.client, "POST", review+"/actions", 200, input, &state)
	if state.Draft.Round.Mode != "any" || len(state.Draft.Round.Reviewers) != 2 {
		t.Fatalf("eligibility was not frozen: %+v", state.Draft.Round)
	}
	input = pageReviewAction{Action: "publish", RoundID: state.Draft.Round.ID, Revision: state.Draft.Revision, DraftID: draftID}
	f.request(creator.client, "POST", review+"/actions", 403, input, nil)
	f.request(writer.client, "POST", review+"/actions", 403, input, nil)
	results := make(chan int, 2)
	for _, candidate := range []permissionAccount{alice, bob} {
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", fmt.Sprintf("http://knovia.test:%d%s/actions", 8000+f.generation, review), bytes.NewReader(data))
		for _, cookie := range candidate.client.Jar.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		go func() { recorder := httptest.NewRecorder(); f.app.ServeHTTP(recorder, req); results <- recorder.Code }()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) {
		t.Fatalf("race published twice: %v", codes)
	}
	var official Page
	f.request(f.admin, "GET", page.api(), 200, nil, &official)
	if official.Revision != page.Revision+1 {
		t.Fatal("duplicate publication")
	}
	var total int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_review_alerts WHERE draft_id=? AND kind='reviewRequest'", draftID).Scan(&total); err != nil || total != 2 {
		t.Fatalf("notified ineligible user: count=%d err=%v", total, err)
	}
	setPermissionRows(f, page, "edit", pageGrant{User: creator.id, Role: "view"})
	f.request(creator.client, "GET", review+"/settings", 403, nil, nil)
	set("any", 403, alice.id)
}

func TestPageReviewUpgradeRestoresExistingPendingRequest(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "legacy-reviewer", space.ID)
	reader := addPermissionAccount(f, "legacy-draft-reader", space.ID)
	page := f.page(space.ID, 0, "旧版送审")
	setPermissionRows(f, page, "edit", pageGrant{User: reader.id, Role: "view"})
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{
		"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id, "draftMemberIds": []int64{reader.id},
	}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	submit := pageReviewAction{Action: "submit", DraftID: state.Draft.ID, Revision: state.Draft.Revision}
	f.request(f.admin, "POST", review+"/actions", 200, submit, &state)
	// Recreate the legacy single-reviewer schema and its still-pending draft.
	_, err := f.app.db.Exec(`DROP TABLE page_review_settings_versions;
		DROP TABLE page_review_alert_rounds;
		DROP TABLE page_review_round_votes;
		DROP TABLE page_review_rounds;
		ALTER TABLE page_review_settings DROP COLUMN mode;
		ALTER TABLE page_review_settings DROP COLUMN duration;
		ALTER TABLE page_review_reviewers RENAME TO test_assignments;
		CREATE TABLE page_review_reviewers (
			page_id INTEGER PRIMARY KEY REFERENCES page_review_settings(page_id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE);
		INSERT INTO page_review_reviewers SELECT * FROM test_assignments;
		DROP TABLE test_assignments;
		UPDATE page_review_alerts SET seen=1 WHERE kind='reviewRequest'`)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	legacy := struct {
		SettingsRevision, SettingsGeneration int64
		DraftMembers                         []reviewPerson
	}{SettingsRevision: -1, SettingsGeneration: -1}
	f.request(f.admin, "GET", review+"/settings", 200, nil, &legacy)
	f.request(reader.client, "GET", review+"/draft", 200, nil, nil)
	if legacy.SettingsRevision != 0 || legacy.SettingsGeneration != 0 || len(legacy.DraftMembers) != 1 || legacy.DraftMembers[0].ID != reader.id {
		t.Fatalf("legacy policy version: %+v", legacy)
	}
	var restored pageReviewStatus
	f.request(reviewer.client, "GET", review, 200, nil, &restored)
	if restored.Duration != "continuous" || restored.Mode != "any" || len(restored.Reviewers) != 1 || restored.Draft == nil || !restored.Draft.CanReview || restored.Draft.Revision != state.Draft.Revision {
		t.Fatalf("lost legacy route: %+v", restored)
	}
	f.request(f.admin, "PUT", review, 200, map[string]any{
		"expectedSettingsRevision": 0, "enabled": true, "reviewers": []int64{reviewer.id, 1},
	}, nil)
	if got := f.settingsRevision(review); got != 1 {
		t.Fatalf("updated legacy policy revision: %d", got)
	}
	var alerts []notification
	f.request(reviewer.client, "GET", "/api/notifications", 200, nil, &alerts)
	alerts = excludingMembershipAlerts(alerts)
	if len(alerts) != 1 || alerts[0].Round != restored.Draft.Round.ID || !alerts[0].Seen {
		t.Fatalf("lost legacy request: %+v", alerts)
	}
	f.request(reviewer.client, "POST", review+"/actions", 200, pageReviewAction{Action: "publish", DraftID: restored.Draft.ID, Revision: restored.Draft.Revision}, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	if got := f.settingsRevision(review); got != 1 {
		t.Fatalf("updated settings revision after restart: %d", got)
	}
}
