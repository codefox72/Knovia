package knovia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

type receivedSMTPMail struct {
	from, to, data string
}

func localSMTPRelay(t *testing.T, rejectRecipient string) (int, <-chan receivedSMTPMail) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	messages := make(chan receivedSMTPMail, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(4 * time.Second))
				protocol := textproto.NewConn(conn)
				protocol.PrintfLine("220 local.test ESMTP")
				var message receivedSMTPMail
				for {
					line, err := protocol.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO "):
						protocol.PrintfLine("250 local.test")
					case strings.HasPrefix(line, "MAIL FROM:"):
						message.from = strings.TrimPrefix(line, "MAIL FROM:")
						protocol.PrintfLine("250 OK")
					case strings.HasPrefix(line, "RCPT TO:"):
						message.to = strings.TrimPrefix(line, "RCPT TO:")
						if message.to == "<"+rejectRecipient+">" {
							protocol.PrintfLine("550 simulated private server detail")
						} else {
							protocol.PrintfLine("250 OK")
						}
					case line == "DATA":
						protocol.PrintfLine("354 Finish with a dot")
						body, err := io.ReadAll(protocol.DotReader())
						if err != nil {
							return
						}
						message.data = string(body)
						messages <- message
						protocol.PrintfLine("250 Queued")
					case line == "QUIT":
						protocol.PrintfLine("221 Bye")
						return
					default:
						protocol.PrintfLine("500 Unexpected command")
					}
				}
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, messages
}

func TestSMTPSettingsAreAdminOnlyAndWriteOnly(t *testing.T) {
	f := setupFixture(t)
	f.request(f.member, "GET", "/api/admin/smtp", 401, nil, nil)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.member, "GET", "/api/admin/smtp", 403, nil, nil)
	f.request(f.member, "PUT", "/api/admin/smtp", 403, map[string]string{}, nil)

	const secret = "private SMTP credential"
	settings := map[string]any{
		"host": "smtp.example.test", "port": 587, "security": "starttls",
		"username": "mailer", "password": secret, "from": "mailer@example.test",
		"baseURL": "https://docs.example.test", "signupEnabled": true,
	}
	var result map[string]any
	for _, method := range []string{"PUT", "GET", "PUT"} {
		var body any
		if method == "PUT" {
			body = settings
		}
		result = nil
		data := f.request(f.admin, method, "/api/admin/smtp", 200, body, &result)
		if _, present := result["password"]; present || bytes.Contains(data, []byte(secret)) {
			t.Fatal("SMTP response exposes a password")
		}
		if result["passwordSet"] != true || result["signupEnabled"] != true {
			t.Fatalf("SMTP settings do not preserve enabled credentials: %+v", result)
		}
		delete(settings, "password")
	}

	settings["security"] = "none"
	f.request(f.admin, "PUT", "/api/admin/smtp", 400, settings, nil)
	settings["security"] = "starttls"
	settings["baseURL"] = "https://docs.example.test/unexpected"
	f.request(f.admin, "PUT", "/api/admin/smtp", 400, settings, nil)
}

func TestSMTPConnectionChecksDraftWithoutDelivery(t *testing.T) {
	f := setupFixture(t)
	const endpoint = "/api/admin/smtp/check"
	f.request(f.member, "POST", endpoint, 401, nil, nil)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.member, "POST", endpoint, 403, map[string]string{}, nil)

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan string, 2)
	go func() {
		for _, greeting := range []string{"250 hello", "550 private relay details"} {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			p := textproto.NewConn(conn)
			p.PrintfLine("220 ready")
			var verbs []string
			for {
				line, err := p.ReadLine()
				if err != nil {
					break
				}
				verb, _, _ := strings.Cut(line, " ")
				verbs = append(verbs, verb)
				if verb == "QUIT" {
					p.PrintfLine("221 goodbye")
					break
				}
				p.PrintfLine("%s", greeting)
			}
			p.Close()
			commands <- strings.Join(verbs, " ")
		}
	}()
	before := f.request(f.admin, "GET", "/api/admin/smtp", 200, nil, nil)
	body := map[string]any{"port": listener.Addr().(*net.TCPAddr).Port, "security": "none"}
	f.request(f.admin, "POST", endpoint, 400, body, nil)
	body["host"] = "127.0.0.1"
	f.request(f.admin, "POST", endpoint, 400, body, nil)
	body["from"] = "mailer@example.test"
	f.request(f.admin, "POST", endpoint, 200, body, nil)
	if got := <-commands; got != "EHLO QUIT" {
		t.Fatalf("unexpected commands %q", got)
	}
	data := f.request(f.admin, "POST", endpoint, 502, body, nil)
	if got := <-commands; got != "EHLO HELO" || bytes.Contains(data, []byte("private relay details")) {
		t.Fatalf("unexpected handshake or unredacted response: %q", got)
	}
	after := f.request(f.admin, "GET", "/api/admin/smtp", 200, nil, nil)
	if !bytes.Equal(before, after) {
		t.Fatal("checking draft changed SMTP settings")
	}
	f.assertOperationRows("audit_events WHERE action='smtp.connect' AND result='success'", 1)
	operationEvent(f, 0, 1, 1, "workspace", "smtp.connect", "failed")
}

