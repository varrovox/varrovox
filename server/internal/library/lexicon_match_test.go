package library

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectBackmatterChapters(t *testing.T) {
	chapters := []ChapterConfig{
		{Title: "Title Page", File: "01-title.md"},
		{Title: "Introduction", File: "02-intro.md"},
		{Title: "Translator’s Note", File: "03-trans.md"},
		{Title: "Select Bibliography", File: "04-bib.md"},
		{Title: "Book One", File: "05-book1.md"},
		{Title: "Book Two", File: "06-book2.md"},
		{Title: "Explanatory Notes", File: "07-notes.md"},
		{Title: "Books Five and Six", File: "08-notes-part2.md"},
		{Title: "Textual Notes", File: "09-textual.md"},
		{Title: "* For enareis and other", File: "10-star.md"},
	}

	excluded := DetectBackmatterChapters(chapters)
	for _, keep := range []string{"02-intro.md", "03-trans.md", "05-book1.md", "06-book2.md"} {
		if excluded[keep] {
			t.Fatalf("expected narrative chapter %q to be kept", keep)
		}
	}
	for _, drop := range []string{"01-title.md", "04-bib.md", "07-notes.md", "08-notes-part2.md", "09-textual.md", "10-star.md"} {
		if !excluded[drop] {
			t.Fatalf("expected apparatus chapter %q to be excluded", drop)
		}
	}
}

func TestRecommendSharedLexicons(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	if err := os.MkdirAll(filepath.Join(booksDir, "histories", "script"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lexDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Shared lexicons: greek (should match), golf (case-sensitive Wie should not match lowercase "wie"), english (already enabled)
	if err := os.WriteFile(filepath.Join(lexDir, "greek.toml"), []byte(`lang = "b"
Darius = { ph = "dəɹˈIəs" }
Xerxes = { ph = "zˈɜːksiːz" }
Cleomenes = { ph = "kliːˈɒmɪniːz" }
Leonidas = { ph = "liːˈɒnɪdəs" }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lexDir, "golf.toml"), []byte(`lang = "b"
[Wie]
ph = "wˈiː"
case = true
[Nicklaus]
ph = "nˈɪkləs"
[Azinger]
ph = "ˈAzɪŋə"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lexDir, "english.toml"), []byte(`lang = "b"
["Jr."]
say = "Junior"
["per se"]
ph = "pˌɜː sˈA"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Book enables english already, has narrative chapter with Greek names + backmatter chapter with Golf names
	if err := os.WriteFile(filepath.Join(booksDir, "histories", "book.toml"), []byte(`title = "The Histories"
author = "Herodotus"
lang = "b"
voice = "bm_lewis"
lexicons = ["english"]

[[chapters]]
title = "Book One"
file = "01-book-one.md"

[[chapters]]
title = "Select Bibliography"
file = "02-bib.md"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(booksDir, "histories", "script", "01-book-one.md"), []byte(
		"[p001-s0001] Darius and Xerxes’ army met Cleomenes near Sparta, per se.\n"+
			"[p001-s0002] Darius’s messenger spoke with Cleomenes again, wie.\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(booksDir, "histories", "script", "02-bib.md"), []byte(
		"[p002-s0001] Nicklaus, Azinger, and Wie appeared only in the bibliography.\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{BooksDir: booksDir, LexiconsDir: lexDir}
	recs, err := svc.RecommendSharedLexicons("histories")
	if err != nil {
		t.Fatalf("RecommendSharedLexicons: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected exactly 1 recommendation (greek), got %+v", recs)
	}
	if recs[0].Name != "greek" {
		t.Fatalf("expected greek, got %q", recs[0].Name)
	}
	if recs[0].MatchCount != 3 {
		t.Fatalf("expected 3 matched words (Darius, Xerxes, Cleomenes), got %d (%v)", recs[0].MatchCount, recs[0].SampleWords)
	}
	if recs[0].TotalOccurrences != 5 {
		t.Fatalf("expected 5 total occurrences, got %d", recs[0].TotalOccurrences)
	}
}
