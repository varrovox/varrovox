package watch_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/watch"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type stubWorker struct{}

func (stubWorker) Extract(context.Context, string, string, bool) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: "imported"}, nil
}
func (stubWorker) ExtractWithOpts(context.Context, worker.ExtractOpts) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: "imported"}, nil
}
func (stubWorker) Scan(context.Context, string) (map[string]any, error) { return map[string]any{}, nil }
func (stubWorker) Prep(context.Context, string, worker.ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{"lexicon":[],"sentence_edits":[],"sentence_skips":[]}`), nil
}
func (stubWorker) Say(context.Context, string, string, bool, string, string, float64, string, *model.LexiconEntry) (*worker.SayResult, error) {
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
func (stubWorker) PackageWithOpts(context.Context, string, worker.PackageOpts, worker.ProgressFunc) (*worker.PackageResult, error) {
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

func newWatchEnv(t *testing.T) (string, *db.DB, *watch.Watcher) {
	t.Helper()
	tmp := t.TempDir()
	inbox := filepath.Join(tmp, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "watch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	hub := events.NewHub()
	t.Cleanup(hub.Close)
	lib := &library.Service{BooksDir: filepath.Join(tmp, "books"), DB: database}
	jm := jobs.NewManager(database, lib, stubWorker{}, nil, hub)
	t.Cleanup(jm.Close)

	return inbox, database, watch.NewWatcher(inbox, database, jm)
}

func TestWatcherStabilizesCachesHashesAndPrunesDeleted(t *testing.T) {
	inbox, database, w := newWatchEnv(t)

	epubPath := filepath.Join(inbox, "test.epub")
	if err := os.WriteFile(epubPath, []byte("fake epub content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// First tick records size without enqueuing yet.
	w.ScanOnce()
	if jobsList, _ := database.ListJobs(10); len(jobsList) != 0 {
		t.Fatalf("expected size-stabilization wait on first tick, got %d jobs", len(jobsList))
	}

	// Second tick sees stable size, enqueues extract, and marks seen.
	w.ScanOnce()
	jobsList, _ := database.ListJobs(10)
	if len(jobsList) != 1 || jobsList[0].Kind != "extract" {
		t.Fatalf("expected 1 extract job after second tick, got %+v", jobsList)
	}

	// Third tick deduplicates unchanged file without re-enqueuing.
	w.ScanOnce()
	if jobsList, _ := database.ListJobs(10); len(jobsList) != 1 {
		t.Fatalf("expected still 1 extract job on third tick, got %d", len(jobsList))
	}

	// Replacing deleted file with new content requires stabilization again and enqueues a second extract.
	_ = os.Remove(epubPath)
	w.ScanOnce()
	if err := os.WriteFile(epubPath, []byte("updated epub content v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.ScanOnce()
	if jobsList, _ := database.ListJobs(10); len(jobsList) != 1 {
		t.Fatalf("expected new file to wait one tick for stabilization, got %d jobs", len(jobsList))
	}
	w.ScanOnce()
	if jobsList, _ := database.ListJobs(10); len(jobsList) != 2 {
		t.Fatalf("expected second extract job for updated file, got %d", len(jobsList))
	}
}

func TestWatcherStartAndClosePollsAndEnqueues(t *testing.T) {
	inbox, database, w := newWatchEnv(t)
	w.Interval = 15 * time.Millisecond

	if err := os.WriteFile(filepath.Join(inbox, "dropped.epub"), []byte("stable epub payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.Start()
	t.Cleanup(w.Close)

	deadline := time.Now().Add(3 * time.Second)
	for {
		list, err := database.ListJobs(10)
		if err == nil && len(list) == 1 && list[0].Kind == "extract" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for background watcher to enqueue extract job (got %+v)", list)
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.Close()
}

func TestWatcherHandlesAudiobooksAndPairedFolders(t *testing.T) {
	inbox, database, w := newWatchEnv(t)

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
	w.ScanOnce()
	if list, _ := database.ListJobs(10); len(list) != 0 {
		t.Fatalf("expected 0 jobs on first tick, got %d", len(list))
	}

	// Simulate mid-copy mutation in pairedDir before Tick 2 -> pairedDir must wait one more tick!
	_ = os.WriteFile(filepath.Join(pairedDir, "Chapter 2.m4a"), []byte("ch2-bytes"), 0o644)

	// Tick 2: loose .m4b and audioDir stabilize -> 2 import_audio jobs; pairedDir waits!
	w.ScanOnce()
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
	w.ScanOnce()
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
	w.ScanOnce()
	if list4, _ := database.ListJobs(10); len(list4) != 3 {
		t.Fatalf("expected still 3 jobs on tick 4, got %d", len(list4))
	}
}

func TestWatcherConvertibleFormatsAndBookletGuard(t *testing.T) {
	watchDir, database, w := newWatchEnv(t)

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

	w.ScanOnce() // tick 1: record sizes
	w.ScanOnce() // tick 2: stable -> enqueue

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

	// A sibling audiobook folder with identical audio and no booklet files shares the same dedup fingerprint
	audioOnlyDir := filepath.Join(watchDir, "Audio Without Booklet Copy")
	_ = os.MkdirAll(audioOnlyDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioOnlyDir, "01.mp3"), []byte("mp3-data"), 0o644)
	w.ScanOnce()
	w.ScanOnce()
	if dupList, _ := database.ListJobs(20); len(dupList) != 4 {
		t.Fatalf("expected audiobook folder without companion PDF/TXT to deduplicate against Audio With Booklet, got %d jobs", len(dupList))
	}

	// Non-audio folder containing both README.txt and Brief.pdf must pick Brief.pdf, not README.txt
	docFolder := filepath.Join(watchDir, "Doc Folder")
	_ = os.MkdirAll(docFolder, 0o755)
	_ = os.WriteFile(filepath.Join(docFolder, "README.txt"), []byte("notes"), 0o644)
	_ = os.WriteFile(filepath.Join(docFolder, "Report.pdf"), []byte("%PDF-1.4"), 0o644)
	w.ScanOnce()
	w.ScanOnce()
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

func TestWatcherIgnoresSymlinks(t *testing.T) {
	tmp := t.TempDir()
	watchDir := filepath.Join(tmp, "watch")
	outsideDir := filepath.Join(tmp, "secret")
	_ = os.MkdirAll(watchDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)

	secretFile := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(secretFile, []byte("TOP SECRET ENV CONTENT"), 0o600)
	if err := os.Symlink(secretFile, filepath.Join(watchDir, "leak.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	subDir := filepath.Join(watchDir, "Dropped Book")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.Symlink(secretFile, filepath.Join(subDir, "nested-leak.txt"))
	_ = os.Symlink(outsideDir, filepath.Join(watchDir, "symlinked-dir"))

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	jm := jobs.NewManager(database, nil, nil, nil, events.NewHub())
	defer jm.Close()

	w := watch.NewWatcher(watchDir, database, jm)
	w.ScanOnce()
	w.ScanOnce()
	list, err := database.ListJobs(20)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("expected watch folder to ignore all symlinks, but enqueued %d job(s): %+v", len(list), list)
	}
}
