package knovia

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadPoolConfiguresEveryConnection(t *testing.T) {
	f := setupFixture(t)
	if f.app.db.Stats().MaxOpenConnections != 1 || f.app.readers.Stats().MaxOpenConnections != 3 || cap(f.app.searchSlots) != 2 {
		t.Fatal("expected one writer, three readers and at most two concurrent searches")
	}
	for range f.app.readers.Stats().MaxOpenConnections {
		conn, err := f.app.readers.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close() // Keep each physical connection checked out.
		var readOnly, busyTimeout int
		if err := conn.QueryRowContext(t.Context(), "PRAGMA query_only").Scan(&readOnly); err != nil || readOnly != 1 {
			t.Fatalf("query_only=%d err=%v", readOnly, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil || busyTimeout != 5000 {
			t.Fatalf("busy_timeout=%d err=%v", busyTimeout, err)
		}
	}
}

func TestReadPoolRevocationVisibleToNewSearch(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "pool-editor", space.ID)
	target := f.page(space.ID, 0, "PoolRevocationExample")
	other := f.page(space.ID, 0, "Independent")
	setPermissionRows(f, target, "edit")
	snapshot, err := f.app.readers.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Rollback()
	checkRole := func(want string) {
		t.Helper()
		var role string
		if err := snapshot.QueryRow("SELECT role FROM page_default_permissions WHERE page_id=?", target.ID).Scan(&role); err != nil || role != want {
			t.Fatalf("snapshot role=%s want=%s err=%v", role, want, err)
		}
	}
	checkRole("edit")
	search := func(want int) {
		t.Helper()
		var hits []documentSearchHit
		f.request(editor.client, "GET", "/api/search?q=PoolRevocationExample", 200, nil, &hits)
		if len(hits) != want || want > 0 && hits[0].ID != target.ID {
			t.Fatalf("unexpected search results: %+v", hits)
		}
	}
	search(1)
	f.request(editor.client, "PUT", other.api(), 200, saveInput{Title: "独立修改"}, nil)
	setPermissionRows(f, target, "none")
	checkRole("edit")
	search(0)
}

func TestPresenceRenewalAndExpiredPeerBroadcast(t *testing.T) {
	for _, scope := range []string{"page", "draft"} {
		t.Run(scope, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			peer := addPermissionAccount(f, "cursor-peer", space.ID)
			p := f.page(space.ID, 0, "Peers")
			room := collaborationRoom{page: p.ID, id: p.ID, hub: &f.app.collab}
			epoch := p.Epoch
			uri, table, key := p.api()+"/presence", "cursors", "page_id"
			if scope == "draft" {
				review := p.api() + "/review"
				f.request(f.admin, "PUT", review, 200, map[string]any{"enabled": true, "reviewer": peer.id, "expectedSettingsRevision": 0}, nil)
				var status pageReviewStatus
				f.request(f.admin, "POST", review+"/draft", 201, nil, &status)
				room = collaborationRoom{page: p.ID, id: status.Draft.ID, draft: true, hub: &f.app.draftCollab}
				epoch = status.Draft.ID
				uri, table, key = fmt.Sprintf("%s/draft/%d/presence", review, room.id), "review_draft_cursors", "draft_id"
			}
			events, unsubscribe := room.hub.subscribe(room.id)
			defer unsubscribe()
			heartbeat := func(wantBroadcast bool) {
				t.Helper()
				f.request(peer.client, "POST", uri, 200, cursorInput{Anchor: "stationary", Epoch: epoch}, nil)
				select {
				case <-events:
					if !wantBroadcast {
						t.Fatal("unchanged peer was broadcast")
					}
				default:
					if wantBroadcast {
						t.Fatal("peer arrival was not broadcast")
					}
				}
			}
			setTTL := func(seconds int) {
				t.Helper()
				if _, err := f.app.db.Exec("UPDATE "+table+" SET expires=unixepoch()+? WHERE "+key+"=? AND user_id=?", seconds, room.id, peer.id); err != nil {
					t.Fatal(err)
				}
			}
			visible := func(want int) {
				t.Helper()
				req := workspaceRequest(f, f.admin, "GET", uri, nil)
				n, err := f.app.roomPresence(req, room, User{ID: 1, Admin: true}, nil)
				if err != nil || len(n.Cursors) != want || want > 0 && n.Cursors[0].ID != peer.id {
					t.Fatalf("cursors=%+v want=%d err=%v", n.Cursors, want, err)
				}
			}
			heartbeat(true)
			heartbeat(false)
			setTTL(3)
			heartbeat(false)
			var ttl int
			if err := f.app.db.QueryRow("SELECT expires-unixepoch() FROM "+table+" WHERE "+key+"=? AND user_id=?", room.id, peer.id).Scan(&ttl); err != nil || ttl <= 6 {
				t.Fatalf("stationary peer lost its lease: ttl=%d err=%v", ttl, err)
			}
			visible(1)
			setTTL(-1) // A disconnected peer has missed its keepalives.
			visible(0)
			heartbeat(true)
			visible(1)
			setPermissionRows(f, p, "none")
			f.request(peer.client, "POST", uri, 404, cursorInput{Anchor: "denied", Epoch: epoch}, nil)
			var stored string
			if err := f.app.db.QueryRow("SELECT anchor FROM "+table+" WHERE "+key+"=? AND user_id=?", room.id, peer.id).Scan(&stored); err != nil || stored != "stationary" {
				t.Fatalf("revoked cursor changed: %q err=%v", stored, err)
			}
		})
	}
}

