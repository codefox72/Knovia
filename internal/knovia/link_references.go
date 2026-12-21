package knovia

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// The target is private to the resolver. In particular, never echo an
// unconfirmed target ID, automatic title, URL or query string in a report.
type linkReference struct {
	block, kind  string
	page         int64
	anchor, file string
	malformed    bool
}

func invalidWebAddress(raw string, u *url.URL, err error) bool {
	if err != nil || u.Hostname() == "" || strings.ContainsAny(raw, " \t\r\n\\") {
		return true
	}
	// url.Parse validates escapes in paths and fragments but leaves RawQuery
	// untouched. Check only its escapes, not application-specific syntax.
	if _, err := url.QueryUnescape(u.RawQuery); err != nil {
		return true
	}
	if port := u.Port(); port != "" {
		_, err = strconv.ParseUint(port, 10, 16)
		return err != nil
	}
	return false
}

func (site pageLinkSite) linkReference(raw string, href bool) linkReference {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err == nil {
		if file := site.exportFileID(u); file != "" {
			return linkReference{kind: "attachment", file: strings.Clone(file)}
		}
	}
	if !href {
		return linkReference{}
	}
	if page := site.pageID(raw); page > 0 {
		ref := linkReference{kind: "page", page: page}
		// URL.Query silently discards a pair with broken escapes, including
		// duplicate block parameters. Keep the reference until the resolver
		// confirms this page belongs to the caller's space.
		for pair := range strings.SplitSeq(u.RawQuery, "&") {
			key, value, _ := strings.Cut(pair, "=")
			name, err := url.QueryUnescape(key)
			if err != nil || name != "block" {
				continue
			}
			anchor, err := url.QueryUnescape(value)
			if err != nil || ref.kind == "anchor" || !blockID.MatchString(anchor) {
				return linkReference{kind: "anchor", page: page, malformed: true}
			}
			ref.kind, ref.anchor = "anchor", strings.Clone(anchor)
		}
		return ref
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(raw, "//") {
		return linkReference{kind: "web", malformed: invalidWebAddress(raw, u, err)}
	}
	return linkReference{}
}

// Keep a bounded window of immutable source facts only. Never cache a
// target status, title or URL. Access is serialized by linkCheckSlot.
type linkSource struct {
	site      pageLinkSite
	id, epoch int64
	version   string
	refs      []linkReference
}

func (s *Server) versionLinks(site pageLinkSite, p Page, skip, limit int) ([]linkReference, error) {
	const maxRefs = 256
	if p.document == "" {
		return site.sourceLinks(p, skip, limit)
	}
	for _, entry := range s.linkSources {
		if entry.id == p.ID && entry.epoch == p.Epoch && entry.version == p.document && entry.site == site {
			return entry.refs[min(skip, len(entry.refs)):min(skip+limit, len(entry.refs))], nil
		}
	}
	if skip > 0 {
		return site.sourceLinks(p, skip, limit)
	}
	refs, err := site.sourceLinks(p, 0, maxRefs+1)
	if err != nil {
		return nil, err
	}
	if len(refs) <= maxRefs {
		if len(s.linkSources) == linkPageLimit {
			copy(s.linkSources, s.linkSources[1:])
			s.linkSources = s.linkSources[:linkPageLimit-1]
		}
		s.linkSources = append(s.linkSources, linkSource{site, p.ID, p.Epoch, p.document, refs})
	}
	return refs[:min(limit, len(refs))], nil
}

// The caller always asks for one extra reference to detect a partial page.
func (site pageLinkSite) sourceLinks(p Page, skip, limit int) ([]linkReference, error) {
	if !strings.Contains(p.HTML, "<") {
		return nil, nil
	}
	if len(p.HTML) > linkDOMLimit {
		return site.streamLinks(p, skip, limit, nil)
	}
	var links []linkReference
	_, err := visitPageBlocks(p, func(root *html.Node) {
		for n := range root.Descendants() {
			if n.Type != html.ElementNode {
				continue
			}
			add := func(ref linkReference) {
				if ref.kind == "" || len(links) >= limit {
					return
				}
				if skip > 0 {
					skip--
					return
				}
				for parent := n; parent != root; parent = parent.Parent {
					if id := shareAttr(parent, "data-knovia-block"); blockID.MatchString(id) {
						ref.block = id
						break
					}
				}
				links = append(links, ref)
			}
			for _, attr := range n.Attr {
				site.visitLink(n.Data, attr.Key, attr.Val, add)
			}
			if len(links) == limit {
				break
			}
		}
	})
	return links, err
}

func (site pageLinkSite) visitLink(tag, key, value string, add func(linkReference)) {
	switch key {
	case "data-page-ref":
		if tag == "span" {
			add(linkReference{kind: "page", page: parseID(value)})
		}
	case "href", "src", "data-local-url":
		add(site.linkReference(value, tag == "a" && key == "href"))
	case "data-source":
		var drawing struct{ File, Preview string }
		if strings.HasPrefix(value, "{") && json.Unmarshal([]byte(value), &drawing) == nil {
			add(site.linkReference(drawing.File, false))
			add(site.linkReference(drawing.Preview, false))
		}
	}
}

func linkAnchors(p Page, refs []linkReference) (map[string]bool, error) {
	if len(p.HTML) > linkDOMLimit {
		ids := map[string]bool{}
		for _, ref := range refs {
			if ref.page == p.ID && ref.kind == "anchor" && !ref.malformed {
				ids[ref.anchor] = false
			}
		}
		_, err := (pageLinkSite{}).streamLinks(p, 0, 0, ids)
		return ids, err
	}
	ids := map[string]bool{}
	_, err := visitPageBlocks(p, func(root *html.Node) {
		for n := range root.Descendants() {
			id := shareAttr(n, "data-knovia-block")
			if !blockID.MatchString(id) {
				continue
			}
			for _, value := range append(strings.Fields(shareAttr(n, "data-knovia-merged")), id) {
				_, duplicate := ids[value]
				ids[value] = !duplicate
			}
		}
	})
	// A negative result is as much a part of this snapshot as a hit.
	for _, ref := range refs {
		if ref.kind == "anchor" && ref.page == p.ID && !ref.malformed {
			if _, ok := ids[ref.anchor]; !ok {
				ids[ref.anchor] = false
			}
		}
	}
	return ids, err
}
