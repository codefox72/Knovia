package knovia

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sampleSharePassword = "访客 secret 01"

type passwordShare struct {
	ID, ExpiresAt, AccessGeneration int64
	PasswordProtected               bool
	Token                           string
}

type passwordResult struct {
	Share passwordShare
}

func passwordRequest(f *fixture, client *http.Client, method, path string, body any, want int, out any, headers ...http.Header) *httptest.ResponseRecorder {
	f.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest(method, "https://knovia.test"+f.app.basePath+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	ip, _ := f.clientIPs.LoadOrStore(client, fmt.Sprintf("[2001:db8::%x]:8080", f.nextIP.Add(1)))
	req.RemoteAddr = ip.(string)
	for _, h := range headers {
		for k, v := range h {
			req.Header[k] = v
		}
	}
	for _, c := range client.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.app.ServeHTTP(rec, req)
	client.Jar.SetCookies(req.URL, rec.Result().Cookies())
	if rec.Code != want {
		f.t.Fatalf("%s %s returned %d, expected %d", method, path, rec.Code, want)
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		f.t.Fatal("share response is cacheable")
	}
	if strings.Contains(rec.Body.String(), sampleSharePassword) || strings.Contains(rec.Body.String(), "$2a$") {
		f.t.Fatal("secret leaked in response")
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			f.t.Fatal(err)
		}
	}
	return rec
}

func passwordLink(f *fixture, client *http.Client, p Page, options map[string]any) passwordShare {
	f.t.Helper()
	var result passwordResult
	passwordRequest(f, client, "PUT", p.api()+"/share", options, 200, &result)
	return result.Share
}

func TestSharePasswordEntryFilesAndTLS(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "private root")
	child := f.page(1, root.ID, "private chapter")
	var file map[string]string
	f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "restricted.pdf", []byte("restricted data")), &file)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: `<a href="` + file["url"] + `">download</a>`}, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenWithOptions(filepath.Join(f.dir, "knovia.db"), fstest.MapFS{"index.html": {Data: []byte(`<html><base href="/"><body></body></html>`)}}, Options{BasePath: "/docs"})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	options := map[string]any{"descendants": true, "action": "add", "pages": []int64{child.ID}, "passwordAction": "set", "password": sampleSharePassword}
	record := passwordLink(f, f.admin, root, options)
	token := record.Token
	guest := browser(t)
	path := "/api/public/" + token
	chapter := publicChapterPath(token, child.ID)
	data := map[string]any{"password": sampleSharePassword}
	check := func(client *http.Client, unlocked bool) {
		t.Helper()
		for _, url := range []string{"/share/" + token, fmt.Sprintf("/share/%s/%d", token, child.ID), path, chapter, chapter + file["url"], chapter + file["url"] + "?preview=1", chapter + file["url"] + "?thumbnail=1", chapter + file["url"] + "?download=1"} {
			want := 401
			html := strings.HasPrefix(url, "/share/")
			headers := http.Header{}
			if html || unlocked {
				want = 200
			}
			if strings.HasSuffix(url, "download=1") {
				headers.Set("Range", "bytes=0-3")
				if unlocked {
					want = 206
				}
			}
			rec := passwordRequest(f, client, "GET", url, nil, want, nil, headers)
			if html && (strings.Contains(rec.Body.String(), "data-share-locked") == unlocked || !strings.Contains(rec.Body.String(), `<base href="/docs/">`)) {
				t.Fatal("HTML did not select the right titleless prompt or subpath")
			}
			if !unlocked && (strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), "restricted") || strings.Contains(rec.Body.String(), "管理员") || rec.Header().Get("Content-Disposition") != "") {
				t.Fatal("locked response disclosed content")
			}
			if unlocked && want == 206 && rec.Body.String() != "rest" {
				t.Fatal("incorrect range")
			}
		}
	}
	check(guest, false)
	check(f.admin, false)
	f.request(guest, "POST", path+"/unlock", 403, data, nil, http.Header{"X-Forwarded-Proto": {"https"}})
	passwordRequest(f, guest, "POST", path+"/unlock", map[string]any{"password": "bad"}, 401, nil)
	check(guest, false)
	rec := passwordRequest(f, guest, "POST", path+"/unlock", data, 200, nil)
	paths := map[string]bool{"/docs/share/" + token: true, "/docs/api/public/" + token: true}
	for _, cookie := range rec.Result().Cookies() {
		if !paths[cookie.Path] || cookie.Domain != "" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Name == sessionCookieName || cookie.MaxAge <= 0 || cookie.MaxAge > 8*3600 {
			t.Fatal("invalid visitor cookie")
		}
		delete(paths, cookie.Path)
	}
	if len(paths) != 0 {
		t.Fatal("missing scoped cookies")
	}
	check(guest, true)
	check(browser(t), false)
	passwordRequest(f, guest, "GET", root.api(), nil, 401, nil)
	other := passwordLink(f, f.admin, child, map[string]any{"passwordAction": "set", "password": sampleSharePassword})
	cookie := http.Header{"Cookie": {rec.Result().Cookies()[0].String()}}
	passwordRequest(f, guest, "GET", "/api/public/"+other.Token, nil, 401, nil, cookie)
	f.request(browser(t), "GET", path, 401, nil, nil, cookie)
	if _, err := app.db.Exec("UPDATE external_shares SET expires_at=unixepoch() WHERE id=?", record.ID); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"/share/" + token, path, chapter, chapter + file["url"]} {
		passwordRequest(f, guest, "GET", url, nil, 404, nil)
	}
}

