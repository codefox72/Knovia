package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPageReviewDraftUsesPageEditPermissionAndPublishesInPlace(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	collaborator := addPermissionAccount(f, "collaborator", space.ID)
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	outsider := addPermissionAccount(f, "outsider", space.ID)
	p := f.page(space.ID, 0, "正式标题")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>正式正文</p>", Body: "正式正文"}, &p)
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"public": true}, &p)

	review := p.api() + "/review"
	f.request(reviewer.client, "PUT", review, 403, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "PUT", p.api(), 409, saveInput{Title: p.Title, Revision: p.Revision}, nil)
	f.request(f.admin, "PATCH", p.api(), 409, map[string]string{"title": "绕过审阅"}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(outsider.client, "POST", review+"/draft", 409, nil, nil)
	f.request(outsider.client, "GET", review+"/draft", 200, nil, nil)
	f.request(outsider.client, "GET", review+"/compare", 200, nil, nil)
	if data := f.request(outsider.client, "GET", review, 200, nil, nil); !strings.Contains(string(data), `"draft":`) {
		t.Fatalf("page editor could not open shared draft: %s", data)
	}

	type draftPage struct {
		Page
		DraftID int64 `json:"draftId"`
	}
	var draft, concurrent draftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	act := func(client *http.Client, status int, action string, target int64, note, section string) {
		f.request(client, "POST", review+"/actions", status, map[string]any{
			"action": action, "user": target, "draftId": draft.DraftID, "revision": draft.Revision,
			"note": note, "section": section, "text": note,
		}, nil)
	}
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, nil)
	f.request(collaborator.client, "GET", review+"/draft", 200, nil, &draft)
	save := map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch,
		"title": "草稿标题", "html": "<p>秘密草稿</p><script>unsafe()</script>", "body": "正文中未审阅的内容", "state": "AQ=="}
	f.request(collaborator.client, "PUT", review+"/draft", 200, save, &draft)
	f.request(f.admin, "PUT", review+"/draft", 409, save, &concurrent)
	if concurrent.Revision != draft.Revision || concurrent.Title != "草稿标题" || strings.Contains(concurrent.HTML, "script") {
		t.Fatalf("unexpected conflict data: %+v", concurrent)
	}
	var compared struct{ Before, After Page }
	f.request(collaborator.client, "GET", review+"/compare", 200, nil, &compared)
	if compared.Before.Revision != p.Revision || compared.Before.Title != p.Title || compared.After.HTML != "<p>秘密草稿</p>" {
		t.Fatalf("comparison failed: %+v", compared)
	}
	anonymous := browser(t)
	if data := f.request(anonymous, "GET", "/api/public/"+p.ShareID, 200, nil, nil); strings.Contains(string(data), "草稿") {
		t.Fatalf("public response leaked draft: %s", data)
	}
	f.request(anonymous, "GET", review+"/draft", 401, nil, nil)
	var hits []Page
	f.request(outsider.client, "GET", "/api/search?q=秘密草稿", 200, nil, &hits)
	if len(hits) != 0 {
		t.Fatalf("draft appeared in search: %+v", hits)
	}
	act(f.admin, 409, "submit", outsider.id, "", "")
	for _, conflict := range []int64{1, collaborator.id} {
		f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": conflict}, nil)
		act(f.admin, 409, "submit", 0, "", "")
	}
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": reviewer.id}, nil)
	act(f.admin, 200, "submit", reviewer.id, "初次送审", "第一节")
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(collaborator.client, "PUT", review+"/draft", 409, save, &concurrent)
	if concurrent.Writable {
		t.Fatal("pending draft must be read-only")
	}
	act(f.admin, 403, "publish", 0, "", "")
	act(reviewer.client, 200, "comment", 0, "需要补充", "第一节")
	act(reviewer.client, 200, "return", 0, "请补充引用", "第二节")
	act(reviewer.client, 409, "publish", 0, "", "")
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	act(f.admin, 200, "submit", reviewer.id, "再次送审", "")
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	act(f.admin, 200, "withdraw", 0, "", "")
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	act(f.admin, 200, "submit", reviewer.id, "最终送审", "")
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, &draft)
	act(reviewer.client, 200, "publish", 0, "同意", "")
	operationEvent(f, space.ID, reviewer.id, p.ID, "page", "review.publish", "success")
	operationEvent(f, space.ID, reviewer.id, p.ID, "page", "review.return", "success")
	f.assertOperationRows("audit_events WHERE action='review.comment' OR fields LIKE '%草稿%' OR fields LIKE '%再次送审%'", 0)
	var published Page
	f.request(outsider.client, "GET", p.api(), 200, nil, &published)
	if published.ID != p.ID || published.ShareID != "" || published.Title != draft.Title || published.HTML != draft.HTML || published.Revision != p.Revision+1 {
		t.Fatalf("publication did not update the original page: %+v", published)
	}
	if published.Body != "秘密草稿" || published.State != "" {
		t.Fatalf("publication kept draft text or state outside the approved HTML: %+v", published)
	}
	f.request(reviewer.client, "GET", review+"/draft", 404, nil, nil)
	act(reviewer.client, 409, "publish", 0, "", "")
	var versions []Version
	f.request(outsider.client, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 2 || versions[0].Title != "草稿标题" || versions[1].Title != "正式标题" {
		t.Fatalf("missing history versions: %+v", versions)
	}
}

