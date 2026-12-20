package knovia

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorScopePreservesPreUpgradeSessions(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "legacy")
	if _, err := f.app.db.Exec("DROP TABLE restore_generation"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	var session struct {
		WorkspaceGeneration string
		User                User
	}
	f.request(f.admin, "GET", "/api/session", 200, nil, &session)
	if session.WorkspaceGeneration != "" || session.User.ID != 1 {
		t.Fatal("upgrade lost the active session or orphaned existing drafts")
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: "legacy tab"}, nil)
}

func TestRestoredEditorScopeFollowsAccountAndRestore(t *testing.T) {
	f := setupFixture(t)
	member := f.addAccountTestMember()
	f.allowDefaultPages(member, "edit")
	p := f.page(1, 0, "pre-backup")
	header := func(scope string) http.Header {
		return http.Header{"X-Knovia-Workspace": {scope}}
	}
	scope := func() string {
		var session struct{ WorkspaceGeneration string }
		f.request(f.admin, "GET", "/api/session", 200, nil, &session)
		return "knovia.1." + session.WorkspaceGeneration
	}
	old := scope()
	edit := saveInput{Title: "private", HTML: "<p>private</p>", Body: "private"}
	f.request(f.member, "PUT", p.api(), 404, edit, nil, header(old))
	archive := filepath.Join(t.TempDir(), "snapshot.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		target := filepath.Join(t.TempDir(), "workspace")
		if _, err := RestoreBackupContext(t.Context(), archive, target, "dev"); err != nil {
			t.Fatal(err)
		}
		f.app.Close()
		f.dir = filepath.Join(target, "data")
		f.start()
		f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
		current := scope()
		if current == old || current == "knovia.1." {
			t.Fatal("restore reused editor scope")
		}
		f.app.Close()
		f.start()
		if current != scope() {
			t.Fatal("restart lost editor scope")
		}
		f.request(f.admin, "PUT", p.api(), 404, edit, nil)
		f.request(f.admin, "PUT", p.api(), 404, edit, nil, header(old))
		f.request(f.admin, "PUT", p.api()+"/review/draft", 404, edit, nil, header(old))
		f.request(f.admin, "GET", p.api()+"/collaboration", 404, nil, nil, http.Header{"Sec-Websocket-Protocol": {old}})
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: "current"}, nil, header(current))
		old = current
	}
}

