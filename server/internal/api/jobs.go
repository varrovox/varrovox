package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/model"
)

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	limit := 50
	explicitLimit := false
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
			explicitLimit = true
		}
	}
	if limit > 200 {
		limit = 200
	}
	fetchLimit := limit
	if !user.IsAdmin {
		fetchLimit = limit * 5
		if fetchLimit < 250 {
			fetchLimit = 250
		}
	}
	var (
		list []db.JobRow
		err  error
	)
	if explicitLimit {
		list, err = s.DB.ListJobs(fetchLimit)
	} else {
		list, err = s.DB.ListJobsWithRecent(fetchLimit)
	}
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list jobs")
		return
	}
	if !user.IsAdmin {
		filtered := make([]db.JobRow, 0, len(list))
		finishedSeen := 0
		for _, j := range list {
			if !isReaderVisibleJobKind(j.Kind) || j.BookSlug == "" || !s.canAccessSlug(user, j.BookSlug) {
				continue
			}
			isActive := j.Status == model.JobStatusRunning || j.Status == model.JobStatusQueued
			if !isActive {
				if explicitLimit && len(filtered) >= limit {
					continue
				}
				if finishedSeen >= limit {
					continue
				}
				finishedSeen++
			}
			filtered = append(filtered, sanitizeJobForUser(user, j))
		}
		list = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("job not found"))
		return
	}
	j, err := s.DB.GetJob(id)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load job")
		return
	}
	if j == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
		return
	}
	if !user.IsAdmin {
		if !isReaderVisibleJobKind(j.Kind) || j.BookSlug == "" || !s.canAccessSlug(user, j.BookSlug) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		sanitized := sanitizeJobForUser(user, *j)
		writeJSON(w, http.StatusOK, sanitized)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	j, err := s.Jobs.Retry(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusAccepted, j)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if err := s.Jobs.Cancel(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRemoveJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if err := s.Jobs.Remove(r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, jobs.ErrJobNotFound):
			writeErr(w, http.StatusNotFound, err)
		case errors.Is(err, jobs.ErrJobActive):
			writeErr(w, http.StatusConflict, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var statuses []string
	for _, raw := range r.URL.Query()["status"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				statuses = append(statuses, trimmed)
			}
		}
	}
	removed, err := s.Jobs.Clear(statuses)
	if err != nil {
		if errors.Is(err, jobs.ErrInvalidClearStatus) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func (s *Server) handleCancelQueuedJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	cancelled, err := s.Jobs.CancelQueued()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) canUserSeeEvent(u auth.User, ev events.Event) bool {
	if ev.Type == "progress_updated" {
		if d, ok := ev.Data.(map[string]any); ok {
			uid, _ := d["user_id"].(string)
			return uid != "" && strings.EqualFold(uid, u.ID)
		}
		return false
	}
	if ev.Type == "workers_updated" || ev.Type == "library_scan_progress" || ev.Type == "admin_activity" || ev.Type == "flags_updated" {
		return u.IsAdmin
	}
	if ev.Type == "jobs_cleared" {
		return true
	}
	if ev.Type == "requests_updated" {
		if u.IsAdmin {
			return true
		}
		if d, ok := ev.Data.(map[string]any); ok {
			if uid, _ := d["user_id"].(string); uid != "" {
				return strings.EqualFold(uid, u.ID)
			}
		}
		return false
	}
	if ev.Type == "library_updated" {
		if d, ok := ev.Data.(map[string]any); ok {
			if uid, _ := d["user_id"].(string); uid != "" {
				return strings.EqualFold(uid, u.ID)
			}
		}
	}
	if u.IsAdmin {
		return true
	}
	switch d := ev.Data.(type) {
	case db.JobRow:
		return isReaderVisibleJobKind(d.Kind) && d.BookSlug != "" && s.canAccessSlug(u, d.BookSlug)
	case map[string]any:
		if slug, ok := d["slug"].(string); ok {
			if slug == "*" && ev.Type == "library_updated" {
				return true
			}
			return slug != "" && s.canAccessSlug(u, slug)
		}
	case map[string]string:
		if slug := d["slug"]; slug != "" {
			if slug == "*" && ev.Type == "library_updated" {
				return true
			}
			return s.canAccessSlug(u, slug)
		}
	}
	return false
}

const (
	maxSSEPerUser = 16
	maxSSEGlobal  = 256
)

func (s *Server) acquireSSESlot(userID string) bool {
	uid := strings.ToLower(strings.TrimSpace(userID))
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseByUser == nil {
		s.sseByUser = map[string]int{}
	}
	if s.sseTotal >= maxSSEGlobal || s.sseByUser[uid] >= maxSSEPerUser {
		return false
	}
	s.sseTotal++
	s.sseByUser[uid]++
	return true
}

func (s *Server) releaseSSESlot(userID string) {
	uid := strings.ToLower(strings.TrimSpace(userID))
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseTotal > 0 {
		s.sseTotal--
	}
	if n := s.sseByUser[uid]; n <= 1 {
		delete(s.sseByUser, uid)
	} else {
		s.sseByUser[uid] = n - 1
	}
}

func (s *Server) revalidateSSEUser(user auth.User) (auth.User, bool) {
	if user.ExpiresAt > 0 {
		now := time.Now().Unix()
		if s.Auth != nil && s.Auth.CFVerifier != nil && s.Auth.CFVerifier.Now != nil {
			now = s.Auth.CFVerifier.Now().Unix()
		}
		if now > user.ExpiresAt+30 {
			return user, false
		}
	}
	if s.DB != nil && user.TokenID != "" {
		active, err := s.DB.IsAPITokenActive(user.TokenID)
		if err != nil || !active {
			return user, false
		}
	}
	if s.DB != nil && user.SessionID != "" {
		active, err := s.DB.IsSessionActive(user.SessionID)
		if err != nil || !active {
			return user, false
		}
	}
	if s.DB != nil && s.Auth != nil && s.Auth.Mode != "" && s.Auth.Mode != "none" {
		row, err := s.DB.GetUser(user.ID)
		if err != nil || row == nil {
			return user, false
		}
		refreshed := s.Auth.UserFromRow(row)
		refreshed.TokenID = user.TokenID
		refreshed.TokenScope = user.TokenScope
		refreshed.SessionID = user.SessionID
		refreshed.ExpiresAt = user.ExpiresAt
		return refreshed, true
	}
	return user, true
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	user := auth.FromContext(r.Context())
	if !s.acquireSSESlot(user.ID) {
		w.Header().Set("Retry-After", "10")
		writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many active event streams"))
		return
	}
	defer s.releaseSSESlot(user.ID)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.Hub.Subscribe()
	defer s.Hub.Unsubscribe(ch)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			var valid bool
			user, valid = s.revalidateSSEUser(user)
			if !valid {
				return
			}
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			var valid bool
			user, valid = s.revalidateSSEUser(user)
			if !valid {
				return
			}
			if !s.canUserSeeEvent(user, ev) {
				continue
			}
			payload := ev.Data
			if !user.IsAdmin {
				if j, ok := payload.(db.JobRow); ok {
					payload = sanitizeJobForUser(user, j)
				} else if ev.Type == "jobs_cleared" {
					// Trigger client job-list refresh without leaking admin job IDs or counts.
					payload = map[string]any{}
				}
			}
			b, err := json.Marshal(payload)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(b))
			flusher.Flush()
		}
	}
}
