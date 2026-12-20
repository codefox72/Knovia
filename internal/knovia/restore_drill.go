package knovia

import (
	"archive/zip"
	"bytes"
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
	start := time.Now()
	drill := &RestoreDrillReport{Status: "skipped", Version: version}
	report, err := verifyBackup(filename, drill)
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

func runRestoreDrill(database string, files map[string]*zip.File, manifest backupManifest, report *RestoreDrillReport) error {
	report.Status = "failed"
	for name, entry := range files {
		if !drillObject.MatchString(name) {
			continue
		}
		target := filepath.Join(filepath.Dir(database), filepath.FromSlash(strings.TrimPrefix(name, "data/")))
		if os.MkdirAll(filepath.Dir(target), 0700) != nil {
			return errors.New("cannot prepare isolated restore storage")
		}
		if err := verifyBackupEntry(entry, target, manifest.Files, true); err != nil {
			return errors.New("cannot restore verified object, check temporary disk space")
		}
	}
	// BackupOnly takes the same directory lock and opens the real schema and
	// storage paths, without background history, cleanup or delivery workers.
	s, err := OpenWithOptions(database, nil, Options{offlineDrill: true, Version: report.Version})
	if err != nil {
		return errors.New("cannot initialize isolated restore")
	}
	defer s.Close()
	if _, err = s.db.Exec(`DELETE FROM sessions;
 DELETE FROM storage_objects WHERE kind='reserved';
 UPDATE smtp_settings SET host='',username='',password='',signup_enabled=0;`); err != nil {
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
	if err = s.readRestoredContent(manifest); err != nil {
		return err
	}
	if err = s.exerciseRestoredRoutes(); err != nil {
		return err
	}
	if s.readers.Close() != nil || s.Close() != nil {
		return errors.New("cannot close isolated restore")
	}
	report.Status = "passed"
	return nil
}

func (s *Server) readRestoredContent(manifest backupManifest) error {
	rows, err := s.readers.Query(liveDocuments)
	if err != nil {
		return errors.New("cannot enumerate restored documents")
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var version string
		if rows.Scan(&id, &version) != nil || id < 1 {
			return errors.New("invalid restored document pointer")
		}
		if _, err = s.loadDocument(id, version); err != nil {
			return errors.New("cannot open restored document")
		}
	}
	if rows.Err() != nil {
		return errors.New("cannot read restored versions")
	}
	files, err := s.readers.Query("SELECT id FROM files UNION SELECT id FROM retained_files UNION SELECT id FROM detached_files UNION SELECT id FROM review_draft_files")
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
func (s *Server) exerciseRestoredRoutes() error {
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
		req := httptest.NewRequest(method, "http://restore.invalid"+path, bytes.NewReader(data))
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
	if err = tx.QueryRow("INSERT INTO spaces(id,name) SELECT latest+1,'Drill' FROM space_number RETURNING id").Scan(&space); err != nil ||
		assignSpaceAdministrator(tx, user, space, user) != nil || tx.Commit() != nil {
		return errors.New("cannot initialize trial space")
	}
	created := call("POST", "/api/pages", Page{Space: space, Title: "Drill"}, 201)
	var p Page
	if created == nil || json.Unmarshal(created.Body.Bytes(), &p) != nil || p.ID < 1 {
		return errors.New("isolated page creation failed")
	}
	path := fmt.Sprintf("/api/pages/%d", p.ID)
	if call("PUT", path, saveInput{Title: "Drill", HTML: "<p>trial text</p>", Body: "trial text"}, 200) == nil {
		return errors.New("isolated edit failed")
	}
	saved := call("GET", path, nil, 200)
	if saved == nil || json.Unmarshal(saved.Body.Bytes(), &p) != nil || p.Body != "trial text" {
		return errors.New("isolated page read failed")
	}
	var history []json.RawMessage
	versions := call("GET", path+"/history", nil, 200)
	if versions == nil || json.Unmarshal(versions.Body.Bytes(), &history) != nil || len(history) == 0 {
		return errors.New("isolated version read failed")
	}
	if call("POST", path+"/comments", Comment{Body: "trial comment"}, 200) == nil {
		return errors.New("isolated comment failed")
	}
	comments := call("GET", path+"/comments", nil, 200)
	if comments == nil || !strings.Contains(comments.Body.String(), "trial comment") {
		return errors.New("isolated comment read failed")
	}
	file, err := token()
	if err != nil || writeDocumentFile(filepath.Join(s.uploads, file), []byte("trial file")) != nil {
		return errors.New("cannot stage trial attachment")
	}
	if _, err = s.db.Exec("INSERT INTO files(id,page_id,name,mime) VALUES(?,?,'trial.txt','text/plain')", file, p.ID); err != nil {
		return errors.New("cannot register trial attachment")
	}
	download := call("GET", "/files/"+file, nil, 200)
	if download == nil || download.Body.String() != "trial file" {
		return errors.New("isolated attachment read failed")
	}
	if _, err = s.db.Exec("DELETE FROM space_memberships WHERE space_id=? AND user_id=?", space, user); err != nil {
		return errors.New("cannot revoke trial access")
	}
	if call("GET", path, nil, 404) == nil || call("GET", path+"/history", nil, 404) == nil || call("GET", "/files/"+file, nil, 404) == nil {
		return errors.New("revoked trial access remained available")
	}
	return nil
}
