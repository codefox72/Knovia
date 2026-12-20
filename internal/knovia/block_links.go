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

// Readers of a legacy revision derive the same temporary IDs without writing
// a new document. A replacement or restore cannot reuse its ordinal positions.
func legacyBlockSeed(p Page) string {
	return digest(fmt.Sprintf("legacy/%d/%d/%d", p.ID, p.Epoch, p.Revision))[:24]
}

func copiedBlockID(page int64, id string) string {
	return "kb-" + digest(fmt.Sprintf("copy/%d/%s", page, id))[:32]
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
