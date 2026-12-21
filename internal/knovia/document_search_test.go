package knovia

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestDocumentSearchTermsRankingAndFilters(t *testing.T) {
	f := setupFixture(t)
	exact := f.page(1, 0, "部署 日志")
	alias := f.page(1, 0, "值班手册")
	partial := f.page(1, 0, "部署 日志指南")
	mixed := f.page(1, 0, "部署手册")
	body := f.page(1, 0, "记录目录")
	separate := f.page(1, 0, "部署策略与日志")
	searchSpace := permissionScenarioSpace(f, "none")
	other := f.page(searchSpace.ID, 0, "部署 日志")
	f.request(f.admin, "PUT", alias.api()+"/aliases", 200, searchAliases{Aliases: []string{"部署　日志"}}, nil)
	f.request(f.admin, "PUT", mixed.api()+"/aliases", 200, searchAliases{Aliases: []string{"日志入口"}}, nil)
	f.request(f.admin, "PATCH", exact.api(), 200, map[string]string{"tags": "发布"}, nil)
	f.request(f.admin, "PATCH", alias.api(), 200, map[string]string{"tags": "发布计划"}, nil)
	late := strings.Repeat("这是背景。", 70) + "部署\n\t日志流程，先完成验收。"
	f.request(f.admin, "PUT", body.api(), 200, saveInput{Title: body.Title, HTML: "<p>部署日志流程</p>", Body: late}, nil)
	if _, err := f.app.db.Exec("UPDATE pages SET updated=1796806800+id"); err != nil {
		t.Fatal(err)
	}
	search := func(query, filters string, expected ...int64) []documentSearchHit {
		t.Helper()
		var hits []documentSearchHit
		f.request(f.admin, "GET", "/api/search?q="+url.QueryEscape(query)+filters, 200, nil, &hits)
		ids := make([]int64, len(hits))
		for i, hit := range hits {
			ids[i] = hit.ID
		}
		if !slices.Equal(ids, expected) {
			t.Fatalf("search %q %q returned %v, want %v", query, filters, ids, expected)
		}
		return hits
	}
	hits := search("部署 日志", "&space=1", exact.ID, alias.ID, separate.ID, partial.ID, mixed.ID, body.ID)
	if hits[1].Match.Source != "pageAlias" || hits[1].Match.Text != "部署 日志" {
		t.Fatalf("missing page alias context: %+v", hits[1].Match)
	}
	if last := hits[len(hits)-1]; last.Match.Source != "body" || !strings.Contains(last.Body, "部署 日志") || !strings.HasPrefix(last.Body, "…") {
		t.Fatalf("missing body snippet: %+v", last)
	}
	search(`"部署 日志"`, "&space=1", exact.ID, alias.ID, partial.ID, body.ID)
	search("“部署 日志” 验收", "", body.ID)
	search("部署 缺词", "")
	search("部署 日志", "&space=1&titleOnly=1", exact.ID, separate.ID, partial.ID)
	search("部署 日志", "&tag="+url.QueryEscape("发布"), exact.ID, alias.ID)
	search("部署 日志", "&exactTag=1&tag="+url.QueryEscape("发布"), exact.ID)
	search("部署 日志", "", other.ID, exact.ID, alias.ID, separate.ID, partial.ID, mixed.ID, body.ID)
}

