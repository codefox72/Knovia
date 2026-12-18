package knovia

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type pendingSpaceDeletion struct {
	ID          int64  `json:"id"`
	Space       int64  `json:"space_id"`
	RequestedBy int64  `json:"requested_by"`
	RequestedAt int64  `json:"requested_at"`
	Requester   string `json:"requester"`
}

func TestSpaceDeletionRequiresCurrentPolicy(t *testing.T) {
	f := setupFixture(t)
	const path = "/api/spaces/1?expectedImmediate="
	const preview = "/api/spaces/1/deletion"
	user := f.addAccountTestMember()
	f.request(f.member, "GET", preview, 404, nil, nil)
	f.allowDefaultPages(user, "view")
	var policy map[string]bool
	f.request(f.member, "GET", preview, 200, nil, &policy)
	if len(policy) != 1 || policy["immediate"] {
		t.Fatalf("unexpected trash policy: %v", policy)
	}
	credentials := map[string]string{"name": "知识库", "password": "admin secret"}
	f.request(f.admin, "DELETE", path+"true", 412, credentials, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "retention", "immediate": true}, nil)
	f.request(f.member, "GET", preview, 200, nil, &policy)
	if !policy["immediate"] {
		t.Fatal("changed policy not reflected in preview")
	}
	f.request(f.member, "DELETE", path+"true", 403, credentials, nil)
	f.request(f.admin, "DELETE", path+"false", 412, nil, nil)
	f.request(f.admin, "DELETE", path+"true", 403, map[string]string{"name": "知识库", "password": "wrong"}, nil)
	f.request(f.admin, "GET", "/api/spaces/1/settings", 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "retention", "immediate": false}, nil)
	f.request(f.admin, "DELETE", path+"false", 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 200, nil, nil)
}

