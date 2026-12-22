package knovia

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A two-page PDF without embedded fonts. The second page deliberately uses
// Type 3 glyph codes whose Unicode values exist only in ToUnicode (as in Skia).
func manualPDF(content string) []byte {
	stream := func(data string) string {
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(data), data)
	}
	cmap := "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n1 begincodespacerange\n<00><FF>\nendcodespacerange\n4 beginbfchar\n<01><6545>\n<02><969C>\n<03><8F6C>\n<04><79FB>\nendbfchar\n1 beginbfrange\n<05><07><0041>\nendbfrange\nendcmap\nend\nend"
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	var offsets []int
	for i, obj := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 600 800] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F 6 0 R /L 9 0 R >> >> /Contents 7 0 R >>",
		stream("q Q"),
		"<< /Type /Font /Subtype /Type3 /Encoding << /Differences [1 /g1 /g2 /g3 /g4] >> /ToUnicode 8 0 R >>",
		stream(content), stream(cmap),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, p := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", p)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, start)
	return b.Bytes()
}

func manualDOCX(t *testing.T) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for path, content := range map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
   <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>设备管理</w:t></w:r></w:p>
   <w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>交接表</w:t></w:r></w:p>
   <w:tbl><w:tr><w:tc><w:p><w:r><w:t>记录设备</w:t></w:r><w:r><w:t>编码</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
  </w:body></w:document>`,
	} {
		w, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type textHit struct {
	Page
	Match struct {
		Source, Heading       string
		Page, Line, Paragraph int
	}
	Attachment struct{ ID, Name, Reason string }
}

func TestAttachmentTextLocations(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "操作手册")
	var html string
	for _, sample := range []struct {
		name string
		data []byte
	}{
		{"guide.txt", []byte("一\r\n\r\n核对库存。 Warehouse  42")},
		{"guide.md", []byte("# 步骤\n\n- 安装日志")},
		{"guide.docx", manualDOCX(t)},
		{"guide.pdf", manualPDF("BT /F 12 Tf <0102> Tj [<03> 10 <04050607>] TJ /L 12 Tf ( Fallback42) Tj ET")},
	} {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, sample.name, sample.data), &file)
		html += `<p><a href="` + file["url"] + `">read</a></p>`
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html}, &p)
	for _, sample := range []struct {
		query, name, contains string
		page, line, paragraph int
		heading               string
	}{
		{"库存", "guide.txt", "核对库存", 0, 3, 0, ""},
		{`guide "warehouse 42"`, "guide.txt", "Warehouse 42", 0, 3, 0, ""},
		{"库存 warehouse", "guide.txt", "核对库存", 0, 3, 0, ""},
		{"Wa", "guide.txt", "Warehouse", 0, 3, 0, ""},
		{"日志", "guide.md", "安装日志", 0, 3, 0, ""},
		{"设备编码", "guide.docx", "记录设备编码", 0, 0, 3, "设备管理 / 交接表"},
		{"交接表", "guide.docx", "交接表", 0, 0, 2, "设备管理 / 交接表"},
		{"转移", "guide.pdf", "故障转移ABC", 2, 0, 0, ""},
		{"Fallback42", "guide.pdf", "Fallback42", 2, 0, 0, ""},
	} {
		var out struct{ Results []textHit }
		for until := time.Now().Add(7 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			f.request(f.admin, "GET", "/api/search?paged=1&kind=attachment&q="+url.QueryEscape(sample.query), 200, nil, &out)
			if len(out.Results) > 0 {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("no published attachment matched %q", sample.query)
			}
		}
		h := out.Results[0]
		if len(out.Results) != 1 || h.ID != p.ID || h.Attachment.Name != sample.name || h.Match.Source != "attachmentContent" || !strings.Contains(h.Body, sample.contains) || h.Match.Page != sample.page || h.Match.Line != sample.line || h.Match.Paragraph != sample.paragraph || h.Match.Heading != sample.heading {
			t.Fatalf("query %q returned %+v", sample.query, out)
		}
	}
}

const attachmentIndexEndpoint = "/api/admin/attachment-index"

type attachmentJobInfo struct {
	Bytes                    int
	PageID                   int64
	ID, Name, Reason, Status string
	Attempts                 int
	Retryable                bool
}
type textStatus struct {
	SpaceExclusions                                    string
	SpaceRevision                                      int
	SpaceID, UserID                                    int64
	MaxMiB                                             int
	Exclusions                                         string
	Enabled, More                                      bool
	Unsupported, Excluded                              int
	Filter                                             string
	Bytes, Revision, Pending, Skipped, Failed, Success int
	Jobs                                               []attachmentJobInfo
}

func awaitTextIndex(f *fixture, total int) textStatus {
	f.t.Helper()
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(80 * time.Millisecond) {
		var index textStatus
		f.request(f.admin, "GET", attachmentIndexEndpoint, 200, nil, &index)
		if index.Success+index.Skipped+index.Failed+index.Unsupported+index.Excluded == total && index.Pending == 0 {
			return index
		}
		if time.Now().After(until) {
			f.t.Fatalf("extraction did not finish: %+v", index)
		}
	}
}

func TestAttachmentTextAdminLifecycle(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Files")
	var html, ignored string
	for _, sample := range []struct {
		name string
		data []byte
	}{
		{"ok.txt", []byte("可搜索正文")},
		{"scan.pdf", manualPDF("q Q")},
		{"invalid.docx", []byte("not a docx")},
		{"other.bin", []byte("GIF89aXyz")},
		{"legacy.txt", []byte{0xff, 0x82}},
		{"locked.pdf", bytes.Replace(manualPDF("BT ET"), []byte("/Root 1 0 R"), []byte("/Root 1 0 R /Encrypt 22 0 R"), 1)},
		{"oversize.md", bytes.Repeat([]byte{'y'}, 1_000_001)},
	} {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, sample.name, sample.data), &file)
		if sample.name == "other.bin" {
			ignored = file["id"]
		}
		html += `<p><a href="` + file["url"] + `">read</a></p>`
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html}, &p)
	admin := awaitTextIndex(f, 7)
	if !admin.Enabled || admin.Bytes < 1 || admin.Success != 1 || admin.Unsupported != 1 || admin.Skipped != 4 || len(admin.Jobs) != 6 || admin.Failed != 1 {
		t.Fatalf("wrong extraction summary: %+v", admin)
	}
	want := map[string]string{"scan.pdf": "empty", "invalid.docx": "invalid", "legacy.txt": "encoding", "locked.pdf": "encrypted", "oversize.md": "limit", "ok.txt": ""}
	var broken string
	for _, job := range admin.Jobs {
		if job.Retryable || job.Reason != want[job.Name] || job.Attempts != 1 || job.ID == "" {
			t.Fatalf("wrong job: %+v", job)
		}
		if job.Name == "ok.txt" && job.Bytes != admin.Bytes || job.Name != "ok.txt" && job.Bytes != 0 {
			t.Fatalf("wrong index size: %+v", job)
		}
		delete(want, job.Name)
		if job.Name == "invalid.docx" {
			broken = job.ID
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing jobs: %+v", want)
	}
	action := func(name, id string, revision, code int) {
		f.request(f.admin, "POST", attachmentIndexEndpoint, code, map[string]any{"userId": 1, "revision": revision, "action": name, "id": id}, nil)
	}
	action("retry", ignored, admin.Revision, 409)
	for _, job := range admin.Jobs {
		action("retry", job.ID, admin.Revision, 409)
	}
	for _, reason := range []string{"timeout", "missing", "failed"} {
		if _, err := f.app.db.Exec("UPDATE attachment_text_jobs SET reason=? WHERE file_id=?", reason, broken); err != nil {
			t.Fatal(err)
		}
		var focused textStatus
		f.request(f.admin, "GET", attachmentIndexEndpoint+"?status=auto", 200, nil, &focused)
		if focused.Filter != "failed" || len(focused.Jobs) != 1 || !focused.Jobs[0].Retryable || focused.Jobs[0].Reason != reason || focused.Unsupported != 1 || focused.Skipped != 4 {
			t.Fatalf("wrong default view: %+v", focused)
		}
	}
	action("retry", broken, admin.Revision, 200)
	action("clear", "", admin.Revision, 409)
	admin = awaitTextIndex(f, 7)
	for _, job := range admin.Jobs {
		if job.ID == broken && job.Attempts != 2 {
			t.Fatalf("expected retry: %+v", job)
		}
	}
	search := func(query string, want int) []textHit {
		t.Helper()
		var hits []textHit
		f.request(f.admin, "GET", "/api/search?q="+url.QueryEscape(query), 200, nil, &hits)
		if len(hits) != want {
			t.Fatalf("%q: %+v", query, hits)
		}
		return hits
	}
	if hits := search("scan.pdf", 1); hits[0].Attachment.Reason != "empty" {
		t.Fatalf("scan reason missing: %+v", hits)
	}
	search("other.bin", 1)
	f.request(f.admin, "GET", "/files/"+ignored+"?download=1", 200, nil, nil)
	action("disable", "", admin.Revision, 200)
	search("可搜索正文", 0)
	search("ok.txt", 1)
	f.app.Close()
	f.start()
	f.request(f.admin, "GET", attachmentIndexEndpoint, 200, nil, &admin)
	if admin.Enabled {
		t.Fatal("disable did not persist")
	}
	action("enable", "", admin.Revision, 200)
	admin = awaitTextIndex(f, 7)
	search("可搜索正文", 1)
	action("clear", "", admin.Revision, 200)
	admin = awaitTextIndex(f, 0)
	if admin.Enabled || admin.Bytes != 0 {
		t.Fatalf("content retained after clearing index: %+v", admin)
	}
	search("可搜索正文", 0)
	action("rebuild", "", admin.Revision, 200)
	awaitTextIndex(f, 7)
	search("可搜索正文", 1)
	var n int
	if err := f.app.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action LIKE 'attachment.index.%' AND fields NOT LIKE '%invalid.docx%'`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("audit count %d %v", n, err)
	}
}

