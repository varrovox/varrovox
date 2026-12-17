package api

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

// KoSync implements KOReader's Progress Sync Server REST API:
//   POST /kosync/{token}/users/create
//   GET  /kosync/{token}/users/auth
//   PUT  /kosync/{token}/syncs/progress
//   GET  /kosync/{token}/syncs/progress/{document}
//
// Also supports header-based auth (x-auth-key = sync_token or md5(sync_token)) on /kosync/...
func (s *Server) authKoSync(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.checkAuthRateLimit(w, r) {
		log.Printf("[kosync] rate limited method=%s", r.Method)
		return auth.User{}, false
	}
	if tok := strings.TrimSpace(r.PathValue("token")); tok != "" {
		if u, ok := s.authBySyncToken(tok); ok {
			return u, true
		}
		s.recordAuthFailure(r)
		log.Printf("[kosync] auth failed (path token, method=%s)", r.Method)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		return auth.User{}, false
	}

	// Fallback: header auth (x-auth-user + x-auth-key).
	// KOReader sends x-auth-key = md5(password); accept either raw sync_token or md5(sync_token).
	authKey := strings.TrimSpace(r.Header.Get("x-auth-key"))
	if authKey == "" {
		s.recordAuthFailure(r)
		log.Printf("[kosync] auth failed (missing x-auth-key, method=%s)", r.Method)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		return auth.User{}, false
	}
	if u, ok := s.authBySyncToken(authKey); ok {
		return u, true
	}
	authUser := strings.TrimSpace(r.Header.Get("x-auth-user"))
	if authUser != "" {
		if row, err := s.DB.GetUser(authUser); err == nil && row != nil && row.SyncToken != "" {
			sum := md5.Sum([]byte(row.SyncToken))
			want := hex.EncodeToString(sum[:])
			got := strings.ToLower(authKey)
			if subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1 {
				if u, ok := s.authBySyncToken(row.SyncToken); ok {
					return u, true
				}
			}
		}
	}
	s.recordAuthFailure(r)
	log.Printf("[kosync] auth failed (header auth, method=%s, has_user=%t)", r.Method, authUser != "")
	writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
	return auth.User{}, false
}

func (s *Server) handleKoSyncUsersCreate(w http.ResponseWriter, r *http.Request) {
	u, ok := s.authKoSync(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"username": u.ID})
}

func (s *Server) handleKoSyncUsersAuth(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authKoSync(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authorized": "OK"})
}

type koSyncProgressPayload struct {
	Document   string  `json:"document"`
	Progress   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device"`
	DeviceID   string  `json:"device_id"`
	Timestamp  float64 `json:"timestamp,omitempty"`
}

func (s *Server) handleKoSyncPutProgress(w http.ResponseWriter, r *http.Request) {
	u, ok := s.authKoSync(w, r)
	if !ok {
		return
	}
	var req koSyncProgressPayload
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("[kosync] PUT progress invalid JSON for user=%s: %v", u.ID, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON"})
		return
	}
	doc := strings.TrimSpace(req.Document)
	if doc == "" {
		log.Printf("[kosync] PUT progress missing document for user=%s", u.ID)
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Missing document"})
		return
	}

	book, err := s.DB.GetBookByHash(doc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if book == nil || !s.canAccessSlug(u, book.Slug) {
		log.Printf("[kosync] PUT progress document=%q not found or inaccessible for user=%s", doc, u.ID)
		writeJSON(w, http.StatusNotFound, map[string]any{"message": fmt.Sprintf("Document %q not found in library", doc)})
		return
	}

	pct := req.Percentage
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	chapterFile, posMS := db.PercentageToChapterPos(book, pct)
	extProgress := textnorm.TruncateRunes(req.Progress, 4096)
	sentenceID := ""
	if xpChapter, xpSegID, xpPosMS, ok := s.Lib.KoSyncXPointerToProgress(book.Slug, extProgress); ok {
		if xpChapter != "" {
			chapterFile = xpChapter
			posMS = xpPosMS
		}
		sentenceID = xpSegID
	}
	dev := textnorm.TruncateRunes(strings.TrimSpace(req.Device), 128)
	if dev == "" {
		dev = "KOReader"
	}
	updatedAt := time.Now().UTC().Format(time.RFC3339Nano)
	var clientTimestamp time.Time
	if !math.IsNaN(req.Timestamp) && !math.IsInf(req.Timestamp, 0) && req.Timestamp > 0 {
		clientTimestamp = time.Unix(int64(req.Timestamp), 0).UTC()
		updatedAt = clientTimestamp.Format(time.RFC3339Nano)
	}

	updated, saved, err := s.DB.UpsertProgressIfNewer(db.ProgressRow{
		UserID:           u.ID,
		BookSlug:         book.Slug,
		ChapterFile:      chapterFile,
		SentenceID:       sentenceID,
		PositionMS:       posMS,
		Percentage:       pct,
		ExternalProgress: extProgress,
		Device:           dev,
		UpdatedAt:        updatedAt,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if updated && saved != nil {
		if s.Hub != nil {
			s.Hub.Publish("progress_updated", map[string]any{
				"user_id":  u.ID,
				"slug":     book.Slug,
				"progress": saved,
			})
		}
		if clientTimestamp.IsZero() || time.Now().UTC().Sub(clientTimestamp) <= s.liveActivityWindow() {
			s.recordLiveActivity(u.ID, book.Slug, saved.ChapterFile, saved.PositionMS, saved.Percentage, saved.Device, "reading")
		}
	}
	ts := time.Now().UTC().Unix()
	if saved != nil && saved.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, saved.UpdatedAt); err == nil {
			ts = t.UTC().Unix()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"document":  doc,
		"timestamp": ts,
	})
}

func (s *Server) handleKoSyncGetProgress(w http.ResponseWriter, r *http.Request) {
	u, ok := s.authKoSync(w, r)
	if !ok {
		return
	}
	doc := strings.TrimSpace(r.PathValue("document"))
	if doc == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Missing document"})
		return
	}
	book, err := s.DB.GetBookByHash(doc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if book == nil || !s.canAccessSlug(u, book.Slug) {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	prog, err := s.DB.GetProgress(u.ID, book.Slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if prog == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	pct := db.ProgressToPercentage(book, prog)
	progressXP := s.Lib.ProgressToKoSyncXPointer(book.Slug, book, prog)
	ts := time.Now().UTC().Unix()
	if prog.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, prog.UpdatedAt); err == nil {
			ts = t.UTC().Unix()
		}
	}
	dev := prog.Device
	if dev == "" {
		dev = "varrovox"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"document":   doc,
		"progress":   progressXP,
		"percentage": pct,
		"device":     dev,
		"device_id":  dev,
		"timestamp":  ts,
	})
}