func TestSharePasswordGenerationAndSecrets(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "private root")
	path := p.api() + "/share"
	initial := passwordLink(f, f.admin, p, map[string]any{"passwordAction": "set", "password": sampleSharePassword, "descendants": true})
	if !initial.PasswordProtected || initial.AccessGeneration < 1 {
		t.Fatal("share was not password protected")
	}
	var hash []byte
	if err := f.app.db.QueryRow("SELECT password_hash FROM external_shares WHERE id=?", initial.ID).Scan(&hash); err != nil || bcrypt.CompareHashAndPassword(hash, []byte(sampleSharePassword)) != nil {
		t.Fatal("not stored as bcrypt")
	}
	api := "/api/public/" + initial.Token
	guest := browser(t)
	unlock := func(password string, status int) {
		t.Helper()
		passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": password}, status, nil)
	}
	unlock(sampleSharePassword, 200)
	passwordLink(f, f.admin, p, map[string]any{"descendants": true})
	passwordRequest(f, guest, "GET", api, nil, 200, nil)
	narrowed := passwordLink(f, f.admin, p, map[string]any{"descendants": false})
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	unlock(sampleSharePassword, 200)
	req := httptest.NewRequest("GET", "https://knovia.test"+api, nil)
	req.SetPathValue("token", initial.Token)
	for _, c := range guest.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	projection, _, err := f.app.readPublicContent(req)
	if err != nil {
		t.Fatal(err)
	}
	changed := passwordLink(f, f.admin, p, map[string]any{"id": initial.ID, "expectedAccessGeneration": narrowed.AccessGeneration, "passwordAction": "change", "password": "another password"})
	if err := projection.recheckOutput(req); err != sql.ErrNoRows {
		t.Fatal("served an outdated projection")
	}
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	unlock(sampleSharePassword, 401)
	unlock("another password", 200)
	remove := map[string]any{"id": initial.ID, "expectedAccessGeneration": narrowed.AccessGeneration, "passwordAction": "remove", "confirmPasswordRemoval": true}
	passwordRequest(f, f.admin, "PUT", path, remove, 409, nil)
	remove["expectedAccessGeneration"] = changed.AccessGeneration
	remove["confirmPasswordRemoval"] = false
	passwordRequest(f, f.admin, "PUT", path, remove, 400, nil)
	remove["confirmPasswordRemoval"] = true
	removed := passwordLink(f, f.admin, p, remove)
	if removed.PasswordProtected {
		t.Fatal("password was not removed")
	}
	passwordRequest(f, browser(t), "GET", api, nil, 200, nil)
	passwordLink(f, f.admin, p, map[string]any{"id": initial.ID, "expectedAccessGeneration": removed.AccessGeneration, "passwordAction": "set", "password": "another password"})
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE object_type='share' AND (instr(fields,?) OR instr(fields,?) OR instr(fields,?))", sampleSharePassword, string(hash), initial.Token).Scan(&n); err != nil || n != 0 {
		t.Fatal("sensitive audit data")
	}
}

