package knovia

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"
)

// Single workspace owner, one paced worker per operator alias. Probes and
// sends serialize on that alias only. No database lock survives the claim.
func (s *Server) runGroupHook(ctx context.Context, key string) {
	tick := time.NewTicker(600 * time.Millisecond)
	defer tick.Stop()
	var nextReport time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			err := s.deliverGroup(ctx, key)
			if err != nil && ctx.Err() == nil && !errors.Is(err, sql.ErrNoRows) && time.Now().After(nextReport) {
				// Do not include driver diagnostics, endpoint identifiers or payloads.
				log.Print("group webhook queue processing failed")
				nextReport = time.Now().Add(time.Minute)
			}
		}
	}
}

type groupAttempt struct {
	groupEvent
	audit                         webhookAudit
	id, space, revision, approval int64
	attempts, retries             int
	lang                          language
	template, channel             string
}

func (s *Server) deliverGroup(ctx context.Context, key string) error {
	var a groupAttempt
	err := s.readers.QueryRowContext(ctx, `SELECT o.id FROM group_outbox o JOIN group_hooks h USING(key)
 WHERE o.key=? AND o.failed=0 AND o.due<=unixepoch() AND h.cooldown<=unixepoch() ORDER BY o.due,o.id LIMIT 1`, key).Scan(&a.id)
	if err != nil {
		return err
	}
	h := s.groupHook(key)
	if h == nil {
		return sql.ErrNoRows
	}
	h.delivery.Lock()
	defer h.delivery.Unlock()
	if h != s.groupHook(key) {
		return sql.ErrNoRows
	}
	ok, err := a.claim(ctx, s, key)
	if err != nil || !ok {
		return err
	}
	start := time.Now()
	result := h.send(ctx, a.groupEvent, a.lang, a.template, a.channel)
	duration := time.Since(start).Milliseconds()
	auditErr := a.audit.outcome(s.db, result)
	if err = s.recordGroupCooldown(key, h, result); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A revocation or reconfiguration while waiting for the receiver wins.
	var current bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM group_ready WHERE id=? AND revision=? AND approval=? AND attempts=?)`, a.id, a.revision, a.approval, a.attempts).Scan(&current); err != nil {
		return err
	}
	if !current {
		// An approval can change without removing this subscription. Finalize
		// only the stale attempt, or its crash deadline would trigger a duplicate.
		if _, err = tx.Exec("DELETE FROM group_outbox WHERE id=? AND revision=? AND attempts=?", a.id, a.revision, a.attempts); err != nil {
			return err
		}
	} else if err = a.finish(tx, key, result, duration); err != nil {
		return err
	}
	return errors.Join(tx.Commit(), auditErr)
}

func (a *groupAttempt) claim(ctx context.Context, s *Server, key string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var base, override, fallback string
	err = tx.QueryRow(`SELECT event,kind,created,space_id,revision,approval,attempts,retries,language,template,
 (SELECT base_url FROM smtp_settings WHERE singleton=1),
 (SELECT channel FROM group_subscriptions WHERE id=r.subscription),
 (SELECT default_channel FROM group_hooks WHERE key=r.key)
 FROM group_ready r WHERE id=? AND key=?`, a.id, key).Scan(&a.ID, &a.Kind, &a.Time, &a.space, &a.revision, &a.approval, &a.attempts, &a.retries, &a.lang, &a.template, &base, &override, &fallback)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = tx.Exec("DELETE FROM group_outbox WHERE id=?", a.id); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	a.channel = effectiveChannel(override, fallback)
	if a.template == "standard" && validSignupOrigin(base) {
		a.Link = base + s.basePath + "/"
	}
	// A crash after POST is ambiguous. Retain the same event ID for recovery.
	err = tx.QueryRow(`UPDATE group_outbox SET attempts=attempts+1,due=unixepoch()+60 WHERE id=? AND failed=0 AND due<=unixepoch()
 AND EXISTS(SELECT 1 FROM group_hooks WHERE key=? AND cooldown<=unixepoch()) RETURNING attempts`, a.id, key).Scan(&a.attempts)
	if err != nil {
		return false, err
	}
	a.audit = s.groupHook(key).audit(key, 0, a.space, "groupHook.delivery", "connection")
	if err = a.audit.record(tx, "attempted"); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (a groupAttempt) finish(tx *sql.Tx, key string, res webhookResult, duration int64) error {
	var err error
	switch res.status {
	case "sent":
		_, err = tx.Exec("DELETE FROM group_outbox WHERE id=?", a.id)
	case "retry", "unknown":
		delays := []int64{60, 300, 1800}
		if a.attempts <= a.retries && a.attempts <= len(delays) {
			_, err = tx.Exec("UPDATE group_outbox SET due=unixepoch()+? WHERE id=?", max(res.after, delays[a.attempts-1]), a.id)
		} else {
			res.status = "failed"
			_, err = tx.Exec("UPDATE group_outbox SET failed=1 WHERE id=?", a.id)
		}
	case "connection":
		// A bad channel must not take unrelated spaces offline.
		if a.channel != "" {
			_, err = tx.Exec("UPDATE group_subscriptions SET retest=1,enabled=0,revision=revision+1 WHERE key=? AND space_id=?", key, a.space)
			break
		}
		// A permanent receiver error affects the whole operator destination.
		// Keep its approvals visible so managers can diagnose and test again.
		if _, err = tx.Exec(`UPDATE group_hooks SET result='connection',updated=unixepoch() WHERE key=?`, key); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO group_refusals(key) VALUES(?)", key); err != nil {
			return err
		}
		if err = groupFailureNotice(tx, key, 0, "connection"); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE group_subscriptions SET retest=1,enabled=0,revision=revision+1,result='connection',updated=unixepoch()
 WHERE key=?`, key)
	}
	if err != nil {
		return err
	}
	return logGroupResult(tx, key, a.space, a.groupEvent, res, duration, a.attempts)
}

