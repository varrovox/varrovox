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

	"github.com/varrovox/varrovox/server/internal/model"
)

type ProgressFunc func(event map[string]any)

type ExtractResult struct {
	BookDir      string   `json:"book_dir"`
	Slug         string   `json:"slug"`
	SourceFormat string   `json:"source_format,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

type ExtractOpts struct {
	EPUB     string `json:"epub"`
	Slug     string `json:"slug"`
	Force    bool   `json:"force"`
	CopyEPUB bool   `json:"copy_epub"`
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
	M4B        bool   `json:"m4b"`
	MP3        bool   `json:"mp3"`
	Readaloud  bool   `json:"readaloud"`
	M4BOutPath string `json:"m4b_out_path,omitempty"`
}

type WorkerStatus struct {
	Running bool               `json:"running"`
	PID     int                `json:"pid,omitempty"`
	IdleSec int64              `json:"idle_sec,omitempty"`
	Mode    string             `json:"mode"`
	Remote  []RemoteWorkerInfo `json:"remote,omitempty"`
}

type ImportAudioOpts struct {
	Audio    []string `json:"audio"`
	Slug     string   `json:"slug,omitempty"`
	Title    string   `json:"title,omitempty"`
	Author   string   `json:"author,omitempty"`
	Narrator string   `json:"narrator,omitempty"`
	Force    bool     `json:"force"`
}

type AlignOpts struct {
	Book     string   `json:"book,omitempty"`
	EPUB     string   `json:"epub,omitempty"`
	Audio    []string `json:"audio,omitempty"`
	TrackIDs []string `json:"track_ids,omitempty"`
	Slug     string   `json:"slug,omitempty"`
	Narrator string   `json:"narrator,omitempty"`
	Model    string   `json:"model,omitempty"`
	Force    bool     `json:"force"`
	CopyEPUB *bool    `json:"copy_epub,omitempty"`
	ZeroCopy bool     `json:"zero_copy,omitempty"`
	UseCache *bool    `json:"use_cache,omitempty"`
}

// ConversionWorker abstracts local Python Kokoro execution vs. remote pull-based GPU workers.
type ConversionWorker interface {
	Extract(ctx context.Context, epubPath, slug string, force bool) (*ExtractResult, error)
	ExtractWithOpts(ctx context.Context, opts ExtractOpts) (*ExtractResult, error)
	ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error)
	Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error)
	Scan(ctx context.Context, slug string) (map[string]any, error)
	Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error)
	Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*SayResult, error)
	Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error)
	Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error)
	Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress ProgressFunc) (*PackageResult, error)
	PackageWithOpts(ctx context.Context, slug string, opts PackageOpts, onProgress ProgressFunc) (*PackageResult, error)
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
	return &LocalWorker{
		PythonBin:   pythonBin,
		RootDir:     rootDir,
		BooksDir:    booksDir,
		LexiconsDir: lexiconsDir,
		CacheDir:    cacheDir,
		IdleTimeout: idleTimeout,
		sem:         make(chan struct{}, 1),
	}
}

// LocalAvailable reports whether the configured Python executable exists on this host.
func (w *LocalWorker) LocalAvailable() bool {
	if w == nil || strings.TrimSpace(w.PythonBin) == "" {
		return false
	}
	_, err := exec.LookPath(w.PythonBin)
	return err == nil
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
	cmd.Env = sanitizedWorkerEnv(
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

type rpcRequest interface {
	setID(string)
}

type rpcHeader struct {
	ID  string `json:"id"`
	Cmd string `json:"cmd"`
}

func (h *rpcHeader) setID(id string) { h.ID = id }

func (w *LocalWorker) call(ctx context.Context, req rpcRequest, onProgress ProgressFunc) (json.RawMessage, error) {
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
	req.setID(reqID)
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
				if isFatalAcceleratorError(errMsg) {
					log.Printf("[varrovox-worker] recycling worker after fatal accelerator error: %s", errMsg)
					w.procMu.Lock()
					w.killAndReapLocked()
					w.procMu.Unlock()
				}
				return nil, errors.New(errMsg)
			}
			return msg.Data, nil
		}
	}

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
	req := &struct {
		rpcHeader
		ExtractOpts
	}{
		rpcHeader:   rpcHeader{Cmd: "extract"},
		ExtractOpts: opts,
	}
	raw, err := w.call(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	var res ExtractResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error) {
	req := &struct {
		rpcHeader
		ImportAudioOpts
	}{
		rpcHeader:       rpcHeader{Cmd: "import_audio"},
		ImportAudioOpts: opts,
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res ExtractResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error) {
	req := &struct {
		rpcHeader
		AlignOpts
	}{
		rpcHeader: rpcHeader{Cmd: "align"},
		AlignOpts: opts,
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	return res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	req := &struct {
		rpcHeader
		Book string `json:"book"`
	}{
		rpcHeader: rpcHeader{Cmd: "scan"},
		Book:      slug,
	}
	raw, err := w.call(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	return res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error) {
	req := &struct {
		rpcHeader
		Book string `json:"book"`
	}{
		rpcHeader: rpcHeader{Cmd: "prep"},
		Book:      slug,
	}
	return w.call(ctx, req, onProgress)
}

type sayOverrideWire struct {
	Word    string `json:"word"`
	IPA     any    `json:"ipa,omitempty"`
	PH      any    `json:"ph,omitempty"`
	Say     string `json:"say,omitempty"`
	Respell string `json:"respell,omitempty"`
	Case    bool   `json:"case,omitempty"`
}

func buildSayOverrideWire(ov *model.LexiconEntry) *sayOverrideWire {
	if ov == nil || ov.Word == "" {
		return nil
	}
	w := &sayOverrideWire{
		Word:    ov.Word,
		Say:     ov.Say,
		Respell: ov.Respell,
		Case:    ov.Case,
	}
	if len(ov.IPA) > 0 {
		w.IPA = ov.IPA
	} else if ov.IPAStr != "" {
		w.IPA = ov.IPAStr
	}
	if len(ov.PH) > 0 {
		w.PH = ov.PH
	} else if ov.PHStr != "" {
		w.PH = ov.PHStr
	}
	return w
}

func (w *LocalWorker) Say(ctx context.Context, slug, text string, rawFlag bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*SayResult, error) {
	req := &struct {
		rpcHeader
		Book     string           `json:"book"`
		Text     string           `json:"text"`
		Raw      bool             `json:"raw"`
		Out      string           `json:"out"`
		Voice    string           `json:"voice,omitempty"`
		Lang     string           `json:"lang,omitempty"`
		Speed    float64          `json:"speed,omitempty"`
		Override *sayOverrideWire `json:"override,omitempty"`
	}{
		rpcHeader: rpcHeader{Cmd: "say"},
		Book:      slug,
		Text:      text,
		Raw:       rawFlag,
		Out:       outPath,
		Voice:     voice,
		Lang:      lang,
		Override:  buildSayOverrideWire(override),
	}
	if speed > 0 {
		req.Speed = speed
	}
	raw, err := w.call(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	var res SayResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error) {
	req := &struct {
		rpcHeader
		Book    string `json:"book"`
		Compare bool   `json:"compare"`
		Out     string `json:"out"`
	}{
		rpcHeader: rpcHeader{Cmd: "proof"},
		Book:      slug,
		Compare:   compare,
		Out:       outPath,
	}
	raw, err := w.call(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	var res ProofResult
	return &res, json.Unmarshal(raw, &res)
}

func (w *LocalWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	req := &struct {
		rpcHeader
		Book string `json:"book"`
		Only []int  `json:"only,omitempty"`
	}{
		rpcHeader: rpcHeader{Cmd: "render"},
		Book:      slug,
		Only:      only,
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
	opts.M4BOutPath = strings.TrimSpace(opts.M4BOutPath)
	req := &struct {
		rpcHeader
		Book string `json:"book"`
		PackageOpts
	}{
		rpcHeader:   rpcHeader{Cmd: "package"},
		Book:        slug,
		PackageOpts: opts,
	}
	raw, err := w.call(ctx, req, onProgress)
	if err != nil {
		return nil, err
	}
	var res PackageResult
	return &res, json.Unmarshal(raw, &res)
}

// isFatalAcceleratorError reports whether a worker RPC error indicates a GPU/accelerator runtime
// failure (such as Intel Level Zero / i915 OOM, CUDA assert/OOM, or MPS OOM) that may leave the
// driver context wedged until the warm Python subprocess is recycled.
func isFatalAcceleratorError(errMsg string) bool {
	lower := strings.ToLower(errMsg)
	for _, marker := range []string{
		"level_zero",
		"ur_result_error_",
		"ze_result_error_",
		"pi_error_",
		"xpu out of memory",
		"xpu error",
		"cuda error:",
		"cuda out of memory",
		"cublas_status_",
		"cudnn_status_",
		"mps backend out of memory",
		"mtlcommandbuffer",
		"[metal]",
		"metal::",
		"command buffer execution failed",
		"outofmemoryerror",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

var workerRedactedEnvKeys = map[string]bool{
	"VARROVOX_WORKER_TOKEN": true,
	"E2A_WORKER_TOKEN":      true,
	"VARROVOX_LLM_API_KEY":  true,
	"E2A_LLM_API_KEY":       true,
	"ANTHROPIC_API_KEY":     true,
	"OPENAI_API_KEY":        true,
	"VARROVOX_CF_ACCESS_AUD": true,
	"E2A_CF_ACCESS_AUD":      true,
}

func sanitizedWorkerEnv(base []string, extra ...string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && workerRedactedEnvKeys[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}
