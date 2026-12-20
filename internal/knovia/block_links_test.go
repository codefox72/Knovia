package knovia

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestBlockLinkScopeAndCollisionRepair(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "手册")
	outside := f.page(1, 0, "不可分享")
	id := "kb-0123456789abcdef0123456789abcdef"
	alias := "kb-11111111111111111111111111111111"
	body := fmt.Sprintf(`<h2 data-knovia-block="%[1]s" data-knovia-merged="%[2]s">重复</h2>
<p data-knovia-block="%[1]s">重复</p><p data-knovia-block="spoof">正文</p>
<span data-knovia-block="%[1]s">冒充</span>
<a href="/?page=%[3]d&amp;block=%[1]s&amp;notice=secret">同页</a>
<a href="/?page=%[4]d&amp;block=%[1]s">其他</a>`, id, alias, p.ID, outside.ID)
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: body}, &p)
	ids := regexp.MustCompile(`data-knovia-block="(kb-[a-f0-9]{32})"`)
	got := ids.FindAllStringSubmatch(p.HTML, -1)
	if len(got) != 2 || got[0][1] != id || got[1][1] == id || strings.Contains(p.HTML, "spoof") {
		t.Fatalf("bad block IDs %s", p.HTML)
	}
	record := testShare(f, f.admin, p, false, false)
	var response struct{ Page publicDocument }
	f.request(browser(t), "GET", "/api/public/"+record.Token, 200, nil, &response)
	projected := response.Page.HTML
	if !strings.Contains(projected, `href="/share/`+record.Token+`?block=`+id+`"`) || !strings.Contains(projected, alias) ||
		strings.Contains(projected, "secret") || strings.Contains(projected, "?page=") || len(ids.FindAllString(projected, -1)) != 2 {
		t.Fatalf("share lost block or leaked private link %s", projected)
	}
	var copy Page
	f.request(f.admin, "POST", p.api()+"/copy", 201, map[string]int{"space": 1}, &copy)
	f.request(f.admin, "GET", copy.api(), 200, nil, &copy)
	cloned := ids.FindAllStringSubmatch(copy.HTML, -1)
	if len(cloned) != 3 || cloned[2][1] == cloned[1][1] || cloned[0][1] == id || cloned[1][1] == got[1][1] || strings.Contains(copy.HTML, alias) ||
		!strings.Contains(copy.HTML, "block="+cloned[0][1]) {
		t.Fatalf("copy reused block identities or broke self-link %s", copy.HTML)
	}
}

func TestBlockAliasesCannotStealAnExistingTarget(t *testing.T) {
	f := setupFixture(t)
	first := "kb-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	second := "kb-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	body := fmt.Sprintf(`<p data-knovia-block="%s" data-knovia-merged="%s">first</p><p data-knovia-block="%s">second</p><p data-knovia-merged="%s">orphan</p>`, first, second, second, first)
	clean, err := f.app.cleanPageHTML(body)
	if err != nil || strings.Contains(clean, "data-knovia-merged") || !strings.Contains(clean, second+`">second`) {
		t.Fatalf("primary IDs should win over aliases: %s, %v", clean, err)
	}
}

func TestLegacyBlockLinkSurvivesRenameAndCopy(t *testing.T) {
	f := setupFixture(t)
	root := f.page(1, 0, "root")
	child := f.page(1, root.ID, "child")
	f.request(f.admin, "PUT", child.api(), 200, saveInput{Title: child.Title, HTML: "<p>target</p>"}, &child)
	f.request(f.admin, "GET", child.api(), 200, nil, &child)
	id := "kb-" + child.BlockSeed[:16] + "0000000100000000"
	initial := child.BlockSeed
	f.request(f.admin, "PATCH", child.api(), 200, map[string]string{"title": "renamed"}, nil)
	f.request(f.admin, "GET", child.api(), 200, nil, &child)
	if child.BlockSeed != initial {
		t.Errorf("rename invalidated link to unchanged paragraph")
	}
	link := fmt.Sprintf(`<p><a href="/?page=%d&amp;block=%s">reference</a></p>`, child.ID, id)
	f.request(f.admin, "PUT", root.api(), 200, saveInput{Title: root.Title, HTML: link}, nil)
	var copy Page
	f.request(f.admin, "POST", root.api()+"/copy", 201, map[string]int{"space": 1}, &copy)
	f.request(f.admin, "GET", copy.api(), 200, nil, &copy)
	var next Page
	if err := f.app.db.QueryRow("SELECT id FROM pages WHERE parent_id=?", copy.ID).Scan(&next.ID); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "GET", next.api(), 200, nil, &next)
	want := copiedBlockID(next.ID, id)
	if !strings.Contains(copy.HTML, "block="+want) || !strings.Contains(next.HTML, `data-knovia-block="`+want+`"`) {
		t.Fatalf("copy lost link %q, target %q", copy.HTML, next.HTML)
	}
}
