package knovia

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/microcosm-cc/bluemonday"

	"modernc.org/sqlite"
)

//go:embed schema.sql
var schema embed.FS

//go:embed share_unavailable.html
var shareUnavailablePage []byte

// Leave room in the read pool for short operations such as checking a
// session while two users are running full document searches.
const maxConcurrentSearches = 2

type Server struct {
	embeddingMu         sync.Mutex
	embeddings          atomic.Pointer[embeddingService]
	embeddingGate       chan struct{}
	embeddingWake       chan struct{}
	embeddingDone       chan struct{}
	answersMu           sync.RWMutex
	answers             *answerModel
	defaultAnswers      *answerModel
	answerConnection    connectionConfig
	connectionMu        sync.RWMutex
	hookContext         context.Context
	hookStops           map[string]context.CancelFunc
	groupHooks          map[string]*groupHook
	mattermost          map[string]*webhook
	mattermostWorkers   sync.WaitGroup
	identityFlows       identityFlows
	providers           map[string]*identityProvider
	backups             *backupScheduler
	offlineDrill        bool
	database            string
	restoreGeneration   string
	transfers           chan struct{}
	storageWork         sync.RWMutex
	backupMu            sync.Mutex
	reclamation         fileReclamation
	imports             chan struct{}
	searchSlots         chan struct{}
	linkCheckSlot       chan struct{}
	linkSources         []linkSource
	visitorKey          []byte
	apiLimits           authLimits
	auth                *authLimits
	localSetupOnly      bool
	db                  *sql.DB
	readers             *sql.DB
	metrics             sqliteMetrics
	dataLock            *os.File
	mux                 *http.ServeMux
	clean               *bluemonday.Policy
	uploads             string
	documents           string
	documentWrites      sync.RWMutex
	documentSyncs       atomic.Int32
	collab              collaborationHub
	draftCollab         collaborationHub
	closed              chan struct{}
	closeOnce           sync.Once
	historyWake         chan struct{}
	historyDone         chan struct{}
	mailDone            chan struct{}
	verificationDone    chan struct{}
	trashDone           chan struct{}
	linkIndexDone       chan struct{}
	attachmentIndexDone chan struct{}
	attachmentTextDone  chan struct{}
	stopHistory         context.CancelFunc
	basePath            string
	secureCookie        bool
	version             string
}

