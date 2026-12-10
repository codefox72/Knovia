package knovia

import (
	"encoding/json"
	"log"
	"net/http"
)

func (s *Server) serveWebAppManifest(w http.ResponseWriter, _ *http.Request) {
	root := s.basePath + "/"
	manifest := map[string]any{
		"id":               root,
		"start_url":        root,
		"scope":            root,
		"name":             "Knovia · 协作知识库",
		"short_name":       "Knovia",
		"lang":             "zh-CN",
		"display":          "standalone",
		"background_color": "#fcfdfc",
		"theme_color":      "#f0f5f3",
		"icons": []map[string]string{
			{"src": "assets/knovia-192.png", "type": "image/png", "sizes": "192x192", "purpose": "any"},
			{"src": "assets/knovia-512.png", "type": "image/png", "sizes": "512x512", "purpose": "any"},
			{"src": "assets/knovia-512.png", "type": "image/png", "sizes": "512x512", "purpose": "maskable"},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if err := json.NewEncoder(w).Encode(manifest); err != nil {
		log.Printf("web app manifest: %v", err)
	}
}
