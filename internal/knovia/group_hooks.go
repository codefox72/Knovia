package knovia

import (
	"database/sql"
	"maps"
	"os"
	"regexp"
	"slices"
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
	return buildGroupHook(cfg, os.Getenv(cfg.URLEnv), os.Getenv(cfg.SecretEnv))
}
func buildGroupHook(cfg GroupWebhook, address, secret string) (*groupHook, error) {
	h, err := newWebhook(cfg.Host, cfg.PrivateIP, address)
	if err != nil || len(address) > 2048 || (cfg.SecretEnv != "" && secret == "") || len(secret) > 4096 {
		return nil, invalidWebhook
	}
	path := strings.TrimPrefix(address, "https://"+cfg.Host)
	switch cfg.Platform {
	case "mattermost":
		if secret != "" || !mattermostPath.MatchString(path) {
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
	h.fingerprint = groupFingerprint(h.fingerprint, cfg.Platform, secret)
	return &groupHook{h, cfg.Platform, secret}, nil
}

func groupFingerprint(endpoint, platform, secret string) string {
	return digest(endpoint + "\x00" + platform + "\x00" + secret)
}

func operatorGroups(options Options) (map[string]*groupHook, error) {
	privateEnv := map[string]bool{}
	for _, dm := range options.MattermostWebhooks {
		privateEnv[dm.URLEnv] = true
	}
	hooks := map[string]*groupHook{}
	for _, cfg := range options.GroupWebhooks {
		if cfg.Platform != "mattermost" && privateEnv[cfg.URLEnv] || privateEnv[cfg.SecretEnv] || hooks[cfg.Key] != nil {
			return nil, invalidWebhook
		}
		h, err := newGroupHook(cfg)
		if err != nil {
			return nil, err
		}
		hooks[cfg.Key] = h
	}
	return hooks, nil
}

// One channel and one DM connection may use the same Mattermost receiver.
// The URL and pinned address must match, including across config sources.
func validateHooks(groups map[string]*groupHook, direct map[string]*webhook) error {
	if len(groups) > 32 {
		return problem{400, "群推送连接已达上限（32 条）"}
	}
	if len(direct) > 32 {
		return problem{400, "个人私信连接已达上限（32 条）"}
	}
	inboxes, channels := map[string]string{}, map[string]bool{}
	urls, addresses := map[string]bool{}, map[string]bool{}
	token := func(url string) string { return url[strings.LastIndex(url, "/")+1:] }
	for key, h := range direct {
		if groups[key] != nil {
			return problem{400, "该实例标识已使用，请选择新的标识"}
		}
		if inboxes[token(h.address)] != "" {
			return problem{400, "此 Webhook 已用于个人私信，请使用已有连接或填写其他地址"}
		}
		inboxes[token(h.address)] = groupFingerprint(h.fingerprint, "mattermost", "")
		urls[h.address] = true
	}
	for _, h := range groups {
		if h.platform == "mattermost" {
			id := token(h.address)
			if channels[id] {
				return problem{400, "此 Webhook 已用于群推送，请使用已有连接或填写其他地址"}
			}
			if fingerprint := inboxes[id]; fingerprint != "" && fingerprint != h.fingerprint {
				return problem{400, "复用令牌时请使用相同的 Mattermost 完整地址和网络配置"}
			}
			channels[id] = true
			urls[h.address] = true
		}
	}
	inUse := func(value string) bool { return channels[value] || inboxes[value] != "" }
	for _, h := range groups {
		address := strings.ToLower(h.address)
		if addresses[address] {
			return problem{400, "此 Webhook 已用于群推送，请使用已有连接或填写其他地址"}
		}
		if h.platform != "mattermost" && (inUse(token(h.address)) || urls[h.secret] || inUse(h.secret)) {
			return problem{400, "其他平台不能使用 Mattermost 的地址或令牌"}
		}
		addresses[address] = true
	}
	return nil
}

// A new fingerprint gets a fresh revision. Cascading deletes revoke old
// subscriptions, verification challenges and deliveries before publication.
func syncHooks(tx *sql.Tx, groups map[string]*groupHook, direct map[string]*webhook) error {
	if err := validateHooks(groups, direct); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM group_hooks WHERE key NOT IN (SELECT value FROM json_each(?))", mmJSON(slices.Collect(maps.Keys(groups)))); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM mattermost_connections WHERE key NOT IN (SELECT value FROM json_each(?))", mmJSON(slices.Collect(maps.Keys(direct)))); err != nil {
		return err
	}
	for key, h := range groups {
		if _, err := tx.Exec("DELETE FROM group_hooks WHERE key=? AND fingerprint<>?", key, h.fingerprint); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO group_hooks(key,fingerprint) VALUES(?,?)", key, h.fingerprint); err != nil {
			return err
		}
	}
	for key, h := range direct {
		if _, err := tx.Exec("DELETE FROM mattermost_connections WHERE key=? AND fingerprint<>?", key, h.fingerprint); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO mattermost_connections(key,fingerprint,revision) VALUES(?,?,abs(random()%4503599627370496)+1)", key, h.fingerprint); err != nil {
			return err
		}
	}
	return nil
}
