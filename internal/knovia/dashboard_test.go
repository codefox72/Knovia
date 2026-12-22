package knovia

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type dashboardRow struct {
	ID, PageID, SpaceID, RoundID int64
	Kind, Title, Block, Due      string
}

type dashboardResult struct {
	Count            int
	Items, Initiated []dashboardRow
	Unread           []notification
	Spaces           []struct {
		ID   int64
		Name string
	}
}

func (f *fixture) dashboard(client *http.Client, kinds ...string) dashboardResult {
	f.t.Helper()
	var result dashboardResult
	f.request(client, "GET", "/api/dashboard", 200, nil, &result)
	got := []string{}
	for _, item := range result.Items {
		got = append(got, item.Kind)
	}
	slices.Sort(got)
	if result.Count != len(kinds) || !slices.Equal(got, kinds) {
		f.t.Fatalf("want %v, got %+v", kinds, result)
	}
	return result
}

func TestDashboardActiveRoundIsIndependentOfReadStatus(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "first", space.ID)
	b := addPermissionAccount(f, "second", space.ID)
	page := f.page(space.ID, 0, "Published")
	path := page.api() + "/review"
	f.request(f.admin, "PUT", path, 200, map[string]any{"enabled": true, "expectedSettingsRevision": f.settingsRevision(path), "reviewers": []int64{a.id, b.id}, "mode": "all"}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", path+"/draft", 201, nil, &state)
	draft := state.Draft.ID
	var version reviewDraftPage
	f.request(f.admin, "GET", path+"/draft", 200, nil, &version)
	f.request(f.admin, "PUT", path+"/draft", 200, map[string]any{"draftId": draft, "revision": version.Revision, "epoch": version.Epoch, "title": "Secret draft", "html": "<p>New</p>", "body": "New"}, &version)
	act := func(c *http.Client, action string, round int64) {
		t.Helper()
		f.request(c, "POST", path+"/actions", 200, pageReviewAction{Action: action, Note: "Discuss", DraftID: draft, Revision: version.Revision, RoundID: round}, &state)
		version.Revision = state.Draft.Revision
	}
	act(f.admin, "submit", 0)
	round := state.Draft.Round.ID
	before := f.dashboard(a.client, "review")
	if len(before.Unread) == 0 || before.Items[0].RoundID != round || before.Items[0].Title != page.Title {
		t.Fatal(before)
	}
	f.request(a.client, "POST", "/api/notifications", 200, nil, nil)
	if got := f.dashboard(a.client, "review"); len(got.Unread) != 0 {
		t.Fatal(got)
	}
	if got := f.dashboard(f.admin); len(got.Initiated) != 1 || got.Initiated[0].ID != draft {
		t.Fatal(got)
	}
	act(a.client, "publish", round)
	if got := f.dashboard(a.client); len(got.Initiated) != 1 || got.Initiated[0].RoundID != round {
		t.Fatal(got)
	}
	f.dashboard(b.client, "review")
	act(b.client, "return", round)
	f.dashboard(a.client)
	f.dashboard(b.client)
	f.dashboard(f.admin, "revision")
	act(f.admin, "submit", 0)
	if got := f.dashboard(a.client, "review"); got.Items[0].RoundID == round {
		t.Fatal(got)
	}
	setPermissionRows(f, page, "view")
	f.dashboard(a.client)
}

func TestDashboardOnlyCurrentAssignmentsAndSpaces(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "reader", space.ID)
	b := addPermissionAccount(f, "another", space.ID)
	page := f.page(space.ID, 0, "Private assignment")
	in := taskInput(page, taskHTML, a.id)
	in["taskChanges"] = []any{map[string]any{"block": taskFirst, "assignee": a.id}, map[string]any{"block": taskSecond, "assignee": a.id, "due": taskDate}}
	f.request(f.admin, "PUT", page.api(), 200, in, &page)
	f.request(browser(t), "GET", "/api/dashboard", 401, nil, nil)
	f.request(b.client, "GET", fmt.Sprintf("/api/dashboard?userId=%d", a.id), 404, nil, nil)
	f.request(a.client, "GET", "/api/dashboard", 404, nil, nil, http.Header{"X-Knovia-Workspace": {"knovia.1."}})
	f.dashboard(b.client)
	got := f.dashboard(a.client, "task", "task")
	if got.Items[0].Block != taskSecond || got.Items[0].Due != taskDate || got.Items[1].Block != taskFirst || got.Items[1].SpaceID != space.ID || got.Items[0].ID == got.Items[1].ID {
		t.Fatal(got)
	}
	f.request(a.client, "POST", participationURL(space.ID), 200, map[string]string{"action": "leave"}, nil)
	if got := f.dashboard(a.client); len(got.Spaces) != 0 || strings.Contains(fmt.Sprint(got), page.Title) || strings.Contains(fmt.Sprint(got), space.Name) {
		t.Fatal(got)
	}
}

