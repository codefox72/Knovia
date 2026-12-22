package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

// The inbox is unconditional. Channel settings affect only future external deliveries.
// Keep using existing subscriptions so upgrading neither backfills nor opts anyone in.
type channelSelection struct {
	Revision      string   `json:"revision"`
	MailEnabled   bool     `json:"mailEnabled"`
	MailKinds     []string `json:"mailKinds"`
	DirectEnabled bool     `json:"directEnabled"`
	DirectKinds   []string `json:"directKinds"`
}

type notificationChannels struct {
	channelSelection
	Email           string        `json:"email"`
	MailConfigured  bool          `json:"mailConfigured"`
	Kinds           []string      `json:"kinds"`
	AvailableMail   []string      `json:"availableMail"`
	AvailableDirect []string      `json:"availableDirect"`
	MailOnly        []string      `json:"mailOnly"`
	Direct          directAccount `json:"direct"`
}

func (s *Server) notificationChannels(w http.ResponseWriter, r *http.Request, u User) error {
	update := r.Method == http.MethodPut
	var in channelSelection
	if update {
		if err := readMattermost(w, r, &in); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	c, err := s.readChannels(tx, u.ID)
	if err != nil {
		return err
	}
	if update {
		if in.Revision != c.Revision {
			return problem{409, "通知偏好或授权已变化，请刷新后重试"}
		}
		if in.MailKinds == nil || in.DirectKinds == nil ||
			!mmValidKinds(in.MailKinds, c.AvailableMail) || (in.MailEnabled && !c.MailConfigured) ||
			!mmValidKinds(in.DirectKinds, c.AvailableDirect) || (in.DirectEnabled && !c.Direct.Verified) {
			return problem{400, "请检查通知类型和接收渠道"}
		}
		if err = s.saveChannels(tx, u.ID, c, in); err != nil {
			return err
		}
		c, err = s.readChannels(tx, u.ID)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, c)
	return nil
}

// Intersect in catalog order so selecting the same set in a different order
// does not invalidate existing deliveries.
func selectedKinds(available, selected []string) []string {
	out := []string{}
	for _, kind := range available {
		if slices.Contains(selected, kind) {
			out = append(out, kind)
		}
	}
	return out
}

func (s *Server) readChannels(tx *sql.Tx, id int64) (notificationChannels, error) {
	var c notificationChannels
	var manager, admin, mention, deletion bool
	var subscriptions, draft string
	err := tx.QueryRow(`SELECT u.email,u.admin,EXISTS(SELECT 1 FROM active_managers m JOIN active_spaces a ON a.id=m.space_id WHERE m.user_id=u.id),
 s.host<>'' AND s.sender<>'' AND s.base_url<>'',coalesce(p.mentions,0),coalesce(p.space_deletions,0),
 coalesce(c.mail_enabled,1),coalesce(c.direct_draft,'[]'),
 (SELECT json_group_array(kind) FROM notification_email_events WHERE user_id=u.id)
 FROM users u CROSS JOIN smtp_settings s LEFT JOIN notification_email_preferences p ON p.user_id=u.id
 LEFT JOIN notification_channel_settings c ON c.user_id=u.id WHERE u.id=? AND s.singleton=1`, id).
		Scan(&c.Email, &admin, &manager, &c.MailConfigured, &mention, &deletion, &c.MailEnabled, &draft, &subscriptions)
	if err != nil {
		return c, err
	}
	c.Direct, err = s.directAccount(tx, id)
	if err != nil {
		return c, err
	}

	for _, kind := range mattermostKinds {
		if !manager && (kind == "spaceQuota" || kind == "pageAccessRequest") {
			continue
		}
		c.Kinds = append(c.Kinds, kind)
	}
	c.MailOnly = []string{"spaceTrashed", "spacePurged", "spaceDeletionCancelled"}
	if manager || admin {
		c.MailOnly = append(c.MailOnly, "groupHookFailure")
	}
	if admin {
		c.MailOnly = append(c.MailOnly, "spaceDeletion", "signupApproval", "backupFailure", "providerFailure", "mattermostFailure")
	}
	c.Kinds = append(c.Kinds, c.MailOnly...)
	// Keep the role-specific catalog visible even when neither service is available.
	c.AvailableMail = []string{}
	if c.MailConfigured {
		c.AvailableMail = c.Kinds
	} else {
		c.MailEnabled = false
	}
	var mail, direct []string
	if err = json.Unmarshal([]byte(subscriptions), &mail); err != nil {
		return c, err
	}
	if mention {
		mail = append(mail, "mention")
	}
	if deletion {
		mail = append(mail, "spaceDeletion")
	}
	c.MailKinds = selectedKinds(c.AvailableMail, mail)

	// Drafts are meaningful only when there is a single authorized destination.
	// Never combine permissions from different connections.
	var target directConnection
	if c.Direct.Verified {
		for _, conn := range c.Direct.Connections {
			if conn.Key == c.Direct.Key {
				target = conn
				break
			}
		}
		if target.Key == "" {
			return c, changedMattermost
		}
		direct = c.Direct.Kinds
		c.DirectEnabled = c.Direct.Enabled
	} else if len(c.Direct.Connections) == 1 {
		target = c.Direct.Connections[0]
		if err = json.Unmarshal([]byte(draft), &direct); err != nil {
			return c, err
		}
	}
	c.AvailableDirect = selectedKinds(c.Kinds, target.Kinds)
	c.DirectKinds = selectedKinds(c.AvailableDirect, direct)
	// Exclude volatile delivery status. Bind the edit to this user, recipient,
	// authorization, and set of preferences even across separate browser tabs.
	c.Revision = impactToken(id, c.Email, c.channelSelection, c.Kinds, c.MailConfigured,
		c.Direct.Connections, c.Direct.InactiveGrant, c.Direct.version, c.Direct.Verified, target.Key, target.revision)
	return c, nil
}

func (s *Server) saveChannels(tx *sql.Tx, id int64, c notificationChannels, in channelSelection) error {
	if c.MailConfigured {
		if err := saveMailPreferences(tx, id, c, in); err != nil {
			return err
		}
	}
	if !c.Direct.Verified {
		if len(c.AvailableDirect) == 0 {
			return nil
		}
		_, err := tx.Exec(`INSERT INTO notification_channel_settings(user_id,direct_draft) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET direct_draft=excluded.direct_draft`, id, mmJSON(in.DirectKinds))
		return err
	}
	d := c.Direct
	kinds := selectedKinds(c.AvailableDirect, in.DirectKinds)
	if c.DirectEnabled == in.DirectEnabled && slices.Equal(c.DirectKinds, kinds) {
		return nil
	}
	hook := s.directHook(d.Key)
	if hook == nil || !hook.allowedRecipient(tx, hook.normalizeDM(d.Username)) {
		return changedMattermost
	}
	res, err := tx.Exec(`UPDATE mattermost_bindings SET enabled=?,kinds=?,result='',updated=unixepoch()
 WHERE user_id=? AND version=? AND verified_until>unixepoch()`, in.DirectEnabled, mmJSON(kinds), id, d.version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return changedMattermost
	}
	if _, err = tx.Exec(`DELETE FROM mattermost_outbox WHERE user_id=? AND kind NOT IN (SELECT value FROM json_each(?))`, id, mmJSON(kinds)); err != nil {
		return err
	}
	return hook.audit(d.Key, id, 0, "mattermost.save", "account").record(tx, "success")
}

func saveMailPreferences(tx *sql.Tx, id int64, c notificationChannels, in channelSelection) error {
	if _, err := tx.Exec(`INSERT INTO notification_channel_settings(user_id,mail_enabled) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET mail_enabled=excluded.mail_enabled`, id, in.MailEnabled); err != nil {
		return err
	}
	if !in.MailEnabled {
		if _, err := tx.Exec(`DELETE FROM notification_outbox WHERE user_id=? AND kind NOT IN ('identityLinked','identityUnlinked','providerDisabled')`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO notification_email_preferences(user_id,mentions,space_deletions) VALUES(?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET mentions=excluded.mentions,space_deletions=excluded.space_deletions`,
		id, slices.Contains(in.MailKinds, "mention"), slices.Contains(in.MailKinds, "spaceDeletion")); err != nil {
		return err
	}
	for _, k := range c.AvailableMail {
		selected := slices.Contains(in.MailKinds, k)
		if k == "mention" || k == "spaceDeletion" || selected == slices.Contains(c.MailKinds, k) {
			continue
		}
		q := "DELETE FROM notification_email_events WHERE user_id=? AND kind=?"
		if selected {
			q = "INSERT INTO notification_email_events(user_id,kind) VALUES(?,?)"
		}
		if _, err := tx.Exec(q, id, k); err != nil {
			return err
		}
	}
	return nil
}