// One inbox alert per affected manager and connection. Successful recovery
// closes it unless an exhausted delivery still needs manual attention.
func groupFailureNotice(tx *sql.Tx, key string, space int64, result string) error {
	switch result {
	case "sent":
		_, err := tx.Exec(`DELETE FROM activity_alerts WHERE kind='groupHookFailure' AND space_id=?1 AND detail=?2
 AND NOT EXISTS(SELECT 1 FROM group_subscriptions c JOIN group_outbox o ON c.id=o.subscription
 WHERE c.key=?2 AND c.space_id=?1 AND o.failed)`, space, key)
		return err
	case "connection", "failed":
		_, err := tx.Exec(`INSERT INTO activity_alerts(user_id,space_id,request_id,kind,title,detail)
 SELECT m.user_id,c.space_id,c.id,'groupHookFailure',c.name,c.key FROM group_subscriptions c
 JOIN active_managers m ON c.space_id=m.space_id
 WHERE c.key=?1 AND (c.space_id=?2 OR (?2=0 AND c.enabled)) AND NOT EXISTS(SELECT 1 FROM activity_alerts a
 WHERE a.kind='groupHookFailure' AND a.request_id=c.id AND a.user_id=m.user_id)`, key, space)
		return err
	}
	return nil
}

// Throttling belongs to the actual receiver. Commit it independently even if
// approval, session or subscription changed while HTTPS was in flight.
func (s *Server) recordGroupCooldown(key string, h *groupHook, res webhookResult) error {
	if !res.limited {
		return nil
	}
	if res.after <= 0 {
		res.after = 60
	}
	_, err := s.db.Exec("UPDATE group_hooks SET cooldown=max(cooldown,unixepoch()+?) WHERE key=? AND fingerprint=?", res.after, key, h.fingerprint)
	return err
}
