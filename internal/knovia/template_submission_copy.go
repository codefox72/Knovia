package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Read only a pinned publication. Published directory bindings have already
// been resolved. Re-reading child drafts here would change the submitted text.
func (s *Server) publishedSubmission(tx *sql.Tx, r *http.Request, u User, space int64, kind string, id, version int64) (templateTree, error) {
	var tree templateTree
	if id <= 0 || version <= 0 {
		return tree, invalidTemplate
	}
	var query string
	switch kind {
	case "page":
		query = "SELECT published FROM page_templates WHERE space_id=? AND id=? AND version=? AND disabled=0"
	case "directory":
		query = "SELECT published FROM tree_templates WHERE space_id=? AND id=? AND version=? AND disabled=0"
	default:
		return tree, invalidTemplate
	}
	var data string
	if err := tx.QueryRow(query, space, id, version).Scan(&data); err == sql.ErrNoRows {
		return tree, staleSubmission
	} else if err != nil {
		return tree, err
	}
	if kind == "page" {
		var p pageTemplateText
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			return tree, err
		}
		tree = templateTree{Name: p.Name, Fields: p.Fields, Nodes: []treeNode{{Source: p.Source, Rich: p.Rich, Title: p.Title, Body: p.Body}}}
	} else if err := json.Unmarshal([]byte(data), &tree); err != nil {
		return tree, err
	}
	if err := s.checkTreeSources(tx, u, space, tree.Nodes); err != nil {
		return tree, err
	}
	// Check live file ownership, download access and references even though the
	// copy itself is text only. The sample (including defaults) stays local.
	var name string
	if err := tx.QueryRow("SELECT name FROM active_spaces WHERE id=?", space).Scan(&name); err != nil {
		return tree, err
	}
	pages, err := tree.render(u.Name, name, templateDate(time.Now()), templateCommand{}, true)
	if err != nil {
		return tree, err
	}
	if err = s.prepareTemplate(tx, r, u, space, &templatePlan{Pages: pages}); err != nil {
		return tree, err
	}
	return tree, nil
}

// Strip whole links, including their text (often an original file or page
// name). Retain only visible text, headings and list structure. Never copy
// attributes, image alt text, task state, block IDs or automatic references.
func submissionText(body string) (string, error) {
	var out strings.Builder
	_, err := rewritePageTree(body, func(root *html.Node) (bool, error) {
		var visit func(*html.Node)
		visit = func(n *html.Node) {
			if n.Type == html.TextNode {
				out.WriteString(n.Data)
				return
			}
			switch n.Data {
			case "a", "img", "input", "label":
				return
			case "h1", "h2", "h3":
				out.WriteString(strings.Repeat("#", int(n.Data[1]-'0')) + " ")
			case "li":
				out.WriteString("- ")
			}
			for child := range n.ChildNodes() {
				visit(child)
			}
			switch n.Data {
			case "p", "li", "br", "pre", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "td", "th":
				if !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
			}
		}
		visit(root)
		return false, nil
	})
	return strings.TrimSpace(out.String()), err
}

var privateSubmission = problem{400, "请先移除姓名、空间名称、链接和私有标记，再提交副本"}
var privateSubmissionText = regexp.MustCompile(`(?i)@|＠|://|www\.|[?&](?:page|space|block)=|/(?:files|share|api|s)/|kb-[0-9a-f]{32}|<[/!a-z]|[\p{Cf}]`)

// Project onto the small set of properties shared by both starter kinds.
// Automatic placeholders stay literal until a new space uses the starter.
// Managers still need to check the resulting prose for private information.
func (tree templateTree) submissionCopy(tx *sql.Tx, u User, space int64, name string) (templateTree, error) {
	out := templateTree{Name: name}
	var origin string
	if err := tx.QueryRow("SELECT name FROM active_spaces WHERE id=?", space).Scan(&origin); err != nil {
		return out, err
	}
	markers := automaticTemplateValues("", "", "")
	for _, field := range tree.Fields {
		markers[field.Label] = field.Label
	}
	safe := func(text string) bool {
		text, err := expandTemplate(text, markers)
		if err != nil {
			return false
		}
		lower := strings.ToLower(text)
		return !privateSubmissionText.MatchString(text) && !strings.Contains(lower, strings.ToLower(origin)) && !strings.Contains(lower, strings.ToLower(u.Name))
	}
	if strings.ContainsAny(name, "{}") {
		return out, invalidTemplateText
	}
	if !safe(name) {
		return out, privateSubmission
	}

	for _, node := range tree.Nodes {
		body := node.Body
		if node.Rich {
			var err error
			body, err = submissionText(body)
			if err != nil {
				return out, err
			}
		}
		if !safe(node.Title) || !safe(body) {
			return out, privateSubmission
		}
		out.Nodes = append(out.Nodes, treeNode{Depth: node.Depth, Optional: node.Optional, Title: node.Title, Body: body})
	}
	for _, field := range tree.Fields {
		marker := "{{" + field.Label + "}}"
		for _, node := range out.Nodes {
			if strings.Contains(node.Title, marker) || strings.Contains(node.Body, marker) {
				out.Fields = append(out.Fields, pageTemplateField{Label: field.Label, Limit: field.Limit, Required: field.Required})
				break
			}
		}
	}
	if err := out.requireTitleFields(); err != nil {
		return out, err
	}
	if len(out.Nodes) >= 100 {
		return out, invalidTree
	}
	if _, err := out.resolve(tx, 0, nil, true); err != nil {
		return out, err
	}
	_, err := out.render("User", "Space", templateDate(time.Now()), templateCommand{}, true)
	return out, err
}

// Removing defaults must leave each title usable. First require fields that
// stand alone (even repeated), since they can also fill other titles.
func (tree *templateTree) requireTitleFields() error {
	values := automaticTemplateValues("User", "Space", "Date")
	for i, field := range tree.Fields {
		marker := "{{" + field.Label + "}}"
		for _, node := range tree.Nodes {
			if strings.TrimSpace(strings.ReplaceAll(node.Title, marker, "")) == "" {
				tree.Fields[i].Required = true
				break
			}
		}
		values[field.Label] = ""
		if tree.Fields[i].Required {
			values[field.Label] = field.Label
		}
	}

	// For a still-empty title, require only its first marker in title order.
	for _, node := range tree.Nodes {
		title, err := expandTemplate(node.Title, values)
		if err != nil {
			return err
		}
		if strings.TrimSpace(title) != "" {
			continue
		}
		raw := strings.TrimSpace(node.Title)
		for i, field := range tree.Fields {
			if strings.HasPrefix(raw, "{{"+field.Label+"}}") {
				tree.Fields[i].Required = true
				values[field.Label] = field.Label
				break
			}
		}
	}
	return nil
}
