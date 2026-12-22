package knovia

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
	"local/knovia/internal/attachmenttext"
)

//go:embed attachment_text.sql
var attachmentTextSchema string

const textParserVersion = 2

func (s *Server) runAttachmentText(ctx context.Context) {
	defer close(s.attachmentTextDone)
	// The workspace lock guarantees that any previous worker is gone.
	_, _ = s.db.ExecContext(ctx, "UPDATE attachment_text_jobs SET lease=0 WHERE lease<>0")
	defer s.db.Exec("UPDATE attachment_text_jobs SET lease=0 WHERE lease<>0")
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay := time.Second
		if more, err := s.attachmentTextStep(ctx); err == nil && more {
			delay = 60 * time.Millisecond
		}
		timer.Reset(delay)
	}
}

func (s *Server) attachmentTextStep(ctx context.Context) (bool, error) {
	var enabled bool
	var maxMiB, revision int
	if err := s.readers.QueryRowContext(ctx, "SELECT enabled,max_mib,revision FROM attachment_text_settings").Scan(&enabled, &maxMiB, &revision); err != nil {
		return false, err
	}
	if s.diskRoom(32<<20) != nil {
		return false, nil
	}
	// Interleave source discovery and extraction. Even a continuous stream
	// of new versions must not starve previously queued documents.
	var more bool
	var err error
	if enabled {
		more, err = s.indexTextSource(ctx)
		if err != nil {
			return false, err
		}
		var id int64
		var file, name, exclusions, local string
		err = s.readers.QueryRowContext(ctx, `SELECT j.id,j.file_id,f.name,(SELECT exclusions FROM attachment_text_policy),coalesce(sp.exclusions,'')`+textJobFiles+`
           WHERE status='pending' AND lease<=unixepoch() AND parser=?
           AND EXISTS(SELECT 1 FROM current_attachment_text WHERE file_id=j.file_id)
           ORDER BY lease,j.id LIMIT 1`, textParserVersion).Scan(&id, &file, &name, &exclusions, &local)
		if err == nil {
			rules, err := parseTextExclusions(exclusions)
			if err != nil {
				return false, err
			}
			return s.extractAttachment(ctx, id, file, name, maxMiB, revision, rules.excludes(name, local))
		}
		if err != sql.ErrNoRows {
			return false, err
		}
	}
	// Discovery scans stay on the read pool. Don't rescan the entire set
	// for every file; feed batches into a small indexed pending queue.
	if changed, err := s.reconcileTextJobs(ctx, enabled, revision); changed || err != nil {
		return changed, err
	}
	return more, nil
}