func TestSMTPConnectionDoesNotForwardSavedPasswordToChangedDestination(t *testing.T) {
	f := setupFixture(t)
	port, _ := localSMTPRelay(t, "")
	config := map[string]any{"host": "127.0.0.1", "port": port, "security": "starttls", "from": "user@example.test", "username": "user", "password": "private test password"}
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, config, nil)
	delete(config, "password")
	const endpoint = "/api/admin/smtp/check"
	// A cleartext-only relay must fail before the client sends a password.
	data := f.request(f.admin, "POST", endpoint, 502, config, nil)
	if !bytes.Contains(data, []byte("STARTTLS")) || bytes.Contains(data, []byte("private test password")) {
		t.Fatal("unexpected SMTP security failure response")
	}
	for key, value := range map[string]any{"host": "localhost", "port": 465, "security": "tls", "username": "another"} {
		old := config[key]
		config[key] = value
		f.request(f.admin, "POST", endpoint, 400, config, nil)
		f.request(f.admin, "PUT", "/api/admin/smtp", 400, config, nil)
		config[key] = old
	}
}

func TestAdminCanSendATestEmailUsingSavedSMTP(t *testing.T) {
	f := setupFixture(t)
	const endpoint = "/api/admin/smtp/test"
	f.request(f.member, "POST", endpoint, 401, map[string]string{}, nil)
	f.addTestMember("member@example.test", "Member", "member secret")
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": "member@example.test", "password": "member secret"}, nil)
	f.request(f.member, "POST", endpoint, 403, map[string]string{}, nil)
	f.request(f.admin, "POST", endpoint, 400, map[string]string{}, nil)

	const rejected = "rejected@example.test"
	port, messages := localSMTPRelay(t, rejected)
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test",
	}, nil)
	f.request(f.admin, "POST", endpoint, 400, map[string]string{"email": "bad\r\nBcc: second@example.test"}, nil)
	f.request(f.admin, "POST", endpoint, 200, map[string]string{}, nil)
	assertTestMailRecipient(t, messages, "admin@example.test")
	f.request(f.admin, "POST", endpoint, 200, map[string]any{"email": "test@example.test", "host": "other.example.test"}, nil)
	assertTestMailRecipient(t, messages, "test@example.test")

	var result map[string]string
	f.request(f.admin, "POST", endpoint, 502, map[string]string{"email": rejected}, &result)
	f.assertOperationRows("audit_events WHERE action='smtp.test' AND result='success'", 2)
	operationEvent(f, 0, 1, 1, "workspace", "smtp.test", "failed")
	checkAuditRedaction(f, "@example.test", "127.0.0.1")
	if result["error"] != "SMTP 服务器拒绝收件人地址" {
		t.Fatalf("unexpected SMTP failure feedback: %q", result["error"])
	}
}

func TestSMTPTestReportsATimeoutWaitingForTheRelay(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	config := smtpConfig{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "none", From: "mailer@example.test"}
	err = sendSMTPMail(ctx, config, "recipient@example.test", "Test", "Body")
	var failure problem
	if !errors.As(err, &failure) || failure.code != 504 {
		t.Fatalf("wanted an SMTP timeout, got %v", err)
	}
}

func assertTestMailRecipient(t *testing.T, messages <-chan receivedSMTPMail, recipient string) {
	t.Helper()
	select {
	case message := <-messages:
		if message.to != fmt.Sprintf("<%s>", recipient) || message.from != "<mailer@example.test>" {
			t.Fatalf("unexpected SMTP envelope from %q to %q", message.from, message.to)
		}
		email, err := mail.ReadMessage(strings.NewReader(message.data))
		if err != nil {
			t.Fatal(err)
		}
		subject, err := (&mime.WordDecoder{}).DecodeHeader(email.Header.Get("Subject"))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(email.Body))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(subject, "测试邮件") || strings.Contains(string(body), "#register=") {
			t.Fatal("SMTP test sent unexpected message content")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("test email did not reach the local SMTP relay")
	}
}

