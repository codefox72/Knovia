package knovia

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Reports use stable status and stage codes. Never include page titles,
// member data, arbitrary ZIP paths or database error strings in the output.
type BackupReport struct {
	Restore      *RestoreReport      `json:"restore,omitempty"`
	Drill        *RestoreDrillReport `json:"drill,omitempty"`
	Error        string              `json:"error,omitempty"`
	Status       string              `json:"status"`
	Stage        string              `json:"stage"`
	Site         string              `json:"site,omitempty"`
	Created      int64               `json:"created,omitempty"`
	Entries      int                 `json:"entries"`
	Bytes        uint64              `json:"bytes"`
	Pages        int                 `json:"pages"`
	Versions     int                 `json:"versions"`
	Uploads      int                 `json:"uploads"`
	MissingLinks int                 `json:"missingLinks"`
}

const (
	maxBackupEntries = 1_000_000
	maxBackupBytes   = 1 << 40
	maxBackupJSON    = 128 << 20
)

// VerifyBackup opens neither the live workspace nor an HTTP listener. Only
// the database goes to disk, under an application-chosen name in a private dir.
func VerifyBackup(filename string) (BackupReport, error) {
	return VerifyBackupContext(context.Background(), filename)
}

func VerifyBackupContext(ctx context.Context, filename string) (BackupReport, error) {
	return verifyBackupContext(ctx, filename, nil, nil)
}

func verifyBackupContext(ctx context.Context, filename string, drill *RestoreDrillReport, restore *restorePlan) (report BackupReport, err error) {
	report.Drill = drill
	defer func() {
		if ctx.Err() != nil && report.Stage != "cleanup" {
			report.Status = "failed"
			err = ctx.Err()
			if drill != nil && report.Stage != "archive" {
				drill.Status = "failed"
			}
		}
	}()
	report.Status = "failed"
	report.Stage = "archive"
	z, err := zip.OpenReader(filename)
	if err != nil {
		return report, errors.New("cannot read backup ZIP")
	}
	defer z.Close()
	if len(z.File) > maxBackupEntries {
		return report, errors.New("too many entries")
	}
	files := make(map[string]*zip.File, len(z.File))
	for i, f := range z.File {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		name := f.Name
		if !f.Mode().IsRegular() || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") || files[name] != nil ||
			(name != "manifest.json" && !strings.HasPrefix(name, "data/") && !strings.HasPrefix(name, "reading/")) {
			return report, fmt.Errorf("invalid or duplicate entry %d", i+1)
		}
		if f.UncompressedSize64 > maxBackupBytes-report.Bytes {
			return report, errors.New("backup exceeds size limit")
		}
		report.Bytes += f.UncompressedSize64
		files[name] = f
	}
	report.Entries = len(files)
	if files["data/"+databaseName] == nil {
		return report, errors.New("missing database")
	}
	report.Stage = "manifest"
	var manifest backupManifest
	indexed := files["manifest.json"] != nil
	if indexed {
		if err = readBackupJSON(ctx, files["manifest.json"], &manifest); err != nil || manifest.Format != 1 ||
			manifest.Created < 1 || manifest.Created > time.Now().Add(24*time.Hour).Unix() ||
			len(manifest.Site) != 32 || len(manifest.Files) != len(files)-1 {
			return report, errors.New("invalid or unsupported manifest")
		}
		if _, err = hex.DecodeString(manifest.Site); err != nil {
			return report, errors.New("invalid site identifier")
		}
		report.Site, report.Created = manifest.Site, manifest.Created
	}
	var dir string
	if restore != nil {
		if !indexed {
			return report, errors.New("restore requires a backup with a complete manifest")
		}
		dir = restore.dir
		report.Restore = &restore.report
	} else {
		dir, err = os.MkdirTemp("", "knovia-check-")
		if err != nil {
			return report, errors.New("cannot create verification directory")
		}
		defer func() {
			if os.RemoveAll(dir) != nil {
				report.Status, report.Stage = "failed", "cleanup"
				err = errors.New("cannot remove private verification directory")
			}
		}()
	}
	database := filepath.Join(dir, databaseName)
	for i, f := range z.File {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if f.Name == "manifest.json" {
			continue
		}
		target := ""
		if f.Name == "data/"+databaseName {
			target = database
		}
		if err = verifyBackupEntry(ctx, f, target, manifest.Files, indexed); err != nil {
			if errors.Is(err, errBackupStaging) {
				report.Stage = "staging"
			}
			return report, fmt.Errorf("entry %d: %w", i+1, err)
		}
	}
	report.Stage = "database"
	uri := url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return report, errors.New("cannot open snapshot")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = checkBackupDatabase(ctx, db, &report); err != nil {
		return report, err
	}
	report.Stage = "content"
	if err = checkBackupContent(ctx, db, files, &report); err != nil {
		return report, err
	}
	if (drill != nil || restore != nil) && indexed {
		report.Stage = "drill"
		if restore != nil {
			report.Stage = "restore"
		}
		if err = db.Close(); err != nil {
			return report, errors.New("cannot close verified snapshot")
		}
		if err = prepareRestore(ctx, database, files, manifest, drill, restore); err != nil {
			return report, err
		}
	}
	report.Stage = "complete"
	report.Status = "verified"
	if !indexed {
		report.Status = "partial"
	}
	return report, nil
}

