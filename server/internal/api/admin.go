package api

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/worker"
)

const (
	defaultLiveActivityTTL        = 5 * time.Minute
	liveActivityPublishThrottle   = 5 * time.Second
	maxLiveActivityTrackedEntries = 512
)

type liveActivityEntry struct {
	UserID       string
	BookSlug     string
	ChapterFile  string
	PositionMS   int64
	Percent      int
	Device       string
	Mode         string
	LastActiveAt time.Time
}

func (s *Server) adminNow() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (s *Server) liveActivityWindow() time.Duration {
	if s.liveActivityTTL > 0 {
		return s.liveActivityTTL
	}
	return defaultLiveActivityTTL
}

func liveActivityKey(userID, bookSlug string) string {
	return strings.ToLower(strings.TrimSpace(userID)) + "\x00" + strings.TrimSpace(bookSlug)
}

func (s *Server) recordLiveActivity(userID, bookSlug, chapterFile string, positionMS int64, pct float64, device, mode string) {
	uid := strings.ToLower(strings.TrimSpace(userID))
	slug := strings.TrimSpace(bookSlug)
	if uid == "" || slug == "" {
		return
	}
	now := s.adminNow()
	ttl := s.liveActivityWindow()
	key := liveActivityKey(uid, slug)

	pctInt := int(math.Round(pct * 100.0))
	if pctInt < 0 {
		pctInt = 0
	}
	if pctInt > 100 {
		pctInt = 100
	}
	if pctInt == 0 && (positionMS > 0 || chapterFile != "") {
		pctInt = 1
	}

	var shouldPublish bool
	s.liveActivityMu.Lock()
	if s.liveActivity == nil {
		s.liveActivity = map[string]liveActivityEntry{}
	}
	if s.liveActivityLastPub == nil {
		s.liveActivityLastPub = map[string]time.Time{}
	}
	// Prune expired entries opportunistically so memory stays bounded.
	for k, existing := range s.liveActivity {
		if now.Sub(existing.LastActiveAt) > ttl {
			delete(s.liveActivity, k)
			delete(s.liveActivityLastPub, k)
		}
	}
	_, existed := s.liveActivity[key]
	if !existed && len(s.liveActivity) >= maxLiveActivityTrackedEntries {
		// Evict oldest entry when capped.
		var oldestKey string
		var oldestTime time.Time
		for k, existing := range s.liveActivity {
			if oldestKey == "" || existing.LastActiveAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = existing.LastActiveAt
			}
		}
		if oldestKey != "" {
			delete(s.liveActivity, oldestKey)
			delete(s.liveActivityLastPub, oldestKey)
		}
	}
	s.liveActivity[key] = liveActivityEntry{
		UserID:       uid,
		BookSlug:     slug,
		ChapterFile:  chapterFile,
		PositionMS:   positionMS,
		Percent:      pctInt,
		Device:       strings.TrimSpace(device),
		Mode:         mode,
		LastActiveAt: now,
	}
	lastPub, hasPub := s.liveActivityLastPub[key]
	if !existed || !hasPub || now.Sub(lastPub) >= liveActivityPublishThrottle {
		s.liveActivityLastPub[key] = now
		shouldPublish = true
	}
	s.liveActivityMu.Unlock()

	if shouldPublish && s.Hub != nil {
		s.Hub.Publish("admin_activity", map[string]any{
			"user_id": uid,
			"slug":    slug,
		})
	}
}

func (s *Server) clearLiveActivity(userID, bookSlug string) {
	uid := strings.ToLower(strings.TrimSpace(userID))
	slug := strings.TrimSpace(bookSlug)
	var removed bool

	s.liveActivityMu.Lock()
	if s.liveActivity != nil {
		if uid != "" && slug != "" {
			key := liveActivityKey(uid, slug)
			if _, ok := s.liveActivity[key]; ok {
				delete(s.liveActivity, key)
				delete(s.liveActivityLastPub, key)
				removed = true
			}
		} else if uid != "" {
			prefix := uid + "\x00"
			for k := range s.liveActivity {
				if strings.HasPrefix(k, prefix) {
					delete(s.liveActivity, k)
					delete(s.liveActivityLastPub, k)
					removed = true
				}
			}
		} else if slug != "" {
			suffix := "\x00" + slug
			for k := range s.liveActivity {
				if strings.HasSuffix(k, suffix) {
					delete(s.liveActivity, k)
					delete(s.liveActivityLastPub, k)
					removed = true
				}
			}
		}
	}
	s.liveActivityMu.Unlock()

	if removed && s.Hub != nil {
		s.Hub.Publish("admin_activity", map[string]any{
			"user_id": uid,
			"slug":    slug,
		})
	}
}