func TestSignupRequiresAnUnexpiredSingleUseEmailLink(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupApprovalRequired": false}, nil)
	const email = "visitor@example.test"
	request := map[string]string{"email": email}
	f.request(f.member, "POST", "/api/signup", 403, request, nil)
	port, messages := localSMTPRelay(t, "")
	settings := map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test",
		"baseURL": "https://docs.example.test", "signupEnabled": true,
	}
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, settings, nil)
	var session map[string]any
	f.request(f.member, "GET", "/api/session", 200, nil, &session)
	if session["signupEnabled"] != true {
		t.Fatalf("public session did not expose signup availability: %+v", session)
	}

	f.request(f.member, "POST", "/api/signup", 400, map[string]string{"email": "Visitor <visitor@example.test>"}, nil)
	f.request(f.member, "POST", "/api/signup", 202, request, nil)
	code := signupMailToken(t, messages, email)
	var stored string
	if err := f.app.db.QueryRow("SELECT token FROM signup_requests WHERE email=?", email).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == code {
		t.Fatal("verification token was stored in cleartext")
	}
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": "VISITOR@example.test"}, nil)
	select {
	case <-messages:
		t.Fatal("repeat signup sent another message during the cooldown")
	case <-time.After(100 * time.Millisecond):
	}

	f.request(f.member, "POST", "/api/login", 401, map[string]string{"email": email, "password": "visitor secret"}, nil)
	f.request(f.member, "POST", "/api/signup/verify", 400, map[string]string{"token": code, "name": "Visitor", "password": "short"}, nil)
	complete := map[string]any{"token": code, "password": "visitor secret", "email": "different@example.test", "admin": true}
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	complete["name"] = "Registered Visitor"
	f.request(f.member, "POST", "/api/signup/verify", 201, complete, nil)
	operationEvent(f, 0, 2, 2, "user", "signup.create", "success")
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	f.request(f.member, "POST", "/api/login", 200, map[string]string{"email": email, "password": "visitor secret"}, nil)
	var login struct {
		User User
	}
	f.request(f.member, "GET", "/api/session", 200, nil, &login)
	if login.User.ID == 0 || login.User.Admin || login.User.Email != email {
		t.Fatalf("signup created an unexpected account: %+v", login.User)
	}

	const otherEmail = "another@example.test"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": otherEmail}, nil)
	code = signupMailToken(t, messages, otherEmail)
	if _, err := f.app.db.Exec("UPDATE signup_requests SET expires=unixepoch()-1 WHERE email=?", otherEmail); err != nil {
		t.Fatal(err)
	}
	complete["token"] = code
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)

	const thirdEmail = "third@example.test"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": thirdEmail}, nil)
	complete["token"] = signupMailToken(t, messages, thirdEmail)
	settings["signupEnabled"] = false
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, settings, nil)
	settings["signupEnabled"] = true
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, settings, nil)
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
}

func TestSignupCodeStopsAfterFailedAttemptsAndLeavesEmailLinkUsable(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupApprovalRequired": false}, nil)
	port, messages := localSMTPRelay(t, "")
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test",
		"baseURL": "https://docs.example.test", "signupEnabled": true,
	}, nil)
	const email = "numeric@example.test"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	link, code := signupMailCredentials(t, messages, email)
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Fatalf("mail contained an invalid numeric code %q", code)
	}
	wrongCode := "0" + code[1:]
	if wrongCode == code {
		wrongCode = "1" + code[1:]
	}
	complete := map[string]string{"email": email, "code": wrongCode, "name": "Visitor", "password": "visitor secret"}
	anonymous := map[string]string{"email": "unknown@example.test", "code": wrongCode, "name": "Visitor", "password": "visitor secret"}
	unknownResponse := f.request(f.member, "POST", "/api/signup/verify", 400, anonymous, nil)
	for i := 0; i < 5; i++ {
		response := f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
		if string(response) != string(unknownResponse) {
			t.Fatal("signup code response distinguished an unknown email from an incorrect code")
		}
	}
	complete["code"] = code
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	delete(complete, "code")
	complete["token"] = link
	f.request(f.member, "POST", "/api/signup/verify", 201, complete, nil)
}

