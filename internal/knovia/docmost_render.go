package knovia

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"path"
	"strings"
)

type docmostNode struct {
	Type    string
	Text    string
	Attrs   docmostRow
	Content []docmostNode
	Marks   []docmostNode
}

var docmostTags = map[string]string{
	"paragraph": "p", "blockquote": "blockquote", "bulletList": "ul", "orderedList": "ol",
	"listItem": "li", "taskList": "ul", "taskItem": "li", "table": "table",
	"tableRow": "tr", "tableCell": "td", "tableHeader": "th", "details": "details",
	"detailsSummary": "summary", "detailsContent": "div",
}
var docmostMarks = map[string]string{"bold": "strong", "italic": "em", "strike": "s", "underline": "u", "code": "code", "highlight": "mark", "superscript": "sup", "subscript": "sub"}

func (m *docmostImporter) html(raw json.RawMessage, page int64) string {
	var node docmostNode
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if err := json.Unmarshal(raw, &node); err != nil || node.Type == "" {
		m.report.UnsupportedNodes["invalid content"]++
		return ""
	}
	var out strings.Builder
	m.render(node, page, &out)
	return m.s.clean.Sanitize(out.String())
}

func (m *docmostImporter) render(n docmostNode, page int64, out *strings.Builder) {
	write := func(s string) { out.WriteString(s) }
	if n.Type == "text" {
		text := html.EscapeString(n.Text)
		for _, mark := range n.Marks {
			if tag := docmostMarks[mark.Type]; tag != "" {
				text = "<" + tag + ">" + text + "</" + tag + ">"
			} else if mark.Type == "link" {
				text = `<a href="` + html.EscapeString(m.link(mark.Attrs.str("href"), page)) + `">` + text + "</a>"
			} else {
				m.report.UnsupportedNodes["mark:"+mark.Type]++
			}
		}
		write(text)
		return
	}
	switch n.Type {
	case "hardBreak":
		write("<br>")
		return
	case "mathInline":
		write("<code>$" + html.EscapeString(n.Attrs.str("text")) + "$</code>")
		return
	case "horizontalRule":
		write("<hr>")
		return
	case "mention":
		label := n.Attrs.str("label")
		if label == "" {
			label = n.Attrs.str("id")
		}
		if id := m.pageLinks[n.Attrs.str("entityId")]; id != 0 {
			write(fmt.Sprintf(`<a href="/?page=%d">%s</a>`, id, html.EscapeString(label)))
		} else {
			write(html.EscapeString(label))
		}
		return
	case "image", "attachment", "file", "video", "audio", "pdf", "drawio", "excalidraw", "diagram":
		label := n.Attrs.str("alt")
		if label == "" {
			label = n.Attrs.str("name")
		}
		if label == "" {
			label = n.Type
		}
		raw := n.Attrs.str("src")
		if raw == "" {
			raw = n.Attrs.str("url")
		}
		linked := m.link(raw, page)
		for _, key := range []string{"attachmentId", "id", "fileId"} {
			if f := m.files[n.Attrs.str(key)]; f.page == page {
				linked = "/files/" + f.id
				break
			}
		}
		safe := html.EscapeString(linked)
		switch {
		case linked == "":
			m.report.UnsupportedNodes["unresolved:"+n.Type]++
			write(html.EscapeString(label))
		case n.Type == "image":
			write(`<img src="` + safe + `" alt="` + html.EscapeString(label) + `">`)
		default:
			write(`<a href="` + safe + `">` + html.EscapeString(label) + `</a>`)
		}
		return
	}
	tag := docmostTags[n.Type]
	attrs := ""
	switch n.Type {
	case "doc":
	case "heading":
		var level int
		_ = json.Unmarshal(n.Attrs["level"], &level)
		if level < 1 || level > 6 {
			level = 2
		}
		tag = fmt.Sprintf("h%d", level)
	case "codeBlock":
		write(`<pre><code data-language="` + html.EscapeString(n.Attrs.str("language")) + `">`)
		for _, child := range n.Content {
			m.render(child, page, out)
		}
		write("</code></pre>")
		return
	case "tableCell", "tableHeader":
		for _, attribute := range []string{"colspan", "rowspan"} {
			var count int
			if json.Unmarshal(n.Attrs[attribute], &count) == nil && count > 1 && count <= 1000 {
				attrs += fmt.Sprintf(` %s="%d"`, attribute, count)
			}
		}
	case "taskList":
		attrs = ` data-type="taskList"`
	case "taskItem":
		attrs = ` data-type="taskItem" data-checked="false"`
		if string(n.Attrs["checked"]) == "true" {
			attrs = ` data-type="taskItem" data-checked="true"`
		}
	default:
		if tag == "" {
			m.report.UnsupportedNodes[n.Type]++
		}
	}
	if tag != "" {
		write("<" + tag + attrs + ">")
	}
	for _, child := range n.Content {
		m.render(child, page, out)
	}
	if tag != "" {
		write("</" + tag + ">")
	}
}

func (m *docmostImporter) link(raw string, page int64) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Host != "" && !strings.EqualFold(u.Host, m.sourceHost) {
		return raw
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return raw
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, part := range parts {
		if part == "files" && i+1 < len(parts) {
			if f := m.files[parts[i+1]]; f.page == page {
				return "/files/" + f.id
			}
		}
		if part == "p" && i+1 < len(parts) {
			key := parts[i+1]
			id := m.pageLinks[key]
			if id == 0 {
				id = m.pageLinks[key[strings.LastIndex(key, "-")+1:]]
			}
			if id != 0 {
				result := url.URL{Path: "/", RawQuery: fmt.Sprintf("page=%d", id), Fragment: u.Fragment}
				return result.String()
			}
		}
	}
	if f := m.files[strings.TrimPrefix(path.Clean(u.Path), "/")]; f.page == page {
		return "/files/" + f.id
	}
	return raw
}
