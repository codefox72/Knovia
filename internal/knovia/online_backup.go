package knovia

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// OnlineBackup runs inside the process holding the workspace lock. Only the
// scheduler supplies the absolute, operator-authorized destination filename.
func (s *Server) OnlineBackup(ctx context.Context, destination string) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if !s.backupMu.TryLock() {
		return errBackupBusy
	}
	defer s.backupMu.Unlock()
	select {
	case <-s.closed:
		return errors.New("workspace closed")
	default:
	}
	if s.readers == nil {
		return errors.New("online backup requires a running workspace")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	ctx = context.WithValue(ctx, backupPaceKey{}, &backupPace{live: s})
	go func() {
		select {
		case <-s.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	destination, err = s.checkBackupDestination(destination)
	if err != nil {
		return err
	}
	if err = s.diskRoom(0); err != nil {
		return err
	}
	if err = backupCheckpoint(ctx); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "knovia-online-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, removeBackupStage(ctx, dir)) }()
	snapshot := &Server{database: filepath.Join(dir, databaseName), documents: filepath.Join(dir, "documents"), uploads: filepath.Join(dir, "uploads"), basePath: s.basePath, version: s.version}
	if err = s.stageBackup(ctx, snapshot, filepath.Dir(destination)); err != nil {
		return err
	}
	defer snapshot.db.Close()
	if err = checkBackupTree(ctx, snapshot.db); err != nil {
		return err
	}
	return snapshot.publishBackup(ctx, snapshot.database, destination, true)
}

// Only the serial online job carries this state through staging, compression
// and verification. The receiver switches to the snapshot after staging, so
// sample the original workspace, never the backup's own pool.
type backupPaceKey struct{}

type backupPace struct {
	live *Server
	next time.Time
}

func backupCheckpoint(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pace, _ := ctx.Value(backupPaceKey{}).(*backupPace)
	if pace == nil || time.Now().Before(pace.next) {
		return nil
	}
	// Poll briefly to resume as soon as foreground work finishes. Give even
	// a continuously busy workspace one small batch per wait, so long reads
	// cannot starve a backup or keep reclamation suspended indefinitely.
	s := pace.live
	for range 3 {
		if s.documentSyncs.Load() == 0 && s.db.Stats().InUse == 0 && s.readers.Stats().InUse == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	pace.next = time.Now().Add(2 * time.Millisecond)
	return ctx.Err()
}

// Removing tens of thousands of staged files also competes with durable
// saves. Yield between pages and uploads. Always finish cleanup, even after
// cancellation or an error reading one of the staging directories.
func removeBackupStage(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return os.RemoveAll(dir)
	}
cleanup:
	for _, name := range []string{"documents", "uploads"} {
		entries, _ := fs.ReadDir(root.FS(), name)
		for _, entry := range entries {
			if backupCheckpoint(ctx) != nil {
				break cleanup
			}
			_ = root.RemoveAll(filepath.Join(name, entry.Name()))
		}
	}
	root.Close()
	return os.RemoveAll(dir)
}

func (s *Server) checkBackupDestination(destination string) (string, error) {
	if !filepath.IsAbs(destination) || filepath.Clean(destination) != destination {
		return "", errors.New("backup destination must be an absolute filename")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return "", err
	}
	workspace, err := os.Stat(filepath.Dir(s.database))
	if err != nil {
		return "", err
	}
	// Compare identities too, including on case-insensitive filesystems.
	for parent := dir; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return "", err
		}
		if os.SameFile(info, workspace) {
			return "", errors.New("backup destination overlaps workspace")
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
	destination = filepath.Join(dir, filepath.Base(destination))
	if _, err = os.Lstat(destination); err == nil {
		return "", os.ErrExist
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return destination, nil
}

func backupRoom(dir string, size int64) error {
	free, err := availableDisk(dir)
	if err != nil {
		return err
	}
	if size < 0 || free-minDiskFree < size {
		return errors.New("insufficient disk space for backup")
	}
	return nil
}

// Check the floor as compressed output grows, including the reading copy.
type backupWriter struct {
	ctx       context.Context
	file      *os.File
	remaining int64
}

func (w *backupWriter) Write(p []byte) (int, error) {
	if err := backupCheckpoint(w.ctx); err != nil {
		return 0, err
	}
	if w.remaining < int64(len(p)) {
		w.remaining = max(4<<20, int64(len(p)))
		if err := backupRoom(filepath.Dir(w.file.Name()), w.remaining); err != nil {
			return 0, err
		}
	}
	w.remaining -= int64(len(p))
	return w.file.Write(p)
}

func (s *Server) stageBackup(ctx context.Context, snapshot *Server, destinationDir string) error {
	idle := s.reclamation.pause()
	defer s.reclamation.resume()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-idle:
	}
	if err := s.snapshotDatabase(ctx, snapshot.database, destinationDir); err != nil {
		return err
	}
	return s.copyBackupObjects(ctx, snapshot)
}

func (s *Server) copyBackupObjects(ctx context.Context, snapshot *Server) error {
	dir := filepath.Dir(snapshot.database)
	uri := url.URL{Scheme: "file", Path: snapshot.database, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=trusted_schema(0)&_pragma=journal_mode(DELETE)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer func() {
		if snapshot.db == nil {
			db.Close()
		}
	}()
	for _, path := range []string{snapshot.documents, snapshot.uploads} {
		if err = os.Mkdir(path, 0700); err != nil {
			return err
		}
	}
	source, err := os.OpenRoot(filepath.Dir(s.database))
	if err != nil {
		return err
	}
	defer source.Close()
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT o.kind,o.oid,CASE WHEN o.kind='document' THEN o.page_id ELSE 0 END,
 EXISTS(SELECT 1 FROM deleted_space_files d WHERE d.kind=o.kind AND
 d.id=CASE WHEN o.kind='document' THEN CAST(o.page_id AS TEXT) ELSE o.oid END),s.bytes
 FROM (`+storageManifest+`) o LEFT JOIN storage_objects s ON s.kind=o.kind AND s.oid=o.oid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id string
		var page int64
		var queued bool
		var stored sql.NullInt64
		if err = rows.Scan(&kind, &id, &page, &queued, &stored); err != nil {
			return err
		}
		if queued {
			return errors.New("live backup object queued for removal")
		}
		if !documentVersion.MatchString(id) {
			return errors.New("invalid backup object ID")
		}
		var names []string
		switch kind {
		case "document":
			if page < 1 {
				return errors.New("invalid backup page ID")
			}
			path := filepath.Join("documents", strconv.FormatInt(page, 10), id)
			if err = os.MkdirAll(filepath.Join(dir, path), 0700); err != nil {
				return err
			}
			names = []string{filepath.Join(path, "page.md"), filepath.Join(path, "state.json")}
		case "upload":
			names = []string{filepath.Join("uploads", id)}
		default:
			return errors.New("invalid backup object")
		}
		var size uint64
		for _, name := range names {
			n, err := stageBackupFile(ctx, source, dir, name)
			if err != nil {
				return err
			}
			size += uint64(n)
		}
		if err = checkStoredBytes(stored, size); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// The copy contains no interrupted operations or unreferenced files. Drop
	// their billing rows through the normal triggers, never on the live DB.
	if _, err = db.ExecContext(ctx, `DELETE FROM deleted_space_files;
 DELETE FROM storage_objects WHERE kind IN ('reserved','retired');
 PRAGMA query_only=1;`); err != nil {
		return err
	}
	snapshot.db = db
	return nil
}

func backupPreflight(ctx context.Context, db *sql.DB, temp, destinationDir string) error {
	var size int64
	if err := db.QueryRowContext(ctx, `SELECT (SELECT page_count FROM pragma_page_count)*(SELECT page_size FROM pragma_page_size)
 +(SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE kind IN ('document','upload'))`).Scan(&size); err != nil {
		return err
	}
	for _, dir := range []string{temp, destinationDir} {
		if err := backupRoom(dir, size); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) snapshotDatabase(ctx context.Context, filename, destinationDir string) error {
	// A dedicated read-only connection leaves the writer and the read pool
	// free. VACUUM INTO takes one SQLite snapshot, including committed WAL data.
	uri := url.URL{Scheme: "file", Path: s.database, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if err = backupPreflight(ctx, db, filepath.Dir(filename), destinationDir); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", filename)
	return err
}

func stageBackupFile(ctx context.Context, source *os.Root, dir, name string) (int64, error) {
	info, err := source.Lstat(name)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("invalid backup source %q", name)
	}
	in, err := source.Open(name)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if err = backupRoom(dir, info.Size()); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	size, err := copyArchiveData(ctx, out, backupReader{ctx, in})
	closeErr := out.Close()
	if err != nil {
		return 0, err
	}
	if size != info.Size() {
		return 0, io.ErrUnexpectedEOF
	}
	return size, closeErr
}

// Reclaimers can run concurrently. A backup pauses admission and waits only
// for existing removals. A new cleanup must defer rather than wait while it
// may hold documentWrites, storageWork or a database connection.
type fileReclamation struct {
	mu     sync.Mutex
	active int
	paused chan struct{}
}

func (g *fileReclamation) begin() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused != nil {
		return false
	}
	g.active++
	return true
}

func (g *fileReclamation) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active--
	if g.active == 0 && g.paused != nil {
		close(g.paused)
	}
}

// Only the exclusive backup owner can pause and resume reclamation.
func (g *fileReclamation) pause() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paused = make(chan struct{})
	if g.active == 0 {
		close(g.paused)
	}
	return g.paused
}

func (g *fileReclamation) resume() {
	g.mu.Lock()
	g.paused = nil
	g.mu.Unlock()
}
