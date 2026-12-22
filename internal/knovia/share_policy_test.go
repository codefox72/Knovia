package knovia

import (
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type policyView struct {
	Revision, MaxDays int64
	RequirePassword   bool
}

type policyImpact struct {
	Preview                    string
	Expires, Deadline          int64
	Shorten, Revoke, Unchanged int
}

func policyEndpoint(space int64) string { return fmt.Sprintf("/api/spaces/%d/share-policy", space) }

func policyChange(user, revision, days int64, password, existing bool) map[string]any {
	return map[string]any{"userId": user, "revision": revision, "maxDays": days, "requirePassword": password, "applyExisting": existing}
}

func policyConfirmation(f *fixture, user *http.Client, space int64, change map[string]any) (map[string]any, policyImpact) {
	f.t.Helper()
	var out policyImpact
	raw := string(f.request(user, "POST", policyEndpoint(space)+"/preview", 200, change, &out))
	if out.Preview == "" || out.Expires <= time.Now().Unix() || strings.Contains(raw, "private") || strings.Contains(raw, "s_") || strings.Contains(raw, sampleSharePassword) || strings.Contains(raw, "$2a$") {
		f.t.Fatal("missing or sensitive preview")
	}
	confirmation := maps.Clone(change)
	confirmation["expires"], confirmation["preview"] = out.Expires, out.Preview
	return confirmation, out
}

func TestSharePolicyDefaultsAndUpgrade(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "private")
	link := testShare(f, f.admin, p, false, false)
	check := func(want policyView) {
		t.Helper()
		var settings struct {
			Spaces []struct{ SharePolicy *policyView }
		}
		f.request(f.admin, "GET", settingsURL(1), 200, nil, &settings)
		if got := settings.Spaces[0].SharePolicy; got == nil || *got != want {
			t.Fatalf("settings policy = %+v", got)
		}
		var result struct {
			SharePolicy *policyView
			Share       passwordShare
		}
		f.request(f.admin, "GET", p.api()+"/share", 200, nil, &result)
		if result.SharePolicy == nil || *result.SharePolicy != want || result.Share.ExpiresAt != 0 || result.Share.Token != link.Token || result.Share.PasswordProtected {
			t.Fatalf("creator policy = %+v or old link changed", result.SharePolicy)
		}
		f.request(browser(t), "GET", "/api/public/"+link.Token, 200, nil, nil)
	}
	check(policyView{})
	// Reopen a pre-policy database, then repeat the upgrade with a saved rule.
	if _, err := f.app.db.Exec("DROP TABLE space_share_policies"); err != nil {
		t.Fatal(err)
	}
	restart := func() {
		if err := f.app.Close(); err != nil {
			t.Fatal(err)
		}
		f.start()
	}
	restart()
	check(policyView{})
	change, out := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 3, true, false))
	if out.Unchanged != 1 || out.Revoke != 0 || out.Shorten != 0 {
		t.Fatalf("unexpected retroactive impact %+v", out)
	}
	f.request(f.admin, "POST", policyEndpoint(1), 200, change, nil)
	restart()
	check(policyView{1, 3, true})
	f.request(f.admin, "POST", policyEndpoint(1), 409, change, nil)
	profile := map[string]any{"action": "profile", "sharing": true, "visibility": "private", "introduction": "independent"}
	var impact struct{ Preview string }
	f.request(f.admin, "POST", settingsURL(1)+"/preview", 200, profile, &impact)
	profile["preview"] = impact.Preview
	f.request(f.admin, "POST", settingsURL(1), 200, profile, nil)
	check(policyView{1, 3, true})
}

