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
	Revision  int64    `json:"revision"`
	Epoch     int64    `json:"epoch"`
	Writable  bool     `json:"writable"`
	Delta     string   `json:"delta,omitempty"`
	StateHash string   `json:"stateHash,omitempty"`
	Title     string   `json:"title,omitempty"`
	Cursors   []cursor `json:"cursors"`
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

func (s *Server) collaboration(w http.ResponseWriter, r *http.Request, user User) error {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Host != r.Host {
		return problem{403, "请求来源不匹配"}
	}
	id := pageID(r)
	current := func(user User) (revisionNotice, error) {
		var notice revisionNotice
		var space int64
		err := s.db.QueryRow("SELECT space_id,revision,epoch FROM pages WHERE id=? AND deleted=0", id).
			Scan(&space, &notice.Revision, &notice.Epoch)
		if err == nil {
			view, edit := pageRights(s.db, user, id, space)
			if !view {
				err = sql.ErrNoRows
			} else {
				var formal bool
				formal, err = pageReviewEnabled(s.db, id)
				notice.Writable = edit && !formal
			}
		}
		return notice, err
	}
	if _, err := current(user); err != nil {
		return err
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return problem{400, "需要 WebSocket 连接"}
	}
	if _, ok := w.(http.Hijacker); !ok {
		return errors.New("WebSocket transport does not support HTTP hijacking")
	}
	socket := websocket.Server{Handler: func(conn *websocket.Conn) {
		updates, unsubscribe := s.collab.subscribe(id)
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
				if _, err := s.updateCursor(id, s.user(r), position); err != nil {
					return
				}
			}
		}()
		heartbeat := time.NewTicker(5 * time.Second)
		defer heartbeat.Stop()
		var change revisionNotice
		for {
			user := s.user(r)
			notice, err := current(user)
			if err != nil {
				return
			}
			notice.Cursors, err = s.pageCursors(id, user.ID, notice.Epoch)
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
