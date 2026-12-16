package scanner_test

import (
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
