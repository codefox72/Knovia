package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// IdentityProvider is an operator-defined confidential client. Browser requests
// can only select its key. GitHub endpoints are fixed by the application.
type IdentityProvider struct {
	Key              string `json:"key"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	ClientID         string `json:"client_id"`
	SecretEnv        string `json:"secret_env"`
	Issuer           string `json:"issuer"`
	AuthorizationURL string `json:"authorization_url"`
	TokenURL         string `json:"token_url"`
	JWKSURL          string `json:"jwks_url"`
}

const identitySchema = `
CREATE TABLE IF NOT EXISTS identity_providers(
 id INTEGER PRIMARY KEY,instance TEXT NOT NULL UNIQUE,realm TEXT NOT NULL,
 name TEXT NOT NULL,config TEXT NOT NULL DEFAULT '',revision INTEGER NOT NULL DEFAULT 0,
 tested INTEGER NOT NULL DEFAULT 0,enabled INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS identity_links(
 id INTEGER PRIMARY KEY AUTOINCREMENT,provider INTEGER NOT NULL REFERENCES identity_providers(id),
 realm TEXT NOT NULL,subject TEXT NOT NULL,user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL DEFAULT 0,UNIQUE(realm,subject),UNIQUE(provider,user_id)
);
CREATE TABLE IF NOT EXISTS identity_sessions(
 token TEXT PRIMARY KEY REFERENCES sessions(token) ON DELETE CASCADE,
 binding INTEGER NOT NULL REFERENCES identity_links(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS identity_sessions_binding ON identity_sessions(binding);
-- Login starts without knowing the subject. Snapshot this monotonic watermark
-- so a later bind, suspension or restoration cannot validate an earlier code.
CREATE TABLE IF NOT EXISTS identity_revision(singleton INTEGER PRIMARY KEY CHECK(singleton=1), latest INTEGER NOT NULL);
INSERT OR IGNORE INTO identity_revision VALUES(1,0);
CREATE TRIGGER IF NOT EXISTS identity_link_added AFTER INSERT ON identity_links BEGIN
 UPDATE identity_revision SET latest=latest+1;
 UPDATE identity_links SET revision=(SELECT latest FROM identity_revision) WHERE id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS identity_suspended AFTER INSERT ON suspended_users BEGIN
 UPDATE identity_revision SET latest=latest+1;
 UPDATE identity_links SET revision=(SELECT latest FROM identity_revision) WHERE user_id=NEW.user_id;
END;
CREATE TRIGGER IF NOT EXISTS identity_restored AFTER DELETE ON suspended_users BEGIN
 UPDATE identity_revision SET latest=latest+1;
 UPDATE identity_links SET revision=(SELECT latest FROM identity_revision) WHERE user_id=OLD.user_id;
END;
-- Keep only a per-member counter, never the subject of a removed binding.
CREATE TABLE IF NOT EXISTS identity_unlinks(
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 provider INTEGER NOT NULL REFERENCES identity_providers(id),
 revision INTEGER NOT NULL, PRIMARY KEY(user_id,provider)
);
CREATE TRIGGER IF NOT EXISTS identity_revoke_binding BEFORE DELETE ON identity_links BEGIN
 UPDATE identity_revision SET latest=latest+1;
 INSERT OR REPLACE INTO identity_unlinks SELECT OLD.user_id, OLD.provider,latest FROM identity_revision
 WHERE EXISTS(SELECT 1 FROM users WHERE id=OLD.user_id);
 DELETE FROM sessions WHERE token IN (SELECT token FROM identity_sessions WHERE binding=OLD.id);
END;
`

type identityProvider struct {
	IdentityProvider
	client                        oauth2.Config
	httpClient                    *http.Client
	verifier                      *oidc.IDTokenVerifier
	realm, version, configVersion string
}

var providerKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var secretReference = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func identityHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(raw, "?#\\") && u.RawPath == ""
}

func newIdentityProvider(site string, cfg IdentityProvider) (*identityProvider, error) {
	if !secretReference.MatchString(cfg.SecretEnv) {
		return nil, errors.New("invalid identity provider configuration")
	}
	return buildIdentityProvider(site, cfg, os.Getenv(cfg.SecretEnv), http.DefaultTransport)
}
func buildIdentityProvider(site string, cfg IdentityProvider, secret string, transport http.RoundTripper) (*identityProvider, error) {
	invalid := errors.New("invalid identity provider configuration")
	if !providerKey.MatchString(cfg.Key) || strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.TrimSpace(cfg.ClientID) == "" {
		return nil, invalid
	}
	p := &identityProvider{IdentityProvider: cfg}
	p.client = oauth2.Config{ClientID: cfg.ClientID, ClientSecret: secret, RedirectURL: site + "/auth/callback/" + cfg.Key}
	switch cfg.Type {
	case "github":
		if cfg.Issuer != "" || cfg.AuthorizationURL != "" || cfg.TokenURL != "" || cfg.JWKSURL != "" {
			return nil, invalid
		}
		p.realm = "github:" + cfg.Key
		p.client.Endpoint = oauth2.Endpoint{AuthURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token", AuthStyle: oauth2.AuthStyleInParams}
	case "oidc":
		if !identityHTTPS(cfg.Issuer) || !identityHTTPS(cfg.AuthorizationURL) || !identityHTTPS(cfg.TokenURL) || !identityHTTPS(cfg.JWKSURL) {
			return nil, invalid
		}
		p.realm = cfg.Issuer
		p.client.Scopes = []string{"openid"}
		p.client.Endpoint = oauth2.Endpoint{AuthURL: cfg.AuthorizationURL, TokenURL: cfg.TokenURL, AuthStyle: oauth2.AuthStyleInHeader}
	default:
		return nil, invalid
	}
	if p.client.ClientSecret != "" {
		data, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		p.version = digest(site + "\x00" + string(data) + "\x00" + p.client.ClientSecret)
	}
	p.initProtocol(transport)
	return p, nil
}

// Persist only a fingerprint of the operator configuration. Removing a
// provider or replacing its configuration leaves the bindings intact, but
// requires a fresh test. A key can never change identity domains.
func (s *Server) configureIdentity(options Options) error {
	site := strings.TrimSuffix(options.IdentitySite, "/")
	if len(options.IdentityProviders) != 0 {
		u, err := url.Parse(site)
		if err != nil || !identityHTTPS(site) || u.Path != s.basePath {
			return errors.New("identity_site must be an HTTPS URL matching base_path")
		}
		s.secureCookie = true
	}
	// Insert new instances in configuration order. The public sign-in list
	// and impact previews use the stable ID assigned on first registration.
	var providers []*identityProvider
	for _, cfg := range options.IdentityProviders {
		p, err := newIdentityProvider(site, cfg)
		if err != nil {
			return err
		}
		providers = append(providers, p)
	}
	for _, c := range options.managed {
		if c.Kind != "identity" {
			continue
		}
		p, err := c.provider(s.basePath)
		if err != nil {
			return err
		}
		providers = append(providers, p)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s.providers = make(map[string]*identityProvider)
	for _, p := range providers {
		if s.providers[p.Key] != nil {
			return errors.New("duplicate identity provider key")
		}
		s.providers[p.Key] = p
		var realm string
		if err = tx.QueryRow(`INSERT INTO identity_providers(instance,realm,name) VALUES(?,?,?)
 ON CONFLICT(instance) DO UPDATE SET name=CASE WHEN realm=excluded.realm THEN excluded.name ELSE name END
 RETURNING realm`, p.Key, p.realm, p.Name).Scan(&realm); err != nil {
			return err
		}
		if realm != p.realm {
			return errors.New("identity provider source changed, choose a new key")
		}
	}
	rows, err := tx.Query("SELECT instance, config FROM identity_providers")
	if err != nil {
		return err
	}
	defer rows.Close()
	versions := map[string]string{}
	for rows.Next() {
		var key, version string
		if err = rows.Scan(&key, &version); err != nil {
			return err
		}
		versions[key] = version
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for key, old := range versions {
		version := ""
		if p := s.providers[key]; p != nil {
			version = p.version
		}
		if version != old {
			if err = disableProvider(tx, key, nil); err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE identity_providers SET config=? WHERE instance=?", version, key); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type providerEntry struct {
	ConfigVersion    string `json:"configVersion,omitempty"`
	Site             string `json:"site,omitempty"`
	AuthorizationURL string `json:"authorizationUrl,omitempty"`
	TokenURL         string `json:"tokenUrl,omitempty"`
	JWKSURL          string `json:"jwksUrl,omitempty"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Callback         string `json:"callback"`
	ClientID         string `json:"clientId"`
	Issuer           string `json:"issuer,omitempty"`
	Ready            bool   `json:"ready"`
	Tested           bool   `json:"tested"`
	Enabled          bool   `json:"enabled"`
	Members          int    `json:"members"`
	Sessions         int    `json:"sessions"`
}

func (s *Server) adminProviders(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT instance,tested,enabled,` + identityImpact + ` ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	list := []providerEntry{}
	for rows.Next() {
		var entry providerEntry
		if err = rows.Scan(&entry.Key, &entry.Tested, &entry.Enabled, &entry.Members, &entry.Sessions); err != nil {
			return err
		}
		if p := s.provider(entry.Key); p != nil {
			if p.configVersion != "" {
				entry.ConfigVersion = p.configVersion
				entry.Site = strings.TrimSuffix(p.client.RedirectURL, "/auth/callback/"+p.Key)
				entry.AuthorizationURL, entry.TokenURL, entry.JWKSURL = p.AuthorizationURL, p.TokenURL, p.JWKSURL
			}
			entry.Name, entry.Type, entry.ClientID, entry.Issuer = p.Name, p.Type, p.ClientID, p.Issuer
			entry.Callback, entry.Ready = p.client.RedirectURL, p.version != ""
			list = append(list, entry)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, list)
	return nil
}

const identityImpact = `
 (SELECT count(*) FROM identity_links l WHERE l.provider=p.id AND l.user_id NOT IN (SELECT user_id FROM suspended_users)),
 (SELECT count(*) FROM identity_sessions i JOIN sessions USING(token) JOIN identity_links l ON l.id=i.binding WHERE l.provider=p.id AND expires>unixepoch())
 FROM identity_providers p`

func disableProvider(tx *sql.Tx, key string, preview *providerEntry) error {
	var enabled bool
	var name string
	var actualMembers, actualSessions int
	if err := tx.QueryRow("SELECT enabled,name,"+identityImpact+" WHERE instance=?", key).Scan(&enabled, &name, &actualMembers, &actualSessions); err != nil {
		return err
	}
	if preview != nil && (preview.Members != actualMembers || preview.Sessions != actualSessions) {
		return identityChanged
	}
	if _, err := tx.Exec("UPDATE identity_providers SET revision=revision+1,enabled=0,tested=0 WHERE instance=?", key); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE token IN (
 SELECT i.token FROM identity_sessions i JOIN identity_links l ON i.binding=l.id JOIN identity_providers p ON p.id=l.provider WHERE p.instance=?)`, key); err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	rows, err := tx.Query(`SELECT l.user_id FROM identity_links l JOIN identity_providers p ON p.id=l.provider WHERE p.instance=? AND l.user_id NOT IN (SELECT user_id FROM suspended_users)`, key)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		if err = identityNotice(tx, id, "providerDisabled", key, name); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if preview == nil {
		return recordAuditAction(tx, 0, 0, "identity.disable", "provider")
	}
	return nil
}
