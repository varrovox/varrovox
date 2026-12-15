package db

import (
	"reflect"
	"testing"
)

func TestParseAndFormatGenres(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "empty", raw: "", want: nil},
		{name: "junk placeholder hash", raw: "#genre", want: nil},
		{name: "junk audiobook", raw: "Audiobook", want: nil},
		{name: "junk multiple", raw: "Audiobook, General, #genre, Books, Unknown", want: nil},
		{name: "single", raw: "Science Fiction", want: []string{"Science Fiction"}},
		{name: "multi comma", raw: "Science Fiction, Space Opera, Military Sci-Fi", want: []string{"Science Fiction", "Space Opera", "Military Sci-Fi"}},
		{name: "multi semicolon and dedupe", raw: "Fantasy; Epic Fantasy; fantasy", want: []string{"Fantasy", "Epic Fantasy"}},
		{name: "bisac personal finance", raw: "BUS050000 BUSINESS & ECONOMICS / Personal Finance / General", want: []string{"Personal Finance"}},
		{name: "bisac all caps", raw: "FIC028000 FICTION / SCIENCE FICTION / GENERAL", want: []string{"Science Fiction"}},
		{name: "bisac general only", raw: "FIC000000 FICTION / General", want: []string{"Fiction"}},
		{name: "marc trailing broad", raw: "Adultery -- Fiction", want: []string{"Fiction"}},
		{name: "marc leading broad", raw: "Historical fiction -- England", want: []string{"Historical fiction"}},
		{name: "slash paired kept intact", raw: "Sci-Fi/Fantasy", want: []string{"Sci-Fi/Fantasy"}},
		{name: "short acronym preserved", raw: "YA, Fantasy", want: []string{"YA", "Fantasy"}},
		{name: "mixed bisac and custom", raw: "BUS050000 BUSINESS & ECONOMICS / Personal Finance / General, Investing", want: []string{"Personal Finance", "Investing"}},
		{name: "date only ignored", raw: "2020-2025", want: nil},
		{name: "pure bisac code ignored", raw: "FIC028000", want: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseGenres(tc.raw)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseGenres(%q) = %#v, want %#v", tc.raw, got, tc.want)
			}
		})
	}

	if got := FormatGenres([]string{"  Fantasy , Space Opera ", "fantasy", "#genre", "Sci-Fi"}); got != "Fantasy, Space Opera, Sci-Fi" {
		t.Fatalf("FormatGenres unexpected: %q", got)
	}
	if !IsJunkGenre("") || !IsJunkGenre("Audiobook") || !IsJunkGenre("#genre") {
		t.Fatalf("expected empty/Audiobook/#genre to be junk genres")
	}
	if IsJunkGenre("History") {
		t.Fatalf("expected History not to be junk")
	}
}

func TestMergeBookGenresAndMatching(t *testing.T) {
	got := MergeBookGenres("BUS050000 BUSINESS & ECONOMICS / Personal Finance / General", []string{"Investing", "personal finance"}, nil)
	if got != "Personal Finance, Investing" {
		t.Fatalf("MergeBookGenres add = %q, want %q", got, "Personal Finance, Investing")
	}

	got = MergeBookGenres("Science Fiction, Space Opera, Classic", nil, []string{"space opera"})
	if got != "Science Fiction, Classic" {
		t.Fatalf("MergeBookGenres remove = %q, want %q", got, "Science Fiction, Classic")
	}

	if !BookMatchesGenre("Science Fiction, Space Opera", "space opera") {
		t.Fatalf("expected case-insensitive multi-genre match")
	}
	if BookMatchesGenre("Science Fiction, Space Opera", "Fantasy") {
		t.Fatalf("unexpected match for Fantasy")
	}
	if !BookMatchesGenre("Audiobook", UncategorizedGenreSentinel) {
		t.Fatalf("expected placeholder Audiobook to match uncategorized sentinel")
	}
	if BookMatchesGenre("History", UncategorizedGenreSentinel) {
		t.Fatalf("expected History not to match uncategorized sentinel")
	}
}

func TestCollectLibraryGenres(t *testing.T) {
	books := []BookRow{
		{Slug: "a", Genre: "sci-fi, Space Opera"},
		{Slug: "b", Genre: "Sci-Fi, Fantasy"},
		{Slug: "c", Genre: "Sci-Fi"},
		{Slug: "d", Genre: "Fantasy"},
		{Slug: "e", Genre: "Audiobook"},
		{Slug: "f", Genre: "#genre"},
		{Slug: "g", Genre: "BUS050000 BUSINESS & ECONOMICS / Personal Finance / General"},
	}
	got := CollectLibraryGenres(books)
	// Sci-Fi (3, canonical mixed case wins), Fantasy (2), Personal Finance (1), Space Opera (1)
	want := []string{"Sci-Fi", "Fantasy", "Personal Finance", "Space Opera"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectLibraryGenres = %#v, want %#v", got, want)
	}
}
