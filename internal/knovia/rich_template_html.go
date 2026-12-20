package knovia

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var invalidRichTemplate = problem{400, "模板含不支持的格式、提及、嵌入或链接。仅可引用模板内的页面、段落和正式附件。"}
var missingTemplateTarget = problem{400, "模板内的链接缺少目标页面或段落，请恢复分支或移除链接"}

// Go through the parsed tree once. Values never participate in parsing HTML,
// attributes, identifiers or references. Capture also normalizes local routes.
func richTemplateHTML(body string, site pageLinkSite, values map[string]string) (string, error) {
	var text strings.Builder
	result, err := rewritePageTree(body, func(root *html.Node) (bool, error) {
		for n := range root.Descendants() {
			switch n.Type {
			case html.TextNode:
				if values != nil {
					value, err := expandTemplate(n.Data, values)
					if err != nil || strings.Contains(value, "{{") || strings.Contains(value, "}}") {
						return false, invalidTemplateText
					}
					n.Data = value
				}
				text.WriteString(n.Data)
				if text.Len() > 128<<10 {
					return false, invalidTemplateText
				}
			case html.ElementNode:
				if err := templateElement(n, site); err != nil {
					return false, err
				}
			default:
				return false, invalidRichTemplate
			}
		}
		if attachmentPath.MatchString(text.String()) {
			return false, invalidRichTemplate
		}
		return true, nil
	})
	if len(result) > 128<<10 {
		return "", invalidTemplateText
	}
	return result, err
}

func templateElement(n *html.Node, site pageLinkSite) error {
	if n.Namespace != "" {
		return invalidRichTemplate
	}
	switch n.Data {
	case "p", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "hr", "br", "strong", "b", "em", "i", "u", "s", "del", "code", "pre",
		"ul", "ol", "li", "table", "thead", "tbody", "tfoot", "tr", "td", "th", "colgroup", "col", "a", "img":
	case "span":
		if shareAttr(n, "data-page-ref") != "" && n.FirstChild != nil {
			return invalidRichTemplate
		}
	case "label", "div":
		if shareAttr(n.Parent, "data-type") != "taskItem" {
			return invalidRichTemplate
		}
	case "input":
		parent := n.Parent
		if parent.Data == "label" {
			parent = parent.Parent
		}
		if shareAttr(parent, "data-type") != "taskItem" || shareAttr(n, "type") != "checkbox" {
			return invalidRichTemplate
		}
	default:
		return invalidRichTemplate
	}
	attrs := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Namespace != "" || strings.ContainsAny(a.Val, "{}") || attachmentPath.MatchString(a.Val) && a.Key != "href" && a.Key != "src" {
			return invalidRichTemplate
		}
		switch a.Key {
		case "class", "id", "rel", "target", "checked", "data-checked", "disabled":
			continue
		case "data-knovia-block", "data-knovia-merged":
			if n.Data != "p" && !(len(n.Data) == 2 && n.Data[0] == 'h' && n.Data[1] >= '1' && n.Data[1] <= '6') ||
				a.Key == "data-knovia-block" && !blockID.MatchString(a.Val) || a.Key == "data-knovia-merged" && !mergedIDs.MatchString(a.Val) {
				return invalidRichTemplate
			}
		case "type":
			if n.Data != "input" || a.Val != "checkbox" {
				return invalidRichTemplate
			}
		case "data-type":
			if !(n.Data == "ul" && a.Val == "taskList" || n.Data == "li" && a.Val == "taskItem" && shareAttr(n.Parent, "data-type") == "taskList") {
				return invalidRichTemplate
			}
		case "data-page-ref":
			if n.Data != "span" || parseID(a.Val) <= 0 || strconv.FormatInt(parseID(a.Val), 10) != a.Val {
				return invalidRichTemplate
			}
		case "href", "src":
			if !(n.Data == "a" && a.Key == "href" || n.Data == "img" && a.Key == "src") {
				return invalidRichTemplate
			}
			u, err := url.Parse(a.Val)
			if err != nil || u.Fragment != "" {
				return invalidRichTemplate
			}
			ref := site.linkReference(a.Val, n.Data == "a")
			if ref.malformed {
				return invalidRichTemplate
			}
			switch ref.kind {
			case "attachment":
				if u.RawQuery != "" {
					return invalidRichTemplate
				}
				a.Val = "/files/" + ref.file
			case "page", "anchor":
				if len(u.Query()["page"]) != 1 || len(u.Query()) > 1 && ref.anchor == "" || len(u.Query()) > 2 {
					return invalidRichTemplate
				}
				a.Val = fmt.Sprintf("/?page=%d", ref.page)
				if ref.anchor != "" {
					a.Val += "&block=" + ref.anchor
				}
			default:
				return invalidRichTemplate
			}
		case "rowspan", "colspan", "width", "height", "start", "span":
			i, err := strconv.Atoi(a.Val)
			if err != nil || i < 1 || i > 10000 {
				return invalidRichTemplate
			}
		case "alt", "title":
			if n.Data != "img" && n.Data != "a" {
				return invalidRichTemplate
			}
		default:
			return invalidRichTemplate
		}
		attrs = append(attrs, a)
	}
	n.Attr = attrs
	if n.Data == "a" && shareAttr(n, "href") == "" || n.Data == "img" && shareAttr(n, "src") == "" {
		return invalidRichTemplate
	}
	if shareAttr(n, "data-type") == "taskItem" {
		n.Attr = append(n.Attr, shareValue("data-checked", "false"))
	}
	if n.Data == "input" {
		n.Attr = append(n.Attr, shareValue("disabled", ""))
	}
	return nil
}

