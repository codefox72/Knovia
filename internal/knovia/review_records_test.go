package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardReviewKeepsOnlySubmittedSnapshotsAndPrivateFiles(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "discard-author", space.ID)
	reviewer := addPermissionAccount(f, "discard-reviewer", space.ID)
	other := addPermissionAccount(f, "discard-other", space.ID)
	page := f.page(space.ID, 0, "正式证书")
	review := page.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": reviewer.id}, nil)
	var state pageReviewStatus
	newDraft := func() {
		state = pageReviewStatus{}
		f.request(author.client, "POST", review+"/draft", 201, nil, &state)
	}
	act := func(client *http.Client, action string, code int, note string) {
		in := pageReviewAction{Action: action, DraftID: state.Draft.ID, Revision: state.Draft.Revision, Note: note}
		var updated pageReviewStatus
		f.request(client, "POST", review+"/actions", code, in, &updated)
		if code == 200 {
			state = updated
		}
	}
	upload := func(name string) map[string]string {
		var file map[string]string
		f.request(author.client, "POST", fmt.Sprintf("%s/draft/files?draftId=%d", review, state.Draft.ID), 201, uploadBody(t, name, []byte(name)), &file)
		return file
	}
	save := func(title, html string) {
		var doc reviewDraftPage
		f.request(author.client, "GET", review+"/draft", 200, nil, &doc)
		f.request(author.client, "PUT", review+"/draft", 200, map[string]any{"draftId": doc.DraftID, "revision": doc.Revision, "epoch": doc.Epoch, "title": title, "html": html, "body": title}, nil)
		f.request(author.client, "GET", review, 200, nil, &state)
	}
	newDraft()
	scratchID := state.Draft.ID
	temporary := upload("scratch.txt")
	act(other.client, "discard", 403, "")
	act(author.client, "discard", 200, "")
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_review_drafts WHERE id=?", scratchID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unsent draft remained: %d (%v)", count, err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "uploads", temporary["id"])); !os.IsNotExist(err) {
		t.Fatalf("scratch attachment left on disk: %v", err)
	}
	newDraft()
	id := state.Draft.ID
	kept := upload("送审附件.txt")
	save("送审时的标题", `<p><a href="`+kept["url"]+`">提交快照</a></p>`)
	act(author.client, "submit", 200, "请核对有效期")
	round := state.Draft.Round.ID
	act(author.client, "discard", 409, "")
	act(reviewer.client, "return", 200, "缺少签章")
	unsubmitted := upload("未送审的替换附件.txt")
	save("撤回后的私有编辑", `<p><a href="`+unsubmitted["url"]+`">后续编辑</a></p>`)
	act(author.client, "discard", 400, "")
	act(author.client, "discard", 200, "延期申请已取消")
	if state.HasDraft || !state.CanCreate {
		t.Fatalf("discard disabled policy or blocked new drafts: %+v", state)
	}
	var official Page
	f.request(author.client, "GET", page.api(), 200, nil, &official)
	if official.Revision != page.Revision || official.Title != page.Title || !official.ReviewEnabled {
		t.Fatal("discard modified formal page")
	}
	var records []reviewRecord
	f.request(author.client, "GET", review+"/records", 200, nil, &records)
	if len(records) != 1 || records[0].State != "abandoned" || records[0].Title != "送审时的标题" || records[0].Reason != "延期申请已取消" {
		t.Fatalf("incorrect record: %+v", records)
	}
	detail := fmt.Sprintf("%s/records/%d", review, id)
	compare := fmt.Sprintf("%s/compare?draftId=%d&roundId=%d", review, id, round)
	f.request(reviewer.client, "GET", detail, 200, nil, nil)
	f.request(other.client, "GET", detail, 404, nil, nil)
	f.request(other.client, "GET", compare, 404, nil, nil)
	f.request(reviewer.client, "GET", kept["url"], 200, nil, nil)
	f.request(other.client, "GET", kept["url"], 404, nil, nil)
	f.request(author.client, "GET", unsubmitted["url"], 404, nil, nil)
	f.request(browser(t), "GET", kept["url"], 401, nil, nil)
	newDraft()
	f.request(author.client, "GET", fmt.Sprintf("%s/draft?draftId=%d", review, id), 404, nil, nil)
	act(author.client, "discard", 200, "")
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 1, "enabled": false}, nil)
	f.request(author.client, "GET", page.api(), 200, nil, &official)
	if !official.HasReviewRecords {
		t.Fatal("records lost when review was disabled")
	}
	var comparison struct{ After Page }
	f.request(reviewer.client, "GET", compare, 200, nil, &comparison)
	if comparison.After.Title != "送审时的标题" || !strings.Contains(comparison.After.HTML, kept["url"]) {
		t.Fatalf("incorrect submitted snapshot: %+v", comparison.After)
	}
	setPermissionRows(f, page, "edit", pageGrant{User: reviewer.id, Role: "view"})
	f.request(reviewer.client, "GET", detail, 404, nil, nil)
	f.request(reviewer.client, "GET", kept["url"], 404, nil, nil)
}

