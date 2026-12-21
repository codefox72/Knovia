package knovia

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

const (
	sourceSubmissions = "/api/spaces/1/template-submissions"
	reviewSubmissions = "/api/template-submissions"
)

type submissionResult struct {
	ID                               int64
	Name, Kind, Scope, Status, Token string
	Copy                             templateTree
}

func TestTemplateSubmissionPrivatePageAndApproval(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	var space Space
	f.request(f.member, "POST", "/api/spaces", 201, map[string]string{"name": "Private origin"}, &space)
	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	origin := path + "/template-submissions"
	var page libraryRecord
	draft := templateDraft()
	f.request(f.member, "PUT", path+"/templates", 200, map[string]any{"userId": m, "action": "draft", "draft": draft}, &page)
	f.request(f.member, "PUT", path+"/templates", 200, map[string]any{"userId": m, "action": "publish", "id": page.ID, "revision": page.Revision}, &page)
	draft["body"] = "Only in the draft"
	f.request(f.member, "PUT", path+"/templates", 200, map[string]any{"userId": m, "action": "draft", "id": page.ID, "revision": page.Revision, "draft": draft}, nil)
	cmd := map[string]any{"userId": m, "action": "preview", "kind": "page", "name": "Handbook", "scope": "workspace", "id": page.ID, "version": page.Version}
	var preview submissionResult
	f.request(f.member, "PUT", origin, 200, cmd, &preview)
	if preview.Token == "" || preview.Copy.Name != "Handbook" || len(preview.Copy.Nodes) != 1 || preview.Copy.Nodes[0].Title != "{{日期}} {{系统}}" || !strings.Contains(preview.Copy.Nodes[0].Body, "{{当前用户}} {{空间名称}} {{区域}}") || len(preview.Copy.Fields) != 2 || preview.Copy.Fields[1].Default != "" {
		t.Fatal(preview)
	}

	queue := reviewSubmissions + "?userId=1"
	if rows := f.request(f.admin, "GET", queue, 200, nil, nil); strings.TrimSpace(string(rows)) != "[]" {
		t.Fatal(string(rows))
	}
	f.request(f.admin, "GET", origin+"?userId=1", 404, nil, nil)
	f.request(f.admin, "GET", path+"/templates?manage&userId=1", 404, nil, nil)
	forged := maps.Clone(cmd)
	forged["userId"] = 1
	f.request(f.admin, "PUT", origin, 404, forged, nil)
	f.request(f.member, "GET", reviewSubmissions+fmt.Sprintf("?userId=%d", m), 403, nil, nil)
	f.request(f.member, "PUT", origin, 404, forged, nil)
	cmd["action"], cmd["token"] = "submit", preview.Token
	f.request(f.member, "PUT", origin, 400, cmd, nil)
	cmd["confirmed"] = true
	for _, change := range []struct {
		key    string
		value  any
		status int
	}{
		{"name", "Other", 409}, {"scope", "public", 400}, {"token", "invalid", 409}, {"version", page.Version + 1, 409},
	} {
		bad := maps.Clone(cmd)
		bad[change.key] = change.value
		f.request(f.member, "PUT", origin, change.status, bad, nil)
	}
	var sent, retry, detail submissionResult
	f.request(f.member, "PUT", origin, 200, cmd, &sent)
	f.request(f.member, "PUT", origin, 200, cmd, &retry)
	if sent.ID == 0 || retry.ID != sent.ID || sent.Status != "pending" {
		t.Fatal(sent, retry)
	}
	detailPath := queue + fmt.Sprintf("&id=%d", sent.ID)
	f.request(f.admin, "GET", detailPath+"&accepted=1", 404, nil, nil)
	var pending []submissionResult
	data := string(f.request(f.admin, "GET", queue, 200, nil, &pending))
	if len(pending) != 1 || pending[0].Name != "Handbook" || strings.Contains(data, "nodes") || strings.Contains(data, "token") {
		t.Fatal(data)
	}
	f.request(f.member, "PUT", path+"/templates", 200, map[string]any{"userId": m, "action": "disable", "id": page.ID, "revision": page.Revision + 1}, nil)
	data += string(f.request(f.admin, "GET", detailPath, 200, nil, &detail))
	if detail.Token == "" || detail.Kind != "page" || detail.Scope != "workspace" || len(detail.Copy.Nodes) != 1 || detail.Copy.Nodes[0].Body != preview.Copy.Nodes[0].Body {
		t.Fatal(data)
	}
	for _, bad := range []string{"Private origin", "Only in the draft", "值班手册", "东区", "成员", "source", "actor", "userId", "spaceId", "pageId", "recipient", "revision", "version", "member@example.test"} {
		if strings.Contains(data, bad) {
			t.Fatalf("submission exposed %q: %s", bad, data)
		}
	}
	decision := map[string]any{"userId": m, "action": "approve", "id": sent.ID, "token": detail.Token}
	f.request(f.member, "PUT", reviewSubmissions, 403, decision, nil)
	decision["userId"], decision["token"] = 1, preview.Token
	f.request(f.admin, "PUT", reviewSubmissions, 409, decision, nil)
	decision["token"] = detail.Token
	var result submissionResult
	f.request(f.admin, "PUT", reviewSubmissions, 200, decision, &result)
	if result.Status != "approved" {
		t.Fatal(result)
	}
	decision["action"] = "reject"
	f.request(f.admin, "PUT", reviewSubmissions, 409, decision, nil)
	f.request(f.admin, "GET", detailPath+"&accepted=1", 200, nil, &detail)
	var receipts []submissionResult
	f.request(f.member, "GET", origin+fmt.Sprintf("?userId=%d", m), 200, nil, &receipts)
	if len(receipts) != 1 || receipts[0].Status != "approved" || receipts[0].Name != "Handbook" {
		t.Fatal(receipts)
	}
	if rows := f.request(f.admin, "GET", spaceLibrary+"?manage&userId=1", 200, nil, nil); strings.TrimSpace(string(rows)) != "[]" {
		t.Fatal("implicit draft/publication", string(rows))
	}
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE object_type='templateSubmission' AND object_id=? AND result='success' AND ((action='templateSubmission.submit' AND space_id=? AND actor_id=?) OR (action='templateSubmission.approve' AND space_id=0 AND actor_id=1))", sent.ID, space.ID, m).Scan(&count); err != nil || count != 2 {
		t.Fatal(err, count)
	}
}

