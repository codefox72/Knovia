package attachmenttext

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Keep locations in rune offsets into the same whitespace-normalized text
// used by search, even when lowercasing changes the length in bytes.
type document struct {
	text                strings.Builder
	marks               []Mark
	chars, headingBytes int
}

type rejection string

func (d *document) add(mark Mark, raw string) {
	text := strings.Join(strings.Fields(raw), " ")
	if text == "" {
		return
	}
	if d.chars > 0 {
		d.text.WriteByte(' ')
		d.chars++
	}
	mark.Offset = d.chars
	d.chars += utf8.RuneCountInString(text)
	d.headingBytes += len(mark.Heading)
	if d.chars > maxChars || d.headingBytes > 1<<20 || len(d.marks) >= maxMarks {
		panic(rejection("limit"))
	}
	d.marks = append(d.marks, mark)
	d.text.WriteString(text)
}

func parse(data []byte, ext string) (res Result) {
	// Never return partial text or diagnostic strings from malformed input.
	defer func() {
		if cause := recover(); cause != nil {
			res = Result{Reason: "invalid"}
			if reason, ok := cause.(rejection); ok {
				res.Reason = string(reason)
			}
		}
	}()
	if len(data) > MaxInput {
		return Result{Reason: "limit"}
	}
	var d document
	switch ext {
	case ".txt", ".md", ".markdown":
		if !utf8.Valid(data) || bytes.ContainsFunc(data, func(r rune) bool { return unicode.IsControl(r) && !unicode.IsSpace(r) }) {
			return Result{Reason: "encoding"}
		}
		raw := strings.TrimPrefix(string(data), "\ufeff")
		raw = strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
		n := 0
		for line := range strings.SplitSeq(raw, "\n") {
			n++
			d.add(Mark{Line: n}, line)
		}
	case ".docx":
		d.word(data)
	case ".pdf":
		d.pdf(data)
	default:
		return Result{Reason: "unsupported"}
	}
	if d.chars == 0 {
		return Result{Reason: "empty"}
	}
	return Result{Text: d.text.String(), Marks: d.marks}
}

func (d *document) word(data []byte) {
	if bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")) {
		panic(rejection("encrypted"))
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		panic(rejection("invalid"))
	}
	if len(archive.File) > 4096 {
		panic(rejection("limit"))
	}
	var doc *zip.File
	remaining := uint64(maxUnpacked)
	types := false
	for _, entry := range archive.File {
		if entry.Flags&1 != 0 {
			panic(rejection("encrypted"))
		}
		if entry.UncompressedSize64 > remaining {
			panic(rejection("limit"))
		}
		remaining -= entry.UncompressedSize64
		switch entry.Name {
		case "[Content_Types].xml":
			types = true
		case "word/document.xml":
			if doc != nil {
				panic(rejection("invalid"))
			}
			doc = entry
		}
	}
	if !types || doc == nil {
		panic(rejection("invalid"))
	}
	r, err := doc.Open()
	if err != nil {
		panic(rejection("invalid"))
	}
	defer r.Close()
	in := xml.NewDecoder(io.LimitReader(r, maxUnpacked+1))
	var text strings.Builder
	var headings [9]string
	var n, level int
	var document, body, paragraph, run bool
	for {
		token, err := in.Token()
		if err == io.EOF {
			break
		}
		if err != nil || in.InputOffset() > int64(doc.UncompressedSize64) {
			panic(rejection("invalid"))
		}
		switch node := token.(type) {
		case xml.StartElement:
			if !wordNamespace(node.Name.Space) {
				continue
			}
			switch node.Name.Local {
			case "document":
				document = true
			case "body":
				body = document
			case "p":
				if body {
					n++
					paragraph = true
					level = 0
					text.Reset()
				}
			case "pStyle":
				for _, a := range node.Attr {
					if a.Name.Local != "val" {
						continue
					}
					style := strings.ToLower(strings.ReplaceAll(a.Value, " ", ""))
					if strings.HasPrefix(style, "heading") {
						level, _ = strconv.Atoi(strings.TrimPrefix(style, "heading"))
					}
				}
			case "t":
				run = paragraph
			case "tab", "br", "cr":
				if paragraph {
					text.WriteByte(' ')
				}
			}
		case xml.CharData:
			if run {
				text.Write(node)
				if text.Len() > 4*maxChars {
					panic(rejection("limit"))
				}
			}
		case xml.EndElement:
			if !wordNamespace(node.Name.Space) {
				continue
			}
			switch node.Name.Local {
			case "t":
				run = false
			case "p":
				if !paragraph {
					continue
				}
				paragraph = false
				if level >= 1 && level <= len(headings) {
					clear(headings[level-1:])
					h := []rune(strings.Join(strings.Fields(text.String()), " "))
					headings[level-1] = string(h[:min(120, len(h))])
				}
				var path []string
				for _, title := range headings {
					if title != "" {
						path = append(path, title)
					}
				}
				d.add(Mark{Paragraph: n, Heading: strings.Join(path, " / ")}, text.String())
			case "body":
				body = false
			}
		}
	}
	if !document || body || paragraph {
		panic(rejection("invalid"))
	}
}

func wordNamespace(space string) bool {
	return space == "http://schemas.openxmlformats.org/wordprocessingml/2006/main" || space == "http://purl.oclc.org/ooxml/wordprocessingml/main"
}
