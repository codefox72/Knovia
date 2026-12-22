package knovia

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type markdownChapter struct {
	title, anchor string
	parent        *markdownChapter
	level         int
	sections      map[string]string
}

func (c *markdownChapter) path() string {
	var parts []string
	for ; c != nil; c = c.parent {
		parts = append(parts, c.title)
	}
	slices.Reverse(parts)
	return strings.Join(parts, " › ")
}

func (s *Server) exportCombinedMarkdown(w http.ResponseWriter, r *http.Request, u User, unlock func()) error {
	ctx := r.Context()
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	root, err := s.live(tx, u, pageID(r), false)
	if err == nil && !root.Abilities.Has("export") {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	var manifest exportManifest
	lookup := newPageTitleLookup(tx, u, site)
	lookup.manifest = &manifest
	pages, err := s.combinedExportPages(tx, root, lookup)
	if err != nil {
		return err
	}
	files, err := s.collectExportAttachments(tx, u, pages, r.URL.Query().Get("attachments") == "1")
	if err != nil {
		return err
	}
	document, err := combinedMarkdown(ctx, pages, lookup, files)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	name := safeFilename(u.lang.pageTitle(root.Title))
	if files != nil && len(files.files) > 0 {
		manifest.files = files.files
		finish := func() error {
			if err := s.auditContentExport(r, u, root.Space, root.ID, pages, manifest); err != nil {
				return err
			}
			unlock()
			return nil
		}
		return serveExportZip(ctx, w, finish, name, func(archive *zip.Writer) error {
			entry, err := archive.Create(name + ".md")
			if err != nil {
				return err
			}
			if _, err = io.WriteString(entry, document); err != nil {
				return err
			}
			return files.write(ctx, archive, "")
		})
	}
	if err := s.auditContentExport(r, u, root.Space, root.ID, pages, manifest); err != nil {
		return err
	}
	unlock()
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".md"}))
	_, err = io.WriteString(w, document)
	return err
}

