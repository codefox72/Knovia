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

func (f *identityFixture) verifiedMember() {
	f.Helper()
	f.exec("INSERT INTO verified_mailboxes(user_id,email) SELECT id,email FROM users WHERE id=2")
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
	f.verifiedMember()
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
	f.verifiedMember()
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
			f.verifiedMember()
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
	f.verifiedMember()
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

func TestIdentityUnverifiedMemberOnlyGetsInbox(t *testing.T) {
	cfg := oidcFixture()
	f := newIdentityFixture(t, cfg)
	f.pauseMail()
	f.relay("")
	p := f.issuer()
	p.claims = map[string]any{"email_verified": true}
	f.activate(p, cfg.Key)
	binding := f.link(p, cfg.Key)
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 200, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
	var notices []notification
	f.call(f.member, "GET", "/api/notifications", 200, nil, &notices)
	if len(notices) != 2 || notices[0].Kind != "identityUnlinked" || notices[1].Kind != "identityLinked" {
		t.Fatalf("missing inbox notices: %+v", notices)
	}
	f.expectNoMail()
}

func TestIdentityMailboxProofAtAccountCreation(t *testing.T) {
	for _, method := range []string{"setup", "manual", "invitation", "signup link", "approved signup code"} {
		t.Run(method, func(t *testing.T) {
			f := setupFixture(t)
			f.app.stopHistory()
			<-f.app.mailDone
			box := f.configureAccountMail()
			const email = "recipient@example.test"
			in := map[string]string{"name": "Recipient", "password": "recipient secret"}
			recipient := email
			client := f.member
			switch method {
			case "setup":
				recipient = "admin@example.test"
				client = f.admin
			case "manual", "invitation":
				var pending struct{ Invitations []struct{ ID int64 } }
				f.request(f.admin, "POST", "/api/admin", 200, map[string]string{"action": "invite", "email": email}, &pending)
				in["token"] = accountMailToken(t, box, email, "invite")
				if method == "manual" {
					var result struct{ Password string }
					f.request(f.admin, "POST", "/api/admin", 201, map[string]any{"action": "approveInvitation", "invitation": pending.Invitations[0].ID, "name": "Recipient"}, &result)
					in["password"] = result.Password
					f.request(f.member, "POST", "/api/account/invitation", 400, in, nil)
				} else {
					f.request(f.member, "POST", "/api/account/invitation", 201, in, nil)
				}
			default:
				approval := method == "approved signup code"
				f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": true, "signupApprovalRequired": approval}, nil)
				f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
				link, code := signupMailCredentials(t, box, email)
				if approval {
					in["email"], in["code"] = email, code
					f.request(f.member, "POST", "/api/signup/verify", 202, in, nil)
					f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "approveSignup", "signupRequest": 1}, nil)
					checkAccountNotice(t, box, email, "注册申请已通过")
				} else {
					in["token"] = link
					f.request(f.member, "POST", "/api/signup/verify", 201, in, nil)
				}
			}
			if client == f.member {
				f.request(client, "POST", "/api/login", 200, map[string]string{"email": email, "password": in["password"]}, nil)
			}
			if _, err := f.app.db.Exec(`INSERT INTO activity_alerts(user_id,kind,title,request_id)
				SELECT id,'providerDisabled','GitHub',1 FROM users WHERE email=?`, recipient); err != nil {
				t.Fatal(err)
			}
			var items []notification
			f.request(client, "GET", "/api/notifications", 200, nil, &items)
			if len(items) != 1 || items[0].Kind != "providerDisabled" {
				t.Fatalf("missing inbox notice: %+v", items)
			}
			err := f.app.deliverNextNotification(t.Context())
			if method == "manual" || method == "setup" {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("unverified mailbox queued: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			checkAccountNotice(t, box, recipient, "GitHub 登录已停用")
		})
	}
}

func TestIdentityLegacyMailSuppressedUntilPasswordLinkRedemption(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	f.app.stopHistory()
	<-f.app.mailDone
	box := f.configureAccountMail()
	const email = "member@example.test"
	// Simulate the outbox of a release without local mailbox proof.
	if _, err := f.app.db.Exec(`INSERT INTO activity_alerts(user_id,kind,title,request_id)
		VALUES(2,'identityLinked','GitHub',1),(2,'identityUnlinked','GitHub',2);
		INSERT OR IGNORE INTO notification_email_events(user_id,kind) VALUES(2,'identityLinked'),(2,'identityUnlinked');
		INSERT OR IGNORE INTO notification_outbox(user_id,kind,alert_id) SELECT user_id,kind,id FROM activity_alerts WHERE user_id=2`); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(box) != 0 {
		t.Fatal("legacy event sent before proof")
	}
	f.request(f.member, "POST", "/api/account/reset/request", 202, map[string]string{"email": email}, nil)
	key := accountMailToken(t, box, email, "reset")
	in := map[string]string{"token": key, "password": "updated secret"}
	if _, err := f.app.db.Exec(`CREATE TRIGGER stop_reset BEFORE DELETE ON account_links
		BEGIN SELECT RAISE(ABORT,'rollback'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", "/api/account/reset", 500, in, nil)
	if _, err := f.app.db.Exec(`DROP TRIGGER stop_reset; INSERT INTO activity_alerts(user_id,kind,title,request_id) VALUES(2,'identityLinked','GitHub',3)`); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := f.app.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&queued); err != nil || queued != 1 {
		t.Fatal("failed reset altered eligible deliveries", queued, err)
	}
	f.request(f.member, "POST", "/api/account/reset", 200, in, nil)
	checkAccountNotice(t, box, email, "密码已重置")
	if err := f.app.deliverNextNotification(t.Context()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("retroactive delivery after proof", err)
	}
	if _, err := f.app.db.Exec("INSERT INTO activity_alerts(user_id,kind,title,request_id) VALUES(2,'identityLinked','GitHub',4)"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkAccountNotice(t, box, email, "已绑定 GitHub 账号")
	if _, err := f.app.db.Exec(`INSERT INTO activity_alerts(user_id,kind,title,request_id) VALUES(2,'identityLinked','GitHub',5);
		UPDATE users SET email='different@example.test' WHERE id=2;
		INSERT INTO activity_alerts(user_id,kind,title,request_id) VALUES(2,'identityUnlinked','GitHub',6)`); err != nil {
		t.Fatal(err)
	}
	if err := f.app.deliverNextNotification(t.Context()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("mail followed user to another mailbox", err)
	}
}

func TestIdentityPasswordLinkRequiresExactRecipient(t *testing.T) {
	f := setupFixture(t)
	f.addAccountTestMember()
	box := f.configureAccountMail()
	const email = "member@example.test"
	f.request(f.member, "POST", "/api/account/reset/request", 202, map[string]string{"email": email}, nil)
	key := accountMailToken(t, box, email, "reset")
	if _, err := f.app.db.Exec("UPDATE users SET email='Member@example.test' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", "/api/account/reset", 400, map[string]string{"token": key, "password": "new password"}, nil)
	f.request(f.member, "GET", "/api/spaces", 200, nil, nil)
}

func TestIdentityUpgradesOldQueueWithoutDuplicates(t *testing.T) {
	cfg := githubFixture()
	f := newIdentityFixture(t, cfg)
	f.exec(`CREATE TRIGGER IF NOT EXISTS queue_activity_v2 AFTER INSERT ON activity_alerts BEGIN
		INSERT INTO notification_outbox(user_id,kind,alert_id)
		SELECT user_id,kind,NEW.id FROM notification_email_events WHERE user_id=NEW.user_id AND kind=NEW.kind;
	END;`)
	f.open(cfg)
	f.pauseMail()
	box := f.relay("")
	p := f.issuer()
	f.activate(p, cfg.Key)
	binding := f.link(p, cfg.Key)
	f.expectNoMail()
	f.verifiedMember()
	f.call(f.member, "POST", "/api/account/identities/"+cfg.Key, 200, map[string]any{"action": "unlink", "binding": binding, "password": "member secret"}, nil)
	f.expectMail(box, "GitHub account unlinked")
	f.expectNoMail()
}
