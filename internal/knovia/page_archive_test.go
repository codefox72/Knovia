package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type archiveResult struct {
	Count, Tasks, Drafts, ImplicitShares int
	Expires                              int64
	Preview, BatchID                     string
	Shares                               []struct {
		ID, PageID    int64
		Revoke, Fixed bool
		Chapters      []publicChapter
	}
}

func archivePath(p Page) string { return fmt.Sprintf("/api/spaces/%d/archive", p.Space) }

func planArchive(f *fixture, p Page, branch, restore bool) (map[string]any, archiveResult) {
	f.t.Helper()
	in := map[string]any{"userId": 1, "pageId": p.ID, "branch": branch, "restore": restore}
	var plan archiveResult
	f.request(f.admin, "POST", archivePath(p)+"/preview", 200, in, &plan)
	if plan.Preview == "" || plan.Expires == 0 {
		f.t.Fatal("unsigned archive", plan)
	}
	in["preview"], in["expires"], in["confirm"] = plan.Preview, plan.Expires, true
	return in, plan
}

func archivePages(f *fixture, p Page, branch, restore bool, want int) archiveResult {
	f.t.Helper()
	body, out := planArchive(f, p, branch, restore)
	var result archiveResult
	f.request(f.admin, "POST", archivePath(p), 200, body, &result)
	if out.Count != want || result.Count != want || result.BatchID == "" {
		f.t.Fatal(out, result)
	}
	return out
}

