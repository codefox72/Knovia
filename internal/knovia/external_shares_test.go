package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func publicChapterPath(token string, id int64) string {
	return fmt.Sprintf("/api/public/%s/%d", token, id)
}

func testShare(f *fixture, client *http.Client, page Page, descendants, indexable bool) shareRecord {
	f.t.Helper()
	var result struct{ Share shareRecord }
	f.request(client, "PUT", page.api()+"/share", 200, map[string]bool{"descendants": descendants, "indexable": indexable}, &result)
	if result.Share.Token == "" || result.Share.ID == 0 {
		f.t.Fatalf("invalid share: %+v", result)
	}
	return result.Share
}

func selectShareChapters(f *fixture, client *http.Client, shareID int64, pages ...int64) {
	f.t.Helper()
	f.request(client, "POST", fmt.Sprintf("/api/shares/%d/candidates", shareID), 200, map[string]any{"action": "add", "pages": pages}, nil)
}

func shareTestPage(f *fixture, author *http.Client, space, parent int64, title string) Page {
	f.t.Helper()
	var page Page
	f.request(author, "POST", "/api/pages", 201, Page{Space: space, Parent: parent, Title: title}, &page)
	return page
}

func TestPageShareStatusFollowsAnyPublicLink(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := shareTestPage(f, f.member, 1, 0, "手册")
	own := shareTestPage(f, f.member, 1, root.ID, "附录")
	foreign := shareTestPage(f, f.admin, 1, root.ID, "反馈")
	check := func(page Page, shared bool) {
		t.Helper()
		var reply map[string]bool
		f.request(f.admin, "GET", page.api()+"/share-status", 200, nil, &reply)
		if value, ok := reply["shared"]; len(reply) != 1 || !ok || value != shared {
			t.Fatalf("share status for %s: got %v, want %v", page.Title, reply, shared)
		}
	}
	check(root, false)
	main := testShare(f, f.member, root, true, false)
	check(root, true)
	check(own, true)
	check(foreign, false)
	second := testShare(f, f.member, own, false, false)
	revoke := func(share shareRecord) {
		f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", share.ID), 200, nil, nil)
	}
	revoke(second)
	check(own, true)
	setPermissionRows(f, root, "none")
	check(own, false)
	check(root, false)
	f.request(f.member, "GET", own.api()+"/share-status", 404, nil, nil)
	f.request(browser(t), "GET", root.api()+"/share-status", 401, nil, nil)
	f.request(f.member, "GET", own.api()+"/share-status?details=1", 404, nil, nil)
	f.request(browser(t), "GET", root.api()+"/share-status?details=1", 401, nil, nil)
	setPermissionRows(f, root, "edit")
	check(own, true)
	revoke(main)
	check(root, false)
	check(own, false)
}

func TestPageShareSourcesMatchActiveScopeAndHideForeignLinks(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	book := shareTestPage(f, owner.client, space.ID, 0, "产品手册")
	part := shareTestPage(f, owner.client, space.ID, book.ID, "入门")
	leaf := shareTestPage(f, owner.client, space.ID, part.ID, "安装")
	memberBook := testShare(f, owner.client, book, true, false)
	managerBook := testShare(f, f.admin, book, true, false)
	managerPart := testShare(f, f.admin, part, true, false)
	selectShareChapters(f, f.admin, managerPart.ID, leaf.ID)
	check := func(user *http.Client, want ...ancestorShare) {
		t.Helper()
		var result pageShareSources
		f.request(user, "GET", leaf.api()+"/share", 200, nil, &result)
		if !slices.Equal(result.AncestorShares, want) {
			t.Fatalf("unexpected coverage: got %+v, want %+v", result.AncestorShares, want)
		}
	}
	check(f.admin, ancestorShare{part.Title, managerPart.Token}, ancestorShare{Title: book.Title})
	selectShareChapters(f, f.admin, managerBook.ID, part.ID, leaf.ID)
	check(f.admin, ancestorShare{part.Title, managerPart.Token}, ancestorShare{book.Title, managerBook.Token})
	check(owner.client, ancestorShare{Title: part.Title}, ancestorShare{book.Title, memberBook.Token})
	check(reader.client, ancestorShare{Title: part.Title}, ancestorShare{Title: book.Title})
	list := f.request(f.admin, "GET", fmt.Sprintf("/api/spaces/%d/shares", space.ID), 200, nil, nil)
	if strings.Contains(string(list), memberBook.Token) || !strings.Contains(string(list), managerBook.Token) {
		t.Fatal("manager listing disclosed a foreign link or omitted the manager's own link")
	}
	rootLink := testShare(f, f.admin, leaf, false, false)
	checkDetail := func(client *http.Client, restricted bool, trail ...shareSourceStep) {
		t.Helper()
		var detail struct {
			Shared  bool
			Sources shareSourceTrail
		}
		raw := f.request(client, "GET", leaf.api()+"/share-status?details=1", 200, nil, &detail)
		for _, link := range []shareRecord{memberBook, managerBook, managerPart, rootLink} {
			if strings.Contains(string(raw), link.Token) {
				t.Fatal("share source disclosed a public link")
			}
		}
		if !detail.Shared || detail.Sources.Restricted != restricted || !slices.Equal(detail.Sources.Trail, trail) {
			t.Fatalf("unexpected source path: %s", raw)
		}
	}
	checkDetail(reader.client, false, shareSourceStep{book.Title, true}, shareSourceStep{part.Title, true}, shareSourceStep{leaf.Title, true})
	checkDetail(f.admin, false, shareSourceStep{book.Title, true}, shareSourceStep{part.Title, true}, shareSourceStep{leaf.Title, true})
	var other pageShareSources
	body := f.request(owner.client, "GET", leaf.api()+"/share", 200, nil, &other)
	if !other.OtherDirectShare || strings.Contains(string(body), rootLink.Token) {
		t.Fatal("another independent link should be reported without its address")
	}
	// Only the child is readable. Group both private ancestors in one anonymous notice.
	setPermissionRows(f, leaf, "view")
	setPermissionRows(f, part, "none")
	checkDetail(reader.client, true, shareSourceStep{book.Title, true}, shareSourceStep{}, shareSourceStep{leaf.Title, true})
	setPermissionRows(f, book, "none")
	check(reader.client, ancestorShare{})
	checkDetail(reader.client, true, shareSourceStep{leaf.Title, true})
	f.request(f.admin, "PUT", part.api()+"/share", 200, map[string]bool{"descendants": false}, nil)
	f.request(f.admin, "PUT", book.api()+"/share", 200, map[string]bool{"descendants": false}, nil)
	check(reader.client)
	checkDetail(reader.client, false, shareSourceStep{leaf.Title, true})
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(managerBook.Token, leaf.ID), 404, nil, nil)
	f.request(guest, "GET", "/api/public/"+rootLink.Token, 200, nil, nil)
}

