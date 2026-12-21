package knovia

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Readers retain an immutable instance. Only the workspace writer changes
// the maps, and publishes them under the lock at transaction commit.
func (s *Server) provider(key string) *identityProvider {
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	return s.providers[key]
}

func (s *Server) hasProviders() bool {
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	return len(s.providers) > 0
}

func (s *Server) groupHook(key string) *groupHook {
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	return s.groupHooks[key]
}

func (s *Server) hasGroupHooks() bool {
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	return len(s.groupHooks) > 0
}

func (s *Server) directHook(key string) *webhook {
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	return s.mattermost[key]
}

func (s *Server) startHook(key string, group bool) {
	ctx, cancel := context.WithCancel(s.hookContext)
	s.hookStops[key] = cancel
	s.mattermostWorkers.Go(func() {
		if group {
			s.runGroupHook(ctx, key)
		} else {
			s.runMattermost(ctx, key)
		}
	})
}

type connectionChange struct {
	DefaultChannel *string
	connectionConfig
	Action, Password, ConfigVersion, ReuseVersion string
}

// Only copy a UI-managed address from the opposite purpose. Each connection
// keeps its own protected file and authorization, even after the source changes.
func (s *Server) reuseChatURL(c *connectionConfig, version string) error {
	if !supportsSharedURL(c.Platform) || c.URL != "" || c.Secret != "" {
		return invalidConnection
	}
	s.connectionMu.RLock()
	defer s.connectionMu.RUnlock()
	switch c.Kind {
	case "group":
		for _, h := range s.mattermost {
			if h.platform == c.Platform && h.configVersion == version {
				c.URL = h.address
				return nil
			}
		}
	case "direct":
		for _, h := range s.groupHooks {
			if h.platform == c.Platform && h.configVersion == version {
				c.URL = h.address
				return nil
			}
		}
	default:
		return invalidConnection
	}
	return changedConnection
}

