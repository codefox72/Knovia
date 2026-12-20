package knovia

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const richBlock = "kb-00000000000000000000000000000001"

func (f *fixture) richSource() (Page, string) {
	f.t.Helper()
	p := f.page(1, 0, "正式表格")
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(f.t, "report.txt", []byte("report")), &file)
	body := fmt.Sprintf(`<table><tbody><tr><td><p><strong>{{系统}}</strong></p></td></tr></tbody></table><ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p data-knovia-block="%s">回访</p></li></ul><p><a href="/?page=%d&amp;block=%s">转到任务</a> <a href="%s">报告</a> <a href="%s">同一附件</a></p>`, richBlock, p.ID, richBlock, file["url"], file["url"])
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: body}, nil)
	return p, file["url"]
}

func (f *fixture) publishRich(p Page) libraryRecord {
	f.t.Helper()
	var rec struct{ Draft map[string]any }
	f.request(f.admin, "GET", fmt.Sprintf("%s?userId=1&source=%d&rich=1", templateLibraryPath, p.ID), 200, nil, &rec)
	if rec.Draft["rich"] != true || !strings.Contains(fmt.Sprint(rec.Draft["body"]), "<table") {
		f.t.Fatal(rec)
	}
	rec.Draft["fields"] = templateDraft()["fields"]
	rec.Draft["title"] = "{{系统}} {{空间名称}}"
	d := f.changeTemplate("draft", libraryRecord{}, rec.Draft, 200)
	if !strings.Contains(d.Preview.HTML, "<strong>系统</strong>") || strings.Contains(d.Preview.HTML, "/files/") {
		f.t.Fatal(d)
	}
	return f.changeTemplate("publish", d, nil, 200)
}

func richCommand(record libraryRecord, user int64) map[string]any {
	return map[string]any{"template": fmt.Sprintf("custom:%d", record.ID), "space": 1, "version": record.Version, "userId": user, "values": map[string]string{"系统": "<b>订单</b>"}}
}

