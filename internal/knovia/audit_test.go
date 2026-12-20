package knovia

import "testing"

func TestShortcutAudit(t *testing.T) {
	f := setupFixture(t)
	link := map[string]any{"title": "sensitive", "url": "https://example.test/private?secret=opaque"}
	save := shortcutChange(0, link)
	f.request(f.admin, "PUT", shortcutPath, 200, save, nil)
	for range 4 {
		f.request(f.admin, "PUT", shortcutPath, 409, save, nil)
	}
	f.request(f.admin, "GET", shortcutPath, 200, nil, nil)
	var count int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events").Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit count %d: %v", count, err)
	}
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE result='rejected' AND actor_id=1 AND space_id=1
		AND action='space.shortcuts.update' AND fields='shortcuts' AND batch_id=''`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rejected audit count %d: %v", count, err)
	}
	var id, request string
	if err := f.app.db.QueryRow(`SELECT event_id,request_id FROM audit_events WHERE actor_id=1 AND space_id=1
		AND created>0 AND source='web' AND object_type='space' AND object_id=1 AND result='success'
		AND action='space.shortcuts.update' AND fields='shortcuts' AND batch_id=''`).Scan(&id, &request); err != nil || id == "" || request == "" {
		t.Fatalf("missing audit metadata %q %q: %v", id, request, err)
	}
	if _, err := f.app.db.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", shortcutPath, 500, shortcutChange(1, link, link), nil)
	var current shortcutResponse
	f.request(f.admin, "GET", shortcutPath, 200, nil, &current)
	if current.Revision != 1 || len(current.Items) != 1 {
		t.Fatal("unaudited change was committed")
	}
}

func TestAuditRetention(t *testing.T) {
	f := setupFixture(t)
	f.request(f.admin, "PUT", shortcutPath, 200, shortcutChange(0, map[string]any{"title": "Current", "url": "https://example.test"}), nil)
	if _, err := f.app.db.Exec("UPDATE audit_events SET created=unixepoch()-181*86400"); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PUT", shortcutPath, 200, shortcutChange(1, map[string]any{"title": "Next", "url": "https://example.test"}), nil)
	if err := pruneAuditEvents(f.app.db); err != nil {
		t.Fatal(err)
	}
	var count, recent int
	if err := f.app.db.QueryRow("SELECT count(*),sum(created>unixepoch()-60) FROM audit_events").Scan(&count, &recent); err != nil || count != 1 || recent != 1 {
		t.Fatalf("audit retention got %d events, %d recent: %v", count, recent, err)
	}
}
