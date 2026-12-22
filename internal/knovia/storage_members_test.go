package knovia

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
)

const localEndpoint = "/api/spaces/1/storage"

func (f *fixture) memberLimit(user, limit int64) map[string]any {
	f.t.Helper()
	var before localReport
	f.request(f.admin, "GET", localEndpoint, 200, nil, &before)
	change := map[string]any{"user": user, "limit": limit, "system": before.System, "revision": before.Revision, "preview": true}
	var impact quotaImpact
	f.request(f.admin, "PUT", localEndpoint, 200, change, &impact)
	if impact.Token == "" {
		f.t.Fatal(impact)
	}
	change["preview"] = false
	change["token"] = impact.Token
	f.request(f.admin, "PUT", localEndpoint, 200, change, nil)
	return change
}

func TestAccountStorageListsCurrentSpacesForSelf(t *testing.T) {
	f := setupFixture(t)
	m := addPermissionAccount(f, "reader", 1)
	second := permissionScenarioSpace(f, "view")
	f.addSpaceMember(second.ID, m.id)
	private := permissionScenarioSpace(f, "view")
	if _, err := f.app.db.Exec(`INSERT INTO storage_objects VALUES
 ('reserved','own',0,1,?1,3),('upload','unrelated',0,1,1,72),('upload','private',0,?2,?1,9);
 INSERT INTO storage_member_defaults VALUES(1,10);
 INSERT INTO storage_member_limits VALUES(?3,?1,0)`, m.id, private.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Used   int64
		Spaces []struct {
			memberUsage
			Space int64
			Name  string
		}
	}
	const path = "/api/account/storage?view=spaces&user=1"
	f.request(m.client, "GET", path, 200, nil, &report)
	if report.Used != 12 || len(report.Spaces) != 2 {
		t.Fatalf("expected personal total and two visible memberships: %+v", report)
	}
	for _, row := range report.Spaces {
		want := memberUsage{Source: "member"}
		if row.Space == 1 {
			want = memberUsage{Used: 3, Reserved: 3, Limit: 10, Source: "space"}
		} else if row.Space != second.ID {
			t.Fatalf("unexpected space %d", row.Space)
		}
		if row.Name == "" || row.memberUsage != want {
			t.Fatalf("unexpected space usage %+v", row)
		}
	}
	f.request(m.client, "POST", "/api/spaces/1/participation", 200, map[string]string{"action": "leave"}, nil)
	f.request(m.client, "GET", path, 200, nil, &report)
	if len(report.Spaces) != 1 || report.Spaces[0].Space != second.ID || report.Used != 12 {
		t.Fatal("leaving a space should hide its details without changing the personal balance")
	}
}

func TestStorageMemberLimits(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "edit")
	p := f.page(1, 0, "Local")
	second := permissionScenarioSpace(f, "edit")
	f.addSpaceMember(second.ID, user)
	other := f.page(second.ID, 0, "Other")
	upload := func(p Page, n, status int) {
		t.Helper()
		f.request(f.member, "POST", p.api()+"/files", status, uploadBody(t, "test.txt", bytes.Repeat([]byte("a"), n)), nil)
	}
	c := f.usage().Settings
	c.Member = 4
	f.saveStorage(map[string]any{"settings": c})
	f.quota("user", user, 10)
	upload(p, 4, 201)
	upload(p, 1, 413)
	upload(other, 2, 201)
	var account struct {
		Used   int64
		Member memberUsage
	}
	f.request(f.member, "GET", "/api/account/storage?space=1", 200, nil, &account)
	if account.Used != 6 || account.Member.Used != 4 || account.Member.Limit != 4 || account.Member.Source != "system" {
		t.Fatal(account)
	}
	for _, view := range []string{"", "?view=details", "?view=members", "?view=usage"} {
		f.request(f.member, "GET", localEndpoint+view, 404, nil, nil)
	}
	f.request(f.member, "PUT", localEndpoint, 404, map[string]any{"user": user, "limit": 0}, nil)
	stale := f.memberLimit(user, 4)
	f.request(f.admin, "PUT", localEndpoint, 409, stale, nil)
	f.memberLimit(0, 8)
	upload(p, 1, 413) // The explicit 4 must survive the default change.
	f.memberLimit(user, -1)
	upload(p, 4, 201)
	f.memberLimit(user, 0)
	upload(p, 1, 413)
	third := permissionScenarioSpace(f, "edit")
	f.addSpaceMember(third.ID, user)
	upload(f.page(third.ID, 0, "New"), 1, 413)
	f.request(f.member, "POST", "/api/spaces/1/participation", 200, map[string]string{"action": "leave"}, nil)
	f.request(f.member, "GET", "/api/account/storage?space=1", 404, nil, nil)
	var list localReport
	data := f.request(f.admin, "GET", localEndpoint+"?view=usage", 200, nil, &list)
	if len(list.Members) != 1 || !list.Members[0].Left || list.Members[0].Used != 8 || list.Shared+8 != list.Used || bytes.Contains(data, []byte("email")) {
		t.Fatal(list)
	}
	f.addSpaceMember(1, user)
	f.request(f.member, "GET", "/api/account/storage?space=1", 200, nil, &account)
	if account.Member.Source != "member" || account.Member.Limit != 0 || account.Member.Used != 8 {
		t.Fatal(account)
	}
	var detail localReport
	f.request(f.admin, "GET", localEndpoint+"?view=details", 200, nil, &detail)
	var total int64
	for k, n := range detail.Details {
		if k != "trash" {
			total += n
		}
	}
	if total != list.Used || detail.Details["uploads"] != 8 {
		t.Fatal(detail)
	}
	f.memberLimit(0, -1)
	f.memberLimit(user, -1)
	f.request(f.member, "GET", "/api/account/storage?space=1", 200, nil, &account)
	if account.Member.Source != "system" || account.Member.Limit != 4 {
		t.Fatal(account)
	}
}