func TestPageReviewRechecksCurrentEditorAccessAndPersistsAcrossRestart(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "revoked-reviewer", space.ID)
	p := f.page(space.ID, 0, "正式页")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var state struct {
		Draft struct{ ID, Revision int64 }
	}
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	f.request(f.admin, "POST", review+"/actions", 200, map[string]any{
		"action": "submit", "user": reviewer.id, "draftId": state.Draft.ID, "revision": state.Draft.Revision,
	}, &state)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, nil)
	setPermissionRows(f, p, "view")
	f.request(reviewer.client, "GET", p.api(), 200, nil, nil)
	f.request(reviewer.client, "GET", review+"/draft", 404, nil, nil)
	f.request(reviewer.client, "POST", review+"/actions", 404, map[string]any{
		"action": "publish", "draftId": state.Draft.ID, "revision": state.Draft.Revision,
	}, nil)
	var official Page
	f.request(f.admin, "GET", p.api(), 200, nil, &official)
	if official.Revision != p.Revision {
		t.Fatalf("revoked reviewer released revision %d, expected %d", official.Revision, p.Revision)
	}
}

func TestPageReviewDraftAttachmentsBecomePublicOnlyWhenReferenced(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "attachment-reviewer", space.ID)
	outsider := addPermissionAccount(f, "attachment-outsider", space.ID)
	anonymous := browser(t)
	p := f.page(space.ID, 0, "公开手册")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"public": true}, &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": reviewer.id}, nil)
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &status)
	f.request(f.admin, "PUT", review, 409, map[string]any{"expectedSettingsRevision": 1, "enabled": false}, nil)
	upload := fmt.Sprintf("%s/draft/files?draftId=%d", review, status.Draft.ID)
	body := uploadBody(t, "审阅附件.txt", []byte("private before approval"))
	var kept, earlier, unused map[string]string
	f.request(f.admin, "POST", upload, 201, body, &kept)
	f.request(f.admin, "POST", upload, 201, body, &earlier)
	f.request(f.admin, "POST", upload, 201, body, &unused)
	f.request(f.admin, "POST", p.api()+"/files", 409, body, nil)
	f.request(anonymous, "GET", publicChapterPath(p.ShareID, p.ID)+kept["url"], 404, nil, nil)
	f.request(outsider.client, "GET", kept["url"], 200, nil, nil)
	f.request(reviewer.client, "GET", kept["url"], 200, nil, nil)
	f.request(f.admin, "GET", kept["url"], 200, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title,
		"html": `<p><a href="` + earlier["url"] + `">第一轮附件</a></p>`, "body": "第一轮附件",
	}, &draft)
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", DraftID: draft.DraftID, Revision: draft.Revision,
	}, &status)
	f.request(reviewer.client, "POST", review+"/actions", 200, pageReviewAction{
		Action: "return", DraftID: status.Draft.ID, Revision: status.Draft.Revision, Note: "请替换附件",
	}, &status)
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title,
		"html": "<p><a href=\"" + kept["url"] + "\">审阅附件</a></p>", "body": "审阅附件",
	}, &draft)
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", User: reviewer.id, DraftID: draft.DraftID, Revision: draft.Revision,
	}, &status)
	f.request(f.admin, "POST", upload, 409, body, nil)
	f.request(reviewer.client, "GET", kept["url"], 200, nil, nil)
	f.request(anonymous, "GET", publicChapterPath(p.ShareID, p.ID)+kept["url"], 404, nil, nil)
	f.request(reviewer.client, "POST", review+"/actions", 200, pageReviewAction{
		Action: "publish", DraftID: status.Draft.ID, Revision: status.Draft.Revision,
	}, &status)
	f.request(anonymous, "GET", publicChapterPath(p.ShareID, p.ID)+kept["url"], 200, nil, nil)
	f.request(anonymous, "GET", publicChapterPath(p.ShareID, p.ID)+earlier["url"], 404, nil, nil)
	f.request(outsider.client, "GET", earlier["url"], 404, nil, nil)
	f.request(reviewer.client, "GET", earlier["url"], 200, nil, nil)
	f.request(anonymous, "GET", publicChapterPath(p.ShareID, p.ID)+unused["url"], 404, nil, nil)
	if _, err := os.Stat(filepath.Join(f.dir, "uploads", unused["id"])); !os.IsNotExist(err) {
		t.Fatalf("unused draft attachment remains on disk: %v", err)
	}
	// The published upload keeps its ID. Only it and the earlier round remain.
	var usage storageEntry
	f.request(f.admin, "GET", "/api/account/storage", 200, nil, &usage)
	if usage.Used != 2*int64(len("private before approval")) {
		t.Fatalf("review upload usage: %+v", usage)
	}
	if status.LastPublished == nil || len(status.LastPublished.Comments) != 4 ||
		status.LastPublished.Comments[0].Reviewer == nil || status.LastPublished.Comments[0].Reviewer.ID != reviewer.id {
		t.Fatalf("published review dropped its submission records: %+v", status.LastPublished)
	}
	f.request(f.admin, "POST", review+"/draft", 201, nil, &status)
	if status.Draft.ID == draft.DraftID {
		t.Fatal("reused published generation for a new draft")
	}
	var current reviewDraftPage
	f.request(f.admin, "PUT", review+"/draft", 409, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch,
		"title": "stale update",
	}, &current)
	if current.DraftID != status.Draft.ID || current.Title == "stale update" {
		t.Fatalf("old draft request reached the new draft: %+v", current)
	}
}

