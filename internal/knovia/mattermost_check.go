package knovia

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
)

var dmHandle = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,21}$`)
var dmCodeError = problem{400, "验证码无效或已过期，请重新检查"}

func normalizeDM(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.Trim(raw, " "), "@"))
}
func mattermostUsername(name string) bool {
	switch name {
	case "all", "channel", "here", "everyone", "team", "group", "groups", "system", "mattermost":
		return false
	}
	return dmHandle.MatchString(name)
}
func mmUsernameAllowed(tx *sql.Tx, name string) bool {
	var group bool
	return mattermostUsername(name) && tx.QueryRow("SELECT EXISTS(SELECT 1 FROM groups WHERE lower(trim(name,' @'))=?)", name).Scan(&group) == nil && !group
}

func (s *Server) checkMattermost(w http.ResponseWriter, r *http.Request, tx *sql.Tx, u User, admin bool, in mmSettings) error {
	if in.Action == "verify" {
		return s.verifyMattermost(w, r, tx, u, admin, in)
	}
	hook := s.directHook(in.Key)
	// The worker takes the alias lock before opening its transaction. Never
	// wait for the lock here while holding the workspace writer.
	if !hook.delivery.TryLock() {
		return problem{429, "请求过于频繁，请稍后重试"}
	}
	defer hook.delivery.Unlock()
	var limited bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM mattermost_cooldowns WHERE key=? AND until>unixepoch())", in.Key).Scan(&limited); err != nil {
		return err
	}
	if limited {
		return problem{429, "请求过于频繁，请稍后重试"}
	}
	username := normalizeDM(in.Username)
	if !mmUsernameAllowed(tx, username) {
		return problem{400, "请输入个人 Mattermost 用户名"}
	}
	if _, err := tx.Exec("DELETE FROM mattermost_throttle WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	for _, id := range []string{fmt.Sprintf("user:%d:%t", u.ID, admin), fmt.Sprintf("name:%s:%s:%t", in.Key, username, admin)} {
		res, err := tx.Exec("INSERT OR IGNORE INTO mattermost_throttle VALUES(?,unixepoch()+60)", digest(id))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return problem{429, "请求过于频繁，请稍后重试"}
		}
	}
	var version string
	if !admin {
		// Changing the destination cancels old work before attempting the test.
		if _, err := tx.Exec("DELETE FROM mattermost_bindings WHERE user_id=? AND (key<>? OR username<>?)", u.ID, in.Key, username); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT coalesce((SELECT version FROM mattermost_bindings WHERE user_id=? AND key=? AND username=?),'')", u.ID, in.Key, username).Scan(&version); err != nil {
			return err
		}
	} else if _, err := tx.Exec("UPDATE mattermost_connections SET tested=0 WHERE key=? AND enabled=0", in.Key); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM mattermost_checks WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	nonce := rand.Text()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO mattermost_checks(user_id,admin,key,revision,username,session,challenge,expires)
 VALUES(?,?,?,?,?,?,?,unixepoch()+300)`, u.ID, admin, in.Key, in.Revision, username, identitySession(r), nonce); err != nil {
		return err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n)
	// Commit the test dispatch decision before sending the DM, along with
	// the challenge. No handle, connection key or code enters the log.
	field := "account"
	if admin {
		field = "connection"
	}
	audit := hook.audit(in.Key, u.ID, 0, "mattermost.test", field)
	if err = audit.record(tx, "attempted"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// No writer transaction during network I/O. A failed or superseded check
	// never creates a usable proof, even if its message reached the server.
	result := hook.sendDM(r.Context(), username, fmt.Sprintf(u.lang.text("Knovia 私信验证码为 %s，5 分钟内有效。请勿转发。"), code))
	auditErr := audit.outcome(s.db, result)
	if result.status != "sent" {
		// A delayed refusal only applies to the tested binding or connection.
		failure, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer failure.Rollback()
		if err = limitMattermost(failure, in.Key, result); err != nil {
			return err
		}
		switch {
		case admin && result.status == "connection":
			err = rejectMattermostConnection(failure, in.Key, hook.name, in.Revision)
		case !admin && version != "" && (result.status == "recipient" || result.status == "connection"):
			err = rejectMattermostRecipient(failure, version)
		}
		if err != nil {
			return err
		}
		if err = failure.Commit(); err != nil {
			return err
		}
		if auditErr != nil {
			return auditErr
		}
		return problem{502, "测试私信发送失败，请检查用户名和连接设置"}
	}
	if auditErr != nil {
		return auditErr
	}
	proof := digest(string(s.visitorKey) + nonce + code)
	res, err := s.db.ExecContext(r.Context(), "UPDATE mattermost_checks SET proof=? WHERE challenge=? AND expires>unixepoch()", proof, nonce)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return changedMattermost
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) verifyMattermost(w http.ResponseWriter, r *http.Request, tx *sql.Tx, u User, admin bool, in mmSettings) error {
	var username, nonce, proof string
	err := tx.QueryRow(`UPDATE mattermost_checks SET tries=tries+1 WHERE user_id=? AND admin=? AND key=? AND revision=?
 AND session=? AND expires>unixepoch() AND tries<5 AND proof<>'' RETURNING username,challenge,proof`,
		u.ID, admin, in.Key, in.Revision, identitySession(r)).Scan(&username, &nonce, &proof)
	if errors.Is(err, sql.ErrNoRows) {
		return dmCodeError
	}
	if err != nil {
		return err
	}
	if !mmUsernameAllowed(tx, username) || (in.Username != "" && normalizeDM(in.Username) != username) || subtle.ConstantTimeCompare([]byte(proof), []byte(digest(string(s.visitorKey)+nonce+in.Code))) != 1 {
		if err = tx.Commit(); err != nil {
			return err
		}
		return dmCodeError
	}
	if _, err = tx.Exec("DELETE FROM mattermost_checks WHERE user_id=? AND admin=?", u.ID, admin); err != nil {
		return err
	}
	field := "account"
	if admin {
		field = "connection"
		if _, err = tx.Exec("UPDATE mattermost_connections SET tested=1,result='tested',updated=unixepoch() WHERE key=?", in.Key); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM activity_alerts WHERE kind='mattermostFailure' AND detail=?", in.Key); err != nil {
			return err
		}
	} else {
		// Re-verifying an expired binding starts fresh and discards its old queue.
		if _, err = tx.Exec("DELETE FROM mattermost_bindings WHERE user_id=? AND verified_until<=unixepoch()", u.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO mattermost_bindings(user_id,key,username,verified_until,version) VALUES(?,?,?,unixepoch()+7776000,?)
 ON CONFLICT(user_id) DO UPDATE SET verified_until=excluded.verified_until,result='',updated=unixepoch()
 WHERE username=excluded.username AND key=excluded.key`, u.ID, in.Key, username, rand.Text()); err != nil {
			return err
		}
	}
	if err = s.directHook(in.Key).audit(in.Key, u.ID, 0, "mattermost.verify", field).record(tx, "success"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}
