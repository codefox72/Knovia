package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"golang.org/x/net/html"
)

func (s *Server) memberDirectory(w http.ResponseWriter, r *http.Request, _ User) error {
	rows, err := s.db.Query("SELECT id,name,id IN (SELECT user_id FROM suspended_users) FROM users ORDER BY name,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	type member struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Suspended bool   `json:"suspended,omitempty"`
	}
	all := []member{}
	for rows.Next() {
		var user member
		if err = rows.Scan(&user.ID, &user.Name, &user.Suspended); err != nil {
			return err
		}
		all = append(all, user)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, all)
	return nil
}

func (s *Server) readBlock(w http.ResponseWriter, r *http.Request, u User) error {
	id := pageID(r)
	p, err := s.live(s.db, u, id, false)
	if err != nil {
		return err
	}
	if err := s.loadPage(&p); err != nil {
		return err
	}
	text, ok := syncBlockTexts(p.HTML)[r.PathValue("block")]
	if !ok {
		return sql.ErrNoRows
	}
	write(w, 200, map[string]string{"text": text, "title": p.Title})
	return nil
}

func syncBlockTexts(source string) map[string]string {
	blocks := map[string]string{}
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	for tokenizer.Next() != html.ErrorToken {
		tok := tokenizer.Token()
		if tok.Type != html.StartTagToken || tok.Data != "div" {
			continue
		}
		var kind, source string
		for _, attr := range tok.Attr {
			switch attr.Key {
			case "data-kind":
				kind = attr.Val
			case "data-source":
				source = attr.Val
			}
		}
		if kind != "sync-source" {
			continue
		}
		var block struct{ ID, Text string }
		if json.Unmarshal([]byte(source), &block) == nil && len(block.ID) == 36 {
			blocks[block.ID] = block.Text
		}
	}
	return blocks
}

func saveMentions(tx *sql.Tx, p Page, actor int64, source string) ([]int64, error) {
	var recipients []int64
	previous := map[int64]bool{}
	rows, err := tx.Query("SELECT user_id FROM mentions WHERE page_id=?", p.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		previous[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM mentions WHERE page_id=?", p.ID); err != nil {
		return nil, err
	}
	found := map[int64]bool{}
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	for tokenizer.Next() != html.ErrorToken {
		tok := tokenizer.Token()
		if tok.Type != html.StartTagToken || tok.Data != "span" {
			continue
		}
		for _, attribute := range tok.Attr {
			if attribute.Key != "data-mention" {
				continue
			}
			id := parseID(attribute.Val)
			if id == 0 || found[id] {
				continue
			}
			found[id] = true
			var target User
			err = tx.QueryRow("SELECT id,admin FROM users WHERE id=?", id).Scan(&target.ID, &target.Admin)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return nil, err
			}
			if _, err = tx.Exec("INSERT INTO mentions VALUES(?,?)", p.ID, id); err != nil {
				return nil, err
			}
			if allowed, _ := pageRights(tx, target, p.ID, p.Space); id != actor && !previous[id] && allowed {
				if _, err = tx.Exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(?,?,?)", id, p.ID, actor); err != nil {
					return nil, err
				}
				recipients = append(recipients, id)
			}
		}
	}
	return recipients, nil
}

func (s *Server) favorites(w http.ResponseWriter, r *http.Request, u User) error {
	space := parseID(r.URL.Query().Get("space"))
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	pages, err := s.list(tx, "SELECT "+listFields+` FROM pages WHERE deleted=0
		AND id NOT IN (SELECT page_id FROM page_archives) AND (?=0 OR space_id=?) AND id IN (SELECT page_id FROM page_favorites WHERE user_id=?)
		ORDER BY updated DESC,id DESC`, space, space, u.ID)
	if err != nil {
		return err
	}
	visible := []Page{}
	for _, page := range pages {
		if allowed, _ := pageRights(tx, u, page.ID, page.Space); allowed {
			projectPageParent(tx, u, &page)
			visible = append(visible, page)
		}
	}
	write(w, 200, visible)
	return nil
}

func (s *Server) favorite(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if r.Method == http.MethodDelete {
		_, err = tx.Exec("DELETE FROM page_favorites WHERE user_id=? AND page_id=?", u.ID, p.ID)
	} else {
		_, err = tx.Exec("INSERT OR IGNORE INTO page_favorites(user_id,page_id) VALUES(?,?)", u.ID, p.ID)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, nil)
	return nil
}
