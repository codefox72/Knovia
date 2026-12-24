package knovia

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const maxAnswerSources = 12

// Only immutable published document identities are eligible. A citation
// keeps its complete dependency set in memory until the response is sent.
type answerPageStamp struct {
	ID                                   int64  `json:"id"`
	Space                                int64  `json:"space"`
	Title                                string `json:"title"`
	Revision                             int64  `json:"revision"`
	Version                              string `json:"version"`
	Verification                         string `json:"verification"`
	Expired                              bool   `json:"expired"`
	planRevision, due, epoch, blockEpoch int64
}

type answerSource struct {
	answerPageStamp
	owner              answerPageStamp
	file, name, digest string
	grantRevision      string
	job, settings      int64
}

type answerCitation struct {
	indexed *embeddingJob
	// Reconstructed from the same published page. Keep the original cell
	// as the stable embedding key and history identity.
	tableExcerpt string
	answerSource
	Reference  string                    `json:"reference,omitempty"`
	Quote      string                    `json:"quote"`
	Block      string                    `json:"block,omitempty"`
	Attachment *documentSearchAttachment `json:"attachment,omitempty"`
	Match      *documentSearchMatch      `json:"match,omitempty"`
}

func (c answerCitation) withContext() answerCitation {
	if c.tableExcerpt != "" {
		c.Quote = c.tableExcerpt
	}
	return c
}

// This comparison key binds the caller's scope to the complete published
// source and owner snapshots. It never grants access. No question is kept.
func (src answerSource) reference(scope answerRange) string {
	if scope.Disclosure == "" {
		return digest(fmt.Sprintf("%#v/%#v", scope.answerScope, src))
	}
	return digest(fmt.Sprintf("%#v/%#v", scope, src))
}