// A bound page can occur more than once. Its self-references always refer
// to that instance. Other references must resolve to a unique selected node.
func templateTargets(pages []templateNode) (map[int64]int, error) {
	targets := map[int64]int{}
	anchors := make([]map[string]bool, len(pages))
	for i, p := range pages {
		for _, source := range []int64{p.source, p.metadataSource} {
			if source == 0 {
				continue
			}
			if previous, dup := targets[source]; dup && previous != i {
				targets[source] = -1
			} else {
				targets[source] = i
			}
		}
		if !p.rich {
			continue
		}
		anchors[i] = map[string]bool{}
		z := html.NewTokenizer(strings.NewReader(p.HTML))
		for k := z.Next(); k != html.ErrorToken; k = z.Next() {
			if k != html.StartTagToken {
				continue
			}
			for _, a := range z.Token().Attr {
				if a.Key == "data-knovia-block" || a.Key == "data-knovia-merged" {
					for _, id := range strings.Fields(a.Val) {
						anchors[i][id] = true
					}
				}
			}
		}
	}
	for i, p := range pages {
		if !p.rich {
			continue
		}
		_, err := (pageLinkSite{}).rewrite(p.HTML, func(n *html.Node, id int64, automatic bool) (bool, error) {
			target, ok := targets[id]
			if id == p.source {
				target = i
			}
			if !ok || target < 0 {
				return false, missingTemplateTarget
			}
			if !automatic {
				ref := (pageLinkSite{}).linkReference(shareAttr(n, "href"), true)
				if ref.anchor != "" && !anchors[target][ref.anchor] {
					return false, missingTemplateTarget
				}
			}
			return false, nil
		})
		if err != nil {
			return nil, err
		}
	}
	return targets, nil
}

// Never render source links, load an image, or expose a source identity in
// an instance preview. Explicit link labels and resolved automatic titles remain.
func inertTemplateHTML(pages []templateNode, index int, targets map[int64]int) (string, error) {
	return rewritePageTree(pages[index].HTML, func(root *html.Node) (bool, error) {
		for n := range root.Descendants() {
			if n.Type != html.ElementNode {
				continue
			}
			switch n.Data {
			case "img":
				n.Data, n.Attr = "span", nil
				n.AppendChild(&html.Node{Type: html.TextNode, Data: "[▧]"})
			case "a":
				n.Data, n.Attr = "u", nil
			case "span":
				if id := parseID(shareAttr(n, "data-page-ref")); id > 0 {
					target := targets[id]
					if id == pages[index].source {
						target = index
					}
					n.Attr = nil
					n.AppendChild(&html.Node{Type: html.TextNode, Data: pages[target].Title})
				}
			default:
				attrs := n.Attr[:0]
				for _, a := range n.Attr {
					if !strings.HasPrefix(a.Key, "data-knovia-") {
						attrs = append(attrs, a)
					}
				}
				n.Attr = attrs
			}
		}
		return true, nil
	})
}
