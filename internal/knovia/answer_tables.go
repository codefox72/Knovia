package knovia

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Only collect blocks already accepted by the page visitor. Keep the original
// cell and block ID as the embedding input and citation identity.
type answerTables struct {
	nodes []*html.Node
	cells map[*html.Node][]answerCellBlock
}

type answerCellBlock struct {
	id, text string
}

func (t *answerTables) record(n *html.Node, block, text string) {
	var owner *html.Node
	if n.Data != "p" {
		// Associate a section title only with a table immediately following it.
		next := n.NextSibling
		for next != nil && next.Type == html.TextNode && strings.TrimSpace(next.Data) == "" {
			next = next.NextSibling
		}
		if next != nil && next.Type == html.ElementNode && next.Data == "table" {
			owner = next
		}
	}
	if owner == nil && len(t.nodes) != 0 {
		for parent := range n.Ancestors() {
			if parent.Data == "td" || parent.Data == "th" {
				owner = parent
				break
			}
		}
	}
	if owner == nil {
		return
	}
	if t.cells == nil {
		t.cells = make(map[*html.Node][]answerCellBlock)
	}
	t.cells[owner] = append(t.cells[owner], answerCellBlock{block, text})
}

type answerTableRow struct {
	text   string
	header bool
	blocks []string
}

func (t *answerTables) row(tr *html.Node) answerTableRow {
	row := answerTableRow{header: true}
	var cells []string
	for cell := range tr.ChildNodes() {
		if cell.Type != html.ElementNode || cell.Data != "td" && cell.Data != "th" {
			continue
		}
		row.header = row.header && cell.Data == "th"
		var parts []string
		for _, block := range t.cells[cell] {
			parts = append(parts, block.text)
			row.blocks = append(row.blocks, block.id)
		}
		cells = append(cells, strings.Join(parts, " "))
	}
	row.text = strings.Join(cells, " | ")
	return row
}

func (t *answerTables) excerpts(table *html.Node, byBlock map[string]string) {
	var heading answerCellBlock
	if titles := t.cells[table]; len(titles) != 0 {
		heading = titles[0]
		heading.text += "\n"
	}
	var rows []answerTableRow
	var lines []string
	for group := range table.ChildNodes() {
		if group.Data != "thead" && group.Data != "tbody" && group.Data != "tfoot" {
			continue
		}
		for tr := range group.ChildNodes() {
			if tr.Data == "tr" {
				if row := t.row(tr); len(row.blocks) != 0 {
					rows = append(rows, row)
					lines = append(lines, row.text)
				}
			}
		}
	}
	if len(rows) == 0 {
		return
	}
	// Short tables stay together. For larger ones, prefer the matching row
	// and its column labels. Fall back to the cell instead of clipping a hit.
	const limit = 320
	whole := heading.text + strings.Join(lines, "\n")
	if utf8.RuneCountInString(whole) > limit {
		whole = ""
	} else if heading.id != "" {
		byBlock[heading.id] = whole
	}
	prefix := heading.text
	if utf8.RuneCountInString(prefix) > limit {
		prefix = ""
	}
	for i, row := range rows {
		excerpt := whole
		if excerpt == "" {
			if utf8.RuneCountInString(row.text) > limit {
				continue
			}
			excerpt = prefix + row.text
			if utf8.RuneCountInString(excerpt) > limit {
				excerpt = row.text
			}
			if i == 0 && row.header {
				prefix = excerpt + "\n"
			}
		}
		for _, id := range row.blocks {
			byBlock[id] = excerpt
		}
	}
}

func (t *answerTables) expand(passages []answerCitation) {
	if len(t.nodes) == 0 || len(passages) == 0 {
		return
	}
	byBlock := make(map[string]string)
	for _, table := range t.nodes {
		t.excerpts(table, byBlock)
	}
	for i, c := range passages {
		if excerpt := byBlock[c.Block]; excerpt != "" && strings.Contains(excerpt, c.Quote) {
			passages[i].tableExcerpt = excerpt
		}
	}
}
