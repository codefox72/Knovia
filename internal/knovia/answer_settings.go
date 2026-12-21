package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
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

var invalidAnswerSettings = problem{400, "请检查模型名称、服务地址、密钥和调用限制"}

func (cfg answerSettings) build(secret string) (*answerModel, error) {
	if cfg.Mode == "off" && cfg == (answerSettings{Mode: "off"}) && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || !groupPath.MatchString(u.Path) || !strings.HasSuffix(u.Path, "/chat/completions") || strings.ContainsAny(cfg.Endpoint, "?#%\\") || cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 {
		return nil, invalidAnswerSettings
	}
	switch cfg.Mode {
	case "local":
		if secret != "" || cfg.Name != "" || cfg.DailyCalls != 0 || cfg.CostMicros != 0 {
			return nil, invalidAnswerSettings
		}
		return configureAnswers(Options{LocalAnswers: &LocalAnswersConfig{Endpoint: cfg.Endpoint, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds}})
	case "external":
		if !publicEndpoint(cfg.Endpoint) || cfg.CostMicros > 1_000_000_000 {
			return nil, invalidAnswerSettings
		}
		return buildExternalAnswers(ExternalAnswersConfig{Key: "workspace", Name: cfg.Name, Host: u.Host, Model: cfg.Model, TimeoutSeconds: cfg.TimeoutSeconds, DailyCalls: cfg.DailyCalls, CostMicros: cfg.CostMicros}, cfg.Endpoint, secret)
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
		if err != nil || c.Answers == nil {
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
		if in.Mode == "external" && in.Secret == "" && old.Secret != "" {
			if in.Endpoint != old.Answers.Endpoint {
				return problem{400, "更改接收地址或客户端后，请重新填写密钥"}
			}
			in.Secret = old.Secret
		}
		model, err = in.build(in.Secret)
		if err != nil {
			return invalidAnswerSettings
		}
	}
	if test {
		if model == nil {
			return invalidAnswerSettings
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		return testAnswerModel(w, r, model)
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

func testAnswerModel(w http.ResponseWriter, r *http.Request, model *answerModel) error {
	select {
	case model.slot <- struct{}{}:
		defer func() { <-model.slot }()
	default:
		return retryAuth(w, time.Second)
	}
	result := model.choose(r.Context(), &model.client, answerRequest{Question: "What is the sample code?", Synthesize: true},
		[]answerCitation{{Title: "Connection test", Quote: "The sample code is OK.", Verification: "valid"}})
	if result.Status != "answer" {
		return problem{400, "模型测试失败，请检查连接、密钥、超时和响应格式"}
	}
	write(w, 200, map[string]bool{"synthesis": len(result.points) > 0})
	return nil
}