func (s *Server) checkAnswerAttachment(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		answerRange
		Page      int64  `json:"page"`
		File      string `json:"file"`
		Version   string `json:"version"`
		Reference string `json:"reference"`
	}
	r.Body = maxRequestBody(w, r.Body, 2048)
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.User != u.ID || in.Page <= 0 || in.Space < 0 || in.Directory < 0 || in.Directory != 0 && in.Space == 0 ||
		!documentVersion.MatchString(in.File) || !documentVersion.MatchString(in.Version) || !documentVersion.MatchString(in.Reference) {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	src, err := readAnswerSource(tx, u, in.answerRange, in.Page, in.File)
	if err != nil {
		return err
	}
	if src.Version != in.Version || src.reference(in.answerRange) != in.Reference {
		return sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	current, err := s.answerSourcesCurrent(r, u, in.answerRange, []answerCitation{{answerSource: src}}, nil)
	if err != nil {
		return err
	}
	if !current {
		return sql.ErrNoRows
	}
	write(w, http.StatusOK, map[string]bool{"current": true})
	return nil
}

func readAnswerPage(tx *sql.Tx, u User, id int64, download bool) (answerPageStamp, error) {
	var p Page
	var stamp answerPageStamp
	err := tx.QueryRow(`SELECT p.id,p.space_id,p.title,p.revision,p.epoch,d.version,coalesce(a.block_epoch,p.epoch)
 FROM pages p JOIN page_documents d ON d.page_id=p.id
 LEFT JOIN page_archive_epochs a ON a.page_id=p.id AND a.epoch=p.epoch
 WHERE p.id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives)`, id).
		Scan(&p.ID, &p.Space, &p.Title, &p.Revision, &p.Epoch, &p.document, &stamp.blockEpoch)
	if err != nil {
		return stamp, err
	}
	ops, _, err := memberAbilities(tx, u, id, p.Space)
	if err != nil {
		return stamp, err
	}
	if !ops.Has("read") || download && !ops.Has("download") || !documentVersion.MatchString(p.document) {
		return stamp, sql.ErrNoRows
	}
	v, err := readVerification(tx, p, u.ID, time.Now().Unix())
	if err != nil {
		return stamp, err
	}
	stamp.ID, stamp.Space, stamp.Title, stamp.Revision, stamp.Version, stamp.epoch = p.ID, p.Space, p.Title, p.Revision, p.document, p.Epoch
	stamp.Verification, stamp.planRevision, stamp.due = v.Status, v.Revision, v.DueAt
	// Handover or new changes can mask a review deadline in the status label.
	stamp.Expired = v.Status != "off" && v.DueAt > 0 && v.DueAt <= time.Now().Unix()
	return stamp, nil
}

func readAnswerSource(tx *sql.Tx, u User, in answerRange, page int64, file string) (answerSource, error) {
	src, err := readPublishedSource(tx, u, in, page, file)
	if err != nil {
		return src, err
	}
	p := src.answerPageStamp
	if err = tx.QueryRow("SELECT revision FROM enabled_answer_spaces WHERE space_id=?", p.Space).Scan(&src.grantRevision); err != nil {
		return src, err
	}
	return src, nil
}

func readPublishedSource(tx *sql.Tx, u User, in answerRange, page int64, file string) (answerSource, error) {
	p, err := readAnswerPage(tx, u, page, file != "")
	src := answerSource{answerPageStamp: p, file: file}
	if err != nil {
		return src, err
	}
	if in.Space != 0 && p.Space != in.Space || in.Disclosure != "" && !allowed(tx, u, page, p.Space, "export") {
		return src, sql.ErrNoRows
	}
	// Do not resolve guessed directories through hidden ancestors.
	if in.Directory != 0 {
		seen := map[int64]bool{}
		for id := page; id != in.Directory; {
			if id == 0 || seen[id] {
				return src, sql.ErrNoRows
			}
			seen[id] = true
			if err := tx.QueryRow("SELECT coalesce(parent_id,0) FROM pages WHERE id=? AND space_id=?", id, p.Space).Scan(&id); err != nil {
				return src, err
			}
			if id == 0 {
				return src, sql.ErrNoRows
			}
			parent, err := readAnswerPage(tx, u, id, false)
			if err != nil {
				return src, err
			}
			if parent.Space != p.Space {
				return src, sql.ErrNoRows
			}
		}
	}
	if file != "" {
		var owner int64
		err = tx.QueryRow(`SELECT c.owner,f.name,j.id,j.digest,a.revision FROM current_attachment_text c
 JOIN files f ON f.id=c.file_id JOIN attachment_text_jobs j ON j.file_id=c.file_id
 JOIN attachment_text_settings a ON a.enabled=1
 WHERE c.source=? AND c.file_id=? AND j.status='success' AND j.parser=?`, page, file, textParserVersion).
			Scan(&owner, &src.name, &src.job, &src.digest, &src.settings)
		if err != nil {
			return src, err
		}
		if !documentVersion.MatchString(file) || !documentVersion.MatchString(src.digest) {
			return src, sql.ErrNoRows
		}
		src.owner, err = readAnswerPage(tx, u, owner, true)
		if err != nil {
			return src, err
		}
		if src.owner.Space != p.Space || in.Disclosure != "" && !allowed(tx, u, owner, p.Space, "export") {
			return src, sql.ErrNoRows
		}
		src.Expired = src.Expired || src.owner.Expired
	}
	if src.Expired && !in.IncludeExpired {
		return src, sql.ErrNoRows
	}
	return src, nil
}

func (s *Server) answerFileCurrent(ctx context.Context, src answerSource) bool {
	file, err := os.Open(filepath.Join(s.uploads, src.file))
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return false
	}
	h := sha256.New()
	n, err := copyArchiveData(ctx, h, io.LimitReader(file, maxFile+1))
	return err == nil && n == info.Size() && hex.EncodeToString(h.Sum(nil)) == src.digest
}

