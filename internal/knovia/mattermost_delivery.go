package knovia

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"time"
)

// One worker per approved alias under the process's exclusive workspace
// lock. A slow receiver cannot delay another connection, mail, or writes.
func (s *Server) runMattermost(ctx context.Context, key string) {
	tick := time.NewTicker(600 * time.Millisecond)
	defer tick.Stop()
	var nextReport time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for ctx.Err() == nil {
			if err := s.deliverNextMattermost(ctx, key); err != nil {
				if ctx.Err() == nil && !errors.Is(err, sql.ErrNoRows) && time.Now().After(nextReport) {
					// Never log driver diagnostics, aliases, usernames or messages.
					log.Print("Direct message queue processing failed")
					nextReport = time.Now().Add(time.Minute)
				}
				break
			}
		}
	}
}

type mattermostBatch struct {
	audit                    webhookAudit
	ids                      []int64
	recipient, text, version string
	revision                 int64
	delivery
}

func (s *Server) deliverNextMattermost(ctx context.Context, key string) error {
	hook := s.directHook(key)
	if hook == nil {
		return sql.ErrNoRows
	}
	hook.delivery.Lock()
	defer hook.delivery.Unlock()
	if hook != s.directHook(key) {
		return sql.ErrNoRows
	}
	var b mattermostBatch
	err := s.readers.QueryRowContext(ctx, `SELECT id,user_id,kind,alert_id,attempts,revision,version FROM mattermost_outbox
 WHERE key=?1 AND failed=0 AND due<=unixepoch()
 AND NOT EXISTS (SELECT 1 FROM mattermost_cooldowns WHERE key=?1 AND until>unixepoch())
 ORDER BY due,id LIMIT 1`, key).Scan(&b.id, &b.user, &b.kind, &b.alert, &b.attempts, &b.revision, &b.version)
	if err != nil {
		return err
	}
	// Wait for already-running writes, particularly revocations, before
	// taking a fresh snapshot. Never hold this transaction over HTTPS.
	if err = b.prepare(ctx, s, key); err != nil {
		if ctx.Err() == nil {
			_, delayErr := s.db.ExecContext(ctx, "UPDATE mattermost_outbox SET due=unixepoch()+60 WHERE id=? AND due<=unixepoch()", b.id)
			return errors.Join(err, delayErr)
		}
		return err
	}
	if len(b.ids) == 0 {
		return nil
	}
	var auditErr error
	result := webhookResult{status: "cancelled"}
	if b.recipient != "" {
		result = hook.sendDM(ctx, b.recipient, b.text)
		auditErr = b.audit.outcome(s.db, result)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = b.finish(tx, key, hook.name, result); err != nil {
		return err
	}
	return errors.Join(tx.Commit(), auditErr)
}

func (b *mattermostBatch) prepare(ctx context.Context, s *Server, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,alert_id FROM mattermost_outbox
 WHERE key=?1 AND user_id=?2 AND kind=?3 AND revision=?4 AND version=?5 AND failed=0 AND attempts=?8 AND (
 (id=?6 AND due<=unixepoch()) OR (kind='pageWatch' AND due<=unixepoch()) OR
 (kind='commentReply' AND alert_id IN (SELECT id FROM activity_alerts WHERE user_id=?2 AND kind='commentReply'
 AND request_id=(SELECT request_id FROM activity_alerts WHERE id=?7))
 AND (due<=unixepoch() OR (attempts=0 AND due=(SELECT created+2 FROM activity_alerts WHERE id=alert_id)))))`,
		key, b.user, b.kind, b.revision, b.version, b.id, b.alert, b.attempts)
	if err != nil {
		return err
	}
	defer rows.Close()
	var refs []int64
	for rows.Next() {
		var id, alert int64
		if err = rows.Scan(&id, &alert); err != nil {
			return err
		}
		b.ids = append(b.ids, id)
		refs = append(refs, alert)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if !slices.Contains(b.ids, b.id) {
		b.ids = nil
		return nil
	}
	if !slices.Contains(mattermostKinds, b.kind) {
		return nil
	}
	user := User{ID: b.user}
	var recipient, base string
	err = tx.QueryRow(`SELECT username,admin,coalesce((SELECT language FROM account_languages WHERE user_id=?1),
 (SELECT language FROM workspace_language WHERE singleton=1)),(SELECT base_url FROM smtp_settings WHERE singleton=1)
 FROM mattermost_active a JOIN users u ON a.user_id=u.id
 WHERE a.user_id=?1 AND key=?2 AND revision=?3 AND version=?4 AND ?5 IN(SELECT value FROM json_each(kinds))
 AND ?5 IN(SELECT value FROM json_each(approved)) AND (?5<>'personalQuota' OR personal)`, b.user, key, b.revision, b.version, b.kind).Scan(&recipient, &user.Admin, &user.lang, &base)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !s.directHook(key).allowedRecipient(tx, recipient) {
		return nil
	}
	matches := "id IN (SELECT value FROM json_each(?5))"
	if b.kind == "pageWatch" {
		matches = "(" + matches + ` OR (detail='import' AND request IN (SELECT batch FROM page_watch_digests WHERE user_id=?1 AND batch<>0 AND id IN (SELECT value FROM json_each(?5)))))`
	}
	items, err := queryNotifications(ctx, tx, user, false, false, 0, " WHERE kind=?4 AND "+matches, b.kind, mmJSON(refs))
	if err != nil {
		return err
	}
	for _, item := range items {
		if !mailStillRelevant(tx, user, item) {
			continue
		}
		space := item.Space
		if item.Kind == "shareInvite" {
			if err = tx.QueryRow("SELECT space_id FROM external_shares WHERE id=?", item.Request).Scan(&space); err != nil {
				return err
			}
		}
		if item.Kind != "personalQuota" {
			if space <= 0 {
				continue
			}
			if item.Kind == "spaceUpdate" {
				ok, err := ordinarySpaceUpdate(tx, user, item)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			} else if _, _, err := spaceAccess(tx, user, space); err != nil {
				continue
			}
			var approved bool
			err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM mattermost_spaces WHERE key=?1 AND id=?2)
 AND EXISTS(SELECT 1 FROM mattermost_outbox WHERE space_id=?2 AND id IN(SELECT value FROM json_each(?3)))`, key, space, mmJSON(b.ids)).Scan(&approved)
			if err != nil {
				return err
			}
			if !approved {
				continue
			}
		} else if space != 0 {
			continue
		}
		b.recipient = recipient
		b.text = user.lang.text("你有一条新通知。")
		if validSignupOrigin(base) {
			b.text += "\n" + base + s.basePath + "/?notifications=1"
		}
		// A crash or failed result write after POST is ambiguous. Reserve the
		// whole batch and its retry budget before releasing the writer.
		if _, err = tx.Exec(`UPDATE mattermost_outbox SET attempts=attempts+1,due=unixepoch()+?1,failed=(?1=0)
 WHERE id IN (SELECT value FROM json_each(?2))`, b.retryDelay(), mmJSON(b.ids)); err != nil {
			return err
		}
		b.audit = s.directHook(key).audit(key, 0, 0, "mattermost.delivery", "connection")
		if err = b.audit.record(tx, "attempted"); err != nil {
			return err
		}
		return tx.Commit()
	}
	return nil
}

