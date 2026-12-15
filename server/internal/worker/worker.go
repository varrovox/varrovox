package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ProgressFunc func(event map[string]any)

type ExtractResult struct {
	BookDir      string   `json:"book_dir"`
	Slug         string   `json:"slug"`
	SourceFormat string   `json:"source_format,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

type ExtractOpts struct {
	EPUB     string
	Slug     string
	Force    bool
	CopyEPUB bool
}

// ExternalExtractor is an optional extension on ConversionWorker supporting zero-copy EPUB extraction.
type ExternalExtractor interface {
	ExtractWithOpts(ctx context.Context, opts ExtractOpts) (*ExtractResult, error)
}

type SayResult struct {
	Phonemes   string `json:"phonemes"`
	AudioPath  string `json:"audio_path"`
	DurationMS int64  `json:"duration_ms"`
}

type ProofResult struct {
	AudioPath  string           `json:"audio_path"`
	DurationMS int64            `json:"duration_ms"`
	Entries    []map[string]any `json:"entries"`
}

type PackageResult struct {
	Artifacts map[string]string `json:"artifacts"`
}

type PackageOpts struct {
	M4B        bool
	MP3        bool
	Readaloud  bool
	M4BOutPath string
}

// ExternalPackager is an optional extension on ConversionWorker supporting direct M4B publishing.
type ExternalPackager interface {
	PackageWithOpts(ctx context.Context, slug string, opts PackageOpts, onProgress ProgressFunc) (*PackageResult, error)
}

type WorkerStatus struct {
	Running bool               `json:"running"`
	PID     int                `json:"pid,omitempty"`
	IdleSec int64              `json:"idle_sec,omitempty"`
	Mode    string             `json:"mode"`
	Remote  []RemoteWorkerInfo `json:"remote,omitempty"`
}

type SayOverride struct {
	Word    string            `json:"word"`
	IPA     map[string]string `json:"ipa,omitempty"`
	IPAStr  string            `json:"ipa_str,omitempty"`
	PH      map[string]string `json:"ph,omitempty"`
	PHStr   string            `json:"ph_str,omitempty"`
	Say     string            `json:"say,omitempty"`
	Respell string            `json:"respell,omitempty"`
	Case    bool              `json:"case,omitempty"`
}

type ImportAudioOpts struct {
	Audio    []string `json:"audio"`
	Slug     string   `json:"slug,omitempty"`
	Title    string   `json:"title,omitempty"`
	Author   string   `json:"author,omitempty"`
	Narrator string   `json:"narrator,omitempty"`
	Force    bool     `json:"force,omitempty"`
}

type AlignOpts struct {
	Book     string   `json:"book,omitempty"`
	EPUB     string   `json:"epub,omitempty"`
	Audio    []string `json:"audio,omitempty"`
	TrackIDs []string `json:"track_ids,omitempty"`
	Slug     string   `json:"slug,omitempty"`
	Narrator string   `json:"narrator,omitempty"`
	Model    string   `json:"model,omitempty"`
	Force    bool     `json:"force,omitempty"`
	CopyEPUB *bool    `json:"copy_epub,omitempty"`
	ZeroCopy bool     `json:"zero_copy,omitempty"`
	UseCache *bool    `json:"use_cache,omitempty"`
}

// ConversionWorker abstracts local Python Kokoro execution vs. remote pull-based GPU workers.
type ConversionWorker interface {
	Extract(ctx context.Context, epubPath, slug string, force bool) (*ExtractResult, error)
	ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error)
	Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error)
	Scan(ctx context.Context, slug string) (map[string]any, error)
	Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error)
	Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *SayOverride) (*SayResult, error)
	Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error)
	Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error)
	Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress ProgressFunc) (*PackageResult, error)
	Status() WorkerStatus
	Close() error
}

// LocalWorker manages a warm-on-demand `varrovox worker` subprocess over stdio JSON-RPC
// and automatically shuts it down after IdleTimeout to keep idle RAM minimal.
type LocalWorker struct {
	PythonBin   string
	RootDir     string
	BooksDir    string
	LexiconsDir string
	CacheDir    string
	IdleTimeout time.Duration

	semInit   sync.Once
	sem       chan struct{} // context-aware capacity-1 semaphore serializing RPC calls to the single GPU/TTS process
	procMu    sync.Mutex    // guards lightweight process metadata & idle timer (never held across blocking I/O)
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	scanner   *bufio.Scanner
	lastUsed  time.Time
	idleTimer *time.Timer
	inFlight  bool
	closed    bool
}

func NewLocalWorker(pythonBin, rootDir, booksDir, lexiconsDir, cacheDir string, idleTimeout time.Duration) *LocalWorker {
	if idleTimeout <= 0 {
		idleTimeout = 5 * time.Minute
	}
	w := &LocalWorker{
		PythonBin:   pythonBin,
		RootDir:     rootDir,
		BooksDir:    booksDir,
		LexiconsDir: lexiconsDir,
		CacheDir:    cacheDir,
		IdleTimeout: idleTimeout,
		sem:         make(chan struct{}, 1),
	}
	w.semInit.Do(func() {})
	return w
}

func (w *LocalWorker) getSem() chan struct{} {
	w.semInit.Do(func() {
		if w.sem == nil {
			w.sem = make(chan struct{}, 1)
		}
	})
	return w.sem
}

func (w *LocalWorker) acquire(ctx context.Context) error {
	sem := w.getSem()
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *LocalWorker) release() {
	<-w.getSem()
}

func (w *LocalWorker) Status() WorkerStatus {
	w.procMu.Lock()
	defer w.procMu.Unlock()
	st := WorkerStatus{Mode: "local"}
	if w.cmd != nil && w.cmd.Process != nil {
		st.Running = true
		st.PID = w.cmd.Process.Pid
		if !w.lastUsed.IsZero() && !w.inFlight {
			st.IdleSec = int64(time.Since(w.lastUsed).Seconds())
		}
	}
	return st
}

func (w *LocalWorker) ensureStarted(ctx context.Context) error {
	w.procMu.Lock()
	if w.closed {
		w.procMu.Unlock()
		return errors.New("worker closed")
	}
	if w.cmd != nil && w.cmd.Process != nil {
		w.procMu.Unlock()
		return nil
	}
	w.procMu.Unlock()

	// Spawn & await ready handshake WITHOUT holding procMu so /api/health & Status() never stall.
	cmd := exec.Command(w.PythonBin, "-m", "varrovox.cli", "worker")
	cmd.Dir = w.RootDir
	setProcessGroup(cmd)
	cmd.Env = append(
		os.Environ(),
		"VARROVOX_BOOKS_DIR="+w.BooksDir,
		"VARROVOX_LEXICONS_DIR="+w.LexiconsDir,
		"VARROVOX_CACHE_DIR="+w.CacheDir,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start varrovox worker (%s): %w", w.PythonBin, err)
	}

	// Forward Python worker stderr to Go logs
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			log.Printf("[varrovox-worker] %s", sc.Text())
		}
	}()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)

	type scanRes struct {
		ok   bool
		line []byte
		err  error
	}
	readyCh := make(chan scanRes, 1)
	go func() {
		ok := sc.Scan()
		var line []byte
		if ok {
			line = append([]byte(nil), sc.Bytes()...)
		}
		readyCh <- scanRes{ok: ok, line: line, err: sc.Err()}
	}()

	startTimer := time.NewTimer(60 * time.Second)
	defer startTimer.Stop()

	var sr scanRes
	select {
	case sr = <-readyCh:
	case <-ctx.Done():
		_ = stdin.Close()
		killProcessGroup(cmd)
		<-readyCh
		_ = cmd.Wait()
		return ctx.Err()
	case <-startTimer.C:
		_ = stdin.Close()
		killProcessGroup(cmd)
		<-readyCh
		_ = cmd.Wait()
		return errors.New("timed out waiting for varrovox worker ready handshake")
	}

	if !sr.ok {
		_ = stdin.Close()
		killProcessGroup(cmd)
		_ = cmd.Wait()
		return fmt.Errorf("varrovox worker exited before ready: %v", sr.err)
	}
	var ready map[string]any
	if err := json.Unmarshal(sr.line, &ready); err != nil || ready["type"] != "ready" {
		_ = stdin.Close()
		killProcessGroup(cmd)
		_ = cmd.Wait()
		return fmt.Errorf("unexpected varrovox worker handshake: %s", string(sr.line))
	}

	w.procMu.Lock()
	if w.closed {
		w.procMu.Unlock()
		_ = stdin.Close()
		killProcessGroup(cmd)
		_ = cmd.Wait()
		return errors.New("worker closed")
	}
	w.cmd = cmd
	w.stdin = stdin
	w.scanner = sc
	w.lastUsed = time.Now()
	w.procMu.Unlock()
	log.Printf("[varrovox-worker] started warm worker pid=%d", cmd.Process.Pid)
	return nil
}

// killAndReapLocked terminates and reaps the worker. Callers MUST NOT have any active
// goroutine concurrently reading from w.scanner / stdout when invoking this.
func (w *LocalWorker) killAndReapLocked() {
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
	if w.stdin != nil {
		_ = w.stdin.Close()
		w.stdin = nil
	}
	if w.cmd != nil {
		killProcessGroup(w.cmd)
		_ = w.cmd.Wait()
		w.cmd = nil
	}
	w.scanner = nil
}

func (w *LocalWorker) scheduleIdleShutdown() {
	w.procMu.Lock()
	defer w.procMu.Unlock()
	w.inFlight = false
	w.lastUsed = time.Now()
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
	if w.closed || w.cmd == nil {
		return
	}
	w.idleTimer = time.AfterFunc(w.IdleTimeout, func() {
		sem := w.getSem()
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			// An RPC is currently running; it will reschedule idle shutdown when done.
			return
		}
		w.procMu.Lock()
		if w.inFlight || w.cmd == nil || time.Since(w.lastUsed) < w.IdleTimeout {
			w.procMu.Unlock()
			return
		}
		log.Printf("[varrovox-worker] idle for %s; shutting down to free memory", w.IdleTimeout)
		stdin := w.stdin
		cmd := w.cmd
		w.stdin = nil
		w.cmd = nil
		w.scanner = nil
		w.procMu.Unlock()

		if stdin != nil {
			_, _ = io.WriteString(stdin, `{"id":"idle","cmd":"shutdown"}`+"\n")
			_ = stdin.Close()
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			killProcessGroup(cmd)
			<-done
		}
	})
}

func (w *LocalWorker) Close() error {
	// Mark closed and signal any running worker immediately so active calls unwind fast.
	w.procMu.Lock()
	w.closed = true
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
	if w.cmd != nil {
		killProcessGroup(w.cmd)
	}
	w.procMu.Unlock()

	sem := w.getSem()
	sem <- struct{}{}
	defer func() { <-sem }()

	w.procMu.Lock()
	defer w.procMu.Unlock()
	w.killAndReapLocked()
	return nil
}

func (w *LocalWorker) call(ctx context.Context, req map[string]any, onProgress ProgressFunc) (json.RawMessage, error) {
	if err := w.acquire(ctx); err != nil {
		return nil, err
	}
	defer w.release()

	if err := w.ensureStarted(ctx); err != nil {
		return nil, err
	}

	w.procMu.Lock()
	w.inFlight = true
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
	cmd := w.cmd
	stdin := w.stdin
	sc := w.scanner
	w.procMu.Unlock()
	defer w.scheduleIdleShutdown()

	reqID := uuid.NewString()
	req["id"] = reqID
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	// Cancel support: only send SIGKILL to the process group (never call cmd.Wait() here
	// while sc.Scan() is reading stdout). Always join watchDone before returning/releasing sem
	// so a late cancel can never kill a subsequent RPC's worker.
	doneWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			killProcessGroup(cmd)
		case <-doneWatch:
		}
	}()
	stopWatcher := func() {
		close(doneWatch)
		<-watchDone
	}

	if _, err := stdin.Write(append(payload, '\n')); err != nil {
		stopWatcher()
		w.procMu.Lock()
		w.killAndReapLocked()
		w.procMu.Unlock()
		return nil, fmt.Errorf("write to worker: %w", err)
	}

	for sc.Scan() {
		var msg struct {
			ID    string          `json:"id"`
			Type  string          `json:"type"`
			OK    bool            `json:"ok"`
			Data  json.RawMessage `json:"data"`
			Error string          `json:"error"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		if msg.ID != reqID {
			continue
		}
		if msg.Type == "progress" {
			if onProgress != nil {
				var ev map[string]any
				if json.Unmarshal(msg.Data, &ev) == nil {
					onProgress(ev)
				}
			}
			continue
		}
		if msg.Type == "result" {
			stopWatcher()
			// If cancellation raced right as the result arrived and killed the process,
			// ensure it gets reaped if context was cancelled.
			if ctx.Err() != nil {
				w.procMu.Lock()
				w.killAndReapLocked()
				w.procMu.Unlock()
				return nil, ctx.Err()
			}
			if !msg.OK {
				errMsg := strings.TrimSpace(msg.Error)
				if errMsg == "" {
					errMsg = "varrovox worker failed without returning an error message"
				}
				return nil, errors.New(errMsg)
			}
			return msg.Data, nil
		}
	}

	// sc.Scan() has exited, so stdout is no longer being read; safe to join watcher and reap.
	stopWatcher()
	scanErr := sc.Err()
	w.procMu.Lock()
	w.killAndReapLocked()
	w.procMu.Unlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if scanErr != nil {
		return nil, fmt.Errorf("worker read error: %w", scanErr)
	}
	return nil, errors.New("varrovox worker exited unexpectedly")
}

