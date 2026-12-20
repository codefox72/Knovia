package knovia

import (
	"fmt"
	"slices"
	"testing"
)

func TestMaintenanceSpaceAccessAndReasons(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "maintainer", space.ID)
	outside := addPermissionAccount(f, "outside-manager", 0)
	root := f.page(space.ID, 0, "项目")
	p := f.page(space.ID, root.ID, "离职人员手册")
	leaf := f.page(space.ID, p.ID, "空白章节")
	other := f.page(space.ID, 0, "其它分支")
	if _, err := f.app.db.Exec("UPDATE users SET admin=1 WHERE id=?", outside.id); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/spaces/%d/maintenance?userId=1", space.ID)
	for _, a := range []permissionAccount{owner, outside} {
		f.request(a.client, "GET", fmt.Sprintf("/api/spaces/%d/maintenance?userId=%d", space.ID, a.id), 404, nil, nil)
	}
	f.request(f.admin, "GET", path+"9", 404, nil, nil)
	f.request(f.admin, "GET", "/api/spaces/0/maintenance?userId=1", 404, nil, nil)
	f.request(f.admin, "HEAD", path, 200, nil, nil)
	var list maintenancePage
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list.Items) != 0 {
		t.Fatal(list)
	}
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "action": "assign", "ownerId": owner.id, "days": 30, "revision": 0}, nil)
	setPermissionRows(f, p, "view")
	if _, err := f.app.db.Exec("UPDATE pages SET updated=1,tags='运维,版本' WHERE id IN (?,?)", p.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != p.ID || list.Items[0].Owner != "maintainer" || !slices.Contains(list.Items[0].Reasons, "handover") {
		t.Fatal(list)
	}
	f.request(f.admin, "GET", path+"&reason=all&directory="+fmt.Sprint(root.ID)+"&owner=maint&tag=运维&before=86400", 200, nil, &list)
	if len(list.Items) != 1 || !slices.Contains(list.Items[0].Reasons, "stale") || !slices.Contains(list.Items[0].Reasons, "empty") {
		t.Fatal(list)
	}
	f.request(f.admin, "GET", path+"&reason=missing&directory="+fmt.Sprint(p.ID), 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != leaf.ID {
		t.Fatal(list)
	}
	if _, err := f.app.db.Exec("UPDATE pages SET deleted=1 WHERE id=?", leaf.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path+"&reason=empty&directory="+fmt.Sprint(p.ID), 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != p.ID {
		t.Fatal(list)
	}
	for _, bad := range []string{"&reason=archive", "&cursor=-1", "&before=bad", "&directory=x"} {
		f.request(f.admin, "GET", path+bad, 400, nil, nil)
	}
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE user_id=1 AND space_id=?", space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 404, nil, nil)
}
func TestMaintenanceBlankContent(t *testing.T) {
	for _, text := range []string{"", "<p> &nbsp;</p><p><br></p>", `<p data-knovia-block="node"><br></p>`, "<p>\t</p>"} {
		if !maintenanceBlank(text) {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"<p>正在编写</p>", "<div data-kind=\"mermaid\"></div>", "<p><a href=\"/api/files/example\"></a></p>", "<img src='/uploads/abc'>", "<table><tr><td></td></tr></table>", "<hr>"} {
		if maintenanceBlank(text) {
			t.Fatal(text)
		}
	}
}
func TestMaintenancePagination(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	for i := range 51 {
		f.page(space.ID, 0, fmt.Sprintf("测试%d", i))
	}
	path := fmt.Sprintf("/api/spaces/%d/maintenance?reason=missing&userId=1", space.ID)
	var a, b maintenancePage
	f.request(f.admin, "GET", path, 200, nil, &a)
	if len(a.Items) != 50 || a.Next == 0 {
		t.Fatal(len(a.Items), a.Next)
	}
	f.request(f.admin, "GET", path+"&cursor="+fmt.Sprint(a.Next), 200, nil, &b)
	if len(b.Items) != 1 || b.Next != 0 || b.Items[0].ID >= a.Items[49].ID {
		t.Fatal(b)
	}
}

func TestMaintenanceExpiredAndMedia(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	p := f.page(space.ID, 0, "手册")
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "action": "assign", "ownerId": 1, "days": 30, "revision": 0}, nil)
	f.request(f.admin, "PUT", p.api()+"/verification", 200, map[string]any{"userId": 1, "action": "confirm", "revision": 1, "current": 0}, nil)
	if _, err := f.app.db.Exec("UPDATE page_owners SET due_at=unixepoch()-1 WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	media := f.page(space.ID, 0, "只有图片")
	var upload map[string]string
	f.request(f.admin, "POST", media.api()+"/files", 201, uploadBody(t, "example.txt", []byte("example")), &upload)
	f.request(f.admin, "PUT", media.api(), 200, saveInput{Title: media.Title, HTML: `<p><a href="` + upload["url"] + `">attachment</a></p>`}, nil)
	var list maintenancePage
	path := fmt.Sprintf("/api/spaces/%d/maintenance?userId=1", space.ID)
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != p.ID || !slices.Contains(list.Items[0].Reasons, "expired") {
		t.Fatal(list)
	}
	f.request(f.admin, "GET", path+"&reason=empty", 200, nil, &list)
	if len(list.Items) != 1 || list.Items[0].ID != p.ID {
		t.Fatal(list)
	}
}

func TestMaintenanceBoundsSparseResultsAndSurvivesUnreadableFile(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	p := f.page(space.ID, 0, "不可读取的文件")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p><br></p>"}, nil)
	if _, err := f.app.db.Exec("UPDATE page_documents SET version=lower(hex(randomblob(32))) WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/spaces/%d/maintenance?userId=1&reason=empty", space.ID)
	var list maintenancePage
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list.Items) != 1 || !slices.Contains(list.Items[0].Reasons, "unavailable") || slices.Contains(list.Items[0].Reasons, "empty") {
		t.Fatal(list)
	}
	for i := range 50 {
		f.page(space.ID, 0, fmt.Sprint(i))
	}
	if _, err := f.app.db.Exec("UPDATE pages SET body='正文' WHERE space_id=? AND id<>?", space.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 200, nil, &list)
	if len(list.Items) != 0 || list.Next == 0 {
		t.Fatal(list)
	}
	f.request(f.admin, "GET", path+"&cursor="+fmt.Sprint(list.Next), 200, nil, &list)
	if len(list.Items) != 1 || list.Next != 0 || list.Items[0].ID != p.ID {
		t.Fatal(list)
	}
}
