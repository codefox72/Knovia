package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type searchResponse struct {
	Results    []documentSearchHit
	NextCursor string
}

func pagedSearch(f *fixture, client *http.Client, params string) searchResponse {
	f.t.Helper()
	var out searchResponse
	f.request(client, "GET", "/api/search?paged=1&"+params, 200, nil, &out)
	return out
}

func TestPagedSearchKeysetAndAccess(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "reader", space.ID)
	var ids []int64
	for i := 0; i < 102; i++ {
		ids = append(ids, f.page(space.ID, 0, "日志").ID)
	}
	if _, err := f.app.db.Exec("UPDATE pages SET updated=100 WHERE space_id=?", space.ID); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(ids)
	query := "q=日志&kind=page"
	var legacy []documentSearchHit
	f.request(reader.client, "GET", "/api/search?"+query, 200, nil, &legacy)
	if len(legacy) != 100 || legacy[99].ID != ids[99] {
		t.Fatalf("legacy result count %d", len(legacy))
	}
	first := pagedSearch(f, reader.client, query)
	if len(first.Results) != 30 || first.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	next := query + "&cursor=" + url.QueryEscape(first.NextCursor)
	for _, extra := range []string{"&sort=updated", "&space=1", "&directory=1", "&from=1", "&tag=二", "&creator=1", "&titleOnly=1", "x"} {
		f.request(reader.client, "GET", "/api/search?paged=1&"+next+extra, 400, nil, nil)
	}
	f.request(f.admin, "GET", "/api/search?paged=1&"+next, 400, nil, nil)
	// Hide the cursor row and an upcoming result. A new item ahead of them must not shift page two.
	for _, id := range ids[29:31] {
		setPermissionRows(f, Page{ID: id}, "none")
	}
	f.page(space.ID, 0, "日志")
	all := []int64{}
	for result := first; ; result = pagedSearch(f, reader.client, query+"&cursor="+url.QueryEscape(result.NextCursor)) {
		for _, hit := range result.Results {
			all = append(all, hit.ID)
		}
		if result.NextCursor == "" {
			break
		}
		if len(result.Results) != 30 || len(all) > 102 {
			t.Fatal("bad cursor progression")
		}
	}
	if want := slices.Delete(ids, 30, 31); !slices.Equal(all, want) {
		t.Fatalf("got %v, want %v", all, want)
	}
	for _, value := range []string{"directory=-1", "kind=other", "until=14&from=14", "cursor=bad", "space=xx", "creator=xx", "sort=random"} {
		f.request(f.admin, "GET", "/api/search?paged=1&"+value, 400, nil, nil)
	}
}