func (s *Server) changeConnection(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in connectionChange
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	if in.Kind != "identity" && in.Kind != "group" && in.Kind != "direct" || !providerKey.MatchString(in.Key) {
		return invalidConnection
	}
	tx, err := s.identityPassword(w, r, user, in.Password, true)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c := in.connectionConfig
	c.Name = strings.TrimSpace(c.Name)
	if in.ReuseVersion != "" {
		if err := s.reuseChatURL(&c, in.ReuseVersion); err != nil {
			return err
		}
	}
	var ref string
	err = tx.QueryRow("SELECT ref FROM managed_connections WHERE kind=? AND key=?", c.Kind, c.Key).Scan(&ref)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	switch in.Action {
	case "create":
		if ref != "" || in.ConfigVersion != "" {
			return problem{409, "该实例标识已使用，请选择新的标识"}
		}
	case "delete", "update":
		if ref == "" || in.ConfigVersion != digest(ref) {
			return changedConnection
		}
		old, err := s.readConnection(c.Kind, c.Key, ref)
		if err != nil {
			return err
		}
		if in.Action == "update" {
			if err = c.replace(old); err != nil {
				return err
			}
		}
	default:
		return invalidConnection
	}
	remove := in.Action == "delete"
	c.ref = rand.Text()
	// Do not hold the registry lock while waiting for the database. A worker
	// holds its delivery lock through finalization, so never wait for it here.
	var current *webhook
	if c.Kind != "identity" {
		if h := s.groupHook(c.Key); h != nil {
			current = h.webhook
		} else {
			current = s.directHook(c.Key)
		}
		if current != nil && ref == "" {
			return problem{409, "该实例标识已使用，请选择新的标识"}
		}
		if current == nil && ref != "" {
			return changedConnection
		}
		if current != nil {
			if !current.delivery.TryLock() {
				return problem{429, "请求过于频繁，请稍后重试"}
			}
			defer current.delivery.Unlock()
		}
	}
	var publish func()
	if c.Kind == "identity" {
		publish, err = s.editProvider(tx, c, in.Action)
	} else {
		publish, err = s.editHook(tx, c, remove)
	}
	if err != nil {
		return err
	}
	if !remove && in.DefaultChannel != nil {
		if c.Kind != "group" {
			return badChannel
		}
		ch, err := groupChannel(c.Platform, *in.DefaultChannel)
		if err != nil {
			return err
		}
		if err = setDefaultChannel(tx, c.Key, ch); err != nil {
			return err
		}
	}
	if err = recordAuditAction(tx, user.ID, 0, "connection."+in.Action, c.Kind); err != nil {
		return err
	}
	if remove {
		_, err = tx.Exec("DELETE FROM managed_connections WHERE kind=? AND key=?", c.Kind, c.Key)
	} else {
		_, err = tx.Exec("INSERT INTO managed_connections(kind,key,ref) VALUES(?,?,?) ON CONFLICT(kind,key) DO UPDATE SET ref=excluded.ref", c.Kind, c.Key, c.ref)
		if err == nil {
			err = s.saveConnectionFile(c)
		}
	}
	if err != nil {
		return err
	}
	s.connectionMu.Lock()
	if s.hookContext.Err() != nil {
		err = context.Canceled
	} else {
		err = tx.Commit()
	}
	if err == nil {
		publish()
	}
	s.connectionMu.Unlock()
	if err != nil {
		if !remove {
			_ = os.Remove(filepath.Join(s.connectionDir(), c.ref))
		}
		return err
	}
	if ref != "" {
		_ = os.Remove(filepath.Join(s.connectionDir(), ref))
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) editHook(tx *sql.Tx, c connectionConfig, remove bool) (func(), error) {
	s.connectionMu.RLock()
	groups, direct := maps.Clone(s.groupHooks), maps.Clone(s.mattermost)
	s.connectionMu.RUnlock()
	delete(groups, c.Key)
	delete(direct, c.Key)
	if !remove {
		if err := c.addHook(groups, direct); err != nil {
			return nil, err
		}
	}
	if err := syncHooks(tx, groups, direct); err != nil {
		return nil, err
	}
	return func() {
		s.groupHooks, s.mattermost = groups, direct
		if stop := s.hookStops[c.Key]; stop != nil {
			stop()
			delete(s.hookStops, c.Key)
		}
		if !remove {
			s.startHook(c.Key, c.Kind == "group")
		}
	}, nil
}

func (s *Server) editProvider(tx *sql.Tx, c connectionConfig, action string) (func(), error) {
	current := s.provider(c.Key)
	if (current == nil) != (action == "create") {
		return nil, changedConnection
	}
	var exists, enabled, bound bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM identity_providers WHERE instance=?1),
 EXISTS(SELECT 1 FROM identity_providers WHERE instance=?1 AND enabled),
 EXISTS(SELECT 1 FROM identity_links JOIN identity_providers ON provider=identity_providers.id WHERE instance=?1)`, c.Key).Scan(&exists, &enabled, &bound); err != nil {
		return nil, err
	}
	if enabled {
		return nil, problem{409, "请先停用此提供方再修改配置"}
	}
	if action == "create" && exists {
		return nil, problem{409, "该实例标识已使用，请选择新的标识"}
	}
	var p *identityProvider
	var err error
	if action != "delete" {
		p, err = c.provider(s.basePath)
		if err != nil {
			return nil, err
		}
		// A bound subject must never be authenticated by new signing keys or
		// endpoints chosen by an administrator editing a previous configuration.
		if current != nil && (current.realm != p.realm || bound && (current.ClientID != p.ClientID || current.JWKSURL != p.JWKSURL || current.TokenURL != p.TokenURL || current.AuthorizationURL != p.AuthorizationURL)) {
			return nil, problem{409, "更换身份源或已绑定的客户端请使用新的实例标识"}
		}
		_, err = tx.Exec(`INSERT INTO identity_providers(instance,realm,name,config) VALUES(?,?,?,?)
 ON CONFLICT(instance) DO UPDATE SET name=excluded.name,config=excluded.config,revision=revision+1,tested=0`, c.Key, p.realm, p.Name, p.version)
	} else {
		_, err = tx.Exec("UPDATE identity_providers SET config='',revision=revision+1,tested=0 WHERE instance=?", c.Key)
	}
	if err != nil {
		return nil, err
	}
	return func() {
		if p == nil {
			delete(s.providers, c.Key)
		} else {
			s.providers[c.Key] = p
		}
	}, nil
}
