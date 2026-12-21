package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type deliveryResult struct {
	Share struct {
		ID              int64
		Token           string
		Fixed, Prepared bool
	}
	Ready        bool
	Bytes        int64
	Confirmation string
	Chapters     []struct {
		ID, Parent, HistoryID, Revision int64
		Title, State                    string
		Files                           []struct{ Name string }
	}
}

func prepareDelivery(f *fixture, client *http.Client, root Page, children ...int64) deliveryResult {
	f.t.Helper()
	var result deliveryResult
	f.request(client, "POST", root.api()+"/delivery", 200, map[string]any{"action": "prepare", "expectedAbsent": true, "pages": children, "expiresAt": 0}, &result)
	if !result.Share.Fixed || !result.Share.Prepared || result.Share.Token != "" || result.Confirmation == "" || len(result.Chapters) != 1+len(children) {
		f.t.Fatalf("unsafe or incomplete preparation: %+v", result)
	}
	return result
}

func (d deliveryResult) publish() map[string]any {
	return map[string]any{"action": "publish", "id": d.Share.ID, "confirmation": d.Confirmation}
}

func TestFixedShareFreezesNavigationBlocksAndFileProjection(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "manual")
	a := f.page(1, root.ID, "one")
	b := f.page(1, root.ID, "two")
	const block = "b32d119a-1337-4031-a9f3-bdbb15a8c3ae"
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: fmt.Sprintf(`<div data-kind="sync" data-source="%d/%s"></div>`, a.ID, block)}, &root)
	save := func(name string) map[string]string {
		t.Helper()
		var file map[string]string
		f.request(f.admin, "POST", a.api()+"/files", 201, uploadBody(t, "same.pdf", []byte(name)), &file)
		f.request(f.admin, "PUT", a.api(), 200, saveInput{Revision: a.Revision, Epoch: a.Epoch, Title: name, HTML: fmt.Sprintf(`<div data-kind="sync-source" data-source="{&quot;id&quot;:&quot;%s&quot;,&quot;text&quot;:&quot;%s&quot;}">%s</div><a href="%s">file</a>`, block, name, name, file["url"])}, &a)
		return file
	}
	old := save("first-edition")
	d := prepareDelivery(f, f.admin, root, b.ID, a.ID)
	if !d.Ready || d.Bytes < 13 || d.Chapters[1].ID != a.ID || len(d.Chapters[1].Files) != 1 || d.Chapters[1].Files[0].Name != "same.pdf" {
		t.Fatal(d)
	}
	var hidden string
	if err := f.app.db.QueryRow("SELECT token FROM external_shares WHERE id=?", d.Share.ID).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	guest := browser(t)
	f.request(guest, "GET", "/api/public/"+hidden, 404, nil, nil)
	f.request(f.admin, "PUT", root.api()+"/share", 409, map[string]bool{"descendants": false}, nil)
	f.request(f.admin, "PATCH", root.api(), 409, map[string]bool{"public": true}, nil)
	var pub deliveryResult
	f.request(f.admin, "POST", root.api()+"/delivery", 200, d.publish(), &pub)
	token := pub.Share.Token
	if token == "" || pub.Share.Prepared {
		t.Fatal(pub)
	}
	f.request(f.admin, "POST", root.api()+"/delivery", 409, d.publish(), nil)
	f.request(f.admin, "POST", fmt.Sprintf("/api/shares/%d/candidates", d.Share.ID), 404, map[string]any{"action": "add", "pages": []int64{a.ID}}, nil)
	f.request(f.admin, "PUT", root.api()+"/share", 409, map[string]any{"id": d.Share.ID, "autoNewChildren": true}, nil)
	newFile := save("second-edition")
	f.request(f.admin, "PATCH", b.api(), 200, map[string]any{"before": a.ID, "title": "moved"}, nil)
	newChild := f.page(1, root.ID, "new")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var viewed struct {
		Page     struct{ HTML string }
		Chapters []publicChapter
	}
	raw := string(f.request(guest, "GET", "/api/public/"+token, 200, nil, &viewed))
	if len(viewed.Chapters) != 3 || viewed.Chapters[1].Title != "first-edition" || viewed.Chapters[2].Title != "two" || !strings.Contains(viewed.Page.HTML, "first-edition") || strings.Contains(raw, "second-edition") {
		t.Fatal(raw)
	}
	f.request(guest, "GET", publicChapterPath(token, newChild.ID), 404, nil, nil)
	chapter := publicChapterPath(token, a.ID)
	raw = string(f.request(guest, "GET", chapter, 200, nil, nil))
	if !strings.Contains(raw, old["id"]) || strings.Contains(raw, newFile["id"]) {
		t.Fatal(raw)
	}
	if got := string(f.request(guest, "GET", chapter+old["url"]+"?preview=1", 200, nil, nil)); got != "first-edition" {
		t.Fatal(got)
	}
	f.request(guest, "GET", chapter+newFile["url"], 404, nil, nil)
	f.request(guest, "GET", publicChapterPath(token, b.ID)+old["url"], 404, nil, nil)
	f.request(f.admin, "PATCH", a.api(), 200, map[string]any{"parent": 0}, nil)
	f.request(guest, "GET", chapter+old["url"], 404, nil, nil)
	f.request(f.admin, "PATCH", a.api(), 200, map[string]any{"parent": root.ID}, nil)
	f.request(guest, "GET", chapter, 404, nil, nil)
}

