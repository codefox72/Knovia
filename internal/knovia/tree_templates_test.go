package knovia

import (
	"fmt"
	"strings"
	"testing"
)

const directoryLibrary = "/api/spaces/1/directory-templates"
const spaceLibrary = "/api/space-templates"

type treeRecord struct {
	ID, Version, Revision int64
	Disabled              bool
	Preview               templateResponse
}

func (f *fixture) changeTree(path, action string, record treeRecord, draft any, status int) treeRecord {
	f.t.Helper()
	var out treeRecord
	f.request(f.admin, "PUT", path, status, map[string]any{"userId": 1, "action": action, "id": record.ID, "revision": record.Revision, "draft": draft}, &out)
	return out
}

func TestTemplateDirectoryDraftBindingAndSelection(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	page := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, templateDraft(), 200), nil, 200)
	bound := map[string]any{"depth": 1, "pageId": page.ID, "version": page.Version, "tags": "说明,说明, Beta"}
	draft := map[string]any{"name": "交付", "nodes": []map[string]any{
		{"title": "{{系统}} 交付", "body": "# {{区域}}"}, bound,
		{"title": "测试", "depth": 1, "optional": true},
		{"title": "测试报告", "depth": 2},
		{"title": "交接 {{系统}}", "depth": 1},
	}}
	d := f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 200)
	if d.ID < 1 || d.Version != 0 || len(d.Preview.Pages) != 5 || d.Preview.Pages[0].Title != "系统 交付" {
		t.Fatal(d)
	}
	path := fmt.Sprintf("%s?userId=%d", directoryLibrary, member)
	f.request(f.member, "GET", path+"&manage", 404, nil, nil)
	f.request(f.member, "PUT", directoryLibrary, 404, map[string]any{"userId": member, "action": "publish", "revision": d.Revision, "id": d.ID}, nil)
	if data := f.request(f.member, "GET", path, 200, nil, nil); strings.TrimSpace(string(data)) != "[]" {
		t.Fatal(string(data))
	}
	live := f.changeTree(directoryLibrary, "publish", d, nil, 200)
	f.changeTree(directoryLibrary, "publish", d, nil, 409)
	draft["name"] = "秘密草稿"
	next := f.changeTree(directoryLibrary, "draft", live, draft, 200)
	draft["name"] = "交付"
	f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 409)
	var rows []struct {
		Name     string
		Version  int64
		Fields   []struct{ Label string }
		Branches []struct {
			Title    string
			Optional bool
		}
	}
	data := string(f.request(f.member, "GET", path, 200, nil, &rows))
	if len(rows) != 1 || rows[0].Name != "交付" || rows[0].Version != live.Version || len(rows[0].Fields) != 2 || len(rows[0].Branches) != 5 || !rows[0].Branches[2].Optional || strings.Contains(data, "秘密") || strings.Contains(data, "revision") || strings.Contains(data, "pageId") || strings.Contains(data, "body") {
		t.Fatal(data)
	}
	updated := templateDraft()
	updated["body"] = "新版"
	replacement := f.changeTemplate("publish", f.changeTemplate("draft", page, updated, 200), nil, 200)
	f.changeTree(directoryLibrary, "publish", next, nil, 409)
	cmd := map[string]any{"userId": member, "space": 1, "template": fmt.Sprintf("directory:%d", d.ID), "version": live.Version}
	f.request(f.member, "POST", templatePath+"/preview", 400, cmd, nil)
	cmd["values"] = map[string]string{"系统": "<Alpha>"}
	for _, bad := range [][]string{{"0"}, {"3"}, {"5"}, {"2", "2"}, {"02"}} {
		cmd["skip"] = bad
		f.request(f.member, "POST", templatePath+"/preview", 400, cmd, nil)
	}
	cmd["skip"] = []string{"2"}
	var plan, out, retry templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if len(plan.Pages) != 3 || strings.Contains(plan.Pages[0].HTML, "测试") || plan.Pages[0].Title != "<Alpha> 交付" || !strings.Contains(plan.Pages[1].HTML, "成员 知识库 东区") || !strings.Contains(plan.Pages[1].HTML, "&lt;Alpha&gt;") || plan.Pages[1].Tags != "说明,Beta" {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	delete(cmd, "skip")
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	cmd["skip"] = []string{"2"}
	f.request(f.member, "POST", templatePath, 201, cmd, &out)
	f.request(f.member, "POST", templatePath, 200, cmd, &retry)
	var p Page
	f.request(f.member, "GET", Page{ID: out.Root}.api(), 200, nil, &p)
	if retry.Root != out.Root || out.Root < 1 || strings.Count(p.HTML, "?page=") != 2 || !strings.Contains(p.HTML, fmt.Sprintf("?page=%d", out.Root+2)) || strings.Contains(p.HTML, "测试") {
		t.Fatal(out, retry, p)
	}
	delete(cmd, "token")
	f.request(f.member, "POST", templatePath+"/preview", 409, cmd, nil)
	cmd["name"] = "Second"
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	bound["version"] = replacement.Version
	newer := f.changeTree(directoryLibrary, "publish", f.changeTree(directoryLibrary, "draft", next, draft, 200), nil, 200)
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	cmd["version"] = newer.Version
	delete(cmd, "token")
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if !strings.Contains(plan.Pages[1].HTML, "新版") || plan.Pages[0].Title != "Second" {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	f.changeTree(directoryLibrary, "disable", newer, nil, 200)
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	if data := f.request(f.member, "GET", path, 200, nil, nil); strings.TrimSpace(string(data)) != "[]" {
		t.Fatal(string(data))
	}
}

func TestTemplateSpaceIndependentStarters(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	path := fmt.Sprintf("%s?userId=%d", spaceLibrary, member)
	f.request(f.member, "GET", path+"&manage", 403, nil, nil)
	f.request(f.member, "PUT", spaceLibrary, 403, map[string]any{"userId": member, "action": "draft"}, nil)
	draft := map[string]any{"name": "园区运维", "nodes": []map[string]any{{"title": "{{space}} 值班", "tags": "值班"}, {"depth": 1, "starter": "值班手册", "tags": "值班,手册"}, {"title": "应急", "optional": true}},
		"starterPages":       []any{templateDraft()},
		"starterDirectories": []any{map[string]any{"name": "巡检", "nodes": []map[string]any{{"title": "{{系统}} 上线"}, {"depth": 1, "starter": "值班手册"}}}},
	}
	d := f.changeTree(spaceLibrary, "draft", treeRecord{}, draft, 200)
	published := f.changeTree(spaceLibrary, "publish", d, nil, 200)
	f.changeTree(spaceLibrary, "draft", treeRecord{}, draft, 409)
	cmd := map[string]any{"template": fmt.Sprintf("space:%d", d.ID), "version": published.Version, "userId": member, "name": "运维一组", "skip": []string{"2"}, "values": map[string]string{"系统": "采购"}}
	var plan struct {
		templateResponse
		Visibility, DefaultRole          string
		Sharing                          bool
		StarterPages, StarterDirectories []string
	}
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if len(plan.Pages) != 2 || plan.Pages[0].Title != "运维一组 值班" || !strings.Contains(plan.Pages[1].HTML, "成员 运维一组 东区") || plan.Visibility != "private" || plan.DefaultRole != "view" || plan.Sharing || strings.Join(plan.StarterPages, "") != "值班手册" || strings.Join(plan.StarterDirectories, "") != "巡检" {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	run := func(query string) {
		t.Helper()
		if _, err := f.app.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	run("UPDATE workspace_settings SET members_can_create_spaces=0")
	f.request(f.member, "GET", path, 403, nil, nil)
	f.request(f.member, "POST", templatePath, 403, cmd, nil)
	run("UPDATE workspace_settings SET members_can_create_spaces=1; CREATE TRIGGER starter_failure BEFORE INSERT ON page_tag_links BEGIN SELECT RAISE(ABORT,'no tag index'); END")
	f.request(f.member, "POST", templatePath, 500, cmd, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM spaces)+(SELECT count(*) FROM pages)+(SELECT count(*) FROM page_templates)+(SELECT count(*) FROM template_instances)+(SELECT count(*) FROM storage_objects WHERE kind='reserved')").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	run("DROP TRIGGER starter_failure")
	var first, second templateResponse
	f.request(f.member, "POST", templatePath, 201, cmd, &first)
	delete(cmd, "token")
	cmd["name"] = "运维二组"
	cmd["visibility"] = "approval"
	cmd["defaultRole"] = "edit"
	cmd["introduction"] = "不同介绍"
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	f.request(f.member, "POST", templatePath, 201, cmd, &second)
	f.changeTree(spaceLibrary, "disable", published, nil, 200)
	if first.Space == second.Space || first.Space < 2 {
		t.Fatal(first, second)
	}
	var firstPageID, firstDirID int64
	for _, created := range []templateResponse{first, second} {
		id := created.Space
		if err := f.app.db.QueryRow("SELECT count(*) FROM page_tag_links JOIN pages ON page_id=id WHERE space_id=?", id).Scan(&n); err != nil || n != 3 {
			t.Fatal(err, n)
		}
		if err := f.app.db.QueryRow("SELECT count(*) FROM space_memberships WHERE space_id=? AND user_id<>?", id, member).Scan(&n); err != nil || n != 0 {
			t.Fatal(err, n)
		}
		var pages, dirs []struct {
			ID, Version, Revision int64
			Name                  string
		}
		pagePath := fmt.Sprintf("/api/spaces/%d/templates", id)
		f.request(f.member, "GET", fmt.Sprintf("%s?userId=%d&manage", pagePath, member), 200, nil, &pages)
		f.request(f.member, "GET", fmt.Sprintf("/api/spaces/%d/directory-templates?userId=%d", id, member), 200, nil, &dirs)
		if len(pages) != 1 || pages[0].Name != "值班手册" || pages[0].ID == firstPageID || len(dirs) != 1 || dirs[0].Name != "巡检" || dirs[0].ID == firstDirID {
			t.Fatal(pages, dirs)
		}
		firstPageID, firstDirID = pages[0].ID, dirs[0].ID
		f.request(f.member, "PUT", pagePath, 200, map[string]any{"userId": member, "id": firstPageID, "revision": pages[0].Revision, "action": "disable"}, nil)
		var sample templateResponse
		f.request(f.member, "POST", templatePath+"/preview", 200, map[string]any{"userId": member, "space": id, "template": fmt.Sprintf("directory:%d", firstDirID), "version": dirs[0].Version, "values": map[string]string{"系统": "新系统"}}, &sample)
		if len(sample.Pages) != 2 || sample.Pages[0].Title != "新系统 上线" || !strings.Contains(sample.Pages[1].HTML, "新系统") {
			t.Fatal(sample)
		}
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE space_id=0 AND object_type='spaceTemplate' AND result='success' AND object_id=?", d.ID).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	var spaces []Space
	f.request(f.member, "GET", "/api/spaces", 200, nil, &spaces)
	if len(spaces) != 2 {
		t.Fatal(spaces)
	}
	for _, sp := range spaces {
		if !sp.Manageable || sp.Sharing || sp.ID == first.Space && (sp.DefaultRole != "view" || sp.Visibility != "private") || sp.ID == second.Space && (sp.DefaultRole != "edit" || sp.Visibility != "approval" || sp.Introduction != "不同介绍") {
			t.Fatal(sp)
		}
	}
}

func TestTemplateTreeRejectsInvalidBindingsAndNodes(t *testing.T) {
	f := setupFixture(t)
	page := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, templateDraft(), 200), nil, 200)
	bound := map[string]any{"pageId": page.ID, "version": page.Version}
	for _, nodes := range []any{
		[]any{}, []any{map[string]any{"title": "A", "depth": 1}}, []any{map[string]any{"title": "A", "optional": true}},
		[]any{map[string]any{"title": "A"}, map[string]any{"title": "B", "depth": 2}},
		[]any{map[string]any{"title": "A"}, map[string]any{"title": "B"}},
		[]any{map[string]any{"title": "A", "body": "{{missing}}"}},
		[]any{map[string]any{"title": "A", "tags": "bad\nname"}},
		[]any{map[string]any{"title": "A", "body": "/files/" + strings.Repeat("a", 64)}},
		[]any{map[string]any{"title": "A", "starter": "private"}},
		[]any{map[string]any{"title": "A", "pageId": page.ID, "version": page.Version, "body": "override"}},
	} {
		f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "bad", "nodes": nodes}, 400)
	}
	f.changeTree(spaceLibrary, "draft", treeRecord{}, map[string]any{"name": "private", "nodes": []any{bound}}, 400)
	f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "conflict", "fields": []any{map[string]any{"label": "系统", "limit": 10}}, "nodes": []any{bound}}, 400)
	invalid := templateDraft()
	invalid["source"] = 1
	for _, pages := range []any{[]any{invalid}, []any{templateDraft(), templateDraft()}} {
		f.changeTree(spaceLibrary, "draft", treeRecord{}, map[string]any{"name": "private", "nodes": []any{map[string]any{"title": "T"}}, "starterPages": pages}, 400)
	}
	f.request(f.admin, "GET", "/api/spaces/0/directory-templates?userId=1&manage", 404, nil, nil)
	var other Space
	f.request(f.admin, "POST", "/api/spaces", 201, map[string]string{"name": "隔离"}, &other)
	path := fmt.Sprintf("/api/spaces/%d/directory-templates", other.ID)
	f.changeTree(path, "draft", treeRecord{}, map[string]any{"name": "隔离", "nodes": []any{bound}}, 409)
	draft := map[string]any{"name": "隔离", "nodes": []any{map[string]any{"title": "title", "tags": "label"}}}
	d := f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 200)
	f.changeTree(path, "draft", treeRecord{}, draft, 200)
	f.request(f.admin, "GET", fmt.Sprintf("%s?userId=1&edit=%d", path, d.ID), 404, nil, nil)
	if _, err := f.app.db.Exec("CREATE TRIGGER stop_tree BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit failed'); END"); err != nil {
		t.Fatal(err)
	}
	f.changeTree(directoryLibrary, "publish", d, nil, 500)
	if _, err := f.app.db.Exec("DROP TRIGGER stop_tree"); err != nil {
		t.Fatal(err)
	}
	live := f.changeTree(directoryLibrary, "publish", d, nil, 200)
	cmd := map[string]any{"userId": 1, "version": live.Version, "template": fmt.Sprintf("directory:%d", live.ID), "space": other.ID}
	f.request(f.admin, "POST", templatePath+"/preview", 409, cmd, nil)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	cmd["space"] = 1
	cmd["userId"] = m
	var plan templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Limited','','["read","create"]'); UPDATE spaces SET default_role='set:99' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 400, cmd, nil)
}