func TestTemplateSubmissionDirectorySafetyAndRejection(t *testing.T) {
	f := setupFixture(t)
	p, file := f.richSource()
	page := f.publishRich(p)
	draft := map[string]any{"name": "Private directory", "nodes": []any{
		map[string]any{"title": "Delivery", "tags": "Private tag"},
		map[string]any{"depth": 1, "optional": true, "pageId": page.ID, "version": page.Version},
	}}
	d := f.changeTree(directoryLibrary, "publish", f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 200), nil, 200)
	cmd := map[string]any{"userId": 1, "action": "preview", "id": d.ID, "version": d.Version, "kind": "directory", "scope": "workspace", "name": "Operations"}
	var preview submissionResult
	data := string(f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &preview))
	for _, bad := range []string{p.Title, file, richBlock, "Private", "pageId", "/files/", "href", "报告", "data-type", "source", "东区"} {
		if strings.Contains(data, bad) {
			t.Fatal(data)
		}
	}
	if len(preview.Copy.Nodes) != 2 || !preview.Copy.Nodes[1].Optional || preview.Copy.Nodes[1].Depth != 1 || !strings.Contains(preview.Copy.Nodes[1].Body, "回访") || !strings.Contains(preview.Copy.Nodes[1].Body, "{{系统}}") {
		t.Fatal(preview)
	}
	cmd["action"], cmd["token"], cmd["confirmed"] = "submit", preview.Token, true
	run := func(query string) {
		t.Helper()
		if _, err := f.app.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	run(fmt.Sprintf("INSERT INTO page_restrictions VALUES(%d)", p.ID))
	f.request(f.admin, "PUT", sourceSubmissions, 404, cmd, nil)
	f.request(f.admin, "HEAD", fmt.Sprintf("%s?userId=1&kind=directory&id=%d&version=%d", sourceSubmissions, d.ID, d.Version), 404, nil, nil)
	run("DELETE FROM page_restrictions")
	run("CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit failure'); END")
	f.request(f.admin, "PUT", sourceSubmissions, 500, cmd, nil)
	if got := f.request(f.admin, "GET", reviewSubmissions+"?userId=1", 200, nil, nil); strings.TrimSpace(string(got)) != "[]" {
		t.Fatal(string(got))
	}
	run("DROP TRIGGER no_audit")
	var sent, review submissionResult
	f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &sent)
	path := fmt.Sprintf("%s?userId=1&id=%d", reviewSubmissions, sent.ID)
	f.request(f.admin, "GET", path, 200, nil, &review)
	decision := map[string]any{"userId": 1, "action": "reject", "id": sent.ID, "token": review.Token}
	run("UPDATE users SET admin=0 WHERE id=1")
	f.request(f.admin, "GET", path, 403, nil, nil)
	f.request(f.admin, "PUT", reviewSubmissions, 403, decision, nil)
	run("UPDATE users SET admin=1 WHERE id=1")
	f.request(f.admin, "PUT", reviewSubmissions, 200, decision, nil)
	f.request(f.admin, "GET", path+"&accepted=1", 404, nil, nil)
	var receipts []submissionResult
	f.request(f.admin, "GET", sourceSubmissions+"?userId=1", 200, nil, &receipts)
	if len(receipts) != 1 || receipts[0].Status != "rejected" || receipts[0].Name != "Operations" {
		t.Fatal(receipts)
	}
	run("DELETE FROM space_administrators WHERE space_id=1")
	f.request(f.admin, "GET", sourceSubmissions+"?userId=1", 404, nil, nil)
	f.request(f.admin, "PUT", sourceSubmissions, 404, cmd, nil)
}

