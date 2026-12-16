package scanner_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

func makeTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 150, G: 90, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestMOBI(title, author, isbn string, encryption uint16, cover []byte) []byte {
	type exthItem struct {
		typ uint32
		val []byte
	}
	items := []exthItem{
		{100, []byte(author)},
		{103, []byte("<p>A synthetic <b>MOBI</b> book description.</p>")},
		{104, []byte(isbn)},
		{106, []byte("2021-05-01")},
		{503, []byte(title)},
		{524, []byte("en")},
	}
	if len(cover) > 0 {
		var off [4]byte
		binary.BigEndian.PutUint32(off[:], 0)
		items = append(items, exthItem{201, off[:]})
	}
	var exthBody bytes.Buffer
	for _, it := range items {
		_ = binary.Write(&exthBody, binary.BigEndian, it.typ)
		_ = binary.Write(&exthBody, binary.BigEndian, uint32(8+len(it.val)))
		exthBody.Write(it.val)
	}
	exthLen := 12 + exthBody.Len()
	pad := (4 - (exthLen % 4)) % 4
	var exth bytes.Buffer
	exth.WriteString("EXTH")
	_ = binary.Write(&exth, binary.BigEndian, uint32(exthLen+pad))
	_ = binary.Write(&exth, binary.BigEndian, uint32(len(items)))
	exth.Write(exthBody.Bytes())
	exth.Write(make([]byte, pad))

	const mobiHdrLen = 232
	fullNameOff := uint32(16 + mobiHdrLen + exth.Len())
	firstImgIdx := uint32(0xFFFFFFFF)
	if len(cover) > 0 {
		firstImgIdx = 2
	}

	var palmdoc [16]byte
	binary.BigEndian.PutUint16(palmdoc[0:2], 1)    // uncompressed
	binary.BigEndian.PutUint32(palmdoc[4:8], 16)   // text length
	binary.BigEndian.PutUint16(palmdoc[8:10], 1)   // 1 text record
	binary.BigEndian.PutUint16(palmdoc[10:12], 4096)
	binary.BigEndian.PutUint16(palmdoc[12:14], encryption)

	mobiHdr := make([]byte, mobiHdrLen)
	copy(mobiHdr[0:4], "MOBI")
	binary.BigEndian.PutUint32(mobiHdr[4:8], mobiHdrLen)
	binary.BigEndian.PutUint32(mobiHdr[12:16], 65001) // UTF-8
	binary.BigEndian.PutUint32(mobiHdr[68:72], fullNameOff)
	binary.BigEndian.PutUint32(mobiHdr[72:76], uint32(len(title)))
	binary.BigEndian.PutUint32(mobiHdr[92:96], firstImgIdx)
	binary.BigEndian.PutUint32(mobiHdr[112:116], 0x40) // EXTH flag

	var rec0 bytes.Buffer
	rec0.Write(palmdoc[:])
	rec0.Write(mobiHdr)
	rec0.Write(exth.Bytes())
	rec0.WriteString(title)
	rec0.Write([]byte{0, 0})

	recs := [][]byte{rec0.Bytes(), []byte("<html>Hi</html>")}
	if len(cover) > 0 {
		recs = append(recs, cover)
	}

	hdr := make([]byte, 78)
	copy(hdr[0:32], title)
	copy(hdr[60:68], "BOOKMOBI")
	binary.BigEndian.PutUint16(hdr[76:78], uint16(len(recs)))

	dataOff := uint32(78 + len(recs)*8 + 2)
	var out bytes.Buffer
	out.Write(hdr)
	cur := dataOff
	for i, r := range recs {
		_ = binary.Write(&out, binary.BigEndian, cur)
		_ = binary.Write(&out, binary.BigEndian, uint32(i))
		cur += uint32(len(r))
	}
	out.Write([]byte{0, 0})
	for _, r := range recs {
		out.Write(r)
	}
	return out.Bytes()
}