func TestSharedDraftPresenceIsScopedToPageAndDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "draft-peer", space.ID)
	p := f.page(space.ID, 0, "共享草稿")
	other := f.page(space.ID, 0, "另一个页面")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": editor.id}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	id := state.Draft.ID
	room := fmt.Sprintf("/review/draft/%d/presence", id)
	position := cursorInput{Anchor: "peer-position", Epoch: id}
	f.request(editor.client, "POST", p.api()+room, 200, position, nil)
	var peers []cursor
	f.request(f.admin, "POST", p.api()+room, 200, cursorInput{Epoch: id}, &peers)
	if len(peers) != 1 || peers[0].ID != editor.id || peers[0].Anchor != position.Anchor {
		t.Fatalf("missing draft peer: %+v", peers)
	}
	f.request(f.admin, "POST", p.api()+"/presence", 200, cursorInput{Epoch: p.Epoch}, &peers)
	if len(peers) != 0 {
		t.Fatalf("draft cursor visible on the formal page: %+v", peers)
	}
	f.request(f.admin, "POST", other.api()+room, 404, position, nil)
	setPermissionRows(f, p, "edit", pageGrant{User: editor.id, Role: "view"})
	f.request(editor.client, "POST", p.api()+room, 404, position, nil)
	f.request(editor.client, "GET", review+"/compare", 404, nil, nil)
	f.request(editor.client, "POST", review+"/draft/files?draftId="+fmt.Sprint(id), 404, uploadBody(t, "限阅.txt", []byte("text")), nil)
	var file map[string]string
	f.request(f.admin, "POST", review+"/draft/files?draftId="+fmt.Sprint(id), 201, uploadBody(t, "限阅.txt", []byte("text")), &file)
	f.request(editor.client, "GET", file["url"], 404, nil, nil)
	setPermissionRows(f, p, "inherit")
	// An invitation from an earlier installation is not evidence of a content edit.
	if _, err := f.app.db.Exec("INSERT INTO page_review_participants VALUES(?,?)", id, editor.id); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{Action: "submit", User: editor.id, DraftID: id, Revision: state.Draft.Revision}, &state)
	f.request(editor.client, "POST", review+"/actions", 200, pageReviewAction{Action: "publish", DraftID: id, Revision: state.Draft.Revision}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(f.admin, "POST", p.api()+room, 404, position, nil)
}

