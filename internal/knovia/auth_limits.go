package knovia

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// The process owns one workspace. Limit both the cardinality and lifetime of
// counters, including those created for accounts that do not exist.
const maxAuthEntries = 32768

type bucket struct {
	last   time.Time
	credit time.Duration
}
type failures struct {
	last, until time.Time
	count       int
}
type authLimits struct {
	signups  sync.Map // verified signup digests currently being redeemed
	mu       sync.Mutex
	proxies  []netip.Prefix
	sources  map[string]bucket
	accounts map[string]failures
	slots    chan struct{}
}

func newAuthLimits(proxies string) (*authLimits, error) {
	a := &authLimits{
		sources: make(map[string]bucket), accounts: make(map[string]failures),
		slots: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2)),
	}
	if proxies != "" {
		for part := range strings.SplitSeq(proxies, ",") {
			p, err := netip.ParsePrefix(strings.TrimSpace(part))
			if err != nil || p.Bits() == 0 || p.Addr().Is4In6() {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q", part)
			}
			a.proxies = append(a.proxies, p.Masked())
		}
	}
	return a, nil
}

// X-Real-IP must be overwritten by the last trusted reverse proxy. A list
// or unparseable header never supplies the rate-limit identity.
func (a *authLimits) client(r *http.Request) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := peer.Addr().Unmap()
	for _, p := range a.proxies {
		if p.Contains(ip) && len(r.Header.Values("X-Real-IP")) == 1 {
			if real, err := netip.ParseAddr(r.Header.Get("X-Real-IP")); err == nil && real.Zone() == "" {
				return real.Unmap()
			}
		}
	}
	return ip
}

// A loopback reverse proxy may have a public Host even when it does not
// forward client addresses. Require a local host and a local peer for setup.
func (a *authLimits) localRequest(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().IsLoopback() || !a.client(r).IsLoopback() {
		return false
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = strings.Trim(r.Host, "[]")
	}
	ip, _ := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || ip.IsLoopback()
}

func loginKey(email string) string { return digest(strings.ToLower(strings.TrimSpace(email))) }

func (a *authLimits) reset(email string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.accounts, loginKey(email))
}

func (a *authLimits) clean(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, b := range a.sources {
		if now.Sub(b.last) >= time.Hour {
			delete(a.sources, k)
		}
	}
	for k, f := range a.accounts {
		if now.Sub(f.last) >= 15*time.Minute {
			delete(a.accounts, k)
		}
	}
}

// One token is represented by the time it takes to replenish it.
func (a *authLimits) take(key string, interval time.Duration, burst int, now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, ok := a.sources[key]
	capacity := time.Duration(burst) * interval
	if !ok {
		if len(a.sources) >= maxAuthEntries {
			return time.Minute
		}
		b.credit = capacity
	} else {
		b.credit = min(capacity, b.credit+now.Sub(b.last))
	}
	b.last = now
	defer func() { a.sources[key] = b }()
	if b.credit < interval {
		return interval - b.credit
	}
	b.credit -= interval
	return 0
}

func (a *authLimits) cooldown(key string, now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.accounts[key]
	if !ok && len(a.accounts) >= maxAuthEntries {
		return time.Minute
	}
	return max(0, f.until.Sub(now))
}

func (a *authLimits) record(key string, success bool, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if success {
		delete(a.accounts, key)
		return
	}
	f, ok := a.accounts[key]
	if !ok && len(a.accounts) >= maxAuthEntries {
		return
	}
	if now.Sub(f.last) >= 15*time.Minute {
		f = failures{}
	}
	f.last = now
	f.count++
	switch {
	case f.count >= 15:
		f.until = now.Add(15 * time.Minute)
	case f.count >= 10:
		f.until = now.Add(5 * time.Minute)
	case f.count >= 7:
		f.until = now.Add(2 * time.Minute)
	case f.count >= 5:
		f.until = now.Add(30 * time.Second)
	}
	a.accounts[key] = f
}

func retryAuth(w http.ResponseWriter, wait time.Duration) error {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
	return problem{429, "请求过于频繁，请稍后重试"}
}

func (s *Server) guardAuth(w http.ResponseWriter, r *http.Request, pattern string) error {
	interval, burst := 6*time.Second, 10
	switch pattern {
	case "POST /api/login", "POST /api/setup":
		interval, burst = 3*time.Second, 5
	case "POST /api/signup", "POST /api/account/reset/request":
		interval = 6 * time.Minute
	case "POST /api/login/{key}", "POST /api/admin/providers/{key}", "PUT /api/admin/connections", "PUT /api/admin/embeddings", "POST /api/admin/embeddings/test", "POST /api/admin/embeddings/models", "PUT /api/admin/answers", "POST /api/admin/answers/test", "POST /api/admin/answers/models", "POST /api/account/identities/{key}",
		"POST /api/signup/verify", "POST /api/account/reset", "POST /api/account/invitation", "POST /api/account/password":
	default:
		return nil
	}
	ip := s.auth.client(r)
	if wait := s.auth.take(pattern+" "+ip.String(), interval, burst, time.Now()); wait > 0 {
		return retryAuth(w, wait)
	}
	r.Body = maxRequestBody(w, r.Body, 8<<10)
	return nil
}

var errPasswordBusy = problem{503, "密码服务繁忙，请稍后重试"}

func (a *authLimits) hash(password string) ([]byte, error) {
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		return nil, errPasswordBusy
	}
	return hashAccountPassword(password)
}

// A valid fixed-cost comparison for unknown, disabled or passwordless accounts.
const dummyHash = "$2a$10$bp6Lo5lJaupmQXtvjHZCZu8jHgKYlDEU.AMaAs1Qv4YBBckD33B.e"

func (a *authLimits) matches(hash []byte, password string) (bool, error) {
	if len(password) > 72 {
		return false, nil
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		return false, errPasswordBusy
	}
	if len(hash) == 0 {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
		return false, nil
	}
	return bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil, nil
}
