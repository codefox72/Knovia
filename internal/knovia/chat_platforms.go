package knovia

import (
	"encoding/json"
	"regexp"
	"strings"
)

var slackBotToken = regexp.MustCompile(`^xoxb-[a-zA-Z0-9_-]{12,}$`)

const slackMessages = "https://slack.com/api/chat.postMessage"

func newDirectHook(platform, host, pin, address, secret string) (*webhook, error) {
	if platform == "slack" {
		// A Slack webhook cannot choose a recipient. Never send a bot token
		// to an operator-provided endpoint or a pinned IP.
		if address != "" || pin != "" || host != "" && host != "slack.com" || !slackBotToken.MatchString(secret) || len(secret) > 4096 {
			return nil, invalidWebhook
		}
		host, address = "slack.com", slackMessages
	} else if secret != "" || !chatPath(platform, strings.TrimPrefix(address, "https://"+host)) {
		return nil, invalidWebhook
	}
	h, err := newWebhook(host, pin, address)
	if err != nil {
		return nil, err
	}
	h.platform, h.bearer = platform, secret
	// Incoming webhooks are identified by URL and pin. Slack bots share
	// one API endpoint, so a token change must also invalidate the grants.
	if platform == "slack" {
		h.fingerprint = groupFingerprint(h.fingerprint, platform, secret)
	}
	return h, nil
}

func rocketResult(body []byte) webhookResult {
	var result struct{ Success bool }
	if json.Unmarshal(body, &result) == nil && result.Success {
		return webhookResult{status: "sent"}
	}
	return webhookResult{status: "connection"}
}

func slackDMResult(body []byte, after string) webhookResult {
	var result struct {
		OK             bool
		Error, Channel string
	}
	if json.Unmarshal(body, &result) != nil {
		return webhookResult{status: "connection"}
	}
	if result.OK && strings.HasPrefix(result.Channel, "D") {
		return webhookResult{status: "sent"}
	}
	switch result.Error {
	case "channel_not_found", "user_not_found", "cannot_dm_bot", "cannot_dm_user", "user_is_bot":
		return webhookResult{status: "recipient"}
	case "ratelimited", "rate_limited":
		return webhookResult{status: "retry", limited: true, after: webhookRetryAfter(after)}
	case "internal_error", "service_unavailable", "fatal_error":
		return webhookResult{status: "retry"}
	}
	return webhookResult{status: "connection"}
}
