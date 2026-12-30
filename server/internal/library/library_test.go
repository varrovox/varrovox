package library

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
)

func setupLib(t *testing.T) (*Service, string) {
	t.Helper()
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "lib.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	booksDir := filepath.Join(tmp, "books")
	bdir := filepath.Join(booksDir, "demo")
	_ = os.MkdirAll(filepath.Join(bdir, "source"), 0o755)
	_ = os.MkdirAll(filepath.Join(bdir, "script"), 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(`title = "Demo Book"
subtitle = "Keep Me"
author = "Author"
year = 2021
genre = "History"
cover = "../secret.txt"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Ch 1"
file = "01.md"
`), 0o644)
	_ = os.WriteFile(filepath.Join(booksDir, "secret.txt"), []byte("top-secret"), 0o644)

	src := "# [p001-s0001] Heading.\n\n[p001-s0002,p001-s0003] First compound.\n[p001-s0004] Middle sentence.\n[p001-s0005] Last sentence.\n"
	_ = os.WriteFile(filepath.Join(bdir, "source", "01.md"), []byte(src), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "01.md"), []byte(src), 0o644)

	svc := &Service{BooksDir: booksDir, LexiconsDir: filepath.Join(tmp, "lexicons"), DB: database}
	if err := svc.SyncAll(); err != nil {
		t.Fatal(err)
	}
	return svc, bdir
}

func TestPartialConfigPatchAndCoverTraversalGuard(t *testing.T) {
	svc, _ := setupLib(t)

	// Cover path pointing outside book dir must be rejected during SyncBook
	row, err := svc.DB.GetBook("demo")
	if err != nil || row == nil {
		t.Fatalf("get book: %v", err)
	}
	if row.CoverPath != "" {
		t.Fatalf("expected traversal cover path ignored, got %q", row.CoverPath)
	}

	// Partial PATCH updating only tags must preserve Subtitle, Year, and Genre
	tags := []string{"kids", "family"}
	detail, err := svc.UpdateBookConfig("demo", BookConfigPatch{Tags: &tags})
	if err != nil {
		t.Fatalf("partial patch: %v", err)
	}
	if detail.Config.Subtitle != "Keep Me" || detail.Config.Year != 2021 || detail.Config.Genre != "History" {
		t.Fatalf("partial patch clobbered metadata: %+v", detail.Config)
	}
	if len(detail.Config.Tags) != 2 {
		t.Fatalf("expected 2 tags, got %v", detail.Config.Tags)
	}

	// Invalid lexicon / chapter filenames rejected
	badLex := []string{"../evil"}
	if _, err := svc.UpdateBookConfig("demo", BookConfigPatch{Lexicons: &badLex}); err == nil {
		t.Fatalf("expected traversal lexicon rejected")
	}
}

