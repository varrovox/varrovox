package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractSampleTextSkipsFrontMatterAndCleansMarkup(t *testing.T) {
	dir := t.TempDir()
	scriptDir := filepath.Join(dir, "script")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dedication := "<!-- source: ded.xhtml -->\n\n# [p001-s0001] Dedication.\n\n[p001-s0002] To my family and friends who helped make this book possible over many wonderful years.\n"
	ch1 := "<!-- source: ch1.xhtml -->\n\n# [p002-s0001] Chapter One.\n\n> [p002-s0002] *An epigraph quote.*\n\n[p002-s0003] When you [read](/ɹˈiːd/) a *green* with calm focus, the hole seems twice as wide.\n[p002-s0004] Every great putter learns to trust the line before the stroke begins.\n[p002-s0005] This third sentence is intentionally quite long so that trimming stops cleanly right after the second sentence without clipping a word in the middle of a phrase or leaving an awkward fragment behind.\n"

	if err := os.WriteFile(filepath.Join(scriptDir, "01-dedication.md"), []byte(dedication), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "02-chapter-one.md"), []byte(ch1), 0o644); err != nil {
		t.Fatal(err)
	}

	chapters := []ChapterConfig{
		{Title: "Dedication", File: "01-dedication.md"},
		{Title: "Chapter One", File: "02-chapter-one.md"},
	}

	got, source := extractSampleText(dir, chapters)
	if source != "Chapter One" {
		t.Fatalf("expected sample from Chapter One (skipping Dedication), got source=%q text=%q", source, got)
	}
	if strings.Contains(got, "[p002") || strings.Contains(got, "/ɹˈiːd/") || strings.Contains(got, "*") {
		t.Fatalf("expected clean prose without IDs, phonemes, or asterisks, got %q", got)
	}
	want := "When you read a green with calm focus, the hole seems twice as wide. Every great putter learns to trust the line before the stroke begins."
	if got != want {
		t.Fatalf("unexpected sample excerpt:\n got: %q\nwant: %q", got, want)
	}
}

func TestExtractSampleTextFallbackToFrontMatterAndShortParagraph(t *testing.T) {
	dir := t.TempDir()
	scriptDir := filepath.Join(dir, "script")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dedication := "# Dedication.\n\nTo everyone who reads on quiet evenings.\n"
	if err := os.WriteFile(filepath.Join(scriptDir, "01-dedication.md"), []byte(dedication), 0o644); err != nil {
		t.Fatal(err)
	}

	got, source := extractSampleText(dir, []ChapterConfig{{Title: "Dedication", File: "01-dedication.md"}})
	if source != "Dedication" || got != "To everyone who reads on quiet evenings." {
		t.Fatalf("expected fallback to short front-matter paragraph, got source=%q text=%q", source, got)
	}
}