func TestAttachmentTextIgnoredFilesAndPagination(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Documents")
	var html string
	upload := func(name, content string) string {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte(content)), &file)
		html += `<p><a href="` + file["url"] + `">link</a></p>`
		return file["id"]
	}
	ignored := upload("image.txt", "GIF89a"+strings.Repeat("a", 1_000_001))
	excluded := upload(".env", "Private")
	save := func() {
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html, Revision: p.Revision, Epoch: p.Epoch}, &p)
	}
	save()
	first := awaitTextIndex(f, 2)
	if first.Unsupported != 1 || first.Excluded != 1 || first.Skipped != 0 || first.Bytes != 0 || first.More || len(first.Jobs) != 0 {
		t.Fatalf("ignored-only report: %+v", first)
	}
	jobID := func(file, reason string) int {
		t.Helper()
		var id int
		if err := f.app.db.QueryRow("SELECT id FROM attachment_text_jobs WHERE file_id=? AND status='skipped' AND reason=? AND attempts=0", file, reason).Scan(&id); err != nil {
			t.Fatalf("%s went through extraction: %v", reason, err)
		}
		return id
	}
	cached := jobID(ignored, "unsupported")
	jobID(excluded, "excluded")
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"userId": 1, "revision": first.Revision, "action": "rebuild"}, nil)
	report := awaitTextIndex(f, 2)
	for _, patterns := range []string{".env\n*.txt", ".env"} {
		f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"userId": 1, "revision": report.Revision, "action": "exclude", "exclusions": patterns}, nil)
		report = awaitTextIndex(f, 2)
		if (patterns == ".env" && report.Unsupported != 1) || (patterns != ".env" && report.Excluded != 2) || len(report.Jobs) > 0 {
			t.Fatal(report)
		}
	}
	if jobID(ignored, "unsupported") != cached {
		t.Fatal("rebuild lost the format detection result")
	}
	for i := 0; i < 31; i++ {
		upload(fmt.Sprintf("notes-%02d.bin", i), `{"note":"Readable JSON"}`)
	}
	upload("more.gif", "GIF89aXyz")
	save()
	all := awaitTextIndex(f, 34)
	if all.Success != 31 || len(all.Jobs) != 30 || !all.More || all.Unsupported != 2 || all.Excluded != 1 {
		t.Fatal(all)
	}
	var last textStatus
	f.request(f.admin, "GET", attachmentIndexEndpoint+"?status=success&offset=30", 200, nil, &last)
	if last.Success != 31 || last.More || len(last.Jobs) != 1 || last.Jobs[0].Status != "success" || last.Filter != "success" || last.Unsupported != 2 || last.Excluded != 1 {
		t.Fatal(last)
	}
	for _, j := range all.Jobs {
		if j.ID == last.Jobs[0].ID || j.Status != "success" {
			t.Fatal(j)
		}
	}
	var skipped textStatus
	f.request(f.admin, "GET", attachmentIndexEndpoint+"?status=skipped", 200, nil, &skipped)
	if skipped.Skipped != 0 || len(skipped.Jobs) != 0 || skipped.More || skipped.Success != 31 {
		t.Fatal(skipped)
	}
	f.request(f.admin, "GET", attachmentIndexEndpoint+"?status=unknown", 400, nil, nil)
}