func TestPageArchiveBranchAndReadOnly(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := f.page(1, 0, "workspace")
	p := f.page(1, root.ID, "sensitive")
	leaf := f.page(1, p.ID, "activity")
	sibling := f.page(1, root.ID, "sibling")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p>todo</p></li><li data-type="taskItem" data-checked="true"><p>done</p></li></ul>`, Body: "todo"}, &p)
	f.request(f.admin, "PUT", p.api()+"/aliases", 200, searchAliases{Aliases: []string{"secretalias"}}, nil)
	before := p
	plan := archivePages(f, p, false, false, 1)
	if plan.Tasks != 1 {
		t.Fatal("pending task count", plan)
	}
	var current Page
	f.request(f.member, "GET", p.api(), 200, nil, &current)
	if current.ArchivedAt == 0 || current.Writable || current.Abilities.Has("create") || current.HTML != p.HTML || current.Parent != root.ID || current.Epoch <= p.Epoch {
		t.Fatal(current)
	}
	f.request(f.admin, "PUT", p.api(), 404, saveInput{Title: "overwrite", Revision: p.Revision, Epoch: current.Epoch}, nil)
	f.request(f.admin, "PUT", p.api()+"/aliases", 404, searchAliases{Aliases: []string{"other"}}, nil)
	f.request(f.admin, "POST", p.api()+"/feedback", 404, feedbackRequest(current, 1, "helpful"), nil)
	f.request(f.admin, "POST", p.api()+"/comments", 404, Comment{Body: "new discussion"}, nil)
	f.request(f.admin, "POST", "/api/pages", 404, Page{Space: 1, Parent: p.ID, Title: "new"}, nil)
	f.request(f.admin, "POST", sibling.api()+"/copy", 404, map[string]int64{"space": 1, "parent": p.ID}, nil)
	f.request(f.admin, "PATCH", sibling.api(), 404, map[string]int64{"parent": p.ID}, nil)
	f.request(f.admin, "PATCH", p.api(), 404, map[string]string{"title": "rename"}, nil)
	f.request(f.admin, "POST", p.api()+"/files", 404, uploadBody(t, "no.txt", []byte("blocked")), nil)
	f.request(f.admin, "POST", p.api()+"/delivery", 403, map[string]any{"action": "prepare", "expectedAbsent": true}, nil)
	f.request(f.member, "POST", archivePath(root)+"/preview", 404, map[string]any{"userId": member, "pageId": p.ID, "restore": true}, nil)
	var tree []Page
	f.request(f.member, "GET", "/api/pages?space=1", 200, nil, &tree)
	if len(tree) != 4 || tree[1].ID != p.ID || tree[1].Title != "" || tree[1].ArchivedAt == 0 || tree[2].Parent != p.ID || !tree[2].Writable {
		t.Fatal(tree)
	}
	var hits []documentSearchHit
	f.request(f.member, "GET", "/api/search?q=secretalias", 200, nil, &hits)
	if len(hits) != 0 {
		t.Fatal(hits)
	}
	maintenance := "/api/spaces/1/maintenance?reason=archived&userId="
	f.request(f.member, "GET", maintenance+fmt.Sprint(member), 404, nil, nil)
	var list maintenancePage
	f.request(f.admin, "GET", maintenance+"1", 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != p.ID {
		t.Fatal(list)
	}
	setPermissionRows(f, p, "none")
	setPermissionRows(f, leaf, "edit")
	raw := f.request(f.member, "GET", "/api/pages?space=1", 200, nil, &tree)
	if len(tree) != 3 || tree[1].ID != leaf.ID || tree[1].Parent != 0 || strings.Contains(string(raw), "archivedAt") {
		t.Fatal(string(raw))
	}
	f.request(f.member, "GET", p.api(), 404, nil, nil)
	archivePages(f, root, true, false, 3)
	f.request(f.admin, "GET", "/api/pages?space=1", 200, nil, &tree)
	if len(tree) != 0 {
		t.Fatal(tree)
	}
	archivePages(f, root, true, true, 3)
	current = Page{}
	f.request(f.admin, "GET", p.api(), 200, nil, &current)
	if current.ArchivedAt == 0 || current.Writable {
		t.Fatal("early child restored", current)
	}
	archivePages(f, p, false, true, 1)
	f.request(f.member, "GET", p.api(), 404, nil, nil)
	var restored Page
	f.request(f.admin, "GET", p.api(), 200, nil, &restored)
	if !restored.Writable || restored.HTML != before.HTML || restored.Epoch <= current.Epoch || restored.Revision != before.Revision || restored.Parent != before.Parent {
		t.Fatal(restored)
	}
	f.request(f.admin, "PUT", p.api(), 409, saveInput{Title: "old tab", Revision: before.Revision, Epoch: before.Epoch}, nil)
	f.request(f.admin, "GET", "/api/search?q=secretalias", 200, nil, &hits)
	if len(hits) != 1 || hits[0].ID != p.ID {
		t.Fatal(hits)
	}
	var events, batches int
	if err := f.app.db.QueryRow("SELECT count(*),count(distinct batch_id) FROM audit_events WHERE action IN ('page.archive','page.unarchive')").Scan(&events, &batches); err != nil || events != 8 || batches != 4 {
		t.Fatal(err, events, batches)
	}
}

func TestPageArchiveStaleAtomicAndDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	root := f.page(space.ID, 0, "parent")
	child := f.page(space.ID, root.ID, "child")
	path := archivePath(root)
	in, _ := planArchive(f, root, true, false)
	in["confirm"] = false
	f.request(f.admin, "POST", path, 409, in, nil)
	in["confirm"] = true
	setPermissionRows(f, child, "view", pageGrant{User: reviewer.id, Role: "edit"})
	f.request(f.admin, "POST", path, 409, in, nil)
	in, _ = planArchive(f, root, true, false)
	f.page(space.ID, root.ID, "new")
	f.request(f.admin, "POST", path, 409, in, nil)
	in, _ = planArchive(f, root, true, false)
	review := child.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(f.admin, "POST", path, 409, in, nil)
	blocked, plan := planArchive(f, root, true, false)
	if plan.Drafts != 1 {
		t.Fatal(plan)
	}
	f.request(f.admin, "POST", path, 409, blocked, nil)
	f.request(f.admin, "GET", root.api(), 200, nil, &root)
	if !root.Writable {
		t.Fatal("partial archive")
	}
}

func TestPageArchiveShareScopeAndFiles(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		t.Run(fmt.Sprint("fixed=", fixed), func(t *testing.T) {
			f := setupFixture(t)
			root := f.page(1, 0, "manual")
			p := f.page(1, root.ID, "chapter")
			leaf := f.page(1, p.ID, "nested")
			sibling := f.page(1, root.ID, "other")
			var file map[string]string
			f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "chapter.txt", []byte("published")), &file)
			f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + file["url"] + `">read</a>`}, &p)
			var token string
			if fixed {
				d := prepareDelivery(f, f.admin, root, p.ID, leaf.ID, sibling.ID)
				var result deliveryResult
				f.request(f.admin, "POST", root.api()+"/delivery", 200, d.publish(), &result)
				token = result.Share.Token
			} else {
				var out struct{ Share shareRecord }
				f.request(f.admin, "PUT", root.api()+"/share", 200, map[string]any{"expectedAbsent": true, "descendants": true, "autoNewChildren": true, "action": "add", "pages": []int64{p.ID, leaf.ID, sibling.ID}}, &out)
				token = out.Share.Token
			}
			in, _ := planArchive(f, p, false, false)
			f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"public": true}, &p)
			f.request(f.admin, "POST", archivePath(p), 409, in, nil)
			f.request(f.admin, "PATCH", leaf.api(), 200, map[string]bool{"public": true}, &leaf)
			guest := browser(t)
			link := publicChapterPath(token, p.ID) + file["url"]
			f.request(guest, "GET", link, 200, nil, nil)
			req := httptest.NewRequest("GET", link, nil)
			req.SetPathValue("token", token)
			req.SetPathValue("chapter", fmt.Sprint(p.ID))
			req.SetPathValue("file", file["id"])
			render, _, err := f.app.readPublicContent(req)
			if err != nil {
				t.Fatal(err)
			}
			plan := archivePages(f, p, false, false, 1)
			if len(plan.Shares) != 2 || plan.Shares[0].Revoke || plan.Shares[0].Fixed != fixed || len(plan.Shares[0].Chapters) != 2 || !plan.Shares[1].Revoke {
				t.Fatal(plan)
			}
			if err := render.recheckOutput(req); err != sql.ErrNoRows {
				t.Fatal("in-flight chapter bytes", err)
			}
			for step := range 2 {
				if step == 1 {
					archivePages(f, p, false, true, 1)
				}
				f.request(guest, "GET", link, 404, nil, nil)
				f.request(guest, "GET", "/api/public/"+p.ShareID, 404, nil, nil)
				f.request(guest, "GET", publicChapterPath(token, p.ID), 404, nil, nil)
				f.request(guest, "GET", publicChapterPath(token, leaf.ID), 404, nil, nil)
				f.request(guest, "GET", publicChapterPath(token, sibling.ID), 200, nil, nil)
				f.request(guest, "GET", "/api/public/"+leaf.ShareID, 200, nil, nil)
				if got := string(f.request(f.admin, "GET", file["url"], 200, nil, nil)); got != "published" {
					t.Fatal(got)
				}
			}
			future := f.page(1, p.ID, "future")
			f.request(guest, "GET", publicChapterPath(token, future.ID), 404, nil, nil)
		})
	}
}