func TestFixedShareRequiresSpecificAuthorConsentAndFreshConfirmation(t *testing.T) {
	f := setupFixture(t)
	group := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "writer", group.ID)
	root := f.page(group.ID, 0, "root")
	child := shareTestPage(f, author.client, group.ID, root.ID, "chapter")
	nested := f.page(group.ID, child.ID, "nested")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "child.txt", []byte("child-contents")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">read</a>`}, &child)
	path := root.api() + "/delivery"
	d := prepareDelivery(f, f.admin, root, child.ID, nested.ID)
	if d.Ready || d.Chapters[1].State != "pending" {
		t.Fatal(d)
	}
	f.request(f.admin, "POST", path, 409, d.publish(), nil)
	var alerts []notification
	f.request(author.client, "GET", "/api/notifications", 200, nil, &alerts)
	if got := excludingMembershipAlerts(alerts); len(got) != 1 || got[0].Kind != "shareInvite" {
		t.Fatal(got)
	}
	invitation := fmt.Sprintf("/api/shares/%d/invitation", d.Share.ID)
	var view struct {
		InvitationID int64
		Fixed        bool
		Pages        []struct{ HistoryID int64 }
	}
	f.request(author.client, "GET", invitation, 200, nil, &view)
	history := d.Chapters[1].HistoryID
	if !view.Fixed || history == 0 || len(view.Pages) != 1 || view.Pages[0].HistoryID != history {
		t.Fatal(view)
	}
	decide := func(id int64, state string, status int) {
		t.Helper()
		f.request(author.client, "PATCH", invitation, status, map[string]any{"invitationId": view.InvitationID, "decisions": []any{map[string]any{"pageId": child.ID, "state": state, "historyId": id}}}, nil)
	}
	decide(0, "approved", 409)
	decide(history+1, "approved", 409)
	decide(history, "approved", 200)
	f.request(f.admin, "POST", path, 409, d.publish(), nil)
	var ready deliveryResult
	f.request(f.admin, "GET", path, 200, nil, &ready)
	if !ready.Ready || ready.Confirmation == d.Confirmation {
		t.Fatal(ready)
	}
	var pub deliveryResult
	f.request(f.admin, "POST", path, 200, ready.publish(), &pub)
	token := pub.Share.Token
	guest := browser(t)
	filePath := publicChapterPath(token, child.ID) + file["url"]
	f.request(guest, "GET", filePath, 200, nil, nil)
	req := httptest.NewRequest("GET", filePath, nil)
	req.SetPathValue("token", token)
	req.SetPathValue("chapter", fmt.Sprint(child.ID))
	req.SetPathValue("file", file["id"])
	render, _, err := f.app.readPublicContent(req)
	if err != nil {
		t.Fatal(err)
	}
	decide(history, "withdrawn", 200)
	assertSharePageAudit(f, group.ID, 1, d.Share.ID, root.ID, root.ID, d.Chapters[0].HistoryID, "share.prepare", "prepared")
	assertSharePageAudit(f, group.ID, 1, d.Share.ID, root.ID, nested.ID, d.Chapters[2].HistoryID, "share.publish", "published")
	assertSharePageAudit(f, group.ID, author.id, d.Share.ID, root.ID, child.ID, history, "share.consent", "approved")
	assertSharePageAudit(f, group.ID, author.id, d.Share.ID, root.ID, child.ID, history, "share.consent", "withdrawn")
	assertSharePageAudit(f, group.ID, author.id, d.Share.ID, root.ID, nested.ID, d.Chapters[2].HistoryID, "share.consent", "removed")
	if err := render.recheckOutput(req); err != sql.ErrNoRows {
		t.Fatal("stale file projection", err)
	}
	f.request(guest, "GET", filePath+"?download=1", 404, nil, nil, http.Header{"Range": {"bytes=0-1"}})
	f.request(guest, "GET", publicChapterPath(token, nested.ID), 404, nil, nil)
	f.request(guest, "GET", "/api/public/"+token, 200, nil, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM history_holds WHERE kind='fixed' AND reference_id=?", d.Share.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("only root stays retained", count, err)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE object_id=? AND action IN ('share.prepare','share.publish','share.consent') AND instr(fields,?)=0", d.Share.ID, token).Scan(&count); err != nil || count != 4 {
		t.Fatal("audit", count, err)
	}
}

