package knovia

import (
	"slices"
	"strings"
	"testing"
)

const channelsPath = "/api/account/notification-channels"

type testChannels struct {
	Revision                                               string
	MailConfigured, MailEnabled, DirectEnabled             bool
	MailKinds, DirectKinds, AvailableMail, AvailableDirect []string
}

func (f *mmFixture) channels() testChannels {
	f.t.Helper()
	var state testChannels
	f.request(f.member, "GET", channelsPath, 200, nil, &state)
	return state
}

func (f *mmFixture) saveChannels(c testChannels, status int) testChannels {
	f.t.Helper()
	var next testChannels
	f.request(f.member, "PUT", channelsPath, status, map[string]any{
		"revision": c.Revision, "mailEnabled": c.MailEnabled, "mailKinds": c.MailKinds,
		"directEnabled": c.DirectEnabled, "directKinds": c.DirectKinds,
	}, &next)
	return next
}

// Queue assertions need a configured relay with the background sender stopped.
func (f *fixture) configureQueuedMail() {
	f.t.Helper()
	f.app.stopHistory()
	<-f.app.mailDone
	f.configureAccountMail()
}

func TestNotificationChannelsLegacyAndSecurity(t *testing.T) {
	f := mmSetup(t)
	f.configureAccountMail()
	f.authorize()
	const legacy = "/api/account/notification-preferences"
	f.request(f.member, "PUT", legacy, 200, map[string]bool{"emailMentions": true, "emailReviewRequests": true}, nil)
	c := f.channels()
	if !c.MailEnabled || c.DirectEnabled || len(c.MailKinds) != 4 || !slices.Contains(c.MailKinds, "reviewBlocked") || slices.Contains(c.AvailableMail, "spaceDeletion") || slices.Contains(c.AvailableMail, "pageAccessRequest") || !slices.Contains(c.AvailableDirect, "mention") || slices.Contains(c.AvailableDirect, "pageTask") {
		t.Fatal(c)
	}
	old := c
	c.MailKinds = []string{"reviewInvite"}
	c.DirectKinds = []string{"mention", "commentReply"}
	c = f.saveChannels(c, 200)
	f.saveChannels(old, 409)
	f.request(f.member, "PUT", legacy, 200, map[string]bool{"emailMentions": false}, nil)
	if c = f.channels(); !slices.Equal(c.MailKinds, []string{"reviewInvite"}) || len(c.DirectKinds) != 2 {
		t.Fatal(c)
	}
	c.DirectEnabled = true
	f.saveChannels(c, 400)
	c.DirectEnabled = false
	for _, kind := range []string{"signupApproval", "identityLinked", "spaceQuota", "apiCreated", "unknown"} {
		c.MailKinds = []string{kind}
		f.saveChannels(c, 400)
	}
	f.exec("INSERT INTO notification_email_events VALUES(2,'identityLinked'); INSERT INTO notification_outbox(user_id,kind,alert_id,due) VALUES(2,'identityLinked',99,unixepoch()+3600)")
	c = f.channels()
	c.MailEnabled = false
	f.saveChannels(c, 200)
	f.count("notification_outbox WHERE kind='identityLinked'", 1)
	f.exec("INSERT INTO notification_outbox(user_id,kind,alert_id,due) VALUES(2,'identityLinked',100,unixepoch()+3600)")
	f.count("notification_outbox WHERE kind='identityLinked'", 2)
}