func TestPageArchiveUpgradeBackupTrash(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "legacy")
	if _, err := f.app.db.Exec(dropTaskSchemaForTest + "DROP TRIGGER IF EXISTS require_archive_reader; DROP TABLE IF EXISTS archive_restore_locations; DROP TABLE IF EXISTS workspace_schema; DROP TABLE IF EXISTS page_archive_epochs; DROP TABLE IF EXISTS page_archives;DROP TABLE IF EXISTS archive_share_exclusions"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.app.Close()
		f.start()
	}
	archivePages(f, p, false, false, 1)
	if _, err := f.app.db.Exec("INSERT OR IGNORE INTO backup_identity VALUES(1,lower(hex(randomblob(16))))"); err == nil {
		t.Fatal("legacy startup allowed on archived workspace")
	}
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": false}, nil)
	backup := filepath.Join(t.TempDir(), "snapshot.zip")
	if err := f.app.Backup(backup); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "workspace")
	if _, err := RestoreBackupContext(t.Context(), backup, target, "dev"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.dir = filepath.Join(target, "data")
	f.start()
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	var current Page
	f.request(f.admin, "GET", p.api(), 200, nil, &current)
	if current.Writable || current.ArchivedAt == 0 {
		t.Fatal(current)
	}
	in := map[string]any{"userId": 1, "pageId": p.ID, "restore": true}
	f.request(f.admin, "POST", archivePath(p)+"/preview", 404, in, nil)
	var session struct{ WorkspaceGeneration string }
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	var plan archiveResult
	header := http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}}
	f.request(f.admin, "POST", archivePath(p)+"/preview", 200, in, &plan, header)
	in["preview"], in["expires"], in["confirm"] = plan.Preview, plan.Expires, true
	f.request(f.admin, "POST", archivePath(p), 200, in, nil, header)
}

func TestPageArchiveNoticeLifecycle(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	p := f.page(1, 0, "watched")
	watchScope(f, p, "page", true)
	capturePageWatchEdit(f, &p, "saved", time.Now())
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "ownerId": id, "action": "assign", "revision": 0}, nil)
	f.request(f.admin, "POST", p.api()+"/feedback", 200, feedbackRequest(p, 1, "incorrect"), nil)
	releaseWatches(f)
	if len(watchInbox(f)) < 3 {
		t.Fatal(watchInbox(f))
	}
	archivePages(f, p, false, false, 1)
	if got := watchInbox(f); len(got) > 0 {
		t.Fatal(got)
	}
	f.request(f.admin, "PUT", p.api()+"/verification", 404, map[string]any{"userId": 1, "ownerId": 1, "action": "assign", "revision": 1}, nil)
	if got := f.feedbackItems(permissionAccount{id, f.member}, Page{Space: 1}, ""); len(got) != 0 {
		t.Fatal(got)
	}
	archivePages(f, p, false, true, 1)
	if got := f.feedbackItems(permissionAccount{id, f.member}, Page{Space: 1}, ""); len(got) != 1 || got[0].Changed {
		t.Fatal(got)
	}
	var restored Page
	f.request(f.admin, "GET", p.api(), 200, nil, &restored)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: restored.Revision, Epoch: restored.Epoch, HTML: "<p>updated</p>"}, nil)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	releaseWatches(f)
	for _, a := range watchInbox(f) {
		if a.Kind == "pageWatch" && a.Updates == 1 {
			return
		}
	}
	t.Fatal(watchInbox(f))
}

