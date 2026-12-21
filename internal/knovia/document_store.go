package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type documentContent struct {
	Tasks    taskPlans `json:"tasks,omitempty"`
	Format   int       `json:"format"`
	HTMLBase int64     `json:"htmlBase,omitempty"`
	HTML     string    `json:"html"`
	Body     string    `json:"text"`
	State    string    `json:"yjs"`
}

var documentVersion = regexp.MustCompile(`^[a-f0-9]{64}$`)

func syncDirectory(directory string) error {
	fd, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer fd.Close()
	return fd.Sync()
}

func writeDocumentFile(filename string, contents []byte) error {
	fd, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fd.Write(contents)
	if err == nil {
		err = fd.Sync()
	}
	closeErr := fd.Close()
	if err == nil {
		err = closeErr
	}
	return err
}

func (s *Server) storeDocument(id int64, title, html, body, state string) (string, error) {
	return s.storeDocumentVersion(Page{ID: id, Title: title, HTML: html, Body: body, State: state})
}

func (s *Server) storeDocumentVersion(p Page) (string, error) {
	id, title := p.ID, p.Title
	rendered, err := rewriteReferences(p.HTML, func(ref string) (string, error) {
		u, err := url.Parse(ref)
		if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(u.Path, "/") {
			return ref, nil
		}
		if file := attachmentReference(u); file != "" {
			u.Path = "../../../uploads/" + file
			u.RawPath = ""
			return u.String(), nil
		}
		return ref, nil
	})
	if err != nil {
		return "", err
	}
	markdown, err := exportMarkdown(rendered)
	if err != nil {
		return "", err
	}
	format := 1
	if len(p.tasks) > 0 {
		format = 2
	}
	record, err := json.Marshal(documentContent{Format: format, Tasks: p.tasks, HTMLBase: p.HTMLBase, HTML: p.HTML, Body: p.Body, State: p.State})
	if err != nil {
		return "", err
	}
	version, err := token()
	if err != nil {
		return "", err
	}
	if err = s.diskRoom(int64(len(markdown) + len(title) + len(record) + 5)); err != nil {
		return "", err
	}
	// Saves sync files and directories outside either SQLite pool.
	s.documentSyncs.Add(1)
	defer s.documentSyncs.Add(-1)
	pageDir := filepath.Join(s.documents, strconv.FormatInt(id, 10))
	if err = os.MkdirAll(pageDir, 0700); err != nil {
		return "", err
	}
	if err = syncDirectory(s.documents); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(pageDir, ".pending-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	title = strings.Join(strings.Fields(title), " ")
	if err = writeDocumentFile(filepath.Join(staging, "page.md"), []byte("# "+title+"\n\n"+markdown+"\n")); err != nil {
		return "", err
	}
	if err = writeDocumentFile(filepath.Join(staging, "state.json"), record); err != nil {
		return "", err
	}
	if err = syncDirectory(staging); err != nil {
		return "", err
	}
	if err = os.Rename(staging, filepath.Join(pageDir, version)); err != nil {
		return "", err
	}
	if err = syncDirectory(pageDir); err != nil {
		_ = os.RemoveAll(filepath.Join(pageDir, version))
		return "", err
	}
	return version, nil
}

func (s *Server) loadDocument(id int64, version string) (documentContent, error) {
	var content documentContent
	if !documentVersion.MatchString(version) {
		return content, fmt.Errorf("invalid document version for page %d", id)
	}
	data, err := os.ReadFile(filepath.Join(s.documents, strconv.FormatInt(id, 10), version, "state.json"))
	if err != nil {
		return content, fmt.Errorf("read document for page %d: %w", id, err)
	}
	if err = json.Unmarshal(data, &content); err != nil {
		return content, fmt.Errorf("decode document for page %d: %w", id, err)
	}
	if !content.validFormat() {
		return content, fmt.Errorf("unsupported document format %d for page %d", content.Format, id)
	}
	return content, nil
}

func pointDocument(tx *sql.Tx, id int64, version string) error {
	_, err := tx.Exec(`INSERT INTO page_documents(page_id,version) VALUES(?,?)
		ON CONFLICT(page_id) DO UPDATE SET version=excluded.version`, id, version)
	return err
}

func (s *Server) storePage(tx *sql.Tx, p Page) error {
	id := p.ID
	version, err := s.storeDocumentVersion(p)
	if err != nil {
		return err
	}
	err = s.publishDocument(tx, id, version, attachmentIDs(p.HTML))
	if err != nil {
		_ = os.RemoveAll(filepath.Join(s.documents, strconv.FormatInt(id, 10), version))
	}
	return err
}

func (s *Server) migrateDocuments() error {
	var pending bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pages WHERE id NOT IN (SELECT page_id FROM page_documents))
		OR EXISTS(SELECT 1 FROM history WHERE id NOT IN (SELECT history_id FROM history_documents))`).Scan(&pending); err != nil {
		return err
	}
	if !pending {
		return nil
	}
	if err := s.snapshotBeforeMigration(); err != nil {
		return err
	}
	for _, history := range []bool{false, true} {
		if err := s.migrateDocumentRows(history); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) migrateDocumentRows(history bool) error {
	table, references, key, pageID := "pages", "page_documents", "page_id", "id"
	if history {
		table, references, key, pageID = "history", "history_documents", "history_id", "page_id"
	}
	for {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		count, err := s.migrateDocumentBatch(tx, table, references, key, pageID)
		if err != nil {
			tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
	}
}

func (s *Server) migrateDocumentBatch(tx *sql.Tx, table, references, key, pageID string) (int, error) {
	rows, err := tx.Query("SELECT id," + pageID + ",title,html,body,state FROM " + table +
		" WHERE id NOT IN (SELECT " + key + " FROM " + references + ") ORDER BY id LIMIT 32")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type legacyDocument struct {
		id, pageID               int64
		title, html, body, state string
	}
	var batch []legacyDocument
	for rows.Next() {
		var item legacyDocument
		if err := rows.Scan(&item.id, &item.pageID, &item.title, &item.html, &item.body, &item.state); err != nil {
			return 0, err
		}
		batch = append(batch, item)
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	for _, item := range batch {
		version, err := s.storeDocument(item.pageID, item.title, item.html, item.body, item.state)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec("INSERT INTO "+references+"("+key+",version) VALUES(?,?)", item.id, version); err != nil {
			return 0, err
		}
		if err = indexDocumentAttachments(tx, item.pageID, version, attachmentIDs(item.html)); err != nil {
			return 0, err
		}
		body := ""
		if table == "pages" {
			body = item.body
		}
		if _, err = tx.Exec("UPDATE "+table+" SET html='',body=?,state='' WHERE id=?", body, item.id); err != nil {
			return 0, err
		}
	}
	return len(batch), nil
}

func (s *Server) snapshotBeforeMigration() error {
	directory := filepath.Dir(s.documents)
	destination := filepath.Join(directory, "knovia-before-file-storage.db")
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		return err
	}
	staging, err := os.MkdirTemp(directory, ".migration-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	snapshot := filepath.Join(staging, databaseName)
	if _, err = s.db.Exec("VACUUM INTO ?", snapshot); err != nil {
		return err
	}
	if err = os.Chmod(snapshot, 0600); err != nil {
		return err
	}
	if err = os.Link(snapshot, destination); err != nil {
		return err
	}
	return syncDirectory(directory)
}

func (s *Server) pruneDocuments() error {
	if err := s.recoverBulkUploads(); err != nil {
		return err
	}
	return s.pruneVersions(time.Time{})
}
func (s *Server) pruneVersions(cutoff time.Time) error {
	if !s.reclamation.begin() {
		return nil
	}
	defer s.reclamation.end()
	rows, err := s.db.Query(`SELECT page_id,version FROM page_documents
		UNION SELECT page_id,version FROM history_documents JOIN history ON history.id=history_id`)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for rows.Next() {
		var page int64
		var version string
		if err = rows.Scan(&page, &version); err != nil {
			rows.Close()
			return err
		}
		kept[filepath.Join(strconv.FormatInt(page, 10), version)] = true
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	pages, err := os.ReadDir(s.documents)
	if err != nil {
		return err
	}
	var removed []string
	for _, page := range pages {
		if !page.IsDir() || parseID(page.Name()) <= 0 {
			continue
		}
		root := filepath.Join(s.documents, page.Name())
		versions, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		empty := true
		for _, version := range versions {
			if kept[filepath.Join(page.Name(), version.Name())] {
				empty = false
				continue
			}
			if !version.IsDir() || !(strings.HasPrefix(version.Name(), ".pending-") || documentVersion.MatchString(version.Name())) {
				empty = false
				continue
			}
			if !cutoff.IsZero() {
				info, err := version.Info()
				if err != nil {
					return err
				}
				if !info.ModTime().Before(cutoff) {
					empty = false
					continue
				}
			}
			if err = os.RemoveAll(filepath.Join(root, version.Name())); err != nil {
				return err
			}
			if !cutoff.IsZero() && documentVersion.MatchString(version.Name()) {
				removed = append(removed, version.Name())
			}
		}
		if empty && cutoff.IsZero() {
			if err = os.Remove(root); err != nil {
				return err
			}
		}
	}
	if len(removed) > 0 {
		ids, err := json.Marshal(removed)
		if err != nil {
			return err
		}
		_, err = s.db.Exec("DELETE FROM storage_objects WHERE kind='retired' AND oid IN (SELECT value FROM json_each(?))", string(ids))
		return err
	}
	return nil
}

func attachmentReference(u *url.URL) string {
	if file := path.Base(u.Path); path.Base(path.Dir(u.Path)) == "files" && documentVersion.MatchString(file) {
		return file
	}
	return ""
}

var attachmentPath = regexp.MustCompile(`/files/([a-f0-9]{64})\b`)

// Check all spaces, including trash and history. A missing completion row
// requires checking the immutable file before declaring an upload unused.
func (s *Server) unusedAttachments(tx *sql.Tx, candidates string, args ...any) (map[string]bool, error) {
	rows, err := tx.Query(`WITH candidates AS (`+candidates+`),
	live AS (`+liveDocuments+`)
	SELECT id FROM candidates c WHERE NOT EXISTS (
		SELECT 1 FROM document_attachment_refs r JOIN live USING(page_id,version) WHERE r.file_id=c.id)
	AND NOT EXISTS (SELECT 1 FROM review_draft_files d WHERE d.id=c.id)`, args...)
	if err != nil {
		return nil, err
	}
	unused := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		unused[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(unused) == 0 {
		return nil, err
	}
	rows, err = tx.Query(unindexedDocuments)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for len(unused) != 0 && rows.Next() {
		var page int64
		var version string
		if err = rows.Scan(&page, &version); err != nil {
			return nil, err
		}
		content, err := s.loadDocument(page, version)
		if err != nil {
			return nil, err
		}
		for _, id := range attachmentIDs(content.HTML) {
			delete(unused, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	// Review content can reference retained uploads independently of live pages.
	if len(unused) > 0 {
		rows, err = tx.Query("SELECT html FROM page_review_drafts UNION ALL SELECT html FROM page_review_rounds")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var source string
			if err = rows.Scan(&source); err != nil {
				rows.Close()
				return nil, err
			}
			for _, id := range attachmentIDs(source) {
				delete(unused, id)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return unused, nil
}

func (s *Server) dropUnreferencedFiles(tx *sql.Tx) ([]string, error) {
	unused, err := s.unusedAttachments(tx, "SELECT id FROM retained_files UNION SELECT id FROM detached_files")
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(unused))
	for id := range unused {
		if _, err = tx.Exec("DELETE FROM retained_files WHERE id=?", id); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("DELETE FROM detached_files WHERE id=?", id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}
