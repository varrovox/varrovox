package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func setupRemoteWorkerTestServer(t *testing.T, token string, authMode string) (*api.Server, *worker.HybridWorker, *fakeWorker, string, func()) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	bookDir := filepath.Join(booksDir, "demo-book")
	for _, p := range []string{
		filepath.Join(bookDir, "source"),
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
		filepath.Join(bookDir, "out", "wav"),
		lexDir,
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(`
title = "Demo Book"
author = "Author"
year = 2024
voice = "bm_lewis"
lang = "b"
speed = 1.0
lexicons = ["golf"]

[[chapters]]
title = "Chapter 1"
file = "01-ch1.md"

[[chapters]]
title = "Chapter 2"
file = "02-ch2.md"
`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(`{"version":1,"segments":[{"id":"p001-s0001","spine_index":0,"spine_href":"ch1.xhtml"}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "lexicon.toml"), []byte("lang = \"b\"\n\n[Varrovox]\nsay = \"Varo-vox\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "original.epub"), []byte("PKsecret-should-not-be-bundled"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte("# [p001-s0001] Chapter One.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "02-ch2.md"), []byte("# [p002-s0001] Chapter Two.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "wav", "01-ch1.wav"), []byte("RIFFstale-wav"), 0o644)
	_ = os.WriteFile(filepath.Join(lexDir, "golf.toml"), []byte("lang = \"b\"\n\n[putting]\nph = \"pˈʌtɪŋ\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(lexDir, "unused.toml"), []byte("lang = \"b\"\n"), 0o644)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		BooksDir:           booksDir,
		LexiconsDir:        lexDir,
		CacheDir:           filepath.Join(root, "cache"),
		WorkerToken:        token,
		WorkerLeaseTimeout: 5 * time.Second,
		AuthMode:           authMode,
	}
	if authMode == "proxy" {
		cfg.ProxyUserHeader = "Remote-User"
		cfg.AdminUsers = []string{"admin@example.com"}
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := jobs.NewHub()
	fw := &fakeWorker{}
	var conv worker.ConversionWorker = fw
	var hw *worker.HybridWorker
	if token != "" {
		broker := worker.NewRemoteBroker(booksDir, lexDir, cfg.WorkerLeaseTimeout)
		hw = worker.NewHybridWorker(fw, broker)
		conv = hw
	}
	prepSvc := &prep.Service{Cfg: cfg, Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, conv, prepSvc, hub)
	srv := api.New(cfg, database, lib, conv, jm, prepSvc, hub)

	return srv, hw, fw, bookDir, func() {
		jm.Close()
		_ = conv.Close()
		database.Close()
	}
}

func makeMultipartResult(t *testing.T, metaJSON string, audioFilename string, audioBytes []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("meta", metaJSON); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("audio", audioFilename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(audioBytes); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, mw.FormDataContentType()
}

func TestWorkerEndpointsFailClosedWhenTokenUnset(t *testing.T) {
	srv, _, _, _, cleanup := setupRemoteWorkerTestServer(t, "", "none")
	defer cleanup()
	h := srv.Handler()

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{"POST", "/worker/claim", `{"worker_id":"mac","wait_sec":1}`},
		{"GET", "/worker/leases/abc/bundle", ""},
		{"POST", "/worker/leases/abc/heartbeat", `{}`},
		{"POST", "/worker/leases/abc/result", ""},
		{"POST", "/worker/leases/abc/fail", `{}`},
		{"GET", "/worker/unknown", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer anything")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s with unset token: expected 404, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestWorkerAuthCSRFAndCSP(t *testing.T) {
	const tok = "secret-worker-token-32bytes-0123456789"
	srv, _, _, _, cleanup := setupRemoteWorkerTestServer(t, tok, "none")
	defer cleanup()
	h := srv.Handler()

	// 1. Missing bearer token -> 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{"worker_id":"mac","wait_sec":1}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: expected 401, got %d", rec.Code)
	}

	// 2. Wrong bearer token -> 401
	req := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{"worker_id":"mac","wait_sec":1}`))
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth: expected 401, got %d", rec.Code)
	}

	// 3. Cross-site browser POST to /worker/claim blocked by CSRF -> 403
	csrfReq := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{"worker_id":"mac","wait_sec":1}`))
	csrfReq.Host = "books.example.com"
	csrfReq.Header.Set("Authorization", "Bearer "+tok)
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfReq.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, csrfReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST to /worker/claim: expected 403, got %d", rec.Code)
	}

	// 4. CSP script-src remains strictly 'self'
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") {
		t.Fatalf("CSP script-src changed: %q", csp)
	}

	// 5. Valid non-browser bearer request without Origin succeeds (204 when idle)
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	okReq := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{"worker_id":"mac","name":"Mac M4 Pro","capabilities":["kokoro-mps","render"],"wait_sec":1}`)).WithContext(ctx)
	okReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, okReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid idle claim: expected 204, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestWorkerFullHTTPRoundTripAndSecurityValidations(t *testing.T) {
	const tok = "test-worker-token-abcdef"
	srv, hw, _, bookDir, cleanup := setupRemoteWorkerTestServer(t, tok, "proxy")
	defer cleanup()
	h := srv.Handler()

	// Start agent long-poll claim in a goroutine using httptest.ResponseRecorder (no TCP sockets).
	type httpRes struct {
		code int
		body []byte
	}
	claimCh := make(chan httpRes, 1)
	go func() {
		req := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{
			"worker_id": "mac-m4-pro",
			"name": "Mac M4 Pro",
			"capabilities": ["kokoro-mps", "render"],
			"wait_sec": 5
		}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		claimCh <- httpRes{code: rec.Code, body: rec.Body.Bytes()}
	}()

	deadline := time.Now().Add(time.Second)
	for !srv.RemoteBroker.HasOnlineWorker("render") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !srv.RemoteBroker.HasOnlineWorker("render") {
		t.Fatal("remote worker did not register online")
	}

	// Verify GET /api/meta exposes remote worker to admins, but hides it from non-admin readers.
	adminMetaReq := httptest.NewRequest("GET", "/api/meta", nil)
	adminMetaReq.RemoteAddr = "127.0.0.1:12345"
	adminMetaReq.Header.Set("Remote-User", "admin@example.com")
	adminMetaRec := httptest.NewRecorder()
	h.ServeHTTP(adminMetaRec, adminMetaReq)
	if adminMetaRec.Code != http.StatusOK {
		t.Fatalf("admin /api/meta failed: %d %s", adminMetaRec.Code, adminMetaRec.Body.String())
	}
	var adminMeta struct {
		Worker worker.WorkerStatus `json:"worker"`
	}
	_ = json.Unmarshal(adminMetaRec.Body.Bytes(), &adminMeta)
	if adminMeta.Worker.Mode != "hybrid" || len(adminMeta.Worker.Remote) != 1 || adminMeta.Worker.Remote[0].Name != "Mac M4 Pro" {
		t.Fatalf("expected admin meta to show Mac M4 Pro, got %+v", adminMeta.Worker)
	}

	readerMetaReq := httptest.NewRequest("GET", "/api/meta", nil)
	readerMetaReq.RemoteAddr = "127.0.0.1:12345"
	readerMetaReq.Header.Set("Remote-User", "reader@example.com")
	readerMetaRec := httptest.NewRecorder()
	h.ServeHTTP(readerMetaRec, readerMetaReq)
	if readerMetaRec.Code != http.StatusOK {
		t.Fatalf("reader /api/meta failed: %d", readerMetaRec.Code)
	}
	var readerMeta struct {
		Worker worker.WorkerStatus `json:"worker"`
	}
	_ = json.Unmarshal(readerMetaRec.Body.Bytes(), &readerMeta)
	if len(readerMeta.Worker.Remote) != 0 {
		t.Fatalf("expected reader meta to omit remote worker details, got %+v", readerMeta.Worker.Remote)
	}

	// Dispatch chapter 1 render through HybridWorker.
	var evMu sync.Mutex
	var events []string
	renderDone := make(chan error, 1)
	go func() {
		_, err := hw.Render(context.Background(), "demo-book", []int{1}, func(ev map[string]any) {
			evMu.Lock()
			if s, ok := ev["event"].(string); ok {
				events = append(events, s)
			}
			evMu.Unlock()
		})
		renderDone <- err
	}()

	claimRes := <-claimCh
	if claimRes.code != http.StatusOK {
		t.Fatalf("claim expected 200, got %d (%s)", claimRes.code, string(claimRes.body))
	}
	var lease worker.LeaseAssignment
	if err := json.Unmarshal(claimRes.body, &lease); err != nil {
		t.Fatalf("decode lease: %v", err)
	}
	if lease.Slug != "demo-book" || lease.Chapter != 1 || lease.Stem != "01-ch1" || lease.BundleURL == "" {
		t.Fatalf("unexpected lease: %+v", lease)
	}

	// Wrong X-Worker-Id on bundle -> 403
	badBundleReq := httptest.NewRequest("GET", lease.BundleURL, nil)
	badBundleReq.Header.Set("Authorization", "Bearer "+tok)
	badBundleReq.Header.Set("X-Worker-Id", "other-worker")
	badBundleRec := httptest.NewRecorder()
	h.ServeHTTP(badBundleRec, badBundleReq)
	if badBundleRec.Code != http.StatusForbidden {
		t.Fatalf("wrong worker id on bundle: expected 403, got %d", badBundleRec.Code)
	}

	// Valid bundle download contains ONLY chapter 1's inputs (never chapter 2, original.epub, or unused.toml).
	bundleReq := httptest.NewRequest("GET", lease.BundleURL, nil)
	bundleReq.Header.Set("Authorization", "Bearer "+tok)
	bundleReq.Header.Set("X-Worker-Id", "mac-m4-pro")
	bundleRec := httptest.NewRecorder()
	h.ServeHTTP(bundleRec, bundleReq)
	if bundleRec.Code != http.StatusOK {
		t.Fatalf("bundle expected 200, got %d (%s)", bundleRec.Code, bundleRec.Body.String())
	}
	gz, err := gzip.NewReader(bytes.NewReader(bundleRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid gzip bundle: %v", err)
	}
	tr := tar.NewReader(gz)
	gotFiles := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar read error: %v", err)
		}
		gotFiles[hdr.Name] = true
	}
	_ = gz.Close()
	for _, want := range []string{"book.toml", "segments.json", "lexicon.toml", "lexicons/golf.toml", "script/01-ch1.md"} {
		if !gotFiles[want] {
			t.Fatalf("bundle missing %q; got %+v", want, gotFiles)
		}
	}
	for _, forbidden := range []string{"script/02-ch2.md", "original.epub", "lexicons/unused.toml"} {
		if gotFiles[forbidden] {
			t.Fatalf("bundle leaked unexpected file %q", forbidden)
		}
	}

	// Heartbeat progress
	for _, payload := range []string{
		`{"event":"chapter_start","percent":0,"title":"Chapter 1"}`,
		`{"event":"chapter_progress","percent":55,"title":"Chapter 1","elapsed_s":1.2}`,
	} {
		hbReq := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/heartbeat", strings.NewReader(payload))
		hbReq.Header.Set("Authorization", "Bearer "+tok)
		hbReq.Header.Set("X-Worker-Id", "mac-m4-pro")
		hbRec := httptest.NewRecorder()
		h.ServeHTTP(hbRec, hbReq)
		if hbRec.Code != http.StatusOK {
			t.Fatalf("heartbeat expected 200, got %d (%s)", hbRec.Code, hbRec.Body.String())
		}
		var hbResp worker.HeartbeatResponse
		_ = json.Unmarshal(hbRec.Body.Bytes(), &hbResp)
		if !hbResp.OK || hbResp.Cancelled {
			t.Fatalf("unexpected heartbeat resp: %+v", hbResp)
		}
	}

	// Spoofed/traversal stem or file MUST be rejected with 400.
	for _, badMeta := range []string{
		`{"stem":"../../evil","file":"01-ch1.md","index":1,"duration_ms":1000,"segments":[]}`,
		`{"stem":"01-ch1","file":"02-ch2.md","index":1,"duration_ms":1000,"segments":[]}`,
		`{"stem":"01-ch1","file":"01-ch1.md","index":2,"duration_ms":1000,"segments":[]}`,
	} {
		body, ct := makeMultipartResult(t, badMeta, "evil.m4a", []byte("fake"))
		req := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/result", body)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Worker-Id", "mac-m4-pro")
		req.Header.Set("Content-Type", ct)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("spoofed meta %s: expected 400, got %d (%s)", badMeta, rec.Code, rec.Body.String())
		}
	}

	// Valid upload with adversarial multipart filename "../../../escape.m4a" MUST ignore filename
	// and write strictly to server-derived out/audio/01-ch1.m4a + clean up stale 01-ch1.wav.
	validMeta := `{
		"file": "01-ch1.md",
		"index": 1,
		"title": "Spoofed Title Ignored",
		"stem": "01-ch1",
		"wav_duration_ms": 2000,
		"duration_ms": 2010,
		"wall_s": 0.4,
		"chunks_new": 2,
		"chunks_cached": 0,
		"segments": [{"id":"p001-s0001","kind":"heading","start_ms":0,"end_ms":1900,"spine_index":0,"spine_href":"ch1.xhtml"}]
	}`
	m4aData := []byte("M4A-AUDIO-CHAPTER-1")
	body, ct := makeMultipartResult(t, validMeta, "../../../escape.m4a", m4aData)
	resReq := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/result", body)
	resReq.Header.Set("Authorization", "Bearer "+tok)
	resReq.Header.Set("X-Worker-Id", "mac-m4-pro")
	resReq.Header.Set("Content-Type", ct)
	resRec := httptest.NewRecorder()
	h.ServeHTTP(resRec, resReq)
	if resRec.Code != http.StatusOK {
		t.Fatalf("result upload expected 200, got %d (%s)", resRec.Code, resRec.Body.String())
	}

	if err := <-renderDone; err != nil {
		t.Fatalf("HybridWorker.Render failed: %v", err)
	}

	// Confirm server-derived audio path, stale WAV removed, and title came from book.toml (not client).
	gotAudio, err := os.ReadFile(filepath.Join(bookDir, "out", "audio", "01-ch1.m4a"))
	if err != nil || string(gotAudio) != string(m4aData) {
		t.Fatalf("expected M4A at server-derived path, err=%v got=%q", err, string(gotAudio))
	}
	if _, err := os.Stat(filepath.Join(bookDir, "out", "wav", "01-ch1.wav")); !os.IsNotExist(err) {
		t.Fatalf("expected stale WAV removed, stat err=%v", err)
	}
	rawAlign, err := os.ReadFile(filepath.Join(bookDir, "out", "alignment.json"))
	if err != nil {
		t.Fatal(err)
	}
	var al library.AlignmentFile
	_ = json.Unmarshal(rawAlign, &al)
	if len(al.Chapters) != 1 || al.Chapters[0].Title != "Chapter 1" || al.Chapters[0].Audio != "audio/01-ch1.m4a" {
		t.Fatalf("unexpected alignment after HTTP upload: %+v", al)
	}

	// Duplicate upload to already-finished lease -> 409 Conflict.
	dupBody, dupCT := makeMultipartResult(t, validMeta, "01-ch1.m4a", m4aData)
	dupReq := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/result", dupBody)
	dupReq.Header.Set("Authorization", "Bearer "+tok)
	dupReq.Header.Set("X-Worker-Id", "mac-m4-pro")
	dupReq.Header.Set("Content-Type", dupCT)
	dupRec := httptest.NewRecorder()
	h.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate upload expected 409, got %d (%s)", dupRec.Code, dupRec.Body.String())
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 3 || events[0] != "chapter_start" || events[1] != "chapter_progress" || events[2] != "chapter_done" {
		t.Fatalf("unexpected progress events: %+v", events)
	}
}