func TestPageReviewDraftRejectsConcurrentRevisionAndPinsOfficialBase(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "concurrent-reviewer", space.ID)
	p := f.page(space.ID, 0, "锁定基准")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)

	results := make(chan int, 2)
	for _, title := range []string{"第一个并行稿", "第二个并行稿"} {
		data, err := json.Marshal(map[string]any{
			"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch,
			"title": title, "html": "<p>编辑</p>", "body": "编辑",
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("PUT", fmt.Sprintf("http://knovia.test:%d%s/draft", 8000+f.generation, review), bytes.NewReader(data))
		for _, cookie := range f.admin.Jar.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		go func() {
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, req)
			results <- w.Code
		}()
	}
	a, b := <-results, <-results
	if !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatalf("parallel edits returned %d and %d", a, b)
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", User: reviewer.id, DraftID: draft.DraftID, Revision: draft.Revision,
	}, &status)
	if _, err := f.app.db.Exec("UPDATE pages SET revision=revision+1,title=? WHERE id=?", "外部更新", p.ID); err != nil {
		t.Fatal(err)
	}
	var comparison struct{ Before, After Page }
	f.request(reviewer.client, "GET", review+"/compare", 200, nil, &comparison)
	if comparison.Before.Title != p.Title || comparison.Before.Revision != p.Revision || comparison.After.Title != draft.Title {
		t.Fatalf("comparison failed to use the pinned base: %+v", comparison)
	}
	f.request(reviewer.client, "POST", review+"/actions", 409, pageReviewAction{
		Action: "publish", DraftID: status.Draft.ID, Revision: status.Draft.Revision,
	}, nil)
	var official Page
	f.request(f.admin, "GET", p.api(), 200, nil, &official)
	if official.Title != "外部更新" {
		t.Fatalf("approval replaced the changed base: %+v", official)
	}
}

