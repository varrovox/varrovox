package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
)

type syncConfigResponse struct {
	UserID       string `json:"user_id"`
	SyncToken    string `json:"sync_token"`
	OPDSURL      string `json:"opds_url"`
	KoSyncURL    string `json:"kosync_url"`
	KoboEndpoint string `json:"kobo_endpoint"`
}

func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if xfProto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); xfProto != "" {
		if i := strings.IndexByte(xfProto, ','); i >= 0 {
			xfProto = strings.TrimSpace(xfProto[:i])
		}
		if xfProto == "https" || xfProto == "http" {
			scheme = xfProto
		}
	}
	host := r.Host
	if xfHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfHost != "" {
		if i := strings.IndexByte(xfHost, ','); i >= 0 {
			xfHost = strings.TrimSpace(xfHost[:i])
		}
		if xfHost != "" && !strings.ContainsAny(xfHost, " \t\r\n/\\@") {
			host = xfHost
		}
	}
	if host == "" {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}

func buildSyncConfigResponse(r *http.Request, userID, token string) syncConfigResponse {
	origin := requestOrigin(r)
	return syncConfigResponse{
		UserID:       userID,
		SyncToken:    token,
		OPDSURL:      origin + "/opds/" + token,
		KoSyncURL:    origin + "/kosync/" + token,
		KoboEndpoint: origin + "/kobo/" + token,
	}
}

func (s *Server) handleGetMySync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot access e-reader sync credentials"))
		return
	}
	tok, err := s.DB.EnsureUserSyncToken(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, buildSyncConfigResponse(r, u.ID, tok))
}

func (s *Server) handleRotateMySync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot access e-reader sync credentials"))
		return
	}
	tok, err := s.DB.RotateUserSyncToken(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, buildSyncConfigResponse(r, u.ID, tok))
}

func (s *Server) handleGetBookKobo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	u, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	onKobo, err := s.DB.IsKoboBook(u.ID, slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"on_kobo": onKobo})
}

func (s *Server) handlePutBookKobo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	u, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	var req struct {
		OnKobo bool `json:"on_kobo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.SetKoboBook(u.ID, slug, req.OnKobo); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"on_kobo": req.OnKobo})
}

// authBySyncToken resolves a per-user sync token into an auth.User.
func (s *Server) authBySyncToken(token string) (auth.User, bool) {
	row, err := s.DB.GetUserBySyncToken(token)
	if err != nil || row == nil {
		return auth.User{}, false
	}
	return auth.User{
		ID:          row.ID,
		DisplayName: row.DisplayName,
		Role:        row.Role,
		IsAdmin:     row.Role == "admin",
		AllowedTags: row.AllowedTags,
	}, true
}

func (s *Server) visibleBooksForUser(u auth.User) ([]db.BookRow, error) {
	books, err := s.DB.ListBooksForUser(u.ID)
	if err != nil {
		return nil, err
	}
	if u.IsAdmin || len(u.AllowedTags) == 0 {
		return books, nil
	}
	filtered := make([]db.BookRow, 0, len(books))
	for _, b := range books {
		if u.CanAccessTags(b.Tags) {
			filtered = append(filtered, b)
		}
	}
	return filtered, nil
}

func (s *Server) serveOriginalEPUB(w http.ResponseWriter, r *http.Request, slug string) {
	epubPath, err := s.Lib.ResolveOriginalEPUB(slug)
	if err != nil || epubPath == "" {
		// Lazily convert an indexed external non-EPUB ebook (.azw3/.mobi/.fb2) through the job
		// queue without ever holding s.importMu across worker RPCs or letting a client disconnect
		// SIGKILL the warm Python worker.
		srcPath, srcErr := s.Lib.ResolveSourceEbook(slug)
		if srcErr == nil && srcPath != "" && library.IsConvertibleEbookExt(srcPath) && s.Jobs != nil {
			user := auth.FromContext(r.Context())
			var jobID string

			s.importMu.Lock()
			epubPath, err = s.Lib.ResolveOriginalEPUB(slug)
			if err != nil || epubPath == "" {
				if active, _ := s.DB.FindActiveJob(slug, "extract"); active != nil {
					jobID = active.ID
				} else {
					if !user.IsAdmin {
						if activeCount, cErr := s.DB.CountActiveJobsByKind("extract"); cErr == nil && activeCount >= 4 {
							s.importMu.Unlock()
							w.Header().Set("Retry-After", "15")
							writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many books are currently being converted; try again shortly"))
							return
						}
					}
					srcTitle := slug
					if row, rErr := s.DB.GetBook(slug); rErr == nil && row != nil && row.Title != "" {
						srcTitle = row.Title
					}
					job, jErr := s.Jobs.EnqueueWithPriority(slug, "extract", map[string]any{
						"epub":         srcPath,
						"slug":         slug,
						"force":        false,
						"copy_epub":    false,
						"skip_scan":    true,
						"source_title": srcTitle,
					}, user.IsAdmin)
					if jErr != nil {
						s.importMu.Unlock()
						log.Printf("[sync] lazy convert enqueue failed for %s: %v", slug, jErr)
						writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to convert %q to EPUB", slug))
						return
					}
					jobID = job.ID
				}
			}
			s.importMu.Unlock()

			if jobID != "" && (err != nil || epubPath == "") {
				waitDeadline := time.NewTimer(2 * time.Minute)
				defer waitDeadline.Stop()
				ticker := time.NewTicker(100 * time.Millisecond)
				defer ticker.Stop()
				for {
					jb, gErr := s.DB.GetJob(jobID)
					if gErr == nil && jb != nil {
						switch jb.Status {
						case "done":
							epubPath, err = s.Lib.ResolveOriginalEPUB(slug)
							goto ready
						case "failed", "cancelled":
							log.Printf("[sync] lazy convert %s for %s: %s", jb.Status, slug, jb.Error)
							writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to convert %q to EPUB", slug))
							return
						}
					}
					select {
					case <-r.Context().Done():
						return
					case <-waitDeadline.C:
						w.Header().Set("Retry-After", "30")
						writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("book %q is still converting to EPUB; retry shortly", slug))
						return
					case <-ticker.C:
					}
				}
			}
		}
	}
ready:
	if err != nil || epubPath == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("epub not found for %q", slug))
		return
	}
	if _, err := os.Stat(epubPath); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("epub not found for %q", slug))
		return
	}
	w.Header().Set("Content-Type", "application/epub+zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.epub"`, slug))
	http.ServeFile(w, r, epubPath)
}

func (s *Server) serveBookCoverFile(w http.ResponseWriter, r *http.Request, slug string) {
	book, err := s.DB.GetBook(slug)
	if err != nil || book == nil || book.CoverPath == "" {
		http.NotFound(w, r)
		return
	}
	coverPath, err := s.Lib.ResolveCoverPath(slug, book.CoverPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, coverPath)
}
