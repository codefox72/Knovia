package knovia

import (
	"strings"
	"testing"
)

func TestSourceHTMLFormatting(t *testing.T) {
	f := setupFixture(t)
	source := `<details open=""><summary>概览</summary><p><font color="#336699">蓝</font><br><br><u>线</u><mark>重点</mark>H<sub>2</sub>O x<sup>2</sup></p><details><summary>更多</summary><p>正文</p></details></details>`
	clean, err := f.app.cleanPageHTML(source)
	if err != nil {
		t.Fatal(err)
	}
	got, err := exportSourceMarkdown(clean)
	if err != nil {
		t.Fatal(err)
	}
	want := `<details open>
<summary>概览</summary>

<font color="#336699">蓝</font><br><br><u>线</u><mark>重点</mark>H<sub>2</sub>O x<sup>2</sup>

<details>
<summary>更多</summary>

正文

</details>

</details>`
	if got != want {
		t.Fatalf("cleaned: %s\nsource: %q\nwant: %q", clean, got, want)
	}

	clean, err = f.app.cleanPageHTML(`<font color="red" onclick="alert(1)" style="font-size:30px">红</font><font color="url(x)">无效</font><details open="bad" ontoggle="bad"><summary>标题</summary></details>`)
	if err != nil || !strings.Contains(clean, `<font color="red">红</font>`) || strings.ContainsAny(clean, "()") || strings.Contains(clean, "bad") || strings.Contains(clean, "style") {
		t.Fatalf("unexpected formatting attributes: %s %v", clean, err)
	}
}
