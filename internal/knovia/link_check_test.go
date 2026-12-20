package knovia

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type checkedLinks struct {
	Items []struct {
		ID, Revision               int64
		Title, Block, Kind, Reason string
		Position                   int
	}
	Pages, References int
	CheckedAt         int64
	Next              string
}

func TestLinkCheckAuthorityAndOfficialReferences(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	editor := addPermissionAccount(f, "editor", space.ID)
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=", space.ID)
	f.request(editor.client, "GET", path+fmt.Sprint(editor.id), 404, nil, nil)
	f.request(f.admin, "GET", path+fmt.Sprint(editor.id), 404, nil, nil)
	f.request(f.admin, "GET", "/api/spaces/0/link-check?userId=1", 404, nil, nil)
	path += "1"
	f.request(f.admin, "HEAD", path, 200, nil, nil)
	for _, v := range []string{"", "0", "-1", "1.0.bad", "1.0.-1", "1.0.0.extra"} {
		f.request(f.admin, "GET", path+"&cursor="+v, 400, nil, nil)
	}
	other := f.page(1, 0, "private other space")
	target := f.page(space.ID, 0, "target")
	source := f.page(space.ID, 0, "source")
	const block = "kb-1234567890abcdef1234567890abcdef"
	const alias = "kb-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	f.request(f.admin, "PUT", target.api(), 200, saveInput{Title: target.Title, HTML: `<p>legacy</p><h2 data-knovia-block="` + block + `" data-knovia-merged="` + alias + `">heading</h2>`}, &target)
	f.request(f.admin, "GET", target.api(), 200, nil, &target)
	legacy := "kb-" + target.BlockSeed[:16] + "0000000100000000"
	html := fmt.Sprintf(`<p><a href="/?page=%[1]d&amp;block=%[2]s">old</a><a href="?page=%[1]d&amp;block=%[3]s">merged</a><a href="/?page=%[1]d&amp;block=%[4]s">heading</a><a href="/?page=%[1]d&amp;block=kb-cccccccccccccccccccccccccccccccc">removed</a></p><p data-knovia-block="%[4]s"><span data-page-ref="%[5]d"></span><span data-page-ref="987654321"></span></p><a href="https://example.invalid/?page=987654321">web</a>`, target.ID, legacy, alias, block, other.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, &source)
	f.request(f.admin, "GET", source.api(), 200, nil, &source)
	review := source.api() + "/review"
	f.request(f.admin, "PUT", review, 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": editor.id}, nil)
	f.request(f.admin, "POST", review+"/draft", 201, nil, nil)
	var draft struct {
		Page
		DraftID int64
	}
	f.request(f.admin, "GET", review+"/draft", 200, nil, &draft)
	f.request(f.admin, "PUT", review+"/draft", 200, map[string]any{"draftId": draft.DraftID, "revision": draft.Revision, "epoch": draft.Epoch, "title": "hidden draft", "html": `<p><span data-page-ref="777777"></span></p>`}, nil)
	var got checkedLinks
	data := string(f.request(f.admin, "GET", path, 200, nil, &got))
	if got.Pages != 2 || got.References != 7 || got.CheckedAt == 0 || len(got.Items) != 3 || got.Next != "" {
		t.Fatal(data)
	}
	if got.Items[0].ID != source.ID || got.Items[0].Revision != source.Revision || got.Items[0].Block != "kb-"+source.BlockSeed[:16]+"0000000200000000" || got.Items[0].Reason != "missingAnchor" || got.Items[0].Position != 4 {
		t.Fatal(data)
	}
	for _, item := range got.Items[1:] {
		if item.Block != block || item.Kind != "page" || item.Reason != "unavailable" {
			t.Fatal(data)
		}
	}
	for _, private := range []string{"private other space", "hidden draft", "987654321", "data-page-ref", "example.invalid", "removed", `"target`} {
		if strings.Contains(data, private) {
			t.Fatal(data)
		}
	}
	if _, err := f.app.db.Exec("DELETE FROM space_administrators WHERE space_id=? AND user_id=1", space.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", path, 404, nil, nil)
}

func TestLinkCheckTrashPurgeMissingFilesAndRecheck(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	target := f.page(space.ID, 0, "will disappear")
	source := f.page(space.ID, 0, "source")
	var upload, other map[string]string
	f.request(f.admin, "POST", source.api()+"/files", 201, uploadBody(t, "file.txt", []byte("example")), &upload)
	f.request(f.admin, "POST", f.page(1, 0, "hidden").api()+"/files", 201, uploadBody(t, "private.txt", []byte("hidden")), &other)
	html := fmt.Sprintf(`<p><span data-page-ref="%d"></span><a href="%s">file</a><img src="%s"><a href="/files/%s">unknown</a></p>`, target.ID, upload["url"], other["url"], strings.Repeat("f", 64))
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, &source)
	check := func(reasons ...string) {
		t.Helper()
		var got checkedLinks
		data := string(f.request(f.admin, "GET", path, 200, nil, &got))
		if len(got.Items) != len(reasons) || strings.Contains(data, "private") || strings.Contains(data, "/files/") {
			t.Fatal(data)
		}
		for i, reason := range reasons {
			if got.Items[i].Reason != reason {
				t.Fatal(data)
			}
		}
	}
	check("unavailable", "unavailable")
	if err := os.Remove(filepath.Join(f.app.uploads, filepath.Base(upload["url"]))); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "PATCH", target.api(), 200, map[string]bool{"deleted": true}, nil)
	check("trash", "missingAttachment", "unavailable", "unavailable")
	f.request(f.admin, "DELETE", target.api(), 200, nil, nil)
	check("unavailable", "missingAttachment", "unavailable", "unavailable")
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, Revision: source.Revision, Epoch: source.Epoch, HTML: "<p>fixed</p>"}, nil)
	check()
}

