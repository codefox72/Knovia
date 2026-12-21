package knovia

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

type fixture struct {
	clientIPs     sync.Map
	nextIP        atomic.Uint32
	t             *testing.T
	app           *Server
	generation    int
	admin, member *http.Client
	dir           string
}

func browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

func setupFixture(t *testing.T) *fixture {
	return setupLanguageFixture(t, "zh-CN")
}

func setupLanguageFixture(t *testing.T, lang string) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), admin: browser(t), member: browser(t)}
	f.start()
	t.Cleanup(func() { f.app.Close() })
	f.request(f.admin, "POST", "/api/setup", 201, map[string]string{"defaultLanguage": lang, "email": "admin@example.test", "name": "管理员", "password": "admin secret"}, nil)
	if _, err := f.app.db.Exec("UPDATE space_profiles SET sharing=1 WHERE space_id=1"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) start() {
	f.t.Helper()
	app, err := Open(filepath.Join(f.dir, "knovia.db"), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.app = app
	f.generation++
}

func (f *fixture) request(client *http.Client, method, path string, status int, body any, out any, headers ...http.Header) []byte {
	f.t.Helper()
	var reader io.Reader
	var kind string
	switch v := body.(type) {
	case nil:
	case payload:
		reader = bytes.NewReader(v.data)
		kind = v.kind
	default:
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
		kind = "application/json"
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://knovia.test:%d", 8000+f.generation)+path, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	// Each simulated browser has a stable address, including across requests.
	ip, _ := f.clientIPs.LoadOrStore(client, fmt.Sprintf("[2001:db8::%x]:8080", f.nextIP.Add(1)))
	req.RemoteAddr = ip.(string)
	for _, header := range headers {
		for key, values := range header {
			req.Header[key] = values
		}
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	for _, cookie := range client.Jar.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	f.app.ServeHTTP(recorder, req)
	resp := recorder.Result()
	client.Jar.SetCookies(req.URL, resp.Cookies())
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	if resp.StatusCode != status {
		f.t.Fatalf("%s %s returned %d, want %d: %s", method, path, resp.StatusCode, status, data)
	}
	if out != nil {
		if err = json.Unmarshal(data, out); err != nil {
			f.t.Fatalf("decode %s: %v", data, err)
		}
	}
	return data
}

func (f *fixture) addTestMember(email, name, password string) {
	f.t.Helper()
	hash, err := hashAccountPassword(password)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.app.db.Exec("INSERT INTO users(email,name,password) VALUES (?,?,?)", email, name, hash); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) addSpaceMember(space, user int64) {
	f.t.Helper()
	tx, err := f.app.db.Begin()
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback()
	if err = addSpaceMember(tx, 1, space, user); err != nil {
		f.t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) allowDefaultPages(user int64, role string) {
	f.t.Helper()
	f.addSpaceMember(1, user)
	f.request(f.admin, "POST", "/api/spaces/1/settings", 200,
		map[string]any{"action": "space", "name": "知识库", "defaultRole": role}, nil)
}

func (f *fixture) page(space, parent int64, title string) Page {
	f.t.Helper()
	var p Page
	f.request(f.admin, "POST", "/api/pages", 201, Page{Space: space, Parent: parent, Title: title}, &p)
	return p
}
func (p Page) api() string { return fmt.Sprintf("/api/pages/%d", p.ID) }

type payload struct {
	data []byte
	kind string
}

func uploadBody(t *testing.T, name string, data []byte) payload {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	f, err := m.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	return payload{b.Bytes(), m.FormDataContentType()}
}

func TestPermissionsSharingAndDiskAttachments(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "成员", "member secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "专用", Sharing: true, DefaultRole: "none"}, &space)
	root := f.page(space.ID, 0, "内部")
	child := f.page(space.ID, root.ID, "设计说明")
	f.request(f.member, "GET", child.api(), 404, nil, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "group", "name": "设计"}, nil)
	f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "member", "group": 1, "user": 2}, nil)
	access := map[string]any{"restricted": true, "grants": []map[string]any{{"group": 1, "role": "view"}}}
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, access, nil)
	f.addSpaceMember(space.ID, 2)
	f.request(f.member, "GET", child.api(), 200, nil, &child)
	f.request(f.member, "PUT", child.api(), 404, saveInput{Title: "修改"}, nil)
	access["grants"].([]map[string]any)[0]["role"] = "edit"
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, access, nil)
	f.request(f.member, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: "<p>中文搜索<script>danger()</script></p>", Body: "中文搜索"}, &child)
	if strings.Contains(child.HTML, "<script") {
		t.Fatalf("unsanitized HTML: %q", child.HTML)
	}
	var file map[string]string
	f.request(f.member, "POST", child.api()+"/files", 201, uploadBody(t, "示例.txt", []byte("file contents")), &file)
	stored, err := os.ReadFile(filepath.Join(f.dir, "uploads", file["id"]))
	if err != nil || string(stored) != "file contents" {
		t.Fatalf("attachment file: %q, %v", stored, err)
	}
	anonymous := browser(t)
	f.request(anonymous, "GET", file["url"], 401, nil, nil)
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]bool{"restricted": false}, nil)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"public": true, "descendants": true}, &root)
	record := testShare(f, f.admin, root, true, false)
	selectShareChapters(f, f.admin, record.ID, child.ID)
	f.request(anonymous, "GET", publicChapterPath(root.ShareID, child.ID), 200, nil, nil)
	f.request(anonymous, "GET", "/api/public/"+fmt.Sprint(child.ID), 404, nil, nil)
	f.request(anonymous, "GET", publicChapterPath(root.ShareID, child.ID)+file["url"], 404, nil, nil)
	f.request(f.admin, "PUT", root.api()+"/permissions", 200, map[string]any{"restricted": true, "grants": []pageGrant{{Group: 1, Role: "none"}}}, nil)
	f.request(f.member, "GET", child.api(), 404, nil, nil)
	var hits []Page
	f.request(f.member, "GET", "/api/search?q=中文", 200, nil, &hits)
	if len(hits) != 0 {
		t.Fatalf("private search result: %+v", hits)
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(anonymous, "GET", file["url"], 401, nil, nil)
	f.request(f.admin, "DELETE", root.api(), 200, nil, nil)
	if _, err = os.Stat(filepath.Join(f.dir, "uploads", file["id"])); !os.IsNotExist(err) {
		t.Fatalf("purged attachment remains: %v", err)
	}
}