func TestWorkerUploadSizeLimitAndFailFallbackHTTP(t *testing.T) {
	const tok = "test-worker-token-limit"
	srv, hw, _, bookDir, cleanup := setupRemoteWorkerTestServer(t, tok, "none")
	defer cleanup()
	h := srv.Handler()

	// 1. Oversized JSON on /worker/claim (> 8 MiB) -> 4xx
	hugeJSON := `{"worker_id":"` + strings.Repeat("a", 9<<20) + `"}`
	req := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(hugeJSON))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("oversized claim JSON: expected 4xx, got %d", rec.Code)
	}

	// 2. Claim lease, send oversized (>64 MiB) upload -> 413 Request Entity Too Large, zero leftover temp files,
	//    then send retryable /fail -> immediate fallback to local fakeWorker.
	claimCh := make(chan []byte, 1)
	go func() {
		r := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{"worker_id":"mac","capabilities":["render"],"wait_sec":5}`))
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		claimCh <- w.Body.Bytes()
	}()
	for !srv.RemoteBroker.HasOnlineWorker("render") {
		time.Sleep(5 * time.Millisecond)
	}

	renderDone := make(chan map[string]any, 1)
	go func() {
		res, err := hw.Render(context.Background(), "demo-book", []int{1}, nil)
		if err != nil {
			t.Errorf("expected fallback render to succeed, got %v", err)
		}
		renderDone <- res
	}()

	var lease worker.LeaseAssignment
	_ = json.Unmarshal(<-claimCh, &lease)

	// Default limit must comfortably accommodate multi-hour chapters (e.g. >100 MB M4A).
	if api.DefaultMaxChapterUploadBytes < 512<<20 {
		t.Fatalf("DefaultMaxChapterUploadBytes = %d, want >= 512 MiB", api.DefaultMaxChapterUploadBytes)
	}
	srv.MaxChapterUploadBytes = 2 << 20

	// Stream >2 MiB multipart body using an io.Pipe so test stays fast and uses minimal RAM.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	ct := mw.FormDataContentType()
	go func() {
		_ = mw.WriteField("meta", `{"file":"01-ch1.md","index":1,"stem":"01-ch1","duration_ms":1000,"segments":[]}`)
		fw, err := mw.CreateFormFile("audio", "huge.m4a")
		if err == nil {
			chunk := make([]byte, 512<<10)
			for i := 0; i < 6; i++ {
				if _, werr := fw.Write(chunk); werr != nil {
					break
				}
			}
		}
		_ = mw.Close()
		_ = pw.Close()
	}()

	bigReq := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/result", pr)
	bigReq.Header.Set("Authorization", "Bearer "+tok)
	bigReq.Header.Set("X-Worker-Id", "mac")
	bigReq.Header.Set("Content-Type", ct)
	bigRec := httptest.NewRecorder()
	h.ServeHTTP(bigRec, bigReq)
	_ = pr.Close()
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized chapter upload: expected 413, got %d (%s)", bigRec.Code, bigRec.Body.String())
	}

	// Ensure no leftover temp files remain in out/audio/.
	entries, _ := os.ReadDir(filepath.Join(bookDir, "out", "audio"))
	if len(entries) != 0 {
		t.Fatalf("expected 0 temp files left after rejected upload, got %+v", entries)
	}

	// Now POST /fail with retryable=true -> HybridWorker falls back to fakeWorker cleanly.
	failReq := httptest.NewRequest("POST", "/worker/leases/"+lease.LeaseID+"/fail", strings.NewReader(`{"error":"MPS OOM","retryable":true}`))
	failReq.Header.Set("Authorization", "Bearer "+tok)
	failReq.Header.Set("X-Worker-Id", "mac")
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusOK {
		t.Fatalf("POST /fail expected 200, got %d (%s)", failRec.Code, failRec.Body.String())
	}

	res := <-renderDone
	if res == nil {
		t.Fatal("expected non-nil fallback render result")
	}
}
