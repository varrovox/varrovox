package worker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
)

// BuildBundle packs the regular book config, lexicons, segments, and leased chapter script
// into an in-memory .tar.gz archive for a remote worker.
func (b *RemoteBroker) BuildBundle(lease *LeaseSnapshot) ([]byte, error) {
	if lease == nil {
		return nil, fmt.Errorf("%w: missing lease", ErrInvalidBundle)
	}
	if err := fsutil.ValidateSlug(lease.Slug); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}
	bookDir := filepath.Join(b.booksDir, lease.Slug)
	tomlPath := filepath.Join(bookDir, "book.toml")
	cfg, err := library.ReadBookToml(tomlPath)
	if err != nil {
		return nil, fmt.Errorf("read book.toml: %w", err)
	}

	scriptDir := filepath.Join(bookDir, "script")
	if lease.ChapterFile == "" || strings.ContainsAny(lease.ChapterFile, `/\`) || !fsutil.IsSafeSubpath(scriptDir, lease.ChapterFile) {
		return nil, fmt.Errorf("%w: invalid chapter file", ErrInvalidBundle)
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
		return nil, fmt.Errorf("bundle book.toml: %w", err)
	}
	if err := addRegularFile("segments.json", filepath.Join(bookDir, "segments.json"), false); err != nil {
		return nil, fmt.Errorf("bundle segments.json: %w", err)
	}
	if err := addRegularFile("lexicon.toml", filepath.Join(bookDir, "lexicon.toml"), false); err != nil {
		return nil, fmt.Errorf("bundle lexicon.toml: %w", err)
	}
	if b.lexiconsDir != "" {
		for _, lexName := range cfg.Lexicons {
			if err := fsutil.ValidateSlug(lexName); err != nil {
				continue
			}
			rel := lexName + ".toml"
			if !fsutil.IsSafeSubpath(b.lexiconsDir, rel) {
				continue
			}
			src := filepath.Join(b.lexiconsDir, rel)
			if err := addRegularFile("lexicons/"+rel, src, false); err != nil {
				return nil, fmt.Errorf("bundle lexicon %s: %w", lexName, err)
			}
		}
	}
	if err := addRegularFile("script/"+lease.ChapterFile, scriptPath, true); err != nil {
		return nil, fmt.Errorf("bundle script: %w", err)
	}

	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("close gzip: %w", err)
	}
	return buf.Bytes(), nil
}

// StageAudioUpload streams an uploaded chapter M4A into a temporary file inside the book's
// out/audio directory so CommitResult can atomically rename it on the same filesystem.
func (b *RemoteBroker) StageAudioUpload(slug string, r io.Reader) (string, int64, error) {
	audioDir, err := b.AudioOutDir(slug)
	if err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return "", 0, err
	}
	tf, err := os.CreateTemp(audioDir, ".varrovox-remote-*.tmp.m4a")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tf.Name()
	n, copyErr := io.Copy(tf, r)
	closeErr := tf.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, &UploadReadError{Err: copyErr}
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, closeErr
	}
	return tmpPath, n, nil
}

// CommitResult atomically installs the uploaded chapter M4A (strictly at the server-derived path),
// removes any stale WAVs for that chapter, atomically merges alignment.json, fires chapter_done,
// and resolves RenderChapter.
func (b *RemoteBroker) CommitResult(leaseID, workerID, tmpM4APath string, meta ChapterUploadMeta) error {
	snap, err := b.GetActiveLease(leaseID, workerID)
	if err != nil {
		if errors.Is(err, ErrLeaseNotFound) {
			return ErrLeaseConflict
		}
		return err
	}

	bookMu := b.lockBook(snap.Slug)
	bookMu.Lock()
	bookUnlocked := false
	defer func() {
		if !bookUnlocked {
			bookMu.Unlock()
		}
	}()

	// Re-verify lease atomically under b.mu and mark Committing so lease expiry cannot race disk writes.
	b.mu.Lock()
	now := b.now()
	lease, ok := b.leases[leaseID]
	if !ok || lease.Done || lease.Cancelled || lease.Committing || !now.Before(lease.ExpiresAt) {
		b.mu.Unlock()
		return ErrLeaseConflict
	}
	if workerID == "" || lease.WorkerID != workerID {
		b.mu.Unlock()
		return ErrWorkerMismatch
	}
	commitCh := make(chan struct{})
	lease.Committing = true
	lease.commitDone = commitCh
	b.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			b.mu.Lock()
			lease.Committing = false
			if lease.commitDone == commitCh {
				lease.commitDone = nil
			}
			b.mu.Unlock()
			close(commitCh)
		}
	}()

	bookDir := filepath.Join(b.booksDir, lease.Slug)
	cfg, err := library.ReadBookToml(filepath.Join(bookDir, "book.toml"))
	if err != nil {
		return fmt.Errorf("read book.toml: %w", err)
	}

	// Strictly re-derive audio path from server lease record (never from client meta or filename).
	audioDir := filepath.Join(bookDir, "out", "audio")
	audioFileName := lease.Stem + ".m4a"
	if !fsutil.IsSafeSubpath(audioDir, audioFileName) {
		return fmt.Errorf("unsafe derived audio path %q", audioFileName)
	}
	dstM4A := filepath.Join(audioDir, audioFileName)
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return fmt.Errorf("mkdir out/audio: %w", err)
	}
	if err := os.Rename(tmpM4APath, dstM4A); err != nil {
		return fmt.Errorf("commit chapter m4a: %w", err)
	}

	// Remove stale WAVs from earlier local renders so package.py picks the fresh M4A.
	wavDir := filepath.Join(bookDir, "out", "wav")
	_ = os.Remove(filepath.Join(wavDir, lease.Stem+".wav"))
	_ = os.Remove(filepath.Join(wavDir, fmt.Sprintf("%02d.wav", lease.Chapter)))

	segments := make([]library.AlignmentSegment, len(meta.Segments))
	for i, seg := range meta.Segments {
		if seg.StartMS < 0 {
			seg.StartMS = 0
		}
		if seg.EndMS < seg.StartMS {
			seg.EndMS = seg.StartMS
		}
		if meta.DurationMS > 0 {
			if seg.StartMS > meta.DurationMS {
				seg.StartMS = meta.DurationMS
			}
			if seg.EndMS > meta.DurationMS {
				seg.EndMS = meta.DurationMS
			}
		}
		segments[i] = seg
	}

	chapterRec := map[string]any{
		"index":           lease.Chapter,
		"title":           lease.Title,
		"file":            lease.ChapterFile,
		"stem":            lease.Stem,
		"audio":           "audio/" + audioFileName,
		"wav_duration_ms": meta.WavDurationMS,
		"duration_ms":     meta.DurationMS,
		"segments":        segments,
	}
	alignPath := filepath.Join(bookDir, "out", "alignment.json")
	if err := mergeAndWriteAlignment(alignPath, cfg, lease.ChapterFile, chapterRec); err != nil {
		return fmt.Errorf("merge alignment.json: %w", err)
	}
	bookMu.Unlock()
	bookUnlocked = true

	b.mu.Lock()
	doneNow := b.now()
	lease.Committing = false
	if lease.commitDone == commitCh {
		lease.commitDone = nil
	}
	b.teardownLeaseLocked(lease, doneNow, false, false)
	if w, ok := b.workers[lease.WorkerID]; ok {
		w.LastSeen = doneNow
	}
	onProgress := lease.OnProgress
	cb, workerSnap := b.prepareWorkerNotifyLocked(doneNow)
	b.mu.Unlock()
	committed = true
	close(commitCh)

	if cb != nil {
		cb(workerSnap)
	}

	// Emit chapter_done synchronously before unblocking RenderChapter so jobs never races
	// with a callback after Render() returns.
	lease.progressMu.Lock()
	if !lease.progressClosed && onProgress != nil {
		onProgress(map[string]any{
			"event":         "chapter_done",
			"chapter":       float64(lease.Chapter),
			"total":         float64(1),
			"title":         lease.Title,
			"audio":         "audio/" + audioFileName,
			"duration_ms":   float64(meta.DurationMS),
			"segments":      float64(len(segments)),
			"wall_s":        meta.WallS,
			"chunks_new":    float64(meta.ChunksNew),
			"chunks_cached": float64(meta.ChunksCached),
			"worker_id":     lease.WorkerID,
			"worker_name":   lease.WorkerName,
		})
	}
	lease.progressClosed = true
	lease.progressMu.Unlock()

	audioS := float64(meta.DurationMS) / 1000.0
	realtimeX := 0.0
	if meta.WallS > 0 {
		realtimeX = math.Round((audioS/meta.WallS)*10) / 10
	}
	summary := map[string]any{
		"event":      "render_done",
		"chapters":   1,
		"audio_s":    math.Round(audioS*100) / 100,
		"wall_s":     math.Round(meta.WallS*100) / 100,
		"realtime_x": realtimeX,
		"alignment":  alignPath,
		"remote":     true,
		"worker":     lease.WorkerName,
	}
	lease.doneCh <- leaseOutcome{Result: summary}
	return nil
}

// mergeAndWriteAlignment mirrors varrovox/render.py's _merge_and_write_alignment atomically.
func mergeAndWriteAlignment(alignPath string, cfg library.BookConfig, updatedFile string, updatedRec map[string]any) error {
	unlock, err := lockAlignmentFile(filepath.Dir(alignPath))
	if err != nil {
		return fmt.Errorf("lock alignment.json: %w", err)
	}
	defer unlock()

	existingByFile := map[string]map[string]any{}
	if raw, err := os.ReadFile(alignPath); err == nil {
		var old struct {
			Chapters []map[string]any `json:"chapters"`
		}
		if json.Unmarshal(raw, &old) == nil {
			for _, ch := range old.Chapters {
				if fname, ok := ch["file"].(string); ok && fname != "" {
					existingByFile[fname] = ch
				}
			}
		}
	}

	existingByFile[updatedFile] = updatedRec

	ordered := make([]map[string]any, 0, len(cfg.Chapters))
	for idx, ch := range cfg.Chapters {
		rec, ok := existingByFile[ch.File]
		if !ok {
			continue
		}
		copied := make(map[string]any, len(rec)+2)
		for k, v := range rec {
			copied[k] = v
		}
		copied["index"] = idx + 1
		copied["title"] = ch.Title
		ordered = append(ordered, copied)
	}

	speed := cfg.Speed
	if speed <= 0 {
		speed = 1.0
	}
	doc := map[string]any{
		"version":     1,
		"sample_rate": kokoroSampleRate,
		"voice":       cfg.Voice,
		"lang":        cfg.Lang,
		"speed":       speed,
		"chapters":    ordered,
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return fsutil.AtomicWriteFile(alignPath, encoded)
}
