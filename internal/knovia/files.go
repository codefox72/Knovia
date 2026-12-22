package knovia

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"local/knovia/internal/attachmenttext"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"golang.org/x/net/html"
)

const maxFile = 20 << 20

const reviewFilesSchema = `
CREATE TRIGGER IF NOT EXISTS review_draft_file_cleanup AFTER DELETE ON review_draft_files
WHEN NOT EXISTS(SELECT 1 FROM files WHERE id=OLD.id)
BEGIN
 INSERT OR IGNORE INTO deleted_space_files(kind,id) VALUES('upload',OLD.id);
END;
`

func (s *Server) upload(w http.ResponseWriter, r *http.Request, u User) error {
	return s.receiveAttachment(w, r, u, pageID(r), 0, nil)
}

func (s *Server) uploadReviewDraftFile(w http.ResponseWriter, r *http.Request, u User) error {
	draft := parseID(r.URL.Query().Get("draftId"))
	if draft <= 0 {
		return sql.ErrNoRows
	}
	return s.receiveAttachment(w, r, u, pageID(r), draft, nil)
}

// The same target and permission checks run before accepting any bytes and
// again under the writer that takes ownership of the staged file.
func (s *Server) uploadTarget(q reader, u User, page, draft int64, api *apiRequest) (int64, error) {
	p, err := s.live(q, u, page, false)
	if err != nil {
		return 0, err
	}
	if api != nil && !slices.Contains(api.Spaces, p.Space) {
		return 0, sql.ErrNoRows
	}
	if draft == 0 {
		if !p.Abilities.Has("upload") {
			return 0, sql.ErrNoRows
		}
		return p.Space, requireDirectPageEdit(q, page)
	}
	if p.ArchivedAt != 0 || !spaceHasManager(q, p.Space) || p.Writable && !p.Abilities.Has("upload") {
		return 0, sql.ErrNoRows
	}
	if api != nil {
		current, err := activePageReviewDraft(q, page)
		if err != nil {
			return 0, err
		}
		if current.ID != draft || current.BaseRevision != p.Revision {
			return 0, sql.ErrNoRows
		}
	}
	return p.Space, reviewDraftUploadAccess(q, u, page, draft)
}

func (s *Server) attachmentAccess(q reader, id string, u User) (attachment, error) {
	return s.resolveAttachment(q, id, u, true)
}

