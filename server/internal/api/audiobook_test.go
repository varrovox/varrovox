package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
)

func TestImportedBookProtectsAgainstTTSAndSyncsMetadata(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Create a paired imported book (has EPUB + audio_source = "imported")
	pairedDir := filepath.Join(srv.Cfg.BooksDir, "paired-book")
	if err := os.MkdirAll(filepath.Join(pairedDir, "out", "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pairedDir, "original.epub"), []byte("PK\x03\x04"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "book.toml"), []byte(
		"title = \"Galaxy in Flames\"\nauthor = \"Ben Counter\"\nnarrator = \"Toby Longworth\"\naudio_source = \"imported\"\nvoice = \"\"\nlang = \"b\"\nspeed = 1.0\n\n[[chapters]]\ntitle = \"Chapter 1\"\nfile = \"01-one.md\"\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "alignment.json"), []byte(
		`{"version":1,"source":"imported","narrator":"Toby Longworth","chapters":[{"index":1,"title":"Chapter 1","file":"01-one.md","stem":"01-one","audio":"audio/01-one.m4a","duration_ms":60000,"match_pct":98.4,"segments":[]}]}`,
	), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "audio", "01-one.m4a"), []byte("fake-m4a"), 0o644)

	// Create a standalone audio-only book (no EPUB, audio_source = "imported")
	audioOnlyDir := filepath.Join(srv.Cfg.BooksDir, "audio-only-book")
	if err := os.MkdirAll(filepath.Join(audioOnlyDir, "out", "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(audioOnlyDir, "book.toml"), []byte(
		"title = \"Audio Tale\"\nauthor = \"Jane Writer\"\nnarrator = \"Sam Voice\"\naudio_source = \"imported\"\n\n[[chapters]]\ntitle = \"Track 1\"\nfile = \"01-track-1.m4a\"\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(audioOnlyDir, "out", "alignment.json"), []byte(
		`{"version":1,"source":"imported","narrator":"Sam Voice","chapters":[{"index":1,"title":"Track 1","file":"01-track-1.m4a","stem":"01-track-1","audio":"audio/01-track-1.m4a","duration_ms":45000,"segments":[]}]}`,
	), 0o644)

	if err := srv.Lib.SyncAll(); err != nil {
		t.Fatalf("SyncAll: %v", err)
	}

	// 1. Verify metadata for paired book
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books/paired-book", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET paired-book = %d: %s", rec.Code, rec.Body.String())
	}
	var pairedDetail struct {
		Summary struct {
			AudioSource string `json:"audio_source"`
			Narrator    string `json:"narrator"`
			HasEPUB     bool   `json:"has_epub"`
			IsLegacy    bool   `json:"is_legacy"`
		} `json:"summary"`
		Chapters []struct {
			MatchPct float64 `json:"match_pct"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pairedDetail); err != nil {
		t.Fatal(err)
	}
	if pairedDetail.Summary.AudioSource != "imported" || pairedDetail.Summary.Narrator != "Toby Longworth" || !pairedDetail.Summary.HasEPUB || pairedDetail.Summary.IsLegacy {
		t.Fatalf("unexpected paired summary: %+v", pairedDetail.Summary)
	}
	if len(pairedDetail.Chapters) != 1 || pairedDetail.Chapters[0].MatchPct != 98.4 {
		t.Fatalf("expected chapter match_pct=98.4, got %+v", pairedDetail.Chapters)
	}

	// 2. Verify metadata for audio-only book (HasEPUB=false, IsLegacy=false, AudioSource=imported)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books/audio-only-book", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET audio-only-book = %d: %s", rec.Code, rec.Body.String())
	}
	var aoDetail struct {
		Summary struct {
			AudioSource string `json:"audio_source"`
			Narrator    string `json:"narrator"`
			HasEPUB     bool   `json:"has_epub"`
			IsLegacy    bool   `json:"is_legacy"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &aoDetail); err != nil {
		t.Fatal(err)
	}
	if aoDetail.Summary.AudioSource != "imported" || aoDetail.Summary.HasEPUB || aoDetail.Summary.IsLegacy || aoDetail.Summary.Narrator != "Sam Voice" {
		t.Fatalf("unexpected audio-only summary: %+v", aoDetail.Summary)
	}

	// 3. Hard guard: TTS render MUST be rejected on imported books (400)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/books/paired-book/render", strings.NewReader(`{"only":[1]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rendering imported book, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Hard guard: pronunciation hotfix MUST be rejected on imported books (400)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/books/paired-book/hotfix", strings.NewReader(`{"mode":"skip","chapter_file":"01-one.md","seg_id":"p001-s0001"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 hotfixing imported book, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Updating human narrator via PATCH /config persists cleanly without requiring a TTS voice
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/books/paired-book/config", strings.NewReader(`{"narrator":"Jonathan Keeble"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH narrator = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Jonathan Keeble") {
		t.Fatalf("expected updated narrator in response: %s", rec.Body.String())
	}

	// 6. OPDS feed must include paired-book (HasEPUB=true) and exclude audio-only-book (HasEPUB=false)
	syncRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(syncRec, httptest.NewRequest(http.MethodGet, "/api/me/sync", nil))
	if syncRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me/sync = %d: %s", syncRec.Code, syncRec.Body.String())
	}
	var syncCfg struct {
		SyncToken string `json:"sync_token"`
	}
	_ = json.Unmarshal(syncRec.Body.Bytes(), &syncCfg)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/opds/"+syncCfg.SyncToken, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds = %d: %s", rec.Code, rec.Body.String())
	}
	opdsBody := rec.Body.String()
	if !strings.Contains(opdsBody, "paired-book") {
		t.Errorf("expected paired-book in OPDS feed")
	}
	if strings.Contains(opdsBody, "audio-only-book") {
		t.Errorf("audio-only-book should NOT appear in OPDS feed")
	}

	// 7. Progress saving, annotations (highlights/bookmarks), and M4B/Readaloud packaging MUST work on imported & audio-only books
	progPaired := httptest.NewRecorder()
	srv.Handler().ServeHTTP(progPaired, httptest.NewRequest(http.MethodPut, "/api/books/paired-book/progress", strings.NewReader(`{"chapter_file":"01-one.md","sentence_id":"p001-s0005","position_ms":12345}`)))
	if progPaired.Code != http.StatusOK {
		t.Fatalf("PUT paired-book progress = %d: %s", progPaired.Code, progPaired.Body.String())
	}
	progGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(progGet, httptest.NewRequest(http.MethodGet, "/api/books/paired-book/progress", nil))
	if progGet.Code != http.StatusOK || !strings.Contains(progGet.Body.String(), `"p001-s0005"`) || !strings.Contains(progGet.Body.String(), `12345`) {
		t.Fatalf("GET paired-book progress = %d: %s", progGet.Code, progGet.Body.String())
	}

	progAO := httptest.NewRecorder()
	srv.Handler().ServeHTTP(progAO, httptest.NewRequest(http.MethodPut, "/api/books/audio-only-book/progress", strings.NewReader(`{"chapter_file":"01-track-1.m4a","position_ms":22000}`)))
	if progAO.Code != http.StatusOK {
		t.Fatalf("PUT audio-only-book progress = %d: %s", progAO.Code, progAO.Body.String())
	}

	annRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(annRec, httptest.NewRequest(http.MethodPost, "/api/books/paired-book/annotations", strings.NewReader(`{"kind":"highlight","chapter_file":"01-one.md","sentence_id":"p001-s0005","quote_text":"Hello world"}`)))
	if annRec.Code != http.StatusCreated {
		t.Fatalf("POST paired-book highlight = %d: %s", annRec.Code, annRec.Body.String())
	}

	// Mark as read sets finished_at + percent=100 in both /progress and /api/books
	finRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(finRec, httptest.NewRequest(http.MethodPut, "/api/books/paired-book/progress", strings.NewReader(`{"finished":true}`)))
	if finRec.Code != http.StatusOK || !strings.Contains(finRec.Body.String(), `"finished_at":"`) {
		t.Fatalf("PUT paired-book finished = %d: %s", finRec.Code, finRec.Body.String())
	}
	listRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/books", nil))
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"finished_at":"`) || !strings.Contains(listRec.Body.String(), `"percent":100`) {
		t.Fatalf("expected finished_at and percent=100 in /api/books, got %d: %s", listRec.Code, listRec.Body.String())
	}

	// Mark as unread clears current user's progress without touching highlights
	delProg := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delProg, httptest.NewRequest(http.MethodDelete, "/api/books/paired-book/progress?client_id=test-client", nil))
	if delProg.Code != http.StatusOK {
		t.Fatalf("DELETE paired-book progress = %d: %s", delProg.Code, delProg.Body.String())
	}
	progAfterDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(progAfterDel, httptest.NewRequest(http.MethodGet, "/api/books/paired-book/progress", nil))
	if progAfterDel.Code != http.StatusOK || !strings.Contains(progAfterDel.Body.String(), `"progress":null`) {
		t.Fatalf("expected null progress after DELETE, got %d: %s", progAfterDel.Code, progAfterDel.Body.String())
	}
	annsAfterDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(annsAfterDel, httptest.NewRequest(http.MethodGet, "/api/books/paired-book/annotations", nil))
	if annsAfterDel.Code != http.StatusOK || !strings.Contains(annsAfterDel.Body.String(), "Hello world") {
		t.Fatalf("expected highlights preserved after DELETE progress, got %d: %s", annsAfterDel.Code, annsAfterDel.Body.String())
	}

	pkgPaired := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pkgPaired, httptest.NewRequest(http.MethodPost, "/api/books/paired-book/package", strings.NewReader(`{"m4b":true,"readaloud":true}`)))
	if pkgPaired.Code != http.StatusAccepted {
		t.Fatalf("POST paired-book package = %d: %s", pkgPaired.Code, pkgPaired.Body.String())
	}
	var pkgPairedJob db.JobRow
	_ = json.Unmarshal(pkgPaired.Body.Bytes(), &pkgPairedJob)

	pkgAO := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pkgAO, httptest.NewRequest(http.MethodPost, "/api/books/audio-only-book/package", strings.NewReader(`{"m4b":true}`)))
	if pkgAO.Code != http.StatusAccepted {
		t.Fatalf("POST audio-only-book package = %d: %s", pkgAO.Code, pkgAO.Body.String())
	}
	var pkgAOJob db.JobRow
	_ = json.Unmarshal(pkgAO.Body.Bytes(), &pkgAOJob)

	// Wait for the package job on paired-book to finish before testing in-place realign
	// (align rejects concurrent work on the same slug to avoid mutating alignment.json mid-package).
	waitForJobStatus(t, srv.DB, pkgPairedJob.ID, "done")
	waitForJobStatus(t, srv.DB, pkgAOJob.ID, "done")

	// 8. In-place Re-align without upload_id succeeds on already-imported paired book
	realignRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(realignRec, httptest.NewRequest(http.MethodPost, "/api/books/paired-book/align", strings.NewReader(`{"use_cache":false}`)))
	if realignRec.Code != http.StatusAccepted {
		t.Fatalf("POST in-place realign = %d: %s", realignRec.Code, realignRec.Body.String())
	}
	var realignJob db.JobRow
	_ = json.Unmarshal(realignRec.Body.Bytes(), &realignJob)
	waitForJobStatus(t, srv.DB, realignJob.ID, "done")
}

