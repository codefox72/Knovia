package knovia

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const backupAdmin = "/api/admin/backups"

func testBackupDestination(t *testing.T) string {
	t.Helper()
	dst, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestBackupScheduleAPI(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.request(f.member, "GET", backupAdmin, 403, nil, nil)
	dir := testBackupDestination(t)
	f.app.Close()
	app, err := OpenWithOptions(filepath.Join(f.dir, databaseName), nil, Options{BackupDirectories: map[string]string{"vault": dir}})
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	var status struct {
		Targets        []string
		Revision, Next int64
		Enabled        bool
		Last           *struct {
			State string
			Bytes int64
		}
	}
	result := f.request(f.admin, "GET", backupAdmin, 200, nil, &status)
	if len(status.Targets) != 1 || status.Targets[0] != "vault" || status.Enabled || strings.Contains(string(result), dir) {
		t.Fatalf("unexpected status %s", result)
	}
	plan := map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 2, "revision": 0, "enabled": true}
	f.request(f.member, "PUT", backupAdmin, 403, plan, nil)
	plan["userId"] = member
	f.request(f.admin, "PUT", backupAdmin, 409, plan, nil)
	plan["userId"] = 1
	plan["target"] = "../tmp"
	f.request(f.admin, "PUT", backupAdmin, 400, plan, nil)
	plan["target"] = "vault"
	plan["at"] = "25:00"
	f.request(f.admin, "PUT", backupAdmin, 400, plan, nil)
	plan["at"] = "02:00"
	f.request(f.admin, "PUT", backupAdmin, 200, plan, &status)
	if !status.Enabled || status.Revision != 1 || status.Next <= time.Now().Unix() {
		t.Fatal(status)
	}
	f.request(f.admin, "PUT", backupAdmin, 409, plan, nil)
	plan["revision"] = 1
	f.request(f.admin, "POST", backupAdmin+"/run", 202, plan, nil)
	for stop := time.Now().Add(12 * time.Second); time.Now().Before(stop); {
		f.request(f.admin, "GET", backupAdmin, 200, nil, &status)
		if status.Last != nil && status.Last.State != "running" && status.Last.State != "queued" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status.Last == nil || status.Last.State != "verified" || status.Last.Bytes <= 0 {
		t.Fatalf("job %+v", status.Last)
	}
	f.request(f.admin, "POST", backupAdmin+"/run", 409, plan, nil)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if _, err := VerifyBackup(filepath.Join(dir, files[0].Name())); err != nil {
		t.Fatal(err)
	}
}

func TestBackupScheduleTime(t *testing.T) {
	now := time.Date(2026, 12, 20, 17, 59, 58, 0, time.UTC) // Monday 01:59:58 in Beijing
	if at := nextBackupTime(now, 1, 120); !at.Equal(now.Add(2 * time.Second)) {
		t.Fatal(at)
	}
	if at := nextBackupTime(now.Add(2*time.Second), 1, 120); !at.Equal(now.Add(2*time.Second + 7*24*time.Hour)) {
		t.Fatal(at)
	}
	if at := nextBackupTime(now.Add(time.Hour), -1, 120); !at.Equal(now.Add(2*time.Second + 24*time.Hour)) {
		t.Fatal(at)
	}
}

func TestBackupScheduleCatchupAndRotation(t *testing.T) {
	f := setupFixture(t)
	dst := testBackupDestination(t)
	if err := os.WriteFile(filepath.Join(dst, "unrelated.zip"), []byte("unmanaged"), 0600); err != nil {
		t.Fatal(err)
	}
	b := f.app.backups
	b.targets = map[string]string{"vault": dst}
	plan := map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 1, "revision": 0, "enabled": true}
	f.request(f.admin, "PUT", backupAdmin, 200, plan, nil)
	calls := 0
	b.run = func(ctx context.Context, path string) error {
		calls++
		if calls == 2 || calls == 3 {
			return errors.New("/do/not/disclose")
		}
		return os.WriteFile(path, []byte("validated fixture"), 0600)
	}
	check := func(want int) {
		t.Helper()
		if _, err := f.app.db.Exec("UPDATE backup_schedule SET next_at=1"); err != nil {
			t.Fatal(err)
		}
		if err := b.tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := b.tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(dst)
		if err != nil || len(files) != 2 || calls != want {
			t.Fatal(files, calls, err)
		}
	}
	check(1)
	check(2)
	check(3)
	var report struct{ VerifiedRun *backupRecord }
	f.request(f.admin, "GET", backupAdmin, 200, nil, &report)
	if report.VerifiedRun == nil || report.VerifiedRun.Target != "vault" || report.VerifiedRun.Bytes == 0 || report.VerifiedRun.Finished == 0 {
		t.Fatalf("missing verified details %+v", report)
	}
	var alerts []notification
	f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
	if len(alerts) != 2 || alerts[0].Kind != "backupFailure" || alerts[0].Detail != "repeated" {
		t.Fatalf("alerts %+v", alerts)
	}
	check(4)
	if _, err := os.Stat(filepath.Join(dst, "unrelated.zip")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, ".backup-host")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("UPDATE backup_schedule SET next_at=1"); err != nil {
		t.Fatal(err)
	}
	if err := b.tick(t.Context()); err != nil || calls != 4 {
		t.Fatal(calls, err)
	}
}

