package knovia

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonalSpaceVisits(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	member := addPermissionAccount(f, "member", space.ID)
	url := fmt.Sprintf("/api/spaces/%d/visit", space.ID)
	f.request(member.client, "POST", "/api/spaces/1/visit", 404, nil, nil)
	for range 2 {
		f.request(member.client, "POST", url, 200, nil, nil)
	}
	f.request(f.admin, "POST", url, 200, nil, nil)
	for client, want := range map[*http.Client]int64{member.client: 2, f.admin: 1} {
		var spaces []Space
		f.request(client, "GET", "/api/spaces", 200, nil, &spaces)
		var found bool
		for _, sp := range spaces {
			if sp.ID == space.ID {
				found = sp.Visits == want && sp.LastVisit > 0
			} else if sp.Visits != 0 || sp.LastVisit != 0 {
				t.Fatalf("another space gained visits: %+v", sp)
			}
		}
		if !found {
			t.Fatalf("want %d visits, got %+v", want, spaces)
		}
	}
}

func TestSpaceAttachmentInventoryAndCleanup(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	path := fmt.Sprintf("/api/spaces/%d/attachments", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	owner := f.page(space.ID, 0, "Owner")
	hidden := f.page(space.ID, 0, "Private")
	setPermissionRows(f, hidden, "none")
	upload := func(page Page, name string) string {
		t.Helper()
		var upload map[string]string
		f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, name+".txt", []byte(name)), &upload)
		return upload["id"]
	}
	clean := func(client *http.Client, status int, ids ...string) {
		t.Helper()
		f.request(client, "POST", path+"/cleanup", status, map[string]any{"ids": ids}, nil)
	}
	inventory := func(client *http.Client) map[string]spaceAttachment {
		t.Helper()
		var result struct {
			Files  []spaceAttachment
			Manage bool
		}
		f.request(client, "GET", path, 200, nil, &result)
		if result.Manage != (client == f.admin) {
			t.Fatal("incorrect manager flag")
		}
		items := map[string]spaceAttachment{}
		for _, file := range result.Files {
			items[file.ID] = file
		}
		return items
	}
	save := func(page *Page, id string) {
		t.Helper()
		html := "<p>no links</p>"
		if id != "" {
			html = `<a href="/files/` + id + `">attachment</a>`
		}
		f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, Revision: page.Revision, Epoch: page.Epoch, HTML: html}, page)
	}
	used, unused, missing := upload(owner, "linked"), upload(owner, "unused"), upload(owner, "missing")
	private := upload(hidden, "secret")
	another := f.page(1, 0, "Another space")
	foreign := upload(another, "other")
	if err := os.Remove(filepath.Join(f.app.uploads, missing)); err != nil {
		t.Fatal(err)
	}
	save(&hidden, used)
	files := inventory(f.admin)
	if len(files) != 4 || files[used].Status != "ok" || files[used].Size != 6 || files[used].Unused || !files[unused].Unused ||
		files[missing].Status != "missing" || len(files[used].References) == 0 || files[used].References[0].ID != hidden.ID ||
		files[used].References[0].Kind != "current" || files[used].Owner.ID != owner.ID {
		t.Fatalf("invalid inventory %+v", files)
	}
	if view := inventory(reader.client); len(view) != 0 {
		t.Fatalf("exposed unpublished or restricted uploads %+v", view)
	}
	shared := upload(owner, "shared")
	save(&owner, shared)
	view := inventory(reader.client)
	if len(view) != 1 || len(view[shared].References) == 0 || view[shared].References[0].ID != owner.ID {
		t.Fatalf("inventory access %+v", view)
	}
	f.request(reader.client, "GET", "/api/spaces/1/attachments", 404, nil, nil)
	clean(reader.client, 404, unused)
	clean(f.admin, 400, unused, unused)
	clean(f.admin, 409, foreign)
	save(&hidden, "")
	f.request(f.admin, "PATCH", hidden.api(), 200, map[string]bool{"deleted": true}, nil)
	files = inventory(f.admin)
	refs := files[used].References
	if files[used].Unused || len(refs) != 1 || !refs[0].Deleted || refs[0].Kind != "history" || refs[0].Version == 0 {
		t.Fatalf("missing trashed history %+v", files[used])
	}
	suffix := fmt.Sprintf("/history?version=%d", refs[0].Version)
	var history []Version
	f.request(f.admin, "GET", hidden.api()+suffix, 200, nil, &history)
	if len(history) != 1 || !strings.Contains(history[0].HTML, used) {
		t.Fatalf("invalid snapshot %+v", history)
	}
	f.request(f.admin, "GET", owner.api()+suffix, 404, nil, nil)
	clean(f.admin, 409, used)
	// A new reference in a different space must invalidate the entire stale batch,
	// without exposing that page in this space's inventory.
	save(&another, unused)
	clean(f.admin, 409, missing, unused)
	files = inventory(f.admin)
	if files[missing].ID == "" || files[unused].Unused || len(files[unused].References) > 0 {
		t.Fatal("stale cleanup was not atomic")
	}
	clean(f.admin, 200, missing, private)
	if len(inventory(f.admin)) != 3 {
		t.Fatal("cleanup did not remove metadata")
	}
	for _, id := range []string{missing, private} {
		if _, err := os.Stat(filepath.Join(f.app.uploads, id)); !os.IsNotExist(err) {
			t.Fatalf("file not cleaned up: %v", err)
		}
		var n int
		if err := f.app.db.QueryRow("SELECT count(*) FROM storage_objects WHERE kind='upload' AND oid=?", id).Scan(&n); err != nil || n != 0 {
			t.Fatalf("quota not released: %d %v", n, err)
		}
	}
	f.request(f.admin, "GET", "/files/"+used, 200, nil, nil)
}

