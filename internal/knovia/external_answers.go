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
	Model            string `json:"model"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	DailyCalls       int    `json:"daily_calls"`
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
	return buildExternalAnswers(cfg, os.Getenv(cfg.URLEnv), os.Getenv(cfg.SecretEnv))
}

func validAnswerSecret(secret string) bool {
	return secret != "" && len(secret) <= 4096 && !strings.ContainsFunc(secret, func(r rune) bool { return r < '!' || r > '~' })
}

func buildExternalAnswers(cfg ExternalAnswersConfig, address, secret string) (*answerModel, error) {
	invalid := errors.New("invalid external_answers configuration")
	if !providerKey.MatchString(cfg.Key) || strings.TrimSpace(cfg.Name) == "" || len(cfg.Name) > 128 || strings.ContainsFunc(cfg.Name, unicode.IsControl) ||
		strings.TrimSpace(cfg.Model) == "" || len(cfg.Model) > 256 || strings.ContainsFunc(cfg.Model, unicode.IsControl) ||
		cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 || cfg.DailyCalls < 0 || cfg.DailyCalls > 1_000_000 {
		return nil, invalid
	}
	if len(address) > 2048 || !validAnswerSecret(secret) {
		return nil, invalid
	}
	// Same exact-host HTTPS policy as webhook delivery. Private addresses
	// need an explicit pin. No proxy, redirects, pooling or URL parameters.
	h, err := newWebhook(cfg.Host, cfg.PrivateIP, address)
	path := strings.TrimPrefix(address, "https://"+cfg.Host)
	if err != nil || !groupPath.MatchString(path) || !strings.HasSuffix(path, "/chat/completions") {
		return nil, invalid
	}
	return newExternalAnswerModel(cfg, address, secret, *h.client, h.fingerprint), nil
}

func newExternalAnswerModel(cfg ExternalAnswersConfig, address, secret string, client http.Client, destination string) *answerModel {
	client.Timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	cfg.LegacyCostMicros = 0 // Accepted in old server configuration files only.
	identity := cfg
	identity.DailyCalls = 0 // A quota edit does not change who receives documents.
	data, _ := json.Marshal(identity)
	provider := &externalAnswers{ExternalAnswersConfig: cfg, secret: secret, plainHTTP: strings.HasPrefix(address, "http://"), fingerprint: digest(string(data) + "\x00" + destination + "\x00" + secret)}
	return &answerModel{external: provider, endpoint: address, model: cfg.Model, client: client, slot: make(chan struct{}, 1), rate: authLimits{sources: make(map[string]bucket)}}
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
	p := externalAnswerPolicy{Mode: "local", Name: model.model}
	var workspace, space string
	if err := tx.QueryRow("SELECT tested,revision FROM answer_model_state WHERE fingerprint=?", model.identity()).Scan(&p.Tested, &workspace); err != nil {
		return p, err
	}
	p.WorkspaceAllowed = p.Tested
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

var errAnswerBudget = errors.New("external answer call budget exhausted")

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

// A DNS lookup or TLS handshake can outlive an authorization. Use a fresh,
// one-shot connection and hand it to HTTP only after a second live check.
// No writer is held while establishing the connection or calling the model.
func (s *Server) externalAnswerClient(r *http.Request, u User, scope answerRange, sources []answerCitation) *http.Client {
	client := s.answers.client
	tr := client.Transport.(*http.Transport).Clone()
	dial := tr.DialContext
	check := func(conn net.Conn) (net.Conn, error) {
		current, err := s.answerSourcesCurrent(r, u, scope, sources, func(tx *sql.Tx) error {
			// The call was already reserved. Recheck a new ban without rejecting the final permitted call.
			var disabled bool
			if err := tx.QueryRow("SELECT disabled FROM answer_member_meters WHERE space_id=? AND user_id=?", scope.Space, u.ID).Scan(&disabled); err != nil {
				return err
			}
			if disabled {
				return errMemberDisabled
			}
			return nil
		})
		if err != nil || !current || r.Context().Err() != nil {
			conn.Close()
			return nil, sql.ErrNoRows
		}
		return conn, nil
	}
	if s.answers.external.plainHTTP {
		tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(r.Context(), network, addr)
			if err != nil {
				return nil, err
			}
			return check(conn)
		}
	} else {
		tr.DialTLSContext = func(_ context.Context, network, addr string) (net.Conn, error) {
			// Transport can detach its dial context. Honor the original request's
			// cancellation and provider deadline throughout the last check.
			ctx := r.Context()
			raw, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			cfg := tr.TLSClientConfig.Clone()
			if cfg == nil {
				cfg = &tls.Config{}
			}
			cfg.ServerName, _, err = net.SplitHostPort(addr)
			if err != nil {
				raw.Close()
				return nil, err
			}
			conn := tls.Client(raw, cfg)
			if err = conn.HandshakeContext(ctx); err != nil {
				raw.Close()
				return nil, err
			}
			return check(conn)
		}
	}
	client.Transport = tr
	return &client
}
