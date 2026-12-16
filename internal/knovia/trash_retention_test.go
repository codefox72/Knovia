package knovia

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSpaceTrashRestore(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	var space Space
	f.request(f.member, "POST", "/api/spaces", 201, Space{Name: "测试空间", Sharing: true}, &space)
	page := shareTestPage(f, f.member, space.ID, 0, "移入前")
	removed := shareTestPage(f, f.member, space.ID, page.ID, "已删除")
	f.request(f.member, "PATCH", removed.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.member, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: "<p>旧版本</p>"}, &page)
	f.request(f.member, "PUT", page.api(), 200, saveInput{Title: page.Title, Revision: page.Revision, HTML: "<p>当前版本</p>"}, &page)
	var file map[string]string
	f.request(f.member, "POST", page.api()+"/files", 201, uploadBody(t, "原附件.txt", []byte("保留")), &file)
	f.request(f.member, "PATCH", page.api(), 200, map[string]bool{"public": true}, &page)
	share := "/api/public/" + page.ShareID
	path := fmt.Sprintf("/api/spaces/%d", space.ID)
	trash := fmt.Sprintf("/api/admin/space-trash/%d", space.ID)
	f.request(f.admin, "DELETE", trash, 404, map[string]string{"name": space.Name, "password": "admin secret"}, nil)
	before := time.Now().Unix()
	f.request(f.admin, "DELETE", path, 200, nil, nil)
	f.request(browser(t), "GET", share, 404, nil, nil)
	for _, path := range []string{page.api(), removed.api(), file["url"], page.api() + "/history", path + "/settings", fmt.Sprintf("/api/pages?space=%d", space.ID)} {
		f.request(f.member, "GET", path, 404, nil, nil)
		f.request(f.admin, "GET", path, 404, nil, nil)
	}
	f.request(f.member, "POST", trash+"/restore", 403, nil, nil)
	f.request(f.member, "DELETE", trash, 403, nil, nil)
	var settings struct {
		Spaces     []struct{ ID int64 }
		SpaceTrash []struct {
			ID, ExpiresAt int64
			Name          string
		}
	}
	f.request(f.admin, "GET", "/api/admin", 200, nil, &settings)
	if len(settings.Spaces) != 1 || len(settings.SpaceTrash) != 1 || settings.SpaceTrash[0].ID != space.ID || settings.SpaceTrash[0].Name != space.Name || settings.SpaceTrash[0].ExpiresAt < before+30*86400 || settings.SpaceTrash[0].ExpiresAt > time.Now().Unix()+30*86400 {
		t.Fatalf("unexpected trash: %+v", settings.SpaceTrash)
	}
	f.request(f.admin, "POST", trash+"/restore", 200, nil, nil)
	f.request(f.admin, "DELETE", trash, 404, map[string]string{"name": space.Name, "password": "admin secret"}, nil)
	f.request(f.member, "GET", path+"/settings", 200, nil, nil)
	f.request(f.member, "GET", file["url"], 200, nil, nil)
	var history []Version
	f.request(f.member, "GET", page.api()+"/history", 200, nil, &history)
	f.request(f.member, "GET", page.api(), 200, nil, &page)
	f.request(f.member, "GET", removed.api(), 200, nil, &removed)
	if len(history) != 1 || page.Deleted || !removed.Deleted || page.HTML != "<p>当前版本</p>" {
		t.Fatalf("did not restore documents, versions and trash")
	}
	f.request(browser(t), "GET", share, 404, nil, nil)
}

func TestTrashExpiresOnRestart(t *testing.T) {
	f := setupFixture(t)
	parent := f.page(1, 0, "稍后到期")
	child := f.page(1, parent.ID, "先到期")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "file.txt", []byte("file")), &file)
	f.request(f.admin, "PATCH", child.api(), 200, map[string]bool{"deleted": true}, nil)
	var space Space
	f.request(f.admin, "POST", "/api/spaces", 201, Space{Name: "到期空间"}, &space)
	gone := f.page(space.ID, 0, "到期空间页面")
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/%d", space.ID), 200, nil, nil)
	if _, err := f.app.db.Exec("UPDATE page_trash SET expires_at=unixepoch(); UPDATE space_trash SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PATCH", parent.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "POST", fmt.Sprintf("/api/admin/space-trash/%d/restore", space.ID), 409, nil, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	for _, page := range []Page{gone, child} {
		f.request(f.admin, "GET", page.api(), 404, nil, nil)
		if _, err := os.Stat(filepath.Join(f.dir, "documents", fmt.Sprint(page.ID))); !os.IsNotExist(err) {
			t.Errorf("expired document remains: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "uploads", file["id"])); !os.IsNotExist(err) {
		t.Fatalf("expired file still on disk: %v", err)
	}
	f.request(f.admin, "GET", parent.api(), 200, nil, nil)
	f.request(f.admin, "PATCH", parent.api(), 200, map[string]bool{"deleted": false}, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT (SELECT count(*) FROM page_trash)+(SELECT count(*) FROM space_trash)").Scan(&count); err != nil || count != 0 {
		t.Fatalf("remaining trash %d, %v", count, err)
	}
}

func TestTrashUpgradeStartsOnlyOneRetentionPeriod(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "老页面")
	f.request(f.admin, "PATCH", p.api(), 200, map[string]bool{"deleted": true}, nil)
	if _, err := f.app.db.Exec("UPDATE pages SET updated=1; DELETE FROM page_trash"); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Unix()
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var items []struct{ TrashExpiresAt int64 }
	f.request(f.admin, "GET", "/api/pages?space=1&trash=1", 200, nil, &items)
	if len(items) != 1 || items[0].TrashExpiresAt < before+30*86400 || items[0].TrashExpiresAt > time.Now().Unix()+30*86400 {
		t.Fatalf("incorrect migrated deadline: %+v", items)
	}
	if _, err := f.app.db.Exec("UPDATE page_trash SET expires_at=expires_at-86400"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var restored struct{ TrashExpiresAt int64 }
	f.request(f.admin, "GET", p.api(), 200, nil, &restored)
	if restored.TrashExpiresAt != items[0].TrashExpiresAt-86400 {
		t.Fatal("deadline reset on restart")
	}
}

func TestTrashExpiryNeverDeletesANewerChildOrBlocksUnrelatedCleanup(t *testing.T) {
	f := setupFixture(t)
	parent := f.page(1, 0, "父页面")
	child := f.page(1, parent.ID, "保留期未结束")
	other := f.page(1, 0, "单独过期")
	for _, page := range []Page{parent, other} {
		f.request(f.admin, "PATCH", page.api(), 200, map[string]bool{"deleted": true}, nil)
	}
	if _, err := f.app.db.Exec("UPDATE page_trash SET expires_at=unixepoch() WHERE page_id<>?", child.ID); err != nil {
		t.Fatal(err)
	}
	f.app.sweepTrash()
	f.request(f.admin, "GET", other.api(), 404, nil, nil)
	f.request(f.admin, "GET", child.api(), 200, nil, nil)
	f.request(f.admin, "PATCH", parent.api(), 409, map[string]bool{"deleted": false}, nil)
	if _, err := f.app.db.Exec("UPDATE page_trash SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	f.app.sweepTrash()
	f.request(f.admin, "GET", parent.api(), 404, nil, nil)
	f.request(f.admin, "GET", child.api(), 404, nil, nil)
}