func TestRichTemplateIndependentCopies(t *testing.T) {
	f := setupFixture(t)
	p, source := f.richSource()
	live := f.publishRich(p)
	dest := permissionScenarioSpace(f, "view")
	var copies []Page
	files := map[string]bool{source: true}
	for _, space := range []int64{1, dest.ID} {
		c := richCommand(live, 1)
		if space != 1 {
			c["librarySpace"] = 1
			c["space"] = space
		}
		var preview struct {
			templateResponse
			FileCount, FileBytes int64
			Destination          string
		}
		f.request(f.admin, "POST", templatePath+"/preview", 200, c, &preview)
		if preview.FileCount != 1 || preview.FileBytes != 6 || len(preview.Pages) != 1 || !strings.Contains(preview.Pages[0].HTML, "<strong>&lt;b&gt;订单&lt;/b&gt;</strong>") || strings.Contains(preview.Pages[0].HTML, source) || strings.Contains(preview.Pages[0].HTML, "href=") || space != 1 && preview.Destination != dest.Name {
			t.Fatal(preview)
		}
		c["token"] = preview.Token
		var out templateResponse
		f.request(f.admin, "POST", templatePath, 201, c, &out)
		f.request(f.admin, "POST", templatePath, 200, c, nil)
		var page Page
		f.request(f.admin, "GET", Page{ID: out.Root}.api(), 200, nil, &page)
		copies = append(copies, page)
		ids := attachmentIDs(page.HTML)
		if len(ids) != 1 || files["/files/"+ids[0]] || strings.Count(page.HTML, ids[0]) != 2 || page.Space != space || !strings.Contains(page.HTML, "<table") || strings.Contains(page.HTML, richBlock) {
			t.Fatal(page)
		}
		files["/files/"+ids[0]] = true
		if got := string(f.request(f.admin, "GET", "/files/"+ids[0], 200, nil, nil)); got != "report" {
			t.Fatal(got)
		}
		facts, err := taskBlocks(page.HTML)
		if err != nil || len(facts) != 1 {
			t.Fatal(err, page.HTML)
		}
		for id, task := range facts {
			if task.Done || task.Text != "回访" || !strings.Contains(page.HTML, fmt.Sprintf("page=%d", page.ID)) || !strings.Contains(page.HTML, "block="+id) {
				t.Fatal(page)
			}
		}
	}
	if got := f.usage(); got.Uploads != 18 || got.Reserved != 0 {
		t.Fatal(got)
	}
	f.request(f.admin, "PATCH", copies[0].api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", copies[0].api(), 200, nil, nil)
	if got := string(f.request(f.admin, "GET", "/files/"+attachmentIDs(copies[1].HTML)[0], 200, nil, nil)); got != "report" {
		t.Fatal(got)
	}
	if got := f.usage(); got.Uploads != 12 {
		t.Fatal(got)
	}
}

func TestRichTemplateSourceAndDestinationRechecked(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	p, url := f.richSource()
	live := f.publishRich(p)
	cmd := richCommand(live, m)
	path := fmt.Sprintf("%s?userId=%d", templateLibraryPath, m)
	var plan templateResponse
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Scoped','','["read","create","upload","copy"]');UPDATE spaces SET default_role='set:99' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	for _, permissions := range []string{`["read","create","upload","copy"]`, `["read","create","download","upload"]`, `["read","create","download","copy"]`} {
		if _, err := f.app.db.Exec("UPDATE permission_sets SET abilities=? WHERE id=99", permissions); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(permissions, "upload") {
			if got := string(f.request(f.member, "GET", path, 200, nil, nil)); strings.Contains(got, p.Title) {
				t.Fatal(got)
			}
		}
		f.request(f.member, "POST", templatePath+"/preview", 404, cmd, nil)
		f.request(f.member, "POST", templatePath, 404, cmd, nil)
	}
	if _, err := f.app.db.Exec("UPDATE spaces SET default_role='edit'; INSERT INTO page_restrictions VALUES(?)", p.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 404, cmd, nil)
	f.request(f.admin, "GET", templateLibraryPath+"?userId=1&edit=1", 404, nil, nil)
	if _, err := f.app.db.Exec("DELETE FROM page_restrictions"); err != nil {
		t.Fatal(err)
	}
	// The added permission set changes the destination fingerprint.
	delete(cmd, "token")
	f.request(f.member, "POST", templatePath+"/preview", 200, cmd, &plan)
	cmd["token"] = plan.Token
	f.quota("user", m, 5)
	f.request(f.member, "POST", templatePath, 413, cmd, nil)
	f.quota("user", m, 0)
	if err := os.Remove(filepath.Join(f.app.uploads, strings.TrimPrefix(url, "/files/"))); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", templatePath, 409, cmd, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM pages)+(SELECT count(*) FROM files)+(SELECT count(*) FROM template_instances)+(SELECT count(*) FROM storage_objects WHERE kind='reserved')").Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
}

func TestRichTemplateRejectsForeignAndUnreferencedFiles(t *testing.T) {
	f := setupFixture(t)
	p, _ := f.richSource()
	var file map[string]string
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "unpublished.txt", []byte("hidden")), &file)
	unauthorised := map[string]any{"name": "bad", "title": "bad", "rich": true, "source": p.ID, "body": `<p><a href="` + file["url"] + `">unpublished</a></p>`}
	f.changeTemplate("draft", libraryRecord{}, unauthorised, 404)
	for _, body := range []string{`<script>boom</script>`, `<img src="https://example.test/unsafe">`, `<a href="/?page=123">external</a>`, `<a href="/share/secret">share</a>`, `<a href="{{系统}}">variable</a>`, `<span data-mention="1">author</span>`, `<div data-kind="sync">private</div>`, `<p onclick="x()">x</p>`, `<p>` + file["url"] + `</p>`} {
		draft := templateDraft()
		draft["rich"] = true
		draft["body"] = body
		f.changeTemplate("draft", libraryRecord{}, draft, 400)
	}
	f.changeTree(spaceLibrary, "draft", treeRecord{}, map[string]any{"name": "private", "nodes": []any{unauthorised}}, 400)
}

