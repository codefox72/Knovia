package knovia

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type smtpConfig struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Security      string `json:"security"`
	Username      string `json:"username"`
	Password      string `json:"-"`
	From          string `json:"from"`
	BaseURL       string `json:"baseURL"`
	SignupEnabled bool   `json:"signupEnabled"`
}

type smtpSettingsView struct {
	smtpConfig
	PasswordSet bool `json:"passwordSet"`
}

const smtpSettingsQuery = `SELECT host,port,security,username,password,sender,base_url,signup_enabled FROM smtp_settings WHERE singleton=1`

func scanSMTPSettings(row *sql.Row) (smtpConfig, error) {
	var c smtpConfig
	err := row.Scan(&c.Host, &c.Port, &c.Security, &c.Username, &c.Password, &c.From, &c.BaseURL, &c.SignupEnabled)
	return c, err
}

func (s *Server) smtpSettings(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	c, err := scanSMTPSettings(s.db.QueryRowContext(r.Context(), smtpSettingsQuery))
	if err != nil {
		return err
	}
	write(w, http.StatusOK, smtpSettingsView{c, c.Password != ""})
	return nil
}

type smtpSettingsInput struct {
	smtpConfig
	Password *string `json:"password"`
	Signup   *bool   `json:"signupEnabled"`
}

func (in smtpSettingsInput) resolve(old smtpConfig) (smtpConfig, error) {
	c := in.smtpConfig
	if in.Signup != nil {
		c.SignupEnabled = *in.Signup
	} else {
		c.SignupEnabled = old.SignupEnabled
	}
	c.Host = strings.TrimSpace(c.Host)
	c.Username = strings.TrimSpace(c.Username)
	c.From = strings.TrimSpace(c.From)
	c.BaseURL = strings.TrimSuffix(strings.TrimSpace(c.BaseURL), "/")
	if in.Password != nil {
		c.Password = *in.Password
	} else if c.Username != "" && old.Password != "" {
		if !strings.EqualFold(c.Host, old.Host) || c.Port != old.Port || c.Security != old.Security || c.Username != old.Username {
			return smtpConfig{}, problem{400, "更改 SMTP 主机、端口、加密方式或用户名后，请重新输入密码"}
		}
		c.Password = old.Password
	}
	return c, c.validate()
}

