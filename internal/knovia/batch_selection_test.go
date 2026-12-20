package knovia

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBatchTagsPropertiesWithoutBodyEditing(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "properties", space.ID)
	a := f.page(space.ID, 0, "root")
	b := f.page(space.ID, a.ID, "child")
	for _, ability := range []string{"properties", "edit"} {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": ability, "abilities": []string{ability}}, nil)
	}
	setPermissionRows(f, a, "set:1")
	in := map[string]any{"userId": member.id, "pageIds": []int64{a.ID, b.ID}, "name": "ok"}
	path := fmt.Sprintf("/api/spaces/%d/batch-tags", space.ID)
	var plan batchTagPlan
	f.request(member.client, "POST", path+"/preview", 200, in, &plan)
	if len(plan.Items) != 2 {
		t.Fatal(plan)
	}
	in["preview"], in["expires"] = plan.Preview, plan.Expires
	setPermissionRows(f, b, "set:2")
	f.request(member.client, "POST", path, 409, in, nil)
	f.request(member.client, "POST", path+"/preview", 404, in, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE tags='ok'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	setPermissionRows(f, b, "set:1")
	f.request(member.client, "POST", path+"/preview", 200, in, &plan)
	in["preview"], in["expires"] = plan.Preview, plan.Expires
	f.request(member.client, "POST", path, 200, in, nil)
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE tags='ok'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	in["branch"] = true
	delete(in, "name")
	f.request(member.client, "POST", archivePath(a)+"/preview", 404, in, nil)
}

type batchArchivePreview struct {
	archiveResult
	Bytes   int64
	Items   []archiveItem
	Batches []struct {
		PageIDs, ExpectedIDs []int64
		Count                int
		LargeBranch          bool
	}
}

func TestBatchArchiveUnionPreflightAndReplay(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "manual")
	a := f.page(1, root.ID, "chapter")
	b := f.page(1, a.ID, "child")
	c := f.page(1, root.ID, "second")
	d := f.page(1, c.ID, "earlier")
	archivePages(f, d, false, false, 1)
	var file map[string]string
	f.request(f.admin, "POST", c.api()+"/files", 201, uploadBody(t, "batch.txt", []byte("retained")), &file)
	link := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, link.ID, a.ID, b.ID, c.ID)
	in := map[string]any{"userId": 1, "branch": true, "pageIds": []int64{a.ID, b.ID, c.ID, b.ID}}
	path := archivePath(a)
	preview := func() batchArchivePreview {
		t.Helper()
		var plan batchArchivePreview
		f.request(f.admin, "POST", path+"/preview", 200, in, &plan)
		if plan.Preview == "" || plan.Count != 3 || len(plan.Items) != 3 || plan.Bytes < 8 {
			t.Fatal(plan)
		}
		in["preview"], in["expires"], in["confirm"] = plan.Preview, plan.Expires, true
		return plan
	}
	plan := preview()
	if len(plan.Shares) != 1 || len(plan.Shares[0].Chapters) != 3 || plan.Shares[0].Revoke {
		t.Fatal(plan.Shares)
	}
	in["pageIds"] = []int64{a.ID, c.ID}
	f.request(f.admin, "POST", path, 409, in, nil)
	preview()
	setPermissionRows(f, b, "view")
	f.request(f.admin, "POST", path, 409, in, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_archives").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	preview()
	for _, restore := range []bool{false, true} {
		if restore {
			in["restore"] = true
			preview()
		}
		var first, second struct {
			Count   int
			BatchID string
		}
		f.request(f.admin, "POST", path, 200, in, &first)
		f.request(f.admin, "POST", path, 200, in, &second)
		if first != second || first.BatchID == "" || first.Count != 3 {
			t.Fatal(first, second)
		}
	}
	var id int64
	if err := f.app.db.QueryRow("SELECT count(*),min(page_id) FROM page_archives").Scan(&n, &id); err != nil || n != 1 || id != d.ID {
		t.Fatal(n, id, err)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='share.trim' AND object_id=?", link.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestBatchArchiveMustSplitByActualPagesBeforeSigning(t *testing.T) {
	f := setupFixture(t)
	a := f.page(1, 0, "large")
	b := f.page(1, 0, "separate")
	ids := []int64{a.ID}
	for i := range 100 {
		ids = append(ids, f.page(1, a.ID, fmt.Sprint(i)).ID)
	}
	path := archivePath(a)
	in := map[string]any{"userId": 1, "branch": true, "pageIds": []int64{a.ID, b.ID, ids[1]}}
	var plan batchArchivePreview
	f.request(f.admin, "POST", path+"/preview", 200, in, &plan)
	if plan.Count != 102 || plan.Preview != "" || len(plan.Batches) != 2 {
		t.Fatal(plan)
	}
	large, small := plan.Batches[0], plan.Batches[1]
	if large.Count != 101 || !large.LargeBranch || !slices.Equal(large.PageIDs, []int64{a.ID}) || !slices.Equal(large.ExpectedIDs, ids) ||
		small.Count != 1 || small.LargeBranch || !slices.Equal(small.PageIDs, []int64{b.ID}) {
		t.Fatal(plan.Batches)
	}
	in["pageIds"], in["expectedIds"], in["largeBranch"] = large.PageIDs, large.ExpectedIDs, true
	var signed archiveResult
	f.request(f.admin, "POST", path+"/preview", 200, in, &signed)
	if signed.Count != 101 || signed.Preview == "" {
		t.Fatal(signed)
	}
	in["confirm"], in["preview"], in["expires"] = true, signed.Preview, signed.Expires
	f.request(f.admin, "POST", path, 200, in, nil)
	in = map[string]any{"userId": 1, "branch": true, "pageIds": small.PageIDs, "expectedIds": small.ExpectedIDs}
	f.page(1, b.ID, "new child")
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_archives").Scan(&n); err != nil || n != 101 {
		t.Fatal(n, err)
	}
}