// Visit siblings in sidebar order, retaining the nearest readable parent while
// traversing hidden branches. Load formal document bodies only for visible pages.
func (s *Server) combinedExportPages(q reader, root Page, lookup *pageTitleLookup) ([]Page, error) {
	rows, err := q.Query(subtree+`SELECT p.id,coalesce(p.parent_id,0),p.title,p.html,p.epoch,p.revision,coalesce(d.version,'')
		FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
		WHERE p.id IN (SELECT id FROM tree) AND p.deleted=0 AND p.space_id=? ORDER BY p.sort,p.id`, root.ID, root.Space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	children := map[int64][]Page{}
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.Parent, &p.Title, &p.HTML, &p.Epoch, &p.Revision, &p.document); err != nil {
			return nil, err
		}
		p.Space = root.Space
		if p.ID != root.ID {
			children[p.Parent] = append(children[p.Parent], p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var pages []Page
	var visit func(Page, int64) error
	visit = func(p Page, parent int64) error {
		ops, _, err := memberAbilities(q, lookup.user, p.ID, root.Space)
		if err != nil {
			return err
		}
		if ops.Has("export") {
			if err := s.loadPage(&p); err != nil {
				return err
			}
			p.Title = lookup.user.lang.pageTitle(p.Title)
			p.Parent, p.Body, p.State = parent, "", ""
			pages = append(pages, p)
			lookup.titles[p.ID] = p.Title
			parent = p.ID
		} else {
			lookup.titles[p.ID] = ""
		}
		for _, child := range children[p.ID] {
			if err := visit(child, parent); err != nil {
				return err
			}
		}
		return nil
	}
	err = visit(root, 0)
	return pages, err
}

// Assign chapter and heading anchors before rendering links, including forward
// references and duplicate page titles. Only parsed HTML headings change level.
func combinedMarkdown(ctx context.Context, pages []Page, lookup *pageTitleLookup, files *exportAttachments) (string, error) {
	chapters := make(map[int64]*markdownChapter, len(pages))
	for _, page := range pages {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		c := &markdownChapter{
			title: strings.Join(strings.Fields(page.Title), " "), anchor: fmt.Sprintf("page-%d", page.ID),
			parent: chapters[page.Parent], level: 1,
		}
		if c.parent != nil {
			c.level += c.parent.level
		}
		c.indexSections(page.HTML)
		chapters[page.ID] = c
	}
	conv := editorMarkdownConverter()
	conv.Register.RendererFor("knovia-export-anchor", converter.TagTypeBlock, func(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		w.WriteString("\n\n<a id=\"" + html.EscapeString(shareAttr(n, "id")) + "\"></a>\n\n")
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	var result strings.Builder
	for i, page := range pages {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		c := chapters[page.ID]
		source, err := lookup.project(page.HTML)
		if err != nil {
			return "", err
		}
		source, err = rewriteReferences(source, func(ref string) (string, error) {
			return c.reference(page.ID, ref, chapters, lookup.site, files)
		})
		if err != nil {
			return "", err
		}
		body := shareElement("body")
		nodes, err := html.ParseFragment(strings.NewReader(source), body)
		if err != nil {
			return "", err
		}
		for _, node := range nodes {
			body.AppendChild(node)
		}
		c.prepareHeadings(body)
		md, err := conv.ConvertNode(body, converter.WithContext(ctx))
		if err != nil {
			return "", err
		}
		pages[i].HTML = ""
		if i > 0 {
			result.WriteString("\n\n")
		}
		result.Write(md)
	}
	result.WriteByte('\n')
	return result.String(), nil
}

func headingLevel(tag string) int {
	if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
		return int(tag[1] - '0')
	}
	return 0
}

// Index explicit heading IDs for forward links without retaining a parsed DOM
// for every page in a large export.
func (c *markdownChapter) indexSections(source string) {
	if !strings.Contains(source, "=") {
		return
	}
	t := html.NewTokenizer(strings.NewReader(source))
	for kind := t.Next(); kind != html.ErrorToken; kind = t.Next() {
		if kind != html.StartTagToken {
			continue
		}
		tag := t.Token()
		if headingLevel(tag.Data) == 0 {
			continue
		}
		for _, attr := range tag.Attr {
			if attr.Key == "id" && attr.Val != "" && c.sections[attr.Val] == "" {
				if c.sections == nil {
					c.sections = map[string]string{}
				}
				c.sections[attr.Val] = fmt.Sprintf("%s-section-%d", c.anchor, len(c.sections)+1)
			}
		}
	}
}

func (c *markdownChapter) prepareHeadings(body *html.Node) {
	var headings []*html.Node
	shallowest := 6
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type != html.ElementNode || n.DataAtom == atom.Code || n.DataAtom == atom.Pre {
			return
		}
		if level := headingLevel(n.Data); level != 0 {
			headings = append(headings, n)
			shallowest = min(shallowest, level)
		}
		for child := range n.ChildNodes() {
			collect(child)
		}
	}
	collect(body)
	emitted := map[string]bool{}
	for _, n := range headings {
		if anchor := c.sections[shareAttr(n, "id")]; anchor != "" && !emitted[anchor] {
			emitted[anchor] = true
			n.Parent.InsertBefore(exportAnchor(anchor), n)
		}
		setChapterHeading(n, c.level+1+headingLevel(n.Data)-shallowest, c)
	}
	title := shareElement("h1")
	title.AppendChild(shareText(c.title))
	setChapterHeading(title, c.level, c.parent)
	body.InsertBefore(title, body.FirstChild)
	body.InsertBefore(exportAnchor(c.anchor), title)
}

func exportAnchor(id string) *html.Node {
	return shareElement("knovia-export-anchor", shareValue("id", id))
}

func setChapterHeading(n *html.Node, level int, parent *markdownChapter) {
	if level <= 6 {
		n.Data = "h" + strconv.Itoa(level)
		n.DataAtom = atom.Lookup([]byte(n.Data))
		return
	}
	n.Data, n.DataAtom = "p", atom.P
	bold := shareElement("strong")
	bold.AppendChild(shareText(parent.path() + " › "))
	for n.FirstChild != nil {
		child := n.FirstChild
		n.RemoveChild(child)
		bold.AppendChild(child)
	}
	n.AppendChild(bold)
}

func (c *markdownChapter) reference(source int64, ref string, chapters map[int64]*markdownChapter, site pageLinkSite, files *exportAttachments) (string, error) {
	parsed, err := url.Parse(ref)
	if err != nil {
		return ref, nil
	}
	id := site.pageID(ref)
	target := chapters[id]
	if strings.HasPrefix(ref, "#") {
		target = c
	}
	if target != nil {
		if section := target.sections[parsed.Fragment]; section != "" {
			return "#" + section, nil
		}
		return "#" + target.anchor, nil
	}
	base := site.canonical
	if base == "" {
		base = site.address
	}
	if id > 0 {
		return base + "?" + parsed.RawQuery + preserveFragment(parsed), nil
	}
	fileID := site.exportFileID(parsed)
	if fileID == "" {
		return ref, nil
	}
	local, err := files.reference(source, parsed, ref, "")
	if err != nil || local != ref {
		return local, err
	}
	// Keep unbundled attachments reachable when the Markdown is opened from disk.
	parsed.Scheme, parsed.Host, parsed.Path, parsed.RawPath = "", "", "files/"+fileID, ""
	return base + parsed.String(), nil
}

func (site pageLinkSite) exportFileID(u *url.URL) string {
	id := attachmentReference(u)
	if id == "" || u.User != nil {
		return ""
	}
	if u.Host == "" {
		if u.Scheme == "" && (u.Path == "/files/"+id || u.Path == site.path+"files/"+id) {
			return id
		}
		return ""
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = site.requestScheme
	}
	if (scheme == "http" || scheme == "https") && u.Path == site.path+"files/"+id {
		host := shareHost(u.Host, scheme)
		if host == site.requestHost || host == site.canonicalHost {
			return id
		}
	}
	return ""
}