func (s *Server) answerSourcesCurrent(r *http.Request, u User, in answerRange, sources []answerCitation, finish func(*sql.Tx) error) (bool, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	checked := map[answerSource]bool{}
	for _, c := range sources {
		src := c.answerSource
		if !checked[src] && src.file != "" && !s.answerFileCurrent(ctx, src) {
			return false, nil
		}
		checked[src] = true
	}
	// File I/O and inference run outside this short check. Serialize with
	// committed changes using the same connection as permission mutations.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return false, err
	}
	if in.Disclosure != "" {
		if s.answers.external == nil {
			return false, nil
		}
		p, err := s.answers.policy(tx, u, in.answerScope)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if p.Disclosure != in.Disclosure {
			return false, nil
		}
	}
	for _, c := range sources {
		if c.indexed != nil && !c.indexed.searchable(tx) {
			return false, nil
		}
	}
	for src := range checked {
		fresh, err := readAnswerSource(tx, u, in, src.ID, src.file)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if fresh != src {
			return false, nil
		}
	}
	if finish != nil {
		if err = finish(tx); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

type answerRank struct {
	page, space, owner int64
	file               string
	priority, score    int
}

type rankedAnswerSource struct {
	answerSource
	rank answerRank
}

func compareAnswerSources(a, b answerRank) int {
	return cmp.Or(cmp.Compare(b.priority, a.priority), cmp.Compare(b.score, a.score), cmp.Compare(b.page, a.page), cmp.Compare(a.file, b.file))
}

// Search the published text and alias columns used by document search, and
// only the active attachment index. Rank after authorization. Unlike keyword
// search a question can contain words absent from the matching paragraph.
func (s *Server) answerSources(r *http.Request, u User, in answerRequest) ([]answerCitation, error) {
	terms := answerTerms(in.searchText())
	if len(terms) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	select {
	case s.searchSlots <- struct{}{}:
		defer func() { <-s.searchSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
 SELECT p.id,p.space_id,p.id,'',p.title,p.body,coalesce(a.aliases,'[]'),
 EXISTS(SELECT 1 FROM page_owners WHERE page_id=p.id AND enabled=1)
 FROM pages p JOIN enabled_answer_spaces ea ON ea.space_id=p.space_id JOIN space_memberships m ON m.space_id=p.space_id AND m.user_id=?1
 LEFT JOIN page_search_aliases a ON a.page_id=p.id
 WHERE p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND (?2=0 OR p.space_id=?2)
 UNION ALL
 SELECT c.source,c.space_id,c.owner,c.file_id,f.name,j.body,coalesce(a.aliases,'[]'),
 EXISTS(SELECT 1 FROM page_owners WHERE page_id=c.source AND enabled=1)
 FROM current_attachment_text c JOIN enabled_answer_spaces ea ON ea.space_id=c.space_id JOIN space_memberships m ON m.space_id=c.space_id AND m.user_id=?1
 JOIN files f ON f.id=c.file_id JOIN attachment_text_jobs j ON j.file_id=c.file_id
 LEFT JOIN file_search_aliases a ON a.file_id=c.file_id
 WHERE j.status='success' AND j.parser=?3 AND (SELECT enabled FROM attachment_text_settings) AND (?2=0 OR c.space_id=?2)`, u.ID, in.Space, textParserVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []answerRank
	for rows.Next() {
		var hit answerRank
		var title, body, aliases string
		if err = rows.Scan(&hit.page, &hit.space, &hit.owner, &hit.file, &title, &body, &aliases, &hit.priority); err != nil {
			return nil, err
		}
		var names []string
		if aliases != "[]" && json.Unmarshal([]byte(aliases), &names) != nil {
			continue
		}
		hit.score = answerScore(terms, body) + 2*answerScore(terms, title+" "+strings.Join(names, " "))
		if hit.score > 0 {
			matches = append(matches, hit)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	// The enabled flag is an upper bound on the verification boost. Never
	// count a row towards the window until it passes the full live check.
	slices.SortFunc(matches, compareAnswerSources)
	const limit = maxAnswerSources * 2
	var ranked []rankedAnswerSource
	blocked := map[int64]error{}
	var skipped error
	trees := map[int64]map[int64]searchRights{}
	for _, hit := range matches {
		if len(ranked) == limit && compareAnswerSources(hit, ranked[limit-1].rank) >= 0 {
			break
		}
		if len(matches) > limit {
			tree, ok := trees[hit.space]
			if !ok {
				tree, err = searchSpaceRights(tx, u, hit.space)
				if err != nil {
					return nil, err
				}
				trees[hit.space] = tree
			}
			ops := tree[hit.page].ops
			if !ops.Has("read") || hit.file != "" && (!ops.Has("download") || !tree[hit.owner].ops.Has("download")) {
				continue
			}
			if in.Directory != 0 {
				id := hit.page
				for steps := 0; id != 0 && id != in.Directory && steps < len(tree); steps++ {
					id = tree[id].parent
				}
				if id != in.Directory {
					continue
				}
			}
		}
		src, err := readAnswerSource(tx, u, in.answerRange, hit.page, hit.file)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, ok := blocked[src.Space]; !ok {
			err := answerBudget(tx, src.Space, u.ID)
			if err != nil && budgetStatus(err) == "" {
				return nil, err
			}
			blocked[src.Space] = err
		}
		if reason := blocked[src.Space]; reason != nil {
			if skipped == nil {
				skipped = reason
			}
			continue
		}
		hit.priority = 0
		if src.Expired {
			hit.priority = -1
		} else if src.Verification == "valid" || src.Verification == "soon" {
			hit.priority = 1
		}
		// Repeated references to a file share one place in the window.
		// Keep only the best fully authorized source, including its expiry.
		if hit.file != "" {
			existing := slices.IndexFunc(ranked, func(item rankedAnswerSource) bool { return item.file == hit.file })
			if existing >= 0 {
				if compareAnswerSources(ranked[existing].rank, hit) <= 0 {
					continue
				}
				ranked = slices.Delete(ranked, existing, existing+1)
			}
		}
		pos, _ := slices.BinarySearchFunc(ranked, hit, func(item rankedAnswerSource, key answerRank) int { return compareAnswerSources(item.rank, key) })
		if pos < limit {
			if len(ranked) == limit {
				ranked = ranked[:limit-1]
			}
			ranked = slices.Insert(ranked, pos, rankedAnswerSource{src, hit})
		}
	}
	var sources []answerCitation
	for _, hit := range ranked {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		passages, err := s.answerPassages(ctx, tx, hit.answerSource, in.answerRange, terms)
		if err != nil {
			return nil, err
		}
		sources = append(sources, passages...)
		if len(sources) >= maxAnswerSources {
			return sources[:maxAnswerSources], nil
		}
	}
	if skipped != nil && len(sources) == 0 {
		return nil, skipped
	}
	return sources, nil
}

// History resolves the same immutable blocks and attachment locations as the
// first request. A changed source or passage cannot silently replace the old one.
func (s *Server) answerPassages(ctx context.Context, tx *sql.Tx, src answerSource, scope answerRange, terms []string) ([]answerCitation, error) {
	doc, err := s.loadDocument(src.ID, src.Version)
	if err != nil {
		return nil, nil
	}
	var passages []answerCitation
	if src.file != "" {
		if !slices.Contains(s.directAttachmentLinks(doc.HTML), src.file) {
			return nil, nil
		}
		var body, marks string
		if err = tx.QueryRowContext(ctx, "SELECT body,marks FROM attachment_text_jobs WHERE id=?", src.job).Scan(&body, &marks); err != nil {
			return nil, err
		}
		passages = answerFilePassages(src, terms, body, marks)
	} else {
		passages = answerPagePassages(src, terms, doc.HTML)
	}
	reference := src.reference(scope)
	for i := range passages {
		passages[i].Reference = reference
	}
	return passages, nil
}
