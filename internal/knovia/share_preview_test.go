package knovia

import (
	"fmt"
	"strings"
	"testing"
)

type previewResponse struct {
	ChapterCount, FileCount int
	Chapters                []publicChapter
	Page                    *publicDocument
}

func TestSharePreviewLiveScopeAndFiles(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := shareTestPage(f, f.member, 1, 0, "manual")
	child := shareTestPage(f, f.member, 1, root.ID, "chapter")
	other := f.page(1, root.ID, "private chapter")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "plan.pdf", []byte("plan")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<p>chapter body</p><a href="` + file["url"] + `">file</a>`}, nil)
	html := fmt.Sprintf(`<p>Intro</p><span data-page-ref="%d">old title</span><a href="%s">visible PDF</a><div data-kind="sync" data-source="%d/b32d119a-1337-4031-a9f3-bdbb15a8c3ae"></div><img alt="remote" src="https://example.invalid/image"/>`, child.ID, file["url"], other.ID)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: html}, nil)
	path := root.api() + "/share/preview"
	var single previewResponse
	rec := passwordRequest(f, f.member, "POST", path, map[string]any{}, 200, &single)
	if len(rec.Result().Cookies()) != 0 || single.ChapterCount != 1 || single.FileCount != 0 || single.Page == nil || !strings.Contains(single.Page.HTML, "Intro") || !strings.Contains(single.Page.HTML, omittedShareContent) || strings.Contains(single.Page.HTML, "visible PDF") || strings.Contains(single.Page.HTML, "src=") || strings.Contains(single.Page.HTML, "old title") {
		t.Fatal(rec.Body.String())
	}
	selection := map[string]any{"action": "invite", "descendants": true, "pages": []int64{other.ID}}
	var result previewResponse
	raw := string(f.request(f.member, "POST", path, 200, selection, &result))
	if len(result.Chapters) != 2 || result.ChapterCount != 2 || result.FileCount != 1 || result.Page == nil || !strings.Contains(result.Page.HTML, "visible PDF") || !strings.Contains(result.Page.HTML, child.Title) || strings.Contains(raw, other.Title) || strings.Contains(raw, "/api/public/") || strings.Contains(raw, file["id"]) {
		t.Fatal(raw)
	}
	selection["chapterId"] = other.ID
	f.request(f.member, "POST", path, 404, selection, nil)
	selection["action"] = "add"
	f.request(f.member, "POST", path, 403, selection, nil)
	selection["pages"] = []int64{child.ID}
	selection["chapterId"] = child.ID
	var direct previewResponse
	f.request(f.admin, "POST", path, 200, selection, &direct)
	if direct.ChapterCount != 2 || direct.FileCount != 1 || direct.Page == nil || !strings.Contains(direct.Page.HTML, "chapter body") {
		t.Fatal(direct)
	}
	var n int
	if err := f.app.db.QueryRow(`SELECT (SELECT count(*) FROM external_shares)+(SELECT count(*) FROM share_page_consents)+(SELECT count(*) FROM share_invite_alerts)+(SELECT count(*) FROM activity_alerts WHERE kind='pageShared')+(SELECT count(*) FROM audit_events WHERE action LIKE 'share.%')`).Scan(&n); err != nil || n != 0 {
		t.Fatal("preview side effects", n, err)
	}
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
	setPermissionRows(f, child, "set:1")
	var limited previewResponse
	f.request(f.member, "POST", path, 200, map[string]any{"descendants": true, "action": "invite"}, &limited)
	if limited.ChapterCount != 2 || limited.FileCount != 0 || strings.Contains(limited.Page.HTML, "visible PDF") {
		t.Fatal(limited)
	}
	setPermissionRows(f, child, "none")
	var summary previewResponse
	f.request(f.member, "POST", path, 200, map[string]any{"descendants": true, "action": "invite", "summaryOnly": true}, &summary)
	if summary.ChapterCount != 1 || summary.FileCount != 0 || summary.Page != nil || len(summary.Chapters) != 0 {
		t.Fatal(summary)
	}
	setPermissionRows(f, root, "view")
	f.request(f.member, "POST", path, 403, map[string]any{}, nil)
	f.request(browser(t), "POST", path, 401, map[string]any{}, nil)
}

func TestSharePreviewExistingScopeAndReplacement(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "root")
	first := f.page(1, root.ID, "first")
	next := f.page(1, root.ID, "next")
	third := f.page(1, root.ID, "unselected")
	link := passwordLink(f, f.admin, root, map[string]any{"descendants": true, "action": "add", "pages": []int64{first.ID}})
	path := root.api() + "/share/preview"
	var extended previewResponse
	raw := string(f.request(f.admin, "POST", path, 200, map[string]any{"id": link.ID, "descendants": true, "action": "add", "pages": []int64{next.ID}}, &extended))
	if extended.ChapterCount != 3 || extended.Chapters[1].ID != first.ID || extended.Chapters[2].ID != next.ID || strings.Contains(raw, third.Title) || strings.Contains(raw, link.Token) {
		t.Fatal(raw)
	}
	f.request(browser(t), "GET", publicChapterPath(link.Token, next.ID), 404, nil, nil)
	var shrunk previewResponse
	f.request(f.admin, "POST", path, 200, map[string]any{"id": link.ID, "descendants": false}, &shrunk)
	if shrunk.ChapterCount != 1 {
		t.Fatal(shrunk)
	}
	f.request(browser(t), "GET", publicChapterPath(link.Token, first.ID), 200, nil, nil)
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch() WHERE id=?", link.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 409, map[string]any{"id": link.ID}, nil)
	var replacement previewResponse
	f.request(f.admin, "POST", path, 200, map[string]any{"id": link.ID, "replaceExpired": true}, &replacement)
	if replacement.ChapterCount != 1 {
		t.Fatal(replacement)
	}
}

func TestSharePreviewPreparedVersionAndWithdrawnApproval(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	writer := addPermissionAccount(f, "writer", space.ID)
	root := f.page(space.ID, 0, "manual V1")
	child := shareTestPage(f, writer.client, space.ID, root.ID, "chapter")
	var file map[string]string
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "old.pdf", []byte("old")), &file)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: `<p>Old text</p><a href="` + file["url"] + `">old attachment</a><a href="` + file["url"] + `">same attachment</a>`}, &root)
	var old namedSnapshot
	f.request(f.admin, "PUT", root.api()+"/history/label", 200, map[string]any{"userId": 1, "current": root.Revision, "name": "V1"}, &old)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Revision: root.Revision, Title: "V2", HTML: "<p>New text</p>"}, nil)
	var d deliveryResult
	passwordRequest(f, f.admin, "POST", root.api()+"/delivery", map[string]any{"action": "prepare", "versions": map[int64]int64{root.ID: old.ID}, "pages": []int64{child.ID}, "passwordAction": "set", "password": sampleSharePassword}, 200, &d)
	path := root.api() + "/share/preview"
	in := map[string]any{"id": d.Share.ID, "confirmation": d.Confirmation}
	f.request(f.admin, "POST", path, 409, in, nil)
	var hidden string
	if err := f.app.db.QueryRow("SELECT token FROM external_shares WHERE id=?", d.Share.ID).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	invitation := fmt.Sprintf("/api/shares/%d/invitation", d.Share.ID)
	var view struct{ InvitationID int64 }
	f.request(writer.client, "GET", invitation, 200, nil, &view)
	decide := func(state string) {
		f.request(writer.client, "PATCH", invitation, 200, map[string]any{"invitationId": view.InvitationID, "decisions": []any{map[string]any{"pageId": child.ID, "historyId": d.Chapters[1].HistoryID, "state": state}}}, nil)
	}
	decide("approved")
	f.request(f.admin, "POST", path, 409, in, nil)
	f.request(f.admin, "GET", root.api()+"/delivery", 200, nil, &d)
	in["confirmation"] = d.Confirmation
	f.request(writer.client, "POST", path, 409, in, nil)
	var result previewResponse
	rec := passwordRequest(f, f.admin, "POST", path, in, 200, &result)
	if result.ChapterCount != 2 || result.FileCount != 1 || result.Page == nil || !strings.Contains(result.Page.HTML, "Old text") || !strings.Contains(result.Page.HTML, "old attachment") || strings.Contains(rec.Body.String(), "New text") || strings.Contains(rec.Body.String(), hidden) || strings.Contains(rec.Body.String(), file["id"]) || len(rec.Result().Cookies()) != 0 {
		t.Fatal(rec.Body.String())
	}
	f.request(browser(t), "GET", "/api/public/"+hidden, 404, nil, nil)
	if len(shareActivity(f, writer.client, "pageShared")) != 0 {
		t.Fatal("preview notified author")
	}
	decide("withdrawn")
	f.request(f.admin, "POST", path, 409, in, nil)
}

func TestSharePreviewCountsAllowedEncodedEmbedsLikePublicPage(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "guide")
	var file map[string]string
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "plan.pdf", []byte("plan")), &file)
	html := `<div data-kind="embed" data-source="/%66iles/` + file["id"] + `"></div>`
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: html}, nil)
	var summary, full previewResponse
	path := root.api() + "/share/preview"
	f.request(f.admin, "POST", path, 200, map[string]any{"summaryOnly": true}, &summary)
	f.request(f.admin, "POST", path, 200, map[string]any{}, &full)
	share := testShare(f, f.admin, root, false, false)
	var public struct{ Page publicDocument }
	f.request(browser(t), "GET", "/api/public/"+share.Token, 200, nil, &public)
	if !strings.Contains(public.Page.HTML, "/api/public/"+share.Token+"/") {
		t.Fatal(public.Page.HTML)
	}
	if summary.FileCount != 1 || full.FileCount != 1 {
		t.Fatalf("guest can access one attachment, summary %d full %d", summary.FileCount, full.FileCount)
	}
}
