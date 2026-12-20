package knovia

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Depth is relative to this ordered list. Neither a destination page ID nor
// an arbitrary parent can enter the package. A binding replaces the body and
// supplies the default title. Only the draft retains the live reference.
type treeNode struct {
	Source         int64  `json:"source,omitempty"`
	MetadataSource int64  `json:"metadataSource,omitempty"`
	Rich           bool   `json:"rich,omitempty"`
	Depth          int    `json:"depth"`
	Optional       bool   `json:"optional,omitempty"`
	Title          string `json:"title"`
	Body           string `json:"body,omitempty"`
	Tags           string `json:"tags,omitempty"`
	PageID         int64  `json:"pageId,omitempty"`
	Version        int64  `json:"version,omitempty"`
	Starter        string `json:"starter,omitempty"`
}

type templateTree struct {
	Name   string              `json:"name"`
	Fields []pageTemplateField `json:"fields,omitempty"`
	Nodes  []treeNode          `json:"nodes"`
}

type starterTemplates struct {
	Pages       []pageTemplateText `json:"starterPages,omitempty"`
	Directories []templateTree     `json:"starterDirectories,omitempty"`
}

type treeDraft struct {
	templateTree
	starterTemplates
}

var invalidTree = problem{400, "请检查页面层级、必选根页和模板绑定"}
var staleBinding = problem{409, "绑定的页面模板已变化。请刷新页面模板版本，重新选择并保存草稿。"}

func (node treeNode) binding(tx *sql.Tx, space int64, starters map[string]pageTemplateText) (pageTemplateText, error) {
	var page pageTemplateText
	if node.Body != "" || node.Rich {
		return page, invalidTree
	}
	if node.Starter != "" {
		p, ok := starters[node.Starter]
		if !ok || node.PageID != 0 || node.Version != 0 {
			return page, invalidTree
		}
		return p, nil
	}
	if space <= 0 || node.PageID < 1 || node.Version < 1 {
		return page, invalidTree
	}
	var data string
	err := tx.QueryRow("SELECT published FROM page_templates WHERE space_id=? AND id=? AND version=?", space, node.PageID, node.Version).Scan(&data)
	if err == sql.ErrNoRows {
		return page, staleBinding
	}
	if err != nil {
		return page, err
	}
	err = json.Unmarshal([]byte(data), &page)
	return page, err
}

// Resolve all references before rendering, so a field on a bound child can
// be used on the root too. Two definitions must agree on limits and defaults.
func (tree templateTree) resolve(tx *sql.Tx, space int64, starters map[string]pageTemplateText, directory bool) (templateTree, error) {
	if len(tree.Nodes) == 0 || len(tree.Nodes) > 100 {
		return tree, invalidTree
	}
	tree.Nodes = slices.Clone(tree.Nodes)
	tree.Fields = slices.Clone(tree.Fields)
	previous := -1
	for i, n := range tree.Nodes {
		if n.Depth < 0 || n.Depth > 10 || n.Depth > previous+1 || directory && n.Depth == 0 && (i > 0 || n.Optional) {
			return tree, invalidTree
		}
		previous = n.Depth
		if n.MetadataSource != 0 || space == 0 && n.Source != 0 {
			return tree, invalidTree
		}
		n.Title = strings.TrimSpace(n.Title)
		if n.PageID != 0 || n.Version != 0 || n.Starter != "" {
			page, err := n.binding(tx, space, starters)
			if err != nil {
				return tree, err
			}
			for _, field := range page.Fields {
				if !slices.Contains(tree.Fields, field) {
					tree.Fields = append(tree.Fields, field)
				}
			}
			if n.Title == "" {
				n.Title = page.Title
			}
			// The captured title and tags still depend on the original page
			// even when a different template supplies the body.
			n.MetadataSource = n.Source
			n.Body, n.Rich, n.Source = page.Body, page.Rich, page.Source
			n.PageID, n.Version, n.Starter = 0, 0, ""
		}
		if !templateLine(n.Tags, 1000) || strings.ContainsAny(n.Tags, "{}") {
			return tree, invalidTree
		}
		tags := pageTags(n.Tags)
		for _, tag := range tags {
			if _, err := checkedPageTag(tag, false); err != nil {
				return tree, err
			}
		}
		n.Tags = strings.Join(tags, ",")
		tree.Nodes[i] = n
	}
	return tree, nil
}

func (tree templateTree) render(user, space, date string, c templateCommand, sample bool) ([]templateNode, error) {
	skipped := map[int]bool{}
	for _, key := range c.Skip {
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || i >= len(tree.Nodes) || strconv.Itoa(i) != key || !tree.Nodes[i].Optional || skipped[i] {
			return nil, invalidTree
		}
		skipped[i] = true
	}
	var pages []templateNode
	parents := []int{-1}
	skipDepth := -1
	for i, n := range tree.Nodes {
		if skipDepth >= 0 && n.Depth > skipDepth {
			continue
		}
		skipDepth = -1
		if skipped[i] {
			skipDepth = n.Depth
			continue
		}
		if n.Depth < 0 || n.Depth >= len(parents) {
			return nil, invalidTree
		}
		text := pageTemplateText{Name: tree.Name, Title: n.Title, Body: n.Body, Fields: tree.Fields, Source: n.Source, Rich: n.Rich}
		page, err := text.render(user, space, date, c.Values, sample)
		if err != nil {
			return nil, err
		}
		if i == 0 && c.directory() && c.Name != "" {
			page.Title = c.Name
		}
		page.metadataSource = n.MetadataSource
		page.Depth, page.parent, page.Tags = n.Depth, parents[n.Depth], n.Tags
		parents = append(parents[:n.Depth+1], len(pages))
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		return nil, invalidTree
	}
	return pages, nil
}

