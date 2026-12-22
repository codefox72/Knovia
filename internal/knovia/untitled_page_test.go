package knovia

import (
	"fmt"
	"strings"
	"testing"
)

func TestUntitledPagePersistsWithoutDisplayName(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, " 　")
	if p.Title != "" {
		t.Fatalf("created title %q", p.Title)
	}
	for _, title := range []string{"", "未命名页面", "纪要", " 　", ""} {
		want := title
		if title == " 　" {
			want = ""
		}
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: title, Revision: p.Revision, Epoch: p.Epoch, Body: "正文不是标题", HTML: "<p>正文不是标题</p>"}, &p)
		if p.Title != want {
			t.Fatalf("saved title %q, want %q", p.Title, want)
		}
		var reloaded Page
		f.request(f.admin, "GET", p.api(), 200, nil, &reloaded)
		if reloaded.Title != want || reloaded.Body != "正文不是标题" || reloaded.ID != p.ID {
			t.Fatal(reloaded)
		}
	}
	var links map[string]string
	f.request(f.admin, "POST", "/api/page-link-titles", 200, []int64{p.ID, 999999}, &links)
	if len(links) != 1 || links[fmt.Sprint(p.ID)] != "未命名页面" {
		t.Fatal(links)
	}
	var dbTitle string
	if err := f.app.db.QueryRow("SELECT title FROM pages WHERE id=?", p.ID).Scan(&dbTitle); err != nil || dbTitle != "" {
		t.Fatal(dbTitle, err)
	}
}

func TestUntitledReviewDraft(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "待审")
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft struct {
		Page
		DraftID int64 `json:"draftId"`
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "", "html": "<p>草稿内容</p>", "body": "草稿内容"}, nil)
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	if draft.Title != "" || draft.Body != "草稿内容" {
		t.Fatal(draft)
	}
	f.request(f.admin, "GET", p.api(), 200, nil, &p)
	if p.Title != "待审" {
		t.Fatal(p.Title)
	}
}

func TestUntitledPageIsVisibleInExportsAndSharePaths(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "")
	for _, path := range []string{"/export", combinedExportQuery} {
		data := f.request(f.admin, "GET", p.api()+path, 200, nil, nil)
		if !strings.Contains(string(data), "未命名页面") {
			t.Errorf("missing display name in %s", path)
		}
	}
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	trail, err := visibleShareSourceTrail(tx, User{ID: 1, Admin: true}, p.ID, 1, []shareRecord{{PageID: p.ID}})
	if err != nil || len(trail.Trail) != 1 || trail.Trail[0].Title != "未命名页面" {
		t.Fatal(trail, err)
	}
}
