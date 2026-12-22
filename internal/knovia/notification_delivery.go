package knovia

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// There is one worker per exclusive data directory. No transaction stays open
// across SMTP. Due mail survives a restart, including the next daily digest.
func (s *Server) runNotificationMail(ctx context.Context) {
	defer close(s.mailDone)
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for ctx.Err() == nil {
			err := s.deliverNextNotification(ctx)
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				log.Printf("notification delivery: %v", err)
			}
			break
		}
	}
}

type delivery struct {
	id, user, alert int64
	kind            string
	attempts        int
}

func (s *Server) deliverNextNotification(ctx context.Context) error {
	var d delivery
	err := s.readers.QueryRowContext(ctx, `SELECT id,user_id,kind,alert_id,attempts FROM notification_outbox
        WHERE id NOT IN (SELECT id FROM restored_mail_hold) AND due<=unixepoch() ORDER BY due,id LIMIT 1`).Scan(&d.id, &d.user, &d.kind, &d.alert, &d.attempts)
	if err != nil {
		return err
	}
	// SMTP settings use the single writer and may wait behind a revocation.
	// Only authorize a batch after that wait, in one fresh read snapshot.
	config, configErr := s.accountSMTP(ctx)
	ids, recipient, alerts, err := s.deliveryBatch(ctx, d)
	if len(ids) == 0 {
		if err == nil || ctx.Err() != nil {
			return err
		}
		// The lookup failed before it could establish the complete batch.
		ids = []int64{d.id}
	}
	keys, encodeErr := json.Marshal(ids)
	if encodeErr != nil {
		return encodeErr
	}
	if err != nil {
		// A failed lookup must leave the SMTP retry budget intact. Delay
		// only due references from this snapshot, so other mail can proceed.
		_, delayErr := s.db.ExecContext(ctx, `UPDATE notification_outbox SET due=unixepoch()+60
			WHERE id IN (SELECT value FROM json_each(?)) AND due<=unixepoch()
			AND id NOT IN (SELECT id FROM restored_mail_hold)`, string(keys))
		return errors.Join(err, delayErr)
	}
	if len(alerts) > 0 && validMailbox(recipient.Email) {
		err = configErr
		if err == nil {
			subject, body := recipient.lang.notificationMessage(config.BaseURL+s.basePath+"/", alerts)
			err = sendSMTPMail(ctx, config, recipient.Email, subject, body)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			log.Printf("notification: %s email delivery failed (attempt %d)", d.kind, d.attempts+1)
			if d.attempts < 2 || identitySecurityNotice(d.kind) {
				delay := 60 * (d.attempts + 1)
				if identitySecurityNotice(d.kind) {
					// Keep failed security notices for retry, at most hourly after backoff.
					delay = min(3600, 60<<min(d.attempts, 6))
				}
				_, err = s.db.ExecContext(ctx, `UPDATE notification_outbox SET attempts=attempts+1,due=unixepoch()+?
                    WHERE id IN (SELECT value FROM json_each(?))`, delay, string(keys))
				return err
			}
		}
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM notification_outbox WHERE id IN (SELECT value FROM json_each(?))", string(keys))
	return err
}

func (s *Server) deliveryBatch(ctx context.Context, d delivery) ([]int64, User, []notification, error) {
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, User{}, nil, err
	}
	defer tx.Rollback()
	// Snapshot the exact queued IDs. Never consume an event that arrived while
	// the previous message was in flight. Combine replies to the same thread
	// within the original two-second window, respecting deferred retries.
	rows, err := tx.QueryContext(ctx, `SELECT id,alert_id FROM notification_outbox
        WHERE id NOT IN (SELECT id FROM restored_mail_hold) AND user_id=? AND kind=? AND (id=? OR (kind='pageWatch' AND due<=unixepoch())
          OR (kind='commentReply' AND alert_id IN
             (SELECT id FROM activity_alerts WHERE kind='commentReply' AND user_id=?
              AND request_id=(SELECT request_id FROM activity_alerts WHERE id=?))
              AND (due<=unixepoch() OR due=(SELECT created+2 FROM activity_alerts WHERE id=alert_id))))`, d.user, d.kind, d.id, d.user, d.alert)
	if err != nil {
		return nil, User{}, nil, err
	}
	defer rows.Close()
	var ids, refs []int64
	var selected bool
	for rows.Next() {
		var id, ref int64
		if err = rows.Scan(&id, &ref); err != nil {
			return nil, User{}, nil, err
		}
		if id == d.id && ref == d.alert {
			selected = true
		}
		ids = append(ids, id)
		refs = append(refs, ref)
	}
	if err = rows.Err(); err != nil || !selected {
		return nil, User{}, nil, err
	}
	user := User{ID: d.user}
	err = tx.QueryRow(`SELECT email,admin,coalesce(
        (SELECT language FROM account_languages WHERE user_id=users.id),
        (SELECT language FROM workspace_language WHERE singleton=1))
        FROM users WHERE id=? AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=users.id)
        AND EXISTS (SELECT 1 FROM notification_email_events WHERE user_id=users.id AND kind=?)
        AND (NOT ? OR EXISTS (SELECT 1 FROM verified_mailboxes WHERE user_id=users.id AND email=users.email))`,
		d.user, d.kind, identitySecurityNotice(d.kind)).Scan(&user.Email, &user.Admin, &user.lang)
	if errors.Is(err, sql.ErrNoRows) {
		return ids, User{}, nil, nil
	}
	if err != nil {
		return ids, User{}, nil, err
	}
	filter, err := json.Marshal(refs)
	if err != nil {
		return ids, User{}, nil, err
	}
	matches := "id IN (SELECT value FROM json_each(?5))"
	if d.kind == "pageWatch" {
		// The inbox uses one stable ID per import. Its first page can lose
		// eligibility during a retry while another page is still queued.
		// Match the batch via any remaining reference. watchNotification
		// rechecks all pages before returning the count and inbox link.
		matches = `(` + matches + ` OR (detail='import' AND request IN (
            SELECT batch FROM page_watch_digests WHERE user_id=?1 AND batch<>0
            AND id IN (SELECT value FROM json_each(?5)))))`
	}
	items, err := queryNotifications(ctx, tx, user, false, false, 0, " WHERE kind=?4 AND "+matches+" ORDER BY id", d.kind, string(filter))
	if err != nil {
		return ids, User{}, nil, err
	}
	pending := items[:0]
	for _, a := range items {
		if !mailStillRelevant(tx, user, a) {
			continue
		}
		pending = append(pending, a)
	}
	return ids, user, pending, nil
}

