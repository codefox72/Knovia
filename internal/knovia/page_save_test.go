package knovia

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gzipSave(t *testing.T, text string, level int) []byte {
	t.Helper()
	var buf bytes.Buffer
	z, err := gzip.NewWriterLevel(&buf, level)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pageSaveHeaders() http.Header {
	return http.Header{
		"X-Knovia-Workspace": {"knovia.1."},
		"Content-Encoding":   {"gzip"},
		"X-Knovia-Page-Ack":  {"1"},
		"Accept-Encoding":    {"gzip"},
	}
}

func (f *fixture) putPageSave(path string, in saveInput, headers http.Header, status int) map[string]any {
	f.t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		f.t.Fatal(err)
	}
	if headers.Get("Content-Encoding") == "gzip" {
		data = gzipSave(f.t, string(data), gzip.BestSpeed)
	}
	var result map[string]any
	f.request(f.admin, "PUT", path, status, payload{data, "application/json"}, &result, headers)
	return result
}

func TestPageSaveNegotiation(t *testing.T) {
	f := setupFixture(t)
	var guest, signedIn map[string]any
	f.request(f.member, "GET", "/api/session", 200, nil, &guest)
	f.request(f.admin, "GET", "/api/session", 200, nil, &signedIn)
	if guest["pageSaveGzip"] != nil || signedIn["pageSaveGzip"] != true {
		t.Error("only the authenticated session should advertise compressed page saves")
	}

	p := f.page(1, 0, "原稿")
	body := strings.Repeat("一段文字", 4000)
	in := saveInput{Title: "新稿", HTML: "<p>" + body + "</p>", Body: body, State: "AQ=="}
	put := func(headers http.Header, code int) map[string]any {
		t.Helper()
		return f.putPageSave(p.api(), in, headers, code)
	}
	checkFull := func(result map[string]any, html string) {
		t.Helper()
		if result["html"] != html || result["body"] != body || result["state"] != "AQ==" ||
			result["submittedContent"] != nil || result["submittedBodyAndState"] != nil || result["saveAck"] != nil {
			t.Fatal("expected complete authoritative document")
		}
	}
	checkAck := func(result map[string]any, token any) {
		t.Helper()
		if result["saveAck"] != token || result["submittedContent"] != true || result["submittedBodyAndState"] != nil ||
			result["revision"] != 1.0 || result["title"] != "新稿" ||
			result["writable"] != true || result["blockSeed"] == nil {
			t.Fatal("missing save confirmation or metadata")
		}
		for _, field := range []string{"html", "body", "state"} {
			if _, ok := result[field]; ok {
				t.Fatal("unexpected echo of", field)
			}
		}
	}
	headers := pageSaveHeaders()
	checkAck(put(headers, 200), nil)
	var stored Page
	f.request(f.admin, "GET", p.api(), 200, nil, &stored)
	if stored.HTML != in.HTML || stored.Body != body || stored.State != in.State || stored.Revision != 1 {
		t.Fatal("compact response lost stored content")
	}
	in.HTML = "<p>stale</p>"
	checkFull(put(headers, 409), stored.HTML)
	in.HTML, in.Revision = stored.HTML, 1
	checkAck(put(headers, 200), nil) // unchanged save
	v2 := headers.Clone()
	v2.Set("X-Knovia-Page-Ack", "2")
	checkAck(put(v2, 200), nil)
	const token = "3.0123456789abcdef0123456789abcdef"
	v3 := headers.Clone()
	v3.Set("X-Knovia-Page-Ack", token)
	checkAck(put(v3, 200), token)
	for _, invalid := range []string{"3", "3.", token[:33], token + "f", token[:33] + "x", "4" + token[1:]} {
		h := v3.Clone()
		h.Set("X-Knovia-Page-Ack", invalid)
		checkFull(put(h, 200), stored.HTML)
	}
	v3.Add("X-Knovia-Page-Ack", token)
	checkFull(put(v3, 200), stored.HTML)
	uncompressed := v2.Clone()
	uncompressed.Del("Content-Encoding")
	checkFull(put(uncompressed, 200), stored.HTML)
	ambiguous := v2.Clone()
	ambiguous.Add("X-Knovia-Page-Ack", "1")
	checkFull(put(ambiguous, 200), stored.HTML)
	noAck := headers.Clone()
	noAck.Del("X-Knovia-Page-Ack")
	checkFull(put(noAck, 200), stored.HTML)
	checkFull(put(nil, 200), stored.HTML)
	in.HTML = "<script>alert(1)</script>" + stored.HTML
	checkFull(put(headers, 200), stored.HTML)
	in.HTML = "<p>changed</p><script>alert(2)</script>"
	checkFull(put(headers, 200), "<p>changed</p>")
}