func TestChunkedUploadAndImportAudioAndAlign(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Init chunked upload session
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/uploads/init", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/uploads/init = %d: %s", rec.Code, rec.Body.String())
	}
	var initResp struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initResp); err != nil || initResp.UploadID == "" {
		t.Fatalf("bad init resp: %s", rec.Body.String())
	}

	// 2. Reject path traversal & unsupported file extensions on chunk upload
	for _, badName := range []string{"../evil.m4a", "sub/file.m4a", "script.sh", ".hidden.m4a"} {
		r := httptest.NewRecorder()
		srv.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/uploads/"+initResp.UploadID+"/chunk?filename="+badName+"&offset=0", bytes.NewReader([]byte("x"))))
		if r.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for filename %q, got %d", badName, r.Code)
		}
	}

	// 3. Upload two chunks of a file and verify exact reassembly on disk
	r1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(r1, httptest.NewRequest(http.MethodPost, "/api/uploads/"+initResp.UploadID+"/chunk?filename=Chapter1.m4a&offset=0", bytes.NewReader([]byte("HELLO-"))))
	if r1.Code != http.StatusOK {
		t.Fatalf("chunk 0 = %d: %s", r1.Code, r1.Body.String())
	}
	r2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(r2, httptest.NewRequest(http.MethodPost, "/api/uploads/"+initResp.UploadID+"/chunk?filename=Chapter1.m4a&offset=6", bytes.NewReader([]byte("WORLD"))))
	if r2.Code != http.StatusOK {
		t.Fatalf("chunk 1 = %d: %s", r2.Code, r2.Body.String())
	}
	assembled, err := os.ReadFile(filepath.Join(srv.Cfg.CacheDir, "uploads", initResp.UploadID, "Chapter1.m4a"))
	if err != nil || string(assembled) != "HELLO-WORLD" {
		t.Fatalf("unexpected assembled bytes %q err=%v", string(assembled), err)
	}

	// 4. Trigger audio-only import job from upload session & verify source_title is populated
	rImp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rImp, httptest.NewRequest(http.MethodPost, "/api/books/import-audio", strings.NewReader(`{"upload_id":"`+initResp.UploadID+`","slug":"my-audio","source_title":"American Gods"}`)))
	if rImp.Code != http.StatusAccepted {
		t.Fatalf("POST /api/books/import-audio = %d: %s", rImp.Code, rImp.Body.String())
	}
	var job struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		ParamsJSON string `json:"params_json"`
	}
	_ = json.Unmarshal(rImp.Body.Bytes(), &job)
	if job.Kind != "import_audio" {
		t.Fatalf("expected kind=import_audio, got %q", job.Kind)
	}
	if !strings.Contains(job.ParamsJSON, `"source_title":"American Gods"`) {
		t.Fatalf("expected source_title in import_audio job params, got %s", job.ParamsJSON)
	}

	// 5. Pair uploaded audio onto existing EPUB book (`demo-book`) -> enqueues align job
	rInit2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rInit2, httptest.NewRequest(http.MethodPost, "/api/uploads/init", nil))
	var init2 struct {
		UploadID string `json:"upload_id"`
	}
	_ = json.Unmarshal(rInit2.Body.Bytes(), &init2)
	rCh := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rCh, httptest.NewRequest(http.MethodPost, "/api/uploads/"+init2.UploadID+"/chunk?filename=book.m4b&offset=0", bytes.NewReader([]byte("audio"))))
	if rCh.Code != http.StatusOK {
		t.Fatalf("chunk m4b = %d", rCh.Code)
	}

	rAlign := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rAlign, httptest.NewRequest(http.MethodPost, "/api/books/demo-book/align", strings.NewReader(`{"upload_id":"`+init2.UploadID+`","narrator":"Human Reader"}`)))
	if rAlign.Code != http.StatusAccepted {
		t.Fatalf("POST /api/books/demo-book/align = %d: %s", rAlign.Code, rAlign.Body.String())
	}
	var alignJob struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(rAlign.Body.Bytes(), &alignJob)
	if alignJob.Kind != "align" {
		t.Fatalf("expected kind=align, got %q", alignJob.Kind)
	}

	waitForJobStatus(t, srv.DB, job.ID, "done")
	waitForJobStatus(t, srv.DB, alignJob.ID, "done")
}

