package knovia

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type RestoreDrillReport struct {
	Status       string `json:"status"`
	Version      string `json:"version"`
	Completed    int64  `json:"completed"`
	Milliseconds int64  `json:"milliseconds"`
}

// DrillBackup never takes a destination or live server. Verification and
// extraction share a single open ZIP and digest index.
func DrillBackup(filename, version string) (BackupReport, error) {
	return DrillBackupContext(context.Background(), filename, version)
}

func DrillBackupContext(ctx context.Context, filename, version string) (BackupReport, error) {
	start := time.Now()
	drill := &RestoreDrillReport{Status: "skipped", Version: version}
	report, err := verifyBackupContext(ctx, filename, drill, nil)
	if err != nil && report.Stage == "cleanup" {
		drill.Status = "failed"
	}
	drill.Completed = time.Now().Unix()
	drill.Milliseconds = time.Since(start).Milliseconds()
	return report, err
}

// Never materialize SQLite sidecars, archive paths from reading/ or arbitrary
// data/ filenames. Only the program's canonical storage names may be restored.
var drillObject = regexp.MustCompile(`^data/(uploads/[0-9a-f]{64}|documents/[1-9][0-9]{0,18}/[0-9a-f]{64}/(state\.json|page\.md))$`)

func prepareRestore(ctx context.Context, database string, files map[string]*zip.File, manifest backupManifest, drill *RestoreDrillReport, restore *restorePlan) error {
	var version string
	if drill != nil {
		drill.Status = "failed"
		version = drill.Version
	} else {
		version = restore.version
	}
	if manifest.Version != "" && manifest.Version != version {
		return errors.New("backup version differs from the running build")
	}
	for name, entry := range files {
		if !drillObject.MatchString(name) {
			continue
		}
		target := filepath.Join(filepath.Dir(database), filepath.FromSlash(strings.TrimPrefix(name, "data/")))
		if os.MkdirAll(filepath.Dir(target), 0700) != nil {
			return errors.New("cannot prepare isolated restore storage")
		}
		if err := verifyBackupEntry(ctx, entry, target, manifest.Files, true); err != nil {
			return errors.New("cannot restore verified object, check temporary disk space")
		}
	}
	// BackupOnly takes the same directory lock and opens the real schema and
	// storage paths, without background history, cleanup or delivery workers.
	s, err := OpenWithOptions(database, nil, Options{offlineDrill: true, Version: version})
	if err != nil {
		return errors.New("cannot initialize isolated restore")
	}
	defer s.Close()
	if err = quarantineRestore(ctx, s, restore); err != nil {
		return errors.New("cannot isolate restored settings")
	}
	uri := url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)"}
	s.readers, err = sql.Open("sqlite", uri.String())
	if err != nil {
		return errors.New("cannot open isolated read pool")
	}
	defer s.readers.Close()
	if err = s.upgradePageLinkIndex(); err != nil {
		return errors.New("cannot rebuild isolated page links")
	}
	if err = s.reconcileStorage(true); err != nil {
		return errors.New("cannot reconcile isolated storage")
	}
	if err = s.readRestoredContent(ctx, manifest); err != nil {
		return err
	}
	if drill != nil {
		if err = s.exerciseRestoredRoutes(ctx); err != nil {
			return err
		}
	}
	if s.readers.Close() != nil || s.Close() != nil {
		return errors.New("cannot close isolated restore")
	}
	if drill != nil {
		drill.Status = "passed"
	}
	return nil
}