func TestDashboardIndependentVerificationAndFeedback(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "maintainer", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	page := f.page(space.ID, 0, "Manual")
	f.request(f.admin, "PUT", page.api()+"/verification", 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "days": 30, "revision": 0}, nil)
	var comment feedbackView
	f.request(reader.client, "POST", page.api()+"/feedback", 200, feedbackRequest(page, reader.id, "outdated"), &comment)
	f.dashboard(reader.client)
	f.dashboard(f.admin)
	f.dashboard(owner.client, "feedback", "verification")
	v := f.verificationAs(owner.client, page, "pending")
	f.request(owner.client, "PUT", page.api()+"/verification", 200, map[string]any{"userId": owner.id, "action": "confirm", "revision": v.Revision, "current": page.Revision}, nil)
	if got := f.dashboard(owner.client, "feedback"); got.Items[0].ID != comment.ID {
		t.Fatal(got)
	}
	setPermissionRows(f, page, "none")
	f.dashboard(owner.client)
	f.dashboard(f.admin, "feedback", "verification")
}

func TestDashboardRequestsRespectBlindLinksAndApprovalRights(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	a := addPermissionAccount(f, "reader", 0)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "invite", "user": a.id}, nil)
	f.dashboard(a.client, "invite")
	f.acceptRequest(space.ID, a.client)
	page := f.page(space.ID, 0, "Private page")
	f.accessSubmit(a.client, page, "read")
	if got := f.dashboard(a.client); len(got.Initiated) != 0 || strings.Contains(fmt.Sprint(got), page.Title) {
		t.Fatal(got)
	}
	got := f.dashboard(f.admin, "pageAccessRequest")
	f.request(f.admin, "POST", fmt.Sprintf("/api/access-requests/%d/decision", got.Items[0].ID), 200, map[string]string{"decision": "declined", "reason": "Denied"}, nil)
	f.dashboard(f.admin)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "manager", "user": a.id}, nil)
	f.dashboard(a.client, "manager")
	f.acceptRequest(space.ID, a.client)
	b := addPermissionAccount(f, "applicant", 0)
	f.updateAccess(space.ID, map[string]any{"action": "profile", "visibility": "approval"})
	f.request(b.client, "POST", participationURL(space.ID), 200, map[string]string{"action": "apply"}, nil)
	if got := f.dashboard(b.client); len(got.Initiated) != 1 || got.Initiated[0].Kind != "apply" {
		t.Fatal(got)
	}
	request := f.dashboard(a.client, "apply").Items[0]
	if got := f.pending(a.client); got.Count != 1 || got.Applications[space.ID] != 1 {
		t.Fatal(got)
	}
	if got := f.pending(b.client); got.Count != 0 || len(got.Applications) != 0 {
		t.Fatal(got)
	}
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "approve", "request": request.ID}, nil)
	if got := f.pending(a.client); got.Count != 0 || len(got.Applications) != 0 {
		t.Fatal(got)
	}
	f.dashboard(a.client)
}

func TestDashboardGroupsShareChaptersByInvitation(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "author", space.ID)
	b := addPermissionAccount(f, "contributor", space.ID)
	root := createInvitationPage(f, a.client, space.ID, 0, "Book")
	x := createInvitationPage(f, b.client, space.ID, root.ID, "First")
	y := createInvitationPage(f, b.client, space.ID, root.ID, "Second")
	share := testShare(f, a.client, root, true, false)
	path := fmt.Sprintf("/api/shares/%d", share.ID)
	f.request(a.client, "POST", path+"/candidates", 200, map[string]any{"pages": []int64{x.ID, y.ID}}, nil)
	f.request(b.client, "POST", "/api/notifications", 200, nil, nil)
	result := f.dashboard(b.client, "shareInvite")
	if result.Items[0].ID != share.ID || result.Items[0].SpaceID != space.ID {
		t.Fatal(result)
	}
	var invitation shareInvitationView
	f.request(b.client, "GET", path+"/invitation", 200, nil, &invitation)
	f.request(b.client, "PATCH", path+"/invitation", 200, map[string]any{"invitationId": invitation.InvitationID, "decisions": []shareDecision{{x.ID, "approved"}, {y.ID, "declined"}}}, nil)
	f.dashboard(b.client)
}