func TestPageArchiveLegacyBlocksAndPausedAccess(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "legacy")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<table><tr><td><p>legacy</p></td></tr></table>"}, &p)
	var seed Page
	f.request(f.admin, "GET", p.api(), 200, nil, &seed)
	if seed.BlockSeed == "" {
		t.Fatal("missing legacy block identity")
	}
	for i := range 2 {
		archivePages(f, p, false, i == 1, 1)
		var got Page
		f.request(f.admin, "GET", p.api(), 200, nil, &got)
		if got.BlockSeed != seed.BlockSeed {
			t.Errorf("archive invalidated legacy links %q != %q", got.BlockSeed, seed.BlockSeed)
		}
		if i == 0 {
			f.request(f.admin, "POST", fmt.Sprintf("/api/import?space=1&parent=%d", p.ID), 404, uploadBody(t, "bad.md", []byte("no")), nil)
			f.request(f.admin, "POST", p.api()+"/review/draft", 404, nil, nil)
			f.request(f.admin, "PUT", p.api(), 404, saveInput{Title: p.Title, HTML: "<p>new</p>", Source: true, Epoch: got.Epoch, Revision: got.Revision}, nil)
			f.request(f.admin, "PUT", p.api()+"/share", 403, map[string]any{"expectedAbsent": true}, nil)
		}
	}
}

