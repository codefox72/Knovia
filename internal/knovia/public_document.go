package knovia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/idna"
)

const omittedShareContent = "此内容未包含在分享中"

type publicDocument struct {
	publicChapter
	HTML      string `json:"html"`
	BlockSeed string `json:"blockSeed"`
}

type shareRenderer struct {
	lang   language
	server *Server
	q      reader
	shareScope
	wantedFile    string // File requests can stop when this visible reference has been found.
	targetNodes   map[*html.Node]bool
	site          pageLinkSite
	files         map[string]attachment
	blocks        map[int64]map[string]string
	documents     map[int64]publishedVersion
	downloads     map[int64]bool
	fileOwners    map[string]int64
	preparedFiles map[string]fixedFile // Validated manifest files for the creator preview only.
}

func (s *Server) publishedPage(q reader, id int64) (Page, error) {
	var p Page
	err := q.QueryRow(`SELECT p.id,p.html,p.body,p.epoch,(SELECT block_epoch FROM page_archive_epochs a WHERE a.page_id=p.id AND a.epoch=p.epoch),p.revision,coalesce(d.version,'') FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id WHERE p.id=? AND p.deleted=0`, id).Scan(&p.ID, &p.HTML, &p.Body, &p.Epoch, &p.blockEpoch, &p.Revision, &p.document)
	if err == nil {
		err = s.loadPage(&p)
	}
	return p, err
}

func (s *Server) publicContent(q reader, r *http.Request) (*shareRenderer, publicDocument, error) {
	scope, err := readShareScope(q, r.PathValue("token"), r.PathValue("chapter"), shareVisitor{s, r})
	if err != nil {
		return nil, publicDocument{}, err
	}
	doc, err := scope.projectedPage(s, q, scope.current.ID)
	if err != nil {
		return nil, publicDocument{}, err
	}
	site, err := s.pageLinkSite(q, r)
	if err != nil {
		return nil, publicDocument{}, err
	}
	render := &shareRenderer{
		server: s, q: q, shareScope: scope, site: site, wantedFile: r.PathValue("file"),
		files: map[string]attachment{}, blocks: map[int64]map[string]string{},
		documents: map[int64]publishedVersion{doc.ID: versionOfPublishedPage(doc)},
		downloads: map[int64]bool{}, fileOwners: map[string]int64{},
	}
	// Resolve language on this snapshot without acquiring a second reader.
	var uid int64
	if cookie, err := readSessionCookie(r); err == nil {
		if err = q.QueryRow("SELECT u.id"+activeSessionQuery, digest(cookie.Value)).Scan(&uid); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, publicDocument{}, err
		}
	}
	if err = q.QueryRow("SELECT coalesce((SELECT language FROM account_languages WHERE user_id=?),language) FROM workspace_language WHERE singleton=1", uid).Scan(&render.lang); err != nil {
		return nil, publicDocument{}, err
	}
	page, err := render.renderDocument(doc, false)
	return render, page, err
}

func (render *shareRenderer) renderDocument(doc Page, preview bool) (publicDocument, error) {
	body := doc.HTML
	if body == "" && doc.Body != "" {
		body = "<p>" + html.EscapeString(doc.Body) + "</p>"
	}
	// Earlier imports and snapshots use the same persisted HTML format.
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(render.server.clean.Sanitize(body)), root)
	if err != nil {
		return publicDocument{}, err
	}
	var out strings.Builder
	if render.wantedFile != "" {
		render.targetNodes = make(map[*html.Node]bool)
	}
	for _, n := range nodes {
		if render.targetNodes != nil && !render.markFilePath(n) {
			continue
		}
		projected, err := render.project(n)
		if err != nil {
			return publicDocument{}, err
		}
		if render.wantedFile != "" {
			if render.files[render.wantedFile].id != "" {
				break
			}
			continue
		}
		if preview {
			inertSharePreview(projected)
		}
		if err := html.Render(&out, projected); err != nil {
			return publicDocument{}, err
		}
	}
	return publicDocument{render.current, out.String(), legacyBlockSeed(doc)}, nil
}