type User struct {
	lang  language
	ID    int64  `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
}

type problem struct {
	code    int
	message string
}

func (p problem) Error() string { return p.message }

type Options struct {
	ExternalAnswers    *ExternalAnswersConfig
	LocalAnswers       *LocalAnswersConfig
	GroupWebhooks      []GroupWebhook
	MattermostWebhooks []MattermostWebhook
	IdentitySite       string
	IdentityProviders  []IdentityProvider
	managed            []connectionConfig
	BackupDirectories  map[string]string
	offlineDrill       bool
	BackupOnly         bool
	TrustedProxies     string
	LocalSetupOnly     bool
	BasePath           string
	SecureCookie       bool
	Version            string
}

var pathPrefix = regexp.MustCompile(`^(?:/[A-Za-z0-9_-][A-Za-z0-9._~-]*)*$`)

func Open(path string, assets fs.FS) (*Server, error) {
	return OpenWithOptions(path, assets, Options{})
}

func OpenWithOptions(path string, assets fs.FS, options Options) (*Server, error) {
	basePath := strings.TrimSuffix(options.BasePath, "/")
	if !pathPrefix.MatchString(basePath) {
		return nil, fmt.Errorf("invalid URL base path %q", options.BasePath)
	}

	answers, err := configureAnswers(options)
	if err != nil {
		return nil, err
	}
	auth, err := newAuthLimits(options.TrustedProxies)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(path), dataLockName), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	opened := false
	defer func() {
		if !opened {
			lock.Close()
		}
	}()
	if err = tryDataLock(lock); err != nil {
		return nil, fmt.Errorf("lock data directory: %w", err)
	}

	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"}
	if options.offlineDrill {
		options.BackupOnly = true
		uri.RawQuery += "&_pragma=trusted_schema(0)"
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	// A single pooled connection serializes short write transactions.
	db.SetMaxOpenConns(1)
	if err = checkWorkspaceReader(context.Background(), db); err != nil {
		db.Close()
		return nil, err
	}
	source, err := schema.ReadFile("schema.sql")
	if err == nil {
		_, err = db.Exec(string(source) + documentSearchSchema + pageWatchSchema + pageReviewSchema + reviewFilesSchema)
	}
	if err == nil {
		err = upgradeExternalShares(db)
	}
	if err == nil {
		err = upgradeReviewAbandonment(db)
	}
	if err == nil {
		err = upgradePageReviewRounds(db)
	}
	if err == nil {
		err = upgradeSignupApproval(db)
	}
	if err == nil {
		_, err = db.Exec(connectionSchema + identitySchema + activitySchema + deliverySchema + identityNoticeSchema + storageSchema + spaceShortcutSchema + auditSchema + historyLabelSchema + fixedShareSchema + tagSchema + templateSchema + pageTemplateSchema + treeTemplateSchema + templateSubmissionSchema + backupScheduleSchema + verificationSchema + feedbackSchema + pageAccessSchema + handoverSchema + shareReminderSchema + mattermostSchema + groupSchema + groupActive + apiSchema)
	}
	if err == nil {
		err = upgradeGroupChannels(db)
	}
	if err == nil {
		err = upgradePageArchive(db)
	}
	if err == nil {
		err = upgradePageWatches(db)
	}
	if err == nil {
		err = installMattermost(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	p := bluemonday.UGCPolicy()
	p.AllowElements("details", "summary", "input", "sup", "sub", "s", "u", "mark")
	p.AllowAttrs("open").Matching(regexp.MustCompile(`(?i)^(open)?$`)).OnElements("details")
	p.AllowAttrs("color").Matching(fontColor).OnElements("font")
	p.AllowAttrs("data-type", "data-checked", "data-language", "data-local-url", "data-kind", "data-source").OnElements("div", "ul", "li", "pre", "code", "span", "figure")
	p.AllowAttrs("type", "checked", "disabled").OnElements("input")
	p.AllowAttrs("data-footnote", "title").OnElements("sup")
	blockTags := []string{"p", "h1", "h2", "h3", "h4", "h5", "h6"}
	p.AllowAttrs("data-knovia-block").Matching(blockID).OnElements(blockTags...)
	p.AllowAttrs("data-knovia-merged").Matching(mergedIDs).OnElements(blockTags...)
	p.AllowAttrs("data-mention").OnElements("span")
	p.AllowAttrs("data-page-ref").Matching(regexp.MustCompile(`^[1-9][0-9]*$`)).OnElements("span")
	p.AllowAttrs("class", "id").Globally()
	uploads := filepath.Join(filepath.Dir(path), "uploads")
	if err = os.MkdirAll(uploads, 0700); err != nil {
		db.Close()
		return nil, err
	}
	documents := filepath.Join(filepath.Dir(path), "documents")
	if err = os.MkdirAll(documents, 0700); err == nil {
		err = syncDirectory(filepath.Dir(documents))
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Server{
		defaultAnswers: answers,
		visitorKey:     []byte(rand.Text()),
		apiLimits:      authLimits{sources: make(map[string]bucket)},
		auth:           auth, localSetupOnly: options.LocalSetupOnly, offlineDrill: options.offlineDrill,
		database: path, db: db, dataLock: lock, documents: documents, uploads: uploads,
		transfers: make(chan struct{}, 8), imports: make(chan struct{}, 2),
		searchSlots:   make(chan struct{}, maxConcurrentSearches),
		linkCheckSlot: make(chan struct{}, 1),
		closed:        make(chan struct{}), mux: http.NewServeMux(), clean: p,
		basePath: basePath, secureCookie: options.SecureCookie, version: options.Version,
	}
	if options.BackupOnly {
		// Preserve missing pointers for verification. Migrating a damaged
		// file-backed workspace can synthesize empty historical versions.
		opened = true
		return s, nil
	}
	// Only a restore into a new data directory changes this value. Cache it
	// for the lifetime of the exclusive lock, including all editor requests.
	if err = db.QueryRow("SELECT coalesce((SELECT generation FROM restore_generation WHERE singleton=1),'')").Scan(&s.restoreGeneration); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.loadAnswerSettings(); err != nil {
		db.Close()
		return nil, err
	}
	if options.managed, err = s.loadConnections(); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.configureWebhooks(options); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.configureIdentity(options); err != nil {
		db.Close()
		return nil, err
	}
	if err = s.migrateDocuments(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate documents: %w", err)
	}
	if err = s.rebuildTaskIndex(); err != nil {
		db.Close()
		return nil, fmt.Errorf("rebuild task index: %w", err)
	}
	if err = s.upgradePageLinkIndex(); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade page link index: %w", err)
	}
	if err = s.pruneDocuments(); err != nil {
		db.Close()
		return nil, fmt.Errorf("prune documents: %w", err)
	}
	s.sweepTrash()
	if err = s.cleanUploadStages(time.Time{}); err == nil {
		err = s.reconcileStorage(true)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize storage: %w", err)
	}
	uri.RawQuery = "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	s.readers, err = sql.Open("sqlite", uri.String())
	if err == nil {
		s.readers.SetMaxOpenConns(maxConcurrentSearches + 1)
		s.readers.SetMaxIdleConns(maxConcurrentSearches + 1)
		err = s.readers.Ping()
	}
	if err != nil {
		if s.readers != nil {
			s.readers.Close()
		}
		db.Close()
		return nil, fmt.Errorf("open read pool: %w", err)
	}
	if err = initAttachmentText(db); err != nil {
		s.readers.Close()
		db.Close()
		return nil, fmt.Errorf("initialize attachment search: %w", err)
	}
	if _, err = db.Exec(linkIndexSchema); err != nil {
		s.readers.Close()
		db.Close()
		return nil, fmt.Errorf("initialize link index: %w", err)
	}
	if err = s.loadEmbeddings(); err != nil {
		s.readers.Close()
		db.Close()
		return nil, err
	}
	s.routes(assets)
	ctx, cancel := context.WithCancel(context.Background())
	s.stopHistory = cancel
	if err = s.initBackups(ctx, options.BackupDirectories); err != nil {
		cancel()
		s.readers.Close()
		db.Close()
		return nil, fmt.Errorf("initialize backups: %w", err)
	}
	s.historyWake = make(chan struct{}, 1)
	s.historyDone = make(chan struct{})
	s.attachmentIndexDone = make(chan struct{})
	go s.backfillAttachments(ctx)
	s.linkIndexDone = make(chan struct{})
	go s.runLinkChecks(ctx)
	s.attachmentTextDone = make(chan struct{})
	go s.runAttachmentText(ctx)
	s.embeddingGate = make(chan struct{}, 1)
	s.embeddingWake = make(chan struct{}, 1)
	s.embeddingDone = make(chan struct{})
	go s.runEmbeddings(ctx)
	s.trashDone = make(chan struct{})
	go s.runTrashCleanup(ctx)
	s.verificationDone = make(chan struct{})
	go s.runVerificationReminders(ctx)
	s.mailDone = make(chan struct{})
	go s.runNotificationMail(ctx)
	s.hookContext = ctx
	s.hookStops = make(map[string]context.CancelFunc)
	for key := range s.groupHooks {
		s.startHook(key, true)
	}
	for key := range s.mattermost {
		s.startHook(key, false)
	}
	go s.runHistory(ctx)
	opened = true
	return s, nil
}

func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.closed)
		// Keep the workspace lock until any independent backup reader has exited.
		s.backupMu.Lock()
		defer s.backupMu.Unlock()
		if s.stopHistory == nil {
			err = errors.Join(s.db.Close(), s.dataLock.Close())
			return
		}
		s.connectionMu.Lock()
		s.stopHistory()
		s.connectionMu.Unlock()
		if s.backups.done != nil {
			<-s.backups.done
		}
		<-s.historyDone
		<-s.mailDone
		s.mattermostWorkers.Wait()
		<-s.verificationDone
		<-s.trashDone
		<-s.linkIndexDone
		<-s.attachmentIndexDone
		<-s.attachmentTextDone
		<-s.embeddingDone
		err = errors.Join(s.readers.Close(), s.db.Close(), s.dataLock.Close())
	})
	return err
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' data: blob:; worker-src 'self' blob:; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; frame-src 'self' https://www.figma.com https://www.loom.com https://airtable.com https://docs.google.com https://www.youtube-nocookie.com https://embed.diagrams.net https://excalidraw.com; object-src 'none'; base-uri 'self'; form-action 'self'")
	if s.basePath != "" {
		if r.URL.Path == s.basePath {
			target := s.basePath + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusPermanentRedirect)
			return
		}
		if strings.HasPrefix(r.URL.Path, s.basePath+"/") {
			r = r.Clone(r.Context())
			r.URL.Path = strings.TrimPrefix(r.URL.Path, s.basePath)
			r.URL.RawPath = ""
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/api/v1" || strings.HasPrefix(r.URL.Path, "/api/v1/") {
			s.serveAPI(w, r)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host != r.Host {
					write(w, 403, map[string]string{"error": s.defaultLanguage().text("请求来源不匹配")})
					return
				}
			}
		}
	}
	s.mux.ServeHTTP(w, r)
}

// JSON endpoints return materialized values. Send them after handler defers
// have released transactions and document locks, even on conflict responses.
type jsonResponse struct {
	http.ResponseWriter
	status int
	value  any
}

// A private client may keep one snapshot in memory. The API still sends
// no-store, and the endpoint must authenticate and materialize every request.
type revalidatableJSON struct{ value any }

func (v revalidatableJSON) send(w http.ResponseWriter, r *http.Request) int {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(v.value); err != nil {
		http.Error(w, http.StatusText(500), 500)
		return 500
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body.Bytes()))
	w.Header().Set("ETag", tag)
	for item := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		if candidate := strings.TrimPrefix(strings.TrimSpace(item), "W/"); candidate == tag || candidate == "*" {
			w.WriteHeader(http.StatusNotModified)
			return http.StatusNotModified
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := body.WriteTo(w); err != nil {
		log.Printf("response: %v", err)
	}
	return http.StatusOK
}

func write(w http.ResponseWriter, status int, v any) {
	if result, ok := w.(*jsonResponse); ok {
		result.status, result.value = status, v
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("response: %v", err)
	}
}

// net/http uses its original writer to close an HTTP/1 connection after an
// oversized request, before draining any more of the request body.
func maxRequestBody(w http.ResponseWriter, body io.ReadCloser, limit int64) io.ReadCloser {
	if response, ok := w.(*jsonResponse); ok {
		w = response.ResponseWriter
	}
	return http.MaxBytesReader(w, body, limit)
}

const maxJSONBytes = 24 << 20

func read(w http.ResponseWriter, r *http.Request, v any) error {
	return readJSON(w, r.Body, v)
}

func readJSON(w http.ResponseWriter, body io.ReadCloser, v any) error {
	decoder := json.NewDecoder(maxRequestBody(w, body, maxJSONBytes))
	if err := decoder.Decode(v); err != nil {
		return problem{400, "请求格式无效"}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return problem{400, "请求格式无效"}
	}
	return nil
}

type endpoint func(http.ResponseWriter, *http.Request, User) error

func (s *Server) route(pattern string, auth bool, f endpoint) {
	s.registerRoute(pattern, auth, f, true)
}

func (s *Server) rawRoute(pattern string, auth bool, f endpoint) {
	s.registerRoute(pattern, auth, f, false)
}

// A tab keeps the account and generation it booted with. Cookies alone can
// silently switch to a different account or a restored copy in another tab.
// The scope grants no access. Legacy saves work until the first restore.
func (s *Server) matchesWorkspace(r *http.Request, pattern string, user User) bool {
	scope := r.Header.Get("X-Knovia-Workspace")
	socket := strings.HasSuffix(pattern, "/collaboration")
	if socket {
		scope = r.Header.Get("Sec-WebSocket-Protocol")
	}
	if scope != "" {
		return scope == fmt.Sprintf("knovia.%d.%s", user.ID, s.restoreGeneration)
	}
	if s.restoreGeneration == "" {
		return true
	}
	if strings.Contains(pattern, "/embeddings") {
		return false
	}
	switch pattern {
	case "PUT /api/spaces/{id}/answers/members", "GET /api/account/answers/limits",
		"POST /api/admin/answers/models", "GET /api/admin/answers/limits", "PUT /api/admin/answers/limits",
		"GET /api/spaces/{id}/answers", "PUT /api/spaces/{id}/answers", "GET /api/admin/answers", "PUT /api/admin/answers", "POST /api/admin/answers/test",
		"GET /api/search/ask/external", "PUT /api/search/ask/external", "POST /api/search/ask", "POST /api/search/ask/attachment", "POST /api/search/ask/current",
		"GET /api/search/ask/history", "PUT /api/search/ask/history", "DELETE /api/search/ask/history",
		"GET /api/search/ask/history/{id}", "DELETE /api/search/ask/history/{id}":
		return false
	case "POST /api/pages/{id}/tasks/feedback", "POST /api/pages/{id}/restore", "POST /api/pages/{id}/restore/preview", "GET /api/spaces/{id}/trash/preview", "POST /api/spaces/{id}/archive/preview", "POST /api/spaces/{id}/archive",
		"POST /api/spaces/{id}/share-policy/preview", "POST /api/spaces/{id}/share-policy",
		"POST /api/pages/{id}/access-requests", "DELETE /api/pages/{id}/access-requests",
		"POST /api/access-requests/{id}/preview", "POST /api/access-requests/{id}/decision",
		"POST /api/pages/{id}/feedback", "PUT /api/pages/{id}/feedback",
		"PUT /api/pages/{id}", "PUT /api/pages/{id}/review/draft",
		"POST /api/pages/{id}/files", "POST /api/pages/{id}/review/draft/files":
		return false
	}
	return !socket && !strings.HasSuffix(pattern, "/presence")
}

func (s *Server) registerRoute(pattern string, auth bool, f endpoint, jsonResult bool) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		result := jsonResponse{ResponseWriter: w}
		target := w
		if jsonResult {
			target = &result
		}
		var user User
		err := s.guardAuth(w, r, pattern)
		if err == nil {
			user, err = s.user(r)
		}
		if err == nil {
			if auth && user.ID == 0 {
				err = problem{401, "请先登录"}
			} else if !s.matchesWorkspace(r, pattern, user) {
				err = sql.ErrNoRows
			} else {
				err = f(target, r, user)
			}
		}
		if err != nil {
			lang := user.lang
			if lang == "" && r.Context().Err() == nil {
				lang = s.defaultLanguage()
			}
			// Never print database or trigger diagnostics from an archive.
			if s.offlineDrill {
				var known problem
				if !errors.Is(err, sql.ErrNoRows) && !errors.As(err, &known) {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			status := writeRouteError(w, r, pattern, err, lang)
			s.observe(pattern, status, time.Since(start))
			return
		}
		if jsonResult {
			if v, ok := result.value.(revalidatableJSON); ok {
				s.observe(pattern, v.send(w, r), time.Since(start))
				return
			}
			s.observe(pattern, result.status, time.Since(start))
			if result.status == http.StatusOK && pattern == "GET /api/pages/{id}" && sendCompressedPage(w, r, result.value) {
				return
			}
			if result.status != 0 {
				write(w, result.status, result.value)
			}
		}
	})
}

func writeRouteError(w http.ResponseWriter, r *http.Request, pattern string, err error, lang language) int {
	if r.Context().Err() != nil {
		return 499
	}
	var p problem
	var dbErr *sqlite.Error
	switch {
	case errors.As(err, &p):
		if p == errPasswordBusy {
			w.Header().Set("Retry-After", "1")
		}
		body := map[string]string{"error": lang.text(p.message)}
		if p == errPermissionImpactChanged {
			body["code"] = "permission_impact_changed"
		}
		write(w, p.code, body)
		return p.code
	case errors.Is(err, sql.ErrNoRows):
		write(w, 404, map[string]string{"error": lang.text("内容不存在或无权访问")})
		return 404
	case errors.As(err, &dbErr) && (dbErr.Code()&255 == 5 || dbErr.Code()&255 == 6):
		log.Printf("%s sqlite_code=%d", pattern, dbErr.Code())
		write(w, 503, map[string]string{"code": "database_busy", "error": lang.text("数据库暂忙，请稍后重试")})
		return 503
	default:
		log.Printf("%s: %v", pattern, err)
		write(w, 500, map[string]string{"error": lang.text("操作失败")})
		return 500
	}
}

func token() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func digest(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }

func (s *Server) user(r *http.Request) (User, error) {
	c, err := readSessionCookie(r)
	if errors.Is(err, http.ErrNoCookie) {
		return User{}, nil
	}
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.readers.QueryRowContext(r.Context(), `SELECT u.id,u.email,u.name,u.admin,coalesce(
		(SELECT language FROM account_languages WHERE user_id=u.id),
		(SELECT language FROM workspace_language WHERE singleton=1))`+activeSessionQuery, digest(c.Value)).Scan(&u.ID, &u.Email, &u.Name, &u.Admin, &u.lang)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, nil
	}
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (s *Server) routes(assets fs.FS) {
	s.route("GET /api/admin/integrations", true, s.apiIntegration)
	s.route("PUT /api/admin/integrations", true, s.apiIntegration)
	s.route("GET /api/account/tokens", true, s.apiCredentials)
	s.route("POST /api/account/tokens", true, s.changeAPICredential)
	s.route("POST /api/account/tokens/{id}", true, s.changeAPICredential)
	s.route("GET /api/admin/group-hooks", true, s.groupSettings)
	s.route("HEAD /api/admin/group-hooks/{key}", true, s.groupSettings)
	s.route("POST /api/admin/group-hooks/{key}", true, s.groupSettings)
	s.route("GET /api/spaces/{id}/group-hooks", true, s.groupSettings)
	s.route("HEAD /api/spaces/{id}/group-hooks/{key}", true, s.groupSettings)
	s.route("POST /api/spaces/{id}/group-hooks/{key}", true, s.groupSettings)
	s.route("GET /api/admin/mattermost", true, s.adminMattermost)
	s.route("POST /api/admin/mattermost/{key}", true, s.adminMattermost)
	s.route("GET /api/account/mattermost", true, s.accountMattermost)
	s.route("POST /api/account/mattermost", true, s.accountMattermost)
	s.route("GET /api/session", false, s.session)
	s.route("POST /api/login/{key}", false, s.providerLogin)
	s.route("GET /api/account/identities", true, s.loginMethods)
	s.route("POST /api/account/identities/{key}", true, s.changeLoginMethod)
	s.route("PUT /api/admin/connections", true, s.changeConnection)
	s.route("GET /api/admin/providers", true, s.adminProviders)
	s.route("POST /api/admin/providers/{key}", true, s.changeProvider)
	s.mux.HandleFunc("GET /auth/callback/{key}", s.identityCallback)
	s.route("POST /api/setup", false, s.setup)
	s.route("POST /api/signup", false, s.requestSignup)
	s.route("POST /api/signup/verify", false, s.completeSignup)
	s.route("POST /api/login", false, s.login)
	s.route("POST /api/logout", true, s.logout)
	s.route("POST /api/account/password", true, s.changePassword)
	s.route("POST /api/account/profile", true, s.updateAccountProfile)
	s.route("GET /api/spaces/{id}/storage", true, s.spaceStorage)
	s.route("POST /api/spaces/{id}/visit", true, s.visitSpace)
	s.route("GET /api/spaces/{id}/shortcuts", true, s.spaceShortcuts)
	s.route("PUT /api/spaces/{id}/shortcuts", true, s.spaceShortcuts)
	s.route("GET /api/spaces/{id}/feedback", true, s.spaceFeedback)
	s.route("GET /api/spaces/{id}/maintenance", true, s.maintenance)
	s.route("POST /api/spaces/{id}/archive/preview", true, s.pageArchive(true))
	s.route("POST /api/spaces/{id}/archive", true, s.pageArchive(false))
	s.route("GET /api/spaces/{id}/link-check", true, s.linkCheck)
	s.route("POST /api/spaces/{id}/link-check", true, s.linkJob)
	s.route("POST /api/spaces/{id}/batch-move/preview", true, s.batchMove(true))
	s.route("POST /api/spaces/{id}/batch-move", true, s.batchMove(false))
	s.route("POST /api/spaces/{id}/batch-tags/preview", true, s.previewBatchTags)
	s.route("POST /api/spaces/{id}/batch-tags", true, s.confirmBatchTags)
	s.route("POST /api/spaces/{id}/handover/candidates", true, s.handoverCandidates)
	s.route("POST /api/spaces/{id}/handover/preview", true, s.previewHandover)
	s.route("POST /api/spaces/{id}/handover", true, s.confirmHandover)
	s.route("GET /api/spaces/{id}/tags", true, s.spaceTags)
	s.route("POST /api/spaces/{id}/tags", true, s.spaceTags)
	s.route("PUT /api/spaces/{id}/tags", true, s.spaceTags)
	s.route("GET /api/spaces/{id}/attachments", true, s.spaceAttachments)
	s.route("POST /api/spaces/{id}/attachments/cleanup", true, s.cleanSpaceAttachments)
	s.route("PUT /api/spaces/{id}/storage", true, s.updateMemberStorage)
	s.route("GET /api/account/storage", true, s.accountStorage)
	s.route("GET /api/admin/storage", true, s.storageReport)
	s.route("PUT /api/admin/storage", true, s.updateStorage)
	s.route("GET /api/account/details", true, s.accountDetails)
	s.route("PUT /api/account/details", true, s.saveAccountDetails)
	s.rawRoute("GET /api/account/avatar", true, s.getAccountAvatar)
	s.route("PUT /api/account/avatar", true, s.saveAccountAvatar)
	s.route("DELETE /api/account/avatar", true, s.saveAccountAvatar)
	s.route("GET /api/account/preferences", true, s.accountPreferences)
	s.route("GET /api/link-preview", true, s.websitePreview)
	s.rawRoute("GET /api/link-preview/thumbnail", true, s.websitePreviewThumbnail)
	s.route("PUT /api/account/preferences", true, s.saveAccountPreferences)
	s.route("POST /api/account/invitation", false, s.acceptInvitation)
	s.route("POST /api/account/reset/request", false, s.requestPasswordReset)
	s.route("POST /api/account/reset", false, s.redeemPassword)
	s.route("GET /api/admin", true, s.adminList)
	s.route("POST /api/admin", true, s.adminChange)
	s.route("GET /api/admin/backups", true, s.backupSettings)
	s.route("PUT /api/admin/backups", true, s.backupSettings)
	s.route("POST /api/admin/backups/run", true, s.backupSettings)
	s.route("GET /api/spaces/{id}/attachment-index", true, s.attachmentTextAdmin)
	s.route("POST /api/spaces/{id}/attachment-index", true, s.attachmentTextAdmin)
	s.route("GET /api/admin/attachment-index", true, s.attachmentTextAdmin)
	s.route("POST /api/admin/attachment-index", true, s.attachmentTextAdmin)
	s.route("GET /api/admin/audit", true, s.auditCenter)
	s.rawRoute("POST /api/admin/audit/export", true, s.auditCenter)
	s.route("POST /api/admin/audit/retention", true, s.auditRetention)
	s.route("PUT /api/admin/audit/retention", true, s.auditRetention)
	s.route("GET /api/spaces/{id}/audit", true, s.auditCenter)
	s.rawRoute("POST /api/spaces/{id}/audit/export", true, s.auditCenter)
	s.route("GET /api/admin/history", true, s.historySettings)
	s.route("PUT /api/admin/history", true, s.updateHistorySettings)
	s.route("GET /api/admin/signup", true, s.signupSettings)
	s.route("PUT /api/admin/signup", true, s.signupSettings)
	s.route("GET /api/admin/language", true, s.languageSettings)
	s.route("PUT /api/admin/language", true, s.languageSettings)
	s.route("GET /api/admin/space-creation", true, s.spaceCreationSettings)
	s.route("PUT /api/admin/space-creation", true, s.spaceCreationSettings)
	s.route("GET /api/admin/smtp", true, s.smtpSettings)
	s.route("PUT /api/admin/smtp", true, s.saveSMTPSettings)
	s.route("POST /api/admin/smtp/check", true, s.checkSMTPConnection)
	s.route("POST /api/admin/smtp/test", true, s.testSMTPSettings)
	s.route("GET /api/spaces", true, s.spaces)
	s.route("GET /api/spaces/{id}/settings", true, s.spaceSettings)
	s.route("POST /api/spaces/{id}/settings", true, s.spaceSettings)
	s.route("POST /api/spaces/{id}/settings/preview", true, s.previewSpaceDefault)
	s.route("GET /api/spaces/directory", true, s.spaceDirectory)
	s.route("POST /api/spaces/{id}/participation", true, s.participate)
	s.route("GET /api/members", true, s.memberDirectory)
	s.route("GET /api/account/notification-channels", true, s.notificationChannels)
	s.route("PUT /api/account/notification-channels", true, s.notificationChannels)
	s.route("GET /api/account/notification-preferences", true, s.notificationPreferences)
	s.route("PUT /api/account/notification-preferences", true, s.notificationPreferences)
	s.route("GET /api/notifications", true, s.notifications)
	s.route("GET /api/notifications/{kind}/{id}", true, s.notificationByID)
	s.route("GET /api/notifications/unread", true, s.unreadNotifications)
	s.route("POST /api/notifications/{kind}/{id}/read", true, s.readNotification)
	s.route("POST /api/notifications", true, s.notifications)
	s.route("GET /api/blocks/{id}/{block}", true, s.readBlock)
	s.route("GET /api/spaces/{id}/templates", true, s.getPageTemplates)
	s.route("PUT /api/spaces/{id}/templates", true, s.updatePageTemplate)
	for _, path := range []string{"/api/spaces/{id}/directory-templates", "/api/space-templates"} {
		s.route("GET "+path, true, s.getTreeTemplates)
		s.route("PUT "+path, true, s.updateTreeTemplate)
	}
	for _, path := range []string{"/api/spaces/{id}/template-submissions", "/api/template-submissions"} {
		s.route("GET "+path, true, s.getTemplateSubmissions)
		s.route("PUT "+path, true, s.updateTemplateSubmission)
	}
	s.route("POST /api/templates/preview", true, s.previewTemplate)
	s.route("POST /api/templates", true, s.createTemplateInstance)
	s.route("POST /api/spaces", true, s.createSpace)
	s.route("DELETE /api/spaces/{id}", true, s.deleteSpace)
	s.route("POST /api/admin/space-trash/empty", true, s.emptySpaceTrash)
	s.route("POST /api/admin/space-trash/{id}/restore", true, s.restoreSpace)
	s.route("DELETE /api/admin/space-trash/{id}", true, s.purgeSpace)
	s.route("GET /api/spaces/{id}/deletion", true, s.spaceDeletionPolicy)
	s.route("POST /api/spaces/{id}/deletion", true, s.requestSpaceDeletion)
	s.route("DELETE /api/spaces/{id}/deletion/{request}", true, s.cancelSpaceDeletion)
	s.route("GET /api/spaces/{id}/trash/preview", true, s.previewTrash)
	s.route("DELETE /api/spaces/{id}/trash", true, s.emptyTrash)
	s.rawRoute("GET /api/spaces/{id}/export", true, s.exportSpace)
	s.route("GET /api/pages", true, s.pages)
	s.route("POST /api/recent-pages/resolve", true, s.resolveRecentPages)
	s.route("POST /api/pages", true, s.createPage)
	s.route("GET /api/pages/{id}", true, s.getPage)
	s.route("POST /api/page-link-titles", true, s.pageLinkTitles)
	s.route("GET /api/access-requests", true, s.listPageAccess)
	s.route("POST /api/pages/{id}/access-requests", true, s.requestPageAccess)
	s.route("DELETE /api/pages/{id}/access-requests", true, s.requestPageAccess)
	s.route("POST /api/access-requests/{id}/preview", true, s.reviewPageAccess)
	s.route("POST /api/access-requests/{id}/decision", true, s.reviewPageAccess)
	s.route("GET /api/tasks", true, s.myPageTasks)
	s.route("GET /api/dashboard", true, s.dashboard)
	s.route("GET /api/pages/{id}/tasks", true, s.pageTasks)
	s.route("POST /api/pages/{id}/tasks/feedback", true, s.taskFeedback)
	s.route("GET /api/pages/{id}/feedback", true, s.pageFeedback)
	s.route("POST /api/pages/{id}/feedback", true, s.changeFeedback)
	s.route("PUT /api/pages/{id}/feedback", true, s.changeFeedback)
	s.route("GET /api/pages/{id}/verification", true, s.getVerification)
	s.route("PUT /api/pages/{id}/verification", true, s.changeVerification)
	s.route("GET /api/pages/{id}/details", true, s.pageDetails)
	s.rawRoute("GET /api/pages/{id}/details/avatar/{person}", true, s.pageDetailsAvatar)
	s.route("GET /api/pages/{id}/tags", true, s.pageTagSuggestions)
	s.route("PATCH /api/pages/{id}/tags", true, s.changePageTag)
	s.route("GET /api/pages/{id}/permissions", true, s.pagePermissions)
	s.route("PUT /api/pages/{id}/permissions", true, s.pagePermissions)
	s.route("POST /api/pages/{id}/permissions/preview", true, s.previewPagePermissions)
	s.route("POST /api/pages/{id}/permissions/inspect", true, s.inspectPagePermission)
	s.route("POST /api/pages/{id}/restore/preview", true, s.previewArchiveDestination)
	s.route("POST /api/pages/{id}/move/preview", true, s.previewMovePermissions)
	s.route("PATCH /api/pages/{id}", true, s.meta)
	s.route("PUT /api/pages/{id}", true, s.save)
	s.rawRoute("GET /api/pages/{id}/collaboration", false, s.collaboration)
	s.route("POST /api/pages/{id}/copy", true, s.copyPage)
	s.route("DELETE /api/pages/{id}", true, s.purgePage)
	s.route("GET /api/pages/{id}/permanent", true, s.previewPagePurge)
	s.route("DELETE /api/pages/{id}/permanent", true, s.purgeLivePage)
	s.route("GET /api/pages/{id}/history", true, s.history)
	s.route("PUT /api/pages/{id}/history/label", true, s.updateHistoryLabel)
	s.route("POST /api/pages/{id}/restore", true, s.restore)
	s.route("GET /api/pages/{id}/comments", true, s.comments)
	s.route("POST /api/pages/{id}/comments", true, s.comment)
	s.route("POST /api/pages/{id}/presence", true, s.presence)
	s.rawRoute("GET /api/pages/{id}/export", true, s.exportPage)
	s.route("POST /api/import", true, s.importPages)
	s.route("POST /api/pages/{id}/files", true, s.upload)
	s.route("POST /api/pages/{id}/review/draft/files", true, s.uploadReviewDraftFile)
	s.route("POST /api/files/metadata", true, s.fileMetadata)
	s.route("GET /api/files/{id}/zip", true, s.archiveDirectory)
	s.route("GET /api/files/{id}/archive", true, s.archiveDirectory)
	s.rawRoute("GET /files/{id}", true, s.download)
	s.registerExternalShareRoutes()
	s.route("GET /api/search", true, s.searchDocuments)
	s.registerDocumentSearchRoutes()
	s.route("GET /api/spaces/{id}/answers", true, s.spaceAnswers)
	s.route("PUT /api/spaces/{id}/answers/members", true, s.setAnswerMemberLimit)
	s.route("GET /api/account/answers/limits", true, s.myAnswerLimits)
	s.route("PUT /api/spaces/{id}/answers", true, s.spaceAnswers)
	s.route("PUT /api/admin/embeddings/limits", true, s.embeddingLimit)
	s.route("GET /api/admin/embeddings", true, s.manageEmbeddings)
	s.route("PUT /api/admin/embeddings", true, s.manageEmbeddings)
	s.route("POST /api/admin/embeddings/models", true, s.manageEmbeddings)
	s.route("POST /api/admin/embeddings/test", true, s.manageEmbeddings)
	s.route("GET /api/spaces/{id}/embeddings", true, s.spaceEmbeddings)
	s.route("PUT /api/spaces/{id}/embeddings", true, s.spaceEmbeddings)
	s.route("POST /api/spaces/{id}/embeddings/preview", true, s.spaceEmbeddings)
	s.answerRoute("POST /api/search/ask/embeddings", s.previewQueryEmbedding)
	s.route("GET /api/admin/answers", true, s.manageAnswers)
	s.route("PUT /api/admin/answers", true, s.manageAnswers)
	s.route("POST /api/admin/answers/test", true, s.manageAnswers)
	s.route("POST /api/admin/answers/models", true, s.manageAnswers)
	s.route("GET /api/admin/answers/limits", true, s.answerLimits)
	s.route("PUT /api/admin/answers/limits", true, s.answerLimits)
	s.answerRoute("GET /api/search/ask/external", s.previewExternalAnswers)
	s.answerRoute("PUT /api/search/ask/external", s.updateExternalAnswers)
	s.answerRoute("POST /api/search/ask", s.askDocuments)
	s.answerRoute("POST /api/search/ask/attachment", s.checkAnswerAttachment)
	s.answerRoute("POST /api/search/ask/current", s.checkDisplayedAnswer)
	s.answerRoute("GET /api/search/ask/history", s.listAnswerHistory)
	s.answerRoute("PUT /api/search/ask/history", s.changeAnswerHistory)
	s.answerRoute("DELETE /api/search/ask/history", s.changeAnswerHistory)
	s.answerRoute("GET /api/search/ask/history/{id}", s.openAnswerHistory)
	s.answerRoute("DELETE /api/search/ask/history/{id}", s.changeAnswerHistory)
	s.registerPageWatchRoutes()
	s.registerPageReviewRoutes()
	s.route("GET /api/pages/{id}/review/records", true, s.reviewRecords)
	s.route("GET /api/pages/{id}/review/records/{draft}", true, s.reviewRecords)
	s.route("GET /api/spaces/{id}/review-drafts", true, s.reviewDraftOverview)
	s.route("GET /api/pages/{id}/backlinks", true, s.backlinks)
	s.route("GET /api/favorites", true, s.favorites)
	s.route("POST /api/pages/{id}/favorite", true, s.favorite)
	s.route("DELETE /api/pages/{id}/favorite", true, s.favorite)
	if assets != nil {
		files := staticFiles(assets)
		s.mux.HandleFunc("GET /manifest.webmanifest", s.serveWebAppManifest)
		s.mux.Handle("GET /assets/", files)
		s.mux.HandleFunc("GET /assets/office/vendor/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			files.ServeHTTP(w, r)
		})
		s.mux.HandleFunc("GET /assets/office/viewer.html", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src data: blob:; font-src data: blob:; media-src data: blob:; connect-src data: blob:; frame-ancestors 'self'; base-uri 'none'; form-action 'none'; sandbox allow-scripts")
			files.ServeHTTP(w, r)
		})
		s.mux.HandleFunc("GET /assets/drawio/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' data: blob:; worker-src 'self' blob:; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data: blob:; frame-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-scripts allow-same-origin allow-downloads")
			files.ServeHTTP(w, r)
		})
		s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" && r.URL.Path != "/index.html" && !strings.HasPrefix(r.URL.Path, "/share/") {
				http.NotFound(w, r)
				return
			}
			lang, signedIn := s.entryPreferences(r)
			w.Header().Set("Cache-Control", "private, no-store")
			base := []byte(`<base href="` + s.basePath + `/">`)
			locked := false
			if strings.HasPrefix(r.URL.Path, "/share/") {
				if err := s.shareEntryHeaders(w, r); err == errShareLocked {
					locked = true
				} else if err != nil {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusNotFound)
					w.Write(bytes.Replace(lang.localizeHTML(shareUnavailablePage), []byte(`<base href="/">`), base, 1))
					return
				}
			}
			b, err := fs.ReadFile(assets, "index.html")
			if err != nil {
				http.Error(w, "missing frontend", 500)
				return
			}
			// This hint starts the workspace download alongside /api/session.
			// It contains no identity and grants no access.
			if locked {
				b = bytes.Replace(b, []byte("<body>"), []byte("<body data-share-locked>"), 1)
			} else if signedIn && !strings.HasPrefix(r.URL.Path, "/share/") {
				b = bytes.Replace(b, []byte("<body>"), []byte("<body data-workspace>"), 1)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(bytes.Replace(lang.localizeHTML(b), []byte(`<base href="/">`), base, 1))
		})
	}
}

func (s *Server) session(w http.ResponseWriter, r *http.Request, u User) error {
	var exists, signupEnabled, approvalRequired, canCreateSpace bool
	var siteOrigin string
	var fallback language
	if err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM users), smtp.signup_enabled, ws.signup_approval_required,
		coalesce(sc.allowed,0), CASE WHEN ?1<>0 THEN smtp.base_url ELSE '' END,wl.language
		FROM smtp_settings smtp JOIN workspace_settings ws USING(singleton) JOIN workspace_language wl USING(singleton)
		LEFT JOIN space_creation_access sc ON sc.user_id=?1 WHERE singleton=1`, u.ID,
	).Scan(&exists, &signupEnabled, &approvalRequired, &canCreateSpace, &siteOrigin, &fallback); err != nil {
		return err
	}
	effective := u.lang
	if effective == "" {
		effective = fallback
	}
	session := map[string]any{
		"workspaceGeneration": s.restoreGeneration,
		"defaultLanguage":     fallback, "language": effective,
		"ready": exists, "user": u, "siteOrigin": siteOrigin, "signupEnabled": exists && signupEnabled, "version": s.version,
		"signupApprovalRequired": approvalRequired,
		"canCreateSpace":         canCreateSpace,
	}
	if u.ID != 0 {
		session["pageSaveGzip"] = true
		if v := s.embeddings.Load(); v != nil && v.model.external != nil {
			session["externalEmbeddings"] = true
		}
		s.answersMu.RLock()
		if s.answers != nil {
			if s.answers.external != nil {
				session["externalAnswers"] = true
			} else {
				session["localAnswers"] = true
			}
		}
		s.answersMu.RUnlock()
	}
	if u.ID == 0 && exists && s.hasProviders() {
		rows, err := s.readers.QueryContext(r.Context(), "SELECT instance,name FROM identity_providers WHERE enabled=1 ORDER BY id")
		if err != nil {
			return err
		}
		defer rows.Close()
		var entries []map[string]string
		for rows.Next() {
			var key, name string
			if err = rows.Scan(&key, &name); err != nil {
				return err
			}
			entries = append(entries, map[string]string{"key": key, "name": name})
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(entries) > 0 {
			session["providers"] = entries
		}
	}
	write(w, 200, session)
	return nil
}