func TestLinkCheckBoundsAndProgress(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	for i := range 17 {
		f.page(space.ID, 0, fmt.Sprint(i))
	}
	source := f.page(space.ID, 0, "many")
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: strings.Repeat(`<p><span data-page-ref="987654321"></span></p>`, 130)}, nil)
	pages, refs, batches := 0, 0, 0
	cursor := ""
	for {
		var got checkedLinks
		data := f.request(f.admin, "GET", path+cursor, 200, nil, &got)
		if got.Pages > 16 || got.References > 64 || batches > 10 {
			t.Fatal(string(data))
		}
		for _, item := range got.Items {
			refs++
			if item.ID != source.ID || item.Position != refs {
				t.Fatal(item)
			}
		}
		pages += got.Pages
		batches++
		if got.Next == "" {
			break
		}
		cursor = "&cursor=" + got.Next
	}
	if batches < 4 || pages != 18 || refs != 130 {
		t.Fatal(batches, pages, refs)
	}
}

func TestLinkCheckWebSyntaxAndDeploymentScope(t *testing.T) {
	site := pageLinkSite{path: "/wiki/", requestScheme: "https", requestHost: "wiki.test", address: "https://wiki.test/wiki/"}
	for _, v := range []struct {
		href, kind string
		malformed  bool
	}{
		{"https://wiki.test/wiki/?page=21", "page", false},
		{"/wiki/?page=21&block=x", "anchor", true},
		{"//outside.test/wiki/?page=21", "web", false},
		{"https://outside.test/files/" + strings.Repeat("a", 64), "web", false},
		{"https://example.invalid:65536/n", "web", true},
		{"https://example.invalid/%zz", "web", true},
		{"https://example.invalid/?q=%zz", "web", true},
		{"https://example.invalid/?%f=1", "web", true},
		{"https://example.invalid/?q=50%25;v=1", "web", false},
		{"/wiki/?page=21&block=%zz", "anchor", true},
		{"/wiki/?page=21&%62lock=%", "anchor", true},
		{"/wiki/?page=21&block=kb-0123456789abcdef0123456789abcdef&block=%zz", "anchor", true},
		{"/wiki/?page=21&q=%zz", "page", false},
		{"http:///missing", "web", true},
		{"https://[not-ipv6]/", "web", true},
		{"https://example.invalid/a b", "web", true},
		{"mailto:editor@example.invalid", "", false},
	} {
		result := site.linkReference(v.href, true)
		if result.kind != v.kind || result.malformed != v.malformed {
			t.Errorf("%s gave %+v", v.href, result)
		}
	}
}

func TestLinkCheckChangedSourceRestartsWithinPage(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	source := f.page(space.ID, 0, "before")
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	html := `<p><span data-page-ref="987654321"></span></p>`
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: strings.Repeat(html, 65)}, &source)
	var before, after checkedLinks
	f.request(f.admin, "GET", path, 200, nil, &before)
	if before.Next == "" || before.Pages != 0 {
		t.Fatal(before)
	}
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: "after", Revision: source.Revision, Epoch: source.Epoch, HTML: html}, &source)
	f.request(f.admin, "GET", path+"&cursor="+before.Next, 200, nil, &after)
	if after.Next != "" || after.Pages != 1 || len(after.Items) != 1 || after.Items[0].Position != 1 || after.Items[0].Title != "after" || after.Items[0].Revision != source.Revision {
		t.Fatal(after)
	}
	if _, err := f.app.db.Exec("UPDATE page_documents SET version=lower(hex(randomblob(32))) WHERE page_id=?", source.ID); err != nil {
		t.Fatal(err)
	}
	var missing checkedLinks
	f.request(f.admin, "GET", path, 200, nil, &missing)
	if len(missing.Items) != 1 || missing.Items[0].Kind != "source" || missing.Items[0].Reason != "unreadable" {
		t.Fatal(missing)
	}
}

func TestLinkCheckLimitsLargeSources(t *testing.T) {
	batch := linkBatch{s: &Server{}, ctx: t.Context()}
	p := Page{ID: 1, HTML: strings.Repeat("a", linkHTMLLimit+1)}
	var got linkReport
	if err := batch.inspect(p, 0, &got); err != nil || len(got.Items) != 1 || got.Items[0].Reason != "unreadable" || batch.bytes < len(p.HTML) {
		t.Fatal(got, batch.bytes, err)
	}
}

