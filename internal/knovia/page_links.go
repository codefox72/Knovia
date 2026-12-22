package knovia

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const inaccessiblePageTitle = "页面不可访问"

func (site pageLinkSite) target(tag string, attrs []html.Attribute) (id int64, automatic bool) {
	for _, attr := range attrs {
		if tag == "span" && attr.Key == "data-page-ref" {
			return parseID(attr.Val), true
		}
		if tag == "a" && attr.Key == "href" {
			return site.pageID(attr.Val), false
		}
	}
	return 0, false
}

type pageTitleLookup struct {
	site     pageLinkSite
	q        reader
	user     User
	titles   map[int64]string
	manifest *exportManifest
}

func newPageTitleLookup(q reader, user User, site pageLinkSite) *pageTitleLookup {
	return &pageTitleLookup{site: site, q: q, user: user, titles: map[int64]string{}}
}

func (lookup *pageTitleLookup) title(id int64) (string, error) {
	if title, ok := lookup.titles[id]; ok {
		return title, nil
	}
	var space int64
	var title string
	err := lookup.q.QueryRow("SELECT space_id,title FROM pages WHERE id=? AND deleted=0", id).Scan(&space, &title)
	if errors.Is(err, sql.ErrNoRows) {
		title = ""
	} else if err != nil {
		return "", err
	} else if allowed, _ := pageRights(lookup.q, lookup.user, id, space); !allowed {
		title = ""
	} else {
		title = lookup.user.lang.pageTitle(title)
	}
	if title != "" && lookup.manifest != nil {
		// The lookup cache ensures each projected ID is checked only once.
		if lookup.manifest.targets == nil {
			lookup.manifest.targets = make(map[int64][]int64)
		}
		lookup.manifest.targets[space] = append(lookup.manifest.targets[space], id)
	}
	lookup.titles[id] = title
	return title, nil
}

func (s *Server) pageLinkTitles(w http.ResponseWriter, r *http.Request, u User) error {
	var ids []int64
	if err := read(w, r, &ids); err != nil {
		return err
	}
	if len(ids) > 256 {
		return problem{400, "每次最多解析 256 个页面引用"}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	lookup := newPageTitleLookup(tx, u, pageLinkSite{})
	result := map[int64]string{}
	for _, id := range ids {
		title, err := lookup.title(id)
		if err != nil {
			return err
		}
		if title != "" {
			result[id] = title
		}
	}
	write(w, 200, result)
	return nil
}

// Only affected fragments are reserialized. The immutable document and unaffected
// markup keep their original bytes, including when comparing history snapshots.
func (site pageLinkSite) rewrite(source string, rewrite func(*html.Node, int64, bool) (bool, error)) (string, error) {
	if !strings.Contains(source, "data-page-ref") && !strings.Contains(source, "<a") {
		return source, nil
	}
	return rewritePageTree(source, func(root *html.Node) (bool, error) {
		changed := false
		for n := range root.Descendants() {
			if id, automatic := site.target(n.Data, n.Attr); id > 0 || automatic {
				updated, err := rewrite(n, id, automatic)
				if err != nil {
					return false, err
				}
				changed = changed || updated
			}
		}
		return changed, nil
	})
}

func rewritePageTree(source string, rewrite func(*html.Node) (bool, error)) (string, error) {
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(source), root)
	if err != nil {
		return "", err
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	changed, err := rewrite(root)
	if err != nil {
		return "", err
	}
	if !changed {
		return source, nil
	}
	var result strings.Builder
	for n := range root.ChildNodes() {
		if err := html.Render(&result, n); err != nil {
			return "", err
		}
	}
	return result.String(), nil
}

func emptyPageReference(n *html.Node) {
	for n.FirstChild != nil {
		n.RemoveChild(n.FirstChild)
	}
}

func (s *Server) cleanPageHTML(source string) (string, error) {
	clean, err := normalizeBlockIDs(s.clean.Sanitize(source), 0)
	if err != nil {
		return "", err
	}
	if !strings.Contains(clean, "data-page-ref") {
		return clean, nil
	}
	return (pageLinkSite{}).rewrite(clean, func(n *html.Node, id int64, automatic bool) (bool, error) {
		if !automatic || n.FirstChild == nil && len(n.Attr) == 1 {
			return false, nil
		}
		emptyPageReference(n)
		n.Attr = []html.Attribute{{Key: "data-page-ref", Val: strconv.FormatInt(id, 10)}}
		return true, nil
	})
}

// Snapshots resolve automatic titles against the reader's current permissions.
func (lookup *pageTitleLookup) project(source string) (string, error) {
	return lookup.site.rewrite(source, func(n *html.Node, id int64, automatic bool) (bool, error) {
		title, err := lookup.title(id)
		if err != nil {
			return false, err
		}
		if !automatic {
			if title != "" {
				// Links copied from the address bar may use a configured alias or
				// include the deployment prefix. Follow them in this reader's session.
				for i, attr := range n.Attr {
					if attr.Key != "href" {
						continue
					}
					u, err := url.Parse(attr.Val)
					if err != nil {
						return false, err
					}
					params := u.Query()
					params.Del("page")
					href := "/?page=" + strconv.FormatInt(id, 10)
					if other := params.Encode(); other != "" {
						href += "&" + other
					}
					href += preserveFragment(u)
					n.Attr[i].Val = href
					return href != attr.Val, nil
				}
				return false, nil
			}
			n.Data, n.DataAtom, n.Attr = "span", atom.Span, nil
			return true, nil
		}
		emptyPageReference(n)
		n.Attr = nil
		if title == "" {
			title = lookup.user.lang.text(inaccessiblePageTitle)
		} else {
			n.Data, n.DataAtom = "a", atom.A
			n.Attr = []html.Attribute{{Key: "href", Val: "/?page=" + strconv.FormatInt(id, 10)}}
		}
		n.AppendChild(&html.Node{Type: html.TextNode, Data: title})
		return true, nil
	})
}

func (site pageLinkSite) copiedPageLinks(source string, copied map[int64]int64) (string, error) {
	return site.rewrite(source, func(n *html.Node, id int64, automatic bool) (bool, error) {
		newID := copied[id]
		if newID == 0 {
			return false, nil
		}
		for i, attr := range n.Attr {
			if automatic && attr.Key == "data-page-ref" {
				n.Attr[i].Val = strconv.FormatInt(newID, 10)
			}
			if !automatic && attr.Key == "href" {
				u, err := url.Parse(attr.Val)
				if err != nil {
					return false, err
				}
				params := u.Query()
				params.Set("page", strconv.FormatInt(newID, 10))
				if id := params.Get("block"); blockID.MatchString(id) {
					params.Set("block", copiedBlockID(newID, id))
				}
				u.RawQuery = params.Encode()
				n.Attr[i].Val = u.String()
			}
		}
		return true, nil
	})
}
