package knovia

import (
	"context"
	"database/sql"
	"log"
)

const liveDocuments = `SELECT page_id,version FROM page_documents
	UNION SELECT h.page_id,d.version FROM history h JOIN history_documents d ON d.history_id=h.id`

const unindexedDocuments = `SELECT l.page_id,l.version FROM (` + liveDocuments + `) l
	LEFT JOIN document_attachment_versions v USING(page_id,version) WHERE v.version IS NULL`

func attachmentIDs(html string) []string {
	seen := map[string]bool{}
	var ids []string
	for _, match := range attachmentPath.FindAllStringSubmatch(html, -1) {
		if !seen[match[1]] {
			seen[match[1]] = true
			ids = append(ids, match[1])
		}
	}
	return ids
}

func indexDocumentAttachments(tx *sql.Tx, page int64, version string, refs []string) error {
	result, err := tx.Exec("INSERT OR IGNORE INTO document_attachment_versions VALUES(?,?)", page, version)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	for _, id := range refs {
		if _, err = tx.Exec("INSERT INTO document_attachment_refs VALUES(?,?,?)", page, version, id); err != nil {
			return err
		}
	}
	return nil
}

func pointIndexedDocument(tx *sql.Tx, page int64, version string, refs []string) error {
	if err := pointDocument(tx, page, version); err != nil {
		return err
	}
	return indexDocumentAttachments(tx, page, version, refs)
}

func (s *Server) backfillAttachments(ctx context.Context) {
	defer close(s.attachmentIndexDone)
	for _, history := range []bool{false, true} {
		var after int64
		for ctx.Err() == nil {
			next, n, err := s.backfillAttachmentBatch(ctx, history, after)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("backfill attachment references: %v", err)
				}
				return
			}
			if n == 0 {
				break
			}
			after = next
		}
	}
}

func (s *Server) backfillAttachmentBatch(ctx context.Context, history bool, after int64) (int64, int, error) {
	// Page deletion and physical cleanup both take the exclusive lock. Read
	// immutable files outside the SQL transaction, then recheck each pointer.
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	source := `SELECT page_id AS id,page_id,version FROM page_documents`
	if history {
		source = `SELECT h.id,h.page_id,d.version FROM history h JOIN history_documents d ON d.history_id=h.id`
	}
	rows, err := s.readers.QueryContext(ctx, `SELECT l.id,l.page_id,l.version FROM (`+source+`) l
		LEFT JOIN document_attachment_versions v USING(page_id,version)
		WHERE l.id>? AND v.version IS NULL ORDER BY l.id LIMIT 16`, after)
	if err != nil {
		return after, 0, err
	}
	type entry struct {
		id, page int64
		version  string
		refs     []string
	}
	var batch []entry
	for rows.Next() {
		var e entry
		if err = rows.Scan(&e.id, &e.page, &e.version); err != nil {
			rows.Close()
			return after, 0, err
		}
		batch = append(batch, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(batch) == 0 {
		return after, 0, err
	}
	valid := batch[:0]
	for _, e := range batch {
		if ctx.Err() != nil {
			return after, 0, ctx.Err()
		}
		content, err := s.loadDocument(e.page, e.version)
		if err != nil {
			log.Printf("read attachment references for page %d: %v", e.page, err)
			continue
		}
		e.refs = attachmentIDs(content.HTML)
		valid = append(valid, e)
	}
	next := batch[len(batch)-1].id
	if len(valid) == 0 {
		return next, len(batch), nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return after, 0, err
	}
	defer tx.Rollback()
	for _, e := range valid {
		var live bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ("+source+") WHERE id=? AND page_id=? AND version=?)", e.id, e.page, e.version).Scan(&live); err != nil {
			return after, 0, err
		}
		if live {
			if err = indexDocumentAttachments(tx, e.page, e.version, e.refs); err != nil {
				return after, 0, err
			}
		}
	}
	return next, len(batch), tx.Commit()
}