func (s *Server) saveSMTPSettings(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in smtpSettingsInput
	if err := read(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	defer s.auditRejectedChange(r, tx, &failure, u.ID, 0, 1, "workspace", "settings.smtp", "smtp")
	old, err := scanSMTPSettings(tx.QueryRowContext(ctx, smtpSettingsQuery))
	if err != nil {
		return err
	}
	c, err := in.resolve(old)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE smtp_settings SET host=?,port=?,security=?,username=?,password=?,sender=?,base_url=?,signup_enabled=? WHERE singleton=1`,
		c.Host, c.Port, c.Security, c.Username, c.Password, c.From, c.BaseURL, c.SignupEnabled); err != nil {
		return err
	}
	if !c.SignupEnabled {
		if _, err = tx.ExecContext(ctx, "UPDATE signup_requests SET token=NULL WHERE token IS NOT NULL"); err != nil {
			return err
		}
	}
	if old != c {
		fields := changedFields(map[string]bool{
			"host": old.Host != c.Host, "port": old.Port != c.Port, "security": old.Security != c.Security,
			"username": old.Username != c.Username, "password": old.Password != c.Password, "from": old.From != c.From,
			"baseURL": old.BaseURL != c.BaseURL, "signupEnabled": old.SignupEnabled != c.SignupEnabled,
		})
		if err = recordAuditAction(tx, u.ID, 0, "settings.smtp", fields); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, smtpSettingsView{c, c.Password != ""})
	return nil
}

func (s *Server) signupSettings(w http.ResponseWriter, r *http.Request, user User) (failure error) {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	type settings struct {
		Enabled  bool            `json:"signupEnabled"`
		Approval bool            `json:"signupApprovalRequired"`
		Domains  json.RawMessage `json:"signupAllowedDomains"`
	}
	var result settings
	load := func(q reader) error {
		var domains []byte
		err := q.QueryRow(`SELECT signup_enabled,signup_approval_required,
			(SELECT json_group_array(domain ORDER BY rowid) FROM signup_allowed_domains)
			FROM smtp_settings JOIN workspace_settings USING(singleton) WHERE singleton=1`).
			Scan(&result.Enabled, &result.Approval, &domains)
		result.Domains = domains
		return err
	}
	if r.Method == http.MethodGet {
		if err := load(s.db); err != nil {
			return err
		}
		write(w, http.StatusOK, result)
		return nil
	}
	var input struct {
		Enabled  *bool    `json:"signupEnabled"`
		Approval *bool    `json:"signupApprovalRequired"`
		Domains  []string `json:"signupAllowedDomains"`
	}
	if err := read(w, r, &input); err != nil {
		return err
	}
	if input.Enabled == nil && input.Approval == nil && input.Domains == nil {
		return problem{400, "请选择注册设置"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, true); err != nil {
		return err
	}
	defer s.auditRejectedChange(r, tx, &failure, user.ID, 0, 1, "workspace", "settings.signup", "signup")
	if err = load(tx); err != nil {
		return err
	}
	old := result
	if input.Enabled != nil {
		if *input.Enabled {
			config, err := scanSMTPSettings(tx.QueryRowContext(r.Context(), smtpSettingsQuery))
			if err != nil {
				return err
			}
			config.SignupEnabled = true
			if err = config.validate(); err != nil {
				return err
			}
		} else if _, err = tx.Exec("UPDATE signup_requests SET token=NULL WHERE token IS NOT NULL"); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE smtp_settings SET signup_enabled=? WHERE singleton=1", *input.Enabled); err != nil {
			return err
		}
	}
	if input.Approval != nil {
		if _, err = tx.Exec("UPDATE workspace_settings SET signup_approval_required=? WHERE singleton=1", *input.Approval); err != nil {
			return err
		}
	}
	// Older clients omit this field. An explicit empty list removes the restriction.
	if input.Domains != nil {
		if _, err = tx.Exec("DELETE FROM signup_allowed_domains"); err != nil {
			return err
		}
		for i, value := range input.Domains {
			domain := strings.TrimPrefix(strings.TrimSpace(value), "@")
			if !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") || net.ParseIP(domain) != nil || !validSMTPHost(domain) {
				return problem{400, fmt.Sprintf(user.lang.text("第 %d 项无效。请输入有效的邮箱域名，例如 gmail.com。请勿填写完整邮箱、网址或通配符。"), i+1)}
			}
			if _, err = tx.Exec("INSERT INTO signup_allowed_domains(domain) VALUES(?) ON CONFLICT(domain) DO NOTHING", strings.ToLower(domain)); err != nil {
				return err
			}
		}
	}
	if err = load(tx); err != nil {
		return err
	}
	fields := changedFields(map[string]bool{"signupEnabled": old.Enabled != result.Enabled, "signupApprovalRequired": old.Approval != result.Approval, "signupAllowedDomains": string(old.Domains) != string(result.Domains)})
	if fields != "unchanged" {
		if err = recordAuditAction(tx, user.ID, 0, "settings.signup", fields); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}

func (s *Server) checkSMTPConnection(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	r.Body = maxRequestBody(w, r.Body, 64<<10)
	var in smtpSettingsInput
	if err := read(w, r, &in); err != nil {
		return err
	}
	old, err := scanSMTPSettings(s.db.QueryRowContext(r.Context(), smtpSettingsQuery))
	if err != nil {
		return err
	}
	c, err := in.resolve(old)
	if err != nil {
		return err
	}
	if c.Host == "" || c.From == "" {
		return problem{400, "请填写 SMTP 主机和发件人地址"}
	}
	if err = s.recheckManagementScope(r, u, 0); err != nil {
		return err
	}
	err = withSMTP(r.Context(), c, nil)
	return s.finishSMTPTest(w, r, u, "smtp.connect", "connection", err)
}

func (s *Server) testSMTPSettings(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	r.Body = maxRequestBody(w, r.Body, 4<<10)
	var in struct {
		Email *string `json:"email"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	recipient := u.Email
	if in.Email != nil {
		recipient = strings.TrimSpace(*in.Email)
	}
	if !validMailbox(recipient) {
		return problem{400, "请输入有效的测试收件邮箱"}
	}
	ctx := r.Context()
	c, err := scanSMTPSettings(s.db.QueryRowContext(ctx, smtpSettingsQuery))
	if err != nil {
		return err
	}
	if c.Host == "" || c.From == "" {
		return problem{400, "请先保存 SMTP 主机和发件人地址"}
	}
	if err := c.validate(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, u, 0); err != nil {
		return err
	}
	err = sendSMTPMail(ctx, c, recipient, u.lang.text("Knovia SMTP 测试邮件"), u.lang.text("这封邮件通过工作区已保存的 SMTP 设置发送。\r\n"))
	return s.finishSMTPTest(w, r, u, "smtp.test", "delivery", err)
}

func (s *Server) finishSMTPTest(w http.ResponseWriter, r *http.Request, u User, action, field string, failure error) error {
	ctx := context.WithoutCancel(r.Context())
	if failure != nil {
		auditFailure(ctx, s.db, u.ID, 0, "workspace", 1, action, field, "failed")
		return failure
	}
	// SMTP may take seconds. Keep network I/O outside the writer.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = recordAuditAction(tx, u.ID, 0, action, field); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, nil)
	return nil
}

func (c smtpConfig) validate() error {
	switch c.Security {
	case "starttls", "tls", "none":
	default:
		return problem{400, "请选择 SMTP 连接方式"}
	}
	if c.Port < 1 || c.Port > 65535 {
		return problem{400, "请输入有效的 SMTP 端口"}
	}
	if c.Host != "" && !validSMTPHost(c.Host) {
		return problem{400, "请输入有效的 SMTP 主机名或 IP 地址"}
	}
	if c.From != "" && !validMailbox(c.From) {
		return problem{400, "请输入有效的发件人邮箱"}
	}
	if c.BaseURL != "" && !validSignupOrigin(c.BaseURL) {
		return problem{400, "请输入站点的 HTTP 或 HTTPS 地址，省略路径和查询参数"}
	}
	if (c.Username == "") != (c.Password == "") || strings.ContainsAny(c.Username, "\x00\r\n") ||
		strings.ContainsRune(c.Password, '\x00') || len(c.Username) > 1024 || len(c.Password) > 4096 {
		return problem{400, "请输入配套的 SMTP 用户名和密码"}
	}
	if c.Username != "" && c.Security == "none" {
		return problem{400, "使用 SMTP 认证时请选择 STARTTLS 或 TLS"}
	}
	if c.SignupEnabled && (c.Host == "" || c.From == "" || c.BaseURL == "") {
		return problem{400, "请先填写 SMTP 主机、发件人邮箱和站点地址"}
	}
	return nil
}

var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func validSMTPHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(strings.TrimSuffix(host, "."), ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validSignupOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !validSMTPHost(u.Hostname()) ||
		u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		return err == nil && n > 0 && n <= 65535
	}
	return !strings.HasSuffix(u.Host, ":")
}

