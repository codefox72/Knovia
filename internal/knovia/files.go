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
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
	page := pageID(r)
	return s.receiveAttachment(w, r, func(q reader) error {
		if _, err := s.live(q, u, page, true); err != nil {
			return err
		}
		return requireDirectPageEdit(q, page)
	}, func(tx *sql.Tx, file attachment) error {
		_, err := tx.Exec("INSERT INTO files VALUES(?,?,?,?)", file.id, page, file.name, file.mime)
		return err
	})
}

func (s *Server) uploadReviewDraftFile(w http.ResponseWriter, r *http.Request, u User) error {
	page, draft := pageID(r), parseID(r.URL.Query().Get("draftId"))
	return s.receiveAttachment(w, r, func(q reader) error {
		return reviewDraftUploadAccess(q, u, page, draft)
	}, func(tx *sql.Tx, file attachment) error {
		if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO review_draft_files(id,draft_id,name,mime) VALUES(?,?,?,?)", file.id, draft, file.name, file.mime)
		return err
	})
}

func (s *Server) receiveAttachment(w http.ResponseWriter, r *http.Request, authorize func(reader) error, insert func(*sql.Tx, attachment) error) error {
	if err := authorize(s.db); err != nil {
		return err
	}
	r.Body = maxRequestBody(w, r.Body, maxFile+65536)
	reader, err := r.MultipartReader()
	if err != nil {
		return problem{400, "请选择一个文件"}
	}
	part, err := reader.NextPart()
	if err != nil || part.FileName() == "" {
		return problem{400, "请选择一个文件"}
	}
	defer part.Close()
	b, err := io.ReadAll(io.LimitReader(part, maxFile+1))
	if err != nil || len(b) > maxFile {
		return problem{400, "附件最大 20 MiB"}
	}
	id, err := token()
	if err != nil {
		return err
	}
	path := filepath.Join(s.uploads, id)
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			os.Remove(path)
		}
	}()
	_, err = out.Write(b)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = authorize(tx); err != nil {
		return err
	}
	kind := attachmentMIME(b, part.FileName())
	if err = insert(tx, attachment{id: id, name: part.FileName(), mime: kind}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	write(w, 201, map[string]string{"id": id, "url": "/files/" + id, "name": part.FileName(), "mime": kind})
	return nil
}
func (s *Server) attachmentAccess(q reader, id string, u User) (attachment, error) {
	if u.ID == 0 {
		return attachment{}, sql.ErrNoRows
	}
	file := attachment{id: id}
	var page int64
	err := q.QueryRow("SELECT page_id,name,mime FROM files WHERE id=?", id).Scan(&page, &file.name, &file.mime)
	if errors.Is(err, sql.ErrNoRows) {
		var draft int64
		err = q.QueryRow("SELECT draft_id,name,mime FROM review_draft_files WHERE id=?", id).Scan(&draft, &file.name, &file.mime)
		if !errors.Is(err, sql.ErrNoRows) {
			if err == nil {
				_, err = reviewDraftFileAccess(q, u, draft, false)
				if errors.Is(err, sql.ErrNoRows) {
					err = s.archivedDraftFileAccess(q, u, draft)
				}
			}
			return file, err
		}
		var space int64
		err = q.QueryRow("SELECT space_id,name,mime FROM retained_files WHERE id=?", id).Scan(&space, &file.name, &file.mime)
		if errors.Is(err, sql.ErrNoRows) && u.Admin {
			err = q.QueryRow("SELECT name,mime FROM detached_files WHERE id=?", id).Scan(&file.name, &file.mime)
			return file, err
		}
		if err == nil && !can(q, u, space, false) {
			err = sql.ErrNoRows
		}
		return file, err
	}
	if err != nil {
		return file, err
	}
	_, err = s.live(q, u, page, false)
	return file, err
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, u User) error {
	metadata, err := s.attachmentAccess(s.db, r.PathValue("id"), u)
	if err != nil {
		return err
	}
	return s.serveAttachment(w, r, metadata)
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
	switch {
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
	ID      string `json:"id"`
	Name    string `json:"name"`
	MIME    string `json:"mime"`
	Size    int64  `json:"size"`
	Preview string `json:"preview,omitempty"`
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
	header := make([]byte, 512)
	n, err := file.ReadAt(header, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		file.Close()
		return nil, nil, fileMetadata{}, err
	}
	kind := attachmentMIME(header[:n], metadata.name)
	result := fileMetadata{ID: metadata.id, Name: metadata.name, MIME: kind, Size: info.Size()}
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp", "image/x-icon":
		result.Preview = "image"
	case "application/pdf":
		result.Preview = "pdf"
	case "text/plain":
		result.Preview = "text"
	case "text/markdown":
		result.Preview = "markdown"
	default:
		if strings.HasPrefix(kind, "audio/") {
			result.Preview = "audio"
		} else if strings.HasPrefix(kind, "video/") {
			result.Preview = "video"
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
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || !documentVersion.MatchString(id) {
			continue
		}
		seen[id] = true
		metadata, err := s.attachmentAccess(s.db, id, u)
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
		file.Close()
		result = append(result, item)
	}
	write(w, http.StatusOK, result)
	return nil
}

func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, metadata attachment) error {
	file, info, item, err := s.openAttachment(metadata)
	if err != nil {
		return err
	}
	defer file.Close()
	mode := "attachment"
	if r.URL.Query().Get("download") != "1" && (item.Preview == "image" || (r.URL.Query().Get("preview") == "1" && item.Preview != "")) {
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
	q := exportQueries{ctx, s.db}
	p, err := s.live(q, u, pageID(r), false)
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(q, r)
	if err != nil {
		return err
	}
	options := r.URL.Query()
	markdown := options.Get("format") == "markdown"
	if options.Get("zip") != "1" {
		if err := s.loadPage(&p); err != nil {
			return err
		}
		if !(markdown && options.Get("source") == "1") {
			p.HTML, err = newPageTitleLookup(q, u, site).project(p.HTML)
			if err != nil {
				return err
			}
		}
		document := exportHTML(p.Title, p.HTML)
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
		releaseDocuments()
		if err := ctx.Err(); err != nil {
			return err
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": p.Title + ext}))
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
	return s.exportArchive(ctx, w, releaseDocuments, p.Title, permittedPages(q, u, pages), markdown, options.Get("attachments") != "0", u, site)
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
	return s.exportArchive(ctx, w, releaseDocuments, name, permittedPages(q, u, pages), r.URL.Query().Get("format") == "markdown", true, u, site)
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

func exportSourceMarkdown(source string) (string, error) {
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
	return conv.ConvertString(source)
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

func (s *Server) exportArchive(ctx context.Context, w http.ResponseWriter, releaseDocuments func(), name string, pages []Page, markdown, includeAttachments bool, u User, site pageLinkSite) error {
	file, err := os.CreateTemp("", "knovia-export-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	archive := zip.NewWriter(file)
	if err = s.writeReadingArchive(ctx, archive, "", pages, markdown, includeAttachments, u, site); err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	releaseDocuments()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	_, err = io.Copy(w, cancelableReader{ctx, file})
	return err
}

func (s *Server) writeReadingArchive(ctx context.Context, archive *zip.Writer, root string, pages []Page, markdown, includeAttachments bool, u User, site pageLinkSite) error {
	q := exportQueries{ctx, s.db}
	byID := make(map[int64]Page, len(pages))
	attachmentNames := map[string]string{}
	var allFiles []attachment
	for _, page := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		byID[page.ID] = page
		if !includeAttachments {
			continue
		}
		files, err := attachments(q, page.ID)
		if err != nil {
			return err
		}
		for _, file := range files {
			attachmentNames[file.id] = "files/" + file.id + "/" + url.PathEscape(safeFilename(file.name))
			allFiles = append(allFiles, file)
		}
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
		index, err := archive.Create(root + "目录.md")
		if err != nil {
			return err
		}
		if _, err := io.WriteString(index, "# 文档目录\n\n"); err != nil {
			return err
		}
		for _, page := range pages {
			title := strings.Join(strings.Fields(page.Title), " ")
			title = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(title)
			if _, err := fmt.Fprintf(index, "- [%s](%s)\n", title, location(page)); err != nil {
				return err
			}
		}
	}
	lookup := newPageTitleLookup(q, u, site)
	for _, item := range pages {
		lookup.titles[item.ID] = item.Title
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
			if err != nil || parsed.Host != "" || parsed.Scheme != "" || !strings.HasPrefix(parsed.Path, "/") {
				return ref, nil
			}
			if id := attachmentReference(parsed); includeAttachments && id != "" {
				name, ok := attachmentNames[id]
				if !ok {
					file, err := s.attachmentAccess(q, id, u)
					if errors.Is(err, sql.ErrNoRows) {
						attachmentNames[id] = ""
						return ref, nil
					}
					if err != nil {
						return "", err
					}
					name = "files/" + file.id + "/" + url.PathEscape(safeFilename(file.name))
					attachmentNames[id] = name
					allFiles = append(allFiles, file)
				}
				if name != "" {
					return prefix + name, nil
				}
			}
			return ref, nil
		})
		if err != nil {
			return err
		}
		document := exportHTML(item.Title, rendered)
		if markdown {
			document, err = exportMarkdown(rendered)
			if err != nil {
				return err
			}
			document = "# " + strings.Join(strings.Fields(item.Title), " ") + "\n\n" + document
		}
		if _, err = io.WriteString(entry, document); err != nil {
			return err
		}
	}
	for _, file := range allFiles {
		name := root + "files/" + file.id + "/" + safeFilename(file.name)
		if err := addArchiveFile(ctx, archive, name, filepath.Join(s.uploads, file.id)); err != nil {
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

func addArchiveFile(ctx context.Context, archive *zip.Writer, name, source string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	entry, err := archive.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, cancelableReader{ctx, in})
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
	space := parseID(r.URL.Query().Get("space"))
	if !can(s.db, u, space, true) {
		return sql.ErrNoRows
	}
	r.Body = maxRequestBody(w, r.Body, maxFile+65536)
	multipart, err := r.MultipartReader()
	if err != nil {
		return problem{400, "请选择导入文件"}
	}
	entries := []importEntry{}
	assets := map[string][]byte{}
	total := 0
	add := func(name string, data []byte) error {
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
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !can(tx, u, space, true) {
		return sql.ErrNoRows
	}
	byPath := map[string]int64{}
	byStem := map[string]int64{}
	createdAt := time.Now().Unix()
	for _, entry := range entries {
		if byPath[entry.path] != 0 {
			return problem{400, "导入包有同名页面"}
		}
		id, err := nextPageID(tx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO pages(id,space_id,title,sort,updated) VALUES(?,?,?,?,?)", id, space, entry.title, createdAt, createdAt); err != nil {
			return err
		}
		if err = recordPageCreation(tx, id, u.ID, createdAt); err != nil {
			return err
		}
		byPath[entry.path] = id
		byStem[strings.TrimSuffix(entry.path, path.Ext(entry.path))] = id
	}
	files := []string{}
	committed := false
	defer func() {
		if !committed {
			for _, id := range files {
				_ = os.Remove(filepath.Join(s.uploads, id))
			}
		}
	}()
	for _, entry := range entries {
		id := byPath[entry.path]
		parent := byStem[path.Dir(entry.path)]
		localFiles := map[string]string{}
		rendered, err := rewriteReferences(entry.html, func(raw string) (string, error) {
			u, err := url.Parse(raw)
			if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") {
				return raw, nil
			}
			key := path.Join(path.Dir(entry.path), u.Path)
			if target := byPath[key]; target != 0 {
				return fmt.Sprintf("/?page=%d", target), nil
			}
			b, ok := assets[key]
			if !ok {
				return raw, nil
			}
			if fileID := localFiles[key]; fileID != "" {
				return "/files/" + fileID, nil
			}
			fileID, err := token()
			if err != nil {
				return "", err
			}
			if err = os.WriteFile(filepath.Join(s.uploads, fileID), b, 0600); err != nil {
				return "", err
			}
			files = append(files, fileID)
			if _, err = tx.Exec("INSERT INTO files VALUES(?,?,?,?)", fileID, id, safeFilename(key), http.DetectContentType(b)); err != nil {
				return "", err
			}
			localFiles[key] = fileID
			return "/files/" + fileID, nil
		})
		if err != nil {
			return err
		}
		rendered, err = s.cleanPageHTML(rendered)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE pages SET parent_id=nullif(?,0),body=? WHERE id=?", parent, plain(rendered), id); err != nil {
			return err
		}
		if err = s.storePage(tx, id, entry.title, rendered, plain(rendered), ""); err != nil {
			return err
		}
		if err = updateLinks(tx, id, rendered); err != nil {
			return err
		}
		if err = s.recordHistoryEdit(tx, Page{ID: id}, u.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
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
	var dest struct{ Space, Parent int64 }
	if err := read(w, r, &dest); err != nil {
		return err
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	root, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if err := checkSubtreeRights(tx, u, root.ID, false); err != nil {
		return err
	}
	restricted, err := subtreeRestricted(tx, root.ID)
	if err != nil {
		return err
	}
	if root.Restricted || restricted {
		return problem{409, "受限页面或包含受限页面的目录不能复制"}
	}
	if dest.Parent == 0 && !can(tx, u, dest.Space, true) {
		return sql.ErrNoRows
	}
	if dest.Parent != 0 {
		p, err := s.live(tx, u, dest.Parent, true)
		if err != nil {
			return err
		}
		if p.Space != dest.Space {
			return problem{400, "无效的目标空间"}
		}
	}
	pages, err := s.list(tx, subtree+"SELECT "+pageFields+" FROM pages JOIN tree USING(id) WHERE deleted=0", root.ID)
	if err != nil {
		return err
	}
	children := map[int64][]Page{}
	for _, page := range pages {
		if page.ID != root.ID {
			children[page.Parent] = append(children[page.Parent], page)
		}
	}
	created := []string{}
	committed := false
	defer func() {
		if !committed {
			for _, id := range created {
				_ = os.Remove(filepath.Join(s.uploads, id))
			}
		}
	}()
	copied := map[int64]int64{}
	documents := map[int64]Page{}
	createdAt := time.Now().Unix()
	var duplicate func(Page, int64) (int64, error)
	duplicate = func(page Page, parent int64) (int64, error) {
		title := page.Title
		if page.ID == root.ID {
			title += "（副本）"
		}
		id, err := nextPageID(tx)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec("INSERT INTO pages(id,space_id,parent_id,title,tags,body,sort,updated) VALUES(?,?,nullif(?,0),?,?,?,?,?)", id, dest.Space, parent, title, page.Tags, page.Body, page.Sort, createdAt); err != nil {
			return 0, err
		}
		if err = recordPageCreation(tx, id, u.ID, createdAt); err != nil {
			return 0, err
		}
		copied[page.ID] = id
		files, err := attachments(tx, page.ID)
		if err != nil {
			return 0, err
		}
		for _, file := range files {
			to, err := token()
			if err != nil {
				return 0, err
			}
			if err = os.Link(filepath.Join(s.uploads, file.id), filepath.Join(s.uploads, to)); err != nil {
				return 0, err
			}
			created = append(created, to)
			if _, err = tx.Exec("INSERT INTO files VALUES(?,?,?,?)", to, id, file.name, file.mime); err != nil {
				return 0, err
			}
			page.HTML = strings.ReplaceAll(page.HTML, "/files/"+file.id, "/files/"+to)
		}
		page.Title = title
		documents[id] = page
		for _, child := range children[page.ID] {
			if _, err = duplicate(child, id); err != nil {
				return 0, err
			}
		}
		return id, nil
	}
	id, err := duplicate(root, dest.Parent)
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(tx, r)
	if err != nil {
		return err
	}
	for pageID, page := range documents {
		document, err := site.copiedPageLinks(page.HTML, copied)
		if err != nil {
			return err
		}
		if err = s.storePage(tx, pageID, page.Title, document, page.Body, ""); err != nil {
			return err
		}
		if err = updateLinks(tx, pageID, document); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	write(w, 201, map[string]int64{"id": id})
	return nil
}
