package knovia

import (
	"slices"
	"strings"
	"testing"
)

const channelsPath = "/api/account/notification-channels"

type testChannels struct {
	Revision                                               string
	MailEnabled, DirectEnabled                             bool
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

func TestNotificationChannelsLegacyAndSecurity(t *testing.T) {
	f := mmSetup(t)
	const legacy = "/api/account/notification-preferences"
	f.request(f.member, "PUT", legacy, 200, map[string]bool{"emailMentions": true, "emailReviewRequests": true}, nil)
	c := f.channels()
	if !c.MailEnabled || c.DirectEnabled || len(c.MailKinds) != 4 || !slices.Contains(c.MailKinds, "reviewBlocked") || slices.Contains(c.AvailableMail, "spaceDeletion") || slices.Contains(c.AvailableMail, "pageAccessRequest") || !slices.Contains(c.AvailableDirect, "pageTask") {
		t.Fatal(c)
	}
	old := c
	c.MailKinds = []string{"reviewInvite"}
	c.DirectKinds = []string{"mention", "pageTask"}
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
	p := f.page(1, 0, "Restricted title")
	c := f.channels()
	c.DirectKinds = []string{"commentResolved", "pageTask"}
	f.saveChannels(c, 200)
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