func (s *Server) reconcileTextJobs(ctx context.Context, enabled bool, revision int) (bool, error) {
	// Keep format decisions across link changes and rebuilds. Deleting the
	// immutable upload cascades to its job, and a new parser invalidates it.
	const obsolete = `parser<>? OR (reason<>'unsupported' AND NOT EXISTS(
		SELECT 1 FROM current_attachment_text WHERE file_id=attachment_text_jobs.file_id))`
	var stale int64
	err := s.readers.QueryRowContext(ctx, "SELECT id FROM attachment_text_jobs WHERE "+obsolete+" LIMIT 1", textParserVersion).Scan(&stale)
	if err == nil {
		_, err = s.db.ExecContext(ctx, "DELETE FROM attachment_text_jobs WHERE id=? AND ("+obsolete+")", stale, textParserVersion)
		return true, err
	}
	if err != sql.ErrNoRows {
		return false, err
	}
	err = s.readers.QueryRowContext(ctx, `SELECT rowid FROM attachment_text_fts
        WHERE rowid NOT IN (SELECT id FROM attachment_text_jobs) LIMIT 1`).Scan(&stale)
	if err == nil {
		_, err = s.db.ExecContext(ctx, "DELETE FROM attachment_text_fts WHERE rowid=?", stale)
		return true, err
	}
	if err != sql.ErrNoRows {
		return false, err
	}
	if !enabled {
		return false, nil
	}
	rows, err := s.readers.QueryContext(ctx, `SELECT DISTINCT c.file_id,f.name,coalesce(sp.exclusions,''),coalesce(sp.revision,0)
        FROM current_attachment_text c JOIN files f ON f.id=c.file_id
        LEFT JOIN attachment_text_space_policy sp ON sp.space_id=c.space_id
        WHERE NOT EXISTS (SELECT 1 FROM attachment_text_jobs j WHERE j.file_id=c.file_id) LIMIT 16`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	type candidate struct {
		ID, Reason    string
		name, local   string
		SpaceRevision int64
	}
	var batch []candidate
	for rows.Next() {
		var item candidate
		if err = rows.Scan(&item.ID, &item.name, &item.local, &item.SpaceRevision); err != nil {
			return false, err
		}
		batch = append(batch, item)
	}
	if err = rows.Err(); err != nil || len(batch) == 0 {
		return false, err
	}
	var raw string
	if err = s.readers.QueryRowContext(ctx, "SELECT exclusions FROM attachment_text_policy").Scan(&raw); err != nil {
		return false, err
	}
	rules, err := parseTextExclusions(raw)
	if err != nil {
		return false, err
	}
	// Check policy before touching the upload. No transaction is held during
	// file I/O. Recheck both revisions before enqueueing each file.
	for i, item := range batch {
		if rules.excludes(item.name, item.local) {
			batch[i].Reason = "excluded"
		} else if s.unsupportedAttachment(item.ID, item.name) {
			batch[i].Reason = "unsupported"
		}
	}
	data, err := json.Marshal(batch)
	if err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `WITH candidates AS (
        SELECT json_extract(value,'$.ID') AS id,json_extract(value,'$.Reason') AS reason,
            json_extract(value,'$.SpaceRevision') AS local_revision FROM json_each(?)
    ) INSERT OR IGNORE INTO attachment_text_jobs(file_id,parser,status,reason)
        SELECT id,?,CASE WHEN reason='' THEN 'pending' ELSE 'skipped' END,reason FROM candidates
        WHERE (SELECT enabled AND revision=? FROM attachment_text_settings)
        AND EXISTS(SELECT 1 FROM current_attachment_text c
             LEFT JOIN attachment_text_space_policy sp ON sp.space_id=c.space_id
             WHERE c.file_id=candidates.id AND coalesce(sp.revision,0)=candidates.local_revision)`, string(data), textParserVersion, revision)
	return true, err
}

func (s *Server) unsupportedAttachment(id, name string) bool {
	if !documentVersion.MatchString(id) {
		return false
	}
	f, err := os.Open(filepath.Join(s.uploads, id))
	if err != nil {
		return false
	}
	defer f.Close()
	var prefix [512]byte
	n, err := io.ReadFull(f, prefix[:])
	// Leave unreadable files for the worker to report a retryable failure.
	if err != nil && err != io.ErrUnexpectedEOF {
		return false
	}
	return attachmenttext.UnsupportedFormat(strings.ToLower(filepath.Ext(name)), prefix[:n])
}

