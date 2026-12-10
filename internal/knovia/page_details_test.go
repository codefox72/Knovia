package knovia

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPageDetailsAndTagsRespectPageAccess(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("reader@example.test", "编辑乙", "reader secret")
	f.allowDefaultPages(2, "edit")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "reader@example.test", "password": "reader secret"}, nil)
	page := f.page(1, 0, "文档")
	related := f.page(1, 0, "关联文档")
	hidden := f.page(1, 0, "受限文档")
	partial := f.page(1, 0, "相似标签")
	link := func(p Page) string { return fmt.Sprintf(`<a href="/?page=%d">%s</a>`, p.ID, p.Title) }
	sectionLink := strings.Replace(link(related), `">`, `#heading">`, 1)
	f.request(f.admin, "PATCH", page.api(), 200, map[string]string{"tags": "旧标签, 工程计划"}, nil)
	f.request(f.admin, "PATCH", related.api(), 200, map[string]string{"tags": "工程计划,发布"}, nil)
	f.request(f.admin, "PATCH", partial.api(), 200, map[string]string{"tags": "发布计划"}, nil)
	f.request(f.admin, "PATCH", hidden.api(), 200, map[string]string{"tags": "保密标签"}, nil)
	f.request(f.admin, "PUT", hidden.api()+"/permissions", 200, map[string]any{
		"restricted": true, "grants": []pageGrant{{User: 2, Role: "none"}},
	}, nil)
	f.request(f.admin, "PUT", related.api(), 200, saveInput{Title: related.Title, HTML: link(page)}, nil)
	f.request(f.admin, "PUT", hidden.api(), 200, saveInput{Title: hidden.Title, HTML: link(page)}, nil)
	f.request(f.member, "PUT", page.api(), 200, saveInput{
		Title: page.Title, HTML: sectionLink + link(hidden) + link(page) + sectionLink, Body: "正文",
	}, nil)
	var details struct {
		Creator       struct{ Name string }
		LastUpdatedBy struct{ Name string }
		Incoming      []Page
		Outgoing      []Page
		Tags          []string
	}
	f.request(f.member, "GET", page.api()+"/details", 200, nil, &details)
	if details.Creator.Name != "管理员" || details.LastUpdatedBy.Name != "编辑乙" ||
		len(details.Incoming) != 1 || details.Incoming[0].ID != related.ID ||
		len(details.Outgoing) != 1 || details.Outgoing[0].ID != related.ID ||
		!reflect.DeepEqual(details.Tags, []string{"旧标签", "工程计划"}) {
		t.Fatalf("unexpected details: %+v", details)
	}
	f.request(f.member, "GET", hidden.api()+"/details", 404, nil, nil)
	var tags []string
	f.request(f.member, "GET", page.api()+"/tags", 200, nil, &tags)
	if !reflect.DeepEqual(tags, []string{"发布", "发布计划"}) {
		t.Fatalf("unexpected suggestions: %v", tags)
	}
	f.request(f.member, "PATCH", page.api()+"/tags", 200, map[string]string{"name": "  Release  Notes "}, &tags)
	f.request(f.admin, "PATCH", page.api()+"/tags", 200, map[string]string{"name": "发布"}, &tags)
	f.request(f.member, "PATCH", page.api()+"/tags", 200, map[string]string{"name": "RELEASE-NOTES"}, &tags)
	f.request(f.member, "PATCH", page.api()+"/tags", 200, map[string]any{"name": "旧标签", "remove": true}, &tags)
	if !reflect.DeepEqual(tags, []string{"工程计划", "release-notes", "发布"}) {
		t.Fatalf("tag changes were lost or duplicated: %v", tags)
	}
	f.request(f.member, "PATCH", page.api()+"/tags", 400, map[string]string{"name": "a,b"}, nil)
	f.request(f.member, "GET", page.api()+"/details", 200, nil, &details)
	if details.LastUpdatedBy.Name != "编辑乙" {
		t.Fatalf("tag changes changed last editor: %+v", details.LastUpdatedBy)
	}
	var hits []Page
	f.request(f.member, "GET", "/api/search?exactTag=1&tag=发布", 200, nil, &hits)
	if len(hits) != 2 {
		t.Fatalf("expected exact tag matches, got %v", hits)
	}
	f.request(f.admin, "PUT", page.api()+"/permissions", 200, map[string]any{
		"restricted": true, "grants": []pageGrant{{User: 2, Role: "view"}},
	}, nil)
	f.request(f.member, "GET", page.api()+"/details", 200, nil, nil)
	f.request(f.member, "PATCH", page.api()+"/tags", 404, map[string]string{"name": "读者写入"}, nil)
	f.request(browser(t), "GET", page.api()+"/details", 401, nil, nil)
	if strings.Contains(string(f.request(f.member, "GET", page.api()+"/backlinks", 200, nil, nil)), hidden.Title) {
		t.Fatal("legacy backlinks leaked a restricted page")
	}
}