func TestLexiconTOMLEscapingDedupAndCaseSensitivity(t *testing.T) {
	svc, _ := setupLib(t)
	if err := svc.UpsertBookLexiconEntry("demo", LexiconEntry{Word: "Polish", Case: true, Say: "Poe-lish", Note: "ctrl\x01char"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpsertBookLexiconEntry("demo", LexiconEntry{Word: "polish", Case: true, Say: "pah-lish"}); err != nil {
		t.Fatal(err)
	}
	doc, err := svc.ReadBookLexicon("demo")
	if err != nil {
		t.Fatalf("read back TOML with control char failed: %v", err)
	}
	if len(doc.Entries) != 2 {
		t.Fatalf("expected both case-sensitive entries preserved, got %+v", doc.Entries)
	}
}

func TestScriptPatchCompoundIDsNewlinesAndInPlaceRestore(t *testing.T) {
	svc, _ := setupLib(t)

	// Patch compound ID [p001-s0002,p001-s0003] and ensure embedded newlines are stripped
	view, err := svc.PatchChapterScript("demo", "01.md", SentencePatch{
		SegID: "p001-s0002",
		Text:  "Updated line\n[p999-s9999] injected",
	})
	if err != nil {
		t.Fatalf("patch compound: %v", err)
	}
	if strings.Contains(view.RawScript, "\n[p999-s9999]") {
		t.Fatalf("newline injection not sanitized: %q", view.RawScript)
	}
	if !strings.Contains(view.RawScript, "[p001-s0002,p001-s0003] Updated line [p999-s9999] injected") {
		t.Fatalf("compound anchor not preserved: %q", view.RawScript)
	}

	// Skip middle sentence then restore it: must return BEFORE Last sentence (not at EOF!)
	if _, err := svc.PatchChapterScript("demo", "01.md", SentencePatch{SegID: "p001-s0004", Skip: true}); err != nil {
		t.Fatal(err)
	}
	restored, err := svc.PatchChapterScript("demo", "01.md", SentencePatch{SegID: "p001-s0004", Restore: true})
	if err != nil {
		t.Fatal(err)
	}
	iMid := strings.Index(restored.RawScript, "[p001-s0004]")
	iLast := strings.Index(restored.RawScript, "[p001-s0005]")
	if iMid < 0 || iLast < 0 || iMid > iLast {
		t.Fatalf("restored line placed after last sentence: %q", restored.RawScript)
	}
}

func TestWavDurationOddChunkAndSegmentedEPUBCacheInvalidation(t *testing.T) {
	svc, bdir := setupLib(t)

	// Build a WAV with a 17-byte (odd) fmt chunk + 1-byte pad + 48000-byte data chunk (1s at 48000 B/s)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+18+8+48000))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(17))
	var fmtChunk [17]byte
	binary.LittleEndian.PutUint32(fmtChunk[8:12], 48000)
	buf.Write(fmtChunk[:])
	buf.WriteByte(0) // RIFF odd-size pad byte
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(48000))
	buf.Write(make([]byte, 48000))

	wavPath := filepath.Join(bdir, "out", "wav", "01.wav")
	_ = os.MkdirAll(filepath.Dir(wavPath), 0o755)
	_ = os.WriteFile(wavPath, buf.Bytes(), 0o644)
	detail, err := svc.GetBookDetail("demo")
	if err != nil {
		t.Fatalf("GetBookDetail: %v", err)
	}
	if len(detail.Chapters) != 1 || detail.Chapters[0].DurationMS != 1000 {
		t.Fatalf("expected chapter 1 duration 1000ms with odd fmt chunk padding, got %+v", detail.Chapters)
	}

	// EnsureSegmentedEPUB must rebuild when xhtml/* file mtime advances
	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = cw.Write([]byte("<html/>"))
	_ = zw.Close()
	_ = os.WriteFile(filepath.Join(bdir, "original.epub"), epubBuf.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "segments.json"), []byte(`{"version":1}`), 0o644)
	xhtmlFile := filepath.Join(bdir, "xhtml", "OEBPS", "ch1.xhtml")
	_ = os.MkdirAll(filepath.Dir(xhtmlFile), 0o755)
	_ = os.WriteFile(xhtmlFile, []byte("<p>v1</p>"), 0o644)

	out1, err := svc.EnsureSegmentedEPUB("demo")
	if err != nil {
		t.Fatal(err)
	}
	// Update xhtml file with future mtime -> EnsureSegmentedEPUB must rebuild
	_ = os.WriteFile(xhtmlFile, []byte("<p>v2-updated</p>"), 0o644)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(xhtmlFile, future, future)

	out2, err := svc.EnsureSegmentedEPUB("demo")
	if err != nil || out1 != out2 {
		t.Fatalf("rebuild segmented epub: %v", err)
	}
	zr, err := zip.OpenReader(out2)
	if err != nil {
		t.Fatalf("open segmented epub: %v", err)
	}
	defer zr.Close()
	found := false
	for _, f := range zr.File {
		if f.Name == "OEBPS/ch1.xhtml" {
			found = true
			rc, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(rc)
			rc.Close()
			if b.String() != "<p>v2-updated</p>" {
				t.Fatalf("stale segmented.epub served after xhtml edit: %q", b.String())
			}
		}
	}
	if !found {
		t.Fatal("expected OEBPS/ch1.xhtml in rebuilt segmented.epub")
	}
}

