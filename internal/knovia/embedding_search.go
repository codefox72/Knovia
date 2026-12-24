package knovia

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"time"
)

// A confirmation covers one submission, including the account, search scope,
// previous questions, both destinations and the space's current index grant.
type queryConfirmation struct {
	token, binding string
	expires        time.Time
}

func (v *embeddingService) binding(in answerRequest, job embeddingJob) string {
	in.VectorConsent = ""
	return digest(fmt.Sprintf("%s/%s/%#v", v.conn.ref, job.revision, in))
}

func (s *Server) previewQueryEmbedding(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "no-store")
	var in answerRequest
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	if in.User != u.ID || !in.validQuestions() || in.Space <= 0 || in.Directory < 0 {
		return sql.ErrNoRows
	}
	out := map[string]any{}
	v := s.embeddings.Load()
	if v != nil && v.model.external != nil {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if allowed := s.queryIndexes(r.WithContext(ctx), u, in, v); len(allowed) > 0 {
			a := v.model.external
			ticket := queryConfirmation{rand.Text(), v.binding(in, allowed[0]), time.Now().Add(5 * time.Minute)}
			v.confirmations.Store(u.ID, ticket)
			out = map[string]any{"name": a.Name, "host": a.Host, "plainHTTP": a.plainHTTP, "consent": ticket.token}
		}
	}
	write(w, 200, out)
	return nil
}

func (j embeddingJob) searchable(tx *sql.Tx) bool {
	var ok int
	return tx.QueryRow(`SELECT 1 FROM active_embedding_jobs WHERE id=? AND revision=? AND current_stamp=? AND stamp=current_stamp AND status='done'`, j.id, j.revision, j.stamp).Scan(&ok) == nil
}

func (s *Server) queryAllowed(tx *sql.Tx, r *http.Request, u User, in answerRequest) bool {
	if verifyAccountSession(tx, r, u.ID, u.Admin) != nil {
		return false
	}
	if s.answers.external != nil || in.Disclosure != "" {
		p, err := s.answers.policy(tx, u, in.answerScope)
		if err != nil || p.Disclosure == "" || p.Disclosure != in.Disclosure {
			return false
		}
	}
	return s.answers.workspaceBudget(tx, time.Now().UTC().Format(time.DateOnly)) == nil
}

const queryJobs = `SELECT c.id,c.space_id,c.page_id,c.file,c.current_stamp,c.revision
 FROM active_embedding_jobs c JOIN enabled_answer_spaces a ON a.space_id=c.space_id
 JOIN space_memberships m ON m.space_id=c.space_id AND m.user_id=?
 WHERE (?2=0 OR c.space_id=?2) AND c.stamp=c.current_stamp AND c.status='done' ORDER BY c.space_id,c.id`

