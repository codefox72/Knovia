package knovia

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

// Decode the wire contract independently of the internal scope record.
type expiryResult struct {
	Share struct {
		ID, ExpiresAt   int64
		Token           string
		Expired, Paused bool
	}
}

func TestShareExpiryLifetimeAndAuthority(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	page := shareTestPage(f, f.member, 1, 0, "private-title")
	path := page.api() + "/share"
	now := time.Now().Unix()
	for _, invalid := range []map[string]any{
		{"expiresAt": nil}, {"expiresInDays": nil}, {"expiresAt": -1}, {"expiresAt": now}, {"expiresAt": now * 1000}, {"expiresInDays": 2},
		{"expiresInDays": 0}, {"expiresInDays": 1, "expiresAt": 0},
	} {
		f.request(f.member, "PUT", path, 400, invalid, nil)
	}
	var r expiryResult
	f.request(f.member, "PUT", path, 200, map[string]any{"expectedAbsent": true, "expiresInDays": 7}, &r)
	first := r.Share
	if first.ExpiresAt < now+7*86400 || first.ExpiresAt > time.Now().Unix()+7*86400 || first.Token == "" {
		t.Fatal("missing seven day limit")
	}
	alter := map[string]any{"id": first.ID, "expectedExpiresAt": first.ExpiresAt, "expiresInDays": 30}
	f.request(f.admin, "PUT", path, 409, alter, nil)
	f.request(f.member, "PUT", path, 409, map[string]any{"expiresAt": 0}, nil)
	f.request(f.member, "PUT", path, 409, map[string]any{"id": first.ID, "replaceExpired": true, "expiresAt": 0}, nil)
	f.request(f.member, "PUT", path, 200, alter, &r)
	if r.Share.ExpiresAt < now+30*86400 || r.Share.Token != first.Token {
		t.Fatal("extension replaced link or failed")
	}
	f.request(f.member, "PUT", path, 409, alter, nil)
	operationEvent(f, 1, member, page.ID, "page", "share.settings", "rejected")
	deadline := now + 600
	f.request(f.member, "PUT", path, 200, map[string]any{"id": first.ID, "expectedExpiresAt": r.Share.ExpiresAt, "expiresAt": deadline}, &r)
	f.request(f.member, "PUT", path, 200, map[string]any{"descendants": true}, &r)
	if r.Share.ExpiresAt != deadline {
		t.Fatal("legacy settings reset deadline")
	}
	raw := string(f.request(f.admin, "GET", "/api/spaces/1/shares", 200, nil, nil))
	if strings.Contains(raw, first.Token) || !strings.Contains(raw, fmt.Sprint(deadline)) {
		t.Fatal("manager token disclosure or missing deadline")
	}
	f.request(f.member, "PUT", path, 200, map[string]any{"id": first.ID, "expectedExpiresAt": deadline, "expiresAt": 0}, &r)
	if r.Share.ExpiresAt != 0 || r.Share.Token != first.Token {
		t.Fatal("failed to make link permanent")
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action IN ('share.create','share.expiry') AND result='success' AND actor_id=? AND fields NOT LIKE '%private-title%' AND instr(fields,?)=0", member, first.Token).Scan(&n); err != nil || n != 4 {
		t.Fatalf("audit events %d, %v", n, err)
	}
	operationEvent(f, 1, member, first.ID, "share", "share.scope", "success")
	checkAuditRedaction(f, first.Token, "private-title")
	setPermissionRows(f, page, "view")
	f.request(f.member, "PUT", path, 403, map[string]any{"id": first.ID, "expectedExpiresAt": 0, "expiresInDays": 1}, nil)
}

