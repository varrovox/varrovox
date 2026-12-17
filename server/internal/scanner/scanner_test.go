package scanner_test

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

func makeTestEPUB(t *testing.T, dstPath, title, author, isbn string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)
	add("OEBPS/content.opf", `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>`+title+`</dc:title>
    <dc:creator>`+author+`</dc:creator>
    <dc:language>en</dc:language>
    <dc:date>2010-08-31</dc:date>
    <dc:identifier>urn:isbn:`+isbn+`</dc:identifier>
    <dc:description>&lt;p&gt;Epic fantasy.&lt;/p&gt;</dc:description>
  </metadata>
  <manifest>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="ch1"/></spine>
</package>`)
	add("OEBPS/ch1.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello world.</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeTinyJPEG(t *testing.T, dstPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 20, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 20; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanCalibreEbooksMoveAndOfflineGuard(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "varrovox.db")
	booksDir := filepath.Join(tmp, "managed-books")
	cacheDir := filepath.Join(tmp, "cache")
	ebooksRoot := filepath.Join(tmp, "plex-books")

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// 1. Calibre-style folder with metadata.opf + cover.jpg
	wokDir := filepath.Join(ebooksRoot, "Brandon Sanderson", "The Way of Kings (56)")
	makeTestEPUB(t, filepath.Join(wokDir, "The Way of Kings - Brandon Sanderson.epub"), "Way of Kings Raw", "Sanderson", "9780765326355")
	makeTinyJPEG(t, filepath.Join(wokDir, "cover.jpg"))
	calibreOPF := `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>The Way of Kings</dc:title>
    <dc:creator>Brandon Sanderson</dc:creator>
    <dc:date>2010-08-31</dc:date>
    <meta name="calibre:series" content="The Stormlight Archive"/>
    <meta name="calibre:series_index" content="1"/>
  </metadata>
</package>`
	if err := os.WriteFile(filepath.Join(wokDir, "metadata.opf"), []byte(calibreOPF), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Loose root EPUB
	makeTestEPUB(t, filepath.Join(ebooksRoot, "Loose Book.epub"), "Loose Philosophy", "Jane Doe", "")

	// 3. Unsupported comics/PDFs and .varrovoxignore directory
	comicDir := filepath.Join(ebooksRoot, "Bob Kane", "Batman 1")
	if err := os.MkdirAll(comicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(comicDir, "issue1.cbr"), []byte("comic"), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "guide.pdf"), []byte("pdf"), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, ".varrovoxignore"), []byte("IgnoredDir\n"), 0o644)
	makeTestEPUB(t, filepath.Join(ebooksRoot, "IgnoredDir", "Secret.epub"), "Should Be Ignored", "Nobody", "")

	sc := scanner.NewService(database, booksDir, cacheDir, nil, 0)
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, err := database.ListLibraryRoots()
	if err != nil || len(roots) != 1 {
		t.Fatalf("expected 1 root, got %d (err=%v)", len(roots), err)
	}

	sum, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}
	if sum.EPUBsIndexed != 2 {
		t.Fatalf("EPUBsIndexed = %d, want 2 (summary=%+v)", sum.EPUBsIndexed, sum)
	}
	if sum.SkippedByExt[".cbr"] != 1 || sum.SkippedByExt[".pdf"] != 1 {
		t.Fatalf("expected skipped .cbr and .pdf counts, got %+v", sum.SkippedByExt)
	}

	wok, err := database.GetBook("the-way-of-kings")
	if err != nil || wok == nil {
		t.Fatalf("expected book 'the-way-of-kings', got %v (err=%v)", wok, err)
	}
	if wok.Origin != "external" || !wok.HasEPUB || wok.EpubExtracted {
		t.Fatalf("unexpected external flags: origin=%q has_epub=%v extracted=%v", wok.Origin, wok.HasEPUB, wok.EpubExtracted)
	}
	if wok.Series != "The Stormlight Archive" || wok.SeriesIndex != 1 {
		t.Fatalf("Calibre series enrichment failed: series=%q idx=%v", wok.Series, wok.SeriesIndex)
	}
	if !strings.HasPrefix(wok.CoverPath, "@cache/covers/") {
		t.Fatalf("expected cached cover path, got %q", wok.CoverPath)
	}
	if wok.EpubPartialMD5 == "" {
		t.Fatalf("expected KOReader partial MD5 to be computed on scan")
	}

	// Ensure managed SyncAll NEVER prunes external books!
	lib := &library.Service{BooksDir: booksDir, CacheDir: cacheDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	if stillThere, _ := database.GetBook("the-way-of-kings"); stillThere == nil {
		t.Fatalf("SyncAll pruned external book!")
	}

	// Incremental rescan should skip unchanged files
	sum2, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum2.UnchangedSkipped != 2 || sum2.EPUBsIndexed != 0 {
		t.Fatalf("expected 2 unchanged skips, got %+v", sum2)
	}

	// Save user reading progress, then MOVE the EPUB to a renamed folder -> slug & progress survive!
	_ = database.UpsertProgress(db.ProgressRow{
		UserID: "alice", BookSlug: "the-way-of-kings", ChapterFile: "ch1.md", PositionMS: 12345,
	})
	movedDir := filepath.Join(ebooksRoot, "Sanderson, Brandon", "Stormlight 1 - Way of Kings")
	if err := os.MkdirAll(filepath.Dir(movedDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(wokDir, movedDir); err != nil {
		t.Fatal(err)
	}
	sum3, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum3.MovedRelocated != 1 {
		t.Fatalf("expected MovedRelocated=1, got %+v", sum3)
	}
	prog, _ := database.GetProgress("alice", "the-way-of-kings")
	if prog == nil || prog.PositionMS != 12345 {
		t.Fatalf("reading progress lost across move: %+v", prog)
	}

	// NAS-offline guard: remove/unmount root -> status='offline', books NOT marked missing!
	if err := os.RemoveAll(ebooksRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err == nil {
		t.Fatalf("expected offline error when root disappears")
	}
	rAfter, _ := database.GetLibraryRoot(roots[0].ID)
	if rAfter == nil || rAfter.Status != "offline" {
		t.Fatalf("expected root status offline, got %+v", rAfter)
	}
	wokAfter, _ := database.GetBook("the-way-of-kings")
	if wokAfter == nil || wokAfter.Missing {
		t.Fatalf("offline root should NOT mark books missing: %+v", wokAfter)
	}
}

func TestScanAudiobookHeuristicsAndProvenanceLoopFilter(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "plex-audiobooks")

	// 1. Multi-disc folder (CD1, CD2) -> collapses to 1 audiobook
	for _, rel := range []string{
		"Cressida Cowell/How to Be a Pirate/CD1/01.mp3",
		"Cressida Cowell/How to Be a Pirate/CD2/02.mp3",
	} {
		p := filepath.Join(audioRoot, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("mp3-"+rel), 0o644)
	}

	// 2. LibriVox multi-format folder (.m4b + .mp3 + _64kb.mp3 + .ogg + spectrogram.png + __ia_thumb.jpg)
	lvDir := filepath.Join(audioRoot, "childrenshortstory02_0909_librivox")
	_ = os.MkdirAll(lvDir, 0o755)
	_ = os.WriteFile(filepath.Join(lvDir, "ChildrensShortWorksVol002_librivox.m4b"), []byte("m4b-data-lv"), 0o644)
	_ = os.WriteFile(filepath.Join(lvDir, "story1.mp3"), []byte("mp3-1"), 0o644)
	_ = os.WriteFile(filepath.Join(lvDir, "story1_64kb.mp3"), []byte("mp3-64"), 0o644)
	_ = os.WriteFile(filepath.Join(lvDir, "story1.ogg"), []byte("ogg-1"), 0o644)
	makeTinyJPEG(t, filepath.Join(lvDir, "story1_spectrogram.png"))
	makeTinyJPEG(t, filepath.Join(lvDir, "__ia_thumb.jpg"))

	// 3. Flat series folder of 2 distinct .m4b books ("A to Z Mysteries")
	azDir := filepath.Join(audioRoot, "A to Z Mysteries")
	_ = os.MkdirAll(azDir, 0o755)
	_ = os.WriteFile(filepath.Join(azDir, "A-Z Mysteries - The Absent Author.m4b"), []byte("az-1"), 0o644)
	_ = os.WriteFile(filepath.Join(azDir, "A-Z Mysteries - The Bald Bandit.m4b"), []byte("az-2"), 0o644)

	// 4. Multi-part .m4b book ("story_mankind_0906") sharing one album tag
	smDir := filepath.Join(audioRoot, "story_mankind_0906")
	_ = os.MkdirAll(smDir, 0o755)
	_ = os.WriteFile(filepath.Join(smDir, "StoryOfMankindPart1.m4b"), []byte("sm-1"), 0o644)
	_ = os.WriteFile(filepath.Join(smDir, "StoryOfMankindPart2.m4b"), []byte("sm-2"), 0o644)

	// 5. Varrovox-published .m4b in the same folder -> must be skipped to prevent feedback loop!
	_ = database.UpsertBook(db.BookRow{Slug: "existing-tts-book", Title: "Existing TTS Book", HasEPUB: true, Origin: "managed"})
	pubDir := filepath.Join(audioRoot, "Author X", "Existing TTS Book")
	_ = os.MkdirAll(pubDir, 0o755)
	_ = os.WriteFile(filepath.Join(pubDir, "Existing TTS Book.m4b"), []byte("tts-m4b"), 0o644)

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		base := filepath.Base(p)
		ext := strings.ToLower(filepath.Ext(base))
		tr := &scanner.ProbedTrack{
			Path:       p,
			Ext:        ext,
			DurationMS: 60000,
			Codec:      "aac",
			SampleRate: 44100,
			Channels:   1,
			Tags:       map[string]string{},
		}
		switch {
		case strings.Contains(base, "Absent Author"):
			tr.Tags["album"] = "A-Z Mysteries - The Absent Author"
			tr.Tags["artist"] = "Ron Roy"
			tr.Chapters = []db.EmbeddedChapterMeta{
				{Title: "Ch 1", StartMS: 0, EndMS: 30000},
				{Title: "Ch 2", StartMS: 30000, EndMS: 60000},
			}
		case strings.Contains(base, "Bald Bandit"):
			tr.Tags["album"] = "A-Z Mysteries - The Bald Bandit"
			tr.Tags["artist"] = "Ron Roy"
		case strings.HasPrefix(base, "StoryOfMankind"):
			tr.Tags["album"] = "The Story of Mankind"
			tr.Tags["artist"] = "Hendrik van Loon"
		case strings.Contains(base, "ChildrensShortWorks"):
			tr.Tags["album"] = "Children's Short Works Vol 2"
			tr.Tags["artist"] = "LibriVox"
		case strings.Contains(base, "Existing TTS Book"):
			tr.Tags["album"] = "Existing TTS Book"
			tr.Tags["varrovox_slug"] = "existing-tts-book"
			tr.Tags["varrovox_source"] = "tts"
		default:
			tr.Codec = "mp3"
			tr.Tags["album"] = "How to Be a Pirate"
			tr.Tags["artist"] = "Cressida Cowell"
		}
		return tr, nil
	}

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	sum, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}
	// Expected audiobooks: Pirate (1) + LibriVox (1) + Absent Author (1) + Bald Bandit (1) + Story of Mankind (1) = 5
	if sum.AudiobooksIndexed != 5 {
		t.Fatalf("AudiobooksIndexed = %d, want 5 (summary=%+v)", sum.AudiobooksIndexed, sum)
	}
	if sum.PublishedSkipped != 1 {
		t.Fatalf("PublishedSkipped = %d, want 1", sum.PublishedSkipped)
	}
	// Non-publish root must NOT auto-reassociate published_exports from an untrusted M4B tag.
	if pub, _ := database.GetPublishedExport("existing-tts-book", "m4b"); pub != nil {
		t.Fatalf("non-publish root must not hijack published_exports: %+v", pub)
	}

	// Verify multi-disc collapse produced 2 tracks on 1 book
	pirateTracks, _ := database.ListBookAudioTracks("how-to-be-a-pirate")
	if len(pirateTracks) != 2 {
		t.Fatalf("expected 2 tracks for How to Be a Pirate, got %d", len(pirateTracks))
	}
	// Verify LibriVox dedup chose ONLY the 1 .m4b and used __ia_thumb.jpg (not spectrogram)
	lvTracks, _ := database.ListBookAudioTracks("childrens-short-works-vol-2")
	if len(lvTracks) != 1 || lvTracks[0].Ext != ".m4b" {
		t.Fatalf("expected 1 .m4b track for LibriVox folder, got %+v", lvTracks)
	}
	if cov := scanner.FindAudiobookSidecarCover(audioRoot, lvDir); filepath.Base(cov) != "__ia_thumb.jpg" {
		t.Fatalf("expected __ia_thumb.jpg cover (ignoring spectrogram), got %q", cov)
	}
	// Verify Story of Mankind grouped both .m4b parts into 1 book
	smTracks, _ := database.ListBookAudioTracks("the-story-of-mankind")
	if len(smTracks) != 2 {
		t.Fatalf("expected 2 tracks for The Story of Mankind, got %d", len(smTracks))
	}
	// Verify A to Z Mysteries split into 2 distinct books, with embedded chapter alignment v2!
	lib := &library.Service{BooksDir: filepath.Join(tmp, "books"), CacheDir: filepath.Join(tmp, "cache"), DB: database}
	al, err := lib.BuildExternalAlignment("a-z-mysteries-the-absent-author")
	if err != nil || al == nil {
		t.Fatalf("BuildExternalAlignment failed: %v", err)
	}
	if al.Version != 2 || len(al.Tracks) != 1 || len(al.Chapters) != 2 {
		t.Fatalf("unexpected external alignment v2: %+v", al)
	}
	if len(al.Chapters[1].Clips) != 1 || al.Chapters[1].Clips[0].TrackStartMS != 30000 || al.Chapters[1].Clips[0].TrackEndMS != 60000 {
		t.Fatalf("unexpected chapter 2 clip offsets: %+v", al.Chapters[1].Clips)
	}
}