func TestSpaceManagerDeletionWaitsForAdministratorDecision(t *testing.T) {
	f := setupFixture(t)
	memberID := f.addAccountTestMember()
	var space, other Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "待审核空间"}, &space)
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "保留空间"}, &other)
	page := shareTestPage(f, f.member, space.ID, 0, "待审核的页面")
	kept := f.page(other.ID, 0, "另一个空间的页面")
	f.request(f.member, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: "<p>原文</p>"}, &page)
	var file map[string]string
	f.request(f.member, "POST", page.api()+"/files", 201, uploadBody(t, "原附件.txt", []byte("保留直到确认")), &file)
	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	f.request(f.member, "POST", "/api/spaces/1/deletion", 404, nil, nil)
	f.request(browser(t), "POST", path+"/deletion", 401, nil, nil)

	var first, repeated pendingSpaceDeletion
	f.request(f.member, "POST", path+"/deletion", 202, nil, &first)
	f.request(f.member, "POST", path+"/deletion", 202, nil, &repeated)
	if first != repeated || first.ID <= 0 || first.Space != space.ID || first.RequestedBy != memberID ||
		first.RequestedAt <= 0 || first.Requester == "" {
		t.Fatalf("deletion request did not preserve the original application: first %+v, repeat %+v", first, repeated)
	}
	f.request(f.member, "PUT", page.api(), 200, saveInput{Title: page.Title, Revision: page.Revision, HTML: "<p>审核期间也可保存</p>"}, &page)
	f.request(f.member, "GET", file["url"], 200, nil, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	for _, check := range []struct {
		actor *http.Client
		url   string
	}{
		{f.admin, "/api/admin"},
		{f.member, path + "/settings"},
	} {
		var settings struct{ SpaceDeletions []pendingSpaceDeletion }
		f.request(check.actor, "GET", check.url, 200, nil, &settings)
		if len(settings.SpaceDeletions) != 1 || settings.SpaceDeletions[0] != first {
			t.Fatalf("%s returned unexpected deletion requests after restart: %+v", check.url, settings.SpaceDeletions)
		}
	}

	approval := fmt.Sprintf("%s?deletionRequest=%d", path, first.ID)
	cancel := fmt.Sprintf("%s/deletion/%d", path, first.ID)
	f.request(f.member, "DELETE", approval, 403, nil, nil)
	f.request(f.member, "DELETE", cancel, 403, nil, nil)
	f.request(f.admin, "DELETE", path+"?deletionRequest=0", 400, nil, nil)
	f.request(f.admin, "DELETE", cancel, 200, nil, nil)
	f.request(f.admin, "DELETE", approval, 409, nil, nil)
	f.request(f.member, "GET", page.api(), 200, nil, nil)
	f.request(f.member, "GET", file["url"], 200, nil, nil)

	var second pendingSpaceDeletion
	f.request(f.member, "POST", path+"/deletion", 202, nil, &second)
	if second.ID == first.ID {
		t.Fatal("reapplying reused the cancelled deletion request")
	}
	f.request(f.admin, "DELETE", approval, 409, nil, nil)
	f.request(f.admin, "DELETE", cancel, 409, nil, nil)
	approval = fmt.Sprintf("%s?deletionRequest=%d", path, second.ID)
	if _, err := f.app.db.Exec(fmt.Sprintf(`CREATE TRIGGER reject_approval BEFORE INSERT ON space_trash
		WHEN new.space_id=%d BEGIN SELECT RAISE(ABORT, 'approval rejected by test'); END`, space.ID)); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", approval, 500, nil, nil)
	f.request(f.member, "GET", page.api(), 200, nil, nil)
	f.request(f.member, "GET", file["url"], 200, nil, nil)
	f.request(f.member, "POST", path+"/deletion", 202, nil, &repeated)
	if repeated != second {
		t.Fatalf("failed deletion changed the pending application: %+v", repeated)
	}
	if _, err := f.app.db.Exec("DROP TRIGGER reject_approval"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", approval, 200, nil, nil)
	f.request(f.admin, "GET", page.api(), 404, nil, nil)
	f.request(f.admin, "GET", file["url"], 404, nil, nil)
	f.request(f.admin, "GET", kept.api(), 200, nil, nil)
	var settings struct{ SpaceDeletions []pendingSpaceDeletion }
	f.request(f.admin, "GET", "/api/admin", 200, nil, &settings)
	if len(settings.SpaceDeletions) != 0 {
		t.Fatalf("approved deletion remained in the queue: %+v", settings.SpaceDeletions)
	}
}

func TestSpaceDeletionApprovalAndCancellationAreMutuallyExclusive(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	var space Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "并发审核"}, &space)
	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	var pending pendingSpaceDeletion
	f.request(f.member, "POST", path+"/deletion", 202, nil, &pending)
	responses := make(chan int, 2)
	start := make(chan struct{})
	for _, decision := range []string{
		fmt.Sprintf("%s?deletionRequest=%d", path, pending.ID),
		fmt.Sprintf("%s/deletion/%d", path, pending.ID),
	} {
		request := httptest.NewRequest(http.MethodDelete, "http://knovia.test:8001"+decision, nil)
		for _, cookie := range f.admin.Jar.Cookies(request.URL) {
			request.AddCookie(cookie)
		}
		go func() {
			<-start
			response := httptest.NewRecorder()
			f.app.ServeHTTP(response, request)
			responses <- response.Code
		}()
	}
	close(start)
	results := map[int]int{}
	for range 2 {
		results[<-responses]++
	}
	if results[200] != 1 || results[409] != 1 {
		t.Fatalf("expected only one successful decision, got %v", results)
	}
}

func TestDeleteSpaceRequiresWorkspaceAdmin(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("editor@example.test", "编辑", "editor secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "editor@example.test", "password": "editor secret"}, nil)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "私有空间"}, &space)
	f.addSpaceMember(space.ID, 2)
	page := f.page(space.ID, 0, "有编辑权限的页面")
	f.request(f.admin, "PUT", page.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{User: 2, Role: "edit"}}}, nil)
	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	f.request(browser(t), "DELETE", path, 401, nil, nil)
	f.request(f.member, "DELETE", path, 403, nil, nil)
	f.request(f.member, "GET", page.api(), 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/spaces/invalid", 404, nil, nil)
}

