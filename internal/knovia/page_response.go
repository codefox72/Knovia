package knovia

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
)

// Only use spare compression capacity. A slow reader must not queue
// subsequent foreground requests behind its network connection.
var pageEncoders = make(chan struct{}, 2)
var pageGzipPool = sync.Pool{New: func() any {
	writer, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		panic(err)
	}
	return writer
}}

// Only the authenticated, workspace-bound GET response for a live page
// qualifies. No session, public sharing token, error, reflected input or
// write response is included. Never store a compressed private response.
func sendCompressedPage(w http.ResponseWriter, r *http.Request, value any) bool {
	p, ok := value.(Page)
	if !ok || p.Deleted || p.ShareID != "" || len(p.HTML)+len(p.Body)+len(p.State) < 8<<10 ||
		r.Method != "GET" || r.Header.Get("X-Knovia-Workspace") == "" || r.Header.Get("Range") != "" || w.Header().Get("Content-Encoding") != "" {
		return false
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if !acceptsGzip(r.Header.Values("Accept-Encoding")) {
		return false
	}
	select {
	case pageEncoders <- struct{}{}:
		defer func() { <-pageEncoders }()
	default:
		return false
	}
	zip := pageGzipPool.Get().(*gzip.Writer)
	zip.Reset(w)
	defer func() {
		zip.Reset(io.Discard)
		pageGzipPool.Put(zip)
	}()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(http.StatusOK)
	err := json.NewEncoder(zip).Encode(p)
	if closeErr := zip.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		log.Printf("page response: %v", err)
	}
	return true
}