func (s *Server) extractAttachment(ctx context.Context, id int64, file, name string, maxMiB, revision int, excluded bool) (bool, error) {
	var attempt int
	err := s.db.QueryRowContext(ctx, `UPDATE attachment_text_jobs SET lease=unixepoch()+60,attempts=attempts+1
  WHERE id=? AND status='pending' AND lease<=unixepoch()
  AND (SELECT enabled AND revision=? FROM attachment_text_settings) RETURNING attempts`, id, revision).Scan(&attempt)
	if err != nil {
		return false, err
	}
	// No SQL transaction or publication lock while reading or parsing a file.
	content, digest := attachmenttext.Result{Reason: "excluded"}, ""
	if !excluded {
		content, digest = s.readAttachmentText(ctx, file, name, maxMiB)
	}
	status := "skipped"
	marks := ""
	switch content.Reason {
	case "":
		status = "success"
		data, err := json.Marshal(content.Marks)
		if err != nil {
			return false, err
		}
		marks = string(data)
	case "invalid", "failed", "timeout", "missing":
		status = "failed"
	}
	if err := s.diskRoom(32 << 20); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed, err := tx.Exec(`UPDATE attachment_text_jobs SET status=?,reason=?,digest=?,body=?,marks=?,bytes=?,lease=0
  WHERE id=? AND parser=? AND attempts=? AND status='pending' AND lease>0
  AND (SELECT enabled AND max_mib=? FROM attachment_text_settings)
  AND EXISTS(SELECT 1 FROM current_attachment_text WHERE file_id=attachment_text_jobs.file_id)`,
		status, content.Reason, digest, content.Text, marks, len(content.Text)+len(marks), id, textParserVersion, attempt, maxMiB)
	if err != nil {
		return false, err
	}
	n, err := changed.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if status == "success" {
		if _, err = tx.Exec("INSERT INTO attachment_text_fts(rowid,value) VALUES(?,?)", id, strings.ToLower(content.Text)); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func (s *Server) readAttachmentText(ctx context.Context, id, name string, maxMiB int) (attachmenttext.Result, string) {
	if !documentVersion.MatchString(id) {
		return attachmenttext.Result{Reason: "invalid"}, ""
	}
	f, err := os.Open(filepath.Join(s.uploads, id))
	if err != nil {
		return attachmenttext.Result{Reason: "missing"}, ""
	}
	defer f.Close()
	limit := min(maxMiB<<20, attachmenttext.MaxInput)
	data, err := io.ReadAll(io.LimitReader(cancelableReader{ctx, f}, int64(limit)+1))
	if err != nil {
		return attachmenttext.Result{Reason: "failed"}, ""
	}
	if len(data) > limit {
		return attachmenttext.Result{Reason: "limit"}, ""
	}
	sum := sha256.Sum256(data)
	return attachmenttext.Extract(ctx, strings.ToLower(filepath.Ext(name)), data), hex.EncodeToString(sum[:])
}

func (s *Server) indexTextSource(ctx context.Context) (bool, error) {
	var page int64
	var version string
	err := s.readers.QueryRowContext(ctx, `SELECT r.page_id,r.version FROM document_attachment_refs r
  JOIN page_documents d USING(page_id,version)
  LEFT JOIN attachment_text_links l USING(page_id,version,file_id)
  WHERE l.file_id IS NULL ORDER BY r.page_id LIMIT 1`).Scan(&page, &version)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s.documentWrites.RLock()
	doc, err := s.loadDocument(page, version)
	s.documentWrites.RUnlock()
	// Record negative links for an unreadable immutable version. A later
	// publication or an explicit rebuild re-evaluates the document.
	if err != nil {
		doc.HTML = ""
	}
	links := s.directAttachmentLinks(doc.HTML)
	data, err := json.Marshal(links)
	if err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO attachment_text_links(page_id,version,file_id,direct)
  SELECT r.page_id,r.version,r.file_id,coalesce(r.file_id IN (SELECT value FROM json_each(?)),0)
  FROM document_attachment_refs r JOIN page_documents d USING(page_id,version)
  WHERE r.page_id=? AND r.version=? AND (SELECT enabled FROM attachment_text_settings)`, string(data), page, version)
	return true, err
}

func (s *Server) directAttachmentLinks(source string) []string {
	var links []string
	tok := html.NewTokenizer(strings.NewReader(source))
	for {
		kind := tok.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		node := tok.Token()
		for _, a := range node.Attr {
			if !(node.Data == "a" && a.Key == "href" || node.Data == "img" && a.Key == "src" || a.Key == "data-local-url") {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(a.Val))
			if err != nil || u.Scheme != "" || u.Host != "" {
				continue
			}
			if id := attachmentReference(u); id != "" && (u.Path == "/files/"+id || u.Path == s.basePath+"/files/"+id) {
				links = append(links, id)
			}
		}
	}
	return links
}