func TestFixedShareNamedHistoryRetentionAndRelease(t *testing.T) {
	for _, reason := range []string{"expire", "revoke"} {
		t.Run(reason, func(t *testing.T) {
			f := setupFixture(t)
			root := f.page(1, 0, "old-title")
			var file map[string]string
			f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "old.pdf", []byte("held")), &file)
			f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: `<a href="` + file["url"] + `">old</a>`}, &root)
			label := root.api() + "/history/label"
			var old namedSnapshot
			f.request(f.admin, "PUT", label, 200, map[string]any{"userId": 1, "current": root.Revision, "name": "retain", "retain": true}, &old)
			f.request(f.admin, "PUT", root.api(), 200, saveInput{Revision: root.Revision, Title: "latest", HTML: "<p>latest</p>"}, &root)
			f.request(f.admin, "PUT", label, 200, map[string]any{"userId": 1, "current": root.Revision, "name": "new"}, nil)
			path := root.api() + "/delivery"
			var d deliveryResult
			f.request(f.admin, "POST", path, 200, map[string]any{"action": "prepare", "expectedAbsent": true, "versions": map[int64]int64{root.ID: old.ID}}, &d)
			if !d.Ready || len(d.Chapters) != 1 || d.Chapters[0].Title != "old-title" {
				t.Fatal(d)
			}
			var pub deliveryResult
			f.request(f.admin, "POST", path, 200, d.publish(), &pub)
			f.request(f.admin, "PUT", label, 200, map[string]any{"userId": 1, "id": old.ID, "labelRevision": 1, "retain": false}, nil)
			settings := f.usage().Settings
			settings.HistoryDays = 1
			f.saveStorage(map[string]any{"settings": settings})
			expire := func() {
				if err := f.app.expireHistory(time.Now().Add(72 * time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			expire()
			url := publicChapterPath(pub.Share.Token, root.ID) + file["url"]
			guest := browser(t)
			f.request(guest, "GET", url, 200, nil, nil)
			if reason == "expire" {
				if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch()-1 WHERE id=?", d.Share.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", d.Share.ID), 200, nil, nil)
			}
			f.request(guest, "GET", url, 404, nil, nil)
			expire()
			f.request(f.admin, "GET", fmt.Sprintf("%s/history?version=%d", root.api(), old.ID), 404, nil, nil)
		})
	}
}

