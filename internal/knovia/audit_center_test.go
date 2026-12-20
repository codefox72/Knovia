package knovia

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	workspaceAudit = "/api/admin/audit"
	spaceAudit     = "/api/spaces/1/audit"
	auditPolicy    = workspaceAudit + "/retention"
)

func seedAudit(f *fixture) {
	f.t.Helper()
	if _, err := f.app.db.Exec(`
		INSERT INTO backup_runs VALUES(7,'vault','private-directory','secret.zip','destination',1,0,0,0,0);
		INSERT INTO audit_events VALUES
		('first',unixepoch()-20*86400,1,1,'web','page',1,'template.create','success','old','','template,version'),
		('second',unixepoch()-5,1,1,'web','space',1,'space.tags.merge','success','shared','batch','tags'),
		('third',unixepoch()-5,1,2,'web','history',8,'history.label.update','rejected','shared','batch','label'),
		('other',unixepoch(),2,2,'web','space',2,'space.shortcuts.update','success','shared','','shortcuts'),
		('system',unixepoch(),0,0,'server','backup',7,'backup.run','failed','shared','','backup')`); err != nil {
		f.t.Fatal(err)
	}
}

func TestAuditCenterScopeAndCursor(t *testing.T) {
	f := setupFixture(t)
	f.page(1, 0, "Private title")
	member := f.addAccountTestMember()
	f.addSpaceMember(1, member)
	seedAudit(f)
	f.request(browser(t), "GET", workspaceAudit, 401, nil, nil)
	f.request(f.member, "GET", spaceAudit, 404, nil, nil)
	f.request(f.member, "GET", workspaceAudit, 403, nil, nil)
	f.request(f.admin, "GET", "/api/spaces/0/audit", 404, nil, nil)
	f.request(f.admin, "GET", "/api/spaces/2/audit", 404, nil, nil)
	f.request(f.admin, "GET", spaceAudit+"?userId=2", 404, nil, nil)
	type page struct {
		Items []struct {
			EventID, RequestID, BatchID, BackupState string
			SpaceID, ActorID, ObjectID               int64
		}
		Earliest, UserID, Days int64
		Next                   string
	}
	var ws, a, b, match, old page
	raw := f.request(f.admin, "GET", workspaceAudit, 200, nil, &ws)
	if ws.UserID != 1 || ws.Days != 180 || len(ws.Items) != 1 || ws.Items[0].EventID != "system" || ws.Items[0].BackupState != "destination" || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "Private") || strings.Contains(string(raw), "private-directory") {
		t.Fatalf("system events %s", raw)
	}
	f.request(f.admin, "GET", spaceAudit+"?limit=1", 200, nil, &a)
	if a.Next == "" || len(a.Items) != 1 || a.Items[0].EventID != "third" || a.Earliest == 0 || a.Earliest > time.Now().Add(-19*24*time.Hour).Unix() || a.Days != 0 {
		t.Fatalf("first %+v", a)
	}
	f.request(f.admin, "GET", spaceAudit+"?limit=1&cursor="+url.QueryEscape(a.Next), 200, nil, &b)
	if b.Next != "" || len(b.Items) != 1 || b.Items[0].EventID != "second" || b.Items[0].SpaceID != 1 {
		t.Fatalf("second %+v", b)
	}
	f.request(f.admin, "GET", spaceAudit+"?requestId=shared&action=history.label.update&result=rejected&actorId=2&objectType=history&objectId=8&batchId=batch", 200, nil, &match)
	if len(match.Items) != 1 || match.Items[0].EventID != "third" || match.Items[0].BatchID != "batch" {
		t.Fatalf("filter %+v", match)
	}
	f.request(f.admin, "GET", fmt.Sprintf("%s?from=0&until=%d", spaceAudit, a.Earliest+1), 200, nil, &old)
	if len(old.Items) != 1 || old.Items[0].EventID != "first" {
		t.Fatalf("range %+v", old)
	}
	for _, bad := range []string{"?from=10&until=9", "?limit=20000", "?cursor=invalid", "?actorId=-1", "?spaceId=2", "?until=bad", "?result=a&result=b"} {
		f.request(f.admin, "GET", spaceAudit+bad, 400, nil, nil)
	}
	// A workspace administrator cannot inspect a space after giving up management.
	if _, err := f.app.db.Exec("UPDATE space_administrators SET user_id=2 WHERE space_id=1"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", spaceAudit, 404, nil, nil)
	f.request(f.admin, "POST", spaceAudit+"/export?userId=1", 404, nil, nil)
	f.request(f.member, "GET", spaceAudit, 200, nil, nil)
	f.request(f.member, "GET", "/api/spaces/2/audit", 404, nil, nil)
	f.request(f.member, "POST", workspaceAudit+"/export?userId=2", 403, nil, nil)
	f.request(f.member, "POST", spaceAudit+"/export?userId=2", 200, nil, nil)
}

