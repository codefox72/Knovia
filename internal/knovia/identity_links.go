package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type loginMethod struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Binding int64  `json:"binding,omitempty"`
	Subject string `json:"subject,omitempty"`
	Pending string `json:"pending,omitempty"`
}

func (s *Server) loginMethods(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	pending, ok := s.flow(r, "", true)
	if ok && pending.check(tx, r) != nil {
		pending = identityFlow{}
	}
	rows, err := tx.Query(`SELECT p.instance,p.name,p.enabled,coalesce(l.id,0),coalesce(l.subject,'')
 FROM identity_providers p LEFT JOIN identity_links l ON p.id=l.provider AND l.user_id=?
 WHERE p.enabled=1 OR l.id IS NOT NULL ORDER BY p.id`, user.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	list := []loginMethod{}
	for rows.Next() {
		var entry loginMethod
		if err = rows.Scan(&entry.Key, &entry.Name, &entry.Enabled, &entry.Binding, &entry.Subject); err != nil {
			return err
		}
		if pending.user == user.ID && pending.provider.Key == entry.Key && entry.Enabled && entry.Binding == 0 {
			entry.Pending, entry.Subject = pending.state, pending.subject
		}
		list = append(list, entry)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, list)
	return nil
}

func (s *Server) changeLoginMethod(w http.ResponseWriter, r *http.Request, user User) error {
	var in struct {
		Action, Password, Pending string
		Binding                   int64
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	key := r.PathValue("key")
	p := s.providers[key]
	switch in.Action {
	case "link":
		if !identityOrigin(r, p) {
			return sql.ErrNoRows
		}
		tx, err := s.identityPassword(w, r, user, in.Password, false)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var revision, links int64
		if err = tx.QueryRow(`SELECT revision,(SELECT latest FROM identity_revision) FROM identity_providers p WHERE instance=? AND config=? AND enabled=1
 AND NOT EXISTS(SELECT 1 FROM identity_links WHERE provider=p.id AND user_id=?)`, p.Key, p.version, user.ID).Scan(&revision, &links); err != nil {
			return err
		}
		return s.startFlow(w, r, user, identityFlow{provider: p, purpose: "link", revision: revision, links: links})
	case "confirm", "cancel":
		if !identityOrigin(r, p) || in.Pending == "" {
			return identityChanged
		}
		f, ok := s.flow(r, in.Pending, true)
		if !ok || f.user != user.ID {
			return identityChanged
		}
		if in.Action == "confirm" {
			if err := f.confirm(r, s.db); err != nil {
				return err
			}
		}
	case "unlink":
		// A removed provider can still be unlinked locally. Verifying a current
		// password proves the member has a usable fallback, including on disable.
		tx, err := s.identityPassword(w, r, user, in.Password, false)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var name string
		err = tx.QueryRow(`SELECT name FROM identity_providers p JOIN identity_links l ON p.id=l.provider
 WHERE instance=? AND l.user_id=? AND l.id=?`, key, user.ID, in.Binding).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return identityChanged
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM identity_links WHERE id=?", in.Binding); err != nil {
			return err
		}
		if err = recordAuditAction(tx, user.ID, 0, "identity.unlink", "provider"); err != nil {
			return err
		}
		if err = identityNotice(tx, user.ID, "identityUnlinked", key, name); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	default:
		return problem{400, "请求格式无效"}
	}
	write(w, 200, nil)
	return nil
}

func (f identityFlow) confirm(r *http.Request, db *sql.DB) error {
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = f.check(tx, r); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO identity_links(provider,realm,subject,user_id)
 SELECT id,realm,?,? FROM identity_providers WHERE instance=? ON CONFLICT DO NOTHING`, f.subject, f.user, f.provider.Key)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return identityChanged
	}
	if err = recordAuditAction(tx, f.user, 0, "identity.link", "provider"); err != nil {
		return err
	}
	if err = identityNotice(tx, f.user, "identityLinked", f.provider.Key, f.provider.Name); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) providerLogin(w http.ResponseWriter, r *http.Request, user User) error {
	p := s.providers[r.PathValue("key")]
	if !identityOrigin(r, p) || user.ID != 0 {
		return sql.ErrNoRows
	}
	var in struct{ ReturnTo string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.ReturnTo == "" {
		in.ReturnTo = "/"
	}
	target, err := url.Parse(in.ReturnTo)
	if err != nil || len(in.ReturnTo) > 2048 || target.IsAbs() || target.Host != "" || target.Path != "/" || target.RawPath != "" || !strings.HasPrefix(in.ReturnTo, "/") || strings.HasPrefix(in.ReturnTo, "//") {
		return problem{400, "请求格式无效"}
	}
	var revision, links int64
	err = s.readers.QueryRowContext(r.Context(), `SELECT revision,(SELECT latest FROM identity_revision)
 FROM identity_providers WHERE instance=? AND config=? AND enabled=1`, p.Key, p.version).Scan(&revision, &links)
	if err != nil {
		return err
	}
	return s.startFlow(w, r, user, identityFlow{provider: p, purpose: "login", revision: revision, links: links, target: target.String()})
}

// Only an existing, still-current binding can select an account. No claims,
// email address or organization membership take part in authorization.
func (f identityFlow) signIn(tx *sql.Tx, w http.ResponseWriter, basePath string, subject string) error {
	var user, binding int64
	err := tx.QueryRow(`SELECT l.user_id,l.id FROM identity_links l
 JOIN identity_providers p ON p.id=l.provider JOIN users u ON u.id=l.user_id
 WHERE p.instance=? AND l.realm=? AND l.subject=? AND l.revision<=?
 AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=u.id)`, f.provider.Key, f.provider.realm, subject, f.links).Scan(&user, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		// The exchange succeeded. Commit only the health reset, before
		// any session or login audit is written.
		if commitErr := tx.Commit(); commitErr != nil {
			return commitErr
		}
	}
	if err != nil {
		return err
	}
	value, err := token()
	if err != nil {
		return err
	}
	const duration = 8 * time.Hour
	if _, err = tx.Exec("INSERT INTO sessions(token,user_id,expires) VALUES(?,?,?)", digest(value), user, time.Now().Add(duration).Unix()); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO identity_sessions(token,binding) VALUES(?,?)", digest(value), binding); err != nil {
		return err
	}
	if err = recordAuditAction(tx, user, 0, "identity.login", "provider"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: value, Path: basePath + "/", MaxAge: int(duration.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	return nil
}
