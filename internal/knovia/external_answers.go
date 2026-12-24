package knovia

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ExternalAnswersConfig allowlists a single host and provider. Only the
// name, public key and exact host (including any port) are disclosed.
type ExternalAnswersConfig struct {
	Key              string `json:"key"`
	Name             string `json:"name"`
	Host             string `json:"host"`
	PrivateIP        string `json:"private_ip"`
	URLEnv           string `json:"url_env"`
	SecretEnv        string `json:"secret_env"`
	ProxyEnv         string `json:"proxy_env,omitempty"`
	Model            string `json:"model"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	DailyCalls       int    `json:"daily_calls"`
	DailyTokens      int64  `json:"daily_tokens,omitempty"`
	LegacyCostMicros int64  `json:"cost_micros,omitempty"`
}

type externalAnswers struct {
	ExternalAnswersConfig
	secret, fingerprint string
	plainHTTP           bool
}

func configureExternalAnswers(options Options) (*answerModel, error) {
	cfg := *options.ExternalAnswers
	invalid := errors.New("invalid external_answers configuration")
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = 8
	}
	if options.LocalAnswers != nil || !secretReference.MatchString(cfg.URLEnv) || !secretReference.MatchString(cfg.SecretEnv) || cfg.URLEnv == cfg.SecretEnv {
		return nil, invalid
	}
	var proxy *url.URL
	if cfg.ProxyEnv != "" {
		if !secretReference.MatchString(cfg.ProxyEnv) || cfg.ProxyEnv == cfg.URLEnv || cfg.ProxyEnv == cfg.SecretEnv {
			return nil, invalid
		}
		var err error
		proxy, err = parseAnswerProxy(os.Getenv(cfg.ProxyEnv))
		if err != nil || proxy == nil {
			return nil, invalid
		}
	}
	return buildExternalAnswers(cfg, os.Getenv(cfg.URLEnv), os.Getenv(cfg.SecretEnv), proxy)
}

func validAnswerSecret(secret string) bool {
	return secret != "" && len(secret) <= 4096 && !strings.ContainsFunc(secret, func(r rune) bool { return r < '!' || r > '~' })
}

func buildExternalAnswers(cfg ExternalAnswersConfig, address, secret string, proxy *url.URL) (*answerModel, error) {
	return buildRemoteModel(cfg, address, secret, proxy, "/chat/completions")
}
func buildRemoteModel(cfg ExternalAnswersConfig, address, secret string, proxy *url.URL, suffix string) (*answerModel, error) {
	invalid := errors.New("invalid external_answers configuration")
	if !providerKey.MatchString(cfg.Key) || strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.ContainsFunc(cfg.Name, unicode.IsControl) ||
		strings.TrimSpace(cfg.Model) == "" || len(cfg.Model) > 256 || strings.ContainsFunc(cfg.Model, unicode.IsControl) ||
		cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 || validateWorkspaceLimits(cfg.DailyCalls, cfg.DailyTokens) != nil {
		return nil, invalid
	}
	if len(address) > 2048 || !validAnswerSecret(secret) {
		return nil, invalid
	}
	// Apply the same exact-host HTTPS and private IP pin checks as webhooks
	// before configuring any model-specific proxy.
	h, err := newWebhook(cfg.Host, cfg.PrivateIP, address)
	path := strings.TrimPrefix(address, "https://"+cfg.Host)
	if err != nil || !groupPath.MatchString(path) || !strings.HasSuffix(path, suffix) {
		return nil, invalid
	}
	return newExternalAnswerModel(cfg, address, secret, *h.client, h.fingerprint, proxy), nil
}

func newExternalAnswerModel(cfg ExternalAnswersConfig, address, secret string, client http.Client, destination string, proxy *url.URL) *answerModel {
	client.Timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	if proxy != nil {
		tr := client.Transport.(*http.Transport)
		tr.Proxy = http.ProxyURL(proxy)
		tr.DialContext = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
		if cfg.PrivateIP != "" {
			// The tunnel targets the pin, TLS still authenticates the named host.
			tr.TLSClientConfig = &tls.Config{ServerName: (&url.URL{Host: cfg.Host}).Hostname()}
		}
		destination += "\x00" + proxy.String()
	}
	cfg.LegacyCostMicros = 0 // Accepted in old server configuration files only.
	identity := cfg
	identity.DailyCalls, identity.DailyTokens = 0, 0 // Quota edits do not change who receives documents.
	data, _ := json.Marshal(identity)
	provider := &externalAnswers{ExternalAnswersConfig: cfg, secret: secret, plainHTTP: strings.HasPrefix(address, "http://"), fingerprint: digest(string(data) + "\x00" + destination + "\x00" + secret)}
	return &answerModel{external: provider, endpoint: address, model: cfg.Model, client: client, dailyCalls: cfg.DailyCalls, dailyTokens: cfg.DailyTokens,
		slot: make(chan struct{}, 1), rate: authLimits{sources: make(map[string]bucket)}}
}

// Clear active approvals through the same audited transition as a manager
// losing access. Manual space changes record their own web event instead.
const resetExternalAnswerSpaces = `UPDATE external_answer_spaces SET authorizer=NULL WHERE authorizer IS NOT NULL;
 DELETE FROM external_answer_spaces;`

// Never carry approvals across replacement, removal, or reconfiguration.
// A fresh random revision also invalidates old previews on an A/B/A switch.
func syncExternalAnswers(tx *sql.Tx, model *answerModel) error {
	var next, previous string
	if model != nil && model.external != nil {
		next = model.external.fingerprint
	}
	var err error
	if err = tx.QueryRow("SELECT coalesce((SELECT fingerprint FROM external_answer_policy),'')").Scan(&previous); err != nil || previous == next {
		return err
	}
	if _, err = tx.Exec(resetExternalAnswerSpaces + " DELETE FROM external_answer_policy"); err != nil {
		return err
	}
	action := "answers.destination.remove"
	if next != "" {
		action = "answers.destination.configure"
		if _, err = tx.Exec("INSERT INTO external_answer_policy(singleton,fingerprint,revision) VALUES(1,?,?)", next, rand.Text()); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,0,0,'server','workspace',1,?,'success',?,'destination')`, rand.Text(), action, rand.Text()); err != nil {
		return err
	}
	return nil
}

