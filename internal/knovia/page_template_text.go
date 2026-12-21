package knovia

import (
	"html"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

type pageTemplateField struct {
	Label    string `json:"label"`
	Default  string `json:"default"`
	Limit    int    `json:"limit"`
	Required bool   `json:"required"`
}

type pageTemplateText struct {
	Name   string              `json:"name"`
	Title  string              `json:"title"`
	Body   string              `json:"body"`
	Fields []pageTemplateField `json:"fields"`
	Rich   bool                `json:"rich,omitempty"`
	Source int64               `json:"source,omitempty"`
}

var invalidTemplateText = problem{400, "请检查模板名称、标题、正文和变量标记"}
var invalidTemplateField = problem{400, "请检查变量名称、必填项、默认值和长度限制"}
var templateLabel = regexp.MustCompile(`^[\pL\pN_][\pL\pM\pN_ -]{0,31}$`)

func templateDate(issued time.Time) string {
	return issued.In(time.FixedZone("UTC+8", 8*3600)).Format(time.DateOnly)
}

func templateLine(value string, limit int) bool {
	return utf8.RuneCountInString(value) <= limit && strings.IndexFunc(value, unicode.IsControl) < 0 && !attachmentPath.MatchString(value)
}

// Only author-written markers are parsed. Substitutions are literal, including
// Markdown punctuation. No user value can select a tag or start another pass.
func expandTemplate(text string, values map[string]string) (string, error) {
	var out strings.Builder
	for {
		i := strings.IndexAny(text, "{}")
		if i < 0 {
			out.WriteString(text)
			return out.String(), nil
		}
		if !strings.HasPrefix(text[i:], "{{") {
			return "", invalidTemplateText
		}
		key, rest, closed := strings.Cut(text[i+2:], "}}")
		value, ok := values[key]
		if !closed || !ok || out.Len() > 128<<10 {
			return "", invalidTemplateText
		}
		out.WriteString(text[:i])
		out.WriteString(value)
		text = rest
	}
}

func automaticTemplateValues(user, space, date string) map[string]string {
	return map[string]string{"date": date, "日期": date, "user": user, "当前用户": user, "目前使用者": user, "space": space, "空间名称": space, "空間名稱": space}
}

func (d pageTemplateText) render(user, space, date string, supplied map[string]string, sample bool) (templateNode, error) {
	page := templateNode{parent: -1, rich: d.Rich, source: d.Source}
	if d.Name == "" || !templateLine(d.Name, 80) || d.Title == "" || !templateLine(d.Title, 240) || utf8.RuneCountInString(d.Body) > 16000 ||
		strings.IndexFunc(d.Body, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }) >= 0 {
		return page, invalidTemplateText
	}
	if len(d.Fields) > 12 || len(supplied) > len(d.Fields) {
		return page, invalidTemplateField
	}
	values := automaticTemplateValues(user, space, date)
	provided := 0
	for _, field := range d.Fields {
		key := field.Label
		_, exists := values[key]
		if exists || !templateLabel.MatchString(key) || strings.TrimSpace(key) != key || field.Limit < 1 || field.Limit > 200 || !templateLine(field.Default, field.Limit) || strings.ContainsAny(field.Default, "{}") {
			return page, invalidTemplateField
		}
		value, ok := supplied[key]
		if ok {
			provided++
		} else {
			value = field.Default
		}
		value = strings.TrimSpace(value)
		if !templateLine(value, field.Limit) || strings.ContainsAny(value, "{}") {
			return page, invalidTemplateField
		}
		if field.Required && value == "" {
			if !sample {
				return page, invalidTemplateField
			}
			value = key
		}
		values[key] = value
	}
	if provided != len(supplied) {
		return page, invalidTemplateField
	}
	title, err := expandTemplate(d.Title, values)
	page.Title = strings.TrimSpace(title)
	if err != nil || page.Title == "" || !templateLine(page.Title, 240) || strings.Contains(page.Title, "{{") || strings.Contains(page.Title, "}}") {
		return page, invalidTemplateText
	}
	if d.Rich {
		page.HTML, err = richTemplateHTML(d.Body, pageLinkSite{}, values)
		// Standalone starters must remain self-contained even if never bound
		// to an initial page when the workspace package is published.
		if d.Source == 0 && (len(attachmentIDs(page.HTML)) > 0 || len(indexedPageLinks(page.HTML)) > 0) {
			return page, invalidRichTemplate
		}
		if err == nil {
			page.HTML, err = materializeCopyBlocks(Page{ID: d.Source, HTML: page.HTML})
		}
		return page, err
	}
	var body strings.Builder
	list := false
	for line := range strings.SplitSeq(d.Body, "\n") {
		tag := "p"
		switch {
		case strings.HasPrefix(line, "# "):
			tag, line = "h1", line[2:]
		case strings.HasPrefix(line, "## "):
			tag, line = "h2", line[3:]
		case strings.HasPrefix(line, "### "):
			tag, line = "h3", line[4:]
		case strings.HasPrefix(line, "- "):
			tag, line = "li", line[2:]
		}
		if list && tag != "li" {
			body.WriteString("</ul>")
		}
		if !list && tag == "li" {
			body.WriteString("<ul>")
		}
		list = tag == "li"
		text, err := expandTemplate(line, values)
		if err != nil || strings.Contains(text, "{{") || strings.Contains(text, "}}") {
			return page, invalidTemplateText
		}
		if list {
			body.WriteString("<li>")
			tag = "p"
		}
		body.WriteString("<" + tag + ">" + html.EscapeString(text) + "</" + tag + ">")
		if list {
			body.WriteString("</li>")
		}
		if body.Len() > 128<<10 {
			return page, invalidTemplateText
		}
	}
	if list {
		body.WriteString("</ul>")
	}
	// The attachment index also retains literal paths in text nodes.
	// Check the full expansion, including paths split across markers.
	if attachmentPath.MatchString(body.String()) {
		return page, invalidTemplateText
	}
	page.HTML = body.String()
	return page, nil
}

