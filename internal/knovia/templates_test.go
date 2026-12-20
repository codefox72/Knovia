package knovia

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

const templatePath = "/api/templates"

type templateResponse struct {
	Token       string
	Space, Root int64
	Pages       []struct {
		Title, HTML, Tags string
		Depth             int
	}
	Shared bool
}

func TestTemplateProject(t *testing.T) {
	f := setupFixture(t)
	parent := f.page(1, 0, "客户项目")
	cmd := map[string]any{"userId": 1, "space": 1, "parent": parent.ID, "template": "project", "name": "智慧园区项目"}
	var preview templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	if len(preview.Pages) != 21 || preview.Token == "" || preview.Pages[0].Title != "智慧园区项目" {
		t.Fatalf("%+v", preview)
	}
	cmd["skip"] = []string{"testing"}
	var smaller templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &smaller)
	if len(smaller.Pages) != 18 {
		t.Fatal(len(smaller.Pages))
	}
	cmd["token"] = preview.Token
	f.request(f.admin, "POST", templatePath, 409, cmd, nil)
	cmd["token"] = smaller.Token
	var one, two templateResponse
	f.request(f.admin, "POST", templatePath, 201, cmd, &one)
	f.request(f.admin, "POST", templatePath, 200, cmd, &two)
	if one.Root == 0 || one.Space != 1 || one.Root != two.Root {
		t.Fatalf("results %+v %+v", one, two)
	}
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE space_id=1 AND title NOT LIKE '%测试%'").Scan(&count); err != nil || count != 19 {
		t.Fatalf("count %d, %v", count, err)
	}
	var root Page
	root.ID = one.Root
	f.request(f.admin, "GET", root.api(), 200, nil, &root)
	if root.Parent != parent.ID || !strings.Contains(root.HTML, fmt.Sprintf("?page=%d", one.Root+1)) || strings.Contains(root.HTML, "测试管理") {
		t.Fatalf("%+v", root)
	}
	delete(cmd, "token")
	f.request(f.admin, "POST", templatePath+"/preview", 409, cmd, nil)
	cmd["name"] = "另外的项目"
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	cmd["token"] = preview.Token
	f.request(f.admin, "POST", templatePath, 201, cmd, &two)
	var other Page
	other.ID = two.Root
	f.request(f.admin, "GET", other.api(), 200, nil, &other)
	if !strings.Contains(other.HTML, fmt.Sprintf("?page=%d", two.Root+1)) {
		t.Fatal(other.HTML)
	}
}

func TestTemplateSpaceRecheck(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	cmd := map[string]any{"userId": m, "template": "ops", "name": "园区运维组", "introduction": "值班、发布和应急处置"}
	var preview templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &preview)
	if len(preview.Pages) != 6 || preview.Pages[0].Tags != "值班" {
		t.Fatal(preview)
	}
	cmd["token"] = preview.Token
	f.request(f.admin, "POST", templatePath, 403, cmd, nil)
	if _, err := f.app.db.Exec("UPDATE workspace_settings SET members_can_create_spaces=0"); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 403, cmd, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM spaces").Scan(&count); err != nil || count != 1 {
		t.Fatalf("spaces %d %v", count, err)
	}
	if _, err := f.app.db.Exec("UPDATE workspace_settings SET members_can_create_spaces=1"); err != nil {
		t.Fatal(err)
	}
	var created templateResponse
	f.request(f.member, "POST", templatePath, 201, cmd, &created)
	if created.Space < 2 || created.Root == 0 {
		t.Fatal(created)
	}
	var spaces []Space
	f.request(f.member, "GET", "/api/spaces", 200, nil, &spaces)
	if len(spaces) != 1 || spaces[0].ID != created.Space || !spaces[0].Manageable || spaces[0].Sharing || spaces[0].Visibility != "private" || spaces[0].DefaultRole != "view" {
		t.Fatal(spaces)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE space_id=? AND tags<>''", created.Space).Scan(&count); err != nil || count != 6 {
		t.Fatal(count, err)
	}
}

func TestTemplatePageIsolated(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	cmd := map[string]any{"userId": m, "template": "incident", "space": 1, "name": "<b>订单</b>"}
	var preview templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &preview)
	if len(preview.Pages) != 1 || !strings.Contains(preview.Pages[0].HTML, "&lt;b&gt;订单") || !strings.Contains(preview.Pages[0].HTML, "<table") {
		t.Fatal(preview)
	}
	cmd["token"] = preview.Token
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "space", "name": "知识库", "defaultRole": "view"}, nil)
	f.request(f.member, "POST", templatePath, 404, cmd, nil)
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200, map[string]any{"action": "space", "name": "知识库", "defaultRole": "edit"}, nil)
	if _, err := f.app.db.Exec("CREATE TRIGGER reject_template_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit failed'); END"); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 500, cmd, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM pages)+(SELECT count(*) FROM storage_objects WHERE kind='reserved')").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestTemplateChangeOfAutomaticSharing(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	root := f.page(space.ID, 0, "手册")
	cmd := map[string]any{"userId": 1, "template": "manual", "space": space.ID, "parent": root.ID, "name": "发布"}
	var preview templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	if preview.Shared {
		t.Fatal(preview)
	}
	cmd["token"] = preview.Token
	var result struct{ Share shareRecord }
	f.request(f.admin, "PUT", root.api()+"/share", 200, map[string]bool{"descendants": true, "autoNewChildren": true}, &result)
	f.request(f.admin, "POST", templatePath, 409, cmd, nil)
	delete(cmd, "token")
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	if !preview.Shared {
		t.Fatal(preview)
	}
	cmd["token"] = preview.Token
	var created templateResponse
	f.request(f.admin, "POST", templatePath, 201, cmd, &created)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM share_selected_chapters WHERE share_id=? AND page_id=?", result.Share.ID, created.Root).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestTemplateCatalogLanguages(t *testing.T) {
	for _, lang := range []language{"en", "zh-TW", "zh-CN"} {
		for _, id := range []string{"incident", "handover", "meeting", "manual", "inspection", "design", "ops", "engineering", "project", "launch"} {
			c := templateCommand{Template: id, Name: "A"}
			nodes, err := c.builtin(User{lang: lang, Name: "B"}, "2026-12-19", "C")
			if err != nil || len(nodes) < 1 {
				t.Fatal(err)
			}
			for _, n := range nodes {
				if lang == "en" && strings.ContainsFunc(n.Title+n.HTML+n.Tags, func(r rune) bool { return r >= '一' && r <= '鿿' }) {
					t.Errorf("missing translation for %+v", n)
				}
			}
		}
	}
}

