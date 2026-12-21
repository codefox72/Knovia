package knovia

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const linkDOMLimit = 2 << 20

type linkBlock struct{ group, index int }
type linkFrame struct {
	tag    atom.Atom
	group  int
	id     string
	legacy linkBlock
}

// Walk sanitized, published HTML with a bounded ancestor stack. Match the
// group and index rules of visitPageBlocks without allocating a DOM or a set
// of every anchor. Legacy IDs contain the final group size, so defer only the
// requested positions until EOF. A nil wanted map selects source extraction.
func (site pageLinkSite) streamLinks(p Page, skip, limit int, wanted map[string]bool) ([]linkReference, error) {
	var counts [13]int
	var links []linkReference
	var positions []linkBlock
	matches := map[string]int{}
	legacy := map[linkBlock]bool{}
	for id := range wanted {
		if !blockID.MatchString(id) {
			continue
		}
		group, _ := strconv.ParseUint(id[19:20], 16, 8)
		index, _ := strconv.ParseUint(id[27:], 16, 32)
		legacy[linkBlock{int(group), int(index)}] = true
	}
	var candidates []linkBlock
	mark := func(id string) {
		if _, ok := wanted[id]; ok {
			matches[id]++
		}
	}
	block := func(f *linkFrame, group int) {
		key := linkBlock{group, counts[group]}
		counts[group]++
		if f.id != "" {
			return
		}
		f.legacy = key
		if legacy[key] {
			candidates = append(candidates, key)
		}
	}
	stack := []linkFrame{{group: 10, legacy: linkBlock{group: -1}}}
	tokens := html.NewTokenizer(strings.NewReader(p.HTML))
	pending := false
	for {
		typ := tokens.Next()
		if typ == html.ErrorToken && tokens.Err() != io.EOF {
			return nil, tokens.Err()
		}
		var tag atom.Atom
		var more bool
		if typ == html.StartTagToken || typ == html.EndTagToken || typ == html.SelfClosingTagToken {
			// Most tags in editor HTML are bare, lowercase names. Read
			// those without copying the tokenizer buffer on every tag.
			raw := tokens.Raw()
			start := 1
			if typ == html.EndTagToken {
				start++
			}
			if len(raw) > start+1 && raw[len(raw)-1] == '>' {
				tag = atom.Lookup(raw[start : len(raw)-1])
			}
			if tag == 0 {
				var name []byte
				name, more = tokens.TagName()
				tag = atom.Lookup(name)
			}
		}
		if pending {
			group := 0
			if typ == html.EndTagToken && tag == atom.P {
				group = 12
			}
			block(&stack[len(stack)-1], group)
			pending = false
		}
		if typ == html.ErrorToken {
			break
		}
		if typ == html.EndTagToken {
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].tag == tag {
					stack = stack[:i]
					break
				}
			}
			continue
		}
		if typ != html.StartTagToken && typ != html.SelfClosingTagToken {
			continue
		}
		f := stack[len(stack)-1]
		f.tag = tag
		heading := false
		switch tag {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			heading = true
		}
		if tag == atom.P || heading {
			f.id = ""
			f.legacy = linkBlock{group: -1}
		}
		for more {
			key, val, next := tokens.TagAttr()
			more = next
			switch string(key) {
			case "data-kind":
				if len(val) > 0 {
					f.group = -1
				}
			case "data-knovia-block":
				if blockID.Match(val) {
					f.id = string(val)
					mark(f.id)
				}
			case "data-knovia-merged":
				if wanted != nil {
					for _, id := range strings.Fields(string(val)) {
						mark(id)
					}
				}
			case "data-page-ref", "href", "src", "data-local-url", "data-source":
				if len(links) < limit {
					site.visitLink(tag.String(), string(key), string(val), func(ref linkReference) {
						if ref.kind == "" || len(links) == limit {
							return
						}
						if skip > 0 {
							skip--
							return
						}
						ref.block = f.id
						links = append(links, ref)
						positions = append(positions, f.legacy)
					})
				}
			}
		}
		if f.group >= 0 {
			switch tag {
			case atom.Blockquote:
				f.group = 2
			case atom.Details:
				f.group = 4
			case atom.Li:
				f.group = 6
			case atom.Td, atom.Th:
				f.group = 8
			}
			if tag == atom.P || heading {
				group := f.group
				if len(stack) == 1 {
					group = 0
				}
				if heading {
					group++
				}
				if group == 0 {
					pending = true
				} else {
					block(&f, group)
				}
			}
		}
		if typ == html.SelfClosingTagToken {
			pending = false
			continue
		}
		switch tag {
		case atom.Area, atom.Base, atom.Br, atom.Col, atom.Embed, atom.Hr, atom.Img, atom.Input, atom.Link, atom.Meta, atom.Param, atom.Source, atom.Track, atom.Wbr:
			continue
		}
		if len(stack) >= 512 {
			return nil, errors.New("link nesting limit exceeded")
		}
		stack = append(stack, f)
	}
	var seed string
	identity := func(k linkBlock) string {
		if seed == "" {
			seed = legacyBlockSeed(p)[:16]
		}
		return fmt.Sprintf("kb-%s%x%07x%08x", seed, k.group, counts[k.group], k.index)
	}
	for i, k := range positions {
		if links[i].block == "" && k.group >= 0 {
			links[i].block = identity(k)
		}
	}
	for _, k := range candidates {
		mark(identity(k))
	}
	for id := range wanted {
		wanted[id] = matches[id] == 1
	}
	return links, nil
}
