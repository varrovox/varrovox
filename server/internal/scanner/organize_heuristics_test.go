package scanner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
)

func TestParseSeriesFromTitle(t *testing.T) {
	cases := []struct {
		in     string
		title  string
		series string
		idx    float64
	}{
		{"A Crown of Swords: Book Seven of The Wheel of Time", "A Crown of Swords", "The Wheel of Time", 7},
		{"The Eye of the World Book One of The Wheel of Time", "The Eye of the World", "The Wheel of Time", 1},
		{"A Memory of Light: Wheel of Time, Book 14", "A Memory of Light", "Wheel of Time", 14},
		{"Titandeath: The Horus Heresy, Book 53", "Titandeath", "The Horus Heresy", 53},
		{"The Final Empire: Mistborn Book 1", "The Final Empire", "Mistborn", 1},
		{"Magic Tree House 1 - Dinosaurs Before Dark", "Dinosaurs Before Dark", "Magic Tree House", 1},
		{"The Way of Kings (The Stormlight Archive, Book 1)", "The Way of Kings", "The Stormlight Archive", 1},
	}
	for _, tc := range cases {
		gotT, gotS, gotI, ok := ParseSeriesFromTitle(tc.in)
		if !ok {
			t.Fatalf("ParseSeriesFromTitle(%q) failed to match", tc.in)
		}
		if gotT != tc.title || gotS != tc.series || gotI != tc.idx {
			t.Fatalf("ParseSeriesFromTitle(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.in, gotT, gotS, gotI, tc.title, tc.series, tc.idx)
		}
	}
}

func TestMessyHomeserverHeuristics(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "audiobooks")

	// Mock ffprobe tags per file so the test runs in milliseconds without ffmpeg.
	tagMap := map[string]map[string]string{}
	writeTrack := func(rel string, tags map[string]string) string {
		full := filepath.Join(audioRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fake-audio-data"), 0o644); err != nil {
			t.Fatal(err)
		}
		tagMap[full] = tags
		return full
	}

	// 1. Horus Heresy messy multi-author folder
	writeTrack("Warhammer 40k The Horus Heresy - complete/01. Horus Rising/ch01.m4a", map[string]string{
		"album": "Horus Rising (Unabridged)", "artist": "Dan Abnett", "album_artist": "Dan Abnett", "composer": "Toby Longworth",
	})
	writeTrack("Warhammer 40k The Horus Heresy - complete/04. Flight of the Eisenstein/ch01.mp3", map[string]string{
		"album": "04. The Flight of the Eisenstein", "album_artist": "Warhammer 40K: The Horus Heresy", "composer": "Jonathan Keeble",
	})
	writeTrack("Warhammer 40k The Horus Heresy - complete/49. Wolfsbane/ch01.mp3", map[string]string{
		"album": "Wolfsbane by Guy Haley", "artist": "Jonathan Keeble", "composer": "Black Library",
	})
	writeTrack("Warhammer 40k The Horus Heresy - complete/51. Slaves to Darkness/ch01.mp3", map[string]string{
		"album": "Slaves To Darkness", "artist": "John French/Jonathan Keeble",
	})
	writeTrack("Warhammer 40k The Horus Heresy - complete/53. Titandeath/Titandeath The Horus Heresy, Book 53.m4b", map[string]string{
		"album": "Titandeath: The Horus Heresy, Book 53", "artist": "Guy Haley", "composer": "Jonathan Keeble",
	})

	// 2. Magic Tree House broken-tag folders
	writeTrack("Magic Tree House Books/Magic Tree House 1 - Dinosaurs Before Dark/01.mp3", map[string]string{
		"album": "Magic Tree House", "artist": "Artist",
	})
	writeTrack("Magic Tree House Books/Magic Tree House 2 - The Knight at Dawn/01.mp3", map[string]string{
		"album": "Magic Tree House", "artist": "Magic Tree House Books",
	})
	writeTrack("Magic Tree House Books/Magic Tree House 3 - Mummies in the Morning/01.mp3", map[string]string{
		"album": "Magic Tree House", "artist": "Magic Tree House",
	})

	// 3. A to Z Mysteries flat multi-.m4b folder
	writeTrack("A to Z Mysteries/A-Z Mysteries - The Absent Author.m4b", map[string]string{
		"album": "A-Z Mysteries - The Absent Author", "artist": "Ron Roy",
	})
	writeTrack("A to Z Mysteries/A-Z Mysteries - The Bald Bandit.m4b", map[string]string{
		"album": "A-Z Mysteries - The Bald Bandit", "artist": "Ron Roy",
	})
	writeTrack("A to Z Mysteries/A-Z Mysteries - The Canary Caper.m4b", map[string]string{
		"album": "A-Z Mysteries - The Canary Caper", "artist": "Ron Roy",
	})

	// 4. Wheel of Time across two author folders
	writeTrack("Robert Jordan/The Eye of the World (Unabridged)/The Eye of the World Book One of The Wheel of Time.mp3", map[string]string{
		"album": "The Eye of the World", "artist": "Robert Jordan",
	})
	writeTrack("Robert Jordan, Brandon Sanderson/A Memory of Light- Wheel of Time, Book 14/A Memory of Light Wheel of Time, Book 14.mp3", map[string]string{
		"album": "A Memory of Light: Wheel of Time, Book 14", "artist": "Robert Jordan, Brandon Sanderson",
	})

	// 5. Large publisher/course catalog folder (16 courses -> collapsed Catalog Collection!)
	for i := 1; i <= 16; i++ {
		writeTrack(fmt.Sprintf("The Teaching Company~Burnedheal~/Course %02d/01.mp3", i), map[string]string{
			"album": fmt.Sprintf("History Lecture %d", i), "artist": "The Teaching Company",
		})
	}

	sc := NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(ctx context.Context, path string) (*ProbedTrack, error) {
		return &ProbedTrack{
			Path:       path,
			Ext:        filepath.Ext(path),
			DurationMS: 600_000,
			Codec:      "mp3",
			SampleRate: 44100,
			Channels:   1,
			Tags:       tagMap[path],
		}, nil
	}
	sc.ExtractCover = func(ctx context.Context, trackPath, outPath, codec string) error { return nil }

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatal(err)
	}

	// Verify Horus Heresy: all 5 grouped under ONE unified "The Horus Heresy" series with clean titles & numbers!
	hh, err := database.GetSeriesBySlug("the-horus-heresy")
	if err != nil || hh == nil {
		allS, _ := database.ListSeries()
		t.Fatalf("expected 'the-horus-heresy' series, got all=%+v", allS)
	}
	links, _ := database.ListAllBookSeriesLinks()
	hhBooks := map[string]db.BookSeriesLink{}
	for _, l := range links {
		if l.SeriesID == hh.ID {
			hhBooks[l.BookSlug] = l
		}
	}
	if len(hhBooks) != 5 {
		t.Fatalf("expected 5 Horus Heresy books in series, got %d: %+v", len(hhBooks), hhBooks)
	}

	// Check Horus #4 stripped "04. " and cleared series-in-author
	b4, _ := database.GetBook("04-the-flight-of-the-eisenstein")
	if b4 == nil {
		t.Fatalf("missing Flight of the Eisenstein; hhBooks=%+v", hhBooks)
	}
	if b4.Title != "The Flight of the Eisenstein" || b4.SeriesIndex != 4 || b4.Author != "" {
		t.Fatalf("Horus #4 cleanup mismatch: title=%q idx=%v author=%q series=%q", b4.Title, b4.SeriesIndex, b4.Author, b4.Series)
	}

	// Check Horus #49 recovered author Guy Haley & moved Jonathan Keeble -> narrator
	b49, _ := database.GetBook("wolfsbane-by-guy-haley")
	if b49 == nil {
		t.Fatal("missing Wolfsbane")
	}
	if b49.Title != "Wolfsbane" || b49.Author != "Guy Haley" || b49.Narrator != "Jonathan Keeble" || b49.SeriesIndex != 49 {
		t.Fatalf("Horus #49 cleanup mismatch: title=%q author=%q narrator=%q idx=%v", b49.Title, b49.Author, b49.Narrator, b49.SeriesIndex)
	}

	// Check Horus #51 split "John French/Jonathan Keeble"
	b51, _ := database.GetBook("slaves-to-darkness")
	if b51 == nil {
		t.Fatal("missing Slaves to Darkness")
	}
	if b51.Author != "John French" || b51.Narrator != "Jonathan Keeble" || b51.SeriesIndex != 51 {
		t.Fatalf("Horus #51 split mismatch: author=%q narrator=%q idx=%v", b51.Author, b51.Narrator, b51.SeriesIndex)
	}

	// Verify Magic Tree House recovered distinct titles + indices 1..3 under one Series!
	mth, _ := database.GetSeriesBySlug("magic-tree-house")
	if mth == nil {
		allS, _ := database.ListSeries()
		t.Fatalf("expected magic-tree-house series, got %+v", allS)
	}
	mthCnt := 0
	for _, l := range links {
		if l.SeriesID == mth.ID {
			mthCnt++
		}
	}
	if mthCnt != 3 {
		t.Fatalf("expected 3 Magic Tree House books, got %d", mthCnt)
	}

	// Verify A to Z Mysteries grouped and stripped prefix
	az, _ := database.GetSeriesBySlug("a-to-z-mysteries")
	if az == nil {
		allS, _ := database.ListSeries()
		t.Fatalf("expected a-to-z-mysteries series, got %+v", allS)
	}
	absent, _ := database.GetBook("a-z-mysteries-the-absent-author")
	if absent == nil || absent.Title != "The Absent Author" || absent.Series != "A to Z Mysteries" {
		t.Fatalf("A-Z Mysteries cleanup mismatch: %+v", absent)
	}

	// Verify Wheel of Time unified across both author folders!
	wot, _ := database.GetSeriesBySlug("the-wheel-of-time")
	if wot == nil {
		wot, _ = database.GetSeriesBySlug("wheel-of-time")
	}
	if wot == nil {
		allS, _ := database.ListSeries()
		t.Fatalf("expected wheel-of-time series, got %+v", allS)
	}
	if az.SortName != "A to Z Mysteries" {
		t.Fatalf("expected A to Z Mysteries sort name preserved, got %q", az.SortName)
	}
	wotCnt := 0
	for _, l := range links {
		if l.SeriesID == wot.ID {
			wotCnt++
		}
	}
	if wotCnt != 2 {
		t.Fatalf("expected 2 Wheel of Time books unified, got %d", wotCnt)
	}

	// Verify The Teaching Company became a collapsed Catalog Collection!
	cols, _ := database.ListCollectionsForUser("default")
	var tcCol *db.CollectionRow
	for i := range cols {
		if cols[i].Name == "The Teaching Company" {
			tcCol = &cols[i]
		}
	}
	if tcCol == nil || tcCol.Kind != "catalog" || !tcCol.CollapseOnShelf {
		t.Fatalf("expected collapsed catalog collection 'The Teaching Company', got %+v", cols)
	}
	tcItems, _ := database.ListCollectionItems(tcCol.ID)
	if len(tcItems) != 16 {
		t.Fatalf("expected 16 items in The Teaching Company collection, got %d", len(tcItems))
	}

	// Verify manual edit lock prevents ReorganizeLibraryMetadata from overwriting user edits!
	customTitle := "My Custom Flight"
	if err := database.UpdateBookMetadataInDB(b4.Slug, db.BookMetadataUpdate{Title: &customTitle, ClearSeries: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ReorganizeLibraryMetadata(); err != nil {
		t.Fatal(err)
	}
	b4After, _ := database.GetBook(b4.Slug)
	if b4After.Title != customTitle || b4After.Series != "" {
		t.Fatalf("locked fields overwritten by reorganize! title=%q series=%q", b4After.Title, b4After.Series)
	}
}

func TestStripKnownSeriesPrefixNumberAndJunkAuthorCleanup(t *testing.T) {
	if clean := CleanAuthorString("Artist"); clean != "" {
		t.Fatalf("expected junk 'Artist' cleared, got %q", clean)
	}
	if clean := CleanAuthorString("Unknown artist"); clean != "" {
		t.Fatalf("expected junk 'Unknown artist' cleared, got %q", clean)
	}
	if clean := CleanAuthorString("Track"); clean != "" {
		t.Fatalf("expected junk 'Track' cleared, got %q", clean)
	}
	title, seq, ok := stripKnownSeriesPrefixNumber("Magic Tree House 25 Stage Fright on a Summer Night", "Magic Tree House")
	if !ok || seq != 25 || title != "Stage Fright on a Summer Night" {
		t.Fatalf("unexpected space-separated prefix parse: title=%q seq=%v ok=%v", title, seq, ok)
	}
}

func TestFilterBogusFolderAndAuthorSeries(t *testing.T) {
	if !IsJunkSeriesName("Book") || !IsJunkSeriesName("Short Stories") || !IsJunkSeriesName("Audiobooks") {
		t.Fatalf("expected generic container words to be rejected as junk series names")
	}
	if IsJunkSeriesName("Redwall") || IsJunkSeriesName("Foundation") {
		t.Fatalf("valid series names were falsely marked as junk")
	}
	// "Book 1 - Foundation" must NEVER create a series named "Book"
	if _, ser, _, ok := ParseSeriesFromTitle("Book 1 - Foundation"); ok && ser == "Book" {
		t.Fatalf("ParseSeriesFromTitle falsely parsed generic 'Book' as a series")
	}

	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "audiobooks")
	tagMap := map[string]map[string]string{}
	writeTrack := func(rel string, tags map[string]string) {
		full := filepath.Join(audioRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fake-audio"), 0o644); err != nil {
			t.Fatal(err)
		}
		tagMap[full] = tags
	}

	// Author folder "Isaac Asimov/" with numbered "Book 1..4" plus unnumbered standalones
	writeTrack("Isaac Asimov/Book 1 - Foundation/01.mp3", map[string]string{"album": "Foundation Book I - Foundation", "artist": "Isaac Asimov"})
	writeTrack("Isaac Asimov/Book 2 - Foundation and Empire/01.mp3", map[string]string{"album": "Foundation Book II - Foundation and Empire", "artist": "Isaac Asimov"})
	writeTrack("Isaac Asimov/Book 3 - Second Foundation/01.mp3", map[string]string{"album": "Foundation Book III - Second Foundation", "artist": "Isaac Asimov"})
	writeTrack("Isaac Asimov/Book 4 - Foundation's Edge/01.mp3", map[string]string{"album": "Foundation Book IV - Foundation's Edge", "artist": "Isaac Asimov"})
	writeTrack("Isaac Asimov/Azazel/01.mp3", map[string]string{"album": "Azazel", "artist": "Isaac Asimov"})
	writeTrack("Isaac Asimov/Nemesis/01.mp3", map[string]string{"album": "Nemesis", "artist": "Isaac Asimov"})

	// Pre-seed two legacy bogus scanned books ("Book" series and unnumbered "Isaac Asimov" #0)
	// plus a legitimate numbered anthology ("Lovecraft" #1) that MUST survive.
	for _, row := range []db.BookRow{
		{Slug: "legacy-book-ser", Title: "Legacy Foundation", Author: "Isaac Asimov", Series: "Book", SeriesIndex: 1, Origin: "external"},
		{Slug: "legacy-author-ser", Title: "Legacy Azazel", Author: "Isaac Asimov", Series: "Isaac Asimov", SeriesIndex: 0, Origin: "external"},
		{Slug: "lovecraft-1", Title: "The Call of Cthulhu", Author: "H. P. Lovecraft", Series: "Lovecraft", SeriesIndex: 1, Origin: "external"},
	} {
		if err := database.UpsertBook(row); err != nil {
			t.Fatal(err)
		}
	}

	sc := NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(ctx context.Context, path string) (*ProbedTrack, error) {
		return &ProbedTrack{Path: path, Ext: ".mp3", DurationMS: 600_000, Codec: "mp3", Tags: tagMap[path]}, nil
	}
	sc.ExtractCover = func(ctx context.Context, trackPath, outPath, codec string) error { return nil }

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatal(err)
	}

	if s, _ := database.GetSeriesBySlug("book"); s != nil {
		t.Fatalf("bogus 'Book' series should have been rejected and pruned, got %+v", s)
	}
	if s, _ := database.GetSeriesBySlug("isaac-asimov"); s != nil {
		t.Fatalf("bogus author-name 'Isaac Asimov' series should have been rejected and pruned, got %+v", s)
	}
	if s, _ := database.GetSeriesBySlug("lovecraft"); s == nil {
		t.Fatalf("legitimate numbered 'Lovecraft' series should have been preserved")
	}
}