func TestPageArchivePersonalShareCannotOpenDuringRestore(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	root := shareTestPage(f, f.member, 1, 0, "author")
	p := shareTestPage(f, f.member, 1, root.ID, "old")
	leaf := shareTestPage(f, f.member, 1, p.ID, "nested")
	guest := browser(t)
	first := testShare(f, f.member, root, true, false)
	f.request(guest, "GET", publicChapterPath(first.Token, leaf.ID), 200, nil, nil)
	archivePages(f, p, false, false, 1)
	archivePages(f, p, false, true, 1)
	f.request(guest, "GET", publicChapterPath(first.Token, p.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(first.Token, leaf.ID), 404, nil, nil)
	archivePages(f, p, false, false, 1)
	f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", first.ID), 200, nil, nil)
	second := testShare(f, f.member, root, true, false)
	f.request(guest, "GET", publicChapterPath(second.Token, p.ID), 404, nil, nil)
	archivePages(f, p, false, true, 1)
	f.request(guest, "GET", publicChapterPath(second.Token, p.ID), 404, nil, nil)
}

func TestPageArchiveFutureWorkspaceRejectedBeforeMigration(t *testing.T) {
	f := setupFixture(t)
	f.page(1, 0, "future")
	if _, err := f.app.db.Exec("UPDATE workspace_schema SET version=4,min_reader=4"); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "future.zip")
	if err := f.app.Backup(backup); err == nil || !strings.Contains(err.Error(), "unsupported workspace schema") {
		t.Fatal("expected backup verification to reject the future schema", err)
	}
	// Build a synthetic future manifest without calling the publishing
	// verifier, then exercise the offline check and restore entry points.
	snapshot := filepath.Join(t.TempDir(), databaseName)
	if _, err := f.app.db.Exec("VACUUM INTO ?", snapshot); err != nil {
		t.Fatal(err)
	}
	var site string
	if err := f.app.db.QueryRow("SELECT site FROM backup_identity WHERE singleton=1").Scan(&site); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	archive := newBackupArchive(out, site, "future")
	if err = addArchiveFile(t.Context(), archive, "data/"+databaseName, snapshot); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyBackup(backup); err == nil || !strings.Contains(err.Error(), "unsupported workspace schema") {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if _, err = RestoreBackupContext(t.Context(), backup, target, "dev"); err == nil || !strings.Contains(err.Error(), "unsupported workspace schema") {
		t.Fatal(err)
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("restored an incompatible backup", err)
	}
	if _, err := f.app.db.Exec("DROP TABLE page_search_aliases"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	path := filepath.Join(f.dir, "knovia.db")
	if opened, err := Open(path, nil); err == nil {
		opened.Close()
		t.Fatal("future schema opened")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='page_search_aliases'").Scan(&n); err != nil || n != 0 {
		t.Fatal("unsupported schema was changed", err, n)
	}
}

func TestPageArchivePermanentRemovalShowsDependencies(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	root := f.page(1, 0, "project")
	p := f.page(1, root.ID, "manual")
	f.request(f.admin, "PUT", p.api()+"/history/label", 200, map[string]any{"userId": 1, "current": p.Revision, "name": "release", "retain": true}, nil)
	archivePages(f, p, false, false, 1)
	type preview struct {
		Archived, Versions, Retained, Shares int
		Preview                              string
	}
	var plan preview
	f.request(f.admin, "GET", root.api()+"/permanent", 200, nil, &plan)
	if plan.Archived != 1 || plan.Versions != 1 || plan.Retained != 1 || plan.Shares != 0 || plan.Preview == "" {
		t.Errorf("live removal omitted dependencies: %+v", plan)
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": true}, nil)
	path := fmt.Sprintf("/api/spaces/1/trash/preview?pageId=%d&userId=", root.ID)
	f.request(f.member, "GET", path+fmt.Sprint(id), 404, nil, nil)
	var trash preview
	f.request(f.admin, "GET", path+"1", 200, nil, &trash)
	if trash.Archived != 1 || trash.Versions != 1 || trash.Retained != 1 || trash.Shares != 0 || trash.Preview == "" {
		t.Fatal(trash)
	}
	f.request(f.admin, "DELETE", root.api(), 409, nil, nil)
	f.request(f.admin, "DELETE", root.api()+"?preview="+plan.Preview, 409, nil, nil)
	f.request(f.admin, "DELETE", root.api()+"?preview="+trash.Preview, 200, nil, nil)
	f.request(f.admin, "GET", p.api(), 404, nil, nil)
}

func TestPageArchiveActiveSuggestionsAndAccess(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	p := f.page(1, 0, "prior project")
	active := f.page(1, 0, "active project")
	f.request(f.admin, "PATCH", p.api()+"/tags", 200, map[string]string{"name": "prior"}, nil)
	archivePages(f, p, false, false, 1)
	var tags []string
	f.request(f.member, "GET", active.api()+"/tags", 200, nil, &tags)
	if len(tags) != 0 {
		t.Errorf("archived tags suggested: %q", tags)
	}
	f.accessSubmit(f.member, p, "edit")
	if items := f.accessItems(f.admin, ""); len(items) != 0 {
		t.Errorf("archival generated redundant edit grant: %+v", items)
	}
	archivePages(f, p, false, true, 1)
	f.request(f.member, "GET", active.api()+"/tags", 200, nil, &tags)
	if len(tags) != 1 || tags[0] != "prior" {
		t.Fatal(tags)
	}
}

func TestPageArchiveMovedGrantAndClearTrash(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "manual")
	p := f.page(1, root.ID, "chapter")
	guest := browser(t)
	var response struct{ Share shareRecord }
	f.request(f.admin, "PUT", root.api()+"/share", 200, map[string]any{"expectedAbsent": true, "descendants": true, "action": "add", "pages": []int64{p.ID}}, &response)
	path := publicChapterPath(response.Share.Token, p.ID)
	f.request(guest, "GET", path, 200, nil, nil)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": 0}, nil)
	f.request(guest, "GET", path, 404, nil, nil)
	archivePages(f, p, false, false, 1)
	archivePages(f, p, false, true, 1)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": root.ID}, nil)
	f.request(guest, "GET", path, 404, nil, nil)

	archivePages(f, p, false, false, 1)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	trash := "/api/spaces/1/trash"
	var scope struct {
		Archived int
		Preview  string
	}
	credentials := map[string]string{"name": "知识库", "password": "admin secret"}
	f.request(f.admin, "GET", trash+"/preview?userId=1", 200, nil, &scope)
	if scope.Archived != 1 || scope.Preview == "" {
		t.Fatal(scope)
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", trash+"?preview="+scope.Preview, 409, credentials, nil)
	f.request(f.admin, "GET", trash+"/preview?userId=1", 200, nil, &scope)
	f.request(f.admin, "DELETE", trash+"?preview="+scope.Preview, 200, credentials, nil)
	f.request(f.admin, "GET", p.api(), 404, nil, nil)
}

func TestPageArchiveMovedImplicitGrant(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	root := shareTestPage(f, f.member, 1, 0, "personal")
	p := shareTestPage(f, f.member, 1, root.ID, "moved")
	leaf := shareTestPage(f, f.member, 1, p.ID, "nested")
	other := shareTestPage(f, f.member, 1, root.ID, "unaffected")
	link := testShare(f, f.member, root, true, false)
	guest := browser(t)
	for _, chapter := range []Page{p, leaf} {
		f.request(guest, "GET", publicChapterPath(link.Token, chapter.ID), 200, nil, nil)
	}
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": 0}, nil)
	archivePages(f, p, false, false, 1)
	plan := archivePages(f, p, false, true, 1)
	if plan.ImplicitShares != 1 {
		t.Errorf("missing preventive exclusion: %+v", plan)
	}
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": root.ID}, nil)
	for _, chapter := range []Page{p, leaf} {
		f.request(guest, "GET", publicChapterPath(link.Token, chapter.ID), 404, nil, nil)
	}
	f.request(guest, "GET", publicChapterPath(link.Token, other.ID), 200, nil, nil)
	var n int
	assertSharePageAudit(f, 1, id, link.ID, root.ID, p.ID, 0, "share.create", "published")
	assertSharePageAudit(f, 1, 1, link.ID, root.ID, p.ID, 0, "share.exclude", "excluded")
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='share.exclude' AND object_id=?", link.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestPageArchiveRotatedShare(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "book")
	p := f.page(1, root.ID, "moved")
	g := f.page(1, root.ID, "independent")
	var response struct{ Share shareRecord }
	f.request(f.admin, "PUT", root.api()+"/share", 200, map[string]any{"expectedAbsent": true, "descendants": true, "action": "add", "pages": []int64{p.ID, g.ID}}, &response)
	guest := browser(t)
	path := publicChapterPath(response.Share.Token, g.ID)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]int64{"parent": 0}, nil)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]int64{"parent": p.ID}, nil)
	f.request(guest, "GET", path, 200, nil, nil)
	plan := archivePages(f, p, false, false, 1)
	if len(plan.Shares) != 1 || len(plan.Shares[0].Chapters) != 1 || plan.Shares[0].Chapters[0].ID != p.ID {
		t.Errorf("trimmed an independent active chapter: %+v", plan)
	}
	f.request(guest, "GET", path, 200, nil, nil)
	archivePages(f, p, false, true, 1)
	f.request(guest, "GET", path, 200, nil, nil)
}

