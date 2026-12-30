package api

import (
	"context"
	"encoding/json"
	"errors"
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
	pendingInvites, _ := s.DB.ListPendingInviteUserIDs()
	type userDTO struct {
		db.UserRow
		EnvAdmin        bool   `json:"env_admin"`
		InviteExpiresAt string `json:"invite_expires_at,omitempty"`
		InProgressCount int    `json:"in_progress_count"`
		FinishedCount   int    `json:"finished_count"`
		LastActivityAt  string `json:"last_activity_at,omitempty"`
	}
	out := make([]userDTO, 0, len(users))
	hideDefault := s.Auth != nil && s.Auth.Mode != "" && s.Auth.Mode != "none"
	for _, u := range users {
		if hideDefault && u.ID == model.DefaultUserID {
			continue
		}
		st := progressStats[u.ID]
		out = append(out, userDTO{
			UserRow:         u,
			EnvAdmin:        s.Auth.IsEnvAdmin(u.ID) || u.ID == model.DefaultUserID,
			InviteExpiresAt: pendingInvites[u.ID],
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
		Password    string               `json:"password"`
		CreateOnly  bool                 `json:"create_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rawID := strings.ToLower(strings.TrimSpace(req.ID))
	var id string
	switch {
	case rawID == model.DefaultUserID && (s.Auth.Mode == "" || s.Auth.Mode == "none"):
		id = model.DefaultUserID
	case s.Auth.Mode == "local":
		validID, err := auth.ValidateUserID(rawID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		id = validID
	default:
		// In cloudflare / proxy / none modes, preserve compatibility with external IdP user IDs
		// (e.g., OAuth sub values, apostrophe emails, or domain logins).
		validID, err := auth.ValidateExternalUserID(rawID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		id = validID
	}
	var passwordHash string
	if req.Password != "" {
		if s.Auth.Mode != "local" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("passwords can only be set in built-in local authentication mode"))
			return
		}
		if actor.TokenID != "" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot set user passwords; use an interactive session"))
			return
		}
		if id == actor.ID {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("use Change password to update your own password"))
			return
		}
		if s.Auth.IsEnvAdmin(id) && !actor.EnvAdmin {
			writeErr(w, http.StatusForbidden, fmt.Errorf("cannot manage credentials for an env-pinned admin"))
			return
		}
		if err := auth.ValidatePassword(req.Password); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		var err error
		passwordHash, err = auth.HashPasswordContext(r.Context(), req.Password)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to secure password"))
			return
		}
	}
	existing, err := s.DB.GetUser(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if req.CreateOnly && existing != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("user %q already exists", id))
		return
	}
	if (s.Auth.IsEnvAdmin(id) || id == model.DefaultUserID) && req.Role != "" && req.Role != "admin" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("cannot change role of an env-pinned admin"))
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
	name := auth.ClampDisplayName(req.DisplayName)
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
	} else if existing != nil {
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
	saved, err := s.DB.UpsertUserAtomic(row, passwordHash, req.CreateOnly, s.Auth.Mode == "local")
	if err != nil {
		if errors.Is(err, db.ErrUserExists) {
			writeErr(w, http.StatusConflict, fmt.Errorf("user %q already exists", id))
			return
		}
		if errors.Is(err, db.ErrLastAdmin) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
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
	if err := s.DB.DeleteUserChecked(id, s.Auth.Mode == "local"); err != nil {
		if errors.Is(err, db.ErrLastAdmin) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.clearLiveActivity(id, "")
	s.Hub.Publish("requests_updated", map[string]any{"user_id": id, "status": "deleted"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