func TestDashboardTaskRightsStayWithPageAndActor(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := addPermissionAccount(f, "assignee", space.ID)
	f.addSpaceMember(1, a.id)
	first := f.page(space.ID, 0, "One")
	second := f.page(1, 0, "Two")
	for _, page := range []Page{first, second} {
		in := taskInput(page, taskHTML, a.id)
		in["taskChanges"] = []any{map[string]any{"block": taskFirst, "assignee": a.id}, map[string]any{"block": taskSecond, "assignee": a.id, "due": taskDate}}
		f.request(f.admin, "PUT", page.api(), 200, in, nil)
	}
	f.dashboard(a.client, "task", "task", "task", "task")
	myTasks(f, a.client, 4)
	setPermissionRows(f, first, "none")
	rows := f.dashboard(a.client, "task", "task").Items
	tasks := myTasks(f, a.client, 2)
	for i, row := range rows {
		if row.PageID != second.ID || row.SpaceID != 1 || tasks.Items[i].PageID != second.ID || tasks.Items[i].CanCheck {
			t.Fatal(rows, tasks)
		}
	}
}

func TestDashboardWorkspaceApprovalsRequireAdmin(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "reader", space.ID)
	if _, err := f.app.db.Exec("INSERT INTO pending_signups(email,name,password) VALUES('test@example.test','Test person',x'00')"); err != nil {
		t.Fatal(err)
	}
	f.request(a.client, "POST", fmt.Sprintf("/api/spaces/%d/deletion", space.ID), 202, nil, nil)
	f.dashboard(a.client)
	f.dashboard(f.admin, "signupApproval", "spaceDeletion")
	f.request(f.admin, "POST", "/api/notifications", 200, nil, nil)
	f.dashboard(f.admin, "signupApproval", "spaceDeletion")
}

func TestDashboardFrozenSpaceKeepsAssignmentsReadOnly(t *testing.T) {
	f := setupFixture(t)
	owner := addPermissionAccount(f, "creator", 0)
	a := addPermissionAccount(f, "reader", 0)
	var sp Space
	f.request(owner.client, "POST", "/api/spaces", 201, Space{Name: "Work", DefaultRole: "view", Visibility: "open"}, &sp)
	page := shareTestPage(f, owner.client, sp.ID, 0, "Assignment")
	f.request(a.client, "POST", participationURL(sp.ID), 200, map[string]string{"action": "join"}, nil)
	f.request(owner.client, "PUT", page.api(), 200, taskInput(page, taskHTML, a.id), nil)
	check := func(want bool) {
		t.Helper()
		var result struct {
			Items []struct{ CanFeedback, CanCheck bool }
		}
		f.request(a.client, "GET", "/api/tasks", 200, nil, &result)
		if len(result.Items) != 1 || result.Items[0].CanFeedback != want || result.Items[0].CanCheck {
			t.Fatal(result)
		}
	}
	f.dashboard(a.client, "task")
	check(true)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": owner.id, "suspended": true}, nil)
	f.dashboard(a.client)
	check(false)
}

func TestDashboardTransferKeepsInitiatorAndRechecksDraftAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "initial-author", space.ID)
	successor := addPermissionAccount(f, "new-owner", space.ID)
	page := f.page(space.ID, 0, "Published")
	path := page.api() + "/review"
	f.request(f.admin, "PUT", path, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": author.id}, nil)
	var status pageReviewStatus
	f.request(author.client, "POST", path+"/draft", 201, nil, &status)
	setPermissionRows(f, page, "edit", pageGrant{User: author.id, Role: "view"})
	if out := f.dashboard(author.client); len(out.Initiated) != 0 {
		t.Fatal(out)
	}
	f.dashboard(f.admin, "reviewBlocked")
	f.request(f.admin, "POST", path+"/actions", 200, pageReviewAction{
		Action: "transfer", User: successor.id, DraftID: status.Draft.ID, Revision: status.Draft.Revision,
	}, nil)
	f.dashboard(f.admin)
	setPermissionRows(f, page, "inherit")
	if out := f.dashboard(author.client); len(out.Initiated) != 1 || out.Initiated[0].ID != status.Draft.ID {
		t.Fatal(out)
	}
	if out := f.dashboard(successor.client, "revision"); len(out.Initiated) != 0 {
		t.Fatal(out)
	}
}