// Require at least one currently readable, in-scope source per charged space
// before asking for a query vector. Do not hold a read snapshot over inference.
func (s *Server) queryIndexes(r *http.Request, u User, in answerRequest, v *embeddingService) []embeddingJob {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil
	}
	defer tx.Rollback()
	if !v.current(tx) || !s.queryAllowed(tx, r, u, in) {
		return nil
	}
	rows, err := tx.QueryContext(r.Context(), queryJobs, u.ID, in.Space)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var eligible []embeddingJob
	var last int64
	var skip bool
	for rows.Next() {
		var j embeddingJob
		if rows.Scan(&j.id, &j.space, &j.page, &j.file, &j.stamp, &j.revision) != nil {
			return nil
		}
		if j.space != last {
			last = j.space
			reason, err := v.budget(tx, j.space, false)
			skip = err != nil || reason != "" || answerBudget(tx, j.space, u.ID) != nil
		}
		if skip {
			continue
		}
		if _, err := readAnswerSource(tx, u, in.answerRange, j.page, j.file); err == nil {
			eligible = append(eligible, j)
			skip = true
			if in.Space != 0 {
				break
			}
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return eligible
}

func (s *Server) semanticAnswers(r *http.Request, u User, in answerRequest) []answerCitation {
	v := s.embeddings.Load()
	if v == nil || v.model.external != nil && (in.Space == 0 || in.VectorConsent == "") {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	jobs := s.queryIndexes(r, u, in, v)
	if len(jobs) == 0 {
		return nil
	}
	if v.model.external != nil {
		expected, ok := v.confirmations.Load(u.ID)
		if !ok {
			return nil
		}
		ticket := expected.(queryConfirmation)
		if ticket.token != in.VectorConsent || ticket.binding != v.binding(in, jobs[0]) || time.Now().After(ticket.expires) || !v.confirmations.CompareAndDelete(u.ID, ticket) {
			return nil
		}
	}
	var spaces []int64
	active := map[int64]string{}
	for _, j := range jobs {
		spaces = append(spaces, j.space)
		active[j.space] = j.revision
	}
	guard := func(tx *sql.Tx) error {
		if !s.queryAllowed(tx, r, u, in) {
			return sql.ErrNoRows
		}
		for _, j := range jobs {
			if !j.searchable(tx) || answerBudget(tx, j.space, u.ID) != nil {
				return sql.ErrNoRows
			}
			if _, err := readAnswerSource(tx, u, in.answerRange, j.page, j.file); err != nil {
				return err
			}
		}
		return nil
	}
	vectors, err := s.embeddingCall(ctx, v, spaces, false, []string{in.searchText()}, guard)
	if err != nil {
		return nil
	}
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil
	}
	defer tx.Rollback()
	if !v.current(tx) || !s.queryAllowed(tx, r, u, in) {
		return nil
	}
	rows, err := tx.QueryContext(ctx, queryJobs, u.ID, in.Space)
	if err != nil {
		return nil
	}
	defer rows.Close()
	type match struct {
		job   embeddingJob
		src   answerSource
		part  string
		score float32
	}
	var best []match
	for rows.Next() {
		var j embeddingJob
		if rows.Scan(&j.id, &j.space, &j.page, &j.file, &j.stamp, &j.revision) != nil {
			return nil
		}
		if active[j.space] != j.revision {
			continue
		}
		src, err := readAnswerSource(tx, u, in.answerRange, j.page, j.file)
		if err != nil {
			continue
		}
		parts, err := tx.QueryContext(ctx, "SELECT part,vector FROM embedding_parts WHERE job=? AND stamp=?", j.id, j.stamp)
		if err != nil {
			return nil
		}
		for parts.Next() {
			var part string
			var vector []byte
			if parts.Scan(&part, &vector) != nil {
				parts.Close()
				return nil
			}
			score := similarity(vectors[0], vector)
			if !(score >= 0.45 && score <= 1.001) {
				continue
			}
			hit := match{j, src, part, score}
			pos := 0
			count := 0
			for pos < len(best) && best[pos].score >= score {
				if best[pos].job.id == j.id {
					count++
				}
				pos++
			}
			if count < 2 && pos < maxAnswerSources {
				best = slices.Insert(best, pos, hit)
				for i := pos + 1; i < len(best); i++ {
					if best[i].job.id == j.id {
						count++
						if count >= 2 {
							best = slices.Delete(best, i, i+1)
							break
						}
					}
				}
				best = best[:min(len(best), maxAnswerSources)]
			}
		}
		parts.Close()
		if parts.Err() != nil {
			return nil
		}
	}
	if rows.Err() != nil {
		return nil
	}
	var hits []answerCitation
	for _, hit := range best {
		if ctx.Err() != nil {
			return nil
		}
		chunks, err := s.embeddingChunks(ctx, tx, hit.src)
		if err != nil {
			continue
		}
		for _, c := range chunks {
			if digest(embeddingText(c)) == hit.part {
				c.Reference = hit.src.reference(in.answerRange)
				c.indexed = &hit.job
				hits = append(hits, c)
				break
			}
		}
	}
	return hits
}

func similarity(a, b []byte) float32 {
	if len(a) != len(b) || len(a)%4 != 0 {
		return 0
	}
	var score float32
	for i := 0; i < len(a); i += 4 {
		score += math.Float32frombits(binary.LittleEndian.Uint32(a[i:])) * math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))
	}
	return score
}

func citationKey(c answerCitation) string {
	raw, _ := json.Marshal(c)
	return digest(string(raw))
}

// Preserve the strongest lexical match, then interleave both lists without
// repeating an excerpt or enlarging the existing model input window.
func mergeAnswers(lexical, semantic []answerCitation) []answerCitation {
	seen := map[string]bool{}
	var out []answerCitation
	for i := 0; i < max(len(lexical), len(semantic)); i++ {
		for _, list := range [][]answerCitation{lexical, semantic} {
			if i >= len(list) {
				continue
			}
			c := list[i]
			// Multiple cells may resolve to the very same table excerpt.
			display := c.withContext()
			if c.tableExcerpt != "" {
				display.Block = ""
			}
			key := citationKey(display)
			if !seen[key] {
				seen[key] = true
				out = append(out, c)
			}
			if len(out) == maxAnswerSources {
				return out
			}
		}
	}
	return out
}