func TestAuditCenterExport(t *testing.T) {
	f := setupFixture(t)
	seedAudit(f)
	if _, err := f.app.db.Exec("UPDATE audit_events SET fields=?,batch_id=?,source=? WHERE event_id='second'", " \t=1+1", "@danger,\nquoted", "+formula"); err != nil {
		t.Fatal(err)
	}
	path := spaceAudit + "/export?userId=1&requestId=shared"
	f.request(f.admin, "POST", spaceAudit+"/export", 404, nil, nil)
	f.request(f.admin, "POST", spaceAudit+"/export?userId=2", 404, nil, nil)
	raw := f.request(f.admin, "POST", path, 200, nil, nil)
	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil || len(rows) != 3 || rows[1][0] != "third" || rows[2][0] != "second" || !strings.Contains(string(raw), "' \t=1+1") || !strings.Contains(string(raw), "'@danger") || !strings.Contains(string(raw), "'+formula") {
		t.Fatalf("CSV %q %v", raw, err)
	}
	var exports int
	if err = f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='audit.export' AND actor_id=1 AND space_id=1").Scan(&exports); err != nil || exports != 1 {
		t.Fatalf("exports %d %v", exports, err)
	}
	if _, err = f.app.db.Exec(`WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<5001)
	INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
	SELECT 'r'||i,1,1,'web','space',1,'space.tags.rename','success','large','tags' FROM ids`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", spaceAudit+"/export?userId=1", 400, nil, nil)
	if _, err = f.app.db.Exec("CREATE TRIGGER audit_fail BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'fail'); END"); err != nil {
		t.Fatal(err)
	}
	if data := f.request(f.admin, "POST", path, 500, nil, nil); strings.Contains(string(data), "third") {
		t.Fatal("export released before commit")
	}
}

func TestAuditCenterRecheckInterruptedRead(t *testing.T) {
	for _, test := range []struct {
		method, path, body, revoke string
		status                     int
	}{
		{"POST", spaceAudit + "/export?userId=1", "", "DELETE FROM space_administrators WHERE user_id=1", 404},
		{"GET", spaceAudit, "", "DELETE FROM space_administrators WHERE user_id=1", 404},
		{"GET", "/api/spaces/1/maintenance?userId=1", "", "DELETE FROM space_administrators WHERE user_id=1", 404},
		{"GET", workspaceAudit, "", "DELETE FROM sessions", 401},
		{"POST", auditPolicy, `{"userId":1,"days":10}`, "UPDATE users SET admin=0 WHERE id=1", 403},
		{"POST", workspaceAudit + "/export?userId=1", "", "UPDATE users SET admin=0 WHERE id=1", 403},
		{"POST", workspaceAudit + "/export?userId=1", "", "DELETE FROM sessions", 401},
	} {
		t.Run(test.method+test.path+test.revoke, func(t *testing.T) {
			f := setupFixture(t)
			seedAudit(f)
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			waits := f.app.db.Stats().WaitCount
			w := httptest.NewRecorder()
			req := workspaceRequest(f, f.admin, test.method, test.path, strings.NewReader(test.body))
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req) }()
			deadline := time.Now().Add(3 * time.Second)
			for f.app.db.Stats().WaitCount == waits {
				select {
				case <-done:
					t.Fatalf("sent response before fresh permission check: %d", w.Code)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("request never queued for the final permission check")
				}
				time.Sleep(time.Millisecond)
			}
			if _, err = tx.Exec(test.revoke); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			<-done
			if w.Code != test.status || strings.Contains(w.Body.String(), "shared") || w.Header().Get("Content-Disposition") != "" {
				t.Fatalf("revoked request returned %d %q", w.Code, w.Body.String())
			}
			var count int
			if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE action='audit.export'").Scan(&count); err != nil || count != 0 {
				t.Fatalf("revoked export recorded as successful %d: %v", count, err)
			}
		})
	}
}

