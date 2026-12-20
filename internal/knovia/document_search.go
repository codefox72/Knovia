package knovia

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const documentSearchSchema = `
CREATE TABLE IF NOT EXISTS page_search_aliases (
 page_id INTEGER PRIMARY KEY REFERENCES pages(id) ON DELETE CASCADE,
 aliases TEXT NOT NULL CHECK(json_valid(aliases) AND json_type(aliases)='array')
);
CREATE TABLE IF NOT EXISTS file_search_aliases (
 file_id TEXT PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
 aliases TEXT NOT NULL CHECK(json_valid(aliases) AND json_type(aliases)='array')
);
CREATE INDEX IF NOT EXISTS files_page ON files(page_id);
`

const (
	maxSearchAliases = 20
	maxAliasLength   = 100
	maxSearchResults = 100
)

type searchAliases struct {
	Aliases []string `json:"aliases"`
}

type attachmentSearchAliases struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	searchAliases
}

func (s *Server) registerDocumentSearchRoutes() {
	s.route("GET /api/pages/{id}/aliases", true, s.documentAliases)
	s.route("PUT /api/pages/{id}/aliases", true, s.saveDocumentAliases)
	s.route("PUT /api/pages/{id}/files/{file}/aliases", true, s.saveDocumentAliases)
}

func normalizedSearchText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func searchKey(value string) string {
	return strings.ToLower(normalizedSearchText(value))
}

func normalizeSearchAliases(values []string) ([]string, error) {
	if values == nil || len(values) > maxSearchAliases {
		return nil, problem{400, "请提供别名列表，最多设置 20 个别名"}
	}
	aliases := []string{}
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		name := normalizedSearchText(raw)
		if name == "" || utf8.RuneCountInString(name) > maxAliasLength || strings.ContainsFunc(raw, unicode.IsControl) {
			return nil, problem{400, "每个别名须为 1–100 个字符，且不能包含控制字符"}
		}
		if key := strings.ToLower(name); !seen[key] {
			seen[key] = true
			aliases = append(aliases, name)
		}
	}
	return aliases, nil
}

func (s *Server) documentAliases(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	result := struct {
		searchAliases
		Attachments []attachmentSearchAliases `json:"attachments"`
	}{Attachments: []attachmentSearchAliases{}}
	var raw string
	if err := tx.QueryRow(`SELECT coalesce((SELECT aliases FROM page_search_aliases WHERE page_id=?),'[]')`, p.ID).Scan(&raw); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), &result.Aliases); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT files.id,name,coalesce(aliases,'[]') FROM files
		LEFT JOIN file_search_aliases ON file_id=files.id WHERE page_id=? ORDER BY name,files.id`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item attachmentSearchAliases
		if err := rows.Scan(&item.ID, &item.Name, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &item.Aliases); err != nil {
			return err
		}
		result.Attachments = append(result.Attachments, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}

func (s *Server) saveDocumentAliases(w http.ResponseWriter, r *http.Request, u User) error {
	var in searchAliases
	if err := read(w, r, &in); err != nil {
		return err
	}
	aliases, err := normalizeSearchAliases(in.Aliases)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	value, err := json.Marshal(aliases)
	if err != nil {
		return err
	}
	if file := r.PathValue("file"); file != "" {
		var id string
		if err := tx.QueryRow("SELECT id FROM files WHERE id=? AND page_id=?", file, p.ID).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO file_search_aliases(file_id,aliases) VALUES(?,?)
			ON CONFLICT(file_id) DO UPDATE SET aliases=excluded.aliases`, id, string(value)); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`INSERT INTO page_search_aliases(page_id,aliases) VALUES(?,?)
		ON CONFLICT(page_id) DO UPDATE SET aliases=excluded.aliases`, p.ID, string(value)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, searchAliases{Aliases: aliases})
	return nil
}

type documentSearchMatch struct {
	Line      int    `json:"line,omitempty"`
	Page      int    `json:"page,omitempty"`
	Paragraph int    `json:"paragraph,omitempty"`
	Heading   string `json:"heading,omitempty"`
	Source    string `json:"source"`
	Text      string `json:"text,omitempty"`
}

