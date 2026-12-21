package knovia

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// This route family never enters the browser session or public-share paths.
// The raw bearer is used only to find its digest. Object IDs, filters, caller
// request IDs and arbitrary paths are never audit fields or error messages.
type apiRequest struct {
	apiScope
	user                         User
	id, expires                  int64
	hash, requestID, action      string
	spaces, actions, allow, etag string
	committed                    int
	data                         any
	file                         *os.File
	name                         string
	size                         int64
	recheck                      func(*sql.Tx) error
}

var apiCodes = map[int]string{
	400: "invalid_request", 401: "invalid_token", 404: "not_found", 405: "method_not_allowed",
	409: "conflict", 412: "precondition_failed", 413: "request_too_large", 422: "unsupported_content",
	428: "precondition_required", 429: "rate_limited", 500: "internal_error", 503: "server_busy", 507: "insufficient_storage",
}

func apiStatus(err error) int {
	var p problem
	switch {
	case err == nil:
		return 200
	case errors.Is(err, sql.ErrNoRows), errors.As(err, &p) && p.code == 403:
		return 404
	case errors.As(err, &p) && apiCodes[p.code] != "":
		return p.code
	default:
		return 500
	}
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	a := apiRequest{requestID: rand.Text(), action: "api.request"}
	w.Header().Set("X-Request-ID", a.requestID)
	status := 429
	// Bound requests before touching the database, including anonymous failures.
	if wait := s.apiLimits.take("source:"+s.auth.client(r).String(), time.Second/4, 240, time.Now()); wait > 0 {
		retryAuth(w, wait)
	} else {
		err := s.authorizeAPI(w, r, &a)
		if err == nil {
			err = s.dispatchAPI(w, r, &a)
		}
		if a.file != nil {
			defer a.file.Close()
		}
		status = a.committed
		if status == 0 {
			status = s.finishAPI(r, &a, apiStatus(err))
		}
	}
	if status >= 400 {
		if status == 401 {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		if status == 405 {
			w.Header().Set("Allow", a.allow)
		}
		write(w, status, map[string]string{"code": apiCodes[status], "requestId": a.requestID})
		return
	}
	if a.file != nil {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.name}))
		w.Header().Set("Content-Length", strconv.FormatInt(a.size, 10))
		_, _ = io.CopyN(w, a.file, a.size)
		return
	}
	if a.etag != "" {
		w.Header().Set("ETag", a.etag)
	}
	write(w, status, a.data)
}

func (s *Server) authorizeAPI(w http.ResponseWriter, r *http.Request, a *apiRequest) error {
	invalid := problem{401, ""}
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(r.Header.Values("Authorization")) != 1 || !ok || !strings.EqualFold(scheme, "Bearer") || len(value) != 68 || !strings.HasPrefix(value, "knv_") {
		return invalid
	}
	a.hash = digest(value)
	var start, calls int64
	// Charge before search and file work. One serialized update enforces the
	// per-token window across concurrent requests, rotations and restarts.
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT id,user_id,spaces,actions,expires_at,window_at,calls FROM api_tokens
 WHERE digest=? AND (SELECT enabled FROM api_settings) AND user_id NOT IN (SELECT user_id FROM suspended_users)`, a.hash).Scan(&a.id, &a.user.ID, &a.spaces, &a.actions, &a.expires, &start, &calls)
	if err == sql.ErrNoRows {
		return invalid
	}
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if a.expires <= now {
		return invalid
	}
	if err = a.decode(a.spaces, a.actions); err != nil {
		return err
	}
	if !a.Actions.Has("read") || len(a.Spaces) == 0 || slices.Contains(a.Spaces, 0) {
		return invalid
	}
	if start+60 <= now {
		start, calls = now, 0
	}
	if calls >= 60 {
		return retryAuth(w, time.Duration(start+60-now)*time.Second)
	}
	if _, err = tx.Exec("UPDATE api_tokens SET last_used=?,window_at=?,calls=? WHERE id=?", now, start, calls+1, a.id); err != nil {
		return err
	}
	return tx.Commit()
}

// Also pin the owner and scope to those used during admission. The final
// check runs under the same writer as the read projection or mutation.
func (a *apiRequest) active(q reader) error {
	var ok bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM api_tokens WHERE id=? AND user_id=? AND digest=?
 AND spaces=? AND actions=? AND expires_at>unixepoch() AND (SELECT enabled FROM api_settings)
 AND user_id NOT IN (SELECT user_id FROM suspended_users))`, a.id, a.user.ID, a.hash, a.spaces, a.actions).Scan(&ok)
	if err == nil && !ok {
		return problem{401, ""}
	}
	return err
}