type externalAnswerPolicy struct {
	Trusted            bool   `json:"trusted,omitempty"`
	Mode               string `json:"mode"`
	Tested             bool   `json:"tested"`
	PlainHTTP          bool   `json:"plainHTTP,omitempty"`
	Key                string `json:"key"`
	Name               string `json:"name"`
	Host               string `json:"host"`
	WorkspaceAllowed   bool   `json:"workspaceAllowed"`
	CanManageWorkspace bool   `json:"canManageWorkspace"`
	WorkspaceRevision  string `json:"workspaceRevision"`
	Revision           string `json:"revision"`
	SpaceAllowed       bool   `json:"spaceAllowed"`
	CanManageSpace     bool   `json:"canManageSpace"`
	SpaceName          string `json:"spaceName"`
	DirectoryName      string `json:"directoryName"`
	Disclosure         string `json:"disclosure"`
}

// A preview is a comparison key, never a grant. Always recompute from the
// active session, current scope labels, destination and both policy revisions.
func (model *answerModel) policy(tx *sql.Tx, u User, scope answerScope) (externalAnswerPolicy, error) {
	p := externalAnswerPolicy{Mode: "local", Name: model.model, Trusted: model.external == nil}
	var workspace, space string
	if err := tx.QueryRow("SELECT tested,revision FROM answer_model_state WHERE fingerprint=?", model.identity()).Scan(&p.Tested, &workspace); err != nil {
		return p, err
	}
	p.WorkspaceAllowed = p.Tested
	if a := model.trustedTransport; a != nil {
		p.PlainHTTP = a.plainHTTP
		p.Name = a.Name
		if a.Host != a.Name {
			p.Name += " · " + a.Host
		}
	}
	if a := model.external; a != nil {
		p.Mode, p.Key, p.Name, p.Host, p.PlainHTTP, p.CanManageWorkspace = "external", a.Key, a.Name, a.Host, a.plainHTTP, u.Admin
		if err := tx.QueryRow("SELECT allowed,revision FROM external_answer_policy WHERE fingerprint=?", a.fingerprint).Scan(&p.WorkspaceAllowed, &workspace); err != nil {
			return p, err
		}
		p.WorkspaceAllowed = p.WorkspaceAllowed && p.Tested
	}
	p.WorkspaceRevision = digest(fmt.Sprintf("%s/%d", workspace, u.ID))
	p.Revision = p.WorkspaceRevision
	if scope.Space == 0 {
		return p, nil
	}
	_, manager, err := spaceAccess(tx, u, scope.Space)
	if err != nil {
		return p, err
	}
	p.CanManageSpace = manager
	if err = tx.QueryRow(`SELECT s.name,coalesce(a.revision,''),EXISTS(
 SELECT 1 FROM active_managers m WHERE m.space_id=s.id AND m.user_id=a.authorizer)
 FROM active_spaces s LEFT JOIN external_answer_spaces a ON a.space_id=s.id WHERE s.id=?`, scope.Space).Scan(&p.SpaceName, &space, &p.SpaceAllowed); err != nil {
		return p, err
	}
	p.SpaceAllowed = p.WorkspaceAllowed && p.SpaceAllowed
	p.Revision = digest(fmt.Sprintf("%s/%d/%s/%q/%t", p.WorkspaceRevision, scope.Space, space, p.SpaceName, p.SpaceAllowed))
	if scope.Directory != 0 {
		page, err := readAnswerPage(tx, u, scope.Directory, false)
		if err != nil {
			return p, err
		}
		if page.Space != scope.Space {
			return p, sql.ErrNoRows
		}
		p.DirectoryName = page.Title
	}
	if p.SpaceAllowed && model.external != nil {
		p.Disclosure = digest(fmt.Sprintf("%s/%s/%#v/%q", workspace, p.Revision, scope, p.DirectoryName))
	}
	return p, nil
}