func TestAuditCenterPolicy(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	seedAudit(f)
	change := map[string]any{"userId": 1, "days": 10}
	var preview struct {
		Token                  string
		Affected, Days, UserID int64
	}
	f.request(f.member, "POST", auditPolicy, 403, map[string]int{"userId": 2, "days": 10}, nil)
	f.request(f.admin, "POST", auditPolicy, 404, map[string]int{"userId": 2, "days": 10}, nil)
	f.request(f.admin, "POST", auditPolicy, 400, map[string]int{"userId": 1, "days": 0}, nil)
	f.request(f.admin, "PUT", auditPolicy, 409, change, nil)
	f.request(f.admin, "POST", auditPolicy, 200, change, &preview)
	if preview.Token == "" || preview.UserID != 1 || preview.Affected != 1 || preview.Days != 10 {
		t.Fatalf("preview %+v", preview)
	}
	change["token"] = preview.Token
	if _, err := f.app.db.Exec("UPDATE audit_events SET created=unixepoch()-11*86400 WHERE event_id='system'"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", auditPolicy, 409, change, nil)
	f.request(f.admin, "POST", auditPolicy, 200, change, &preview)
	change["token"] = preview.Token
	if _, err := f.app.db.Exec("CREATE TRIGGER audit_fail BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'fail'); END"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", auditPolicy, 500, change, nil)
	check := func(count, days, changes int) {
		t.Helper()
		var n, d, c int
		err := f.app.db.QueryRow("SELECT count(*),(SELECT days FROM audit_retention),sum(action='audit.retention') FROM audit_events").Scan(&n, &d, &c)
		if err != nil || n != count || d != days || c != changes {
			t.Fatalf("count %d days %d changes %d err %v", n, d, c, err)
		}
	}
	check(5, 180, 0)
	if _, err := f.app.db.Exec("DROP TRIGGER audit_fail"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", auditPolicy, 200, change, nil)
	f.request(f.admin, "PUT", auditPolicy, 409, change, nil)
	check(4, 10, 1)
	f.app.Close()
	f.start()
	if _, err := f.app.db.Exec("UPDATE audit_events SET created=unixepoch()-11*86400 WHERE event_id='third'"); err != nil {
		t.Fatal(err)
	}
	if err := pruneAuditEvents(f.app.db); err != nil {
		t.Fatal(err)
	}
	check(3, 10, 1)
}

func TestAuditCenterRejectsChangedSetWithSameCount(t *testing.T) {
	f := setupFixture(t)
	seedAudit(f)
	in := map[string]any{"userId": 1, "days": 10}
	var preview struct{ Token string }
	f.request(f.admin, "POST", auditPolicy, 200, in, &preview)
	if _, err := f.app.db.Exec("UPDATE audit_events SET event_id='new' WHERE event_id='first'"); err != nil {
		t.Fatal(err)
	}
	in["token"] = preview.Token
	f.request(f.admin, "PUT", auditPolicy, 409, in, nil)
}
