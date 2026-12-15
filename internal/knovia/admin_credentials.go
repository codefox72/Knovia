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
	var email string
	if err = tx.QueryRow(`UPDATE users SET password=? WHERE id=?
		AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id) RETURNING email`, hash, member).Scan(&email); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", member); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM account_links WHERE user_id=?", member); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	go s.accountNotice(email, "Knovia 密码已由管理员重置", "工作区管理员已重置你的账号密码。请联系工作区管理员获取新密码。")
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
