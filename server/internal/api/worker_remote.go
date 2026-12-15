package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func (s *Server) requireWorkerAuth(w http.ResponseWriter, r *http.Request) bool {
	// Fail closed when VARROVOX_WORKER_TOKEN is unset or remote broker is not wired.
	if s.Cfg.WorkerToken == "" || s.RemoteBroker == nil {
		http.NotFound(w, r)
		return false
	}
	authz := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(authz, prefix) {
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("missing bearer token"))
		return false
	}
	got := authz[len(prefix):]
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.Cfg.WorkerToken)) != 1 {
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
	req.WaitDuration = 0 // HTTP callers only control wait_sec (clamped 1..30)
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

	bookDir, err := s.Lib.BookDir(lease.Slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	tomlPath := filepath.Join(bookDir, "book.toml")
	cfg, err := library.ReadBookToml(tomlPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("read book.toml: %w", err))
		return
	}

	scriptDir := filepath.Join(bookDir, "script")
	if lease.ChapterFile == "" || strings.ContainsAny(lease.ChapterFile, `/\`) || !library.IsSafeSubpath(scriptDir, lease.ChapterFile) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid chapter file"))
		return
	}
	scriptPath := filepath.Join(scriptDir, lease.ChapterFile)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	addRegularFile := func(arcName, srcPath string, required bool) error {
		lst, err := os.Lstat(srcPath)
		if err != nil {
			if !required && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !lst.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular file %q", arcName)
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			return err
		}
		hdr := &tar.Header{
			Name:     arcName,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	}

	if err := addRegularFile("book.toml", tomlPath, true); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("bundle book.toml: %w", err))
		return
	}
	if err := addRegularFile("segments.json", filepath.Join(bookDir, "segments.json"), false); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("bundle segments.json: %w", err))
		return
	}
	if err := addRegularFile("lexicon.toml", filepath.Join(bookDir, "lexicon.toml"), false); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("bundle lexicon.toml: %w", err))
		return
	}
	for _, lexName := range cfg.Lexicons {
		if err := library.ValidateSlug(lexName); err != nil {
			continue
		}
		rel := lexName + ".toml"
		if !library.IsSafeSubpath(s.Cfg.LexiconsDir, rel) {
			continue
		}
		src := filepath.Join(s.Cfg.LexiconsDir, rel)
		if err := addRegularFile("lexicons/"+rel, src, false); err != nil {
			writeErr(w, http.StatusInternalServerError, fmt.Errorf("bundle lexicon %s: %w", lexName, err))
			return
		}
	}
	if err := addRegularFile("script/"+lease.ChapterFile, scriptPath, true); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("bundle script: %w", err))
		return
	}

	if err := tw.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("close tar: %w", err))
		return
	}
	if err := gz.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("close gzip: %w", err))
		return
	}

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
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
		// Spec 4.4: unknown, expired, or cancelled lease returns 409 Conflict.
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
			audioDir, derr := s.RemoteBroker.AudioOutDir(lease.Slug)
			if derr != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, derr)
				return
			}
			if err := os.MkdirAll(audioDir, 0o755); err != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			tf, terr := os.CreateTemp(audioDir, ".varrovox-remote-*.tmp.m4a")
			if terr != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, terr)
				return
			}
			tmpAudioPath = tf.Name()
			n, cerr := io.Copy(tf, part)
			closeErr := tf.Close()
			_ = part.Close()
			if cerr != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(cerr, &tooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("chapter upload exceeds limit"))
					return
				}
				writeErr(w, http.StatusBadRequest, fmt.Errorf("read audio upload: %w", cerr))
				return
			}
			if closeErr != nil {
				writeErr(w, http.StatusInternalServerError, closeErr)
				return
			}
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
