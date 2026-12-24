package knovia

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"
)

const (
	maxAnswerHistory  = 50
	answerHistoryPage = 10
)

type answerHistoryItem struct {
	ID      int64 `json:"id"`
	Created int64 `json:"created"`
}

type answerDependency struct {
	Part      string `json:"part,omitempty"`
	Chunk     bool   `json:"chunk,omitempty"`
	ID        int64  `json:"id"`
	File      string `json:"file,omitempty"`
	Reference string `json:"reference"`
}

// An extractive answer needs only the question, search scope, selection and
// original source identities. Never duplicate the document text in history.
type savedAnswer struct {
	Request  answerRequest
	Choice   answerChoice
	Sources  []answerDependency
	Passages string
}

// A positive generation means the user opted in. Revoking consent or clearing
// history invalidates all pending saves, including across an off/on cycle.
func answerConsent(q reader, user int64) (int64, error) {
	var generation int64
	err := q.QueryRow("SELECT coalesce((SELECT generation FROM answer_preferences WHERE user_id=? AND enabled=1),0)", user).Scan(&generation)
	return generation, err
}

// No candidate is available to witness continued access when a scoped
// question had no matches. Check the selected folder or space directly.
func emptyScopeAccess(tx *sql.Tx, u User, scope answerScope) error {
	if scope.Directory != 0 {
		page, err := readAnswerPage(tx, u, scope.Directory, false)
		if err != nil {
			return err
		}
		if page.Space != scope.Space {
			return sql.ErrNoRows
		}
	} else if scope.Space != 0 {
		_, _, err := spaceAccess(tx, u, scope.Space)
		return err
	}
	return nil
}