func TestAttachmentTextSpaceScope(t *testing.T) {
	f := setupFixture(t)
	other := permissionScenarioSpace(f, "view")
	manager := addPermissionAccount(f, "indexmanager", 1)
	f.addSpaceMember(other.ID, manager.id)
	const path = "/api/spaces/1/attachment-index"
	otherPath := fmt.Sprintf("/api/spaces/%d/attachment-index", other.ID)
	f.request(manager.client, "GET", path, 404, nil, nil)
	f.request(manager.client, "GET", attachmentIndexEndpoint, 403, nil, nil)
	for _, bad := range []string{"0", "-1", "invalid"} {
		f.request(f.admin, "GET", "/api/spaces/"+bad+"/attachment-index", 404, nil, nil)
	}
	if _, err := f.app.db.Exec("INSERT INTO space_administrators VALUES(1,?)", manager.id); err != nil {
		t.Fatal(err)
	}
	f.request(manager.client, "GET", otherPath, 404, nil, nil)
	if _, err := f.app.db.Exec("INSERT INTO space_administrators VALUES(?,?)", other.ID, manager.id); err != nil {
		t.Fatal(err)
	}
	publish := func(space int64, prefix string) (int64, string) {
		t.Helper()
		p := f.page(space, 0, prefix)
		var html, failed string
		for name, data := range map[string]string{prefix + ".txt": "text", prefix + ".docx": "corrupt", prefix + ".gif": "GIF89aXYZ", ".env": "Secret"} {
			var file map[string]string
			f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte(data)), &file)
			html += `<a href="` + file["url"] + `">read</a>`
			if strings.HasSuffix(name, ".docx") {
				failed = file["id"]
			}
		}
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html}, &p)
		return p.ID, failed
	}
	owner, local := publish(1, "first")
	_, foreign := publish(other.ID, "second")
	all := awaitTextIndex(f, 8)
	if _, err := f.app.db.Exec("UPDATE attachment_text_jobs SET reason='timeout' WHERE file_id IN (?,?)", local, foreign); err != nil {
		t.Fatal(err)
	}
	var status textStatus
	f.request(manager.client, "GET", path+"?status=auto", 200, nil, &status)
	if status.SpaceID != 1 || status.UserID != manager.id || status.MaxMiB != all.MaxMiB || status.Exclusions != all.Exclusions || !status.Enabled ||
		status.Bytes*2 != all.Bytes || status.Success != 1 || status.Failed != 1 || status.Excluded != 1 || status.Unsupported != 1 ||
		len(status.Jobs) != 1 || status.Jobs[0].ID != local || status.Jobs[0].PageID != owner || !status.Jobs[0].Retryable {
		t.Fatalf("unexpected space report: %+v", status)
	}
	var indexed textStatus
	f.request(manager.client, "GET", path+"?status=success", 200, nil, &indexed)
	if len(indexed.Jobs) != 1 || indexed.Jobs[0].Bytes != status.Bytes || indexed.Jobs[0].PageID != owner {
		t.Fatal(indexed)
	}
	change := func(action, id string, code int) {
		t.Helper()
		in := map[string]any{"action": action, "userId": manager.id, "revision": status.Revision, "id": id}
		if action == "exclude" {
			in["exclusions"] = "*.txt"
		}
		f.request(manager.client, "POST", path, code, in, nil)
	}
	for _, action := range []string{"disable", "enable", "rebuild", "clear", "exclude"} {
		change(action, "", 403)
	}
	// Even a workspace admin cannot change policy via the scoped endpoint.
	f.request(f.admin, "POST", path, 403, map[string]any{"action": "clear", "userId": 1, "revision": status.Revision}, nil)
	change("retry", foreign, 404)
	change("retry", local, 200)
	all = awaitTextIndex(f, 8)
	if all.Revision != status.Revision || all.Bytes == 0 {
		t.Fatal("space retry changed workspace settings or removed indexed content")
	}
	var retried textStatus
	f.request(manager.client, "GET", path+"?status=failed", 200, nil, &retried)
	if len(retried.Jobs) != 1 || retried.Jobs[0].Attempts != 2 || retried.Jobs[0].Reason != "invalid" || retried.Jobs[0].Retryable {
		t.Fatal(retried)
	}
	var otherReport textStatus
	f.request(manager.client, "GET", otherPath+"?status=failed", 200, nil, &otherReport)
	if otherReport.SpaceID != other.ID || len(otherReport.Jobs) != 1 || otherReport.Jobs[0].ID != foreign || otherReport.Jobs[0].Attempts != 1 || otherReport.Jobs[0].Reason != "timeout" {
		t.Fatal(otherReport)
	}
	var scoped int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE space_id=1 AND actor_id=? AND action='attachment.index.retry'", manager.id).Scan(&scoped); err != nil || scoped != 1 {
		t.Fatal(err, scoped)
	}
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"action": "disable", "userId": 1, "revision": all.Revision}, nil)
	f.request(manager.client, "GET", otherPath+"?status=failed", 200, nil, &otherReport)
	if otherReport.Enabled || otherReport.Jobs[0].Retryable {
		t.Fatal(otherReport)
	}
	f.request(manager.client, "POST", otherPath, 409, map[string]any{"action": "retry", "userId": manager.id, "revision": otherReport.Revision, "id": foreign}, nil)
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=1 AND user_id=?", manager.id); err != nil {
		t.Fatal(err)
	}
	f.request(manager.client, "GET", path, 404, nil, nil)
	change("retry", local, 404)
}