func TestReviewReferencesPreventAttachmentCleanup(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	reader := addPermissionAccount(f, "reader", space.ID)
	p := f.page(space.ID, 0, "Draft")
	setPermissionRows(f, p, "view", pageGrant{User: reviewer.id, Role: "edit"})
	var file, draftFile map[string]string
	body := uploadBody(t, "record.txt", []byte("attachment"))
	f.request(f.admin, "POST", p.api()+"/files", 201, body, &file)
	if err := os.Truncate(filepath.Join(f.app.uploads, file["id"]), 1); err != nil {
		t.Fatal(err)
	}
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": reviewer.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "POST", fmt.Sprintf("%s/draft/files?draftId=%d", review, draft.DraftID), 201, body, &draftFile)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title,
		"html": `<a href="` + file["url"] + `">record</a>`,
	}, &draft)
	path := fmt.Sprintf("/api/spaces/%d/attachments", space.ID)
	check := func() {
		t.Helper()
		var result struct{ Files []spaceAttachment }
		f.request(reader.client, "GET", path, 200, nil, &result)
		if len(result.Files) != 0 {
			t.Fatal("reader saw a review upload")
		}
		f.request(f.admin, "GET", path, 200, nil, &result)
		if len(result.Files) != 2 {
			t.Fatalf("missing review files %+v", result.Files)
		}
		for _, item := range result.Files {
			if item.Unused || item.ID == file["id"] && (item.Status != "mismatch" || len(item.References) != 1 || item.References[0].Kind != "review") ||
				item.ID == draftFile["id"] && !item.Draft {
				t.Fatalf("invalid draft inventory %+v", item)
			}
			f.request(f.admin, "POST", path+"/cleanup", 409, map[string]any{"ids": []string{item.ID}}, nil)
		}
	}
	check()
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/actions", 200, pageReviewAction{Action: "submit", DraftID: draft.DraftID, Revision: draft.Revision}, &status)
	f.request(reviewer.client, "POST", review+"/actions", 200, pageReviewAction{Action: "return", DraftID: status.Draft.ID, Revision: status.Draft.Revision, Note: "revise"}, nil)
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{
		"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title, "html": "<p>removed</p>",
	}, nil)
	check() // Only the submitted round still contains the link.
}