// Save-as accepts a narrow set of text blocks from the formal server document.
// Reject links, mentions, embeds and other rich nodes, even if their fallback
// text looks innocuous. Attributes, document state and file IDs never transfer.
func templateSourceText(source string) (string, error) {
	invalid := problem{400, "仅可另存纯文本页面，请移除链接、附件和嵌入内容"}
	// Tiptap emits a checkbox and an empty decoration before the task
	// paragraph. Strip only this exact wrapper. The text-only policy still
	// validates all children, including links, mentions and embedded content.
	if strings.Contains(source, "taskItem") && strings.Contains(source, "<input") {
		var err error
		source, err = rewritePageTree(source, func(root *xhtml.Node) (bool, error) {
			var wrappers []*xhtml.Node
			for li := range root.Descendants() {
				if li.Data != "li" || shareAttr(li, "data-type") != "taskItem" {
					continue
				}
				box := li.FirstChild
				if box == nil || box.Data != "input" || shareAttr(box, "type") != "checkbox" {
					continue
				}
				span := box.NextSibling
				if span == nil || span.Data != "span" || span.FirstChild != nil || len(span.Attr) != 0 {
					continue
				}
				container := span.NextSibling
				if container != nil && container.Data == "div" && len(container.Attr) == 0 && container.NextSibling == nil {
					wrappers = append(wrappers, li)
				}
			}
			for _, li := range wrappers {
				li.RemoveChild(li.FirstChild)
				li.RemoveChild(li.FirstChild)
				content := li.FirstChild
				li.RemoveChild(content)
				for content.FirstChild != nil {
					child := content.FirstChild
					content.RemoveChild(child)
					li.AppendChild(child)
				}
			}
			return len(wrappers) > 0, nil
		})
		if err != nil {
			return "", invalid
		}
	}
	z := xhtml.NewTokenizer(strings.NewReader(source))
	var out strings.Builder
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			if z.Err() != io.EOF || attachmentPath.MatchString(out.String()) {
				return "", invalid
			}
			return strings.TrimSpace(out.String()), nil
		case xhtml.TextToken:
			out.Write(z.Text())
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			raw, _ := z.TagName()
			switch string(raw) {
			case "h1":
				out.WriteString("# ")
			case "h2":
				out.WriteString("## ")
			case "h3":
				out.WriteString("### ")
			case "li":
				out.WriteString("- ")
			case "br":
				out.WriteByte('\n')
			case "ul", "ol", "p", "strong", "b", "em", "i", "s", "u", "code":
			default:
				return "", invalid
			}
		case xhtml.EndTagToken:
			raw, _ := z.TagName()
			switch string(raw) {
			case "li":
				if !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
			case "h1", "h2", "h3", "p":
				out.WriteByte('\n')
			}
		default:
			return "", invalid
		}
		if out.Len() > 64000 {
			return "", invalidTemplateText
		}
	}
}
