package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSharePendingOnlyCountsActionableInvitations(t *testing.T) {
	f := setupFixture(t)
	group := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", group.ID)
	author := addPermissionAccount(f, "author", group.ID)
	root := shareTestPage(f, owner.client, group.ID, 0, "book")
	child := shareTestPage(f, author.client, group.ID, root.ID, "article")
	var initial expiryResult
	f.request(owner.client, "PUT", root.api()+"/share", 200, map[string]any{"descendants": true, "expiresInDays": 1, "pages": []int64{child.ID}}, &initial)
	check := func(pending bool) {
		t.Helper()
		code := 404
		if pending {
			code = 200
		}
		f.request(author.client, "GET", fmt.Sprintf("/api/shares/%d/invitation", initial.Share.ID), code, nil, nil)
		for _, client := range []*http.Client{owner.client, f.admin} {
			var list struct{ Shares []shareRecord }
			f.request(client, "GET", fmt.Sprintf("/api/spaces/%d/shares", group.ID), 200, nil, &list)
			if len(list.Shares) != 1 || list.Shares[0].Pending != pending {
				t.Errorf("visible invitation %t, managed pending status did not match", pending)
			}
		}
		f.request(owner.client, "PUT", root.api()+"/share", 409, map[string]any{"id": initial.Share.ID, "expectedExpiresAt": initial.Share.ExpiresAt, "expiresAt": 0}, nil)
	}
	check(true)
	setPermissionRows(f, child, "inherit", pageGrant{User: author.id, Role: "none"})
	check(false)
	setPermissionRows(f, child, "inherit", pageGrant{User: owner.id, Role: "none"})
	check(false)
	setPermissionRows(f, child, "inherit")
	check(true)
	f.request(f.admin, "PATCH", child.api(), 200, map[string]any{"parent": 0}, nil)
	check(false)
	f.request(f.admin, "PATCH", child.api(), 200, map[string]any{"parent": root.ID}, nil)
	check(true)
}

func TestPublicFileRequiresDownloadOnOwnerPage(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := shareTestPage(f, f.member, 1, 0, "book")
	child := shareTestPage(f, f.member, 1, root.ID, "owner")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "hidden.pdf", []byte("confidential")), &file)
	body := `<a href="` + file["url"] + `">hidden.pdf</a>`
	for _, p := range []Page{root, child} {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: body}, nil)
	}
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
	share := testShare(f, f.member, root, true, false)
	setPermissionRows(f, child, "set:1")
	guest := browser(t)
	for _, p := range []Page{root, child} {
		path := publicChapterPath(share.Token, p.ID)
		raw := string(f.request(guest, "GET", path, 200, nil, nil))
		if strings.Contains(raw, file["id"]) || strings.Contains(raw, "hidden.pdf") {
			t.Errorf("published an attachment without download rights")
		}
		f.request(guest, "GET", path+file["url"], 404, nil, nil)
		f.request(guest, "GET", path+file["url"]+"?preview=1", 404, nil, nil, http.Header{"Range": {"bytes=0-3"}})
	}
	setPermissionRows(f, child, "inherit")
	f.request(guest, "GET", publicChapterPath(share.Token, root.ID)+file["url"], 200, nil, nil)
}

// Exercise the gap deterministically. The first snapshot is complete, and
// another request commits before the file is opened for the range response.
func TestPublicFileRevalidatesAfterProjection(t *testing.T) {
	for _, action := range []string{"withdraw", "rootOnly", "reference", "download", "ownerMoved", "unchanged"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			group := permissionScenarioSpace(f, "edit")
			owner := addPermissionAccount(f, "owner", group.ID)
			author := addPermissionAccount(f, "author", group.ID)
			root := shareTestPage(f, owner.client, group.ID, 0, "book")
			child := shareTestPage(f, author.client, group.ID, root.ID, "owner")
			var file map[string]string
			f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "hidden.pdf", []byte("confidential")), &file)
			f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: `<a href="` + file["url"] + `">hidden.pdf</a>`}, &root)
			share := testShare(f, owner.client, root, true, false)
			invite := fmt.Sprintf("/api/shares/%d", share.ID)
			f.request(owner.client, "POST", invite+"/candidates", 200, map[string]any{"pages": []int64{child.ID}}, nil)
			var invitation shareInvitationView
			f.request(author.client, "GET", invite+"/invitation", 200, nil, &invitation)
			decide := func(state string) {
				f.request(author.client, "PATCH", invite+"/invitation", 200, map[string]any{"invitationId": invitation.InvitationID, "decisions": []shareDecision{{child.ID, state}}}, nil)
			}
			decide("approved")
			req := httptest.NewRequest("GET", publicChapterPath(share.Token, root.ID)+file["url"], nil)
			req.SetPathValue("token", share.Token)
			req.SetPathValue("chapter", fmt.Sprint(root.ID))
			req.SetPathValue("file", file["id"])
			req.Header.Set("Range", "bytes=0-3")
			render, _, err := f.app.readPublicContent(req)
			if err != nil || render.files[file["id"]].id == "" {
				t.Fatalf("initial public projection missing file: %v", err)
			}
			pageReq := req.Clone(req.Context())
			pageReq.SetPathValue("file", "")
			visible, _, err := f.app.readPublicContent(pageReq)
			if err != nil {
				t.Fatal(err)
			}
			switch action {
			case "withdraw":
				decide("withdrawn")
			case "rootOnly":
				f.request(owner.client, "PUT", root.api()+"/share", 200, map[string]any{"descendants": false}, nil)
			case "reference":
				f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: "<p>Removed</p>", Revision: root.Revision}, nil)
			case "download":
				f.request(f.admin, "POST", settingsURL(group.ID), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
				setPermissionRows(f, child, "inherit", pageGrant{User: owner.id, Role: "set:1"})
			case "ownerMoved":
				f.request(f.admin, "PATCH", child.api(), 200, map[string]any{"parent": 0}, nil)
			}
			pageErr := visible.recheckOutput(pageReq)
			if action == "unchanged" && pageErr != nil || action != "unchanged" && pageErr != sql.ErrNoRows {
				t.Fatalf("unexpected page recheck result after %s: %v", action, pageErr)
			}
			w := httptest.NewRecorder()
			err = f.app.serveAttachment(w, req, render.files[file["id"]], render.recheckOutput)
			if action == "unchanged" {
				if err != nil || w.Code != 206 || w.Body.String() != "conf" {
					t.Fatalf("unchanged range failed: status %d %v", w.Code, err)
				}
			} else if err != sql.ErrNoRows || w.Body.Len() != 0 || w.Header().Get("Content-Disposition") != "" {
				t.Fatalf("opened stale range response: %d, %d bytes, err %v", w.Code, w.Body.Len(), err)
			}
		})
	}
}