func TestSharedSpineChapterSegmentRangesAndFirstSegID(t *testing.T) {
	svc, bdir := setupLib(t)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(`title = "Demo Book"
author = "Author"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Part One: Chapter 1"
file = "01-part-one-ch-1.md"

[[chapters]]
title = "Part One: Chapter 2"
file = "02-part-one-ch-2.md"
`), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "01-part-one-ch-1.md"), []byte(
		"# [p002-s0001] Part One.\n# [p002-s0002] Chapter 1.\n\n[p002-s0003] First.\n[p002-s0042] Last of ch1.\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "02-part-one-ch-2.md"), []byte(
		"# [p002-s0043] Chapter 2.\n\n[p002-s0044,p002-s0045] Merged.\n[p002-s0090] Last of ch2.\n",
	), 0o644)

	detail, err := svc.GetBookDetail("demo")
	if err != nil {
		t.Fatalf("get book detail: %v", err)
	}
	if len(detail.Chapters) != 2 {
		t.Fatalf("expected 2 chapters, got %d", len(detail.Chapters))
	}
	c1, c2 := detail.Chapters[0], detail.Chapters[1]
	if c1.FirstSegID != "p002-s0001" || len(c1.SegRanges) != 1 || c1.SegRanges[0] != (SpineSegRange{Spine: 2, FirstSeq: 1, LastSeq: 42}) {
		t.Fatalf("unexpected c1 metadata: %+v", c1)
	}
	if c2.FirstSegID != "p002-s0043" || len(c2.SegRanges) != 1 || c2.SegRanges[0] != (SpineSegRange{Spine: 2, FirstSeq: 43, LastSeq: 90}) {
		t.Fatalf("unexpected c2 metadata: %+v", c2)
	}
}

func TestReadBookTomlSanitizesForbiddenControlChars(t *testing.T) {
	tmp := t.TempDir()
	tomlPath := filepath.Join(tmp, "book.toml")
	raw := "title = \"The Odyssey\"\nauthor = \"Homer\"\ndescription = \"Across the wine-dark\x7f-- sea\x00and\x1fharbor\"\n"
	if err := os.WriteFile(tomlPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadBookToml(tomlPath)
	if err != nil {
		t.Fatalf("ReadBookToml failed on control chars: %v", err)
	}
	if cfg.Title != "The Odyssey" || cfg.Description != "Across the wine-dark-- seaandharbor" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
}

func TestClearExternalAlignmentOnDiskRemovesMaterializedExternalAudio(t *testing.T) {
	svc, bdir := setupLib(t)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(`title = "Demo External MP3"
author = "Author"
narrator = "Narrator"
audio_source = "imported"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Chapter 1"
file = "01-ch1.md"
`), 0o644)
	audioDir := filepath.Join(bdir, "out", "audio")
	_ = os.MkdirAll(audioDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioDir, "01-ch1.m4a"), []byte("M4A-DATA"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "out", "alignment.json"), []byte(`{"version":1,"source":"external","chapters":[]}`), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "out", "align_transcript_cache.json"), []byte(`{}`), 0o644)

	if err := svc.ClearExternalAlignmentOnDisk("demo"); err != nil {
		t.Fatalf("ClearExternalAlignmentOnDisk: %v", err)
	}

	if fsutil.FileExists(filepath.Join(bdir, "out", "alignment.json")) {
		t.Fatalf("expected alignment.json to be removed")
	}
	if fsutil.FileExists(filepath.Join(audioDir, "01-ch1.m4a")) {
		t.Fatalf("expected materialized external out/audio to be removed on unlink")
	}
	if fsutil.FileExists(filepath.Join(bdir, "out", "align_transcript_cache.json")) {
		t.Fatalf("expected align_transcript_cache.json to be removed")
	}
	cfg, err := ReadBookToml(filepath.Join(bdir, "book.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AudioSource != "tts" || cfg.Narrator != "" {
		t.Fatalf("expected audio_source=tts and empty narrator, got %q / %q", cfg.AudioSource, cfg.Narrator)
	}

	// Ensure TTS alignment & audio are NOT touched by ClearExternalAlignmentOnDisk
	_ = os.MkdirAll(audioDir, 0o755)
	_ = os.WriteFile(filepath.Join(audioDir, "01-ch1.m4a"), []byte("TTS-M4A"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "out", "alignment.json"), []byte(`{"version":1,"source":"tts","chapters":[]}`), 0o644)

	if err := svc.ClearExternalAlignmentOnDisk("demo"); err != nil {
		t.Fatalf("ClearExternalAlignmentOnDisk (tts): %v", err)
	}

	if !fsutil.FileExists(filepath.Join(audioDir, "01-ch1.m4a")) || !fsutil.FileExists(filepath.Join(bdir, "out", "alignment.json")) {
		t.Fatalf("expected TTS audio and alignment to remain intact")
	}
}