func (s *Server) readPublicContent(r *http.Request) (*shareRenderer, publicDocument, error) {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, publicDocument{}, err
	}
	defer tx.Rollback()
	return s.publicContent(tx, r)
}

func (s *Server) publicPage(w http.ResponseWriter, r *http.Request, _ User) error {
	w.Header().Set("X-Robots-Tag", "noindex")
	render, page, err := s.readPublicContent(r)
	if err != nil {
		return publicError(err)
	}
	if err := render.recheckOutput(r); err != nil {
		return publicError(err)
	}
	write(w, 200, map[string]any{"page": page, "rootId": render.PageID, "creatorName": render.CreatorName, "descendants": render.Descendants, "chapters": render.chapters})
	return nil
}

func (s *Server) publicFile(w http.ResponseWriter, r *http.Request, _ User) error {
	w.Header().Set("X-Robots-Tag", "noindex")
	if !documentVersion.MatchString(r.PathValue("file")) {
		return publicError(sql.ErrNoRows)
	}
	render, _, err := s.readPublicContent(r)
	if err != nil {
		return publicError(err)
	}
	file, ok := render.files[r.PathValue("file")]
	if !ok || file.id == "" {
		return publicError(sql.ErrNoRows)
	}
	// Anonymous links expose images inline and allow downloading. Member-only
	// preview modes never apply to the shared resource URL.
	query := r.URL.Query()
	query.Del("preview")
	r.URL.RawQuery = query.Encode()
	return publicError(s.serveAttachment(w, r, file, render.recheckOutput))
}

func shareAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func shareText(text string) *html.Node { return &html.Node{Type: html.TextNode, Data: text} }
func shareElement(name string, attrs ...html.Attribute) *html.Node {
	return &html.Node{Type: html.ElementNode, Data: name, DataAtom: atom.Lookup([]byte(name)), Attr: attrs}
}
func shareValue(key, value string) html.Attribute { return html.Attribute{Key: key, Val: value} }

func (r *shareRenderer) fileURL(id string) (string, error) {
	if r.preparedFiles != nil {
		file, ok := r.preparedFiles[id]
		if !ok {
			return "", nil
		}
		r.fileOwners[id] = file.owner
		return "#", nil
	}
	file, ok := r.files[id]
	if !ok {
		var owner int64
		var row *sql.Row
		if r.Fixed {
			row = r.q.QueryRow(`SELECT f.page_id,f.name,f.mime FROM fixed_share_files m JOIN files f ON f.id=m.file_id
 AND f.page_id=m.owner AND f.name=m.name AND f.mime=m.mime WHERE m.share_id=? AND m.page_id=? AND m.file_id=?`, r.ID, r.current.ID, id)
		} else {
			row = r.q.QueryRow("SELECT page_id,name,mime FROM files WHERE id=?", id)
		}
		err := row.Scan(&owner, &file.name, &file.mime)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if _, inside := r.byID[owner]; err == nil && inside {
			// Sharing does not imply the ability to download. Cache the
			// decision only inside this snapshot, by owner page, not by link.
			permitted, checked := r.downloads[owner]
			if !checked {
				permitted = allowed(r.q, User{ID: r.CreatorID}, owner, r.space, "download")
				r.downloads[owner] = permitted
			}
			if permitted {
				file.id = id
				r.fileOwners[id] = owner
			}
		}
		r.files[id] = file
	}
	if file.id == "" {
		return "", nil
	}
	return fmt.Sprintf("%s/api/public/%s/%d/files/%s", r.server.basePath, r.Token, r.current.ID, id), nil
}

func (r *shareRenderer) blockText(page int64, key string) (string, bool, error) {
	if _, inside := r.byID[page]; !inside || len(key) != 36 {
		return "", false, nil
	}
	blocks, ok := r.blocks[page]
	if !ok {
		doc, err := r.projectedPage(r.server, r.q, page)
		if err != nil {
			return "", false, err
		}
		r.documents[doc.ID] = versionOfPublishedPage(doc)
		blocks = syncBlockTexts(doc.HTML)
		r.blocks[page] = blocks
	}
	text, ok := blocks[key]
	return text, ok, nil
}