func (s *Server) snapshotActiveNow() []model.AdminActivityEntry {
	now := s.adminNow()
	ttl := s.liveActivityWindow()

	s.liveActivityMu.Lock()
	entries := make([]liveActivityEntry, 0, len(s.liveActivity))
	for k, e := range s.liveActivity {
		if now.Sub(e.LastActiveAt) > ttl {
			delete(s.liveActivity, k)
			delete(s.liveActivityLastPub, k)
			continue
		}
		entries = append(entries, e)
	}
	s.liveActivityMu.Unlock()

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].LastActiveAt.After(entries[j].LastActiveAt)
	})

	out := make([]model.AdminActivityEntry, 0, len(entries))
	for _, e := range entries {
		book, err := s.DB.GetBook(e.BookSlug)
		if err != nil || book == nil {
			continue
		}
		userName := e.UserID
		if u, uErr := s.DB.GetUser(e.UserID); uErr == nil && u != nil && strings.TrimSpace(u.DisplayName) != "" {
			userName = strings.TrimSpace(u.DisplayName)
		} else if i := strings.Index(userName, "@"); i > 0 {
			userName = userName[:i]
		}
		chapterIdx := 0
		chapterTitle := ""
		for i, ch := range book.ChaptersMeta {
			if ch.File == e.ChapterFile {
				chapterIdx = i + 1
				chapterTitle = ch.Title
				break
			}
		}
		out = append(out, model.AdminActivityEntry{
			UserID:        e.UserID,
			UserName:      userName,
			BookSlug:      book.Slug,
			BookTitle:     book.Title,
			BookSubtitle:  book.Subtitle,
			BookSeries:    book.Series,
			BookAuthor:    book.Author,
			CoverPath:     book.CoverPath,
			BookUpdatedAt: book.UpdatedAt,
			ChapterFile:   e.ChapterFile,
			ChapterIndex:  chapterIdx,
			ChapterTitle:  chapterTitle,
			PositionMS:    e.PositionMS,
			Percent:       e.Percent,
			Device:        e.Device,
			Mode:          e.Mode,
			UpdatedAt:     e.LastActiveAt.Format(time.RFC3339),
		})
	}
	return out
}

func (s *Server) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	userFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("user_id")))
	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	recentActivity, err := s.DB.ListAdminRecentActivity(userFilter, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	popularBooks, err := s.DB.ListAdminPopularBooks(12)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	unresolvedFlags, err := s.DB.ListUnresolvedPronunciationFlags(30)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	unresolvedFlagsCount, _ := s.DB.CountUnresolvedPronunciationFlags()
	libraryStats, err := s.DB.GetAdminLibraryStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	users, _ := s.DB.ListUsers()
	hideDefault := s.Auth != nil && s.Auth.Mode != "" && s.Auth.Mode != "none"
	usersCount := 0
	for _, u := range users {
		if hideDefault && u.ID == model.DefaultUserID {
			continue
		}
		usersCount++
	}
	pendingRequests, _ := s.DB.CountPendingBookRequests()
	pendingMatches := 0
	if ms, mErr := s.DB.ListMatchSuggestions("pending", ""); mErr == nil {
		pendingMatches = len(ms)
	}
	var workerStatus worker.WorkerStatus
	if s.Worker != nil {
		workerStatus = s.Worker.Status()
	}
	llmProvider := ""
	llmEnabled := false
	if s.Prep != nil {
		llmProvider = s.Prep.Provider()
		llmEnabled = s.Prep.Enabled()
	}
	sourceURL := s.Cfg.SourceURL
	if sourceURL == "" {
		sourceURL = "https://github.com/varrovox/varrovox"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"active_now":             s.snapshotActiveNow(),
		"recent_activity":        recentActivity,
		"popular_books":          popularBooks,
		"unresolved_flags":       unresolvedFlags,
		"unresolved_flags_count": unresolvedFlagsCount,
		"library_stats":          libraryStats,
		"users_count":            usersCount,
		"pending_requests_count": pendingRequests,
		"pending_matches_count":  pendingMatches,
		"system": map[string]any{
			"auth_mode":                s.Auth.Mode,
			"watch_dir_enabled":        s.Cfg.WatchDir != "",
			"export_m4b_enabled":       s.Cfg.ExportM4BDir != "",
			"export_readaloud_enabled": s.Cfg.ExportReadaloudDir != "",
			"auto_publish_m4b":         s.Lib.IsAutoPublishM4BEnabled(s.Cfg.AutoPublishM4B),
			"discover_enabled":         s.Cfg.IsDiscoverEnabled(),
			"llm_enabled":              llmEnabled,
			"llm_provider":             llmProvider,
			"worker":                   workerStatus,
			"source_url":               sourceURL,
		},
	})
}

func (s *Server) handleAdminUserActivity(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("user id is required"))
		return
	}
	items, err := s.DB.ListAdminRecentActivity(id, 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"items":   items,
	})
}
