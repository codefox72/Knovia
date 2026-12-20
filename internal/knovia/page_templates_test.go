package knovia

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const templateLibraryPath = "/api/spaces/1/templates"

type libraryRecord struct {
	ID, Revision, Version int64
	Draft                 struct {
		Name, Title, Body string
		Source            int64
	}
	Preview struct{ Title, HTML string }
}

func templateDraft() map[string]any {
	return map[string]any{"name": "值班手册", "title": "{{日期}} {{系统}}", "body": "## {{系统}}\n{{当前用户}} {{空间名称}} {{区域}}\n- {{系统}}", "fields": []map[string]any{
		{"label": "系统", "required": true, "limit": 40},
		{"label": "区域", "default": "东区", "limit": 10},
	}}
}

func (f *fixture) changeTemplate(action string, record libraryRecord, draft any, status int) libraryRecord {
	f.t.Helper()
	var out libraryRecord
	f.request(f.admin, "PUT", templateLibraryPath, status, map[string]any{"action": action, "id": record.ID, "revision": record.Revision, "userId": 1, "draft": draft}, &out)
	return out
}

func TestTemplateLibraryLifecycle(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	library := fmt.Sprintf("%s?userId=%d", templateLibraryPath, m)
	draft := templateDraft()
	r := f.changeTemplate("draft", libraryRecord{}, draft, 200)
	if r.ID == 0 || r.Version != 0 || r.Revision == 0 || !strings.Contains(r.Preview.HTML, "东区") {
		t.Fatal(r)
	}
	f.request(f.member, "GET", library+"&manage=1", 404, nil, nil)
	f.request(f.member, "GET", library+"&edit=1", 404, nil, nil)
	f.request(f.member, "PUT", templateLibraryPath, 404, map[string]any{"userId": m, "action": "publish", "id": r.ID, "revision": r.Revision}, nil)
	if data := f.request(f.member, "GET", library, 200, nil, nil); strings.TrimSpace(string(data)) != "[]" {
		t.Fatal(string(data))
	}
	f.changeTemplate("draft", libraryRecord{}, draft, 409)
	live := f.changeTemplate("publish", r, nil, 200)
	f.changeTemplate("publish", r, nil, 409)
	if live.Version == 0 {
		t.Fatal(live)
	}
	draft["body"] = "草稿机密"
	next := f.changeTemplate("draft", live, draft, 200)
	if next.Version != live.Version {
		t.Fatal(next)
	}
	data := string(f.request(f.member, "GET", library, 200, nil, nil))
	if strings.Contains(data, "机密") || strings.Contains(data, "revision") || !strings.Contains(data, "东区") {
		t.Fatal(data)
	}
	values := map[string]string{"系统": "<img src=x> 订单"}
	cmd := map[string]any{"template": fmt.Sprintf("custom:%d", live.ID), "version": live.Version, "space": 1, "userId": m, "values": values}
	var plan, result, replay templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	date := time.Now().In(time.FixedZone("UTC+8", 8*3600)).Format(time.DateOnly)
	if len(plan.Pages) != 1 || plan.Pages[0].Title != date+" "+values["系统"] || !strings.Contains(plan.Pages[0].HTML, "成员 知识库 东区") || strings.Count(plan.Pages[0].HTML, "&lt;img") != 2 || strings.Contains(plan.Pages[0].HTML, "<img") {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	f.request(f.member, "POST", templatePath, 201, cmd, &result)
	f.request(f.member, "POST", templatePath, 200, cmd, &replay)
	if result.Root != replay.Root || result.Root == 0 {
		t.Fatal(result, replay)
	}
	var version, events int64
	if err := f.app.db.QueryRow("SELECT version FROM template_instances WHERE root_id=?", result.Root).Scan(&version); err != nil || version != live.Version {
		t.Fatal(err, version)
	}
	delete(cmd, "token")
	values["系统"] = "监控"
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	newer := f.changeTemplate("publish", next, nil, 200)
	if newer.Version <= live.Version {
		t.Fatal(newer)
	}
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	cmd["version"] = newer.Version
	delete(cmd, "token")
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if !strings.Contains(plan.Pages[0].HTML, "草稿机密") {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	f.changeTemplate("disable", newer, nil, 200)
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	var page Page
	f.request(f.member, "GET", Page{ID: result.Root}.api(), 200, nil, &page)
	if strings.Contains(page.HTML, "草稿机密") || !strings.Contains(page.HTML, "订单") {
		t.Fatal(page.HTML)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action LIKE 'space.templates.%' AND result='success' AND space_id=1 AND actor_id=1").Scan(&events); err != nil || events != 5 {
		t.Fatal(err, events)
	}
}

func TestTemplateLibraryValidationAndScope(t *testing.T) {
	f := setupFixture(t)
	for _, body := range []string{"{{system.run()}}", "{{未定义}}", "{{日期", "{{日期}}}", "{{{{日期}}}}"} {
		bad := templateDraft()
		bad["body"] = body
		f.changeTemplate("draft", libraryRecord{}, bad, 400)
	}
	for _, label := range []string{"a.b()", "日期", "当前用户", "空间名称", "系统"} {
		bad := templateDraft()
		bad["fields"].([]map[string]any)[1]["label"] = label
		f.changeTemplate("draft", libraryRecord{}, bad, 400)
	}
	draft := templateDraft()
	draft["body"] = "# {{系统}}\n<a href=\"/files/1\">link</a>"
	d := f.changeTemplate("draft", libraryRecord{}, draft, 200)
	live := f.changeTemplate("publish", d, nil, 200)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	cmd := map[string]any{"template": fmt.Sprintf("custom:%d", live.ID), "version": live.Version, "space": 1, "userId": m}
	for _, values := range []map[string]string{nil, {"系统": " "}, {"系统": "{{日期}}"}, {"系统": strings.Repeat("a", 41)}, {"系统": "ok", "extra": "!"}, {"系统": "test\nnewline"}} {
		cmd["values"] = values
		f.request(f.member, "POST", templatePath+"/preview", 400, cmd, nil)
	}
	cmd["values"] = map[string]string{"系统": "- @张三"}
	var plan templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if strings.Contains(plan.Pages[0].HTML, "<a ") || !strings.Contains(plan.Pages[0].HTML, "&lt;a ") {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	if _, err := f.app.db.Exec("UPDATE spaces SET default_role='view'"); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 404, cmd, nil)
	f.request(f.member, "GET", fmt.Sprintf("%s?userId=%d", templateLibraryPath, m), 404, nil, nil)
	var other Space
	f.request(f.member, "POST", "/api/spaces", 201, map[string]string{"name": "隔离"}, &other)
	path := fmt.Sprintf("/api/spaces/%d/templates", other.ID)
	f.request(f.admin, "GET", path+"?userId=1&manage=1", 404, nil, nil)
	f.request(f.member, "GET", fmt.Sprintf("%s?userId=%d&edit=%d", path, m, live.ID), 404, nil, nil)
	delete(cmd, "token")
	cmd["space"] = other.ID
	f.request(f.member, "POST", templatePath+"/preview", 409, cmd, nil)
}

func TestTemplateLibrarySourceAndAtomicPublish(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "正式标题")
	f.request(f.admin, "PUT", p.api(), 200, map[string]any{"title": p.Title, "html": "<h2>标题</h2><p>第一段</p>", "revision": p.Revision, "epoch": p.Epoch}, nil)
	path := fmt.Sprintf("%s?userId=1&source=%d", templateLibraryPath, p.ID)
	var record libraryRecord
	f.request(f.admin, "GET", path, 200, nil, &record)
	if record.Draft.Source != p.ID || record.Draft.Title != p.Title || !strings.Contains(record.Draft.Body, "第一段") {
		t.Fatal(record)
	}
	d := f.changeTemplate("draft", libraryRecord{}, map[string]any{"name": "源", "title": "标题", "body": record.Draft.Body, "source": p.ID}, 200)
	if _, err := f.app.db.Exec("INSERT INTO page_restrictions VALUES(?)", p.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.changeTemplate("publish", d, nil, 404)
	if _, err := f.app.db.Exec("DELETE FROM page_restrictions; CREATE TRIGGER reject_template_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit failed'); END"); err != nil {
		t.Fatal(err)
	}
	f.changeTemplate("publish", d, nil, 500)
	f.request(f.admin, "GET", templateLibraryPath+"?userId=1&edit=1", 200, nil, &record)
	if record.Version != 0 || record.Revision != d.Revision {
		t.Fatal(record)
	}
}

func TestTemplateLibraryCanDisableAfterRename(t *testing.T) {
	f := setupFixture(t)
	d := f.changeTemplate("draft", libraryRecord{}, map[string]any{"name": "静态", "title": "{{space}} {{space}} {{space}} {{date}}", "body": "{{user}}"}, 200)
	live := f.changeTemplate("publish", d, nil, 200)
	var listing []map[string]any
	f.request(f.admin, "GET", templateLibraryPath+"?userId=1", 200, nil, &listing)
	if len(listing) != 1 || listing[0]["name"] != "静态" {
		t.Fatal(listing)
	}
	cmd := map[string]any{"space": 1, "userId": 1, "template": "custom:1", "version": live.Version}
	var plan templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &plan)
	if !strings.Contains(plan.Pages[0].HTML, "管理员") {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	// An unchanged text revision still invalidates old creation previews.
	second := f.changeTemplate("draft", live, map[string]any{"name": "静态", "title": "{{space}} {{space}} {{space}} {{date}}", "body": "{{user}}"}, 200)
	newer := f.changeTemplate("publish", second, nil, 200)
	f.request(f.admin, "POST", templatePath, 409, cmd, nil)
	if _, err := f.app.db.Exec("UPDATE spaces SET name=?", strings.Repeat("S", 80)); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", templateLibraryPath+"?userId=1&edit=1", 200, nil, nil)
	f.changeTemplate("disable", newer, nil, 200)
}

func TestTemplateLibraryRejectsRichSource(t *testing.T) {
	for _, source := range []string{`<p><a href="/?page=12">private</a></p>`, `<span data-mention="2">@member</span>`, `<div data-kind="sync">internal</div>`, `<img src="/files/secret">`} {
		if text, err := templateSourceText(source); err == nil || text != "" {
			t.Fatalf("%s => %q %v", source, text, err)
		}
	}
}
