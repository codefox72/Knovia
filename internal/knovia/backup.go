package knovia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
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
	if err := checkBackupTree(context.Background(), s.db); err != nil {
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
	pages, err := backupReadingPages(q)
	if err != nil {
		return err
	}
	site, err := s.pageLinkSite(q, nil)
	if err != nil {
		return err
	}
	source := readingSource{root: "reading/", html: s.backupReadingHTML, attachment: backupReadingAttachment}
	if err = s.writeReadingArchive(ctx, archive, source, pages, true, true, User{Admin: true}, site); err != nil {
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
	if report, err := verifyBackupContext(ctx, output.Name(), nil, nil); err != nil {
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

// Keep only what the path and title lookups need. The snapshot stays
// immutable until publication, so each document can be read on demand.
func backupReadingPages(q reader) ([]Page, error) {
	rows, err := q.Query(`SELECT p.id,p.space_id,coalesce(p.parent_id,0),p.title,d.version
 FROM pages p JOIN page_documents d ON d.page_id=p.id
 WHERE p.deleted=0 AND p.space_id IN (SELECT id FROM active_spaces) ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []Page
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.Space, &p.Parent, &p.Title, &p.document); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

func (s *Server) backupReadingHTML(p Page) (string, error) {
	if p.ID < 1 || !documentVersion.MatchString(p.document) {
		return "", errors.New("invalid backup document pointer")
	}
	data, err := os.ReadFile(filepath.Join(s.documents, strconv.FormatInt(p.ID, 10), p.document, "state.json"))
	if err != nil {
		return "", err
	}
	var doc struct {
		HTML string `json:"html"`
	}
	if err = json.Unmarshal(data, &doc); err != nil {
		return "", err
	}
	return doc.HTML, nil
}

// A private backup can resolve referenced originals even when their former
// page or space no longer exists. Browser exports keep attachmentAccess.
func backupReadingAttachment(q reader, id string) (attachment, error) {
	file := attachment{id: id}
	err := q.QueryRow(`SELECT name,mime FROM files WHERE id=?1
 UNION ALL SELECT name,mime FROM retained_files WHERE id=?1
 UNION ALL SELECT name,mime FROM detached_files WHERE id=?1
 UNION ALL SELECT name,mime FROM review_draft_files WHERE id=?1 LIMIT 1`, id).Scan(&file.name, &file.mime)
	return file, err
}