func (out *answerResult) saveAnswer(u User, generation int64, in answerRequest, candidates []answerCitation, choice answerChoice) func(*sql.Tx) error {
	if generation == 0 || choice.Status != "answer" && choice.Status != "conflict" && choice.Status != "unknown" {
		return nil
	}
	record := savedAnswer{Request: in, Choice: choice}
	exactParts := false
	for _, c := range candidates {
		if c.indexed != nil || c.tableExcerpt != "" {
			exactParts = true
			break
		}
	}
	for i, c := range candidates {
		if exactParts {
			record.Sources = append(record.Sources, answerDependency{ID: c.ID, File: c.file, Reference: c.Reference, Part: citationKey(c), Chunk: c.indexed != nil})
		} else if i == 0 || candidates[i-1].answerSource != c.answerSource {
			record.Sources = append(record.Sources, answerDependency{ID: c.ID, File: c.file, Reference: c.Reference})
		}
	}
	// Include all excerpts and locations offered to the model, even secondary
	// passages omitted from the result once another passage was cited.
	passages, _ := json.Marshal(candidates)
	record.Passages = digest(string(passages))
	snapshot, _ := json.Marshal(record)
	return func(tx *sql.Tx) error {
		if len(candidates) == 0 {
			err := emptyScopeAccess(tx, u, in.answerScope)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		err := tx.QueryRow(`UPDATE answer_preferences SET latest=latest+1
 WHERE user_id=? AND enabled=1 AND generation=? RETURNING latest`, in.User, generation).Scan(&out.HistoryID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO answer_history(user_id,id,snapshot) VALUES(?,?,?)", in.User, out.HistoryID, snapshot); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM answer_history WHERE user_id=? AND id IN (
 SELECT id FROM answer_history WHERE user_id=? ORDER BY id DESC LIMIT -1 OFFSET ?)`, in.User, in.User, maxAnswerHistory)
		return err
	}
}

func (s *Server) listAnswerHistory(w http.ResponseWriter, r *http.Request, u User) error {
	var before int64
	query := r.URL.Query()
	if values, ok := query["before"]; ok {
		var err error
		before, err = strconv.ParseInt(query.Get("before"), 10, 64)
		if err != nil || before <= 0 || len(values) != 1 {
			return problem{400, "请求格式无效"}
		}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	generation, err := answerConsent(tx, u.ID)
	if err != nil {
		return err
	}
	// A list never loads the snapshots, even for entries that are still valid.
	rows, err := tx.Query(`SELECT id,created FROM answer_history
 WHERE user_id=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?`, u.ID, before, before, answerHistoryPage+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	list := struct {
		Enabled bool                `json:"enabled"`
		Items   []answerHistoryItem `json:"items"`
		Next    int64               `json:"next,omitempty"`
	}{Enabled: generation != 0, Items: []answerHistoryItem{}}
	for rows.Next() {
		var item answerHistoryItem
		if err = rows.Scan(&item.ID, &item.Created); err != nil {
			return err
		}
		if len(list.Items) == answerHistoryPage {
			list.Next = list.Items[len(list.Items)-1].ID
			break
		}
		list.Items = append(list.Items, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	write(w, 200, list)
	return nil
}

func (s *Server) changeAnswerHistory(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		User    int64 `json:"user"`
		Enabled *bool `json:"enabled"`
	}
	if r.Method == http.MethodPut {
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		dec := json.NewDecoder(maxRequestBody(w, r.Body, 256))
		dec.DisallowUnknownFields()
		if kind != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Enabled == nil {
			return problem{400, "请求格式无效"}
		}
		if in.User != u.ID {
			return sql.ErrNoRows
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	result := map[string]bool{"deleted": true}
	switch {
	case in.Enabled != nil:
		_, err = tx.Exec(`INSERT INTO answer_preferences(user_id,enabled) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled,generation=generation+1 WHERE enabled<>excluded.enabled`, u.ID, *in.Enabled)
		result = map[string]bool{"enabled": *in.Enabled}
	case r.PathValue("id") != "":
		var id int64
		err = tx.QueryRow("DELETE FROM answer_history WHERE user_id=? AND id=? RETURNING id", u.ID, parseID(r.PathValue("id"))).Scan(&id)
	default:
		if _, err = tx.Exec("UPDATE answer_preferences SET generation=generation+1 WHERE user_id=?", u.ID); err == nil {
			_, err = tx.Exec("DELETE FROM answer_history WHERE user_id=?", u.ID)
		}
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

func (s *Server) savedAnswer(ctx context.Context, user, id int64) (answerHistoryItem, savedAnswer, error) {
	item := answerHistoryItem{ID: id}
	var record savedAnswer
	var snapshot []byte
	err := s.readers.QueryRowContext(ctx, "SELECT created,snapshot FROM answer_history WHERE user_id=? AND id=?", user, id).Scan(&item.Created, &snapshot)
	if err == nil && (json.Unmarshal(snapshot, &record) != nil || record.Request.User != user || len(record.Sources) > maxAnswerSources) {
		err = sql.ErrNoRows
	}
	return item, record, err
}

func (s *Server) openAnswerHistory(w http.ResponseWriter, r *http.Request, u User) error {
	item, record, err := s.savedAnswer(r.Context(), u.ID, parseID(r.PathValue("id")))
	if err != nil {
		return err
	}
	scope := record.Request.answerRange
	sources, current, err := s.resolveAnswer(r, u, scope, item.ID, record.Sources, record.Request.searchText())
	if err != nil {
		return err
	}
	data, _ := json.Marshal(sources)
	raw, _ := json.Marshal(record.Choice)
	choice := parseAnswerChoice(string(raw), len(sources))
	if !current || record.Passages != digest(string(data)) || choice.Status == "unavailable" {
		write(w, 200, map[string]any{"id": item.ID, "created": item.Created, "stale": true})
		return nil
	}
	out := answerResult{HistoryID: item.ID, Citations: []answerCitation{}, Related: []answerCitation{}}
	out.populate(choice, sources)
	entry := map[string]any{"id": item.ID, "created": item.Created, "question": record.Request.Question, "scope": scope, "result": out}
	if len(record.Request.PreviousQuestions) > 0 {
		entry["previousQuestions"] = record.Request.PreviousQuestions
	}
	write(w, 200, entry)
	return nil
}

// Active dialogs send only comparison keys. Never accept client-supplied
// questions, passages or selections as a history record.
func (s *Server) checkDisplayedAnswer(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Scope     answerRange        `json:"scope"`
		HistoryID int64              `json:"historyId"`
		Sources   []answerDependency `json:"sources"`
	}
	r.Body = maxRequestBody(w, r.Body, 4096)
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.Scope.User != u.ID || in.HistoryID < 0 || len(in.Sources) > maxAnswerSources || len(in.Sources) == 0 && in.HistoryID == 0 {
		return sql.ErrNoRows
	}
	if in.HistoryID != 0 {
		// The client need not send the original dependencies and cannot
		// narrow them to the visible or currently selected excerpt.
		_, record, err := s.savedAnswer(r.Context(), u.ID, in.HistoryID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && record.Request.answerRange != in.Scope {
			write(w, 200, map[string]bool{"current": false})
			return nil
		}
		if err != nil {
			return err
		}
		in.Sources = record.Sources
	}
	_, current, err := s.resolveAnswer(r, u, in.Scope, in.HistoryID, in.Sources, "")
	if err != nil {
		return err
	}
	write(w, 200, map[string]bool{"current": current})
	return nil
}

// Resolve exactly the original list, never a new ranked search. Include all
// dependencies, even when only one is in the user's visible preview.
func (s *Server) resolveAnswer(r *http.Request, u User, scope answerRange, id int64, deps []answerDependency, question string) ([]answerCitation, bool, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	select {
	case s.searchSlots <- struct{}{}:
		defer func() { <-s.searchSlots }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	tx, err := s.readers.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return nil, false, err
	}
	terms := answerTerms(question)
	var sources []answerCitation
	for _, dep := range deps {
		src, err := readAnswerSource(tx, u, scope, dep.ID, dep.File)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if src.reference(scope) != dep.Reference {
			return nil, false, nil
		}
		if question == "" {
			sources = append(sources, answerCitation{answerSource: src})
			continue
		}
		var passages []answerCitation
		if dep.Chunk {
			passages, err = s.embeddingChunks(ctx, tx, src)
		} else {
			passages, err = s.answerPassages(ctx, tx, src, scope, terms)
		}
		if err != nil {
			return nil, false, err
		}
		if dep.Part != "" {
			all := passages
			passages = nil
			for _, c := range all {
				c.Reference = dep.Reference
				if citationKey(c) == dep.Part {
					passages = []answerCitation{c}
					break
				}
			}
		}
		if len(passages) == 0 {
			return nil, false, nil
		}
		sources = append(sources, passages...)
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	sources = sources[:min(len(sources), maxAnswerSources)]
	current, err := s.answerSourcesCurrent(r.WithContext(ctx), u, scope, sources, func(tx *sql.Tx) error {
		if id == 0 {
			return nil
		}
		if len(deps) == 0 {
			if err := emptyScopeAccess(tx, u, scope.answerScope); err != nil {
				return err
			}
		}
		var exists int
		return tx.QueryRow("SELECT 1 FROM answer_history WHERE user_id=? AND id=?", u.ID, id).Scan(&exists)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return sources, current, err
}
