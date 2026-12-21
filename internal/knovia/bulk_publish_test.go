package knovia

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBulkPublishWhileSaving(t *testing.T) {
	for _, test := range []struct {
		operation, change string
		status            int
	}{
		{"import", "", 201}, {"copy", "", 201}, {"import", "revoke", 404}, {"copy", "revoke", 404},
		{"copy", "edit", 409}, {"copy", "tags", 409}, {"copy", "order", 409}, {"copy", "attachment", 409},
		{"copy", "child", 409}, {"copy", "move target", 409}, {"copy", "remove target", 404},
		{"import", "disk", 500}, {"copy", "disk", 500}, {"import", "cancel", 0}, {"copy", "cancel", 0},
	} {
		t.Run(test.operation+"/"+test.change, func(t *testing.T) {
			f := setupFixture(t)
			space := permissionScenarioSpace(f, "edit")
			member := addPermissionAccount(f, "operator", space.ID)
			src := f.page(space.ID, 0, "source")
			child := f.page(space.ID, src.ID, "child")
			dest := f.page(space.ID, 0, "destination")
			other := f.page(space.ID, 0, "independent")
			var file map[string]string
			f.request(f.admin, "POST", src.api()+"/files", 201, uploadBody(t, "source.txt", []byte("content")), &file)
			// Exercise actual attachment staging. A pending upload alone
			// must never be included in an ordinary member's copy.
			f.request(f.admin, "PUT", src.api(), 200, saveInput{Title: src.Title, HTML: `<a href="` + file["url"] + `">source</a>`}, &src)
			entered, resume := make(chan struct{}), make(chan struct{})
			var once sync.Once
			writeDoc := func(id int64, title, html, body, state string) (string, error) {
				version, err := f.app.storeDocument(id, title, html, body, state)
				once.Do(func() { close(entered); <-resume })
				return version, err
			}
			f.app.route("POST /api/bulk-test/{id}", true, func(w http.ResponseWriter, r *http.Request, u User) error {
				if test.operation == "import" {
					entries := []importEntry{{"Project.html", "Project", `<a href="diagram.txt">diagram</a>`}, {"Project/Child.html", "Child", "<p>Child</p>"}}
					if err := f.app.publishImport(r, u, space.ID, entries, map[string][]byte{"diagram.txt": []byte("diagram")}, writeDoc); err != nil {
						return err
					}
				} else if _, err := f.app.publishCopy(r, u, bulkDestination{space.ID, dest.ID}, writeDoc); err != nil {
					return err
				}
				write(w, 201, nil)
				return nil
			})
			req := workspaceRequest(f, member.client, "POST", fmt.Sprintf("/api/bulk-test/%d", src.ID), nil)
			ctx, cancel := context.WithCancel(req.Context())
			defer cancel()
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req.WithContext(ctx)) }()
			var release sync.Once
			unblock := func() { release.Do(func() { close(resume) }); <-done }
			defer unblock()
			select {
			case <-entered:
			case <-done:
				t.Fatalf("preparation did not start: %d %s", w.Code, w.Body)
			case <-time.After(4 * time.Second):
				t.Fatal("preparation did not start")
			}
			var last int64
			if err := f.app.db.QueryRow("SELECT latest FROM page_number").Scan(&last); err != nil {
				t.Fatal(err)
			}
			first := last - 1
			countPages := func(want int) {
				t.Helper()
				var n int
				if err := f.app.db.QueryRow("SELECT count(*) FROM pages WHERE id BETWEEN ? AND ?", first, last).Scan(&n); err != nil || n != want {
					t.Fatalf("visible batch pages %d, want %d: %v", n, want, err)
				}
			}
			countPages(0)
			save := make(chan int, 1)
			go func() {
				save <- workspaceStatus(f, f.admin, "PUT", other.api(), saveInput{Title: other.Title, HTML: "<p>independent change</p>"})
			}()
			select {
			case code := <-save:
				if code != 200 {
					t.Fatalf("independent save: %d", code)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("independent save stalled during file preparation")
			}
			switch test.change {
			case "edit":
				f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: "<p>latest</p>"}, nil)
			case "tags":
				f.request(f.admin, "PATCH", child.api(), 200, map[string]string{"tags": "later"}, nil)
			case "order":
				f.request(f.admin, "PATCH", child.api(), 200, map[string]int64{"sort": 99}, nil)
			case "attachment":
				f.request(f.admin, "POST", child.api()+"/files", 201, uploadBody(t, "later.txt", []byte("later")), nil)
			case "child":
				f.page(space.ID, src.ID, "later")
			case "move target":
				f.request(f.admin, "PATCH", dest.api(), 200, map[string]int64{"parent": other.ID}, nil)
			case "remove target":
				f.request(f.admin, "PATCH", dest.api(), 200, map[string]bool{"deleted": true}, nil)
			case "revoke":
				f.request(f.admin, "POST", fmt.Sprintf("/api/spaces/%d/settings", space.ID), 200, map[string]any{"action": "remove", "user": member.id}, nil)
			case "disk":
				// The second page cannot create its directory after the first
				// immutable version and the attachments have been staged.
				if err := os.WriteFile(filepath.Join(f.app.documents, strconv.FormatInt(last, 10)), []byte("blocked"), 0600); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			}
			unblock()
			if test.status == 0 && w.Code == 201 || test.status != 0 && w.Code != test.status {
				t.Fatalf("bulk response: %d, want %d: %s", w.Code, test.status, w.Body)
			}
			if test.status == 201 {
				countPages(2)
			} else {
				countPages(0)
				for id := first; id <= last; id++ {
					if _, err := os.Stat(filepath.Join(f.app.documents, strconv.FormatInt(id, 10))); !os.IsNotExist(err) {
						t.Fatalf("uncommitted page %d remains: %v", id, err)
					}
				}
			}
			dirs, err := os.ReadDir(filepath.Join(f.app.uploads, ".bulk-staging"))
			if err != nil || len(dirs) != 0 {
				t.Fatalf("staging directories remain: %v %v", dirs, err)
			}
			entries, err := os.ReadDir(f.app.uploads)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				var exists bool
				if err := f.app.db.QueryRow("SELECT EXISTS(SELECT 1 FROM files WHERE id=?)", e.Name()).Scan(&exists); err != nil || !exists {
					t.Fatalf("unregistered upload %s: %v", e.Name(), err)
				}
			}
		})
	}
}