func TestRevisionHistoryAndRestart(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "协作")
	first := saveInput{Title: "第一版", HTML: "<p>原始正文</p>", Body: "原始正文", State: "AQ=="}
	f.request(f.admin, "PUT", p.api(), 200, first, &p)
	response := saveInput{Revision: p.Revision, Title: "第二版", HTML: "<p>更新正文</p>", Body: "更新正文", State: "Ag=="}
	f.request(f.admin, "PUT", p.api(), 200, response, &p)
	var conflict Page
	f.request(f.admin, "PUT", p.api(), 409, first, &conflict)
	if conflict.Revision != 2 || conflict.Title != "第二版" {
		t.Fatalf("invalid conflict response: %+v", conflict)
	}
	var versions []Version
	f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 || versions[0].Title != "第一版" {
		t.Fatalf("invalid history: %+v", versions)
	}
	f.request(f.admin, "POST", p.api()+"/restore", 200, map[string]int64{"id": versions[0].ID}, &p)
	first.Revision = p.Revision
	f.request(f.admin, "PUT", p.api(), 409, first, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	if p.Title != "第一版" || p.State != "AQ==" || p.Epoch != 1 {
		t.Fatalf("unexpected restored page: %+v", p)
	}
}

func TestTreeCopyAndImport(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "根")
	child := f.page(1, root.ID, "子")
	other := f.page(1, 0, "其他")
	f.request(f.admin, "PATCH", other.api(), 200, map[string]int64{"parent": 0, "before": root.ID}, nil)
	var pages []Page
	f.request(f.admin, "GET", "/api/pages?space=1", 200, nil, &pages)
	if pages[0].ID != other.ID {
		t.Fatalf("invalid ordering: %+v", pages)
	}
	f.request(f.admin, "PATCH", root.api(), 400, map[string]int64{"parent": child.ID}, nil)
	var copied Page
	f.request(f.admin, "POST", root.api()+"/copy", 201, map[string]int64{"space": 1}, &copied)
	f.request(f.admin, "GET", "/api/pages?space=1", 200, nil, &pages)
	var copiedChild bool
	for _, page := range pages {
		if page.Parent == copied.ID && page.Title == "子" {
			copiedChild = true
		}
	}
	if !copiedChild {
		t.Fatalf("missing copied child in %+v", pages)
	}
	archive := f.request(f.admin, "GET", copied.api()+"/export?zip=1", 200, nil, nil)
	listing, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(listing.File) != 2 {
		t.Fatalf("unexpected ZIP: %v %v", listing, err)
	}
	f.request(f.admin, "POST", "/api/import?space=1", 201, uploadBody(t, "样本.md", []byte("# 中国文档\n\n测试附件路径")), nil)
	var hits []Page
	f.request(f.admin, "GET", "/api/search?q=中国", 200, nil, &hits)
	if len(hits) != 1 || hits[0].Title != "样本" {
		t.Fatalf("unexpected results: %+v", hits)
	}
}