func (s *Server) resolveAttachment(q reader, id string, u User, includeDraft bool) (attachment, error) {
	if u.ID == 0 {
		return attachment{}, sql.ErrNoRows
	}
	file := attachment{id: id}
	var page int64
	err := q.QueryRow("SELECT page_id,name,mime FROM files WHERE id=?", id).Scan(&page, &file.name, &file.mime)
	if includeDraft && errors.Is(err, sql.ErrNoRows) {
		var draft int64
		err = q.QueryRow("SELECT draft_id,name,mime FROM review_draft_files WHERE id=?", id).Scan(&draft, &file.name, &file.mime)
		if !errors.Is(err, sql.ErrNoRows) {
			if err == nil {
				page, err = reviewDraftFileAccess(q, u, draft, false)
				if err == nil {
					if p, e := s.live(q, u, page, false); e != nil || !p.Abilities.Has("download") {
						return file, sql.ErrNoRows
					}
				}
				if errors.Is(err, sql.ErrNoRows) {
					err = s.archivedDraftFileAccess(q, u, draft)
				}
			}
			return file, err
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		var space int64
		err = q.QueryRow("SELECT space_id,name,mime FROM retained_files WHERE id=?", id).Scan(&space, &file.name, &file.mime)
		if err == nil && !allowed(q, u, 0, space, "download") {
			err = sql.ErrNoRows
		}
		return file, err
	}
	if err != nil {
		return file, err
	}
	p, err := s.access(q, u, page, false)
	if err == nil && !p.Abilities.Has("download") {
		return file, sql.ErrNoRows
	}
	return file, err
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, u User) error {
	metadata, err := s.attachmentRequestAccess(r, u, r.PathValue("id"))
	if err != nil {
		return err
	}
	return s.serveAttachment(w, r, metadata, func(req *http.Request) error {
		return s.recheckAttachments(req, u, metadata)
	})
}

// Preview eligibility comes from the bytes, including for imports with legacy MIME metadata.
func attachmentMIME(data []byte, name string) string {
	data = data[:min(len(data), 512)]
	kind := http.DetectContentType(data)
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis":
			return "image/avif"
		case "M4A ", "M4B ":
			return "audio/mp4"
		case "qt  ":
			return "video/quicktime"
		case "isom", "iso2", "avc1", "M4V ":
			kind = "video/mp4"
		}
	}
	ext := strings.ToLower(filepath.Ext(name))
	if office, ok := officeFormats[ext]; ok {
		if (ext == ".xls" && bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))) ||
			(ext != ".xls" && kind == "application/zip") {
			return office.mime
		}
	}
	switch {
	case bytes.HasPrefix(data, []byte("7z\xbc\xaf\x27\x1c")):
		return "application/x-7z-compressed"
	case ext == ".zip" && bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return "application/zip" // An empty ZIP starts with the end-of-directory record.
	case kind == "application/ogg":
		if ext == ".ogv" || bytes.Contains(data, []byte("theora")) {
			return "video/ogg"
		}
		return "audio/ogg"
	case kind == "video/mp4" && (ext == ".m4a" || ext == ".m4b"):
		return "audio/mp4"
	case kind == "video/webm" && ext == ".weba":
		return "audio/webm"
	case kind == "audio/wave":
		return "audio/wav"
	case bytes.HasPrefix(data, []byte("fLaC")):
		return "audio/flac"
	case len(data) >= 7 && data[0] == 0xff && data[1]&0xf6 == 0xf0 && ext == ".aac":
		return "audio/aac"
	case len(data) >= 4 && data[0] == 0xff && data[1]&0xe0 == 0xe0 && data[1]&6 != 0 && ext == ".mp3":
		return "audio/mpeg"
	case strings.HasPrefix(kind, "text/"):
		switch ext {
		case ".txt":
			return "text/plain"
		case ".md", ".markdown":
			return "text/markdown"
		}
	}
	return kind
}

