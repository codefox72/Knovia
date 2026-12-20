package knovia

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func (f *identityFixture) relay(reject string) <-chan receivedSMTPMail {
	f.Helper()
	port, box := localSMTPRelay(f.T, reject)
	f.call(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test", "baseURL": "https://kb.example.test",
	}, nil)
	return box
}

func (f *identityFixture) pauseMail() {
	f.server.stopHistory()
	<-f.server.mailDone
}

func (f *identityFixture) expectMail(box <-chan receivedSMTPMail, headline string, extra ...string) {
	f.Helper()
	if err := f.server.deliverNextNotification(f.Context()); err != nil {
		f.Fatalf("delivering %q: %v", headline, err)
	}
	body := checkAccountNotice(f.T, box, "member@example.test", headline, "ephemeral-code", "transient-token", "123456", "member@example.test", "/auth/callback/", "never-store", "temporary-test-value")
	for _, part := range append(extra, "UTC", testSite+"/?settings=identities") {
		if !strings.Contains(body, part) {
			f.Fatalf("expected %q in %q", part, body)
		}
	}
}

func (f *identityFixture) expectNoMail() {
	f.Helper()
	if err := f.server.deliverNextNotification(f.Context()); !errors.Is(err, sql.ErrNoRows) {
		f.Fatalf("unexpected pending delivery: %v", err)
	}
}

func TestIdentitySecurityMailUsesLocalAddressLanguageAndNoPreference(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	f.pauseMail()
	box := f.relay("")
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.expectNoMail()
	f.call(f.admin, "PUT", "/api/admin/language", 200, map[string]string{"defaultLanguage": "en"}, nil)
	f.call(f.member, "PUT", "/api/account/preferences", 200, map[string]string{"theme": "dark", "language": "zh-TW"}, nil)
	binding := f.link(p, cfg.Key)
	var prefs map[string]bool
	f.call(f.member, "PUT", "/api/account/notification-preferences", 200, map[string]bool{"identityLinked": false, "emailPageWatch": false}, &prefs)
	if _, ok := prefs["identityLinked"]; ok {
		t.Fatal("security mail exposed as an optional preference")
	}
	f.expectMail(box, "已綁定 GitHub 帳號", "管理員")
	f.expectNoMail()
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 200, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
	f.call(f.member, "PUT", "/api/account/preferences", 200, map[string]string{"theme": "dark", "language": ""}, nil)
	f.expectMail(box, "GitHub account unlinked", "workspace administrator")
	f.link(p, cfg.Key)
	f.expectMail(box, "GitHub account linked")
	f.call(f.member, "PUT", "/api/account/preferences", 200, map[string]string{"theme": "dark", "language": "zh-CN"}, nil)
	f.call(f.admin, "POST", "/api/admin/providers/"+cfg.Key, 200, map[string]any{"action": "disable", "password": "admin secret", "members": 1, "sessions": 0}, nil)
	f.expectMail(box, "GitHub 登录已停用", testSite+"/?forgot=1", "邮箱和密码")
	f.expectNoMail()
}

func TestIdentityMailRetriedAfterRelayFailureAndRestoreDecision(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	f.pauseMail()
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.relay("member@example.test")
	f.link(p, cfg.Key)
	for attempt := 1; attempt <= 3; attempt++ {
		if err := f.server.deliverNextNotification(t.Context()); err != nil {
			t.Fatal(err)
		}
		var tries int
		if err := f.server.db.QueryRow("SELECT attempts FROM notification_outbox WHERE due>unixepoch()").Scan(&tries); err != nil || tries != attempt {
			t.Fatal("lost failed security mail", tries, err)
		}
		f.exec("UPDATE notification_outbox SET due=unixepoch()-1")
	}
	if f.method(f.member, cfg.Key).Binding == 0 {
		t.Fatal("mail rejection reverted the link")
	}
	f.inbox(f.member, "identityLinked")
	archive := filepath.Join(t.TempDir(), "alerts.zip")
	if err := f.server.Backup(archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restore")
	report, err := RestoreBackupContext(t.Context(), archive, target, "dev")
	if err != nil || report.Restore.HeldMail != 1 {
		t.Fatal(report, err)
	}
	dir := filepath.Join(target, "data")
	f.dbPath = filepath.Join(dir, databaseName)
	f.open(cfg)
	f.pauseMail()
	f.call(f.admin, "POST", "/api/login", 200, credentials{Email: "admin@example.test", Password: "admin secret"}, nil)
	box := f.relay("")
	f.expectNoMail()
	f.server.Close()
	if n, err := ResolveRestoredMail(t.Context(), dir, "resume"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.open(cfg)
	f.pauseMail()
	f.expectMail(box, "GitHub account linked")
	f.expectNoMail()
}

func TestIdentityMailCancelledOnAccountLoss(t *testing.T) {
	for _, mutation := range []string{"suspend", "delete"} {
		t.Run(mutation, func(t *testing.T) {
			cfg := githubFixture()
			f := newIdentityFixture(t, cfg)
			f.pauseMail()
			f.relay("")
			p := f.issuer()
			f.activate(p, cfg.Key)
			f.link(p, cfg.Key)
			var queued int
			if err := f.server.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&queued); err != nil || queued != 1 {
				t.Fatal(queued, err)
			}
			if mutation == "suspend" {
				f.exec("INSERT INTO suspended_users VALUES(2); DELETE FROM suspended_users WHERE user_id=2")
			} else {
				f.exec("DELETE FROM users WHERE id=2")
			}
			f.expectNoMail()
		})
	}
}

func TestIdentityAbsentSMTPKeepsOnlyInbox(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	f.pauseMail()
	p := f.issuer()
	f.activate(p, cfg.Key)
	f.link(p, cfg.Key)
	f.inbox(f.member, "identityLinked")
	f.relay("")
	f.expectNoMail()
	p.fail = "timeout"
	for range 2 {
		f.callback(f.guest, f.start(p, f.guest, cfg.Key, "login"))
	}
	f.inbox(f.admin, "providerFailure")
	f.expectNoMail()
}