func TestShareExpiryEntryChapterAttachmentAndReplacement(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "private root")
	child := f.page(1, root.ID, "private chapter")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "restricted.pdf", []byte("restricted data")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">download</a>`}, nil)
	path := root.api() + "/share"
	var r expiryResult
	f.request(f.admin, "PUT", path, 200, map[string]any{"expiresInDays": 1, "descendants": true, "action": "add", "pages": []int64{child.ID}}, &r)
	old := r.Share
	if old.ExpiresAt < time.Now().Unix()+86000 {
		t.Fatal("not a one day link")
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := Open(filepath.Join(f.dir, "knovia.db"), fstest.MapFS{"index.html": {Data: []byte("<html></html>")}})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	chapter := publicChapterPath(old.Token, child.ID)
	check := func(want int) {
		t.Helper()
		for _, path := range []string{"/share/" + old.Token, fmt.Sprintf("/share/%s/%d", old.Token, child.ID), "/api/public/" + old.Token, chapter, chapter + file["url"], chapter + file["url"] + "?preview=1", chapter + file["url"] + "?download=1"} {
			req := httptest.NewRequest("GET", path, nil)
			code := want
			if strings.HasSuffix(path, "?download=1") {
				req.Header.Set("Range", "bytes=0-3")
				if want == 200 {
					code = 206
				}
			}
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			if rec.Code != code || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("%s got %d, cache %q", path, rec.Code, rec.Header().Get("Cache-Control"))
			}
			if code == 404 && (strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), "restricted") || rec.Header().Get("Content-Disposition") != "") {
				t.Fatal("expired response disclosed content")
			}
		}
	}
	check(http.StatusOK)
	now := time.Now().Unix()
	if _, err = app.db.Exec("UPDATE external_shares SET expires_at=? WHERE id=?", now, old.ID); err != nil {
		t.Fatal(err)
	}
	check(404)
	// A permission sweep must not erase an otherwise valid creator's expired record.
	tx, err := app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := revokeInvalidShares(tx, 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, page := range []Page{root, child} {
		var badge struct{ Shared bool }
		f.request(f.admin, "GET", page.api()+"/share-status?details=1", 200, nil, &badge)
		if badge.Shared {
			t.Fatal("expired badge")
		}
	}
	var expired expiryResult
	f.request(f.admin, "GET", path, 200, nil, &expired)
	if !expired.Share.Expired || expired.Share.Token != "" || expired.Share.ExpiresAt != now {
		t.Fatal("expired link exposed or missing expired status")
	}
	f.request(f.admin, "PUT", path, 409, map[string]any{"id": old.ID, "expectedExpiresAt": now, "expiresAt": 0}, nil)
	f.request(f.admin, "PUT", path, 409, map[string]bool{"descendants": false}, nil)
	f.request(f.admin, "PATCH", root.api(), 409, map[string]bool{"public": true}, nil)
	f.request(f.admin, "GET", fmt.Sprintf("/api/shares/%d/candidates", old.ID), 404, nil, nil)
	reissue := map[string]any{"id": old.ID, "replaceExpired": true, "expiresInDays": 7}
	f.request(f.admin, "PUT", path, 200, reissue, &r)
	if r.Share.ID == old.ID || r.Share.Token == old.Token || r.Share.Token == "" {
		t.Fatal("did not issue a new link")
	}
	f.request(f.admin, "PUT", path, 409, reissue, nil)
	check(404)
	f.request(browser(t), "GET", "/api/public/"+r.Share.Token, 200, nil, nil)
	f.request(browser(t), "GET", publicChapterPath(r.Share.Token, child.ID), 404, nil, nil)
}

func TestShareExpiryMigrationKeepsPermanentLinks(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "permanent")
	old := testShare(f, f.admin, page, false, false)
	if _, err := f.app.db.Exec("ALTER TABLE external_shares DROP COLUMN expires_at"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var r expiryResult
	f.request(f.admin, "GET", page.api()+"/share", 200, nil, &r)
	if old.Token != r.Share.Token || r.Share.ExpiresAt != 0 {
		t.Fatal("existing link changed during migration")
	}
	f.request(browser(t), "GET", "/api/public/"+old.Token, 200, nil, nil)
}

