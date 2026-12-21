package knovia

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type moveResponse struct {
	Count, Tasks, Drafts int
	Bytes, Expires       int64
	Preview, BatchID     string
	Batches              []archiveBatch
	Items                []struct {
		ID, Root int64
		Changed  bool
	}
	Changes, Kept                          []permissionChange
	AddedLinks, RemovedLinks, RevokedLinks int
}

func planBatchMove(f *fixture, client *http.Client, space int64, in map[string]any) moveResponse {
	f.t.Helper()
	var plan moveResponse
	f.request(client, "POST", fmt.Sprintf("/api/spaces/%d/batch-move/preview", space), 200, in, &plan)
	if plan.Count > 0 && len(plan.Batches) == 0 && (plan.Preview == "" || plan.Expires <= time.Now().Unix() || plan.Expires > time.Now().Unix()+300) {
		f.t.Fatal("missing or invalid preview", plan)
	}
	in["confirm"], in["preview"], in["expires"] = true, plan.Preview, plan.Expires
	return plan
}

func assertMoveParents(f *fixture, expected map[int64]int64) {
	f.t.Helper()
	for id, parent := range expected {
		var got int64
		if err := f.app.db.QueryRow("SELECT coalesce(parent_id,0) FROM pages WHERE id=?", id).Scan(&got); err != nil || got != parent {
			f.t.Fatalf("page %d parent %d want %d (%v)", id, got, parent, err)
		}
	}
}

