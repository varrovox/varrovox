package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

func isStaticAssetPath(cleanPath string) bool {
	if strings.HasPrefix(cleanPath, "assets/") {
		return true
	}
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".js", ".mjs", ".css", ".map", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".webmanifest", ".json", ".txt", ".xml":
		return true
	default:
		return false
	}
}

func hasBuiltSPAAssets(sub fs.FS) bool {
	if f, err := sub.Open("index.html"); err != nil {
		return false
	} else {
		_ = f.Close()
	}
	entries, err := fs.ReadDir(sub, "assets")
	return err == nil && len(entries) > 0
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/worker/") || r.URL.Path == "/worker" {
		http.NotFound(w, r)
		return
	}
	sub := s.DistFS
	if sub == nil {
		var err error
		sub, err = fs.Sub(embeddedDist, "dist")
		if err != nil {
			http.Error(w, "embedded web assets unavailable", http.StatusInternalServerError)
			return
		}
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}
	if cleanPath == "index.html" && !hasBuiltSPAAssets(sub) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("Varrovox web UI assets are not built into this binary. Run 'make build' (or 'npm --prefix web run build' before 'go build').\n"))
		return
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
	// Never fall back to index.html for missing JS/CSS/media assets; returning 200 text/html
	// breaks module imports and can poison service worker caches.
	if isStaticAssetPath(cleanPath) {
		http.NotFound(w, r)
		return
	}
	if !hasBuiltSPAAssets(sub) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("Varrovox web UI assets are not built into this binary. Run 'make build' (or 'npm --prefix web run build' before 'go build').\n"))
		return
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