func TestZIPImportPreservesFilesPageLinksAndHierarchy(t *testing.T) {
	f := setupFixture(t)
	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	for name, data := range map[string]string{
		"项目.md":     "# 项目\n\n[打开说明](项目/说明.md)\n\n[附件](项目/示例.txt)",
		"项目/说明.md":  "# 说明\n\n这是子页面。",
		"项目/示例.txt": "some bytes",
	} {
		part, err := zipWriter.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(part, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", "/api/import?space=1", 201, uploadBody(t, "Notion.zip", archive.Bytes()), nil)
	var pages []Page
	f.request(f.admin, "GET", "/api/pages?space=1", 200, nil, &pages)
	if len(pages) != 2 || pages[0].Parent != 0 && pages[1].Parent != 0 {
		t.Fatalf("unexpected hierarchy %+v", pages)
	}
	root, child := pages[0], pages[1]
	if root.Title != "项目" {
		root, child = child, root
	}
	if child.Parent != root.ID {
		t.Fatalf("child parent = %d, want %d", child.Parent, root.ID)
	}
	f.request(f.admin, "GET", root.api(), 200, nil, &root)
	if !strings.Contains(root.HTML, fmt.Sprintf(`href="/?page=%d"`, child.ID)) || !strings.Contains(root.HTML, `href="/files/`) {
		t.Fatalf("archive references not rewritten: %s", root.HTML)
	}
	exported := f.request(f.admin, "GET", "/api/spaces/1/export?format=markdown", 200, nil, nil)
	result, err := zip.NewReader(bytes.NewReader(exported), int64(len(exported)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.File) != 3 {
		t.Fatalf("ZIP entries = %d, want 3", len(result.File))
	}
}

func TestMentionsAndSynchronizedBlocks(t *testing.T) {
	f := setupFixture(t)
	f.addTestMember("member@example.test", "成员", "sample password")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "sample password"}, nil)
	f.allowDefaultPages(2, "view")
	p := f.page(1, 0, "团队文档")
	block := "abcdef12-abcd-4abc-8abc-0123456789ab"
	document := fmt.Sprintf(`<div data-kind="sync-source" data-source="{&quot;id&quot;:&quot;%s&quot;,&quot;text&quot;:&quot;共享内容&quot;}">共享内容</div><p><span data-mention="2">@成员</span></p>`, block)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: document, Body: "共享内容"}, &p)
	var response map[string]string
	path := fmt.Sprintf("/api/blocks/%d/%s", p.ID, block)
	f.request(f.member, "GET", path, 200, nil, &response)
	if response["text"] != "共享内容" {
		t.Fatalf("unexpected sync content: %+v", response)
	}
	f.request(browser(t), "GET", path, 401, nil, nil)
	var notifications []notification
	f.request(f.member, "GET", "/api/notifications", 200, nil, &notifications)
	notifications = excludingMembershipAlerts(notifications)
	if len(notifications) != 1 || notifications[0].Page != p.ID || notifications[0].Seen {
		t.Fatalf("unexpected mentions: %+v", notifications)
	}
	f.request(f.member, "POST", "/api/notifications", 200, nil, &notifications)
	notifications = excludingMembershipAlerts(notifications)
	if !notifications[0].Seen {
		t.Fatal("notification not marked as read")
	}
}