func TestRichTemplateBranchLinksAndVersionBindings(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "Root")
	leaf := f.page(1, root.ID, "Leaf")
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: fmt.Sprintf(`<p><span data-page-ref="%d"></span><a href="/?page=%d&amp;block=%s">跳转</a></p>`, leaf.ID, leaf.ID, richBlock)}, nil)
	f.request(f.admin, "PUT", leaf.api(), 200, saveInput{Title: leaf.Title, HTML: fmt.Sprintf(`<h2 data-knovia-block="%s">标题</h2><p><a href="/?page=%d">上级</a></p>`, richBlock, root.ID)}, nil)
	var capture struct {
		Draft struct {
			Name  string           `json:"name"`
			Nodes []map[string]any `json:"nodes"`
		}
	}
	path := fmt.Sprintf("%s?userId=1&source=%d", directoryLibrary, root.ID)
	data := f.request(f.admin, "GET", path, 200, nil, nil)
	if err := json.Unmarshal(data, &capture); err != nil {
		t.Fatalf("branch capture did not return a draft: %s", data)
	}
	if len(capture.Draft.Nodes) != 2 || capture.Draft.Nodes[1]["depth"] != float64(1) || capture.Draft.Nodes[1]["rich"] != true {
		t.Fatal(capture)
	}
	capture.Draft.Nodes[1]["optional"] = true
	d := f.changeTree(directoryLibrary, "draft", treeRecord{}, capture.Draft, 200)
	live := f.changeTree(directoryLibrary, "publish", d, nil, 200)
	c := map[string]any{"space": 1, "userId": 1, "template": fmt.Sprintf("directory:%d", live.ID), "name": "Copy", "version": live.Version, "skip": []string{"1"}}
	f.request(f.admin, "POST", templatePath+"/preview", 400, c, nil)
	delete(c, "skip")
	var plan templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, c, &plan)
	c["token"] = plan.Token
	var out templateResponse
	f.request(f.admin, "POST", templatePath, 201, c, &out)
	var a, b Page
	f.request(f.admin, "GET", Page{ID: out.Root}.api(), 200, nil, &a)
	f.request(f.admin, "GET", Page{ID: out.Root + 1}.api(), 200, nil, &b)
	if !strings.Contains(a.HTML, fmt.Sprintf(`data-page-ref="%d"`, b.ID)) || !strings.Contains(a.HTML, "block="+copiedBlockID(b.ID, richBlock)) || !strings.Contains(b.HTML, copiedBlockID(b.ID, richBlock)) || !strings.Contains(b.HTML, fmt.Sprintf("?page=%d", a.ID)) {
		t.Fatal(a.HTML, b.HTML)
	}
	if _, err := f.app.db.Exec("INSERT INTO page_restrictions VALUES(?)", leaf.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 404, nil, nil)
	f.request(f.admin, "POST", templatePath+"/preview", 404, c, nil)
	if list := string(f.request(f.admin, "GET", directoryLibrary+"?userId=1", 200, nil, nil)); strings.Contains(list, leaf.Title) {
		t.Fatal(list)
	}
}

func TestRichTemplateBlankAuthoringAndPinnedBinding(t *testing.T) {
	f := setupFixture(t)
	draft := templateDraft()
	draft["rich"] = true
	draft["body"] = "<h2>周会</h2><p><em>{{系统}}</em></p>"
	p := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, draft, 200), nil, 200)
	node := map[string]any{"pageId": p.ID, "version": p.Version}
	tree := f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "周会", "nodes": []any{node}}, 200)
	live := f.changeTree(directoryLibrary, "publish", tree, nil, 200)
	f.changeTemplate("disable", p, nil, 200)
	cmd := map[string]any{"space": 1, "userId": 1, "template": fmt.Sprintf("directory:%d", live.ID), "version": live.Version, "values": map[string]string{"系统": "系统甲"}}
	var preview templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &preview)
	if len(preview.Pages) != 1 || !strings.Contains(preview.Pages[0].HTML, "<em>系统甲</em>") {
		t.Fatal(preview)
	}
}

func TestRichTemplateCrossSpacePickerRequiresBothManagers(t *testing.T) {
	f := setupFixture(t)
	p, _ := f.richSource()
	live := f.publishRich(p)
	target := permissionScenarioSpace(f, "edit")
	parent := f.page(target.ID, 0, "Target")
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	f.addSpaceMember(target.ID, member)
	for _, library := range []string{templateLibraryPath, directoryLibrary} {
		query := fmt.Sprintf("%s?forSpace=%d&parent=%d", library, target.ID, parent.ID)
		f.request(f.admin, "GET", query+"&userId=1", 200, nil, nil)
		f.request(f.member, "GET", fmt.Sprintf("%s&userId=%d", query, member), 404, nil, nil)
		f.request(f.member, "GET", fmt.Sprintf("%s?userId=%d&forSpace=%d", library, member, target.ID), 404, nil, nil)
	}
	c := richCommand(live, member)
	c["librarySpace"], c["space"] = 1, target.ID
	f.request(f.member, "POST", templatePath+"/preview", 404, c, nil)
}

