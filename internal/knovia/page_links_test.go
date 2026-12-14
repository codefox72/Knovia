package knovia

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAutomaticPageLinkTitlesAndHistoryFollowCurrentAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reader := addPermissionAccount(f, "reference-reader", space.ID)
	source := f.page(space.ID, 0, "来源")
	parent := f.page(space.ID, 0, "一级目录")
	target := f.page(space.ID, parent.ID, "相同标题")
	other := f.page(space.ID, 0, target.Title)
	outside := f.page(1, 0, target.Title)
	ref := fmt.Sprintf(`<span data-page-ref="%d"></span>`, target.ID)
	custom := fmt.Sprintf(`<a href="/?page=%d#heading">作者文字</a>`, target.ID)
	stale := strings.Replace(ref, "></span>", ` title="旧标题">`+target.Title+`</span>`, 1)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: "<p>甲" + stale + "乙" + custom + "</p>"}, &source)
	if !strings.Contains(source.HTML, ref) || strings.Contains(source.HTML, target.Title) {
		t.Fatal(source.HTML)
	}
	md := string(f.request(f.admin, "GET", source.api()+"/export?format=markdown&source=1", 200, nil, nil))
	if !strings.Contains(md, fmt.Sprintf("[](/?page=%d)", target.ID)) {
		t.Fatal(md)
	}
	var hits []documentSearchHit
	f.request(reader.client, "GET", fmt.Sprintf("/api/search?space=%d&titleOnly=1&q=相同标题", space.ID), 200, nil, &hits)
	if len(hits) != 2 || slices.ContainsFunc(hits, func(hit documentSearchHit) bool { return hit.ID == outside.ID }) || !slices.ContainsFunc(hits, func(hit documentSearchHit) bool {
		return hit.ID == target.ID && slices.Contains(hit.Path, parent.Title)
	}) {
		t.Fatal(hits)
	}
	f.request(f.admin, "PATCH", target.api(), 200, map[string]any{"title": "新标题", "parent": other.ID}, nil)
	ids := []int64{target.ID, 999999}
	var titles map[int64]string
	f.request(reader.client, "POST", "/api/page-link-titles", 200, ids, &titles)
	if len(titles) != 1 || titles[target.ID] != "新标题" {
		t.Fatal(titles)
	}
	history := func(client *http.Client) string {
		var versions []Version
		f.request(client, "GET", source.api()+"/history", 200, nil, &versions)
		if len(versions) == 0 {
			t.Fatal("missing snapshot")
		}
		return versions[0].HTML
	}
	if rendered := history(reader.client); !strings.Contains(rendered, ">新标题</a>") || !strings.Contains(rendered, "#heading") {
		t.Fatal(rendered)
	}
	f.request(f.admin, "PUT", target.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{User: reader.id, Role: "none"}}}, nil)
	titles = nil
	f.request(reader.client, "POST", "/api/page-link-titles", 200, ids, &titles)
	if len(titles) != 0 {
		t.Fatal(titles)
	}
	if rendered := history(reader.client); !strings.Contains(rendered, inaccessiblePageTitle) || !strings.Contains(rendered, "作者文字") || strings.Contains(rendered, "href=") || strings.Contains(rendered, "新标题") {
		t.Fatal(rendered)
	}
	f.request(reader.client, "GET", target.api(), 404, nil, nil)
	f.request(f.admin, "PATCH", target.api(), 200, map[string]bool{"deleted": true}, nil)
	if rendered := history(f.admin); strings.Contains(rendered, "href=") || !strings.Contains(rendered, inaccessiblePageTitle) {
		t.Fatal(rendered)
	}
	f.request(f.admin, "PATCH", source.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "GET", source.api(), 200, nil, &source)
	if !strings.Contains(source.HTML, inaccessiblePageTitle) || strings.Contains(source.HTML, "href=") {
		t.Fatal(source.HTML)
	}

}

