package api

import (
	"io/fs"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"github.com/varrovox/varrovox/server/internal/fsutil"
)

func (s *Server) handleLegalLicense(w http.ResponseWriter, r *http.Request) {
	s.serveLegalDoc(w, r, "legal/LICENSE", "LICENSE")
}

func (s *Server) handleLegalNotices(w http.ResponseWriter, r *http.Request) {
	s.serveLegalDoc(w, r, "legal/THIRD_PARTY_NOTICES.md", "THIRD_PARTY_NOTICES.md")
}

func (s *Server) serveLegalDoc(w http.ResponseWriter, r *http.Request, embeddedRel, rootName string) {
	var raw []byte
	sub := s.DistFS
	if sub == nil {
		if emb, err := fs.Sub(embeddedDist, "dist"); err == nil {
			sub = emb
		}
	}
	if sub != nil {
		if b, err := fs.ReadFile(sub, embeddedRel); err == nil && len(b) > 0 {
			raw = b
		}
	}
	if len(raw) == 0 && s.Cfg.RootDir != "" {
		if b, err := fsutil.ReadFileBounded(filepath.Join(s.Cfg.RootDir, rootName), 2<<20); err == nil && len(b) > 0 {
			raw = b
		}
	}
	if len(raw) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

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
	p := r.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/worker" || strings.HasPrefix(p, "/worker/") ||
		p == "/opds" || strings.HasPrefix(p, "/opds/") ||
		p == "/kosync" || strings.HasPrefix(p, "/kosync/") ||
		p == "/kobo" || strings.HasPrefix(p, "/kobo/") {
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
			if cleanPath == "sw.js" {
				w.Header().Set("Cache-Control", "no-cache")
			} else if cleanPath == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("X-Varrovox-Shell", "1")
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
	w.Header().Set("X-Varrovox-Shell", "1")
	_, _ = w.Write(raw)
}