func TestFixedShareRejectsMissingFileAndObsoletePreparation(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "root")
	child := f.page(1, root.ID, "changed")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "missing.txt", []byte("missing")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">file</a>`}, &child)
	path := root.api() + "/delivery"
	d := prepareDelivery(f, f.admin, root, child.ID)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: "new version", HTML: "<p>next</p>", Revision: child.Revision}, nil)
	f.request(f.admin, "POST", path, 409, d.publish(), nil)
	var changed deliveryResult
	f.request(f.admin, "GET", path, 200, nil, &changed)
	if changed.Ready || changed.Chapters[1].State != "changed" {
		t.Fatal(changed)
	}
	f.request(f.admin, "POST", path, 200, map[string]any{"action": "remove", "id": d.Share.ID, "confirmation": changed.Confirmation, "pages": []int64{child.ID}}, &changed)
	assertSharePageAudit(f, 1, 1, d.Share.ID, root.ID, child.ID, d.Chapters[1].HistoryID, "share.remove", "removed")
	if !changed.Ready || len(changed.Chapters) != 1 {
		t.Fatal(changed)
	}
	f.request(f.admin, "POST", path, 200, changed.publish(), nil)
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "missing.txt", []byte("missing")), &file)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: "root", HTML: `<a href="` + file["url"] + `">file</a>`}, nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", d.Share.ID), 200, nil, nil)
	d = prepareDelivery(f, f.admin, root)
	if err := os.Remove(filepath.Join(f.app.uploads, file["id"])); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 409, d.publish(), nil)
	var missing deliveryResult
	f.request(f.admin, "GET", path, 200, nil, &missing)
	if missing.Ready || missing.Chapters[0].State != "missing" {
		t.Fatal(missing)
	}
}