func TestSharePolicyManagerAndPreviewScope(t *testing.T) {
	f := setupFixture(t)
	manager := addPermissionAccount(f, "manager", 0)
	var space Space
	f.request(manager.client, "POST", "/api/spaces", 201, Space{Name: "own", Sharing: true, DefaultRole: "edit"}, &space)
	author := addPermissionAccount(f, "author", space.ID)
	path := policyEndpoint(space.ID)
	change := policyChange(manager.id, 0, 7, false, true)
	f.request(author.client, "POST", path+"/preview", 404, policyChange(author.id, 0, 7, false, true), nil)
	f.request(manager.client, "POST", policyEndpoint(1)+"/preview", 404, change, nil)
	f.request(manager.client, "POST", path, 409, change, nil)
	for _, value := range []any{nil, -1, 3651, 1.5, "7"} {
		invalid := maps.Clone(change)
		invalid["maxDays"] = value
		f.request(manager.client, "POST", path+"/preview", 400, invalid, nil)
	}
	for _, field := range []string{"maxDays", "requirePassword", "revision", "applyExisting"} {
		invalid := maps.Clone(change)
		delete(invalid, field)
		f.request(manager.client, "POST", path+"/preview", 400, invalid, nil)
	}
	root := shareTestPage(f, author.client, space.ID, 0, "private")
	old := testShare(f, author.client, root, true, false)
	commit, preview := policyConfirmation(f, manager.client, space.ID, change)
	if preview.Shorten != 1 {
		t.Fatal("missing permanent link")
	}
	for key, val := range map[string]any{"maxDays": 1, "requirePassword": true, "applyExisting": false, "expires": preview.Expires - 1, "revision": 1, "preview": "other"} {
		altered := maps.Clone(commit)
		altered[key] = val
		f.request(manager.client, "POST", path, 409, altered, nil)
	}
	f.request(author.client, "POST", path, 404, commit, nil)
	f.request(manager.client, "POST", path, 404, commit, nil, http.Header{"X-Knovia-Workspace": {"knovia.2.stale"}})
	// A new chapter of the same author changes public scope without touching the link.
	child := shareTestPage(f, author.client, space.ID, root.ID, "private chapter")
	f.request(manager.client, "POST", path, 409, commit, nil)
	commit, _ = policyConfirmation(f, manager.client, space.ID, change)
	f.request(author.client, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: "<p>new formal version</p>"}, nil)
	f.request(manager.client, "POST", path, 409, commit, nil)
	commit, _ = policyConfirmation(f, manager.client, space.ID, change)
	f.request(author.client, "PUT", root.api()+"/share", 200, map[string]any{"descendants": false}, nil)
	f.request(manager.client, "POST", path, 409, commit, nil)
	commit, _ = policyConfirmation(f, manager.client, space.ID, change)
	f.request(author.client, "DELETE", fmt.Sprintf("/api/spaces/%d/shares/%d", space.ID, old.ID), 200, nil, nil)
	testShare(f, author.client, root, false, false)
	f.request(manager.client, "POST", path, 409, commit, nil)
	commit, _ = policyConfirmation(f, manager.client, space.ID, change)
	f.request(manager.client, "POST", path, 200, commit, nil)
	commit, _ = policyConfirmation(f, manager.client, space.ID, policyChange(manager.id, 1, 0, false, false))
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE user_id=? AND space_id=?", manager.id, space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(manager.client, "POST", path, 404, commit, nil)
}