func (s *Server) readRestoredContent(ctx context.Context, manifest backupManifest) error {
	// Rebuild derived data on the isolated copy, including structurally
	// current indexes whose rows had gone missing before the backup.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot prepare isolated indexes")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM links; DELETE FROM document_attachment_versions"); err != nil {
		return errors.New("cannot reset isolated indexes")
	}
	rows, err := s.readers.QueryContext(ctx, "SELECT l.page_id,l.version,d.version IS NOT NULL FROM ("+liveDocuments+") l LEFT JOIN page_documents d USING(page_id,version)")
	if err != nil {
		return errors.New("cannot enumerate restored documents")
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var version string
		var current bool
		if rows.Scan(&id, &version, &current) != nil || id < 1 {
			return errors.New("invalid restored document pointer")
		}
		doc, readErr := s.loadDocument(id, version)
		if readErr != nil {
			return errors.New("cannot open restored document")
		}
		if indexDocumentAttachments(tx, id, version, attachmentIDs(doc.HTML)) != nil || current && insertPageLinks(tx, id, indexedPageLinks(doc.HTML)) != nil {
			return errors.New("cannot rebuild isolated indexes")
		}
	}
	if rows.Err() != nil || tx.Commit() != nil {
		return errors.New("cannot read restored versions")
	}
	files, err := s.readers.QueryContext(ctx, "SELECT id FROM files UNION SELECT id FROM retained_files UNION SELECT id FROM detached_files UNION SELECT id FROM review_draft_files")
	if err != nil {
		return errors.New("cannot enumerate restored files")
	}
	defer files.Close()
	for files.Next() {
		var id string
		if files.Scan(&id) != nil || !documentVersion.MatchString(id) {
			return errors.New("invalid restored upload identifier")
		}
		file, err := os.Open(filepath.Join(s.uploads, id))
		if err != nil {
			return errors.New("cannot open restored attachment")
		}
		expected, ok := manifest.Files["data/uploads/"+id]
		info, statErr := file.Stat()
		if file.Close() != nil || statErr != nil || !ok || info.Size() != expected.Size {
			return errors.New("invalid restored attachment size")
		}
	}
	if files.Err() != nil {
		return errors.New("cannot read restored files")
	}
	return nil
}

