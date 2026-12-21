package knovia

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const searchPageSize = 30

type searchFilters struct {
	optionOffset, optionLimit             int
	tagRedirects                          tagRedirects
	pages, attachments, updated, exactTag bool
	spaces, directories, creators         []int64
	tags                                  []string
	from, until                           *int64
	options, hint                         string
	binding                               string
	after                                 *documentSearchHit
}

var invalidSearchFilters = problem{400, "搜索筛选条件无效"}

func parseSearchFilters(params url.Values, user int64) (searchFilters, error) {
	var f searchFilters
	for key, values := range params {
		if len(values) > 30 {
			return f, invalidSearchFilters
		}
		for _, value := range values {
			switch key {
			case "space", "directory", "creator", "from", "until":
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil || (key != "from" && key != "until" && n < 0) || key == "directory" && n == 0 {
					return f, invalidSearchFilters
				}
				switch key {
				case "space":
					if n != 0 {
						f.spaces = append(f.spaces, n)
					}
				case "directory":
					f.directories = append(f.directories, n)
				case "creator":
					f.creators = append(f.creators, n)
				case "from":
					f.from = &n
				case "until":
					f.until = &n
				}
			case "tag":
				if value = strings.TrimSpace(value); value != "" {
					if utf8.RuneCountInString(value) > 512 {
						return f, invalidSearchFilters
					}
					f.tags = append(f.tags, strings.ToLower(value))
				}
			case "kind":
				switch value {
				case "page":
					f.pages = true
				case "attachment":
					f.attachments = true
				default:
					return f, invalidSearchFilters
				}
			}
		}
	}
	if !params.Has("kind") {
		f.pages, f.attachments = true, true
	}
	f.exactTag = params.Get("exactTag") == "1"
	f.updated = params.Get("sort") == "updated"
	if !slices.Contains([]string{"", "relevance", "updated"}, params.Get("sort")) || (f.from != nil && f.until != nil && *f.until <= *f.from) {
		return f, invalidSearchFilters
	}
	f.options = params.Get("options")
	f.hint = searchKey(params.Get("hint"))
	if f.options != "" {
		f.optionLimit = searchPageSize
		if params.Has("optionOffset") {
			offset, err := strconv.Atoi(params.Get("optionOffset"))
			if err != nil || offset < 0 {
				return f, invalidSearchFilters
			}
			f.optionOffset = offset
			f.optionLimit++ // One lookahead item for the next-page control.
		}
		if !slices.Contains([]string{"directory", "creator", "tag"}, f.options) || utf8.RuneCountInString(f.hint) > 128 || params.Has("cursor") {
			return f, invalidSearchFilters
		}
		if f.options != "creator" {
			f.pages, f.attachments = true, false
		}
	}
	encoded := params.Get("cursor")
	params.Del("cursor")
	f.binding = strconv.FormatInt(user, 10) + "?" + params.Encode()
	if encoded != "" {
		f.after = f.decodeCursor(encoded)
		if f.after == nil {
			return f, problem{400, "分页信息已失效，请重新搜索"}
		}
	}
	return f, nil
}

func (f searchFilters) matches(hit documentSearchHit, creator int64) bool {
	if len(f.spaces) > 0 && !slices.Contains(f.spaces, hit.Space) || len(f.creators) > 0 && !slices.Contains(f.creators, creator) {
		return false
	}
	if hit.Attachment != nil && hit.Updated == 0 && (f.from != nil || f.until != nil) {
		return false
	}
	if f.from != nil && hit.Updated < *f.from || f.until != nil && hit.Updated >= *f.until {
		return false
	}
	if len(f.tags) == 0 {
		return true
	}
	if f.exactTag {
		tags := pageTags(hit.Tags)
		return slices.ContainsFunc(f.tags, func(tag string) bool { return f.tagRedirects.matches(hit.Space, tags, normalizePageTag(tag)) })
	}
	tags := strings.ToLower(hit.Tags)
	return slices.ContainsFunc(f.tags, func(tag string) bool { return strings.Contains(tags, tag) })
}

func (f searchFilters) compare(a, b documentSearchHit) int {
	if f.updated && a.Updated != b.Updated {
		return cmp.Compare(b.Updated, a.Updated)
	}
	return compareDocumentSearchHits(a, b)
}

// Preserve the complete ordering key even if the last visible hit has since
// changed or disappeared. No query, titles or snippets go into the cursor.
type searchPosition struct {
	Rank, NameTerms, AliasTerms int
	Updated, Page               int64
	File                        string
}

var searchCursorKey = []byte(rand.Text())