func TestTemplateScopeChanges(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.addSpaceMember(1, member)
	root := f.page(1, 0, "Root")
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("INSERT INTO groups(id,name) VALUES(99,'QA')"); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("INSERT INTO page_restrictions VALUES(?)", root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("INSERT INTO page_group_grants(page_id,group_id,role) VALUES(?,99,'edit')", root.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cmd := map[string]any{"userId": 1, "template": "meeting", "space": 1, "parent": root.ID, "name": "Project"}
	for _, mutation := range []string{"UPDATE space_profiles SET visibility='open'", "UPDATE space_profiles SET sharing=0", fmt.Sprintf("INSERT INTO group_users VALUES(99,%d)", member), "DELETE FROM space_memberships WHERE user_id<>1"} {
		var preview templateResponse
		f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
		cmd["token"] = preview.Token
		if _, err = f.app.db.Exec(mutation); err != nil {
			t.Fatal(err)
		}
		f.request(f.admin, "POST", templatePath, 409, cmd, nil)
		delete(cmd, "token")
	}
}

func TestTemplateNoReplayAfterPermanentSpaceDeletion(t *testing.T) {
	f := setupFixture(t)
	cmd := map[string]any{"userId": 1, "template": "ops", "name": "Test"}
	var preview, created templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	cmd["token"] = preview.Token
	f.request(f.admin, "POST", templatePath, 201, cmd, &created)
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = deleteSpaceData(tx, created.Space); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", templatePath, 409, cmd, nil)
}
func TestTemplatePersonalDescendantLink(t *testing.T) {
	f := setupFixture(t)
	sp := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "writer", sp.ID)
	root := shareTestPage(f, author.client, sp.ID, 0, "Root")
	cmd := map[string]any{"userId": author.id, "template": "manual", "space": sp.ID, "parent": root.ID, "name": "Test"}
	var preview, created templateResponse
	f.request(author.client, "POST", templatePath+"/preview", 200, cmd, &preview)
	cmd["token"] = preview.Token
	var result struct{ Share shareRecord }
	f.request(author.client, "PUT", root.api()+"/share", 200, map[string]bool{"descendants": true}, &result)
	f.request(author.client, "POST", templatePath, 409, cmd, nil)
	delete(cmd, "token")
	f.request(author.client, "POST", templatePath+"/preview", 200, cmd, &preview)
	if !preview.Shared {
		t.Fatal(preview)
	}
	cmd["token"] = preview.Token
	f.request(author.client, "POST", templatePath, 201, cmd, &created)
	f.request(browser(t), "GET", publicChapterPath(result.Share.Token, created.Root), 200, nil, nil)
}

func TestTemplateFinalSpaceQuotaAndConcurrentRetry(t *testing.T) {
	f := setupFixture(t)
	cmd := map[string]any{"userId": 1, "template": "ops", "name": "Team"}
	var preview templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	cmd["token"] = preview.Token
	if _, err := f.app.db.Exec("UPDATE storage_settings SET space_bytes=1"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", templatePath, 413, cmd, nil)
	var n int
	if err := f.app.db.QueryRow(`SELECT (SELECT count(*) FROM spaces)+(SELECT count(*) FROM pages)
 +(SELECT count(*) FROM storage_objects WHERE kind='reserved')+(SELECT count(*) FROM template_instances)`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if files, err := os.ReadDir(f.app.documents); err != nil || len(files) > 0 {
		t.Fatalf("orphaned files %v %v", files, err)
	}
	if _, err := f.app.db.Exec("UPDATE storage_settings SET space_bytes=10000000"); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(cmd)
	target, _ := url.Parse("http://knovia.test:8001/api/templates")
	var wg sync.WaitGroup
	output := [2]*httptest.ResponseRecorder{httptest.NewRecorder(), httptest.NewRecorder()}
	for _, response := range output {
		req := httptest.NewRequest(http.MethodPost, target.String(), strings.NewReader(string(data)))
		req.Header.Set("Content-Type", "application/json")
		for _, cookie := range f.admin.Jar.Cookies(target) {
			req.AddCookie(cookie)
		}
		wg.Go(func() { f.app.ServeHTTP(response, req) })
	}
	wg.Wait()
	if output[0].Code+output[1].Code != 401 || output[0].Body.String() != output[1].Body.String() {
		t.Fatalf("%d %s, %d %s", output[0].Code, output[0].Body, output[1].Code, output[1].Body)
	}
	if files, err := os.ReadDir(f.app.documents); err != nil || len(files) != 6 {
		t.Fatal(files, err)
	}
}
