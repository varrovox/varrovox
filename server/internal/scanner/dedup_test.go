package scanner_test

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

func writeRawEPUBWithOPF(t *testing.T, dstPath string, opfBytes []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, body []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	add("META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	add("OEBPS/content.opf", opfBytes)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseEPUBMetadataLenientXML(t *testing.T) {
	tmp := t.TempDir()

	// 1. ISO-8859-1 with Latin-1 diacritic (0xEB = ë) and CP1252 smart apostrophe (0x92 = ’)
	isoOPF := append([]byte(`<?xml version="1.0" encoding="iso-8859-1"?><package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Wuthering`),
		0x92, 's', ' ')
	isoOPF = append(isoOPF, []byte(`Heights</dc:title><dc:creator>Emily Bront`)...)
	isoOPF = append(isoOPF, 0xEB)
	isoOPF = append(isoOPF, []byte(`</dc:creator><dc:language>en</dc:language></metadata><manifest/></package>`)...)
	isoPath := filepath.Join(tmp, "iso.epub")
	writeRawEPUBWithOPF(t, isoPath, isoOPF)

	metaISO, err := scanner.ParseEPUBMetadata(isoPath)
	if err != nil {
		t.Fatalf("ParseEPUBMetadata ISO-8859-1 failed: %v", err)
	}
	if metaISO.Title != "Wuthering’s Heights" {
		t.Fatalf("ISO title = %q, want %q", metaISO.Title, "Wuthering’s Heights")
	}
	if metaISO.Author != "Emily Brontë" {
		t.Fatalf("ISO author = %q, want %q", metaISO.Author, "Emily Brontë")
	}

	// 2. XML 1.1 declaration (as seen in Simon & Schuster EPUB2 files) + raw BISAC/LoC dc:subject tags
	v11OPF := []byte(`<?xml version="1.1"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>How to Win Friends &amp; Influence People &mdash; Classic</dc:title>
    <dc:creator>Dale Carnegie</dc:creator>
    <dc:date>1936</dc:date>
    <dc:subject>BUS050030</dc:subject>
    <dc:subject>1905-1982</dc:subject>
    <dc:subject>amazon.com</dc:subject>
    <dc:subject>Self-Help -- Communication</dc:subject>
  </metadata>
  <manifest/>
</package>`)
	v11Path := filepath.Join(tmp, "v11.epub")
	writeRawEPUBWithOPF(t, v11Path, v11OPF)

	metaV11, err := scanner.ParseEPUBMetadata(v11Path)
	if err != nil {
		t.Fatalf("ParseEPUBMetadata XML 1.1 failed: %v", err)
	}
	if metaV11.Title != "How to Win Friends & Influence People — Classic" || metaV11.Author != "Dale Carnegie" || metaV11.Year != 1936 {
		t.Fatalf("XML 1.1 meta unexpected: %+v", metaV11)
	}
	if metaV11.Genre != "Self-Help" {
		t.Fatalf("expected clean Genre='Self-Help', got genre=%q", metaV11.Genre)
	}

	// 3. UTF-16LE with BOM
	u16Src := `<?xml version="1.0" encoding="utf-16"?><package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>The Time Machine</dc:title><dc:creator>H. G. Wells</dc:creator></metadata><manifest/></package>`
	u16Codes := utf16.Encode([]rune(u16Src))
	u16Bytes := make([]byte, 2+len(u16Codes)*2)
	u16Bytes[0], u16Bytes[1] = 0xFF, 0xFE
	for i, c := range u16Codes {
		u16Bytes[2+2*i] = byte(c)
		u16Bytes[2+2*i+1] = byte(c >> 8)
	}
	u16Path := filepath.Join(tmp, "u16.epub")
	writeRawEPUBWithOPF(t, u16Path, u16Bytes)

	metaU16, err := scanner.ParseEPUBMetadata(u16Path)
	if err != nil {
		t.Fatalf("ParseEPUBMetadata UTF-16 failed: %v", err)
	}
	if metaU16.Title != "The Time Machine" || metaU16.Author != "H. G. Wells" {
		t.Fatalf("UTF-16 meta unexpected: %+v", metaU16)
	}
}

func TestDedupeExternalAgainstManaged(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	ebooksRoot := filepath.Join(tmp, "media", "books")
	audioRoot := filepath.Join(tmp, "media", "audiobooks")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(ebooksRoot, 0o755)
	_ = os.MkdirAll(audioRoot, 0o755)

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Create identical EPUB bytes for American Gods (managed + external).
	extAGPath := filepath.Join(ebooksRoot, "Neil Gaiman", "American Gods.epub")
	makeTestEPUB(t, extAGPath, "American Gods", "Neil Gaiman", "")
	agBytes, err := os.ReadFile(extAGPath)
	if err != nil {
		t.Fatal(err)
	}
	managedAGDir := filepath.Join(booksDir, "american-gods-managed")
	_ = os.MkdirAll(managedAGDir, 0o755)
	if err := os.WriteFile(filepath.Join(managedAGDir, "original.epub"), agBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	agSHA, _ := fsutil.SHA256File(extAGPath)

	// Seed managed American Gods (EPUB + already-aligned Full Cast imported audiobook, 69.15M ms).
	if err := database.UpsertBook(db.BookRow{
		Slug: "american-gods-managed", Title: "American Gods", Author: "Neil Gaiman",
		Origin: "managed", HasEPUB: true, EpubExtracted: true, EpubSHA256: agSHA,
		AudioSource: "imported", HasAlignment: true, TotalDurationMS: 69150636,
	}); err != nil {
		t.Fatal(err)
	}
	// Seed managed TTS book (Putting Out of Your Mind) — external human audiobook must NOT be hidden!
	if err := database.UpsertBook(db.BookRow{
		Slug: "putting-managed-tts", Title: "Putting Out of Your Mind", Author: "Bob Rotella",
		Origin: "managed", HasEPUB: true, EpubExtracted: true,
		AudioSource: "tts", HasAlignment: true, TotalDurationMS: 15861800,
	}); err != nil {
		t.Fatal(err)
	}
	// Seed managed imported+aligned book (The Histories, 94.47M ms) — abridged external audio (50% length) must NOT be hidden!
	if err := database.UpsertBook(db.BookRow{
		Slug: "histories-managed", Title: "The Histories", Author: "Herodotus",
		Origin: "managed", HasEPUB: true, EpubExtracted: true,
		AudioSource: "imported", HasAlignment: true, TotalDurationMS: 94471898,
	}); err != nil {
		t.Fatal(err)
	}

	// External audio files:
	// 1. American Gods Full Cast (70.8M ms, 2.3% diff) -> should be auto-hidden!
	agAudio := filepath.Join(audioRoot, "Neil Gaiman", "American Gods Full Cast", "American Gods.mp3")
	_ = os.MkdirAll(filepath.Dir(agAudio), 0o755)
	_ = os.WriteFile(agAudio, []byte("AG-MP3"), 0o644)

	// 2. Putting Out of Your Mind human audiobook (15.87M ms) -> managed is TTS, so must STAY VISIBLE!
	putAudio := filepath.Join(audioRoot, "Bob Rotella", "Putting Out of Your Mind", "Putting.m4b")
	_ = os.MkdirAll(filepath.Dir(putAudio), 0o755)
	_ = os.WriteFile(putAudio, []byte("PUT-M4B"), 0o644)

	// 3. The Histories abridged (40M ms, >50% diff) -> must STAY VISIBLE!
	histAudio := filepath.Join(audioRoot, "Herodotus", "The Histories Abridged", "Histories.m4b")
	_ = os.MkdirAll(filepath.Dir(histAudio), 0o755)
	_ = os.WriteFile(histAudio, []byte("HIST-M4B"), 0o644)

	// 5. External duplicate with existing user progress MUST NOT be auto-hidden!
	if err := database.UpsertBook(db.BookRow{
		Slug: "ag-with-progress", Title: "American Gods", Author: "Neil Gaiman",
		Origin: "external", HasEPUB: true, EpubSHA256: agSHA,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertProgress(db.ProgressRow{
		UserID: "reader@example.com", BookSlug: "ag-with-progress", ChapterFile: "ch1.xhtml", PositionMS: 12000,
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Separate manually hidden book (must never be auto-restored by dedup pass).
	if err := database.UpsertBook(db.BookRow{
		Slug: "manual-hidden-ext", Title: "Some Manual Hidden Book", Author: "Someone",
		Origin: "external", HasEPUB: true, Hidden: true,
	}); err != nil {
		t.Fatal(err)
	}

	sc := scanner.NewService(database, booksDir, filepath.Join(tmp, "cache"), nil, 0)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		switch filepath.Base(p) {
		case "American Gods.mp3":
			return &scanner.ProbedTrack{
				Path: p, Ext: ".mp3", DurationMS: 70802538, Codec: "mp3",
				Tags: map[string]string{
					"album":  "American Gods: The Tenth Anniversary Edition (A Full Cast Production)",
					"artist": "Neil Gaiman",
				},
			}, nil
		case "Putting.m4b":
			return &scanner.ProbedTrack{
				Path: p, Ext: ".m4b", DurationMS: 15873792, Codec: "aac",
				Tags: map[string]string{"album": "Putting Out of Your Mind", "artist": "Bob Rotella"},
			}, nil
		default:
			return &scanner.ProbedTrack{
				Path: p, Ext: ".m4b", DurationMS: 40000000, Codec: "aac",
				Tags: map[string]string{"album": "The Histories", "artist": "Herodotus"},
			}, nil
		}
	}
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}

	sc.ScanAll(context.Background())

	// 1. Both external American Gods EPUB and external Full Cast audio MUST be auto-hidden, with ZERO match suggestions!
	extAGEPUB, _ := database.GetBook("american-gods")
	if extAGEPUB == nil || !extAGEPUB.Hidden || extAGEPUB.DedupState != "auto_hidden" {
		t.Fatalf("expected external American Gods EPUB to be auto_hidden, got %+v", extAGEPUB)
	}
	hiddenList, _ := database.ListHiddenBooks()
	foundAGAudioSlug := ""
	for _, hb := range hiddenList {
		if hb.Origin == "external" && !hb.HasEPUB && hb.Author == "Neil Gaiman" {
			foundAGAudioSlug = hb.Slug
			if hb.DedupState != "auto_hidden" {
				t.Fatalf("expected American Gods audio dedup_state=auto_hidden, got %+v", hb)
			}
			if !hb.HasExternalAudio {
				t.Fatalf("expected ListHiddenBooks to populate HasExternalAudio=true, got %+v", hb)
			}
		}
	}
	if foundAGAudioSlug == "" {
		t.Fatalf("expected external American Gods Full Cast audio to be auto-hidden; hidden=%+v", hiddenList)
	}
	if suggs, _ := database.ListMatchSuggestions("pending", ""); len(suggs) != 0 {
		t.Fatalf("expected 0 pending match suggestions after dedup, got %+v", suggs)
	}
	agProg, _ := database.GetBook("ag-with-progress")
	if agProg == nil || agProg.Hidden {
		t.Fatalf("expected external duplicate with user progress NOT to be auto-hidden, got %+v", agProg)
	}

	// 2. Putting Out of Your Mind (managed is TTS) and The Histories (abridged duration) MUST remain visible!
	putExt, _ := database.GetBook("putting-out-of-your-mind")
	if putExt == nil || putExt.Hidden {
		t.Fatalf("expected external audiobook for managed TTS book to stay visible, got %+v", putExt)
	}
	histExt, _ := database.GetBook("the-histories")
	if histExt == nil || histExt.Hidden {
		t.Fatalf("expected abridged external audiobook (>15%% duration diff) to stay visible, got %+v", histExt)
	}

	// 3. Explicit admin Restore sets dedup_state="user_kept" -> rescan MUST NOT re-hide it!
	if err := database.SetBookHidden("american-gods", false); err != nil {
		t.Fatal(err)
	}
	sc.ScanAll(context.Background())
	extAGEPUBAfterRestore, _ := database.GetBook("american-gods")
	if extAGEPUBAfterRestore == nil || extAGEPUBAfterRestore.Hidden || extAGEPUBAfterRestore.DedupState != "user_kept" {
		t.Fatalf("expected manually restored book to stay visible with user_kept, got %+v", extAGEPUBAfterRestore)
	}

	// 4. Deleting managed American Gods -> auto-hidden Full Cast audio MUST auto-restore, while manual-hidden-ext stays hidden!
	if err := database.DeleteBookData("american-gods-managed"); err != nil {
		t.Fatal(err)
	}
	sum := sc.DedupeExternalAgainstManaged()
	if sum.AutoRestored != 1 {
		t.Fatalf("expected AutoRestored=1 after deleting managed book, got %+v", sum)
	}
	agAudioRestored, _ := database.GetBook(foundAGAudioSlug)
	if agAudioRestored == nil || agAudioRestored.Hidden || agAudioRestored.DedupState != "" {
		t.Fatalf("expected auto-hidden audio to auto-restore after managed deletion, got %+v", agAudioRestored)
	}
	manualHidden, _ := database.GetBook("manual-hidden-ext")
	if manualHidden == nil || !manualHidden.Hidden {
		t.Fatalf("expected manually hidden book to remain hidden, got %+v", manualHidden)
	}
}