func TestNotificationChannelsRouting(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.configureQueuedMail()
	p := f.page(1, 0, "Restricted title")
	c := f.channels()
	c.DirectKinds = []string{"commentResolved", "pageTask"}
	f.saveChannels(c, 400)
	c.DirectKinds = []string{"commentResolved"}
	f.saveChannels(c, 200)
	// Older clients could save drafts before a connection was authorized.
	f.exec(`UPDATE notification_channel_settings SET direct_draft='["commentResolved","pageTask"]' WHERE user_id=2`)
	if draft := f.channels(); !slices.Equal(draft.DirectKinds, []string{"commentResolved"}) {
		t.Fatal(draft)
	}
	f.verify(f.member, mmMemberPath, "@alice")
	c = f.channels()
	if c.DirectEnabled || !slices.Equal(c.DirectKinds, []string{"commentResolved"}) || slices.Contains(c.AvailableDirect, "pageTask") {
		t.Fatal(c)
	}
	c.MailEnabled = true
	c.DirectEnabled = true
	c.MailKinds = []string{"commentResolved", "commentReopened"}
	c.DirectKinds = []string{"commentResolved", "commentReply"}
	c = f.saveChannels(c, 200)
	for _, k := range []string{"commentResolved", "commentReopened", "commentReply", "spaceMember"} {
		f.exec("INSERT INTO activity_alerts(user_id,actor_id,page_id,kind) VALUES(2,1,?,?)", p.ID, k)
	}
	f.count("activity_alerts WHERE user_id=2 AND page_id IS NOT NULL", 4)
	f.count("notification_outbox WHERE user_id=2", 2)
	f.count("mattermost_outbox WHERE user_id=2", 2)
	f.count("notification_outbox WHERE kind IN ('commentResolved','commentReopened')", 2)
	f.count("mattermost_outbox WHERE kind IN ('commentResolved','commentReply')", 2)
	bad := c
	bad.MailEnabled = false
	bad.DirectKinds = []string{"pageTask"}
	f.saveChannels(bad, 400)
	f.count("notification_outbox WHERE user_id=2", 2)
	c.MailEnabled = false
	c = f.saveChannels(c, 200)
	f.count("mattermost_outbox WHERE user_id=2", 2)
	f.exec("INSERT INTO activity_alerts(user_id,actor_id,page_id,kind) VALUES(2,1,?,'commentResolved')", p.ID)
	f.count("mattermost_outbox WHERE user_id=2", 3)
	f.count("notification_outbox WHERE user_id=2", 0)
	c.DirectEnabled = false
	c = f.saveChannels(c, 200)
	f.exec("INSERT INTO activity_alerts(user_id,actor_id,page_id,kind) VALUES(2,1,?,'commentResolved')", p.ID)
	f.count("notification_outbox WHERE user_id=2", 0)
	f.count("mattermost_outbox WHERE user_id=2", 0)
	if len(c.MailKinds) != 2 || len(c.DirectKinds) != 2 {
		t.Fatal(c)
	}
	c.MailEnabled = true
	c.DirectEnabled = true
	c = f.saveChannels(c, 200)
	f.count("notification_outbox WHERE user_id=2", 0)
	f.count("mattermost_outbox WHERE user_id=2", 0)
	f.exec("UPDATE mattermost_connections SET revision=revision+1 WHERE key='hq'")
	f.saveChannels(c, 409)
}

func TestNotificationChannelsActualDeliveries(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	in := f.mmApproval()
	in["kinds"] = []string{"pageTask", "commentResolved"}
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, in, nil)
	f.verify(f.member, mmMemberPath, "@alice")
	mail := f.configureAccountMail()
	c := f.channels()
	c.DirectEnabled = true
	c.DirectKinds = []string{"pageTask"}
	c.MailKinds = []string{"commentResolved"}
	f.saveChannels(c, 200)
	p := f.page(1, 0, "Confidential")
	f.request(f.admin, "PUT", p.api(), 200, taskInput(p, taskHTML, 2), &p)
	f.count("mattermost_outbox WHERE kind='pageTask'", 1)
	f.count("notification_outbox WHERE kind='pageTask'", 0)
	f.deliver()
	if text := f.message("@alice"); !strings.HasPrefix(text, "You have a new notification.") || strings.Contains(text, p.Title) {
		t.Fatal(text)
	}
	f.exec("INSERT INTO activity_alerts(user_id,actor_id,page_id,kind) VALUES(2,1,?,'commentResolved')", p.ID)
	assertNotificationMail(t, mail, "user@example.test", "?notice=commentResolved-")
	f.count("mattermost_outbox WHERE kind='commentResolved'", 0)
	f.count("activity_alerts WHERE user_id=2 AND seen=0 AND kind IN ('pageTask','commentResolved')", 2)
}

