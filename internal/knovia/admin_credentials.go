package knovia

import (
	"crypto/rand"
	"math/big"
	"net/http"
)

const readablePasswordAlphabet = "ACDEFHJKMNPQRTUVWXYacdefhjkmnpqrtuvwxy3479"

func generateMemberPassword() (string, []byte, error) {
	var password [20]byte
	choices := big.NewInt(int64(len(readablePasswordAlphabet)))
	for i := range password {
		value, err := rand.Int(rand.Reader, choices)
		if err != nil {
			return "", nil, err
		}
		password[i] = readablePasswordAlphabet[value.Int64()]
	}
	hash, err := hashAccountPassword(string(password[:]))
	return string(password[:]), hash, err
}

func writeGeneratedPassword(w http.ResponseWriter, status int, password string) {
	w.Header().Set("Cache-Control", "no-store")
	write(w, status, map[string]string{"password": password})
}

func (s *Server) resetMemberPassword(w http.ResponseWriter, r *http.Request, actor, member int64) error {
	password, hash, err := generateMemberPassword()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var id int64
	if err = tx.QueryRow(`UPDATE users SET password=? WHERE id=?
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id) RETURNING id`, hash, member).Scan(&id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM account_links WHERE user_id=?", id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	writeGeneratedPassword(w, http.StatusOK, password)
	return nil
}

func (s *Server) approveInvitation(w http.ResponseWriter, r *http.Request, actor, invitation int64, name string) error {
	if err := validateAccountName(name); err != nil {
		return err
	}
	password, hash, err := generateMemberPassword()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	if err = createInvitedAccount(tx, invitation, name, hash); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	writeGeneratedPassword(w, http.StatusCreated, password)
	return nil
}
