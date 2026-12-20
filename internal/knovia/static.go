package knovia

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type staticAsset struct {
	Tag       string
	Gzip      string
	Immutable bool
}

// Accepting gzip is opt-in. An explicit coding's quality overrides the wildcard.
func acceptsGzip(values []string) bool {
	gzip, wildcard, identity := -1.0, 0.0, 0.0
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			coding, params, hasParams := strings.Cut(item, ";")
			q := 1.0
			if hasParams {
				key, v, _ := strings.Cut(params, "=")
				n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if !strings.EqualFold(strings.TrimSpace(key), "q") || err != nil || !(n >= 0 && n <= 1) {
					n = 0
				}
				q = n
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip":
				gzip = q
			case "*":
				wildcard = q
			case "identity":
				identity = q
			}
		}
	}
	if gzip < 0 {
		gzip = wildcard
	}
	return gzip > 0 && gzip >= identity
}

func staticFiles(assets fs.FS) http.Handler {
	files := http.FS(assets)
	fallback := http.FileServer(files)
	// Older distributions and development/test file systems can lack the build
	// index. In that case preserve the ordinary file server and safe cache defaults.
	var index map[string]staticAsset
	if raw, err := fs.ReadFile(assets, "static.json"); err == nil {
		if json.Unmarshal(raw, &index) != nil {
			index = nil
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !fs.ValidPath(strings.TrimSuffix(name, "/")) || !strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, "/index.html") {
			fallback.ServeHTTP(w, r)
			return
		}
		if strings.HasSuffix(name, "/") {
			name += "index.html"
		}
		entry, ok := index[name]
		if !ok {
			fallback.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		if entry.Immutable {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if entry.Gzip != "" {
			h.Add("Vary", "Accept-Encoding")
			if r.Header.Get("Range") == "" && acceptsGzip(r.Header.Values("Accept-Encoding")) && serveGzip(w, r, files, name, entry.Gzip) {
				return
			}
		}
		h.Set("ETag", strconv.Quote(entry.Tag))
		fallback.ServeHTTP(w, r)
	})
}

func serveGzip(w http.ResponseWriter, r *http.Request, files http.FileSystem, name, tag string) bool {
	f, err := files.Open("/gzip/" + tag)
	if err != nil {
		return false
	}
	defer f.Close()
	w.Header().Set("ETag", strconv.Quote(tag))
	http.ServeContent(gzipResponse{w}, r, name, time.Time{}, f)
	return true
}

// Let ServeContent set the compressed length and finish precondition checks
// before advertising a body encoding. In particular 304 and 412 are empty.
type gzipResponse struct{ http.ResponseWriter }

func (w gzipResponse) WriteHeader(status int) {
	if status == http.StatusOK {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.ResponseWriter.WriteHeader(status)
}
