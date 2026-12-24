package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Only a random reference goes into SQLite. A restored workspace does not
// inherit a model endpoint or credentials from its archive.
type answerSettings struct {
	Trusted        bool   `json:"trusted,omitempty"`
	PrivateIP      string `json:"privateIP,omitempty"`
	Mode           string `json:"mode"`
	Endpoint       string `json:"endpoint,omitempty"`
	Proxy          string `json:"proxy,omitempty"`
	Model          string `json:"model,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	Name           string `json:"name,omitempty"`
	DailyCalls     int    `json:"dailyCalls"`
	DailyTokens    int64  `json:"dailyTokens"`
}

var invalidAnswerSettings = problem{400, "问答模式与提交的配置不匹配，请重新选择模式"}
var invalidAnswerPath = problem{400, "服务地址请填写根地址、以 /v1 结尾的基础地址，或以 /chat/completions 结尾的完整地址"}

func validateWorkspaceLimits(calls int, tokens int64) error {
	if calls < 0 || calls > 1_000_000 {
		return problem{400, "每日调用上限应为 0 至 1000000 的整数"}
	}
	if tokens < 0 || tokens > 1<<53-1 {
		return problem{400, "每日 token 上限应为 0 至 9007199254740991 的整数"}
	}
	return nil
}

func parseAnswerProxy(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || (u.Scheme != "http" && u.Scheme != "socks5h") ||
		u.Port() == "" || !validSignupOrigin("http://"+u.Host) || (u.Path != "" && u.Path != "/") ||
		u.RawPath != "" || strings.ContainsAny(raw, "?#\\") {
		return nil, problem{400, "代理地址请填写 http://主机:端口 或 socks5h://主机:端口，勿包含路径、查询参数或片段"}
	}
	if u.User != nil {
		user := u.User.Username()
		password, _ := u.User.Password()
		if user == "" || password == "" || strings.Contains(user, ":") || strings.ContainsFunc(user+password, unicode.IsControl) ||
			(u.Scheme == "socks5h" && (len(user) > 255 || len(password) > 255)) {
			return nil, problem{400, "代理认证信息无效，请检查用户名和密码"}
		}
	}
	u.Path = ""
	return u, nil
}

// Normalize the path before comparing the destination for key reuse. Never
// try other URLs on failure or change the scheme, host, port or path prefix.
func (cfg *answerSettings) normalizeEndpoint() error {
	return cfg.normalizeModelPath("/chat/completions")
}

func (cfg answerSettings) auditMode() string {
	if cfg.Mode == "local" || cfg.Trusted {
		return "trusted"
	}
	if cfg.configurable() {
		return "confirm"
	}
	return cfg.Mode
}

// The unified form submits "service". Keep "external" for existing
// connections and older clients.
func (cfg answerSettings) configurable() bool {
	return cfg.Mode == "service" || cfg.Mode == "external"
}

func (cfg *answerSettings) normalizeModelPath(suffix string) error {
	if cfg.Mode != "local" && !cfg.configurable() {
		return nil
	}
	raw := strings.TrimSpace(cfg.Endpoint)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || len(raw) > 2048 || strings.ContainsAny(raw, "?#%\\") || u.RawPath != "" {
		return problem{400, "服务地址无效，请检查域名和端口，勿包含账号、查询参数或片段"}
	}
	path := strings.TrimSuffix(u.Path, "/")
	switch {
	case path == "":
		path = "/v1" + suffix
	case strings.HasSuffix(path, "/v1"):
		path += suffix
	case !strings.HasSuffix(path, suffix):
		if suffix == "/embeddings" {
			return problem{400, "请填写向量服务地址或以 /embeddings 结尾的接口地址"}
		}
		return invalidAnswerPath
	}
	u.Path = path
	if !groupPath.MatchString(path) || len(u.String()) > 2048 {
		return invalidAnswerPath
	}
	cfg.Endpoint = u.String()
	return nil
}

func (cfg answerSettings) build(secret string) (*answerModel, error) {
	return cfg.buildModel(secret, "/chat/completions")
}

func (cfg answerSettings) buildModel(secret, suffix string) (*answerModel, error) {
	if (cfg.Trusted || cfg.PrivateIP != "") && !cfg.configurable() {
		return nil, invalidAnswerSettings
	}
	if cfg.Mode == "off" && cfg == (answerSettings{Mode: "off"}) && secret == "" {
		return nil, nil
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 {
		return nil, problem{400, "超时秒数应为 1 至 30 的整数"}
	}
	if strings.TrimSpace(cfg.Model) == "" || len(cfg.Model) > 256 || strings.ContainsFunc(cfg.Model, unicode.IsControl) {
		return nil, problem{400, "请填写模型名称，最多 256 字节，不能含控制字符"}
	}
	if err := validateWorkspaceLimits(cfg.DailyCalls, cfg.DailyTokens); err != nil {
		return nil, err
	}
	// A plain direct loopback address retains its original identity when
	// re-saved with trust enabled. The address alone never grants trust.
	if cfg.Mode == "local" || (cfg.Mode == "service" && cfg.Trusted && strings.HasPrefix(cfg.Endpoint, "http://") && cfg.PrivateIP == "" && secret == "" && cfg.Name == "" && cfg.Proxy == "") {
		if secret != "" || cfg.Name != "" || cfg.Proxy != "" {
			return nil, invalidAnswerSettings
		}
		m, err := configureAnswers(Options{LocalAnswers: &LocalAnswersConfig{Endpoint: cfg.Endpoint, Model: cfg.Model,
			TimeoutSeconds: cfg.TimeoutSeconds, DailyCalls: cfg.DailyCalls, DailyTokens: cfg.DailyTokens}})
		if err == nil {
			return m, nil
		}
		if cfg.Mode == "local" {
			return nil, problem{400, "本机模型需要 HTTP 回环 IP 和端口，例如 http://127.0.0.1:11434/v1"}
		}
	}
	if cfg.configurable() {
		proxy, err := parseAnswerProxy(cfg.Proxy)
		if err != nil {
			return nil, err
		}
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || !validSignupOrigin(u.Scheme+"://"+u.Host) || (u.Scheme != "http" && u.Scheme != "https") || (u.Scheme == "http" && cfg.PrivateIP != "") || (u.Scheme == "https" && !publicEndpoint(cfg.Endpoint) && cfg.PrivateIP == "") {
			return nil, problem{400, "请填写有效的 HTTP 或 HTTPS 服务地址，检查域名和端口"}
		}
		if cfg.Name == "" {
			cfg.Name = u.Host
		}
		if strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.ContainsFunc(cfg.Name, unicode.IsControl) {
			return nil, problem{400, "请填写服务名称，最多 128 字节，不能含控制字符"}
		}
		if (u.Scheme != "http" || secret != "") && !validAnswerSecret(secret) {
			return nil, problem{400, "请只填写 API 密钥，不要加 Bearer 前缀、空格或换行"}
		}
		provider := ExternalAnswersConfig{Key: "workspace", Name: cfg.Name, Host: u.Host, Model: cfg.Model,
			TimeoutSeconds: cfg.TimeoutSeconds, DailyCalls: cfg.DailyCalls, DailyTokens: cfg.DailyTokens}
		var m *answerModel
		if u.Scheme == "http" {
			client := http.Client{
				Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			m = newExternalAnswerModel(provider, cfg.Endpoint, secret, client, digest(cfg.Endpoint), proxy)
		} else {
			provider.PrivateIP = cfg.PrivateIP
			m, err = buildRemoteModel(provider, cfg.Endpoint, secret, proxy, suffix)
			if err != nil {
				return nil, invalidAnswerPath
			}
		}
		if cfg.Trusted {
			m.trustedTransport = m.external
			m.external = nil
		}
		return m, nil
	}
	return nil, invalidAnswerSettings
}

func (s *Server) loadAnswerSettings() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s.answers = s.defaultAnswers
	var ref string
	err = tx.QueryRow("SELECT ref FROM managed_connections WHERE kind='answers' AND key='workspace'").Scan(&ref)
	if err == nil {
		c, err := s.readConnection("answers", "workspace", ref)
		if err != nil || c.Answers == nil || c.Answers.normalizeEndpoint() != nil {
			return connectionStorageError
		}
		if s.answers, err = c.Answers.build(c.Secret); err != nil {
			return connectionStorageError
		}
		s.answerConnection = c
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = syncAnswerModel(tx, s.answers, false, false); err != nil {
		return err
	}
	return tx.Commit()
}

// Keep a single, stable model throughout source checks, inference and history.
// Writers never wait for readers while holding a database transaction.
func (s *Server) answerRoute(pattern string, handle endpoint) {
	external := strings.HasSuffix(pattern, "/external")
	s.route(pattern, true, func(w http.ResponseWriter, r *http.Request, u User) error {
		s.answersMu.RLock()
		defer s.answersMu.RUnlock()
		if s.answers == nil || external && s.answers.external == nil {
			return sql.ErrNoRows
		}
		return handle(w, r, u)
	})
}

type answerSettingsView struct {
	SupportsTokens bool        `json:"supportsTokens"`
	Usage          answerUsage `json:"usage"`
	Tested         bool        `json:"tested"`
	answerSettings
	Revision     string `json:"revision"`
	HasSecret    bool   `json:"hasSecret"`
	HasProxyAuth bool   `json:"hasProxyAuth,omitempty"`
	ServerMode   string `json:"serverMode,omitempty"`
}

func (s *Server) answerSettingsView() answerSettingsView {
	c := s.answerConnection
	v := answerSettingsView{answerSettings: answerSettings{Mode: "off"}, HasSecret: c.Secret != ""}
	if s.defaultAnswers != nil {
		v.ServerMode = "local"
		if s.defaultAnswers.external != nil {
			v.ServerMode = "external"
		}
		v.Mode = "default"
	}
	return connectionView(c, v)
}

func connectionView(c connectionConfig, v answerSettingsView) answerSettingsView {
	if c.Answers != nil {
		v.answerSettings = *c.Answers
		if v.Proxy != "" {
			proxy, err := parseAnswerProxy(v.Proxy)
			v.Proxy = ""
			if err == nil {
				v.HasProxyAuth = proxy.User != nil
				proxy.User = nil
				v.Proxy = proxy.String()
			}
		}
	}
	v.Revision = digest(c.ref + "/" + v.ServerMode)
	return v
}

type modelUpdate struct {
	answerSettings
	TokenLimit     *int64 `json:"dailyTokens"`
	Revision       string `json:"revision"`
	Password       string `json:"password"`
	Secret         string `json:"secret"`
	LegacyCost     int64  `json:"costMicros"`
	ClearSecret    bool   `json:"clearSecret"`
	ClearProxyAuth bool   `json:"clearProxyAuth"`
}

func (in *modelUpdate) prepare(previous answerSettingsView, old connectionConfig) error {
	plain := in.configurable() && strings.HasPrefix(in.Endpoint, "http://")
	in.Proxy = strings.TrimSpace(in.Proxy)
	if in.configurable() && in.Proxy != "" {
		proxy, err := parseAnswerProxy(in.Proxy)
		if err != nil {
			return err
		}
		if in.ClearProxyAuth && proxy.User != nil {
			return invalidAnswerSettings
		}
		in.Proxy = proxy.String()
		if previous.HasProxyAuth && !in.ClearProxyAuth && in.Proxy == previous.Proxy {
			in.Proxy = old.Answers.Proxy
		}
	}
	if in.ClearSecret && (!plain || in.Secret != "") {
		return invalidAnswerSettings
	}
	if in.configurable() && in.Secret == "" && old.Secret != "" && !in.ClearSecret {
		if in.Endpoint == old.Answers.Endpoint && in.PrivateIP == old.Answers.PrivateIP && in.Trusted == old.Answers.Trusted {
			// An HTTP proxy can read the model's bearer token.
			if plain && in.Proxy != old.Answers.Proxy {
				return problem{400, "更改 HTTP 模型的代理后，请重新填写 API 密钥或选择不使用密钥"}
			}
			in.Secret = old.Secret
		} else if !plain || in.Trusted != old.Answers.Trusted {
			return problem{400, "更改接收地址或客户端后，请重新填写密钥"}
		}
	}
	return nil
}
func (s *Server) manageAnswers(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" {
		s.answersMu.RLock()
		defer s.answersMu.RUnlock()
		return s.writeAnswerSettings(w)
	}
	var in modelUpdate
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	tx, err := s.identityPassword(w, r, user, in.Password, true)
	if err != nil {
		return err
	}
	// Do not hold the SQLite writer during model discovery or a sample request.
	if err = tx.Commit(); err != nil {
		return err
	}
	list := strings.HasSuffix(r.URL.Path, "/models")
	test := r.Method == "POST"
	// Snapshot the saved destination before network I/O and compare its
	// revision again before applying changes. Slow tests must not block
	// session reads or revocation of existing authorizations.
	s.answersMu.RLock()
	previous := s.answerSettingsView()
	old := s.answerConnection
	s.answersMu.RUnlock()
	if in.Revision != previous.Revision {
		return changedConnection
	}
	// A disabled token field is omitted. Preserve a paused limit until the
	// administrator explicitly clears it, including when the unified form
	// resaves a legacy local or external connection.
	sameMode := in.Mode == previous.Mode || in.Mode == "service" && (previous.Mode == "local" || previous.Mode == "external")
	if in.TokenLimit != nil {
		in.DailyTokens = *in.TokenLimit
	} else if sameMode {
		in.DailyTokens = previous.DailyTokens
	}
	if list {
		if in.Mode != "local" && !in.configurable() {
			return invalidAnswerSettings
		}
		// Discovery needs only the destination and credential.
		in.Model = "discovery"
		in.TimeoutSeconds = 10
		in.Name = ""
		in.DailyCalls, in.DailyTokens = 0, 0
	}
	model := s.defaultAnswers
	if in.ClearProxyAuth && !in.configurable() {
		return invalidAnswerSettings
	}
	if in.Mode == "default" {
		if model == nil || in.answerSettings != (answerSettings{Mode: "default"}) || in.Secret != "" {
			return invalidAnswerSettings
		}
	} else {
		if err = in.normalizeEndpoint(); err != nil {
			return err
		}
		if err = in.prepare(previous, old); err != nil {
			return err
		}
		model, err = in.build(in.Secret)
		if err != nil {
			return err
		}
	}
	if list {
		return listAnswerModels(w, r, model)
	}
	var result answerProbe
	if model != nil {
		result, err = testAnswerModel(r, model, user.lang)
		if err != nil {
			return err
		}
		if !test && !result.SupportsTokens && in.DailyTokens > 0 && (!sameMode || in.DailyTokens != previous.DailyTokens) {
			return problem{400, "当前模型未返回 token 用量，只能限制调用次数"}
		}
	} else if test {
		return invalidAnswerSettings
	}
	if test {
		s.answersMu.RLock()
		defer s.answersMu.RUnlock()
	} else {
		if !s.answersMu.TryLock() {
			return retryAuth(w, time.Second)
		}
		defer s.answersMu.Unlock()
	}
	if in.Revision != s.answerSettingsView().Revision {
		return changedConnection
	}
	tx, err = s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	if test {
		result.Active = s.answers.identity() == model.identity()
		if result.Active {
			if _, err = tx.Exec("UPDATE answer_model_state SET tested=1,supports_tokens=? WHERE fingerprint=?", result.SupportsTokens, model.identity()); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		write(w, 200, result)
		return nil
	}
	if err = syncAnswerModel(tx, model, true, result.SupportsTokens); err != nil {
		return err
	}
	if err = recordAuditAction(tx, user.ID, 0, "answers.settings", in.auditMode()); err != nil {
		return err
	}
	var next connectionConfig
	if in.Mode == "default" || in.Mode == "off" && s.defaultAnswers == nil {
		_, err = tx.Exec("DELETE FROM managed_connections WHERE kind='answers' AND key='workspace'")
	} else {
		cfg := in.answerSettings
		next = connectionConfig{Kind: "answers", Key: "workspace", ref: rand.Text(), Answers: &cfg, Secret: in.Secret}
		_, err = tx.Exec("INSERT INTO managed_connections(kind,key,ref) VALUES('answers','workspace',?) ON CONFLICT(kind,key) DO UPDATE SET ref=excluded.ref", next.ref)
		if err == nil {
			err = s.saveConnectionFile(next)
		}
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		if next.ref != "" {
			_ = os.Remove(filepath.Join(s.connectionDir(), next.ref))
		}
		return err
	}
	s.answerConnection, s.answers = next, model
	if old.ref != "" {
		_ = os.Remove(filepath.Join(s.connectionDir(), old.ref))
	}
	return s.writeAnswerSettings(w)
}

type answerProbe struct {
	Synthesis      bool `json:"synthesis"`
	Active         bool `json:"active"`
	SupportsTokens bool `json:"supportsTokens"`
}

func testAnswerModel(r *http.Request, model *answerModel, lang language) (answerProbe, error) {
	select {
	case model.slot <- struct{}{}:
		defer func() { <-model.slot }()
	default:
		return answerProbe{}, problem{429, "请求过于频繁，请稍后重试"}
	}
	result, status := model.choose(r.Context(), answerRequest{Question: "What is the sample code?", Synthesize: true},
		[]answerCitation{{Title: "Connection test", Quote: "The sample code is OK.", Verification: "valid"}}, nil)
	if result.Status == "timeout" {
		return answerProbe{}, problem{400, "模型响应超时，请检查服务状态或增加超时秒数"}
	}
	switch status {
	case 0:
		if model.client.Transport.(*http.Transport).Proxy != nil {
			return answerProbe{}, problem{400, "无法通过代理连接模型服务，请检查代理设置、服务地址和证书"}
		}
		return answerProbe{}, problem{400, "无法连接模型服务，请检查服务地址、网络和证书"}
	case http.StatusOK:
		if result.Status != "answer" {
			return answerProbe{}, problem{400, "已连接模型服务，但样例未返回有效引用，请检查 Chat Completions 响应格式"}
		}
	default:
		hint := "模型服务返回错误，请检查服务状态"
		switch status {
		case 400, 422:
			hint = "模型服务拒绝了请求，请核对模型名称和 Chat Completions 参数"
		case 401, 403:
			hint = "模型服务拒绝访问，请核对 API 密钥和模型权限"
		case 404, 405:
			hint = "未找到可用接口，请核对完整服务地址和模型名称"
		case 407:
			hint = "代理认证信息无效，请检查用户名和密码"
		case 503:
			hint = result.diagnostic
		case 429:
			hint = "模型服务限制了请求，请检查服务商额度或稍后重试"
		}
		return answerProbe{}, problem{400, fmt.Sprintf("HTTP %d · %s", status, lang.text(hint))}
	}
	return answerProbe{Synthesis: len(result.points) > 0, SupportsTokens: result.usage.Reported > 0}, nil
}

// Gateway error details can contain credentials, upstream addresses and
// account data. Only recognize a bounded set of diagnostic categories.
func answerGatewayHint(body io.Reader) string {
	const unavailable = "聊天接口暂时不可用，请检查网关日志和上游服务，或选择其他聊天模型"
	var reply struct {
		Error struct {
			Message string
			Code    any
			Type    string
		}
		Message string
	}
	raw, err := io.ReadAll(io.LimitReader(body, 8193))
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &reply) != nil {
		return unavailable
	}
	code, _ := reply.Error.Code.(string)
	message := strings.ToLower(strings.Join([]string{code, reply.Error.Type, reply.Error.Message, reply.Message}, " "))
	for _, part := range []string{"无可用渠道", "無可用渠道", "可用渠道不存在", "no available channel", "no_available_channel", "no eligible channel", "no channels available", "channel_not_found"} {
		if strings.Contains(message, part) {
			return "当前分组下该模型无可用渠道，请核对令牌分组、渠道启用状态和渠道中的模型 ID"
		}
	}
	for _, part := range []string{"overload", "at capacity", "server busy", "服务繁忙", "服务过载"} {
		if strings.Contains(message, part) {
			return "模型服务繁忙，请稍后重试或选择其他聊天模型"
		}
	}
	return unavailable
}
