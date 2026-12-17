package scanner_test

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

func TestMatcherScoringAndGuardrails(t *testing.T) {
	// 1. Exact ISBN-10 <-> ISBN-13 conversion & match
	if got := textnorm.NormalizeISBN13("0-451-52493-4"); got != "9780451524935" {
		t.Fatalf("NormalizeISBN13(ISBN-10) = %q, want 9780451524935", got)
	}
	score, reason, autoOK := scanner.ScoreBookPair(
		db.BookRow{Title: "Nineteen Eighty-Four", Author: "George Orwell", ISBN: "0-451-52493-4"},
		db.BookRow{Title: "1984 (Unabridged)", Author: "Orwell, George", ISBN: "978-0-451-52493-5"},
	)
	if score != 1.0 || !autoOK || !strings.Contains(reason, "ISBN") {
		t.Fatalf("ISBN match = (%.2f, %q, auto=%v), want (1.00, ISBN, true)", score, reason, autoOK)
	}

	// 2. Calibre ID + (Unabridged) + Last,First author -> high-confidence auto-merge
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "1984 (377)", Author: "George Orwell"},
		db.BookRow{Title: "1984 (Unabridged)", Author: "Orwell, George"},
	)
	if score < 0.90 || !autoOK {
		t.Fatalf("1984 match = (%.2f, auto=%v), want >=0.90 & auto=true", score, autoOK)
	}

	// 3. Initials normalization ("C. S. Lewis" <-> "Lewis, C.S.")
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "The Screwtape Letters", Author: "C. S. Lewis"},
		db.BookRow{Title: "Screwtape Letters (New Classic Edition)", Author: "Lewis, C.S."},
	)
	if score < 0.90 || !autoOK {
		t.Fatalf("C.S. Lewis match = (%.2f, auto=%v), want >=0.90 & auto=true", score, autoOK)
	}

	// 4. Reordered series/subtitle ("Mistborn: The Final Empire" <-> "The Final Empire - Mistborn Book 1") -> pending suggestion
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "Mistborn: The Final Empire", Author: "Brandon Sanderson"},
		db.BookRow{Title: "The Final Empire - Mistborn Book 1", Author: "Brandon Sanderson"},
	)
	if score < 0.72 || score >= 0.90 || autoOK {
		t.Fatalf("Mistborn fuzzy match = (%.2f, auto=%v), want [0.72, 0.89] & auto=false", score, autoOK)
	}

	// 5. Box-set / omnibus guardrail -> never auto-merge (score 0)
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "Mistborn: The Final Empire", Author: "Brandon Sanderson"},
		db.BookRow{Title: "Mistborn Trilogy Box Set", Author: "Brandon Sanderson"},
	)
	if score != 0 || autoOK {
		t.Fatalf("box-set guard failed: (%.2f, auto=%v), want (0, false)", score, autoOK)
	}

	// 6. Abridged guardrail -> suggestion only with "Abridged" reason, never auto-merge
	score, reason, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "1984", Author: "George Orwell"},
		db.BookRow{Title: "1984 (Abridged)", Author: "George Orwell"},
	)
	if autoOK || score < 0.72 || score > 0.85 || !strings.Contains(reason, "Abridged") {
		t.Fatalf("abridged guard failed: (%.2f, %q, auto=%v)", score, reason, autoOK)
	}

	// 7. Conflicting book number guardrail -> never match Book 1 to Book 2
	score, _, _ = scanner.ScoreBookPair(
		db.BookRow{Title: "Mistborn Book 1", Author: "Brandon Sanderson"},
		db.BookRow{Title: "Mistborn Book 2", Author: "Brandon Sanderson"},
	)
	if score != 0 {
		t.Fatalf("conflicting book number matched with score %.2f, want 0", score)
	}

	// 8. Different subtitles sharing a series prefix ("Mistborn: The Final Empire" vs "Mistborn: The Well of Ascension") must never match.
	for _, withSeries := range []bool{false, true} {
		ep := db.BookRow{Title: "Mistborn: The Final Empire", Author: "Brandon Sanderson"}
		au := db.BookRow{Title: "Mistborn: The Well of Ascension", Author: "Brandon Sanderson"}
		if withSeries {
			ep.Series = "Mistborn"
			au.Series = "Mistborn"
		}
		score, reason, autoOK = scanner.ScoreBookPair(ep, au)
		if score != 0 || autoOK {
			t.Fatalf("series-prefix false match (withSeries=%v): (%.2f, %q, auto=%v), want (0, false)", withSeries, score, reason, autoOK)
		}
	}

	// 9. Same-initial distinct given names ("John Smith" vs "Jane Smith") must not match.
	score, _, _ = scanner.ScoreBookPair(
		db.BookRow{Title: "The River", Author: "John Smith"},
		db.BookRow{Title: "The River", Author: "Jane Smith"},
	)
	if score != 0 {
		t.Fatalf("John Smith vs Jane Smith matched with score %.2f, want 0", score)
	}

	// 10. Comma-separated co-authors ("Neil Gaiman, Terry Pratchett" vs "Neil Gaiman & Terry Pratchett").
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "Good Omens", Author: "Neil Gaiman, Terry Pratchett"},
		db.BookRow{Title: "Good Omens", Author: "Neil Gaiman & Terry Pratchett"},
	)
	if score < 0.90 || !autoOK {
		t.Fatalf("co-authors match = (%.2f, auto=%v), want >=0.90 & auto=true", score, autoOK)
	}

	// 11. Dramatized / full-cast guardrail -> suggestion only, never auto-merge.
	score, reason, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "Dune", Author: "Frank Herbert"},
		db.BookRow{Title: "Dune (Dramatized Adaptation)", Author: "Frank Herbert"},
	)
	if autoOK || score < 0.72 || score > 0.85 || !strings.Contains(reason, "Dramatized") {
		t.Fatalf("dramatized guard failed: (%.2f, %q, auto=%v)", score, reason, autoOK)
	}

	// 12. Cross-field series_index vs title book number conflict -> 0.
	score, _, _ = scanner.ScoreBookPair(
		db.BookRow{Title: "Mistborn", Author: "Brandon Sanderson", Series: "Mistborn", SeriesIndex: 1},
		db.BookRow{Title: "Mistborn Book 2", Author: "Brandon Sanderson"},
	)
	if score != 0 {
		t.Fatalf("cross-field series_index vs title number matched with score %.2f, want 0", score)
	}

	// 13. Non-Latin script (Cyrillic) matches cleanly.
	score, _, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "Война и мир", Author: "Лев Толстой"},
		db.BookRow{Title: "Война и мир", Author: "Толстой, Лев"},
	)
	if score < 0.90 || !autoOK {
		t.Fatalf("Cyrillic match = (%.2f, auto=%v), want >=0.90 & auto=true", score, autoOK)
	}

	// 14. Graphic novel / comic guardrail -> demoted to manual suggestion, never auto-merge.
	score, reason, autoOK = scanner.ScoreBookPair(
		db.BookRow{Title: "The Light Fantastic", Author: "Terry Pratchett", Genre: "Graphic Novel"},
		db.BookRow{Title: "The Light Fantastic", Author: "Terry Pratchett"},
	)
	if autoOK || score < 0.72 || score > 0.80 || !strings.Contains(reason, "Graphic Novel/Comic") {
		t.Fatalf("graphic novel guard failed: (%.2f, %q, auto=%v)", score, reason, autoOK)
	}
}