func TestBrokenAlbumTagRecoveryFromFolderAndChapters(t *testing.T) {
	// 1. Tight dash without space after '-' works for titles, while numeric ranges like "9-16" stay rejected.
	gotT, gotS, gotI, ok := ParseSeriesFromTitle("Magic Tree House 32 -Winter of the Ice Wizard")
	if !ok || gotT != "Winter of the Ice Wizard" || gotS != "Magic Tree House" || gotI != 32 {
		t.Fatalf("expected tight-dash series parse, got (%q, %q, %v, %v)", gotT, gotS, gotI, ok)
	}
	if _, _, _, badOK := ParseSeriesFromTitle("Magic Tree House Books 9-16"); badOK {
		t.Fatalf("expected numeric range '9-16' to be rejected")
	}

	// 2. Chapter-title common-prefix inference
	inferred := inferTitleFromChapters([]db.BookChapterMeta{
		{Title: "Magic Tree House 32 -Winter of the Ice Wizard (1)"},
		{Title: "Magic Tree House 32 -Winter of the Ice Wizard (2)"},
		{Title: "Magic Tree House 32 -Winter of the Ice Wizard (3)"},
	})
	if inferred != "Magic Tree House 32 -Winter of the Ice Wizard" {
		t.Fatalf("unexpected chapter-inferred title: %q", inferred)
	}
	if bad := inferTitleFromChapters([]db.BookChapterMeta{{Title: "8678"}, {Title: "8678"}}); bad != "" {
		t.Fatalf("expected purely numeric chapter titles ignored, got %q", bad)
	}
	if bad := inferTitleFromChapters([]db.BookChapterMeta{{Title: "Chapter 1"}, {Title: "Chapter 2"}}); bad != "" {
		t.Fatalf("expected generic 'Chapter N' titles ignored, got %q", bad)
	}

	// 3. End-to-end ReorganizeLibraryMetadata recovery for both folder-backed and chapter-only broken album tags
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "audiobooks")
	tagMap := map[string]map[string]string{}
	writeTrack := func(rel string, tags map[string]string) {
		full := filepath.Join(audioRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fake-audio"), 0o644); err != nil {
			t.Fatal(err)
		}
		tagMap[full] = tags
	}

	writeTrack("Magic Tree House Books/Magic Tree House 32 -Winter of the Ice Wizard/01.mp3", map[string]string{
		"album": "Magic Tree House Coullection:", "artist": "Mary Pope Osborne", "title": "Magic Tree House 32 -Winter of the Ice Wizard (1)",
	})
	writeTrack("Magic Tree House Books/Magic Tree House 32 -Winter of the Ice Wizard/02.mp3", map[string]string{
		"album": "Magic Tree House Coullection:", "artist": "Mary Pope Osborne", "title": "Magic Tree House 32 -Winter of the Ice Wizard (2)",
	})
	writeTrack("More Vaccines/01.mp3", map[string]string{
		"album": "Unknown album (3/8/2023 10:35:11 AM)", "artist": "Doctor",
	})

	// Also seed a broken-title book whose folder has no title, only chapter titles!
	if err := database.UpsertBook(db.BookRow{
		Slug:        "chapter-only-mth",
		Title:       "Magic Tree House Coullection:",
		Author:      "Mary Pope Osborne",
		Series:      "Magic Tree House",
		Origin:      "external",
		AudioSource: "imported",
		ChaptersMeta: []db.BookChapterMeta{
			{File: "01.mp3", Title: "Magic Tree House 32 -Winter of the Ice Wizard (1)"},
			{File: "02.mp3", Title: "Magic Tree House 32 -Winter of the Ice Wizard (2)"},
			{File: "03.mp3", Title: "Magic Tree House 32 -Winter of the Ice Wizard (3)"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	sc := NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(ctx context.Context, path string) (*ProbedTrack, error) {
		return &ProbedTrack{Path: path, Ext: ".mp3", DurationMS: 300_000, Codec: "mp3", Tags: tagMap[path]}, nil
	}
	sc.ExtractCover = func(ctx context.Context, trackPath, outPath, codec string) error { return nil }

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	if _, err := sc.ScanRoot(context.Background(), roots[0].ID); err != nil {
		t.Fatal(err)
	}

	books, _ := database.ListBooks()
	var mth32, vaccines, chOnly *db.BookRow
	for i := range books {
		switch {
		case books[i].Slug == "chapter-only-mth":
			chOnly = &books[i]
		case books[i].Title == "Winter of the Ice Wizard" && books[i].Slug != "chapter-only-mth":
			mth32 = &books[i]
		case books[i].Title == "More Vaccines":
			vaccines = &books[i]
		}
	}
	if mth32 == nil || mth32.Series != "Magic Tree House" || mth32.SeriesIndex != 32 {
		t.Fatalf("expected Magic Tree House #32 Winter of the Ice Wizard recovered, got books=%+v", books)
	}
	if chOnly == nil || chOnly.Title != "Winter of the Ice Wizard" || chOnly.SeriesIndex != 32 {
		t.Fatalf("expected chapter-only recovery to Winter of the Ice Wizard #32, got %+v", chOnly)
	}
	if vaccines == nil {
		t.Fatalf("expected 'Unknown album (...)' recovered to 'More Vaccines', got books=%+v", books)
	}
}

func TestDetectCleanupSuggestionsSkipsSelfNarratedAndFindsSeriesVariants(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	seed := func(b db.BookRow) {
		t.Helper()
		if err := database.UpsertBook(b); err != nil {
			t.Fatalf("upsert %s: %v", b.Slug, err)
		}
		if err := database.SyncBookRelations(b.Slug, b.Author, b.Series, b.SeriesIndex, false); err != nil {
			t.Fatalf("sync relations %s: %v", b.Slug, err)
		}
	}

	// 1. Self-narrating author (e.g. Great Courses professor / Mary Pope Osborne) should NOT be flagged.
	seed(db.BookRow{Slug: "gc-1", Title: "How to Listen to Great Music", Author: "Robert Greenberg", Narrator: "Robert Greenberg", AudioSource: "imported"})
	seed(db.BookRow{Slug: "gc-2", Title: "Symphonies of Beethoven", Author: "Robert Greenberg", Narrator: "Robert Greenberg", AudioSource: "imported"})
	// Co-author who narrates their own book should also NOT be flagged.
	seed(db.BookRow{Slug: "kill-1", Title: "Killing Lincoln", Author: "Bill O'Reilly, Martin Dugard", Narrator: "Bill O'Reilly", AudioSource: "imported"})
	seed(db.BookRow{Slug: "kill-2", Title: "Killing the Rising Sun", Author: "Bill O'Reilly, Martin Dugard", Narrator: "Robert Petkoff, Bill O'Reilly", AudioSource: "imported"})

	// 2. Real narrator appearing in multi-narrator strings for OTHER authors AND sitting in Author on a mis-tagged book SHOULD be flagged.
	seed(db.BookRow{Slug: "hh-1", Title: "Born of Flame", Author: "Nick Kyme", Narrator: "Jonathan Keeble, Saul Reichlin", AudioSource: "imported"})
	seed(db.BookRow{Slug: "hh-2", Title: "Slaves to Darkness", Author: "John French", Narrator: "Jonathan Keeble", AudioSource: "imported"})
	seed(db.BookRow{Slug: "hh-bad", Title: "Prince of Crows", Author: "Jonathan Keeble", Narrator: "Black Library", AudioSource: "imported"})

	// 3. Hidden book should not trigger a narrator suggestion.
	seed(db.BookRow{Slug: "other-1", Title: "Book A", Author: "Real Writer", Narrator: "Hidden Narrator", AudioSource: "imported"})
	seed(db.BookRow{Slug: "other-2", Title: "Book B", Author: "Real Writer", Narrator: "Hidden Narrator", AudioSource: "imported"})
	seed(db.BookRow{Slug: "hidden-bad", Title: "Hidden Copy", Author: "Hidden Narrator", Narrator: "Real Writer", AudioSource: "imported", Hidden: true})

	// 4. Series split with "Trilogy" suffix should be flagged as merge_series into the shorter canonical name.
	seed(db.BookRow{Slug: "div-1", Title: "Divergent", Author: "Veronica Roth", Series: "Divergent", SeriesIndex: 1, AudioSource: "imported"})
	seed(db.BookRow{Slug: "div-2", Title: "Insurgent", Author: "Veronica Roth", Series: "Divergent", SeriesIndex: 2, AudioSource: "imported"})
	seed(db.BookRow{Slug: "div-3", Title: "Allegiant", Author: "Veronica Roth", Series: "Divergent Trilogy", SeriesIndex: 3, AudioSource: "imported"})

	sc := NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	suggs, err := sc.DetectCleanupSuggestions()
	if err != nil {
		t.Fatalf("DetectCleanupSuggestions: %v", err)
	}

	seen := map[string]CleanupSuggestion{}
	for _, s := range suggs {
		seen[s.Kind+":"+s.SourceSlug] = s
	}

	if _, bad := seen["swap_narrator:robert-greenberg"]; bad {
		t.Fatalf("expected self-narrating Robert Greenberg NOT to be flagged, got %+v", suggs)
	}
	if _, bad := seen["swap_narrator:bill-oreilly"]; bad {
		t.Fatalf("expected self-narrating co-author Bill O'Reilly NOT to be flagged, got %+v", suggs)
	}
	if _, bad := seen["swap_narrator:hidden-narrator"]; bad {
		t.Fatalf("expected hidden book NOT to trigger swap_narrator, got %+v", suggs)
	}
	if _, ok := seen["swap_narrator:jonathan-keeble"]; !ok {
		t.Fatalf("expected Jonathan Keeble to be flagged as swap_narrator, got %+v", suggs)
	}
	if ms, ok := seen["merge_series:divergent-trilogy"]; !ok || ms.TargetSlug != "divergent" {
		t.Fatalf("expected Divergent Trilogy -> Divergent merge_series suggestion, got %+v", suggs)
	}
}

func TestAudibleReelsAndJunkAudioTagInference(t *testing.T) {
	// 1. IsJunkAudioTitle catches Audible Reels URLs, Mp3Wrap, bare domains, and generic placeholders
	// while never flagging legitimate book titles.
	for _, junk := range []string{
		"https://m.media-amazon.com/images/I/C1IwwWbQscL.mp4 |adbl| A lone astronaut must save the earth.",
		"https://m.media-amazon.com/images/G/01/Audible/en_US/Reels/11_RebeccaYarros_OnyxStorm.mp4 |adbl| The Empyrean series continues.",
		"http://mp3splt.sourceforge.net",
		"Use Mp3Splt to obtain original tracks",
		"AudioBooksForFree.Com",
		"Unknown album (3/8/2023 10:35:11 AM)",
		"Disc_01",
	} {
		if !IsJunkAudioTitle(junk) {
			t.Fatalf("expected IsJunkAudioTitle(%q) == true", junk)
		}
	}
	for _, valid := range []string{
		"Project Hail Mary",
		"Capitalism: The Unknown Ideal",
		"Book of Mormon | Doctrine and Covenants | Pearl of Great Price",
		"1984",
		"Dot.com Bubble",
		"Escape from Camp 14: One Man's Remarkable Odyssey from North Korea to Freedom in the West",
	} {
		if IsJunkAudioTitle(valid) {
			t.Fatalf("expected IsJunkAudioTitle(%q) == false", valid)
		}
	}

	// 2. Audible Reels promo URL in `album` falls back cleanly to `title` and parses SERIES + PART.
	phm := InferAudiobookMetadata([]*ProbedTrack{{
		Path: "/media/audiobooks/Andy Weir/Project Hail Mary/Project Hail Mary.m4b",
		Ext:  ".m4b",
		Tags: map[string]string{
			"title":        "Project Hail Mary",
			"album":        "https://m.media-amazon.com/images/I/C1IwwWbQscL.mp4 |adbl| A lone astronaut must save the earth from disaster in this incredible new science-based thriller from the number-one New York Times best-selling author of The Martian.",
			"artist":       "Andy Weir",
			"album_artist": "Andy Weir",
			"composer":     "Ray Porter",
			"date":         "2021",
		},
	}}, "Project Hail Mary", "Andy Weir")
	if phm.Title != "Project Hail Mary" || phm.Author != "Andy Weir" || phm.Narrator != "Ray Porter" {
		t.Fatalf("unexpected Project Hail Mary metadata: %+v", phm)
	}

	onyx := InferAudiobookMetadata([]*ProbedTrack{{
		Path: "/media/audiobooks/Rebecca Yarros/Onyx Storm/Onyx Storm - Empyrean, Book 3.m4b",
		Ext:  ".m4b",
		Tags: map[string]string{
			"title":        "Onyx Storm",
			"album":        "https://m.media-amazon.com/images/G/01/Audible/en_US/Reels/11_RebeccaYarros_OnyxStorm.mp4 |adbl| The Empyrean series continues...",
			"artist":       "Rebecca Yarros",
			"album_artist": "Rebecca Yarros",
			"series":       "The Empyrean",
			"part":         "3",
		},
	}}, "Onyx Storm", "Rebecca Yarros")
	if onyx.Title != "Onyx Storm" || onyx.Series != "The Empyrean" || onyx.SeriesIndex != 3 {
		t.Fatalf("unexpected Onyx Storm metadata: %+v", onyx)
	}

	// 3. Long unrelated promo blurb in `album` (even without URL/|adbl|) falls back to clean `title`,
	// whereas legitimate "Title: Subtitle" album tags are preserved.
	blurb := InferAudiobookMetadata([]*ProbedTrack{{
		Path: "/media/audiobooks/Andy Weir/Project Hail Mary/Project Hail Mary.m4b",
		Ext:  ".m4b",
		Tags: map[string]string{
			"title": "Project Hail Mary",
			"album": "A lone astronaut must save the earth from disaster in this incredible new science-based thriller from the number-one New York Times best-selling author of The Martian.",
		},
	}}, "Project Hail Mary", "Andy Weir")
	if blurb.Title != "Project Hail Mary" {
		t.Fatalf("expected blurb album fallback to title, got %+v", blurb)
	}

	subtitled := InferAudiobookMetadata([]*ProbedTrack{{
		Path: "/media/audiobooks/Author/The Body Keeps the Score/book.m4b",
		Ext:  ".m4b",
		Tags: map[string]string{
			"title": "The Body Keeps the Score",
			"album": "The Body Keeps the Score: Brain, Mind, and Body in the Healing of Trauma (Unabridged)",
		},
	}}, "The Body Keeps the Score", "Bessel van der Kolk")
	if subtitled.Title != "The Body Keeps the Score: Brain, Mind, and Body in the Healing of Trauma" {
		t.Fatalf("expected subtitled album preserved, got %+v", subtitled)
	}

	// 4. Mp3Wrap junk in album/title/artist recovers cleanly from folder + parent author directory.
	edward := InferAudiobookMetadata([]*ProbedTrack{{
		Path: "/media/audiobooks/Christopher Marlowe/Edward II/Edward II.mp3",
		Ext:  ".mp3",
		Tags: map[string]string{
			"album":  "http://mp3splt.sourceforge.net",
			"title":  "Use Mp3Splt to obtain original tracks",
			"artist": "File wrapped with Mp3Wrap",
		},
	}}, "Edward II", "Christopher Marlowe")
	if edward.Title != "Edward II" || edward.Author != "Christopher Marlowe" {
		t.Fatalf("expected Mp3Wrap fallback to folder/parent, got %+v", edward)
	}

	// 5. Bare colon subtitle after a number in a standalone title is NOT misparsed as a series,
	// while explicit "Book N:" / "#N:" markers still match.
	if _, ser, _, ok := ParseSeriesFromTitle("Escape from Camp 14: One Man's Remarkable Odyssey from North Korea to Freedom in the West"); ok {
		t.Fatalf("expected Escape from Camp 14 colon subtitle NOT to match series, got %q", ser)
	}
	if gotT, gotS, gotI, ok := ParseSeriesFromTitle("Mistborn Book 1: The Final Empire"); !ok || gotT != "The Final Empire" || gotS != "Mistborn" || gotI != 1 {
		t.Fatalf("expected explicit 'Book 1:' series match, got (%q, %q, %v, %v)", gotT, gotS, gotI, ok)
	}

	// 6. Scanner self-heals previously-indexed unchanged books whose DB row has a junk URL/Mp3Wrap title,
	// AND Rule D does not strip shared series prefixes down to bare "Vol. N" titles.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	audioRoot := filepath.Join(tmp, "audiobooks")
	tagMap := map[string]map[string]string{}
	writeTrack := func(rel string, tags map[string]string) string {
		full := filepath.Join(audioRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fake-audio-data"), 0o644); err != nil {
			t.Fatal(err)
		}
		tagMap[full] = tags
		return full
	}

	phmPath := writeTrack("Andy Weir/Project Hail Mary/Project Hail Mary.m4b", map[string]string{
		"title":        "Project Hail Mary",
		"album":        "https://m.media-amazon.com/images/I/C1IwwWbQscL.mp4 |adbl| A lone astronaut must save the earth.",
		"artist":       "Andy Weir",
		"album_artist": "Andy Weir",
		"composer":     "Ray Porter",
	})
	edwardPath := writeTrack("Christopher Marlowe/Edward II/Edward II.mp3", map[string]string{
		"album":  "http://mp3splt.sourceforge.net",
		"title":  "Use Mp3Splt to obtain original tracks",
		"artist": "File wrapped with Mp3Wrap",
	})
	for i := 1; i <= 3; i++ {
		writeTrack(fmt.Sprintf("Beth Brower/Emma Vol %d/book.m4b", i), map[string]string{
			"title":        fmt.Sprintf("The Unselected Journals of Emma M. Lion: Vol. %d", i),
			"album":        fmt.Sprintf("The Unselected Journals of Emma M. Lion: Vol. %d (Unabridged)", i),
			"artist":       "Beth Brower",
			"album_artist": "Beth Brower",
			"series":       "The Unselected Journals of Emma M. Lion",
			"part":         fmt.Sprintf("%d", i),
		})
	}

	sc := NewService(database, filepath.Join(tmp, "books"), filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(ctx context.Context, path string) (*ProbedTrack, error) {
		return &ProbedTrack{Path: path, Ext: filepath.Ext(path), DurationMS: 600_000, Codec: "aac", Tags: tagMap[path]}, nil
	}
	sc.ExtractCover = func(ctx context.Context, trackPath, outPath, codec string) error { return nil }
	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	rootID := roots[0].ID

	// Pre-seed legacy broken DB rows matching the exact file size/mtime on disk (simulating pre-fix scan).
	seedBroken := func(slug, title, author, path string) {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertBook(db.BookRow{
			Slug: slug, Title: title, Author: author, Origin: "external", AudioSource: "imported",
		}); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertBookSource(db.BookSourceRow{
			ID: "src-" + slug, BookSlug: slug, RootID: rootID, MediaKind: "audiobook",
			SourcePath: path, SizeBytes: st.Size(), MtimeNS: st.ModTime().UnixNano(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedBroken("legacy-phm", "https://m.media-amazon.com/images/I/C1IwwWbQscL.mp4 |adbl| A lone astronaut must save the earth.", "Andy Weir", phmPath)
	seedBroken("legacy-edward", "http://mp3splt.sourceforge.net", "File wrapped with Mp3Wrap", edwardPath)

	if _, err := sc.ScanRoot(context.Background(), rootID); err != nil {
		t.Fatal(err)
	}

	phmRow, _ := database.GetBook("legacy-phm")
	if phmRow == nil || phmRow.Title != "Project Hail Mary" || phmRow.Narrator != "Ray Porter" {
		t.Fatalf("expected pre-existing Audible Reels book self-healed on scan, got %+v", phmRow)
	}
	edwardRow, _ := database.GetBook("legacy-edward")
	if edwardRow == nil || edwardRow.Title != "Edward II" || edwardRow.Author != "Christopher Marlowe" {
		t.Fatalf("expected pre-existing Mp3Wrap book self-healed on scan, got %+v", edwardRow)
	}
	emma1, _ := database.GetBook("the-unselected-journals-of-emma-m-lion-vol-1")
	if emma1 == nil || emma1.Title != "The Unselected Journals of Emma M. Lion: Vol. 1" || emma1.SeriesIndex != 1 {
		t.Fatalf("expected Emma Vol. 1 title preserved and PART=1 parsed, got %+v", emma1)
	}
}