func TestRichTemplateStarterRejectsSourceFreePrivateReferences(t *testing.T) {
	f := setupFixture(t)
	p, url := f.richSource()
	for _, body := range []string{fmt.Sprintf(`<a href="/?page=%d">private</a>`, p.ID), `<img src="` + url + `">`} {
		starter := map[string]any{"name": "secret", "title": "secret", "rich": true, "body": body}
		draft := map[string]any{"name": "space", "nodes": []any{map[string]any{"title": "start"}}, "starterPages": []any{starter}}
		f.changeTree(spaceLibrary, "draft", treeRecord{}, draft, 400)
		delete(draft, "starterPages")
		draft["starterDirectories"] = []any{map[string]any{"name": "folder", "nodes": []any{starter}}}
		f.changeTree(spaceLibrary, "draft", treeRecord{}, draft, 400)
	}
}

func TestRichTemplateSharedBranchFileUsesSelectedOwnerOnce(t *testing.T) {
	f := setupFixture(t)
	parent := f.page(1, 0, "A")
	owner := f.page(1, parent.ID, "B")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "data.txt", []byte("data")), &file)
	for _, p := range []Page{owner, parent} {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">data</a></p>`}, nil)
	}
	var capture struct{ Draft map[string]any }
	path := fmt.Sprintf("%s?userId=1&source=%d", directoryLibrary, parent.ID)
	f.request(f.admin, "GET", path, 200, nil, &capture)
	capture.Draft["nodes"].([]any)[1].(map[string]any)["optional"] = true
	d := f.changeTree(directoryLibrary, "draft", treeRecord{}, capture.Draft, 200)
	live := f.changeTree(directoryLibrary, "publish", d, nil, 200)
	var listing []struct {
		Branches []struct {
			FileCount, FileBytes int
			Requires             []int
		}
	}
	f.request(f.admin, "GET", directoryLibrary+"?userId=1", 200, nil, &listing)
	if len(listing) != 1 || len(listing[0].Branches) != 2 || listing[0].Branches[1].FileCount != 1 || listing[0].Branches[1].FileBytes != 4 || fmt.Sprint(listing[0].Branches[0].Requires) != "[1]" {
		t.Fatal(listing)
	}
	c := map[string]any{"space": 1, "userId": 1, "template": fmt.Sprintf("directory:%d", live.ID), "version": live.Version, "name": "AB"}
	var preview struct {
		Token                string
		FileCount, FileBytes int
	}
	f.request(f.admin, "POST", templatePath+"/preview", 200, c, &preview)
	if preview.FileCount != 1 || preview.FileBytes != 4 {
		t.Fatal(preview)
	}
	c["skip"] = []string{"1"}
	f.request(f.admin, "POST", templatePath+"/preview", 400, c, nil)
	delete(c, "skip")
	c["token"] = preview.Token
	var out templateResponse
	f.request(f.admin, "POST", templatePath, 201, c, &out)
	var a, b Page
	f.request(f.admin, "GET", Page{ID: out.Root}.api(), 200, nil, &a)
	f.request(f.admin, "GET", Page{ID: out.Root + 1}.api(), 200, nil, &b)
	ids := attachmentIDs(a.HTML)
	if len(ids) != 1 || strings.Contains(a.HTML, file["url"]) || !strings.Contains(b.HTML, ids[0]) {
		t.Fatal(a.HTML, b.HTML)
	}
	var page, refs int64
	if err := f.app.db.QueryRow("SELECT page_id,(SELECT count(DISTINCT page_id) FROM document_attachment_refs WHERE file_id=?) FROM files WHERE id=?", ids[0], ids[0]).Scan(&page, &refs); err != nil || page != b.ID || refs != 2 {
		t.Fatal(err, page, refs)
	}
}

