package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
)

type createAPITokenRequest struct {
	Name          string `json:"name"`
	Scope         string `json:"scope"`           // "read" | "write"
	ExpiresInDays int    `json:"expires_in_days"` // 0 = never, 1..3650
}

type createAPITokenResponse struct {
	db.APITokenRow
	Token string `json:"token"`
}

func (s *Server) handleListMyTokens(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.FromContext(r.Context())
	tokens, err := s.DB.ListAPITokens(u.ID)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to list API tokens")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateMyToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot create or revoke API tokens; use an interactive session"))
		return
	}
	var req createAPITokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Scope == "" {
		req.Scope = "read"
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("expires_in_days must be between 0 and 3650"))
		return
	}
	expiresAt := ""
	if req.ExpiresInDays > 0 {
		expiresAt = time.Now().UTC().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour).Format(time.RFC3339)
	}
	row, raw, err := s.DB.CreateAPIToken(u.ID, req.Name, req.Scope, expiresAt)
	if err != nil {
		if errors.Is(err, db.ErrInvalidTokenArgs) || errors.Is(err, db.ErrTooManyAPITokens) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to create API token")
		return
	}
	writeJSON(w, http.StatusCreated, createAPITokenResponse{
		APITokenRow: row,
		Token:       raw,
	})
}

func (s *Server) handleRevokeMyToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot create or revoke API tokens; use an interactive session"))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("API token not found"))
		return
	}
	revoked, err := s.DB.RevokeAPIToken(u.ID, id)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to revoke API token")
		return
	}
	if !revoked {
		writeErr(w, http.StatusNotFound, fmt.Errorf("API token %q not found", id))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
