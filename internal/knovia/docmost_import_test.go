package knovia

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestDocmostSpaceIDsDoNotReuseRetiredSpaces(t *testing.T) {
	f := setupFixture(t)
	if _, err := f.app.db.Exec("INSERT INTO spaces(id,name) VALUES(12,'old'); DELETE FROM spaces WHERE id=12"); err != nil {
		t.Fatal(err)
	}
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	m := docmostImporter{s: f.app, tx: tx, report: &DocmostImportReport{}, spaces: map[string]int64{}}
	var row docmostRow
	if err := json.Unmarshal([]byte(`{"id":"new","name":"New space"}`), &row); err != nil {
		t.Fatal(err)
	}
	if err := m.run(map[string][]docmostRow{"spaces": {row}}); err != nil {
		t.Fatal(err)
	}
	if m.spaces["new"] <= 12 {
		t.Fatalf("reused retired range: %d", m.spaces["new"])
	}
}

func TestDocmostImport(t *testing.T) {
	root := t.TempDir()
	files := filepath.Join(root, "files")
	if err := os.Mkdir(files, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "image.png"), []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("sample-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.NewReader(strings.ReplaceAll(`["users",{"id":"u","email":"eric@example.test","name":"Eric","role":"owner","password":"PASSWORD_HASH"}]
["users",{"id":"v","email":"member@example.test","name":"Member","role":"member","password":"PASSWORD_HASH"}]
["users",{"id":"w","email":"outsider@example.test","name":"Outsider","role":"member","password":"PASSWORD_HASH"}]
["spaces",{"id":"s","name":"Private","creator_id":"u"}]
["groups",{"id":"g","name":"Reviewers"}]
["group_users",{"group_id":"g","user_id":"v"}]
["space_members",{"space_id":"s","group_id":"g","role":"writer"}]
	["space_members",{"space_id":"s","user_id":"v","role":"reader"}]
["page_access",{"id":"pa","page_id":"p","access_level":"restricted"}]
["page_permissions",{"page_access_id":"pa","user_id":"u","role":"writer"}]
["page_permissions",{"page_access_id":"pa","group_id":"g","role":"reader"}]
["page_permissions",{"page_access_id":"pa","user_id":"w","role":"writer"}]
["pages",{"id":"p","space_id":"s","slug_id":"slug","title":"Page","creator_id":"u","created_at":"2020-01-01T00:00:00Z","content":{"type":"doc","content":[{"type":"image","attrs":{"src":"/api/files/a/image.png"}},{"type":"paragraph","content":[{"type":"text","text":"Hello"}]}]}}]
	["pages",{"id":"open","space_id":"s","slug_id":"open","title":"Open","creator_id":"u","content":{"type":"doc"}}]
["attachments",{"id":"a","page_id":"p","file_path":"image.png","file_name":"image.png","mime_type":"image/png","file_size":5}]
["_end",{}]`, "PASSWORD_HASH", string(hash)))
	output := filepath.Join(root, "out")
	report, err := ImportDocmost(source, "", output, []string{files})
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(output, "knovia.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := scanPage(s.db.QueryRow("SELECT " + pageFields + " FROM pages WHERE title='Page'"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.loadPage(&p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.HTML, "/files/") || !strings.Contains(p.HTML, "Hello") {
		t.Fatal(p.HTML)
	}
	if p.Creator != "Eric" || p.Created != 1577836800 {
		t.Fatalf("unexpected imported page creation metadata: %q %d", p.Creator, p.Created)
	}
	if report.RestrictedPages != 1 || report.PageGrants != 5 {
		t.Fatalf("unexpected import report: %+v", report)
	}
	var member int64
	if err := s.db.QueryRow("SELECT id FROM users WHERE email='member@example.test'").Scan(&member); err != nil {
		t.Fatal(err)
	}
	if view, edit := pageRights(s.db, User{ID: member}, p.ID, p.Space); !view || edit {
		t.Fatalf("member view=%v edit=%v", view, edit)
	}
	var openPage int64
	if err := s.db.QueryRow("SELECT id FROM pages WHERE title='Open'").Scan(&openPage); err != nil {
		t.Fatal(err)
	}
	if view, edit := pageRights(s.db, User{ID: member}, openPage, p.Space); !view || edit {
		t.Fatalf("personal view overrides the imported group edit: view=%v edit=%v", view, edit)
	}
	var outsider int64
	if err := s.db.QueryRow("SELECT id FROM users WHERE email='outsider@example.test'").Scan(&outsider); err != nil {
		t.Fatal(err)
	}
	if view, edit := pageRights(s.db, User{ID: outsider}, p.ID, p.Space); view || edit {
		t.Fatalf("outsider view=%v edit=%v", view, edit)
	}
	var stored []byte
	if err := s.db.QueryRow("SELECT password FROM users").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if err := bcrypt.CompareHashAndPassword(stored, []byte("sample-password")); err != nil {
		t.Fatal(err)
	}
	var defaultRole string
	if err = s.db.QueryRow("SELECT default_role FROM spaces").Scan(&defaultRole); err != nil || defaultRole != "none" {
		t.Fatalf("default=%s, err=%v", defaultRole, err)
	}
}

func TestDocmostImportRejectsIncompleteOrUnmappedExport(t *testing.T) {
	for _, tail := range []string{"", "[\"page_access\",{}]\n[\"_end\",{}]"} {
		output := filepath.Join(t.TempDir(), "stage")
		input := strings.NewReader("[\"users\",{}]\n" + tail)
		if _, err := ImportDocmost(input, "", output, nil); err == nil {
			t.Fatal("expected import to fail")
		}
		if _, err := os.Stat(output); !os.IsNotExist(err) {
			t.Fatalf("staging unexpectedly exists: %v", err)
		}
	}
}