func TestTemplateOpsStarters(t *testing.T) {
	for _, lang := range []string{"zh-CN", "zh-TW", "en"} {
		t.Run(lang, func(t *testing.T) {
			f := setupLanguageFixture(t, lang)
			cmd := map[string]any{"userId": 1, "name": "A", "template": "ops"}
			var plan struct {
				templateResponse
				StarterPages, StarterDirectories []string
			}
			f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &plan)
			if len(plan.Pages) != 6 || len(plan.StarterPages) != 2 || len(plan.StarterDirectories) != 1 {
				t.Fatal(plan)
			}
			cmd["token"] = plan.Token
			var out templateResponse
			f.request(f.admin, "POST", templatePath, 201, cmd, &out)
			for _, kind := range []string{"templates", "directory-templates"} {
				var list []struct {
					Name    string
					Version int64
					Fields  []struct{ Label string }
				}
				f.request(f.admin, "GET", fmt.Sprintf("/api/spaces/%d/%s?userId=1", out.Space, kind), 200, nil, &list)
				if len(list) == 0 || kind == "templates" && len(list) != 2 {
					t.Fatal(list)
				}
				for _, row := range list {
					if row.Version < 1 || len(row.Fields) != 1 || lang == "en" && strings.ContainsFunc(row.Name+row.Fields[0].Label, func(r rune) bool { return r > 127 }) {
						t.Fatal(row)
					}
				}
			}
		})
	}
}