func TestRestoreBackupQuarantinesCopy(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "private title")
	var file map[string]string
	f.request(f.admin, "POST", page.api()+"/files", 201, uploadBody(t, "image.png", []byte("attachment")), &file)
	f.request(f.admin, "PUT", page.api(), 200, saveInput{Title: page.Title, HTML: `<p>restore me</p><img src="` + file["url"] + `">`, Body: "restore me"}, &page)
	// Hold the synthetic message in the future while the live instance runs.
	if _, err := f.app.db.Exec(`INSERT INTO external_shares(page_id,user_id,space_id,token) VALUES(?,1,1,'old');
 INSERT INTO member_invitations(email,token,admin,expires) VALUES('test@example.test','invite',0,2147483647);
 INSERT INTO account_links VALUES(1,'reset','admin@example.test','old-reset',2147483647);
 INSERT INTO signup_requests(email,token,issued,expires) VALUES('other@example.test','old-signup',1,2147483647);
 UPDATE smtp_settings SET username='admin',password='old-key',signup_enabled=1;
 UPDATE backup_schedule SET target='old',host='old-host',enabled=1,next_at=123;
 INSERT OR IGNORE INTO notification_email_events(user_id,kind) VALUES(1,'pageWatch');
 INSERT INTO notification_outbox(user_id,kind,alert_id,due) VALUES(1,'pageWatch',839,2147483647);`, page.ID); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "test.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(archive)
	for _, action := range []string{"discard", "resume"} {
		t.Run(action, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "new")
			report, err := RestoreBackupContext(t.Context(), archive, target, "dev")
			if err != nil || report.Status != "verified" || report.Restore == nil || report.Restore.HeldMail != 1 || report.Restore.Shares != 1 || report.Restore.Sessions < 1 {
				t.Fatalf("%+v %v", report, err)
			}
			dir := filepath.Join(target, "data")
			app, err := Open(filepath.Join(dir, databaseName), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			var count int
			if err := app.db.QueryRow(`SELECT (SELECT count(*) FROM sessions)+(SELECT count(*) FROM account_links)
      +(SELECT count(*) FROM signup_requests)+(SELECT count(*) FROM member_invitations)
      +(SELECT count(*) FROM external_shares WHERE token='old')+(SELECT count(*) FROM space_profiles WHERE sharing=1)
      +(SELECT count(*) FROM smtp_settings WHERE signup_enabled=1 OR host!='' OR username!='' OR password!='')
      +(SELECT count(*) FROM backup_schedule WHERE enabled OR next_at>0)
      +(SELECT count(*) FROM users WHERE name='Drill')`).Scan(&count); err != nil || count != 0 {
				t.Fatal(count, err)
			}
			if err := app.db.QueryRow("SELECT title FROM pages WHERE id=?", page.ID).Scan(&page.Title); err != nil || page.Title != "private title" {
				t.Fatal(page.Title, err)
			}
			if _, err := app.db.Exec("UPDATE notification_outbox SET due=1,attempts=2"); err != nil {
				t.Fatal(err)
			}
			if err := app.deliverNextNotification(t.Context()); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("mail not held", err)
			}
			ids, _, _, err := app.deliveryBatch(t.Context(), delivery{user: 1, kind: "pageWatch", id: 837})
			if err != nil || len(ids) != 0 {
				t.Fatal("digest included held mail", ids, err)
			}
			if _, err := ResolveRestoredMail(t.Context(), dir, action); err == nil {
				t.Fatal("resolved against live workspace")
			}
			if err := app.Close(); err != nil {
				t.Fatal(err)
			}
			if action == "resume" {
				if _, err := ResolveRestoredMail(t.Context(), dir, action); err == nil {
					t.Fatal("resumed with SMTP disabled")
				}
				stage, err := OpenWithOptions(filepath.Join(dir, databaseName), nil, Options{BackupOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				_, err = stage.db.Exec("UPDATE smtp_settings SET host='mail.example.test',sender='admin@example.test',base_url='https://example.test'")
				if stage.Close() != nil || err != nil {
					t.Fatal(err)
				}
			}
			if n, err := ResolveRestoredMail(t.Context(), dir, action); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			again, err := OpenWithOptions(filepath.Join(dir, databaseName), nil, Options{BackupOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			if err := again.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE id NOT IN (SELECT id FROM restored_mail_hold)").Scan(&count); err != nil || (count == 1) != (action == "resume") {
				t.Fatal(count, err)
			}
		})
	}
	var n int
	if err := f.app.db.QueryRow("SELECT count(*) FROM external_shares WHERE token='old'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	after, _ := os.ReadFile(archive)
	if !bytes.Equal(before, after) {
		t.Fatal("source changed")
	}
}

func TestRestoreBackupNeverOverwrites(t *testing.T) {
	f := setupFixture(t)
	f.page(1, 0, "content")
	f.app.version = "test"
	archive := filepath.Join(t.TempDir(), "test.zip")
	if err := f.app.Backup(archive); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, err := RestoreBackupContext(t.Context(), archive, root, "test"); err == nil {
		t.Fatal("accepted existing directory")
	}
	if _, err := RestoreBackupContext(t.Context(), archive, filepath.Join(f.dir, "documents", "new"), "test"); err == nil {
		t.Fatal("accepted destination inside existing workspace")
	}
	target := filepath.Join(root, "new")
	legacy := backupVariant(t, archive, func(name string, b []byte) (string, []byte) {
		if name == "manifest.json" {
			return "", nil
		}
		return name, b
	})
	for _, scenario := range []string{"legacy", "cancel", "version"} {
		ctx, cancel := context.WithCancel(t.Context())
		file, version := archive, "test"
		switch scenario {
		case "legacy":
			file = legacy
		case "cancel":
			cancel()
		case "version":
			version = "other"
		}
		report, err := RestoreBackupContext(ctx, file, target, version)
		cancel()
		if err == nil || report.Status != "failed" {
			t.Fatal(scenario, report, err)
		}
		if _, err = os.Stat(target); !os.IsNotExist(err) {
			t.Fatal(scenario, err)
		}
	}
}

func TestRestoreBackupHoldsUnflushedWatches(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "view")
	p := f.page(1, 0, "watched")
	watchScope(f, p, "page", true)
	if _, err := f.app.db.Exec("INSERT OR IGNORE INTO notification_email_events(user_id,kind) VALUES(?,'pageWatch')", user); err != nil {
		t.Fatal(err)
	}
	change := func(text string) {
		var session struct{ WorkspaceGeneration string }
		f.request(f.admin, "GET", "/api/session", 200, nil, &session)
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, Body: text, HTML: "<p>" + text + "</p>"}, &p,
			http.Header{"X-Knovia-Workspace": {"knovia.1." + session.WorkspaceGeneration}})
	}
	change("before recovery")
	var pending int
	if err := f.app.db.QueryRow("SELECT count(*) FROM page_watch_pending").Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("missing pending edit %v %v", pending, err)
	}
	source := filepath.Join(t.TempDir(), "src.zip")
	if err := f.app.Backup(source); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "recovery")
	report, err := RestoreBackupContext(t.Context(), source, target, "dev")
	if err != nil || report.Restore == nil || report.Restore.HeldMail != 1 {
		t.Fatalf("pending mail escaped %+v %v", report.Restore, err)
	}
	dir := filepath.Join(target, "data")
	if n, err := ResolveRestoredMail(t.Context(), dir, "discard"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.app.Close()
	f.dir = dir
	f.start()
	f.request(f.admin, "POST", "/api/login", 200, map[string]string{"email": "admin@example.test", "password": "admin secret"}, nil)
	check := func(want int) {
		t.Helper()
		if err := f.app.flushHistory(t.Context(), 1<<62); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE id NOT IN (SELECT id FROM restored_mail_hold)").Scan(&count); err != nil || count != want {
			t.Fatalf("outbox %d want %d %v", count, want, err)
		}
	}
	check(0)
	change("after recovery")
	check(1)
}

type stopDuringSync struct {
	context.Context
	checked int
	cancel  context.CancelFunc
}

func (c *stopDuringSync) Err() error {
	c.checked++
	if c.checked == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRestoreBackupSyncCancellation(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, ".stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "test"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := syncRestoredTree(&stopDuringSync{Context: ctx, cancel: cancel}, stage); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "data")); !os.IsNotExist(err) {
		t.Fatal("published after cancellation")
	}
}
