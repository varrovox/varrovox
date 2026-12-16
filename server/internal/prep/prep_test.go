package prep

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type stubPrepWorker struct {
	payload  string
	progress []map[string]any
	called   bool
}

func (w *stubPrepWorker) Extract(context.Context, string, string, bool) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{}, nil
}
func (w *stubPrepWorker) ExtractWithOpts(context.Context, worker.ExtractOpts) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{}, nil
}
func (w *stubPrepWorker) Scan(context.Context, string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (w *stubPrepWorker) Prep(ctx context.Context, slug string, onProgress worker.ProgressFunc) (json.RawMessage, error) {
	w.called = true
	if onProgress != nil {
		for _, ev := range w.progress {
			onProgress(ev)
		}
	}
	return json.RawMessage(w.payload), nil
}
func (w *stubPrepWorker) Say(context.Context, string, string, bool, string, string, float64, string, *model.LexiconEntry) (*worker.SayResult, error) {
	return &worker.SayResult{}, nil
}
func (w *stubPrepWorker) Proof(context.Context, string, bool, string) (*worker.ProofResult, error) {
	return &worker.ProofResult{}, nil
}
func (w *stubPrepWorker) Render(context.Context, string, []int, worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (w *stubPrepWorker) Package(context.Context, string, bool, bool, bool, worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{}, nil
}
func (w *stubPrepWorker) PackageWithOpts(context.Context, string, worker.PackageOpts, worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{}, nil
}
func (w *stubPrepWorker) ImportAudio(context.Context, worker.ImportAudioOpts, worker.ProgressFunc) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{}, nil
}
func (w *stubPrepWorker) Align(context.Context, worker.AlignOpts, worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (w *stubPrepWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Mode: "stub"} }
func (w *stubPrepWorker) Close() error                { return nil }

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGenerateAndApplyProposalsWithMockAnthropic(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "prep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	booksDir := filepath.Join(tmp, "books")
	bdir := filepath.Join(booksDir, "demo")
	_ = os.MkdirAll(filepath.Join(bdir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bdir, "source"), 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte("title = \"Demo\"\nauthor = \"A\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n[[chapters]]\ntitle = \"Ch1\"\nfile = \"01.md\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "source", "01.md"), []byte("[p001-s0001] Read the line.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "01.md"), []byte("[p001-s0001] Read the line.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "scan.json"), []byte(`{"unknown":[{"word":"Nicklaus","count":2,"occurrences":[{"context":"Jack Nicklaus"}]}]}`), 0o644)

	lib := &library.Service{BooksDir: booksDir, DB: database}
	_ = lib.SyncAll()

	// 1. Truncated response (stop_reason=max_tokens) returns clear error
	truncSvc := &Service{
		LLM: LLMConfig{Provider: "anthropic", APIKey: "test-key"},
		Lib: lib,
		DB:  database,
		HTTPClient: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewBufferString(`{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"lexicon\":["}]}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})},
	}
	if _, err := truncSvc.GenerateProposalsWithProgress(context.Background(), "demo", nil); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected truncation error, got %v", err)
	}

	// 2. Valid proposal generation + accept + re-apply rejection
	okSvc := &Service{
		LLM: LLMConfig{Provider: "anthropic", APIKey: "test-key"},
		Lib: lib,
		DB:  database,
		HTTPClient: &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			resp := `{"stop_reason":"end_turn","content":[{"type":"text","text":"` + "```json\\n" + `{\"lexicon\":[{\"word\":\"Nicklaus\",\"ipa\":{\"b\":\"ˈnɪkləs\"},\"respell\":\"NICK-lus\",\"rationale\":\"Proper noun\"}],\"sentence_edits\":[],\"sentence_skips\":[]}` + "\\n```" + `"}]}`
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewBufferString(resp)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		})},
	}
	props, err := okSvc.GenerateProposalsWithProgress(context.Background(), "demo", nil)
	if err != nil || len(props) != 1 {
		t.Fatalf("generate proposals: len=%d err=%v", len(props), err)
	}
	if err := okSvc.ApplyProposal("demo", props[0].ID, "bogus"); err == nil {
		t.Fatalf("expected invalid action to be rejected")
	}
	if err := okSvc.ApplyProposal("demo", props[0].ID, "accept"); err != nil {
		t.Fatalf("accept proposal: %v", err)
	}
	// Re-applying an already accepted proposal must fail
	if err := okSvc.ApplyProposal("demo", props[0].ID, "accept"); err == nil {
		t.Fatalf("expected re-applying accepted proposal to fail")
	}
	lex, err := lib.ReadBookLexicon("demo")
	if err != nil || len(lex.Entries) != 1 || lex.Entries[0].Word != "Nicklaus" {
		t.Fatalf("expected Nicklaus saved to book lexicon, got %+v err=%v", lex, err)
	}
}

func TestProviderPrecedenceAndLocalWorkerPrep(t *testing.T) {
	w := &stubPrepWorker{
		payload: `{
			"lexicon": [{"word":"Claus","ipa":{"b":"ˈklɔːz"},"rationale":"IPA dict"}],
			"sentence_edits": [{"chapter_file":"01.md","sentence_id":"p001-s0001","new_text":"[Lead](/lˈɛd/) pipe.","rationale":"Heteronym"}],
			"sentence_skips": [{"chapter_file":"01.md","sentence_id":"p001-s0002","rationale":"URL"}]
		}`,
		progress: []map[string]any{{"pct": float64(50), "msg": "Disambiguating heteronyms"}},
	}

	// Provider selection precedence
	if got := (&Service{Worker: w}).Provider(); got != "local" {
		t.Fatalf("expected default local provider with worker, got %q", got)
	}
	if got := (&Service{}).Provider(); got != "" {
		t.Fatalf("expected disabled when no worker and no API key, got %q", got)
	}
	missingPy := worker.NewHybridWorker(worker.NewLocalWorker("nonexistent-varrovox-python-bin", "", "", "", "", 0), nil)
	if got := (&Service{Worker: missingPy}).Provider(); got != "" {
		t.Fatalf("expected HybridWorker wrapping unavailable LocalWorker to disable local prep, got %q", got)
	}
	if got := (&Service{LLM: LLMConfig{Provider: "off", APIKey: "sk-x"}, Worker: w}).Provider(); got != "" {
		t.Fatalf("expected off to disable prep, got %q", got)
	}
	if got := (&Service{LLM: LLMConfig{Provider: "local", APIKey: "sk-x"}, Worker: w}).Provider(); got != "local" {
		t.Fatalf("expected explicit local to override API key, got %q", got)
	}
	if got := (&Service{LLM: LLMConfig{APIKey: "sk-x"}, Worker: w}).Provider(); got != "anthropic" {
		t.Fatalf("expected configured API key to select anthropic over default local, got %q", got)
	}
	if !(&Service{LLM: LLMConfig{Provider: "OpenAI", BaseURL: "http://localhost:11434/v1"}}).Enabled() {
		t.Fatalf("expected OpenAI provider with base URL to be enabled case-insensitively")
	}

	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "local-prep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	booksDir := filepath.Join(tmp, "books")
	bdir := filepath.Join(booksDir, "demo")
	_ = os.MkdirAll(filepath.Join(bdir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bdir, "source"), 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte("title = \"Demo\"\nauthor = \"A\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n[[chapters]]\ntitle = \"Ch1\"\nfile = \"01.md\"\n"), 0o644)
	scriptBody := "[p001-s0001] Lead pipe.\n[p001-s0002] https://example.com\n"
	_ = os.WriteFile(filepath.Join(bdir, "source", "01.md"), []byte(scriptBody), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "01.md"), []byte(scriptBody), 0o644)

	lib := &library.Service{BooksDir: booksDir, DB: database}
	_ = lib.SyncAll()

	svc := &Service{Lib: lib, DB: database, Worker: w}
	var gotProgress []string
	props, err := svc.GenerateProposalsWithProgress(context.Background(), "demo", func(ev map[string]any) {
		if msg, _ := ev["msg"].(string); msg != "" {
			gotProgress = append(gotProgress, msg)
		}
	})
	if err != nil {
		t.Fatalf("local prep failed: %v", err)
	}
	if !w.called || len(gotProgress) != 1 || len(props) != 3 {
		t.Fatalf("unexpected local prep result: called=%v progress=%v props=%d", w.called, gotProgress, len(props))
	}

	// Accept all three proposals (lexicon + edit + skip) and verify disk state
	for _, p := range props {
		if err := svc.ApplyProposal("demo", p.ID, "accept"); err != nil {
			t.Fatalf("apply %s (%s): %v", p.Kind, p.Target, err)
		}
	}
	lex, err := lib.ReadBookLexicon("demo")
	if err != nil || len(lex.Entries) != 1 || lex.Entries[0].Word != "Claus" {
		t.Fatalf("expected Claus in book lexicon, got %+v err=%v", lex, err)
	}
	updatedScript, err := os.ReadFile(filepath.Join(bdir, "script", "01.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedScript), "[p001-s0001] [Lead](/lˈɛd/) pipe.") {
		t.Fatalf("expected edited sentence in script, got %q", string(updatedScript))
	}
	if strings.Contains(string(updatedScript), "p001-s0002") {
		t.Fatalf("expected skipped sentence removed from script, got %q", string(updatedScript))
	}
}

type prepRoundTripFunc func(*http.Request) (*http.Response, error)

func (f prepRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLLMHTTPClientBlocksRedirectsAndTruncatesErrors(t *testing.T) {
	svc := &Service{LLM: LLMConfig{Provider: "anthropic", APIKey: "sk-ant-secret"}}
	client := svc.httpClient()
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured on prep HTTP client")
	}
	if err := client.CheckRedirect(&http.Request{}, nil); err == nil {
		t.Fatal("expected prep HTTP client to reject redirects")
	}

	hugeBody := strings.Repeat("E", 4096)
	svc.HTTPClient = &http.Client{
		Transport: prepRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader(hugeBody)),
			}, nil
		}),
	}
	_, err := svc.postLLMJSON(context.Background(), "https://api.anthropic.com/v1/messages", map[string]string{"x-api-key": "sk-ant-secret"}, map[string]any{}, "anthropic")
	if err == nil {
		t.Fatal("expected error on 502 response")
	}
	if len(err.Error()) > 600 {
		t.Fatalf("expected truncated upstream error, got length %d", len(err.Error()))
	}
}

func TestBuildCompactScanPayloadExcludesBackmatterHeteronyms(t *testing.T) {
	detail := &library.BookDetail{
		Config: library.BookConfig{
			Title: "Demo",
			Lang:  "a",
			Chapters: []library.ChapterConfig{
				{Title: "Chapter 1", File: "01.md"},
				{Title: "Notes", File: "02.md"},
			},
		},
	}
	scanDoc := map[string]any{
		"unknown": []any{},
		"heteronyms": []any{
			map[string]any{
				"word": "lead",
				"variants": []any{
					map[string]any{
						"phonemes": "lˈɛd",
						"count":    2,
						"occurrences": []any{
							map[string]any{"chapter_file": "01.md", "sentence_id": "p001-s0001", "text": "Lead pipe."},
							map[string]any{"chapter_file": "02.md", "sentence_id": "p002-s0001", "text": "Lead footnote."},
						},
					},
				},
			},
			map[string]any{
				"word": "wind",
				"variants": []any{
					map[string]any{
						"phonemes": "wˈɪnd",
						"count":    1,
						"occurrences": []any{
							map[string]any{"chapter_file": "02.md", "sentence_id": "p002-s0002", "text": "Wind backmatter only."},
						},
					},
				},
			},
		},
		"refs":    []any{},
		"symbols": []any{},
	}

	payload := buildCompactScanPayload(detail, scanDoc)
	hets, ok := payload["heteronyms"].([]any)
	if !ok {
		t.Fatalf("expected heteronyms slice, got %T", payload["heteronyms"])
	}
	if len(hets) != 1 {
		t.Fatalf("expected backmatter-only heteronym excluded, got %d: %+v", len(hets), hets)
	}
	lead := hets[0].(map[string]any)
	if lead["word"] != "lead" {
		t.Fatalf("expected lead heteronym, got %v", lead["word"])
	}
	vars := lead["variants"].([]any)
	v0 := vars[0].(map[string]any)
	occs := v0["occurrences"].([]any)
	if len(occs) != 1 || v0["count"] != 1 {
		t.Fatalf("expected 1 non-backmatter occurrence for lead, got count=%v occs=%+v", v0["count"], occs)
	}
	if occs[0].(map[string]any)["chapter_file"] != "01.md" {
		t.Fatalf("expected 01.md occurrence kept, got %+v", occs[0])
	}
}
