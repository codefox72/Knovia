package knovia

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinkCheckLargeSourceAndTarget(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	target := f.page(space.ID, 0, "large destination")
	source := f.page(space.ID, 0, "large source")
	const block = "kb-0123456789abcdef0123456789abcdef"
	const missing = "kb-ffffffffffffffffffffffffffffffff"
	text := "<p>" + strings.Repeat("大", 740000) + "</p>"
	f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, HTML: text + `<h2 data-knovia-block="` + block + `">end</h2>`}, nil)
	html := fmt.Sprintf(`<p data-knovia-block="%s"><a href="/?page=%d&amp;block=%s">exists</a><a href="/?page=%d&amp;block=%s">missing</a></p>`, block, target.ID, block, target.ID, missing)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: text + html}, nil)
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	var items []linkIssue
	var refs, pages int
	var cursor string
	for i := 0; i < 5; i++ {
		var got linkReport
		f.request(f.admin, "GET", path+cursor, 200, nil, &got)
		items = append(items, got.Items...)
		refs += got.References
		pages += got.Pages
		if got.Next == "" {
			break
		}
		cursor = "&cursor=" + got.Next
	}
	if pages != 2 || refs != 2 || len(items) != 1 || items[0].Reason != "missingAnchor" || items[0].Block != block || items[0].Position != 2 {
		t.Fatal(pages, refs, items)
	}
}

func TestLinkCheckArchiveAndSourceFilter(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	target := f.page(space.ID, 0, "archived")
	other := f.page(1, 0, "hidden archived")
	source := f.page(space.ID, 0, "source")
	html := fmt.Sprintf(`<p><span data-page-ref="%d"></span><a href="/?page=%d&amp;block=kb-0123456789abcdef0123456789abcdef">old paragraph</a><span data-page-ref="%d"></span></p>`, target.ID, target.ID, other.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, nil)
	archivePages(f, target, false, false, 1)
	archivePages(f, other, false, false, 1)
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1&source=", space.ID)
	var got linkReport
	data := string(f.request(f.admin, "GET", path+fmt.Sprint(source.ID), 200, nil, &got))
	if got.Pages != 1 || len(got.Items) != 3 || got.Items[0].Reason != "archived" || got.Items[1].Reason != "archived" || got.Items[2].Reason != "unavailable" || strings.Contains(data, "hidden archived") || strings.Contains(data, "0123456789abcdef") {
		t.Fatal(data)
	}
	f.request(f.admin, "GET", path+fmt.Sprint(other.ID), 404, nil, nil)
	f.request(f.admin, "GET", path+"0", 400, nil, nil)
}

