package knovia

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPageArchiveOverlappingPermissions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "writer", space.ID)
	group := permissionScenarioGroup(f, "docs", author)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "notes", "abilities": []string{"comment"}}, nil)
	page := func(parent int64, title string) Page { return shareTestPage(f, author.client, space.ID, parent, title) }
	outer := page(0, "book")
	root := page(outer.ID, "manual")
	target := page(root.ID, "chapter")
	child := page(target.ID, "standalone")
	sibling := page(root.ID, "remaining")
	explicit := f.page(space.ID, target.ID, "manager selection")
	excluded := f.page(space.ID, target.ID, "not selected")
	setPermissionRows(f, root, "edit", pageGrant{Group: group, Role: "set:1"}, pageGrant{User: author.id, Role: "edit"})

	direct := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, direct.ID, target.ID, child.ID, explicit.ID, sibling.ID)
	personal := testShare(f, author.client, root, true, false)
	standalone := testShare(f, author.client, child, false, false)
	fixed := prepareDelivery(f, author.client, outer, root.ID, target.ID, child.ID, sibling.ID)
	guest := browser(t)
	check := func(status int) {
		t.Helper()
		f.request(guest, "GET", publicChapterPath(direct.Token, target.ID), status, nil, nil)
		f.request(guest, "GET", publicChapterPath(direct.Token, explicit.ID), status, nil, nil)
		f.request(guest, "GET", publicChapterPath(personal.Token, explicit.ID), 404, nil, nil)
		for _, link := range []shareRecord{direct, personal} {
			f.request(guest, "GET", publicChapterPath(link.Token, excluded.ID), 404, nil, nil)
			f.request(guest, "GET", publicChapterPath(link.Token, child.ID), status, nil, nil)
			f.request(guest, "GET", publicChapterPath(link.Token, sibling.ID), 200, nil, nil)
		}
		f.request(guest, "GET", "/api/public/"+standalone.Token, 200, nil, nil)
	}
	check(200)
	change := func(query string, args ...any) {
		t.Helper()
		res, err := f.app.db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	stale := func(mutate func()) {
		t.Helper()
		in, plan := planArchive(f, target, false, false)
		if plan.Count != 1 || len(plan.Shares) != 3 || plan.Shares[0].ID != direct.ID || len(plan.Shares[0].Chapters) != 3 ||
			plan.Shares[1].ID != personal.ID || len(plan.Shares[1].Chapters) != 2 ||
			plan.Shares[2].ID != fixed.Share.ID || !plan.Shares[2].Fixed || len(plan.Shares[2].Chapters) != 2 {
			t.Fatalf("incorrect chapter impact: %+v", plan)
		}
		mutate()
		f.request(f.admin, "POST", archivePath(target), 409, in, nil)
	}
	// The author's direct edit grant still wins. The referenced custom
	// role and its membership must nevertheless be rechecked.
	stale(func() { change(`UPDATE permission_sets SET abilities='["export"]' WHERE space_id=?`, space.ID) })
	// A paused link still needs its creator's own group binding. With
	// membership removed, that subject is absent from the space roster.
	change("DELETE FROM space_memberships WHERE space_id=? AND user_id=?", space.ID, author.id)
	stale(func() { change("DELETE FROM group_users WHERE group_id=? AND user_id=?", group, author.id) })
	change("INSERT INTO space_memberships VALUES(?,?)", space.ID, author.id)
	stale(func() {
		f.request(f.admin, "PUT", target.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": author.id}, nil)
	})
	stale(func() {
		change("DELETE FROM history_holds WHERE kind='fixed' AND reference_id=? AND history_id=?", fixed.Share.ID, fixed.Chapters[0].HistoryID)
	})
	change("INSERT INTO history_holds VALUES(?,'fixed',?)", fixed.Chapters[0].HistoryID, fixed.Share.ID)
	stale(func() {
		change("DELETE FROM share_selected_chapters WHERE share_id=? AND page_id=?", direct.ID, sibling.ID)
	})
	change("INSERT INTO share_selected_chapters VALUES(?,?)", direct.ID, sibling.ID)
	check(200)
	archivePages(f, target, false, false, 1)
	check(404)
	archivePages(f, target, false, true, 1)
	check(404)
}

// Hold the writer while the read-only plan is built. Revoking management
// before its final scope check must keep even the planned titles private.
func TestPageArchiveRecheckPendingPreview(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "manual")
	p := f.page(1, root.ID, "sensitive chapter")
	link := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, link.ID, p.ID)
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	waits := f.app.db.Stats().WaitCount
	w := httptest.NewRecorder()
	req := workspaceRequest(f, f.admin, "POST", archivePath(p)+"/preview", strings.NewReader(fmt.Sprintf(`{"userId":1,"pageId":%d}`, p.ID)))
	done := make(chan struct{})
	go func() { defer close(done); f.app.ServeHTTP(w, req) }()
	deadline := time.After(3 * time.Second)
	for f.app.db.Stats().WaitCount == waits {
		select {
		case <-done:
			t.Fatalf("preview returned %d without rechecking on the writer", w.Code)
		case <-deadline:
			t.Fatal("preview never queued for the scope recheck")
		case <-time.After(time.Millisecond):
		}
	}
	if _, err = tx.Exec("DELETE FROM space_administrators WHERE space_id=1 AND user_id=1"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	if w.Code != 404 || strings.Contains(w.Body.String(), p.Title) || strings.Contains(w.Body.String(), root.Title) {
		t.Fatalf("revoked preview returned %d %q", w.Code, w.Body.String())
	}
}