func TestSharePolicyCreatorEnforcesExistingAndLegacyWrites(t *testing.T) {
	f := setupFixture(t)
	creator := f.addAccountTestMember()
	f.allowDefaultPages(creator, "edit")
	root := shareTestPage(f, f.member, 1, 0, "private")
	initial := testShare(f, f.member, root, true, false)
	p := shareTestPage(f, f.member, 1, 0, "new")
	path := p.api() + "/share"
	apply, _ := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 7, false, false))
	f.request(f.admin, "POST", policyEndpoint(1), 200, apply, nil)
	f.request(f.member, "PATCH", p.api(), 400, map[string]bool{"public": true}, nil)
	f.request(f.member, "PATCH", root.api(), 400, map[string]bool{"descendants": false}, nil)
	f.request(f.member, "POST", fmt.Sprintf("/api/shares/%d/candidates", initial.ID), 400, map[string]any{"action": "invite"}, nil)
	f.request(f.member, "PUT", root.api()+"/share", 400, map[string]bool{"descendants": false}, nil)
	f.request(browser(t), "GET", "/api/public/"+initial.Token, 200, nil, nil)
	f.request(f.member, "PATCH", root.api(), 200, map[string]bool{"public": false}, nil)
	for _, bad := range []map[string]any{{}, {"expiresAt": 0}, {"expiresInDays": 30}, {"expiresAt": time.Now().Unix() + 8*86400}} {
		f.request(f.member, "PUT", path, 400, bad, nil)
	}
	record := passwordLink(f, f.member, p, map[string]any{"expiresInDays": 1})
	extend := map[string]any{"id": record.ID, "expectedExpiresAt": record.ExpiresAt, "expiresInDays": 30}
	f.request(f.member, "PUT", path, 400, extend, nil)
	extend["expiresInDays"] = 7
	updated := passwordLink(f, f.member, p, extend)
	if updated.ExpiresAt <= record.ExpiresAt || updated.Token != record.Token {
		t.Fatal("compliant extension failed")
	}
	apply, _ = policyConfirmation(f, f.admin, 1, policyChange(1, 1, 7, true, false))
	f.request(f.admin, "POST", policyEndpoint(1), 200, apply, nil)
	f.request(f.member, "PUT", path, 400, map[string]any{}, nil)
	f.request(f.member, "PUT", root.api()+"/share", 400, map[string]any{"expiresInDays": 1}, nil)
	f.request(f.member, "PUT", root.api()+"/share", 409, map[string]any{"expectedPolicyRevision": 1, "expiresInDays": 1}, nil)
	set := map[string]any{"id": record.ID, "password": sampleSharePassword, "passwordAction": "set", "expectedAccessGeneration": 0}
	f.request(f.member, "PUT", path, 403, set, nil)
	protected := passwordLink(f, f.member, p, set)
	if !protected.PasswordProtected || protected.ExpiresAt != updated.ExpiresAt {
		t.Fatal("deadline lost on password change")
	}
	passwordRequest(f, f.member, "PUT", path, map[string]any{"id": record.ID, "expectedAccessGeneration": protected.AccessGeneration, "passwordAction": "remove", "confirmPasswordRemoval": true}, 400, nil)
	passwordRequest(f, browser(t), "GET", "/api/public/"+record.Token, nil, 401, nil)
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch() WHERE id=?", record.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "PUT", path, 400, map[string]any{"id": record.ID, "replaceExpired": true, "expiresInDays": 30}, nil)
	newLink := passwordLink(f, f.member, p, map[string]any{"id": record.ID, "replaceExpired": true, "expiresInDays": 7})
	if newLink.ID == record.ID || !newLink.PasswordProtected {
		t.Fatal("replacement lost the password")
	}
	setPermissionRows(f, p, "view")
	f.request(f.member, "PUT", path, 403, map[string]any{}, nil)
	f.request(browser(t), "GET", "/api/public/"+newLink.Token, 404, nil, nil)
}