func TestPageArchiveSurvivingEpochGuardsOldReader(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "legacy")
	archivePages(f, p, false, false, 1)
	archivePages(f, p, false, true, 1)
	if _, err := f.app.db.Exec("INSERT OR IGNORE INTO backup_identity VALUES(1,lower(hex(randomblob(16))))"); err == nil {
		t.Fatal("legacy startup allowed while epoch mapping survives")
	}
}

func TestPageArchiveOrphanDestination(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	old := f.page(1, 0, "old")
	dest := f.page(1, 0, "destination")
	setPermissionRows(f, dest, "view")
	other := f.page(1, 0, "archived destination")
	archivePages(f, other, false, false, 1)
	p := f.page(1, old.ID, "orphan")
	leaf := f.page(1, p.ID, "child")
	archivePages(f, p, false, false, 1)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	var scope struct{ Preview string }
	f.request(f.admin, "GET", old.api()+"/permanent", 200, nil, &scope)
	f.request(f.admin, "DELETE", old.api()+"/permanent", 200, scope, nil)
	f.app.Close()
	f.start()
	var current struct{ RequiresRestoreDestination bool }
	f.request(f.admin, "GET", p.api(), 200, nil, &current)
	if !current.RequiresRestoreDestination {
		t.Errorf("trash lost missing-parent marker")
	}
	f.request(f.admin, "PATCH", p.api(), 409, map[string]bool{"deleted": false}, nil)
	f.request(f.admin, "PATCH", leaf.api(), 409, map[string]any{"deleted": false, "parent": 0}, nil)
	path := p.api() + "/restore/preview"
	f.request(f.member, "POST", path, 404, map[string]int64{"userId": member, "parent": dest.ID}, nil)
	f.request(f.admin, "POST", path, 404, map[string]int64{"userId": 1, "parent": other.ID}, nil)
	f.request(f.admin, "POST", path, 400, map[string]int64{"userId": 1}, nil)
	f.request(f.admin, "POST", path, 404, map[string]int64{"userId": 1, "parent": leaf.ID}, nil)
	type plan struct {
		Preview string
		Expires int64
		Items   []struct {
			ID       int64
			Archived bool
		}
		Permissions []struct {
			PageID, UserID int64
			Role           string
			Abilities      abilities
		}
	}
	read := func(parent int64) map[string]any {
		var out plan
		f.request(f.admin, "POST", path, 200, map[string]int64{"userId": 1, "parent": parent}, &out)
		if len(out.Items) != 2 || !out.Items[0].Archived || out.Items[1].Archived || len(out.Permissions) != 4 || out.Expires <= time.Now().Unix() || out.Preview == "" {
			t.Fatal(out)
		}
		for _, perm := range out.Permissions {
			if parent == dest.ID && perm.UserID == member && (perm.Role != "view" || perm.Abilities.Has("edit") || !perm.Abilities.Has("read")) {
				t.Fatal(perm)
			}
		}
		return map[string]any{"deleted": false, "userId": 1, "parent": parent, "preview": out.Preview, "expires": out.Expires}
	}
	stale := read(0)
	stale["parent"] = dest.ID
	f.request(f.admin, "PATCH", p.api(), 409, stale, nil)
	stale = read(dest.ID)
	setPermissionRows(f, dest, "none")
	f.request(f.admin, "PATCH", p.api(), 409, stale, nil)
	setPermissionRows(f, dest, "view")
	stale = read(dest.ID)
	stale["expires"] = time.Now().Unix() - 1
	f.request(f.admin, "PATCH", p.api(), 409, stale, nil)
	f.request(f.member, "GET", p.api(), 404, nil, nil)
	f.request(f.admin, "PATCH", p.api(), 200, read(dest.ID), nil)
	var restored Page
	f.request(f.member, "GET", p.api(), 200, nil, &restored)
	if restored.Parent != dest.ID || restored.ArchivedAt == 0 || restored.Deleted || restored.Writable {
		t.Fatal(restored)
	}
	archivePages(f, p, false, true, 1)
	restored = Page{}
	f.request(f.member, "GET", p.api(), 200, nil, &restored)
	if restored.ArchivedAt != 0 || restored.Writable || restored.Parent != dest.ID {
		t.Fatal(restored)
	}
}

