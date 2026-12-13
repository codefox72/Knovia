package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Relative /?page URLs are the portable document format. Rooted paths and full
// URLs from pasted HTML belong to a particular deployment. Keep that qualifier
// in the index so a Host header never permanently classifies another site's link.
type pageLinkSite struct {
	path, address, canonical                  string
	requestScheme, requestHost, canonicalHost string
}

func siteAddress(authority, scheme, appPath string) string {
	host := shareHost(authority, scheme)
	return scheme + "://" + host + appPath
}

func (s *Server) pageLinkSite(q reader, r *http.Request) (pageLinkSite, error) {
	site := pageLinkSite{path: s.basePath + "/", requestScheme: "http"}
	if r != nil {
		if r.TLS != nil || s.secureCookie || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			site.requestScheme = "https"
		}
		site.requestHost = shareHost(r.Host, site.requestScheme)
		site.address = siteAddress(r.Host, site.requestScheme, site.path)
	}
	var configured string
	if err := q.QueryRow("SELECT base_url FROM smtp_settings WHERE singleton=1").Scan(&configured); err != nil {
		return site, err
	}
	if u, err := url.Parse(configured); err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
		if r == nil {
			site.requestScheme = u.Scheme
		}
		site.canonicalHost = shareHost(u.Host, u.Scheme)
		site.canonical = siteAddress(u.Host, u.Scheme, site.path)
	}
	return site, nil
}

type scopedPageLink struct {
	id   int64
	site string
}

func pageURLTargets(href string) []scopedPageLink {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.User != nil || u.Opaque != "" || strings.Contains(href, `\`) || strings.HasPrefix(href, "///") {
		return nil
	}
	raw := u.Query().Get("page")
	id := parseID(raw)
	if id <= 0 || strconv.FormatInt(id, 10) != raw {
		return nil
	}
	route := u.EscapedPath()
	if route != "" && !strings.HasPrefix(route, "/") {
		return nil
	}
	route = strings.TrimSuffix(path.Clean("/"+route), "/") + "/"
	if u.Host == "" {
		if u.Scheme != "" {
			return nil
		}
		if route == "/" {
			route = ""
		}
		return []scopedPageLink{{id, route}}
	}
	if u.Scheme == "" {
		return []scopedPageLink{{id, "relative:" + siteAddress(u.Host, "http", route)}, {id, "relative:" + siteAddress(u.Host, "https", route)}}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	return []scopedPageLink{{id, siteAddress(u.Host, u.Scheme, route)}}
}

func (site pageLinkSite) pageID(href string) int64 {
	for _, link := range pageURLTargets(href) {
		key := link.site
		if strings.HasPrefix(key, "relative:") {
			key = strings.TrimPrefix(key, "relative:")
			if !strings.HasPrefix(key, site.requestScheme+"://") {
				continue
			}
		}
		if key == "" || key == site.path || key == site.address || key == site.canonical {
			return link.id
		}
	}
	return 0
}

func (site pageLinkSite) indexQualifiers() string {
	keys := []string{"", site.path, site.address, site.canonical}
	for _, address := range []string{site.address, site.canonical} {
		if strings.HasPrefix(address, site.requestScheme+"://") {
			keys = append(keys, "relative:"+address)
		}
	}
	encoded, _ := json.Marshal(keys)
	return string(encoded)
}

func indexedPageLinks(source string) map[scopedPageLink]bool {
	links := map[scopedPageLink]bool{}
	tokens := html.NewTokenizer(strings.NewReader(source))
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag := tokens.Token()
		for _, attr := range tag.Attr {
			if tag.Data == "span" && attr.Key == "data-page-ref" {
				if id := parseID(attr.Val); id > 0 {
					links[scopedPageLink{id: id}] = true
				}
			}
			if tag.Data == "a" && attr.Key == "href" {
				for _, link := range pageURLTargets(attr.Val) {
					links[link] = true
				}
			}
		}
	}
	return links
}

func (s *Server) upgradePageLinkIndex() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('links') WHERE name='site')`).Scan(&current); err != nil {
		return err
	}
	if current {
		return nil
	}
	// Rebuild from each latest formal document once. Older indexes omitted absolute
	// and prefixed links. Historical snapshots and review drafts stay out of the index.
	if _, err = tx.Exec(`DROP TABLE IF EXISTS links;
		CREATE TABLE links(page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, target_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE, site TEXT NOT NULL, PRIMARY KEY(page_id,target_id,site));
		CREATE INDEX links_target ON links(target_id,site,page_id)`); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT p.id,p.html,coalesce(d.version,'') FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.HTML, &p.document); err != nil {
			return err
		}
		if err := s.loadPage(&p); err != nil {
			return err
		}
		if err := updateLinks(tx, p.ID, p.HTML); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func updateLinks(tx *sql.Tx, id int64, source string) error {
	if _, err := tx.Exec("DELETE FROM links WHERE page_id=?", id); err != nil {
		return err
	}
	return insertPageLinks(tx, id, indexedPageLinks(source))
}

func insertPageLinks(tx *sql.Tx, id int64, links map[scopedPageLink]bool) error {
	for link := range links {
		if _, err := tx.Exec("INSERT INTO links SELECT ?,id,? FROM pages WHERE id=?", id, link.site, link.id); err != nil {
			return err
		}
	}
	return nil
}
