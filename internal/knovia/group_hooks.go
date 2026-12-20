package knovia

import (
	"os"
	"regexp"
	"strings"
)

// One protected destination per alias. The key in JSON is a public alias,
// never a URL, credential, or user-selected channel.
type GroupWebhook struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Host      string `json:"host"`
	URLEnv    string `json:"url_env"`
	PrivateIP string `json:"private_ip"`
	SecretEnv string `json:"secret_env"`
}

type groupHook struct {
	*webhook
	platform, secret string
}

var feishuPath = regexp.MustCompile(`^/open-apis/bot/v2/hook/[a-zA-Z0-9_-]{8,256}$`)
var groupPath = regexp.MustCompile(`^(/[a-zA-Z0-9_-]+)+/?$`)

func newGroupHook(cfg GroupWebhook) (*groupHook, error) {
	if !providerKey.MatchString(cfg.Key) || strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 ||
		!secretReference.MatchString(cfg.URLEnv) || (cfg.SecretEnv != "" && !secretReference.MatchString(cfg.SecretEnv)) {
		return nil, invalidWebhook
	}
	address, secret := os.Getenv(cfg.URLEnv), os.Getenv(cfg.SecretEnv)
	h, err := newWebhook(cfg.Host, cfg.PrivateIP, address)
	if err != nil || len(address) > 2048 || (cfg.SecretEnv != "" && (secret == "" || len(secret) > 4096)) {
		return nil, invalidWebhook
	}
	path := strings.TrimPrefix(address, "https://"+cfg.Host)
	switch cfg.Platform {
	case "mattermost":
		if cfg.SecretEnv != "" || !mattermostPath.MatchString(path) {
			return nil, invalidWebhook
		}
	case "generic":
		if len(secret) < 32 || !groupPath.MatchString(path) || mattermostPath.MatchString(strings.TrimSuffix(path, "/")) || feishuPath.MatchString(strings.TrimSuffix(path, "/")) {
			return nil, invalidWebhook
		}
	case "feishu":
		if !feishuPath.MatchString(path) {
			return nil, invalidWebhook
		}
	default:
		return nil, invalidWebhook
	}
	h.name = cfg.Name
	h.fingerprint = digest(h.fingerprint + "\x00" + cfg.Platform + "\x00" + secret)
	return &groupHook{h, cfg.Platform, secret}, nil
}

func (s *Server) configureGroupHooks(options Options) error {
	if len(options.GroupWebhooks) > 32 {
		return invalidWebhook
	}
	// A different host spelling, reverse proxy prefix, or alias must not
	// allow a Mattermost token to serve both purposes.
	tokens, aliases := map[string]bool{}, map[string]bool{}
	privateEnv, privateURLs := map[string]bool{}, map[string]bool{}
	token := func(url string) string { return url[strings.LastIndex(url, "/")+1:] }
	for _, dm := range options.MattermostWebhooks {
		address := os.Getenv(dm.URLEnv)
		privateEnv[dm.URLEnv] = true
		privateURLs[address] = true
		tokens[token(address)] = true
		aliases[dm.Key] = true
	}
	hooks := map[string]*groupHook{}
	keys := []string{}
	for _, cfg := range options.GroupWebhooks {
		if privateEnv[cfg.URLEnv] || privateEnv[cfg.SecretEnv] {
			return invalidWebhook
		}
		h, err := newGroupHook(cfg)
		if err != nil || aliases[cfg.Key] || tokens[token(h.address)] || (h.secret != "" && (tokens[h.secret] || privateURLs[h.secret])) {
			return invalidWebhook
		}
		aliases[cfg.Key] = true
		if h.platform == "mattermost" {
			tokens[token(h.address)] = true
		}
		for _, other := range hooks {
			if strings.EqualFold(h.address, other.address) {
				return invalidWebhook
			}
		}
		hooks[cfg.Key] = h
		keys = append(keys, cfg.Key)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM group_hooks WHERE key NOT IN (SELECT value FROM json_each(?))", mmJSON(keys)); err != nil {
		return err
	}
	for key, h := range hooks {
		if _, err = tx.Exec("DELETE FROM group_hooks WHERE key=? AND fingerprint<>?", key, h.fingerprint); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO group_hooks(key,fingerprint) VALUES(?,?)", key, h.fingerprint); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.groupHooks = hooks
	return nil
}
