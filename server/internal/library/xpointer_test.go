package library

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/varrovox/varrovox/server/internal/db"
)

func buildTestBookWithXPointerFixtures(t *testing.T, withSegmentedXHTML bool) (*Service, string, *db.BookRow) {
	t.Helper()
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	slug := "xp-book"
	bookDir := filepath.Join(booksDir, slug)
	for _, sub := range []string{"out", "script"} {
		if err := os.MkdirAll(filepath.Join(bookDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	origCh1 := `<html xmlns="http://www.w3.org/1999/xhtml"><body><div class="chapter"><a id="a1"/><h1>The Yips</h1><p><span>First paragraph of the chapter.</span></p><p><span><em>Second</em> paragraph! <small>GOOD PUTTERS</small> don’t four-putt very often.</span></p><p><span>It is.</span></p><a id="page_85"/><p><span>Players who develop the yips often wonder why it is happening. <a id="page_86"/>Later in the same paragraph we talk about breathing calmly.</span></p><p><span>· · ·</span></p><p><span>Putting is like that.</span></p><p><span>Putting is like that.</span></p></div></body></html>`

	segCh1 := `<?xml version="1.0" encoding="utf-8"?><!DOCTYPE html><html xmlns="http://www.w3.org/1999/xhtml"><body><div class="chapter"><a id="a1"/><h1><span id="p001-s0001">The Yips</span></h1><p><span id="p001-s0002"><span>First paragraph of the chapter.</span></span></p><p><span id="p001-s0003"><span><em>Second</em> paragraph!</span></span><span> </span><span id="p001-s0004"><span><small>GOOD PUTTERS</small> don’t four-putt very often.</span></span></p><p><span id="p001-s0005"><span>It is.</span></span></p><a id="page_85"/><p><span id="p001-s0006"><span>Players who develop the yips often wonder why it is happening.</span></span><span> </span><a id="page_86"/><span id="p001-s0007"><span>Later in the same paragraph we talk about breathing calmly.</span></span></p><p><span id="p001-s0008"><span>· · ·</span></span></p><p><span id="p001-s0009"><span>Putting is like that.</span></span></p><p><span id="p001-s0010"><span>Putting is like that.</span></span></p></div></body></html>`

	epubPath := filepath.Join(bookDir, "original.epub")
	f, err := os.Create(epubPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w0, _ := zw.Create("OEBPS/cov.html")
	_, _ = w0.Write([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><div class="cover"><p>Cover Page</p></div></body></html>`))
	w1, _ := zw.Create("OEBPS/ch1.html")
	_, _ = w1.Write([]byte(origCh1))
	_ = zw.Close()
	_ = f.Close()

	if withSegmentedXHTML {
		if err := os.MkdirAll(filepath.Join(bookDir, "xhtml", "OEBPS"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bookDir, "xhtml", "OEBPS", "ch1.html"), []byte(segCh1), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	segJSON := `{
		"version": 1,
		"spine": [
			{"index": 0, "id": "cov", "href": "OEBPS/cov.html", "media_type": "application/xhtml+xml"},
			{"index": 1, "id": "c1", "href": "OEBPS/ch1.html", "media_type": "application/xhtml+xml"}
		],
		"segments": [
			{"id": "p001-s0001", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 0, "paragraph_index": 0, "kind": "heading", "text": "The Yips"},
			{"id": "p001-s0002", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 1, "paragraph_index": 1, "kind": "para", "text": "First paragraph of the chapter."},
			{"id": "p001-s0003", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 2, "paragraph_index": 2, "kind": "para", "text": "Second paragraph!"},
			{"id": "p001-s0004", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 2, "paragraph_index": 2, "kind": "para", "text": "GOOD PUTTERS don’t four-putt very often."},
			{"id": "p001-s0005", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 3, "paragraph_index": 3, "kind": "para", "text": "It is."},
			{"id": "p001-s0006", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 4, "paragraph_index": 4, "kind": "para", "text": "Players who develop the yips often wonder why it is happening."},
			{"id": "p001-s0007", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 4, "paragraph_index": 4, "kind": "para", "text": "Later in the same paragraph we talk about breathing calmly."},
			{"id": "p001-s0008", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 5, "paragraph_index": 5, "kind": "para", "text": "· · ·"},
			{"id": "p001-s0009", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 6, "paragraph_index": 6, "kind": "para", "text": "Putting is like that."},
			{"id": "p001-s0010", "spine_index": 1, "spine_href": "OEBPS/ch1.html", "block_index": 7, "paragraph_index": 7, "kind": "para", "text": "Putting is like that."}
		]
	}`
	if err := os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(segJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Note: p001-s0008 ("· · ·") is intentionally omitted from alignment.json (non-spoken divider).
	align := AlignmentFile{
		Version: 1,
		Chapters: []AlignmentChapter{
			{
				Index: 1, Title: "The Yips", File: "01-ch1.md", DurationMS: 100000,
				Segments: []AlignmentSegment{
					{ID: strPtr("p001-s0001"), Kind: "heading", StartMS: 0, EndMS: 5000},
					{ID: strPtr("p001-s0002"), Kind: "para", StartMS: 5000, EndMS: 20000},
					{ID: strPtr("p001-s0003"), Kind: "para", StartMS: 20000, EndMS: 30000},
					{ID: strPtr("p001-s0004"), Kind: "para", StartMS: 30000, EndMS: 45000},
					{ID: strPtr("p001-s0005"), Kind: "para", StartMS: 45000, EndMS: 50000},
					{ID: strPtr("p001-s0006"), Kind: "para", StartMS: 50000, EndMS: 65000},
					{ID: strPtr("p001-s0007"), Kind: "para", StartMS: 65000, EndMS: 80000},
					{ID: strPtr("p001-s0009"), Kind: "para", StartMS: 80000, EndMS: 90000},
					{ID: strPtr("p001-s0010"), Kind: "para", StartMS: 90000, EndMS: 100000},
				},
			},
		},
	}
	rawAlign, _ := json.Marshal(align)
	if err := os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), rawAlign, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte("title = \"Test\"\n[[chapters]]\ntitle = \"The Yips\"\nfile = \"01-ch1.md\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte("[p001-s0008] · · ·\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{BooksDir: booksDir}
	book := &db.BookRow{
		Slug: slug,
		ChaptersMeta: []db.BookChapterMeta{
			{File: "01-ch1.md", Title: "The Yips", DurationMS: 100000},
		},
	}
	return svc, slug, book
}

func TestKoSyncXPointerRoundTrip(t *testing.T) {
	for _, withXHTML := range []bool{true, false} {
		name := "with_xhtml"
		if !withXHTML {
			name = "fallback_without_xhtml"
		}
		t.Run(name, func(t *testing.T) {
			svc, slug, book := buildTestBookWithXPointerFixtures(t, withXHTML)

			// 1. First sentence of a paragraph -> block-level XPointer
			xpFirst := svc.ProgressToKoSyncXPointer(slug, book, &db.ProgressRow{
				BookSlug:    slug,
				ChapterFile: "01-ch1.md",
				SentenceID:  "p001-s0003",
				PositionMS:  20000,
			})
			if xpFirst != "/body/DocFragment[2]/body/div/p[2]" {
				t.Fatalf("first sentence XP = %q, want /body/DocFragment[2]/body/div/p[2]", xpFirst)
			}

			// 2. Second sentence of a paragraph -> exact text-node XPointer, round-trips back to p001-s0004
			xpSecond := svc.ProgressToKoSyncXPointer(slug, book, &db.ProgressRow{
				BookSlug:    slug,
				ChapterFile: "01-ch1.md",
				SentenceID:  "p001-s0004",
				PositionMS:  30000,
			})
			if xpSecond != "/body/DocFragment[2]/body/div/p[2]/span/small/text().0" {
				t.Fatalf("second sentence XP = %q, want /body/DocFragment[2]/body/div/p[2]/span/small/text().0", xpSecond)
			}
			ch, segID, posMS, ok := svc.KoSyncXPointerToProgress(slug, xpSecond)
			if !ok || ch != "01-ch1.md" || segID != "p001-s0004" || posMS != 30000 {
				t.Fatalf("round-trip mid-paragraph XP = (%q, %q, %d, %v), want (01-ch1.md, p001-s0004, 30000, true)", ch, segID, posMS, ok)
			}

			// 3. Duplicate paragraphs ("Putting is like that.") resolve to distinct blocks (p[6] vs p[7])
			xpDup2 := svc.ProgressToKoSyncXPointer(slug, book, &db.ProgressRow{
				BookSlug:    slug,
				ChapterFile: "01-ch1.md",
				SentenceID:  "p001-s0010",
				PositionMS:  90000,
			})
			if xpDup2 != "/body/DocFragment[2]/body/div/p[7]" {
				t.Fatalf("second duplicate paragraph XP = %q, want /body/DocFragment[2]/body/div/p[7]", xpDup2)
			}
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, xpDup2)
			if !ok || segID != "p001-s0010" || posMS != 90000 {
				t.Fatalf("duplicate paragraph reverse = (%q, %q, %d, %v), want p001-s0010 @ 90000", ch, segID, posMS, ok)
			}

			// 4. Paragraph containing earlier short sentences ("the yips", "it is") must NOT hijack to s0001 or s0005
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, "/body/DocFragment[2]/body/div/p[4]/span/text()[1].0")
			if !ok || segID != "p001-s0006" || posMS != 50000 {
				t.Fatalf("paragraph with 'the yips'/'it is' = (%q, %q, %d, %v), want p001-s0006 @ 50000", ch, segID, posMS, ok)
			}

			// 5. Mid-paragraph inline page anchor <a id="page_86"/> and text()[2].5 resolve to sentence 2 of p[4]
			for _, xp := range []string{
				"/body/DocFragment[2]/body/div/p[4]/span/a[1]",
				"/body/DocFragment[2]/body/div/p[4]/span/text()[2].5",
				"/body[1]/DocFragment[2]/body[1]/div[1]/p[4]/span[1]/text()[2].5",
			} {
				ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, xp)
				if !ok || segID != "p001-s0007" || posMS != 65000 {
					t.Fatalf("XP %q = (%q, %q, %d, %v), want p001-s0007 @ 65000", xp, ch, segID, posMS, ok)
				}
			}

			// 6. Empty anchor between paragraphs (<a id="page_85"/> -> a[2] under div) advances forward to p[4], NOT s0001
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, "/body/DocFragment[2]/body/div/a[2]")
			if !ok || segID != "p001-s0006" || posMS != 50000 {
				t.Fatalf("inter-paragraph anchor a[2] = (%q, %q, %d, %v), want p001-s0006 @ 50000", ch, segID, posMS, ok)
			}

			// 7. Empty anchor at top of chapter (<a id="a1"/> -> a[1] under div) advances forward to h1 (s0001)
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, "/body/DocFragment[2]/body/div/a[1]")
			if !ok || segID != "p001-s0001" || posMS != 0 {
				t.Fatalf("chapter-top anchor a[1] = (%q, %q, %d, %v), want p001-s0001 @ 0", ch, segID, posMS, ok)
			}

			// 8. Element point offset (/body/DocFragment[2]/body/div.6 -> child 6 is p[4])
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, "/body/DocFragment[2]/body/div.6")
			if !ok || segID != "p001-s0006" || posMS != 50000 {
				t.Fatalf("element point div.6 = (%q, %q, %d, %v), want p001-s0006 @ 50000", ch, segID, posMS, ok)
			}

			// 9. Skipped non-spoken divider ("· · ·", p001-s0008) snaps to nearest rendered segment (p001-s0009 @ 80000ms), NOT 0ms
			ch, segID, posMS, ok = svc.KoSyncXPointerToProgress(slug, "/body/DocFragment[2]/body/div/p[5]")
			if !ok || segID != "p001-s0009" || posMS != 80000 {
				t.Fatalf("skipped divider p[5] = (%q, %q, %d, %v), want p001-s0009 @ 80000", ch, segID, posMS, ok)
			}

			// 10. ComputeChapterPercentage works even when UpdatedAt is empty
			pct := db.ComputeChapterPercentage(book, "01-ch1.md", 50000)
			if pct < 0.49 || pct > 0.51 {
				t.Fatalf("ComputeChapterPercentage = %v, want ~0.5", pct)
			}
		})
	}
}

func strPtr(s string) *string { return &s }