func TestAttachmentTextSpaceExclusions(t *testing.T) {
	f := setupFixture(t)
	other := permissionScenarioSpace(f, "view")
	manager := addPermissionAccount(f, "spacepolicy", 1)
	if _, err := f.app.db.Exec("INSERT INTO space_administrators VALUES(1,?)", manager.id); err != nil {
		t.Fatal(err)
	}
	const endpoint = "/api/spaces/1/attachment-index"
	otherEndpoint := fmt.Sprintf("/api/spaces/%d/attachment-index", other.ID)
	upload := func(space int64, name, content string) string {
		t.Helper()
		p := f.page(space, 0, "Report")
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte(content)), &file)
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + file["url"] + `">data</a>`}, &p)
		return file["url"]
	}
	local := upload(1, "data.JSON", "LocalReportNeedle")
	upload(1, ".env", "WorkspaceSecretNeedle")
	upload(other.ID, "data.JSON", "OtherReportNeedle")
	initial := awaitTextIndex(f, 3)
	var policy textStatus
	readPolicy := func() {
		t.Helper()
		f.request(manager.client, "GET", endpoint, 200, nil, &policy)
	}
	readPolicy()
	if policy.Exclusions != initial.Exclusions || policy.SpaceExclusions != "" || policy.SpaceRevision != 0 {
		t.Fatal(policy)
	}
	save := func(path string, space int64, patterns string, code int) {
		t.Helper()
		f.request(manager.client, "POST", path, code, map[string]any{"action": "space-exclude", "revision": policy.Revision, "userId": manager.id, "spaceId": space, "spaceRevision": policy.SpaceRevision, "exclusions": patterns}, nil)
	}
	save(otherEndpoint, other.ID, "*.json", 404)
	save(endpoint, other.ID, "*.json", 400)
	save(endpoint, 1, "bad/*.json", 400)
	save(endpoint, 1, "*.JSON\n*.json\n*.log", 200)
	save(endpoint, 1, "", 409)
	readPolicy()
	if policy.Exclusions != initial.Exclusions || policy.SpaceExclusions != "*.json\n*.log" || policy.SpaceRevision != 1 || policy.Revision != initial.Revision || policy.Excluded != 2 || policy.Bytes != 0 || len(policy.Jobs) != 0 {
		t.Fatal(policy)
	}
	f.request(manager.client, "GET", local+"?currentText=1", 404, nil, nil)
	f.request(manager.client, "GET", local+"?download=1", 200, nil, nil)
	search := func(query string, count int) {
		t.Helper()
		var hits []textHit
		f.request(f.admin, "GET", "/api/search?q="+query, 200, nil, &hits)
		if len(hits) != count {
			t.Fatalf("%s: %+v", query, hits)
		}
	}
	search("LocalReportNeedle", 0)
	search("WorkspaceSecretNeedle", 0)
	search("OtherReportNeedle", 1)
	search("data.JSON", 2)
	var foreign textStatus
	f.request(f.admin, "GET", otherEndpoint, 200, nil, &foreign)
	if foreign.SpaceExclusions != "" || foreign.Success != 1 || foreign.Excluded != 0 {
		t.Fatal(foreign)
	}
	var events int
	if err := f.app.db.QueryRow("SELECT count(*) FROM audit_events WHERE space_id=1 AND actor_id=? AND action='attachment.index.space-exclude' AND fields NOT LIKE '%json%'", manager.id).Scan(&events); err != nil || events != 1 {
		t.Fatal(events, err)
	}
	// A new upload, restart and full rebuild must honor both layers.
	upload(1, "late.LOG", "LaterNeedle")
	workspace := awaitTextIndex(f, 4)
	if workspace.Success != 1 || workspace.Excluded != 3 || workspace.SpaceExclusions != "" {
		t.Fatal(workspace)
	}
	f.app.Close()
	f.start()
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"action": "rebuild", "revision": workspace.Revision, "userId": 1}, nil)
	workspace = awaitTextIndex(f, 4)
	if workspace.Success != 1 || workspace.Excluded != 3 {
		t.Fatal(workspace)
	}
	search("LaterNeedle", 0)
	save(endpoint, 1, "", 409)
	readPolicy()
	// Editing either layer cannot re-enable a file still excluded by the other.
	global := func(raw string) {
		t.Helper()
		f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"action": "exclude", "revision": workspace.Revision, "userId": 1, "exclusions": raw}, nil)
		workspace = awaitTextIndex(f, 4)
		readPolicy()
	}
	global(".env\n*.json")
	if workspace.Excluded != 4 {
		t.Fatal(workspace)
	}
	global(".env")
	if workspace.Excluded != 3 {
		t.Fatal(workspace)
	}
	search("LocalReportNeedle", 0)
	save(endpoint, 1, "", 200)
	workspace = awaitTextIndex(f, 4)
	if workspace.Excluded != 1 || workspace.Success != 3 {
		t.Fatal(workspace)
	}
	search("LocalReportNeedle", 1)
	search("LaterNeedle", 1)
	search("WorkspaceSecretNeedle", 0)
}