func TestScannerSecurityDedupMetadataAndOverlap(t *testing.T) {
	outer := t.TempDir()
	secretFile := filepath.Join(outer, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(outer, "media")
	epubRoot := filepath.Join(root, "ebooks")
	audioRoot := filepath.Join(root, "audiobooks")
	cacheDir := filepath.Join(outer, "cache")
	booksDir := filepath.Join(outer, "books")
	_ = os.MkdirAll(epubRoot, 0o755)
	_ = os.MkdirAll(audioRoot, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(booksDir, 0o755)

	// Symlinked sidecar cover pointing outside root must be rejected, and non-image bytes must not be written raw.
	symDir := filepath.Join(audioRoot, "SymBook")
	_ = os.MkdirAll(symDir, 0o755)
	if err := os.Symlink(secretFile, filepath.Join(symDir, "cover.jpg")); err != nil {
		t.Fatal(err)
	}
	if cov := scanner.FindAudiobookSidecarCover(audioRoot, symDir); cov != "" {
		t.Fatalf("symlinked sidecar cover escaped root: got %q", cov)
	}
	badCoverDir := filepath.Join(audioRoot, "BadCoverBook")
	_ = os.MkdirAll(badCoverDir, 0o755)
	badCoverPath := filepath.Join(badCoverDir, "cover.jpg")
	_ = os.WriteFile(badCoverPath, []byte("NOT-AN-IMAGE-SECRET"), 0o644)
	if out := scanner.CacheAudiobookCover(context.Background(), cacheDir, audioRoot, "bad-bytes-fp", badCoverPath, "", "", nil); out != "" {
		t.Fatalf("non-image bytes written to cover cache: %q", out)
	}
	if entries, _ := os.ReadDir(filepath.Join(cacheDir, "covers")); len(entries) != 0 {
		t.Fatalf("expected no cover cache files written for non-image cover, got %d", len(entries))
	}

	// Mixed-format folder with distinct stems must not drop .mp3 chapters just because one .m4b exists.
	mixedDir := filepath.Join(audioRoot, "MixedFolder")
	_ = os.MkdirAll(mixedDir, 0o755)
	fA := filepath.Join(mixedDir, "Book One.m4b")
	fB := filepath.Join(mixedDir, "Book Two.mp3")
	fC := filepath.Join(mixedDir, "Book One.mp3") // same stem -> deduplicated in favor of .m4b
	deduped := scanner.DeduplicateFolderAudioFiles([]string{fA, fB, fC})
	if len(deduped) != 2 {
		t.Fatalf("mixed folder dedup = %v, want 2 files (Book One.m4b + Book Two.mp3)", deduped)
	}

	// Multi-disc collapse must succeed even when a non-audio Artwork/ directory exists alongside CD1/CD2.
	discBook := filepath.Join(audioRoot, "Author", "DiscBook")
	_ = os.MkdirAll(filepath.Join(discBook, "CD1"), 0o755)
	_ = os.MkdirAll(filepath.Join(discBook, "CD2"), 0o755)
	_ = os.MkdirAll(filepath.Join(discBook, "Artwork"), 0o755)
	_ = os.WriteFile(filepath.Join(discBook, "CD1", "01.mp3"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(discBook, "CD2", "01.mp3"), []byte("b"), 0o644)
	_ = os.WriteFile(filepath.Join(discBook, "Artwork", "booklet.pdf"), []byte("pdf"), 0o644)

	// Rescanning an external EPUB preserves user-edited title/tags/voice.
	epDir := filepath.Join(epubRoot, "Author", "KeepTitle")
	_ = os.MkdirAll(epDir, 0o755)
	epPath := filepath.Join(epDir, "KeepTitle.epub")
	makeTestEPUB(t, epPath, "Original Title", "Original Author", "")

	database, err := db.Open(filepath.Join(outer, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	sc := scanner.NewService(database, booksDir, cacheDir, nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		return &scanner.ProbedTrack{
			Path: p, Ext: ".mp3", DurationMS: 30000, Codec: "mp3",
			Tags: map[string]string{"album": "DiscBook", "artist": "Author"},
		}, nil
	}

	// SeedEnvRoots skips overlapping nested root.
	nestedEpub := filepath.Join(epubRoot, "Author")
	if err := sc.SeedEnvRoots([]string{epubRoot, nestedEpub}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots after skipping overlapping nested root, got %d: %+v", len(roots), roots)
	}

	var epubRootID, audioRootID string
	for _, r := range roots {
		if r.Kind == "ebooks" {
			epubRootID = r.ID
		} else {
			audioRootID = r.ID
		}
	}

	if _, err := sc.ScanRoot(context.Background(), audioRootID); err != nil {
		t.Fatalf("audio ScanRoot: %v", err)
	}
	discTracks, _ := database.ListBookAudioTracks("discbook")
	if len(discTracks) != 2 {
		t.Fatalf("expected 2 collapsed tracks for DiscBook despite Artwork/, got %d", len(discTracks))
	}

	if _, err := sc.ScanRoot(context.Background(), epubRootID); err != nil {
		t.Fatalf("epub ScanRoot #1: %v", err)
	}
	b, err := database.GetBook("original-title")
	if err != nil || b == nil {
		t.Fatalf("expected original-title book, got %v err=%v", b, err)
	}
	// Simulate user editing title, tags, and voice via Varrovox (which writes books/<slug>/book.toml),
	// then bumping EPUB mtime to trigger rescan.
	b.Title = "My Custom Edited Title"
	b.Tags = []string{"favorites", "kids"}
	b.Voice = "bf_emma"
	if err := database.UpsertBook(*b); err != nil {
		t.Fatal(err)
	}
	bDir := filepath.Join(booksDir, "original-title")
	_ = os.MkdirAll(bDir, 0o755)
	_ = os.WriteFile(filepath.Join(bDir, "book.toml"), []byte("title = \"My Custom Edited Title\"\nvoice = \"bf_emma\"\ntags = [\"favorites\", \"kids\"]\n"), 0o644)
	future := time.Now().Add(10 * time.Second)
	_ = os.Chtimes(epPath, future, future)

	if _, err := sc.ScanRoot(context.Background(), epubRootID); err != nil {
		t.Fatalf("epub ScanRoot #2: %v", err)
	}
	after, _ := database.GetBook("original-title")
	if after == nil || after.Title != "My Custom Edited Title" || after.Voice != "bf_emma" || len(after.Tags) != 2 {
		t.Fatalf("rescan clobbered user-edited fields: %+v", after)
	}
}

func TestMixedRootPairedUnitStaysSplitAfterUnlinkAndRescan(t *testing.T) {
	tmp := t.TempDir()
	mixedRoot := filepath.Join(tmp, "mixed")
	bookDir := filepath.Join(mixedRoot, "Frank Herbert", "Dune")
	epPath := filepath.Join(bookDir, "Dune.epub")
	auPath := filepath.Join(bookDir, "Dune.m4b")
	makeTestEPUB(t, epPath, "Dune", "Frank Herbert", "")
	_ = os.WriteFile(auPath, []byte("M4B-DUNE"), 0o644)

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		return &scanner.ProbedTrack{
			Path: p, Ext: ".m4b", DurationMS: 600000, Codec: "aac",
			Tags: map[string]string{"album": "Dune", "artist": "Frank Herbert"},
		}, nil
	}
	if err := sc.SeedEnvRoots(nil, nil, []string{mixedRoot}, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	if len(roots) != 1 {
		t.Fatalf("expected 1 mixed root, got %d", len(roots))
	}

	// Scan #1: mixed-root co-located EPUB + M4B index as one paired book ("dune").
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatalf("ScanRoot #1: %v", err)
	}
	paired, _ := database.GetBook("dune")
	if paired == nil || !paired.HasEPUB || !paired.HasExternalAudio {
		t.Fatalf("expected paired dune book, got %+v", paired)
	}

	// Unlink them into separate EPUB ("dune") + Audiobook ("dune-audio") with permanent rejection.
	tracks, _ := database.ListBookAudioTracks("dune")
	chMeta, totDur := scanner.BuildChapterMetaFromTracks(tracks)
	audioSlug := sc.AllocateStandaloneAudioSlug("dune", paired.Title, paired.Author)
	if err := database.UnlinkExternalAudioFromEPUB("dune", audioSlug, db.BookRow{
		Title: "Dune", Author: "Frank Herbert", HasAlignment: true,
		ChapterCount: len(chMeta), RenderedChapters: len(chMeta), TotalDurationMS: totDur, ChaptersMeta: chMeta,
	}, ""); err != nil {
		t.Fatalf("UnlinkExternalAudioFromEPUB: %v", err)
	}

	// Bump mtimes on BOTH files and rescan the mixed root -> must not re-collapse them.
	future := time.Now().Add(15 * time.Second)
	_ = os.Chtimes(epPath, future, future)
	_ = os.Chtimes(auPath, future, future)

	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatalf("ScanRoot #2: %v", err)
	}
	epAfter, _ := database.GetBook("dune")
	auAfter, _ := database.GetBook(audioSlug)
	if epAfter == nil || epAfter.HasExternalAudio || !epAfter.HasEPUB {
		t.Fatalf("mixed-root EPUB was re-merged after unlink + rescan: %+v", epAfter)
	}
	if auAfter == nil || auAfter.HasEPUB || !auAfter.HasExternalAudio {
		t.Fatalf("mixed-root standalone audiobook lost/corrupted after rescan: %+v", auAfter)
	}
}

func TestRealFFmpegProvenanceTagsPreventDuplicateScanLoop(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not available")
	}

	tmp := t.TempDir()
	audioRoot := filepath.Join(tmp, "plex-audiobooks")
	pubPath := filepath.Join(audioRoot, "J.R.R. Tolkien", "The Hobbit (1937)", "The Hobbit.m4b")
	if err := os.MkdirAll(filepath.Dir(pubPath), 0o755); err != nil {
		t.Fatal(err)
	}

	// Build a genuine .m4b stamped with the exact ffmpeg flags used by varrovox/package.py
	cmd := exec.Command(
		"ffmpeg", "-y", "-v", "error",
		"-f", "lavfi", "-i", "sine=frequency=220:duration=1",
		"-c:a", "aac", "-b:a", "64k",
		"-metadata", "title=The Hobbit",
		"-metadata", "album=The Hobbit",
		"-metadata", "artist=J.R.R. Tolkien",
		"-metadata", "varrovox_slug=hobbit-tts",
		"-metadata", "varrovox_source=tts",
		"-metadata", "varrovox_version=1",
		"-movflags", "+faststart+use_metadata_tags",
		"-f", "mp4", pubPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg build provenance m4b failed: %v\n%s", err, string(out))
	}

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Seed the managed book row WITHOUT any published_exports row (simulating DB rebuild!)
	if err := database.UpsertBook(db.BookRow{
		Slug: "hobbit-tts", Title: "The Hobbit", Author: "J.R.R. Tolkien",
		Origin: "managed", HasEPUB: true, EpubExtracted: true, AudioSource: "tts",
	}); err != nil {
		t.Fatal(err)
	}

	// Use REAL ProbeAudioFile (no mock!) to verify real ffprobe reads varrovox_slug and skips the file!
	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, true, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	sum, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}
	if sum.PublishedSkipped != 1 || sum.AudiobooksIndexed != 0 {
		t.Fatalf("expected PublishedSkipped=1 AudiobooksIndexed=0, got %+v", sum)
	}
	books, _ := database.ListBooks()
	if len(books) != 1 || books[0].Slug != "hobbit-tts" {
		t.Fatalf("duplicate audiobook indexed from Varrovox-published M4B! books=%+v", books)
	}
	pub, err := database.GetPublishedExport("hobbit-tts", "m4b")
	wantPubPath, _ := filepath.EvalSymlinks(pubPath)
	if wantPubPath == "" {
		wantPubPath = pubPath
	}
	if err != nil || pub == nil || filepath.Clean(pub.DestPath) != filepath.Clean(wantPubPath) {
		t.Fatalf("expected published_exports to be re-associated on scan, got %+v want %q (err=%v)", pub, wantPubPath, err)
	}

	// Second scan fast-skips known published_exports M4B in Pass 1 without probing it
	// (even if the file contents are replaced with unprobeable bytes).
	if err := os.WriteFile(pubPath, []byte("NOT-AN-AUDIO-FILE"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc.ProbeTrack = scanner.ProbeAudioFile
	sum2, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot #2: %v", err)
	}
	if sum2.PublishedSkipped != 1 || sum2.Errors != 0 {
		t.Fatalf("expected fast-skip PublishedSkipped=1 with 0 errors, got sum=%+v", sum2)
	}
}

func TestMixedRootSkipsVarrovoxPublishedM4BAndPreservesLiveExport(t *testing.T) {
	tmp := t.TempDir()
	mixedRoot := filepath.Join(tmp, "mixed")
	bookFolder := filepath.Join(mixedRoot, "J.R.R. Tolkien", "The Hobbit (1937)")
	epubPath := filepath.Join(bookFolder, "The Hobbit.epub")
	pubM4BPath := filepath.Join(bookFolder, "The Hobbit.m4b")
	makeTestEPUB(t, epubPath, "The Hobbit", "J.R.R. Tolkien", "")
	_ = os.WriteFile(pubM4BPath, []byte("TTS-M4B-PUBLISHED-IN-MIXED-ROOT"), 0o644)

	// Also drop an older orphaned Varrovox-tagged M4B copy elsewhere in the same root.
	orphanPath := filepath.Join(mixedRoot, "Old Folder", "The Hobbit Old.m4b")
	_ = os.MkdirAll(filepath.Dir(orphanPath), 0o755)
	_ = os.WriteFile(orphanPath, []byte("OLD-ORPHAN-M4B"), 0o644)

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Seed the existing EPUB book + a live STALE published_exports pointing to pubM4BPath.
	_ = database.UpsertBook(db.BookRow{
		Slug: "the-hobbit", Title: "The Hobbit", Author: "J.R.R. Tolkien",
		Origin: "external", HasEPUB: true, EpubExtracted: true, AudioSource: "tts",
	})
	resolvedPubM4B, _ := filepath.EvalSymlinks(pubM4BPath)
	if resolvedPubM4B == "" {
		resolvedPubM4B = pubM4BPath
	}
	_ = database.UpsertPublishedExport(db.PublishedExportRow{
		BookSlug: "the-hobbit", Format: "m4b", DestPath: resolvedPubM4B, FastFingerprint: "fp-live", Stale: true,
	})

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		return &scanner.ProbedTrack{
			Path: p, Ext: ".m4b", DurationMS: 60000, Codec: "aac",
			Tags: map[string]string{
				"album":                            "The Hobbit",
				"artist":                           "J.R.R. Tolkien",
				"com.apple.itunes:varrovox_slug":   "the-hobbit",
				"com.apple.itunes:varrovox_source": "tts",
			},
		}, nil
	}
	if err := sc.SeedEnvRoots(nil, nil, []string{mixedRoot}, true, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	sum, err := sc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot mixed: %v", err)
	}
	// Both Varrovox-published M4Bs skipped (in pairedUnit and audioUnit); EPUB stays TTS with HasExternalAudio=false.
	if sum.PublishedSkipped != 2 {
		t.Fatalf("expected PublishedSkipped=2, got %+v", sum)
	}
	b, _ := database.GetBook("the-hobbit")
	if b == nil || b.HasExternalAudio || b.AudioSource != "tts" {
		t.Fatalf("mixed-root published TTS M4B was paired as external audio! book=%+v", b)
	}
	// Orphaned M4B must not overwrite live published_exports path or clear Stale=true.
	pubAfter, _ := database.GetPublishedExport("the-hobbit", "m4b")
	if pubAfter == nil || filepath.Clean(pubAfter.DestPath) != filepath.Clean(resolvedPubM4B) || !pubAfter.Stale {
		t.Fatalf("scanner clobbered live stale published_exports! got %+v", pubAfter)
	}
}

func TestScannerAutoFulfillsBookRequestsAndFollowsMerges(t *testing.T) {
	tmp := t.TempDir()
	ebooksRoot := filepath.Join(tmp, "ebooks")
	audioRoot := filepath.Join(tmp, "audiobooks")
	_ = os.MkdirAll(ebooksRoot, 0o755)
	_ = os.MkdirAll(audioRoot, 0o755)

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Seed an unrestricted reader and a tag-restricted reader.
	if err := database.UpsertUser(db.UserRow{ID: "reader@example.com", DisplayName: "Reader", Role: "reader"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertUser(db.UserRow{ID: "kid@example.com", DisplayName: "Kid", Role: "reader", AllowedTags: []string{"kids"}}); err != nil {
		t.Fatal(err)
	}

	// 1. Reader requests Angela's Ashes (external EPUB) and Dune (audio first, then EPUB merge).
	reqAngela, _, err := database.CreateOrGetBookRequest(db.BookRequestRow{
		ID: "req-angela", UserID: "reader@example.com", UserName: "Reader", Title: "Angela's Ashes", Author: "Frank McCourt",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqKidAngela, _, err := database.CreateOrGetBookRequest(db.BookRequestRow{
		ID: "req-kid-angela", UserID: "kid@example.com", UserName: "Kid", Title: "Angela's Ashes", Author: "Frank McCourt",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqDune, _, err := database.CreateOrGetBookRequest(db.BookRequestRow{
		ID: "req-dune", UserID: "reader@example.com", UserName: "Reader", Title: "Dune", Author: "Frank Herbert",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqMissing, _, err := database.CreateOrGetBookRequest(db.BookRequestRow{
		ID: "req-missing", UserID: "reader@example.com", UserName: "Reader", Title: "Ghost Book", Author: "Nobody Special",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a missing external book — it must NOT fulfill reqMissing.
	if err := database.UpsertBook(db.BookRow{
		Slug: "ghost-book", Title: "Ghost Book", Author: "Nobody Special",
		Origin: "external", HasEPUB: true, Missing: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Put Angela's Ashes EPUB in ebooksRoot and Dune audiobook in audioRoot.
	makeTestEPUB(t, filepath.Join(ebooksRoot, "Frank McCourt", "Angela's Ashes.epub"), "Angela's Ashes", "Frank McCourt", "9780684864839")
	duneAudio := filepath.Join(audioRoot, "Frank Herbert", "Dune", "Dune.m4b")
	_ = os.MkdirAll(filepath.Dir(duneAudio), 0o755)
	_ = os.WriteFile(duneAudio, []byte("FAKE-DUNE-M4B"), 0o644)

	hub := events.NewHub()
	defer hub.Close()
	evCh := hub.Subscribe()
	defer hub.Unsubscribe(evCh)

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), hub, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		return &scanner.ProbedTrack{
			Path: p, Ext: ".m4b", DurationMS: 3600000, Codec: "aac",
			Tags: map[string]string{"album": "Dune", "artist": "Frank Herbert"},
		}, nil
	}
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}

	sc.ScanAll(context.Background())

	// Angela's Ashes request fulfilled for unrestricted reader, stays pending for restricted kid!
	gotAngela, err := database.GetBookRequest(reqAngela.ID)
	if err != nil || gotAngela == nil || gotAngela.Status != "fulfilled" || gotAngela.BookSlug == "" {
		t.Fatalf("expected Angela's Ashes request fulfilled after ScanAll, got %+v (err=%v)", gotAngela, err)
	}
	gotKid, err := database.GetBookRequest(reqKidAngela.ID)
	if err != nil || gotKid == nil || gotKid.Status != "pending" {
		t.Fatalf("expected restricted kid request to remain pending, got %+v (err=%v)", gotKid, err)
	}
	// Missing book must NOT fulfill reqMissing.
	gotMissing, err := database.GetBookRequest(reqMissing.ID)
	if err != nil || gotMissing == nil || gotMissing.Status != "pending" {
		t.Fatalf("expected missing book NOT to fulfill request, got %+v (err=%v)", gotMissing, err)
	}
	// Dune request fulfilled with audio-only slug first.
	gotDune, err := database.GetBookRequest(reqDune.ID)
	if err != nil || gotDune == nil || gotDune.Status != "fulfilled" || gotDune.BookSlug == "" {
		t.Fatalf("expected Dune request fulfilled by external audiobook, got %+v (err=%v)", gotDune, err)
	}
	audioSlug := gotDune.BookSlug

	// Verify requests_updated SSE event was emitted for reader@example.com.
	sawReqEvent := false
	for {
		select {
		case ev := <-evCh:
			if ev.Type == "requests_updated" {
				if m, ok := ev.Data.(map[string]any); ok && m["user_id"] == "reader@example.com" {
					sawReqEvent = true
				}
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	if !sawReqEvent {
		t.Fatalf("expected requests_updated SSE event for reader@example.com")
	}

	// 2. Now add Dune EPUB to ebooksRoot and rescan -> auto-merge must repoint book_requests.book_slug to the surviving EPUB slug!
	makeTestEPUB(t, filepath.Join(ebooksRoot, "Frank Herbert", "Dune.epub"), "Dune", "Frank Herbert", "")
	sc.ScanAll(context.Background())

	gotDuneAfter, err := database.GetBookRequest(reqDune.ID)
	if err != nil || gotDuneAfter == nil || gotDuneAfter.Status != "fulfilled" {
		t.Fatalf("expected Dune request still fulfilled after merge, got %+v (err=%v)", gotDuneAfter, err)
	}
	surviving, err := database.GetBook(gotDuneAfter.BookSlug)
	if err != nil || surviving == nil || !surviving.HasEPUB || !surviving.HasExternalAudio {
		t.Fatalf("expected Dune request book_slug (%q, was %q) to point to surviving paired book, got %+v (err=%v)",
			gotDuneAfter.BookSlug, audioSlug, surviving, err)
	}
}

func TestScanSameFolderFormatUpgradeInPlace(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "audiobooks")
	ebooksRoot := filepath.Join(tmp, "ebooks")

	// 1. Dedicated audiobook folder: Mornings on Horseback.mp3 (50 chapters)
	bookDir := filepath.Join(audioRoot, "David McCullough", "Mornings on Horseback (Unabridged)")
	mp3Path := filepath.Join(bookDir, "Mornings on Horseback.mp3")
	_ = os.MkdirAll(bookDir, 0o755)
	_ = os.WriteFile(mp3Path, []byte("MP3-ORIGINAL-BYTES"), 0o644)

	// 2. Multi-file folder that will convert mid-flight and then to a single .m4b
	multiDir := filepath.Join(audioRoot, "Dee Brown", "Bury My Heart at Wounded Knee (Unabridged)")
	_ = os.MkdirAll(multiDir, 0o755)
	multiP1 := filepath.Join(multiDir, "Part 1.mp3")
	multiP2 := filepath.Join(multiDir, "Part 2.mp3")
	_ = os.WriteFile(multiP1, []byte("MULTI-MP3-1"), 0o644)
	_ = os.WriteFile(multiP2, []byte("MULTI-MP3-2"), 0o644)

	// 3. Flat multi-book folder (two separate M4Bs): replacing Book 1 with an unrelated Book 3 must NOT hijack Book 1
	flatDir := filepath.Join(audioRoot, "Flat Series")
	_ = os.MkdirAll(flatDir, 0o755)
	flatA := filepath.Join(flatDir, "Alpha Book.m4b")
	flatB := filepath.Join(flatDir, "Beta Book.m4b")
	_ = os.WriteFile(flatA, []byte("FLAT-ALPHA-M4B"), 0o644)
	_ = os.WriteFile(flatB, []byte("FLAT-BETA-M4B"), 0o644)

	// 4. Dedicated Calibre ebook folder: re-exporting with a different filename/fingerprint must keep slug & progress
	epubDir := filepath.Join(ebooksRoot, "Jane Austen", "Emma (42)")
	oldEPUB := filepath.Join(epubDir, "Emma - Jane Austen.epub")
	makeTestEPUB(t, oldEPUB, "Emma", "Jane Austen", "9780141439587")

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		ext := strings.ToLower(filepath.Ext(p))
		base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		switch {
		case strings.Contains(p, "Mornings on Horseback") && ext == ".mp3":
			return &scanner.ProbedTrack{
				Path: p, Ext: ".mp3", Codec: "mp3", DurationMS: 600000,
				Tags: map[string]string{"album": "Mornings on Horseback", "artist": "David McCullough", "composer": "Nelson Runger"},
				Chapters: []db.EmbeddedChapterMeta{
					{Title: "Chapter 1", StartMS: 0, EndMS: 200000},
					{Title: "Chapter 2", StartMS: 200000, EndMS: 400000},
					{Title: "Chapter 3", StartMS: 400000, EndMS: 600000},
				},
			}, nil
		case strings.Contains(p, "Mornings on Horseback") && ext == ".m4b":
			return &scanner.ProbedTrack{
				Path: p, Ext: ".m4b", Codec: "aac", DurationMS: 600050,
				Tags: map[string]string{"album": "Mornings on Horseback", "artist": "David McCullough", "composer": "Nelson Runger"},
				Chapters: []db.EmbeddedChapterMeta{
					{Title: "Opening", StartMS: 0, EndMS: 300000},
					{Title: "Part One", StartMS: 300000, EndMS: 600050},
				},
			}, nil
		case strings.Contains(p, "Bury My Heart"):
			return &scanner.ProbedTrack{
				Path: p, Ext: ext, Codec: "aac", DurationMS: 300000,
				Tags: map[string]string{"album": "Bury My Heart at Wounded Knee", "artist": "Dee Brown"},
				Chapters: []db.EmbeddedChapterMeta{
					{Title: "Part 1", StartMS: 0, EndMS: 150000},
					{Title: "Part 2", StartMS: 150000, EndMS: 300000},
				},
			}, nil
		default:
			return &scanner.ProbedTrack{
				Path: p, Ext: ext, Codec: "aac", DurationMS: 180000,
				Tags: map[string]string{"album": base, "artist": "Various"},
			}, nil
		}
	}

	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	sc.ScanAll(context.Background())

	orig, err := database.GetBook("mornings-on-horseback")
	if err != nil || orig == nil || orig.ChapterCount != 3 {
		t.Fatalf("expected initial mornings-on-horseback with 3 chapters, got %+v (err=%v)", orig, err)
	}
	// Enrich metadata, series, tags, and user progress on the original slug.
	orig.Description = "Biography of young Theodore Roosevelt."
	orig.ISBN = "9781442342132"
	orig.Series = "American Biographies"
	orig.SeriesIndex = 2
	orig.Tags = []string{"history"}
	if err := database.UpsertBook(*orig); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertProgress(db.ProgressRow{
		UserID: "alice", BookSlug: "mornings-on-horseback", ChapterFile: "01-chapter-1.clip", PositionMS: 42000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertProgress(db.ProgressRow{
		UserID: "alice", BookSlug: "emma", ChapterFile: "01.md", PositionMS: 9000,
	}); err != nil {
		t.Fatal(err)
	}

	// Replace Mornings on Horseback.mp3 -> Mornings on Horseback.m4b in the same folder.
	_ = os.Remove(mp3Path)
	m4bPath := filepath.Join(bookDir, "Mornings on Horseback.m4b")
	_ = os.WriteFile(m4bPath, []byte("M4B-REENCODED-DIFFERENT-FINGERPRINT-BYTES"), 0o644)

	// Replace multi-file Bury My Heart folder -> single .m4b in the same folder.
	_ = os.Remove(multiP1)
	_ = os.Remove(multiP2)
	multiM4B := filepath.Join(multiDir, "Bury My Heart at Wounded Knee.m4b")
	_ = os.WriteFile(multiM4B, []byte("BURY-M4B-SINGLE-FILE"), 0o644)

	// In flat multi-book folder: delete Alpha Book.m4b and add an unrelated Gamma Book.m4b.
	_ = os.Remove(flatA)
	flatG := filepath.Join(flatDir, "Gamma Book.m4b")
	_ = os.WriteFile(flatG, []byte("FLAT-GAMMA-M4B"), 0o644)

	// In dedicated Calibre ebook folder: rename + modify Emma EPUB.
	_ = os.Remove(oldEPUB)
	newEPUB := filepath.Join(epubDir, "Emma (Revised).epub")
	makeTestEPUB(t, newEPUB, "Emma", "Jane Austen", "9780141439587-v2")

	sc.ScanAll(context.Background())

	// 1. Mornings on Horseback updated in place: same slug, 2 chapters, zero duplicates, metadata + progress preserved!
	updated, err := database.GetBook("mornings-on-horseback")
	if err != nil || updated == nil {
		t.Fatalf("expected mornings-on-horseback to survive in place, err=%v", err)
	}
	if updated.Missing || updated.ChapterCount != 2 {
		t.Fatalf("expected updated non-missing 2-chapter book, got missing=%v chapters=%d", updated.Missing, updated.ChapterCount)
	}
	if updated.Description != "Biography of young Theodore Roosevelt." || updated.ISBN != "9781442342132" ||
		updated.Series != "American Biographies" || updated.SeriesIndex != 2 || len(updated.Tags) != 1 || updated.Tags[0] != "history" {
		t.Fatalf("expected enriched metadata/series/tags preserved across .mp3 -> .m4b, got %+v", updated)
	}
	prog, _ := database.GetProgress("alice", "mornings-on-horseback")
	if prog == nil || prog.PositionMS != 42000 {
		t.Fatalf("expected progress preserved across .mp3 -> .m4b, got %+v", prog)
	}
	tracks, _ := database.ListBookAudioTracks("mornings-on-horseback")
	wantM4B, _ := filepath.EvalSymlinks(m4bPath)
	if len(tracks) != 1 || filepath.Clean(tracks[0].SourcePath) != filepath.Clean(wantM4B) || tracks[0].Ext != ".m4b" {
		t.Fatalf("expected audio tracks updated to .m4b (%q), got %+v", wantM4B, tracks)
	}
	allBooks, _ := database.ListBooks()
	morningsCount := 0
	buryCount := 0
	emmaCount := 0
	for _, b := range allBooks {
		if strings.Contains(b.Title, "Mornings on Horseback") {
			morningsCount++
		}
		if strings.Contains(b.Title, "Bury My Heart") {
			buryCount++
		}
		if b.Title == "Emma" {
			emmaCount++
		}
	}
	if morningsCount != 1 || buryCount != 1 || emmaCount != 1 {
		t.Fatalf("expected 1 each (no duplicates): mornings=%d bury=%d emma=%d", morningsCount, buryCount, emmaCount)
	}
	missingBooks, _ := database.ListMissingBooks()
	// Only Alpha Book (from the flat multi-book folder) should be missing!
	if len(missingBooks) != 1 || missingBooks[0].Slug != "alpha-book" {
		t.Fatalf("expected only alpha-book to be marked missing, got %+v", missingBooks)
	}
	// Gamma Book must have its own slug (must NOT hijack alpha-book).
	if gamma, _ := database.GetBook("gamma-book"); gamma == nil || gamma.Missing {
		t.Fatalf("expected gamma-book as a separate live book, got %+v", gamma)
	}
	// Emma progress preserved across same-folder EPUB replacement.
	emmaProg, _ := database.GetProgress("alice", "emma")
	if emmaProg == nil || emmaProg.PositionMS != 9000 {
		t.Fatalf("expected Emma progress preserved across same-folder EPUB replacement, got %+v", emmaProg)
	}

	// 5. Two-step gap: delete Mornings.m4b -> scan marks missing -> drop Mornings-v2.m4b -> scan heals in place!
	_ = os.Remove(m4bPath)
	sc.ScanAll(context.Background())
	if mid, _ := database.GetBook("mornings-on-horseback"); mid == nil || !mid.Missing {
		t.Fatalf("expected mornings-on-horseback marked missing while file absent, got %+v", mid)
	}
	m4bV2 := filepath.Join(bookDir, "Mornings on Horseback v2.m4b")
	_ = os.WriteFile(m4bV2, []byte("M4B-V2-HEALED-BYTES"), 0o644)
	sc.ScanAll(context.Background())
	healed, _ := database.GetBook("mornings-on-horseback")
	if healed == nil || healed.Missing {
		t.Fatalf("expected mornings-on-horseback healed back to missing=false in place, got %+v", healed)
	}
	allMissingAfter, _ := database.ListMissingBooks()
	for _, mb := range allMissingAfter {
		if strings.Contains(mb.Slug, "mornings") {
			t.Fatalf("unexpected stale missing mornings row after heal: %+v", mb)
		}
	}
}

func TestProbeAudioFileRejectsDisguisedHLSPlaylist(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	tmp := t.TempDir()
	// Create a valid tiny WAV target, then reference it via a disguised HLS playlist named .ogg.
	target := filepath.Join(tmp, "secret.wav")
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		_ = exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", "0.2", target).Run()
	}
	playlist := filepath.Join(tmp, "evil.ogg")
	content := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:1\n#EXTINF:0.2,\nfile://" + target + "\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(playlist, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.ProbeAudioFile(context.Background(), playlist); err == nil {
		t.Fatal("expected ProbeAudioFile to reject disguised HLS playlist")
	}
}

func TestParseEPUBRejectsNonFiniteSeriesIndex(t *testing.T) {
	tmp := t.TempDir()
	epPath := filepath.Join(tmp, "inf-series.epub")
	f, err := os.Create(epPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("META-INF/container.xml")
	_, _ = w.Write([]byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))
	w, _ = zw.Create("content.opf")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Infinity Book</dc:title>
    <dc:creator>Test Author</dc:creator>
    <meta name="calibre:series" content="Inf Series"/>
    <meta name="calibre:series_index" content="Inf"/>
    <meta property="group-position">Infinity</meta>
  </metadata>
  <manifest/>
  <spine/>
</package>`))
	_ = zw.Close()
	_ = f.Close()

	meta, err := scanner.ParseEPUBMetadata(epPath)
	if err != nil {
		t.Fatalf("ParseEPUB: %v", err)
	}
	if meta.SeriesIndex != 0 {
		t.Fatalf("expected non-finite SeriesIndex to be ignored (0), got %v", meta.SeriesIndex)
	}
}

func TestSeedEnvRootsClearsFromEnvWhenRemoved(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	dirA := filepath.Join(tmp, "ebooks-a")
	dirB := filepath.Join(tmp, "ebooks-b")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)
	if res, err := filepath.EvalSymlinks(dirA); err == nil {
		dirA = res
	}
	if res, err := filepath.EvalSymlinks(dirB); err == nil {
		dirB = res
	}

	hub := events.NewHub()
	defer hub.Close()
	svc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), hub, 0)

	if err := svc.SeedEnvRoots([]string{dirA, dirB}, nil, nil, false, false); err != nil {
		t.Fatalf("SeedEnvRoots initial: %v", err)
	}
	rA, _ := database.GetLibraryRootByPath(dirA)
	rB, _ := database.GetLibraryRootByPath(dirB)
	if rA == nil || !rA.FromEnv || rB == nil || !rB.FromEnv {
		t.Fatalf("expected both roots FromEnv=true, got rA=%+v rB=%+v", rA, rB)
	}

	// Remove dirA from env config and re-seed: dirA must clear FromEnv so admins can edit/delete it.
	if err := svc.SeedEnvRoots([]string{dirB}, nil, nil, false, false); err != nil {
		t.Fatalf("SeedEnvRoots after removal: %v", err)
	}
	rA, _ = database.GetLibraryRootByPath(dirA)
	rB, _ = database.GetLibraryRootByPath(dirB)
	if rA == nil || rA.FromEnv {
		t.Fatalf("expected removed env root dirA to have FromEnv=false, got %+v", rA)
	}
	if rB == nil || !rB.FromEnv {
		t.Fatalf("expected retained env root dirB to keep FromEnv=true, got %+v", rB)
	}
}

func TestScanPreservesLocalOriginalEPUBHashesOverExternalSource(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	ebooksRoot := filepath.Join(tmp, "ebooks")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)

	extEPUB := filepath.Join(ebooksRoot, "Homer", "The Iliad", "The Iliad - Homer.epub")
	makeTestEPUB(t, extEPUB, "The Iliad", "Homer", "9780140275360")

	hub := events.NewHub()
	defer hub.Close()
	sc := scanner.NewService(database, booksDir, cacheDir, hub, 0)
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, err := database.ListLibraryRoots()
	if err != nil || len(roots) != 1 {
		t.Fatalf("ListLibraryRoots: %+v err=%v", roots, err)
	}
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatalf("initial ScanRoot: %v", err)
	}

	// Materialize a distinct local original.epub (which ResolveOriginalEPUB serves over OPDS).
	localOrig := filepath.Join(booksDir, "the-iliad", "original.epub")
	makeTestEPUB(t, localOrig, "The Iliad (Fagles Edition)", "Homer", "9780140275360")
	wantPartial, err := library.KOReaderPartialMD5(localOrig)
	if err != nil || wantPartial == "" {
		t.Fatalf("KOReaderPartialMD5: %v", err)
	}
	extPartial, _ := library.KOReaderPartialMD5(extEPUB)
	if wantPartial == extPartial {
		t.Fatal("expected distinct partial MD5 for local original.epub vs external source")
	}

	// Touch external source so ScanRoot re-indexes it; DB hashes must match local original.epub.
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(extEPUB, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatalf("rescan ScanRoot: %v", err)
	}
	row, err := database.GetBook("the-iliad")
	if err != nil || row == nil {
		t.Fatalf("GetBook(the-iliad): %v", err)
	}
	if row.EpubPartialMD5 != wantPartial {
		t.Fatalf("expected scanner to keep local original.epub partial MD5 %q, got %q (external was %q)",
			wantPartial, row.EpubPartialMD5, extPartial)
	}
}