func TestAttributedSharesAndManagerVisibility(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	page := shareTestPage(f, f.member, 1, 0, "成员的正式页面")
	child := shareTestPage(f, f.member, 1, page.ID, "成员章节")
	adminPage := f.page(1, 0, "管理员的正式页面")
	admin := testShare(f, f.admin, adminPage, true, true)
	member := testShare(f, f.member, page, false, false)
	again := testShare(f, f.member, page, true, false)
	if again.ID != member.ID || again.Token != member.Token || !again.Descendants {
		t.Fatal("update created another link")
	}
	var settings struct {
		Share    *shareRecord
		CanShare bool
	}
	f.request(f.member, "GET", page.api()+"/share", 200, nil, &settings)
	if !settings.CanShare || settings.Share == nil || settings.Share.Token != member.Token {
		t.Fatalf("incorrect author settings: %+v", settings)
	}
	f.request(f.member, "GET", adminPage.api()+"/share", 200, nil, &settings)
	if settings.CanShare || settings.Share != nil {
		t.Fatal("ordinary editor can share another author's page")
	}
	f.request(f.member, "PUT", adminPage.api()+"/share", 403, map[string]bool{}, nil)
	f.request(f.member, "PATCH", adminPage.api(), 403, map[string]bool{"public": true}, nil)
	f.request(f.admin, "GET", page.api()+"/share", 200, nil, &settings)
	if !settings.CanShare || settings.Share != nil {
		t.Fatal("manager should create a separate link")
	}
	for _, viewer := range []struct {
		client *http.Client
		page   Page
		token  string
	}{{f.member, adminPage, admin.Token}, {f.admin, page, member.Token}} {
		if data := f.request(viewer.client, "GET", viewer.page.api(), 200, nil, nil); strings.Contains(string(data), viewer.token) {
			t.Fatal("page exposed another sharer's token")
		}
	}
	var list struct{ Shares []shareRecord }
	f.request(f.member, "GET", "/api/spaces/1/shares", 200, nil, &list)
	if len(list.Shares) != 1 || list.Shares[0].CreatorID != user {
		t.Fatalf("incorrect member listing: %+v", list)
	}
	f.request(f.admin, "GET", "/api/spaces/1/shares", 200, nil, &list)
	if len(list.Shares) != 2 {
		t.Fatalf("incorrect administrator listing: %+v", list)
	}
	guest := browser(t)
	if _, err := f.app.db.Exec("UPDATE users SET name=? WHERE id=?", "新姓名", user); err != nil {
		t.Fatal(err)
	}
	if b := f.request(guest, "GET", publicChapterPath(member.Token, child.ID), 200, nil, nil); !strings.Contains(string(b), "新姓名") {
		t.Fatal("share did not follow name change")
	}
	f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", admin.ID), 404, nil, nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", member.ID), 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(member.Token, child.ID), 404, nil, nil)
	f.request(guest, "GET", "/api/public/"+admin.Token, 200, nil, nil)
	fresh := testShare(f, f.member, page, false, false)
	if fresh.Token == member.Token || fresh.ID == member.ID {
		t.Fatal("revoked link came back")
	}
	f.request(guest, "GET", publicChapterPath(fresh.Token, child.ID), 404, nil, nil)
}

func TestShareSuspendsAndCanBeCancelledWithoutRootAccess(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	page := shareTestPage(f, f.member, 1, 0, "成员页面")
	member := testShare(f, f.member, page, true, false)
	guest := browser(t)
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "space", "name": "知识库", "defaultRole": "none"}, nil)
	f.request(guest, "GET", "/api/public/"+member.Token, 404, nil, nil)
	var rows struct{ Shares []shareRecord }
	b := f.request(f.member, "GET", "/api/spaces/1/shares", 200, nil, &rows)
	if strings.Contains(string(b), member.Token) || strings.Contains(string(b), page.Title) || len(rows.Shares) != 1 || !rows.Shares[0].Paused || rows.Shares[0].PageID != 0 {
		t.Fatalf("inaccessible page leaked: %s", b)
	}
	f.allowDefaultPages(user, "edit")
	f.request(guest, "GET", "/api/public/"+member.Token, 200, nil, nil)
	if _, err := f.app.db.Exec("INSERT INTO suspended_users VALUES(?)", user); err != nil {
		t.Fatal(err)
	}
	f.request(guest, "GET", "/api/public/"+member.Token, 404, nil, nil)
	if _, err := f.app.db.Exec("DELETE FROM suspended_users WHERE user_id=?", user); err != nil {
		t.Fatal(err)
	}
	f.request(guest, "GET", "/api/public/"+member.Token, 200, nil, nil)
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "space", "name": "知识库", "defaultRole": "none"}, nil)
	f.request(f.member, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", member.ID), 200, nil, nil)
	f.allowDefaultPages(user, "edit")
	f.request(guest, "GET", "/api/public/"+member.Token, 404, nil, nil)
}

