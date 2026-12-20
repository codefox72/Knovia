package knovia

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

const blockPattern = `kb-[0-9a-f]{32}`

var blockID = regexp.MustCompile("^" + blockPattern + "$")
var mergedIDs = regexp.MustCompile("^" + blockPattern + "( " + blockPattern + "){0,7}$")

// A title-only change advances the revision and creates new version files.
// Only a change in the body or a replacement epoch invalidates legacy links.
func legacyBlockSeed(p Page) string {
	if p.blockEpoch.Valid {
		p.Epoch = p.blockEpoch.Int64
	}
	return digest(fmt.Sprintf("legacy/%d/%d/%s", p.ID, p.Epoch, p.HTML))[:24]
}

func copiedBlockID(page int64, id string) string {
	return "kb-" + digest(fmt.Sprintf("copy/%d/%s", page, id))[:32]
}

// Mirror web/block-ids.js on the copy path, before rewriting URLs. Legacy
// links from other copied pages already point at the remapped identities.
func materializeCopyBlocks(p Page) (string, error) {
	return visitPageBlocks(p, nil)
}

// A read-only visitor sees exactly the same legacy identities as a copy.
// Only the copy path needs to serialize the annotated tree.
func visitPageBlocks(p Page, visit func(*html.Node)) (string, error) {
	return rewritePageTree(p.HTML, func(root *html.Node) (bool, error) {
		var groups [13][]*html.Node
		for n := range root.Descendants() {
			if n.Type != html.ElementNode || (n.Data != "p" && !(len(n.Data) == 2 && n.Data[0] == 'h' && n.Data[1] >= '1' && n.Data[1] <= '6')) {
				continue
			}
			group := 0
			if n.Parent != root {
				group = 10
				for parent := n.Parent; parent != nil && parent != root; parent = parent.Parent {
					if shareAttr(parent, "data-kind") != "" {
						group = -1
						break
					}
					if group != 10 {
						continue
					}
					switch parent.Data {
					case "blockquote":
						group = 2
					case "details":
						group = 4
					case "li":
						group = 6
					case "td", "th":
						group = 8
					}
				}
			}
			if group < 0 {
				continue
			}
			if n.Data != "p" {
				group++
			} else if group == 0 && n.FirstChild == nil {
				group = 12
			}
			groups[group] = append(groups[group], n)
		}
		seed := legacyBlockSeed(p)[:16]
		changed := false
		for group, nodes := range groups {
			for index, n := range nodes {
				if shareAttr(n, "data-knovia-block") != "" {
					continue
				}
				id := fmt.Sprintf("kb-%s%x%07x%08x", seed, group, len(nodes), index)
				n.Attr = append(n.Attr, html.Attribute{Key: "data-knovia-block", Val: id})
				changed = true
			}
		}
		if visit != nil {
			visit(root)
			return false, nil
		}
		return changed, nil
	})
}

// Only rewrite collisions and copies. Keep the byte representation of
// ordinary saves intact so a repeated save is still a no-op.
func normalizeBlockIDs(source string, copyTo int64) (string, error) {
	if !strings.Contains(source, "data-knovia-") {
		return source, nil
	}
	return rewritePageTree(source, func(root *html.Node) (bool, error) {
		changed := false
		seen := map[string]bool{}
		remap := func(id string) string {
			if copyTo != 0 {
				return copiedBlockID(copyTo, id)
			}
			return id
		}
		// Reserve primary IDs before considering any aliases.
		for n := range root.Descendants() {
			primary := false
			attrs := n.Attr[:0]
			for _, a := range n.Attr {
				if a.Key == "data-knovia-block" {
					if primary {
						changed = true
						continue
					}
					primary = true
					id := a.Val
					for i := len(seen); seen[id]; i++ {
						id = "kb-" + digest(fmt.Sprintf("repair/%d/%s", i, id))[:32]
					}
					seen[id] = true
					value := remap(id)
					changed = changed || a.Val != value
					a.Val = value
				}
				attrs = append(attrs, a)
			}
			n.Attr = attrs
		}
		if !strings.Contains(source, "data-knovia-merged") {
			return changed, nil
		}
		for n := range root.Descendants() {
			merged := false
			attrs := n.Attr[:0]
			for _, a := range n.Attr {
				if a.Key == "data-knovia-merged" {
					if merged || shareAttr(n, "data-knovia-block") == "" {
						changed = true
						continue
					}
					merged = true
					var aliases []string
					for _, alias := range strings.Fields(a.Val) {
						if !seen[alias] {
							seen[alias] = true
							aliases = append(aliases, remap(alias))
						}
					}
					value := strings.Join(aliases, " ")
					changed = changed || a.Val != value
					if value == "" {
						continue
					}
					a.Val = value
				}
				attrs = append(attrs, a)
			}
			n.Attr = attrs
		}
		return changed, nil
	})
}
