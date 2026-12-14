package knovia

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"testing"
)

const combinedExportQuery = "/export?format=markdown&children=1&layout=combined"

func TestCombinedMarkdownChapters(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "手册")
	last := f.page(1, root.ID, "操作")
	first := f.page(1, root.ID, "操作")
	child := f.page(1, first.ID, "设置")
	if _, err := f.app.db.Exec("UPDATE pages SET sort=-1 WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	save := func(p Page, source string) {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: source}, nil)
	}
	save(root, fmt.Sprintf(`<h2>阅读说明</h2><h4>注意</h4><pre><code class="language-bash"># 不是标题
echo ok</code></pre><p><span data-page-ref="%d"></span> <a href="/?page=%d#where">跳到设置</a> <a href="/?page=%d">末章</a></p>`, first.ID, child.ID, last.ID))
	save(first, `<h3>准备工作</h3><ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p>确认准备</p></li></ul>`)
	save(child, `<h4 id="where">入口</h4><p><a href="#where">返回入口</a></p>`)
	deep := child
	for _, title := range []string{"四", "五", "六", "七"} {
		deep = f.page(1, deep.ID, title)
	}
	save(deep, "<h1>细节</h1>")
	md := string(f.request(f.admin, "GET", root.api()+combinedExportQuery+"&attachments=1", 200, nil, nil))
	ordered := []string{"# 手册", "## 阅读说明", "#### 注意", "# 不是标题\necho ok",
		fmt.Sprintf("[操作](#page-%d)", first.ID), fmt.Sprintf("[跳到设置](#page-%d-section-1)", child.ID),
		fmt.Sprintf("[末章](#page-%d)", last.ID), "## 操作", "### 准备工作", "[x] 确认准备", "### 设置",
		fmt.Sprintf(`<a id="page-%d-section-1"></a>`, child.ID), "#### 入口", fmt.Sprintf("[返回入口](#page-%d-section-1)", child.ID),
		"#### 四", "##### 五", "###### 六", "**手册 › 操作 › 设置 › 四 › 五 › 六 › 七**", "**手册 › 操作 › 设置 › 四 › 五 › 六 › 七 › 细节**",
		fmt.Sprintf(`<a id="page-%d"></a>`, last.ID), "## 操作"}
	rest := md
	for _, want := range ordered {
		_, after, ok := strings.Cut(rest, want)
		if !ok {
			t.Fatalf("missing or out of order %q in:\n%s", want, md)
		}
		rest = after
	}
	if strings.Contains(md, "#######") || !strings.Contains(md, "```bash\n# 不是标题\necho ok\n```") {
		t.Fatalf("heading overflow or damaged code block:\n%s", md)
	}
}

func TestCombinedMarkdownPermissionsAndAttachments(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	root := f.page(space.ID, 0, "对外手册")
	visible := f.page(space.ID, root.ID, "公开部分")
	hidden := f.page(space.ID, visible.ID, "内部讨论")
	promoted := f.page(space.ID, hidden.ID, "操作步骤")
	outside := f.page(space.ID, 0, "附录")
	setPermissionRows(f, hidden, "none")
	setPermissionRows(f, promoted, "inherit", pageGrant{User: reader.id, Role: "view"})
	var included, excluded, shared map[string]string
	for _, test := range []struct {
		page   Page
		name   string
		result *map[string]string
	}{{promoted, "附件 (1).txt", &included}, {hidden, "秘密.txt", &excluded}, {outside, "图.png", &shared}} {
		f.request(f.admin, "POST", test.page.api()+"/files", 201, uploadBody(t, test.name, []byte(test.name)), test.result)
	}
	f.request(f.admin, "PUT", hidden.api(), 200, saveInput{Title: hidden.Title, HTML: "<p>机密正文</p>"}, nil)
	source := fmt.Sprintf(`<p><span data-page-ref="%d"></span> <span data-page-ref="%d"></span></p><p><a href="%s">下载</a></p>
		<img src="%s" alt="图片"><img src="http://knovia.test:8001%s" alt="重复"><img src="https://elsewhere.example%s" alt="外站图片">
		<a href="%s">受限附件</a>`, hidden.ID, outside.ID, included["url"], shared["url"], shared["url"], shared["url"], excluded["url"])
	f.request(f.admin, "PUT", promoted.api(), 200, saveInput{Title: promoted.Title, HTML: source}, nil)
	f.request(reader.client, "GET", hidden.api()+combinedExportQuery, 404, nil, nil)
	direct := string(f.request(reader.client, "GET", root.api()+combinedExportQuery, 200, nil, nil))
	for _, want := range []string{"# 对外手册", "## 公开部分", "### 操作步骤", inaccessiblePageTitle, "http://knovia.test:8001" + included["url"], fmt.Sprintf("http://knovia.test:8001/?page=%d", outside.ID)} {
		if !strings.Contains(direct, want) {
			t.Fatalf("missing %q in:\n%s", want, direct)
		}
	}
	if strings.Contains(direct, hidden.Title) || strings.Contains(direct, "机密正文") {
		t.Fatalf("hidden chapter leaked:\n%s", direct)
	}
	data := f.request(reader.client, "GET", root.api()+combinedExportQuery+"&attachments=1", 200, nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) != 3 {
		t.Fatalf("expected one document and two files: %v", err)
	}
	md, err := fs.ReadFile(archive, root.Title+".md")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(md, []byte("http://knovia.test:8001"+shared["url"])) || !bytes.Contains(md, []byte("https://elsewhere.example"+shared["url"])) {
		t.Fatalf("incorrect handling of absolute image URLs:\n%s", md)
	}
	for _, file := range []map[string]string{included, shared} {
		path := "files/" + file["id"] + "/" + file["name"]
		content, err := fs.ReadFile(archive, path)
		if err != nil || string(content) != file["name"] {
			t.Fatalf("missing attachment %s: %v", path, err)
		}
		link := "files/" + file["id"] + "/" + url.PathEscape(file["name"])
		if !bytes.Contains(md, []byte(link)) {
			t.Fatalf("no local link to %q in:\n%s", link, md)
		}
	}
}