func TestBulkPublishRestartRecovers(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprint("committed-", commit), func(t *testing.T) {
			f := setupFixture(t)
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			id, err := reservePageIDs(tx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			file, err := token()
			if err != nil {
				t.Fatal(err)
			}
			b := bulkBatch{s: f.app, pages: []bulkPage{{Page: Page{ID: id, Title: "recovery", HTML: `<a href="/files/` + file + `">file</a>`}, files: []attachment{{file, "record.txt", "text/plain"}}}}}
			stage, err := b.stagePath(file)
			if err != nil {
				t.Fatal(err)
			}
			if err = writeDocumentFile(stage, []byte("record")); err != nil {
				t.Fatal(err)
			}
			p := &b.pages[0]
			if err = p.prepareDocument(f.app.storeDocument); err != nil {
				t.Fatal(err)
			}
			req := workspaceRequest(f, f.admin, "POST", "/api/import?space=1", nil)
			if commit {
				check := func(tx *sql.Tx, u User) error {
					_, err := f.app.bulkTarget(tx, u, bulkDestination{Space: 1})
					return err
				}
				if err = b.publish(req, User{ID: 1, Admin: true}, bulkDestination{Space: 1}, true, check); err != nil {
					t.Fatal(err)
				}
			} else if err = b.installUploads(req.Context()); err != nil {
				t.Fatal(err)
			}
			// The process stops before the handler performs any file cleanup.
			if err = f.app.Close(); err != nil {
				t.Fatal(err)
			}
			f.start()
			if _, err = os.Stat(b.stage); !os.IsNotExist(err) {
				t.Fatalf("stage remains: %v", err)
			}
			if commit {
				if got := f.request(f.admin, "GET", "/files/"+file, 200, nil, nil); string(got) != "record" {
					t.Fatalf("attachment %q", got)
				}
				var versions []Version
				f.request(f.admin, "GET", p.api()+"/history", 200, nil, &versions)
				if len(versions) != 1 || !strings.Contains(versions[0].HTML, file) {
					t.Fatalf("missing historical attachment: %+v", versions)
				}
			} else {
				f.request(f.admin, "GET", p.api(), 404, nil, nil)
				for _, name := range []string{filepath.Join(f.app.uploads, file), filepath.Join(f.app.documents, strconv.FormatInt(id, 10), p.document)} {
					if _, err = os.Stat(name); !os.IsNotExist(err) {
						t.Fatalf("unpublished file remains %s: %v", name, err)
					}
				}
			}
		})
	}
}