func mailStillRelevant(q reader, user User, a notification) bool {
	var ok bool
	switch a.Kind {
	case "reviewRequest":
		return q.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_review_round_votes v JOIN page_review_rounds r ON r.id=v.round_id
            WHERE r.id=? AND v.user_id=? AND r.state='pending' AND v.decision='pending')`, a.Round, user.ID).Scan(&ok) == nil && ok
	case "reviewInvite":
		return q.QueryRow("SELECT author_id=? FROM page_review_drafts WHERE id=?", user.ID, a.Draft).Scan(&ok) == nil && ok
	case "shareInvite":
		item, err := scanShare(q.QueryRow(selectShare+"WHERE x.id=?", a.Request))
		if err != nil {
			return false
		}
		view, err := readShareInvitation(q, item, user, false)
		if err != nil {
			return false
		}
		for _, page := range view.Pages {
			if page.State == "pending" {
				return true
			}
		}
		return false
	case "pageShared":
		return pageSharedActive(q, a)
	case "pageWatch":
		if a.Detail == "import" {
			// Every page was checked by watchNotification in this transaction.
			return a.Request > 0
		}
		active, err := activePageWatch(q, user, Page{ID: a.Page, Space: a.Space})
		return err == nil && active
	default:
		return true
	}
}

func (lang language) notificationMessage(base string, items []notification) (string, string) {
	a := items[0]
	if identitySecurityNotice(a.Kind) {
		return lang.identityMail(base, a)
	}
	title := map[string]string{
		"commentResolved": "你的评论已解决", "commentReopened": "你的评论已重新打开",
		"reviewComment": "你收到了新的审阅意见", "draftMember": "你已加入草稿",
		"shareResult": "分享授权有新结果", "pageAccessResult": "页面访问申请有新结果",
		"personalQuota": "个人存储用量提醒", "memberQuota": "空间内个人存储用量提醒", "spaceQuota": "空间存储用量提醒",
		"spaceMember": "你已加入空间", "spaceUpdate": "空间有新动态",
		"backupFailure": "自动备份异常", "providerFailure": "身份源故障", "mattermostFailure": "私信连接已停用", "groupHookFailure": "空间群推送失败",
		"commentReply": "有人回复了你的评论", "reviewRequest": "有草稿需要你审阅", "reviewInvite": "有草稿已转交给你",
		"reviewResult": "你的草稿已发布", "reviewBlocked": "审阅需要处理", "pageShared": "你的页面已被他人对外分享",
		"pageAccessRequest": "页面访问申请待审批",
		"shareExpiry":       "你的站外分享将在一天内到期",
		"shareInvite":       "站外分享邀请待确认", "shareRevoked": "站外分享链接或授权已撤销",
		"spacePurged":  "你申请删除的空间已永久删除",
		"spaceTrashed": "你申请删除的空间已移入回收站", "spaceDeletionCancelled": "你的空间删除申请已撤销",
		"signupApproval": "新用户注册申请待审批", "pageWatch": "关注页面更新摘要",
	}[a.Kind]
	if a.Kind == "reviewResult" && a.Detail == "returned" {
		title = "你的草稿已退回修改"
	}
	if a.Kind == "pageTask" {
		title = "页面任务有新动态"
	}
	if a.Kind == "pageFeedback" {
		title = map[string]string{"pending": "有新的内容反馈", "fixed": "你反馈的问题已修复", "declined": "你的内容反馈未被采纳"}[a.Detail]
	}
	if a.Kind == "pageVerification" {
		title = map[string]string{"assigned": "你已成为文档负责人", "changed": "正式内容已更新，请重新确认", "handover": "文档负责人已失去资格，请改派", "soon": "文档复核即将到期", "expired": "文档复核已到期"}[a.Detail]
	}
	title = lang.text(title)
	if a.Kind == "pageVerification" && a.Detail == "batch" {
		title = fmt.Sprintf(lang.text("你已接手 %d 页"), a.Updates)
		if a.Updates == 1 {
			title = lang.text("你已接手 1 页")
		}
	}
	var body strings.Builder
	fmt.Fprintf(&body, lang.text("%s。\r\n\r\n"), title)
	for _, item := range items {
		link := fmt.Sprintf("%s?notice=%s-%d", base, item.Kind, item.ID)
		name := item.Title
		if item.Page == 0 && (item.Kind == "shareInvite" || item.Kind == "shareRevoked") && name == "站外分享" {
			name = lang.text(name)
		}
		label := fmt.Sprintf(lang.text("「%s」"), strings.Join(strings.Fields(name), " "))
		switch item.Kind {
		case "commentResolved", "commentReopened", "reviewComment", "draftMember", "shareResult", "pageAccessResult",
			"personalQuota", "memberQuota", "spaceQuota", "spaceMember", "spaceUpdate", "backupFailure", "providerFailure", "mattermostFailure", "groupHookFailure":
			label = lang.text("登录查看通知详情")
		case "pageTask":
			label = lang.text("登录查看页面任务")
		case "pageAccessRequest":
			label = lang.text("登录查看申请用途和权限范围")
		case "shareExpiry":
			label = lang.text("登录查看分享页面和截止时间")
		case "pageVerification":
			if item.Detail == "batch" {
				label = lang.text("登录查看交接的页面和复核日期")
			}
		case "signupApproval":
			label = lang.text("请登录工作区查看注册申请")
			link = fmt.Sprintf("%s?settings=members&signupRequest=%d", base, item.Request)
		case "commentReply":
			label += fmt.Sprintf(lang.text(" · %d 条回复"), len(items))
			link = fmt.Sprintf("%s?page=%d&comment=%d", base, item.Page, item.Request)
		case "spaceTrashed":
			label += lang.text(" · 回收站保留 30 天。如需恢复，请联系工作区管理员。")
		case "pageWatch":
			switch item.Detail {
			case "import":
				label += fmt.Sprintf(lang.text(" · 导入了 %d 个页面"), item.Request)
			case "added":
				label += lang.text(" · 新增")
			default:
				if item.Updates > 1 {
					label += fmt.Sprintf(lang.text(" · %d 次更新"), item.Updates)
				}
			}
			label += " · " + item.Day
		case "pageShared", "shareRevoked":
			if item.Detail != "" {
				label += " · " + lang.shareDetail(item.Detail)
			}
		}
		fmt.Fprintf(&body, "%s\r\n%s\r\n\r\n", label, link)
		if a.Kind == "commentReply" {
			break
		}
	}
	return "Knovia · " + title, body.String()
}