func TestShareResourcesFollowBothTheSourceAndThePublishedReference(t *testing.T) {
	f := setupFixture(t)
	writer := f.addAccountTestMember()
	f.allowDefaultPages(writer, "edit")
	root := f.page(1, 0, "手册")
	child := shareTestPage(f, f.member, 1, root.ID, "第一章")
	grand := f.page(1, child.ID, "根作者创建的孙页")
	other := f.page(1, 0, "其他手册的私有标题")
	id := "aaaa0000-bbbb-cccc-dddd-eeeeabcd1234"
	source := func(text string) string {
		return fmt.Sprintf(`<div data-kind="sync-source" data-source="{&quot;id&quot;:&quot;%s&quot;,&quot;text&quot;:&quot;%s&quot;}">%s</div>`, id, text, text)
	}
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: source("嵌入正文")}, nil)
	f.request(f.admin, "PUT", other.api(), 200, saveInput{Title: other.Title, HTML: source("未分享的同步内容")}, nil)
	upload := func(page Page, name string) map[string]string {
		var file map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, name, []byte("file contents")), &file)
		return file
	}
	used := upload(child, "参考.pdf")
	secret := upload(other, "私有说明.pdf")
	unused := upload(child, "未引用.pdf")
	rendered := fmt.Sprintf(`<p><a href="/?page=%d#section">作者章节标签</a><a href="/?page=%d">作者原始文字</a><a href="https://example.test/article">外站</a></p>
		<p><span data-page-ref="%d"></span><span data-page-ref="%d"></span></p>
		<div data-kind="sync" data-source="%d/%s"></div><div data-kind="sync" data-source="%d/%s"></div>
		<a href="%s">下载参考附件</a><img src="%s" alt="本章图片"><a href="%s">秘密文件名</a>
		<div data-kind="drawio" data-source="{&quot;file&quot;:&quot;%s&quot;,&quot;preview&quot;:&quot;%s&quot;}"></div>`,
		child.ID, other.ID, child.ID, other.ID, child.ID, id, other.ID, id, used["url"], used["url"], secret["url"], secret["url"], used["url"])
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: rendered, State: "c3RhdGU=", Body: "仅保存到编辑索引"}, &root)
	item := testShare(f, f.admin, root, true, false)
	guest := browser(t)
	public := publicChapterPath(item.Token, root.ID)
	var data struct{ Page publicDocument }
	checkHidden := func() {
		t.Helper()
		b := f.request(guest, "GET", public, 200, nil, nil)
		for _, deny := range []string{child.Title, grand.Title, used["id"], "嵌入正文"} {
			if strings.Contains(string(b), deny) {
				t.Fatalf("hidden branch leaked %q: %s", deny, b)
			}
		}
		f.request(guest, "GET", public+used["url"], 404, nil, nil)
		f.request(guest, "GET", publicChapterPath(item.Token, grand.ID), 404, nil, nil)
	}
	checkHidden()
	// A stale consent attributed to a different creator cannot open this branch.
	if _, err := f.app.db.Exec("INSERT INTO share_page_consents VALUES(?,?,?,'approved')", item.ID, child.ID, item.CreatorID); err != nil {
		t.Fatal(err)
	}
	checkHidden()
	if _, err := f.app.db.Exec("UPDATE share_page_consents SET author_id=? WHERE share_id=? AND page_id=?", writer, item.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	selectShareChapters(f, f.admin, item.ID, grand.ID)
	f.request(guest, "GET", publicChapterPath(item.Token, grand.ID), 200, nil, nil)
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	checkHidden()
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]string{"defaultRole": "inherit"}, nil)
	b := f.request(guest, "GET", public, 200, nil, &data)
	for _, want := range []string{"作者章节标签", "作者原始文字", "嵌入正文", child.Title, "https://example.test/article", "页面不可访问", omittedShareContent, public + used["url"] + "?download=1", fmt.Sprintf("/share/%s/%d#section", item.Token, child.ID)} {
		if !strings.Contains(data.Page.HTML, want) {
			t.Errorf("missing %q in %s", want, data.Page.HTML)
		}
	}
	for _, deny := range []string{other.Title, "未分享的同步内容", "秘密文件名", secret["id"], id, "data-page-ref", "c3RhdGU=", "仅保存到编辑索引"} {
		if strings.Contains(string(b), deny) {
			t.Errorf("public response contains %q: %s", deny, b)
		}
	}
	f.request(guest, "GET", public+used["url"], 200, nil, nil)
	f.request(guest, "GET", public+secret["url"], 404, nil, nil)
	f.request(guest, "GET", public+unused["url"], 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(item.Token, child.ID)+used["url"], 404, nil, nil)
	f.request(guest, "GET", used["url"], 401, nil, nil)
	f.request(guest, "GET", fmt.Sprintf("/api/blocks/%d/%s", child.ID, id), 401, nil, nil)
	// Moving just the origin out of the tree immediately removes both
	// embeddings, even while the referring page's HTML stays the same.
	f.request(f.admin, "PATCH", child.api(), 200, map[string]int{"parent": 0}, nil)
	f.request(guest, "GET", public+used["url"], 404, nil, nil)
	f.request(guest, "GET", public, 200, nil, &data)
	if strings.Contains(data.Page.HTML, used["id"]) || strings.Contains(data.Page.HTML, "嵌入正文") {
		t.Fatalf("stale shared resources: %s", data.Page.HTML)
	}
	f.request(f.admin, "PATCH", child.api(), 200, map[string]int64{"parent": root.ID}, nil)
	f.request(guest, "GET", public+used["url"], 200, nil, nil)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: "<p>已更新</p>", Revision: root.Revision}, nil)
	f.request(guest, "GET", public+used["url"], 404, nil, nil)
}