// An index can lag a commit. It must never return a result from the previous
// published version while it is catching up.
func waitForLinks(t *testing.T, ready func() bool) {
	t.Helper()
	until := time.Now().Add(6 * time.Second)
	for !ready() {
		if time.Now().After(until) {
			t.Fatal("no link index progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLinkMaintenanceUpdatesAcrossOfficialEdits(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	target := f.page(space.ID, 0, "target")
	source := f.page(space.ID, 0, "source")
	const block = "kb-0123456789abcdef0123456789abcdef"
	html := fmt.Sprintf(`<p><a href="/?page=%d&amp;block=%s">missing</a><a href="/?page=%d&amp;block=%s">also missing</a></p>`, target.ID, block, target.ID, block)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, &source)
	path := fmt.Sprintf("/api/spaces/%d/maintenance?userId=1", space.ID)
	check := func(suffix string) bool {
		t.Helper()
		var list maintenancePage
		data := string(f.request(f.admin, "GET", path+suffix, 200, nil, &list))
		if len(list.Items) == 0 {
			return false
		}
		if len(list.Items) != 1 || list.Items[0].ID != source.ID || !strings.Contains(data, `"links"`) || strings.Contains(data, block) {
			t.Fatal(data)
		}
		return true
	}
	waitForLinks(t, func() bool { return check("") })
	if !check("&reason=links") {
		t.Fatal("source missing from links filter")
	}
	// A change confined to a target also invalidates the old problem.
	f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, HTML: `<p data-knovia-block="` + block + `">exists</p>`}, &target)
	if check("") {
		t.Fatal("stale issue after fix")
	}
	f.request(f.admin, "PATCH", target.api(), 200, map[string]bool{"deleted": true}, nil)
	waitForLinks(t, func() bool { return check("&reason=attention") })
	f.request(f.admin, "DELETE", target.api(), 200, nil, nil)
	waitForLinks(t, func() bool { return check("") })
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, Revision: source.Revision, Epoch: source.Epoch, HTML: "<p>fixed</p>"}, &source)
	if check("") {
		t.Fatal("stale source revision")
	}
	review := source.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": editor.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft struct {
		Page
		DraftID int64
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "private draft", "html": html}, nil)
	// Use another indexed change as a barrier before checking isolation.
	another := f.page(space.ID, 0, "second")
	f.request(f.admin, "PUT", another.api(), 200, saveInput{Title: another.Title, HTML: `<p><a href="https://example.invalid/?q=%zz">bad URL</a></p>`}, nil)
	source = another
	waitForLinks(t, func() bool { return check("") })
	f.request(f.admin, "GET", fmt.Sprintf("/api/spaces/%d/maintenance?userId=%d&reason=links", space.ID, editor.id), 404, nil, nil)
}

func TestLinkCheckBackgroundRun(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=", space.ID)
	for _, method := range []string{"GET", "POST"} {
		f.request(editor.client, method, path+fmt.Sprint(editor.id)+"&status=1", 404, nil, nil)
	}
	path += "1"
	var progress struct {
		Status    string
		CheckedAt int64
	}
	f.request(f.admin, "GET", path+"&status=1", 200, nil, &progress)
	if progress.Status != "idle" {
		t.Fatal(progress)
	}
	p := f.page(space.ID, 0, "many")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: strings.Repeat(`<p><span data-page-ref="83456789"></span></p>`, 149)}, &p)
	for range 2 {
		f.request(f.admin, "POST", path, 202, struct{}{}, &progress)
		if progress.Status != "queued" && progress.Status != "running" {
			t.Fatal(progress)
		}
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	waitForLinks(t, func() bool {
		f.request(f.admin, "GET", path+"&status=1", 200, nil, &progress)
		return progress.Status == "done" && progress.CheckedAt > 0
	})
	var count, last int
	var block, kind string
	err := f.app.db.QueryRow(`SELECT count(*),max(position),block,kind FROM link_references WHERE page_id=? AND target_id=83456789 AND revision=? AND checked_at>0`, p.ID, p.Revision).Scan(&count, &last, &block, &kind)
	if err != nil || count != 149 || last != 149 || len(block) != 35 || kind != "page" {
		t.Fatal(count, last, block, kind, err)
	}
	if _, err = f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=? AND user_id=1", space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path+"&status=1", 404, nil, nil)
	f.request(f.admin, "POST", path, 404, struct{}{}, nil)
}

// Empty paragraphs belong to a different legacy group. A dense document
// must preserve the few referenced blocks without constructing every node.
func TestLinkCheckDenseLargePage(t *testing.T) {
	text := strings.Repeat("<p></p>", 40000) + "<p>" + strings.Repeat("q", 4<<20) + "</p>"
	p := Page{ID: 42, Epoch: 7, HTML: text + `<blockquote><p><a href="/?page=61">old</a></p></blockquote><p><a href="/?page=63">root</a></p>`}
	seed := "kb-" + legacyBlockSeed(p)[:16]
	var refs []linkReference
	var err error
	allocations := testing.AllocsPerRun(1, func() { refs, err = (pageLinkSite{}).sourceLinks(p, 0, 65) })
	if err != nil || len(refs) != 2 || refs[0].block != seed+"2000000100000000" || refs[1].block != seed+"0000000200000001" {
		t.Fatal(refs, err, seed)
	}
	if allocations > 10000 {
		t.Fatalf("allocated %.0f objects for two links and 40k empty paragraphs", allocations)
	}
}