func TestBatchMoveBranchUnionShareImpactAndRetryAtQuota(t *testing.T) {
	f := setupFixture(t)
	src := f.page(1, 0, "source")
	a := f.page(1, src.ID, "a")
	child := f.page(1, a.ID, "child")
	b := f.page(1, src.ID, "b")
	dst := f.page(1, 0, "target")
	kept := f.page(1, dst.ID, "already here")
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "data.txt", []byte("retain")), nil)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>todo</p></li></ul>`, Body: "todo"}, nil)
	link := passwordLink(f, f.admin, src, map[string]any{"descendants": true, "pages": []int64{a.ID, b.ID, child.ID}, "action": "add", "passwordAction": "set", "password": sampleSharePassword})
	guest := browser(t)
	api := "/api/public/" + link.Token
	passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	passwordRequest(f, guest, "GET", publicChapterPath(link.Token, a.ID), nil, 200, nil)
	independent := testShare(f, f.admin, a, false, false)
	usage := f.usage().Spaces[0].Used
	f.quota("space", 1, usage)
	path := "/api/spaces/1/batch-move"
	in := map[string]any{"userId": 1, "pageIds": []int64{b.ID, a.ID, child.ID, a.ID, kept.ID}, "parent": dst.ID}
	plan := planBatchMove(f, f.admin, 1, in)
	if plan.Count != 3 || len(plan.Items) != 4 || plan.Items[1].Root != a.ID || plan.Items[3].Changed || plan.Tasks != 1 || plan.Bytes < 6 || plan.RemovedLinks != 1 || plan.RevokedLinks != 0 {
		t.Fatal(plan)
	}
	assertMoveParents(f, map[int64]int64{a.ID: src.ID, b.ID: src.ID, child.ID: a.ID})
	passwordRequest(f, guest, "GET", publicChapterPath(link.Token, b.ID), nil, 200, nil)
	for key, value := range map[string]any{"confirm": false, "preview": "", "parent": 0, "pageIds": []int64{a.ID, b.ID, kept.ID}, "expires": time.Now().Unix() - 1} {
		altered := maps.Clone(in)
		altered[key] = value
		f.request(f.admin, "POST", path, 409, altered, nil)
	}
	var receipt struct {
		Count   int
		BatchID string
	}
	f.request(f.admin, "POST", path, 200, in, &receipt)
	if receipt.BatchID == "" || receipt.Count != 3 {
		t.Fatal(receipt)
	}
	retry := receipt
	retry.BatchID = ""
	f.request(f.admin, "POST", path, 200, in, &retry)
	if receipt != retry {
		t.Fatal(receipt, retry)
	}
	assertMoveParents(f, map[int64]int64{a.ID: dst.ID, child.ID: a.ID, b.ID: dst.ID, kept.ID: dst.ID})
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	var current int64
	if err := f.app.db.QueryRow("SELECT access_generation FROM external_shares WHERE id=?", link.ID).Scan(&current); err != nil || current != link.AccessGeneration+1 {
		t.Fatal("shared ancestor retired more than once", current, err)
	}
	f.request(browser(t), "GET", "/api/public/"+independent.Token, 200, nil, nil)
	if got := f.usage().Spaces[0].Used; got != usage {
		t.Fatalf("usage changed from %d to %d", usage, got)
	}
	var events, pages int
	if err := f.app.db.QueryRow("SELECT count(*),count(DISTINCT object_id) FROM audit_events WHERE action='page.move' AND batch_id=?", receipt.BatchID).Scan(&events, &pages); err != nil || events != 3 || pages != 3 {
		t.Fatal(events, pages, err)
	}
	if out := planBatchMove(f, f.admin, 1, in); out.Count != 0 {
		t.Fatal(out)
	}
	f.request(f.admin, "POST", path, 409, in, nil)
}

func TestBatchMoveRechecksEntireSelectionAndEffectiveAccess(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	a := f.page(1, 0, "a")
	b := f.page(1, 0, "b")
	child := f.page(1, b.ID, "child")
	dst := f.page(1, 0, "restricted")
	setPermissionRows(f, dst, "none")
	setPermissionRows(f, child, "view")
	path := "/api/spaces/1/batch-move"
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID, b.ID}, "parent": dst.ID}
	out := planBatchMove(f, f.admin, 1, in)
	if len(out.Changes) != 2 || out.Changes[0].Before != "edit" || out.Changes[0].After != "none" || len(out.Kept) != 1 || out.Kept[0].PageID != child.ID {
		t.Fatal(out)
	}
	for _, change := range []func(){
		func() { setPermissionRows(f, dst, "none", pageGrant{User: member, Role: "none"}) },
		func() { f.request(f.admin, "PATCH", child.api(), 200, map[string]string{"title": "changed"}, nil) },
		func() { f.request(f.admin, "PATCH", dst.api(), 200, map[string]string{"title": "new target"}, nil) },
		func() { f.page(1, b.ID, "late child") },
		func() { setPermissionRows(f, a, "view") },
		func() { testShare(f, f.admin, child, false, false) },
	} {
		planBatchMove(f, f.admin, 1, in)
		change()
		f.request(f.admin, "POST", path, 409, in, nil)
		assertMoveParents(f, map[int64]int64{a.ID: 0, b.ID: 0, child.ID: b.ID})
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='page.move' AND result='success'").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	planBatchMove(f, f.admin, 1, in)
	f.request(f.admin, "POST", path, 200, in, nil)
	f.request(f.member, "GET", b.api(), 404, nil, nil)
	f.request(f.member, "GET", child.api(), 200, nil, nil)
}

func TestBatchMoveRequiresMoveOnEveryOwnPageAndCreateAtTarget(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	m := addPermissionAccount(f, "mover", space.ID)
	a := shareTestPage(f, m.client, space.ID, 0, "a")
	b := shareTestPage(f, m.client, space.ID, 0, "b")
	child := shareTestPage(f, m.client, space.ID, b.ID, "child")
	dst := f.page(space.ID, 0, "target")
	other := f.page(space.ID, 0, "other creator")
	for i, ops := range [][]string{{"move", "create"}, {"properties", "create"}, {"move"}} {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": fmt.Sprint(i), "abilities": ops}, nil)
	}
	role := func(id int) {
		f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "space", "name": space.Name, "defaultRole": fmt.Sprintf("set:%d", id)}, nil)
	}
	role(1)
	path := fmt.Sprintf("/api/spaces/%d/batch-move", space.ID)
	in := map[string]any{"userId": m.id, "pageIds": []int64{a.ID, b.ID}, "parent": dst.ID}
	out := planBatchMove(f, m.client, space.ID, in)
	if out.Count != 3 || len(out.Changes) != 0 || len(out.Kept) != 0 {
		t.Fatal(out)
	}
	for _, id := range []int{2, 3} {
		role(id)
		f.request(m.client, "POST", path, 409, in, nil)
		f.request(m.client, "POST", path+"/preview", 404, in, nil)
		assertMoveParents(f, map[int64]int64{a.ID: 0, b.ID: 0})
	}
	role(1)
	f.request(m.client, "POST", fmt.Sprintf("/api/spaces/%d/batch-tags/preview", space.ID), 404, map[string]any{"userId": m.id, "pageIds": []int64{a.ID}, "name": "oops"}, nil)
	otherInput := maps.Clone(in)
	otherInput["pageIds"] = []int64{a.ID, other.ID}
	f.request(m.client, "POST", path+"/preview", 404, otherInput, nil)
	planBatchMove(f, m.client, space.ID, in)
	setPermissionRows(f, child, "none")
	f.request(m.client, "POST", path, 409, in, nil)
	denied := f.request(m.client, "POST", path+"/preview", 404, in, nil)
	if strings.Contains(string(denied), "child") || strings.Contains(string(denied), "count") {
		t.Fatal(string(denied))
	}
	setPermissionRows(f, child, "inherit")
	planBatchMove(f, m.client, space.ID, in)
	f.request(m.client, "POST", path, 200, in, nil)
	assertMoveParents(f, map[int64]int64{a.ID: dst.ID, b.ID: dst.ID, child.ID: b.ID})
	role(2)
	f.request(m.client, "POST", path, 409, in, nil)
}

func TestBatchMoveDestinationAndDraftGuards(t *testing.T) {
	f := setupFixture(t)
	a := f.page(1, 0, "source")
	child := f.page(1, a.ID, "child")
	dest := f.page(1, 0, "target")
	far := permissionScenarioSpace(f, "edit")
	private := f.page(far.ID, 0, "other space")
	path := "/api/spaces/1/batch-move"
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID}, "parent": dest.ID}
	planBatchMove(f, f.admin, 1, in)
	bad := maps.Clone(in)
	delete(bad, "parent")
	f.request(f.admin, "POST", path, 400, bad, nil)
	for _, id := range []int64{a.ID, child.ID} {
		bad["parent"] = id
		f.request(f.admin, "POST", path+"/preview", 400, bad, nil)
	}
	bad["parent"] = private.ID
	f.request(f.admin, "POST", path+"/preview", 404, bad, nil)
	bad["space"] = far.ID
	bad["parent"] = 0
	for _, limit := range []int64{0, 1} {
		f.quota("space", far.ID, limit)
		f.request(f.admin, "POST", path+"/preview", 409, bad, nil)
		f.request(f.admin, "POST", path, 409, bad, nil)
	}
	reviewer := addPermissionAccount(f, "reviewer", 1)
	setPermissionRows(f, child, "edit")
	f.request(f.admin, "PUT", child.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", child.api()+"/review/draft", 201, nil, nil)
	f.request(f.admin, "POST", path, 409, in, nil)
	out := planBatchMove(f, f.admin, 1, in)
	if out.Drafts != 1 {
		t.Fatal(out)
	}
	f.request(f.admin, "POST", path, 409, in, nil)
	archivePages(f, dest, false, false, 1)
	f.request(f.admin, "POST", path+"/preview", 404, in, nil)
	in["parent"] = 0
	in["pageIds"] = []int64{dest.ID}
	f.request(f.admin, "POST", path+"/preview", 404, in, nil)
	assertMoveParents(f, map[int64]int64{a.ID: 0, child.ID: a.ID})
}

func TestBatchMoveSplitRechecksOverlapAndFreezesIndependentBranches(t *testing.T) {
	f := setupFixture(t)
	a := f.page(1, 0, "large")
	b := f.page(1, 0, "second")
	dst := f.page(1, 0, "target")
	ids := []int64{a.ID}
	for i := range 100 {
		ids = append(ids, f.page(1, a.ID, fmt.Sprint(i)).ID)
	}
	path := "/api/spaces/1/batch-move"
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID, b.ID, ids[1]}, "parent": dst.ID}
	out := planBatchMove(f, f.admin, 1, in)
	if out.Preview != "" || len(out.Batches) != 2 || out.Count != 102 || !out.Batches[0].LargeBranch || !slices.Equal(out.Batches[0].ExpectedIDs, ids) {
		t.Fatal(out)
	}
	in["largeBranch"] = true
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	in["pageIds"] = []int64{a.ID}
	in["expectedIds"] = ids[1:]
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	in["expectedIds"] = ids
	if plan := planBatchMove(f, f.admin, 1, in); plan.Count != 101 || plan.Preview == "" {
		t.Fatal(plan)
	}
	f.request(f.admin, "POST", path, 200, in, nil)
	in = map[string]any{"userId": 1, "pageIds": []int64{b.ID}, "expectedIds": []int64{b.ID}, "parent": dst.ID}
	planBatchMove(f, f.admin, 1, in)
	f.page(1, b.ID, "late")
	f.request(f.admin, "POST", path, 409, in, nil)
	f.request(f.admin, "POST", path+"/preview", 409, in, nil)
	assertMoveParents(f, map[int64]int64{a.ID: dst.ID, b.ID: 0})
}

func TestBatchMoveRechecksTitlesBeforePreview(t *testing.T) {
	f := setupFixture(t)
	a := f.page(1, 0, "private")
	dst := f.page(1, 0, "target")
	w := pendingBatchPreview(t, f, "/api/spaces/1/batch-move", fmt.Sprintf(`{"userId":1,"pageIds":[%d],"parent":%d}`, a.ID, dst.ID), "UPDATE pages SET title='renamed' WHERE id=?", a.ID)
	if w.Code != 409 || strings.Contains(w.Body.String(), a.Title) {
		t.Fatalf("stale %d: %s", w.Code, w.Body.String())
	}
}

func TestSingleMovePreviewMatchesMoveWithoutEdit(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	m := addPermissionAccount(f, "mover", space.ID)
	a := shareTestPage(f, m.client, space.ID, 0, "source")
	dst := f.page(space.ID, 0, "target")
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "organize", "abilities": []string{"move", "create"}}, nil)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "space", "name": space.Name, "defaultRole": "set:1"}, nil)
	path := a.api() + "/move/preview"
	f.request(m.client, "POST", path, 404, map[string]int64{"parent": dst.ID, "sort": 1}, nil)
	var out moveResponse
	f.request(m.client, "POST", path, 200, map[string]int64{"parent": dst.ID}, &out)
	if out.Preview == "" {
		t.Fatal("missing preview")
	}
	f.request(m.client, "PATCH", a.api(), 200, map[string]any{"parent": dst.ID, "preview": out.Preview}, nil)
	assertMoveParents(f, map[int64]int64{a.ID: dst.ID})
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "space", "name": space.Name, "defaultRole": "view"}, nil)
	f.request(m.client, "POST", path, 404, map[string]int64{"parent": 0}, nil)
	f.request(m.client, "POST", path, 404, map[string]int64{"parent": dst.ID}, nil)
	archivePages(f, a, false, false, 1)
	f.request(f.admin, "POST", path, 404, map[string]int64{"parent": 0}, nil)
	f.request(f.admin, "PATCH", a.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "POST", path, 404, map[string]int64{"parent": 0}, nil)
}

func TestBatchMovePreflightDoesNotExposeUnauthorizedBranches(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	root := shareTestPage(f, f.member, 1, 0, "source")
	child := shareTestPage(f, f.member, 1, root.ID, "private")
	dst := f.page(1, 0, "target")
	setPermissionRows(f, child, "none")
	path := "/api/spaces/1/batch-move/preview"
	in := map[string]any{"userId": m, "pageIds": []int64{root.ID}, "parent": dst.ID, "expectedIds": []int64{root.ID}}
	hidden := f.request(f.member, "POST", path, 404, in, nil)
	in["pageIds"] = []int64{999999}
	unknown := f.request(f.member, "POST", path, 404, in, nil)
	if string(hidden) != string(unknown) {
		t.Fatal("denial distinguished a hidden child from an unavailable page")
	}
}

func TestBatchMoveDestinationBecomingDescendantCancelsBatch(t *testing.T) {
	f := setupFixture(t)
	a, b, dst := f.page(1, 0, "a"), f.page(1, 0, "b"), f.page(1, 0, "target")
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID, b.ID}, "parent": dst.ID}
	planBatchMove(f, f.admin, 1, in)
	f.request(f.admin, "PATCH", dst.api(), 200, map[string]int64{"parent": b.ID}, nil)
	f.request(f.admin, "POST", "/api/spaces/1/batch-move", 409, in, nil)
	assertMoveParents(f, map[int64]int64{a.ID: 0, b.ID: 0, dst.ID: b.ID})
}

func TestBatchMoveRevokesNarrowedLinkAndPrunesPendingWatchesOnce(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	a := shareTestPage(f, f.member, 1, 0, "shared")
	b := f.page(1, 0, "ordinary")
	dst := f.page(1, 0, "restricted")
	setPermissionRows(f, dst, "none")
	link := testShare(f, f.member, a, false, false)
	watchScope(f, b, "page", true)
	capturePageWatchEdit(f, &b, "held", time.Now())
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID, b.ID}, "parent": dst.ID}
	out := planBatchMove(f, f.admin, 1, in)
	if out.RevokedLinks != 1 {
		t.Fatal(out)
	}
	var n int
	count := func(want int) {
		t.Helper()
		if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_digests WHERE page_id=?", b.ID).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	count(1)
	path := "/api/spaces/1/batch-move"
	f.request(f.admin, "POST", path, 200, in, nil)
	f.request(f.admin, "POST", path, 200, in, nil)
	count(0)
	f.request(browser(t), "GET", "/api/public/"+link.Token, 404, nil, nil)
	f.request(f.admin, "PATCH", dst.api(), 200, map[string]string{"title": "changed"}, nil)
	setPermissionRows(f, dst, "inherit")
	releaseWatches(f)
	if got := watchInbox(f); len(got) != 0 {
		t.Fatal(got)
	}
	f.request(browser(t), "GET", "/api/public/"+link.Token, 404, nil, nil)
}

func TestBatchMoveTreeProjectsOwnUnrestrictedSourcesOnly(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	own := shareTestPage(f, f.member, 1, 0, "source")
	f.page(1, 0, "target")
	restricted := f.page(1, 0, "restricted parent")
	below := shareTestPage(f, f.member, 1, restricted.ID, "restricted child")
	setPermissionRows(f, restricted, "edit")
	var tree []struct {
		ID                  int64
		CanMove, Restricted bool
	}
	f.request(f.member, "GET", "/api/pages?space=1&trash=0&batch=1", 200, nil, &tree)
	if len(tree) != 4 {
		t.Fatal(tree)
	}
	for _, p := range tree {
		if p.CanMove != (p.ID == own.ID) || p.Restricted != (p.ID == restricted.ID || p.ID == below.ID) {
			t.Fatal(tree)
		}
	}
}

func TestBatchMoveRechecksDestinationSharePolicy(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	a, dst := shareTestPage(f, f.member, 1, 0, "source"), shareTestPage(f, f.member, 1, 0, "target")
	share := passwordLink(f, f.member, dst, map[string]any{"descendants": true, "passwordAction": "set", "password": sampleSharePassword})
	in := map[string]any{"userId": 1, "pageIds": []int64{a.ID}, "parent": dst.ID}
	plan := planBatchMove(f, f.admin, 1, in)
	if plan.AddedLinks != 1 {
		t.Fatal(plan)
	}
	passwordLink(f, f.member, dst, map[string]any{"descendants": true, "id": share.ID, "expectedAccessGeneration": share.AccessGeneration, "passwordAction": "remove", "confirmPasswordRemoval": true})
	f.request(f.admin, "POST", "/api/spaces/1/batch-move", 409, in, nil)
	assertMoveParents(f, map[int64]int64{a.ID: 0})
}