// Queue a concurrent change between the snapshot and the response, without
// timing file reads. No title or even a split count may escape afterwards.
func TestBatchArchiveRechecksTitlesAndSplitImmediatelyBeforeReply(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "manual")
	p := f.page(1, root.ID, "sensitive chapter")
	for _, split := range []bool{false, true} {
		if split {
			if _, err := f.app.db.Exec(`WITH RECURSIVE ids(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM ids WHERE id<99)
   INSERT INTO pages(space_id,parent_id,title) SELECT 1,?,'extra' FROM ids`, root.ID); err != nil {
				t.Fatal(err)
			}
		}
		change := "UPDATE pages SET title='renamed' WHERE id=?"
		if split {
			change = "INSERT INTO page_archives(page_id,batch_id,archived_at) VALUES(?,'other',1)"
		}
		w := pendingBatchPreview(t, f, archivePath(root), fmt.Sprintf(`{"userId":1,"branch":true,"pageIds":[%d]}`, root.ID), change, p.ID)
		if w.Code != 409 || strings.Contains(w.Body.String(), p.Title) || strings.Contains(w.Body.String(), "batches") {
			t.Errorf("stale archive split=%t response %d", split, w.Code)
		}
	}
}

func pendingBatchPreview(t *testing.T, f *fixture, path, body, change string, id int64) *httptest.ResponseRecorder {
	t.Helper()
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	waits := f.app.db.Stats().WaitCount
	w := httptest.NewRecorder()
	req := workspaceRequest(f, f.admin, "POST", path+"/preview", strings.NewReader(body))
	done := make(chan struct{})
	go func() { defer close(done); f.app.ServeHTTP(w, req) }()
	deadline := time.After(5 * time.Second)
	for f.app.db.Stats().WaitCount == waits {
		select {
		case <-done:
			t.Fatalf("unexpected response %d", w.Code)
		case <-deadline:
			t.Fatal("preview never waited for final scope check")
		case <-time.After(time.Millisecond):
		}
	}
	if _, err = tx.Exec(change, id); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	return w
}

func TestBatchTagsAndTransferRecheckTitles(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	next := addPermissionAccount(f, "newowner", space.ID)
	for i, endpoint := range []string{"batch-tags", "handover"} {
		p := f.page(space.ID, 0, fmt.Sprint("Before rename ", i))
		f.handoverPlan(p, 1)
		body := fmt.Sprintf(`{"userId":1,"pageIds":[%d],"ownerId":%d,"name":"tag"}`, p.ID, next.id)
		w := pendingBatchPreview(t, f, fmt.Sprintf("/api/spaces/%d/%s", space.ID, endpoint), body, "UPDATE pages SET title='renamed' WHERE id=?", p.ID)
		if w.Code != 409 || strings.Contains(w.Body.String(), p.Title) {
			t.Errorf("%s preview after concurrent rename: %d", endpoint, w.Code)
		}
	}
}

func TestBatchTagsKeepDraftStatusPrivate(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "properties", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "manual")
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "only tags", "abilities": []string{"properties"}}, nil)
	setPermissionRows(f, p, "set:1", pageGrant{User: reviewer.id, Role: "edit"})
	f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", p.api()+"/review/draft", 201, nil, nil)
	in := map[string]any{"userId": member.id, "pageIds": []int64{p.ID}, "name": "docs"}
	var out batchTagPlan
	f.request(member.client, "POST", fmt.Sprintf("/api/spaces/%d/batch-tags/preview", space.ID), 200, in, &out)
	if len(out.Items) != 1 || out.Items[0].Draft {
		t.Fatal("draft visible to a non-reviewer")
	}
}
