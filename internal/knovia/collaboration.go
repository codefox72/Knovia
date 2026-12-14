package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

type revisionNotice struct {
	Revision      int64    `json:"revision"`
	Epoch         int64    `json:"epoch"`
	Writable      bool     `json:"writable"`
	ReviewEnabled *bool    `json:"reviewEnabled,omitempty"`
	Delta         string   `json:"delta,omitempty"`
	StateHash     string   `json:"stateHash,omitempty"`
	Title         string   `json:"title,omitempty"`
	Cursors       []cursor `json:"cursors"`
}

type collaborationHub struct {
	mu    sync.Mutex
	pages map[int64]map[chan revisionNotice]struct{}
}

func (h *collaborationHub) subscribe(page int64) (<-chan revisionNotice, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pages == nil {
		h.pages = make(map[int64]map[chan revisionNotice]struct{})
	}
	if h.pages[page] == nil {
		h.pages[page] = make(map[chan revisionNotice]struct{})
	}
	updates := make(chan revisionNotice, 1)
	h.pages[page][updates] = struct{}{}
	return updates, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.pages[page], updates)
		if len(h.pages[page]) == 0 {
			delete(h.pages, page)
		}
	}
}

func (h *collaborationHub) publish(page int64, notice revisionNotice) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for updates := range h.pages[page] {
		select {
		case updates <- notice:
		default:
			if notice.Revision != 0 {
				// Preserve a save notice when cursor updates arrive at the same time.
				select {
				case <-updates:
				default:
				}
				updates <- notice
			}
		}
	}
}

type cursor struct {
	ID           int64
	Name, Anchor string
}

type cursorInput struct {
	Anchor string
	Epoch  int64
}

type collaborationRoom struct {
	page, id int64
	draft    bool
	hub      *collaborationHub
}

func (s *Server) room(r *http.Request) collaborationRoom {
	page := pageID(r)
	if draft := r.PathValue("draft"); draft != "" {
		return collaborationRoom{page: page, id: parseID(draft), draft: true, hub: &s.draftCollab}
	}
	return collaborationRoom{page: page, id: page, hub: &s.collab}
}

func (room collaborationRoom) current(q reader, u User) (revisionNotice, error) {
	var n revisionNotice
	if room.draft {
		if _, err := currentDraftParticipant(q, room.page, u.ID); err != nil {
			return n, err
		}
		err := q.QueryRow(`SELECT revision,epoch,state='draft' FROM page_review_drafts
			WHERE id=? AND page_id=? AND state<>'published' AND abandoned_at IS NULL
			AND page_id IN (SELECT page_id FROM page_review_settings)`, room.id, room.page).
			Scan(&n.Revision, &n.Epoch, &n.Writable)
		return n, err
	}
	var space int64
	var formal bool
	err := q.QueryRow(`SELECT space_id,revision,epoch,EXISTS(SELECT 1 FROM page_review_settings WHERE page_id=pages.id)
		FROM pages WHERE id=? AND deleted=0`, room.page).Scan(&space, &n.Revision, &n.Epoch, &formal)
	if err != nil {
		return n, err
	}
	view, edit, err := checkedPageRights(q, u, room.page, space)
	if err != nil {
		return n, err
	}
	if !view {
		return n, sql.ErrNoRows
	}
	n.ReviewEnabled = &formal
	n.Writable = edit && !formal
	return n, nil
}