// attempts is the number of earlier sends in this batch. A zero delay
// leaves the final attempt for manual retry if its result is lost.
func (b mattermostBatch) retryDelay() int64 {
	delays := [...]int64{60, 300, 1800}
	if b.attempts >= len(delays) {
		return 0
	}
	return delays[b.attempts]
}

// Only these three updates address nonmembers. Recheck the invitation
// or the resulting visibility, even if the recipient's role has changed.
func ordinarySpaceUpdate(tx *sql.Tx, user User, item notification) (bool, error) {
	var visibility string
	switch item.Detail {
	case "邀请你加入空间":
	case "空间已开放，可自行加入":
		visibility = "open"
	case "空间已转为私有，申请已结束":
		visibility = "private"
	default:
		return false, nil
	}
	var eligible bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM active_spaces s JOIN space_profiles p ON p.space_id=s.id
 WHERE s.id=?1 AND EXISTS(SELECT 1 FROM active_managers WHERE space_id=?1)
 AND NOT EXISTS(SELECT 1 FROM space_memberships WHERE space_id=?1 AND user_id=?2)
 AND NOT EXISTS(SELECT 1 FROM space_bans WHERE space_id=?1 AND user_id=?2)
 AND (p.visibility=?3 OR (?3='' AND EXISTS(SELECT 1 FROM space_requests
 WHERE space_id=?1 AND user_id=?2 AND kind='invite'))))`, item.Space, user.ID, visibility).Scan(&eligible)
	return eligible, err
}

func (b mattermostBatch) finish(tx *sql.Tx, key, name string, result webhookResult) error {
	if err := limitMattermost(tx, key, result); err != nil {
		return err
	}
	ids := mmJSON(b.ids)
	var err error
	switch result.status {
	case "retry", "unknown":
		if delay := b.retryDelay(); delay > 0 {
			_, err = tx.Exec(`UPDATE mattermost_outbox SET due=unixepoch()+?
 WHERE id IN(SELECT value FROM json_each(?))`, max(delay, result.after), ids)
		} else {
			result.status = "failed"
		}
	case "recipient":
		err = rejectMattermostRecipient(tx, b.version)
	case "connection":
		return rejectMattermostConnection(tx, key, name, b.revision)
	default:
		_, err = tx.Exec("DELETE FROM mattermost_outbox WHERE id IN(SELECT value FROM json_each(?))", ids)
	}
	if err != nil || result.status == "cancelled" {
		return err
	}
	if _, err = tx.Exec(`UPDATE mattermost_bindings SET result=?,updated=unixepoch() WHERE version=? AND enabled=1 AND verified_until>unixepoch()`, result.status, b.version); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE mattermost_connections SET result=?,updated=unixepoch() WHERE key=? AND revision=?`, result.status, key, b.revision)
	return err
}

