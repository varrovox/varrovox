package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/varrovox/varrovox/server/internal/worker"
)

func (s *Server) requireWorkerAuth(w http.ResponseWriter, r *http.Request) bool {
	// Fail closed when VARROVOX_WORKER_TOKEN is unset or remote broker is not wired.
	if s.Cfg.WorkerToken == "" || s.RemoteBroker == nil {
		http.NotFound(w, r)
		return false
	}
	if !s.checkAuthRateLimit(w, r) {
		return false
	}
	authz := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(authz, prefix) {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("missing bearer token"))
		return false
	}
	got := authz[len(prefix):]
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.Cfg.WorkerToken)) != 1 {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("invalid bearer token"))
		return false
	}
	return true
}

func (s *Server) handleWorkerClaim(w http.ResponseWriter, r *http.Request) {
	if !s.requireWorkerAuth(w, r) {
		return
	}
	var req worker.ClaimRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid claim JSON: %w", err))
		return
	}
	lease, err := s.RemoteBroker.Claim(r.Context(), req)
	if err != nil {
		if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
			return
		}
		if errors.Is(err, worker.ErrBrokerClosed) {
			writeErr(w, http.StatusServiceUnavailable, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if lease == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

func (s *Server) handleWorkerBundle(w http.ResponseWriter, r *http.Request) {
	if !s.requireWorkerAuth(w, r) {
		return
	}
	leaseID := r.PathValue("id")
	workerID := strings.TrimSpace(r.Header.Get("X-Worker-Id"))
	lease, err := s.RemoteBroker.GetActiveLease(leaseID, workerID)
	if err != nil {
		writeLeaseErr(w, err, http.StatusNotFound)
		return
	}

	data, err := s.RemoteBroker.BuildBundle(lease)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, worker.ErrInvalidBundle) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err)
		return
	}

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	if !s.requireWorkerAuth(w, r) {
		return
	}
	leaseID := r.PathValue("id")
	workerID := strings.TrimSpace(r.Header.Get("X-Worker-Id"))
	var req worker.HeartbeatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid heartbeat JSON: %w", err))
		return
	}
	resp, err := s.RemoteBroker.Heartbeat(leaseID, workerID, req)
	if err != nil {
		writeLeaseErr(w, err, http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWorkerResult(w http.ResponseWriter, r *http.Request) {
	if !s.requireWorkerAuth(w, r) {
		return
	}
	leaseID := r.PathValue("id")
	workerID := strings.TrimSpace(r.Header.Get("X-Worker-Id"))
	lease, err := s.RemoteBroker.GetActiveLease(leaseID, workerID)
	if err != nil {
		// Unknown, expired, or cancelled lease returns 409 Conflict.
		writeLeaseErr(w, err, http.StatusConflict)
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("expected multipart/form-data: %w", err))
		return
	}

	var meta worker.ChapterUploadMeta
	hasMeta := false
	hasAudio := false
	var tmpAudioPath string
	var audioBytes int64
	defer func() {
		if tmpAudioPath != "" {
			_ = os.Remove(tmpAudioPath)
		}
	}()

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("chapter upload exceeds limit"))
				return
			}
			writeErr(w, http.StatusBadRequest, fmt.Errorf("read multipart upload: %w", err))
			return
		}

		switch part.FormName() {
		case "meta":
			raw, rerr := io.ReadAll(io.LimitReader(part, maxJSONBodyBytes+1))
			_ = part.Close()
			if rerr != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(rerr, &tooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("chapter upload exceeds limit"))
					return
				}
				writeErr(w, http.StatusBadRequest, fmt.Errorf("read meta field: %w", rerr))
				return
			}
			if int64(len(raw)) > maxJSONBodyBytes {
				writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("meta field too large"))
				return
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid meta JSON: %w", err))
				return
			}
			hasMeta = true

		case "audio":
			if hasAudio {
				_ = part.Close()
				writeErr(w, http.StatusBadRequest, fmt.Errorf("duplicate audio field"))
				return
			}
			stagedPath, n, serr := s.RemoteBroker.StageAudioUpload(lease.Slug, part)
			_ = part.Close()
			if serr != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(serr, &tooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("chapter upload exceeds limit"))
					return
				}
				var readErr *worker.UploadReadError
				if errors.As(serr, &readErr) {
					writeErr(w, http.StatusBadRequest, serr)
					return
				}
				writeErr(w, http.StatusInternalServerError, serr)
				return
			}
			tmpAudioPath = stagedPath
			audioBytes = n
			hasAudio = true

		default:
			_ = part.Close()
		}
	}

	if !hasMeta {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing 'meta' multipart field"))
		return
	}
	if !hasAudio || audioBytes <= 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing or empty 'audio' multipart field"))
		return
	}

	// Reject spoofed/traversal client metadata explicitly, and still re-derive all output paths
	// strictly from the server's lease record in CommitResult.
	if meta.Stem != "" && meta.Stem != lease.Stem {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("meta.stem %q does not match lease stem", meta.Stem))
		return
	}
	if meta.File != "" && meta.File != lease.ChapterFile {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("meta.file %q does not match lease file", meta.File))
		return
	}
	if meta.Index != 0 && meta.Index != lease.Chapter {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("meta.index %d does not match lease chapter", meta.Index))
		return
	}

	if err := s.RemoteBroker.CommitResult(leaseID, workerID, tmpAudioPath, meta); err != nil {
		writeLeaseErr(w, err, http.StatusConflict)
		return
	}
	// Temp file has been atomically renamed to its final server-derived destination.
	tmpAudioPath = ""
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"audio": "audio/" + lease.Stem + ".m4a",
	})
}

func (s *Server) handleWorkerFail(w http.ResponseWriter, r *http.Request) {
	if !s.requireWorkerAuth(w, r) {
		return
	}
	leaseID := r.PathValue("id")
	workerID := strings.TrimSpace(r.Header.Get("X-Worker-Id"))
	var req struct {
		Error     string `json:"error"`
		Retryable bool   `json:"retryable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid fail JSON: %w", err))
		return
	}
	if err := s.RemoteBroker.FailLease(leaseID, workerID, req.Error, req.Retryable); err != nil {
		writeLeaseErr(w, err, http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeLeaseErr(w http.ResponseWriter, err error, notFoundStatus int) {
	switch {
	case errors.Is(err, worker.ErrWorkerMismatch):
		writeErr(w, http.StatusForbidden, err)
	case errors.Is(err, worker.ErrLeaseConflict):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, worker.ErrLeaseNotFound):
		writeErr(w, notFoundStatus, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}
