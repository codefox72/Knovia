package knovia

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Deliberately no title, page identifier, actor, or document fields.
type groupEvent struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Time int64  `json:"time"`
	Link string `json:"link"`
}

func (e groupEvent) text(lang language, template string) string {
	label := map[string]string{"test": "群推送测试", "published": "正式内容已发布", "comment": "有新的评论动态", "review": "审阅已有结果", "version": "已命名版本"}[e.Kind]
	text := "Knovia · " + lang.text(label) + " · " + e.ID + " · " + time.Unix(e.Time, 0).UTC().Format(time.RFC3339)
	if e.Link != "" && template == "standard" {
		text += "\n" + e.Link
	}
	return text
}

func (h *groupHook) send(ctx context.Context, e groupEvent, lang language, template, channel string) webhookResult {
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	var payload any
	switch h.platform {
	case "generic":
		payload = e
	case "mattermost", "slack", "rocketchat":
		msg := map[string]string{"text": e.text(lang, template)}
		if channel != "" {
			if h.platform == "rocketchat" {
				channel = "#" + channel
			}
			msg["channel"] = channel
		}
		payload = msg
	case "feishu":
		m := map[string]any{"msg_type": "text", "content": map[string]string{"text": e.text(lang, template)}}
		if h.secret != "" {
			mac := hmac.New(sha256.New, []byte(stamp+"\n"+h.secret))
			m["timestamp"] = stamp
			m["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		payload = m
	default:
		return webhookResult{status: "connection"}
	}
	data, err := json.Marshal(payload)
	if err != nil || len(data) > 20000 {
		return webhookResult{status: "connection"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.address, bytes.NewReader(data))
	if err != nil {
		return webhookResult{status: "connection"}
	}
	req.Header.Set("Content-Type", "application/json")
	if h.platform == "generic" {
		mac := hmac.New(sha256.New, []byte(h.secret))
		mac.Write([]byte(stamp + "." + e.ID + "."))
		mac.Write(data)
		req.Header.Set("X-Knovia-Timestamp", stamp)
		req.Header.Set("X-Knovia-Event-ID", e.ID)
		req.Header.Set("X-Knovia-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := h.client.Do(req)
	if err != nil {
		return webhookResult{status: "unknown"}
	}
	defer res.Body.Close()
	status := res.StatusCode
	after := webhookRetryAfter(res.Header.Get("Retry-After"))
	if status == 429 || status == 408 || status >= 500 {
		return webhookResult{status: "retry", limited: status == 429 || after > 0, after: after}
	}
	if status < 200 || status >= 300 {
		return webhookResult{status: "connection"}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil {
		return webhookResult{status: "unknown"}
	}
	if len(body) > 4096 {
		return webhookResult{status: "connection"}
	}
	switch h.platform {
	case "generic":
		return webhookResult{status: "sent"}
	case "mattermost", "slack":
		if status == 200 && strings.TrimSpace(string(body)) == "ok" {
			return webhookResult{status: "sent"}
		}
	case "rocketchat":
		return rocketResult(body)
	case "feishu":
		var response struct {
			Code *int `json:"code"`
		}
		if json.Unmarshal(body, &response) == nil && response.Code != nil {
			switch *response.Code {
			case 0:
				return webhookResult{status: "sent"}
			case 11232:
				return webhookResult{status: "retry", limited: true, after: after}
			}
		}
	}
	return webhookResult{status: "connection"}
}