func TestDocumentSearchAttachmentAliasesAndAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	group := permissionScenarioGroup(f, "交接组", reader)
	parent := f.page(space.ID, 0, "受限父页面")
	page := f.page(space.ID, parent.ID, "轮班安排")
	other := f.page(space.ID, 0, "独立文档")
	setPermissionRows(f, parent, "none")
	setPermissionRows(f, page, "none", pageGrant{Group: group, Role: "view"}, pageGrant{User: editor.id, Role: "edit"})
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "轮班 日历.txt", []byte("轮班资料")), &file)
	fileAliases := page.api() + "/files/" + file["id"] + "/aliases"
	var saved searchAliases
	f.request(editor.client, "PUT", page.api()+"/aliases", 200, searchAliases{Aliases: []string{"交班表", "  交班表　"}}, &saved)
	if !slices.Equal(saved.Aliases, []string{"交班表"}) {
		t.Fatalf("page alias duplicates were retained: %+v", saved)
	}
	f.request(editor.client, "PUT", fileAliases, 200, searchAliases{Aliases: []string{"  交接　Release  Notes", "交接 release notes"}}, &saved)
	if !slices.Equal(saved.Aliases, []string{"交接 Release Notes"}) {
		t.Fatalf("attachment alias was not normalized: %+v", saved)
	}
	var aliases struct {
		searchAliases
		Attachments []attachmentSearchAliases
	}
	f.request(editor.client, "GET", page.api()+"/aliases", 200, nil, &aliases)
	if !slices.Equal(aliases.Aliases, []string{"交班表"}) || len(aliases.Attachments) != 1 ||
		aliases.Attachments[0].ID != file["id"] || !slices.Equal(aliases.Attachments[0].Aliases, saved.Aliases) {
		t.Fatalf("wrong aliases for page and file: %+v", aliases)
	}
	for _, values := range [][]string{{""}, {"a\tb"}, {strings.Repeat("交", 101)}, make([]string, 21), nil} {
		f.request(editor.client, "PUT", fileAliases, 400, searchAliases{Aliases: values}, nil)
	}
	f.request(editor.client, "PUT", other.api()+"/files/"+file["id"]+"/aliases", 404, searchAliases{Aliases: []string{"串改"}}, nil)
	f.request(reader.client, "GET", page.api()+"/aliases", 404, nil, nil)
	f.request(reader.client, "PUT", fileAliases, 404, searchAliases{Aliases: []string{"串改"}}, nil)
	search := func(client *http.Client, query, filters string) []documentSearchHit {
		t.Helper()
		var hits []documentSearchHit
		f.request(client, "GET", "/api/search?q="+url.QueryEscape(query)+filters, 200, nil, &hits)
		return hits
	}
	if hits := search(reader.client, "日历", ""); len(hits) != 0 {
		t.Errorf("unfinished upload is searchable: %+v", hits)
	}
	link := `<p><a href="` + file["url"] + `">attachment</a></p>`
	addLink := func(target Page) {
		t.Helper()
		f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, Revision: target.Revision, Epoch: target.Epoch, HTML: link}, nil)
	}
	addLink(parent)
	if hits := search(reader.client, "release notes", ""); len(hits) != 0 {
		t.Errorf("private reference is searchable: %+v", hits)
	}
	addLink(page)
	hits := search(reader.client, `轮班 "release notes"`, "")
	if len(hits) != 1 || hits[0].ID != page.ID || hits[0].Title != page.Title || hits[0].Attachment == nil ||
		hits[0].Attachment.ID != file["id"] || hits[0].Attachment.Name != "轮班 日历.txt" ||
		hits[0].Match.Source != "attachmentAlias" || hits[0].Parent != 0 || !slices.Equal(hits[0].Path, []string{space.Name}) {
		t.Fatalf("missing attachment details or restricted path leaked: %+v", hits)
	}
	f.request(reader.client, "GET", file["url"]+"?download=1", 200, nil, nil)
	if hits = search(reader.client, "日历", "&kind=page"); len(hits) != 0 {
		t.Fatalf("page-only search returned attachments: %+v", hits)
	}
	if hits = search(editor.client, "日历", ""); len(hits) != 1 || hits[0].Match.Source != "attachmentName" {
		t.Fatalf("filename match was missing: %+v", hits)
	}
	permissionGroupMembership(f, group, reader, true)
	if hits = search(reader.client, "交接 release", ""); len(hits) != 0 {
		t.Fatalf("revoked user saw attachment: %+v", hits)
	}
	if hits = search(reader.client, "交班表", ""); len(hits) != 0 {
		t.Fatalf("revoked user saw page alias: %+v", hits)
	}
	f.request(reader.client, "GET", file["url"], 404, nil, nil)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{
		"action": "set", "name": "仅评论", "abilities": []string{"comment"},
	}, nil)
	setPermissionRows(f, page, "none", pageGrant{User: reader.id, Role: "set:1"}, pageGrant{User: editor.id, Role: "edit"})
	if hits = search(reader.client, "轮班", ""); len(hits) != 1 || hits[0].ID != page.ID || hits[0].Attachment != nil {
		t.Fatalf("reader without download should see the page only: %+v", hits)
	}
	if hits = search(reader.client, "交接 release", ""); len(hits) != 0 {
		t.Fatalf("attachment alias visible without download permission: %+v", hits)
	}
	f.request(reader.client, "GET", file["url"]+"?download=1", 404, nil, nil)
	f.request(reader.client, "GET", file["url"]+"?preview=1", 404, nil, nil)
	f.request(editor.client, "PUT", fileAliases, 200, searchAliases{Aliases: []string{}}, &saved)
	if hits = search(editor.client, "交接 release", ""); len(hits) != 0 || len(saved.Aliases) != 0 {
		t.Fatalf("deleted aliases remained searchable: %+v", hits)
	}
}