func TestNotificationChannelsNewConnectionDefaults(t *testing.T) {
	f := mmSetup(t)
	var before struct{ Connections []mmAdminSettings }
	f.request(f.admin, "GET", mmAdminPath, 200, nil, &before)
	for _, item := range before.Connections {
		if item.Enabled || item.Personal || !slices.Equal(item.Kinds, spaceDirectKinds) || slices.Contains(item.Kinds, "personalQuota") {
			t.Fatal(item)
		}
	}
	f.authorize()
	f.configure()
	var after struct{ Connections []mmAdminSettings }
	f.request(f.admin, "GET", mmAdminPath, 200, nil, &after)
	for _, item := range after.Connections {
		if item.Key == "hq" && !slices.Equal(item.Kinds, f.mmApproval()["kinds"].([]string)) {
			t.Fatal("overwrote existing permissions", item)
		}
	}
}

func TestNotificationChannelsUnavailableMail(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	c := f.channels()
	if c.MailConfigured || c.MailEnabled || c.AvailableMail == nil || len(c.AvailableMail) != 0 {
		t.Fatal(c)
	}
	bad := c
	bad.MailKinds = []string{"mention"}
	f.saveChannels(bad, 400)
	bad = c
	bad.MailEnabled = true
	f.saveChannels(bad, 400)
	f.request(f.member, "PUT", "/api/account/notification-preferences", 400, map[string]bool{"emailMentions": true}, nil)
	f.configureAccountMail()
	f.saveChannels(c, 409)
	c = f.channels()
	c.MailKinds = []string{"mention", "commentReply"}
	c = f.saveChannels(c, 200)
	f.exec("UPDATE smtp_settings SET base_url=''")
	f.saveChannels(c, 409)
	c = f.channels()
	if c.MailEnabled || len(c.MailKinds) != 0 || len(c.AvailableMail) != 0 {
		t.Fatal(c)
	}
	c.DirectKinds = []string{"mention"}
	f.saveChannels(c, 200)
	f.exec("UPDATE smtp_settings SET base_url='https://docs.example.test'")
	c = f.channels()
	if !c.MailEnabled || !slices.Equal(c.MailKinds, []string{"mention", "commentReply"}) || !slices.Equal(c.DirectKinds, []string{"mention"}) {
		t.Fatal(c)
	}
}

func TestNotificationChannelsUnboundGrants(t *testing.T) {
	f := mmSetup(t)
	f.configureAccountMail()
	c := f.channels()
	if c.AvailableDirect == nil || len(c.AvailableDirect) != 0 || len(c.DirectKinds) != 0 {
		t.Fatal(c)
	}
	c.DirectKinds = []string{"mention"}
	f.saveChannels(c, 400)
	f.authorize()
	f.saveChannels(c, 409)
	c = f.channels()
	if !slices.Contains(c.AvailableDirect, "mention") || slices.Contains(c.AvailableDirect, "pageTask") {
		t.Fatal(c)
	}
	f.exec(`UPDATE mattermost_connections SET tested=1,enabled=1,personal=1,kinds='["personalQuota"]' WHERE key='branch'`)
	var account directAccount
	f.request(f.member, "GET", mmMemberPath, 200, nil, &account)
	if len(account.Connections) != 1 || account.Connections[0].Key != "hq" {
		t.Fatal(account)
	}
	f.exec("INSERT INTO mattermost_members VALUES('branch',2)")
	f.saveChannels(c, 409)
	c = f.channels()
	if len(c.AvailableDirect) != 0 {
		t.Fatal("no single destination for an unbound draft", c)
	}
	c.DirectKinds = []string{"personalQuota"}
	f.saveChannels(c, 400)
	f.verify(f.member, mmMemberPath, "@alice")
	c = f.channels()
	if !slices.Contains(c.AvailableDirect, "mention") {
		t.Fatal(c)
	}
	f.exec("DELETE FROM group_users WHERE user_id=2")
	f.saveChannels(c, 409)
	c = f.channels()
	if c.DirectEnabled || !slices.Equal(c.AvailableDirect, []string{"personalQuota"}) {
		t.Fatal(c)
	}
	c.DirectKinds = []string{"mention"}
	f.saveChannels(c, 400)
}