func TestDeleteSpaceRemovesPagesAndTheirData(t *testing.T) {
	f := setupFixture(t)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "待删除空间", Sharing: true}, &space)
	root := f.page(space.ID, 0, "共享页面")
	child := f.page(space.ID, root.ID, "子页面")
	trash := f.page(space.ID, child.ID, "回收站页面")
	kept := f.page(1, 0, "其他空间的页面")

	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: "<p>第一版</p>"}, &child)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, Revision: child.Revision, HTML: "<p>第二版</p>"}, &child)
	var history []Version
	f.request(f.admin, "GET", child.api()+"/history", 200, nil, &history)
	if len(history) != 1 {
		t.Fatalf("got %d history entries, want 1", len(history))
	}
	f.request(f.admin, "POST", child.api()+"/comments", 200, map[string]string{"body": "评论"}, nil)
	f.request(f.admin, "POST", child.api()+"/favorite", 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "查看组"}, nil)
	var goneFile, keptFile map[string]string
	f.request(f.admin, "POST", trash.api()+"/files", 201, uploadBody(t, "gone.txt", []byte("gone")), &goneFile)
	f.request(f.admin, "POST", kept.api()+"/files", 201, uploadBody(t, "kept.txt", []byte("kept")), &keptFile)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, &root)
	f.request(f.admin, "PATCH", trash.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(browser(t), "GET", "/api/public/"+root.ShareID, 200, nil, nil)

	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	f.request(f.admin, "DELETE", path, 200, nil, nil)
	f.request(f.admin, "DELETE", path, 404, nil, nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/admin/space-trash/%d", space.ID), 200, map[string]string{"name": space.Name, "password": "admin secret"}, nil)
	f.request(browser(t), "GET", "/api/public/"+root.ShareID, 404, nil, nil)
	for _, page := range []Page{root, child, trash} {
		f.request(f.admin, "GET", page.api(), 404, nil, nil)
		if _, err := os.Stat(filepath.Join(f.dir, "documents", fmt.Sprint(page.ID))); !os.IsNotExist(err) {
			t.Errorf("deleted page %d still has document files: %v", page.ID, err)
		}
	}
	f.request(f.admin, "GET", goneFile["url"], 404, nil, nil)
	if _, err := os.Stat(filepath.Join(f.dir, "uploads", goneFile["id"])); !os.IsNotExist(err) {
		t.Errorf("deleted page still has an unreferenced upload: %v", err)
	}
	f.request(f.admin, "GET", kept.api(), 200, nil, nil)
	f.request(f.admin, "GET", keptFile["url"], 200, nil, nil)
	var spaces []Space
	f.request(f.admin, "GET", "/api/spaces", 200, nil, &spaces)
	if len(spaces) != 1 || spaces[0].ID != 1 {
		t.Errorf("remaining spaces = %+v, want only the original space", spaces)
	}
	for _, table := range []string{"history", "history_documents", "comments", "page_favorites", "page_user_grants", "page_group_grants"} {
		var count int
		if err := f.app.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s rows after deletion = %d, error = %v", table, count, err)
		}
	}
}

func TestDeleteSpaceDoesNotReuseIDsAfterRestart(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/admin/space-trash/1", 200, map[string]string{"name": "知识库", "password": "admin secret"}, nil)
	var spaces []Space
	f.request(f.admin, "GET", "/api/spaces", 200, nil, &spaces)
	if len(spaces) != 0 {
		t.Fatalf("remaining spaces = %+v, want empty workspace", spaces)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var replacement Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "新空间"}, &replacement)
	if replacement.ID <= 1 {
		t.Fatalf("replacement space reused deleted ID: %d", replacement.ID)
	}
	f.request(f.admin, "DELETE", "/api/spaces/1", 404, nil, nil)
}

func TestDeleteSpaceRetainsAttachmentsReferencedBySurvivingDocuments(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("reader@example.test", "成员", "reader secret")
	f.allowDefaultPages(2, "view")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "reader@example.test", "password": "reader secret"}, nil)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "私有空间"}, &space)
	owner := f.page(space.ID, 0, "附件所有者")
	purged := f.page(space.ID, 0, "先前清空的附件所有者")
	kept := f.page(1, 0, "保留的文档")
	var current, historical map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "current.txt", []byte("current bytes")), &current)
	f.request(f.admin, "POST", purged.api()+"/files", 201, uploadBody(t, "historical.txt", []byte("historical bytes")), &historical)
	f.request(f.admin, "PUT", kept.api(), 200, saveInput{Title: kept.Title, HTML: `<p><a href="` + historical["url"] + `">历史引用</a></p>`}, &kept)
	f.request(f.admin, "PUT", kept.api(), 200, saveInput{Title: kept.Title, Revision: kept.Revision, HTML: `<p><a href="` + current["url"] + `">当前引用</a></p>`}, &kept)
	f.request(f.admin, "PATCH", purged.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", purged.api(), 200, nil, nil)
	f.request(f.member, "GET", kept.api(), 200, nil, nil)

	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d", space.ID), 200, nil, nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/admin/space-trash/%d", space.ID), 200, map[string]string{"name": space.Name, "password": "admin secret"}, nil)
	for _, file := range []struct{ url, contents string }{
		{current["url"], "current bytes"},
		{historical["url"], "historical bytes"},
	} {
		f.request(f.admin, "GET", file.url, 404, nil, nil)
		if body, err := os.ReadFile(filepath.Join(f.dir, "uploads", filepath.Base(file.url))); err != nil || string(body) != file.contents {
			t.Fatal("referenced file was discarded", err)
		}
		f.request(f.member, "GET", file.url, 404, nil, nil)
	}

	f.request(f.admin, "PATCH", kept.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", kept.api(), 200, nil, nil)
	for _, file := range []map[string]string{current, historical} {
		f.request(f.admin, "GET", file["url"], 404, nil, nil)
		if _, err := os.Stat(filepath.Join(f.dir, "uploads", file["id"])); !os.IsNotExist(err) {
			t.Errorf("last reference was purged but upload %s remains: %v", file["id"], err)
		}
	}
}