func (s *Server) previewExternalAnswers(w http.ResponseWriter, r *http.Request, u User) error {
	query := r.URL.Query()
	scope := answerScope{User: u.ID}
	var err error
	if scope.Space, err = strconv.ParseInt(query.Get("space"), 10, 64); err != nil || scope.Space < 0 {
		return problem{400, "请求格式无效"}
	}
	if query.Has("directory") {
		if scope.Directory, err = strconv.ParseInt(query.Get("directory"), 10, 64); err != nil || scope.Directory < 0 || scope.Directory != 0 && scope.Space == 0 {
			return problem{400, "请求格式无效"}
		}
	}
	if query.Has("includeExpired") {
		if scope.IncludeExpired, err = strconv.ParseBool(query.Get("includeExpired")); err != nil {
			return problem{400, "请求格式无效"}
		}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	p, err := s.answers.policy(tx, u, scope)
	if err != nil {
		return err
	}
	write(w, 200, p)
	return nil
}

func (s *Server) updateExternalAnswers(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Space    *int64 `json:"space"`
		Revision string `json:"revision"`
		Allowed  *bool  `json:"allowed"`
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(maxRequestBody(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if kind != "application/json" || d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Space == nil || *in.Space < 0 || in.Allowed == nil || in.Revision == "" {
		return problem{400, "请求格式无效"}
	}
	space, allow := *in.Space, *in.Allowed
	if id := r.PathValue("id"); id != "" && (space == 0 || strconv.FormatInt(space, 10) != id) {
		return sql.ErrNoRows
	}
	if space == 0 && !u.Admin {
		return sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	p, err := s.answers.policy(tx, u, answerScope{User: u.ID, Space: space})
	if err != nil {
		return err
	}
	if p.Revision != in.Revision || allow && (!p.Tested || space != 0 && !p.WorkspaceAllowed) {
		return problem{409, "问答外发设置已变化，请重新确认"}
	}
	current := p.WorkspaceAllowed
	if space != 0 {
		current = p.SpaceAllowed
	}
	if current != allow {
		if space == 0 {
			if _, err = tx.Exec(resetExternalAnswerSpaces); err == nil {
				_, err = tx.Exec("UPDATE external_answer_policy SET allowed=?,revision=?", allow, rand.Text())
			}
		} else {
			var actor any
			if allow {
				actor = u.ID
			}
			_, err = tx.Exec(`INSERT OR REPLACE INTO external_answer_spaces(space_id,revision,authorizer) VALUES(?,?,?)`, space, rand.Text(), actor)
		}
		if err != nil {
			return err
		}
		action := "answers.revoke"
		if allow {
			action = "answers.allow"
		}
		fields := "externalAnswers"
		if s.answers.external == nil {
			fields = "localAnswers"
		}
		if err = recordAuditAction(tx, u.ID, space, action, fields); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"allowed": allow})
	return nil
}

// Reserve once, before I/O. A timeout may still be billable, so failed
// attempts also consume budget. Neither a restart nor a policy edit resets it.
func (a *externalAnswers) reserveCall(tx *sql.Tx, day string) error {
	result, err := tx.Exec(`INSERT INTO external_answer_usage(day,calls) VALUES(?,1)
 ON CONFLICT(day) DO UPDATE SET calls=calls+1 WHERE ?=0 OR calls<?`, day, a.DailyCalls, a.DailyCalls)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errAnswerBudget
	}
	return err
}

// Establish a single connection, including any proxy negotiation and TLS,
// before rechecking access. Only then may the model receive the HTTP request.
// The same deadline covers connection setup, the check and the response.
func (a *answerModel) send(req *http.Request, check func(context.Context) error) (*http.Response, func(), error) {
	transport := a.external
	if transport == nil {
		transport = a.trustedTransport
	}
	if transport == nil {
		resp, err := a.client.Do(req)
		if err != nil {
			return nil, nil, err
		}
		return resp, func() { resp.Body.Close() }, nil
	}
	if transport.secret != "" {
		req.Header.Set("Authorization", "Bearer "+transport.secret)
	}
	tr := a.client.Transport.(*http.Transport)
	host := req.URL.Hostname()
	if tr.Proxy != nil && transport.PrivateIP != "" {
		host = transport.PrivateIP
	}
	ctx, cancel := context.WithTimeout(req.Context(), a.client.Timeout)
	conn, err := tr.NewClientConn(ctx, req.URL.Scheme, net.JoinHostPort(host, req.URL.Port()))
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if check != nil {
		err = check(ctx)
	}
	var resp *http.Response
	if err == nil {
		resp, err = conn.RoundTrip(req.WithContext(ctx))
	}
	if err != nil {
		conn.Close()
		cancel()
		return nil, nil, err
	}
	return resp, func() {
		resp.Body.Close()
		conn.Close()
		cancel()
	}, nil
}

func (s *Server) checkExternalAnswer(r *http.Request, u User, scope answerRange, sources []answerCitation) error {
	current, err := s.answerSourcesCurrent(r, u, scope, sources, func(tx *sql.Tx) error {
		// The call was already reserved. Recheck a new ban without rejecting the final permitted call.
		var disabled bool
		for _, id := range contributingSpaces(sources) {
			if err := tx.QueryRow("SELECT disabled FROM answer_member_meters WHERE space_id=? AND user_id=?", id, u.ID).Scan(&disabled); err != nil {
				return err
			}
			if disabled {
				return errMemberDisabled
			}
		}
		return nil
	})
	if err != nil || !current || r.Context().Err() != nil {
		return sql.ErrNoRows
	}
	return nil
}
