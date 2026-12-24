package knovia

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SQLite and online backups contain only opaque references. Each change
// creates a new protected file before committing the reference. Never use
// a browser-supplied value as a filename or environment variable name.
const connectionSchema = `
CREATE TABLE IF NOT EXISTS managed_connections(
 kind TEXT NOT NULL, key TEXT NOT NULL, ref TEXT NOT NULL UNIQUE,
 PRIMARY KEY(kind,key)
);`

type connectionConfig struct {
	Index                                                       *embeddingConfig `json:",omitempty"`
	Answers                                                     *answerSettings  `json:",omitempty"`
	Kind, Key, Platform, Name                                   string
	URL, Secret                                                 string
	Site, ClientID, Issuer, AuthorizationURL, TokenURL, JWKSURL string
	ref                                                         string
}

var connectionReference = regexp.MustCompile(`^[A-Z2-7]{26}$`)
var connectionStorageError = errors.New("cannot access protected connection configuration")
var invalidConnection = problem{400, "请检查连接名称、标识、HTTPS 地址和凭据"}
var changedConnection = problem{409, "连接已变化或由服务器管理，请刷新后重试"}

func (s *Server) connectionDir() string {
	return filepath.Join(filepath.Dir(s.database), "connections")
}

func (s *Server) readConnection(kind, key, ref string) (connectionConfig, error) {
	var c connectionConfig
	if !connectionReference.MatchString(ref) {
		return c, connectionStorageError
	}
	path := filepath.Join(s.connectionDir(), ref)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return c, connectionStorageError
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Kind != kind || c.Key != key {
		return c, connectionStorageError
	}
	c.ref = ref
	return c, nil
}

func (s *Server) loadConnections() ([]connectionConfig, error) {
	rows, err := s.db.Query("SELECT kind,key,ref FROM managed_connections WHERE kind NOT IN ('answers','embeddings')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []connectionConfig
	for rows.Next() {
		var kind, key, ref string
		if err = rows.Scan(&kind, &key, &ref); err != nil {
			return nil, err
		}
		c, err := s.readConnection(kind, key, ref)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Server) saveConnectionFile(c connectionConfig) error {
	dir := s.connectionDir()
	if err := os.Mkdir(dir, 0700); err == nil {
		if syncDirectory(filepath.Dir(dir)) != nil {
			return connectionStorageError
		}
	} else if !os.IsExist(err) {
		return connectionStorageError
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return connectionStorageError
	}
	data, err := json.Marshal(c)
	if err != nil {
		return connectionStorageError
	}
	path := filepath.Join(dir, c.ref)
	if err = writeDocumentFile(path, data); err != nil || syncDirectory(dir) != nil {
		if !os.IsExist(err) {
			_ = os.Remove(path)
		}
		return connectionStorageError
	}
	return nil
}

func publicEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || !identityHTTPS(raw) || !validSignupOrigin("https://"+u.Host) {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return previewAddressAllowed(ip)
	}
	return host != "localhost" && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func (c connectionConfig) valid() bool {
	return providerKey.MatchString(c.Key) && strings.TrimSpace(c.Name) != "" && len(c.Name) <= 128 && len(c.Secret) <= 4096
}

func (c connectionConfig) provider(base string) (*identityProvider, error) {
	site := strings.TrimSuffix(c.Site, "/")
	u, err := url.Parse(site)
	if err != nil || !c.valid() || c.URL != "" || !identityHTTPS(site) || !validSignupOrigin("https://"+u.Host) || u.Path != base || strings.TrimSpace(c.Secret) == "" || len(c.ClientID) > 512 {
		return nil, invalidConnection
	}
	if c.Platform == "oidc" {
		for _, raw := range []string{c.Issuer, c.AuthorizationURL, c.TokenURL, c.JWKSURL} {
			if !publicEndpoint(raw) {
				return nil, invalidConnection
			}
		}
	}
	cfg := IdentityProvider{Key: c.Key, Name: c.Name, Type: c.Platform, ClientID: c.ClientID, Issuer: c.Issuer, AuthorizationURL: c.AuthorizationURL, TokenURL: c.TokenURL, JWKSURL: c.JWKSURL}
	// Validate DNS on every dial, including OIDC key refreshes. No proxy.
	p, err := buildIdentityProvider(site, cfg, c.Secret, &http.Transport{DialContext: dialPreview, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10})
	if err != nil {
		return nil, invalidConnection
	}
	p.configVersion = digest(c.ref)
	return p, nil
}

func (c connectionConfig) addHook(groups map[string]*groupHook, direct map[string]*webhook) error {
	bot := c.Kind == "direct" && c.Platform == "slack"
	if !c.valid() || (!bot && !publicEndpoint(c.URL)) || (bot && c.URL != "") || c.Site != "" || c.ClientID != "" || c.Issuer != "" || c.AuthorizationURL != "" || c.TokenURL != "" || c.JWKSURL != "" {
		return invalidConnection
	}
	if groups[c.Key] != nil || direct[c.Key] != nil {
		return changedConnection
	}
	u, _ := url.Parse(c.URL)
	switch c.Kind {
	case "group":
		h, err := buildGroupHook(GroupWebhook{Key: c.Key, Name: c.Name, Platform: c.Platform, Host: u.Host}, c.URL, c.Secret)
		if err != nil {
			return invalidConnection
		}
		h.configVersion = digest(c.ref)
		groups[c.Key] = h
	case "direct":
		h, err := newDirectHook(c.Platform, u.Host, "", c.URL, c.Secret)
		if err != nil {
			return invalidConnection
		}
		h.name, h.configVersion = c.Name, digest(c.ref)
		direct[c.Key] = h
	default:
		return invalidConnection
	}
	return nil
}

func (c *connectionConfig) replace(old connectionConfig) error {
	if c.Platform != old.Platform {
		return invalidConnection
	}
	if c.URL == "" {
		c.URL = old.URL
	}
	// Never forward an unchanged credential to an edited destination.
	if c.Secret == "" {
		if old.Secret != "" && (c.URL != old.URL || c.ClientID != old.ClientID || c.TokenURL != old.TokenURL) {
			return problem{400, "更改接收地址或客户端后，请重新填写密钥"}
		}
		c.Secret = old.Secret
	}
	return nil
}