func TestPageReviewManagerTransfersAnInaccessibleDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "transfer-author", space.ID)
	collaborator := addPermissionAccount(f, "transfer-collaborator", space.ID)
	recipient := addPermissionAccount(f, "transfer-recipient", space.ID)
	reviewer := addPermissionAccount(f, "transfer-reviewer", space.ID)
	p := f.page(space.ID, 0, "待转交")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var state pageReviewStatus
	f.request(author.client, "POST", review+"/draft", 201, nil, &state)
	var draft reviewDraftPage
	f.request(author.client, "GET", review+"/draft", 200, nil, &draft)
	f.request(author.client, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch,
		"title": "保留草稿", "html": "<p>保留草稿</p>", "body": "保留草稿",
	}, &draft)
	f.request(author.client, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", User: reviewer.id, DraftID: draft.DraftID, Revision: draft.Revision,
		Note: "旧送审", Section: "第一节",
	}, &state)
	transfer := pageReviewAction{Action: "transfer", User: recipient.id, DraftID: state.Draft.ID, Revision: state.Draft.Revision}
	f.request(f.admin, "POST", review+"/actions", 409, transfer, nil)
	f.request(reviewer.client, "POST", review+"/actions", 403, transfer, nil)
	setPermissionRows(f, p, "edit", pageGrant{User: author.id, Role: "view"})

	var manager pageReviewStatus
	f.request(f.admin, "GET", review, 200, nil, &manager)
	f.request(f.admin, "GET", review+"/draft", 200, nil, nil)
	if manager.Draft == nil || manager.Transfer == nil || manager.Transfer.DraftID != draft.DraftID ||
		manager.Transfer.Revision != transfer.Revision || len(manager.Transfer.Candidates) != 4 {
		t.Fatalf("manager did not get the restricted transfer controls: %+v", manager)
	}
	for _, candidate := range manager.Transfer.Candidates {
		if candidate.ID == author.id {
			t.Fatal("author without edit access remained eligible for transfer")
		}
	}
	invalid := transfer
	invalid.User = author.id
	f.request(f.admin, "POST", review+"/actions", 400, invalid, nil)
	invalid = transfer
	invalid.Revision--
	f.request(f.admin, "POST", review+"/actions", 409, invalid, nil)
	f.request(f.admin, "POST", review+"/actions", 200, transfer, nil)
	operationEvent(f, space.ID, 1, p.ID, "page", "review.transfer", "success")
	f.request(f.admin, "POST", review+"/actions", 409, transfer, nil)
	f.request(reviewer.client, "GET", review+"/draft", 200, nil, nil)
	f.request(reviewer.client, "POST", review+"/actions", 409, pageReviewAction{
		Action: "publish", DraftID: transfer.DraftID, Revision: transfer.Revision,
	}, nil)
	f.request(collaborator.client, "GET", review+"/draft", 200, nil, nil)

	var recovered pageReviewStatus
	f.request(recipient.client, "GET", review, 200, nil, &recovered)
	active := recovered.Draft
	if active == nil || active.State != "draft" || active.Author.ID != recipient.id || !active.CanSubmit ||
		active.Reviewer != nil || active.Note != "" || active.Section != "" || len(active.Participants) != 1 ||
		active.Participants[0].ID != author.id || len(active.Comments) != 2 {
		t.Fatalf("transfer did not reset approval and preserve collaboration: %+v", active)
	}
	if event := active.Comments[1]; event.Kind != "transfer" || event.Recipient == nil || event.Recipient.ID != recipient.id {
		t.Fatalf("transfer record lost the recipient: %+v", event)
	}
	var transferred reviewDraftPage
	f.request(recipient.client, "GET", review+"/draft", 200, nil, &transferred)
	if transferred.DraftID != draft.DraftID || transferred.HTML != draft.HTML || transferred.Epoch == draft.Epoch {
		t.Fatalf("transfer replaced content or kept an old editor epoch: %+v", transferred)
	}

	setPermissionRows(f, p, "inherit")
	f.request(author.client, "GET", review+"/draft", 200, nil, nil)
	f.request(recipient.client, "POST", review+"/actions", 409, pageReviewAction{
		Action: "submit", User: author.id, DraftID: active.ID, Revision: active.Revision,
	}, nil)
	f.request(recipient.client, "POST", review+"/actions", 200, pageReviewAction{
		Action: "submit", User: reviewer.id, DraftID: active.ID, Revision: active.Revision,
	}, nil)
}

func TestReviewTransferPreservesInitiatorAndPreventsSelfReview(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "initial-author", space.ID)
	successor := addPermissionAccount(f, "new-owner", space.ID)
	p := f.page(space.ID, 0, "转交未改动的草稿")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": author.id}, nil)
	var status pageReviewStatus
	f.request(author.client, "POST", review+"/draft", 201, nil, &status)
	setPermissionRows(f, p, "edit", pageGrant{User: author.id, Role: "view"})
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{
		Action: "transfer", User: successor.id, DraftID: status.Draft.ID, Revision: status.Draft.Revision,
	}, nil)
	setPermissionRows(f, p, "inherit")
	overview := fmt.Sprintf("/api/spaces/%d/review-drafts?scope=mine", space.ID)
	var list reviewOverview
	f.request(author.client, "GET", overview, 200, nil, &list)
	if len(list.Drafts) != 1 || list.Drafts[0].Author.ID != author.id {
		t.Fatalf("original initiator lost the draft: %+v", list)
	}
	f.request(successor.client, "GET", overview, 200, nil, &list)
	if len(list.Drafts) != 0 {
		t.Fatalf("transferred draft shown as initiated by the successor: %+v", list)
	}
	f.request(successor.client, "GET", review, 200, nil, &status)
	if len(status.Exclusions) != 1 || status.Exclusions[0].ID != author.id || status.SubmitIssue == "" {
		t.Fatalf("original initiator became eligible to review after transfer: %+v", status)
	}
	f.request(successor.client, "POST", review+"/actions", 409, pageReviewAction{
		Action: "submit", DraftID: status.Draft.ID, Revision: status.Draft.Revision,
	}, nil)
}