func TestTemplateSubmissionRejectsResidualReferencesAndChangedVersion(t *testing.T) {
	f := setupFixture(t)
	var page libraryRecord
	for _, body := range []string{"@李四", "see /?page=15", "/files/secret", "contact test@example.test", "https://example.test/x", "/share/secret", "<span data-mention=\"1\">author</span>", "来自知识库", "管理员"} {
		page = f.changeTemplate("publish", f.changeTemplate("draft", page, map[string]any{"name": "Local", "title": "Report", "body": body}, 200), nil, 200)
		f.request(f.admin, "PUT", sourceSubmissions, 400, map[string]any{"userId": 1, "action": "preview", "id": page.ID, "version": page.Version, "kind": "page", "scope": "workspace", "name": "Starter"}, nil)
	}
	page = f.changeTemplate("publish", f.changeTemplate("draft", page, templateDraft(), 200), nil, 200)
	cmd := map[string]any{"userId": 1, "action": "preview", "id": page.ID, "version": page.Version, "kind": "page", "scope": "workspace", "name": "Starter"}
	var preview submissionResult
	f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &preview)
	f.changeTemplate("disable", page, nil, 200)
	cmd["action"], cmd["token"], cmd["confirmed"] = "submit", preview.Token, true
	f.request(f.admin, "PUT", sourceSubmissions, 409, cmd, nil)
}

func TestTemplateSubmissionKeepsAutomaticMarkersAndRequiresFormerDefaultTitle(t *testing.T) {
	f := setupFixture(t)
	if _, err := f.app.db.Exec("UPDATE spaces SET name='空间' WHERE id=1; UPDATE users SET name='用户' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	draft := map[string]any{"name": "Source", "title": "{{project}}", "body": "{{当前用户}} / {{空间名称}}", "fields": []any{
		map[string]any{"label": "project", "limit": 20, "default": "Private project"},
		map[string]any{"label": "Unused private label", "limit": 20},
	}}
	live := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, draft, 200), nil, 200)
	cmd := map[string]any{"action": "preview", "userId": 1, "name": "Manual", "kind": "page", "id": live.ID, "version": live.Version, "scope": "workspace"}
	var preview submissionResult
	f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &preview)
	if len(preview.Copy.Nodes) != 1 || preview.Copy.Nodes[0].Body != "{{当前用户}} / {{空间名称}}" || len(preview.Copy.Fields) != 1 || preview.Copy.Fields[0].Label != "project" || preview.Copy.Fields[0].Default != "" || !preview.Copy.Fields[0].Required {
		t.Fatal(preview)
	}
}