func TestRevertImportedBookToTTS(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Seed an imported EPUB-backed book with chapter audio & packaged exports
	pairedDir := filepath.Join(srv.Cfg.BooksDir, "revert-me")
	for _, sub := range []string{"out/audio", "out/m4b", "out/readaloud"} {
		if err := os.MkdirAll(filepath.Join(pairedDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(pairedDir, "original.epub"), []byte("PK\x03\x04"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "book.toml"), []byte(
		"title = \"Revert Me\"\nauthor = \"Author\"\nnarrator = \"Human Reader\"\naudio_source = \"imported\"\nvoice = \"\"\nlang = \"\"\nspeed = 0\n\n[[chapters]]\ntitle = \"Chapter 1\"\nfile = \"01-one.md\"\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "alignment.json"), []byte(
		`{"version":1,"source":"imported","chapters":[{"index":1,"title":"Chapter 1","file":"01-one.md","stem":"01-one","audio":"audio/01-one.m4a","duration_ms":60000,"segments":[]}]}`,
	), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "audio", "01-one.m4a"), []byte("audio"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "m4b", "book.m4b"), []byte("m4b"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "out", "readaloud", "book.epub"), []byte("ra"), 0o644)

	// Seed an audio-only book (must reject revert)
	aoDir := filepath.Join(srv.Cfg.BooksDir, "ao-no-revert")
	_ = os.MkdirAll(filepath.Join(aoDir, "out", "audio"), 0o755)
	_ = os.WriteFile(filepath.Join(aoDir, "book.toml"), []byte(
		"title = \"Audio Only\"\naudio_source = \"imported\"\n\n[[chapters]]\ntitle = \"Track 1\"\nfile = \"01-t.m4a\"\n",
	), 0o644)

	if err := srv.Lib.SyncAll(); err != nil {
		t.Fatal(err)
	}

	// Audio-only book cannot revert to TTS
	rBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rBad, httptest.NewRequest(http.MethodPost, "/api/books/ao-no-revert/revert-tts", nil))
	if rBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 reverting audio-only book, got %d: %s", rBad.Code, rBad.Body.String())
	}

	// EPUB-backed imported book reverts cleanly to Kokoro TTS mode
	rOk := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rOk, httptest.NewRequest(http.MethodPost, "/api/books/revert-me/revert-tts", nil))
	if rOk.Code != http.StatusOK {
		t.Fatalf("POST revert-tts = %d: %s", rOk.Code, rOk.Body.String())
	}
	var detail struct {
		Summary struct {
			AudioSource      string `json:"audio_source"`
			Narrator         string `json:"narrator"`
			Voice            string `json:"voice"`
			RenderedChapters int    `json:"rendered_chapters"`
			HasM4B           bool   `json:"has_m4b"`
			HasReadaloud     bool   `json:"has_readaloud"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(rOk.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Summary.AudioSource != "tts" || detail.Summary.Narrator != "" || detail.Summary.Voice == "" {
		t.Fatalf("unexpected reverted summary: %+v", detail.Summary)
	}
	if detail.Summary.RenderedChapters != 0 || detail.Summary.HasM4B || detail.Summary.HasReadaloud {
		t.Fatalf("expected cleared imported audio & exports, got: %+v", detail.Summary)
	}
	if _, err := os.Stat(filepath.Join(pairedDir, "out", "alignment.json")); !os.IsNotExist(err) {
		t.Fatalf("expected alignment.json removed after revert")
	}

	// TTS render is now allowed again (202 Accepted)
	rRender := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rRender, httptest.NewRequest(http.MethodPost, "/api/books/revert-me/render", strings.NewReader(`{"only":[1]}`)))
	if rRender.Code != http.StatusAccepted {
		t.Fatalf("expected 202 rendering reverted book, got %d: %s", rRender.Code, rRender.Body.String())
	}
	var renderJob db.JobRow
	_ = json.Unmarshal(rRender.Body.Bytes(), &renderJob)
	waitForJobStatus(t, srv.DB, renderJob.ID, "done")
}

func TestBulkAlignAndCancelQueuedAPI(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Create an enabled external root holding source EPUBs and M4B audio tracks.
	extRoot := t.TempDir()
	rootID := "ext-audio-root"
	if err := srv.DB.UpsertLibraryRoot(db.LibraryRootRow{
		ID:      rootID,
		Name:    "External",
		Kind:    "mixed",
		Path:    extRoot,
		Enabled: true,
		Status:  "ok",
	}); err != nil {
		t.Fatal(err)
	}

	seedReadyBook := func(slug, title string, aligned bool) {
		epubPath := filepath.Join(extRoot, slug+".epub")
		audioPath := filepath.Join(extRoot, slug+".m4b")
		if err := os.WriteFile(epubPath, []byte("fake epub"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(audioPath, []byte("fake m4b"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := srv.DB.UpsertBook(db.BookRow{
			Slug:          slug,
			Title:         title,
			Author:        "Author",
			AudioSource:   "imported",
			Origin:        "external",
			HasEPUB:       true,
			EpubExtracted: false,
			HasAlignment:  aligned,
		}); err != nil {
			t.Fatal(err)
		}
		if err := srv.DB.UpsertBookSource(db.BookSourceRow{
			ID:         "src-ep-" + slug,
			BookSlug:   slug,
			RootID:     rootID,
			MediaKind:  "epub",
			SourcePath: epubPath,
		}); err != nil {
			t.Fatal(err)
		}
		if err := srv.DB.ReplaceBookAudioTracks(slug, []db.BookAudioTrackRow{{
			BookSlug:   slug,
			TrackID:    "t000",
			TrackIndex: 0,
			SourcePath: audioPath,
			Ext:        ".m4b",
			Codec:      "aac",
			DurationMS: 60000,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	seedReadyBook("ready-one", "Ready One", false)
	seedReadyBook("ready-two", "Ready Two", false)
	seedReadyBook("already-synced", "Already Synced", true)
	if err := srv.DB.UpsertBook(db.BookRow{
		Slug:        "ebook-only",
		Title:       "Ebook Only",
		Author:      "Author",
		AudioSource: "tts",
		Origin:      "external",
		HasEPUB:     true,
	}); err != nil {
		t.Fatal(err)
	}

	// Empty request rejected with 400
	rBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rBad, httptest.NewRequest(http.MethodPost, "/api/books/align-bulk", strings.NewReader(`{}`)))
	if rBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty align-bulk, got %d: %s", rBad.Code, rBad.Body.String())
	}

	// Explicit slugs mix: ready-one + already-synced + ebook-only (not ready) + duplicate ready-one
	rMix := httptest.NewRecorder()
	srv.Handler().ServeHTTP(
		rMix,
		httptest.NewRequest(
			http.MethodPost,
			"/api/books/align-bulk",
			strings.NewReader(`{"slugs":["ready-one","already-synced","ebook-only","ready-one"]}`),
		),
	)
	if rMix.Code != http.StatusAccepted {
		t.Fatalf("POST /api/books/align-bulk (slugs) = %d: %s", rMix.Code, rMix.Body.String())
	}
	var mixResp struct {
		OK            bool        `json:"ok"`
		Queued        int         `json:"queued"`
		AlreadyActive int         `json:"already_active"`
		AlreadySynced int         `json:"already_synced"`
		Skipped       int         `json:"skipped"`
		Jobs          []db.JobRow `json:"jobs"`
	}
	if err := json.Unmarshal(rMix.Body.Bytes(), &mixResp); err != nil {
		t.Fatal(err)
	}
	if mixResp.Queued != 1 || mixResp.AlreadySynced != 1 || mixResp.Skipped != 1 || len(mixResp.Jobs) != 1 || mixResp.Jobs[0].BookSlug != "ready-one" {
		t.Fatalf("unexpected mix align-bulk response: %+v", mixResp)
	}

	// all_ready=true queues ready-two (and skips already-synced + demo-book; ready-one is either already_active or done by fakeWorker)
	rAll := httptest.NewRecorder()
	srv.Handler().ServeHTTP(
		rAll,
		httptest.NewRequest(http.MethodPost, "/api/books/align-bulk", strings.NewReader(`{"all_ready":true}`)),
	)
	if rAll.Code != http.StatusAccepted {
		t.Fatalf("POST /api/books/align-bulk (all_ready) = %d: %s", rAll.Code, rAll.Body.String())
	}
	var allResp struct {
		Queued int         `json:"queued"`
		Jobs   []db.JobRow `json:"jobs"`
	}
	if err := json.Unmarshal(rAll.Body.Bytes(), &allResp); err != nil {
		t.Fatal(err)
	}
	if allResp.Queued < 1 {
		t.Fatalf("expected at least 1 queued job for all_ready, got %+v", allResp)
	}
	foundReadyTwo := false
	for _, j := range allResp.Jobs {
		if j.BookSlug == "ready-two" {
			foundReadyTwo = true
			break
		}
	}
	if !foundReadyTwo {
		t.Fatalf("expected ready-two queued in all_ready response, got %+v", allResp.Jobs)
	}

	// Seed a queued job directly in DB and verify POST /api/jobs/cancel-queued cancels it.
	if err := srv.DB.CreateJob(db.JobRow{
		ID:        "queued-cancel-me",
		BookSlug:  "ready-two",
		Kind:      "align",
		Status:    "queued",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	rCancel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rCancel, httptest.NewRequest(http.MethodPost, "/api/jobs/cancel-queued", nil))
	if rCancel.Code != http.StatusOK {
		t.Fatalf("POST /api/jobs/cancel-queued = %d: %s", rCancel.Code, rCancel.Body.String())
	}
	var cancelResp struct {
		OK        bool  `json:"ok"`
		Cancelled int64 `json:"cancelled"`
	}
	if err := json.Unmarshal(rCancel.Body.Bytes(), &cancelResp); err != nil {
		t.Fatal(err)
	}
	if !cancelResp.OK || cancelResp.Cancelled < 1 {
		t.Fatalf("expected cancelled >= 1, got %+v", cancelResp)
	}
	got, _ := srv.DB.GetJob("queued-cancel-me")
	if got == nil || got.Status != "cancelled" {
		t.Fatalf("expected queued-cancel-me to be cancelled, got %+v", got)
	}
	waitForAllJobsIdle(t, srv.DB)
}