func TestBackupScheduleRestoredRunning(t *testing.T) {
	f := setupFixture(t)
	dir := testBackupDestination(t)
	f.app.backups.targets = map[string]string{"vault": dir}
	plan := map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 1, "revision": 0, "enabled": true}
	f.request(f.admin, "PUT", backupAdmin, 200, plan, nil)
	plan["revision"] = 1
	f.request(f.admin, "POST", backupAdmin+"/run", 202, plan, nil)
	if _, err := f.app.db.Exec("UPDATE backup_runs SET state='running'"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	if err := os.Remove(filepath.Join(f.dir, ".backup-host")); err != nil {
		t.Fatal(err)
	}
	app, err := Open(filepath.Join(f.dir, databaseName), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	var s backupStatus
	f.request(f.admin, "GET", backupAdmin, 200, nil, &s)
	if !s.Paused || s.Next != 0 || s.Last == nil || s.Last.State != "interrupted" {
		t.Fatalf("stale job prevents reconfiguration %+v %+v", s, s.Last)
	}
	plan["enabled"] = false
	plan["target"] = ""
	plan["revision"] = s.Revision
	f.request(f.admin, "PUT", backupAdmin, 200, plan, nil)
}

func TestBackupScheduleRejectQueuedAfterDemotion(t *testing.T) {
	f := setupFixture(t)
	b := f.app.backups
	b.targets = map[string]string{"vault": testBackupDestination(t)}
	plan := map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 1, "revision": 0}
	f.request(f.admin, "PUT", backupAdmin, 200, plan, nil)
	plan["revision"] = 1
	f.request(f.admin, "POST", backupAdmin+"/run", 202, plan, nil)
	if _, err := f.app.db.Exec("UPDATE users SET admin=0 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	b.run = func(context.Context, string) error { t.Fatal("revoked account ran backup"); return nil }
	if err := b.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := f.app.db.QueryRow("SELECT state FROM backup_runs").Scan(&state); err != nil || state != "interrupted" {
		t.Fatal(state, err)
	}
}

func TestBackupScheduleHeadIsReadOnly(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "HEAD", backupAdmin, 200, map[string]any{"userId": 1, "target": "", "at": "13:00", "retention": 1, "weekday": 3}, nil)
	var status backupStatus
	f.request(f.admin, "GET", backupAdmin, 200, nil, &status)
	if status.Revision != 0 || status.At != "02:00" || status.Retention != 7 {
		t.Fatalf("HEAD changed settings %+v", status)
	}
	f.request(f.admin, "HEAD", backupAdmin, 200, nil, nil)
}

func TestBackupScheduleRotateOnlyExisting(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		name := "missing"
		if replaced {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			f := setupFixture(t)
			dir := testBackupDestination(t)
			b := f.app.backups
			b.targets = map[string]string{"vault": dir}
			plan := map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 2, "revision": 0}
			f.request(f.admin, "PUT", backupAdmin, 200, plan, nil)
			var names []string
			b.run = func(_ context.Context, path string) error {
				names = append(names, path)
				return os.WriteFile(path, []byte("fixture"), 0600)
			}
			var status backupStatus
			for i := 1; i <= 3; i++ {
				plan["revision"] = i
				f.request(f.admin, "POST", backupAdmin+"/run", 202, plan, nil)
				if err := b.tick(t.Context()); err != nil {
					t.Fatal(err)
				}
				if i == 2 {
					if err := os.Remove(names[1]); err != nil {
						t.Fatal(err)
					}
					if replaced {
						if err := os.WriteFile(names[1], []byte("personal"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			f.request(f.admin, "GET", backupAdmin, 200, nil, &status)
			if _, err := os.Stat(names[0]); err != nil {
				t.Fatalf("oldest remaining backup removed %v", err)
			}
			if replaced {
				if data, err := os.ReadFile(names[1]); err != nil || string(data) != "personal" || status.Last.State != "rotation" {
					t.Fatalf("replaced file %s %v %+v", data, err, status.Last)
				}
			} else if status.Last.State != "verified" {
				t.Fatal(status.Last)
			}
		})
	}
}

func TestBackupScheduleWarnOnceOnRemovedConfig(t *testing.T) {
	f := setupFixture(t)
	dir := testBackupDestination(t)
	f.app.backups.targets = map[string]string{"vault": dir}
	f.request(f.admin, "PUT", backupAdmin, 200, map[string]any{"userId": 1, "target": "vault", "weekday": -1, "at": "02:00", "retention": 1, "revision": 0, "enabled": true}, nil)
	for range 2 {
		f.app.Close()
		f.start()
		var alerts []notification
		f.request(f.admin, "GET", "/api/notifications", 200, nil, &alerts)
		if len(alerts) != 1 || alerts[0].Kind != "backupFailure" {
			t.Fatalf("want one pause warning, got %+v", alerts)
		}
		var s backupStatus
		f.request(f.admin, "GET", backupAdmin, 200, nil, &s)
		if s.Enabled || !s.Paused || s.Next != 0 {
			t.Fatalf("expected paused %+v", s)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
