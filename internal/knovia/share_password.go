package knovia

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const visitorCookie = "__Secure-knovia_share"

var (
	errShareLocked = problem{401, "无法验证访问密码，请重试"}
	errShareHTTPS  = problem{403, "请使用 HTTPS 设置或验证访问密码"}
)

type sharePasswordChange struct {
	PasswordAction           string
	Password                 string
	ConfirmPasswordRemoval   bool
	ExpectedAccessGeneration *int64
	nextHash                 []byte // nil keeps the stored value, an empty blob removes protection
}

// SecureCookie is an explicit operator setting for HTTPS deployments behind a
// TLS terminator. Never rely on a client-supplied forwarding header.
func (s *Server) secureShare(r *http.Request) bool {
	return r.TLS != nil || s.secureCookie
}

func (change *sharePasswordChange) prepare(s *Server, r *http.Request, u User) error {
	invalid := problem{400, "请确认访问密码设置"}
	switch change.PasswordAction {
	case "", "keep":
		if change.Password != "" || change.ConfirmPasswordRemoval {
			return invalid
		}
	case "remove":
		if !change.ConfirmPasswordRemoval || change.Password != "" {
			return invalid
		}
		if !s.secureShare(r) {
			return errShareHTTPS
		}
		change.nextHash = []byte{}
	case "set", "change":
		if !s.secureShare(r) {
			return errShareHTTPS
		}
		if change.ConfirmPasswordRemoval || !validPasswordLength(change.Password) || strings.TrimSpace(change.Password) == "" {
			return problem{400, "请输入 10–72 字节的密码"}
		}
		// Do not occupy the single writer during bcrypt. Authorization and all
		// settings are checked again inside the transaction after hashing.
		ok, err := canCreateShare(s.readers, pageID(r), u.ID)
		if err != nil {
			return err
		}
		if !ok {
			return problem{403, "站外分享未开启或你没有分享权限"}
		}
		change.nextHash, err = s.auth.hash(change.Password)
		change.Password = ""
		return err
	default:
		return invalid
	}
	return nil
}

func (change *shareChange) checkPassword(id, generation int64, oldHash []byte) error {
	conflict := problem{409, shareSettingsChanged}
	if change.ExpectedAccessGeneration != nil && (change.ID == nil || *change.ExpectedAccessGeneration != generation) {
		return conflict
	}
	if change.nextHash != nil && id != 0 && (change.ID == nil || change.ExpectedAccessGeneration == nil) {
		return conflict
	}
	switch change.PasswordAction {
	case "change", "remove":
		if len(oldHash) == 0 {
			return conflict
		}
	case "set":
		if len(oldHash) != 0 {
			return conflict
		}
	default:
		// Expired records are replaced by deletion and insertion in the same
		// transaction. Even clients unaware of passwords retain protection.
		if change.ReplaceExpired && len(oldHash) > 0 {
			change.nextHash = oldHash
		}
	}
	return nil
}

// A process-local signing key keeps visitor credentials out of storage,
// backups and member sessions. Restarting or restoring invalidates them all.
// The current link and access generation are read from SQLite on every use.
func (s *Server) visitorSignature(item shareRecord, until int64) string {
	mac := hmac.New(sha256.New, s.visitorKey)
	fmt.Fprintf(mac, "%d:%d:%d:%s", item.ID, item.AccessGeneration, until, item.Token)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type shareVisitor struct {
	server  *Server
	request *http.Request
}

func (v shareVisitor) valid(item shareRecord) bool {
	if !item.PasswordProtected {
		return true
	}
	if !v.server.secureShare(v.request) {
		return false
	}
	c, err := v.request.Cookie(visitorCookie)
	if err != nil {
		return false
	}
	deadline, signature, ok := strings.Cut(c.Value, ".")
	until, err := strconv.ParseInt(deadline, 10, 64)
	return ok && err == nil && until > time.Now().Unix() &&
		hmac.Equal([]byte(signature), []byte(v.server.visitorSignature(item, until)))
}

func (s *Server) unlockShare(w http.ResponseWriter, r *http.Request, _ User) error {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	if !s.secureShare(r) {
		return errShareHTTPS
	}
	source := "share-source:" + s.auth.client(r).String()
	now := time.Now()
	if wait := s.auth.take(source, 3*time.Second, 10, now); wait > 0 {
		return retryAuth(w, wait)
	}
	if wait := s.auth.cooldown(source, now); wait > 0 {
		return retryAuth(w, wait)
	}
	var input struct{ Password string }
	r.Body = maxRequestBody(w, r.Body, 2048)
	if err := read(w, r, &input); err != nil {
		return errShareLocked
	}
	// Resolve the ID before allocating rate-limit state for a link. Fetch only
	// the verification material here, never the tree, page or files.
	token := r.PathValue("token")
	var id, generation int64
	var hash []byte
	err := s.readers.QueryRowContext(r.Context(), `SELECT id,access_generation,password_hash FROM external_shares
  WHERE token=? AND length(password_hash)>0 AND (expires_at=0 OR expires_at>?)`, token, now.Unix()).Scan(&id, &generation, &hash)
	if err != nil {
		return publicError(err)
	}
	link := "share-link:" + strconv.FormatInt(id, 10)
	if wait := s.auth.take(link, time.Second, 20, now); wait > 0 {
		return retryAuth(w, wait)
	}
	if wait := s.auth.cooldown(link, now); wait > 0 {
		return retryAuth(w, wait)
	}
	matched, err := s.auth.matches(hash, input.Password)
	if err != nil {
		return err
	}
	now = time.Now()
	s.auth.record(source, matched, now)
	s.auth.record(link, matched, now)
	if !matched {
		return errShareLocked
	}

	// A password or grant may have changed during verification.
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.token=?", token))
	if err != nil {
		return publicError(err)
	}
	if item.ID != id || item.AccessGeneration != generation || !item.PasswordProtected || !item.active(tx) {
		return errShareLocked
	}
	now = time.Now()
	until := now.Add(8 * time.Hour).Unix()
	if item.ExpiresAt != 0 {
		until = min(until, item.ExpiresAt)
	}
	if until <= now.Unix() {
		return errShareLocked
	}
	value := strconv.FormatInt(until, 10) + "." + s.visitorSignature(item, until)
	for _, prefix := range []string{"/share/", "/api/public/"} {
		http.SetCookie(w, &http.Cookie{Name: visitorCookie, Value: value, Path: s.basePath + prefix + token,
			HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(until - now.Unix()), Expires: time.Unix(until, 0)})
	}
	write(w, http.StatusOK, struct{}{})
	return nil
}