func TestShareTreeAndImpactTrackLinksAcrossMovesAndRestrictions(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	a := shareTestPage(f, f.member, 1, 0, "A")
	b := shareTestPage(f, f.member, 1, 0, "B")
	c := shareTestPage(f, f.member, 1, a.ID, "移动章节")
	from := testShare(f, f.member, a, true, false)
	to := testShare(f, f.member, b, true, false)
	individual := testShare(f, f.member, c, false, false)
	grand := shareTestPage(f, f.member, 1, c.ID, "新增孙章节")
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(from.Token, grand.ID), 200, nil, nil)
	var preview permissionImpact
	f.request(f.admin, "POST", c.api()+"/move/preview", 200, map[string]int64{"parent": b.ID}, &preview)
	if preview.shareImpact != (shareImpact{RemovedLinks: 1, AddedLinks: 1}) {
		t.Fatalf("incorrect move preview: %+v", preview)
	}
	// Both linked manuals can gain unrelated chapters while this move is
	// awaiting confirmation. The moved branch's impact stays the same.
	shareTestPage(f, f.member, 1, a.ID, "源目录的另一章")
	shareTestPage(f, f.member, 1, b.ID, "目标目录的另一章")
	f.request(f.admin, "PATCH", c.api(), 200, map[string]any{"parent": b.ID, "preview": preview.Preview}, nil)
	f.request(guest, "GET", publicChapterPath(from.Token, c.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(individual.Token, c.ID), 200, nil, nil)
	preview = permissionImpact{}
	f.request(f.admin, "POST", c.api()+"/permissions/preview", 200, map[string]string{"defaultRole": "none"}, &preview)
	if preview.shareImpact != (shareImpact{RemovedLinks: 1, PausedLinks: 1}) {
		t.Fatalf("incorrect restriction preview: %+v", preview)
	}
	f.request(f.admin, "PUT", c.api()+"/permissions", 200, map[string]string{"defaultRole": "none", "preview": preview.Preview}, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, b.ID), 200, nil, nil)
	preview = permissionImpact{}
	f.request(f.admin, "POST", c.api()+"/permissions/preview", 200, map[string]string{"defaultRole": "inherit"}, &preview)
	if preview.shareImpact != (shareImpact{ResumedLinks: 1, AddedLinks: 1}) {
		t.Fatalf("incorrect restored access preview: %+v", preview)
	}
	f.request(f.admin, "PUT", c.api()+"/permissions", 200, map[string]string{"defaultRole": "inherit", "preview": preview.Preview}, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(individual.Token, c.ID), 200, nil, nil)
	preview = permissionImpact{}
	f.request(f.admin, "POST", "/api/spaces/1/settings/preview", 200, map[string]string{"defaultRole": "view"}, &preview)
	if preview.shareImpact != (shareImpact{}) {
		t.Fatalf("incorrect pause preview: %+v", preview)
	}
	person := testShare(f, f.member, c, true, false)
	f.request(f.admin, "PATCH", c.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 404, nil, nil)
	f.request(f.admin, "PATCH", c.api(), 200, map[string]bool{"deleted": false}, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(person.Token, c.ID), 404, nil, nil)
	// Crossing a space boundary also revokes independent links permanently.
	person = testShare(f, f.member, c, true, false)
	var outside Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "另一空间"}, &outside)
	f.request(f.admin, "PATCH", c.api(), 200, map[string]int64{"space": outside.ID}, nil)
	f.request(f.admin, "PATCH", c.api(), 200, map[string]int64{"space": 1, "parent": b.ID}, nil)
	f.request(guest, "GET", publicChapterPath(person.Token, c.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(to.Token, grand.ID), 200, nil, nil)
}

