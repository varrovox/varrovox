package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBookDetailSampleTextSkipsFrontMatterAndCleansMarkup(t *testing.T) {
	svc, bdir := setupLib(t)
	scriptDir := filepath.Join(bdir, "script")

	dedication := "<!-- source: ded.xhtml -->\n\n# [p001-s0001] Dedication.\n\n[p001-s0002] To my family and friends who helped make this book possible over many wonderful years.\n"
	ch1 := "<!-- source: ch1.xhtml -->\n\n# [p002-s0001] Chapter One.\n\n> [p002-s0002] *An epigraph quote.*\n\n[p002-s0003] When you [read](/ɹˈiːd/) a *green* with calm focus, the hole seems twice as wide.\n[p002-s0004] Every great putter learns to trust the line before the stroke begins.\n[p002-s0005] This third sentence is intentionally quite long so that trimming stops cleanly right after the second sentence without clipping a word in the middle of a phrase or leaving an awkward fragment behind.\n"

	if err := os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(`title = "Demo Book"
author = "Author"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Dedication"
file = "01-dedication.md"

[[chapters]]
title = "Chapter One"
file = "02-chapter-one.md"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "01-dedication.md"), []byte(dedication), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "02-chapter-one.md"), []byte(ch1), 0o644); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetBookDetail("demo")
	if err != nil {
		t.Fatalf("GetBookDetail: %v", err)
	}
	if detail.SampleSource != "Chapter One" {
		t.Fatalf("expected sample from Chapter One (skipping Dedication), got source=%q text=%q", detail.SampleSource, detail.SampleText)
	}
	if strings.Contains(detail.SampleText, "[p002") || strings.Contains(detail.SampleText, "/ɹˈiːd/") || strings.Contains(detail.SampleText, "*") {
		t.Fatalf("expected clean prose without IDs, phonemes, or asterisks, got %q", detail.SampleText)
	}
	want := "When you read a green with calm focus, the hole seems twice as wide. Every great putter learns to trust the line before the stroke begins."
	if detail.SampleText != want {
		t.Fatalf("unexpected sample excerpt:\n got: %q\nwant: %q", detail.SampleText, want)
	}
}

func TestBookDetailSampleTextFallbackToFrontMatterAndShortParagraph(t *testing.T) {
	svc, bdir := setupLib(t)
	scriptDir := filepath.Join(bdir, "script")

	if err := os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(`title = "Demo Book"
author = "Author"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Dedication"
file = "01-dedication.md"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	dedication := "# Dedication.\n\nTo everyone who reads on quiet evenings.\n"
	if err := os.WriteFile(filepath.Join(scriptDir, "01-dedication.md"), []byte(dedication), 0o644); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetBookDetail("demo")
	if err != nil {
		t.Fatalf("GetBookDetail: %v", err)
	}
	if detail.SampleSource != "Dedication" || detail.SampleText != "To everyone who reads on quiet evenings." {
		t.Fatalf("expected fallback to short front-matter paragraph, got source=%q text=%q", detail.SampleSource, detail.SampleText)
	}
}