type fileMetadata struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	Preview  string `json:"preview,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

func (s *Server) openAttachment(metadata attachment) (*os.File, os.FileInfo, fileMetadata, error) {
	file, err := os.Open(filepath.Join(s.uploads, metadata.id))
	if os.IsNotExist(err) {
		err = sql.ErrNoRows
	}
	if err != nil {
		return nil, nil, fileMetadata{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, fileMetadata{}, err
	}
	header := make([]byte, 8192)
	n, err := file.ReadAt(header, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		file.Close()
		return nil, nil, fileMetadata{}, err
	}
	kind := attachmentMIME(header[:n], metadata.name)
	result := fileMetadata{ID: metadata.id, Name: metadata.name, MIME: kind, Size: info.Size()}
	ext := strings.ToLower(filepath.Ext(metadata.name))
	if office, ok := officeFormats[ext]; ok {
		if kind == office.mime {
			result.Preview = "office"
		}
		return file, info, result, nil
	}
	if want, ok := archiveMIMEs[ext]; ok {
		if kind == want {
			if kind == "application/zip" {
				result.Preview = "zip" // Used by existing clients.
			} else if _, err := exec.LookPath("lsar"); err == nil {
				result.Preview = "archive"
			}
		}
		return file, info, result, nil
	}
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp", "image/x-icon":
		result.Preview = "image"
	case "application/pdf":
		result.Preview = "pdf"
	default:
		if strings.HasPrefix(kind, "audio/") {
			result.Preview = "audio"
		} else if strings.HasPrefix(kind, "video/") {
			result.Preview = "video"
		} else if _, charset, reason := attachmenttext.DetectText(header[:n], info.Size() > int64(n)); reason == "" && ext != ".pdf" {
			result.Preview, result.MIME, result.Encoding = "text", "text/plain", charset
			if ext == ".md" || ext == ".markdown" {
				result.Preview, result.MIME = "markdown", "text/markdown"
			}
		} else if metadata.mime != "" {
			result.MIME = metadata.mime
		}
	}
	return file, info, result, nil
}

func (s *Server) fileMetadata(w http.ResponseWriter, r *http.Request, u User) error {
	var ids []string
	r.Body = maxRequestBody(w, r.Body, 16<<10)
	if err := read(w, r, &ids); err != nil {
		return err
	}
	if len(ids) > 100 {
		return problem{400, "每次最多读取 100 个附件"}
	}
	result := []fileMetadata{}
	var staged []attachment
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || !documentVersion.MatchString(id) {
			continue
		}
		seen[id] = true
		metadata, err := s.attachmentRequestAccess(r, u, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		file, _, item, err := s.openAttachment(metadata)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if item.Preview == "office" {
			format := officeFormats[strings.ToLower(filepath.Ext(item.Name))]
			if format.part != "" && !previewableOfficePackage(file, item.Size, format.part) {
				item.Preview = ""
			}
		}
		file.Close()
		result = append(result, item)
		staged = append(staged, metadata)
	}
	if err := s.recheckAttachments(r, u, staged...); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}

func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, metadata attachment, recheck func(*http.Request) error) error {
	file, info, item, err := s.openAttachment(metadata)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := recheck(r); err != nil {
		return err
	}
	mode := "attachment"
	inline := item.Preview == "image"
	switch item.Preview {
	case "pdf", "audio", "video", "text", "markdown":
		inline = r.URL.Query().Get("preview") == "1"
	}
	if r.URL.Query().Get("download") != "1" && inline {
		mode = "inline"
		if item.Preview == "pdf" {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; object-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	contentType := item.MIME
	if mode == "inline" && item.Preview == "markdown" {
		contentType = "text/plain"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(mode, map[string]string{"filename": item.Name}))
	http.ServeContent(w, r, item.Name, info.ModTime(), file)
	return nil
}

// Export queries can wait for the shared database connection while source
// files are locked. Stop those waits when the downloading client disconnects.
type exportQueries struct {
	ctx context.Context
	db  *sql.DB
}

func (q exportQueries) QueryRow(query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(q.ctx, query, args...)
}

func (q exportQueries) Query(query string, args ...any) (*sql.Rows, error) {
	return q.db.QueryContext(q.ctx, query, args...)
}

func (s *Server) exportPage(w http.ResponseWriter, r *http.Request, u User) error {
	s.documentWrites.RLock()
	releaseDocuments := sync.OnceFunc(s.documentWrites.RUnlock)
	defer releaseDocuments()
	ctx := r.Context()
	options := r.URL.Query()
	markdown := options.Get("format") == "markdown"
	if markdown && options.Get("children") == "1" && options.Get("layout") == "combined" {
		return s.exportCombinedMarkdown(w, r, u, releaseDocuments)
	}
	q := exportQueries{ctx, s.db}
	p, err := s.live(q, u, pageID(r), false)
	if err == nil && !p.Abilities.Has("export") {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(q, r)
	if err != nil {
		return err
	}
	title := u.lang.pageTitle(p.Title)
	if options.Get("zip") != "1" {
		if err := s.loadPage(&p); err != nil {
			return err
		}
		var manifest exportManifest
		if !(markdown && options.Get("source") == "1") {
			lookup := newPageTitleLookup(q, u, site)
			lookup.manifest = &manifest
			p.HTML, err = lookup.project(p.HTML)
			if err != nil {
				return err
			}
		}
		document := exportHTML(title, p.HTML)
		ext, kind := ".html", "text/html; charset=utf-8"
		if markdown {
			if options.Get("source") == "1" {
				document, err = exportSourceMarkdown(p.HTML)
			} else {
				document, err = exportMarkdown(p.HTML)
			}
			if err != nil {
				return err
			}
			ext, kind = ".md", "text/markdown; charset=utf-8"
		}
		if err := s.auditContentExport(r, u, p.Space, p.ID, []Page{p}, manifest); err != nil {
			return err
		}
		releaseDocuments()
		if err := ctx.Err(); err != nil {
			return err
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": title + ext}))
		_, err = io.WriteString(w, document)
		return err
	}
	var pages []Page
	if options.Get("children") == "0" {
		if err := s.loadPage(&p); err != nil {
			return err
		}
		pages = []Page{p}
	} else {
		pages, err = s.list(q, subtree+"SELECT "+pageFields+" FROM pages WHERE deleted=0 AND id IN (SELECT id FROM tree)", p.ID)
		if err != nil {
			return err
		}
	}
	return s.exportArchive(r, w, releaseDocuments, p.Space, p.ID, title, exportablePages(q, u, pages), markdown, options.Get("attachments") != "0", u, site)
}

func (s *Server) exportSpace(w http.ResponseWriter, r *http.Request, u User) error {
	s.documentWrites.RLock()
	releaseDocuments := sync.OnceFunc(s.documentWrites.RUnlock)
	defer releaseDocuments()
	ctx := r.Context()
	q := exportQueries{ctx, s.db}
	id := pageID(r)
	if !canEnterSpace(q, u, id) {
		return sql.ErrNoRows
	}
	var name string
	if err := q.QueryRow("SELECT name FROM spaces WHERE id=?", id).Scan(&name); err != nil {
		return err
	}
	pages, err := s.list(q, "SELECT "+pageFields+" FROM pages WHERE deleted=0 AND space_id=?", id)
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(q, r)
	if err != nil {
		return err
	}
	return s.exportArchive(r, w, releaseDocuments, id, 0, name, exportablePages(q, u, pages), r.URL.Query().Get("format") == "markdown", true, u, site)
}

func exportHTML(title, document string) string {
	return fmt.Sprintf("<!doctype html><html><head><meta charset=utf-8><title>%s</title></head><body>%s</body></html>", escape(title), document)
}

func exportMarkdown(source string) (string, error) {
	return markdownConverter().ConvertString(source)
}

func markdownConverter() *converter.Converter {
	conv := converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), table.NewTablePlugin(), strikethrough.NewStrikethroughPlugin()))
	conv.Register.RendererFor("span", converter.TagTypeInline, func(_ converter.Context, w converter.Writer, node *html.Node) converter.RenderStatus {
		id, automatic := (pageLinkSite{}).target(node.Data, node.Attr)
		if !automatic || id <= 0 {
			return converter.RenderTryNext
		}
		w.WriteString(fmt.Sprintf("[](/?page=%d)", id))
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	return conv
}

var fontColor = regexp.MustCompile(`(?i)^(#[0-9a-f]{3}([0-9a-f]{3})?|[a-z]{1,24})$`)

func exportSourceMarkdown(source string) (string, error) {
	conv := editorMarkdownConverter()
	for _, name := range []string{"br", "font", "mark", "sup", "sub", "u"} {
		conv.Register.RendererFor(name, converter.TagTypeInline, renderSourceHTML, converter.PriorityEarly)
	}
	for _, name := range []string{"details", "summary"} {
		conv.Register.RendererFor(name, converter.TagTypeBlock, renderSourceHTML, converter.PriorityEarly)
	}
	return conv.ConvertString(source)
}

// Emit only the attributes the source editor understands. Children still go
// through the Markdown converter, including nested lists and disclosures.
func renderSourceHTML(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	start, end := "<"+n.Data+">", "</"+n.Data+">"
	switch n.Data {
	case "br":
		w.WriteString("<br>")
		return converter.RenderSuccess
	case "font":
		color := shareAttr(n, "color")
		if !fontColor.MatchString(color) {
			return converter.RenderTryNext
		}
		start = `<font color="` + color + `">`
	case "sup":
		for _, a := range n.Attr {
			if a.Key == "data-footnote" {
				return converter.RenderTryNext
			}
		}
	case "details":
		for _, a := range n.Attr {
			if a.Key == "open" {
				start = "<details open>"
			}
		}
		start = "\n\n" + start + "\n"
		end = "\n\n" + end + "\n\n"
	case "summary":
		end += "\n\n"
	}
	w.WriteString(start)
	ctx.RenderChildNodes(ctx, w, n)
	w.WriteString(end)
	return converter.RenderSuccess
}

func editorMarkdownConverter() *converter.Converter {
	conv := markdownConverter()
	conv.Register.PreRenderer(func(_ converter.Context, doc *html.Node) {
		for node := range doc.Descendants() {
			if node.Type != html.ElementNode || node.Data != "pre" {
				continue
			}
			content := node
			if node.LastChild != nil && node.LastChild.Data == "code" {
				content = node.LastChild
			}
			// The converter removes the newline it expects before the closing tag.
			content.AppendChild(&html.Node{Type: html.TextNode, Data: "\n"})
		}
	}, converter.PriorityEarly)
	conv.Register.RendererFor("p", converter.TagTypeBlock, renderSourceTask, converter.PriorityEarly)
	return conv
}

func renderSourceTask(ctx converter.Context, w converter.Writer, paragraph *html.Node) converter.RenderStatus {
	item := paragraph.Parent
	if item != nil && item.Data == "div" {
		item = item.Parent
	}
	if item == nil || item.Data != "li" {
		return converter.RenderTryNext
	}
	for previous := paragraph.PrevSibling; previous != nil; previous = previous.PrevSibling {
		if previous.Type == html.ElementNode {
			return converter.RenderTryNext
		}
	}
	var task, checked bool
	for _, attr := range item.Attr {
		task = task || (attr.Key == "data-type" && attr.Val == "taskItem")
		checked = checked || (attr.Key == "data-checked" && attr.Val == "true")
	}
	if !task {
		return converter.RenderTryNext
	}
	if checked {
		w.WriteString("\n\n[x] ")
	} else {
		w.WriteString("\n\n[ ] ")
	}
	ctx.RenderChildNodes(ctx, w, paragraph)
	w.WriteString("\n\n")
	return converter.RenderSuccess
}

func (s *Server) exportArchive(r *http.Request, w http.ResponseWriter, releaseDocuments func(), space, root int64, name string, pages []Page, markdown, includeAttachments bool, u User, site pageLinkSite) error {
	ctx := r.Context()
	var manifest exportManifest
	finish := func() error {
		if err := s.auditContentExport(r, u, space, root, pages, manifest); err != nil {
			return err
		}
		releaseDocuments()
		return nil
	}
	return serveExportZip(ctx, w, finish, name, func(archive *zip.Writer) error {
		return s.writeReadingArchive(ctx, archive, readingSource{manifest: &manifest}, pages, markdown, includeAttachments, u, site)
	})
}

func serveExportZip(ctx context.Context, w http.ResponseWriter, finish func() error, name string, writeArchive func(*zip.Writer) error) error {
	file, err := os.CreateTemp("", "knovia-export-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	archive := zip.NewWriter(file)
	if err = writeArchive(archive); err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = finish(); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	_, err = io.Copy(w, cancelableReader{ctx, file})
	return err
}

type archiveEntries interface {
	Create(string) (io.Writer, error)
}

// The zero value uses the request's loaded pages and download rights.
type readingSource struct {
	manifest   *exportManifest
	root       string
	html       func(Page) (string, error)
	attachment func(reader, string) (attachment, error)
}

func (s *Server) writeReadingArchive(ctx context.Context, archive archiveEntries, source readingSource, pages []Page, markdown, includeAttachments bool, u User, site pageLinkSite) error {
	q := exportQueries{ctx, s.db}
	root := source.root
	byID := make(map[int64]Page, len(pages))
	files, err := s.collectExportAttachments(q, u, pages, includeAttachments)
	if err != nil {
		return err
	}
	if files != nil {
		files.lookup = source.attachment
	}
	for _, page := range pages {
		byID[page.ID] = page
	}
	ext := ".html"
	if markdown {
		ext = ".md"
	}
	location := func(p Page) string {
		result := fmt.Sprint(p.ID)
		for p.Parent != 0 {
			parent, ok := byID[p.Parent]
			if !ok {
				break
			}
			result = fmt.Sprintf("%d/%s", parent.ID, result)
			p = parent
		}
		return "pages/" + result + ext
	}
	if root != "" && markdown {
		index, err := archive.Create(root + u.lang.text("目录.md"))
		if err != nil {
			return err
		}
		if _, err := io.WriteString(index, u.lang.text("# 文档目录\n\n")); err != nil {
			return err
		}
		for _, page := range pages {
			title := strings.Join(strings.Fields(u.lang.pageTitle(page.Title)), " ")
			title = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(title)
			if _, err := fmt.Fprintf(index, "- [%s](%s)\n", title, location(page)); err != nil {
				return err
			}
		}
	}
	lookup := newPageTitleLookup(q, u, site)
	lookup.manifest = source.manifest
	for _, item := range pages {
		lookup.titles[item.ID] = u.lang.pageTitle(item.Title)
	}
	for _, item := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		filename := location(item)
		entry, err := archive.Create(root + filename)
		if err != nil {
			return err
		}
		prefix := strings.Repeat("../", strings.Count(filename, "/"))
		if source.html != nil {
			item.HTML, err = source.html(item)
			if err != nil {
				return err
			}
		}
		documentHTML, err := lookup.project(item.HTML)
		if err != nil {
			return err
		}
		rendered, err := rewriteReferences(documentHTML, func(ref string) (string, error) {
			parsed, err := url.Parse(ref)
			if err == nil {
				if target, ok := byID[site.pageID(ref)]; ok {
					return prefix + location(target) + preserveFragment(parsed), nil
				}
			}
			if err != nil || site.exportFileID(parsed) == "" {
				return ref, nil
			}
			return files.reference(item.ID, parsed, ref, prefix)
		})
		if err != nil {
			return err
		}
		title := lookup.titles[item.ID]
		document := exportHTML(title, rendered)
		if markdown {
			document, err = exportMarkdown(rendered)
			if err != nil {
				return err
			}
			document = "# " + strings.Join(strings.Fields(title), " ") + "\n\n" + document
		}
		if _, err = io.WriteString(entry, document); err != nil {
			return err
		}
	}
	if files != nil && source.manifest != nil {
		source.manifest.files = files.files
	}
	return files.write(ctx, archive, root)
}

type exportFile struct {
	attachment
	source int64 // zero for a manager's inventory or a private backup
}

type exportAttachments struct {
	lookup  func(reader, string) (attachment, error)
	server  *Server
	q       reader
	user    User
	names   map[string]string
	sources map[int64]bool
	files   []exportFile
}

func (s *Server) collectExportAttachments(q reader, u User, pages []Page, include bool) (*exportAttachments, error) {
	if !include {
		return nil, nil
	}
	set := &exportAttachments{server: s, q: q, user: u, names: map[string]string{}, sources: map[int64]bool{}}
	for _, page := range pages {
		if u.ID != 0 {
			ops, manager, err := memberAbilities(q, u, page.ID, page.Space)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			set.sources[page.ID] = ops.Has("download")
			// Members add files only when rewriting an actual link from
			// the exported formal document. Ownership alone reveals uploads.
			if !manager || !set.sources[page.ID] {
				continue
			}
		}
		files, err := attachments(q, page.ID)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			set.add(file, 0)
		}
	}
	return set, nil
}