func readBackupJSON(ctx context.Context, f *zip.File, value any) error {
	if f == nil || f.UncompressedSize64 > maxBackupJSON {
		return errors.New("missing or oversized record")
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(verificationReader{ctx, r}, maxBackupJSON+1))
	if err != nil || uint64(len(data)) != f.UncompressedSize64 {
		return errors.New("record read failed")
	}
	return json.Unmarshal(data, value)
}

func verifyBackupEntry(ctx context.Context, f *zip.File, target string, index map[string]backupEntry, indexed bool) error {
	expected, ok := index[f.Name]
	if indexed && (!ok || expected.Size < 0 || uint64(expected.Size) != f.UncompressedSize64) {
		return errors.New("missing manifest entry or incorrect size")
	}
	input, err := f.Open()
	if err != nil {
		return errors.New("cannot open entry")
	}
	defer input.Close()
	sum := sha256.New()
	var dst io.Writer = sum
	var out *os.File
	if target != "" {
		out, err = os.OpenFile(target, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return errBackupStaging
		}
		dst = io.MultiWriter(sum, out)
	}
	err = copyBackupEntry(dst, verificationReader{ctx, input}, f.UncompressedSize64)
	if out != nil && out.Close() != nil {
		return errBackupStaging
	}
	if err != nil {
		return err
	}
	if indexed && hex.EncodeToString(sum.Sum(nil)) != expected.SHA256 {
		return errors.New("SHA-256 mismatch")
	}
	return nil
}

type verificationReader struct {
	ctx context.Context
	r   io.Reader
}

func (v verificationReader) Read(p []byte) (int, error) {
	if err := v.ctx.Err(); err != nil {
		return 0, err
	}
	return v.r.Read(p)
}

var errBackupStaging = errors.New("cannot stage database, check temporary disk space and permissions")

func copyBackupEntry(dst io.Writer, input io.Reader, size uint64) error {
	n, err := io.Copy(dst, io.LimitReader(input, int64(size)+1))
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && pathErr.Op == "write" || errors.Is(err, io.ErrShortWrite) {
		return errBackupStaging
	}
	if err != nil || uint64(n) != size {
		return errors.New("read or CRC check failed")
	}
	return nil
}

func backupQueryError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

func checkStoredBytes(stored sql.NullInt64, actual uint64) error {
	if stored.Valid && (stored.Int64 < 0 || uint64(stored.Int64) != actual) {
		return errors.New("stored object size differs from the database")
	}
	return nil
}