func TestPageReviewEnablingPreservesPendingOrdinaryWatchSnapshot(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原版")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: "第一版", HTML: "<p>第一版</p>", Body: "第一版"}, &p)
	f.request(f.admin, "PUT", p.api()+"/watch", 200, map[string]bool{"watching": true}, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{
		Title: "待记录的版本", HTML: "<p>待记录的版本</p>", Body: "待记录的版本", Revision: p.Revision,
	}, &p)
	f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
	f.request(f.admin, "POST", p.api()+"/review/draft", 201, nil, nil)
	var from, to int64
	err := f.app.db.QueryRow(`SELECT prior.revision,current.revision FROM page_watch_digests d
		JOIN history prior ON prior.id=d.from_history_id JOIN history current ON current.id=d.to_history_id
		WHERE d.page_id=? AND d.user_id=1`, p.ID).Scan(&from, &to)
	if err != nil || from != p.Revision-1 || to != p.Revision {
		t.Fatalf("enabling review lost the ordinary update: from=%d to=%d err=%v", from, to, err)
	}
}

func TestReviewPolicyOwnershipAndExistingAssignments(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	manager := addPermissionAccount(f, "review-manager", space.ID)
	writer := addPermissionAccount(f, "review-writer", space.ID)
	first := addPermissionAccount(f, "review-first", space.ID)
	next := addPermissionAccount(f, "review-next", space.ID)
	page := f.page(space.ID, 0, "证书")
	review := page.api() + "/review"
	f.inviteManager(space.ID, manager)
	setPermissionRows(f, page, "edit", pageGrant{User: next.id, Role: "view"})
	set := func(client *http.Client, code int, id int64) {
		f.request(client, "PUT", review, code, map[string]any{"expectedSettingsRevision": f.settingsRevision(review), "enabled": true, "reviewer": id}, nil)
	}
	other := permissionScenarioSpace(f, "edit")
	f.addSpaceMember(other.ID, writer.id)
	f.inviteManager(other.ID, writer)
	set(writer.client, 403, first.id)
	set(manager.client, 400, 0)
	set(manager.client, 400, next.id)
	f.request(writer.client, "GET", review+"/settings", 403, nil, nil)
	var settings struct{ Candidates []reviewPerson }
	f.request(manager.client, "GET", review+"/settings", 200, nil, &settings)
	for _, candidate := range settings.Candidates {
		if candidate.ID == next.id {
			t.Fatal("read-only member appeared as a reviewer")
		}
	}
	// A page enabled by the previous release has no configured reviewer.
	if _, err := f.app.db.Exec("INSERT INTO page_review_settings(page_id) VALUES(?)", page.ID); err != nil {
		t.Fatal(err)
	}
	var state pageReviewStatus
	f.request(writer.client, "POST", review+"/draft", 201, nil, &state)
	if state.Draft == nil || state.Reviewer != nil || state.SubmitIssue == "" {
		t.Fatalf("legacy draft did not request reviewer configuration: %+v", state)
	}
	submit := pageReviewAction{Action: "submit", DraftID: state.Draft.ID, Revision: state.Draft.Revision}
	f.request(writer.client, "POST", review+"/actions", 409, submit, nil)
	set(manager.client, 200, first.id)
	setPermissionRows(f, page, "edit", pageGrant{User: first.id, Role: "view"})
	f.request(writer.client, "POST", review+"/actions", 409, submit, nil)
	setPermissionRows(f, page, "inherit")
	f.request(writer.client, "POST", review+"/actions", 200, submit, &state)
	if state.Draft.Reviewer.ID != first.id {
		t.Fatal("submission did not use the configured reviewer")
	}
	set(manager.client, 200, next.id)
	publish := pageReviewAction{Action: "publish", DraftID: state.Draft.ID, Revision: state.Draft.Revision}
	f.request(next.client, "POST", review+"/actions", 403, publish, nil)
	f.request(first.client, "POST", review+"/actions", 200, publish, nil)
	f.request(writer.client, "POST", review+"/draft", 201, nil, &state)
	submit.DraftID, submit.Revision = state.Draft.ID, state.Draft.Revision
	f.request(writer.client, "POST", review+"/actions", 200, submit, &state)
	if state.Draft.Reviewer.ID != next.id {
		t.Fatal("next submission did not use the changed reviewer")
	}
}

func (f *fixture) settingsRevision(review string) int64 {
	f.t.Helper()
	settings := struct{ SettingsRevision int64 }{-1}
	f.request(f.admin, "GET", review+"/settings", 200, nil, &settings)
	if settings.SettingsRevision < 0 {
		f.t.Fatal("missing settingsRevision")
	}
	return settings.SettingsRevision
}

