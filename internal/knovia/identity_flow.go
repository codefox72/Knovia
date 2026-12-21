package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

const identityLifetime = 5 * time.Minute

// A restart cancels all outstanding codes and confirmations. Only the
// single browser that initiated a flow can consume it, once per step.
type identityFlow struct {
	links                                    int64
	subject, target                          string
	provider                                 *identityProvider
	purpose, state, nonce, verifier, session string
	user, revision                           int64
	expires                                  time.Time
	lang                                     language
}

type identityFlows struct {
	sync.Mutex
	active map[string]identityFlow
}

func (s *Server) flowCookie() string { return "__Host-knovia-identity-" + digest(s.basePath)[:12] }

func (s *Server) saveFlow(w http.ResponseWriter, f identityFlow) error {
	flows := &s.identityFlows
	flows.Lock()
	defer flows.Unlock()
	if flows.active == nil {
		flows.active = map[string]identityFlow{}
	}
	if len(flows.active) >= 4096 {
		return problem{429, "请求过于频繁，请稍后重试"}
	}
	browser := rand.Text()
	flows.active[browser] = f
	time.AfterFunc(time.Until(f.expires), func() { flows.Lock(); delete(flows.active, browser); flows.Unlock() })
	http.SetCookie(w, &http.Cookie{Name: s.flowCookie(), Value: browser, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(identityLifetime.Seconds())})
	return nil
}

func identitySession(r *http.Request) string {
	if cookie, err := readSessionCookie(r); err == nil {
		return digest(cookie.Value)
	}
	return ""
}

func (s *Server) flow(r *http.Request, state string, confirmation bool) (identityFlow, bool) {
	cookie, err := r.Cookie(s.flowCookie())
	if err != nil || (state == "" && !confirmation) {
		return identityFlow{}, false
	}
	flows := &s.identityFlows
	flows.Lock()
	defer flows.Unlock()
	f, ok := flows.active[cookie.Value]
	if !ok || (f.subject != "") != confirmation || f.session != identitySession(r) || !time.Now().Before(f.expires) {
		return identityFlow{}, false
	}
	if state != "" {
		if f.state != state || f.provider.Key != r.PathValue("key") {
			return identityFlow{}, false
		}
		delete(flows.active, cookie.Value)
	}
	return f, true
}

func (s *Server) startFlow(w http.ResponseWriter, r *http.Request, user User, f identityFlow) error {
	lang := user.lang
	if !lang.valid() {
		lang = s.defaultLanguage()
	}
	f.user, f.lang, f.session = user.ID, lang, identitySession(r)
	f.expires, f.state, f.nonce, f.verifier = time.Now().Add(identityLifetime), rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	if err := s.saveFlow(w, f); err != nil {
		return err
	}
	write(w, 200, map[string]string{"url": f.provider.authorize(f)})
	return nil
}

// Browsers omit the default HTTPS port. Keep the registered redirect URI
// verbatim for the provider, including its path and any explicit port.
func (p *identityProvider) matchesHost(host string) bool {
	callback, _ := url.Parse(p.client.RedirectURL)
	return strings.EqualFold(host, callback.Host) ||
		(callback.Port() == "443" && strings.EqualFold(host, strings.TrimSuffix(callback.Host, ":443")))
}

// Require an exact origin for JSON actions. The deployment's proxy forwards
// the original Host header. Redirects always use the configured site.
func identityOrigin(r *http.Request, p *identityProvider) bool {
	if p == nil || p.version == "" || !strings.EqualFold(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		return false
	}
	origin := r.Header.Get("Origin")
	return p.matchesHost(r.Host) && (origin == "" || strings.EqualFold(origin, "https://"+r.Host))
}