func TestRichTemplateReboundNodeRequiresOriginalMetadataSource(t *testing.T) {
	f := setupFixture(t)
	original := f.page(1, 0, "Private title")
	linked := f.changeTemplate("publish", f.changeTemplate("draft", libraryRecord{}, map[string]any{"name": "Basis", "title": "Neutral", "body": "replacement"}, 200), nil, 200)
	node := map[string]any{"title": original.Title, "tags": "private tag", "source": original.ID, "pageId": linked.ID, "version": linked.Version}
	draft := f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "Tree", "nodes": []any{node}}, 200)
	live := f.changeTree(directoryLibrary, "publish", draft, nil, 200)
	cmd := map[string]any{"template": "directory:1", "name": "New", "version": live.Version, "userId": 1, "space": 1}
	var plan templateResponse
	f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &plan)
	if len(plan.Pages) != 1 || plan.Pages[0].Tags != "private tag" || !strings.Contains(plan.Pages[0].HTML, "replacement") {
		t.Fatal(plan)
	}
	cmd["token"] = plan.Token
	if _, err := f.app.db.Exec("INSERT INTO page_restrictions VALUES(?)", original.ID); err != nil {
		t.Fatal(err)
	}
	if data := f.request(f.admin, "GET", directoryLibrary+"?userId=1", 200, nil, nil); strings.TrimSpace(string(data)) != "[]" {
		t.Fatal(string(data))
	}
	f.request(f.admin, "GET", directoryLibrary+"?userId=1&edit=1", 404, nil, nil)
	f.request(f.admin, "POST", templatePath+"/preview", 404, cmd, nil)
	f.request(f.admin, "POST", templatePath, 404, cmd, nil)
	f.changeTree(directoryLibrary, "publish", live, nil, 404)
}

func TestRichTemplateRepairAndDisable(t *testing.T) {
	for _, remove := range []string{"bytes", "reference"} {
		t.Run(remove, func(t *testing.T) {
			f := setupFixture(t)
			source, url := f.richSource()
			live := f.publishRich(source)
			status := 409
			if remove == "bytes" {
				if err := os.Remove(filepath.Join(f.app.uploads, strings.TrimPrefix(url, "/files/"))); err != nil {
					t.Fatal(err)
				}
			} else {
				var fresh Page
				f.request(f.admin, "GET", source.api(), 200, nil, &fresh)
				f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: "<p>no file</p>", Revision: fresh.Revision, Epoch: fresh.Epoch}, nil)
				status = 404
			}
			f.request(f.admin, "POST", templatePath+"/preview", status, richCommand(live, 1), nil)
			f.changeTemplate("publish", live, nil, status)
			var rec libraryRecord
			f.request(f.admin, "GET", templateLibraryPath+"?userId=1&edit=1", 200, nil, &rec)
			if rec.Preview.HTML != "" || !strings.Contains(rec.Draft.Body, url) {
				t.Fatal(rec)
			}
			disabled := f.changeTemplate("disable", rec, nil, 200)
			if disabled.Version != 0 || disabled.Preview.Title != "" {
				t.Fatal(disabled)
			}
			repaired := f.changeTemplate("draft", disabled, map[string]any{"name": "fixed", "source": source.ID, "title": "Fixed", "rich": true, "body": "<p>no file</p>"}, 200)
			f.changeTemplate("publish", repaired, nil, 200)
		})
	}
}

func TestRichTemplateLocalAbsoluteFileAndStagingQuota(t *testing.T) {
	for _, absolute := range []bool{true, false} {
		t.Run(fmt.Sprintf("absolute=%t", absolute), func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "Absolute")
			var body strings.Builder
			for _, name := range []string{"first.txt", "second.txt"} {
				var upload map[string]string
				f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte("file")), &upload)
				url := upload["url"]
				if absolute {
					url = fmt.Sprintf("http://knovia.test:%d%s", 8000+f.generation, url)
				}
				fmt.Fprintf(&body, `<a href="%s">%s</a>`, url, name)
			}
			f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<table><tbody><tr><td><p><strong>{{系统}}</strong></p></td></tr></tbody></table><p>` + body.String() + "</p>"}, nil)
			live := f.publishRich(p)
			cmd := richCommand(live, 1)
			var plan templateResponse
			f.request(f.admin, "POST", templatePath+"/preview", 200, cmd, &plan)
			cmd["token"] = plan.Token
			if absolute {
				f.request(f.admin, "POST", templatePath, 201, cmd, nil)
				return
			}
			f.quota("user", 1, 12) // Original 8 + first 4 fit. The second must fail.
			f.request(f.admin, "POST", templatePath, 413, cmd, nil)
			files, err := os.ReadDir(filepath.Join(f.app.uploads, ".bulk-staging"))
			if err != nil || len(files) != 0 {
				t.Fatal(err, files)
			}
			if usage := f.usage(); usage.Reserved != 0 || usage.Uploads != 8 {
				t.Fatal(usage)
			}
			var count int
			if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM pages)+(SELECT count(*) FROM files)+(SELECT count(*) FROM template_instances)").Scan(&count); err != nil || count != 3 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestRichTemplateSelectionChecksVersionAndUpload(t *testing.T) {
	f := setupFixture(t)
	m := f.addAccountTestMember()
	f.allowDefaultPages(m, "edit")
	source, _ := f.richSource()
	live := f.publishRich(source)
	path := fmt.Sprintf("%s?userId=%d&selection=%d&version=%d", templateLibraryPath, m, live.ID, live.Version)
	f.request(f.member, "HEAD", path, 200, nil, nil)
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Limited','','["read","create","download","copy"]'); UPDATE spaces SET default_role='set:99'`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "HEAD", path, 404, nil, nil)
	if _, err := f.app.db.Exec("UPDATE spaces SET default_role='edit'"); err != nil {
		t.Fatal(err)
	}
	f.changeTemplate("publish", live, nil, 200)
	f.request(f.member, "HEAD", path, 404, nil, nil)
}