func validMailbox(address string) bool {
	if len(address) > 254 {
		return false
	}
	for _, c := range address {
		if c < '!' || c > '~' {
			return false
		}
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Name == "" && parsed.Address == address
}

// Match the complete domain of the verified address. Only an empty list
// permits arbitrary domains. All three checks run in the caller's transaction.
func checkSignupDomain(tx *sql.Tx, email string) error {
	domain := email[strings.LastIndexByte(email, '@')+1:]
	var allowed bool
	if err := tx.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM signup_allowed_domains)
		OR EXISTS(SELECT 1 FROM signup_allowed_domains WHERE domain=?)`, domain).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return errSignupDomain
	}
	return nil
}

var errSignupDomain = problem{403, "该邮箱域名不允许自行注册，请更换邮箱或联系工作区管理员。"}

// Numeric verification expires sooner than the emailed link.
const activeSignupCode = `signup_requests.issued>unixepoch()-600 AND
	EXISTS(SELECT 1 FROM signup_codes WHERE request_id=signup_requests.id)`

var errInvalidSignupVerification = problem{400, "验证码或验证链接无效、已过期或已使用"}

func (s *Server) requestSignup(w http.ResponseWriter, r *http.Request, _ User) error {
	r.Body = maxRequestBody(w, r.Body, 4<<10)
	var in struct{ Email string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	email := strings.TrimSpace(in.Email)
	if !validMailbox(email) {
		return problem{400, "请输入有效的邮箱地址"}
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := scanSMTPSettings(tx.QueryRowContext(ctx, smtpSettingsQuery+" AND EXISTS(SELECT 1 FROM users)"))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !c.SignupEnabled) {
		return problem{403, "自助注册未开启"}
	}
	if err != nil {
		return err
	}
	if err = checkSignupDomain(tx, email); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM signup_requests WHERE issued<=unixepoch()-3600 AND expires<=unixepoch()"); err != nil {
		return err
	}
	var send bool
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM users WHERE email=?1)
		AND NOT EXISTS(SELECT 1 FROM pending_signups WHERE email=?1)
		AND NOT EXISTS(SELECT 1 FROM member_invitations WHERE email=?1 AND expires>unixepoch())
		AND NOT EXISTS(SELECT 1 FROM signup_requests WHERE email=?1 AND issued>unixepoch()-60)
		AND (SELECT count(*) FROM signup_requests WHERE email=?1 AND issued>unixepoch()-3600)<3
		AND (SELECT count(*) FROM signup_requests WHERE issued>unixepoch()-3600)<30`, email).Scan(&send)
	if err != nil {
		return err
	}
	var linkToken, code string
	if send {
		linkToken, err = token()
		if err != nil {
			return err
		}
		value, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return err
		}
		code = fmt.Sprintf("%06d", value.Int64())
		key := digest(linkToken)
		if _, err = tx.ExecContext(ctx, `DELETE FROM signup_codes WHERE request_id IN (SELECT id FROM signup_requests WHERE email=?)`, email); err != nil {
			return err
		}
		var requestID int64
		if err = tx.QueryRowContext(ctx, `INSERT INTO signup_requests(email,token,issued,expires)
			VALUES(?,?,unixepoch(),unixepoch()+3600) RETURNING id`, email, key).Scan(&requestID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO signup_codes(request_id,code_digest) VALUES(?,?)`, requestID, digest(key+":"+code)); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if send {
		link := c.BaseURL + s.basePath + "/#register=" + linkToken
		go func() {
			lang := s.defaultLanguage()
			message := lang.text("请在 Knovia 注册页填写以下验证码，验证码十分钟内有效。\r\n\r\n验证码：") + code +
				lang.text("\r\n\r\n也可以打开以下链接完成注册，链接一小时内有效。\r\n\r\n") +
				link + lang.text("\r\n\r\n如果你没有申请注册，可以忽略此邮件。\r\n")
			if err := sendSMTPMail(context.Background(), c, email, lang.text("验证 Knovia 注册邮箱"), message); err != nil {
				log.Print("signup: SMTP delivery failed")
			}
		}()
	}
	// Keep the public response identical for existing accounts and suppressed sends.
	write(w, http.StatusAccepted, nil)
	return nil
}

func (s *Server) verifySignupCode(ctx context.Context, email, code string) (string, error) {
	email, code = strings.TrimSpace(email), strings.TrimSpace(code)
	if !validMailbox(email) || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return "", errInvalidSignupVerification
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var id int64
	var key, codeDigest string
	err = tx.QueryRowContext(ctx, `SELECT s.id,s.token,c.code_digest FROM signup_codes c JOIN signup_requests s ON s.id=c.request_id
		WHERE s.email=? AND s.token IS NOT NULL AND s.expires>unixepoch() AND s.issued>unixepoch()-600 AND c.attempts<5
		AND (SELECT signup_enabled FROM smtp_settings WHERE singleton=1)`, email).Scan(&id, &key, &codeDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errInvalidSignupVerification
	}
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(codeDigest), []byte(digest(key+":"+code))) == 1 {
		return key, nil
	}
	if _, err = tx.ExecContext(ctx, "UPDATE signup_codes SET attempts=attempts+1 WHERE request_id=?", id); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return "", errInvalidSignupVerification
}

func (s *Server) completeSignup(w http.ResponseWriter, r *http.Request, _ User) error {
	r.Body = maxRequestBody(w, r.Body, 8<<10)
	var in struct {
		credentials
		Token, Code string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := validateAccountDetails(in.credentials); err != nil {
		return err
	}
	ctx := r.Context()
	usingCode := in.Token == ""
	var key string
	if usingCode {
		var err error
		key, err = s.verifySignupCode(ctx, in.Email, in.Code)
		if err != nil {
			return err
		}
	} else {
		if len(in.Token) != 64 || in.Code != "" {
			return errInvalidSignupVerification
		}
		if _, err := hex.DecodeString(in.Token); err != nil {
			return errInvalidSignupVerification
		}
		key = digest(in.Token)
		var found bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM signup_requests WHERE token=? AND expires>unixepoch()
			AND (SELECT signup_enabled FROM smtp_settings WHERE singleton=1))`, key).Scan(&found)
		if err != nil {
			return err
		}
		if !found {
			return errInvalidSignupVerification
		}
	}
	// The code and email link resolve to the same single-use key. Avoid
	// spending another bcrypt slot on a concurrent redemption of that key.
	if _, busy := s.auth.signups.LoadOrStore(key, struct{}{}); busy {
		return errInvalidSignupVerification
	}
	defer s.auth.signups.Delete(key)
	hash, err := s.auth.hash(in.Password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var email string
	var approval bool
	err = tx.QueryRowContext(ctx, `SELECT email,(SELECT signup_approval_required FROM workspace_settings WHERE singleton=1)
		FROM signup_requests WHERE token=? AND expires>unixepoch()
		AND NOT EXISTS(SELECT 1 FROM users u WHERE u.email=signup_requests.email)
		AND NOT EXISTS(SELECT 1 FROM pending_signups p WHERE p.email=signup_requests.email)
		AND NOT EXISTS(SELECT 1 FROM member_invitations i WHERE i.email=signup_requests.email AND i.expires>unixepoch())
		AND (NOT ? OR (`+activeSignupCode+`))
		AND (SELECT signup_enabled FROM smtp_settings WHERE singleton=1)`, key, usingCode).Scan(&email, &approval)
	if errors.Is(err, sql.ErrNoRows) {
		return errInvalidSignupVerification
	}
	if err != nil {
		return err
	}
	if err = checkSignupDomain(tx, email); err != nil {
		return err
	}
	insert := "INSERT INTO users(email,name,password) VALUES(?,?,?)"
	if approval {
		insert = "INSERT INTO pending_signups(email,name,password) VALUES(?,?,?)"
	}
	var id int64
	if err = tx.QueryRowContext(ctx, insert+" RETURNING id", email, strings.TrimSpace(in.Name), hash).Scan(&id); err != nil {
		return err
	}
	if approval {
		err = recordOperation(tx, 0, 0, id, "signup", "signup.request", "request")
	} else {
		err = recordOperation(tx, id, 0, id, "user", "signup.create", "account")
	}
	if err != nil {
		return err
	}
	if !approval {
		if err = recordVerifiedMailbox(tx, id); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE signup_requests SET token=NULL WHERE email=?", email); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if approval {
		write(w, http.StatusAccepted, map[string]bool{"pendingApproval": true})
	} else {
		write(w, http.StatusCreated, nil)
	}
	return nil
}