// A partial page should yield the next slot to a newly saved page.
func TestLinkIndexConcurrentSavesMakeProgress(t *testing.T) {
	f := setupFixture(t)
	many := f.page(1, 0, "many")
	next := f.page(1, 0, "next")
	html := strings.Repeat(`<p><span data-page-ref="98765"></span></p>`, 1300)
	f.request(f.admin, "PUT", many.api(), 200, saveInput{Title: many.Title, HTML: html}, &many)
	f.request(f.admin, "PUT", next.api(), 200, saveInput{Title: next.Title, HTML: `<p><span data-page-ref="23456789"></span></p>`}, &next)
	waitForLinks(t, func() bool {
		var manyDone, nextDone bool
		err := f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_references WHERE page_id=? AND position=1300),EXISTS(SELECT 1 FROM link_references WHERE page_id=? AND target_id=23456789)`, many.ID, next.ID).Scan(&manyDone, &nextDone)
		if err != nil || manyDone && !nextDone {
			t.Fatal("large source starved later edits", err)
		}
		return nextDone
	})
	// Replace the partial source. Only its new official revision may win.
	f.request(f.admin, "PUT", many.api(), 200, saveInput{Title: many.Title, Revision: many.Revision, Epoch: many.Epoch, HTML: `<p><span data-page-ref="77777"></span></p>`}, &many)
	waitForLinks(t, func() bool {
		var count, old int
		err := f.app.readers.QueryRow(`SELECT count(*),coalesce(sum(revision<>? OR target_id<>77777),0) FROM link_references WHERE page_id=?`, many.Revision, many.ID).Scan(&count, &old)
		if err != nil {
			t.Fatal(err)
		}
		return count == 1 && old == 0
	})
}

// A save or move after the list read but before the final permission check
// invalidates the captured source, including its title and issue count.
func TestLinkMaintenanceChangedAtHandoff(t *testing.T) {
	for _, tc := range []struct{ name, reason, change string }{
		{"linked source deleted", "", "UPDATE pages SET deleted=1 WHERE id=?"},
		{"archived page deleted", "archived", "UPDATE pages SET deleted=1 WHERE id=?"},
		{"archived page restored", "archived", "DELETE FROM page_archives WHERE page_id=?"},
		{"unowned page renamed", "missing", "UPDATE pages SET title='replacement' WHERE id=?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupFixture(t)
			source := f.page(1, 0, "stale title")
			switch tc.reason {
			case "":
				f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: `<p><a href="/?page=999">missing</a></p>`}, nil)
			case "archived":
				archivePages(f, source, false, false, 1)
			}
			path := "/api/spaces/1/maintenance?userId=1&reason=" + tc.reason
			waitForLinks(t, func() bool {
				return strings.Contains(string(f.request(f.admin, "GET", path, 200, nil, nil)), source.Title)
			})
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			waits := f.app.db.Stats().WaitCount
			w := httptest.NewRecorder()
			req := workspaceRequest(f, f.admin, "GET", path, nil)
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req) }()
			waitForLinks(t, func() bool { return f.app.db.Stats().WaitCount > waits })
			if _, err = tx.Exec(tc.change, source.ID); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			<-done
			if w.Code != 409 || strings.Contains(w.Body.String(), source.Title) {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

func TestLinkMaintenanceDoesNotExposeOtherSpaceChanges(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	target := f.page(space.ID, 0, "private target")
	source := f.page(1, 0, "visible")
	html := fmt.Sprintf(`<p><span data-page-ref="%d"></span></p>`, target.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, nil)
	path := "/api/spaces/1/maintenance?userId=1"
	waitForLinks(t, func() bool {
		var idle bool
		if err := f.app.db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM link_queue) AND EXISTS(SELECT 1 FROM link_runs WHERE space_id=0 AND status='done')`).Scan(&idle); err != nil {
			t.Fatal(err)
		}
		return idle
	})
	before := string(f.request(f.admin, "GET", path, 200, nil, nil))
	if !strings.Contains(before, source.Title) {
		t.Fatal(before)
	}
	f.app.linkCheckSlot <- struct{}{}
	defer func() { <-f.app.linkCheckSlot }()
	f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, HTML: "<p>secret</p>"}, nil)
	if after := string(f.request(f.admin, "GET", path, 200, nil, nil)); after != before {
		t.Fatal(before, after)
	}
	if _, err := f.app.linkStep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after := string(f.request(f.admin, "GET", path, 200, nil, nil)); after != before {
		t.Fatal(before, after)
	}
}