func (set *exportAttachments) add(file attachment, source int64) string {
	if name, ok := set.names[file.id]; ok {
		return name
	}
	name := "files/" + file.id + "/" + url.PathEscape(safeFilename(file.name))
	set.names[file.id] = name
	set.files = append(set.files, exportFile{file, source})
	return name
}

func (set *exportAttachments) reference(source int64, parsed *url.URL, original, prefix string) (string, error) {
	id := attachmentReference(parsed)
	if set == nil || id == "" || set.user.ID != 0 && !set.sources[source] {
		return original, nil
	}
	name, ok := set.names[id]
	if !ok {
		var file attachment
		var err error
		if set.lookup != nil {
			file, err = set.lookup(set.q, id)
		} else {
			file, err = set.server.resolveAttachment(set.q, id, set.user, false)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			set.names[id] = ""
		case err != nil:
			return "", err
		default:
			name = set.add(file, source)
		}
	}
	if name == "" {
		return original, nil
	}
	return prefix + name + preserveFragment(parsed), nil
}

func (set *exportAttachments) write(ctx context.Context, archive archiveEntries, root string) error {
	if set == nil {
		return nil
	}
	for _, file := range set.files {
		name := root + "files/" + file.id + "/" + safeFilename(file.name)
		if err := addArchiveFile(ctx, archive, name, filepath.Join(set.server.uploads, file.id)); err != nil {
			return err
		}
	}
	return nil
}

