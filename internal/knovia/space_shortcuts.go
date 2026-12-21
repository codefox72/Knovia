package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// An ordered list is replaced as one revision. Internal targets contain only
// monotonically allocated page IDs, so even a purge leaves a repairable entry.
const spaceShortcutSchema = `
CREATE TABLE IF NOT EXISTS space_shortcuts(
 space_id INTEGER PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 items TEXT NOT NULL
);`

type spaceShortcut struct {
	PageID int64  `json:"pageId,omitempty"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
	Broken bool   `json:"broken,omitempty"`
}

type shortcutList struct {
	UserID     int64           `json:"userId"`
	Manageable bool            `json:"manageable"`
	Revision   int64           `json:"revision"`
	Items      []spaceShortcut `json:"items"`
}

// Links are opened directly by the member. Never resolve or fetch their hosts.
func validShortcutURL(raw string) bool {
	if len(raw) > 4096 || strings.Contains(raw, "\\") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" {
		return false
	}
	if u.Port() != "" {
		if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
			return false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(u.Hostname())
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	host, err := idna.Lookup.ToASCII(u.Hostname())
	return err == nil && strings.Trim(host, ".") != ""
}

// A local page address cannot fall back to a public label. Browsers accept
// alternate spellings such as ?page=01 which pageURLTargets deliberately skips.
func shortcutPageID(site pageLinkSite, raw string) (int64, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return 0, problem{400, "请求格式无效"}
	}
	route := strings.TrimSuffix(path.Clean("/"+u.Path), "/index.html")
	address := siteAddress(u.Host, u.Scheme, strings.TrimSuffix(route, "/")+"/")
	if address != site.address && address != site.canonical {
		return 0, nil
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return 0, problem{400, "请求格式无效"}
	}
	values := query["page"]
	if len(values) == 0 {
		return 0, nil
	}
	id := parseID(values[0])
	if len(values) != 1 || id < 1 || strconv.FormatInt(id, 10) != values[0] {
		return 0, problem{400, "请求格式无效"}
	}
	return id, nil
}

func saveShortcuts(tx *sql.Tx, site pageLinkSite, space int64, current, next []spaceShortcut) error {
	existing := map[int64]bool{}
	for _, item := range current {
		existing[item.PageID] = true
	}
	for i, item := range next {
		if item.URL != "" {
			item.Title = strings.TrimSpace(item.Title)
			if item.PageID != 0 || !validShortcutURL(item.URL) || item.Title == "" || utf8.RuneCountInString(item.Title) > 120 {
				return problem{400, "请填写名称和不含登录信息的 HTTP 或 HTTPS 网址"}
			}
			// Pasted local page links must obey the same rules as the page picker.
			id, err := shortcutPageID(site, item.URL)
			if err != nil {
				return err
			}
			item.PageID = id
			if item.PageID == 0 {
				next[i] = spaceShortcut{Title: item.Title, URL: item.URL}
				continue
			}
		}
		if item.PageID <= 0 {
			return problem{400, "请求格式无效"}
		}
		if !existing[item.PageID] {
			var active bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pages WHERE id=? AND space_id=? AND deleted=0 AND id NOT IN (SELECT page_id FROM page_archives))", item.PageID, space).Scan(&active); err != nil {
				return err
			}
			if !active {
				return problem{400, "页面或目录已变更，请刷新后重试"}
			}
		}
		next[i] = spaceShortcut{PageID: item.PageID}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO space_shortcuts(space_id,revision,items) VALUES(?,1,?)
		ON CONFLICT(space_id) DO UPDATE SET revision=revision+1,items=excluded.items`, space, string(data))
	return err
}

func (s *Server) spaceShortcuts(w http.ResponseWriter, r *http.Request, user User) error {
	space := pageID(r)
	db := s.readers
	var change shortcutList
	update := r.Method == http.MethodPut
	if update {
		db = s.db
		r.Body = maxRequestBody(w, r.Body, 512<<10)
		if err := read(w, r, &change); err != nil {
			return err
		}
	}
	tx, err := db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !update})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, user.ID, false); err != nil {
		return err
	}
	_, manager, err := spaceAccess(tx, user, space)
	if err != nil {
		return err
	}
	if update && !manager {
		return sql.ErrNoRows
	}
	result := shortcutList{UserID: user.ID, Manageable: manager, Items: []spaceShortcut{}}
	var raw string
	var items []spaceShortcut
	err = tx.QueryRow("SELECT revision,items FROM space_shortcuts WHERE space_id=?", space).Scan(&result.Revision, &raw)
	if err == nil {
		if err = json.Unmarshal([]byte(raw), &items); err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	if update {
		reject := func(reason error) error {
			if _, ok := reason.(problem); ok {
				tx.Rollback()
				auditSpaceRejection(r.Context(), db, user.ID, space, "space.shortcuts.update", "shortcuts")
			}
			return reason
		}
		if change.UserID != user.ID || change.Items == nil || len(change.Items) > 50 {
			return reject(problem{400, "请求格式无效"})
		}
		if change.Revision != result.Revision {
			return reject(problem{409, "快捷入口已变化，请重新打开后再保存"})
		}
		site, err := s.pageLinkSite(tx, r)
		if err != nil {
			return err
		}
		if err = saveShortcuts(tx, site, space, items, change.Items); err != nil {
			return reject(err)
		}
		if err = auditShortcutChange(tx, user.ID, space); err != nil {
			return err
		}
		items = change.Items
		result.Revision++
	}
	if !manager {
		result.Revision = 0
	}
	for _, item := range items {
		if item.PageID != 0 {
			err := tx.QueryRow("SELECT title FROM pages WHERE id=? AND space_id=? AND deleted=0 AND id NOT IN (SELECT page_id FROM page_archives)", item.PageID, space).Scan(&item.Title)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			item.Broken = err == sql.ErrNoRows
			if !manager {
				if item.Broken {
					continue
				}
				readable, _, err := checkedPageRights(tx, user, item.PageID, space)
				if err != nil {
					return err
				}
				if !readable {
					continue
				}
			}
		}
		result.Items = append(result.Items, item)
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, http.StatusOK, result)
	return nil
}
