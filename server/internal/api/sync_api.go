package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
)

type syncConfigResponse struct {
	UserID       string `json:"user_id"`
	SyncToken    string `json:"sync_token"`
	OPDSURL      string `json:"opds_url"`
	KoSyncURL    string `json:"kosync_url"`
	KoboEndpoint string `json:"kobo_endpoint"`
}

func (s *Server) trustForwardedHeaders(remoteAddr string) bool {
	if s.Auth != nil {
		return s.Auth.PeerTrusted(remoteAddr)
	}
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	return ap.Addr().Unmap().IsLoopback()
}

func isValidOriginHost(host string) bool {
	if host == "" || len(host) > 255 || strings.ContainsAny(host, " \t\r\n/\\@?#") {
		return false
	}
	h := host
	if strings.Contains(host, ":") {
		parsedHost, port, err := net.SplitHostPort(host)
		if err != nil {
			// Allow bracketed bare IPv6 without port only if valid IP literal.
			if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
				_, ipErr := netip.ParseAddr(host[1 : len(host)-1])
				return ipErr == nil
			}
			return false
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return false
		}
		h = parsedHost
	}
	if h == "" {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-'
		if !ok {
			return false
		}
	}
	return !strings.HasPrefix(h, ".") && !strings.HasSuffix(h, ".") && !strings.Contains(h, "..")
}

func (s *Server) requestOrigin(r *http.Request) string {
	if pub := strings.TrimRight(strings.TrimSpace(s.Cfg.PublicURL), "/"); pub != "" {
		return pub
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if s.trustForwardedHeaders(r.RemoteAddr) {
		if protoVals := r.Header.Values("X-Forwarded-Proto"); len(protoVals) > 0 {
			// Join all header lines (RFC 9110 §5.3) and take the right-most value appended by the nearest trusted proxy.
			xfProto := strings.TrimSpace(strings.Join(protoVals, ","))
			if i := strings.LastIndexByte(xfProto, ','); i >= 0 {
				xfProto = strings.TrimSpace(xfProto[i+1:])
			}
			if xfProto == "https" || xfProto == "http" {
				scheme = xfProto
			}
		}
		if hostVals := r.Header.Values("X-Forwarded-Host"); len(hostVals) > 0 {
			xfHost := strings.TrimSpace(strings.Join(hostVals, ","))
			if i := strings.LastIndexByte(xfHost, ','); i >= 0 {
				xfHost = strings.TrimSpace(xfHost[i+1:])
			}
			if isValidOriginHost(xfHost) {
				host = xfHost
			}
		}
	}
	if !isValidOriginHost(host) {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}

func (s *Server) buildSyncConfigResponse(r *http.Request, userID, token string) syncConfigResponse {
	origin := s.requestOrigin(r)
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
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to load sync credentials")
		return
	}
	writeJSON(w, http.StatusOK, s.buildSyncConfigResponse(r, u.ID, tok))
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
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to rotate sync credentials")
		return
	}
	writeJSON(w, http.StatusOK, s.buildSyncConfigResponse(r, u.ID, tok))
}

func (s *Server) handleGetBookKobo(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	u, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	onKobo, err := s.DB.IsKoboBook(u.ID, slug)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to check Kobo sync status")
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
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to update Kobo sync status")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"on_kobo": req.OnKobo})
}

func (s *Server) authBySyncToken(token string) (auth.User, bool) {
	row, err := s.DB.GetUserBySyncToken(token)
	if err != nil || row == nil {
		return auth.User{}, false
	}
	if row.ID == model.DefaultUserID && s.Auth != nil && s.Auth.Mode != "" && s.Auth.Mode != "none" {
		return auth.User{}, false
	}
	return s.Auth.UserFromRow(row), true
}

const (
	maxConvertWaitPerUser = 4
	maxConvertWaitGlobal  = 32
)

func (s *Server) acquireConvertWaitSlot(userID string) bool {
	uid := strings.ToLower(strings.TrimSpace(userID))
	s.convertWaitMu.Lock()
	defer s.convertWaitMu.Unlock()
	if s.convertWaitByUser == nil {
		s.convertWaitByUser = map[string]int{}
	}
	if s.convertWaitTotal >= maxConvertWaitGlobal || s.convertWaitByUser[uid] >= maxConvertWaitPerUser {
		return false
	}
	s.convertWaitTotal++
	s.convertWaitByUser[uid]++
	return true
}

func (s *Server) releaseConvertWaitSlot(userID string) {
	uid := strings.ToLower(strings.TrimSpace(userID))
	s.convertWaitMu.Lock()
	defer s.convertWaitMu.Unlock()
	if s.convertWaitTotal > 0 {
		s.convertWaitTotal--
	}
	if n := s.convertWaitByUser[uid]; n <= 1 {
		delete(s.convertWaitByUser, uid)
	} else {
		s.convertWaitByUser[uid] = n - 1
	}
}

func (s *Server) serveOriginalEPUB(w http.ResponseWriter, r *http.Request, slug string) {
	epubPath, err := s.Lib.ResolveOriginalEPUB(slug)
	if err != nil || epubPath == "" {
		// Lazily convert an indexed external non-EPUB ebook (.azw3/.mobi/.fb2) through the job
		// queue without ever holding s.importMu across worker RPCs or letting a client disconnect
		// SIGKILL the warm Python worker.
		srcPath, srcErr := s.Lib.ResolveSourceEbook(slug)
		if srcErr == nil && srcPath != "" && fsutil.IsConvertibleEbookExt(srcPath) && s.Jobs != nil {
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
					job, jErr := s.Jobs.EnqueueWithPriority(slug, model.JobKindExtract, map[string]any{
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
				if !s.acquireConvertWaitSlot(user.ID) {
					w.Header().Set("Retry-After", "30")
					writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("too many concurrent EPUB conversions in progress; retry shortly"))
					return
				}
				defer s.releaseConvertWaitSlot(user.ID)

				waitDeadline := time.NewTimer(2 * time.Minute)
				defer waitDeadline.Stop()
				fallback := time.NewTicker(1 * time.Second)
				defer fallback.Stop()
				var sub chan events.Event
				if s.Hub != nil {
					sub = s.Hub.Subscribe()
					defer s.Hub.Unsubscribe(sub)
				}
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
					case ev, ok := <-sub:
						if !ok {
							sub = nil
							continue
						}
						if ev.Type == "job_updated" {
							if j, ok := ev.Data.(db.JobRow); ok && j.ID != jobID {
								continue
							}
						}
					case <-fallback.C:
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
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + ".epub"}))
	http.ServeFile(w, r, epubPath)
}

func isAllowedCoverMIME(ct string) bool {
	switch ct {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// serveSafeCoverFile serves a raster cover image with strict extension + magic-byte validation
// and a sandboxed CSP so an untrusted EPUB cover can never execute script or satisfy script-src 'self'.
func serveSafeCoverFile(w http.ResponseWriter, r *http.Request, coverPath string) {
	if !fsutil.IsCoverExt(coverPath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(coverPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	var head [512]byte
	n, rerr := f.Read(head[:])
	if rerr != nil && rerr != io.EOF {
		http.NotFound(w, r)
		return
	}
	sniffed := http.DetectContentType(head[:n])
	if !isAllowedCoverMIME(sniffed) {
		http.NotFound(w, r)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", sniffed)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, filepath.Base(coverPath), st.ModTime(), f)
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
	serveSafeCoverFile(w, r, coverPath)
}
