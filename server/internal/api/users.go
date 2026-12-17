package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.Ping(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("database unavailable"))
		return
	}
	st := s.Worker.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"auth_mode": s.Auth.Mode,
		"worker": map[string]any{
			"running": st.Running,
			"mode":    st.Mode,
		},
	})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	var lexs []library.SharedLexiconSummary
	if user.IsAdmin {
		lexs, _ = s.Lib.ListSharedLexicons()
	} else {
		lexs = []library.SharedLexiconSummary{}
	}
	visibleBooks, _ := s.visibleBooksForUser(user)
	tagSet := map[string]bool{}
	allTags := []string{}
	for _, b := range visibleBooks {
		for _, t := range b.Tags {
			if !tagSet[t] {
				tagSet[t] = true
				allTags = append(allTags, t)
			}
		}
	}
	sort.Strings(allTags)
	rawGenres := make([]string, len(visibleBooks))
	for i, b := range visibleBooks {
		rawGenres[i] = b.Genre
	}
	allGenres := textnorm.CollectLibraryGenres(rawGenres)
	pendingRequests := 0
	gutenbergCount := 0
	if user.IsAdmin {
		pendingRequests, _ = s.DB.CountPendingBookRequests()
		gutenbergCount, _, _, _ = s.Discover.CatalogInfo()
	} else if reqs, err := s.DB.ListBookRequests(user.ID, false); err == nil {
		for _, rq := range reqs {
			if rq.Status == "pending" {
				pendingRequests++
			}
		}
	}
	var workerStatus worker.WorkerStatus
	if s.Worker != nil {
		workerStatus = s.Worker.Status()
	}
	externalLibCount := 0
	pendingMatchesCount := 0
	missingBooksCount := 0
	unresolvedFlagsCount := 0
	if !user.IsAdmin {
		workerStatus.Remote = nil
		workerStatus.PID = 0
		workerStatus.IdleSec = 0
	} else {
		if roots, err := s.DB.ListLibraryRoots(); err == nil {
			externalLibCount = len(roots)
		}
		if ms, err := s.DB.ListMatchSuggestions("pending", ""); err == nil {
			pendingMatchesCount = len(ms)
		}
		if mb, err := s.DB.ListMissingBooks(); err == nil {
			missingBooksCount = len(mb)
		}
		unresolvedFlagsCount, _ = s.DB.CountUnresolvedPronunciationFlags()
	}
	llmProvider := ""
	llmEnabled := false
	if user.IsAdmin && s.Prep != nil {
		llmProvider = s.Prep.Provider()
		llmEnabled = s.Prep.Enabled()
	}
	sourceURL := s.Cfg.SourceURL
	if sourceURL == "" {
		sourceURL = "https://github.com/varrovox/varrovox"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"voices":                   kokoroVoices,
		"shared_lexicons":          lexs,
		"llm_enabled":              llmEnabled,
		"llm_provider":             llmProvider,
		"watch_dir_enabled":        user.IsAdmin && s.Cfg.WatchDir != "",
		"export_m4b_enabled":       user.IsAdmin && s.Cfg.ExportM4BDir != "",
		"export_readaloud_enabled": user.IsAdmin && s.Cfg.ExportReadaloudDir != "",
		"external_libraries_count": externalLibCount,
		"pending_matches_count":    pendingMatchesCount,
		"missing_books_count":      missingBooksCount,
		"auto_publish_m4b":         user.IsAdmin && s.Lib.IsAutoPublishM4BEnabled(s.Cfg.AutoPublishM4B),
		"discover_enabled":         s.Cfg.IsDiscoverEnabled() && (user.IsAdmin || user.CanDiscover),
		"pending_requests_count":   pendingRequests,
		"unresolved_flags_count":   unresolvedFlagsCount,
		"gutenberg_catalog_count":  gutenbergCount,
		"auth_mode":                s.Auth.Mode,
		"current_user":             user,
		"all_tags":                 allTags,
		"all_genres":               allGenres,
		"worker":                   workerStatus,
		"source_url":               sourceURL,
	})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, err := s.DB.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	allTags, _ := s.DB.ListAllBookTags()
	progressStats, _ := s.DB.ListAdminUserProgressStats()
	type userDTO struct {
		db.UserRow
		EnvAdmin        bool   `json:"env_admin"`
		InProgressCount int    `json:"in_progress_count"`
		FinishedCount   int    `json:"finished_count"`
		LastActivityAt  string `json:"last_activity_at,omitempty"`
	}
	out := make([]userDTO, 0, len(users))
	for _, u := range users {
		st := progressStats[u.ID]
		out = append(out, userDTO{
			UserRow:         u,
			EnvAdmin:        s.Auth.IsEnvAdmin(u.ID) || u.ID == model.DefaultUserID,
			InProgressCount: st.InProgress,
			FinishedCount:   st.Finished,
			LastActivityAt:  st.LastActivityAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":     out,
		"all_tags":  allTags,
		"auth_mode": s.Auth.Mode,
	})
}

type optionalNullableBool struct {
	Set   bool
	Value *bool
}

func (o *optionalNullableBool) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	o.Value = &b
	return nil
}

func (s *Server) handleUpsertUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		ID          string               `json:"id"`
		DisplayName string               `json:"display_name"`
		Role        string               `json:"role"`
		AllowedTags []string             `json:"allowed_tags"`
		CanDiscover optionalNullableBool `json:"can_discover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := strings.ToLower(strings.TrimSpace(req.ID))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("user id (email) is required"))
		return
	}
	role := req.Role
	if role != "admin" {
		role = "reader"
	}
	if s.Auth.IsEnvAdmin(id) || id == model.DefaultUserID {
		role = "admin"
	}
	if id == actor.ID && role != "admin" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("cannot demote your own admin account"))
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" {
		if i := strings.Index(id, "@"); i > 0 {
			name = id[:i]
		} else {
			name = id
		}
	}
	tags := req.AllowedTags
	var discoverOverride *bool
	if role == "admin" {
		tags = []string{}
		discoverOverride = nil
	} else if req.CanDiscover.Set {
		discoverOverride = req.CanDiscover.Value
	} else if existing, err := s.DB.GetUser(id); err == nil && existing != nil {
		// Preserve existing override when caller omits the can_discover field
		discoverOverride = existing.DiscoverOverride
	}
	row := db.UserRow{
		ID:               id,
		DisplayName:      name,
		Role:             role,
		AllowedTags:      tags,
		DiscoverOverride: discoverOverride,
	}
	if err := s.DB.UpsertUser(row); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	saved, err := s.DB.GetUser(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if saved == nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("saved user %q not found", id))
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("user id is required"))
		return
	}
	if id == actor.ID || id == model.DefaultUserID || s.Auth.IsEnvAdmin(id) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("cannot delete current user or env-pinned admin"))
		return
	}
	if err := s.DB.DeleteUser(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.clearLiveActivity(id, "")
	s.Hub.Publish("requests_updated", map[string]any{"user_id": id, "status": "deleted"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