func TestPageArchiveV1Upgrade(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "initial")
	archivePages(f, p, false, false, 1)
	archivePages(f, p, false, true, 1)
	if _, err := f.app.db.Exec(dropTaskSchemaForTest + `DROP TRIGGER require_archive_reader;
 DROP TABLE IF EXISTS archive_restore_locations;
 UPDATE workspace_schema SET version=1,min_reader=1;
 CREATE TRIGGER require_archive_reader BEFORE INSERT ON backup_identity WHEN EXISTS(SELECT 1 FROM page_archives)
 BEGIN SELECT raise(ABORT,'archive'); END;`); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	var version, reader int
	if err := f.app.db.QueryRow("SELECT version,min_reader FROM workspace_schema").Scan(&version, &reader); err != nil || version != 3 || reader != 3 {
		t.Fatal(err, version, reader)
	}
	if _, err := f.app.db.Exec("INSERT OR IGNORE INTO backup_identity VALUES(1,lower(hex(randomblob(16))))"); err == nil {
		t.Fatal("old seed guard still installed")
	}
}

func TestPageArchiveV1OrphanBackup(t *testing.T) {
	f := setupFixture(t)
	id := f.addAccountTestMember()
	f.allowDefaultPages(id, "edit")
	old := f.page(1, 0, "restricted")
	p := f.page(1, old.ID, "earlier trash")
	setPermissionRows(f, old, "none")
	archivePages(f, p, false, false, 1)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	var scope struct{ Preview string }
	f.request(f.admin, "GET", old.api()+"/permanent", 200, nil, &scope)
	f.request(f.admin, "DELETE", old.api()+"/permanent", 200, scope, nil)
	if _, err := f.app.db.Exec(dropTaskSchemaForTest + `DROP TRIGGER require_archive_reader; DROP TABLE archive_restore_locations;
 UPDATE workspace_schema SET version=1,min_reader=1;`); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "v1.zip")
	if err := f.app.Backup(backup); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(backup); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := RestoreBackupContext(t.Context(), backup, target, "dev"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.dir = filepath.Join(target, "data")
	f.start()
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	var session struct{ WorkspaceGeneration string }
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	header := http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}}
	request := map[string]any{"userId": 1, "parent": 0}
	f.request(f.admin, "POST", p.api()+"/restore/preview", 404, request, nil)
	var plan struct {
		Preview     string
		Expires     int64
		Permissions []struct {
			UserID int64
			Role   string
		}
	}
	f.request(f.admin, "POST", p.api()+"/restore/preview", 200, request, &plan, header)
	if len(plan.Permissions) != 2 || plan.Permissions[1].UserID != id || plan.Permissions[1].Role != "none" {
		t.Fatal(plan)
	}
	request["deleted"], request["expires"], request["preview"] = false, plan.Expires, plan.Preview
	f.request(f.admin, "PATCH", p.api(), 404, request, nil)
	var restored Page
	f.request(f.admin, "PATCH", p.api(), 200, request, &restored, header)
	if restored.Deleted || restored.Parent != 0 || restored.ArchivedAt == 0 || restored.RequiresRestoreDestination {
		t.Fatal(restored)
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE object_id=? AND action='page.archive.relocate'", p.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestPageArchiveOrphanPersonalScope(t *testing.T) {
	for _, scenario := range []string{"branch", "child", "late", "replace", "settings"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupFixture(t)
			id := f.addAccountTestMember()
			f.allowDefaultPages(id, "edit")
			old := f.page(1, 0, "old")
			page := func(parent int64, title string) Page { return shareTestPage(f, f.member, 1, parent, title) }
			p := page(old.ID, "active")
			c := page(p.ID, "archived")
			g := page(p.ID, "active child")
			d := page(0, "destination")
			s := page(d.ID, "unaffected")
			standalone := testShare(f, f.member, s, false, false)
			files := map[int64]string{}
			for _, chapter := range []Page{p, g} {
				var file map[string]string
				f.request(f.member, "POST", chapter.api()+"/files", 201, uploadBody(t, "orphan.txt", []byte(chapter.Title)), &file)
				files[chapter.ID] = file["url"]
				f.request(f.member, "PUT", chapter.api(), 200, saveInput{Title: chapter.Title, HTML: `<a href="` + file["url"] + `">file</a>`}, nil)
			}
			archivePages(f, c, false, false, 1)
			f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
			var purge struct{ Preview string }
			f.request(f.admin, "GET", old.api()+"/permanent", 200, nil, &purge)
			f.request(f.admin, "DELETE", old.api()+"/permanent", 200, purge, nil)
			guest := browser(t)
			var link shareRecord
			if scenario != "late" {
				link = testShare(f, f.member, d, true, false)
			}
			preview := func(root Page, want int) map[string]any {
				t.Helper()
				var plan struct {
					Preview        string
					Expires        int64
					ImplicitShares int
				}
				in := map[string]any{"userId": 1, "parent": d.ID}
				body := f.request(f.admin, "POST", root.api()+"/restore/preview", 200, in, &plan)
				if plan.ImplicitShares != want || link.Token != "" && strings.Contains(string(body), link.Token) {
					t.Errorf("unexpected implicit count or leaked token, count=%d, want=%d", plan.ImplicitShares, want)
				}
				in["preview"], in["expires"], in["deleted"] = plan.Preview, plan.Expires, false
				return in
			}
			if scenario == "late" || scenario == "replace" || scenario == "settings" {
				want := 1
				if scenario == "late" {
					want = 0
				}
				stale := preview(p, want)
				if scenario == "replace" {
					f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", link.ID), 200, nil, nil)
				}
				if scenario == "settings" {
					f.request(f.member, "PUT", d.api()+"/share", 200, map[string]any{"id": link.ID, "expectedExpiresAt": link.ExpiresAt, "expiresInDays": 1}, nil)
				} else {
					link = testShare(f, f.member, d, true, false)
				}
				f.request(f.admin, "PATCH", p.api(), 409, stale, nil)
				f.request(f.member, "GET", p.api(), 404, nil, nil)
			}
			check := func() {
				t.Helper()
				f.request(guest, "GET", publicChapterPath(link.Token, s.ID), 200, nil, nil)
				f.request(guest, "GET", "/api/public/"+standalone.Token, 200, nil, nil)
				for _, chapter := range []Page{p, c, g} {
					path := publicChapterPath(link.Token, chapter.ID)
					if url := files[chapter.ID]; url != "" {
						f.request(guest, "GET", path+url, 404, nil, nil)
					}
					f.request(guest, "GET", path, 404, nil, nil)
				}
			}
			check()
			batches := 1
			if scenario == "child" {
				f.request(f.admin, "PATCH", g.api(), 200, preview(g, 1), nil)
				check()
				batches++
			}
			f.request(f.admin, "PATCH", p.api(), 200, preview(p, 1), nil)
			check()
			archivePages(f, c, false, true, 1)
			check()
			for _, chapter := range []Page{p, g} {
				if got := string(f.request(f.member, "GET", files[chapter.ID], 200, nil, nil)); got != chapter.Title {
					t.Fatal(got)
				}
			}
			var n int
			if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events e JOIN audit_events r USING(request_id)
 WHERE e.action='share.exclude' AND e.object_id=? AND r.action='page.archive.relocate'`, link.ID).Scan(&n); err != nil || n != batches {
				t.Fatal(err, n, batches)
			}
		})
	}
}