func shareDrawingPreview(source string) string {
	var drawing struct{ Preview string }
	if json.Unmarshal([]byte(source), &drawing) != nil {
		return ""
	}
	return drawing.Preview
}

// On a download request project only the target and its enclosing elements.
// An image can sit inside a link to a file from another page. Its enclosing
// link still needs the same visibility check it received during HTML reading.
func (r *shareRenderer) markFilePath(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	var raw string
	switch n.Data {
	case "a":
		raw = shareAttr(n, "href")
	case "img":
		raw = shareAttr(n, "src")
	case "div":
		switch shareAttr(n, "data-kind") {
		case "drawio", "excalidraw":
			raw = shareDrawingPreview(shareAttr(n, "data-source"))
		case "embed":
			raw = shareAttr(n, "data-source")
		}
	}
	match := false
	if raw != "" {
		u, err := url.Parse(strings.TrimSpace(raw))
		match = err == nil && path.Base(path.Clean(u.Path)) == r.wantedFile
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if r.markFilePath(child) {
			match = true
		}
	}
	if match {
		r.targetNodes[n] = true
	}
	return match
}

func (r *shareRenderer) projectBlock(kind, source string) (*html.Node, error) {
	switch kind {
	case "sync":
		if r.wantedFile != "" {
			return shareText(""), nil
		}
		page, key, _ := strings.Cut(source, "/")
		text, ok, err := r.blockText(parseID(page), key)
		if !ok {
			text = r.lang.text(omittedShareContent)
		}
		return shareText(text), err
	case "sync-source":
		var b struct{ Text string }
		if json.Unmarshal([]byte(source), &b) != nil {
			return shareText(r.lang.text(omittedShareContent)), nil
		}
		return shareText(b.Text), nil
	case "drawio", "excalidraw":
		return r.project(shareElement("img", shareValue("src", shareDrawingPreview(source)), shareValue("alt", kind)))
	case "mermaid", "math", "fold", "note":
		box := shareElement("div", shareValue("class", "document-block"), shareValue("data-kind", kind), shareValue("data-source", source))
		box.AppendChild(shareText(source))
		return box, nil
	case "embed":
		link := shareElement("a", shareValue("href", source))
		link.AppendChild(shareText(source))
		return r.project(link)
	default:
		return shareText(r.lang.text(omittedShareContent)), nil
	}
}