// Every page, including trash, belongs to a rooted tree in its own space.
// Check before constructing the offline reading paths as well as on restore.
func checkBackupTree(ctx context.Context, db *sql.DB) error {
	var id int64
	err := db.QueryRowContext(ctx, `WITH RECURSIVE tree(id,space_id) AS (
  SELECT id,space_id FROM pages WHERE parent_id IS NULL
  UNION SELECT p.id,p.space_id FROM pages p JOIN tree t ON p.parent_id=t.id AND p.space_id=t.space_id
 ) SELECT id FROM pages WHERE id NOT IN (SELECT id FROM tree) LIMIT 1`).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return backupQueryError(ctx, "unsupported page schema")
	}
	return fmt.Errorf("invalid page tree at page %d", id)
}

func checkBackupDatabase(ctx context.Context, db *sql.DB, report *BackupReport) error {
	if err := checkWorkspaceReader(ctx, db); err != nil {
		return backupQueryError(ctx, "unsupported workspace schema")
	}
	var status string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&status); err != nil || status != "ok" {
		return backupQueryError(ctx, "database integrity check failed")
	}
	var invalid bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&invalid); err != nil || invalid {
		return backupQueryError(ctx, "database foreign key check failed")
	}
	if report.Site != "" {
		var site string
		if err := db.QueryRowContext(ctx, "SELECT site FROM backup_identity WHERE singleton=1").Scan(&site); err != nil || site != report.Site {
			return backupQueryError(ctx, "snapshot site mismatch")
		}
	}
	if err := checkBackupTree(ctx, db); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pages").Scan(&report.Pages); err != nil {
		return backupQueryError(ctx, "unsupported page schema")
	}
	var id int64
	var kind string
	err := db.QueryRowContext(ctx, `SELECT 'page',id FROM pages WHERE id NOT IN (SELECT page_id FROM page_documents)
	UNION ALL SELECT 'history',id FROM history WHERE id NOT IN (SELECT history_id FROM history_documents) LIMIT 1`).Scan(&kind, &id)
	if err == nil {
		return fmt.Errorf("missing version pointer for %s %d", kind, id)
	}
	if err != sql.ErrNoRows {
		return backupQueryError(ctx, "unsupported document schema")
	}
	return nil
}