type documentSearchAttachment struct {
	Reason string `json:"reason,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type documentSearchHit struct {
	Page
	Path       []string                  `json:"path"`
	Match      *documentSearchMatch      `json:"match,omitempty"`
	Attachment *documentSearchAttachment `json:"attachment,omitempty"`
	rank       int
	nameTerms  int
	aliasTerms int
	bodyStart  int
	creatorID  int64
	apiFile    *apiFileGrant
}

func documentSearchTerms(query string) []string {
	var terms []string
	var term strings.Builder
	var quote rune
	flush := func() {
		if key := searchKey(term.String()); key != "" {
			terms = append(terms, key)
		}
		term.Reset()
	}
	for _, char := range query {
		switch {
		case quote != 0 && char == quote:
			flush()
			quote = 0
		case quote == 0 && (char == '"' || char == '“'):
			flush()
			quote = char
			if char == '“' {
				quote = '”'
			}
		case quote == 0 && unicode.IsSpace(char):
			flush()
		default:
			term.WriteRune(char)
		}
	}
	flush()
	return terms
}

func searchSnippet(body string, start int) string {
	const length = 240
	if start >= 0 {
		start = max(0, start-28)
	} else {
		start = 0
	}
	begin, end, index := 0, len(body), 0
	for offset := range body {
		if index == start {
			begin = offset
		}
		if index == start+length {
			end = offset
			break
		}
		index++
	}
	result := body[begin:end]
	if begin != 0 {
		result = "…" + result
	}
	if end != len(body) {
		result += "…"
	}
	return result
}

func (h *documentSearchHit) match(terms []string, exact string, aliases []string, titleOnly bool) bool {
	if len(terms) == 0 {
		h.Body = searchSnippet(normalizedSearchText(h.Body), -1)
		return true
	}
	name := h.Title
	nameSource, aliasSource := "title", "pageAlias"
	if h.Attachment != nil {
		name = h.Attachment.Name
		nameSource, aliasSource = "attachmentName", "attachmentAlias"
	}
	nameKey := searchKey(name)
	if titleOnly && slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(nameKey, term) }) {
		return false
	}
	body := h.Body
	if h.Attachment == nil { // Extracted attachment text is already normalized.
		body = normalizedSearchText(body)
	}
	bodyKey := strings.ToLower(body)
	aliasKeys := make([]string, len(aliases))
	aliasHits := make([]int, len(aliases))
	for i, alias := range aliases {
		aliasKeys[i] = searchKey(alias)
	}
	bodyStart := -1
	for _, term := range terms {
		inName := strings.Contains(nameKey, term)
		inAlias := false
		for i, alias := range aliasKeys {
			if strings.Contains(alias, term) {
				aliasHits[i]++
				inAlias = true
			}
		}
		at := strings.Index(bodyKey, term)
		if !inName && !inAlias && at < 0 {
			return false
		}
		if inName {
			h.nameTerms++
		}
		if inAlias {
			h.aliasTerms++
		}
		if at >= 0 && (bodyStart < 0 || at < bodyStart) {
			bodyStart = at
		}
	}
	if bodyStart >= 0 {
		bodyStart = utf8.RuneCountInString(bodyKey[:bodyStart])
	}
	h.bodyStart = bodyStart
	h.Body = searchSnippet(body, bodyStart)
	alias, best := "", 0
	for i, count := range aliasHits {
		if aliasKeys[i] == exact {
			alias = aliases[i]
			break
		}
		if count > best {
			alias, best = aliases[i], count
		}
	}
	switch {
	case nameKey == exact:
		h.rank, h.Match = 5, &documentSearchMatch{Source: nameSource, Text: name}
	case alias != "" && searchKey(alias) == exact:
		h.rank, h.Match = 4, &documentSearchMatch{Source: aliasSource, Text: alias}
	case h.nameTerms == len(terms):
		h.rank, h.Match = 3, &documentSearchMatch{Source: nameSource, Text: name}
	case h.aliasTerms == len(terms):
		h.rank, h.Match = 2, &documentSearchMatch{Source: aliasSource, Text: alias}
	case alias != "":
		h.rank, h.Match = 1, &documentSearchMatch{Source: aliasSource, Text: alias}
	default:
		h.Match = &documentSearchMatch{Source: "body"}
	}
	return true
}

type documentSearchRow struct {
	*sql.Rows
	extra []any
}

func (r documentSearchRow) Scan(fields ...any) error {
	return r.Rows.Scan(append(fields, r.extra...)...)
}

func compareDocumentSearchHits(a, b documentSearchHit) int {
	if a.rank != b.rank {
		return cmp.Compare(b.rank, a.rank)
	}
	if a.nameTerms != b.nameTerms {
		return cmp.Compare(b.nameTerms, a.nameTerms)
	}
	if a.aliasTerms != b.aliasTerms {
		return cmp.Compare(b.aliasTerms, a.aliasTerms)
	}
	if a.Updated != b.Updated {
		return cmp.Compare(b.Updated, a.Updated)
	}
	if a.ID != b.ID {
		return cmp.Compare(b.ID, a.ID)
	}
	switch {
	case a.Attachment == nil && b.Attachment == nil:
		return 0
	case a.Attachment == nil:
		return -1
	case b.Attachment == nil:
		return 1
	}
	return cmp.Compare(a.Attachment.ID, b.Attachment.ID)
}

func documentSearchPath(q reader, u User, page Page, spaceName string) ([]string, error) {
	path := []string{}
	seen := map[int64]bool{page.ID: true}
	for id := page.Parent; id != 0 && !seen[id]; {
		allowed, _, err := checkedPageRights(q, u, id, page.Space)
		if err != nil {
			return nil, err
		}
		if !allowed {
			break
		}
		seen[id] = true
		var title string
		var parent int64
		err = q.QueryRow(`SELECT title,coalesce(parent_id,0) FROM pages WHERE id=? AND space_id=? AND deleted=0`, id, page.Space).Scan(&title, &parent)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return nil, err
		}
		path = append(path, title)
		id = parent
	}
	path = append(path, spaceName)
	slices.Reverse(path)
	return path, nil
}

func (s *Server) searchDocuments(w http.ResponseWriter, r *http.Request, u User) error {
	return s.searchGrantedDocuments(w, r, u, nil)
}

func (s *Server) searchGrantedDocuments(w http.ResponseWriter, r *http.Request, u User, api *apiRequest) error {
	params := r.URL.Query()
	query := strings.TrimSpace(params.Get("q"))
	if utf8.RuneCountInString(query) > 512 {
		return problem{400, "搜索词最多 512 个字符"}
	}
	terms := documentSearchTerms(query)
	if len(terms) > 32 {
		return problem{400, "最多可搜索 32 个词或短语"}
	}
	exact := strings.Join(terms, " ")
	space := parseID(params.Get("space"))
	tag := strings.TrimSpace(params.Get("tag"))
	exactTag := ""
	if params.Get("exactTag") == "1" {
		exactTag, tag = normalizePageTag(tag), ""
	}
	titleOnly := params.Get("titleOnly") == "1"
	includeAttachments := len(terms) != 0 && !titleOnly && params.Get("kind") != "page"
	paged := params.Get("paged") == "1"
	limit := maxSearchResults
	filters := searchFilters{pages: true, attachments: includeAttachments}
	if paged {
		var err error
		filters, err = parseSearchFilters(params, u.ID)
		if err != nil {
			return err
		}
		if api != nil && !api.Actions.Has("download") {
			filters.attachments = false
		}
		limit = searchPageSize + 1
		space, tag, exactTag = 0, "", ""
		if len(filters.spaces) == 1 {
			space = filters.spaces[0]
		}
	}
	select {
	case s.searchSlots <- struct{}{}:
	case <-r.Context().Done():
		return r.Context().Err()
	}
	// Give the next search its turn before writing to a slow client.
	release := sync.OnceFunc(func() { <-s.searchSlots })
	defer release()
	if api != nil && filters.attachments {
		// A current file reference may need checking against its immutable
		// document while the derived text index is unavailable.
		s.documentWrites.RLock()
		defer s.documentWrites.RUnlock()
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if api == nil && u.ID != 0 {
		if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
			return err
		}
	}
	if exactTag != "" || filters.exactTag {
		filters.tagRedirects, err = searchTagRedirects(tx, append(slices.Clone(filters.tags), exactTag))
		if err != nil {
			return err
		}
	}
	result := make([]documentSearchHit, 0, limit)
	options := []searchOption{}
	knownOptions := map[string]bool{}
	creators := map[int64]string{0: ""}
	creatorName := func(id int64) (string, error) {
		if name, ok := creators[id]; ok {
			return name, nil
		}
		var name string
		err := tx.QueryRow("SELECT name FROM users WHERE id=?", id).Scan(&name)
		creators[id] = name
		return name, err
	}
	spaceNames := map[int64]string{}
	visible := map[int64]map[int64]searchRights{}
	titles := map[int64]string{}
	paths := map[int64][]string{}
	pathFor := func(page Page) ([]string, error) {
		if path, ok := paths[page.ID]; ok {
			return path, nil
		}
		name, known := spaceNames[page.Space]
		if !known {
			if err := tx.QueryRow("SELECT name FROM spaces WHERE id=?", page.Space).Scan(&name); err != nil {
				return nil, err
			}
			spaceNames[page.Space] = name
		}
		var path []string
		var err error
		if paged {
			path, err = projectedSearchPath(tx, page, name, visible[page.Space], titles)
		} else {
			path, err = documentSearchPath(tx, u, page, name)
		}
		paths[page.ID] = path
		return path, err
	}
	access := map[int64]searchRights{}
	check := func(page, space int64) (searchRights, error) {
		if paged {
			tree, ok := visible[space]
			if !ok {
				var err error
				tree, err = searchSpaceRights(tx, u, space)
				if err != nil {
					return searchRights{}, err
				}
				visible[space] = tree
			}
			return tree[page], nil
		}
		if known, ok := access[page]; ok {
			return known, nil
		}
		ops, manager, err := memberAbilities(tx, u, page, space)
		if err != nil && err != sql.ErrNoRows {
			return searchRights{}, err
		}
		known := searchRights{ops: ops, manager: manager}
		access[page] = known
		return known, nil
	}
	inDirectory := map[int64]bool{0: false}
	var within func(int64, int64) bool
	within = func(id, space int64) bool {
		if inside, ok := inDirectory[id]; ok {
			return inside
		}
		inDirectory[id] = false
		inside := slices.Contains(filters.directories, id) || within(visible[space][id].parent, space)
		inDirectory[id] = inside
		return inside
	}
	// Use the reverse file index only for matching candidates. A reference in
	// a hidden page or a private draft must not advertise a file or its aliases.
	visibleReference := func(file string, space int64) (bool, error) {
		refs, err := tx.QueryContext(r.Context(), `SELECT p.id, coalesce(d.version=r.version,0)
			FROM document_attachment_refs r JOIN pages p ON p.id=r.page_id
			LEFT JOIN page_documents d ON d.page_id=p.id
			WHERE r.file_id=? AND p.space_id=? AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND
			(d.version=r.version OR EXISTS(SELECT 1 FROM history h JOIN history_documents hd
				ON hd.history_id=h.id WHERE h.page_id=p.id AND hd.version=r.version))`, file, space)
		if err != nil {
			return false, err
		}
		defer refs.Close()
		for refs.Next() {
			var id int64
			var current bool
			if err := refs.Scan(&id, &current); err != nil {
				return false, err
			}
			view, err := check(id, space)
			if err != nil {
				return false, err
			}
			if view.ops.Has("read") && (current || view.ops.Has("history")) {
				return true, nil
			}
		}
		return false, refs.Err()
	}
	const filter = ` WHERE pages.deleted=0 AND pages.id NOT IN (SELECT page_id FROM page_archives) AND (?=0 OR pages.space_id=?)
		AND (?='' OR pages.tags<>'') AND (?='' OR instr(lower(pages.tags),lower(?))>0)`
	var content textCandidates
	collect := func(fields, from string, attachments bool) error {
		if filters.options != "" && len(options) == filters.optionLimit {
			return nil
		}
		order := ""
		if len(terms) == 0 {
			order = " ORDER BY pages.updated DESC,pages.id DESC"
			if attachments {
				order = " ORDER BY coalesce(f.uploaded,0) DESC,pages.id DESC,f.file"
			}
		}
		if paged {
			if attachments {
				fields += `,coalesce(f.uploader_id,0),coalesce(f.uploaded,0),
                    EXISTS(SELECT 1 FROM document_attachment_refs WHERE file_id=f.file)`
			} else {
				fields += ",coalesce((SELECT creator_id FROM page_creation WHERE page_id=pages.id),0)"
			}
		}
		rows, err := tx.QueryContext(r.Context(), "SELECT "+fields+" FROM "+from+filter+order, space, space, exactTag, tag, tag)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hit documentSearchHit
			var raw string
			extra := []any{&raw}
			if attachments {
				hit.Attachment = &documentSearchAttachment{}
				extra = append(extra, &hit.Attachment.ID, &hit.Attachment.Name)
			}
			var creator, uploaded int64
			referenced := true
			if paged {
				extra = append(extra, &creator)
				if attachments {
					extra = append(extra, &uploaded, &referenced)
				}
			}
			hit.Page, err = scanPage(documentSearchRow{rows, extra})
			if err != nil {
				return err
			}
			if paged && attachments {
				hit.Updated = uploaded
			}
			if !filters.matches(hit, creator) {
				continue
			}
			if exactTag != "" && !filters.tagRedirects.matches(hit.Space, pageTags(hit.Tags), exactTag) {
				continue
			}
			var aliases []string
			if !titleOnly && len(terms) != 0 && raw != "[]" {
				if err := json.Unmarshal([]byte(raw), &aliases); err != nil {
					return err
				}
			}
			if attachments {
				ok, err := s.matchAttachmentText(tx, u, content, &hit, terms, exact, aliases, titleOnly)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			} else if !hit.match(terms, exact, aliases, titleOnly) {
				continue
			}
			if filters.after != nil && filters.compare(hit, *filters.after) <= 0 {
				continue
			}
			index, _ := slices.BinarySearchFunc(result, hit, filters.compare)
			if index == limit {
				if len(terms) == 0 {
					break
				}
				continue
			}
			owner, err := check(hit.ID, hit.Space)
			if err != nil {
				return err
			}
			if !owner.ops.Has("read") || attachments && !owner.ops.Has("download") {
				continue
			}
			if len(filters.directories) > 0 && !within(hit.ID, hit.Space) {
				continue
			}
			// Managers also manage unreferenced uploads in the space inventory.
			if attachments && api != nil {
				grant, err := s.apiFileAccess(tx, api, hit.Attachment.ID)
				if err == sql.ErrNoRows {
					continue
				}
				if err != nil {
					return err
				}
				hit.apiFile = grant
			} else if attachments && !owner.manager {
				if !referenced {
					continue
				}
				visible, err := visibleReference(hit.Attachment.ID, hit.Space)
				if err != nil {
					return err
				}
				if !visible {
					continue
				}
			}
			if filters.options != "" {
				if filters.options == "creator" {
					if knownOptions[strconv.FormatInt(creator, 10)] {
						continue
					}
					hit.Creator, err = creatorName(creator)
					if err != nil {
						return err
					}
				}
				for _, item := range filters.suggestions(hit, creator, knownOptions) {
					knownOptions[item.key()] = true
					if len(knownOptions) <= filters.optionOffset {
						continue
					}
					if filters.options == "directory" {
						item.Path, err = pathFor(hit.Page)
						if err != nil {
							return err
						}
					}
					options = append(options, item)
					if len(options) == filters.optionLimit {
						return nil
					}
				}
				continue
			}
			if len(result) == limit {
				result = result[:limit-1]
			}
			hit.creatorID = creator
			result = slices.Insert(result, index, hit)
			if len(terms) == 0 && !attachments && len(result) == limit {
				break
			}
		}
		return rows.Err()
	}
	bodyField := "body"
	if len(terms) == 0 {
		bodyField = "substr(body,1,241)"
	}
	pageFields := strings.Replace(listFields, "'','',''", "'',"+bodyField+",''", 1)
	if filters.pages {
		if err := collect(pageFields+`,coalesce((SELECT aliases FROM page_search_aliases WHERE page_id=pages.id),'[]')`, "pages", false); err != nil {
			return err
		}
	}
	if filters.attachments {
		if !titleOnly {
			content, err = attachmentCandidates(tx, terms)
			if err != nil {
				return err
			}
		}
		fields := listFields + `,coalesce((SELECT aliases FROM file_search_aliases WHERE file_id=f.file),'[]'),f.file,f.name`
		from := `pages JOIN (SELECT id AS file,page_id AS owner,name FROM files) f ON f.owner=pages.id`
		if paged {
			from = `pages JOIN (SELECT id AS file,page_id AS owner,name,uploader_id,uploaded FROM files LEFT JOIN file_uploads ON file_id=files.id) f ON f.owner=pages.id`
		}
		if err := collect(fields, from, true); err != nil {
			return err
		}
	}
	if api != nil {
		api.searchWindow(filters, result)
		return tx.Commit()
	}
	if filters.options != "" {
		if err := tx.Commit(); err != nil {
			return err
		}
		release()
		write(w, http.StatusOK, options)
		return nil
	}
	next := ""
	if paged && len(result) > searchPageSize {
		result = result[:searchPageSize]
		next = filters.cursor(result[len(result)-1])
	}
	if err := addSearchVerifications(tx, result); err != nil {
		return err
	}
	for i := range result {
		hit := &result[i]
		hit.Creator, err = creatorName(hit.creatorID)
		if err != nil {
			return err
		}
		if paged {
			tree := visible[hit.Space]
			hit.Parent = tree[hit.ID].parent
			if _, ok := tree[hit.Parent]; !ok {
				hit.Parent = 0
				hit.OriginalPath = ""
			}
		} else {
			projectPageParent(tx, u, &hit.Page)
		}
		hit.Path, err = pathFor(hit.Page)
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	release()
	if paged {
		write(w, http.StatusOK, map[string]any{"results": result, "nextCursor": next})
	} else {
		write(w, http.StatusOK, result)
	}
	return nil
}

// Only the final, authorized result window can contribute a status. Probe
// all IDs in one query so an unrelated enabled plan doesn't add a join per hit.
func addSearchVerifications(tx *sql.Tx, hits []documentSearchHit) error {
	ids := make([]int64, 0, len(hits))
	index := make(map[int64]int, len(hits))
	for i, hit := range hits {
		if hit.Attachment == nil {
			ids = append(ids, hit.ID)
			index[hit.ID] = i
		}
	}
	if len(ids) == 0 {
		return nil
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT page_id FROM page_owners WHERE enabled=1 AND page_id IN (SELECT value FROM json_each(?))", string(data))
	if err != nil {
		return err
	}
	defer rows.Close()
	now := time.Now().Unix()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		hit := &hits[index[id]]
		v, err := readVerification(tx, hit.Page, 0, now)
		if err != nil {
			return err
		}
		hit.Verification = &pageVerification{Status: v.Status, ConfirmedAt: v.ConfirmedAt, Current: hit.Revision,
			Revision: v.Revision, Days: v.Days, DueAt: v.DueAt, ConfirmedRevision: v.ConfirmedRevision}
	}
	return rows.Err()
}