func TestDraftPageReferencesEnterBacklinksOnPublication(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "reference-reviewer", space.ID)
	source := f.page(space.ID, 0, "来源")
	target := f.page(space.ID, 0, "目标")
	review := source.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	ref := fmt.Sprintf(`<p><span data-page-ref="%d"></span></p>`, target.ID)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"title": source.Title, "epoch": draft.Epoch, "revision": draft.Revision, "draftId": draft.DraftID, "html": ref}, &draft)
	backlinks := func(want int) {
		var details struct{ Incoming []linkedPage }
		f.request(reviewer.client, "GET", target.api()+"/details", 200, nil, &details)
		if len(details.Incoming) != want || want > 0 && details.Incoming[0].ID != source.ID {
			t.Fatal(details)
		}
	}
	backlinks(0)
	action := pageReviewAction{Action: "submit", DraftID: draft.DraftID, Revision: draft.Revision}
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/actions", 200, action, &status)
	backlinks(0)
	action.Action = "publish"
	action.Revision = status.Draft.Revision
	action.RoundID = status.Draft.Round.ID
	f.request(reviewer.client, "POST", review+"/actions", 200, action, nil)
	backlinks(1)
}

func TestCopiedAbsolutePageLinksAfterUpgradeAtPrefix(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reader := addPermissionAccount(f, "copied-links-reader", space.ID)
	target := f.page(space.ID, 0, "目标标题")
	old := f.page(space.ID, 0, "旧来源")
	pasted := f.page(space.ID, 0, "新粘贴")
	outside := f.page(space.ID, 0, "外站链接")
	if _, err := f.app.db.Exec(`UPDATE smtp_settings SET base_url='https://kb.example.test' WHERE singleton=1`); err != nil {
		t.Fatal(err)
	}
	anchor := func(address string) string {
		return fmt.Sprintf(`<a href="%s?page=%d#section">作者的说明</a>`, address, target.ID)
	}
	f.request(f.admin, "PUT", old.api(), 200, saveInput{Title: old.Title, HTML: anchor("https://KB.example.test:443/notes/")}, nil)
	external := []string{"https://elsewhere.test/notes/", "https://kb.example.test/another-app/", "https://kb.example.test/", "http://kb.example.test/notes/", "//kb.example.test/notes/", "https://kb.example.test:8081/notes/"}
	var externalHTML string
	for _, address := range external {
		externalHTML += anchor(address)
	}
	f.request(f.admin, "PUT", outside.api(), 200, saveInput{Title: outside.Title, HTML: externalHTML}, nil)
	// Older releases indexed only canonical relative links. Keep the actual immutable
	// documents across restart and replace the derived index with that old schema.
	if _, err := f.app.db.Exec(`DROP TABLE links; CREATE TABLE links(page_id INTEGER,target_id INTEGER,PRIMARY KEY(page_id,target_id))`); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), nil, Options{BasePath: "/notes"})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	api := func(p Page, suffix string) string { return "/notes" + p.api() + suffix }
	address := fmt.Sprintf("http://knovia.test:%d/notes/", 8000+f.generation)
	f.request(f.admin, "PUT", api(pasted, ""), 200, saveInput{Title: pasted.Title, HTML: strings.Replace(anchor(address), "?page=", "?p%61ge=", 1)}, nil)
	var details struct{ Incoming, Outgoing []linkedPage }
	f.request(reader.client, "GET", api(target, "/details"), 200, nil, &details)
	if len(details.Incoming) != 2 || slices.ContainsFunc(details.Incoming, func(p linkedPage) bool { return p.ID == outside.ID }) {
		t.Fatal(details.Incoming)
	}
	var backlinks []Page
	f.request(reader.client, "GET", api(target, "/backlinks"), 200, nil, &backlinks)
	if len(backlinks) != 2 {
		t.Fatal(backlinks)
	}
	history := func(p Page) string {
		var versions []Version
		f.request(reader.client, "GET", api(p, "/history"), 200, nil, &versions)
		if len(versions) == 0 {
			t.Fatal("expected snapshot")
		}
		return versions[0].HTML
	}
	for _, source := range []Page{old, pasted} {
		if html := history(source); !strings.Contains(html, `href="/?page=`) || !strings.Contains(html, "#section") {
			t.Fatal(html)
		}
	}
	f.request(f.admin, "PUT", api(target, "/permissions"), 200, map[string]any{"restricted": true, "grants": []pageGrant{{User: reader.id, Role: "none"}}}, nil)
	for _, source := range []Page{old, pasted} {
		if html := history(source); strings.Contains(html, "href=") || !strings.Contains(html, "作者的说明") {
			t.Fatal(html)
		}
		f.request(reader.client, "GET", api(source, "/details"), 200, nil, &details)
		if len(details.Outgoing) != 0 {
			t.Fatal(details.Outgoing)
		}
	}
	for _, address := range external {
		if !strings.Contains(history(outside), address) {
			t.Fatal(address)
		}
	}
}