// Workspace packages can reference only their own inline starter pages.
// They never look up content in an existing space. Directory starters cannot
// hold another package, so the dependency graph is acyclic by construction.
func (d starterTemplates) validate(tx *sql.Tx, u User, name, date string, size int) (map[string]pageTemplateText, error) {
	if len(d.Pages)+len(d.Directories) > 100 || size+len(d.Pages) > 100 {
		return nil, invalidTree
	}
	starters := map[string]pageTemplateText{}
	for _, p := range d.Pages {
		if _, ok := starters[p.Name]; ok || p.Source != 0 || p.Name != strings.TrimSpace(p.Name) {
			return nil, invalidTree
		}
		if _, err := p.render(u.Name, name, date, nil, true); err != nil {
			return nil, err
		}
		starters[p.Name] = p
	}
	size += len(d.Pages)
	seen := map[string]bool{}
	for _, dir := range d.Directories {
		size += len(dir.Nodes)
		if size > 100 || seen[dir.Name] || dir.Name != strings.TrimSpace(dir.Name) {
			return nil, invalidTree
		}
		seen[dir.Name] = true
		resolved, err := dir.resolve(tx, 0, starters, true)
		if err != nil {
			return nil, err
		}
		if _, err = resolved.render(u.Name, name, date, templateCommand{}, true); err != nil {
			return nil, err
		}
	}
	return starters, nil
}

func (d treeDraft) compile(tx *sql.Tx, u User, space int64, name, date string) (treeDraft, templatePlan, error) {
	var plan templatePlan
	if space != 0 && len(d.Pages)+len(d.Directories) > 0 {
		return d, plan, invalidTree
	}
	starters, err := d.starterTemplates.validate(tx, u, name, date, len(d.Nodes))
	if err != nil {
		return d, plan, err
	}
	tree, err := d.resolve(tx, space, starters, space != 0)
	if err != nil {
		return d, plan, err
	}
	d.templateTree = tree
	plan.Pages, err = tree.render(u.Name, name, date, templateCommand{}, true)
	if err != nil {
		return d, plan, err
	}
	plan.addStarters(d.starterTemplates)

	return d, plan, nil
}

func (plan *templatePlan) addStarters(starters starterTemplates) {
	plan.starters = starters
	for _, p := range starters.Pages {
		plan.StarterPages = append(plan.StarterPages, p.Name)
	}
	for _, dir := range starters.Directories {
		plan.StarterDirectories = append(plan.StarterDirectories, dir.Name)
	}
}

func (s *Server) installStarters(tx *sql.Tx, u User, space int64, starters starterTemplates) error {
	pages := map[string]pageTemplateRecord{}
	for _, p := range starters.Pages {
		draft, err := s.changePageTemplate(tx, nil, u, space, templateChange{Action: "draft", Draft: &p})
		if err != nil {
			return err
		}
		published, err := s.changePageTemplate(tx, nil, u, space, templateChange{Action: "publish", ID: draft.ID, Revision: draft.Revision})
		if err != nil {
			return err
		}
		pages[p.Name] = published
	}
	for _, tree := range starters.Directories {
		for i, node := range tree.Nodes {
			if node.Starter == "" {
				continue
			}
			p, ok := pages[node.Starter]
			if !ok {
				return invalidTree
			}
			node.PageID, node.Version, node.Starter = p.ID, p.Version, ""
			tree.Nodes[i] = node
		}
		draft, err := s.changeTreeTemplate(tx, nil, u, space, treeChange{Action: "draft", Draft: &treeDraft{templateTree: tree}})
		if err != nil {
			return err
		}
		if _, err = s.changeTreeTemplate(tx, nil, u, space, treeChange{Action: "publish", ID: draft.ID, Revision: draft.Revision}); err != nil {
			return err
		}
	}
	return nil
}

func opsStarters(u User) starterTemplates {
	tr := u.lang.text
	label := tr("系统名称")
	fields := []pageTemplateField{{Label: label, Limit: 100, Required: true}}
	marker := "{{" + label + "}}"
	header := "{{space}} · {{user}} · {{date}}\n" + marker
	starters := starterTemplates{}
	for _, def := range [][]string{{"故障复盘", "故障基本信息", "故障现象", "处理过程", "原因分析", "后续改进"}, {"巡检记录", "检查项目", "处理结果", "备注"}} {
		p := pageTemplateText{Name: tr(def[0]), Title: "{{date}} - " + marker + " " + tr(def[0]), Body: header, Fields: fields}
		for _, section := range def[1:] {
			p.Body += "\n## " + tr(section) + "\n"
		}
		starters.Pages = append(starters.Pages, p)
	}
	dir := templateTree{Name: tr("系统上线"), Fields: fields, Nodes: []treeNode{{Title: marker + " " + tr("系统上线"), Body: header}}}
	for _, title := range []string{"项目概述", "上线准备", "部署步骤", "回退方案", "上线验证"} {
		dir.Nodes = append(dir.Nodes, treeNode{Title: tr(title), Depth: 1, Body: "## " + tr("检查项目") + "\n\n## " + tr("执行记录")})
	}
	starters.Directories = []templateTree{dir}
	return starters
}
