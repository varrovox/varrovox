package db

import (
	"path/filepath"
	"testing"
)

func TestAuthorAndSeriesNormalization(t *testing.T) {
	if k1, k2 := NormalizeSeriesKey("The Horus Heresy"), NormalizeSeriesKey("Horus Heresy"); k1 != k2 || k1 != "horus heresy" {
		t.Fatalf("series norm mismatch: %q vs %q", k1, k2)
	}
	if k1, k2 := NormalizeAuthorKey("J.K. Rowling"), NormalizeAuthorKey("J. K. Rowling"); k1 != k2 || k1 != "jk rowling" {
		t.Fatalf("author initial norm mismatch: %q vs %q", k1, k2)
	}
	if k1, k2 := NormalizeAuthorKey("C.S. Lewis"), NormalizeAuthorKey("C. S. Lewis"); k1 != k2 || k1 != "cs lewis" {
		t.Fatalf("author C.S. Lewis norm mismatch: %q vs %q", k1, k2)
	}

	p1 := ParseAuthorList("Brown, Dan")
	if len(p1) != 1 || p1[0].Name != "Dan Brown" || p1[0].Role != "author" {
		t.Fatalf("expected Dan Brown, got %+v", p1)
	}
	p2 := ParseAuthorList("Robert Jordan, Brandon Sanderson")
	if len(p2) != 2 || p2[0].Name != "Robert Jordan" || p2[1].Name != "Brandon Sanderson" {
		t.Fatalf("expected 2 co-authors, got %+v", p2)
	}
	p3 := ParseAuthorList("Gabriel García Márquez, Gregory Rabassa - translator")
	if len(p3) != 2 || p3[0].Role != "author" || p3[1].Name != "Gregory Rabassa" || p3[1].Role != "translator" {
		t.Fatalf("expected author + translator, got %+v", p3)
	}
	p4 := ParseAuthorList("Cressida Cowell Audiobooks")
	if len(p4) != 1 || p4[0].Name != "Cressida Cowell" {
		t.Fatalf("expected stripped folder suffix, got %+v", p4)
	}
	if sn := AuthorSortName("Brandon Sanderson"); sn != "Sanderson, Brandon" {
		t.Fatalf("unexpected sort name: %q", sn)
	}
	if sn := AuthorSortName("The Teaching Company"); sn != "Teaching Company" {
		t.Fatalf("unexpected collective sort name: %q", sn)
	}
}

func TestOrganizationCRUDMergeAndLocks(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// Seed books with series + co-authors + duplicate-ish author formatting.
	books := []BookRow{
		{Slug: "horus-rising", Title: "Horus Rising", Author: "Dan Abnett", Series: "The Horus Heresy", SeriesIndex: 1},
		{Slug: "false-gods", Title: "False Gods", Author: "Graham McNeill", Series: "Horus Heresy", SeriesIndex: 2},
		{Slug: "memory-of-light", Title: "A Memory of Light", Author: "Robert Jordan, Brandon Sanderson", Series: "The Wheel of Time", SeriesIndex: 14},
		{Slug: "way-of-kings", Title: "The Way of Kings", Author: "Brandon Sanderson", Series: "The Stormlight Archive", SeriesIndex: 1},
		{Slug: "how-to-train", Title: "How to Train Your Dragon", Author: "David Tennant"},
	}
	for _, b := range books {
		if err := d.UpsertBook(b); err != nil {
			t.Fatalf("upsert %s: %v", b.Slug, err)
		}
	}

	// "The Horus Heresy" and "Horus Heresy" must unify into ONE Series automatically!
	allSeries, err := d.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	if len(allSeries) != 3 {
		t.Fatalf("expected 3 unified series, got %d: %+v", len(allSeries), allSeries)
	}
	hh, err := d.GetSeriesBySlug("the-horus-heresy")
	if err != nil || hh == nil {
		t.Fatalf("expected the-horus-heresy series, got %v err=%v", hh, err)
	}

	// Co-author Brandon Sanderson should link to BOTH memory-of-light and way-of-kings.
	allAuthors, err := d.ListAuthors()
	if err != nil {
		t.Fatal(err)
	}
	var sanderson *AuthorRow
	for i := range allAuthors {
		if allAuthors[i].Name == "Brandon Sanderson" {
			sanderson = &allAuthors[i]
		}
	}
	if sanderson == nil {
		t.Fatalf("Brandon Sanderson author missing: %+v", allAuthors)
	}
	ba, err := d.ListAllBookAuthors()
	if err != nil {
		t.Fatal(err)
	}
	bsCount := 0
	for _, l := range ba {
		if l.AuthorID == sanderson.ID {
			bsCount++
		}
	}
	if bsCount != 2 {
		t.Fatalf("expected Brandon Sanderson on 2 books, got %d", bsCount)
	}

	// Create a Universe Collection holding a Series AND a standalone Book.
	col, err := d.CreateCollection("Warhammer 40,000", "Grimdark sci-fi", "universe", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddCollectionItems(col.ID, []string{"way-of-kings"}, []string{hh.ID}); err != nil {
		t.Fatal(err)
	}
	items, err := d.ListCollectionItems(col.ID)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 collection items, got %d err=%v", len(items), err)
	}

	// SwapAuthorToNarrator should move David Tennant -> narrator and set Cressida Cowell as author.
	n, err := d.SwapAuthorToNarrator("david-tennant", "Cressida Cowell")
	if err != nil || n != 1 {
		t.Fatalf("SwapAuthorToNarrator: n=%d err=%v", n, err)
	}
	ht, err := d.GetBook("how-to-train")
	if err != nil || ht == nil {
		t.Fatal(err)
	}
	if ht.Author != "Cressida Cowell" || ht.Narrator != "David Tennant" {
		t.Fatalf("unexpected swapped fields: author=%q narrator=%q", ht.Author, ht.Narrator)
	}
	if !HasLockedField(ht.LockedFields, "author") || !HasLockedField(ht.LockedFields, "narrator") {
		t.Fatalf("expected author & narrator locked, got %+v", ht.LockedFields)
	}

	// Clearing series via UpdateBookMetadataInDB must actually clear books.series AND lock it!
	if err := d.UpdateBookMetadataInDB("false-gods", BookMetadataUpdate{ClearSeries: true}); err != nil {
		t.Fatal(err)
	}
	fg, err := d.GetBook("false-gods")
	if err != nil || fg == nil {
		t.Fatal(err)
	}
	if fg.Series != "" || fg.SeriesIndex != 0 || fg.SeriesSlug != "" {
		t.Fatalf("expected cleared series, got series=%q idx=%v slug=%q", fg.Series, fg.SeriesIndex, fg.SeriesSlug)
	}
	if !HasLockedField(fg.LockedFields, "series") {
		t.Fatalf("expected series locked after clear, got %+v", fg.LockedFields)
	}

	// MergeSeries should move books and delete source series.
	wot, err := d.GetSeriesBySlug("the-wheel-of-time")
	if err != nil || wot == nil {
		t.Fatal("missing wheel of time")
	}
	merged, err := d.MergeSeries(hh.Slug, wot.Slug)
	if err != nil || merged == nil {
		t.Fatalf("MergeSeries failed: %v", err)
	}
	mol, err := d.GetBook("memory-of-light")
	if err != nil || mol == nil || mol.SeriesSlug != hh.Slug {
		t.Fatalf("expected memory-of-light moved to %s, got %+v", hh.Slug, mol)
	}
}
