package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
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
	DailyCalls     int    `json:"dailyCalls,omitempty"`
	CostMicros     int64  `json:"costMicros,omitempty"`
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
		if secret != "" || cfg.Name != "" || cfg.DailyCalls != 0 || cfg.CostMicros != 0 {
			return nil, invalidAnswerSettings
		}
		m, err := configureAnswers(Options{LocalAnswers: &LocalAnswersConfig{Endpoint: cfg.Endpoint, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds}})
		if err != nil {
			return nil, problem{400, "本机模型需要 HTTP 回环 IP 和端口，例如 http://127.0.0.1:11434/v1"}
		}
		return m, nil
	case "external":
		if !publicEndpoint(cfg.Endpoint) {
			return nil, problem{400, "外部模型需要公网 HTTPS 地址，请检查协议、域名和端口"}
		}
		if strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.ContainsFunc(cfg.Name, unicode.IsControl) {
			return nil, problem{400, "请填写服务名称，最多 128 字节，不能含控制字符"}
		}
		if cfg.DailyCalls < 1 || cfg.DailyCalls > 1_000_000 {
			return nil, problem{400, "每日调用上限应为 1 至 1000000 的整数"}
		}
		if cfg.CostMicros < 0 || cfg.CostMicros > 1_000_000_000 {
			return nil, problem{400, "每次估算费用应为 0 至 1000000000 的整数"}
		}
		if !validAnswerSecret(secret) {
			return nil, problem{400, "请只填写 API 密钥，不要加 Bearer 前缀、空格或换行"}
		}
		u, _ := url.Parse(cfg.Endpoint)
		m, err := buildExternalAnswers(ExternalAnswersConfig{Key: "workspace", Name: cfg.Name, Host: u.Host, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds, DailyCalls: cfg.DailyCalls, CostMicros: cfg.CostMicros}, cfg.Endpoint, secret)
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
	if err = syncExternalAnswers(tx, s.answers); err != nil {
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
		write(w, 200, s.answerSettingsView())
		return nil
	}
	var in struct {
		answerSettings
		Revision string `json:"revision"`
		Password string `json:"password"`
		Secret   string `json:"secret"`
	}
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	tx, err := s.identityPassword(w, r, user, in.Password, true)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	test := r.Method == "POST"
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
	old := s.answerConnection
	model := s.defaultAnswers
	if in.Mode == "default" {
		if model == nil || in.answerSettings != (answerSettings{Mode: "default"}) || in.Secret != "" {
			return invalidAnswerSettings
		}
	} else {
		if err = in.normalizeEndpoint(); err != nil {
			return err
		}
		if in.Mode == "external" && in.Secret == "" && old.Secret != "" {
			if in.Endpoint != old.Answers.Endpoint {
				return problem{400, "更改接收地址或客户端后，请重新填写密钥"}
			}
			in.Secret = old.Secret
		}
		model, err = in.build(in.Secret)
		if err != nil {
			return err
		}
	}
	if test {
		if model == nil {
			return invalidAnswerSettings
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		return testAnswerModel(w, r, model, user.lang)
	}
	if err = syncExternalAnswers(tx, model); err != nil {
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
	write(w, 200, s.answerSettingsView())
	return nil
}

func testAnswerModel(w http.ResponseWriter, r *http.Request, model *answerModel, lang language) error {
	select {
	case model.slot <- struct{}{}:
		defer func() { <-model.slot }()
	default:
		return retryAuth(w, time.Second)
	}
	result, status := model.choose(r.Context(), &model.client, answerRequest{Question: "What is the sample code?", Synthesize: true},
		[]answerCitation{{Title: "Connection test", Quote: "The sample code is OK.", Verification: "valid"}})
	if result.Status == "timeout" {
		return problem{400, "模型响应超时，请检查服务状态或增加超时秒数"}
	}
	switch status {
	case 0:
		return problem{400, "无法连接模型服务，请检查服务地址、网络和证书"}
	case http.StatusOK:
		if result.Status != "answer" {
			return problem{400, "已连接模型服务，但样例未返回有效引用，请检查 Chat Completions 响应格式"}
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
		case 429:
			hint = "模型服务限制了请求，请检查服务商额度或稍后重试"
		}
		return problem{400, fmt.Sprintf("HTTP %d · %s", status, lang.text(hint))}
	}
	write(w, 200, map[string]bool{"synthesis": len(result.points) > 0})
	return nil
}