func TestLegacyShareMigrationRetiresEveryOldTokenAndKeepsNewTokens(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "升级前的根页面")
	child := f.page(1, root.ID, "升级前的子页面")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "existing.pdf", []byte("original bytes")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<p><a href="` + file["url"] + `">旧附件</a></p>`}, nil)
	_, err := f.app.db.Exec(`DROP TABLE share_invite_alerts; DROP TABLE share_page_consents; DROP TABLE external_shares;
		CREATE TABLE shares(page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,token TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(24)))));
		CREATE TRIGGER page_share AFTER INSERT ON pages BEGIN INSERT INTO shares(page_id) VALUES(new.id); END;
		INSERT INTO shares(page_id) SELECT id FROM pages;
		UPDATE pages SET public=1,descendants=1,indexable=1`)
	if err != nil {
		t.Fatal(err)
	}
	var rootOld, childOld string
	if err := f.app.db.QueryRow("SELECT token FROM shares WHERE page_id=?", root.ID).Scan(&rootOld); err != nil {
		t.Fatal(err)
	}
	if err := f.app.db.QueryRow("SELECT token FROM shares WHERE page_id=?", child.ID).Scan(&childOld); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	guest := browser(t)
	checkOld := func() {
		t.Helper()
		for _, key := range []string{rootOld, childOld} {
			if body := f.request(guest, "GET", "/api/public/"+key, 404, nil, nil); !strings.Contains(string(body), shareUnavailable) {
				t.Fatalf("unexpected error: %s", body)
			}
		}
	}
	checkOld()
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE public OR descendants OR indexable").Scan(&count); err != nil || count != 0 {
		t.Fatalf("old public flags: %d %v", count, err)
	}
	item := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, item.ID, child.ID)
	checkOld()
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	checkOld()
	if data := f.request(guest, "GET", publicChapterPath(item.Token, child.ID)+file["url"], 200, nil, nil); string(data) != "original bytes" {
		t.Fatal("existing attachment did not survive")
	}
	if data := f.request(f.admin, "GET", child.api(), 200, nil, nil); !strings.Contains(string(data), "旧附件") {
		t.Fatal("existing document did not survive")
	}
	f.page(1, root.ID, "升级后的新页面")
	if err := f.app.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('page_share','shares')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy sharing objects: %d %v", count, err)
	}
}

func TestAttributedShareMigrationKeepsOnlyAuthorRootsAndRequiresNewDescendantOptIn(t *testing.T) {
	f := setupFixture(t)
	other := f.addAccountTestMember()
	root := f.page(1, 0, "作者根页")
	child := f.page(1, root.ID, "升级前未公开的受限章节")
	unknown := f.page(1, 0, "缺少作者记录的页面")
	f.request(f.admin, "PUT", child.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	author := testShare(f, f.admin, root, true, true)
	if _, err := f.app.db.Exec(`DROP TABLE share_invite_alerts; DROP TABLE share_page_consents;`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("DELETE FROM page_creation WHERE page_id=?", unknown.ID); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		page, user int64
		token      string
	}{{root.ID, other, "old_editor_token"}, {unknown.ID, 1, "old_unknown_token"}} {
		if _, err := f.app.db.Exec("INSERT INTO external_shares(page_id,user_id,space_id,token,descendants) VALUES(?,?,1,?,1)", row.page, row.user, row.token); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	guest := browser(t)
	f.request(guest, "GET", "/api/public/old_editor_token", 404, nil, nil)
	f.request(guest, "GET", "/api/public/old_unknown_token", 404, nil, nil)
	f.request(f.admin, "PUT", unknown.api()+"/share", 200, map[string]bool{}, nil)
	var settings struct {
		Share    shareRecord
		CanShare bool
	}
	f.request(f.admin, "GET", root.api()+"/share", 200, nil, &settings)
	if !settings.CanShare || settings.Share.ID != author.ID || settings.Share.Token != author.Token || settings.Share.Descendants || settings.Share.Indexable {
		t.Fatalf("migration changed root identity, indexing, or subtree opt-in: %+v", settings)
	}
	f.request(guest, "GET", "/api/public/"+author.Token, 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(author.Token, child.ID), 404, nil, nil)
	reopened := testShare(f, f.admin, root, true, true)
	selectShareChapters(f, f.admin, reopened.ID, child.ID)
	if _, err := f.app.db.Exec("DROP INDEX share_invite_alerts_recipient"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(guest, "GET", publicChapterPath(author.Token, child.ID), 200, nil, nil)
	var indexed bool
	if err := f.app.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='index' AND name='share_invite_alerts_recipient')").Scan(&indexed); err != nil || !indexed {
		t.Fatalf("missing recipient index on previously upgraded database: %v", err)
	}
}

func TestReadOnlyAuthorSharesRestrictedRootWithoutDisclosingAncestor(t *testing.T) {
	f := setupFixture(t)
	author := f.addAccountTestMember()
	f.allowDefaultPages(author, "edit")
	ancestor := f.page(1, 0, "隐藏父目录标题")
	root := shareTestPage(f, f.member, 1, ancestor.ID, "正式子页面")
	child := shareTestPage(f, f.member, 1, root.ID, "继承只读的章节")
	var upload map[string]string
	f.request(f.admin, "POST", ancestor.api()+"/files", 201, uploadBody(t, "隐藏父目录附件.pdf", []byte("private")), &upload)
	doc := fmt.Sprintf(`<span data-page-ref="%d"></span><a href="%s">隐藏父目录附件.pdf</a>`, ancestor.ID, upload["url"])
	f.request(f.member, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: doc}, &root)
	f.request(f.admin, "PUT", ancestor.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]string{"defaultRole": "view"}, nil)
	f.request(f.member, "GET", ancestor.api(), 404, nil, nil)
	// A read-only author can use either share API. Injecting a metadata field
	// must require edit access and roll the entire request back.
	for _, patch := range []map[string]any{
		{"public": true, "title": "改名"}, {"public": true, "tags": "changed"}, {"public": true, "sort": 7}, {"public": true, "deleted": true},
	} {
		f.request(f.member, "PATCH", root.api(), 404, patch, nil)
	}
	var current Page
	f.request(f.member, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, &current)
	if current.Writable || !current.Restricted || !current.Public || !current.Descendants || current.ShareID == "" || current.Parent != 0 || current.Title != root.Title {
		t.Fatalf("incorrect read-only share fields: %+v", current)
	}
	item := testShare(f, f.member, root, true, false)
	if current.ShareID != item.Token {
		t.Fatal("share endpoints returned different tokens")
	}
	guest := browser(t)
	var view struct {
		Page     publicDocument
		Chapters []publicChapter
	}
	data := f.request(guest, "GET", "/api/public/"+item.Token, 200, nil, &view)
	if view.Page.Parent != 0 || len(view.Chapters) != 2 || view.Chapters[0].ID != root.ID || view.Chapters[0].Parent != 0 || view.Chapters[1].Parent != root.ID {
		t.Fatalf("incorrect root projection: %s", data)
	}
	for _, private := range []string{ancestor.Title, upload["id"], "隐藏父目录附件.pdf"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("public root leaked %q: %s", private, data)
		}
	}
	f.request(guest, "GET", publicChapterPath(item.Token, ancestor.ID), 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(item.Token, root.ID)+upload["url"], 404, nil, nil)
	// Inherited read access is enough to share the chapter independently, too.
	individual := testShare(f, f.member, child, false, false)
	f.request(guest, "GET", "/api/public/"+individual.Token, 200, nil, nil)
	f.request(f.member, "PATCH", root.api(), 200, map[string]bool{"public": false}, nil)
	f.request(guest, "GET", "/api/public/"+item.Token, 404, nil, nil)
}

func TestShareManagersAreScopedToTheirOwnSpace(t *testing.T) {
	f := setupFixture(t)
	member := addPermissionAccount(f, "own", 1)
	f.allowDefaultPages(member.id, "edit")
	manager := addPermissionAccount(f, "manager", 1)
	other := addPermissionAccount(f, "other-manager", 1)
	second := permissionScenarioSpace(f, "view")
	for _, assignment := range []struct{ user, space int64 }{{manager.id, 1}, {other.id, second.ID}} {
		f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "spaceAdmin", "space": assignment.space, "user": assignment.user}, nil)
	}
	page := shareTestPage(f, member.client, 1, 0, "第一空间文档")
	record := testShare(f, member.client, page, false, false)
	f.request(manager.client, "GET", "/api/spaces/1/shares", 200, nil, nil)
	var list struct{ Shares []shareRecord }
	f.request(other.client, "GET", "/api/spaces/1/shares", 200, nil, &list)
	if len(list.Shares) != 0 {
		t.Fatal("administrator of a different space saw this record")
	}
	revoke := fmt.Sprintf("/api/spaces/1/shares/%d", record.ID)
	f.request(other.client, "DELETE", revoke, 404, nil, nil)
	f.request(other.client, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", second.ID, record.ID), 404, nil, nil)
	f.request(manager.client, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "spaceMember", "user": member.id, "remove": true}, nil)
	f.request(member.client, "GET", "/api/spaces/1/shares", 404, nil, nil)
	f.request(member.client, "DELETE", revoke, 404, nil, nil)
	f.request(browser(t), "GET", "/api/public/"+record.Token, 404, nil, nil)
	f.request(manager.client, "GET", "/api/spaces/1/shares", 200, nil, &list)
	if len(list.Shares) != 1 || !list.Shares[0].Paused || list.Shares[0].Title != page.Title {
		t.Fatalf("wrong administrator view of paused link: %+v", list)
	}
	f.request(manager.client, "DELETE", revoke, 200, nil, nil)
	f.addSpaceMember(1, member.id)
	f.request(member.client, "PUT", page.api()+"/share", 409, map[string]any{"id": record.ID, "descendants": true}, nil)
	f.request(member.client, "GET", "/api/spaces/1/shares", 200, nil, &list)
	if len(list.Shares) != 0 {
		t.Fatal("stale settings recreated a revoked share")
	}
}

func TestConcurrentShareCreationReturnsTheSameActiveRecord(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "并发创建")
	const count = 8
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, count)
	for range count {
		request := httptest.NewRequest("PUT", "http://knovia.test"+page.api()+"/share", strings.NewReader("{}"))
		for _, cookie := range f.admin.Jar.Cookies(request.URL) {
			request.AddCookie(cookie)
		}
		go func() {
			<-start
			recorder := httptest.NewRecorder()
			f.app.ServeHTTP(recorder, request)
			results <- recorder
		}()
	}
	close(start)
	var token string
	for range count {
		recorder := <-results
		var result struct{ Share shareRecord }
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || recorder.Code != 200 || result.Share.Token == "" {
			t.Fatalf("create response: %d %s", recorder.Code, recorder.Body)
		}
		if token != "" && token != result.Share.Token {
			t.Fatal("simultaneous creates returned different tokens")
		}
		token = result.Share.Token
	}
	var records int
	if err := f.app.db.QueryRow("SELECT count(*) FROM external_shares").Scan(&records); err != nil || records != 1 {
		t.Fatalf("unexpected share count %d (%v)", records, err)
	}
}

func TestStaleShareSettingsCannotWidenIndexingOrClearConsents(t *testing.T) {
	f := setupFixture(t)
	writer := f.addAccountTestMember()
	f.allowDefaultPages(writer, "edit")
	root := f.page(1, 0, "手册")
	chapter := shareTestPage(f, f.member, 1, root.ID, "已授权章节")
	path := root.api() + "/share"
	var result struct{ Share shareRecord }
	f.request(f.admin, "PUT", path, 200, map[string]any{"expectedAbsent": true, "indexable": true}, &result)
	initial := result.Share
	f.request(f.admin, "PUT", path, 200, map[string]any{
		"id": initial.ID, "expected": map[string]bool{"descendants": false, "indexable": false},
		"descendants": true, "indexable": false,
	}, nil)
	if _, err := f.app.db.Exec("INSERT INTO share_page_consents VALUES(?,?,?,'approved')", initial.ID, chapter.ID, writer); err != nil {
		t.Fatal(err)
	}
	var alert int64
	if err := f.app.db.QueryRow("INSERT INTO share_invite_alerts(share_id,user_id) VALUES(?,?) RETURNING id", initial.ID, writer).Scan(&alert); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []map[string]any{
		{"expectedAbsent": true},
		{"id": initial.ID, "expected": map[string]bool{"descendants": true, "indexable": true}},
		{"id": initial.ID, "expected": map[string]bool{"descendants": false, "indexable": false}},
	} {
		stale["descendants"], stale["indexable"] = false, true
		f.request(f.admin, "PUT", path, 409, stale, nil)
	}
	f.request(f.admin, "GET", path, 200, nil, &result)
	if result.Share.ID != initial.ID || result.Share.Token != initial.Token || !result.Share.Descendants || result.Share.Indexable {
		t.Fatalf("stale request changed the link: %+v", result.Share)
	}
	var same bool
	if err := f.app.db.QueryRow("SELECT EXISTS(SELECT 1 FROM share_invite_alerts WHERE id=? AND share_id=? AND user_id=?)", alert, initial.ID, writer).Scan(&same); err != nil || !same {
		t.Fatalf("original invitation was lost: %v", err)
	}
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(initial.Token, chapter.ID), 200, nil, nil)
	f.request(f.admin, "PUT", path, 200, map[string]any{
		"id": initial.ID, "expected": map[string]bool{"descendants": true, "indexable": false}, "indexable": true,
	}, nil)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"indexable": true}, nil)
	f.request(guest, "GET", publicChapterPath(initial.Token, chapter.ID), 200, nil, nil)
	var indexable bool
	if err := f.app.db.QueryRow("SELECT indexable FROM external_shares WHERE id=?", initial.ID).Scan(&indexable); err != nil || indexable {
		t.Fatalf("legacy request enabled indexing: %v", err)
	}
}

func TestPreviouslyIndexableShareKeepsTokenChaptersAndFiles(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "手册")
	chapter := f.page(1, root.ID, "说明")
	var file map[string]string
	f.request(f.admin, "POST", chapter.api()+"/files", 201, uploadBody(t, "notes.txt", []byte("notes")), &file)
	f.request(f.admin, "PUT", chapter.api(), 200, saveInput{Title: chapter.Title, HTML: `<a href="` + file["url"] + `">说明附件</a>`}, nil)
	share := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, share.ID, chapter.ID)
	if _, err := f.app.db.Exec("UPDATE external_shares SET indexable=1 WHERE id=?", share.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := Open(filepath.Join(f.dir, "knovia.db"), fstest.MapFS{"index.html": {Data: []byte("<html></html>")}})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	var indexed bool
	if err := app.db.QueryRow("SELECT indexable FROM external_shares WHERE id=?", share.ID).Scan(&indexed); err != nil || indexed {
		t.Fatalf("stored link still allows indexing: %v", err)
	}
	chapterPath := publicChapterPath(share.Token, chapter.ID)
	for _, path := range []string{"/share/" + share.Token, fmt.Sprintf("/share/%s/%d", share.Token, chapter.ID),
		"/api/public/" + share.Token, chapterPath, chapterPath + file["url"]} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 200 || w.Header().Get("X-Robots-Tag") != "noindex" {
			t.Errorf("%s: status %d, robots header %q", path, w.Code, w.Header().Get("X-Robots-Tag"))
		}
	}
	app.basePath = "/team/kb"
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, app.basePath+"/share/"+share.Token+"/999999", nil))
	if w.Code != http.StatusNotFound || w.Header().Get("X-Robots-Tag") != "noindex" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unavailable share response: status %d, headers %v", w.Code, w.Header())
	}
	body := w.Body.String()
	for _, want := range []string{`<base href="/team/kb/">`, "分享链接不可用", "请联系分享人"} {
		if !strings.Contains(body, want) {
			t.Errorf("unavailable share missing %q", want)
		}
	}
	for _, private := range []string{share.Token, root.Title, chapter.Title, "notes.txt"} {
		if strings.Contains(body, private) {
			t.Errorf("unavailable share disclosed %q", private)
		}
	}
}

func TestPublicDocumentNormalizesApplicationHostsAndProxyPrefix(t *testing.T) {
	f := setupFixture(t)
	f.app.basePath = "/team/kb"
	root := f.page(1, 0, "手册")
	child := f.page(1, root.ID, "范围内")
	outside := f.page(1, 0, "范围外")
	file := map[string]string{}
	f.request(f.admin, "POST", outside.api()+"/files", 201, uploadBody(t, "私有文件", []byte("private")), &file)
	if _, err := f.app.db.Exec("UPDATE smtp_settings SET base_url='https://xn--bcher-kva.test' WHERE singleton=1"); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(`<a href="https://docs.example.:443/team/kb/?page=%d#here">公开章节</a>
		<a href="//docs.example:443/team/kb?page=%d">省略末尾斜杠</a>
		<a href="https://BÜCHER.test/team/kb/?page=%d">邮件站点域名</a>
		<a href="//DOCS.example.:0443/team/kb/?page=%d">作者标签</a>
		<a href="https://docs.example:443/team/kb%s">其他页面的附件</a>
		<a href="https://ordinary.example:443/team/kb/?page=5">站外文章</a>
		<a href="https://docs.example/another-app/?page=8">同主机的其他应用</a>
		<a href="https://docs.example:8443/other">其他服务</a>`, child.ID, child.ID, child.ID, outside.ID, file["url"])
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: content}, nil)
	record := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, record.ID, child.ID)
	req := httptest.NewRequest("GET", "http://DOCS.example:443/team/kb/api/public/"+record.Token, nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	f.app.ServeHTTP(rec, req)
	var response struct{ Page publicDocument }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != 200 {
		t.Fatalf("share response %d: %s", rec.Code, rec.Body)
	}
	href := fmt.Sprintf(`href="/team/kb/share/%s/%d`, record.Token, child.ID)
	document := response.Page.HTML
	if strings.Count(document, href) != 3 || !strings.Contains(document, href+`#here"`) {
		t.Fatalf("local chapter links were not scoped: %s", document)
	}
	for _, want := range []string{"作者标签", omittedShareContent, `href="https://ordinary.example:443/team/kb/?page=5"`, `href="https://docs.example:8443/other"`, `href="https://docs.example/another-app/?page=8"`} {
		if !strings.Contains(document, want) {
			t.Errorf("missing %q in %s", want, document)
		}
	}
	for _, denied := range []string{file["id"], "其他页面的附件", fmt.Sprintf("?page=%d", outside.ID), "BÜCHER"} {
		if strings.Contains(document, denied) {
			t.Errorf("leaked %q in %s", denied, document)
		}
	}
}

