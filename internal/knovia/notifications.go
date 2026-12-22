package knovia

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
)

type notification struct {
	Block                             string         `json:",omitempty"`
	Handover                          []handoverLink `json:",omitempty"`
	ActorSuspended                    bool           `json:"actorSuspended,omitempty"`
	ID, Page, Space, Request, Created int64
	Title, Actor, Kind                string
	Seen                              bool
	Updates                           int64  `json:",omitempty"`
	From                              int64  `json:",omitempty"`
	To                                int64  `json:",omitempty"`
	Day                               string `json:",omitempty"`
	Draft                             int64  `json:",omitempty"`
	Round                             int64  `json:",omitempty"`
	Detail                            string `json:",omitempty"`
}

func (s *Server) listNotifications(ctx context.Context, user User, unreadOnly bool) ([]notification, error) {
	limit := 100
	if unreadOnly {
		limit = 1
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT admin FROM users WHERE id=?
		AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=users.id)`, user.ID).Scan(&user.Admin); err != nil {
		return nil, err
	}
	return queryNotifications(ctx, tx, user, unreadOnly, false, limit, " ORDER BY seen,created DESC,id DESC")
}

// The inbox and mail delivery share the same permission checks. Delivery looks
// up specific events, independently of the 100 items shown in the inbox.
const inboxSQL = `WITH inbox(id,page,space,request,created,title,actor,actor_suspended,kind,seen,first_version,last_version,day,draft,round,detail) AS (
		SELECT n.id,p.id,p.space_id,0,n.created,p.title,a.name,a.id IN (SELECT user_id FROM suspended_users),'mention',n.seen,0,0,'',0,0,''
		FROM notifications n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
		WHERE n.user_id=?1 AND p.deleted=0 AND (NOT ?2 OR n.seen=0)
		UNION ALL
		SELECT d.id,0,d.space_id,d.id,d.requested_at,s.name,a.name,a.id IN (SELECT user_id FROM suspended_users),'spaceDeletion',n.seen,0,0,'',0,0,''
		FROM space_deletion_notifications n JOIN space_deletion_requests d ON d.id=n.request_id
		JOIN spaces s ON s.id=d.space_id JOIN users a ON a.id=d.requested_by
		WHERE n.user_id=?1 AND ?3 AND (NOT ?2 OR n.seen=0)
		UNION ALL
		SELECT n.id,p.id,p.space_id,iif(n.batch<>0,n.batch,n.updates),n.available_at,p.title,'',0,'pageWatch',n.seen,
               coalesce(n.from_history_id,0),coalesce(n.to_history_id,0),substr(n.day,1,10),0,0,
               CASE WHEN n.batch<>0 THEN 'import' WHEN n.added THEN 'added' ELSE '' END
		FROM page_watch_digests n JOIN pages p ON p.id=n.page_id
		WHERE n.user_id=?1 AND n.available_at<=unixepoch() AND (NOT ?2 OR n.seen=0)
        AND ((n.batch=0 AND p.deleted=0) OR (n.batch<>0 AND n.id=(SELECT min(d.id) FROM page_watch_digests d
            WHERE d.user_id=n.user_id AND d.batch=n.batch AND d.batch<>0)))
		UNION ALL
		SELECT n.id,p.id,p.space_id,0,n.created,p.title,a.name,a.id IN (SELECT user_id FROM suspended_users),n.kind,n.seen,0,0,'',n.draft_id,coalesce(ar.round_id,0),coalesce(r.state,'')
		FROM page_review_alerts n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
		LEFT JOIN page_review_alert_rounds ar ON ar.alert_id=n.id LEFT JOIN page_review_rounds r ON r.id=ar.round_id
		WHERE n.user_id=?1 AND p.deleted=0 AND (NOT ?2 OR n.seen=0)
		UNION ALL
		SELECT n.id,0,0,x.id,n.created,'',u.name,u.id IN (SELECT user_id FROM suspended_users),'shareInvite',n.seen,0,0,'',0,0,''
		FROM share_invite_alerts n JOIN external_shares x ON x.id=n.share_id JOIN users u ON u.id=x.user_id
		WHERE (x.expires_at=0 OR x.expires_at>unixepoch()) AND n.user_id=?1 AND (NOT ?2 OR n.seen=0)
		UNION ALL
		SELECT n.id,coalesce(p.id,0),coalesce(p.space_id,n.space_id),n.request_id,n.created,
			coalesce(p.title,s.name,n.title),coalesce(a.name,''),EXISTS(SELECT 1 FROM suspended_users WHERE user_id=a.id),n.kind,n.seen,0,0,'',n.draft_id,0,n.detail
		FROM activity_alerts n LEFT JOIN pages p ON p.id=n.page_id
		LEFT JOIN users a ON a.id=n.actor_id
		LEFT JOIN active_spaces s ON s.id=n.space_id AND n.kind='spaceMember'
		WHERE n.user_id=?1 AND (NOT ?2 OR n.seen=0) AND (n.page_id IS NULL OR p.deleted=0)
        AND (n.kind NOT IN ('pageShared','shareExpiry') OR EXISTS (SELECT 1 FROM external_shares x WHERE x.id=n.request_id
            AND (x.expires_at=0 OR x.expires_at>unixepoch())))
	) SELECT * FROM inbox`

func queryNotifications(ctx context.Context, tx *sql.Tx, user User, unreadOnly, detail bool, limit int, suffix string, args ...any) ([]notification, error) {
	rows, err := tx.QueryContext(ctx, inboxSQL+suffix, append([]any{user.ID, unreadOnly, user.Admin}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alerts := []notification{}
	for rows.Next() {
		var alert notification
		if err = rows.Scan(&alert.ID, &alert.Page, &alert.Space, &alert.Request, &alert.Created, &alert.Title,
			&alert.Actor, &alert.ActorSuspended, &alert.Kind, &alert.Seen, &alert.From, &alert.To, &alert.Day, &alert.Draft, &alert.Round, &alert.Detail); err != nil {
			return nil, err
		}
		switch alert.Kind {
		case "apiCreated", "apiRotated", "apiRevoked", "apiFailure":
			alert.To, _ = strconv.ParseInt(alert.Title, 10, 64)
			alert.Title = ""
		}
		if identitySecurityNotice(alert.Kind) || alert.Kind == "providerFailure" {
			alert.Request, alert.Detail = 0, ""
		}
		if alert.Kind == "shareExpiry" {
			ok, err := visibleShareReminder(tx, user, &alert)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		} else if alert.Kind == "shareInvite" {
			item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", alert.Request))
			if err != nil {
				return nil, err
			}
			invitation, err := readShareInvitation(tx, item, user, true)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return nil, err
			}
			alert.Title = invitation.Title
		} else if alert.Kind == "pageAccessRequest" || alert.Kind == "pageAccessResult" {
			visible, err := pageAccessVisible(tx, user, alert)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
		} else if alert.Kind == "pageTask" {
			visible, err := taskNoticeVisible(tx, user, &alert)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
		} else if alert.Kind == "pageFeedback" {
			visible, err := feedbackNoticeVisible(tx, user, alert)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
		} else if alert.Kind == "pageVerification" && alert.Detail == "batch" {
			if err = handoverSummary(tx, user, &alert, detail); err != nil {
				return nil, err
			}
			if alert.Updates == 0 {
				continue
			}
		} else if alert.Kind == "pageVerification" {
			visible, err := verificationNoticeVisible(tx, user, alert)
			if err != nil {
				return nil, err
			}
			if !visible {
				continue
			}
		} else if !notificationVisible(tx, user, &alert) {
			continue
		}
		if alert.Kind == "shareRevoked" || alert.Kind == "shareResult" || alert.Kind == "pageShared" {
			alert.Detail = user.lang.shareDetail(alert.Detail)
			if alert.Page == 0 {
				alert.Title = user.lang.text(alert.Title)
			}
		}
		if alert.Page != 0 {
			alert.Title = user.lang.pageTitle(alert.Title)
		}
		alerts = append(alerts, alert)
		if len(alerts) == limit {
			break
		}
	}
	return alerts, rows.Err()
}

func notificationVisible(q reader, user User, alert *notification) bool {
	switch alert.Kind {
	case "pageWatch":
		return watchNotification(q, user, alert)
	case "shareResult", "shareRevoked":
		if alert.Page == 0 {
			return true
		}
		fallthrough
	case "mention", "commentReply", "commentResolved", "commentReopened", "pageShared":
		allowed, _ := pageRights(q, user, alert.Page, alert.Space)
		return allowed
	case "reviewInvite", "reviewRequest", "reviewResult":
		return pageReviewNotificationVisible(q, user, alert)
	case "reviewBlocked", "draftMember", "reviewComment":
		return reviewActivityVisible(q, user, *alert)
	case "personalQuota", "apiCreated", "apiRotated", "apiRevoked", "apiFailure", "identityLinked", "identityUnlinked", "providerDisabled":
		return true
	case "groupHookFailure":
		if alert.Space == 0 {
			return user.Admin
		}
		return canManagePagePermissions(q, user, alert.Space)
	case "spaceQuota":
		return canManagePagePermissions(q, user, alert.Space)
	case "spaceMember", "memberQuota":
		_, _, err := spaceAccess(q, user, alert.Space)
		return err == nil
	case "spaceUpdate":
		if alert.Detail == "另一位管理员调整了自己的成员配额" {
			return canManagePagePermissions(q, user, alert.Space)
		}
		return true
	case "spaceTrashed", "spacePurged", "spaceDeletionCancelled":
		return true
	case "spaceDeletion", "signupApproval", "backupFailure", "providerFailure", "mattermostFailure":
		return user.Admin
	default:
		return false
	}
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request, user User) error {
	if r.Method == http.MethodPost {
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
			return err
		}
		for _, query := range []string{
			"UPDATE notifications SET seen=1 WHERE user_id=? AND seen=0",
			`UPDATE activity_alerts SET seen=1 WHERE user_id=? AND seen=0
            AND (kind<>'groupHookFailure' OR
 (space_id=0 AND EXISTS(SELECT 1 FROM users WHERE id=activity_alerts.user_id AND admin=1)) OR
 EXISTS(SELECT 1 FROM active_managers m JOIN active_spaces s ON s.id=m.space_id WHERE m.space_id=activity_alerts.space_id
 AND m.user_id=activity_alerts.user_id AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=m.space_id AND b.user_id=m.user_id)))
 AND (kind NOT IN ('providerFailure','mattermostFailure') OR EXISTS(SELECT 1 FROM users WHERE id=activity_alerts.user_id AND admin=1))`,
			"UPDATE space_deletion_notifications SET seen=1 WHERE user_id=? AND seen=0",
			"UPDATE page_watch_digests SET seen=1 WHERE user_id=? AND seen=0 AND available_at<=unixepoch()",
			"UPDATE page_review_alerts SET seen=1 WHERE user_id=? AND seen=0",
			"UPDATE share_invite_alerts SET seen=1 WHERE user_id=? AND seen=0",
		} {
			if _, err = tx.Exec(query, user.ID); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	alerts, err := s.listNotifications(r.Context(), user, false)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, alerts)
	return nil
}

func (s *Server) unreadNotifications(w http.ResponseWriter, r *http.Request, user User) error {
	alerts, err := s.listNotifications(r.Context(), user, true)
	if err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]bool{"unread": len(alerts) > 0})
	return nil
}

func (s *Server) readNotification(w http.ResponseWriter, r *http.Request, user User) error {
	id := pageID(r)
	kind := r.PathValue("kind")
	args := []any{id, user.ID}
	var query string
	switch kind {
	case "groupHookFailure":
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
			return err
		}
		var space int64
		if err = tx.QueryRow("SELECT space_id FROM activity_alerts WHERE id=? AND user_id=? AND kind=?", id, user.ID, kind).Scan(&space); err != nil {
			return err
		}
		if space == 0 && !user.Admin {
			return sql.ErrNoRows
		}
		if err = verifyManagementScope(tx, r, user, space); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE activity_alerts SET seen=1 WHERE id=?", id); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, nil)
		return nil
	case "apiCreated", "apiRotated", "apiRevoked", "apiFailure", "identityLinked", "identityUnlinked", "providerDisabled", "providerFailure", "mattermostFailure":
		adminOnly := kind == "providerFailure" || kind == "mattermostFailure"
		if adminOnly && !user.Admin {
			return sql.ErrNoRows
		}
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, adminOnly); err != nil {
			return err
		}
		if err = tx.QueryRow("UPDATE activity_alerts SET seen=1 WHERE id=? AND user_id=? AND kind=? RETURNING id", id, user.ID, kind).Scan(&id); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, http.StatusOK, nil)
		return nil
	case "pageTask", "pageAccessRequest", "pageAccessResult":
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
			return err
		}
		items, err := queryNotifications(r.Context(), tx, user, false, false, 1, " WHERE kind=?4 AND id=?5", kind, id)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return sql.ErrNoRows
		}
		if _, err = tx.Exec("UPDATE activity_alerts SET seen=1 WHERE id=?", id); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, nil)
		return nil
	case "pageFeedback", "shareExpiry", "pageVerification", "commentReply", "commentResolved", "commentReopened", "pageShared", "shareResult", "shareRevoked", "reviewComment", "draftMember", "reviewBlocked", "spaceMember", "spaceUpdate", "personalQuota", "spaceQuota", "memberQuota", "spaceTrashed", "spacePurged", "spaceDeletionCancelled", "signupApproval", "backupFailure":
		if (kind == "signupApproval" || kind == "backupFailure") && !user.Admin {
			return sql.ErrNoRows
		}
		query = "UPDATE activity_alerts SET seen=1 WHERE id=? AND user_id=? AND kind=?"
		args = append(args, kind)
	case "mention":
		query = "UPDATE notifications SET seen=1 WHERE id=? AND user_id=?"
	case "spaceDeletion":
		if !user.Admin {
			return sql.ErrNoRows
		}
		query = "UPDATE space_deletion_notifications SET seen=1 WHERE request_id=? AND user_id=?"
	case "pageWatch":
		query = `UPDATE page_watch_digests SET seen=1 WHERE user_id=?2 AND available_at<=unixepoch()
            AND (id=?1 OR (batch<>0 AND batch=(SELECT batch FROM page_watch_digests WHERE id=?1 AND user_id=?2)))`
	case "reviewInvite", "reviewRequest", "reviewResult":
		query = "UPDATE page_review_alerts SET seen=1 WHERE id=? AND user_id=? AND kind=?"
		args = append(args, kind)
	case "shareInvite":
		query = "UPDATE share_invite_alerts SET seen=1 WHERE id=? AND user_id=?"
	default:
		return sql.ErrNoRows
	}
	if id <= 0 {
		return sql.ErrNoRows
	}
	if _, err := s.db.ExecContext(r.Context(), query, args...); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

// Email links can refer to an item older than the first inbox page. Look it up
// by both kind and ID because the underlying tables have separate sequences.
func (s *Server) notificationByID(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	items, err := queryNotifications(r.Context(), tx, user, false, true, 1, " WHERE kind=?4 AND id=?5", r.PathValue("kind"), pageID(r))
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return sql.ErrNoRows
	}
	write(w, 200, items[0])
	return nil
}

// A single switch can subscribe to several related kinds of actionable work.
var emailEvents = map[string][]string{
	"emailCommentReplies":       {"commentReply"},
	"emailReviewRequests":       {"reviewRequest", "reviewInvite", "reviewBlocked"},
	"emailReviewResults":        {"reviewResult"},
	"emailShareInvites":         {"shareInvite"},
	"emailPageShared":           {"pageShared"},
	"emailShareExpiry":          {"shareExpiry"},
	"emailShareRevoked":         {"shareRevoked"},
	"emailPageAccessRequests":   {"pageAccessRequest"},
	"emailPageTask":             {"pageTask"},
	"emailPageFeedback":         {"pageFeedback"},
	"emailPageVerification":     {"pageVerification"},
	"emailPageWatch":            {"pageWatch"},
	"emailSignupApproval":       {"signupApproval"},
	"emailSpaceDeletionResults": {"spaceTrashed", "spacePurged", "spaceDeletionCancelled"},
}

func (s *Server) notificationPreferences(w http.ResponseWriter, r *http.Request, user User) error {
	var changes map[string]bool
	update := r.Method == http.MethodPut
	if update {
		if err := read(w, r, &changes); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, user.Admin); err != nil {
		return err
	}
	var mentions, deletions, configured bool
	err = tx.QueryRow(`SELECT coalesce(p.mentions,0),coalesce(p.space_deletions,0),s.host<>'' AND s.sender<>'' AND s.base_url<>''
        FROM smtp_settings s LEFT JOIN notification_email_preferences p ON p.user_id=? WHERE s.singleton=1`, user.ID).Scan(&mentions, &deletions, &configured)
	if err != nil {
		return err
	}
	// The legacy endpoint must not allow new email subscriptions while SMTP is unavailable.
	if !configured {
		for key, enabled := range changes {
			if _, known := emailEvents[key]; enabled && (known || key == "emailMentions" || key == "emailSpaceDeletion") {
				return problem{400, "请检查通知类型和接收渠道"}
			}
		}
	}
	prefs := map[string]bool{"emailMentions": mentions, "emailSpaceDeletion": deletions}
	for key := range prefs {
		if value, ok := changes[key]; ok {
			prefs[key] = value
		}
	}
	prefs["emailSpaceDeletion"] = prefs["emailSpaceDeletion"] && user.Admin
	prefs["mailConfigured"] = configured
	if update {
		if _, err = tx.Exec(`INSERT INTO notification_email_preferences(user_id,mentions,space_deletions) VALUES(?,?,?)
            ON CONFLICT(user_id) DO UPDATE SET mentions=excluded.mentions,space_deletions=excluded.space_deletions`,
			user.ID, prefs["emailMentions"], prefs["emailSpaceDeletion"]); err != nil {
			return err
		}
	}
	rows, err := tx.Query("SELECT kind FROM notification_email_events WHERE user_id=?", user.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	subscribed := map[string]bool{}
	for rows.Next() {
		var kind string
		if err = rows.Scan(&kind); err != nil {
			return err
		}
		subscribed[kind] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for key, kinds := range emailEvents {
		enabled, changed := changes[key]
		if !changed {
			enabled = subscribed[kinds[0]]
		}
		if key == "emailSignupApproval" && !user.Admin {
			enabled = false
		}
		prefs[key] = enabled
		if !update || !changed {
			continue
		}
		for _, kind := range kinds {
			if subscribed[kind] == enabled {
				continue
			}
			query := "DELETE FROM notification_email_events WHERE user_id=? AND kind=?"
			if enabled {
				query = "INSERT INTO notification_email_events(user_id,kind) VALUES(?,?)"
			}
			if _, err = tx.Exec(query, user.ID, kind); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, prefs)
	return nil
}
