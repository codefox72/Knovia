package knovia

import "testing"

func TestReplacementSurvivesReinitializingYjs(t *testing.T) {
	for _, kind := range []string{"official", "draft"} {
		t.Run(kind, func(t *testing.T) {
			f := setupFixture(t)
			p := f.page(1, 0, "旧稿")
			path := p.api()
			if kind == "draft" {
				f.request(f.admin, "PUT", path+"/review", 200, map[string]any{"expectedSettingsRevision": 0, "enabled": true, "reviewer": 1}, nil)
				path += "/review/draft"
				f.request(f.admin, "POST", path, 201, nil, nil)
			}
			get := func() reviewDraftPage {
				var got reviewDraftPage
				f.request(f.admin, "GET", path, 200, nil, &got)
				return got
			}
			save := func(old reviewDraftPage, body, state string) reviewDraftPage {
				var got reviewDraftPage
				f.request(f.admin, "PUT", path, 200, map[string]any{"revision": old.Revision, "epoch": old.Epoch, "draftId": old.DraftID, "title": old.Title, "html": "<p>" + body + "</p>", "body": body, "state": state}, &got)
				return got
			}
			first := save(get(), "旧版", "AQ==")
			old := save(first, "最后一次协作", "Ag==")
			replaced := save(old, "替换", "")
			if replaced.Epoch != old.Epoch+1 || replaced.BlockSeed == "" || replaced.BlockSeed != get().BlockSeed {
				t.Errorf("replacement should start a new collaboration epoch with a stable seed: %+v", replaced)
			}
			if kind == "official" {
				var n int
				if err := f.app.db.QueryRow("SELECT count(*) FROM history WHERE page_id=? AND revision=?", p.ID, old.Revision).Scan(&n); err != nil || n != 1 {
					t.Errorf("missing last collaborative version: %d, %v", n, err)
				}
			}
			newer := save(replaced, "新版协作", "Aw==")
			if err := f.app.Close(); err != nil {
				t.Fatal(err)
			}
			f.start()
			current := get()
			if current.Epoch == old.Epoch || current.Epoch != replaced.Epoch || current.Epoch != newer.Epoch || current.State != "Aw==" || current.BlockSeed == "" {
				t.Fatal(current)
			}
		})
	}
}

func TestReplacementHTMLBasePreservedByRenameAndYjs(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "连续替换")
	save := func(content, state string) {
		t.Helper()
		var next Page
		f.request(f.admin, "PUT", p.api(), 200, saveInput{Revision: p.Revision, Title: p.Title, HTML: "<p>" + content + "</p>", State: state}, &next)
		p = next
	}
	save("初稿", "")
	first := p.HTMLBase
	save("替换稿", "")
	base := p.HTMLBase
	if first == 0 || base == first || p.Epoch != 0 {
		t.Fatal(first, p)
	}
	var renamed Page
	f.request(f.admin, "PATCH", p.api(), 200, map[string]string{"title": "改名"}, &renamed)
	p = renamed
	save("新编辑", "AQ==")
	if renamed.HTMLBase != base || p.HTMLBase != base {
		t.Fatal(renamed, p)
	}
	var conflict Page
	f.request(f.admin, "PUT", p.api(), 409, saveInput{Revision: first, Title: p.Title}, &conflict)
	if conflict.HTMLBase != base {
		t.Fatal(conflict)
	}
}
