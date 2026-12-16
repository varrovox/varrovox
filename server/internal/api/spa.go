package api

import (
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
)

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/worker/") || r.URL.Path == "/worker" {
		http.NotFound(w, r)
		return
	}
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		http.Error(w, "embedded web assets unavailable", http.StatusInternalServerError)
		return
	}
	cleanPath := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}
	if f, err := sub.Open(cleanPath); err == nil {
		st, _ := f.Stat()
		f.Close()
		if st != nil && !st.IsDir() {
			if cleanPath == "sw.js" || cleanPath == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			} else if cleanPath == "manifest.webmanifest" {
				w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			} else if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(http.FS(sub)).ServeHTTP(w, r)
			return
		}
	}
	raw, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(raw)
}
