package knovia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Operator configuration only. Neither URLs nor credentials are sent to the UI.
type MattermostWebhook struct {
	Platform  string `json:"-"` // Empty in the legacy mattermost_webhooks list.
	SecretEnv string `json:"-"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	URLEnv    string `json:"url_env"`
	PrivateIP string `json:"private_ip"`
}

type webhook struct {
	delivery                                        sync.Mutex
	name, host, address, fingerprint, configVersion string
	platform, bearer                                string
	client                                          *http.Client
}

var invalidWebhook = errors.New("invalid webhook configuration")
var mattermostPath = regexp.MustCompile(`^(/[a-zA-Z0-9_-]+)*/hooks/[a-zA-Z0-9_-]{8,256}$`)

// Every request dials an approved address directly, with TLS still checking
// the configured hostname. No proxy, redirect, pooled socket or DNS fallback.
func newWebhook(host, privateIP, address string) (*webhook, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.RawPath != "" || strings.ContainsAny(address, "?#%\\") || !validSignupOrigin("https://"+host) {
		return nil, invalidWebhook
	}
	pin, err := netip.ParseAddr(privateIP)
	if privateIP != "" && (err != nil || pin.Zone() != "" || !(pin.IsPrivate() || pin.IsLoopback())) {
		return nil, invalidWebhook
	}
	if literal, err := netip.ParseAddr(u.Hostname()); err == nil && ((pin.IsValid() && pin != literal) || (!pin.IsValid() && !previewAddressAllowed(literal))) {
		return nil, invalidWebhook
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(u.Hostname(), port)
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !strings.EqualFold(addr, target) {
				return nil, invalidWebhook
			}
			if !pin.IsValid() {
				return dialPreview(ctx, network, addr)
			}
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(pin.String(), port))
		}}
	return &webhook{host: u.Hostname(), address: address, fingerprint: digest(address + "\x00" + privateIP),
		client: &http.Client{Transport: transport, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type webhookResult struct {
	status  string
	after   int64
	limited bool
}

func webhookRetryAfter(raw string) int64 {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return min(max(n, 0), 86400)
	}
	if when, err := http.ParseTime(raw); err == nil {
		return min(max(when.Unix()-time.Now().Unix(), 0), 86400)
	}
	return 0
}

// Never return network errors, the URL, or a response body to callers.
func (h *webhook) sendDM(ctx context.Context, username, text string) webhookResult {
	if !h.validRecipient(username) {
		return webhookResult{status: "recipient"}
	}
	channel := "@" + username
	if h.platform == "slack" {
		if h.address != slackMessages || h.bearer == "" {
			return webhookResult{status: "connection"}
		}
		channel = username
	}
	data, _ := json.Marshal(map[string]string{"channel": channel, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.address, bytes.NewReader(data))
	if err != nil {
		return webhookResult{status: "connection"}
	}
	req.Header.Set("Content-Type", "application/json")
	if h.platform == "slack" {
		req.Header.Set("Authorization", "Bearer "+h.bearer)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return webhookResult{status: "unknown"}
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 429 || res.StatusCode == 408 || res.StatusCode >= 500:
		return webhookResult{status: "retry", limited: res.StatusCode == 429, after: webhookRetryAfter(res.Header.Get("Retry-After"))}
	case res.StatusCode == 400 || res.StatusCode == 422:
		return webhookResult{status: "recipient"}
	case res.StatusCode == 200:
		body, err := io.ReadAll(io.LimitReader(res.Body, 4097))
		if err != nil {
			return webhookResult{status: "unknown"}
		}
		if len(body) > 4096 {
			return webhookResult{status: "connection"}
		}
		if h.platform == "rocketchat" {
			return rocketResult(body)
		}
		if h.platform == "slack" {
			return slackDMResult(body, res.Header.Get("Retry-After"))
		}
		if strings.TrimSpace(string(body)) == "ok" {
			return webhookResult{status: "sent"}
		}
	}
	return webhookResult{status: "connection"}
}

// A rejected configuration must leave both sets of subscriptions and
// their pending deliveries intact, even if a destination was omitted.
func (s *Server) configureWebhooks(options Options) error {
	configs := options.MattermostWebhooks
	if len(configs) > 32 {
		return invalidWebhook
	}
	hooks := map[string]*webhook{}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	groups, err := operatorGroups(options)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM mattermost_checks"); err != nil {
		return err
	}
	for _, cfg := range configs {
		if !providerKey.MatchString(cfg.Key) || hooks[cfg.Key] != nil || strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 {
			return invalidWebhook
		}
		if cfg.Platform == "" {
			cfg.Platform = "mattermost"
		}
		if cfg.Platform == "slack" {
			if cfg.URLEnv != "" || !secretReference.MatchString(cfg.SecretEnv) {
				return invalidWebhook
			}
		} else if cfg.SecretEnv != "" || !secretReference.MatchString(cfg.URLEnv) {
			return invalidWebhook
		}
		h, err := newDirectHook(cfg.Platform, cfg.Host, cfg.PrivateIP, os.Getenv(cfg.URLEnv), os.Getenv(cfg.SecretEnv))
		if err != nil {
			return invalidWebhook
		}
		h.name = cfg.Name
		hooks[cfg.Key] = h
	}
	for _, c := range options.managed {
		if c.Kind == "identity" {
			continue
		}
		if err = c.addHook(groups, hooks); err != nil {
			return err
		}
	}
	if err = syncHooks(tx, groups, hooks); err != nil {
		if _, ok := err.(problem); ok {
			return invalidWebhook
		}
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.groupHooks = groups
	s.mattermost = hooks
	return nil
}
