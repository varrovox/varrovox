package watch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type stubWorker struct{}

func (stubWorker) Extract(context.Context, string, string, bool) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: "imported"}, nil
}
func (stubWorker) Scan(context.Context, string) (map[string]any, error) { return map[string]any{}, nil }
func (stubWorker) Prep(context.Context, string, worker.ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{"lexicon":[],"sentence_edits":[],"sentence_skips":[]}`), nil
}
func (stubWorker) Say(context.Context, string, string, bool, string, string, float64, string, *worker.SayOverride) (*worker.SayResult, error) {
	return &worker.SayResult{}, nil
}
func (stubWorker) Proof(context.Context, string, bool, string) (*worker.ProofResult, error) {
	return &worker.ProofResult{}, nil
}
func (stubWorker) Render(context.Context, string, []int, worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (stubWorker) Package(context.Context, string, bool, bool, bool, worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{}, nil
}
func (stubWorker) ImportAudio(context.Context, worker.ImportAudioOpts, worker.ProgressFunc) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{}, nil
}
func (stubWorker) Align(context.Context, worker.AlignOpts, worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{}, nil
}
func (stubWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Mode: "stub"} }
func (stubWorker) Close() error                { return nil }

func TestWatcherStabilizesCachesHashesAndPrunesDeleted(t *testing.T) {
	tmp := t.TempDir()
	inbox := filepath.Join(tmp, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "watch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	lib := &library.Service{BooksDir: filepath.Join(tmp, "books"), DB: database}
	jm := jobs.NewManager(database, lib, stubWorker{}, nil, jobs.NewHub())
	defer jm.Close()

	w := NewWatcher(inbox, database, jm)
	epubPath := filepath.Join(inbox, "test.epub")
	if err := os.WriteFile(epubPath, []byte("fake epub content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// First tick records size without hashing/enqueuing yet
	w.scanOnce()
	if len(w.hashCache) != 0 {
		t.Fatalf("expected size-stabilization wait on first tick")
	}

	// Second tick hashes once, caches hash, enqueues extract, and marks seen
	w.scanOnce()
	if len(w.hashCache) != 1 {
		t.Fatalf("expected 1 cached hash after second tick, got %d", len(w.hashCache))
	}
	origEntry := w.hashCache[epubPath]
	if origEntry.sha == "" {
		t.Fatalf("expected non-empty cached sha")
	}
	seen, _ := database.IsWatchSeen(origEntry.sha)
	if !seen {
		t.Fatalf("expected file marked seen after enqueue")
	}

	// Third tick reuses cached hash without re-enqueuing
	w.scanOnce()
	jobsList, _ := database.ListJobs(10)
	if len(jobsList) != 1 {
		t.Fatalf("expected exactly 1 extract job, got %d", len(jobsList))
	}

	// Deleting file prunes in-memory maps
	_ = os.Remove(epubPath)
	w.scanOnce()
	if len(w.seenSize) != 0 || len(w.hashCache) != 0 {
		t.Fatalf("expected maps pruned after delete: seenSize=%d hashCache=%d", len(w.seenSize), len(w.hashCache))
	}
}

func TestExportArtifactPreservesLayout(t *testing.T) {
	tmp := t.TempDir()
	fmtRoot := filepath.Join(tmp, "out", "m4b")
	src := filepath.Join(fmtRoot, "Author Name", "Book (2024)", "Book.m4b")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("m4b-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	destRoot := filepath.Join(tmp, "exports")
	dst, err := ExportArtifact(src, fmtRoot, destRoot)
	if err != nil {
		t.Fatalf("export artifact: %v", err)
	}
	want := filepath.Join(destRoot, "Author Name", "Book (2024)", "Book.m4b")
	if dst != want {
		t.Fatalf("expected %q, got %q", want, dst)
	}
	raw, err := os.ReadFile(dst)
	if err != nil || string(raw) != "m4b-bytes" {
		t.Fatalf("unexpected exported content: %q err=%v", string(raw), err)
	}
}

func TestWatcherHandlesAudiobooksAndPairedFolders(t *testing.T) {
	tmp := t.TempDir()
	inbox := filepath.Join(tmp, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "watch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	lib := &library.Service{BooksDir: filepath.Join(tmp, "books"), DB: database}
	jm := jobs.NewManager(database, lib, stubWorker{}, nil, jobs.NewHub())
	defer jm.Close()
	w := NewWatcher(inbox, database, jm)

	// 1. Loose standalone .m4b audiobook
	m4bPath := filepath.Join(inbox, "Solo Book.m4b")
	_ = os.WriteFile(m4bPath, []byte("fake m4b audio bytes"), 0o644)

	// 2. Multi-file audiobook folder (no EPUB)
	audioDir := filepath.Join(inbox, "Multi Track Audio")
	_ = os.MkdirAll(audioDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioDir, "Chapter 1.m4a"), []byte("track-1"), 0o644)

	// 3. Paired folder containing BOTH .epub + audio files
	pairedDir := filepath.Join(inbox, "Galaxy Paired")
	_ = os.MkdirAll(pairedDir, 0o755)
	_ = os.WriteFile(filepath.Join(pairedDir, "galaxy.epub"), []byte("epub-bytes"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedDir, "Chapter 1.m4a"), []byte("ch1-bytes"), 0o644)

	// Tick 1: records initial state without enqueuing anything
	w.scanOnce()
	if list, _ := database.ListJobs(10); len(list) != 0 {
		t.Fatalf("expected 0 jobs on first tick, got %d", len(list))
	}

	// Simulate mid-copy mutation in pairedDir before Tick 2 -> pairedDir must wait one more tick!
	_ = os.WriteFile(filepath.Join(pairedDir, "Chapter 2.m4a"), []byte("ch2-bytes"), 0o644)

	// Tick 2: loose .m4b and audioDir stabilize -> 2 import_audio jobs; pairedDir waits!
	w.scanOnce()
	list2, _ := database.ListJobs(10)
	if len(list2) != 2 {
		t.Fatalf("expected 2 jobs after tick 2 (pairedDir still mutating), got %d", len(list2))
	}
	for _, j := range list2 {
		if j.Kind != "import_audio" {
			t.Fatalf("expected import_audio job, got %q", j.Kind)
		}
	}

	// Tick 3: pairedDir is now stable -> enqueues align job
	w.scanOnce()
	list3, _ := database.ListJobs(10)
	if len(list3) != 3 {
		t.Fatalf("expected 3 jobs after tick 3, got %d", len(list3))
	}
	alignCount := 0
	foundTitles := map[string]bool{}
	for _, j := range list3 {
		if j.Kind == "align" {
			alignCount++
		}
		for _, expected := range []string{"Solo Book", "Multi Track Audio", "Galaxy Paired"} {
			if strings.Contains(j.ParamsJSON, `"source_title":"`+expected+`"`) {
				foundTitles[expected] = true
			}
		}
	}
	if alignCount != 1 {
		t.Fatalf("expected 1 align job for paired folder, got %d", alignCount)
	}
	if len(foundTitles) != 3 {
		t.Fatalf("expected source_title set on all 3 watch jobs, got %v", foundTitles)
	}

	// Tick 4: no duplicate jobs
	w.scanOnce()
	if list4, _ := database.ListJobs(10); len(list4) != 3 {
		t.Fatalf("expected still 3 jobs on tick 4, got %d", len(list4))
	}

	// Deleting pairedDir prunes in-memory state cleanly
	_ = os.RemoveAll(pairedDir)
	w.scanOnce()
	if _, ok := w.seenState[pairedDir]; ok {
		t.Fatalf("expected deleted pairedDir pruned from seenState")
	}
}

func TestWatcherConvertibleFormatsAndBookletGuard(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "watch_conv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	watchDir := filepath.Join(tmp, "inbox")
	_ = os.MkdirAll(watchDir, 0o755)
	lib := &library.Service{BooksDir: filepath.Join(tmp, "books"), DB: database}
	jm := jobs.NewManager(database, lib, stubWorker{}, nil, jobs.NewHub())
	defer jm.Close()
	w := NewWatcher(watchDir, database, jm)

	// 1. Loose convertible ebook (.azw3) and loose .pdf -> extract
	_ = os.WriteFile(filepath.Join(watchDir, "Kindle Book.azw3"), []byte("azw3-bytes"), 0o644)
	_ = os.WriteFile(filepath.Join(watchDir, "Brief.pdf"), []byte("%PDF-1.4"), 0o644)

	// 2. Audiobook folder with companion booklet.pdf + README.txt -> must stay import_audio (NOT align!)
	audWithBooklet := filepath.Join(watchDir, "Audio With Booklet")
	_ = os.MkdirAll(audWithBooklet, 0o755)
	_ = os.WriteFile(filepath.Join(audWithBooklet, "01.mp3"), []byte("mp3-data"), 0o644)
	_ = os.WriteFile(filepath.Join(audWithBooklet, "Supplemental.pdf"), []byte("%PDF-1.4"), 0o644)
	_ = os.WriteFile(filepath.Join(audWithBooklet, "README.txt"), []byte("notes"), 0o644)

	// 3. Paired folder with .azw3 + .mp3 -> align
	pairedAZW3 := filepath.Join(watchDir, "Paired Kindle Audio")
	_ = os.MkdirAll(pairedAZW3, 0o755)
	_ = os.WriteFile(filepath.Join(pairedAZW3, "book.azw3"), []byte("azw3-data"), 0o644)
	_ = os.WriteFile(filepath.Join(pairedAZW3, "01.mp3"), []byte("mp3-data"), 0o644)

	w.scanOnce() // tick 1: record sizes
	w.scanOnce() // tick 2: stable -> enqueue

	list, _ := database.ListJobs(20)
	if len(list) != 4 {
		t.Fatalf("expected 4 jobs, got %d: %+v", len(list), list)
	}
	kindsByTitle := map[string]string{}
	for _, j := range list {
		for _, title := range []string{"Kindle Book", "Brief", "Audio With Booklet", "Paired Kindle Audio"} {
			if strings.Contains(j.ParamsJSON, `"source_title":"`+title+`"`) {
				kindsByTitle[title] = j.Kind
			}
		}
	}
	if kindsByTitle["Kindle Book"] != "extract" {
		t.Fatalf("expected Kindle Book -> extract, got %q", kindsByTitle["Kindle Book"])
	}
	if kindsByTitle["Brief"] != "extract" {
		t.Fatalf("expected Brief.pdf -> extract, got %q", kindsByTitle["Brief"])
	}
	if kindsByTitle["Audio With Booklet"] != "import_audio" {
		t.Fatalf("expected Audio With Booklet -> import_audio (not hijacked by booklet.pdf), got %q", kindsByTitle["Audio With Booklet"])
	}
	if kindsByTitle["Paired Kindle Audio"] != "align" {
		t.Fatalf("expected Paired Kindle Audio -> align, got %q", kindsByTitle["Paired Kindle Audio"])
	}

	// Verify audiobook folder fingerprint excludes Supplemental.pdf/README.txt (backward compatible with audio-only)
	audioOnlyDir := filepath.Join(tmp, "audio-only-check")
	_ = os.MkdirAll(audioOnlyDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioOnlyDir, "01.mp3"), []byte("mp3-data"), 0o644)
	expectedAudioFP, err := fingerprintDir(audioOnlyDir, []string{"01.mp3"})
	if err != nil {
		t.Fatal(err)
	}
	seen, err := database.IsWatchSeen(expectedAudioFP)
	if err != nil || !seen {
		t.Fatalf("expected audiobook folder with companion PDF/TXT to share identical audio-only fingerprint %q (seen=%v err=%v)", expectedAudioFP, seen, err)
	}

	// Non-audio folder containing both README.txt and Brief.pdf must pick Brief.pdf, not README.txt
	docFolder := filepath.Join(watchDir, "Doc Folder")
	_ = os.MkdirAll(docFolder, 0o755)
	_ = os.WriteFile(filepath.Join(docFolder, "README.txt"), []byte("notes"), 0o644)
	_ = os.WriteFile(filepath.Join(docFolder, "Report.pdf"), []byte("%PDF-1.4"), 0o644)
	w.scanOnce()
	w.scanOnce()
	list2, _ := database.ListJobs(20)
	foundReport := false
	for _, j := range list2 {
		if strings.Contains(j.ParamsJSON, `"source_title":"Doc Folder"`) {
			if !strings.Contains(j.ParamsJSON, "Report.pdf") {
				t.Fatalf("expected Doc Folder to select Report.pdf over README.txt, got %s", j.ParamsJSON)
			}
			foundReport = true
		}
	}
	if !foundReport {
		t.Fatalf("expected Doc Folder extract job")
	}
}
