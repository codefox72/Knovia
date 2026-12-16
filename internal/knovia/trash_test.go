package knovia

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestTrashRemembersOriginalPathsAndPurgesIndependently(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "父页面")
	child := f.page(1, root.ID, "子页面")
	grandchild := f.page(1, child.ID, "孙页面")
	other := f.page(1, 0, "第二个已删除页面")
	var different Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "另一个空间"}, &different)
	otherSpacePage := f.page(different.ID, 0, "保留在另一空间的回收站")
	deleted := map[string]bool{"deleted": true}
	for _, page := range []Page{child, other, otherSpacePage} {
		f.request(f.admin, "PATCH", page.api(), 200, deleted, nil)
	}
	f.request(f.admin, "PATCH", root.api(), 200, map[string]string{"title": "改名后的父页面"}, nil)
	var listing []Page
	f.request(f.admin, "GET", "/api/pages?space=1&trash=1", 200, nil, &listing)
	paths := map[int64]string{}
	for _, page := range listing {
		paths[page.ID] = page.OriginalPath
	}
	if paths[child.ID] != "知识库 / 父页面 / 子页面" || paths[grandchild.ID] != "知识库 / 父页面 / 子页面 / 孙页面" {
		t.Fatalf("trash lost the original page paths: %v", paths)
	}
	f.request(f.admin, "DELETE", grandchild.api(), 200, nil, nil)
	f.request(f.admin, "GET", child.api(), 200, nil, nil)
	f.request(f.admin, "GET", grandchild.api(), 404, nil, nil)
	f.request(f.admin, "DELETE", "/api/spaces/1/trash", 200, map[string]string{"name": "知识库", "password": "admin secret"}, nil)
	f.request(f.admin, "GET", "/api/pages?space=1&trash=1", 200, nil, &listing)
	if len(listing) != 0 {
		t.Fatalf("trash still has %d entries", len(listing))
	}
	f.request(f.admin, "GET", root.api(), 200, nil, nil)
	f.request(f.admin, "GET", otherSpacePage.api(), 200, nil, nil)
	for _, page := range []Page{child, grandchild, other} {
		if _, err := os.Stat(filepath.Join(f.dir, "documents", fmt.Sprint(page.ID))); !os.IsNotExist(err) {
			t.Errorf("document files for purged page %d remain: %v", page.ID, err)
		}
	}
}