// Serialize the last authorization check and audit with pending revocations.
// Return materialized JSON (or an already-open file) after releasing SQLite.
func (s *Server) finishAPI(r *http.Request, a *apiRequest, status int) int {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return 500
	}
	defer tx.Rollback()
	if status == 200 {
		if err = a.active(tx); err == nil {
			err = a.recheck(tx)
		}
		status = apiStatus(err)
	}

	result := "success"
	if status >= 500 {
		result = "failed"
	} else if status >= 400 {
		result = "rejected"
	}
	code := strconv.Itoa(status)
	if err = apiAudit(tx, a.user.ID, a.id, "api", a.action, result, a.requestID, code); err != nil {
		return 500
	}
	if status != 200 && a.user.ID != 0 {
		if err = apiNotice(tx, a.user.ID, a.id, "apiFailure", a.action+" "+code, a.expires); err != nil {
			return 500
		}
	}
	if tx.Commit() != nil {
		return 500
	}
	return status
}

func (s *Server) readAPI(r *http.Request, a *apiRequest) error {
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 || len(r.URL.RawQuery) > 8192 {
		return problem{413, ""}
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return problem{400, ""}
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	if path == "search" {
		a.action = "api.search"
		return s.apiSearch(r, a, params)
	}
	if path == "spaces" {
		a.action = "api.spaces"
		if len(params) > 0 {
			return problem{400, ""}
		}
		a.recheck = func(tx *sql.Tx) error {
			spaces, err := apiMemberSpaces(tx, a.user)
			if err != nil {
				return err
			}
			a.data = map[string]any{"spaces": slices.DeleteFunc(spaces, func(space apiSpace) bool { return !slices.Contains(a.Spaces, space.ID) })}
			return nil
		}
		return nil
	}
	family, id, _ := strings.Cut(path, "/")
	switch family {
	case "pages":
		a.action = "api.page"
		if len(params) > 0 && (len(params) != 1 || len(params["format"]) != 1 || params.Get("format") != "markdown") {
			return problem{400, ""}
		}
		page, err := strconv.ParseInt(id, 10, 64)
		if err != nil || page <= 0 || strconv.FormatInt(page, 10) != id {
			return sql.ErrNoRows
		}
		return s.apiPage(r, a, page, params.Has("format"))
	case "files":
		a.action = "api.file"
		if len(params) > 0 {
			return problem{400, ""}
		}
		if !documentVersion.MatchString(id) || !a.Actions.Has("download") {
			return sql.ErrNoRows
		}
		return s.apiDownload(r, a, id)
	}
	return sql.ErrNoRows
}

func (s *Server) apiPage(r *http.Request, a *apiRequest, id int64, markdown bool) error {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if markdown {
		a.action = "api.export"
		if !a.Actions.Has("export") {
			return sql.ErrNoRows
		}
	}
	p, err := s.live(tx, a.user, id, false)
	if err != nil {
		return err
	}
	if !slices.Contains(a.Spaces, p.Space) || p.ArchivedAt != 0 || markdown && !p.Abilities.Has("export") {
		return sql.ErrNoRows
	}
	if err = s.loadPage(&p); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	body := p.Body
	if markdown {
		// A text export carries no automatically resolved cross-page titles or
		// local file URLs. File discovery and download require their own grant.
		source, err := rewritePageTree(p.HTML, func(root *html.Node) (bool, error) {
			for n := range root.Descendants() {
				if n.Type != html.ElementNode {
					continue
				}
				if n.Data == "a" || n.Data == "img" || n.Data == "span" {
					n.Attr = slices.DeleteFunc(n.Attr, func(attr html.Attribute) bool {
						if attr.Key == "data-page-ref" || attr.Key == "data-local-url" {
							return true
						}
						if attr.Key != "href" && attr.Key != "src" {
							return false
						}
						u, err := url.Parse(attr.Val)
						return err != nil || attachmentReference(u) != "" || len(pageURLTargets(attr.Val)) != 0
					})
				}
			}
			return true, nil
		})
		if err != nil {
			return err
		}
		body, err = exportMarkdown(source)
		if err != nil {
			return err
		}
	} else if body == "" {
		body = plain(p.HTML)
	}
	if !markdown {
		a.etag = apiPageTag(p)
	}
	a.data = map[string]any{"id": p.ID, "space": p.Space, "title": p.Title, "updated": p.Updated, "revision": p.Revision, "body": body}
	a.recheck = func(tx *sql.Tx) error {
		latest, err := s.live(tx, a.user, id, false)
		if err != nil {
			return err
		}
		if latest.ArchivedAt != 0 || apiPageTag(latest) != apiPageTag(p) || markdown && !latest.Abilities.Has("export") {
			return sql.ErrNoRows
		}
		return nil
	}
	return nil
}
