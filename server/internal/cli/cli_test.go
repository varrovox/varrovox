package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/cli"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

// inMemoryTransport routes HTTP requests directly to an http.Handler with no TCP sockets
// so tests remain 100% sandbox-compatible.
type inMemoryTransport struct {
	handler        http.Handler
	mu             sync.Mutex
	afterRoundTrip func(req *http.Request)
}

func (t *inMemoryTransport) setAfterRoundTrip(fn func(req *http.Request)) {
	t.mu.Lock()
	t.afterRoundTrip = fn
	t.mu.Unlock()
}

func (t *inMemoryTransport) notifyAfter(req *http.Request) {
	t.mu.Lock()
	fn := t.afterRoundTrip
	t.mu.Unlock()
	if fn != nil {
		fn(req)
	}
}

func (t *inMemoryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/api/events" {
		pr, pw := io.Pipe()
		rw := newPipeResponseWriter(pw)
		go func() {
			defer pw.Close()
			t.handler.ServeHTTP(rw, req)
		}()
		<-rw.headersReady
		t.notifyAfter(req)
		return &http.Response{
			StatusCode: rw.status,
			Header:     rw.header.Clone(),
			Body:       pr,
			Request:    req,
		}, nil
	}
	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	t.notifyAfter(req)
	return resp, nil
}

type pipeResponseWriter struct {
	header       http.Header
	status       int
	pw           *io.PipeWriter
	headersReady chan struct{}
	wroteHeader  bool
}

func newPipeResponseWriter(pw *io.PipeWriter) *pipeResponseWriter {
	return &pipeResponseWriter{
		header:       make(http.Header),
		status:       http.StatusOK,
		pw:           pw,
		headersReady: make(chan struct{}),
	}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }
func (w *pipeResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
		close(w.headersReady)
	}
}
func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.pw.Write(p)
}
func (w *pipeResponseWriter) Flush() {}

type nopWorker struct{}

func (n *nopWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: slug}, nil
}
func (n *nopWorker) ExtractWithOpts(ctx context.Context, opts worker.ExtractOpts) (*worker.ExtractResult, error) {
	return n.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}
func (n *nopWorker) ImportAudio(ctx context.Context, opts worker.ImportAudioOpts, onProgress worker.ProgressFunc) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: opts.Slug}, nil
}
func (n *nopWorker) Align(ctx context.Context, opts worker.AlignOpts, onProgress worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (n *nopWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	return map[string]any{"unknowns": []any{}}, nil
}
func (n *nopWorker) Prep(ctx context.Context, slug string, onProgress worker.ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (n *nopWorker) Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*worker.SayResult, error) {
	return &worker.SayResult{AudioPath: outPath}, nil
}
func (n *nopWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*worker.ProofResult, error) {
	return &worker.ProofResult{AudioPath: outPath}, nil
}
func (n *nopWorker) Render(ctx context.Context, slug string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (n *nopWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{}, nil
}
func (n *nopWorker) PackageWithOpts(ctx context.Context, slug string, opts worker.PackageOpts, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{}, nil
}
func (n *nopWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Running: false, Mode: "local"} }
func (n *nopWorker) Close() error                { return nil }

func seedCLIBook(t *testing.T, booksDir, slug, title, author, tagsTOML string, rendered bool) {
	t.Helper()
	bookDir := filepath.Join(booksDir, slug)
	for _, p := range []string{
		filepath.Join(bookDir, "source"),
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tomlBody := `title = "` + title + `"
author = "` + author + `"
voice = "bm_lewis"
lang = "b"
speed = 1.0
` + tagsTOML + `
[[chapters]]
title = "Chapter 1"
file = "01-ch1.md"
`
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBody), 0o644)
	chMD := "# [p001-s0001] Chapter One.\n\n[p001-s0002] Hello Kazan.\n"
	_ = os.WriteFile(filepath.Join(bookDir, "source", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
	if rendered {
		_ = os.WriteFile(filepath.Join(bookDir, "out", "audio", "01-ch1.m4a"), []byte("1234567890"), 0o644)
		_ = os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), []byte(`{
			"version": 1, "sample_rate": 24000, "voice": "bm_lewis", "lang": "b", "speed": 1.0,
			"chapters": [{"index":1,"title":"Chapter 1","file":"01-ch1.md","stem":"01-ch1","audio":"audio/01-ch1.m4a","duration_ms":3000,"segments":[]}]
		}`), 0o644)
	}
}