func TestPageSavePartialAcknowledgment(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原稿")
	const body = `It's "中文"`
	const clean = "<p>It&#39;s &#34;中文&#34;</p>"
	in := saveInput{Title: p.Title, HTML: "<p>" + body + "</p>", Body: body, State: "AQ=="}
	headers := pageSaveHeaders()
	headers.Set("X-Knovia-Page-Ack", "2")
	checkPartial := func(result map[string]any) {
		t.Helper()
		if result["submittedBodyAndState"] != true || result["html"] != clean || result["revision"] != 1.0 ||
			result["writable"] != true || result["title"] != p.Title || result["blockSeed"] == nil {
			t.Fatalf("expected canonical HTML and save metadata: %#v", result)
		}
		for _, field := range []string{"body", "state", "submittedContent"} {
			if _, ok := result[field]; ok {
				t.Fatal("unexpected response field", field)
			}
		}
	}
	checkPartial(f.putPageSave(p.api(), in, headers, 200))
	var stored Page
	f.request(f.admin, "GET", p.api(), 200, nil, &stored)
	if stored.HTML != clean || stored.Body != in.Body || stored.State != in.State {
		t.Fatal("stored page must retain the full canonical content")
	}
	stale := f.putPageSave(p.api(), in, headers, 409)
	if stale["html"] != clean || stale["body"] != body || stale["state"] != in.State || stale["submittedBodyAndState"] != nil {
		t.Fatal("conflict needs the full current page")
	}
	in.Revision = 1
	in.HTML = "<script>alert(1)</script>" + in.HTML
	checkPartial(f.putPageSave(p.api(), in, headers, 200)) // sanitizer removed a script, no new revision
	const token = "3.abcdef0123456789abcdef0123456789"
	headers.Set("X-Knovia-Page-Ack", token)
	ack := f.putPageSave(p.api(), in, headers, 200)
	checkPartial(ack)
	if ack["saveAck"] != token {
		t.Fatal("missing request token for canonical HTML")
	}
	for _, version := range []string{"1", "", "3"} {
		h := headers.Clone()
		h.Set("X-Knovia-Page-Ack", version)
		full := f.putPageSave(p.api(), in, h, 200)
		if full["html"] != clean || full["body"] != body || full["state"] != in.State ||
			full["submittedContent"] != nil || full["submittedBodyAndState"] != nil {
			t.Fatalf("unexpected compact reply to version %q", version)
		}
	}
}

func TestPageSavePartialAcknowledgmentRequiresExactTextAndState(t *testing.T) {
	submitted := saveInput{HTML: "<p>text</p>", Body: "text", State: "AQ=="}
	for _, saved := range []Page{
		{HTML: "<p>clean</p>", Body: "changed", State: "AQ=="},
		{HTML: "<p>clean</p>", Body: "text", State: "Ag=="},
		{Body: "text", State: "AQ=="},
	} {
		r := httptest.NewRequest("PUT", "/", nil)
		r.Header = pageSaveHeaders()
		r.Header.Set("X-Knovia-Page-Ack", "2")
		w := httptest.NewRecorder()
		writeSavedPage(w, r, saved, submitted)
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result["body"] != saved.Body || result["state"] != saved.State ||
			result["submittedContent"] != nil || result["submittedBodyAndState"] != nil {
			t.Fatalf("expected a full response: %#v", result)
		}
	}
}