func TestTemplateSubmissionCompositeTitleAfterAdoption(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	draft := pageTemplateText{Name: "Source", Title: "{{客户}} {{项目}}", Body: "{{备注}}", Fields: []pageTemplateField{
		{Label: "项目", Limit: 20, Default: "Private project"},
		{Label: "客户", Limit: 30, Default: "Private client"},
		{Label: "备注", Limit: 40, Default: "Private note"},
	}}
	page := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, draft, 200), nil, 200)
	cmd := map[string]any{"userId": member, "action": "preview", "kind": "page", "name": "Starter", "scope": "workspace", "id": page.ID, "version": page.Version}
	f.request(f.member, "PUT", sourceSubmissions, 404, cmd, nil)
	cmd["userId"] = 1
	var preview, sent, review, approved submissionResult
	data := f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &preview)
	want := []pageTemplateField{{Label: "项目", Limit: 20}, {Label: "客户", Limit: 30, Required: true}, {Label: "备注", Limit: 40}}
	if !slices.Equal(preview.Copy.Fields, want) || strings.Contains(string(data), "Private") {
		t.Fatal(string(data))
	}
	cmd["action"], cmd["token"], cmd["confirmed"] = "submit", preview.Token, true
	f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &sent)
	path := fmt.Sprintf("%s?userId=1&id=%d", reviewSubmissions, sent.ID)
	f.request(f.admin, "GET", path, 200, nil, &review)
	f.request(f.admin, "PUT", reviewSubmissions, 200, map[string]any{"userId": 1, "action": "approve", "id": sent.ID, "token": review.Token}, nil)
	data = f.request(f.admin, "GET", path+"&accepted=1", 200, nil, &approved)
	if len(approved.Copy.Nodes) != 1 || approved.Copy.Nodes[0].Title != draft.Title || !slices.Equal(approved.Copy.Fields, want) || strings.Contains(string(data), "Private") {
		t.Fatal(string(data))
	}

	var original []pageTemplateSummary
	f.request(f.admin, "GET", templateLibraryPath+"?userId=1", 200, nil, &original)
	if len(original) != 1 || !slices.Equal(original[0].Fields, draft.Fields) {
		t.Fatal(original)
	}
	var source templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, map[string]any{"userId": 1, "space": 1, "template": fmt.Sprintf("custom:%d", page.ID), "version": page.Version}, &source)
	if len(source.Pages) != 1 || source.Pages[0].Title != "Private client Private project" || !strings.Contains(source.Pages[0].HTML, "Private note") {
		t.Fatal(source)
	}

	node := approved.Copy.Nodes[0]
	starter := pageTemplateText{Name: approved.Copy.Name, Title: node.Title, Body: node.Body, Fields: approved.Copy.Fields}
	pack := map[string]any{"name": "Package", "nodes": []treeNode{{Title: "Home"}}, "starterPages": []pageTemplateText{starter}}
	live := f.changeTree(spaceLibrary, "publish", f.changeTree(spaceLibrary, "draft", treeRecord{}, pack, 200), nil, 200)
	create := map[string]any{"userId": member, "template": fmt.Sprintf("space:%d", live.ID), "version": live.Version, "name": "Destination"}
	var plan, created templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, create, &plan)
	create["token"] = plan.Token
	f.request(f.member, "POST", templatePath, 201, create, &created)
	var pages []pageTemplateSummary
	f.request(f.member, "GET", fmt.Sprintf("/api/spaces/%d/templates?userId=%d", created.Space, member), 200, nil, &pages)
	if len(pages) != 1 || !slices.Equal(pages[0].Fields, want) {
		t.Fatal(pages)
	}
	use := map[string]any{"userId": member, "space": created.Space, "template": fmt.Sprintf("custom:%d", pages[0].ID), "version": pages[0].Version}
	use["values"] = map[string]string{"客户": " ", "项目": "Launch"}
	f.request(f.member, "POST", templatePath+"/preview", 400, use, nil)
	use["values"] = map[string]string{"客户": "Beta"}
	var rendered templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, use, &rendered)
	if len(rendered.Pages) != 1 || rendered.Pages[0].Title != "Beta" || strings.Contains(rendered.Pages[0].HTML, "Private") {
		t.Fatal(rendered)
	}
}

func TestTemplateSubmissionNestedTitlesRequireOnlyMissingValues(t *testing.T) {
	f := setupFixture(t)
	draft := templateTree{Name: "Source", Fields: []pageTemplateField{
		{Label: "客户", Limit: 20, Default: "Private client"},
		{Label: "项目", Limit: 20, Default: "Private project"},
		{Label: "区域", Limit: 20, Default: "Private region"},
		{Label: "编号", Limit: 20, Required: true},
	}, Nodes: []treeNode{
		{Title: "{{区域}} {{客户}}"},
		{Depth: 1, Title: "{{客户}}　{{客户}}"},
		{Depth: 2, Title: "{{项目}}{{区域}}", Optional: true},
		{Depth: 1, Title: "{{区域}} {{项目}}"},
		{Depth: 1, Title: "Overview {{区域}}"},
		{Depth: 1, Title: "{{区域}} {{编号}}"},
		{Depth: 1, Title: "{{区域}} {{空間名稱}}"},
	}}
	live := f.changeTree(directoryLibrary, "publish", f.changeTree(directoryLibrary, "draft", treeRecord{}, draft, 200), nil, 200)
	cmd := map[string]any{"userId": 1, "action": "preview", "kind": "directory", "name": "Directory", "scope": "workspace", "id": live.ID, "version": live.Version}
	var preview submissionResult
	f.request(f.admin, "PUT", sourceSubmissions, 200, cmd, &preview)
	want := []pageTemplateField{{Label: "客户", Limit: 20, Required: true}, {Label: "项目", Limit: 20, Required: true}, {Label: "区域", Limit: 20}, {Label: "编号", Limit: 20, Required: true}}
	if !slices.Equal(preview.Copy.Fields, want) || !slices.Equal(preview.Copy.Nodes, draft.Nodes) {
		t.Fatal(preview.Copy)
	}
}
