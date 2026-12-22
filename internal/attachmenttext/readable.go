package attachmenttext

import (
	"bytes"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// DetectText examines a bounded prefix for preview, or the entire input in
// the extraction worker. A prefix may end partway through a character.
func DetectText(data []byte, partial bool) (text, charset, reason string) {
	if binaryFormat(data) {
		return "", "", "unsupported"
	}
	var decoder *encoding.Decoder
	switch {
	case bytes.HasPrefix(data, []byte("\xef\xbb\xbf")):
		data = data[3:]
		charset = "utf-8"
	case bytes.HasPrefix(data, []byte("\xff\xfe")) || bytes.HasPrefix(data, []byte("\xfe\xff")):
		if data[0] == 0xff {
			charset = "utf-16le"
		} else {
			charset = "utf-16be"
		}
		data = data[2:]
	case bytes.IndexByte(data, 0) >= 0:
		// Without a BOM only infer UTF-16 from repeated, aligned ASCII pairs.
		sample := data[:min(512, len(data))]
		var even, odd int
		for i, b := range sample {
			if b == 0 {
				if i%2 == 0 {
					even++
				} else {
					odd++
				}
			}
		}
		switch {
		case even >= 4 && even >= len(sample)/5 && odd == 0:
			charset = "utf-16be"
		case odd >= 4 && odd >= len(sample)/5 && even == 0:
			charset = "utf-16le"
		default:
			return "", "", "encoding"
		}
	}
	if charset == "utf-16le" {
		decoder = xunicode.UTF16(xunicode.LittleEndian, xunicode.IgnoreBOM).NewDecoder()
	} else if charset == "utf-16be" {
		decoder = xunicode.UTF16(xunicode.BigEndian, xunicode.IgnoreBOM).NewDecoder()
	} else {
		valid := data
		if partial {
			start := len(valid) - 1
			for start > 0 && !utf8.RuneStart(valid[start]) && len(valid)-start < utf8.UTFMax {
				start--
			}
			if start >= 0 && !utf8.FullRune(valid[start:]) {
				valid = valid[:start]
			}
		}
		if utf8.Valid(valid) {
			charset = "utf-8"
			text = string(valid)
		} else if charset == "utf-8" {
			return "", "", "encoding"
		} else {
			charset = "gb18030"
			decoder = simplifiedchinese.GB18030.NewDecoder()
		}
	}
	if decoder != nil {
		// Both legacy decoders replace malformed input. Never index the
		// replacement output, including dangling surrogates and truncated bytes.
		out := make([]byte, len(data)*3+4)
		n, _, err := decoder.Transform(out, data, !partial)
		if err != nil && !(partial && err == transform.ErrShortSrc) || bytes.Contains(out[:n], []byte("\ufffd")) {
			return "", "", "encoding"
		}
		text = string(out[:n])
	}
	total, other := 0, 0
	for _, r := range text {
		total++
		if unicode.IsSpace(r) || unicode.IsPrint(r) {
			continue
		}
		if unicode.IsControl(r) {
			return "", "", "encoding"
		}
		other++
	}
	if other*20 > total {
		return "", "", "encoding"
	}
	return text, charset, ""
}

func binaryFormat(data []byte) bool {
	kind := http.DetectContentType(data)
	if !strings.HasPrefix(kind, "text/") && kind != "application/octet-stream" {
		return true
	}
	for _, sig := range []string{"\x7fELF", "7z\xbc\xaf\x27\x1c", "SQLite format 3\x00", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1", "PK\x05\x06", "PK\x07\x08", "\x00\x00\xfe\xff", "\xff\xfe\x00\x00"} {
		if bytes.HasPrefix(data, []byte(sig)) {
			return true
		}
	}
	return false
}
