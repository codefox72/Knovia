package knovia

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// Check access before inflating an upload. Release this reader before touching
// the body. The normal save path still revalidates access and revision.
func (s *Server) allowCompressedPageSave(r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return err
	}
	return requireDirectPageEdit(tx, p.ID)
}

func (s *Server) readPageSave(w http.ResponseWriter, r *http.Request, u User, in *saveInput) error {
	encoding := strings.Join(r.Header.Values("Content-Encoding"), ",")
	if encoding == "" || strings.EqualFold(encoding, "identity") {
		return read(w, r, in)
	}
	invalid := problem{400, "请求格式无效"}
	if !strings.EqualFold(encoding, "gzip") || r.Header.Get("X-Knovia-Workspace") == "" {
		return invalid
	}
	if err := s.allowCompressedPageSave(r, u); err != nil {
		return err
	}
	// Limit both representations. readJSON reads through EOF, including
	// the gzip checksum. Require exactly one member and no trailing bytes.
	wire := bufio.NewReader(maxRequestBody(w, r.Body, maxJSONBytes))
	// compress/gzip tolerates the three reserved flag bits.
	header, err := wire.Peek(4)
	if err != nil || header[3]&0xe0 != 0 {
		return invalid
	}
	z, err := gzip.NewReader(wire)
	if err != nil {
		return invalid
	}
	defer z.Close()
	z.Multistream(false)
	// Only full collaborative saves use this encoding. Do not let missing
	// fields trigger a legacy HTML replacement. Body may be explicitly empty.
	decoded := struct {
		*saveInput
		Body *string
	}{saveInput: in}
	if err = readJSON(w, z, &decoded); err != nil {
		return err
	}
	if _, err = wire.ReadByte(); err != io.EOF || in.Source || in.HTML == "" || in.State == "" || decoded.Body == nil {
		return invalid
	}
	in.Body = *decoded.Body
	return nil
}

// Keep the version and token in one field. Missing, malformed or duplicate
// V3 headers must yield a full document, never an unbound acknowledgment.
var pageSaveToken = regexp.MustCompile(`^3\.[0-9a-f]{32}$`)

func writeSavedPage(w http.ResponseWriter, r *http.Request, p Page, submitted saveInput) {
	version := strings.Join(r.Header.Values("X-Knovia-Page-Ack"), ",")
	var token string
	if pageSaveToken.MatchString(version) {
		token = version
	}
	exact := p.HTML == submitted.HTML
	if ((version == "1" && exact) || version == "2" || token != "") &&
		strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") &&
		p.HTML != "" && p.Body != "" && p.State != "" &&
		p.Body == submitted.Body && p.State == submitted.State {
		// V2 and V3 retain the canonical HTML when sanitization changed it.
		p.Body, p.State = "", ""
		if exact {
			p.HTML = ""
		}
		write(w, 200, struct {
			Page
			SaveAck               string `json:"saveAck,omitempty"`
			SubmittedContent      bool   `json:"submittedContent,omitempty"`
			SubmittedBodyAndState bool   `json:"submittedBodyAndState,omitempty"`
		}{p, token, exact, !exact})
		return
	}
	write(w, 200, p)
}
