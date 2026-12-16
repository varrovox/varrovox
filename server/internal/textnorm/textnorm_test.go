package textnorm_test

import (
	"testing"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

func TestAuthorAndSeriesNormalization(t *testing.T) {
	if k1, k2 := textnorm.NormalizeSeriesKey("The Horus Heresy"), textnorm.NormalizeSeriesKey("Horus Heresy"); k1 != k2 || k1 != "horus heresy" {
		t.Fatalf("series norm mismatch: %q vs %q", k1, k2)
	}
	if k1, k2 := textnorm.NormalizeAuthorKey("J.K. Rowling"), textnorm.NormalizeAuthorKey("J. K. Rowling"); k1 != k2 || k1 != "jk rowling" {
		t.Fatalf("author initial norm mismatch: %q vs %q", k1, k2)
	}
	if k1, k2 := textnorm.NormalizeAuthorKey("C.S. Lewis"), textnorm.NormalizeAuthorKey("C. S. Lewis"); k1 != k2 || k1 != "cs lewis" {
		t.Fatalf("author C.S. Lewis norm mismatch: %q vs %q", k1, k2)
	}

	p1 := textnorm.ParseAuthorList("Brown, Dan")
	if len(p1) != 1 || p1[0].Name != "Dan Brown" || p1[0].Role != "author" {
		t.Fatalf("expected Dan Brown, got %+v", p1)
	}
	p2 := textnorm.ParseAuthorList("Robert Jordan, Brandon Sanderson")
	if len(p2) != 2 || p2[0].Name != "Robert Jordan" || p2[1].Name != "Brandon Sanderson" {
		t.Fatalf("expected 2 co-authors, got %+v", p2)
	}
	p3 := textnorm.ParseAuthorList("Gabriel García Márquez, Gregory Rabassa - translator")
	if len(p3) != 2 || p3[0].Role != "author" || p3[1].Name != "Gregory Rabassa" || p3[1].Role != "translator" {
		t.Fatalf("expected author + translator, got %+v", p3)
	}
	p4 := textnorm.ParseAuthorList("Cressida Cowell Audiobooks")
	if len(p4) != 1 || p4[0].Name != "Cressida Cowell" {
		t.Fatalf("expected stripped folder suffix, got %+v", p4)
	}
	if sn := textnorm.AuthorSortName("Brandon Sanderson"); sn != "Sanderson, Brandon" {
		t.Fatalf("unexpected sort name: %q", sn)
	}
	if sn := textnorm.AuthorSortName("The Teaching Company"); sn != "Teaching Company" {
		t.Fatalf("unexpected collective sort name: %q", sn)
	}
}

func TestStripSeriesPrefixUnicodeCaseFoldingNoPanic(t *testing.T) {
	// 'Ⱥ' (U+023A, 2 UTF-8 bytes) lowercases in Go to 'ⱥ' (U+2C65, 3 UTF-8 bytes),
	// so len(s) > len(t) when comparing "ȺȺ" (4 bytes) against "ⱥⱥ" (6 bytes).
	if got := textnorm.StripSeriesPrefixFromTitle("ȺȺ", "ⱥⱥ"); got != "ȺȺ" {
		t.Fatalf("expected unchanged title on full match, got %q", got)
	}
	if got := textnorm.StripSeriesPrefixFromTitle("ȺȺ: Dawn", "ⱥⱥ"); got != "Dawn" {
		t.Fatalf("expected stripped title 'Dawn', got %q", got)
	}
	if got := textnorm.StripSeriesPrefixFromTitle("ȺȺ Book 1 - Dawn", "ⱥⱥ"); got != "Dawn" {
		t.Fatalf("expected stripped title 'Dawn', got %q", got)
	}
}