type shareFileQueryLog struct {
	reader
	files []string
}

type shareAuthorReadLog struct {
	reader
	author int64
	checks int
}

func (log *shareAuthorReadLog) QueryRow(query string, args ...any) *sql.Row {
	if strings.Contains(query, "SELECT role FROM chosen") && len(args) > 1 && args[1] == log.author {
		log.checks++
	}
	return log.reader.QueryRow(query, args...)
}

func TestShareChecksAuthorReadOncePerInheritedRule(t *testing.T) {
	f := setupFixture(t)
	writer := f.addAccountTestMember()
	f.allowDefaultPages(writer, "edit")
	root := f.page(1, 0, "分册")
	section := f.page(1, root.ID, "受限区")
	item := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, item.ID, section.ID)
	var allowed, denied []int64
	for range 3 {
		for _, parent := range []int64{root.ID, section.ID} {
			chapter := shareTestPage(f, f.member, 1, parent, "授权章节")
			if _, err := f.app.db.Exec("INSERT INTO share_page_consents VALUES(?,?,?,'approved')", item.ID, chapter.ID, writer); err != nil {
				t.Fatal(err)
			}
			if parent == root.ID {
				allowed = append(allowed, chapter.ID)
			} else {
				denied = append(denied, chapter.ID)
			}
		}
	}
	f.request(f.admin, "PUT", section.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	log := shareAuthorReadLog{reader: f.app.db, author: writer}
	scope, err := readShareScope(&log, item.Token, "")
	if err != nil || log.checks != 2 {
		t.Fatalf("expected one read check per rule: %d, %v", log.checks, err)
	}
	for _, id := range allowed {
		if scope.byID[id].ID != id {
			t.Fatalf("readable approved chapter omitted: %d", id)
		}
	}
	for _, id := range denied {
		if _, ok := scope.byID[id]; ok {
			t.Fatalf("unreadable approved chapter included: %d", id)
		}
	}
}