func TestFixedShareMigrationAndPurgeImpact(t *testing.T) {
	f := setupFixture(t)
	live := f.page(1, 0, "pre-upgrade")
	link := testShare(f, f.admin, live, false, false)
	if _, err := f.app.db.Exec("DROP TABLE IF EXISTS fixed_share_files;DROP TABLE IF EXISTS fixed_share_pages;DROP TABLE IF EXISTS fixed_shares"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.app.Close(); err != nil {
			t.Fatal(err)
		}
		f.start()
	}
	f.request(f.admin, "POST", live.api()+"/delivery", 409, map[string]any{"action": "prepare"}, nil)
	f.request(f.admin, "PUT", live.api(), 200, saveInput{Title: "follow-me", HTML: "<p>follow</p>"}, nil)
	if raw := string(f.request(browser(t), "GET", "/api/public/"+link.Token, 200, nil, nil)); !strings.Contains(raw, "follow-me") {
		t.Fatal(raw)
	}
	root := f.page(1, 0, "permanent")
	var old, current struct {
		Preview     string
		FixedShares int
	}
	f.request(f.admin, "GET", root.api()+"/permanent", 200, nil, &old)
	d := prepareDelivery(f, f.admin, root)
	f.request(f.admin, "POST", root.api()+"/delivery", 200, d.publish(), nil)
	f.request(f.admin, "DELETE", root.api()+"/permanent", 409, map[string]any{"preview": old.Preview}, nil)
	f.request(f.admin, "GET", root.api()+"/permanent", 200, nil, &current)
	if current.FixedShares != 1 {
		t.Fatal(current)
	}
	f.request(f.admin, "DELETE", root.api()+"/permanent", 200, map[string]any{"preview": current.Preview}, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM history_holds WHERE kind='fixed'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestFixedShareLiveAbilitiesAndPolicy(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := shareTestPage(f, f.member, 1, 0, "book")
	child := shareTestPage(f, f.member, 1, root.ID, "owner")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "sensitive.pdf", []byte("secret")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">sensitive</a>`}, &child)
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
	path := root.api() + "/delivery"
	setPermissionRows(f, child, "none")
	if raw := string(f.request(f.member, "GET", path, 200, nil, nil)); strings.Contains(raw, "owner") {
		t.Fatal(raw)
	}
	f.request(f.member, "POST", path, 404, map[string]any{"action": "prepare", "pages": []int64{child.ID}}, nil)
	setPermissionRows(f, child, "inherit")
	if _, err := f.app.db.Exec("INSERT INTO space_share_policies VALUES (1,1,7,1)"); err != nil {
		t.Fatal(err)
	}
	options := map[string]any{"action": "prepare", "pages": []int64{child.ID}, "expiresInDays": 1}
	f.request(f.member, "POST", path, 400, options, nil)
	options["passwordAction"] = "set"
	options["password"] = sampleSharePassword
	var d, pub deliveryResult
	passwordRequest(f, f.member, "POST", path, options, 200, &d)
	passwordRequest(f, f.member, "POST", path, d.publish(), 200, &pub)
	token := pub.Share.Token
	guest := browser(t)
	chapter := publicChapterPath(token, child.ID)
	public := "/api/public/" + token
	passwordRequest(f, guest, "GET", chapter+file["url"], nil, 401, nil)
	unlock := func() {
		passwordRequest(f, guest, "POST", public+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	}
	unlock()
	passwordRequest(f, guest, "GET", chapter+file["url"], nil, 200, nil)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Revision: child.Revision, Title: "latest", HTML: "<p>removed</p>"}, nil)
	setPermissionRows(f, child, "set:1")
	passwordRequest(f, guest, "GET", chapter, nil, 401, nil)
	unlock()
	if rec := passwordRequest(f, guest, "GET", chapter, nil, 200, nil); strings.Contains(rec.Body.String(), file["id"]) {
		t.Fatal("missing download check")
	}
	passwordRequest(f, guest, "GET", chapter+file["url"], nil, 404, nil)
	setPermissionRows(f, child, "none")
	unlock()
	passwordRequest(f, guest, "GET", chapter, nil, 404, nil)
}

func TestFixedSharePendingPolicyAndVersionRefresh(t *testing.T) {
	f := setupFixture(t)
	group := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "writer", group.ID)
	root := f.page(group.ID, 0, "manual")
	a := shareTestPage(f, author.client, group.ID, root.ID, "heading")
	b := shareTestPage(f, author.client, group.ID, root.ID, "appendix")
	d := prepareDelivery(f, f.admin, root, a.ID, b.ID)
	path := root.api() + "/delivery"
	invitation := fmt.Sprintf("/api/shares/%d/invitation", d.Share.ID)
	var view struct{ InvitationID int64 }
	f.request(author.client, "GET", invitation, 200, nil, &view)
	decisions := []any{}
	for _, p := range d.Chapters[1:] {
		decisions = append(decisions, map[string]any{"pageId": p.ID, "historyId": p.HistoryID, "state": "approved"})
	}
	approve := map[string]any{"invitationId": view.InvitationID, "decisions": decisions}
	f.request(author.client, "PATCH", invitation, 200, approve, nil)
	f.request(f.admin, "PUT", a.api(), 200, saveInput{Title: "updated", HTML: "<p>changed</p>"}, nil)
	var stale, refreshed deliveryResult
	f.request(f.admin, "GET", path, 200, nil, &stale)
	if stale.Ready || stale.Chapters[1].State != "changed" {
		t.Fatal(stale)
	}
	f.request(f.admin, "POST", path, 200, map[string]any{"action": "refresh", "confirmation": stale.Confirmation, "id": d.Share.ID}, &refreshed)
	assertSharePageAudit(f, group.ID, 1, d.Share.ID, root.ID, a.ID, refreshed.Chapters[1].HistoryID, "share.refresh", "refreshed")
	if refreshed.Ready || len(refreshed.Chapters) != 3 || refreshed.Chapters[1].HistoryID == d.Chapters[1].HistoryID || refreshed.Chapters[1].Title != "updated" || refreshed.Chapters[1].State != "pending" || refreshed.Chapters[2].State != "approved" {
		t.Fatal(refreshed)
	}
	f.request(author.client, "PATCH", invitation, 409, approve, nil)
	f.request(author.client, "GET", invitation, 200, nil, &view)
	f.request(author.client, "PATCH", invitation, 200, map[string]any{"invitationId": view.InvitationID, "decisions": []any{map[string]any{"pageId": a.ID, "historyId": refreshed.Chapters[1].HistoryID, "state": "approved"}}}, nil)
	change, _ := policyConfirmation(f, f.admin, group.ID, policyChange(1, 0, 3, true, false))
	f.request(f.admin, "POST", policyEndpoint(group.ID), 200, change, nil)
	var blocked struct {
		Ready, PolicyBlocked bool
		Confirmation         string
	}
	f.request(f.admin, "GET", path, 200, nil, &blocked)
	if blocked.Ready || !blocked.PolicyBlocked {
		t.Fatal(blocked)
	}
	f.request(f.admin, "POST", path, 400, map[string]any{"action": "publish", "id": d.Share.ID, "confirmation": blocked.Confirmation}, nil)
}