func TestPresenceQueuedWriterRechecksCancellationAndGrants(t *testing.T) {
	for _, interrupt := range []string{"cancel", "revoke"} {
		t.Run(interrupt, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			peer := addPermissionAccount(f, "waiting-peer", space.ID)
			p := f.page(space.ID, 0, "Waiting")
			setPermissionRows(f, p, "edit")
			blocker, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waits := f.app.db.Stats().WaitCount
			req := workspaceRequest(f, peer.client, "POST", p.api()+"/presence", strings.NewReader(fmt.Sprintf(`{"anchor":"stale","epoch":%d}`, p.Epoch))).WithContext(ctx)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				f.app.ServeHTTP(w, req)
				done <- w
			}()
			deadline := time.Now().Add(3 * time.Second)
			for f.app.db.Stats().WaitCount == waits {
				if time.Now().After(deadline) {
					t.Fatal("presence did not queue for the writer")
				}
				time.Sleep(time.Millisecond)
			}
			if interrupt == "cancel" {
				cancel()
			} else {
				if _, err = blocker.Exec("UPDATE page_default_permissions SET role='none' WHERE page_id=?", p.ID); err != nil {
					t.Fatal(err)
				}
				if err = blocker.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case w := <-done:
				if interrupt == "revoke" && w.Code != 404 {
					t.Fatalf("access to revoked page: %d", w.Code)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("presence stayed queued")
			}
			if err = blocker.Rollback(); err != nil && err != sql.ErrTxDone {
				t.Fatal(err)
			}
			var count int
			if err := f.app.db.QueryRow("SELECT count(*) FROM cursors WHERE page_id=? AND user_id=?", p.ID, peer.id).Scan(&count); err != nil || count != 0 {
				t.Fatalf("queued stale cursor was written: count=%d err=%v", count, err)
			}
		})
	}
}

func TestReadPoolServesNavigationBesideTwoSearches(t *testing.T) {
	f := setupFixture(t)
	page := f.page(1, 0, "Navigation")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// Hold as many connections as two simultaneous searches. The request
	// still needs to validate the session before opening the page.
	for range 2 {
		conn, err := f.app.readers.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	req := workspaceRequest(f, f.admin, "GET", page.api(), nil).WithContext(ctx)
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	if w.Code != 200 || ctx.Err() != nil {
		t.Fatalf("navigation blocked by searches: HTTP %d %v", w.Code, ctx.Err())
	}
}

func TestReadPoolQueuedSearchHonorsCancellation(t *testing.T) {
	f := setupFixture(t)
	for range cap(f.app.searchSlots) {
		f.app.searchSlots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	req := workspaceRequest(f, f.admin, "GET", "/api/search?paged=1&q=hello", nil).WithContext(ctx)
	err := f.app.searchDocuments(httptest.NewRecorder(), req, User{ID: 1, Admin: true})
	if err != context.DeadlineExceeded || len(f.app.searchSlots) != 2 {
		t.Fatalf("queued search: %v slots: %d", err, len(f.app.searchSlots))
	}
	<-f.app.searchSlots
	<-f.app.searchSlots
	f.request(f.admin, "GET", "/api/search?paged=1&q=hello", 200, nil, nil)
	if len(f.app.searchSlots) != 0 {
		t.Fatal("search leaked a slot")
	}
}