// withSMTP negotiates the same connection for checks and delivery. A nil
// deliver stops after the SMTP greeting, encryption and optional login.
func withSMTP(ctx context.Context, c smtpConfig, deliver func(*smtp.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	address := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return smtpProblem(err, "无法连接 SMTP 服务器")
	}
	defer raw.Close()
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return smtpProblem(err, "无法连接 SMTP 服务器")
	}
	stop := context.AfterFunc(ctx, func() { raw.SetDeadline(time.Now()) })
	defer stop()
	tlsConfig := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	conn := raw
	if c.Security == "tls" {
		tlsConn := tls.Client(raw, tlsConfig)
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			return smtpProblem(err, "SMTP TLS 连接失败，请检查加密方式和证书")
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return smtpProblem(err, "SMTP 服务器未接受连接")
	}
	if err = client.Hello("localhost"); err != nil {
		return smtpProblem(err, "SMTP 服务器未接受连接")
	}
	if c.Security == "starttls" {
		if err = client.StartTLS(tlsConfig); err != nil {
			return smtpProblem(err, "SMTP STARTTLS 连接失败，请检查加密方式和证书")
		}
	}
	if c.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return smtpProblem(err, "SMTP 身份验证失败，请检查用户名和密码")
		}
	}
	if deliver != nil {
		if err := deliver(client); err != nil {
			return err
		}
	}
	client.Quit()
	return nil
}