func TestFixedShareRootConsentAndNamedHistoryAbilities(t *testing.T) {
	f := setupFixture(t)
	group := permissionScenarioSpace(f, "edit")
	author := addPermissionAccount(f, "writer", group.ID)
	root := shareTestPage(f, author.client, group.ID, 0, "handbook")
	var named namedSnapshot
	label := root.api() + "/history/label"
	f.request(f.admin, "PUT", label, 200, map[string]any{"userId": 1, "current": root.Revision, "name": "v1"}, &named)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: "new", HTML: "<p>new edition</p>"}, nil)
	path := root.api() + "/delivery"
	selectOld := map[string]any{"action": "prepare", "versions": map[int64]int64{root.ID: named.ID}}
	f.request(f.admin, "POST", settingsURL(group.ID), 200, map[string]any{"action": "set", "name": "发布者", "abilities": []string{"share"}}, nil)
	setPermissionRows(f, root, "inherit", pageGrant{User: author.id, Role: "set:1"})
	f.request(author.client, "POST", path, 404, selectOld, nil)
	f.request(f.admin, "POST", path, 404, selectOld, nil)
	setPermissionRows(f, root, "inherit")
	var d, ready, pub deliveryResult
	f.request(f.admin, "POST", path, 200, selectOld, &d)
	if d.Ready || len(d.Chapters) != 1 || d.Chapters[0].State != "pending" {
		t.Fatal(d)
	}
	invitation := fmt.Sprintf("/api/shares/%d/invitation", d.Share.ID)
	var view struct{ InvitationID int64 }
	f.request(author.client, "GET", invitation, 200, nil, &view)
	decide := func(state string) {
		f.request(author.client, "PATCH", invitation, 200, map[string]any{"invitationId": view.InvitationID, "decisions": []any{map[string]any{"pageId": root.ID, "historyId": named.ID, "state": state}}}, nil)
	}
	decide("approved")
	f.request(f.admin, "GET", path, 200, nil, &ready)
	f.request(f.admin, "POST", path, 200, ready.publish(), &pub)
	guest := browser(t)
	f.request(guest, "GET", "/api/public/"+pub.Share.Token, 200, nil, nil)
	decide("withdrawn")
	f.request(guest, "GET", "/api/public/"+pub.Share.Token, 404, nil, nil)
}

func TestFixedShareRejectsMissingHistoryAndIncompleteFileSet(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "root")
	other := f.page(1, 0, "private")
	var file map[string]string
	f.request(f.admin, "POST", other.api()+"/files", 201, uploadBody(t, "unshared.txt", []byte("not public")), &file)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: "root", HTML: `<a href="` + file["url"] + `">cross</a>`}, &root)
	d := prepareDelivery(f, f.admin, root)
	if d.Ready || d.Chapters[0].State != "missing" || len(d.Chapters[0].Files) > 0 {
		t.Fatal(d)
	}
	f.request(f.admin, "POST", root.api()+"/delivery", 409, d.publish(), nil)
	f.request(f.admin, "DELETE", fmt.Sprintf("/api/spaces/1/shares/%d", d.Share.ID), 200, nil, nil)
	child := f.page(1, root.ID, "child")
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: "root", Revision: root.Revision, HTML: "<p>clean</p>"}, nil)
	d = prepareDelivery(f, f.admin, root, child.ID)
	if _, err := f.app.db.Exec("DELETE FROM history_documents WHERE history_id=?", d.Chapters[1].HistoryID); err != nil {
		t.Fatal(err)
	}
	var fresh deliveryResult
	f.request(f.admin, "GET", root.api()+"/delivery", 200, nil, &fresh)
	if fresh.Ready {
		t.Fatal("missing row was silently omitted")
	}
}