func TestPageSaveRejectsInvalidCompression(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原稿")
	const input = `{"title":"changed","html":"<p>new</p>","body":"new","state":"AQ=="}`
	gzipJSON := func(data string) []byte { return gzipSave(t, data, gzip.BestSpeed) }
	valid := gzipJSON(input)
	for _, bit := range []byte{0x20, 0x40, 0x80} {
		reserved := bytes.Clone(valid)
		reserved[3] |= bit
		t.Logf("reserved gzip flag %#x", bit)
		f.request(f.admin, "PUT", p.api(), 400, payload{reserved, "application/json"}, nil, pageSaveHeaders())
	}
	badCRC := bytes.Clone(valid)
	badCRC[len(badCRC)-8] ^= 1
	for name, data := range map[string][]byte{
		"plain with gzip header": []byte(input),
		"short header":           valid[:3],
		"truncated":              valid[:len(valid)-1],
		"checksum":               badCRC,
		"trailing byte":          append(bytes.Clone(valid), 0),
		"extra member":           append(bytes.Clone(valid), gzipJSON("")...),
		"second json":            gzipJSON(input + " {}"),
		"bad state":              gzipJSON(`{"html":"<p>x</p>","body":"x","state":"!"}`),
		"source replacement":     gzipJSON(`{"source":true,"title":"source","html":"<p>x</p>","body":"x","state":"AQ=="}`),
	} {
		t.Log(name)
		f.request(f.admin, "PUT", p.api(), 400, payload{data, "application/json"}, nil, pageSaveHeaders())
	}
	expanded := gzipJSON(input + strings.Repeat(" ", 24<<20))
	f.request(f.admin, "PUT", p.api(), 400, payload{expanded, "application/json"}, nil, pageSaveHeaders())
	compressed := gzipSave(t, input+strings.Repeat(" ", (24<<20)-len(input)), gzip.NoCompression)
	if len(compressed) <= 24<<20 {
		t.Fatal("test needs a wire payload over the limit")
	}
	f.request(f.admin, "PUT", p.api(), 400, payload{compressed, "application/json"}, nil, pageSaveHeaders())
	var after Page
	f.request(f.admin, "GET", p.api(), 200, nil, &after)
	if after.Revision != p.Revision || after.Title != p.Title {
		t.Fatal("invalid request changed the page")
	}
}

func TestPageSaveRequiresBoundEditor(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原稿")
	data := payload{gzipSave(t, `{"title":"新稿","html":"<p>x</p>","body":"x","state":"AQ=="}`, gzip.BestSpeed), "application/json"}
	f.request(f.member, "PUT", p.api(), 401, data, nil, pageSaveHeaders())
	h := pageSaveHeaders()
	h.Del("X-Knovia-Workspace")
	f.request(f.admin, "PUT", p.api(), 400, data, nil, h)
	h.Set("X-Knovia-Page-Ack", "2")
	h.Set("X-Knovia-Workspace", "knovia.2.")
	f.request(f.admin, "PUT", p.api(), 404, data, nil, h)
	f.addTestMember("viewer@example.test", "只读", "member secret")
	f.allowDefaultPages(2, "view")
	f.request(f.member, "POST", "/api/login", 200, credentials{Email: "viewer@example.test", Password: "member secret"}, nil)
	// A reader should be rejected before even a malformed gzip header is parsed.
	f.request(f.member, "PUT", p.api(), 404, payload{[]byte("invalid"), "application/json"}, nil, h)
	f.request(f.admin, "POST", "/api/pages", 400, data, nil, pageSaveHeaders())
	h = pageSaveHeaders()
	h.Add("Content-Encoding", "gzip")
	f.request(f.admin, "PUT", p.api(), 400, data, nil, h)
	f.request(f.admin, "PUT", p.api()+"/review", 200, map[string]any{"enabled": true, "expectedSettingsRevision": 0, "reviewers": []int{1}}, nil)
	f.request(f.admin, "PUT", p.api(), 409, payload{[]byte("invalid"), "application/json"}, nil, pageSaveHeaders())
}

func TestPageSaveNeedsCompleteContent(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "原稿")
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>文字</p>", Body: "文字", State: "AQ=="}, &p)
	put := func(text string, status int) {
		t.Helper()
		data := gzipSave(t, text, gzip.BestSpeed)
		f.request(f.admin, "PUT", p.api(), status, payload{data, "application/json"}, nil, pageSaveHeaders())
	}
	put(`{"revision":1,"title":"empty"}`, 400)
	put(`{"revision":1,"title":"omitted","html":"<p>x</p>","state":"Ag=="}`, 400)
	put(`{"revision":1,"title":"null","html":"<p>x</p>","body":null,"state":"Ag=="}`, 400)
	put(`{"revision":1,"title":"omitted","body":"x","state":"Ag=="}`, 400)
	put(`{"revision":1,"title":"omitted","html":"<p>x</p>","body":"x"}`, 400)
	put(`{"revision":1,"title":"empty","html":"<p></p>","body":"","state":"Ag=="}`, 200)
	var saved Page
	f.request(f.admin, "GET", p.api(), 200, nil, &saved)
	if saved.Revision != 2 || saved.State != "Ag==" || saved.Body != "" || saved.Epoch != p.Epoch {
		t.Fatal("only the complete request with explicit empty text should be saved")
	}
}