func TestTemplateStarterChecksUseDestinationBeforeConfirmation(t *testing.T) {
	f := setupFixture(t)
	for _, kind := range []string{"starterPages", "starterDirectories"} {
		title := "{{space}} {{space}} {{space}}"
		starter := map[string]any{"name": "Reusable", "title": title}
		if kind == "starterDirectories" {
			starter = map[string]any{"name": "Reusable", "nodes": []any{map[string]any{"title": title}}}
		}
		draft := map[string]any{"name": kind, "nodes": []any{map[string]any{"title": "A"}}, kind: []any{starter}}
		rec := f.changeTree(spaceLibrary, "publish", f.changeTree(spaceLibrary, "draft", treeRecord{}, draft, 200), nil, 200)
		cmd := map[string]any{"userId": 1, "template": fmt.Sprintf("space:%d", rec.ID), "version": rec.Version, "name": strings.Repeat("X", 80)}
		f.request(f.admin, "POST", templatePath+"/preview", 400, cmd, nil)
	}
}

func TestTemplateTreeAuditRejectionsStayInScope(t *testing.T) {
	f := setupFixture(t)
	for _, scenario := range []struct{ library, audit, object string }{
		{spaceLibrary, "/api/admin/audit", "spaceTemplate"},
		{directoryLibrary, "/api/spaces/1/audit", "directoryTemplate"},
	} {
		draft := map[string]any{"name": "sensitive", "nodes": []any{map[string]any{"title": "page"}}}
		d := f.changeTree(scenario.library, "draft", treeRecord{}, draft, 200)
		f.changeTree(scenario.library, "publish", d, nil, 200)
		f.changeTree(scenario.library, "publish", d, nil, 409)
		var out struct {
			Items []struct {
				ObjectID int64
				Action   string
			}
		}
		data := f.request(f.admin, "GET", scenario.audit+"?objectType="+scenario.object+"&result=rejected", 200, nil, &out)
		if len(out.Items) != 1 || out.Items[0].Action != scenario.object+".publish" || out.Items[0].ObjectID != d.ID || strings.Contains(string(data), "sensitive") {
			t.Fatal(string(data))
		}
	}
}

