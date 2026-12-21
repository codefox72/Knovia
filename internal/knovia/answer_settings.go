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
	Mode           string `json:"mode"`
	Endpoint       string `json:"endpoint,omitempty"`
	Model          string `json:"model,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	Name           string `json:"name,omitempty"`
	DailyCalls     int    `json:"dailyCalls"`
}

var invalidAnswerSettings = problem{400, "问答模式与提交的配置不匹配，请重新选择模式"}
var invalidAnswerPath = problem{400, "服务地址请填写根地址、以 /v1 结尾的基础地址，或以 /chat/completions 结尾的完整地址"}

// Normalize the path before comparing the destination for key reuse. Never
// try other URLs on failure or change the scheme, host, port or path prefix.
func (cfg *answerSettings) normalizeEndpoint() error {
	if cfg.Mode != "local" && cfg.Mode != "external" {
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
		path = "/v1/chat/completions"
	case strings.HasSuffix(path, "/v1"):
		path += "/chat/completions"
	case !strings.HasSuffix(path, "/chat/completions"):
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
	if cfg.Mode == "off" && cfg == (answerSettings{Mode: "off"}) && secret == "" {
		return nil, nil
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 {
		return nil, problem{400, "超时秒数应为 1 至 30 的整数"}
	}
	if strings.TrimSpace(cfg.Model) == "" || len(cfg.Model) > 256 || strings.ContainsFunc(cfg.Model, unicode.IsControl) {
		return nil, problem{400, "请填写模型名称，最多 256 字节，不能含控制字符"}
	}
	switch cfg.Mode {
	case "local":
		if secret != "" || cfg.Name != "" || cfg.DailyCalls != 0 {
			return nil, invalidAnswerSettings
		}
		m, err := configureAnswers(Options{LocalAnswers: &LocalAnswersConfig{Endpoint: cfg.Endpoint, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds}})
		if err != nil {
			return nil, problem{400, "本机模型需要 HTTP 回环 IP 和端口，例如 http://127.0.0.1:11434/v1"}
		}
		return m, nil
	case "external":
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || !validSignupOrigin(u.Scheme+"://"+u.Host) || (u.Scheme != "http" && !publicEndpoint(cfg.Endpoint)) {
			return nil, problem{400, "请填写有效的 HTTP 或 HTTPS 服务地址，检查域名和端口"}
		}
		if cfg.Name == "" {
			cfg.Name = u.Host
		}
		if strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.ContainsFunc(cfg.Name, unicode.IsControl) {
			return nil, problem{400, "请填写服务名称，最多 128 字节，不能含控制字符"}
		}
		if cfg.DailyCalls < 0 || cfg.DailyCalls > 1_000_000 {
			return nil, problem{400, "每日调用上限应为 0 至 1000000 的整数"}
		}
		if (u.Scheme != "http" || secret != "") && !validAnswerSecret(secret) {
			return nil, problem{400, "请只填写 API 密钥，不要加 Bearer 前缀、空格或换行"}
		}
		provider := ExternalAnswersConfig{Key: "workspace", Name: cfg.Name, Host: u.Host, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds, DailyCalls: cfg.DailyCalls}
		if u.Scheme == "http" {
			client := http.Client{
				Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			return newExternalAnswerModel(provider, cfg.Endpoint, secret, client, digest(cfg.Endpoint)), nil
		}
		m, err := buildExternalAnswers(provider, cfg.Endpoint, secret)
		if err != nil {
			return nil, invalidAnswerPath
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
	Revision   string `json:"revision"`
	HasSecret  bool   `json:"hasSecret"`
	ServerMode string `json:"serverMode,omitempty"`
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
	if c.Answers != nil {
		v.answerSettings = *c.Answers
	}
	v.Revision = digest(c.ref + "/" + v.ServerMode)
	return v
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
	var in struct {
		answerSettings
		Revision    string `json:"revision"`
		Password    string `json:"password"`
		Secret      string `json:"secret"`
		LegacyCost  int64  `json:"costMicros"`
		ClearSecret bool   `json:"clearSecret"`
	}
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
	revision := s.answerSettingsView().Revision
	old := s.answerConnection
	s.answersMu.RUnlock()
	if in.Revision != revision {
		return changedConnection
	}
	if list {
		if in.Mode != "local" && in.Mode != "external" {
			return invalidAnswerSettings
		}
		// Discovery needs only the destination and credential.
		in.Model = "discovery"
		in.TimeoutSeconds = 10
		in.Name = ""
		if in.Mode == "external" {
			in.DailyCalls = 1
		}
	}
	model := s.defaultAnswers
	if in.Mode == "default" {
		if model == nil || in.answerSettings != (answerSettings{Mode: "default"}) || in.Secret != "" {
			return invalidAnswerSettings
		}
	} else {
		if err = in.normalizeEndpoint(); err != nil {
			return err
		}
		plain := in.Mode == "external" && strings.HasPrefix(in.Endpoint, "http://")
		if in.ClearSecret && (!plain || in.Secret != "") {
			return invalidAnswerSettings
		}
		if in.Mode == "external" && in.Secret == "" && old.Secret != "" && !in.ClearSecret {
			if in.Endpoint == old.Answers.Endpoint {
				in.Secret = old.Secret
			} else if !plain {
				return problem{400, "更改接收地址或客户端后，请重新填写密钥"}
			}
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
	if err = recordAuditAction(tx, user.ID, 0, "answers.settings", in.Mode); err != nil {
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
	result, status := model.choose(r.Context(), &model.client, answerRequest{Question: "What is the sample code?", Synthesize: true},
		[]answerCitation{{Title: "Connection test", Quote: "The sample code is OK.", Verification: "valid"}})
	if result.Status == "timeout" {
		return answerProbe{}, problem{400, "模型响应超时，请检查服务状态或增加超时秒数"}
	}
	switch status {
	case 0:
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
