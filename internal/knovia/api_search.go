package knovia

import (
	"database/sql"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// Reuse the paged browser search, including its sort, cursor and visibility
// rules. Bind cursors to this credential and never pass through suggestion
// options or browser flags. An absent filter means the explicit token scope.
func (s *Server) apiSearch(r *http.Request, a *apiRequest, params url.Values) error {
	for key, values := range params {
		switch key {
		case "space":
			for _, v := range values {
				id, err := strconv.ParseInt(v, 10, 64)
				if err != nil || id <= 0 {
					return invalidSearchFilters
				}
				if !slices.Contains(a.Spaces, id) {
					return sql.ErrNoRows
				}
			}
		case "directory", "kind", "tag", "creator":
		case "titleOnly", "exactTag":
			if len(values) != 1 || (values[0] != "0" && values[0] != "1") {
				return invalidSearchFilters
			}
		case "q", "from", "until", "sort", "cursor":
			if len(values) != 1 {
				return invalidSearchFilters
			}
		default:
			return invalidSearchFilters
		}
	}
	if !params.Has("space") {
		for _, id := range a.Spaces {
			params.Add("space", strconv.FormatInt(id, 10))
		}
	}
	params.Set("paged", "1")
	params.Set("_api", strconv.FormatInt(a.id, 10))
	req := r.Clone(r.Context())
	req.URL.RawQuery = params.Encode()
	return s.searchGrantedDocuments(nil, req, a.user, a)
}

// Materialize only public v1 fields. Keep the lookahead hit for the final
// authorization check because even a next cursor discloses another match.
func (a *apiRequest) searchWindow(filters searchFilters, hits []documentSearchHit) {
	next := ""
	if len(hits) > searchPageSize {
		next = filters.cursor(hits[searchPageSize-1])
	}
	results := make([]map[string]any, 0, len(hits))
	for _, h := range hits[:min(len(hits), searchPageSize)] {
		result := map[string]any{"space": h.Space, "id": h.ID, "title": h.Title, "body": h.Body, "updated": h.Updated, "revision": h.Revision}
		if h.Match != nil {
			result["match"] = h.Match
		}
		if h.Attachment != nil {
			result["attachment"] = h.Attachment
		}
		results = append(results, result)
	}
	a.data = map[string]any{"results": results, "nextCursor": next}
	a.recheck = func(tx *sql.Tx) error {
		for _, h := range hits {
			var valid bool
			err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pages WHERE id=? AND space_id=? AND deleted=0 AND revision=? AND title=?
 AND id NOT IN (SELECT page_id FROM page_archives))`, h.ID, h.Space, h.Revision, h.Title).Scan(&valid)
			if err != nil {
				return err
			}
			if !valid {
				return sql.ErrNoRows
			}
			if h.apiFile != nil {
				if err = h.apiFile.check(tx, a); err != nil {
					return err
				}
				if h.Match != nil && h.Match.Source == "attachmentContent" {
					if err = tx.QueryRow(`SELECT enabled AND EXISTS(SELECT 1 FROM attachment_text_jobs WHERE file_id=? AND status='success' AND parser=?)
 FROM attachment_text_settings`, h.Attachment.ID, textParserVersion).Scan(&valid); err != nil {
						return err
					}
					if !valid {
						return sql.ErrNoRows
					}
				}
			} else if !allowed(tx, a.user, h.ID, h.Space, "read") {
				return sql.ErrNoRows
			}
		}
		return nil
	}
}

type apiFileGrant struct {
	id, name, version    string
	space, owner, source int64
}

func (g *apiFileGrant) permitted(tx *sql.Tx, a *apiRequest) bool {
	if !a.Actions.Has("download") || !slices.Contains(a.Spaces, g.space) {
		return false
	}
	for _, id := range []int64{g.owner, g.source} {
		ops, _, err := memberAbilities(tx, a.user, id, g.space)
		if err != nil || !ops.Has("read") || !ops.Has("download") {
			return false
		}
	}
	return true
}

const apiFileReferences = `
 FROM files f JOIN pages owner ON owner.id=f.page_id
 JOIN document_attachment_refs r ON r.file_id=f.id
 JOIN page_documents d ON d.page_id=r.page_id AND d.version=r.version
 JOIN pages p ON p.id=r.page_id AND p.space_id=owner.space_id
 WHERE f.id=? AND owner.deleted=0 AND p.deleted=0
 AND owner.id NOT IN (SELECT page_id FROM page_archives)
 AND p.id NOT IN (SELECT page_id FROM page_archives)`

func (g *apiFileGrant) check(tx *sql.Tx, a *apiRequest) error {
	var current bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1"+apiFileReferences+` AND owner.id=? AND p.id=? AND p.space_id=? AND r.version=? AND f.name=?)`,
		g.id, g.owner, g.source, g.space, g.version, g.name).Scan(&current)
	if err != nil {
		return err
	}
	if !current || !g.permitted(tx, a) {
		return sql.ErrNoRows
	}
	return nil
}

// The reverse index also tracks literal strings. Verify a direct local link
// in a current, readable document in the owner's space. A disabled or lagging
// text index must not block ordinary downloads or filename searches.
// Both callers take the document lock before borrowing a reader.
func (s *Server) apiFileAccess(tx *sql.Tx, a *apiRequest, id string) (*apiFileGrant, error) {
	rows, err := tx.Query(`SELECT f.name,owner.id,p.id,p.space_id,r.version,
 (SELECT direct FROM attachment_text_links l WHERE l.file_id=f.id AND l.page_id=p.id AND l.version=r.version)`+apiFileReferences, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		g := &apiFileGrant{id: id}
		var direct sql.NullBool
		if err = rows.Scan(&g.name, &g.owner, &g.source, &g.space, &g.version, &direct); err != nil {
			return nil, err
		}
		if !g.permitted(tx, a) {
			continue
		}
		if !direct.Valid {
			doc, err := s.loadDocument(g.source, g.version)
			if err != nil {
				return nil, err
			}
			direct.Bool = slices.Contains(s.directAttachmentLinks(doc.HTML), id)
		}
		if direct.Bool {
			return g, nil
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return nil, sql.ErrNoRows
}

func (s *Server) apiDownload(r *http.Request, a *apiRequest, id string) error {
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	grant, err := s.apiFileAccess(tx, a, id)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	file, stat, _, err := s.openAttachment(attachment{id: id, name: grant.name})
	if err != nil {
		return err
	}
	a.file, a.name, a.size = file, grant.name, stat.Size()
	a.recheck = func(tx *sql.Tx) error { return grant.check(tx, a) }
	return nil
}