func TestShareExpiryEndsInvitationAndPreventsConsentExtension(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	author := addPermissionAccount(f, "author", space.ID)
	book := shareTestPage(f, owner.client, space.ID, 0, "book")
	chapter := shareTestPage(f, author.client, space.ID, book.ID, "chapter")
	path := book.api() + "/share"
	var r expiryResult
	f.request(owner.client, "PUT", path, 200, map[string]any{"descendants": true, "expiresInDays": 1, "action": "invite", "pages": []int64{chapter.ID}}, &r)
	invite := fmt.Sprintf("/api/shares/%d/invitation", r.Share.ID)
	var view struct{ InvitationID, ExpiresAt int64 }
	f.request(author.client, "GET", invite, 200, nil, &view)
	if view.ExpiresAt == 0 || view.ExpiresAt != r.Share.ExpiresAt {
		t.Fatal("author cannot see deadline")
	}
	var list struct{ Shares []shareRecord }
	f.request(f.admin, "GET", fmt.Sprintf("/api/spaces/%d/shares", space.ID), 200, nil, &list)
	if len(list.Shares) != 1 || !list.Shares[0].Pending || list.Shares[0].Token != "" {
		t.Fatal("missing pending status or leaked token")
	}
	decision := map[string]any{"invitationId": view.InvitationID, "decisions": []shareDecision{{chapter.ID, "approved"}}}
	f.request(author.client, "PATCH", invite, 200, decision, nil)
	f.request(owner.client, "PUT", path, 409, map[string]any{"id": r.Share.ID, "expectedExpiresAt": view.ExpiresAt, "expiresAt": 0}, nil)
	f.request(browser(t), "GET", publicChapterPath(r.Share.Token, chapter.ID), 200, nil, nil)
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	f.request(author.client, "GET", invite, 404, nil, nil)
	f.request(author.client, "PATCH", invite, 404, decision, nil)
	if alerts := shareActivity(f, author.client, "shareInvite"); len(alerts) != 0 {
		t.Fatalf("stale alerts %+v", alerts)
	}
	var invitations struct{ Invitations []shareInvitationView }
	f.request(author.client, "GET", "/api/share-invitations", 200, nil, &invitations)
	if len(invitations.Invitations) != 0 {
		t.Fatal("expired invitation still visible")
	}
	f.request(owner.client, "PUT", path, 200, map[string]any{"id": r.Share.ID, "replaceExpired": true, "expiresInDays": 1, "descendants": true}, &r)
	f.request(browser(t), "GET", publicChapterPath(r.Share.Token, chapter.ID), 404, nil, nil)
}

func TestShareExpiryAtExactSecond(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "clock")
	record := testShare(f, f.admin, page, false, false)
	conn, err := f.app.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	synctest.Test(t, func(t *testing.T) {
		// Begin and finish the transaction under the same clock. database/sql
		// starts a cancellation watcher which must stay inside this test.
		tx, err := conn.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		until := time.Now().Unix() + 1
		if _, err := tx.Exec("UPDATE external_shares SET expires_at=? WHERE id=?", until, record.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second - time.Nanosecond)
		if _, err := readShareScope(tx, record.Token, ""); err != nil {
			t.Fatal("link denied before deadline")
		}
		time.Sleep(time.Nanosecond)
		if _, err := readShareScope(tx, record.Token, ""); err != sql.ErrNoRows || shareDeadlinePassed(0) {
			t.Fatal("deadline must be exclusive and zero permanent")
		}
	})
}

func TestShareExpiryEndsPendingMailAndPublicationAlerts(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	writer := addPermissionAccount(f, "author", space.ID)
	root := shareTestPage(f, owner.client, space.ID, 0, "book")
	child := shareTestPage(f, writer.client, space.ID, root.ID, "appendix")
	var result expiryResult
	f.request(owner.client, "PUT", root.api()+"/share", 200, map[string]any{"descendants": true, "pages": []int64{child.ID}, "expiresInDays": 7}, &result)
	f.request(f.admin, "PUT", child.api()+"/share", 200, map[string]any{"expiresInDays": 7}, nil)
	relevant := func(alert notification) bool {
		tx, err := f.app.readers.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return mailStillRelevant(tx, User{ID: writer.id}, alert)
	}
	req := httptest.NewRequest("GET", "/api/public/"+result.Share.Token, nil)
	req.SetPathValue("token", result.Share.Token)
	projection, _, err := f.app.readPublicContent(req)
	if err != nil {
		t.Fatal(err)
	}
	var mails []notification
	for _, kind := range []string{"shareInvite", "pageShared"} {
		items := shareActivity(f, writer.client, kind)
		if len(items) != 1 || !relevant(items[0]) {
			t.Fatalf("expected an active %s alert", kind)
		}
		mails = append(mails, items[0])
	}
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	for _, mail := range mails {
		if relevant(mail) || len(shareActivity(f, writer.client, mail.Kind)) != 0 {
			t.Fatalf("expired %s still visible", mail.Kind)
		}
	}
	if err := projection.recheckOutput(req); err != sql.ErrNoRows {
		t.Fatalf("stale deadline during transfer: %v", err)
	}
}
