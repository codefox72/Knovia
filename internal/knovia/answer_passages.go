package knovia

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"local/knovia/internal/attachmenttext"
)

// Keep ordinary search exact. For questions also match neighboring Han
// characters, so a complete question need not occur verbatim in a page.
func answerTerms(question string) []string {
	var terms []string
	add := func(term string) {
		switch term {
		case "what", "why", "when", "how", "where", "should", "which", "with", "before", "does", "the", "and", "are", "you", "for", "什么", "什麼", "如何", "哪些", "怎么", "怎麼":
			return
		}
		if len(terms) < 32 && utf8.RuneCountInString(term) > 1 && !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	}
	for _, word := range strings.FieldsFunc(searchKey(question), func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsNumber(c) }) {
		add(word)
		var previous rune
		for _, c := range word {
			if unicode.Is(unicode.Han, c) && unicode.Is(unicode.Han, previous) {
				add(string([]rune{previous, c}))
			}
			previous = c
		}
	}
	return terms
}

func answerScore(terms []string, text string) int {
	text = strings.ToLower(text)
	score := 0
	for _, term := range terms {
		if strings.Contains(text, term) {
			score++
		}
	}
	return score
}

func answerPrefix(text string, limit int) string {
	for pos := range text {
		if limit == 0 {
			return text[:pos]
		}
		limit--
	}
	return text
}

type answerPassages struct {
	chunks  bool
	source  answerSource
	terms   []string
	scores  []int
	matches []answerCitation
}

// A source may offer two complementary steps. Never cross a block, page,
// paragraph or line boundary just to fill a model context window.
func (a *answerPassages) add(text, block string, match *documentSearchMatch) {
	if text == "" {
		return
	}
	if a.chunks {
		for len(text) > 0 {
			part := answerPrefix(text, 320)
			c := answerCitation{answerSource: a.source, Quote: part, Block: block, Match: match}
			if match != nil {
				c.Attachment = &documentSearchAttachment{ID: a.source.file, Name: a.source.name}
			}
			a.matches = append(a.matches, c)
			text = text[len(part):]
		}
		return
	}
	score := answerScore(a.terms, text)
	pos := 0
	for pos < len(a.scores) && a.scores[pos] >= score {
		pos++
	}
	if pos >= 2 {
		return
	}
	const limit = 480
	if utf8.RuneCountInString(text) > limit {
		lower := strings.ToLower(text)
		start := len(lower)
		for _, term := range a.terms {
			if at := strings.Index(lower, term); at >= 0 && at < start {
				start = at
			}
		}
		if start < len(lower) {
			runes := []rune(text)
			text = string(runes[max(0, utf8.RuneCountInString(lower[:start])-80):])
		}
		text = answerPrefix(text, limit)
	}
	citation := answerCitation{answerSource: a.source, Quote: text, Block: block, Match: match}
	if match != nil {
		citation.Attachment = &documentSearchAttachment{ID: a.source.file, Name: a.source.name}
	}
	if len(a.scores) == 2 {
		a.scores, a.matches = a.scores[:1], a.matches[:1]
	}
	a.scores = slices.Insert(a.scores, pos, score)
	a.matches = slices.Insert(a.matches, pos, citation)
}

func (a *answerPassages) results() []answerCitation {
	// Keep a title or alias match useful if no paragraph contains the term.
	if len(a.scores) == 2 && a.scores[0] > 0 && a.scores[1] == 0 {
		return a.matches[:1]
	}
	return a.matches
}

func answerPagePassages(src answerSource, terms []string, source string) []answerCitation {
	return collectPagePassages(src, terms, source, false)
}

func collectPagePassages(src answerSource, terms []string, source string, chunks bool) []answerCitation {
	a := answerPassages{source: src, terms: terms, chunks: chunks}
	var tables answerTables
	p := Page{ID: src.ID, Epoch: src.blockEpoch, HTML: source}
	_, err := visitPageBlocks(p, func(root *html.Node) {
		for n := range root.Descendants() {
			if n.Type == html.ElementNode && n.Data == "table" {
				tables.nodes = append(tables.nodes, n)
				continue
			}
			if n.Type != html.ElementNode || n.Data != "p" && !(len(n.Data) == 2 && n.Data[0] == 'h' && n.Data[1] >= '1' && n.Data[1] <= '6') {
				continue
			}
			block := shareAttr(n, "data-knovia-block")
			if !blockID.MatchString(block) {
				continue
			}
			var text strings.Builder
			for child := range n.Descendants() {
				if child.Type == html.TextNode {
					text.WriteString(child.Data)
				} else if child.Data == "br" {
					text.WriteByte(' ')
				}
			}
			if n.Data != "p" && searchKey(text.String()) == searchKey(src.Title) {
				continue
			}
			value := normalizedSearchText(text.String())
			if value != "" {
				tables.record(n, block, value)
				a.add(value, block, nil)
			}
		}
	})
	if err != nil {
		return nil
	}
	passages := a.results()
	tables.expand(passages)
	return passages
}

func answerFilePassages(src answerSource, terms []string, body, raw string) []answerCitation {
	return collectFilePassages(src, terms, body, raw, false)
}

func collectFilePassages(src answerSource, terms []string, body, raw string, chunks bool) []answerCitation {
	var marks []attachmenttext.Mark
	if json.Unmarshal([]byte(raw), &marks) != nil {
		return nil
	}
	a := answerPassages{source: src, terms: terms, chunks: chunks}
	runes := []rune(body)
	for i, m := range marks {
		end := len(runes)
		if i+1 < len(marks) {
			end = marks[i+1].Offset
		}
		if m.Offset < 0 || m.Offset >= end || end > len(runes) || m.Line <= 0 && m.Page <= 0 && m.Paragraph <= 0 {
			return nil
		}
		a.add(normalizedSearchText(string(runes[m.Offset:end])), "", &documentSearchMatch{Source: "attachmentContent", Line: m.Line, Page: m.Page, Paragraph: m.Paragraph, Heading: m.Heading})
	}
	return a.results()
}
