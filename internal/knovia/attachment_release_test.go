package knovia

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func transferFixture(t *testing.T) (*fixture, permissionAccount, Page) {
	t.Helper()
	f := setupFixture(t)
	member := addPermissionAccount(f, "transfers", 1)
	p := f.page(1, 0, "Report")
	for _, name := range []string{"past.txt", "current.txt", "pending.txt"} {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte(name)), &file)
		if name != "pending.txt" {
			f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + file["url"] + `">link</a>`, Revision: p.Revision, Epoch: p.Epoch}, &p)
		}
	}
	return f, member, p
}

func transferRole(f *fixture, n int, ops ...string) {
	f.t.Helper()
	f.request(f.admin, "POST", settingsURL(1), 200, map[string]any{"action": "set", "name": fmt.Sprint(n), "abilities": ops}, nil)
	f.updateAccess(1, map[string]any{"action": "space", "name": "Library", "defaultRole": fmt.Sprintf("set:%d", n)})
}

func TestMemberAttachmentExports(t *testing.T) {
	f, member, p := transferFixture(t)
	transferRole(f, 1, "download", "export")
	for _, path := range []string{p.api() + "/export?zip=1&children=0", p.api() + combinedExportQuery + "&attachments=1", "/api/spaces/1/export"} {
		for client, count := range map[*http.Client]int{member.client: 1, f.admin: 3} {
			data := f.request(client, "GET", path, 200, nil, nil)
			z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			var files []string
			for _, entry := range z.File {
				if strings.HasPrefix(entry.Name, "files/") {
					files = append(files, entry.Name)
				}
			}
			if len(files) != count || !strings.Contains(strings.Join(files, " "), "/current.txt") {
				t.Errorf("%s: want %d files including current, got %v", path, count, files)
			}
		}
	}
}

func TestMemberAttachmentCopy(t *testing.T) {
	f, member, p := transferFixture(t)
	empty := f.page(1, 0, "No files")
	for i, extra := range [][]string{nil, {"download"}, {"edit", "upload"}, {"download", "edit", "upload"}} {
		transferRole(f, i+1, append([]string{"copy", "create"}, extra...)...)
		dest := bulkDestination{Space: 1}
		if i == 0 {
			f.request(member.client, "POST", empty.api()+"/copy", 201, dest, nil)
		}
		if i < 3 {
			if code := workspaceStatus(f, member.client, "POST", p.api()+"/copy", dest); code != 404 && code != 403 {
				t.Errorf("%v: copy returned %d", extra, code)
			}
			continue
		}
		var copied Page
		f.request(member.client, "POST", p.api()+"/copy", 201, dest, &copied)
		f.assertOperationRows(fmt.Sprintf("files WHERE page_id=%d", copied.ID), 1)
		f.assertOperationRows(fmt.Sprintf("files WHERE page_id=%d AND name='current.txt'", copied.ID), 1)
	}
}

func TestAttachmentReleaseAfterRevocation(t *testing.T) {
	for _, kind := range []string{"download", "metadata", "archive", "currentText", "export"} {
		t.Run(kind, func(t *testing.T) {
			f := setupFixture(t)
			member := addPermissionAccount(f, "reader", 1)
			p := f.page(1, 0, "Source")
			name, data := "locked.txt", []byte("locked bytes")
			if kind == "archive" {
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				if _, err := zw.Create("locked.txt"); err != nil {
					t.Fatal(err)
				}
				if err := zw.Close(); err != nil {
					t.Fatal(err)
				}
				name, data = "locked.zip", buf.Bytes()
			}
			var file map[string]string
			f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, data), &file)
			f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + file["url"] + `">file</a>`}, &p)
			method, path, body := "GET", file["url"], ""
			revoke, want := fmt.Sprintf("DELETE FROM sessions WHERE user_id=%d", member.id), 401
			switch kind {
			case "metadata":
				method, path, body = "POST", "/api/files/metadata", `["`+file["id"]+`"]`
			case "archive":
				path = "/api/files/" + file["id"] + "/zip"
			case "currentText":
				awaitTextIndex(f, 1)
				path += "?currentText=1"
				revoke, want = "UPDATE attachment_text_settings SET enabled=0", 404
			case "export":
				path = p.api() + combinedExportQuery + "&attachments=1"
				revoke, want = fmt.Sprintf("DELETE FROM page_documents WHERE page_id=%d", p.ID), 404
			}
			var payload any
			if body != "" {
				payload = []string{file["id"]}
			}
			f.request(member.client, method, path, 200, payload, nil)
			tx, err := f.app.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			waits := f.app.db.Stats().WaitCount
			req := workspaceRequest(f, member.client, method, path, strings.NewReader(body))
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); f.app.ServeHTTP(w, req) }()
			for until := time.Now().Add(3 * time.Second); f.app.db.Stats().WaitCount == waits; {
				select {
				case <-done:
					t.Fatalf("released before writer check: %d", w.Code)
				default:
				}
				if time.Now().After(until) {
					t.Fatal("writer never queued")
				}
				time.Sleep(time.Millisecond)
			}
			if _, err = tx.Exec(revoke); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			<-done
			if w.Code != want || w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), "locked") {
				t.Errorf("revoked response status %d want %d", w.Code, want)
			}
		})
	}
}
