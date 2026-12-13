package knovia

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestReviewOverviewFiltersPermissionsBeforeCountingAndLimiting(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "none")
	editor := addPermissionAccount(f, "overview-editor", space.ID)
	reader := addPermissionAccount(f, "overview-reader", space.ID)
	outsider := addPermissionAccount(f, "overview-outsider", 0)
	group := permissionScenarioGroup(f, "共享编辑", editor, outsider)
	parent := f.page(space.ID, 0, "不应显示的上级")
	child := f.page(space.ID, parent.ID, "单独授权的子页")
	setPermissionRows(f, child, "view", pageGrant{Group: group, Role: "edit"})
	path := fmt.Sprintf("/api/spaces/%d/review-drafts", space.ID)
	var result reviewOverview
	f.request(editor.client, "GET", path, 200, nil, &result)
	if !result.CanEdit || result.Total != 0 || len(result.Drafts) != 0 {
		t.Fatalf("page-specific editor did not get an empty overview: %+v", result)
	}

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.app.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	makeDraft := func(page Page, author, updated int64, state string) {
		t.Helper()
		exec("INSERT INTO page_review_settings(page_id) VALUES(?)", page.ID)
		exec(`INSERT INTO page_review_drafts(page_id,author_id,state,updated,base_revision,epoch,title,html,body,yjs)
			VALUES(?,?,?,?,0,0,'草稿内标题','绝密 HTML','绝密正文','同步状态')`, page.ID, author, state, updated)
	}
	makeDraft(parent, 1, 900, "draft")
	makeDraft(child, editor.id, 20, "draft")
	for i := 0; i < 6; i++ {
		makeDraft(f.page(space.ID, child.ID, fmt.Sprintf("共享明细%d", i)), 1, int64(100+i), "draft")
	}
	viewOnly := f.page(space.ID, child.ID, "个人只读优先于编辑组")
	setPermissionRows(f, viewOnly, "inherit", pageGrant{User: editor.id, Role: "view"})
	makeDraft(viewOnly, editor.id, 901, "draft")
	abandoned := f.page(space.ID, child.ID, "已经放弃")
	makeDraft(abandoned, editor.id, 902, "draft")
	exec("UPDATE page_review_drafts SET abandoned_at=unixepoch() WHERE page_id=?", abandoned.ID)
	makeDraft(f.page(space.ID, child.ID, "已经发布"), editor.id, 903, "published")
	deleted := f.page(space.ID, child.ID, "回收站内")
	makeDraft(deleted, editor.id, 904, "draft")
	exec("UPDATE pages SET deleted=1 WHERE id=?", deleted.ID)
	otherSpace := permissionScenarioSpace(f, "edit")
	makeDraft(f.page(otherSpace.ID, 0, "其他空间"), editor.id, 905, "draft")

	data := string(f.request(editor.client, "GET", path, 200, nil, &result))
	if !result.CanEdit || result.Total != 7 || len(result.Drafts) != 5 {
		t.Fatalf("unexpected overview: %+v", result)
	}
	for i, item := range result.Drafts {
		if item.Title != fmt.Sprintf("共享明细%d", 5-i) || item.Updated != int64(105-i) || item.State != "draft" {
			t.Errorf("incorrect preview order or metadata: %+v", item)
		}
	}
	for _, secret := range []string{parent.Title, viewOnly.Title, "草稿内标题", "绝密", "同步状态", "已经放弃", "已经发布", "回收站内", "其他空间"} {
		if strings.Contains(data, secret) {
			t.Errorf("overview disclosed %q", secret)
		}
	}
	f.request(editor.client, "GET", path+"?scope=all", 200, nil, &result)
	if result.Total != 7 || len(result.Drafts) != 7 || result.Drafts[6].PageID != child.ID {
		t.Fatalf("full list omitted a shared root: %+v", result)
	}
	f.request(editor.client, "GET", path+"?scope=mine", 200, nil, &result)
	if result.Total != 1 || result.Drafts[0].PageID != child.ID || result.Drafts[0].Author.ID != editor.id {
		t.Fatalf("unexpected author filter: %+v", result)
	}
	f.request(reader.client, "GET", path, 200, nil, &result)
	if result.CanEdit || result.Total != 0 || len(result.Drafts) != 0 {
		t.Fatalf("reader received draft details: %+v", result)
	}
	f.request(outsider.client, "GET", path, 404, nil, nil)
	f.request(browser(t), "GET", path, 401, nil, nil)
	permissionGroupMembership(f, group, editor, true)
	f.request(editor.client, "GET", path+"?scope=mine", 200, nil, &result)
	if result.CanEdit || result.Total != 0 {
		t.Fatalf("former author retained list access after grant revocation: %+v", result)
	}
	exec("INSERT INTO suspended_users VALUES(?)", editor.id)
	f.request(editor.client, "GET", path, 401, nil, nil)
}

func TestReviewOverviewTracksCurrentRoundAndReturnedDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	approved := addPermissionAccount(f, "first-approver", space.ID)
	waiting := addPermissionAccount(f, "second-approver", space.ID)
	p := f.page(space.ID, 0, "交付计划")
	path := fmt.Sprintf("/api/spaces/%d/review-drafts", space.ID)
	review := p.api() + "/review"
	var status pageReviewStatus
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "mode": "all", "reviewers": []int64{approved.id, waiting.id}}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, &status)
	action := func(client *http.Client, name string) {
		t.Helper()
		in := pageReviewAction{Action: name, Note: "本轮意见", DraftID: status.Draft.ID, Revision: status.Draft.Revision}
		if status.Draft.Round != nil {
			in.RoundID = status.Draft.Round.ID
		}
		f.request(client, "POST", review+"/actions", 200, in, &status)
	}
	list := func(client *http.Client, scope string) []reviewOverviewItem {
		t.Helper()
		var result reviewOverview
		f.request(client, "GET", path+"?scope="+scope, 200, nil, &result)
		return result.Drafts
	}
	action(f.admin, "submit")
	action(approved.client, "publish")
	items := list(waiting.client, "awaiting")
	if len(items) != 1 || items[0].Approved != 1 || items[0].Waiting != 1 || !items[0].AwaitingMe || items[0].IApproved || items[0].State != "pending" {
		t.Fatalf("unexpected pending review after one approval: %+v", items)
	}
	items = list(approved.client, "all")
	if len(items) != 1 || !items[0].IApproved || items[0].AwaitingMe || len(list(approved.client, "awaiting")) != 0 {
		t.Fatalf("approver remained in the waiting list: %+v", items)
	}
	setPermissionRows(f, p, "edit", pageGrant{User: waiting.id, Role: "view"})
	if got := list(waiting.client, "awaiting"); len(got) != 0 {
		t.Fatalf("revoked reviewer saw a pending draft: %+v", got)
	}
	setPermissionRows(f, p, "inherit")
	action(waiting.client, "return")
	items = list(approved.client, "all")
	if len(items) != 1 || items[0].State != "returned" || items[0].IApproved || items[0].Waiting != 0 || len(list(waiting.client, "awaiting")) != 0 {
		t.Fatalf("returned draft included stale votes: %+v", items)
	}
	action(f.admin, "submit")
	items = list(approved.client, "awaiting")
	if len(items) != 1 || items[0].Approved != 0 || items[0].Waiting != 2 || !items[0].AwaitingMe {
		t.Fatalf("new round reused a decision: %+v", items)
	}
	action(f.admin, "withdraw")
	items = list(f.admin, "mine")
	if len(items) != 1 || items[0].State != "draft" {
		t.Fatalf("withdrawal showed the former returned state: %+v", items)
	}
}