// Permission writers run this before commit, so a later re-grant cannot
// resurrect deferred or exhausted work. The space index bounds the read even
// on a large workspace. Watch digests use pruneWatchDeliveries separately.
func pruneMattermostAccess(tx *sql.Tx, space int64) error {
	condition := "o.space_id>0"
	var args []any
	if space != 0 {
		condition = "o.space_id=?"
		args = []any{space}
	}
	rows, err := tx.Query(`SELECT o.user_id,u.admin,o.kind,json_group_array(o.alert_id)
 FROM mattermost_outbox o JOIN users u ON u.id=o.user_id
 WHERE `+condition+` AND o.kind<>'pageWatch' GROUP BY o.user_id,o.kind`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		user       User
		kind, refs string
	}
	var batches []pending
	for rows.Next() {
		var p pending
		if err = rows.Scan(&p.user.ID, &p.user.Admin, &p.kind, &p.refs); err != nil {
			return err
		}
		batches = append(batches, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range batches {
		items, err := queryNotifications(context.Background(), tx, p.user, false, false, 0,
			" WHERE kind=?4 AND id IN (SELECT value FROM json_each(?5))", p.kind, p.refs)
		if err != nil {
			return err
		}
		var keep []int64
		for _, item := range items {
			if mailStillRelevant(tx, p.user, item) {
				keep = append(keep, item.ID)
			}
		}
		if _, err = tx.Exec(`DELETE FROM mattermost_outbox WHERE user_id=? AND kind=?
 AND alert_id IN (SELECT value FROM json_each(?)) AND alert_id NOT IN (SELECT value FROM json_each(?))`, p.user.ID, p.kind, p.refs, mmJSON(keep)); err != nil {
			return err
		}
	}
	return nil
}

// Both test sends and normal deliveries share this deadline. It survives
// restarts and is dropped with the operator's destination on rotation.
func limitMattermost(tx *sql.Tx, key string, res webhookResult) error {
	if !res.limited {
		return nil
	}
	after := res.after
	if after <= 0 {
		after = 60
	}
	_, err := tx.Exec(`INSERT INTO mattermost_cooldowns VALUES(?,unixepoch()+?)
 ON CONFLICT(key) DO UPDATE SET until=max(until,excluded.until)`, key, after)
	return err
}

func rejectMattermostConnection(tx *sql.Tx, key, name string, revision int64) error {
	res, err := tx.Exec(`UPDATE mattermost_connections SET enabled=0,tested=0,revision=revision+1,result='connection',updated=unixepoch()
 WHERE key=? AND revision=? AND enabled=1`, key, revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if _, err = tx.Exec("DELETE FROM mattermost_checks WHERE key=?", key); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mattermost_bindings SET enabled=0,verified_until=0,result='revoked',updated=unixepoch() WHERE key=?`, key); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO activity_alerts(user_id,kind,title,detail)
 SELECT id,'mattermostFailure',?,? FROM users WHERE admin AND id NOT IN (SELECT user_id FROM suspended_users)`, name, key)
	return err
}

func rejectMattermostRecipient(tx *sql.Tx, version string) error {
	_, err := tx.Exec(`UPDATE mattermost_bindings SET enabled=0,verified_until=0,result='recipient',updated=unixepoch()
 WHERE version=? AND verified_until>0`, version)
	return err
}