func TestReviewUpgradePreservesLegacyPendingSubmission(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	p := f.page(1, 0, "升级前的正式版")
	// Recreate only the legacy review tables in this isolated fixture.
	staging := f.app.db
	for _, stmt := range []string{
		"DROP TABLE page_review_alert_rounds", "DROP TABLE page_review_round_votes", "DROP TABLE page_review_rounds",
		"DROP TABLE page_review_draft_members", "DROP TABLE page_review_reviewers", "ALTER TABLE page_review_settings DROP COLUMN mode",
		"ALTER TABLE page_review_settings DROP COLUMN duration",
		"CREATE TABLE page_review_reviewers(page_id INTEGER PRIMARY KEY REFERENCES page_review_settings(page_id) ON DELETE CASCADE,user_id INTEGER NOT NULL REFERENCES users(id))",
		"DROP INDEX page_review_active_draft", "ALTER TABLE page_review_drafts DROP COLUMN abandoned_at",
		"ALTER TABLE page_review_drafts DROP COLUMN abandoned_by", "ALTER TABLE page_review_drafts DROP COLUMN abandon_reason",
		"ALTER TABLE page_review_drafts DROP COLUMN initiator_id",
		"CREATE UNIQUE INDEX page_review_active_draft ON page_review_drafts(page_id) WHERE state<>'published'",
	} {
		if _, err := staging.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := staging.Exec("INSERT INTO page_review_settings VALUES(?)", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := staging.Exec("INSERT INTO page_review_reviewers VALUES(?,?)", p.ID, member); err != nil {
		t.Fatal(err)
	}
	var draft int64
	if err := staging.QueryRow(`INSERT INTO page_review_drafts(page_id,author_id,reviewer_id,state,base_revision,revision,epoch,title,html,body,yjs) VALUES(?,1,?,'pending',?,2,1,'送审旧稿','<p>待审</p>','待审','') RETURNING id`, p.ID, member, p.Revision).Scan(&draft); err != nil {
		t.Fatal(err)
	}
	if _, err := staging.Exec("INSERT INTO page_review_alerts(user_id,page_id,actor_id,kind,draft_id) VALUES(?,?,1,'reviewRequest',?)", member, p.ID, draft); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var settings struct{ DraftMembers []reviewPerson }
	f.request(f.admin, "GET", p.api()+"/review/settings", 200, nil, &settings)
	if settings.DraftMembers == nil || len(settings.DraftMembers) != 0 {
		t.Fatalf("unexpected upgraded draft members: %+v", settings.DraftMembers)
	}
	var state pageReviewStatus
	f.request(f.member, "GET", p.api()+"/review", 200, nil, &state)
	if state.Draft == nil || !state.Draft.CanReview || state.Draft.Round == nil || state.Draft.Round.Mode != "any" || len(state.Draft.Round.Reviewers) != 1 {
		t.Fatalf("upgrade lost pending review: %+v", state)
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_review_alert_rounds").Scan(&n); err != nil || n != 1 {
		t.Fatalf("unmapped review notification: %d %v", n, err)
	}
	if err := upgradeReviewAbandonment(f.app.db); err != nil {
		t.Fatal(err)
	}
	if err := upgradePageReviewRounds(f.app.db); err != nil {
		t.Fatal(err)
	}
	if err := f.app.db.QueryRow("SELECT id FROM page_review_rounds WHERE draft_id=? AND id<>?", draft, state.Draft.Round.ID).Scan(&n); err != sql.ErrNoRows {
		t.Fatalf("duplicate migration: %v", err)
	}
}