func (w *LocalWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*ExtractResult, error) {
	return w.ExtractWithOpts(ctx, ExtractOpts{
		EPUB:     epubPath,
		Slug:     slug,
		Force:    force,
		CopyEPUB: true,
	})
}

func (w *LocalWorker) ExtractWithOpts(ctx context.Context, opts ExtractOpts) (*ExtractResult, error) {
	raw, err := w.call(ctx, map[string]any{
		"cmd":       "extract",
		"epub":      opts.EPUB,
		"slug":      opts.Slug,
		"force":     opts.Force,
		"copy_epub": opts.CopyEPUB,
	}, nil)
	if err != nil {
		return nil, err
	}
	var res ExtractResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error) {
	req := map[string]any{
		"cmd":   "import_audio",
		"audio": opts.Audio,
		"force": opts.Force,
	}
	if opts.Slug != "" {
		req["slug"] = opts.Slug
	}
	if opts.Title != "" {
		req["title"] = opts.Title
	}
	if opts.Author != "" {
		req["author"] = opts.Author
	}
	if opts.Narrator != "" {
		req["narrator"] = opts.Narrator
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res ExtractResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error) {
	req := map[string]any{
		"cmd":   "align",
		"force": opts.Force,
	}
	if opts.Book != "" {
		req["book"] = opts.Book
	}
	if opts.EPUB != "" {
		req["epub"] = opts.EPUB
	}
	if len(opts.Audio) > 0 {
		req["audio"] = opts.Audio
	}
	if len(opts.TrackIDs) > 0 {
		req["track_ids"] = opts.TrackIDs
	}
	if opts.Slug != "" {
		req["slug"] = opts.Slug
	}
	if opts.Narrator != "" {
		req["narrator"] = opts.Narrator
	}
	if opts.Model != "" {
		req["model"] = opts.Model
	}
	if opts.CopyEPUB != nil {
		req["copy_epub"] = *opts.CopyEPUB
	}
	if opts.ZeroCopy {
		req["zero_copy"] = true
	}
	if opts.UseCache != nil {
		req["use_cache"] = *opts.UseCache
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	return res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	raw, err := w.call(ctx, map[string]any{"cmd": "scan", "book": slug}, nil)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	return res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error) {
	return w.call(ctx, map[string]any{"cmd": "prep", "book": slug}, onProgress)
}

func (w *LocalWorker) Say(ctx context.Context, slug, text string, rawFlag bool, voice, lang string, speed float64, outPath string, override *SayOverride) (*SayResult, error) {
	req := map[string]any{
		"cmd":  "say",
		"book": slug,
		"text": text,
		"raw":  rawFlag,
		"out":  outPath,
	}
	if voice != "" {
		req["voice"] = voice
	}
	if lang != "" {
		req["lang"] = lang
	}
	if speed > 0 {
		req["speed"] = speed
	}
	if override != nil && override.Word != "" {
		ov := map[string]any{"word": override.Word}
		if len(override.IPA) > 0 {
			ov["ipa"] = override.IPA
		} else if override.IPAStr != "" {
			ov["ipa"] = override.IPAStr
		}
		if len(override.PH) > 0 {
			ov["ph"] = override.PH
		} else if override.PHStr != "" {
			ov["ph"] = override.PHStr
		}
		if override.Say != "" {
			ov["say"] = override.Say
		}
		if override.Respell != "" {
			ov["respell"] = override.Respell
		}
		if override.Case {
			ov["case"] = true
		}
		req["override"] = ov
	}
	raw, err := w.call(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	var res SayResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error) {
	raw, err := w.call(ctx, map[string]any{
		"cmd":     "proof",
		"book":    slug,
		"compare": compare,
		"out":     outPath,
	}, nil)
	if err != nil {
		return nil, err
	}
	var res ProofResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	req := map[string]any{"cmd": "render", "book": slug}
	if len(only) > 0 {
		req["only"] = only
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	return res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress ProgressFunc) (*PackageResult, error) {
	return w.PackageWithOpts(ctx, slug, PackageOpts{
		M4B:       m4b,
		MP3:       mp3,
		Readaloud: readaloud,
	}, onProgress)
}

func (w *LocalWorker) PackageWithOpts(ctx context.Context, slug string, opts PackageOpts, onProgress ProgressFunc) (*PackageResult, error) {
	req := map[string]any{
		"cmd":       "package",
		"book":      slug,
		"m4b":       opts.M4B,
		"mp3":       opts.MP3,
		"readaloud": opts.Readaloud,
	}
	if strings.TrimSpace(opts.M4BOutPath) != "" {
		req["m4b_out_path"] = strings.TrimSpace(opts.M4BOutPath)
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res PackageResult
	return &res, json.Unmarshal(raw, &res)
}