func sendSMTPMail(ctx context.Context, c smtpConfig, recipient, subject, message string) error {
	return withSMTP(ctx, c, func(client *smtp.Client) error {
		if err := client.Mail(c.From); err != nil {
			return smtpProblem(err, "SMTP 服务器拒绝发件人地址")
		}
		if err := client.Rcpt(recipient); err != nil {
			return smtpProblem(err, "SMTP 服务器拒绝收件人地址")
		}
		data, err := client.Data()
		if err != nil {
			return smtpProblem(err, "SMTP 服务器未接受邮件")
		}
		subject = mime.BEncoding.Encode("UTF-8", subject)
		if _, err = fmt.Fprintf(data, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", c.From, recipient, subject); err != nil {
			return smtpProblem(err, "SMTP 服务器未接受邮件")
		}
		body := quotedprintable.NewWriter(data)
		if _, err = io.WriteString(body, message); err != nil {
			return smtpProblem(err, "SMTP 服务器未接受邮件")
		}
		if err = body.Close(); err != nil {
			return smtpProblem(err, "SMTP 服务器未接受邮件")
		}
		if err = data.Close(); err != nil {
			return smtpProblem(err, "SMTP 服务器未接受邮件")
		}
		return nil
	})
}

func smtpProblem(err error, message string) problem {
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return problem{504, "SMTP 服务器响应超时，请检查服务器地址、端口和网络连接"}
	}
	// SMTP responses are supplied by the peer and can contain credentials.
	return problem{502, message}
}