// Check access, record movement and read peers against the same permission snapshot.
func (s *Server) roomPresence(r *http.Request, room collaborationRoom, u User, position *cursorInput) (revisionNotice, error) {
	var n revisionNotice
	if position != nil && (u.ID == 0 || len(position.Anchor) > 1024) {
		return n, problem{400, "光标信息无效"}
	}
	pool := s.db
	if position == nil {
		pool = s.readers
	}
	tx, err := pool.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: position == nil})
	if err != nil {
		return n, err
	}
	defer tx.Rollback()
	if room.draft || u.ID != 0 {
		if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
			return n, err
		}
	}
	n, err = room.current(tx, u)
	if err != nil {
		return n, err
	}
	table, key := "cursors", "page_id"
	if room.draft {
		table, key = "review_draft_cursors", "draft_id"
	}
	announce := false
	if position != nil && position.Epoch == n.Epoch && (!room.draft || n.Writable) {
		var changed, renew bool
		err = tx.QueryRow("SELECT anchor<>? OR epoch<>? OR expires<=unixepoch(), expires<=unixepoch()+6 FROM "+table+" WHERE "+key+"=? AND user_id=?",
			position.Anchor, n.Epoch, room.id, u.ID).Scan(&changed, &renew)
		if errors.Is(err, sql.ErrNoRows) {
			changed = true
		} else if err != nil {
			return n, err
		}
		if changed || renew {
			_, err = tx.Exec("INSERT INTO "+table+"("+key+`,user_id,anchor,epoch,expires) VALUES (?,?,?,?,unixepoch()+12)
				ON CONFLICT DO UPDATE SET anchor=excluded.anchor,epoch=excluded.epoch,expires=excluded.expires`,
				room.id, u.ID, position.Anchor, n.Epoch)
			if err != nil {
				return n, err
			}
		}
		announce = changed
	}
	rows, err := tx.Query("SELECT u.id,u.name,c.anchor FROM users u JOIN "+table+" c ON c.user_id=u.id WHERE c."+key+
		"=? AND c.expires>unixepoch() AND u.id<>? AND c.epoch=? ORDER BY u.name,u.id", room.id, u.ID, n.Epoch)
	if err != nil {
		return n, err
	}
	defer rows.Close()
	n.Cursors = []cursor{}
	for rows.Next() {
		var c cursor
		if err = rows.Scan(&c.ID, &c.Name, &c.Anchor); err != nil {
			return n, err
		}
		n.Cursors = append(n.Cursors, c)
	}
	if err = rows.Err(); err != nil {
		return n, err
	}
	if err = tx.Commit(); err == nil && announce {
		room.hub.publish(room.id, revisionNotice{})
	}
	return n, err
}

func (s *Server) presence(w http.ResponseWriter, r *http.Request, u User) error {
	var position cursorInput
	if err := read(w, r, &position); err != nil {
		return err
	}
	n, err := s.roomPresence(r, s.room(r), u, &position)
	if err == nil {
		write(w, 200, n.Cursors)
	}
	return err
}

func (s *Server) collaboration(w http.ResponseWriter, r *http.Request, user User) error {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Host != r.Host {
		return problem{403, "请求来源不匹配"}
	}
	room := s.room(r)
	if _, err := s.roomPresence(r, room, user, nil); err != nil {
		return err
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return problem{400, "需要 WebSocket 连接"}
	}
	if _, ok := w.(http.Hijacker); !ok {
		return errors.New("WebSocket transport does not support HTTP hijacking")
	}
	socket := websocket.Server{Handler: func(conn *websocket.Conn) {
		updates, unsubscribe := room.hub.subscribe(room.id)
		defer unsubscribe()
		disconnected := make(chan struct{})
		conn.MaxPayloadBytes = 2048
		go func() {
			defer close(disconnected)
			// A client sends a cursor on movement and on its presence heartbeat.
			for {
				var position cursorInput
				if err := websocket.JSON.Receive(conn, &position); err != nil {
					return
				}
				user, err := s.user(r)
				if err != nil {
					return
				}
				if _, err := s.roomPresence(r, room, user, &position); err != nil {
					return
				}
			}
		}()
		heartbeat := time.NewTicker(5 * time.Second)
		defer heartbeat.Stop()
		var change revisionNotice
		for {
			user, err := s.user(r)
			if err != nil {
				return
			}
			notice, err := s.roomPresence(r, room, user, nil)
			if err != nil {
				return
			}
			if change.Revision == notice.Revision && change.Epoch == notice.Epoch {
				notice.Delta, notice.StateHash, notice.Title = change.Delta, change.StateHash, change.Title
			}
			if err = conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return
			}
			if err = websocket.JSON.Send(conn, notice); err != nil {
				return
			}
			select {
			case change = <-updates:
			case <-heartbeat.C:
				change = revisionNotice{}
			case <-s.closed:
				return
			case <-disconnected:
				return
			}
		}
	}}
	socket.ServeHTTP(w, r)
	return nil
}
