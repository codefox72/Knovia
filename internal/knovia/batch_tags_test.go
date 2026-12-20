package knovia

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestBatchTagsSelectedOnlyAtomicAndReplay(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	a := f.page(space.ID, 0, "甲")
	b := f.page(space.ID, a.ID, "乙")
	c := f.page(space.ID, b.ID, "丙")
	if _, err := f.app.db.Exec("UPDATE pages SET tags='Dev Ops, 保留' WHERE id=?", b.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/spaces/%d/batch-tags", space.ID)
	type preview struct {
		Expires       int64
		Preview, Name string
		Count         int
		Items         []struct {
			ID      int64
			Title   string
			Changed bool
		}
	}
	in := map[string]any{"userId": 1, "pageIds": []int64{b.ID, a.ID, b.ID}, "name": " Dev  Ops "}
	prepare := func() preview {
		var out preview
		f.request(f.admin, "POST", path+"/preview", 200, in, &out)
		if out.Preview == "" || out.Expires < time.Now().Unix()+295 || out.Expires > time.Now().Unix()+300 {
			t.Fatal(out)
		}
		in["expires"], in["preview"] = out.Expires, out.Preview
		return out
	}
	get := func(p Page) string {
		var tags string
		if err := f.app.db.QueryRow("SELECT tags FROM pages WHERE id=?", p.ID).Scan(&tags); err != nil {
			t.Fatal(err)
		}
		return tags
	}
	out := prepare()
	if prepare().Preview == out.Preview {
		t.Fatal("separate previews with identical selections need distinct receipts")
	}
	if out.Count != 1 || out.Name != "dev-ops" || len(out.Items) != 2 || out.Items[0].ID != a.ID || !out.Items[0].Changed || out.Items[1].Changed {
		t.Fatal(out)
	}
	for key, value := range map[string]any{"pageIds": []int64{a.ID}, "name": "另一标签", "remove": true, "expires": time.Now().Unix(), "preview": "bad"} {
		body := maps.Clone(in)
		body[key] = value
		f.request(f.admin, "POST", path, 409, body, nil)
	}
	for _, sql := range []string{"UPDATE pages SET tags='Dev Ops, 保留, 新增' WHERE id=?", "UPDATE pages SET revision=revision+1 WHERE id=?", "UPDATE pages SET sort=sort+1 WHERE id=?"} {
		prepare()
		if _, err := f.app.db.Exec(sql, b.ID); err != nil {
			t.Fatal(err)
		}
		f.request(f.admin, "POST", path, 409, in, nil)
		if get(a) != "" {
			t.Fatal("partial update")
		}
	}
	prepare()
	var first, repeat struct {
		BatchID string
		Count   int
	}
	f.request(f.admin, "POST", path, 200, in, &first)
	f.request(f.admin, "POST", path, 200, in, &repeat)
	if first.BatchID == "" || first.Count != 1 || repeat != first || get(a) != "dev-ops" || get(b) != "Dev Ops, 保留, 新增" || get(c) != "" {
		t.Fatal(first, repeat, get(a), get(b), get(c))
	}
	in["remove"] = true
	if prepare().Count != 2 {
		t.Fatal("expected both pages")
	}
	f.request(f.admin, "POST", path, 200, in, nil)
	if get(a) != "" || get(b) != "保留, 新增" {
		t.Fatal(get(a), get(b))
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action LIKE 'page.tags.%' AND batch_id<>'' AND space_id=?", space.ID).Scan(&n); err != nil || n != 3 {
		t.Fatal(err, n)
	}
}

func TestBatchTagsScopeAndValidation(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	user := addPermissionAccount(f, "other", space.ID)
	page := f.page(space.ID, 0, "所选页")
	foreign := f.page(1, 0, "另一空间")
	path := fmt.Sprintf("/api/spaces/%d/batch-tags", space.ID)
	body := map[string]any{"userId": user.id, "pageIds": []int64{page.ID}, "name": "有效"}
	for _, url := range []string{path, path + "/preview"} {
		f.request(user.client, "POST", url, 404, body, nil)
		f.request(f.admin, "POST", url, 404, body, nil)
	}
	body["userId"] = 1
	for _, name := range []string{"", "\n换行", "不能，分隔", "不可,分隔", strings.Repeat("长", 101)} {
		body["name"] = name
		f.request(f.admin, "POST", path+"/preview", 400, body, nil)
	}
	body["name"] = "文档"
	body["pageIds"] = []int64{page.ID, foreign.ID}
	f.request(f.admin, "POST", path+"/preview", 409, body, nil)
	ids := make([]int64, 101)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	body["pageIds"] = ids
	f.request(f.admin, "POST", path+"/preview", 400, body, nil)
}

func TestBatchTagsRemoveLegacyNamesAndRespectAuthorisationAndDraftChanges(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	root := f.page(space.ID, 0, "根")
	p := f.page(space.ID, root.ID, "子")
	legacy := strings.Repeat("旧", 101)
	if _, err := f.app.db.Exec("UPDATE pages SET tags=? WHERE id=?", legacy+", 文档", p.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/spaces/%d/batch-tags", space.ID)
	in := map[string]any{"userId": 1, "pageIds": []int64{p.ID}, "name": legacy}
	f.request(f.admin, "POST", path+"/preview", 400, in, nil)
	in["remove"] = true
	prepare := func() {
		var out batchTagPlan
		f.request(f.admin, "POST", path+"/preview", 200, in, &out)
		if out.Count != 1 {
			t.Fatal(out)
		}
		in["expires"], in["preview"] = out.Expires, out.Preview
	}
	prepare()
	setPermissionRows(f, root, "edit", pageGrant{User: reviewer.id, Role: "edit"})
	f.request(f.admin, "POST", path, 409, in, nil)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	prepare()
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	f.request(f.admin, "POST", path, 409, in, nil)
	state := func() [3]int64 {
		var result [3]int64
		if err := f.app.db.QueryRow(`SELECT revision,(SELECT count(*) FROM activity_alerts),(SELECT count(*) FROM notification_outbox) FROM pages WHERE id=?`, p.ID).Scan(&result[0], &result[1], &result[2]); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := state()
	prepare()
	f.request(f.admin, "POST", path, 200, in, nil)
	if after := state(); after != before {
		t.Fatal(before, after)
	}
	var tags string
	if err := f.app.db.QueryRow("SELECT tags FROM pages WHERE id=?", p.ID).Scan(&tags); err != nil || tags != "文档" {
		t.Fatal(err, tags)
	}
}