func TestLinkCheckRepeatedTargetMustUseOneSnapshot(t *testing.T) {
	f := setupFixture(t)
	target := f.page(1, 0, "target")
	b := linkBatch{s: f.app, ctx: t.Context(), space: 1}
	if reason, err := b.resolve(linkReference{kind: "page", page: target.ID}); err != nil || reason != "" {
		t.Fatal(reason, err)
	}
	archivePages(f, target, false, false, 1)
	if reason, err := b.resolve(linkReference{kind: "anchor", page: target.ID}); err != errBulkChanged {
		t.Fatal("mixed target snapshots", reason, err)
	}
}

func TestLinkIndexBackfillAndArchiveTransitions(t *testing.T) {
	f := setupFixture(t)
	target := f.page(1, 0, "target")
	source := f.page(1, 0, "needs a new anchor")
	html := fmt.Sprintf(`<p><a href="/?page=%d&amp;block=kb-11111111111111111111111111111111">missing</a></p>`, target.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, nil)
	archivePages(f, source, false, false, 1)
	// Simulate an upgrade with no prior index or in-memory source cache.
	f.app.linkCheckSlot <- struct{}{}
	if _, err := f.app.db.Exec("DELETE FROM link_runs;DELETE FROM link_references;DELETE FROM link_queue"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	path := "/api/spaces/1/maintenance?userId=1"
	waitReason := func(reason string) {
		t.Helper()
		waitForLinks(t, func() bool {
			var current bool
			err := f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_references l JOIN pages p ON p.id=l.page_id
    WHERE l.page_id=? AND l.epoch=p.epoch AND l.reason=? AND NOT EXISTS(SELECT 1 FROM link_queue))`, source.ID, reason).Scan(&current)
			if err != nil {
				t.Fatal(err)
			}
			return current
		})
	}
	waitReason("missingAnchor")
	var list maintenancePage
	f.request(f.admin, "GET", path+"&reason=archived", 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != source.ID || len(list.Items[0].Reasons) != 1 || list.Items[0].Reasons[0] != "archived" {
		t.Fatal(list)
	}
	check := func(want int) {
		t.Helper()
		var data maintenancePage
		f.request(f.admin, "GET", path, 200, nil, &data)
		if len(data.Items) != want || want == 1 && data.Items[0].ID != source.ID {
			t.Fatal(data)
		}
	}
	check(0)
	archivePages(f, source, false, true, 1)
	waitReason("missingAnchor")
	check(1)
	archivePages(f, target, false, false, 1)
	waitReason("archived")
	check(0)
	archivePages(f, target, false, true, 1)
	waitReason("missingAnchor")
	check(1)
}

// An unreadable version must not look like a checked document with no
// references. Keep the evidence and let other work finish before retrying.
func TestLinkIndexIncompleteRetry(t *testing.T) {
	f := setupFixture(t)
	source := f.page(1, 0, "temporarily unreadable")
	next := f.page(1, 0, "still readable")
	path := "/api/spaces/1/link-check?userId=1"
	html := `<p><span data-page-ref="823456"></span></p>`
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, &source)
	var version string
	waitForLinks(t, func() bool {
		if err := f.app.readers.QueryRow(`SELECT coalesce((SELECT version FROM link_references WHERE page_id=? AND revision=? AND target_id=823456 AND NOT EXISTS(SELECT 1 FROM link_queue) AND EXISTS(SELECT 1 FROM link_runs WHERE space_id=0 AND status='done')),'')`, source.ID, source.Revision).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version != ""
	})
	name := filepath.Join(f.app.documents, fmt.Sprint(source.ID), version, "state.json")
	if err := os.Rename(name, name+".hold"); err != nil {
		t.Fatal(err)
	}
	var progress linkProgress
	f.request(f.admin, "POST", path, 202, struct{}{}, &progress)
	waitForLinks(t, func() bool {
		f.request(f.admin, "GET", path+"&status=1", 200, nil, &progress)
		return progress.Status != "queued" && progress.Status != "running"
	})
	var kept bool
	if err := f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_references WHERE page_id=? AND version=? AND target_id=823456 AND reason='unavailable')`, source.ID, version).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if progress.Status != "incomplete" || progress.CheckedAt != 0 || !kept {
		t.Fatalf("unreadable document returned %+v, prior reference kept=%v", progress, kept)
	}
	f.request(f.admin, "PUT", next.api(), 200, saveInput{Title: next.Title, HTML: html}, nil)
	waitForLinks(t, func() bool {
		var indexed bool
		if err := f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_references WHERE page_id=? AND target_id=823456)`, next.ID).Scan(&indexed); err != nil {
			t.Fatal(err)
		}
		return indexed
	})
	if err := os.Rename(name+".hold", name); err != nil {
		t.Fatal(err)
	}
	waitForLinks(t, func() bool {
		f.request(f.admin, "GET", path+"&status=1", 200, nil, &progress)
		return progress.Status == "done" && progress.CheckedAt > 0
	})
	var got linkReport
	f.request(f.admin, "GET", path+"&source="+fmt.Sprint(source.ID), 200, nil, &got)
	if len(got.Items) != 1 || got.Items[0].Reason != "unavailable" {
		t.Fatal(got)
	}
}

func TestLinkIndexInitializationFailure(t *testing.T) {
	f := setupFixture(t)
	if _, err := f.app.db.Exec("DROP TABLE link_references; CREATE TABLE link_references(incompatible INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := Open(filepath.Join(f.dir, "knovia.db"), nil)
	if err == nil {
		app.Close()
		t.Fatal("incompatible index opened")
	}
	if !strings.Contains(err.Error(), "link index") {
		t.Fatal(err)
	}
}

func linkDocumentName(f *fixture, p Page) string {
	f.t.Helper()
	var version string
	if err := f.app.readers.QueryRow("SELECT version FROM page_documents WHERE page_id=?", p.ID).Scan(&version); err != nil {
		f.t.Fatal(err)
	}
	return filepath.Join(f.app.documents, fmt.Sprint(p.ID), version, "state.json")
}

func TestLinkIndexRecoveryRefreshesIncomingAnchors(t *testing.T) {
	f := setupFixture(t)
	target := f.page(1, 0, "target")
	source := f.page(1, 0, "referrer")
	const anchor = "kb-11111111111111111111111111111111"
	f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, HTML: `<p data-knovia-block="` + anchor + `">valid</p>`}, nil)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: fmt.Sprintf(`<p><a href="/?page=%d&amp;block=%s">ref</a></p>`, target.ID, anchor)}, nil)
	path := "/api/spaces/1/link-check?userId=1"
	maintenance := "/api/spaces/1/maintenance?userId=1"
	waitForLinks(t, func() bool {
		var current bool
		err := f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_references WHERE page_id=? AND reason='')
   AND NOT EXISTS(SELECT 1 FROM link_queue) AND EXISTS(SELECT 1 FROM link_runs WHERE space_id=0 AND status='done')`, source.ID).Scan(&current)
		if err != nil {
			t.Fatal(err)
		}
		return current
	})
	name := linkDocumentName(f, target)
	if err := os.Rename(name, name+".hold"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 202, struct{}{}, nil)
	waitStatus := func(status string) {
		t.Helper()
		waitForLinks(t, func() bool {
			var progress linkProgress
			f.request(f.admin, "GET", path+"&status=1", 200, nil, &progress)
			return progress.Status == status
		})
	}
	waitStatus("incomplete")
	var before maintenancePage
	f.request(f.admin, "GET", maintenance, 200, nil, &before)
	if len(before.Items) != 1 || before.Items[0].ID != source.ID {
		t.Fatal(before)
	}
	if err := os.Rename(name+".hold", name); err != nil {
		t.Fatal(err)
	}
	waitStatus("done")
	var live linkReport
	f.request(f.admin, "GET", path+"&source="+fmt.Sprint(source.ID), 200, nil, &live)
	var after maintenancePage
	f.request(f.admin, "GET", maintenance, 200, nil, &after)
	if len(live.Items) != 0 || live.References != 1 || after.LinkPending || len(after.Items) != 0 {
		t.Fatalf("completed run disagrees with live report: live=%+v maintenance=%+v", live, after)
	}
}