func TestConfiguredPrefixWithSecureCookie(t *testing.T) {
	assets := fstest.MapFS{"index.html": {Data: []byte(`<html><head><base href="/"></head></html>`)}}
	db := filepath.Join(t.TempDir(), "knovia.db")
	app, err := OpenWithOptions(db, assets, Options{BasePath: "/team/docmost", SecureCookie: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, path := range []string{"/index.html", "/team/docmost/index.html"} {
		request := httptest.NewRequest("GET", path, nil)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `<base href="/team/docmost/">`) {
			t.Fatalf("prefix response %s: %d %s", path, response.Code, response.Body)
		}
	}
	request := httptest.NewRequest("POST", "/api/setup", strings.NewReader(`{"name":"管理员","email":"prefix@example.test","password":"prefix password"}`))
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	cookies := response.Result().Cookies()
	if response.Code != 201 || len(cookies) != 1 || cookies[0].Path != "/team/docmost/" || !cookies[0].Secure {
		t.Fatalf("proxy cookie %d: %v", response.Code, cookies)
	}
	if invalid, err := OpenWithOptions(db, assets, Options{BasePath: `/"><script>`}); err == nil {
		invalid.Close()
		t.Fatal("accepted invalid base path")
	}
}

func TestDocumentFilesPreserveLegacyContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "knovia.db")
	app, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.db.Exec(`INSERT INTO spaces(id,name) VALUES(1,'legacy');
		INSERT INTO pages(id,space_id,title,html,body,state) VALUES(1,1,'旧文档','<p>正文</p>','正文','AA==')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err = Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	files, err := filepath.Glob(filepath.Join(dir, "documents", "1", "*", "page.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one Markdown revision, got %v, %v", files, err)
	}
	md, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(md), "正文") {
		t.Fatalf("Markdown: %q, %v", md, err)
	}
	var html string
	if err := app.db.QueryRow("SELECT html FROM pages WHERE id=1").Scan(&html); err != nil || html != "" {
		t.Fatalf("legacy HTML still in SQLite: %q, %v", html, err)
	}
}

func TestBackupRestoresSiteAndKeepsOfflineLinks(t *testing.T) {
	f := setupFixture(t)
	first := f.page(1, 0, "入口")
	second := f.page(1, first.ID, "图片")
	var file map[string]string
	f.request(f.admin, "POST", second.api()+"/files", 201, uploadBody(t, "示例 图片.png", []byte("image test")), &file)
	f.request(f.admin, "PUT", first.api(), 200, saveInput{
		Title: first.Title, Body: "图片",
		HTML: fmt.Sprintf(`<p><a href="/?page=%d">图片</a><img src="%s" alt="预览"></p>`, second.ID, file["url"]),
	}, &first)
	destination := filepath.Join(t.TempDir(), "knovia.zip")
	if err := f.app.Backup(destination); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	restored := t.TempDir()
	var markdown string
	var offlineFile bool
	for _, entry := range archive.File {
		in, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name == fmt.Sprintf("reading/pages/%d.md", first.ID) {
			markdown = string(data)
		}
		if entry.Name == "reading/files/"+file["id"]+"/示例 图片.png" {
			offlineFile = string(data) == "image test"
		}
		relative, ok := strings.CutPrefix(entry.Name, "data/")
		if !ok {
			continue
		}
		target := filepath.Join(restored, filepath.FromSlash(relative))
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pageLink := fmt.Sprintf("../pages/%d/%d.md", first.ID, second.ID)
	if !offlineFile || !strings.Contains(markdown, pageLink) || !strings.Contains(markdown, "../files/"+file["id"]+"/") {
		t.Fatalf("offline references: %q, attachment: %v", markdown, offlineFile)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.dir = restored
	f.start()
	var got Page
	f.request(f.admin, "GET", first.api(), 200, nil, &got)
	if got.HTML != first.HTML || got.Revision != first.Revision {
		t.Fatalf("restored page: %+v", got)
	}
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
	var versions []Version
	f.request(f.admin, "GET", first.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 || versions[0].HTML != first.HTML {
		t.Fatalf("restored history: %+v", versions)
	}
}

func TestDataDirectoryRejectsConcurrentOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knovia.db")
	first, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Open(path, nil)
	if err == nil {
		second.Close()
		first.Close()
		t.Fatal("a second process could migrate or prune files while the first owns the store")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Close()
}

func TestConcurrentDocumentSavesCommitOneVersion(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "并发")
	pageDir := filepath.Join(f.app.documents, fmt.Sprint(p.ID))
	initial, err := os.ReadDir(pageDir)
	if err != nil {
		t.Fatal(err)
	}
	var inputs = []string{"<p>甲</p>", "<p>乙</p>"}
	results := make(chan int, len(inputs))
	for _, input := range inputs {
		go func() {
			body, err := json.Marshal(saveInput{Revision: p.Revision, Epoch: p.Epoch, Title: p.Title, HTML: input, Body: input})
			if err != nil {
				results <- 0
				return
			}
			req := httptest.NewRequest("PUT", "http://knovia.test"+p.api(), bytes.NewReader(body))
			for _, cookie := range f.admin.Jar.Cookies(req.URL) {
				req.AddCookie(cookie)
			}
			response := httptest.NewRecorder()
			f.app.ServeHTTP(response, req)
			results <- response.Code
		}()
	}
	counts := map[int]int{}
	for range inputs {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("unexpected response codes: %v", counts)
	}
	versions, err := os.ReadDir(pageDir)
	if err != nil || len(versions) != len(initial)+1 {
		t.Fatalf("concurrent saves retained %d versions, want %d: %v", len(versions), len(initial)+1, err)
	}
	var saved Page
	f.request(f.admin, "GET", p.api(), 200, nil, &saved)
	if saved.Revision != p.Revision+1 || (saved.HTML != inputs[0] && saved.HTML != inputs[1]) {
		t.Fatalf("unexpected committed revision: %+v", saved)
	}
	previousDirectory := f.app.documents
	f.app.documents = filepath.Join(f.dir, "knovia.db")
	f.request(f.admin, "PUT", p.api(), 500, saveInput{Revision: saved.Revision, Epoch: saved.Epoch, Title: "写入失败"}, nil)
	f.app.documents = previousDirectory
	var after Page
	f.request(f.admin, "GET", p.api(), 200, nil, &after)
	if after.Revision != saved.Revision || after.HTML != saved.HTML {
		t.Fatalf("failed write changed visible revision: %+v", after)
	}
}

func TestDeletedPageIDIsNeverReassigned(t *testing.T) {
	f := setupFixture(t)
	old := f.page(1, 0, "旧页")
	f.request(f.admin, "PATCH", old.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", old.api(), 200, nil, nil)
	next := f.page(1, 0, "新页")
	if next.ID <= old.ID {
		t.Fatalf("page identifier was reused: %d → %d", old.ID, next.ID)
	}
	f.request(f.admin, "PUT", old.api(), 404, saveInput{Title: old.Title}, nil)
}

func TestHistoricalAttachmentSurvivesPurgingItsOriginalPage(t *testing.T) {
	f := setupFixture(t)
	owner := f.page(1, 0, "附件所有者")
	ref := f.page(1, 0, "另一个页面")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "共享 图片.png", []byte("image test")), &file)
	first := saveInput{Title: ref.Title, HTML: fmt.Sprintf(`<p><img src="%s" alt="示例"></p>`, file["url"])}
	f.request(f.admin, "PUT", ref.api(), 200, first, &ref)
	f.request(f.admin, "PUT", ref.api(), 200, saveInput{Revision: ref.Revision, Epoch: ref.Epoch, Title: ref.Title, HTML: "<p>当前内容</p>"}, &ref)
	f.request(f.admin, "PATCH", owner.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", owner.api(), 200, nil, nil)
	f.request(f.admin, "GET", file["url"], 200, nil, nil)
	f.request(browser(t), "GET", file["url"], 401, nil, nil)
	var versions []Version
	f.request(f.admin, "GET", ref.api()+"/history", 200, nil, &versions)
	f.request(f.admin, "POST", ref.api()+"/restore", 200, map[string]int64{"id": versions[0].ID}, &ref)
	zipBytes := f.request(f.admin, "GET", ref.api()+"/export?format=markdown&zip=1", 200, nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range archive.File {
		if item.Name == "files/"+file["id"]+"/共享 图片.png" {
			return
		}
	}
	t.Fatal("missing retained attachment in Markdown ZIP")
}

func TestFavoritesArePersonalAndRespectSpaceAccess(t *testing.T) {
	f := setupFixture(t)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "仅成员", DefaultRole: "none"}, &space)
	p := f.page(space.ID, 0, "标星")
	f.addTestMember("favorite@example.test", "读者", "reader password")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "favorite@example.test", "password": "reader password"}, nil)
	f.addSpaceMember(space.ID, 2)
	permission := map[string]any{"restricted": true, "grants": []pageGrant{{User: 2, Role: "view"}}}
	f.request(f.admin, "PUT", p.api()+"/permissions", 200, permission, nil)
	f.request(f.member, "POST", p.api()+"/favorite", 200, nil, nil)
	var member, owner []Page
	f.request(f.member, "GET", "/api/favorites", 200, nil, &member)
	f.request(f.admin, "GET", "/api/favorites", 200, nil, &owner)
	if len(member) != 1 || member[0].ID != p.ID || len(owner) != 0 {
		t.Fatalf("unexpected favorites: member=%+v owner=%+v", member, owner)
	}
	permission = map[string]any{"restricted": false}
	f.request(f.admin, "PUT", p.api()+"/permissions", 200, permission, nil)
	f.request(f.member, "GET", "/api/favorites", 200, nil, &member)
	if len(member) != 0 {
		t.Fatalf("favorite survived access revocation: %+v", member)
	}
}

func TestRestartRecoversAroundDocumentPublication(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "初稿")
	// A failure before publication can leave a staging directory.
	pageDir := filepath.Join(f.app.documents, fmt.Sprint(p.ID))
	staged, err := os.MkdirTemp(pageDir, ".pending-")
	if err != nil {
		t.Fatal(err)
	}
	// A failure after publication can leave an immutable but unreferenced revision.
	orphan, err := f.app.storeDocument(p.ID, "未提交", "<p>孤立</p>", "孤立", "")
	if err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Revision: p.Revision, Epoch: p.Epoch, Title: "已提交", HTML: "<p>正文</p>"}, &p)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var loaded Page
	f.request(f.admin, "GET", p.api(), 200, nil, &loaded)
	if loaded.Revision != p.Revision || loaded.HTML != p.HTML {
		t.Fatalf("committed revision lost after restart: %+v", loaded)
	}
	for _, path := range []string{staged, filepath.Join(pageDir, orphan)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("uncommitted content was not pruned: %s (%v)", path, err)
		}
	}
}

func TestSourceSaveProtectsCurrentCommentAnchors(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "源码")
	first := saveInput{Title: p.Title, HTML: "<p>初稿</p>", Body: "初稿"}
	f.request(f.admin, "PUT", p.api(), 200, first, &p)
	var comments []Comment
	f.request(f.admin, "POST", p.api()+"/comments", 200,
		Comment{Body: "保留选区", Anchor: `[0,"AA==","AQ=="]`}, &comments)
	source := saveInput{Title: p.Title, HTML: "<p>新源码</p>", Body: "新源码", Revision: p.Revision, Source: true}
	f.request(f.admin, "PUT", p.api(), 422, source, nil)
	source.PreservedAnchors = map[int64]string{comments[0].ID: comments[0].Anchor}
	f.request(f.admin, "PUT", p.api(), 200, source, &p)
	if p.Body != "新源码" || p.Epoch != source.Epoch+1 {
		t.Fatalf("expected a source replacement in a new epoch, got: %+v", p)
	}
	f.request(f.admin, "GET", p.api()+"/comments", 200, nil, &comments)
	if len(comments) != 1 || comments[0].Anchor != `[1,"AA==","AQ=="]` {
		t.Fatalf("expected the existing comment anchor to remain active: %+v", comments)
	}
	f.request(f.admin, "POST", p.api()+"/comments", 409,
		Comment{Body: "过期选区", Anchor: `[0,"AA==","AQ=="]`}, nil)
	stale := saveInput{Title: p.Title, Body: "过期草稿", Revision: p.Revision, Epoch: source.Epoch}
	f.request(f.admin, "PUT", p.api(), 409, stale, nil)
}

func TestHistoryRecordsFormattingButSkipsCollaborationOnlyUpdates(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "代码示例")
	save := saveInput{
		Title: page.Title, HTML: `<pre><code class="language-plaintext">const answer = 42</code></pre>`,
		Body: "const answer = 42", State: "AQ==",
	}
	f.request(f.admin, "PUT", page.api(), 200, save, &page)
	if _, err := f.app.db.Exec("UPDATE history SET created=unixepoch()-120 WHERE page_id=?", page.ID); err != nil {
		t.Fatal(err)
	}
	save.Revision, save.State = page.Revision, "Ag=="
	f.request(f.admin, "PUT", page.api(), 200, save, &page)
	if page.Revision != save.Revision+1 || page.State != save.State {
		t.Fatalf("collaboration-only save did not persist: revision %d, state %q", page.Revision, page.State)
	}
	var versions []Version
	f.request(f.admin, "GET", page.api()+"/history", 200, nil, &versions)
	if len(versions) != 1 {
		t.Fatalf("collaboration-only change produced %d snapshots, want 1", len(versions))
	}
	save.Revision = page.Revision
	save.HTML = `<pre><code class="language-javascript">const answer = 42</code></pre>`
	f.request(f.admin, "PUT", page.api(), 200, save, &page)
	if err := f.app.flushHistory(t.Context(), time.Now().Add(10*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", page.api()+"/history", 200, nil, &versions)
	if len(versions) != 2 || versions[0].Revision != page.Revision {
		t.Fatalf("formatting change did not create a version: %+v", versions)
	}
	save.Revision = page.Revision
	f.request(f.admin, "PUT", page.api(), 200, save, &page)
	if page.Revision != save.Revision {
		t.Fatalf("identical save advanced revision from %d to %d", save.Revision, page.Revision)
	}
}

func TestPageExportCanSelectChildrenAndAttachmentsSeparately(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "导出首页")
	child := f.page(1, root.ID, "子页面")
	var file map[string]string
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "sample.txt", []byte("attachment")), &file)
	attachment := fmt.Sprintf("files/%s/sample.txt", file["id"])
	for _, test := range []struct {
		query string
		names []string
	}{
		{"format=markdown&zip=1&children=0&attachments=1", []string{fmt.Sprintf("pages/%d.md", root.ID), attachment}},
		{"format=html&zip=1&children=1&attachments=0", []string{fmt.Sprintf("pages/%d.html", root.ID), fmt.Sprintf("pages/%d/%d.html", root.ID, child.ID)}},
	} {
		data := f.request(f.admin, "GET", root.api()+"/export?"+test.query, 200, nil, nil)
		zipFile, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, entry := range zipFile.File {
			names[entry.Name] = true
		}
		if len(names) != len(test.names) {
			t.Fatalf("export with %s: got %v, want %v", test.query, names, test.names)
		}
		for _, name := range test.names {
			if !names[name] {
				t.Fatalf("export with %s: missing %s", test.query, name)
			}
		}
	}
}

func TestSearchSnippetIncludesMatchesLateInTheBody(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "正文搜索")
	body := strings.Repeat("前面的正文。", 70) + "这里有个 lateMatch 标记"
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Body: body, HTML: "<p>" + body + "</p>"}, nil)
	var hits []Page
	f.request(f.admin, "GET", "/api/search?q=latematch", 200, nil, &hits)
	if len(hits) != 1 || hits[0].ID != page.ID || !strings.HasPrefix(hits[0].Body, "…") || !strings.Contains(hits[0].Body, "lateMatch") {
		t.Fatalf("search result omitted the matching part of the body: %+v", hits)
	}
}

func TestPageCreationMetadata(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "创建信息")
	path := fmt.Sprintf("/api/pages/%d", page.ID)
	var details struct {
		Creator string
		Created int64
	}
	f.request(f.admin, "GET", path, 200, nil, &details)
	if details.Creator != "管理员" || details.Created <= 0 {
		t.Fatalf("missing page creation metadata: %+v", details)
	}
	created := details.Created

	f.allowDefaultPages(f.addAccountTestMember(), "edit")
	var copy Page
	f.request(f.member, "POST", path+"/copy", 201, map[string]int{"space": 1}, &copy)
	details.Creator, details.Created = "", 0
	f.request(f.admin, "GET", fmt.Sprintf("/api/pages/%d", copy.ID), 200, nil, &details)
	if details.Creator != "成员" || details.Created < created {
		t.Fatalf("missing copy creation metadata: %+v", details)
	}

	f.request(f.admin, "PATCH", path, 200, map[string]bool{"public": true}, &page)
	if page.Creator != "管理员" || page.Created != created {
		t.Fatalf("editing page settings changed its creation metadata: %+v", page)
	}
	var shared struct{ Page Page }
	f.request(browser(t), "GET", "/api/public/"+page.ShareID, 200, nil, &shared)
	if shared.Page.Creator != "" || shared.Page.Created != 0 {
		t.Fatal("public pages expose internal creation metadata")
	}
}