func TestDashboardHidesNamesAfterSpaceTrashWithoutChangingInbox(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	a := addPermissionAccount(f, "member", space.ID)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d", space.ID), 200, nil, nil)
	if out := f.dashboard(a.client); strings.Contains(fmt.Sprint(out), space.Name) {
		t.Fatal(out)
	}
	if body := f.request(a.client, "GET", "/api/notifications", 200, nil, nil); !strings.Contains(string(body), space.Name) {
		t.Fatal(string(body))
	}
}

func TestDashboardArchivedReadRequestsStayActionableAndBlind(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	reader := addPermissionAccount(f, "reader", space.ID)
	page := f.page(space.ID, 0, "Private archived minutes")
	archivePages(f, page, false, false, 1)
	blind := func() {
		t.Helper()
		var out dashboardResult
		body := f.request(reader.client, "GET", "/api/dashboard", 200, nil, &out)
		if len(out.Initiated) != 0 || strings.Contains(string(body), page.Title) {
			t.Fatal(string(body))
		}
	}
	for _, end := range []string{"withdraw", "expire", "deny"} {
		f.accessSubmit(reader.client, page, "read")
		blind()
		f.request(f.admin, "POST", "/api/notifications", 200, nil, nil)
		requests := f.accessItems(f.admin, "")
		if len(requests) != 1 || !requests[0].CanHandle {
			t.Fatal(requests)
		}
		got := f.dashboard(f.admin, "pageAccessRequest")
		if got.Items[0].ID != requests[0].ID || got.Items[0].Title != page.Title || len(got.Unread) != 0 {
			t.Fatal(got)
		}
		switch end {
		case "withdraw":
			f.request(reader.client, "DELETE", page.api()+"/access-requests?operation=read", 202, nil, nil)
		case "expire":
			if _, err := f.app.db.Exec("UPDATE page_access_requests SET expires_at=unixepoch()-1 WHERE id=?", requests[0].ID); err != nil {
				t.Fatal(err)
			}
		case "deny":
			f.request(f.admin, "POST", requests[0].path()+"/decision", 200, map[string]string{"decision": "declined", "reason": "Later"}, nil)
		}
		f.dashboard(f.admin)
		blind()
	}
}

func TestDashboardArchivePausesEditRequests(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	page := f.page(space.ID, 0, "Minutes")
	f.accessSubmit(reader.client, page, "edit")
	id := f.dashboard(f.admin, "pageAccessRequest").Items[0].ID
	archivePages(f, page, false, false, 1)
	f.dashboard(f.admin)
	if got := f.dashboard(reader.client); len(got.Initiated) != 0 {
		t.Fatal(got)
	}
	archivePages(f, page, false, true, 1)
	if got := f.dashboard(f.admin, "pageAccessRequest"); got.Items[0].ID != id {
		t.Fatal(got)
	}
}

func (f *fixture) pending(client *http.Client) dashboardSummary {
	f.t.Helper()
	var out dashboardSummary
	f.request(client, "GET", "/api/dashboard?summary=1", 200, nil, &out)
	return out
}

func TestDashboardPendingSummary(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "reader", 0)
	if _, err := f.app.db.Exec(`INSERT INTO template_submissions(actor_id,kind,request_hash,name,snapshot) VALUES (1,'page','test','Review copy','{}');
	INSERT INTO pending_signups(email,name,password) VALUES('test@example.test','Test person',x'00');
	UPDATE backup_schedule SET enabled=1,failures=1`); err != nil {
		t.Fatal(err)
	}
	f.dashboard(f.admin, "signupApproval", "templateSubmission")
	f.request(f.admin, "POST", "/api/notifications", 200, nil, nil)
	if got := f.pending(f.admin); got.Count != 2 || got.Signups != 1 || got.Templates != 1 || !got.BackupFailure {
		t.Fatal(got)
	}
	if got := f.pending(member.client); got.Count != 0 || got.Signups != 0 || got.Templates != 0 || got.BackupFailure {
		t.Fatal(got)
	}
	if _, err := f.app.db.Exec("UPDATE template_submissions SET status='approved'; UPDATE backup_schedule SET failures=0"); err != nil {
		t.Fatal(err)
	}
	if got := f.pending(f.admin); got.Count != 1 || got.Templates != 0 || got.BackupFailure {
		t.Fatal(got)
	}
}