// Drive the actual worker in single steps so the completion receipt can be
// checked at every commit, including the gap between two fan-out batches.
func TestLinkIndexRecoveryBoundedAndNoCycles(t *testing.T) {
	f := setupFixture(t)
	reader, err := f.app.readers.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() // Keep the timer-driven worker idle.
	a := f.page(1, 0, "A")
	b := f.page(1, 0, "B")
	save := func(source, target Page) {
		t.Helper()
		html := fmt.Sprintf(`<p data-knovia-block="kb-22222222222222222222222222222222"><a href="/?page=%d&amp;block=kb-22222222222222222222222222222222">ref</a></p>`, target.ID)
		f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, nil)
	}
	save(a, b)
	save(b, a)
	for i := range 19 {
		save(f.page(1, 0, fmt.Sprint(i)), a)
	}
	drain := func(recovered bool) {
		t.Helper()
		for range 140 {
			worked, err := f.app.linkStep(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if recovered {
				var complete, stale bool
				if err = f.app.readers.QueryRow(`SELECT EXISTS(SELECT 1 FROM link_runs WHERE space_id=1 AND status='done'),
     EXISTS(SELECT 1 FROM link_references WHERE reason='unavailable') OR EXISTS(SELECT 1 FROM link_queue)`).Scan(&complete, &stale); err != nil {
					t.Fatal(err)
				}
				if complete && stale {
					t.Fatal("recovery completed before all incoming anchors were checked")
				}
				if !worked && !complete {
					t.Fatal("run did not complete after restoring both targets")
				}
			}
			if !worked {
				return
			}
		}
		t.Fatal("mutual links caused unbounded work")
	}
	drain(false)
	first, second := linkDocumentName(f, a), linkDocumentName(f, b)
	for _, name := range []string{first, second} {
		if err = os.Rename(name, name+".hold"); err != nil {
			t.Fatal(err)
		}
	}
	f.request(f.admin, "POST", "/api/spaces/1/link-check?userId=1", 202, struct{}{}, nil)
	drain(false)
	var count int
	if err = f.app.readers.QueryRow("SELECT count(*) FROM link_references WHERE reason='unavailable'").Scan(&count); err != nil || count != 19 {
		t.Fatal(count, err)
	}
	for i, name := range []string{first, second} {
		if err = os.Rename(name+".hold", name); err != nil {
			t.Fatal(err)
		}
		if _, err = f.app.db.Exec("UPDATE link_failures SET retry_at=0"); err != nil {
			t.Fatal(err)
		}
		drain(i == 1)
	}
}
