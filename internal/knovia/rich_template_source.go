package knovia

import (
	"database/sql"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var plainTemplateParagraph = regexp.MustCompile(`^<p(?: data-knovia-block="kb-[0-9a-f]{32}")?>[^<]*</p>$`)

// Capture never uses browser HTML, review drafts, history, assignments or
// collaboration state. Keep a reference for authorization, not a live binding.
func (s *Server) captureTemplate(tx *sql.Tx, r *http.Request, u User, space, root int64, directory bool) (treeDraft, templatePlan, error) {
	var d treeDraft
	var plan templatePlan
	if space <= 0 || root <= 0 {
		return d, plan, sql.ErrNoRows
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return d, plan, err
	}
	var visit func(int64, int) error
	visit = func(id int64, depth int) error {
		if depth > 10 || len(d.Nodes) >= 100 {
			return invalidTree
		}
		p, err := s.templateSource(tx, u, space, id)
		if err != nil {
			return err
		}
		if err = s.loadPage(&p); err != nil {
			return err
		}
		if attachmentPath.MatchString(p.Title) {
			return invalidTemplateText
		}
		if depth == 0 {
			d.Name = p.Title
		}
		body, err := materializeCopyBlocks(p)
		if err != nil {
			return err
		}
		body, err = richTemplateHTML(body, site, nil)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(body) > 16000 {
			return invalidTemplateText
		}
		d.Nodes = append(d.Nodes, treeNode{Depth: depth, Source: id, Title: p.Title, Tags: p.Tags, Rich: true, Body: body})
		plan.Pages = append(plan.Pages, templateNode{Title: p.Title, source: id, rich: true, HTML: body})
		if !directory {
			return nil
		}
		rows, err := tx.Query("SELECT id FROM pages WHERE parent_id=? AND deleted=0 ORDER BY sort,id LIMIT 101", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		var children []int64
		for rows.Next() {
			var child int64
			if err = rows.Scan(&child); err != nil {
				return err
			}
			children = append(children, child)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for _, child := range children {
			if err = visit(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err = visit(root, 0); err != nil {
		return d, plan, err
	}
	if err = s.prepareTemplate(tx, r, u, space, &plan); err != nil {
		return d, plan, err
	}
	return d, plan, nil
}

// A listing contains field defaults and branch titles, including optional
// ones. Check access before returning any of it or processing a skip list.
func (s *Server) checkTreeSources(tx *sql.Tx, u User, space int64, nodes []treeNode) error {
	for _, n := range nodes {
		if n.MetadataSource != 0 {
			if _, err := s.templateSource(tx, u, space, n.MetadataSource); err != nil {
				return err
			}
		}
		if n.Source == 0 {
			continue
		}
		p, err := s.templateSource(tx, u, space, n.Source)
		if err != nil {
			return err
		}
		if strings.Contains(n.Body, "/files/") && !p.Abilities.Has("download") {
			return sql.ErrNoRows
		}
	}
	return nil
}

func checkTemplateSelection(tx *sql.Tx, r *http.Request, u User, space, id, version int64, files bool) bool {
	q := r.URL.Query()
	if q.Get("selection") != strconv.FormatInt(id, 10) || q.Get("version") != strconv.FormatInt(version, 10) {
		return false
	}
	if q.Has("forSpace") {
		space = parseID(q.Get("forSpace"))
	}
	return !files || allowed(tx, u, parseID(q.Get("parent")), space, "upload")
}

func (s *Server) templateDestination(tx *sql.Tx, r *http.Request, u User, space int64) error {
	q := r.URL.Query()
	if q.Has("forSpace") {
		target := parseID(q.Get("forSpace"))
		if target < 1 || target == space || requireSpaceManagement(tx, u, space) != nil || requireSpaceManagement(tx, u, target) != nil {
			return sql.ErrNoRows
		}
		space = target
	}
	parent := parseID(q.Get("parent"))
	if q.Has("parent") && (parent < 0 || strconv.FormatInt(parent, 10) != q.Get("parent")) {
		return invalidTemplate
	}
	_, err := s.bulkTarget(tx, u, bulkDestination{Space: space, Parent: parent})
	return err
}