func checkBackupContent(ctx context.Context, db *sql.DB, files map[string]*zip.File, report *BackupReport) error {
	uploads := make(map[string]bool)
	// Older backups predate reviews. The draft tables were introduced
	// together, and retained rounds arrived in a subsequent release.
	var drafts, draftFiles, rounds, storage bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='page_review_drafts'),
	 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_draft_files'),
	 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='page_review_rounds'),
	 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='storage_objects')`).Scan(&drafts, &draftFiles, &rounds, &storage); err != nil || drafts != draftFiles || rounds && !drafts || report.Site != "" && !rounds {
		return backupQueryError(ctx, "unsupported review schema")
	}
	query := "SELECT id FROM files UNION SELECT id FROM retained_files UNION SELECT id FROM detached_files"
	if drafts {
		query += " UNION SELECT id FROM review_draft_files"
	}
	// Legacy databases may predate accounting. Only compare registered
	// objects, keeping a genuine zero-byte upload distinct from missing metadata.
	sizes := "storage_objects"
	if !storage {
		sizes = "(SELECT NULL AS kind,NULL AS oid,NULL AS bytes WHERE 0)"
	}
	rows, err := db.QueryContext(ctx, "SELECT u.id,s.bytes FROM ("+query+") u LEFT JOIN "+sizes+" s ON s.kind='upload' AND s.oid=u.id")
	if err != nil {
		return backupQueryError(ctx, "unsupported upload schema")
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var stored sql.NullInt64
		if err = rows.Scan(&id, &stored); err != nil || !documentVersion.MatchString(id) {
			return errors.New("invalid upload identifier")
		}
		file := files["data/uploads/"+id]
		if file == nil {
			return fmt.Errorf("missing upload %s", id)
		}
		if err = checkStoredBytes(stored, file.UncompressedSize64); err != nil {
			return err
		}
		report.Uploads++
		uploads[id] = true
	}
	if rows.Err() != nil {
		return backupQueryError(ctx, "upload inventory failed")
	}
	// A user can paste an already broken URL. Report it separately from a
	// registered attachment whose original is missing from the archive.
	checkLinks := func(source string) error {
		if !strings.Contains(source, "files") && !strings.ContainsAny(source, "%&") {
			return nil
		}
		return checkBackupLinks(source, uploads, report)
	}
	versions, err := db.QueryContext(ctx, "SELECT d.page_id,d.version,s.bytes FROM ("+liveDocuments+") d LEFT JOIN "+sizes+" s ON s.kind='document' AND s.oid=d.version")
	if err != nil {
		return backupQueryError(ctx, "unsupported version schema")
	}
	defer versions.Close()
	for versions.Next() {
		var id int64
		var version string
		var stored sql.NullInt64
		if err = versions.Scan(&id, &version, &stored); err != nil || id < 1 || !documentVersion.MatchString(version) {
			return errors.New("invalid document pointer")
		}
		dir := fmt.Sprintf("data/documents/%d/%s/", id, version)
		var content documentContent
		if err = readBackupJSON(ctx, files[dir+"state.json"], &content); err != nil || !content.validFormat() {
			return fmt.Errorf("missing or invalid state for page %d", id)
		}
		md := files[dir+"page.md"]
		if md == nil || md.UncompressedSize64 == 0 {
			return fmt.Errorf("missing Markdown for page %d", id)
		}
		if err = checkStoredBytes(stored, md.UncompressedSize64+files[dir+"state.json"].UncompressedSize64); err != nil {
			return err
		}
		if err := checkLinks(content.HTML); err != nil {
			return fmt.Errorf("page %d: %w", id, err)
		}
		report.Versions++
	}
	if versions.Err() != nil {
		return backupQueryError(ctx, "version inventory failed")
	}
	if !drafts {
		return nil
	}
	query = "SELECT html FROM page_review_drafts"
	if rounds {
		query += " UNION ALL SELECT html FROM page_review_rounds"
	}
	reviews, err := db.QueryContext(ctx, query)
	if err != nil {
		return backupQueryError(ctx, "unsupported review schema")
	}
	defer reviews.Close()
	for reviews.Next() {
		var html string
		if err := reviews.Scan(&html); err != nil {
			return errors.New("invalid review content")
		}
		if err := checkLinks(html); err != nil {
			return fmt.Errorf("review: %w", err)
		}
	}
	if reviews.Err() != nil {
		return backupQueryError(ctx, "review inventory failed")
	}
	return nil
}

func checkBackupLinks(source string, uploads map[string]bool, report *BackupReport) error {
	missing := func(raw string) bool {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") {
			return false
		}
		id := attachmentReference(u)
		return id != "" && !uploads[id]
	}
	tokens := html.NewTokenizer(strings.NewReader(source))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			if tokens.Err() != io.EOF {
				return errors.New("invalid HTML")
			}
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			var kind, source string
			for _, attr := range tokens.Token().Attr {
				switch attr.Key {
				case "href", "src":
					if missing(attr.Val) {
						report.MissingLinks++
					}
				case "data-kind":
					kind = attr.Val
				case "data-source":
					source = attr.Val
				}
			}
			if kind == "drawio" || kind == "excalidraw" {
				var drawing struct{ File, Preview string }
				if json.Unmarshal([]byte(source), &drawing) != nil {
					continue
				}
				if missing(drawing.File) {
					return errors.New("missing diagram original")
				}
				if missing(drawing.Preview) {
					report.MissingLinks++
				}
			}
		}
	}
}