func TestSharePolicyRetiresOnlyAffectedLinksAndVisitorSessions(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	author := addPermissionAccount(f, "author", space.ID)
	root := shareTestPage(f, owner.client, space.ID, 0, "private root")
	child := shareTestPage(f, author.client, space.ID, root.ID, "private chapter")
	var file map[string]string
	f.request(author.client, "POST", child.api()+"/files", 201, uploadBody(t, "private.pdf", []byte("confidential")), &file)
	f.request(author.client, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">download</a>`}, nil)
	options := map[string]any{"expiresInDays": 30, "passwordAction": "set", "password": sampleSharePassword, "descendants": true, "action": "invite", "pages": []int64{child.ID}}
	book := passwordLink(f, owner.client, root, options)
	change := policyChange(1, 0, 7, true, true)
	path := policyEndpoint(space.ID)
	invite := fmt.Sprintf("/api/shares/%d/invitation", book.ID)
	var request struct{ InvitationID, ExpiresAt int64 }
	f.request(author.client, "GET", invite, 200, nil, &request)
	commit, count := policyConfirmation(f, f.admin, space.ID, change)
	if count.Shorten != 1 {
		t.Fatal("missing pending invitation")
	}
	f.request(author.client, "PATCH", invite, 200, map[string]any{"invitationId": request.InvitationID, "decisions": []shareDecision{{child.ID, "approved"}}}, nil)
	f.request(f.admin, "POST", path, 409, commit, nil)
	single := passwordLink(f, author.client, child, map[string]any{"expiresInDays": 1, "passwordAction": "set", "password": sampleSharePassword})
	unprotected := testShare(f, author.client, root, true, false)
	other := testShare(f, f.admin, f.page(1, 0, "other"), false, false)
	expired := testShare(f, f.admin, f.page(space.ID, 0, "expired"), false, false)
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch() WHERE id=?", expired.ID); err != nil {
		t.Fatal(err)
	}
	guest := browser(t)
	unlock := func(link passwordShare) {
		passwordRequest(f, guest, "POST", "/api/public/"+link.Token+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	}
	unlock(single)
	unlock(book)
	chapter := publicChapterPath(book.Token, child.ID)
	check := func(want int) {
		t.Helper()
		for _, url := range []string{"/api/public/" + book.Token, chapter, chapter + file["url"] + "?preview=1", chapter + file["url"] + "?download=1"} {
			passwordRequest(f, guest, "GET", url, nil, want, nil)
		}
	}
	check(200)
	commit, count = policyConfirmation(f, f.admin, space.ID, change)
	if count.Revoke != 1 || count.Shorten != 1 || count.Unchanged != 1 || count.Deadline != count.Expires-300+7*86400 {
		t.Fatalf("wrong impact %+v", count)
	}
	f.request(f.admin, "POST", path, 400, commit, nil)
	f.request(browser(t), "GET", "/api/public/"+unprotected.Token, 200, nil, nil)
	check(200)
	commit["confirmRevocation"] = true
	// Failing the final space audit must also roll back link writes and notices.
	if _, err := f.app.db.Exec(`CREATE TRIGGER fail_policy_audit BEFORE INSERT ON audit_events
 WHEN NEW.action='space.sharePolicy.update' BEGIN SELECT RAISE(ABORT,'offline'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 500, commit, nil)
	check(200)
	f.request(browser(t), "GET", "/api/public/"+unprotected.Token, 200, nil, nil)
	if len(shareActivity(f, author.client, "shareRevoked")) != 0 {
		t.Fatal("rolled-back revocation notified creator")
	}
	if _, err := f.app.db.Exec("DROP TRIGGER fail_policy_audit"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", path, 200, commit, nil)
	check(401)
	passwordRequest(f, guest, "GET", "/api/public/"+single.Token, nil, 200, nil)
	f.request(browser(t), "GET", "/api/public/"+unprotected.Token, 404, nil, nil)
	f.request(browser(t), "GET", "/api/public/"+other.Token, 200, nil, nil)
	if alerts := shareActivity(f, author.client, "shareRevoked"); len(alerts) != 1 || alerts[0].Request != unprotected.ID || strings.Contains(alerts[0].Detail, unprotected.Token) {
		t.Fatal("missing revocation notice or sensitive content")
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM external_shares WHERE id=?", expired.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal("expired link lost")
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE space_id=? AND actor_id=1 AND action IN ('space.sharePolicy.update','share.expiry','share.revoke') AND instr(fields,?)=0 AND instr(fields,?)=0 AND instr(fields,?)=0 AND instr(fields,'$2a$')=0", space.ID, book.Token, unprotected.Token, sampleSharePassword).Scan(&n); err != nil || n != 3 {
		t.Fatalf("audit count=%d %v", n, err)
	}
	if err := f.app.db.QueryRow("SELECT count(DISTINCT request_id) FROM audit_events WHERE space_id=? AND actor_id=1 AND action IN ('space.sharePolicy.update','share.expiry','share.revoke')", space.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("expected one policy request, got %d %v", n, err)
	}
	var due int64
	if err := f.app.db.QueryRow("SELECT due FROM share_reminders WHERE share_id=?", book.ID).Scan(&due); err != nil || due != count.Deadline-86400 {
		t.Fatalf("reminder %d %v", due, err)
	}
	unlock(book)
	check(200)
	f.request(author.client, "GET", invite, 200, nil, &request)
	if request.ExpiresAt != count.Deadline {
		t.Fatal("chapter author saw outdated deadline")
	}
	relax, next := policyConfirmation(f, f.admin, space.ID, policyChange(1, 1, 0, false, true))
	if next.Shorten != 0 || next.Revoke != 0 || next.Unchanged != 2 {
		t.Fatalf("relaxation modified live links %+v", next)
	}
	f.request(f.admin, "POST", path, 200, relax, nil)
	check(200)
	f.request(browser(t), "GET", "/api/public/"+unprotected.Token, 404, nil, nil)
	var result passwordResult
	f.request(owner.client, "GET", root.api()+"/share", 200, nil, &result)
	if result.Share.ExpiresAt != count.Deadline || result.Share.AccessGeneration != book.AccessGeneration+1 || result.Share.Token != book.Token {
		t.Fatal("relaxation undid tightened terms")
	}
	f.request(owner.client, "PUT", root.api()+"/share", 409, map[string]any{"id": book.ID, "expectedExpiresAt": count.Deadline, "expiresAt": 0}, nil)
}

func TestSharePolicyOneDayReductionAlertsOnlyOtherCreators(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", space.ID)
	page := shareTestPage(f, owner.client, space.ID, 0, "private")
	record := passwordLink(f, owner.client, page, map[string]any{"expiresInDays": 30})
	testShare(f, f.admin, page, false, false)
	f.configureQueuedMail()
	f.request(owner.client, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"emailShareExpiry": true}, nil)
	commit, out := policyConfirmation(f, f.admin, space.ID, policyChange(1, 0, 1, false, true))
	if out.Shorten != 2 {
		t.Fatal("missed an independent link to the same root")
	}
	f.request(f.admin, "POST", policyEndpoint(space.ID), 200, commit, nil)
	commit, _ = policyConfirmation(f, f.admin, space.ID, policyChange(1, 1, 1, false, true))
	f.request(f.admin, "POST", policyEndpoint(space.ID), 200, commit, nil)
	if len(shareActivity(f, f.admin, "shareExpiry")) != 0 {
		t.Fatal("manager received an unnecessary self-notification")
	}
	alerts := shareActivity(f, owner.client, "shareExpiry")
	if len(alerts) != 1 || alerts[0].Page != page.ID || alerts[0].To != out.Deadline || alerts[0].Request != record.ID {
		t.Fatal("other creator did not receive the current deadline")
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE user_id=? AND kind='shareExpiry' AND alert_id=?", owner.id, alerts[0].ID).Scan(&n); err != nil || n != 1 {
		t.Fatal("missing opt-in mail", n, err)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM share_reminders WHERE share_id=?", record.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("duplicate reminder scheduled", n, err)
	}
}

func TestSharePolicyRestoreKeepsLimitsButRejectsOldPreviews(t *testing.T) {
	f := setupFixture(t)
	path := policyEndpoint(1)
	commit, _ := policyConfirmation(f, f.admin, 1, policyChange(1, 0, 7, true, false))
	f.request(f.admin, "POST", path, 200, commit, nil)
	change := policyChange(1, 1, 1, true, true)
	old, _ := policyConfirmation(f, f.admin, 1, change)
	archive := filepath.Join(t.TempDir(), "snapshot.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.dir = filepath.Join(target, "data")
	f.start()
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	var session struct{ WorkspaceGeneration string }
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	header := http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}}
	f.request(f.admin, "POST", path, 404, old, nil)
	f.request(f.admin, "POST", path, 409, old, nil, header)
	var settings struct {
		Spaces []struct {
			SharePolicy policyView
			Sharing     int
		}
	}
	f.request(f.admin, "GET", settingsURL(1), 200, nil, &settings, header)
	if settings.Spaces[0].SharePolicy != (policyView{1, 7, true}) || settings.Spaces[0].Sharing != 0 {
		t.Fatal("lost policy or enabled sharing during restore")
	}
	var fresh policyImpact
	f.request(f.admin, "POST", path+"/preview", 200, change, &fresh, header)
	change["preview"], change["expires"] = fresh.Preview, fresh.Expires
	f.request(f.admin, "POST", path, 200, change, nil, header)
}

func TestSharePolicyReviewerKeepsOnlyPublishedVersionInPublicScope(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	reviewer := addPermissionAccount(f, "reviewer", space.ID)
	p := f.page(space.ID, 0, "published")
	link := testShare(f, f.admin, p, false, false)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": reviewer.id}, nil)
	var state pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &state)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	path := policyEndpoint(space.ID)
	f.request(reviewer.client, "POST", path+"/preview", 404, policyChange(reviewer.id, 0, 7, false, true), nil)
	commit, out := policyConfirmation(f, f.admin, space.ID, policyChange(1, 0, 7, false, true))
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": state.Draft.ID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "draft-title", "html": "<p>draft-body</p>"}, nil)
	f.request(f.admin, "POST", path, 200, commit, nil)
	if out.Shorten != 1 {
		t.Fatal("manager's formal link was not shortened")
	}
	raw := string(f.request(browser(t), "GET", "/api/public/"+link.Token, 200, nil, nil))
	if !strings.Contains(raw, "published") || strings.Contains(raw, "draft-") {
		t.Fatal("sharing included a draft")
	}
	f.request(reviewer.client, "PUT", p.api()+"/share", 400, map[string]any{"expiresAt": 0}, nil)
}