func TestSharePasswordValidationAndConsent(t *testing.T) {
	f := setupFixture(t)
	group := permissionScenarioSpace(f, "edit")
	owner := addPermissionAccount(f, "owner", group.ID)
	author := addPermissionAccount(f, "author", group.ID)
	p := shareTestPage(f, owner.client, group.ID, 0, "book")
	child := shareTestPage(f, author.client, group.ID, p.ID, "article")
	path := p.api() + "/share"
	for _, options := range []map[string]any{
		{"passwordAction": "set", "password": "short"}, {"passwordAction": "set", "password": strings.Repeat("密", 25)},
		{"password": sampleSharePassword}, {"passwordAction": "keep", "password": sampleSharePassword}, {"passwordAction": "replace"},
	} {
		passwordRequest(f, owner.client, "PUT", path, options, 400, nil)
	}
	deadline := time.Now().Unix() + 1800
	set := map[string]any{"passwordAction": "set", "password": sampleSharePassword, "descendants": true, "pages": []int64{child.ID}, "expiresAt": deadline}
	f.request(owner.client, "PUT", path, 403, set, nil)
	record := passwordLink(f, owner.client, p, set)
	invite := fmt.Sprintf("/api/shares/%d/invitation", record.ID)
	var view shareInvitationView
	f.request(author.client, "GET", invite, 200, nil, &view)
	decide := func(state string) {
		f.request(author.client, "PATCH", invite, 200, map[string]any{"invitationId": view.InvitationID, "decisions": []shareDecision{{child.ID, state}}}, nil)
	}
	guest := browser(t)
	api := "/api/public/" + record.Token
	unlock := func() {
		t.Helper()
		rec := passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
		for _, c := range rec.Result().Cookies() {
			if c.MaxAge > 1800 || c.Expires.Unix() != deadline {
				t.Fatal("session exceeds link deadline")
			}
		}
	}
	unlock()
	chapter := publicChapterPath(record.Token, child.ID)
	passwordRequest(f, guest, "GET", chapter, nil, 404, nil)
	decide("approved")
	passwordRequest(f, guest, "GET", chapter, nil, 200, nil)
	passwordRequest(f, owner.client, "PUT", path, map[string]any{"id": record.ID, "passwordAction": "remove", "expectedAccessGeneration": record.AccessGeneration, "confirmPasswordRemoval": true}, 409, nil)
	passwordLink(f, owner.client, p, map[string]any{"id": record.ID, "passwordAction": "keep", "expectedAccessGeneration": record.AccessGeneration, "expectedExpiresAt": deadline, "expiresAt": deadline - 60})
	passwordRequest(f, guest, "GET", api, nil, 401, nil)
	deadline -= 60
	unlock()
	decide("withdrawn")
	passwordRequest(f, guest, "GET", chapter, nil, 401, nil)
	if _, err := f.app.db.Exec("UPDATE external_shares SET expires_at=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	replacement := passwordLink(f, owner.client, p, map[string]any{"id": record.ID, "replaceExpired": true, "expiresInDays": 1})
	if !replacement.PasswordProtected || record.Token == replacement.Token {
		t.Fatal("legacy reissue lost password or reused token")
	}
	passwordRequest(f, guest, "GET", api, nil, 404, nil)
	passwordRequest(f, guest, "GET", "/api/public/"+replacement.Token, nil, 401, nil)
	passwordRequest(f, guest, "POST", "/api/public/"+replacement.Token+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	passwordRequest(f, guest, "GET", publicChapterPath(replacement.Token, child.ID), nil, 404, nil)
}

func TestSharePasswordThrottlesLinkAndSource(t *testing.T) {
	f := setupFixture(t)
	makeRoute := func() string {
		share := passwordLink(f, f.admin, f.page(1, 0, "link"), map[string]any{"passwordAction": "set", "password": sampleSharePassword})
		return "/api/public/" + share.Token + "/unlock"
	}
	try := func(guest *http.Client, path string, want int) {
		t.Helper()
		rec := passwordRequest(f, guest, "POST", path, map[string]any{"password": "wrong"}, want, nil)
		if len(rec.Result().Cookies()) != 0 || want == 429 && rec.Header().Get("Retry-After") == "" {
			t.Fatal("missing cooldown or leaked guest session")
		}
	}
	route := makeRoute()
	for range 5 {
		try(browser(t), route, 401)
	}
	try(browser(t), route, 429)
	guest := browser(t)
	for range 5 {
		try(guest, makeRoute(), 401)
	}
	try(guest, makeRoute(), 429)
}

func TestSharePasswordChapterRemoval(t *testing.T) {
	for _, change := range []map[string]any{{"parent": 0}, {"deleted": true}} {
		f := setupFixture(t)
		root := f.page(1, 0, "root")
		child := f.page(1, root.ID, "chapter")
		share := passwordLink(f, f.admin, root, map[string]any{"descendants": true, "pages": []int64{child.ID}, "action": "add", "passwordAction": "set", "password": sampleSharePassword})
		guest := browser(t)
		api := "/api/public/" + share.Token
		passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
		passwordRequest(f, guest, "GET", publicChapterPath(share.Token, child.ID), nil, 200, nil)
		f.request(f.admin, "PATCH", child.api(), 200, change, nil)
		passwordRequest(f, guest, "GET", api, nil, 401, nil)
	}
}

func TestSharePasswordRestoreKeepsProtectionWithoutVisitors(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "private")
	record := passwordLink(f, f.admin, p, map[string]any{"passwordAction": "set", "password": sampleSharePassword})
	guest := browser(t)
	api := "/api/public/" + record.Token
	rec := passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	old := rec.Result().Cookies()[0]
	archive := filepath.Join(t.TempDir(), "archive.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "copy")
	if _, err := RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.dir = filepath.Join(target, "data")
	f.start()
	if _, err := f.app.db.Exec("UPDATE space_profiles SET sharing=1 WHERE space_id=1"); err != nil {
		t.Fatal(err)
	}
	var token string
	if err := f.app.db.QueryRow("SELECT token FROM external_shares WHERE id=?", record.ID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	passwordRequest(f, guest, "GET", api, nil, 404, nil)
	api = "/api/public/" + token
	passwordRequest(f, guest, "GET", api, nil, 401, nil, http.Header{"Cookie": {old.Name + "=" + old.Value}})
	passwordRequest(f, guest, "POST", api+"/unlock", map[string]any{"password": sampleSharePassword}, 200, nil)
	passwordRequest(f, guest, "GET", api, nil, 200, nil)
}
