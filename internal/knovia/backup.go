package knovia

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errBackupBusy = errors.New("backup already running")

// Backup archives a stopped instance. The caller must ensure no other process
// is modifying the data directory until the archive has been published.
func (s *Server) Backup(destination string) error {
	if !s.backupMu.TryLock() {
		return errBackupBusy
	}
	defer s.backupMu.Unlock()
	if err := checkBackupTree(s.db); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return err
	}
	for _, source := range []string{s.documents, s.uploads} {
		root, err := filepath.EvalSymlinks(source)
		if err != nil {
			return err
		}
		root, err = filepath.Abs(root)
		if err != nil {
			return err
		}
		if parent == root || strings.HasPrefix(parent, root+string(filepath.Separator)) {
			return fmt.Errorf("backup destination must be outside %q", source)
		}
	}
	destination = filepath.Join(parent, filepath.Base(destination))
	dir, err := os.MkdirTemp("", "knovia-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	snapshot := filepath.Join(dir, databaseName)
	if _, err = s.db.Exec("VACUUM INTO ?", snapshot); err != nil {
		return err
	}
	return s.publishBackup(context.Background(), snapshot, destination, false)
}

// For online backups the receiver points exclusively at the staged files
// and database. The stopped command can still walk its original data tree.
func (s *Server) publishBackup(ctx context.Context, snapshot, destination string, online bool) error {
	output, err := os.CreateTemp(filepath.Dir(destination), ".knovia-backup-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	defer output.Close()
	var siteID string
	q := exportQueries{ctx, s.db}
	if err = q.QueryRow("SELECT site FROM backup_identity WHERE singleton=1").Scan(&siteID); err != nil {
		return err
	}
	var writer io.Writer = output
	if online {
		writer = &backupWriter{ctx: ctx, file: output}
	}
	archive := newBackupArchive(writer, siteID, s.version)
	if err = addArchiveFile(ctx, archive, "data/"+databaseName, snapshot); err != nil {
		return err
	}
	for _, source := range []string{s.documents, s.uploads} {
		err = filepath.WalkDir(source, func(filename string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if strings.HasPrefix(entry.Name(), ".pending-") {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unexpected file in data directory: %q", filename)
			}
			relative, err := filepath.Rel(filepath.Dir(source), filename)
			if err != nil {
				return err
			}
			return addArchiveFile(ctx, archive, "data/"+filepath.ToSlash(relative), filename)
		})
		if err != nil {
			return err
		}
	}
	pages, err := s.list(q, "SELECT "+pageFields+" FROM pages WHERE deleted=0 AND space_id IN (SELECT id FROM active_spaces) ORDER BY id")
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(q, nil)
	if err != nil {
		return err
	}
	if err = s.writeReadingArchive(ctx, archive, "reading/", pages, true, true, User{Admin: true}, site); err != nil {
		return err
	}
	if err = archive.Close(); err != nil {
		return err
	}
	if err = output.Sync(); err != nil {
		return err
	}
	if err = output.Close(); err != nil {
		return err
	}
	if online {
		info, err := os.Stat(snapshot)
		if err != nil {
			return err
		}
		if err = backupRoom(os.TempDir(), info.Size()); err != nil {
			return err
		}
	}
	if report, err := verifyBackupContext(ctx, output.Name(), nil); err != nil {
		return fmt.Errorf("verify backup: %w", err)
	} else if report.Status != "verified" {
		return fmt.Errorf("backup verification incomplete")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Link(output.Name(), destination); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(destination))
}
