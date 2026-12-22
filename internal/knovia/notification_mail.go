package knovia

import (
	"context"
	"fmt"
	"log"
)

func (s *Server) mailPageMentions(page Page, actor User, recipients []int64) {
	ctx := context.Background()
	config, err := s.accountSMTP(ctx)
	if err != nil {
		return
	}
	link := fmt.Sprintf("%s%s/?page=%d", config.BaseURL, s.basePath, page.ID)
	for _, id := range recipients {
		user := User{ID: id}
		var space int64
		err = s.db.QueryRowContext(ctx, `SELECT u.email,u.admin,p.space_id FROM users u
			LEFT JOIN notification_channel_settings c ON c.user_id=u.id
			JOIN notification_email_preferences ep ON ep.user_id=u.id AND coalesce(c.mail_enabled,1) AND ep.mentions=1
			JOIN pages p ON p.id=? AND p.deleted=0
			WHERE u.id=? AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)`, page.ID, id).
			Scan(&user.Email, &user.Admin, &space)
		if err != nil || !validMailbox(user.Email) {
			continue
		}
		if allowed, _ := pageRights(s.db, user, page.ID, space); allowed {
			lang := s.mailLanguage(user.Email)
			message := fmt.Sprintf(lang.text("%s 在页面「%s」中提及你。\r\n\r\n打开 Knovia 页面\r\n%s\r\n"), actor.Name, lang.pageTitle(page.Title), link)
			if err = sendSMTPMail(ctx, config, user.Email, lang.text("有人在 Knovia 中提及你"), message); err != nil {
				log.Print("notification: mention email delivery failed")
			}
		}
	}
}

func (s *Server) mailSpaceDeletion(pending spaceDeletionRequest) {
	ctx := context.Background()
	config, err := s.accountSMTP(ctx)
	if err != nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT u.email,s.name FROM space_deletion_notifications n
		JOIN space_deletion_requests d ON d.id=n.request_id JOIN spaces s ON s.id=d.space_id
		JOIN users u ON u.id=n.user_id AND u.admin=1
		LEFT JOIN notification_channel_settings c ON c.user_id=u.id
		JOIN notification_email_preferences ep ON ep.user_id=u.id AND coalesce(c.mail_enabled,1) AND ep.space_deletions=1
		WHERE n.request_id=? AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)`, pending.ID)
	if err != nil {
		return
	}
	defer rows.Close()
	var emails []string
	var title string
	for rows.Next() {
		var email string
		if err = rows.Scan(&email, &title); err != nil {
			return
		}
		if validMailbox(email) {
			emails = append(emails, email)
		}
	}
	if err = rows.Err(); err != nil {
		return
	}
	rows.Close()
	link := fmt.Sprintf("%s%s/?settings=spaces&deletionRequest=%d", config.BaseURL, s.basePath, pending.ID)
	for _, email := range emails {
		lang := s.mailLanguage(email)
		message := fmt.Sprintf(lang.text("%s 申请删除空间「%s」。\r\n\r\n在 Knovia 中查看并确认\r\n%s\r\n"), pending.Requester, title, link)
		if err = sendSMTPMail(ctx, config, email, lang.text("Knovia 空间删除申请待确认"), message); err != nil {
			log.Print("notification: space deletion email delivery failed")
		}
	}
}