func TestBulkPublishCopiedTreeReferences(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "project")
	child := f.page(1, root.ID, "chapter")
	var sourceFile map[string]string
	f.request(f.admin, "POST", root.api()+"/files", 201, uploadBody(t, "design.txt", []byte("design record")), &sourceFile)
	id := sourceFile["id"]
	encoded := fmt.Sprintf("/files/%%%02x%s?download=1#design", id[0], id[1:])
	html := fmt.Sprintf(`<a href="/?page=%d">Project</a><a href="%s">File</a><a href="%s">Download</a>`, root.ID, sourceFile["url"], encoded)
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: html}, nil)
	var copied Page
	f.request(f.admin, "POST", root.api()+"/copy", 201, bulkDestination{Space: 1}, &copied)
	f.request(f.admin, "PATCH", root.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", root.api(), 200, nil, nil)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	var copiedFile string
	if err := f.app.db.QueryRow("SELECT id FROM files WHERE page_id=?", copied.ID).Scan(&copiedFile); err != nil {
		t.Fatal(err)
	}
	var copiedChild Page
	if err := f.app.db.QueryRow("SELECT id FROM pages WHERE parent_id=?", copied.ID).Scan(&copiedChild.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", copiedChild.api(), 200, nil, &copiedChild)
	if copiedFile == sourceFile["id"] || !strings.Contains(copiedChild.HTML, "/files/"+copiedFile+"?download=1#design") || !strings.Contains(copiedChild.HTML, fmt.Sprintf("/?page=%d", copied.ID)) {
		t.Fatalf("copied links: %s", copiedChild.HTML)
	}
	if got := f.request(f.admin, "GET", "/files/"+copiedFile, 200, nil, nil); string(got) != "design record" {
		t.Fatalf("copied file: %q", got)
	}
	var missing, refs int
	if err := f.app.db.QueryRow("SELECT count(*) FROM (" + unindexedDocuments + ")").Scan(&missing); err != nil || missing != 0 {
		t.Fatalf("unindexed versions: %d, %v", missing, err)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM document_attachment_refs WHERE page_id=? AND file_id=?", copiedChild.ID, copiedFile).Scan(&refs); err != nil || refs != 1 {
		t.Fatalf("copied reference: %d, %v", refs, err)
	}
	var links int
	if err := f.app.db.QueryRow("SELECT count(*) FROM links WHERE page_id=? AND target_id=?", copiedChild.ID, copied.ID).Scan(&links); err != nil || links != 1 {
		t.Fatalf("copied link count %d: %v", links, err)
	}
}

func TestBulkPublishChecksSessionBeforeReservation(t *testing.T) {
	f := setupFixture(t)
	src := f.page(1, 0, "source")
	req := workspaceRequest(f, f.admin, "POST", src.api()+"/copy", nil)
	req.SetPathValue("id", strconv.FormatInt(src.ID, 10))
	user := User{ID: 1, Admin: true}
	if _, err := f.app.db.Exec("UPDATE sessions SET expires=0 WHERE user_id=?", user.ID); err != nil {
		t.Fatal(err)
	}
	err := f.app.publishImport(req, user, 1, []importEntry{{"file.html", "file", "<p>file</p>"}}, nil, f.app.storeDocument)
	if p, ok := err.(problem); !ok || p.code != 401 {
		t.Fatalf("expired session import: %v", err)
	}
	_, err = f.app.publishCopy(req, user, bulkDestination{Space: 1}, f.app.storeDocument)
	if p, ok := err.(problem); !ok || p.code != 401 {
		t.Fatalf("expired session copy: %v", err)
	}
	var latest int64
	if err := f.app.db.QueryRow("SELECT latest FROM page_number").Scan(&latest); err != nil || latest != src.ID {
		t.Fatalf("allocated ID %d after session expired: %v", latest, err)
	}
}
