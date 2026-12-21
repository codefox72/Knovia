package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"unicode"

	"local/knovia/internal/attachmenttext"
)

// Search, preview and administration use the same test. Metadata alone may
// be accessible via the owner page, a retained upload, or a private draft.
// We also need a live, directly referencing page with independent rights.
func (s *Server) canReadAttachmentText(tx *sql.Tx, u User, file string) (bool, error) {
	rows, err := tx.Query("SELECT source,space_id FROM current_attachment_text WHERE file_id=?", file)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var page, space int64
		if err = rows.Scan(&page, &space); err != nil {
			return false, err
		}
		ops, _, err := memberAbilities(tx, u, page, space)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return false, err
		}
		if !ops.Has("read") || !ops.Has("download") {
			continue
		}
		_, err = s.attachmentAccess(tx, file, u)
		if err == sql.ErrNoRows {
			return false, nil
		}
		return err == nil, err
	}
	return false, rows.Err()
}

type textCandidates struct {
	enabled bool
	ids     map[int64]bool
}

// A trigram narrows the candidates; it is never evidence of a match. The
// other terms can be in a filename or alias. Short terms (including CJK)
// need direct substring search because trigram produces no token for them.
func attachmentCandidates(tx *sql.Tx, terms []string) (c textCandidates, err error) {
	err = tx.QueryRow("SELECT enabled FROM attachment_text_settings").Scan(&c.enabled)
	if err != nil || !c.enabled || len(terms) == 0 {
		return c, err
	}
	var prefixes, short []string
	var args []any
	for _, term := range terms {
		if strings.ContainsRune(term, 0) {
			return c, nil
		}
		r := []rune(term)
		if len(r) >= 3 {
			prefixes = append(prefixes, `"`+strings.ReplaceAll(string(r[:3]), `"`, `""`)+`"`)
			continue
		}
		// Han characters and digits need no case folding. Let SQLite check
		// the original text without copying all non-matches into Go.
		for _, ch := range r {
			if !unicode.Is(unicode.Han, ch) && !unicode.IsDigit(ch) {
				return c, nil
			}
		}
		short = append(short, "instr(body,?)>0")
		args = append(args, term)
	}
	var queries []string
	if len(short) > 0 {
		queries = append(queries, "SELECT id FROM attachment_text_jobs WHERE status='success' AND ("+strings.Join(short, " OR ")+")")
	}
	if len(prefixes) > 0 {
		queries = append(queries, "SELECT rowid FROM attachment_text_fts WHERE attachment_text_fts MATCH ?")
		args = append(args, strings.Join(prefixes, " OR "))
	}
	rows, err := tx.Query(strings.Join(queries, " UNION ALL "), args...)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	c.ids = map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return c, err
		}
		c.ids[id] = true
	}
	return c, rows.Err()
}

func (s *Server) matchAttachmentText(tx *sql.Tx, u User, c textCandidates, h *documentSearchHit, terms []string, exact string, aliases []string, titleOnly bool) (bool, error) {
	original := *h
	named := h.match(terms, exact, aliases, titleOnly)
	if !c.enabled || titleOnly {
		return named, nil
	}
	var id int64
	var status, reason string
	err := tx.QueryRow("SELECT id,status,reason FROM attachment_text_jobs WHERE file_id=? AND parser=?", h.Attachment.ID, textParserVersion).Scan(&id, &status, &reason)
	if err == sql.ErrNoRows {
		return named, nil
	}
	if err != nil {
		return false, err
	}
	if status == "success" && (named || c.ids != nil && !c.ids[id]) || status != "success" && !named {
		return named, nil
	}
	ok, err := s.canReadAttachmentText(tx, u, h.Attachment.ID)
	if err != nil || !ok {
		return named, err
	}
	if named {
		if status == "pending" {
			reason = "pending"
		}
		h.Attachment.Reason = reason
		return true, nil
	}
	var marks string
	if err = tx.QueryRow("SELECT body,marks FROM attachment_text_jobs WHERE id=?", id).Scan(&original.Body, &marks); err != nil {
		return false, err
	}
	if !original.match(terms, exact, aliases, false) {
		return false, nil
	}
	var locations []attachmenttext.Mark
	if err = json.Unmarshal([]byte(marks), &locations); err != nil {
		return false, err
	}
	pos := sort.Search(len(locations), func(i int) bool { return locations[i].Offset > original.bodyStart }) - 1
	if pos < 0 {
		return false, nil
	}
	m := locations[pos]
	original.Match = &documentSearchMatch{Source: "attachmentContent", Line: m.Line, Page: m.Page, Paragraph: m.Paragraph, Heading: m.Heading}
	*h = original
	return true, nil
}

// A search preview may have been left open after its last source was
// restricted or removed. Ordinary filename and document links keep their
// existing access rules, including the separate history and draft paths.
func (s *Server) attachmentRequestAccess(r *http.Request, u User, id string) (attachment, error) {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return attachment{}, err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return attachment{}, err
	}
	return s.requestedAttachment(tx, r, u, id)
}

func (s *Server) requestedAttachment(tx *sql.Tx, r *http.Request, u User, id string) (attachment, error) {
	if r.URL.Query().Get("currentText") != "1" {
		return s.attachmentAccess(tx, id, u)
	}
	var current bool
	err := tx.QueryRow(`SELECT enabled AND EXISTS(SELECT 1 FROM attachment_text_jobs
  WHERE file_id=? AND status='success' AND parser=?) FROM attachment_text_settings`, id, textParserVersion).Scan(&current)
	if err != nil {
		return attachment{}, err
	}
	if !current {
		return attachment{}, sql.ErrNoRows
	}
	visible, err := s.canReadAttachmentText(tx, u, id)
	if err != nil {
		return attachment{}, err
	}
	if !visible {
		return attachment{}, sql.ErrNoRows
	}
	return s.attachmentAccess(tx, id, u)
}

// Queue behind pending revocations only after disk reads, sniffing and
// directory parsing. Release the writer before sending headers or bytes.
func (s *Server) recheckAttachments(r *http.Request, u User, files ...attachment) error {
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	for _, file := range files {
		current, err := s.requestedAttachment(tx, r, u, file.id)
		if err != nil {
			return err
		}
		if current != file {
			return sql.ErrNoRows
		}
	}
	return nil
}
