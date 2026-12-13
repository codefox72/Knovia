package knovia

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPartialAttachmentIndexRetainsHistory(t *testing.T) {
	f := setupFixture(t)
	owner := f.page(1, 0, "Owner")
	p := f.page(1, 0, "History")
	var used, unused map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "record.txt", []byte("record")), &used)
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "unused.txt", []byte("unused")), &unused)
	id := used["id"]
	encoded := strings.Replace(used["url"], id, fmt.Sprintf("%%%02X%s", id[0], id[1:]), 1)
	f.request(f.admin, "GET", encoded, 200, nil, nil)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + encoded + `">record</a>`}, &p)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Revision: p.Revision, Title: p.Title, HTML: "<p>new</p>"}, &p)
	var snapshot string
	if err := f.app.db.QueryRow("SELECT version FROM document_attachment_refs WHERE page_id=? AND file_id=?", p.ID, used["id"]).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec("DELETE FROM document_attachment_versions WHERE page_id=? AND version=?", p.ID, snapshot); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PATCH", owner.api(), 200, map[string]bool{"deleted": true}, nil)
	f.request(f.admin, "DELETE", owner.api(), 200, nil, nil)
	f.request(f.admin, "GET", used["url"], 200, nil, nil)
	f.request(f.admin, "GET", unused["url"], 404, nil, nil)
	// Simulate a rollback to software that did not index newly written versions.
	if _, err := f.app.db.Exec("DELETE FROM document_attachment_versions WHERE page_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	<-f.app.attachmentIndexDone
	var references, missing int
	if err := f.app.db.QueryRow("SELECT count(*) FROM document_attachment_refs WHERE page_id=? AND version=? AND file_id=?", p.ID, snapshot, used["id"]).Scan(&references); err != nil || references != 1 {
		t.Fatalf("historical refs=%d %v", references, err)
	}
	if err := f.app.db.QueryRow("SELECT count(*) FROM (" + unindexedDocuments + ")").Scan(&missing); err != nil || missing != 0 {
		t.Fatalf("missing=%d %v", missing, err)
	}
	if _, _, err := f.app.backfillAttachmentBatch(context.Background(), true, 0); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", used["url"], 200, nil, nil)
}