func (log *shareFileQueryLog) QueryRow(statement string, args ...any) *sql.Row {
	if strings.Contains(statement, "FROM files WHERE id=?") {
		log.files = append(log.files, args[0].(string))
	}
	return log.reader.QueryRow(statement, args...)
}

func TestPublicFileChecksOnlyReferencedImageAndEnclosingLink(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "图片")
	other := f.page(1, 0, "其他")
	upload := func(page Page, name string) string {
		var file map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, name, []byte("image")), &file)
		return file["id"]
	}
	wanted := upload(root, "wanted.jpg")
	wrapper := upload(root, "album.pdf")
	hidden := upload(other, "private.pdf")
	var images strings.Builder
	for n := range 25 {
		fmt.Fprintf(&images, `<img src="/files/%064x">`, n+1)
	}
	item := testShare(f, f.admin, root, false, false)
	for _, outer := range []string{wrapper, hidden} {
		// All siblings share one top-level container. Limit database lookups
		// even when the wanted image is last and nested inside an attachment.
		body := fmt.Sprintf(`<div>%s<a href="/files/%s"><img src="/files/%s"></a></div>`, images.String(), outer, wanted)
		f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, Revision: root.Revision, HTML: body}, &root)
		log := shareFileQueryLog{reader: f.app.db}
		req := httptest.NewRequest("GET", "/api/public/"+item.Token, nil)
		req.SetPathValue("token", item.Token)
		req.SetPathValue("file", wanted)
		result, _, err := f.app.publicContent(&log, req)
		if err != nil {
			t.Fatal(err)
		}
		if outer == wrapper && (result.files[wanted].id != wanted || len(log.files) != 2 || log.files[0] != outer || log.files[1] != wanted) {
			t.Fatalf("valid reference queried %v", log.files)
		}
		if outer == hidden && (result.files[wanted].id != "" || len(log.files) != 1 || log.files[0] != outer) {
			t.Fatalf("hidden reference queried %v", log.files)
		}
	}
}