func TestAttachmentTextRequiresLiveDirectSourceAndBothDownloads(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	reader := addPermissionAccount(f, "readfile", space.ID)
	outsider := addPermissionAccount(f, "outsiderfile", 0)
	if _, err := f.app.db.Exec("UPDATE users SET admin=1 WHERE id=?", outsider.id); err != nil {
		t.Fatal(err)
	}
	owner := f.page(space.ID, 0, "所属页面")
	source := f.page(space.ID, 0, "来源页面")
	hidden := f.page(space.ID, 0, "私密来源")
	setPermissionRows(f, hidden, "none")
	var file map[string]string
	f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, "report.txt", []byte("Confidential 转移")), &file)
	save := func(p *Page, html string) {
		t.Helper()
		f.request(f.admin, "GET", p.api(), 200, nil, p)
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html, Revision: p.Revision, Epoch: p.Epoch}, p)
	}
	link := `<p><a href="` + file["url"] + `">read</a></p>`
	privateLinks := link
	for name, content := range map[string]string{"hide.gif": "GIF89aXyz", ".env": "Private"} {
		var extra map[string]string
		f.request(f.admin, "POST", owner.api()+"/files", 201, uploadBody(t, name, []byte(content)), &extra)
		privateLinks += `<p><a href="` + extra["url"] + `">read</a></p>`
	}
	save(&hidden, privateLinks)
	save(&owner, `<p>`+file["url"]+` <a href="https://elsewhere.invalid`+file["url"]+`">external</a></p>`)
	if report := awaitTextIndex(f, 3); report.Unsupported != 1 || report.Excluded != 1 {
		t.Fatal(report)
	}
	f.request(reader.client, "GET", attachmentIndexEndpoint, 403, nil, nil)
	f.request(reader.client, "POST", attachmentIndexEndpoint, 403, map[string]string{"action": "clear"}, nil)
	var stats textStatus
	f.request(outsider.client, "GET", attachmentIndexEndpoint, 200, nil, &stats)
	if stats.Unsupported != 0 || stats.Excluded != 0 || stats.Success != 0 || stats.Bytes != 0 || len(stats.Jobs) != 0 {
		t.Fatalf("private job leaked to workspace admin: %+v", stats)
	}
	f.request(outsider.client, "POST", attachmentIndexEndpoint, 404, map[string]any{"userId": outsider.id, "revision": stats.Revision, "action": "retry", "id": file["id"]}, nil)
	assertVisible := func(want int) {
		t.Helper()
		var results []textHit
		var paged struct {
			Results    []textHit
			NextCursor string
		}
		var creators []searchOption
		path := "/api/search?q=Confidential"
		f.request(reader.client, "GET", path, 200, nil, &results)
		f.request(reader.client, "GET", path+"&paged=1&kind=attachment", 200, nil, &paged)
		f.request(reader.client, "GET", path+"&paged=1&kind=attachment&options=creator", 200, nil, &creators)
		if len(results) != want || len(paged.Results) != want || paged.NextCursor != "" || len(creators) != want {
			t.Errorf("expected %d hits, got %v, %v and %v", want, results, paged, creators)
		}
		status := 200
		if want == 0 {
			status = 404
		}
		f.request(reader.client, "GET", file["url"]+"?preview=1&currentText=1", status, nil, nil)
		var files []fileMetadata
		f.request(reader.client, "POST", "/api/files/metadata?currentText=1", 200, []string{file["id"]}, &files)
		if len(files) != want {
			t.Errorf("preview after visibility change yielded %d, want %d", len(files), want)
		}
	}
	assertVisible(0)
	save(&source, link)
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(40 * time.Millisecond) {
		var hits []textHit
		f.request(reader.client, "GET", "/api/search?q=Confidential", 200, nil, &hits)
		if len(hits) == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no hit from second live source")
		}
	}
	assertVisible(1)
	f.request(f.admin, "POST", settingsURL(space.ID), 200, map[string]any{"action": "set", "name": "只看正文", "abilities": []string{"comment"}}, nil)
	setPermissionRows(f, source, "none", pageGrant{User: reader.id, Role: "set:1"})
	assertVisible(0)
	setPermissionRows(f, source, "view")
	setPermissionRows(f, owner, "none", pageGrant{User: reader.id, Role: "set:1"})
	assertVisible(0)
	setPermissionRows(f, owner, "view")
	assertVisible(1)
	f.request(f.admin, "PATCH", source.api(), 200, map[string]bool{"deleted": true}, nil)
	assertVisible(0)
	f.request(f.admin, "PATCH", source.api(), 200, map[string]bool{"deleted": false}, nil)
	assertVisible(1)
	save(&source, "<p>removed</p>")
	assertVisible(0)
	save(&hidden, "<p>removed</p>")
	var hits []textHit
	f.request(f.admin, "GET", "/api/search?q=Confidential", 200, nil, &hits)
	if len(hits) != 0 {
		t.Fatal("history visible even to manager")
	}
	awaitTextIndex(f, 0)
}