func TestDeleteSpaceRollsBackBeforeRemovingFiles(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "删除失败后保留")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "kept.txt", []byte("kept")), &file)
	if _, err := f.app.db.Exec(`CREATE TRIGGER reject_space_delete BEFORE DELETE ON spaces
		BEGIN SELECT RAISE(ABORT, 'test rejection'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/admin/space-trash/1", 500, map[string]string{"name": "知识库", "password": "admin secret"}, nil)
	f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 200, nil, nil)
	f.request(f.admin, "GET", page.api(), 200, nil, nil)
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
	if _, err := f.app.db.Exec("DROP TRIGGER reject_space_delete"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/admin/space-trash/1", 200, map[string]string{"name": "知识库", "password": "admin secret"}, nil)
}

func TestDeleteSpaceRetriesFileCleanupAfterRestart(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "将在重启后清理附件")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "upload.txt", []byte("contents")), &file)
	upload := filepath.Join(f.dir, "uploads", file["id"])
	if err := os.Rename(upload, upload+".test-backup"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(upload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(upload, "block-removal"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", "/api/spaces/1", 200, nil, nil)
	f.request(f.admin, "DELETE", "/api/admin/space-trash/1", 200, map[string]string{"name": "知识库", "password": "admin secret"}, nil)
	f.request(f.admin, "GET", file["url"], 404, nil, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(upload); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(upload+".test-backup", upload); err != nil {
		t.Fatal(err)
	}
	f.start()
	if _, err := os.Stat(upload); !os.IsNotExist(err) {
		t.Errorf("attachment remains after cleanup retry: %v", err)
	}
}

func TestOrdinaryMemberCanRequestButOnlyAdminConfirmsSpaceTrash(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	page := f.page(1, 0, "申请期间可访问")
	f.request(f.member, "POST", "/api/spaces/1/deletion", 404, nil, nil)
	f.allowDefaultPages(member, "view")
	f.request(f.member, "GET", "/api/spaces/1/settings", 404, nil, nil)
	var pending pendingSpaceDeletion
	f.request(f.member, "POST", "/api/spaces/1/deletion", 202, nil, &pending)
	if pending.RequestedBy != member || pending.ID == 0 {
		t.Fatalf("request=%+v", pending)
	}
	approve := fmt.Sprintf("/api/spaces/1?deletionRequest=%d", pending.ID)
	f.request(f.member, "DELETE", approve, 403, nil, nil)
	f.request(f.member, "GET", page.api(), 200, nil, nil)
	f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 404, nil, nil)
	if _, err := f.app.db.Exec("UPDATE space_deletion_requests SET requested_at=1"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "DELETE", approve, 200, nil, nil)
	f.request(f.member, "GET", page.api(), 404, nil, nil)
	f.request(f.member, "POST", "/api/spaces/1/deletion", 404, nil, nil)
	var remains int64
	if err := f.app.db.QueryRow("SELECT expires_at-unixepoch() FROM space_trash WHERE space_id=1").Scan(&remains); err != nil || remains < 30*86400-5 {
		t.Fatalf("approval must start retention: %d %v", remains, err)
	}
	f.request(f.admin, "POST", "/api/admin/space-trash/1/restore", 200, nil, nil)
	f.request(f.member, "GET", page.api(), 200, nil, nil)
	f.request(f.admin, "DELETE", approve, 409, nil, nil)
}