func TestStorageQuotaConcurrentSpaces(t *testing.T) {
	f := setupFixture(t)
	dest := permissionScenarioSpace(f, "edit")
	f.quota("user", 1, 12<<20)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []int64{1, dest.ID} {
		wg.Go(func() {
			results <- f.app.reserveBytes(httptest.NewRequest("POST", "/", nil), fmt.Sprint(id), id, 1, 8<<20, 8<<20, 8<<20)
		})
	}
	wg.Wait()
	close(results)
	var success int
	for err := range results {
		if err == nil {
			success++
		} else if p, ok := err.(problem); !ok || p.code != 413 {
			t.Fatal(err)
		}
	}
	if success != 1 || f.usage().Reserved != 8<<20 {
		t.Fatal(success)
	}
	for _, id := range []int64{1, dest.ID} {
		f.app.releaseReservation(fmt.Sprint(id))
	}
	f.memberLimit(1, 1)
	p := f.page(1, 0, "Manager")
	f.request(f.admin, "POST", p.api()+"/files", 413, uploadBody(t, "test.txt", []byte("ab")), nil)
	if f.usage().Reserved != 0 {
		t.Fatal("reservation leaked")
	}
}

func TestStorageQuotaPreviewAndManagerIsolation(t *testing.T) {
	f := setupFixture(t)
	m := addPermissionAccount(f, "lina", 0)
	f.inviteManager(1, m)
	other := permissionScenarioSpace(f, "edit")
	f.request(m.client, "GET", fmt.Sprintf("/api/spaces/%d/storage?view=members", other.ID), 404, nil, nil)
	f.request(m.client, "GET", "/api/admin/storage", 403, nil, nil)
	var before localReport
	f.request(m.client, "GET", localEndpoint, 200, nil, &before)
	body := map[string]any{"revision": before.Revision, "system": before.System, "limit": 3, "user": m.id}
	f.request(m.client, "PUT", localEndpoint, 409, body, nil)
	body["preview"] = true
	var impact quotaImpact
	f.request(m.client, "PUT", localEndpoint, 200, body, &impact)
	if impact.Over != 0 || impact.Affected != 1 {
		t.Fatal(impact)
	}
	var check localReport
	f.request(m.client, "GET", localEndpoint, 200, nil, &check)
	if check.Revision != before.Revision {
		t.Fatal("preview mutated storage settings")
	}
	p := f.page(1, 0, "New")
	f.request(m.client, "POST", p.api()+"/files", 201, uploadBody(t, "test.txt", []byte("1234")), nil)
	body["preview"], body["token"] = false, impact.Token
	f.request(m.client, "PUT", localEndpoint, 409, body, nil)
	body["preview"] = true
	f.request(m.client, "PUT", localEndpoint, 200, body, &impact)
	if impact.Over != 1 {
		t.Fatal(impact)
	}
	body["preview"], body["token"] = false, impact.Token
	f.request(m.client, "PUT", localEndpoint, 200, body, nil)
	f.request(f.admin, "PUT", localEndpoint, 409, body, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM storage_events WHERE scope='member' AND actor=? AND subject=? AND previous='-1' AND current='3'", m.id, m.id).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	if !bytes.Contains(f.request(f.admin, "GET", "/api/notifications", 200, nil, nil), []byte("另一位管理员调整了自己的成员配额")) {
		t.Fatal("missing second manager notification")
	}
	f.request(m.client, "POST", participationURL(1), 200, map[string]string{"action": "resign"}, nil)
	f.request(m.client, "GET", localEndpoint, 404, nil, nil)
	f.request(m.client, "PUT", localEndpoint, 404, body, nil)
}

func TestStorageWarningsAndMemberCopy(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Attachment")
	var file map[string]string
	f.memberLimit(1, 5)
	f.quota("user", 1, 5)
	var report localReport
	f.request(f.admin, "GET", localEndpoint, 200, nil, &report)
	f.quota("space", 1, report.Used+5)
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "a.txt", []byte("1234")), &file)
	inbox := f.request(f.admin, "GET", "/api/notifications", 200, nil, nil)
	for _, kind := range []string{"memberQuota", "spaceQuota", "personalQuota"} {
		if !bytes.Contains(inbox, []byte(kind)) {
			t.Fatalf("missing %s", kind)
		}
	}
	f.quota("user", 1, 0)
	f.quota("space", 1, 0)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<p><a href="` + file["url"] + `">abc</a></p>`}, nil)
	f.request(f.admin, "POST", p.api()+"/copy", 413, map[string]int{"space": 1}, nil)
	if got := f.usage(); got.Reserved != 0 || got.Uploads != 4 {
		t.Fatal(got)
	}
}

func TestStorageAdminPreviewIsBoundToRevisionAndTarget(t *testing.T) {
	f := setupFixture(t)
	report := f.usage()
	body := map[string]any{"scope": "user", "id": 1, "limit": 4, "revision": report.Revision, "preview": true}
	var impact quotaImpact
	f.request(f.admin, "PUT", "/api/admin/storage", 200, body, &impact)
	if f.usage().Users[0].Custom {
		t.Fatal("preview saved the limit")
	}
	body["preview"], body["token"], body["scope"] = false, impact.Token, "space"
	f.request(f.admin, "PUT", "/api/admin/storage", 409, body, nil)
	body["scope"] = "user"
	f.quota("user", 1, 5)
	f.request(f.admin, "PUT", "/api/admin/storage", 409, body, nil)
}