func TestAttachmentTextBackfillContinuesPastUnreadablePage(t *testing.T) {
	f := setupFixture(t)
	first := f.page(1, 0, "先前")
	second := f.page(1, 0, "后续")
	for _, sample := range []struct {
		page    *Page
		content string
	}{{&first, "NotReadable"}, {&second, "StillReadable 库存"}} {
		var file map[string]string
		f.request(f.admin, "POST", sample.page.api()+"/files", 201, uploadBody(t, "same.txt", []byte(sample.content)), &file)
		f.request(f.admin, "PUT", sample.page.api(), 200, saveInput{Title: sample.page.Title, HTML: `<p><a href="` + file["url"] + `">read</a></p>`}, sample.page)
	}
	var version string
	if err := f.app.db.QueryRow("SELECT version FROM page_documents WHERE page_id=?", first.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(f.app.documents, fmt.Sprint(first.ID), version, "state.json")
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing workspace (including an unreadable source) opened
	// for the first time by a version with the new derived index.
	db, err := sql.Open("sqlite", filepath.Join(f.dir, "knovia.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DROP VIEW current_attachment_text; DROP TABLE attachment_text_fts; DROP TABLE attachment_text_jobs;
 DROP TABLE attachment_text_links; DROP TABLE attachment_text_settings`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(state, state+".off"); err != nil {
		t.Fatal(err)
	}
	f.start()
	index := awaitTextIndex(f, 1)
	if index.Success != 1 {
		t.Fatalf("wrong jobs: %+v", index)
	}
	check := func(term string, want int64) {
		t.Helper()
		var hits []textHit
		f.request(f.admin, "GET", "/api/search?q="+url.QueryEscape(term), 200, nil, &hits)
		if want == 0 && len(hits) != 0 || want != 0 && (len(hits) != 1 || hits[0].ID != want) {
			t.Fatalf("search %q returned %v", term, hits)
		}
	}
	check("NotReadable", 0)
	check("库存", second.ID)
	check("同名", 0)
	if err = os.Rename(state+".off", state); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", attachmentIndexEndpoint, 200, map[string]any{"action": "rebuild", "userId": 1, "revision": index.Revision}, nil)
	awaitTextIndex(f, 2)
	check("NotReadable", first.ID)
	check("StillReadable", second.ID)
}

func TestAttachmentTextSeparateLimitAndDraftIsolation(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	p := f.page(space.ID, 0, "独立上限")
	reviewer := addPermissionAccount(f, "review-file", space.ID)
	var index textStatus
	f.request(f.admin, "GET", attachmentIndexEndpoint, 200, nil, &index)
	rebuild := func(limit, code int) {
		t.Helper()
		f.request(f.admin, "POST", attachmentIndexEndpoint, code, map[string]any{"action": "rebuild", "maxMiB": limit, "userId": 1, "revision": index.Revision}, nil)
	}
	rebuild(0, 400)
	rebuild(21, 400)
	rebuild(1, 200)
	var file map[string]string
	large := append(bytes.Repeat([]byte{' '}, 1<<20), []byte("LargeRecord")...)
	f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, "record.txt", large), &file)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: `<a href="` + file["url"] + `">read</a>`}, &p)
	review := p.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "duration": "continuous", "reviewer": reviewer.id}, nil)
	var status pageReviewStatus
	f.request(f.admin, "POST", review+"/draft", 201, nil, &status)
	var private map[string]string
	f.request(f.admin, "POST", fmt.Sprintf("%s/draft/files?draftId=%d", review, status.Draft.ID), 201, uploadBody(t, "draft.txt", []byte("DraftRecord")), &private)
	var draft reviewDraftPage
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": p.Title, "html": `<a href="` + private["url"] + `">draft</a>`}, &draft)
	index = awaitTextIndex(f, 1)
	if index.Skipped != 1 || index.Jobs[0].Reason != "limit" {
		t.Fatalf("expected size refusal %+v", index)
	}
	rebuild(2, 200)
	index = awaitTextIndex(f, 1)
	if index.Success != 1 || index.Jobs[0].ID != file["id"] {
		t.Fatalf("wrong active job %+v", index)
	}
	for query, n := range map[string]int{"LargeRecord": 1, "DraftRecord": 0, "draft.txt": 0} {
		var results []textHit
		f.request(f.admin, "GET", "/api/search?q="+query, 200, nil, &results)
		if len(results) != n {
			t.Fatalf("search %q returned %+v", query, results)
		}
	}
}

func TestAttachmentTextRulesAndUpgrade(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "Config")
	var html string
	ids := map[string]string{}
	for name, content := range map[string]string{"project.JSON": "{\n\"testKey\":\"PlainNeedle\"\n}", ".env": "SecretNeedle", "a.KEy": "HiddenNeedle", "readme": "OverviewNeedle"} {
		var file map[string]string
		f.request(f.admin, "POST", p.api()+"/files", 201, uploadBody(t, name, []byte(content)), &file)
		ids[name] = file["id"]
		html += `<p><a href="` + file["url"] + `">see</a></p>`
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: html}, &p)
	status := awaitTextIndex(f, 4)
	if status.Success != 2 || status.Skipped != 0 || status.Excluded != 2 || len(status.Jobs) != 2 {
		t.Fatal(status)
	}
	find := func(q string, n int) {
		t.Helper()
		var hits []textHit
		f.request(f.admin, "GET", "/api/search?q="+q, 200, nil, &hits)
		if len(hits) != n {
			t.Fatalf("%s: %v", q, hits)
		}
	}
	find("PlainNeedle", 1)
	find("SecretNeedle", 0)
	find("HiddenNeedle", 0)
	find("OverviewNeedle", 1)
	set := func(patterns string, code int) {
		t.Helper()
		f.request(f.admin, "POST", attachmentIndexEndpoint, code, map[string]any{"userId": 1, "revision": status.Revision, "action": "exclude", "exclusions": patterns}, nil)
	}
	f.request(f.admin, "POST", attachmentIndexEndpoint, 409, map[string]any{"userId": 1, "revision": status.Revision, "action": "retry", "id": ids[".env"]}, nil)
	set("../*.json", 400)
	set(".env\n*.key\n*.json", 200)
	set("", 409)
	find("PlainNeedle", 0)
	f.request(f.admin, "GET", "/files/"+ids["project.JSON"]+"?currentText=1", 404, nil, nil)
	f.request(f.admin, "GET", "/files/"+ids["project.JSON"]+"?download=1", 200, nil, nil)
	status = awaitTextIndex(f, 4)
	if status.Skipped != 0 || status.Excluded != 3 || len(status.Jobs) != 1 {
		t.Fatal(status)
	}
	var leaked int
	if err := f.app.db.QueryRow(`SELECT count(*) FROM attachment_text_jobs WHERE reason='excluded' AND
 (bytes<>0 OR body<>'' OR marks<>'' OR id IN (SELECT rowid FROM attachment_text_fts WHERE attachment_text_fts MATCH 'pla'))`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal(err, leaked)
	}
	set(".env\n*.key", 200)
	status = awaitTextIndex(f, 4)
	find("PlainNeedle", 1)
	if err := f.app.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(f.dir, "knovia.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DELETE FROM attachment_text_fts WHERE rowid IN(SELECT id FROM attachment_text_jobs WHERE file_id=?1);
 UPDATE attachment_text_jobs SET reason='unsupported',status='skipped',body='',marks='',bytes=0 WHERE file_id=?1;
 UPDATE attachment_text_jobs SET parser=1`, ids["project.JSON"]); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	status = awaitTextIndex(f, 4)
	if status.Success != 2 {
		t.Fatal(status)
	}
	find("PlainNeedle", 1)
	for _, job := range status.Jobs {
		if job.Name == "readme" && job.Attempts != 1 {
			t.Fatal("unchanged index was rebuilt")
		}
	}
}
