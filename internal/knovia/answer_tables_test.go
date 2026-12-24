package knovia

import (
	"fmt"
	"strings"
	"testing"
)

const fileSystemTable = `<h2>文件系统说明</h2><table>
<tr><th><p>模式</p></th><th><p>说明文本</p></th></tr>
<tr><td><p>ext4</p></td><td><p>采用日志机制，支持大容量存储的文件格式。</p></td></tr>
<tr><td><p>BTRFS</p></td><td><p>支持高效快照功能。</p></td></tr></table>`

const fileSystemQuote = "文件系统说明\n模式 | 说明文本\next4 | 采用日志机制，支持大容量存储的文件格式。\nBTRFS | 支持高效快照功能。"

func TestEmbeddingTableQuestion(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "磁盘格式化")
	html := `<h2>磁盘模式说明</h2><table><tr><th><p>模式</p></th></tr><tr><td><p>RAID0</p></td></tr></table>` + fileSystemTable
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, Revision: p.Revision, Epoch: p.Epoch, HTML: html, Body: "磁盘模式说明 模式 RAID0 文件系统说明 模式 说明文本 ext4 采用日志机制，支持大容量存储的文件格式。 BTRFS 支持高效快照功能。"}, &p)
	withLocalAnswers(f, func(prompt answerPrompt) string {
		hit := 0
		for _, src := range prompt.Sources {
			if src.Text == fileSystemQuote {
				if hit != 0 {
					t.Error("repeated an entire table in the prompt")
				}
				hit = src.ID
			}
		}
		if hit == 0 {
			return `{"status":"unknown","ids":[]}`
		}
		return fmt.Sprintf(`{"status":"answer","ids":[%d]}`, hit)
	})
	model := setupVectorMock(f, "local", 0)
	saveAnswers(f, f.admin, 1, true)
	approveIndex(f, false, p.ID)
	waitIndex(f, "done", 1)
	// Restrict semantic hits to the original single-cell index key. No table
	// context was sent to the embedding service or needs to be reindexed.
	key := digest(p.Title + "\next4")
	if _, err := f.app.db.Exec("DELETE FROM embedding_parts WHERE part<>?", key); err != nil {
		t.Fatal(err)
	}
	before := model.requests.Load()
	for i, question := range []string{"磁盘支持哪些格式", "Can I use snapshots?", "支持哪些文件格式"} {
		if i == 2 {
			model.fail.Store(true) // lexical fallback only
		}
		var out answerResult
		in := map[string]any{"user": 1, "space": 1, "question": question}
		f.request(f.admin, "POST", askEndpoint, 200, in, &out)
		if out.Status != "answer" || len(out.Citations) != 1 || out.Citations[0].Quote != fileSystemQuote || out.Citations[0].ID != p.ID || !blockID.MatchString(out.Citations[0].Block) {
			t.Fatalf("%s: %+v", question, out)
		}
		var replay struct{ Result answerResult }
		f.request(f.admin, "GET", fmt.Sprintf("%s/%d", answerHistoryURL, out.HistoryID), 200, nil, &replay)
		if len(replay.Result.Citations) != 1 || replay.Result.Citations[0].Quote != fileSystemQuote || replay.Result.Citations[0].Block != out.Citations[0].Block {
			t.Fatalf("history of %q: %+v", question, replay)
		}
	}
	if model.requests.Load() != before+3 {
		t.Fatal("unexpected number of embedding requests", before, model.requests.Load())
	}
}

func TestAnswerTableRowContext(t *testing.T) {
	src := answerSource{answerPageStamp: answerPageStamp{ID: 1, Title: "存储"}}
	long := strings.Repeat("例", 500)
	doc := `<p>前文</p><h2>格式</h2>
<table><tr><th><p>名称</p></th><th><p>说明</p></th></tr>
<tr><td><p>文档</p></td><td><p>` + long + `</p></td></tr>
<tr><td><p>硬盘</p></td><td><p>目标描述</p><p>备注</p></td></tr></table>
<p>后文</p>` + fileSystemTable
	chunks := collectPagePassages(src, nil, doc, true)
	seen := map[string]string{}
	for _, c := range chunks {
		if embeddingText(c) != "存储\n"+c.Quote {
			t.Fatal("changed the stored embedding input", c)
		}
		seen[c.Quote] = c.withContext().Quote
	}
	for text, expected := range map[string]string{
		"前文": "前文", "后文": "后文", "ext4": fileSystemQuote, "文件系统说明": fileSystemQuote,
		"目标描述": "格式\n名称 | 说明\n硬盘 | 目标描述 备注", "硬盘": "格式\n名称 | 说明\n硬盘 | 目标描述 备注",
		strings.Repeat("例", 320): strings.Repeat("例", 320),
	} {
		if seen[text] != expected {
			t.Errorf("unexpected context for %q: %q", text, seen[text])
		}
	}
}