func TestFixedSharePendingPolicyReadiness(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "policy")
	d := prepareDelivery(f, f.admin, root)
	change, _ := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 3, true, false))
	f.request(f.admin, "POST", policyEndpoint(1), 200, change, nil)
	var blocked struct {
		Ready, PolicyBlocked bool
		Confirmation         string
	}
	f.request(f.admin, "GET", root.api()+"/delivery", 200, nil, &blocked)
	if blocked.Ready || !blocked.PolicyBlocked {
		t.Fatal("ineligible manifest claims ready", blocked)
	}
	f.request(f.admin, "POST", root.api()+"/delivery", 409, d.publish(), nil)
}

// A pending chapter can become historical after the manifest is prepared.
// The creator still needs its changed state to refresh it, but loses both
// direct and cross-chapter file summaries without history on the owner.
func TestFixedSharePendingHistoryLossHidesFilesAndRetainedBytes(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	root := shareTestPage(f, f.member, 1, 0, "book")
	child := shareTestPage(f, f.member, 1, root.ID, "owner")
	var old, visible map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "old-private.pdf", []byte("old bytes")), &old)
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "visible.pdf", []byte("public")), &visible)
	oldRef := `<a href="` + old["url"] + `">old</a>`
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: oldRef}, &child)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: oldRef + `<a href="` + visible["url"] + `">visible</a>`}, &root)
	d := prepareDelivery(f, f.member, root, child.ID)
	if !d.Ready || len(d.Chapters[0].Files) != 2 || len(d.Chapters[1].Files) != 1 {
		t.Fatal("expected both references before the edit", d)
	}
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: "replacement", Revision: child.Revision, HTML: "<p>current only</p>"}, nil)
	item, err := scanShare(f.app.db.QueryRow(selectShare+"WHERE x.id=?", d.Share.ID))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.app.readers.Begin()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := item.fixedEntries(tx, false)
	tx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	resources := f.app.inspectFixed(entries)
	if len(resources[child.ID].refs) != 1 {
		t.Fatal("missing authorized historical file before revocation")
	}

	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": "publisher", "abilities": []string{"share", "download"}}, nil)
	setPermissionRows(f, child, "set:1")
	// Compute the allowed total independently from the storage ledger.
	var want int64
	if err = f.app.db.QueryRow(`SELECT bytes FROM storage_objects WHERE kind='document' AND oid=(SELECT version FROM page_documents WHERE page_id=?)`, root.ID).Scan(&want); err != nil {
		t.Fatal(err)
	}
	want += int64(len("public"))
	tx, err = f.app.readers.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	preview, err := f.app.previewFixed(tx, item, sharePolicy{}, resources)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Bytes != want || len(preview.Chapters) != 2 || len(preview.Chapters[0].Files) != 1 || len(preview.Chapters[1].Files) != 0 || preview.Chapters[1].State != "changed" {
		t.Errorf("already inspected files disclosed after revocation: bytes=%d want=%d, chapters=%+v", preview.Bytes, want, preview.Chapters)
	}
	entries, err = item.fixedEntries(tx, false)
	tx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.app.inspectFixed(entries)[child.ID]; ok {
		t.Error("read an inaccessible historical snapshot during inspection")
	}

	path := root.api() + "/delivery"
	var redacted, refreshed deliveryResult
	raw := string(f.request(f.member, "GET", path, 200, nil, &redacted))
	if redacted.Ready || len(redacted.Chapters) != 2 || redacted.Chapters[1].State != "changed" || redacted.Chapters[1].Title != "" || len(redacted.Chapters[1].Files) != 0 || len(redacted.Chapters[0].Files) != 1 || redacted.Chapters[0].Files[0].Name != "visible.pdf" || strings.Contains(raw, "old-private.pdf") || redacted.Bytes != want {
		t.Errorf("restricted summary, want %d retained bytes, got %s", want, raw)
	}
	f.request(f.member, "POST", path, 200, map[string]any{"action": "refresh", "id": d.Share.ID, "confirmation": redacted.Confirmation}, &refreshed)
	if len(refreshed.Chapters) != 2 || refreshed.Chapters[1].State != "approved" || refreshed.Chapters[1].Title != "replacement" || refreshed.Bytes <= want {
		t.Fatal("current replacement must remain inspectable without history", refreshed)
	}
}