func preserveFragment(u *url.URL) string {
	if u.Fragment == "" {
		return ""
	}
	return "#" + u.EscapedFragment()
}

type cancelableReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r cancelableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// A large backup copies tens of thousands of small files twice. Keep
// the scratch space independent of both the entry count and file size.
var archiveCopyBuffers = sync.Pool{New: func() any { return new([32 * 1024]byte) }}

func copyArchiveData(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := archiveCopyBuffers.Get().(*[32 * 1024]byte)
	defer archiveCopyBuffers.Put(buf)
	// Hide ReaderFrom and WriterTo so even file-to-file copies check
	// cancellation between chunks and use the supplied buffer.
	return io.CopyBuffer(struct{ io.Writer }{dst}, cancelableReader{ctx, src}, buf[:])
}

func addArchiveFile(ctx context.Context, archive archiveEntries, name, source string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	entry, err := archive.Create(name)
	if err != nil {
		return err
	}
	_, err = copyArchiveData(ctx, entry, in)
	return err
}

func safeFilename(value string) string {
	name := path.Base(strings.ReplaceAll(value, `\`, "/"))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "attachment"
	}
	return name
}

func escape(value string) string { return html.EscapeString(value) }
func plain(source string) string {
	t := html.NewTokenizer(strings.NewReader(source))
	var out strings.Builder
	for {
		switch t.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(out.String())
		case html.TextToken:
			out.Write(t.Text())
			out.WriteByte(' ')
		}
	}
}

type importEntry struct{ path, title, html string }

func importDoc(filename string, b []byte) (importEntry, bool, error) {
	ext := strings.ToLower(path.Ext(filename))
	title := strings.TrimSuffix(path.Base(filename), ext)
	switch ext {
	case ".md", ".markdown":
		var out bytes.Buffer
		if err := goldmark.New(goldmark.WithExtensions(extension.GFM)).Convert(b, &out); err != nil {
			return importEntry{}, false, err
		}
		return importEntry{filename, title, out.String()}, true, nil
	case ".html", ".htm":
		tokenizer := html.NewTokenizer(bytes.NewReader(b))
		for tokenizer.Next() != html.ErrorToken {
			t := tokenizer.Token()
			if t.Type == html.StartTagToken && t.Data == "title" && tokenizer.Next() == html.TextToken {
				if name := strings.TrimSpace(tokenizer.Token().Data); name != "" {
					title = name
				}
				break
			}
		}
		return importEntry{filename, title, string(b)}, true, nil
	}
	return importEntry{}, false, nil
}

func (s *Server) importPages(w http.ResponseWriter, r *http.Request, u User) error {
	// This endpoint imports at the space root. Never silently redirect an
	// explicit parent destination (including a read-only archive) to the root.
	if parent := r.URL.Query().Get("parent"); parent != "" && parent != "0" {
		return sql.ErrNoRows
	}
	space := parseID(r.URL.Query().Get("space"))
	if !can(s.db, u, space, true) {
		return sql.ErrNoRows
	}
	select {
	case s.imports <- struct{}{}:
		defer func() { <-s.imports }()
	default:
		return problem{503, "上传服务繁忙，请稍后重试"}
	}
	r.Body = maxRequestBody(w, r.Body, maxFile+65536)
	multipart, err := r.MultipartReader()
	if err != nil {
		return problem{400, "请选择导入文件"}
	}
	entries := []importEntry{}
	assets := map[string][]byte{}
	total, count := 0, 0
	add := func(name string, data []byte) error {
		count++
		if count > 1000 {
			return problem{400, "ZIP 无效或文件过多"}
		}
		total += len(data)
		if total > 64<<20 {
			return problem{400, "解压后的导入内容超过 64 MiB"}
		}
		entry, isDoc, err := importDoc(name, data)
		if err != nil {
			return err
		}
		if isDoc {
			entries = append(entries, entry)
		} else {
			assets[name] = data
		}
		return nil
	}
	for {
		part, err := multipart.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return problem{400, "无法读取导入文件"}
		}
		b, err := io.ReadAll(io.LimitReader(part, maxFile+1))
		part.Close()
		if err != nil || len(b) > maxFile {
			return problem{400, "导入文件过大"}
		}
		name := part.FileName()
		if !strings.EqualFold(path.Ext(name), ".zip") {
			if err = add(name, b); err != nil {
				return err
			}
			continue
		}
		archive, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil || len(archive.File) > 1000 {
			return problem{400, "ZIP 无效或文件过多"}
		}
		for _, item := range archive.File {
			if item.FileInfo().IsDir() {
				continue
			}
			if item.UncompressedSize64 > maxFile {
				return problem{400, "ZIP 内文件过大"}
			}
			stream, err := item.Open()
			if err != nil {
				return err
			}
			content, err := io.ReadAll(io.LimitReader(stream, maxFile+1))
			stream.Close()
			if err != nil {
				return err
			}
			if len(content) > maxFile {
				return problem{400, "ZIP 内文件过大"}
			}
			if err = add(path.Clean(item.Name), content); err != nil {
				return err
			}
		}
	}
	if len(entries) == 0 {
		return problem{400, "没有可导入的 Markdown 或 HTML 文档"}
	}
	if err := s.publishImport(r, u, space, entries, assets, s.storeDocument); err != nil {
		return err
	}
	write(w, 201, map[string]int{"count": len(entries)})
	return nil
}

func rewriteReferences(source string, replace func(string) (string, error)) (string, error) {
	t := html.NewTokenizer(strings.NewReader(source))
	var out strings.Builder
	inHead := false
	for {
		switch t.Next() {
		case html.ErrorToken:
			if t.Err() == io.EOF {
				return out.String(), nil
			}
			return "", t.Err()
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			tag := t.Token()
			if tag.Data == "head" {
				inHead = tag.Type != html.EndTagToken
				continue
			}
			if inHead {
				continue
			}
			for i, attr := range tag.Attr {
				if attr.Key == "src" || attr.Key == "href" {
					value, err := replace(attr.Val)
					if err != nil {
						return "", err
					}
					tag.Attr[i].Val = value
				}
				if attr.Key == "data-source" && strings.HasPrefix(attr.Val, "{") {
					var drawing map[string]string
					if json.Unmarshal([]byte(attr.Val), &drawing) == nil && drawing["preview"] != "" && drawing["file"] != "" {
						for _, key := range []string{"file", "preview"} {
							value, err := replace(drawing[key])
							if err != nil {
								return "", err
							}
							drawing[key] = value
						}
						source, err := json.Marshal(drawing)
						if err != nil {
							return "", err
						}
						tag.Attr[i].Val = string(source)
					}
				}
			}
			out.WriteString(tag.String())
		default:
			if !inHead {
				out.Write(t.Raw())
			}
		}
	}
}

type attachment struct{ id, name, mime string }

func attachments(q reader, id int64) ([]attachment, error) {
	rows, err := q.Query("SELECT id,name,mime FROM files WHERE page_id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []attachment{}
	for rows.Next() {
		var file attachment
		if err = rows.Scan(&file.id, &file.name, &file.mime); err != nil {
			return nil, err
		}
		items = append(items, file)
	}
	return items, rows.Err()
}

func (s *Server) copyPage(w http.ResponseWriter, r *http.Request, u User) error {
	var dest bulkDestination
	if err := read(w, r, &dest); err != nil {
		return err
	}
	id, err := s.publishCopy(r, u, dest, s.storeDocument)
	if err != nil {
		return err
	}
	write(w, 201, map[string]int64{"id": id})
	return nil
}