func TestParseMOBIAndFB2MetadataAndDRM(t *testing.T) {
	tmp := t.TempDir()
	cover := makeTestJPEG(t)

	// 1. Valid DRM-free AZW3/MOBI with embedded cover
	mobiPath := filepath.Join(tmp, "sample.azw3")
	if err := os.WriteFile(mobiPath, makeTestMOBI("Dune Messiah", "Frank Herbert", "9780441172696", 0, cover), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := scanner.ParseEbookMetadata(mobiPath)
	if err != nil {
		t.Fatalf("ParseEbookMetadata(azw3) failed: %v", err)
	}
	if meta.Title != "Dune Messiah" || meta.Author != "Frank Herbert" || meta.ISBN != "9780441172696" || meta.Year != 2021 {
		t.Fatalf("unexpected MOBI meta: %+v", meta)
	}
	if !strings.Contains(meta.Description, "MOBI book description") || len(meta.CoverBytes) == 0 {
		t.Fatalf("expected stripped description and cover bytes, got desc=%q coverLen=%d", meta.Description, len(meta.CoverBytes))
	}

	// 2. DRM-encrypted MOBI rejected with ErrDRMProtected
	drmPath := filepath.Join(tmp, "locked.azw3")
	if err := os.WriteFile(drmPath, makeTestMOBI("Locked", "Anon", "", 2, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.ParseEbookMetadata(drmPath); !errors.Is(err, scanner.ErrDRMProtected) {
		t.Fatalf("expected ErrDRMProtected, got %v", err)
	}

	// 3. FictionBook 2 (.fb2) with sequence + embedded cover
	fb2Path := filepath.Join(tmp, "story.fb2")
	fb2 := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
  <description>
    <title-info>
      <genre>fantasy</genre>
      <author><first-name>Terry</first-name><last-name>Pratchett</last-name></author>
      <book-title>The Colour of Magic</book-title>
      <annotation><p>Welcome to Discworld.</p></annotation>
      <date value="1983">1983</date>
      <coverpage><image l:href="#c1"/></coverpage>
      <lang>en</lang>
      <sequence name="Discworld" number="1"/>
    </title-info>
  </description>
  <body><section><p>In a distant dimension.</p></section></body>
  <binary id="c1" content-type="image/jpeg">` + base64.StdEncoding.EncodeToString(cover) + `</binary>
</FictionBook>`
	if err := os.WriteFile(fb2Path, []byte(fb2), 0o644); err != nil {
		t.Fatal(err)
	}
	fb2Meta, err := scanner.ParseEbookMetadata(fb2Path)
	if err != nil {
		t.Fatalf("ParseEbookMetadata(fb2) failed: %v", err)
	}
	if fb2Meta.Title != "The Colour of Magic" || fb2Meta.Author != "Terry Pratchett" || fb2Meta.Series != "Discworld" || fb2Meta.SeriesIndex != 1 || fb2Meta.Year != 1983 {
		t.Fatalf("unexpected FB2 meta: %+v", fb2Meta)
	}
	if len(fb2Meta.CoverBytes) == 0 {
		t.Fatalf("expected FB2 cover bytes")
	}
}

func TestExternalScannerMultiFormatDedupAndDRM(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "test.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	ebooksRoot := filepath.Join(tmp, "ebooks")
	if err := os.MkdirAll(ebooksRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Calibre book folder with BOTH .epub and .azw3 -> must index ONLY .epub!
	calDir := filepath.Join(ebooksRoot, "Frank Herbert", "Dune (1)")
	_ = os.MkdirAll(calDir, 0o755)
	makeTestEPUB(t, filepath.Join(calDir, "Dune - Frank Herbert.epub"), "Dune", "Frank Herbert", "")
	_ = os.WriteFile(filepath.Join(calDir, "Dune - Frank Herbert.azw3"), makeTestMOBI("Dune", "Frank Herbert", "", 0, nil), 0o644)
	_ = os.WriteFile(filepath.Join(calDir, "metadata.opf"), []byte(`<package xmlns="http://www.idpf.org/2007/opf" xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata><dc:title>Dune</dc:title><dc:creator>Frank Herbert</dc:creator></metadata></package>`), 0o644)

	// 2. Standalone .azw3 + standalone .fb2 + DRM-locked .azw3 + .pdf (skipped) + .txt (skipped)
	cover := makeTestJPEG(t)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "Neuromancer.azw3"), makeTestMOBI("Neuromancer", "William Gibson", "", 0, cover), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "Neuromancer.mobi"), makeTestMOBI("Neuromancer", "William Gibson", "", 0, nil), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "Locked.azw3"), makeTestMOBI("Locked Book", "DRM Author", "", 2, nil), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "Notes.txt"), []byte("readme"), 0o644)
	_ = os.WriteFile(filepath.Join(ebooksRoot, "Manual.pdf"), []byte("%PDF-1.4"), 0o644)

	svc := scanner.NewService(database, booksDir, cacheDir, nil, 0)
	if err := svc.SeedEnvRoots([]string{ebooksRoot}, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	sum, err := svc.ScanRoot(context.Background(), roots[0].ID)
	if err != nil {
		t.Fatal(err)
	}

	if sum.EPUBsIndexed != 2 {
		t.Fatalf("expected 2 indexed books (Dune.epub + Neuromancer.azw3), got %d (summary=%+v)", sum.EPUBsIndexed, sum)
	}
	if sum.SkippedByExt[".azw3:drm"] != 1 || sum.SkippedByExt[".pdf"] != 1 || sum.SkippedByExt[".txt"] != 1 {
		t.Fatalf("unexpected SkippedByExt: %+v", sum.SkippedByExt)
	}

	// Verify Dune picked .epub and Neuromancer picked .azw3 (not .mobi), and ResolveOriginalEPUB vs ResolveSourceEbook behave safely!
	libSvc := &library.Service{BooksDir: booksDir, CacheDir: cacheDir, DB: database}
	neuro, err := database.GetBook("neuromancer")
	if err != nil || neuro == nil {
		t.Fatalf("expected neuromancer indexed, got err=%v", err)
	}
	if !neuro.HasEPUB || neuro.EpubExtracted || neuro.CoverPath == "" {
		t.Fatalf("unexpected neuromancer row: hasEPUB=%v extracted=%v cover=%q", neuro.HasEPUB, neuro.EpubExtracted, neuro.CoverPath)
	}
	if neuro.EpubSHA256 != "" || neuro.EpubPartialMD5 != "" {
		t.Fatalf("unconverted .azw3 should not store raw EPUB hashes: sha=%q md5=%q", neuro.EpubSHA256, neuro.EpubPartialMD5)
	}
	if _, err := libSvc.ResolveOriginalEPUB("neuromancer"); err == nil {
		t.Fatalf("ResolveOriginalEPUB must not return unconverted .azw3 path")
	}
	srcPath, err := libSvc.ResolveSourceEbook("neuromancer")
	if err != nil || !strings.HasSuffix(srcPath, "Neuromancer.azw3") {
		t.Fatalf("expected ResolveSourceEbook to return Neuromancer.azw3, got %q err=%v", srcPath, err)
	}

	// Verify UpdateBookConfig on unextracted external .azw3 NEVER writes source_epub = "...azw3"
	newVoice := "af_heart"
	if _, err := libSvc.UpdateBookConfig("neuromancer", library.BookConfigPatch{Voice: &newVoice}); err != nil {
		t.Fatalf("UpdateBookConfig failed: %v", err)
	}
	tomlRaw, err := os.ReadFile(filepath.Join(booksDir, "neuromancer", "book.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tomlRaw), "source_epub") {
		t.Fatalf("UpdateBookConfig must not write source_epub for non-EPUB external book:\n%s", string(tomlRaw))
	}

	// Verify DedupeExternalAgainstManaged does not poison epub_sha256 for unconverted .azw3
	svc.DedupeExternalAgainstManaged()
	neuroAfterDedup, _ := database.GetBook("neuromancer")
	if neuroAfterDedup.EpubSHA256 != "" {
		t.Fatalf("DedupeExternalAgainstManaged poisoned epub_sha256 on unconverted .azw3: %q", neuroAfterDedup.EpubSHA256)
	}

	// Verify ResetExternalBookState clears cached EPUB hashes for converted external .azw3
	neuroAfterDedup.EpubSHA256 = "stale-sha"
	neuroAfterDedup.EpubMD5 = "stale-md5"
	neuroAfterDedup.EpubPartialMD5 = "stale-partial"
	_ = database.UpsertBook(*neuroAfterDedup)
	if _, err := libSvc.ResetExternalBookState("neuromancer"); err != nil {
		t.Fatalf("ResetExternalBookState failed: %v", err)
	}
	neuroReset, _ := database.GetBook("neuromancer")
	if neuroReset.EpubSHA256 != "" || neuroReset.EpubMD5 != "" || neuroReset.EpubPartialMD5 != "" {
		t.Fatalf("ResetExternalBookState must clear converted EPUB hashes on non-EPUB external source: %+v", neuroReset)
	}
}

func TestFB2Windows1251InfGuardISBNAndAdversarialMOBI(t *testing.T) {
	tmp := t.TempDir()

	// 1. Windows-1251 Cyrillic FB2 + split CharData + <sequence number="Inf"/> + <publish-info><isbn>
	// "Война и мир" in Windows-1251: C2 EE E9 ED E0 20 E8 20 EC E8 F0
	win1251Title := []byte{0xC2, 0xEE, 0xE9, 0xED, 0xE0, ' ', 0xE8, ' ', 0xEC, 0xE8, 0xF0}
	var fb2 bytes.Buffer
	fb2.WriteString(`<?xml version="1.0" encoding="windows-1251"?><FictionBook><description><title-info><book-title>`)
	fb2.Write(win1251Title[:5])
	fb2.WriteString(`<!-- split -->`)
	fb2.Write(win1251Title[5:])
	fb2.WriteString(`</book-title><sequence name="Classics" number="Inf"/></title-info><publish-info><isbn>978-0-14-044793-4</isbn></publish-info></description><body><section><p>Text</p></section></body></FictionBook>`)
	fb2Path := filepath.Join(tmp, "cyrillic.fb2")
	if err := os.WriteFile(fb2Path, fb2.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := scanner.ParseFB2Metadata(fb2Path)
	if err != nil {
		t.Fatalf("ParseFB2Metadata(windows-1251) failed: %v", err)
	}
	if meta.Title != "Война и мир" {
		t.Fatalf("expected Cyrillic title 'Война и мир', got %q", meta.Title)
	}
	if meta.SeriesIndex != 0 {
		t.Fatalf("expected Inf series_index rejected to 0, got %v", meta.SeriesIndex)
	}
	if meta.ISBN != "9780140447934" {
		t.Fatalf("expected ISBN from publish-info, got %q", meta.ISBN)
	}

	// 2. Adversarial MOBI with overflow headerLen + out-of-bounds record offset must not panic or zero-pad
	bad := makeTestMOBI("Crafted", "Tester", "", 0, nil)
	// Corrupt record 1 offset far past EOF (table starts at offset 78, rec 1 is bytes 86..90)
	binary.BigEndian.PutUint32(bad[86:90], 0x7FFFFFFF)
	badPath := filepath.Join(tmp, "crafted.mobi")
	_ = os.WriteFile(badPath, bad, 0o644)
	if m, err := scanner.ParseMOBIMetadata(badPath); err != nil || m.Title == "" {
		t.Fatalf("adversarial MOBI should parse safely without panic, got meta=%+v err=%v", m, err)
	}

	// 3. DRM-locked .azw3 sibling must NOT shadow DRM-free .mobi sibling during scan
	pairRoot := filepath.Join(tmp, "pair-root")
	pairDir := filepath.Join(pairRoot, "Author", "Pair")
	if err := os.MkdirAll(pairDir, 0o755); err != nil {
		t.Fatal(err)
	}
	drmAZW3 := filepath.Join(pairDir, "Pair.azw3")
	freeMOBI := filepath.Join(pairDir, "Pair.mobi")
	_ = os.WriteFile(drmAZW3, makeTestMOBI("Pair", "Author", "", 2, nil), 0o644)
	_ = os.WriteFile(freeMOBI, makeTestMOBI("Pair", "Author", "", 0, nil), 0o644)

	pairDB, err := db.Open(filepath.Join(tmp, "pair.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer pairDB.Close()
	pairBooksDir := filepath.Join(tmp, "pair-books")
	pairCacheDir := filepath.Join(tmp, "pair-cache")
	pairSvc := scanner.NewService(pairDB, pairBooksDir, pairCacheDir, nil, 0)
	if err := pairSvc.SeedEnvRoots([]string{pairRoot}, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	pairRoots, _ := pairDB.ListLibraryRoots()
	pairSum, err := pairSvc.ScanRoot(context.Background(), pairRoots[0].ID)
	if err != nil {
		t.Fatalf("ScanRoot(pair): %v", err)
	}
	if pairSum.EPUBsIndexed != 1 {
		t.Fatalf("expected DRM-free .mobi to be indexed despite DRM-locked .azw3 sibling, got %+v", pairSum)
	}
	pairLib := &library.Service{BooksDir: pairBooksDir, CacheDir: pairCacheDir, DB: pairDB}
	if srcPath, err := pairLib.ResolveSourceEbook("pair"); err != nil || !strings.HasSuffix(srcPath, "Pair.mobi") {
		t.Fatalf("expected resolved source Pair.mobi, got %q err=%v", srcPath, err)
	}
}