func (s *Server) identityPassword(w http.ResponseWriter, r *http.Request, user User, password string, admin bool) (*sql.Tx, error) {
	if admin && !user.Admin {
		return nil, problem{403, "需要管理员权限"}
	}
	key := loginKey(user.Email)
	if wait := s.auth.cooldown(key, time.Now()); wait > 0 {
		return nil, retryAuth(w, wait)
	}
	var hash []byte
	if err := s.readers.QueryRowContext(r.Context(), "SELECT password FROM users WHERE id=?", user.ID).Scan(&hash); err != nil {
		return nil, err
	}
	if len(hash) == 0 {
		return nil, problem{409, "请先添加其他登录方式"}
	}
	ok, err := s.auth.matches(hash, password)
	if err != nil {
		return nil, err
	}
	s.auth.record(key, ok, time.Now())
	if !ok {
		return nil, problem{400, "当前密码错误"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return nil, err
	}
	if err = verifyAccountSession(tx, r, user.ID, admin); err == nil {
		var id int64
		err = tx.QueryRow("SELECT id FROM users WHERE id=? AND password=?", user.ID, hash).Scan(&id)
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

var identityChanged = problem{409, "登录方式已变化，请重新检查"}

func (s *Server) changeProvider(w http.ResponseWriter, r *http.Request, user User) error {
	p := s.provider(r.PathValue("key"))
	if p != nil && p.configVersion != "" && (r.TLS == nil && !s.secureCookie || !p.matchesHost(r.Host)) {
		return problem{400, "请从配置的 HTTPS 站点访问并启用安全 Cookie"}
	}
	if !identityOrigin(r, p) {
		return sql.ErrNoRows
	}
	var in struct {
		Action, Password  string
		Members, Sessions *int
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	tx, err := s.identityPassword(w, r, user, in.Password, true)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revision int64
	var enabled, tested bool
	if err = tx.QueryRow("SELECT revision,enabled,tested FROM identity_providers WHERE instance=? AND config=?", p.Key, p.version).Scan(&revision, &enabled, &tested); err != nil {
		return err
	}
	switch in.Action {
	case "test":
		return s.startFlow(w, r, user, identityFlow{provider: p, purpose: "test", revision: revision})
	case "disable":
		if !enabled || in.Members == nil || in.Sessions == nil {
			return identityChanged
		}
		err = disableProvider(tx, p.Key, &providerEntry{Members: *in.Members, Sessions: *in.Sessions})
	case "enable":
		if !tested || enabled {
			return identityChanged
		}
		_, err = tx.Exec("UPDATE identity_providers SET enabled=1,revision=revision+1 WHERE instance=?", p.Key)
	default:
		return problem{400, "请求格式无效"}
	}
	if err != nil {
		return err
	}
	if err = recordAuditAction(tx, user.ID, 0, "identity."+in.Action, "provider"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func (f identityFlow) check(tx *sql.Tx, r *http.Request) error {
	if !time.Now().Before(f.expires) {
		return identityChanged
	}
	var current bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM identity_providers p
 WHERE instance=? AND config=? AND revision=? AND (enabled=1 OR ?='test')
 AND NOT EXISTS(SELECT 1 FROM identity_unlinks WHERE user_id=? AND provider=p.id AND revision>? AND ?='link'))`,
		f.provider.Key, f.provider.version, f.revision, f.purpose, f.user, f.links, f.purpose).Scan(&current); err != nil {
		return err
	}
	if !current {
		return identityChanged
	}
	if f.purpose == "login" {
		return nil
	}
	return verifyAccountSession(tx, r, f.user, f.purpose == "test")
}

func (s *Server) identityCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	target := "/"
	status := "expired"
	var lang language
	defer func() {
		if status != "" {
			target += "#identity=" + status + "&lang=" + string(lang)
		}
		http.Redirect(w, r, s.basePath+target, http.StatusSeeOther)
	}()
	q, err := url.ParseQuery(r.URL.RawQuery)
	if r.Method != "GET" || err != nil || len(q["state"]) != 1 {
		return
	}
	f, ok := s.flow(r, q.Get("state"), false)
	if !ok {
		return
	}
	p := f.provider
	lang = f.lang
	if !p.matchesHost(r.Host) {
		return
	}
	switch f.purpose {
	case "test":
		target = "/?settings=providers"
	case "link":
		target = "/?settings=identities"
	}
	var subject string
	var outcome identityOutcome
	if q.Has("error") {
		if len(q["error"]) != 1 || q.Get("error") == "" || q.Has("code") {
			return
		}
		switch q.Get("error") {
		case "server_error", "temporarily_unavailable":
			// Count only recognized availability failures from a current
			// flow. These callbacks do not require a token exchange.
			outcome = identityProviderFault
		case "unauthorized_client", "invalid_scope", "unsupported_response_type", "invalid_client", "invalid_request":
			// Explicit configuration failures invalidate an administrator's
			// proof. Individual grants cannot change provider health.
			outcome = identityGrantRejected
			if f.purpose == "test" {
				outcome = identityProviderFault
			}
		default:
			outcome = identityGrantRejected
		}
	} else {
		if len(q["code"]) != 1 || q.Get("code") == "" || len(q.Get("code")) > 4096 {
			return
		}
		// Recheck before contacting the provider and again after network I/O.
		check, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return
		}
		err = f.check(check, r)
		check.Rollback()
		if err != nil {
			return
		}
		subject, outcome = p.subject(r.Context(), f, q.Get("code"))
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if f.check(tx, r) != nil {
		return
	}
	if f.purpose == "login" {
		// Fallback to password sign-in at the validated page or notice.
		// The fragment is reserved for feedback until a successful login.
		target, _, _ = strings.Cut(f.target, "#")
	}
	if outcome == identityGrantRejected {
		status = "unavailable"
		if q.Get("error") == "access_denied" {
			status = "cancelled"
		}
		return
	}
	if identityProviderHealth(tx, p.Key, p.Name, outcome == identityVerified) != nil {
		status = "internal"
		return
	}
	if outcome == identityProviderFault {
		if f.purpose == "test" {
			if _, err = tx.Exec("UPDATE identity_providers SET tested=0 WHERE instance=? AND enabled=0", p.Key); err != nil {
				status = "internal"
				return
			}
		}
		status = "unavailable"
		if err = tx.Commit(); err != nil {
			status = "internal"
		}
		return
	}
	switch f.purpose {
	case "login":
		if err = f.signIn(tx, w, s.basePath, subject); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				status = "unlinked"
			}
			return
		}
		target = f.target
	case "link":
		var conflict bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM identity_links WHERE realm=? AND subject=?)", p.realm, subject).Scan(&conflict); err != nil {
			return
		}
		if conflict {
			// A local conflict still proves that the provider is healthy.
			if tx.Commit() != nil {
				status = "internal"
				return
			}
			status = "conflict"
			return
		}
		if tx.Commit() != nil {
			return
		}
		f.subject, f.state, f.verifier, f.nonce = subject, rand.Text(), "", ""
		if s.saveFlow(w, f) != nil {
			return
		}
	case "test":
		if _, err = tx.Exec("UPDATE identity_providers SET tested=1 WHERE instance=?", p.Key); err != nil {
			return
		}
		if recordAuditAction(tx, f.user, 0, "identity.test", "provider") != nil || tx.Commit() != nil {
			return
		}
	}
	status = ""
}