func TestMatchCrossLibraryMergeAmbiguityAndUnlinkMemory(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-eb", Name: "Ebooks", Path: "/media/books", Kind: "ebooks", Enabled: true})
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-ab", Name: "Audiobooks", Path: "/media/audiobooks", Kind: "audiobooks", Enabled: true})

	addEPUB := func(slug, title, author string) {
		_ = database.UpsertBook(db.BookRow{
			Slug: slug, Title: title, Author: author, Origin: "external",
			HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
		})
		_ = database.UpsertBookSource(db.BookSourceRow{
			ID: "src-ep-" + slug, BookSlug: slug, RootID: "r-eb", MediaKind: "epub",
			SourcePath: "/media/books/" + slug + ".epub",
		})
	}
	addAudio := func(slug, title, author, narrator string) {
		_ = database.UpsertBook(db.BookRow{
			Slug: slug, Title: title, Author: author, Narrator: narrator, Origin: "external",
			HasEPUB: false, HasAlignment: true, AudioSource: "imported",
			ChapterCount: 1, RenderedChapters: 1, TotalDurationMS: 3600000,
		})
		_ = database.UpsertBookSource(db.BookSourceRow{
			ID: "src-au-" + slug, BookSlug: slug, RootID: "r-ab", MediaKind: "audiobook",
			SourcePath: "/media/audiobooks/" + slug + ".m4b",
		})
		_ = database.ReplaceBookAudioTracks(slug, []db.BookAudioTrackRow{
			{BookSlug: slug, TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/" + slug + ".m4b", Ext: ".m4b", Codec: "aac", DurationMS: 3600000},
		})
	}

	// Pair 1: High-confidence auto-merge (with existing listening progress on the audio book)
	addEPUB("1984", "1984 (377)", "George Orwell")
	addAudio("1984-audio", "1984 (Unabridged)", "Orwell, George", "Simon Prebble")
	_ = database.UpsertProgress(db.ProgressRow{UserID: "alice", BookSlug: "1984-audio", ChapterFile: "01.md", PositionMS: 12000})

	// Pair 2: Fuzzy match -> pending suggestion
	addEPUB("final-empire", "Mistborn: The Final Empire", "Brandon Sanderson")
	addAudio("final-empire-audio", "The Final Empire - Mistborn Book 1", "Brandon Sanderson", "Michael Kramer")

	// Pair 3: Ambiguous (2 unabridged audiobooks for the same EPUB) -> demoted to pending suggestions!
	addEPUB("dune", "Dune", "Frank Herbert")
	addAudio("dune-audio-1", "Dune (Unabridged)", "Frank Herbert", "Scott Brick")
	addAudio("dune-audio-2", "Dune", "Frank Herbert", "George Guidall")

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	msum, err := sc.MatchCrossLibrary()
	if err != nil {
		t.Fatalf("MatchCrossLibrary: %v", err)
	}
	if msum.AutoMerged != 1 {
		t.Fatalf("AutoMerged = %d, want 1 (summary=%+v)", msum.AutoMerged, msum)
	}
	// Expect 3 pending suggestions: Mistborn (1) + Dune ambiguous pair (2)
	if msum.SuggestionsCreated != 3 {
		t.Fatalf("SuggestionsCreated = %d, want 3", msum.SuggestionsCreated)
	}

	// Verify 1984 merged cleanly: redundant audio book removed, tracks transferred, ready to sync (has_alignment=false), progress preserved!
	if gone, _ := database.GetBook("1984-audio"); gone != nil {
		t.Fatalf("expected redundant 1984-audio row to be deleted after auto-merge")
	}
	merged, _ := database.GetBook("1984")
	if merged == nil || !merged.HasEPUB || !merged.HasExternalAudio || merged.AudioSource != "imported" || merged.HasAlignment || merged.Narrator != "Simon Prebble" {
		t.Fatalf("unexpected merged 1984 book: %+v", merged)
	}
	if prog, _ := database.GetProgress("alice", "1984"); prog == nil || prog.PositionMS != 12000 {
		t.Fatalf("expected alice's progress to migrate to 1984, got %+v", prog)
	}

	// Verify Dune was NOT auto-merged due to ambiguity
	if dune, _ := database.GetBook("dune"); dune == nil || dune.HasExternalAudio {
		t.Fatalf("ambiguous Dune EPUB should NOT have auto-merged: %+v", dune)
	}

	// Unlink 1984 and verify permanent rejection memory prevents re-merge OR re-suggestion on rescan!
	tracks, _ := database.ListBookAudioTracks("1984")
	chMeta, totDur := scanner.BuildChapterMetaFromTracks(tracks)
	newSlug := sc.AllocateStandaloneAudioSlug("1984", merged.Title, merged.Author)
	if newSlug != "1984-audio" {
		t.Fatalf("expected AllocateStandaloneAudioSlug to reuse previous audio slug 1984-audio, got %q", newSlug)
	}
	if err := database.UnlinkExternalAudioFromEPUB("1984", newSlug, db.BookRow{
		Title: "1984 (Unabridged)", Author: "Orwell, George", Narrator: "Simon Prebble",
		HasAlignment: true, ChapterCount: len(chMeta), RenderedChapters: len(chMeta),
		TotalDurationMS: totDur, ChaptersMeta: chMeta,
	}, ""); err != nil {
		t.Fatalf("UnlinkExternalAudioFromEPUB: %v", err)
	}

	msum2, err := sc.MatchCrossLibrary()
	if err != nil {
		t.Fatalf("MatchCrossLibrary #2: %v", err)
	}
	if msum2.AutoMerged != 0 {
		t.Fatalf("unlinked pair was re-merged on rescan! msum2=%+v", msum2)
	}
	rejectedPairs, err := database.ListRejectedMatchPairs()
	if err != nil {
		t.Fatalf("ListRejectedMatchPairs: %v", err)
	}
	if !rejectedPairs[[2]string{"1984", "1984-audio"}] {
		t.Fatalf("expected (1984, 1984-audio) to remain in rejected match pairs")
	}
	pendingFor1984, _ := database.ListMatchSuggestions("pending", "1984")
	if len(pendingFor1984) != 0 {
		t.Fatalf("unlinked pair re-appeared in pending suggestions: %+v", pendingFor1984)
	}
}

func writeTestEPUBZip(t *testing.T, dst string, title, creator string, spineFiles map[string]string, imageCount int, extraFiles map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)

	var manifestBuf, spineBuf strings.Builder
	idx := 0
	for href, body := range spineFiles {
		idx++
		id := fmt.Sprintf("ch%d", idx)
		fmt.Fprintf(&manifestBuf, `<item id="%s" href="%s" media-type="application/xhtml+xml"/>`, id, href)
		fmt.Fprintf(&spineBuf, `<itemref idref="%s"/>`, id)
		add(href, body)
	}
	for i := 1; i <= imageCount; i++ {
		img := fmt.Sprintf("page-%d.jpg", i)
		fmt.Fprintf(&manifestBuf, `<item id="img%d" href="%s" media-type="image/jpeg"/>`, i, img)
		add(img, "\xff\xd8\xff\xd9")
	}
	for href, body := range extraFiles {
		if strings.HasSuffix(href, "nav.xhtml") {
			fmt.Fprintf(&manifestBuf, `<item id="nav" href="%s" media-type="application/xhtml+xml" properties="nav"/>`, href)
		}
		add(href, body)
	}
	opf := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>%s</dc:title>
    <dc:creator>%s</dc:creator>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>%s</manifest>
  <spine>%s</spine>
</package>`, title, creator, manifestBuf.String(), spineBuf.String())
	add("content.opf", opf)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestGraphicNovelAndImageOnlyEPUBGuards(t *testing.T) {
	tmp := t.TempDir()
	ebooksRoot := filepath.Join(tmp, "ebooks")

	// 1. Graphic novel EPUB whose Calibre metadata.opf overwrites dc:creator="Graphic Novel" with "Terry Pratchett"
	gnDir := filepath.Join(ebooksRoot, "Terry Pratchett", "The Light Fantastic (333)")
	gnPath := filepath.Join(gnDir, "The Light Fantastic - Terry Pratchett.epub")
	writeTestEPUBZip(
		t, gnPath,
		"02 - The Light Fantastic", "Graphic Novel",
		map[string]string{
			"index.html": `<html><head><title>index</title></head><body><p><img src="page-1.jpg"/></p><p>&nbsp;</p></body></html>`,
		},
		10, nil,
	)
	calibreOPF := `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>The Light Fantastic</dc:title>
    <dc:creator>Terry Pratchett</dc:creator>
    <dc:subject>Fiction</dc:subject>
  </metadata>
</package>`
	if err := os.WriteFile(filepath.Join(gnDir, "metadata.opf"), []byte(calibreOPF), 0o644); err != nil {
		t.Fatal(err)
	}

	meta, err := scanner.ParseEPUBMetadata(gnPath)
	if err != nil {
		t.Fatalf("ParseEPUBMetadata(gn): %v", err)
	}
	scanner.EnrichFromCalibreOPF(ebooksRoot, gnDir, meta)
	if meta.Author != "Terry Pratchett" || meta.Title != "The Light Fantastic" {
		t.Fatalf("unexpected enriched metadata: %+v", meta)
	}
	if meta.Genre != "Graphic Novel" {
		t.Fatalf("expected EnrichFromCalibreOPF to preserve Graphic Novel genre, got %q", meta.Genre)
	}
	if bad, rsn := scanner.InspectEPUBMatchability(gnPath); !bad || rsn != "Graphic Novel/Comic" {
		t.Fatalf("InspectEPUBMatchability(gn) = (%v, %q), want (true, Graphic Novel/Comic)", bad, rsn)
	}

	// 2. Image-only manga EPUB (KCC-style with nav.xhtml page-list outside spine and zero prose in spine)
	mangaPath := filepath.Join(ebooksRoot, "Hajime Isayama", "Attack on Titan Vol 1.epub")
	navHTML := `<html><body><nav epub:type="page-list"><ol>` + strings.Repeat(`<li><a href="p1.xhtml">Page One Word Extra Text</a></li>`, 30) + `</ol></nav></body></html>`
	writeTestEPUBZip(
		t, mangaPath,
		"Attack on Titan Vol. 1", "KCC",
		map[string]string{
			"p1.xhtml": `<html><head><title>Attack on Titan</title></head><body><div><img src="page-1.jpg"/></div></body></html>`,
			"p2.xhtml": `<html><head><title>Attack on Titan</title></head><body><div><img src="page-2.jpg"/></div></body></html>`,
		},
		12,
		map[string]string{"nav.xhtml": navHTML},
	)
	if bad, rsn := scanner.InspectEPUBMatchability(mangaPath); !bad || rsn != "Image-only EPUB" {
		t.Fatalf("InspectEPUBMatchability(manga) = (%v, %q), want (true, Image-only EPUB)", bad, rsn)
	}

	// 3. Real prose novel EPUB (even with illustrations) must pass InspectEPUBMatchability
	novelPath := filepath.Join(ebooksRoot, "Terry Pratchett", "The Light Fantastic (299)", "Book 02 - The Light Fantastic.epub")
	prose := strings.Repeat("The great turtle A'Tuin swims slowly through the starlit gulf of space bearing four giant elephants. ", 10)
	writeTestEPUBZip(
		t, novelPath,
		"The Light Fantastic", "Terry Pratchett",
		map[string]string{
			"ch1.xhtml": `<html><body><h1>Chapter One</h1><p>` + prose + `</p></body></html>`,
		},
		5, nil,
	)
	if bad, rsn := scanner.InspectEPUBMatchability(novelPath); bad {
		t.Fatalf("InspectEPUBMatchability(novel) unexpectedly flagged prose novel: %q", rsn)
	}

	// 4. End-to-end MatchCrossLibrary: even if the graphic novel row in DB has Genre="Fiction" (pre-fix scan),
	// MatchCrossLibrary inspects the EPUB on disk, demotes the graphic novel, and cleanly auto-merges the real novel!
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-eb", Name: "Ebooks", Path: ebooksRoot, Kind: "ebooks", Enabled: true})
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-ab", Name: "Audiobooks", Path: "/media/audiobooks", Kind: "audiobooks", Enabled: true})

	_ = database.UpsertBook(db.BookRow{
		Slug: "light-fantastic-gn", Title: "The Light Fantastic", Author: "Terry Pratchett", Genre: "Fiction",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-gn", BookSlug: "light-fantastic-gn", RootID: "r-eb", MediaKind: "epub", SourcePath: gnPath,
	})

	_ = database.UpsertBook(db.BookRow{
		Slug: "light-fantastic-novel", Title: "The Light Fantastic", Author: "Terry Pratchett", Genre: "Fantasy",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-novel", BookSlug: "light-fantastic-novel", RootID: "r-eb", MediaKind: "epub", SourcePath: novelPath,
	})

	_ = database.UpsertBook(db.BookRow{
		Slug: "light-fantastic-audio", Title: "The Light Fantastic", Author: "Terry Pratchett", Narrator: "Colin Morgan",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 1, RenderedChapters: 1,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-au", BookSlug: "light-fantastic-audio", RootID: "r-ab", MediaKind: "audiobook", SourcePath: "/media/audiobooks/light-fantastic.mp3",
	})
	_ = database.ReplaceBookAudioTracks("light-fantastic-audio", []db.BookAudioTrackRow{
		{BookSlug: "light-fantastic-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/light-fantastic.mp3", Ext: ".mp3", Codec: "mp3", DurationMS: 3600000},
	})

	// Also add a standalone image-only manga + matching audiobook: must NOT auto-merge!
	_ = database.UpsertBook(db.BookRow{
		Slug: "aot-epub", Title: "Attack on Titan Vol. 1", Author: "Hajime Isayama",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-aot-ep", BookSlug: "aot-epub", RootID: "r-eb", MediaKind: "epub", SourcePath: mangaPath,
	})
	_ = database.UpsertBook(db.BookRow{
		Slug: "aot-audio", Title: "Attack on Titan Vol. 1", Author: "Hajime Isayama",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 1, RenderedChapters: 1,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-aot-au", BookSlug: "aot-audio", RootID: "r-ab", MediaKind: "audiobook", SourcePath: "/media/audiobooks/aot.m4b",
	})
	_ = database.ReplaceBookAudioTracks("aot-audio", []db.BookAudioTrackRow{
		{BookSlug: "aot-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/aot.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 3600000},
	})

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	msum, err := sc.MatchCrossLibrary()
	if err != nil {
		t.Fatalf("MatchCrossLibrary: %v", err)
	}
	if msum.AutoMerged != 1 {
		t.Fatalf("AutoMerged = %d, want 1 (only prose novel)", msum.AutoMerged)
	}
	novel, _ := database.GetBook("light-fantastic-novel")
	if novel == nil || !novel.HasExternalAudio {
		t.Fatalf("expected prose novel to auto-merge with audiobook, got %+v", novel)
	}
	gn, _ := database.GetBook("light-fantastic-gn")
	if gn == nil || gn.HasExternalAudio {
		t.Fatalf("graphic novel must NOT auto-merge, got %+v", gn)
	}
	aot, _ := database.GetBook("aot-epub")
	if aot == nil || aot.HasExternalAudio {
		t.Fatalf("image-only manga must NOT auto-merge, got %+v", aot)
	}
	aotSuggs, _ := database.ListMatchSuggestions("pending", "aot-epub")
	if len(aotSuggs) != 1 || !strings.Contains(aotSuggs[0].Reason, "Image-only EPUB") {
		t.Fatalf("expected pending suggestion noting Image-only EPUB for manga, got %+v", aotSuggs)
	}

	// 5. Already-extracted EPUB with 0 chapters must be skipped completely (neither auto-merged nor suggested).
	_ = database.UpsertBook(db.BookRow{
		Slug: "empty-extracted-epub", Title: "Empty Comic", Author: "Jane Doe",
		Origin: "external", HasEPUB: true, EpubExtracted: true, ChapterCount: 0, AudioSource: "tts",
	})
	_ = database.UpsertBook(db.BookRow{
		Slug: "empty-comic-audio", Title: "Empty Comic", Author: "Jane Doe",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 1, RenderedChapters: 1,
	})
	_ = database.ReplaceBookAudioTracks("empty-comic-audio", []db.BookAudioTrackRow{
		{BookSlug: "empty-comic-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/empty.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 1000},
	})
	if msum2, err := sc.MatchCrossLibrary(); err != nil || msum2.AutoMerged != 0 {
		t.Fatalf("expected 0 auto-merges for 0-chapter extracted EPUB, got msum=%+v err=%v", msum2, err)
	}
	if emptySuggs, _ := database.ListMatchSuggestions("pending", "empty-extracted-epub"); len(emptySuggs) != 0 {
		t.Fatalf("expected 0 suggestions for 0-chapter extracted EPUB, got %+v", emptySuggs)
	}
}

func TestTranslatorExtractionAndMatchingGuards(t *testing.T) {
	// 1. Unit tests for ExtractTranslatorNames across real-world metadata/path patterns
	cases := []struct {
		in   string
		want []string
	}{
		{"Homer, Emily Wilson - translator", []string{"Emily Wilson"}},
		{"Robert Fagles's translation is a jaw-droppingly beautiful rendering of Homer's Odyssey.", []string{"Robert Fagles"}},
		{"Translated from the Russian by Richard Pevear and Larissa Volokhonsky", []string{"Richard Pevear", "Larissa Volokhonsky"}},
		{"Translated with an Introduction and Notes by Robin Kirkpatrick", []string{"Robin Kirkpatrick"}},
		{"The great war epic, translated by acclaimed classicist Robert Fagles.", []string{"Robert Fagles"}},
		{"Translated by E. V. Rieu", []string{"E. V. Rieu"}},
		{"Translated into more than 40 languages around the world.", nil},
		{"The Penguin Classics Edition of the original novel.", nil},
	}
	for _, tc := range cases {
		got := scanner.ExtractTranslatorNames(tc.in)
		if len(got) != len(tc.want) {
			t.Fatalf("ExtractTranslatorNames(%q) = %v, want %v", tc.in, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("ExtractTranslatorNames(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}

	// 2. End-to-end MatchCrossLibrary:
	//    - Conflicting translators (Fagles EPUB vs Emily Wilson audio folder) -> demoted to pending, never auto-merged!
	//    - One-sided translator (Kirkpatrick in EPUB front-matter vs unlabeled Dante audiobook) -> demoted to pending!
	//    - Matching translators (Fagles EPUB vs Fagles audiobook) -> auto-merges cleanly!
	tmp := t.TempDir()
	ebooksRoot := filepath.Join(tmp, "ebooks")

	prose := strings.Repeat("Sing to me of the man, Muse, the man of twists and turns driven off course. ", 80)

	faglesEPUB := filepath.Join(ebooksRoot, "Homer", "The Odyssey (5)", "The Odyssey - Homer.epub")
	writeTestEPUBZip(t, faglesEPUB, "The Odyssey", "Homer", map[string]string{
		"title.xhtml": `<html><body><h1>The Odyssey</h1><p>Translated by Robert Fagles</p></body></html>`,
		"ch1.xhtml":   `<html><body><p>` + prose + `</p></body></html>`,
	}, 1, nil)

	danteEPUB := filepath.Join(ebooksRoot, "Dante Alighieri", "The Divine Comedy (102)", "The Divine Comedy - Dante Alighieri.epub")
	writeTestEPUBZip(t, danteEPUB, "The Divine Comedy", "Dante Alighieri", map[string]string{
		"title.xhtml": `<html><body><h1>The Divine Comedy</h1><p>Translated with an Introduction and Notes by Robin Kirkpatrick</p></body></html>`,
		"ch1.xhtml":   `<html><body><p>` + prose + `</p></body></html>`,
	}, 1, nil)

	iliadEPUB := filepath.Join(ebooksRoot, "Homer", "The Iliad (4)", "The Iliad - Homer.epub")
	writeTestEPUBZip(t, iliadEPUB, "The Iliad", "Homer", map[string]string{
		"title.xhtml": `<html><body><h1>The Iliad</h1><p>Translated by Robert Fagles</p></body></html>`,
		"ch1.xhtml":   `<html><body><p>` + prose + `</p></body></html>`,
	}, 1, nil)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-eb", Name: "Ebooks", Path: ebooksRoot, Kind: "ebooks", Enabled: true})
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-ab", Name: "Audiobooks", Path: "/media/audiobooks", Kind: "audiobooks", Enabled: true})

	// Pair A: Odyssey (Fagles EPUB vs Emily Wilson audio folder)
	_ = database.UpsertBook(db.BookRow{
		Slug: "the-odyssey", Title: "The Odyssey", Author: "Homer",
		Description: "Robert Fagles's translation is a jaw-droppingly beautiful rendering.",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-od-ep", BookSlug: "the-odyssey", RootID: "r-eb", MediaKind: "epub", SourcePath: faglesEPUB})

	_ = database.UpsertBook(db.BookRow{
		Slug: "the-odyssey-wilson", Title: "The Odyssey", Author: "Homer", Narrator: "Claire Danes",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 28, RenderedChapters: 28,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-od-au", BookSlug: "the-odyssey-wilson", RootID: "r-ab", MediaKind: "audiobook",
		SourcePath: "/media/audiobooks/Homer, Emily Wilson - translator/The Odyssey/The Odyssey - Audible Iliad & Odyssey, Book 2.m4b",
	})
	_ = database.ReplaceBookAudioTracks("the-odyssey-wilson", []db.BookAudioTrackRow{
		{BookSlug: "the-odyssey-wilson", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/Homer, Emily Wilson - translator/The Odyssey/The Odyssey.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 48000000},
	})

	// Pair B: Divine Comedy (Kirkpatrick in EPUB frontmatter vs unlabeled Ralph Cosham audio)
	_ = database.UpsertBook(db.BookRow{
		Slug: "the-divine-comedy-epub", Title: "The Divine Comedy", Author: "Dante Alighieri",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-dc-ep", BookSlug: "the-divine-comedy-epub", RootID: "r-eb", MediaKind: "epub", SourcePath: danteEPUB})

	_ = database.UpsertBook(db.BookRow{
		Slug: "the-divine-comedy-audio", Title: "The Divine Comedy", Author: "Dante Alighieri", Narrator: "Ralph Cosham",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 100, RenderedChapters: 100,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-dc-au", BookSlug: "the-divine-comedy-audio", RootID: "r-ab", MediaKind: "audiobook",
		SourcePath: "/media/audiobooks/Dante Alighieri/The Divine Comedy (Unabridged)/The Divine Comedy.m4b",
	})
	_ = database.ReplaceBookAudioTracks("the-divine-comedy-audio", []db.BookAudioTrackRow{
		{BookSlug: "the-divine-comedy-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/Dante Alighieri/The Divine Comedy.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 47000000},
	})

	// Pair C: Iliad (Fagles EPUB vs Fagles audiobook -> same translator, MUST auto-merge)
	_ = database.UpsertBook(db.BookRow{
		Slug: "the-iliad", Title: "The Iliad", Author: "Homer",
		Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-il-ep", BookSlug: "the-iliad", RootID: "r-eb", MediaKind: "epub", SourcePath: iliadEPUB})

	_ = database.UpsertBook(db.BookRow{
		Slug: "the-iliad-fagles-audio", Title: "The Iliad", Author: "Homer", Narrator: "Derek Jacobi",
		Description: "Translated by Robert Fagles.",
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 24, RenderedChapters: 24,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "src-il-au", BookSlug: "the-iliad-fagles-audio", RootID: "r-ab", MediaKind: "audiobook",
		SourcePath: "/media/audiobooks/Homer/The Iliad/The Iliad.m4b",
	})
	_ = database.ReplaceBookAudioTracks("the-iliad-fagles-audio", []db.BookAudioTrackRow{
		{BookSlug: "the-iliad-fagles-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/Homer/The Iliad.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 48000000},
	})

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	msum, err := sc.MatchCrossLibrary()
	if err != nil {
		t.Fatalf("MatchCrossLibrary: %v", err)
	}
	if msum.AutoMerged != 1 {
		t.Fatalf("AutoMerged = %d, want 1 (only matching-translator Iliad)", msum.AutoMerged)
	}
	if il, _ := database.GetBook("the-iliad"); il == nil || !il.HasExternalAudio {
		t.Fatalf("expected matching-translator Iliad to auto-merge, got %+v", il)
	}
	if od, _ := database.GetBook("the-odyssey"); od == nil || od.HasExternalAudio {
		t.Fatalf("conflicting-translator Odyssey must NOT auto-merge, got %+v", od)
	}
	odSuggs, _ := database.ListMatchSuggestions("pending", "the-odyssey")
	if len(odSuggs) != 1 || !strings.Contains(odSuggs[0].Reason, "Different translation") {
		t.Fatalf("expected pending suggestion with 'Different translation' for Odyssey, got %+v", odSuggs)
	}
	if dc, _ := database.GetBook("the-divine-comedy-epub"); dc == nil || dc.HasExternalAudio {
		t.Fatalf("one-sided translator Divine Comedy must NOT auto-merge, got %+v", dc)
	}
	dcSuggs, _ := database.ListMatchSuggestions("pending", "the-divine-comedy-epub")
	if len(dcSuggs) != 1 || !strings.Contains(dcSuggs[0].Reason, "Verify translation") {
		t.Fatalf("expected pending suggestion with 'Verify translation' for Divine Comedy, got %+v", dcSuggs)
	}
}

func TestLengthMismatchAndIllustratedEPUBGuards(t *testing.T) {
	// 1. Direct CheckLengthMismatch sanity checks
	if bad, rsn := scanner.CheckLengthMismatch(90000, 229*60*1000); !bad || !strings.Contains(rsn, "Possible abridged") {
		t.Fatalf("expected 90k words vs 3.8h audio to flag abridged, got (%v, %q)", bad, rsn)
	}
	if bad, rsn := scanner.CheckLengthMismatch(250, 265*60*1000); !bad || !strings.Contains(rsn, "Length mismatch") {
		t.Fatalf("expected 250 words vs 4.4h audio to flag length mismatch, got (%v, %q)", bad, rsn)
	}
	if bad, rsn := scanner.CheckLengthMismatch(90000, 580*60*1000); bad {
		t.Fatalf("normal 90k-word novel vs 9.7h audio must not flag, got %q", rsn)
	}
	if bad, rsn := scanner.CheckLengthMismatch(120000, 520*60*1000); bad {
		t.Fatalf("annotated 120k-word classic vs 8.7h audio (~230 wpm) must not flag, got %q", rsn)
	}

	tmp := t.TempDir()
	ebooksRoot := filepath.Join(tmp, "ebooks")

	// 2. Illustrated/scanned EPUB like The Last Hero (18 image-only spines + 2 tiny trailing text spines)
	lastHeroSpines := map[string]string{}
	for i := 1; i <= 18; i++ {
		lastHeroSpines[fmt.Sprintf("p%02d.xhtml", i)] = fmt.Sprintf(`<html><body><p><img src="page-%d.jpg"/></p></body></html>`, i)
	}
	lastHeroSpines["p19.xhtml"] = `<html><body><p>` + strings.Repeat("Illustrations by Paul Kidby and brief endnote text about the hero. ", 12) + `</p></body></html>`
	lastHeroSpines["p20.xhtml"] = `<html><body><p>Copyright notice and publisher credits.</p></body></html>`
	lastHeroEPUB := filepath.Join(ebooksRoot, "Terry Pratchett", "The Last Hero.epub")
	writeTestEPUBZip(t, lastHeroEPUB, "The Last Hero", "Terry Pratchett", lastHeroSpines, 18, nil)

	prof := scanner.InspectEPUBProfile(lastHeroEPUB)
	if !prof.Unsuitable || !strings.Contains(prof.Reason, "Illustrated/Image-only") {
		t.Fatalf("InspectEPUBProfile(Last Hero) = %+v, want Unsuitable Illustrated/Image-only", prof)
	}

	// 3. Unmarked abridged audio paired against a full novel EPUB (~12,000 words = ~1.3h vs 20 min abridged audio -> 600 wpm)
	//    and a normal unabridged novel (~10,000 words vs 60 min audio -> 167 wpm).
	fullChapter := strings.Repeat("Edmond Dantes sailed cleanly into the harbor of Marseilles beneath a bright Mediterranean sky while merchants gathered along the stone quay. ", 300)
	monteEPUB := filepath.Join(ebooksRoot, "Alexandre Dumas", "The Count of Monte Cristo.epub")
	writeTestEPUBZip(t, monteEPUB, "The Count of Monte Cristo", "Alexandre Dumas", map[string]string{
		"ch1.xhtml": `<html><body><p>` + fullChapter + `</p></body></html>`,
		"ch2.xhtml": `<html><body><p>` + fullChapter + `</p></body></html>`,
	}, 0, nil)

	normalEPUB := filepath.Join(ebooksRoot, "Jane Austen", "Pride and Prejudice.epub")
	writeTestEPUBZip(t, normalEPUB, "Pride and Prejudice", "Jane Austen", map[string]string{
		"ch1.xhtml": `<html><body><p>` + fullChapter + `</p></body></html>`,
		"ch2.xhtml": `<html><body><p>` + fullChapter + `</p></body></html>`,
	}, 0, nil)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-eb", Name: "Ebooks", Path: ebooksRoot, Kind: "ebooks", Enabled: true})
	_ = database.UpsertLibraryRoot(db.LibraryRootRow{ID: "r-ab", Name: "Audiobooks", Path: "/media/audiobooks", Kind: "audiobooks", Enabled: true})

	// Monte Cristo: ~12,600 words (~81m expected) vs 20m unmarked abridged audio -> MUST NOT auto-merge
	_ = database.UpsertBook(db.BookRow{Slug: "monte-epub", Title: "The Count of Monte Cristo", Author: "Alexandre Dumas", Origin: "external", HasEPUB: true, AudioSource: "tts"})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-mc-ep", BookSlug: "monte-epub", RootID: "r-eb", MediaKind: "epub", SourcePath: monteEPUB})
	_ = database.UpsertBook(db.BookRow{Slug: "monte-audio", Title: "The Count of Monte Cristo", Author: "Alexandre Dumas", Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 3, RenderedChapters: 3, TotalDurationMS: 20 * 60 * 1000})
	_ = database.ReplaceBookAudioTracks("monte-audio", []db.BookAudioTrackRow{{BookSlug: "monte-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/monte.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 20 * 60 * 1000}})

	// Last Hero: illustrated EPUB vs 4.4h audio -> MUST NOT auto-merge
	_ = database.UpsertBook(db.BookRow{Slug: "hero-epub", Title: "The Last Hero", Author: "Terry Pratchett", Origin: "external", HasEPUB: true, AudioSource: "tts"})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-lh-ep", BookSlug: "hero-epub", RootID: "r-eb", MediaKind: "epub", SourcePath: lastHeroEPUB})
	_ = database.UpsertBook(db.BookRow{Slug: "hero-audio", Title: "The Last Hero", Author: "Terry Pratchett", Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 1, RenderedChapters: 1, TotalDurationMS: 265 * 60 * 1000})
	_ = database.ReplaceBookAudioTracks("hero-audio", []db.BookAudioTrackRow{{BookSlug: "hero-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/hero.mp3", Ext: ".mp3", Codec: "mp3", DurationMS: 265 * 60 * 1000}})

	// Pride & Prejudice: ~12,600 words vs 80m audio (~158 wpm) -> MUST auto-merge!
	_ = database.UpsertBook(db.BookRow{Slug: "pp-epub", Title: "Pride and Prejudice", Author: "Jane Austen", Origin: "external", HasEPUB: true, AudioSource: "tts"})
	_ = database.UpsertBookSource(db.BookSourceRow{ID: "src-pp-ep", BookSlug: "pp-epub", RootID: "r-eb", MediaKind: "epub", SourcePath: normalEPUB})
	_ = database.UpsertBook(db.BookRow{Slug: "pp-audio", Title: "Pride and Prejudice", Author: "Jane Austen", Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 10, RenderedChapters: 10, TotalDurationMS: 80 * 60 * 1000})
	_ = database.ReplaceBookAudioTracks("pp-audio", []db.BookAudioTrackRow{{BookSlug: "pp-audio", TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audiobooks/pp.m4b", Ext: ".m4b", Codec: "aac", DurationMS: 80 * 60 * 1000}})

	sc := scanner.NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	msum, err := sc.MatchCrossLibrary()
	if err != nil {
		t.Fatalf("MatchCrossLibrary: %v", err)
	}
	if msum.AutoMerged != 1 {
		t.Fatalf("AutoMerged = %d, want 1 (only normal-length Pride and Prejudice)", msum.AutoMerged)
	}
	if pp, _ := database.GetBook("pp-epub"); pp == nil || !pp.HasExternalAudio {
		t.Fatalf("expected normal-length Pride and Prejudice to auto-merge, got %+v", pp)
	}
	if mc, _ := database.GetBook("monte-epub"); mc == nil || mc.HasExternalAudio {
		t.Fatalf("unmarked abridged Monte Cristo must NOT auto-merge, got %+v", mc)
	}
	mcSuggs, _ := database.ListMatchSuggestions("pending", "monte-epub")
	if len(mcSuggs) != 1 || !strings.Contains(mcSuggs[0].Reason, "Possible abridged") {
		t.Fatalf("expected pending abridged suggestion for Monte Cristo, got %+v", mcSuggs)
	}
	if lh, _ := database.GetBook("hero-epub"); lh == nil || lh.HasExternalAudio {
		t.Fatalf("illustrated Last Hero must NOT auto-merge, got %+v", lh)
	}
}