func TestSignupCodeRequiresNameExpiresAndConsumesEmailLink(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupApprovalRequired": false}, nil)
	port, messages := localSMTPRelay(t, "")
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "127.0.0.1", "port": port, "security": "none", "from": "mailer@example.test",
		"baseURL": "https://docs.example.test", "signupEnabled": true,
	}, nil)
	const email = "numeric@example.test"
	f.request(f.member, "POST", "/api/signup", 202, map[string]string{"email": email}, nil)
	link, code := signupMailCredentials(t, messages, email)
	complete := map[string]string{"email": email, "code": code, "password": "visitor secret"}
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	complete["name"] = "Registered Visitor"
	if _, err := f.app.db.Exec("UPDATE signup_requests SET issued=unixepoch()-601 WHERE email=?", email); err != nil {
		t.Fatal(err)
	}
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	if _, err := f.app.db.Exec("UPDATE signup_requests SET issued=unixepoch() WHERE email=?", email); err != nil {
		t.Fatal(err)
	}
	complete["email"] = "NUMERIC@example.test"
	encoded, err := json.Marshal(complete)
	if err != nil {
		t.Fatal(err)
	}
	statuses := make(chan int, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			request := httptest.NewRequest("POST", "/api/signup/verify", bytes.NewReader(encoded))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			f.app.ServeHTTP(response, request)
			statuses <- response.Code
		}()
	}
	close(start)
	results := map[int]int{}
	for range 2 {
		results[<-statuses]++
	}
	if results[http.StatusCreated] != 1 || results[http.StatusBadRequest] != 1 {
		t.Fatalf("concurrent code verifications returned unexpected statuses: %v", results)
	}
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	delete(complete, "code")
	complete["token"] = link
	f.request(f.member, "POST", "/api/signup/verify", 400, complete, nil)
	f.request(f.member, "POST", "/api/login", 200, complete, nil)
	var session struct{ User User }
	f.request(f.member, "GET", "/api/session", 200, nil, &session)
	if session.User.Name != "Registered Visitor" {
		t.Fatalf("completed signup did not store the user's name: %q", session.User.Name)
	}
}

func signupMailToken(t *testing.T, messages <-chan receivedSMTPMail, email string) string {
	t.Helper()
	token, _ := signupMailCredentials(t, messages, email)
	return token
}

func signupMailCredentials(t *testing.T, messages <-chan receivedSMTPMail, email string) (string, string) {
	t.Helper()
	select {
	case message := <-messages:
		if message.from != "<mailer@example.test>" || message.to != fmt.Sprintf("<%s>", email) {
			t.Fatalf("unexpected SMTP envelope from %q to %q", message.from, message.to)
		}
		email, err := mail.ReadMessage(strings.NewReader(message.data))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(email.Body))
		if err != nil {
			t.Fatal(err)
		}
		_, suffix, ok := strings.Cut(string(body), "https://docs.example.test/#register=")
		if !ok {
			t.Fatal("email is missing the expected verification link")
		}
		code, _, _ := strings.Cut(suffix, "\n")
		if len(code) != 64 {
			t.Fatalf("unexpected verification token length: %d", len(code))
		}
		_, codeLine, _ := strings.Cut(string(body), "验证码：")
		numeric, _, _ := strings.Cut(codeLine, "\n")
		return code, strings.TrimSpace(numeric)
	case <-time.After(3 * time.Second):
		t.Fatal("no verification email arrived at the local SMTP relay")
		return "", ""
	}
}

func TestSignupPolicyIsIndependentOfSMTPUpdates(t *testing.T) {
	f := setupFixture(t)
	enabled := map[string]bool{"signupEnabled": true}
	f.request(f.admin, "PUT", "/api/admin/signup", 400, enabled, nil)
	f.addAccountTestMember()
	f.request(f.member, "POST", "/api/login", 200, map[string]string{
		"email": "member@example.test", "password": "member secret",
	}, nil)
	f.request(f.member, "PUT", "/api/admin/signup", 403, enabled, nil)
	f.configureAccountMail()
	f.request(f.admin, "PUT", "/api/admin/signup", 200, enabled, nil)
	var result smtpSettingsView
	f.request(f.admin, "PUT", "/api/admin/smtp", 200, map[string]any{
		"host": "smtp.example.test", "port": 587, "security": "starttls",
		"from": "mailer@example.test", "baseURL": "https://docs.example.test",
	}, &result)
	if !result.SignupEnabled {
		t.Fatal("saving SMTP settings disabled signup")
	}
	f.request(f.admin, "PUT", "/api/admin/signup", 200, map[string]bool{"signupEnabled": false}, nil)
	f.request(f.admin, "GET", "/api/admin/smtp", 200, nil, &result)
	if result.SignupEnabled || result.Host != "smtp.example.test" {
		t.Fatalf("changing signup policy altered SMTP settings: %+v", result)
	}
}