func TestLinkCheckSourceCacheKeysAndBounds(t *testing.T) {
	s := &Server{}
	p := Page{ID: 7, document: strings.Repeat("a", 64), HTML: `<p><a href="https://wiki.test/?page=21">link</a></p>`}
	site := pageLinkSite{address: "https://wiki.test/"}
	read := func(want string) {
		t.Helper()
		refs, err := s.versionLinks(site, p, 0, 65)
		if err != nil || len(refs) != 1 || refs[0].kind != want {
			t.Fatal(refs, err)
		}
	}
	read("page")
	read("page")
	site.address = "https://elsewhere.test/"
	read("web")
	p.document = strings.Repeat("b", 64)
	p.HTML = `<p><span data-page-ref="99"></span></p>`
	read("page")
	for i := range 40 {
		p.ID = int64(i + 1)
		read("page")
	}
	if len(s.linkSources) == 0 || len(s.linkSources) > 16 {
		t.Fatal(len(s.linkSources))
	}
	p.document = strings.Repeat("c", 64)
	p.HTML = strings.Repeat(p.HTML, 1000)
	refs, err := s.versionLinks(site, p, 995, 65)
	if err != nil || len(refs) != 5 {
		t.Fatal(len(refs), err)
	}
}

func BenchmarkLinkCheckVersionLinks(b *testing.B) {
	p := Page{ID: 1, document: strings.Repeat("a", 64), HTML: strings.Repeat(`<p><a href="/?page=7">reference</a></p>`, 120)}
	for _, name := range []string{"parse", "cached"} {
		b.Run(name, func(b *testing.B) {
			s := &Server{}
			site := pageLinkSite{}
			b.ReportAllocs()
			for b.Loop() {
				if name == "parse" {
					s.linkSources = nil
				}
				refs, err := s.versionLinks(site, p, 0, 65)
				if err != nil || len(refs) != 65 {
					b.Fatal(len(refs), err)
				}
			}
		})
	}
}

func TestLinkCheckMalformedQueryScope(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	target := f.page(space.ID, 0, "target")
	outside := f.page(1, 0, "private target")
	source := f.page(space.ID, 0, "source")
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	html := fmt.Sprintf(`<p><a href="/?page=%d&amp;block=%%zz">first</a>
 <a href="/?page=%d&amp;block=%%zz">other</a>
 <a href="/?page=9999999&amp;block=%%zz">unknown</a>
 <a href="https://example.invalid/?q=%%zz">external</a></p>`, target.ID, outside.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, &source)
	var got checkedLinks
	data := string(f.request(f.admin, "GET", path, 200, nil, &got))
	if len(got.Items) != 4 || strings.Contains(data, "private target") || strings.Contains(data, "example.invalid") || strings.Contains(data, "9999999") {
		t.Fatalf("%s from %s", data, source.HTML)
	}
	for i, reason := range []string{"missingAnchor", "unavailable", "unavailable", "invalidURL"} {
		item := got.Items[i]
		if item.Reason != reason || item.Kind != []string{"anchor", "anchor", "anchor", "web"}[i] {
			t.Fatal(data)
		}
	}
}

func TestLinkCheckCorruptDocumentStopsBatch(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	path := fmt.Sprintf("/api/spaces/%d/link-check?userId=1", space.ID)
	healthy := f.page(space.ID, 0, "next")
	corrupt := f.page(space.ID, 0, "corrupt")
	var version string
	if err := f.app.db.QueryRow("SELECT version FROM page_documents WHERE page_id=?", corrupt.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(f.app.documents, fmt.Sprint(corrupt.ID), version, "state.json")
	if err := os.WriteFile(filename, []byte(strings.Repeat(" ", linkBatchBytes)+"{"), 0600); err != nil {
		t.Fatal(err)
	}
	var first, second checkedLinks
	f.request(f.admin, "GET", path, 200, nil, &first)
	if first.Pages != 1 || len(first.Items) != 1 || first.Items[0].ID != corrupt.ID || first.Items[0].Reason != "unreadable" || first.Next == "" {
		t.Fatal(first)
	}
	f.request(f.admin, "GET", path+"&cursor="+first.Next, 200, nil, &second)
	if second.Pages != 1 || len(second.Items) != 0 || second.Next != "" {
		t.Fatal(second)
	}
	// A decode failure while resolving a target must also stop further file reads.
	source := f.page(space.ID, 0, "source")
	html := fmt.Sprintf(`<p><a href="/?page=%d&amp;block=kb-0123456789abcdef0123456789abcdef">corrupt</a><a href="/?page=%d&amp;block=kb-0123456789abcdef0123456789abcdef">healthy</a></p>`, corrupt.ID, healthy.ID)
	f.request(f.admin, "PUT", source.api(), 200, saveInput{Title: source.Title, HTML: html}, nil)
	var partial checkedLinks
	f.request(f.admin, "GET", path, 200, nil, &partial)
	if partial.Pages != 0 || partial.References != 1 || len(partial.Items) != 1 || partial.Items[0].Reason != "unavailable" || partial.Next == "" {
		t.Fatal(partial)
	}
}