func TestManagerUpgradePreservesExistingAuthorSubtree(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "existing-author", space.ID)
	root := shareTestPage(f, author.client, space.ID, 0, "Root")
	own := shareTestPage(f, author.client, space.ID, root.ID, "Own")
	other := f.page(space.ID, root.ID, "Other")
	link := testShare(f, author.client, root, true, false)
	if _, err := f.app.db.Exec(`DROP TABLE share_selected_chapters; DROP INDEX share_auto_children;
		ALTER TABLE external_shares DROP COLUMN selected_only; ALTER TABLE external_shares DROP COLUMN auto_new_children`); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "spaceAdmin", "space": space.ID, "user": author.id}, nil)
	guest := browser(t)
	f.request(guest, "GET", publicChapterPath(link.Token, own.ID), 200, nil, nil)
	f.request(guest, "GET", publicChapterPath(link.Token, other.ID), 404, nil, nil)
	selectShareChapters(f, author.client, link.ID, other.ID)
	f.request(guest, "GET", publicChapterPath(link.Token, other.ID), 200, nil, nil)
}

func TestManagerAutoIncludesNewPagesOnlyBelowPublishedParents(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	create := func(parent int64, title string) Page {
		return shareTestPage(f, writer.client, space.ID, parent, title)
	}
	root := create(0, "Root")
	path := root.api() + "/share"
	f.request(writer.client, "PUT", path, 403, map[string]bool{"descendants": true, "autoNewChildren": true}, nil)
	private := create(root.ID, "Existing")
	record := testShare(f, f.admin, root, true, false)
	var result struct{ Share shareRecord }
	toggle := func(on bool) {
		t.Helper()
		f.request(f.admin, "PUT", path, 200, map[string]bool{"autoNewChildren": on}, &result)
		if result.Share.AutoNewChildren != on || result.Share.Token != record.Token {
			t.Fatalf("incorrect updated link: %+v", result.Share)
		}
	}
	guest := browser(t)
	check := func(page Page, status int) {
		t.Helper()
		f.request(guest, "GET", publicChapterPath(record.Token, page.ID), status, nil, nil)
	}
	toggle(true)
	f.request(f.admin, "PUT", path, 409, map[string]any{"id": record.ID, "expected": map[string]bool{"descendants": true, "autoNewChildren": false}, "autoNewChildren": false}, nil)
	check(private, 404)
	hidden := create(private.ID, "Unpublished branch")
	check(hidden, 404)
	selectShareChapters(f, f.admin, record.ID, private.ID)
	check(hidden, 404)
	fresh := create(private.ID, "Created while enabled")
	check(fresh, 200)
	moved := create(0, "Created elsewhere")
	f.request(f.admin, "PATCH", moved.api(), 200, map[string]int64{"parent": root.ID}, nil)
	check(moved, 404)
	source := create(0, "Copy source")
	create(source.ID, "Copy child")
	var copy Page
	f.request(writer.client, "POST", source.api()+"/copy", 201, bulkDestination{space.ID, fresh.ID}, &copy)
	var child Page
	if err := f.app.db.QueryRow("SELECT id FROM pages WHERE parent_id=?", copy.ID).Scan(&child.ID); err != nil {
		t.Fatal(err)
	}
	check(copy, 200)
	check(child, 200)
	toggle(false)
	check(child, 200)
	off := create(fresh.ID, "Created while disabled")
	toggle(true)
	check(off, 404)
	f.request(f.admin, "PUT", path, 200, map[string]bool{"descendants": false}, &result)
	if result.Share.AutoNewChildren {
		t.Fatal("root-only link retained automatic inclusion")
	}
	check(fresh, 404)
}