func setupTestEnv(t *testing.T) (*api.Server, *db.DB, *events.Hub, *http.Client, string, string) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)

	seedCLIBook(t, booksDir, "unsouled", "Unsouled", "Will Wight", `tags = ["fantasy"]`, true)
	seedCLIBook(t, booksDir, "soulsmith", "Soulsmith", "Will Wight", `tags = ["fantasy", "kids"]`, false)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		CacheDir:        filepath.Join(root, "cache"),
		AuthMode:        "proxy",
		ProxyUserHeader: "Cf-Access-Authenticated-User-Email",
		AdminUsers:      []string{"admin@family.test"},
		TrustedProxies:  []string{"192.0.2.0/24"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	fw := &nopWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	t.Cleanup(func() { jm.Close() })
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	t.Cleanup(srv.Close)

	if _, err := database.EnsureUser("admin@family.test", "Admin", "admin", nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureUser("kid@family.test", "Leo", "reader", []string{"kids"}, false); err != nil {
		t.Fatal(err)
	}
	_, writeTok, err := database.CreateAPIToken("admin@family.test", "CLI Write", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	_, readTok, err := database.CreateAPIToken("admin@family.test", "CLI Read", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: &inMemoryTransport{handler: srv.Handler()}}
	return srv, database, hub, hc, writeTok, readTok
}

func runCLIWithContext(ctx context.Context, t *testing.T, hc *http.Client, cfgPath string, stdin string, argv ...string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	app := &cli.App{
		In:         strings.NewReader(stdin),
		Out:        &out,
		Err:        &errBuf,
		IsTTY:      false,
		ConfigPath: cfgPath,
		HTTPClient: hc,
		Getenv:     func(string) string { return "" },
	}
	code := app.Run(ctx, argv)
	return code, out.String(), errBuf.String()
}

func runCLI(t *testing.T, hc *http.Client, cfgPath string, stdin string, argv ...string) (int, string, string) {
	t.Helper()
	return runCLIWithContext(context.Background(), t, hc, cfgPath, stdin, argv...)
}

func TestInterspersedFlagsAndConfigPrecedence(t *testing.T) {
	fs := cli.NewFlagSet("test")
	var into string
	var tags []string
	var flagBool bool
	fs.String(&into, "into", "", "", "")
	fs.StringSlice(&tags, "tag", "t", "")
	fs.Bool(&flagBool, "flag", "", false, "")

	// Flags after positional args, repeatable flags, and "--" stop
	if err := fs.Parse([]string{"from-slug", "--into", "to-slug", "-t", "a", "--tag=b", "--flag", "--", "--not-a-flag"}); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if into != "to-slug" || !flagBool || len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Fatalf("unexpected parsed values: into=%q flag=%v tags=%v", into, flagBool, tags)
	}
	if got := fs.Args(); len(got) != 2 || got[0] != "from-slug" || got[1] != "--not-a-flag" {
		t.Fatalf("unexpected positional args: %v", got)
	}

	// Config init via stdin, 0600 permissions, redaction, and precedence
	cfgPath := filepath.Join(t.TempDir(), "varrovox", "config.toml")
	code, out, errOut := runCLI(t, nil, cfgPath, "vv_super_secret_token_1234567890\n",
		"config", "init", "--profile", "home", "--url", "https://books.example.com", "--token-stdin", "--cf-client-secret", "cf-sec")
	if code != cli.ExitOK {
		t.Fatalf("config init failed: code=%d err=%s", code, errOut)
	}
	if strings.Contains(out, "super_secret_token") || strings.Contains(out, "cf-sec") {
		t.Fatalf("config init must redact secrets in output: %s", out)
	}
	st, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.toml mode 0600, got %o", st.Mode().Perm())
	}

	// Precedence: flag > env > profile
	resolved, err := cli.ResolveConfig(cfgPath, cli.GlobalOpts{URL: "http://flag.local"}, func(k string) string {
		if k == "VARROVOX_URL" {
			return "http://env.local"
		}
		if k == "VARROVOX_TOKEN" {
			return "vv_from_env"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.URL != "http://flag.local" || resolved.Token != "vv_from_env" {
		t.Fatalf("precedence broken: %+v", resolved)
	}
}

func TestCLIEndToEndWorkflowsAndSafetyRails(t *testing.T) {
	_, database, hub, hc, writeTok, readTok := setupTestEnv(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := cli.SaveConfigFile(cfgPath, cli.ConfigFile{
		DefaultProfile: "test",
		Profiles: map[string]cli.Profile{
			"test": {URL: "http://varrovox.test", Token: writeTok},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. whoami
	code, out, errOut := runCLI(t, hc, cfgPath, "", "whoami")
	if code != cli.ExitOK || !strings.Contains(out, `"token_scope": "write"`) {
		t.Fatalf("whoami failed: code=%d out=%s err=%s", code, out, errOut)
	}

	// 2. books list with derived --audio-source none, --fields, and flags AFTER subcommand
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "list", "--audio-source", "none", "--fields", "slug,audio_source")
	if code != cli.ExitOK {
		t.Fatalf("books list failed: code=%d err=%s", code, errOut)
	}
	var books []map[string]any
	if err := json.Unmarshal([]byte(out), &books); err != nil || len(books) != 1 || books[0]["slug"] != "soulsmith" || books[0]["audio_source"] != "none" {
		t.Fatalf("unexpected books list output: %s", out)
	}
	if _, hasTitle := books[0]["title"]; hasTitle {
		t.Fatalf("--fields should have excluded title: %s", out)
	}

	// 3. Read-only token gets ExitAuth (3) on mutation
	code, _, _ = runCLI(t, hc, cfgPath, "", "series", "create", "Cradle", "--token", readTok)
	if code != cli.ExitAuth {
		t.Fatalf("expected ExitAuth (3) for read-only token mutation, got %d", code)
	}

	// 4. series ensure (idempotent), set-books, merge direction
	code, out, errOut = runCLI(t, hc, cfgPath, "", "series", "ensure", "Cradle")
	if code != cli.ExitOK || !strings.Contains(out, `"created": true`) {
		t.Fatalf("series ensure #1 failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "series", "ensure", "Cradle")
	if code != cli.ExitOK || !strings.Contains(out, `"created": false`) {
		t.Fatalf("series ensure #2 should reuse existing: code=%d out=%s err=%s", code, out, errOut)
	}
	code, _, errOut = runCLI(t, hc, cfgPath, "", "series", "set-books", "cradle", "unsouled:1", "soulsmith:2")
	if code != cli.ExitOK {
		t.Fatalf("series set-books failed: code=%d err=%s", code, errOut)
	}
	// Merge direction: from -> into keeps target
	code, _, errOut = runCLI(t, hc, cfgPath, "", "series", "create", "Cradle Dup")
	if code != cli.ExitOK {
		t.Fatalf("series create dup failed: %d %s", code, errOut)
	}
	code, _, errOut = runCLI(t, hc, cfgPath, "", "series", "merge", "cradle-dup", "--into", "cradle")
	if code != cli.ExitOK {
		t.Fatalf("series merge failed: code=%d err=%s", code, errOut)
	}
	if code, _, _ = runCLI(t, hc, cfgPath, "", "series", "get", "cradle-dup"); code != cli.ExitNotFound {
		t.Fatalf("expected merged source series to be deleted (ExitNotFound 4), got %d", code)
	}

	// 5. lexicon set/remove preserves other entries & clears dialect map when setting flat IPA
	code, _, errOut = runCLI(t, hc, cfgPath, "", "lexicon", "set", "unsouled", "Kazan", "--ipa", "b=kəˈzɑːn,a=kəˈzæn")
	if code != cli.ExitOK {
		t.Fatalf("lexicon set #1 failed: %d %s", code, errOut)
	}
	code, _, errOut = runCLI(t, hc, cfgPath, "", "lexicon", "set", "unsouled", "Lindon", "--respell", "LIN-dun")
	if code != cli.ExitOK {
		t.Fatalf("lexicon set #2 failed: %d %s", code, errOut)
	}
	// Update Kazan to flat IPA -> must clear dialect map while preserving Lindon
	code, _, errOut = runCLI(t, hc, cfgPath, "", "lexicon", "set", "unsouled", "kazan", "--ipa", "kəˈzɑːn")
	if code != cli.ExitOK {
		t.Fatalf("lexicon set #3 failed: %d %s", code, errOut)
	}
	code, out, _ = runCLI(t, hc, cfgPath, "", "lexicon", "get", "unsouled")
	if code != cli.ExitOK || !strings.Contains(out, `"Lindon"`) || !strings.Contains(out, `"ipa_str": "kəˈzɑːn"`) || strings.Contains(out, `"b":`) {
		t.Fatalf("lexicon merge/clear failed: %s", out)
	}
	// Shared lexicon created cleanly from 404
	code, _, errOut = runCLI(t, hc, cfgPath, "", "lexicon", "set", "--shared", "cradle-terms", "Sacred", "--respell", "SAY-krid")
	if code != cli.ExitOK {
		t.Fatalf("lexicon set --shared new failed: %d %s", code, errOut)
	}

	// 6. users upsert preserves kid's allowed_tags when --tags is omitted!
	code, _, errOut = runCLI(t, hc, cfgPath, "", "users", "upsert", "kid@family.test", "--name", "Leo Jr")
	if code != cli.ExitOK {
		t.Fatalf("users upsert failed: %d %s", code, errOut)
	}
	kidRow, err := database.GetUser("kid@family.test")
	if err != nil || kidRow == nil || kidRow.DisplayName != "Leo Jr" || len(kidRow.AllowedTags) != 1 || kidRow.AllowedTags[0] != "kids" {
		t.Fatalf("users upsert wiped allowed_tags or role! got %+v err=%v", kidRow, err)
	}

	// 7. vv api strictly blocks absolute/protocol-relative URLs (prevents credential exfiltration)
	for _, bad := range []string{"https://evil.example/steal", "//evil.example/steal", "http://varrovox.test/api/books"} {
		code, _, _ = runCLI(t, hc, cfgPath, "", "api", "GET", bad)
		if code != cli.ExitUsage {
			t.Fatalf("vv api must reject %q with ExitUsage (2), got %d", bad, code)
		}
	}

	// 8. jobs watch handles >100 KiB SSE payload without bufio.Scanner crash & maps "failed" -> ExitJobFailed (6).
	// Keep DB status="running" while publishing the >100 KiB completion event ONLY via SSE after both
	// /api/events subscription and the initial GET /api/jobs/job-big check complete, so the test always
	// exercises the large SSE reader path and can never false-pass via DB polling.
	bigBlob := strings.Repeat("A", 120*1024)
	bigResult := `{"blob":"` + bigBlob + `"}`
	_ = database.CreateJob(db.JobRow{ID: "job-big", BookSlug: "unsouled", Kind: "scan", Status: "running"})
	doneRow := db.JobRow{ID: "job-big", BookSlug: "unsouled", Kind: "scan", Status: "done", ProgressPct: 100, ResultJSON: bigResult}

	transport := hc.Transport.(*inMemoryTransport)
	sseSubscribed := make(chan struct{}, 1)
	initialGetDone := make(chan struct{}, 1)
	transport.setAfterRoundTrip(func(req *http.Request) {
		switch req.URL.Path {
		case "/api/events":
			select {
			case sseSubscribed <- struct{}{}:
			default:
			}
		case "/api/jobs/job-big":
			select {
			case initialGetDone <- struct{}{}:
			default:
			}
		}
	})

	watchCtx, cancelWatch := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWatch()
	pubDone := make(chan error, 1)
	go func() {
		select {
		case <-sseSubscribed:
		case <-watchCtx.Done():
			pubDone <- fmt.Errorf("timed out waiting for /api/events subscription")
			return
		}
		select {
		case <-initialGetDone:
		case <-watchCtx.Done():
			pubDone <- fmt.Errorf("timed out waiting for initial GET /api/jobs/job-big")
			return
		}
		hub.Publish("job_updated", doneRow)
		pubDone <- nil
	}()
	code, out, errOut = runCLIWithContext(watchCtx, t, hc, cfgPath, "", "jobs", "watch", "job-big")
	transport.setAfterRoundTrip(nil)
	if pubErr := <-pubDone; pubErr != nil {
		t.Fatalf("SSE watch sync failed: %v", pubErr)
	}
	if code != cli.ExitOK || !strings.Contains(out, `"status": "done"`) || len(out) <= 100*1024 || !strings.Contains(out, bigBlob[:1024]) {
		t.Fatalf("jobs watch large SSE failed: code=%d outLen=%d err=%s", code, len(out), errOut)
	}
	_ = database.UpdateJob(doneRow)

	_ = database.CreateJob(db.JobRow{ID: "job-fail", BookSlug: "unsouled", Kind: "render", Status: "failed", Error: "boom"})
	code, _, _ = runCLI(t, hc, cfgPath, "", "jobs", "watch", "job-fail")
	if code != cli.ExitJobFailed {
		t.Fatalf("expected ExitJobFailed (6) on failed job, got %d", code)
	}

	// 9. jobs remove and jobs clear CLI wiring
	_ = database.CreateJob(db.JobRow{ID: "job-fail-2", BookSlug: "unsouled", Kind: "align", Status: "failed", Error: "missing"})
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "remove", "job-fail")
	if code != cli.ExitOK || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("jobs remove failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "clear", "--status", "failed")
	if code != cli.ExitOK || !strings.Contains(out, `"removed": 1`) {
		t.Fatalf("jobs clear --status failed failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "clear")
	if code != cli.ExitOK || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("jobs clear failed: code=%d out=%s err=%s", code, out, errOut)
	}

	// 11. Bulk genre categorization and books list --genre / --no-genre / -q genre matching
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "bulk", "--slugs", "unsouled", "--genre", "Fantasy, Progression Fantasy")
	if code != cli.ExitOK {
		t.Fatalf("books bulk --genre failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "bulk", "--slugs", "unsouled", "--add-genre", "Action")
	if code != cli.ExitOK {
		t.Fatalf("books bulk --add-genre failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "list", "--genre", "progression fantasy", "--fields", "slug,genre,genres")
	if code != cli.ExitOK {
		t.Fatalf("books list --genre failed: code=%d err=%s", code, errOut)
	}
	var genreBooks []map[string]any
	if err := json.Unmarshal([]byte(out), &genreBooks); err != nil || len(genreBooks) != 1 || genreBooks[0]["slug"] != "unsouled" {
		t.Fatalf("unexpected books list --genre output: %s", out)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "list", "-q", "Action", "--fields", "slug")
	if code != cli.ExitOK || !strings.Contains(out, `"unsouled"`) || strings.Contains(out, `"soulsmith"`) {
		t.Fatalf("books list -q should filter strictly to matching genre: code=%d out=%s err=%s", code, out, errOut)
	}
	// Verify --quiet works alongside -q query without colliding
	code, out, errOut = runCLI(t, hc, cfgPath, "", "--quiet", "books", "list", "-q", "Action", "--fields", "slug")
	if code != cli.ExitOK || !strings.Contains(out, `"unsouled"`) || strings.Contains(out, `"soulsmith"`) {
		t.Fatalf("--quiet books list -q failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "bulk", "--slugs", "soulsmith", "--clear-genre")
	if code != cli.ExitOK {
		t.Fatalf("books bulk --clear-genre failed: code=%d err=%s", code, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "list", "--no-genre", "--fields", "slug")
	if code != cli.ExitOK || !strings.Contains(out, `"soulsmith"`) || strings.Contains(out, `"unsouled"`) {
		t.Fatalf("unexpected books list --no-genre output: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "bulk", "--slugs", "unsouled", "--remove-genre", "action")
	if code != cli.ExitOK {
		t.Fatalf("books bulk --remove-genre failed: code=%d err=%s", code, errOut)
	}
	if u, _ := database.GetBook("unsouled"); u == nil || u.Genre != "Fantasy, Progression Fantasy" {
		t.Fatalf("expected Action removed from unsouled genre, got %+v", u)
	}

	// 12. Ready-to-sync filtering, bulk audio align (--ready + --dry-run), and jobs cancel-queued
	extRoot := t.TempDir()
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{
		ID:      "cli-ext-root",
		Name:    "External",
		Kind:    "mixed",
		Path:    extRoot,
		Enabled: true,
		Status:  "ok",
	})
	epPath := filepath.Join(extRoot, "blackflame.epub")
	auPath := filepath.Join(extRoot, "blackflame.m4b")
	_ = os.WriteFile(epPath, []byte("epub"), 0o644)
	_ = os.WriteFile(auPath, []byte("m4b"), 0o644)
	_ = database.UpsertBook(db.BookRow{
		Slug:        "blackflame",
		Title:       "Blackflame",
		Author:      "Will Wight",
		AudioSource: "imported",
		Origin:      "external",
		HasEPUB:     true,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID:         "src-ep-blackflame",
		BookSlug:   "blackflame",
		RootID:     "cli-ext-root",
		MediaKind:  "epub",
		SourcePath: epPath,
	})
	_ = database.ReplaceBookAudioTracks("blackflame", []db.BookAudioTrackRow{{
		BookSlug:   "blackflame",
		TrackID:    "t000",
		TrackIndex: 0,
		SourcePath: auPath,
		Ext:        ".m4b",
		Codec:      "aac",
		DurationMS: 60000,
	}})

	code, out, errOut = runCLI(t, hc, cfgPath, "", "books", "list", "--ready", "--fields", "slug,has_external_audio")
	if code != cli.ExitOK || !strings.Contains(out, `"blackflame"`) || strings.Contains(out, `"unsouled"`) {
		t.Fatalf("books list --ready failed: code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, hc, cfgPath, "", "audio", "align", "--ready", "--dry-run")
	if code != cli.ExitOK || !strings.Contains(out, `"would_queue": 1`) || !strings.Contains(out, `"blackflame"`) {
		t.Fatalf("audio align --ready --dry-run failed: code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI(t, hc, cfgPath, "", "audio", "align", "--ready")
	if code != cli.ExitOK || !strings.Contains(out, `"queued": 1`) {
		t.Fatalf("audio align --ready failed: code=%d out=%s err=%s", code, out, errOut)
	}
	// Wait deterministically for the enqueued align job to leave queued/running before counting synthetic queued jobs.
	alignDeadline := time.Now().Add(3 * time.Second)
	for {
		activeKind, err := database.ActiveJobKindForSlug("blackflame")
		if err == nil && activeKind == "" {
			break
		}
		if time.Now().After(alignDeadline) {
			t.Fatalf("timed out waiting for blackflame align job to finish (active=%q err=%v)", activeKind, err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	_ = database.CreateJob(db.JobRow{ID: "job-queued-cli", BookSlug: "blackflame", Kind: "align", Status: "queued"})
	_ = database.CreateJob(db.JobRow{ID: "job-done-cli", BookSlug: "blackflame", Kind: "align", Status: "done"})
	for i := 0; i < 55; i++ {
		_ = database.CreateJob(db.JobRow{
			ID:       fmt.Sprintf("job-queued-extra-%02d", i),
			BookSlug: "blackflame",
			Kind:     "align",
			Status:   "queued",
		})
	}
	// Default `vv jobs list` omits ?limit= so recent finished jobs remain visible even with >50 queued jobs.
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "list", "--status", "done")
	if code != cli.ExitOK || !strings.Contains(out, `"job-done-cli"`) {
		t.Fatalf("jobs list --status done should include finished job even with >50 queued: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "cancel-queued", "--dry-run")
	if code != cli.ExitOK || !strings.Contains(out, `"would_cancel": 56`) {
		t.Fatalf("jobs cancel-queued --dry-run failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, hc, cfgPath, "", "jobs", "cancel-queued")
	if code != cli.ExitOK || !strings.Contains(out, `"cancelled": 56`) {
		t.Fatalf("jobs cancel-queued failed: code=%d out=%s err=%s", code, out, errOut)
	}
	if got, _ := database.GetJob("job-queued-cli"); got == nil || got.Status != "cancelled" {
		t.Fatalf("expected job-queued-cli cancelled, got %+v", got)
	}
}

func TestCloudflareRedirectMapsToExitAuth(t *testing.T) {
	redirHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://myteam.cloudflareaccess.com/cdn-cgi/access/login/books.example.com", http.StatusFound)
	})
	hc := &http.Client{Transport: &inMemoryTransport{handler: redirHandler}}
	code, _, errOut := runCLI(t, hc, filepath.Join(t.TempDir(), "none.toml"), "", "--url", "https://books.example.com", "whoami")
	if code != cli.ExitAuth {
		t.Fatalf("expected ExitAuth (3) on Cloudflare 302 redirect, got %d (err=%s)", code, errOut)
	}
}

func TestCLIBlocksHTTPSSchemeDowngradeAndSupportsVersionAndNoHome(t *testing.T) {
	downgradeHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://books.example.com/api/meta", http.StatusFound)
	})
	hc := &http.Client{Transport: &inMemoryTransport{handler: downgradeHandler}}
	code, _, errOut := runCLI(t, hc, filepath.Join(t.TempDir(), "none.toml"), "", "--url", "https://books.example.com", "--token", "vv_secret", "whoami")
	if code == cli.ExitOK || !strings.Contains(errOut, "downgrade") {
		t.Fatalf("expected https->http redirect downgrade blocked, got code=%d err=%q", code, errOut)
	}

	code, out, errOut := runCLI(t, nil, "", "", "--version")
	if code != cli.ExitOK || !strings.HasPrefix(strings.TrimSpace(out), "vv ") {
		t.Fatalf("expected vv --version output, got code=%d out=%q err=%q", code, out, errOut)
	}

	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	cfg, err := cli.ResolveConfig("", cli.GlobalOpts{URL: "http://127.0.0.1:8080"}, os.Getenv)
	if err != nil || cfg.URL != "http://127.0.0.1:8080" {
		t.Fatalf("expected ResolveConfig to tolerate missing HOME with explicit --url, got cfg=%+v err=%v", cfg, err)
	}
}