func TestPagedSearchTreeTagsCreatorsDatesAndSort(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	root := f.page(space.ID, 0, "手册")
	sub := f.page(space.ID, root.ID, "值班")
	exact := f.page(space.ID, sub.ID, "日志")
	other := f.page(1, 0, "日志分析")
	var recent Page
	f.request(editor.client, "POST", "/api/pages", 201, Page{Space: space.ID, Parent: root.ID, Title: "日志摘要"}, &recent)
	if _, err := f.app.db.Exec("UPDATE pages SET tags='审计,发布',updated=CASE id WHEN ? THEN 100 WHEN ? THEN 101 ELSE 102 END", exact.ID, recent.ID); err != nil {
		t.Fatal(err)
	}
	search := func(params string, want ...int64) {
		t.Helper()
		var ids []int64
		for _, hit := range pagedSearch(f, f.admin, params).Results {
			ids = append(ids, hit.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("search %s returned %v, want %v", params, ids, want)
		}
	}
	tree := fmt.Sprintf("space=%d&directory=%d&tag=未知&tag=发布&exactTag=1", space.ID, root.ID)
	search(tree+"&from=100&until=102", recent.ID, exact.ID)
	search(tree+"&until=101", exact.ID)
	search(tree+"&q=日志", exact.ID, recent.ID)
	search(tree+"&q=日志&sort=updated", recent.ID, exact.ID)
	search(tree+fmt.Sprintf("&creator=%d&creator=99999", editor.id), recent.ID)
	search(tree+"&tag=发布计划&from=101&until=102", recent.ID)
	search(fmt.Sprintf("space=1&space=%d&directory=%d&directory=%d&q=日志", space.ID, sub.ID, other.ID), exact.ID, other.ID)
	var directories []searchOption
	f.request(f.admin, "GET", "/api/search?paged=1&options=directory&hint=日志摘要", 200, nil, &directories)
	if len(directories) != 1 || !slices.Equal(directories[0].Path, []string{space.Name, root.Title}) {
		t.Fatalf("directory not identifiable by visible path: %+v", directories)
	}
	f.request(f.admin, "PATCH", sub.api(), 200, map[string]any{"parent": 0}, nil)
	search(tree+"&q=日志", recent.ID)
	setPermissionRows(f, root, "none")
	setPermissionRows(f, recent, "view")
	if hits := pagedSearch(f, editor.client, tree).Results; len(hits) != 0 {
		t.Fatal("hidden parent can be probed")
	}
	visible := f.request(editor.client, "GET", "/api/search?paged=1&options=directory", 200, nil, nil)
	if strings.Contains(string(visible), "手册") || !strings.Contains(string(visible), "日志摘要") {
		t.Fatalf("directory options leaked: %s", visible)
	}
}

func TestPagedSearchFileCreatorAndVisibility(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	page := f.page(space.ID, 0, "含附件")
	var file map[string]string
	f.request(editor.client, "POST", page.api()+"/files", 201, uploadBody(t, "表格.csv", []byte("1,2")), &file)
	f.request(editor.client, "PUT", page.api()+"/files/"+file["id"]+"/aliases", 200, searchAliases{Aliases: []string{"轮班"}}, nil)
	checkOptions := func(want bool) {
		t.Helper()
		data := f.request(reader.client, "GET", "/api/search?paged=1&options=creator", 200, nil, nil)
		if strings.Contains(string(data), "editor") != want || strings.Contains(string(data), "@") {
			t.Fatalf("unexpected creators %s", data)
		}
	}
	checkOptions(false)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p><a href="` + file["url"] + `">file</a></p>`}, nil)
	checkOptions(true)
	query := fmt.Sprintf("kind=attachment&creator=%d", editor.id)
	if _, err := f.app.db.Exec("UPDATE storage_objects SET user_id=1 WHERE kind='upload'"); err != nil {
		t.Fatal(err)
	}
	hits := pagedSearch(f, reader.client, query).Results
	if len(hits) != 1 || hits[0].Attachment == nil || hits[0].Creator != "editor" || hits[0].Updated <= 0 {
		t.Fatalf("bad uploader: %+v", hits)
	}
	if len(pagedSearch(f, reader.client, query+"&q=轮班&titleOnly=1").Results) != 0 || len(pagedSearch(f, reader.client, query+"&q=表格&titleOnly=1").Results) != 1 {
		t.Fatal("filename-only search matched alias or discarded filename")
	}
	if _, err := f.app.db.Exec("DELETE FROM file_uploads"); err != nil {
		t.Fatal(err)
	}
	unknown := pagedSearch(f, reader.client, "kind=attachment&creator=0").Results
	if len(unknown) != 1 || unknown[0].Creator != "" || len(pagedSearch(f, reader.client, "kind=attachment&creator=1").Results) != 0 {
		t.Fatalf("untrusted upload attributed to billing user: %+v", unknown)
	}
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "仅评论", "abilities": []string{"comment"}}, nil)
	setPermissionRows(f, page, "none", pageGrant{User: reader.id, Role: "set:1"})
	if len(pagedSearch(f, reader.client, "kind=attachment").Results) != 0 {
		t.Fatal("file visible after download revoked")
	}
	if data := f.request(reader.client, "GET", "/api/search?paged=1&options=creator", 200, nil, nil); strings.Contains(string(data), `"id":0`) {
		t.Fatalf("revoked file creator option: %s", data)
	}
}

func TestPagedSearchMixedOrderAndBoundedOptions(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "档案")
	for i := 1; i <= 32; i++ {
		id := fmt.Sprintf("%064x", i)
		if _, err := f.app.db.Exec("INSERT INTO files VALUES(?,?,?,?)", id, root.ID, "档案", "text/plain"); err != nil {
			t.Fatal(err)
		}
		f.page(1, 0, fmt.Sprintf("目录 %d", i))
	}
	// All keys up to result kind and stable file ID tie across the boundary.
	if _, err := f.app.db.Exec("UPDATE pages SET updated=0 WHERE id=?", root.ID); err != nil {
		t.Fatal(err)
	}
	for _, sort := range []string{"relevance", "updated"} {
		query := "q=档案&kind=page&kind=attachment&sort=" + sort
		page := pagedSearch(f, f.admin, query)
		if len(page.Results) != 30 || page.Results[0].Attachment != nil || page.NextCursor == "" {
			t.Fatalf("first mixed page: %+v", page)
		}
		second := pagedSearch(f, f.admin, query+"&cursor="+url.QueryEscape(page.NextCursor))
		if len(second.Results) != 3 || second.NextCursor != "" {
			t.Fatalf("last mixed page: %+v", second)
		}
		for idx, item := range append(page.Results[1:], second.Results...) {
			if item.Attachment == nil || item.Attachment.ID != fmt.Sprintf("%064x", idx+1) {
				t.Fatal("tied file skipped or repeated")
			}
		}
	}
	var options []searchOption
	f.request(f.admin, "GET", "/api/search?paged=1&options=directory", 200, nil, &options)
	if len(options) != 30 {
		t.Fatalf("unexpected option count: %d", len(options))
	}
	first := options[0].ID
	f.request(f.admin, "GET", "/api/search?paged=1&options=directory&optionOffset=30", 200, nil, &options)
	if len(options) != 3 || options[0].ID == first {
		t.Fatalf("missing remaining choices: %d", len(options))
	}
	f.request(f.admin, "GET", "/api/search?paged=1&options=creator&hint=未记录&kind=attachment", 200, nil, &options)
	if len(options) != 1 || options[0].ID != 0 {
		t.Fatalf("cannot find unknown uploader: %+v", options)
	}
	f.request(f.admin, "GET", "/api/search?paged=1&options=directory&hint=档案", 200, nil, &options)
	if len(options) != 1 || options[0].ID != root.ID {
		t.Fatal("missing option after narrowing")
	}
}

type countedSearchTitles struct {
	reader
	n int
}

func (q *countedSearchTitles) QueryRow(text string, args ...any) *sql.Row {
	q.n++
	return q.reader.QueryRow(text, args...)
}

func TestPagedSearchReusesProjectedAncestors(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "read-depth", space.ID)
	hidden := f.page(space.ID, 0, "不可见上级")
	shared := f.page(space.ID, hidden.ID, "公开起点")
	sub := f.page(space.ID, shared.ID, "二级")
	a := f.page(space.ID, sub.ID, "同一目录甲")
	b := f.page(space.ID, sub.ID, "同一目录乙")
	setPermissionRows(f, hidden, "none")
	setPermissionRows(f, shared, "view")
	tx, err := f.app.readers.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tree, err := searchSpaceRights(tx, User{ID: reader.id}, space.ID)
	if err != nil {
		t.Fatal(err)
	}
	query := &countedSearchTitles{reader: tx}
	names := map[int64]string{}
	expected := []string{space.Name, shared.Title, sub.Title}
	for _, p := range []Page{a, b} {
		path, err := projectedSearchPath(query, p, space.Name, tree, names)
		if err != nil || !slices.Equal(path, expected) {
			t.Fatal(path, err)
		}
	}
	if query.n != 2 {
		t.Fatalf("read %d titles for two distinct visible ancestors", query.n)
	}
	if _, ok := names[hidden.ID]; ok {
		t.Fatal("read hidden title")
	}
	tx.Rollback()
	hits := pagedSearch(f, reader.client, "q=同一目录").Results
	if len(hits) != 2 {
		t.Fatal(len(hits))
	}
	for _, hit := range hits {
		if hit.Parent != sub.ID || !slices.Equal(hit.Path, expected) {
			t.Fatal(hit.Parent, hit.Path)
		}
	}
	hit := pagedSearch(f, reader.client, "q=公开起点").Results
	if len(hit) != 1 || hit[0].Parent != 0 || !slices.Equal(hit[0].Path, []string{space.Name}) {
		t.Fatalf("hidden parent disclosed %+v", hit)
	}
}
