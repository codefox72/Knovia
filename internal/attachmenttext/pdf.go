package attachmenttext

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/ledongthuc/pdf"
)

func (d *document) pdf(data []byte) {
	// Never try credentials. Also reject documents with an empty user password.
	if bytes.Contains(data, []byte("/Encrypt")) {
		panic(rejection("encrypted"))
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if errors.Is(err, pdf.ErrInvalidPassword) || err == nil && !r.Trailer().Key("Encrypt").IsNull() {
		panic(rejection("encrypted"))
	}
	if err != nil || r.NumPage() < 1 {
		panic(rejection("invalid"))
	}
	count := r.NumPage()
	if count > 4096 {
		panic(rejection("limit"))
	}
	remaining := int64(maxUnpacked)
	for i := 1; i <= count; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			panic(rejection("invalid"))
		}
		content := p.V.Key("Contents")
		if content.IsNull() {
			continue
		}
		checkStreams(content, &remaining)
		fonts := map[string]func(string) string{}
		var decode func(string) string
		var text strings.Builder
		actual := 0
		write := func(s string) {
			if text.Len()+len(s) > 4*maxChars {
				panic(rejection("limit"))
			}
			text.WriteString(s)
		}
		show := func(v pdf.Value) {
			if actual == 0 && decode != nil {
				write(decode(v.RawString()))
			}
		}
		pdf.Interpret(content, func(stack *pdf.Stack, op string) {
			switch op {
			case "Tf":
				stack.Pop()
				name := stack.Pop().Name()
				decode = fonts[name]
				if decode == nil {
					font := p.Font(name)
					mapping := font.V.Key("ToUnicode")
					if mapping.Kind() == pdf.Stream && font.V.Key("Encoding").Kind() == pdf.Dict {
						decode = simpleMap(mapping, &remaining)
					} else {
						if mapping.Kind() == pdf.Stream {
							checkStreams(mapping, &remaining)
						}
						decode = font.Encoder().Decode
					}
					fonts[name] = decode
				}
			case "BDC", "BMC":
				if actual > 0 {
					actual++
				} else if op == "BDC" {
					if replacement := stack.Pop().Key("ActualText"); replacement.Kind() == pdf.String {
						write(replacement.Text())
						actual = 1
					}
				}
			case "EMC":
				if actual > 0 {
					actual--
				}
			case "BT", "T*":
				write(" ")
			case "Td", "TD":
				if stack.Pop().Float64() != 0 {
					write(" ")
				}
			case "'", "\"":
				write(" ")
				show(stack.Pop())
			case "Tj":
				show(stack.Pop())
			case "TJ":
				a := stack.Pop()
				for j := 0; j < a.Len(); j++ {
					x := a.Index(j)
					if x.Kind() == pdf.String {
						show(x)
					} else if x.Float64() < -200 {
						write(" ")
					}
				}
			}
			for stack.Len() > 0 {
				stack.Pop()
			}
		})
		d.add(Mark{Page: i}, text.String())
	}
}

// Bound the decoded page and font streams before Interpret walks them.
func checkStreams(v pdf.Value, remaining *int64) {
	if v.Kind() == pdf.Array {
		if v.Len() > 4096 {
			panic(rejection("limit"))
		}
		for i := 0; i < v.Len(); i++ {
			part := v.Index(i)
			if part.Kind() != pdf.Stream {
				panic(rejection("invalid"))
			}
			checkStreams(part, remaining)
		}
		return
	}
	if v.Kind() != pdf.Stream {
		panic(rejection("invalid"))
	}
	reader := v.Reader()
	defer reader.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(reader, *remaining+1))
	if err != nil {
		panic(rejection("invalid"))
	}
	*remaining -= n
	if *remaining < 0 {
		panic(rejection("limit"))
	}
}

// Skia emits single-byte Type 3 fonts with Encoding dictionaries. Their
// glyph names are not Unicode. The library prefers Differences in this case,
// so read the explicit bfchar/bfrange mappings instead.
var (
	cmapBlocks = regexp.MustCompile(`(?s)beginbf(char|range)\b(.*?)endbf(?:char|range)\b`)
	cmapCodes  = regexp.MustCompile(`<([0-9a-fA-F]+)>|\[|\]`)
)

func simpleMap(v pdf.Value, remaining *int64) func(string) string {
	r := v.Reader()
	defer r.Close()
	size := min(*remaining, 1<<20)
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		panic(rejection("invalid"))
	}
	if int64(len(data)) > size {
		panic(rejection("limit"))
	}
	*remaining -= int64(len(data))
	var table [256]string
	for _, block := range cmapBlocks.FindAllSubmatch(data, -1) {
		codes := cmapCodes.FindAllSubmatch(block[2], -1)
		next := func() []byte {
			if len(codes) == 0 {
				panic(rejection("invalid"))
			}
			code := codes[0][1]
			codes = codes[1:]
			return code
		}
		key := func() int {
			b, err := strconv.ParseUint(string(next()), 16, 8)
			if err != nil {
				panic(rejection("invalid"))
			}
			return int(b)
		}
		for len(codes) > 0 {
			lo := key()
			hi := lo
			if string(block[1]) == "range" {
				hi = key()
			}
			array := len(codes) > 0 && string(codes[0][0]) == "["
			if array {
				next()
			}
			var units []uint16
			for n := lo; n <= hi; n++ {
				if array || n == lo {
					b, err := hex.DecodeString(string(next()))
					if err != nil || len(b) == 0 || len(b) > 64 || len(b)%2 != 0 {
						panic(rejection("invalid"))
					}
					units = make([]uint16, len(b)/2)
					for j := range units {
						units[j] = uint16(b[j*2])<<8 | uint16(b[j*2+1])
					}
				} else {
					units[len(units)-1]++
				}
				table[n] = string(utf16.Decode(units))
			}
			if array {
				next()
			}
		}
	}
	return func(raw string) string {
		var out strings.Builder
		for i := 0; i < len(raw); i++ {
			if out.Len() > 4*maxChars {
				panic(rejection("limit"))
			}
			out.WriteString(table[raw[i]])
		}
		return out.String()
	}
}