func TestSeedBundledLexicons(t *testing.T) {
	tmp := t.TempDir()
	bundled := filepath.Join(tmp, "bundled")
	target := filepath.Join(tmp, "data", "lexicons")
	if err := os.MkdirAll(bundled, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundled, "english.toml"), []byte("lang = \"b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundled, "greek.toml"), []byte("lang = \"b\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundled, "README.txt"), []byte("ignore me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{LexiconsDir: target}

	// First boot seeds all bundled *.toml files and ignores non-TOML files.
	n, err := svc.SeedBundledLexicons(bundled)
	if err != nil {
		t.Fatalf("first seed failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 seeded lexicons, got %d", n)
	}
	if !fsutil.FileExists(filepath.Join(target, "english.toml")) || !fsutil.FileExists(filepath.Join(target, "greek.toml")) {
		t.Fatalf("expected english.toml and greek.toml in %s", target)
	}
	if fsutil.FileExists(filepath.Join(target, "README.txt")) {
		t.Fatalf("expected non-toml file to be skipped")
	}

	// Customize one lexicon and remove another; subsequent boot must not overwrite or re-add.
	if err := os.WriteFile(filepath.Join(target, "english.toml"), []byte("lang = \"a\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(target, "greek.toml")); err != nil {
		t.Fatal(err)
	}
	n, err = svc.SeedBundledLexicons(bundled)
	if err != nil {
		t.Fatalf("second seed failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0 seeded when target already populated, got %d", n)
	}
	got, _ := os.ReadFile(filepath.Join(target, "english.toml"))
	if string(got) != "lang = \"a\"\n" {
		t.Fatalf("expected user-edited lexicon to be preserved, got %q", string(got))
	}
	if fsutil.FileExists(filepath.Join(target, "greek.toml")) {
		t.Fatalf("expected deleted lexicon not to be restored while other lexicons exist")
	}

	// Same source and destination is a no-op.
	sameSvc := &Service{LexiconsDir: bundled}
	n, err = sameSvc.SeedBundledLexicons(bundled)
	if err != nil || n != 0 {
		t.Fatalf("expected same-dir no-op, got n=%d err=%v", n, err)
	}
}

func TestSyncBookRefreshesEPUBHashesWhenOriginalChanges(t *testing.T) {
	svc, bdir := setupLib(t)
	origPath := filepath.Join(bdir, "original.epub")

	v1 := bytes.Repeat([]byte("PK\x03\x04edition-one-content-"), 200)
	if err := os.WriteFile(origPath, v1, 0o644); err != nil {
		t.Fatal(err)
	}
	row1, err := svc.SyncBook("demo")
	if err != nil {
		t.Fatalf("initial SyncBook: %v", err)
	}
	wantPartial1, _ := KOReaderPartialMD5(origPath)
	wantMD51, _ := FileMD5(origPath)
	if row1.EpubPartialMD5 != wantPartial1 || row1.EpubMD5 != wantMD51 || row1.EpubSHA256 == "" {
		t.Fatalf("unexpected initial hashes: partial=%q md5=%q sha=%q", row1.EpubPartialMD5, row1.EpubMD5, row1.EpubSHA256)
	}

	// Replace original.epub (e.g. uploading a new edition over an existing slug) and resync.
	v2 := bytes.Repeat([]byte("PK\x03\x04edition-two-different-"), 250)
	if err := os.WriteFile(origPath, v2, 0o644); err != nil {
		t.Fatal(err)
	}
	row2, err := svc.SyncBook("demo")
	if err != nil {
		t.Fatalf("SyncBook after replace: %v", err)
	}
	wantPartial2, _ := KOReaderPartialMD5(origPath)
	wantMD52, _ := FileMD5(origPath)
	wantSHA2, _ := fsutil.SHA256File(origPath)
	if wantPartial2 == wantPartial1 {
		t.Fatal("test fixture partial hashes unexpectedly collided")
	}
	if row2.EpubPartialMD5 != wantPartial2 || row2.EpubMD5 != wantMD52 || row2.EpubSHA256 != wantSHA2 {
		t.Fatalf("SyncBook kept stale hashes after original.epub changed: got partial=%q md5=%q sha=%q, want partial=%q md5=%q sha=%q",
			row2.EpubPartialMD5, row2.EpubMD5, row2.EpubSHA256, wantPartial2, wantMD52, wantSHA2)
	}
	found, err := svc.DB.GetBookByHash(wantPartial2)
	if err != nil || found == nil || found.Slug != "demo" {
		t.Fatalf("GetBookByHash(%q) = %+v, err=%v", wantPartial2, found, err)
	}
}