func TestNotificationChannelsLostConnectionDoesNotBlockMail(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.configureAccountMail()
	c := f.channels()
	f.exec("UPDATE mattermost_connections SET enabled=0 WHERE key='hq'")
	f.saveChannels(c, 409)
	c = f.channels()
	if c.DirectEnabled || len(c.AvailableDirect) != 0 || len(c.DirectKinds) != 0 {
		t.Fatal(c)
	}
	var recipient directAccount
	f.request(f.member, "GET", mmMemberPath, 200, nil, &recipient)
	if recipient.Key != "" || recipient.Verified || recipient.Username != "" || len(recipient.Connections) != 0 {
		t.Fatal(recipient)
	}
	c.MailKinds = []string{"mention"}
	f.saveChannels(c, 200)
}

func TestNotificationChannelsDisabledGrantPreview(t *testing.T) {
	f := mmSetup(t)
	f.verify(f.admin, mmAdminPath+"/hq", "@admin.test")
	f.exec("INSERT INTO groups(id,name) VALUES(1,'engineering'); INSERT INTO group_users VALUES(1,1)")
	change := f.mmApproval()
	change["action"], change["enabled"] = "preview", false
	change["spaces"], change["personal"], change["kinds"] = []int{}, false, []string{"mention"}
	var preview struct{ Members, GrantedMembers int }
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, change, &preview)
	if preview.GrantedMembers != 1 || preview.Members != 0 {
		t.Fatal("preview must distinguish grants from usable connections", preview)
	}
	f.count("mattermost_members", 0)
	change["action"] = "save"
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, change, nil)
	var state struct {
		testChannels
		Direct struct {
			InactiveGrant bool
			Connections   []directConnection
		}
	}
	f.request(f.admin, "GET", channelsPath, 200, nil, &state)
	if !state.Direct.InactiveGrant || len(state.Direct.Connections) != 0 || len(state.AvailableDirect) != 0 || state.DirectEnabled {
		t.Fatal(state)
	}
	f.request(f.member, "GET", channelsPath, 200, nil, &state)
	if state.Direct.InactiveGrant || len(state.Direct.Connections) != 0 {
		t.Fatal("user outside the scope learned about the disabled connection", state)
	}
	f.exec("INSERT INTO group_users VALUES(1,2)")
	f.request(f.member, "GET", channelsPath, 200, nil, &state)
	if !state.Direct.InactiveGrant || len(state.Direct.Connections) != 0 {
		t.Fatal("member should see pending group access", state)
	}
	change["revision"], change["enabled"] = f.revision(), true
	f.request(f.admin, "POST", mmAdminPath+"/hq", 400, change, nil)
	change["spaces"], change["action"] = []int{1}, "preview"
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, change, &preview)
	if preview.GrantedMembers != 2 || preview.Members != 2 {
		t.Fatal(preview)
	}
	change["action"] = "save"
	f.request(f.admin, "POST", mmAdminPath+"/hq", 200, change, nil)
	f.request(f.admin, "GET", channelsPath, 200, nil, &state)
	if state.Direct.InactiveGrant || len(state.Direct.Connections) != 1 || !slices.Equal(state.AvailableDirect, []string{"mention"}) || state.DirectEnabled {
		t.Fatal(state)
	}
	f.quiet()
}
