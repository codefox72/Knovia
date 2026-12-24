package knovia

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"time"
)

func (s *Server) wakeEmbeddings() {
	select {
	case s.embeddingWake <- struct{}{}:
	default:
	}
}

func (s *Server) runEmbeddings(ctx context.Context) {
	defer close(s.embeddingDone)
	var last int64
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.embeddingWake:
		case <-timer.C:
		}
		delay := 5 * time.Second
		if v := s.embeddings.Load(); v != nil {
			j, err := nextEmbeddingJob(s.readers, v, last)
			if err == nil {
				last = j.space
				err = s.indexEmbedding(ctx, v, j)
				if err == nil {
					delay = 200 * time.Millisecond
				}
			}
			if err != nil && ctx.Err() == nil && !errors.Is(err, sql.ErrNoRows) && err != changedConnection && err != errEmbeddingQuota {
				log.Printf("embeddings: indexing paused (%T)", err)
			}
		}
		timer.Reset(delay)
	}
}

type embeddingJob struct {
	id, space, page, authorizer int64
	file, stamp, revision       string
}

func nextEmbeddingJob(db *sql.DB, v *embeddingService, last int64) (embeddingJob, error) {
	var j embeddingJob
	rows, err := db.Query(`SELECT space_id,min(id) FROM active_embedding_jobs
 WHERE paused=0 AND (current_stamp<>stamp OR status='pending') GROUP BY space_id
 ORDER BY space_id<=?,space_id`, last)
	if err != nil {
		return j, err
	}
	defer rows.Close()
	var jobs []embeddingJob
	for rows.Next() {
		if err = rows.Scan(&j.space, &j.id); err != nil {
			return j, err
		}
		jobs = append(jobs, j)
	}
	if err = rows.Err(); err != nil {
		return j, err
	}
	for _, j = range jobs {
		reason, err := v.budget(db, j.space, true)
		if err != nil {
			return j, err
		}
		if reason != "" {
			continue
		}
		err = db.QueryRow(`SELECT page_id,file,authorizer,current_stamp,revision FROM active_embedding_jobs WHERE id=? AND paused=0`, j.id).Scan(&j.page, &j.file, &j.authorizer, &j.stamp, &j.revision)
		return j, err
	}
	return j, sql.ErrNoRows
}

func (j embeddingJob) source(tx *sql.Tx, v *embeddingService) (answerSource, error) {
	var one int
	if err := tx.QueryRow(`SELECT 1 FROM active_embedding_jobs WHERE id=? AND current_stamp=? AND revision=? AND paused=0`, j.id, j.stamp, j.revision).Scan(&one); err != nil {
		return answerSource{}, err
	}
	scope := answerRange{answerScope: answerScope{Space: j.space, IncludeExpired: true}}
	if v.model.external != nil {
		scope.Disclosure = "embedding"
	}
	return readPublishedSource(tx, User{ID: j.authorizer}, scope, j.page, j.file)
}

func (s *Server) embeddingChunks(ctx context.Context, tx *sql.Tx, src answerSource) ([]answerCitation, error) {
	doc, err := s.loadDocument(src.ID, src.Version)
	if err != nil {
		return nil, err
	}
	if src.file == "" {
		return collectPagePassages(src, nil, doc.HTML, true), nil
	}
	if !slices.Contains(s.directAttachmentLinks(doc.HTML), src.file) || !s.answerFileCurrent(ctx, src) {
		return nil, sql.ErrNoRows
	}
	var body, marks string
	if err = tx.QueryRowContext(ctx, "SELECT body,marks FROM attachment_text_jobs WHERE id=?", src.job).Scan(&body, &marks); err != nil {
		return nil, err
	}
	return collectFilePassages(src, nil, body, marks, true), nil
}

func embeddingText(c answerCitation) string {
	title := c.Title
	if c.file != "" {
		title = c.name
	}
	return answerPrefix(title, 96) + "\n" + c.Quote
}

// Store only derived vectors and content keys. Regenerate excerpts from the
// current version for retrieval, so stale or removed text cannot be quoted.
func (s *Server) indexEmbedding(ctx context.Context, v *embeddingService, j embeddingJob) error {
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	src, err := j.source(tx, v)
	if errors.Is(err, sql.ErrNoRows) {
		// A stale extraction or a permission change must not starve the
		// remaining pages. Do not modify a superseding grant or version.
		tx.Rollback()
		_, err = s.db.ExecContext(ctx, `UPDATE embedding_jobs SET stamp=?, status='skipped'
 WHERE id=? AND EXISTS(SELECT 1 FROM active_embedding_jobs WHERE id=? AND current_stamp=? AND revision=? AND paused=0)`, j.stamp, j.id, j.id, j.stamp, j.revision)
		return err
	}
	if err != nil {
		return err
	}
	chunks, loadErr := s.embeddingChunks(ctx, tx, src)
	cached := map[string]bool{}
	rows, err := tx.Query("SELECT part FROM embedding_parts WHERE job=?", j.id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		cached[key] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}

	seen := map[string]bool{}
	var input, keys []string
	state := "done"
	if len(chunks) == 0 {
		state = "skipped"
	}
	if loadErr != nil {
		state = "failed"
	}
	for _, chunk := range chunks {
		text := embeddingText(chunk)
		key := digest(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		if cached[key] {
			continue
		}
		if len(input) == v.Batch {
			state = "pending"
			continue
		}
		input = append(input, text)
		keys = append(keys, key)
	}
	guard := func(tx *sql.Tx) error {
		fresh, err := j.source(tx, v)
		if err != nil {
			return err
		}
		if fresh != src {
			return changedConnection
		}
		return nil
	}
	var vectors [][]byte
	if len(input) > 0 {
		vectors, err = s.embeddingCall(ctx, v, []int64{j.space}, true, input, guard)
		if err != nil {
			if err != errEmbedding {
				return err
			}
			state = "failed"
		}
	}
	writeTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer writeTx.Rollback()
	if !v.current(writeTx) {
		return changedConnection
	}
	if err = guard(writeTx); err != nil {
		return err
	}
	if _, err = writeTx.Exec("UPDATE embedding_jobs SET stamp=?,status=? WHERE id=?", j.stamp, state, j.id); err != nil {
		return err
	}
	for i, data := range vectors {
		if _, err = writeTx.Exec("INSERT OR REPLACE INTO embedding_parts(job,part,vector,stamp) VALUES(?,?,?,?)", j.id, keys[i], data, j.stamp); err != nil {
			return err
		}
	}
	if state == "done" || state == "skipped" {
		for key := range cached {
			if !seen[key] {
				if _, err = writeTx.Exec("DELETE FROM embedding_parts WHERE job=? AND part=?", j.id, key); err != nil {
					return err
				}
			}
		}
		if _, err = writeTx.Exec("UPDATE embedding_parts SET stamp=? WHERE job=? AND stamp<>?", j.stamp, j.id, j.stamp); err != nil {
			return err
		}
	}
	return writeTx.Commit()
}