func (f searchFilters) sign(position []byte) []byte {
	mac := hmac.New(sha256.New, searchCursorKey)
	mac.Write([]byte(f.binding))
	mac.Write([]byte{0})
	mac.Write(position)
	return mac.Sum(nil)
}

func (f searchFilters) cursor(hit documentSearchHit) string {
	position := searchPosition{Rank: hit.rank, NameTerms: hit.nameTerms, AliasTerms: hit.aliasTerms, Updated: hit.Updated, Page: hit.ID}
	if hit.Attachment != nil {
		position.File = hit.Attachment.ID
	}
	data, _ := json.Marshal(position)
	return base64.RawURLEncoding.EncodeToString(append(data, f.sign(data)...))
}

func (f searchFilters) decodeCursor(encoded string) *documentSearchHit {
	if len(encoded) > 512 {
		return nil
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) <= sha256.Size {
		return nil
	}
	body, signature := data[:len(data)-sha256.Size], data[len(data)-sha256.Size:]
	var position searchPosition
	if !hmac.Equal(signature, f.sign(body)) || json.Unmarshal(body, &position) != nil {
		return nil
	}
	hit := &documentSearchHit{rank: position.Rank, nameTerms: position.NameTerms, aliasTerms: position.AliasTerms}
	hit.Updated, hit.ID = position.Updated, position.Page
	if position.File != "" {
		hit.Attachment = &documentSearchAttachment{ID: position.File}
	}
	return hit
}

type searchOption struct {
	ID   int64    `json:"id"`
	Name string   `json:"name"`
	Path []string `json:"path,omitempty"`
}

func (f searchFilters) suggestions(hit documentSearchHit, creator int64, known map[string]bool) []searchOption {
	var candidates []searchOption
	switch f.options {
	case "directory":
		candidates = []searchOption{{ID: hit.ID, Name: hit.Title}}
	case "creator":
		candidates = []searchOption{{ID: creator, Name: hit.Creator}}
	case "tag":
		for _, tag := range pageTags(hit.Tags) {
			candidates = append(candidates, searchOption{Name: tag})
		}
	}
	return slices.DeleteFunc(candidates, func(item searchOption) bool {
		if f.options == "creator" && item.ID == 0 && !known[item.key()] {
			return !strings.Contains("未记录", f.hint) && !strings.Contains("未記錄", f.hint) && !strings.Contains("unknown", f.hint)
		}
		return known[item.key()] || !strings.Contains(searchKey(item.Name), f.hint)
	})
}

func (o searchOption) key() string {
	if o.ID != 0 {
		return strconv.FormatInt(o.ID, 10)
	}
	return normalizePageTag(o.Name)
}

type searchRights struct {
	ops     abilities
	manager bool
	parent  int64
}

// A broad filter may match every page. Resolve each candidate space once,
// using the same live tree, permission boundaries and parent projection as
// the sidebar. Never follow a guessed ID through an inaccessible ancestor.
func searchSpaceRights(tx *sql.Tx, u User, space int64) (map[int64]searchRights, error) {
	base, manager, err := spaceAccess(tx, u, space)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query("SELECT id,coalesce(parent_id,0) FROM pages WHERE space_id=? AND deleted=0", space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []Page
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.Parent); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !manager {
		pages, err = permittedPages(tx, u.ID, space, base, pages)
		if err != nil {
			return nil, err
		}
	}
	visible := make(map[int64]searchRights, len(pages))
	for _, p := range pages {
		if manager {
			p.Abilities = editAbilities
		}
		visible[p.ID] = searchRights{ops: p.Abilities, manager: manager, parent: p.Parent}
	}
	return visible, nil
}

// projectedSearchPath uses the same transaction and visibility map as the
// paginated search. Only fetch titles for visible ancestors of actual hits.
// Page IDs are unique and the title cache lives for this request only.
func projectedSearchPath(q reader, page Page, spaceName string, tree map[int64]searchRights, titles map[int64]string) ([]string, error) {
	path := []string{}
	seen := map[int64]bool{page.ID: true}
	for id := tree[page.ID].parent; id != 0 && !seen[id]; {
		ancestor, ok := tree[id]
		if !ok || !ancestor.ops.Has("read") {
			break
		}
		seen[id] = true
		title, ok := titles[id]
		if !ok {
			err := q.QueryRow("SELECT title FROM pages WHERE id=? AND space_id=? AND deleted=0", id, page.Space).Scan(&title)
			if err == sql.ErrNoRows {
				break
			}
			if err != nil {
				return nil, err
			}
			titles[id] = title
		}
		path = append(path, title)
		id = ancestor.parent
	}
	path = append(path, spaceName)
	slices.Reverse(path)
	return path, nil
}
