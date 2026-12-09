package wiki

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"golang.org/x/net/html"
)

func (s *Server) memberDirectory(w http.ResponseWriter, r *http.Request, _ User) error {
	rows, err := s.db.Query("SELECT id,name FROM users ORDER BY name,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	type member struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	all := []member{}
	for rows.Next() {
		var user member
		if err = rows.Scan(&user.ID, &user.Name); err != nil {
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
		if shared, _ := visible(s.db, id); !shared {
			return sql.ErrNoRows
		}
		p, err = scanPage(s.db.QueryRow("SELECT "+pageFields+" FROM pages WHERE id=?", id))
		if err != nil {
			return err
		}
	}
	if err := s.loadPage(&p); err != nil {
		return err
	}
	key := r.PathValue("block")
	if len(key) != 36 {
		return sql.ErrNoRows
	}
	tokenizer := html.NewTokenizer(strings.NewReader(p.HTML))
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
		if json.Unmarshal([]byte(source), &block) == nil && block.ID == key {
			write(w, 200, map[string]string{"text": block.Text, "title": p.Title})
			return nil
		}
	}
	return sql.ErrNoRows
}

func saveMentions(tx *sql.Tx, p Page, actor int64, source string) error {
	previous := map[int64]bool{}
	rows, err := tx.Query("SELECT user_id FROM mentions WHERE page_id=?", p.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		previous[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM mentions WHERE page_id=?", p.ID); err != nil {
		return err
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
				return err
			}
			if _, err = tx.Exec("INSERT INTO mentions VALUES(?,?)", p.ID, id); err != nil {
				return err
			}
			if allowed, _ := pageRights(tx, target, p.ID, p.Space); id != actor && !previous[id] && allowed {
				if _, err = tx.Exec("INSERT INTO notifications(user_id,page_id,actor_id) VALUES(?,?,?)", id, p.ID, actor); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request, u User) error {
	if r.Method == "POST" {
		if _, err := s.db.Exec("UPDATE notifications SET seen=1 WHERE user_id=?", u.ID); err != nil {
			return err
		}
	}
	rows, err := s.db.Query(`SELECT n.id,p.id,p.space_id,p.title,a.name,n.seen,n.created
 FROM notifications n JOIN pages p ON p.id=n.page_id JOIN users a ON a.id=n.actor_id
 WHERE n.user_id=? AND p.deleted=0 ORDER BY n.id DESC LIMIT 100`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type alert struct {
		ID, Page, Space, Created int64
		Title, Actor             string
		Seen                     bool
	}
	alerts := []alert{}
	for rows.Next() {
		var n alert
		if err = rows.Scan(&n.ID, &n.Page, &n.Space, &n.Title, &n.Actor, &n.Seen, &n.Created); err != nil {
			return err
		}
		alerts = append(alerts, n)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	visible := []alert{}
	for _, n := range alerts {
		if allowed, _ := pageRights(s.db, u, n.Page, n.Space); allowed {
			visible = append(visible, n)
		}
	}
	write(w, 200, visible)
	return nil
}

func (s *Server) favorites(w http.ResponseWriter, r *http.Request, u User) error {
	space := parseID(r.URL.Query().Get("space"))
	pages, err := s.list(s.db, "SELECT "+listFields+` FROM pages WHERE deleted=0
		AND (?=0 OR space_id=?) AND id IN (SELECT page_id FROM page_favorites WHERE user_id=?)
		ORDER BY updated DESC,id DESC`, space, space, u.ID)
	if err != nil {
		return err
	}
	visible := []Page{}
	for _, page := range pages {
		if allowed, _ := pageRights(s.db, u, page.ID, page.Space); allowed {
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
