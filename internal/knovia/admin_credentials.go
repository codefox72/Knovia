package knovia

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
)

const readablePasswordAlphabet = "ACDEFHJKMNPQRTUVWXYacdefhjkmnpqrtuvwxy3479"

func (s *Server) generateMemberPassword() (string, []byte, error) {
	var password [20]byte
	choices := big.NewInt(int64(len(readablePasswordAlphabet)))
	for i := range password {
		value, err := rand.Int(rand.Reader, choices)
		if err != nil {
			return "", nil, err
		}
		password[i] = readablePasswordAlphabet[value.Int64()]
	}
	hash, err := s.auth.hash(string(password[:]))
	return string(password[:]), hash, err
}

func writeGeneratedPassword(w http.ResponseWriter, status int, password string) {
	w.Header().Set("Cache-Control", "no-store")
	write(w, status, map[string]string{"password": password})
}

func (s *Server) resetMemberPassword(w http.ResponseWriter, r *http.Request, actor, member int64) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	var email string
	if err = tx.QueryRow("SELECT email FROM users WHERE id=? AND id NOT IN (SELECT user_id FROM suspended_users)", member).Scan(&email); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.sendPasswordReset(r, email, actor); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}

func (s *Server) approveInvitation(w http.ResponseWriter, r *http.Request, actor, invitation int64, name string) error {
	if err := validateAccountName(name); err != nil {
		return err
	}
	password, hash, err := s.generateMemberPassword()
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
	user, err := createInvitedAccount(tx, invitation, name, hash)
	if err != nil {
		return err
	}
	if err = recordOperation(tx, actor, 0, invitation, "invitation", "invitation.approve", fmt.Sprintf("user#%d", user)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	writeGeneratedPassword(w, http.StatusCreated, password)
	return nil
}