// Only local, fixed requests reach this private mux. No listener or transport
// is created. The temporary accounts and trial edits are discarded with the
// copy. Handlers are not given any path or credentials from the operator.
func (s *Server) exerciseRestoredRoutes(ctx context.Context) error {
	s.route("POST /api/login", false, s.login)
	s.route("POST /api/pages", true, s.createPage)
	s.route("GET /api/pages/{id}", true, s.getPage)
	s.route("PUT /api/pages/{id}", true, s.save)
	s.route("GET /api/pages/{id}/history", true, s.history)
	s.route("POST /api/pages/{id}/comments", true, s.comment)
	s.route("GET /api/pages/{id}/comments", true, s.comments)
	s.rawRoute("GET /files/{id}", true, s.download)
	var cookie *http.Cookie
	call := func(method, path string, body any, want int) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		req := httptest.NewRequestWithContext(ctx, method, "http://restore.invalid"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != want {
			return nil
		}
		return rec
	}
	email := rand.Text() + "@example.invalid"
	password := rand.Text()
	hash, err := hashAccountPassword(password)
	if err != nil {
		return errors.New("cannot prepare trial account")
	}
	var user, space int64
	if err = s.db.QueryRow("INSERT INTO users(email,name,password) VALUES(?,'Drill',?) RETURNING id", email, hash).Scan(&user); err != nil {
		return errors.New("cannot create trial account")
	}
	login := call("POST", "/api/login", map[string]string{"email": email, "password": password}, 200)
	if login == nil {
		return errors.New("isolated login failed")
	}
	for _, c := range login.Result().Cookies() {
		if c.Name == sessionCookieName {
			cookie = c
		}
	}
	if cookie == nil {
		return errors.New("isolated session missing")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return errors.New("cannot initialize trial transaction")
	}
	defer tx.Rollback()
	var manager int64
	if err = tx.QueryRow("INSERT INTO users(email,name,password) VALUES(?,'Manager',?) RETURNING id", rand.Text()+"@example.invalid", hash).Scan(&manager); err != nil {
		return errors.New("cannot prepare isolated manager")
	}
	if err = tx.QueryRow("INSERT INTO spaces(id,name,default_role) SELECT latest+1,'Drill','edit' FROM space_number RETURNING id").Scan(&space); err != nil ||
		assignSpaceAdministrator(tx, manager, space, manager) != nil || addSpaceMember(tx, manager, space, user) != nil || tx.Commit() != nil {
		return errors.New("cannot initialize trial space")
	}
	created := call("POST", "/api/pages", Page{Space: space, Title: "Drill"}, 201)
	var p Page
	if created == nil || json.Unmarshal(created.Body.Bytes(), &p) != nil || p.ID < 1 {
		return errors.New("isolated page creation failed")
	}
	control := call("POST", "/api/pages", Page{Space: space, Title: "Control"}, 201)
	var other Page
	if control == nil || json.Unmarshal(control.Body.Bytes(), &other) != nil || other.ID <= 0 {
		return errors.New("cannot create isolated control page")
	}
	file, err := token()
	if err != nil || writeDocumentFile(filepath.Join(s.uploads, file), []byte("trial file")) != nil {
		return errors.New("cannot stage trial attachment")
	}
	if _, err = s.db.Exec("INSERT INTO files(id,page_id,name,mime) VALUES(?,?,'trial.txt','text/plain')", file, p.ID); err != nil {
		return errors.New("cannot register trial attachment")
	}
	path := fmt.Sprintf("/api/pages/%d", p.ID)
	link := "/files/" + file
	if call("PUT", path, saveInput{Title: "Drill", HTML: `<p><a href="` + link + `">trial text</a></p>`, Body: "trial text"}, 200) == nil {
		return errors.New("isolated edit failed")
	}
	saved := call("GET", path, nil, 200)
	if saved == nil || json.Unmarshal(saved.Body.Bytes(), &p) != nil || p.Body != "trial text" {
		return errors.New("isolated page read failed")
	}
	var history []Version
	versions := call("GET", path+"/history", nil, 200)
	if versions == nil || json.Unmarshal(versions.Body.Bytes(), &history) != nil || len(history) == 0 {
		return errors.New("isolated version read failed")
	}
	if call("PUT", path, saveInput{Title: "Drill", HTML: "<p>revision</p>", Body: "revision", Revision: p.Revision}, 200) == nil {
		return errors.New("isolated second edit failed")
	}
	byID := path + fmt.Sprintf("/history?version=%d", history[0].ID)
	version := call("GET", byID, nil, 200)
	if version == nil || json.Unmarshal(version.Body.Bytes(), &history) != nil || len(history) != 1 || !strings.Contains(history[0].HTML, link) {
		return errors.New("isolated historical attachment is missing")
	}
	if call("POST", path+"/comments", Comment{Body: "trial comment"}, 200) == nil {
		return errors.New("isolated comment failed")
	}
	comments := call("GET", path+"/comments", nil, 200)
	if comments == nil || !strings.Contains(comments.Body.String(), "trial comment") {
		return errors.New("isolated comment read failed")
	}
	download := call("GET", "/files/"+file, nil, 200)
	if download == nil || download.Body.String() != "trial file" {
		return errors.New("isolated attachment read failed")
	}
	if _, err = s.db.Exec("INSERT INTO page_restrictions(page_id) VALUES(?)", p.ID); err != nil {
		return errors.New("cannot restrict isolated page")
	}
	if _, err = s.db.Exec("INSERT INTO page_user_grants(page_id,user_id,role) VALUES(?,?,'none')", p.ID, user); err != nil {
		return errors.New("cannot revoke trial access")
	}
	if call("GET", fmt.Sprintf("/api/pages/%d", other.ID), nil, 200) == nil {
		return errors.New("control page became unavailable")
	}
	if call("GET", path, nil, 404) == nil || call("GET", byID, nil, 404) == nil || call("GET", link, nil, 404) == nil {
		return errors.New("revoked trial access remained available")
	}
	return nil
}
