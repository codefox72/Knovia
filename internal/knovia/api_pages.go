package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

func (s *Server) apiCreatePage(w http.ResponseWriter, r *http.Request, a *apiRequest) error {
	var in struct {
		Space, Parent int64
		Title, Body   string
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !apiKeyFormat.MatchString(keys[0]) {
		return apiInvalid
	}
	if err := readAPIJSON(w, r, map[string]any{"space": &in.Space, "parent": &in.Parent, "title": &in.Title, "body": &in.Body}); err != nil {
		return err
	}
	if in.Space <= 0 || in.Parent < 0 || !apiValidTitle(in.Title) {
		return apiInvalid
	}
	if !slices.Contains(a.Spaces, in.Space) {
		return sql.ErrNoRows
	}
	html, err := apiText(in.Body)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(in)
	key, hash := digest(keys[0]), digest(string(payload))
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = a.active(tx); err != nil {
		return err
	}
	if err = s.authorizePageCreation(tx, a.user, in.Space, in.Parent); err == invalidPageParent {
		return sql.ErrNoRows
	} else if err != nil {
		return err
	}
	// Serialize lookup, creation and receipt. Retain the receipt even if the
	// original page disappears, so replay can never recreate a purged page.
	var previous string
	var id int64
	err = tx.QueryRow("SELECT payload_digest,page_id FROM api_page_creations WHERE token_id=? AND key_digest=?", a.id, key).Scan(&previous, &id)
	status := http.StatusOK
	switch err {
	case nil:
		if hash != previous {
			return apiConflict
		}
	case sql.ErrNoRows:
		p := Page{Space: in.Space, Parent: in.Parent, Title: in.Title, Body: in.Body, HTML: html}
		if err = s.insertNewPage(tx, a.user, &p); err != nil {
			return err
		}
		id = p.ID
		if _, err = tx.Exec("INSERT INTO api_page_creations(token_id,key_digest,payload_digest,page_id) VALUES(?,?,?,?)", a.id, key, hash, id); err != nil {
			return err
		}
		status = http.StatusCreated
	default:
		return err
	}
	p, err := s.apiWritePage(tx, a, id, false)
	if err != nil {
		return err
	}
	if p.Space != in.Space {
		return sql.ErrNoRows
	}
	a.pageResult(p)
	return a.commitWrite(tx, status, a.data)
}

func (s *Server) apiUpdatePage(w http.ResponseWriter, r *http.Request, a *apiRequest, id int64) error {
	var in struct{ Body, Title *string }
	if err := readAPIJSON(w, r, map[string]any{"title": &in.Title, "body": &in.Body}); err != nil {
		return err
	}
	if in.Body == nil || in.Title != nil && !apiValidTitle(*in.Title) {
		return apiInvalid
	}
	html, err := apiText(*in.Body)
	if err != nil {
		return err
	}
	save := saveInput{Body: *in.Body, HTML: html}
	if in.Title != nil {
		save.Title = *in.Title
	}
	return s.savePageVersion(w, r, a.user, id, save, a)
}
