package db

import (
	"path/filepath"
	"testing"
)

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