func TestReviewSettingsConcurrentEdits(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	second := addPermissionAccount(f, "second-manager", space.ID)
	reader := addPermissionAccount(f, "draft-reader", space.ID)
	page := f.page(space.ID, 0, "并发设置")
	setPermissionRows(f, page, "edit", pageGrant{User: reader.id, Role: "view"})
	f.inviteManager(space.ID, second)
	review := page.api() + "/review"
	type settings struct {
		SettingsRevision, SettingsGeneration int64
		Enabled                              bool
		Reviewers, DraftMembers              []reviewPerson
	}
	get := func(client *http.Client, rev, gen int64, enabled bool) settings {
		t.Helper()
		got := settings{SettingsRevision: -1, SettingsGeneration: -1}
		f.request(client, "GET", review+"/settings", 200, nil, &got)
		if got.SettingsRevision != rev || got.SettingsGeneration != gen || got.Enabled != enabled {
			t.Fatalf("settings %+v, want revision %d, generation %d, enabled %t", got, rev, gen, enabled)
		}
		return got
	}
	get(f.admin, 0, 0, false)
	f.request(f.admin, "PUT", review, 428, map[string]any{"enabled": true, "reviewer": 1}, nil)
	f.request(f.admin, "PUT", review, 200, map[string]any{"enabled": true, "reviewer": 1, "expectedSettingsRevision": 0}, nil)
	first := get(f.admin, 1, 1, true)
	other := get(second.client, 1, 1, true)
	f.request(f.admin, "PUT", review, 200, map[string]any{"enabled": true, "reviewers": []int64{1, second.id}, "expectedSettingsRevision": first.SettingsRevision}, nil)
	mine := map[string]any{"enabled": true, "reviewer": 1, "draftMemberIds": []int64{reader.id}, "expectedSettingsRevision": other.SettingsRevision}
	var conflict struct{ Code string }
	f.request(second.client, "PUT", review, 409, mine, &conflict)
	if conflict.Code != "review_settings_changed" {
		t.Fatalf("wrong conflict: %+v", conflict)
	}
	current := get(second.client, 2, 1, true)
	mine["expectedSettingsRevision"] = current.SettingsRevision
	mine["reviewers"] = []int64{second.id, 1}
	f.request(second.client, "PUT", review, 200, mine, nil)
	got := get(f.admin, 3, 1, true)
	if len(got.Reviewers) != 2 || len(got.DraftMembers) != 1 || got.DraftMembers[0].ID != reader.id {
		t.Fatalf("lost merged settings: %+v", got)
	}
	mine["expectedSettingsRevision"] = got.SettingsRevision
	mine["reviewers"] = []int64{1, second.id}
	f.request(second.client, "PUT", review, 200, mine, nil)
	get(f.admin, 3, 1, true) // Reordering a set is a no-op.
	mine["reviewers"] = []int64{1}
	mine["draftMemberIds"] = []int64{1}
	f.request(second.client, "PUT", review, 400, mine, nil)
	got = get(f.admin, 3, 1, true)
	if len(got.Reviewers) != 2 || len(got.DraftMembers) != 1 {
		t.Fatal("invalid member left a partial policy")
	}
	closeAt := func(revision int64, code int) {
		t.Helper()
		f.request(f.admin, "PUT", review, code, map[string]any{"enabled": false, "expectedSettingsRevision": revision}, nil)
	}
	closeAt(2, 409)
	closeAt(3, 200)
	get(f.admin, 4, 1, false)
	operationEvent(f, space.ID, second.id, page.ID, "page", "review.settings", "success")
	operationEvent(f, space.ID, 1, page.ID, "page", "review.disable", "success")
	f.request(f.admin, "PUT", review, 200, map[string]any{"enabled": true, "reviewer": 1, "expectedSettingsRevision": 4}, nil)
	get(f.admin, 5, 2, true)
	closeAt(3, 409)
	f.request(reader.client, "PUT", review, 403, mine, nil)
	if _, err := f.app.db.Exec("DELETE FROM pages WHERE id=?", page.ID); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_review_settings_versions WHERE page_id=?", page.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("deleted page version: rows=%d err=%v", rows, err)
	}
}