func TestTemplateDirectoryOptionalTagRecovery(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Limited','','["read","create"]')`); err != nil {
		t.Fatal(err)
	}
	f.allowDefaultPages(member, "set:99")
	draft := map[string]any{"name": "交付", "nodes": []map[string]any{
		{"title": "根页"}, {"depth": 1, "title": "可选分支", "optional": true}, {"depth": 2, "title": "内部记录", "tags": "记录"},
	}}
	live := f.changeTree(directoryLibrary, "publish", f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 200), nil, 200)
	cmd := map[string]any{"userId": member, "space": 1, "template": fmt.Sprintf("directory:%d", live.ID), "version": live.Version}
	response := string(f.request(f.member, "POST", templatePath+"/preview", 400, cmd, nil))
	if !strings.Contains(response, "修改标题和标签") || strings.Contains(response, "内部记录") {
		t.Fatal(response)
	}
	cmd["skip"] = []string{"1"}
	var plan, result templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	if len(plan.Pages) != 1 || plan.Pages[0].Title != "根页" {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	f.request(f.member, "POST", templatePath, 201, cmd, &result)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE title='内部记录' OR tags<>''").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := f.app.db.Exec("UPDATE spaces SET default_role='view'"); err != nil {
		t.Fatal(err)
	}
	delete(cmd, "token")
	delete(cmd, "skip")
	f.request(f.member, "POST", templatePath+"/preview", 404, cmd, nil)
}