// Compare web host authorities without doing a DNS lookup. HTTP and HTTPS
// links on the site's standard ports both lead to the same application, as
// commonly happens when an existing installation is upgraded to HTTPS.
func shareHost(authority, scheme string) string {
	u := url.URL{Host: authority}
	name := u.Hostname()
	if addr, err := netip.ParseAddr(name); err == nil {
		name = addr.Unmap().String()
	} else if ascii, err := idna.Lookup.ToASCII(name); err == nil {
		name = ascii
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	port := u.Port()
	if n, err := strconv.ParseUint(port, 10, 16); err == nil {
		port = strconv.FormatUint(n, 10)
	}
	if scheme == "http" && port == "80" || scheme == "https" && port == "443" {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(name, port)
	}
	if strings.Contains(name, ":") {
		return "[" + name + "]"
	}
	return name
}

// A recognized file with an empty URL must be replaced as a unit, including
// its filename or image caption. A hidden page link keeps its authored label.
func (r *shareRenderer) projectURL(raw string, image bool) (value string, file bool, err error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, `\`) || strings.HasPrefix(raw, "///") {
		return "", false, nil
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = r.site.requestScheme
	}
	if u.Host != "" {
		if u.User != nil || scheme != "https" && scheme != "http" {
			return "", false, nil
		}
		host := shareHost(u.Host, scheme)
		if host != r.site.requestHost && host != r.site.canonicalHost {
			return u.String(), false, nil
		}
	}
	if u.Host == "" && u.Scheme != "" {
		if !image && (u.Scheme == "mailto" || u.Scheme == "tel") {
			return u.String(), false, nil
		}
		return "", false, nil
	}
	sitePath := u.Path
	if strings.HasPrefix(sitePath, "/") {
		sitePath = path.Clean(sitePath)
	}
	if prefix := r.server.basePath; prefix != "" {
		if sitePath == prefix || strings.HasPrefix(sitePath, prefix+"/") {
			sitePath = strings.TrimPrefix(sitePath, prefix)
		} else if u.Host != "" {
			return u.String(), false, nil
		}
	}
	if id, ok := strings.CutPrefix(sitePath, "/files/"); ok && documentVersion.MatchString(id) {
		address, err := r.fileURL(id)
		if address != "" && !image {
			address += "?download=1"
		}
		return address, true, err
	}
	if !image && (sitePath == "/" || sitePath == "") && u.Query().Has("page") {
		if id := r.site.pageID("?" + u.RawQuery); r.byID[id].ID != 0 {
			href := r.chapterPath(r.server.basePath, id)
			if ids := u.Query()["block"]; len(ids) == 1 && blockID.MatchString(ids[0]) {
				href += "?block=" + ids[0]
			}
			return href + preserveFragment(u), false, nil
		}
	}
	if !image && sitePath == "" && u.RawQuery == "" && u.Fragment != "" && !strings.HasPrefix(u.Fragment, "/") {
		return r.chapterPath(r.server.basePath, r.current.ID) + preserveFragment(u), false, nil
	}
	return "", false, nil
}

func (r *shareRenderer) project(n *html.Node) (*html.Node, error) {
	if n.Type != html.ElementNode {
		return n, nil
	}
	if n.Data == "span" {
		if raw := shareAttr(n, "data-page-ref"); raw != "" {
			p, ok := r.byID[parseID(raw)]
			if !ok {
				return shareText(r.lang.text(inaccessiblePageTitle)), nil
			}
			link := shareElement("a", shareValue("href", r.chapterPath(r.server.basePath, p.ID)))
			link.AppendChild(shareText(p.Title))
			return link, nil
		}
	}
	if kind := shareAttr(n, "data-kind"); n.Data == "div" && kind != "" {
		content, err := r.projectBlock(kind, shareAttr(n, "data-source"))
		if err != nil || content.Data == "div" && content.Type == html.ElementNode {
			return content, err
		}
		box := shareElement("div", shareValue("class", "document-block"))
		box.AppendChild(content)
		return box, nil
	}
	var target []html.Attribute
	switch n.Data {
	case "a", "img":
		attr := "href"
		if n.Data == "img" {
			attr = "src"
		}
		value, file, err := r.projectURL(shareAttr(n, attr), n.Data == "img")
		if err != nil {
			return nil, err
		}
		if file && n.Data == "a" {
			target = append(target, shareValue("download", ""))
		}
		if value == "" {
			if file || n.Data == "img" {
				return shareText(r.lang.text(omittedShareContent)), nil
			}
			n.Data, n.DataAtom = "span", atom.Span
			n.Attr = nil
		} else {
			target = append(target, shareValue(attr, value))
			if n.Data == "a" {
				target = append(target, shareValue("rel", "noopener noreferrer"))
			}
		}
	}
	for _, a := range n.Attr {
		switch a.Key {
		case "data-knovia-block", "data-knovia-merged", "id", "class", "alt", "title", "width", "height", "rowspan", "colspan", "start", "type", "checked", "disabled", "open", "color", "data-type", "data-checked", "data-language", "data-footnote":
			target = append(target, a)
		}
	}
	n.Attr = target
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		if r.targetNodes != nil && !r.targetNodes[child] {
			child = next
			continue
		}
		projected, err := r.project(child)
		if err != nil {
			return nil, err
		}
		if projected != child {
			n.InsertBefore(projected, child)
			n.RemoveChild(child)
		}
		child = next
	}
	return n, nil
}