type credentials struct{ Email, Name, Password string }

func validateAccountDetails(c credentials) error {
	if !validPasswordLength(c.Password) {
		return problem{400, "请输入 10–72 字节的密码"}
	}
	return validateAccountName(c.Name)
}

func (s *Server) password(c credentials) ([]byte, error) {
	if !strings.Contains(c.Email, "@") || len(c.Email) > 254 {
		return nil, problem{400, "请输入有效的邮箱地址"}
	}
	if err := validateAccountDetails(c); err != nil {
		return nil, err
	}
	return s.auth.hash(c.Password)
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request, _ User) error {
	var exists bool
	if err := s.readers.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM users)").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return problem{409, "工作区已初始化"}
	}
	if s.localSetupOnly && !s.auth.localRequest(r) {
		return problem{403, "请在服务器本机完成初始化"}
	}
	var c struct {
		credentials
		DefaultLanguage language `json:"defaultLanguage"`
	}
	if err := read(w, r, &c); err != nil {
		return err
	}
	if c.DefaultLanguage == "" {
		c.DefaultLanguage = "en"
	}
	if !c.DefaultLanguage.valid() {
		return problem{400, "请选择有效的语言"}
	}
	hash, err := s.password(c.credentials)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO users(email,name,password,admin) SELECT ?,?,?,1 WHERE NOT EXISTS(SELECT 1 FROM users)`, strings.TrimSpace(c.Email), strings.TrimSpace(c.Name), hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return problem{409, "工作区已初始化"}
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE workspace_language SET language=? WHERE singleton=1", c.DefaultLanguage); err != nil {
		return err
	}
	var space int64
	if err = tx.QueryRow("INSERT INTO spaces(name) VALUES(?) RETURNING id", c.DefaultLanguage.text("知识库")).Scan(&space); err != nil {
		return err
	}
	if err = assignSpaceAdministrator(tx, id, space, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.loginCookie(w, r, id, hash); err != nil {
		return err
	}
	write(w, 201, map[string]int64{"id": id})
	return nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, _ User) error {
	var c credentials
	if err := read(w, r, &c); err != nil {
		return err
	}
	reject := func() error {
		auditObjectRejection(r.Context(), s.db, 0, 0, "workspace", 1, "account.login", "credentials")
		return problem{401, "邮箱或密码错误"}
	}
	email := strings.TrimSpace(c.Email)
	if len(email) > 254 || len(c.Password) > 72 {
		return reject()
	}
	key := loginKey(email)
	if wait := s.auth.cooldown(key, time.Now()); wait > 0 {
		return retryAuth(w, wait)
	}
	var id int64
	var hash []byte
	err := s.readers.QueryRowContext(r.Context(), `SELECT u.id,u.password FROM users u
		WHERE u.email=? AND NOT EXISTS (SELECT 1 FROM suspended_users WHERE user_id=u.id)
        UNION ALL SELECT 0,password FROM pending_signups WHERE email=?1`,
		email).Scan(&id, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	ok, err := s.auth.matches(hash, c.Password)
	if err != nil {
		return err
	}
	s.auth.record(key, ok, time.Now())
	if !ok {
		return reject()
	}
	if id == 0 {
		return problem{403, "注册申请正在等待工作区管理员审批，通过后即可登录。"}
	}
	if err = s.loginCookie(w, r, id, hash); err != nil {
		return err
	}
	write(w, 200, map[string]int64{"id": id})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ User) error {
	names := [...]string{sessionCookieName, previousSessionCookie}
	var tokens [2]any
	for i, name := range names {
		if cookie, err := r.Cookie(name); err == nil {
			tokens[i] = digest(cookie.Value)
		}
	}
	if _, err := s.db.Exec("DELETE FROM sessions WHERE token IN (?,?)", tokens[0], tokens[1]); err != nil {
		return err
	}
	for _, name := range names {
		http.SetCookie(w, &http.Cookie{Name: name, Path: s.basePath + "/", MaxAge: -1, HttpOnly: true, Secure: s.secureCookie || r.TLS != nil, SameSite: http.SameSiteLaxMode})
	}
	write(w, 200, nil)
	return nil
}
