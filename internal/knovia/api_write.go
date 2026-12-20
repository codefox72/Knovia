package knovia

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var apiInvalid = problem{400, ""}
var apiConflict = problem{409, ""}
var apiUnsupported = problem{422, ""}
var apiKeyFormat = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// Only these methods and exact paths can enter the write handlers. A bearer
// never authenticates a session route, even when a browser also sends cookies.
func (s *Server) dispatchAPI(w http.ResponseWriter, r *http.Request, a *apiRequest) error {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	a.allow = "GET"
	var page int64
	var scope, method string
	switch {
	case path == "pages":
		scope, method, a.allow, a.action = "create", "POST", "POST", "api.createPage"
	case strings.HasPrefix(path, "pages/"):
		id, suffix, more := strings.Cut(path[len("pages/"):], "/")
		page = parseID(id)
		if page < 1 || strconv.FormatInt(page, 10) != id {
			return sql.ErrNoRows
		}
		switch {
		case !more:
			scope, method, a.allow, a.action = "update", "PUT", "GET, PUT", "api.update"
		case suffix == "drafts":
			scope, method, a.allow, a.action = "draft", "POST", "POST", "api.draft"
		case suffix == "files":
			scope, method, a.allow, a.action = "upload", "POST", "POST", "api.upload"
		default:
			return sql.ErrNoRows
		}
	case path != "spaces" && path != "search" && !strings.HasPrefix(path, "files/"):
		return sql.ErrNoRows
	}
	if r.Method == "GET" && a.allow != "POST" {
		return s.readAPI(r, a)
	}
	if r.Method != method || !a.Actions.Has(scope) {
		return problem{405, ""}
	}
	if len(r.URL.RawQuery) > 8192 {
		return problem{413, ""}
	}
	if r.Header.Get("Content-Encoding") != "" || scope != "upload" && r.URL.RawQuery != "" {
		return apiInvalid
	}
	switch scope {
	case "create":
		return s.apiCreatePage(w, r, a)
	case "update":
		return s.apiUpdatePage(w, r, a, page)
	case "draft":
		return s.apiDraft(w, r, a, page)
	case "upload":
		return s.apiUpload(w, r, a, page)
	}
	return sql.ErrNoRows
}

// Include the page identity as well as the revision. A change of space,
// document, metadata or collaboration epoch invalidates a prior read.
func apiPageTag(p Page) string {
	return `"` + digest(fmt.Sprintf("%d:%d:%d:%d:%d:%s:%s", p.ID, p.Space, p.Revision, p.Epoch, p.Updated, p.document, p.Title)) + `"`
}

func apiCheckTag(r *http.Request, p Page) error {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		return problem{428, ""}
	}
	if len(values) != 1 || values[0] != apiPageTag(p) {
		return problem{412, ""}
	}
	return nil
}

// Audit success atomically with the object. Failed transactions go through
// finishAPI after rollback so only committed writes receive a success record.
func (a *apiRequest) auditWrite(tx *sql.Tx, status int) error {
	if err := a.active(tx); err != nil {
		return err
	}
	return apiAudit(tx, a.user.ID, a.id, "api", a.action, "success", a.requestID, strconv.Itoa(status))
}

func (a *apiRequest) commitWrite(tx *sql.Tx, status int, data any) error {
	if err := a.auditWrite(tx, status); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.data, a.committed = data, status
	return nil
}

func (a *apiRequest) pageResult(p Page) {
	a.etag = apiPageTag(p)
	a.data = map[string]int64{"id": p.ID, "revision": p.Revision}
}

// Each write has a flat, case-sensitive schema. Do not let a duplicate
// field silently replace an earlier value, or null select a default target.
func readAPIJSON(w http.ResponseWriter, r *http.Request, fields map[string]any) error {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		return apiInvalid
	}
	raw, err := io.ReadAll(maxRequestBody(w, r.Body, 1<<20))
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		return problem{413, ""}
	}
	if err != nil || !utf8.Valid(raw) {
		return apiInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return apiInvalid
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil {
			return apiInvalid
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, fields[key]) != nil {
			return apiInvalid
		}
		delete(fields, key)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return apiInvalid
	}
	return nil
}

func apiValidTitle(title string) bool {
	return strings.TrimSpace(title) != "" && utf8.RuneCountInString(title) <= 240 && !strings.ContainsFunc(title, unicode.IsControl)
}

func apiParagraphs(body string) string {
	if body == "" {
		return ""
	}
	return "<p>" + strings.ReplaceAll(escape(body), "\n", "</p><p>") + "</p>"
}

func apiText(body string) (string, error) {
	if strings.Count(body, "\n") >= 4096 || strings.ContainsFunc(body, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }) {
		return "", apiInvalid
	}
	return apiParagraphs(body), nil
}

// Permit only lossless replacements. Even an apparently plain paragraph
// might carry a block identity, file, protected task or collaborative state.
func apiPlainPage(p Page) bool {
	if p.State != "" || len(p.tasks) > 0 {
		return false
	}
	return p.HTML == "" || p.HTML == apiParagraphs(p.Body) || p.Body == "" && (p.HTML == "<p></p>" || p.HTML == apiParagraphs(plain(p.HTML)))
}

func (s *Server) apiWritePage(q reader, a *apiRequest, id int64, edit bool) (Page, error) {
	p, err := s.live(q, a.user, id, edit)
	if err == nil && (!slices.Contains(a.Spaces, p.Space) || p.ArchivedAt != 0 || !spaceHasManager(q, p.Space)) {
		return Page{}, sql.ErrNoRows
	}
	return p, err
}

func (s *Server) apiUpload(w http.ResponseWriter, r *http.Request, a *apiRequest, id int64) error {
	var draft int64
	if r.URL.RawQuery != "" {
		params, err := url.ParseQuery(r.URL.RawQuery)
		raw := params.Get("draftId")
		draft = parseID(raw)
		if err != nil || len(params) != 1 || len(params["draftId"]) != 1 || draft < 1 || raw != strconv.FormatInt(draft, 10) {
			return apiInvalid
		}
		if !a.Actions.Has("draft") {
			return sql.ErrNoRows
		}
	}
	if r.ContentLength > maxFile+65536 {
		return problem{413, ""}
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" || len(r.Header.Values("Content-Type")) != 1 {
		return apiInvalid
	}
	return s.receiveAttachment(w, r, a.user, id, draft, a)
}