func TestRichTemplateManagerRevisionCheck(t *testing.T) {
	f := setupFixture(t)
	page := f.changeTemplate("draft", libraryRecord{}, templateDraft(), 200)
	tree := f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "Tree", "nodes": []any{map[string]any{"title": "first"}}}, 200)
	for _, lib := range []string{templateLibraryPath, directoryLibrary} {
		f.request(f.admin, "HEAD", lib+"?userId=1&edit=1&revision=1", 200, nil, nil)
	}
	f.changeTemplate("publish", page, nil, 200)
	f.changeTree(directoryLibrary, "publish", tree, nil, 200)
	for _, lib := range []string{templateLibraryPath, directoryLibrary} {
		f.request(f.admin, "HEAD", lib+"?userId=1&edit=1&revision=1", 404, nil, nil)
	}
}

func TestRichTemplateSelectionSkipsOptionalFileDescendants(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Limited','','["read","create","download","copy"]')`); err != nil {
		t.Fatal(err)
	}
	f.allowDefaultPages(member, "set:99")
	p, _ := f.richSource()
	live := f.publishRich(p)
	draft := f.changeTree(directoryLibrary, "draft", treeRecord{}, map[string]any{"name": "Folder", "nodes": []any{
		map[string]any{"title": "Root"}, map[string]any{"title": "Optional", "depth": 1, "optional": true}, map[string]any{"depth": 2, "pageId": live.ID, "version": live.Version, "tags": "files"},
	}}, 200)
	folder := f.changeTree(directoryLibrary, "publish", draft, nil, 200)
	path := fmt.Sprintf("%s?userId=%d&selection=%d&version=%d", directoryLibrary, member, folder.ID, folder.Version)
	f.request(f.member, "HEAD", path, 404, nil, nil)
	f.request(f.member, "HEAD", path+"&skip=1", 200, nil, nil)
	f.request(f.member, "HEAD", path+"&skip=2", 404, nil, nil)
	if _, err := f.app.db.Exec(`UPDATE permission_sets SET abilities='["read","create","download","upload","copy"]' WHERE id=99`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "HEAD", path, 404, nil, nil)
	f.request(f.member, "HEAD", path+"&skip=1", 200, nil, nil)
}

func TestRichTemplateLiteralFilePath(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprintf("source=%v", bound), func(t *testing.T) {
			f := setupFixture(t)
			member := f.addAccountTestMember()
			if _, err := f.app.db.Exec(`INSERT INTO permission_sets VALUES(99,1,'Limited','','["read","create","copy"]')`); err != nil {
				t.Fatal(err)
			}
			f.allowDefaultPages(member, "set:99")
			var source int64
			if bound {
				source = f.page(1, 0, "Source").ID
			}
			draft := f.changeTemplate("draft", libraryRecord{}, map[string]any{"name": fmt.Sprintf("Literal %d", source), "title": "Examples", "source": source, "rich": true, "body": "<p>Locate /files/ here</p>"}, 200)
			live := f.changeTemplate("publish", draft, nil, 200)
			cmd := map[string]any{"template": fmt.Sprintf("custom:%d", live.ID), "userId": member, "space": 1, "version": live.Version}
			f.request(f.member, "POST", templatePath+"/preview", 200, cmd, nil)
			f.request(f.member, "HEAD", fmt.Sprintf("%s?userId=%d&selection=%d&version=%d", templateLibraryPath, member, live.ID, live.Version), 200, nil, nil)
		})
	}
}
