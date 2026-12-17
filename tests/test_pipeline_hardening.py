"""Fast unit tests covering pipeline hardening, TTS alignment, rendering, packaging, and Readaloud."""
from __future__ import annotations

import contextlib
import io
import json
import os
import sys
import tempfile
import types
import unittest
import zipfile
from pathlib import Path
from unittest import mock

import numpy as np
from lxml import etree

from varrovox import book as book_mod
from varrovox import device as device_mod
from varrovox import epub as epub_mod
from varrovox import mlx_kokoro
from varrovox import phonemes as ph_mod
from varrovox import readaloud as ra_mod
from varrovox import render as render_mod
from varrovox import roman as roman_mod
from varrovox import runtime as runtime_mod
from varrovox import scan as scan_mod
from varrovox import segment as seg_mod
from varrovox import text as text_mod
from varrovox import tts as tts_mod
from varrovox import worker as worker_mod
from varrovox.book import Book


class _FixedPhonemeKokoro(tts_mod.Kokoro):
    """Test double overriding only Kokoro's public `phonemize` method without stubbing KPipeline internals."""

    def __init__(self, phonemes_for_text, *args, **kwargs):
        self._phonemes_for_text = phonemes_for_text
        kwargs.setdefault("g2p_pipe", object())
        super().__init__(*args, **kwargs)

    def phonemize(self, text: str):
        return [], [(text, self._phonemes_for_text(text))]


class TestRomanAndTextHardening(unittest.TestCase):
    def test_monarch_v_vi_x_xv_and_heading_inline_link(self):
        cases = [
            ("Henry VI and George VI ruled.", "Henry the sixth and George the sixth ruled."),
            ("Pope Paul V issued a decree.", "Pope Paul the fifth issued a decree."),
            ("King Olaf V of Norway.", "King Olaf the fifth of Norway."),
            ("Baldwin V of Jerusalem met Baldwin VI of Hainaut.", "Baldwin the fifth of Jerusalem met Baldwin the sixth of Hainaut."),
            ("Philip VI of France and Louis XV of France.", "Philip the sixth of France and Louis the fifteenth of France."),
            ("King François I patronized the arts.", "King François the first patronized the arts."),
        ]
        for raw, expected in cases:
            self.assertEqual(roman_mod.normalize_roman_numerals(raw), expected, raw)

        # Heading prefix must still normalize when an inline [word](/ph/) link appears later
        self.assertEqual(
            roman_mod.normalize_roman_numerals("IV: The Reign of [Darius](/dəɹˈIəs/) in Persia.", is_heading=True),
            "4: The Reign of [Darius](/dəɹˈIəs/) in Persia.",
        )

    def test_lexicon_cs_ci_no_nested_links_and_unicode_clean(self):
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / "lex.toml"
            p.write_text(
                """
["St. Andrews"]
ph = "sənt ˈandɹuːz"
case = true

[Andrews]
ph = "ˈandɹuːz"

["O’Brien"]
say = "Oh-Bryan"
""",
                encoding="utf-8",
            )
            lex = text_mod.Lexicon([p], "b")
            applied = lex.apply("Played St. Andrews with O'Brien.")
            self.assertEqual(applied, "Played [St. Andrews](/sənt ˈandɹuːz/) with Oh-Bryan.")
            self.assertNotIn("[[", applied)

        self.assertEqual(text_mod.clean("extra\u00adordinary ﬁrst ﬂight word\u200bbreak"), "extraordinary first flight wordbreak")

    def test_us_vocab_allows_flap_T(self):
        self.assertEqual(ph_mod.validate_misaki("wˈɔTəɹ", "a"), [])
        self.assertEqual(ph_mod.validate_misaki("pˈʊTɪŋ", "a"), [])


class TestSegmentAndEpubHardening(unittest.TestCase):
    def test_sentence_splitter_no_false_merges(self):
        cases = [
            ("He said no. She walked away.", 2),
            ("He made a par. The crowd cheered.", 2),
            ("That was a bad miss. Next hole was better.", 2),
            ("It is pure art. Everyone agreed.", 2),
            ("See No. 5 and Fig. 3 in Art. IV. Next sentence.", 2),
            ("Martin Luther King Jr. spoke. Then the crowd applauded.", 2),
            ("Gen. Grant met Rev. King. They talked.", 2),
        ]
        for txt, expected in cases:
            spans = seg_mod.split_sentences(txt)
            sents = [txt[a:b] for a, b in spans]
            self.assertEqual(len(sents), expected, f"Expected {expected} for {txt!r}, got {sents}")

    def test_nested_blocks_table_headers_pagebreaks_and_dtd(self):
        raw = b"""<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html [ <!ENTITY nbsp "&#160;"> ]>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body>
  <ul>
    <li>Main point with &LT;angle&gt;.<ul><li>Sub point.</li></ul></li>
  </ul>
  <table><caption>Scores</caption><tr><th>Player</th><td>Alice</td></tr></table>
  <p>Before break <span epub:type="pagebreak" id="pg42">42</span> after break.</p>
</body>
</html>"""
        tagged, blocks = seg_mod.segment_xhtml(raw, 1, "OEBPS/ch1.xhtml")
        root = etree.fromstring(tagged, parser=etree.XMLParser(recover=False))
        spoken_all = [s.spoken_text for b in blocks for s in b.segments]
        self.assertTrue(any("Main point" in s for s in spoken_all), spoken_all)
        self.assertTrue(any("Sub point" in s for s in spoken_all), spoken_all)
        self.assertTrue(any("Scores" in s for s in spoken_all), spoken_all)
        self.assertTrue(any("Player" in s for s in spoken_all), spoken_all)
        page_sent = next(s for s in spoken_all if "Before break" in s)
        self.assertNotIn("42", page_sent)
        # Pagebreak span remains intact in display DOM
        self.assertIsNotNone(root.xpath(".//*[@id='pg42']"))

    def test_chapter_number_and_leading_zero_date(self):
        self.assertIsNone(epub_mod.chapter_number("Ill"))
        self.assertIsNone(epub_mod.chapter_number("Liv"))
        self.assertEqual(epub_mod.chapter_number("IV"), 4)
        self.assertEqual(epub_mod.chapter_number("xii"), 12)
        self.assertEqual(epub_mod.display_title("Ill: A Memoir"), "Ill: A Memoir")
        self.assertEqual(epub_mod.display_title("Liv - A Story"), "Liv - A Story")

        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            books = tmp_p / "books"
            books.mkdir()
            ep = tmp_p / "zero-date.epub"
            with zipfile.ZipFile(ep, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Zero Date</dc:title><dc:date>0000-01-01</dc:date><dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="ncx" href="Table%20of%20Contents.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="ch1.html" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx"><itemref idref="ch1"/></spine>
</package>""")
                z.writestr("OEBPS/Table of Contents.ncx", """<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap><navPoint id="n1" playOrder="1"><navLabel><text>Intro</text></navLabel><content src="ch1.html"/></navPoint></navMap>
</ncx>""")
                z.writestr("OEBPS/ch1.html", '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello world.</p></body></html>')

            bdir = epub_mod.extract(ep, slug="zero-date", force=True, books_dir=books)
            b = Book.load(bdir)
            self.assertEqual(b.meta["year"], 0)

    def test_gutenberg_multi_chapter_fragment_splitting_and_license_skip(self):
        """Oversized multi-chapter spine files (like Project Gutenberg EPUBs) split along
        TOC #fragment anchors, disambiguate colliding Part/Chapter titles, skip the PG license,
        and leave dotted subsection TOCs (e.g. 1.1, 1.2) unsplit."""
        filler = " ".join(["word"] * 600) + "."
        h1 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body><div class="chapter" id="p1">'
            '<h2><a id="chap01"/>PART ONE</h2>'
            '<h3 id="p1c1">Chapter 1</h3>' + (f'<p>First chapter text. {filler}</p>' * 10)
            + '<h3 id="p1c2">Chapter 2</h3>' + (f'<p>Second chapter text. {filler}</p>' * 10)
            + '</div></body></html>'
        )
        h2 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body><div class="chapter" id="p2">'
            '<h2>PART TWO</h2>'
            '<h3 id="p2c1">Chapter 1</h3><p>Part two first chapter.</p>'
            '</div></body></html>'
        )
        h3 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body><div class="chapter" id="p2b">'
            '<h3 id="p2c2">Chapter 2</h3><p>Part two second chapter.</p>'
            '</div></body></html>'
        )
        h4 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body><div id="pg-footer">'
            '<h2 id="pg-footer-heading">THE FULL PROJECT GUTENBERG™ LICENSE</h2>'
            '<p>Legal boilerplate.</p></div></body></html>'
        )
        # Commercial-style chapter with dotted 1.1 / 1.2 subsections should NOT split even if long
        h5 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body>'
            '<h1>Chapter 14 Putting</h1>' + (f'<p>Intro text. {filler}</p>' * 8)
            + '<h2 id="s1">14.1 First Sub</h2>' + (f'<p>Sub one. {filler}</p>' * 8)
            + '<h2 id="s2">14.2 Second Sub</h2>' + (f'<p>Sub two. {filler}</p>' * 8)
            + '</body></html>'
        )
        nav = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><nav epub:type="toc"><ol>
  <li><a href="h-1.xhtml#p1">PART ONE</a>
    <ol>
      <li><a href="h-1.xhtml#p1c1">Chapter 1</a></li>
      <li><a href="h-1.xhtml#p1c2">Chapter 2</a></li>
    </ol>
  </li>
  <li><a href="h-2.xhtml#p2">PART TWO</a>
    <ol>
      <li><a href="h-2.xhtml#p2c1">Chapter 1</a></li>
      <li><a href="h-3.xhtml#p2c2">Chapter 2</a></li>
    </ol>
  </li>
  <li><a href="h-5.xhtml">Chapter 14 Putting</a></li>
  <li><a href="h-5.xhtml#s1">14.1 First Sub</a></li>
  <li><a href="h-5.xhtml#s2">14.2 Second Sub</a></li>
  <li><a href="h-4.xhtml#pg-footer-heading">THE FULL PROJECT GUTENBERG™ LICENSE</a></li>
</ol></nav></body></html>"""

        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            books = tmp_p / "books"
            books.mkdir()
            ep = tmp_p / "pg-novel.epub"
            with zipfile.ZipFile(ep, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>PG Novel</dc:title><dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="nav" href="toc.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="h1" href="h-1.xhtml" media-type="application/xhtml+xml"/>
    <item id="h2" href="h-2.xhtml" media-type="application/xhtml+xml"/>
    <item id="h3" href="h-3.xhtml" media-type="application/xhtml+xml"/>
    <item id="h5" href="h-5.xhtml" media-type="application/xhtml+xml"/>
    <item id="h4" href="h-4.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="h1"/><itemref idref="h2"/><itemref idref="h3"/>
    <itemref idref="h5"/><itemref idref="h4"/>
  </spine>
</package>""")
                z.writestr("OEBPS/toc.xhtml", nav)
                z.writestr("OEBPS/h-1.xhtml", h1)
                z.writestr("OEBPS/h-2.xhtml", h2)
                z.writestr("OEBPS/h-3.xhtml", h3)
                z.writestr("OEBPS/h-4.xhtml", h4)
                z.writestr("OEBPS/h-5.xhtml", h5)

            bdir = epub_mod.extract(ep, slug="pg-novel", force=True, books_dir=books)

            b = Book.load(bdir)
            titles = [ch["title"] for ch in b.chapters]
            self.assertEqual(titles, [
                "Part One: Chapter 1",
                "Part One: Chapter 2",
                "Part Two: Chapter 1",
                "Part Two: Chapter 2",
                "Chapter 14 Putting",
            ])
            ch1_md = b.script(b.chapters[0]).read_text(encoding="utf-8")
            ch2_md = b.script(b.chapters[1]).read_text(encoding="utf-8")
            self.assertIn("Part One.", ch1_md)
            self.assertIn("First chapter text.", ch1_md)
            self.assertNotIn("Second chapter text.", ch1_md)
            self.assertIn("Chapter 2.", ch2_md)
            self.assertIn("Second chapter text.", ch2_md)
            self.assertNotIn("First chapter text.", ch2_md)

    def test_upload_cleanup_pg_boilerplate_pagenum_ornaments_metadata_and_degenerate_toc(self):
        # 1. DOM cleanup: pg-boilerplate header/footer, class="pagenum", and pure-ornament scene breaks
        raw = b"""<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<body>
  <header class="pg-boilerplate pgheader" id="pg-header">
    <h2>The Project Gutenberg eBook</h2>
    <p>This eBook is for the use of anyone anywhere.</p>
  </header>
  <h1>Chapter 1</h1>
  <p><span class="pagenum">[Pg 12]</span>Opening sentence.</p>
  <p class="pagenum">[Pg 13]</p>
  <p>\xc2\xb7 \xc2\xb7 \xc2\xb7</p>
  <p>After scene break.</p>
  <footer class="pg-boilerplate" id="pg-footer"><p>END OF PROJECT GUTENBERG</p></footer>
</body>
</html>"""
        tagged, blocks = seg_mod.segment_xhtml(raw, 1, "OEBPS/ch1.xhtml")
        root = etree.fromstring(tagged, parser=etree.XMLParser(recover=False))
        # Display XHTML keeps boilerplate & pagenum untouched
        self.assertIsNotNone(root.xpath(".//*[@id='pg-header']"))
        self.assertIsNotNone(root.xpath(".//*[@id='pg-footer']"))
        self.assertIn("[Pg 12]", "".join(root.itertext()))
        # Spoken segments exclude boilerplate, pagenum, and ornament text; ornament becomes blank (-> ---)
        spoken = [s.spoken_text for b in blocks for s in b.segments]
        self.assertEqual(spoken, ["Chapter 1", "Opening sentence.", "After scene break."])
        md = epub_mod.chapter_markdown(blocks, ["ch1.xhtml"])
        self.assertIn("\n\n---\n\n", md)
        self.assertNotIn("Project Gutenberg", md)
        self.assertNotIn("Pg 12", md)

        # 2. Author & genre metadata cleanup (including multi-author preservation)
        self.assertEqual(epub_mod.clean_author("graf Leo Tolstoy", is_gutenberg=True), "Leo Tolstoy")
        self.assertEqual(epub_mod.clean_author("Tolstoy, Leo, 1828-1910", is_gutenberg=True), "Leo Tolstoy")
        self.assertEqual(epub_mod.clean_author("Gaiman, Neil"), "Neil Gaiman")
        self.assertEqual(epub_mod.clean_author("Neil Gaiman, Terry Pratchett"), "Neil Gaiman, Terry Pratchett")
        self.assertEqual(epub_mod.clean_genre("Adultery -- Fiction", is_gutenberg=True), "Fiction")
        self.assertEqual(epub_mod.clean_genre("History", is_gutenberg=False), "History")

        # 3. Degenerate 1-entry TOC fallback + Gutenberg digitization date guard + inline Contents truncation
        filler = " ".join(["word"] * 800) + "."
        h0 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body>'
            '<header class="pg-boilerplate" id="pg-header"><p>PG boilerplate</p></header>'
            '<h1 id="t0">My Classic</h1><h2 id="c0">Contents</h2><table><tr><td>Chapter 1</td></tr></table>'
            '</body></html>'
        )
        h1 = (
            '<html xmlns="http://www.w3.org/1999/xhtml"><body>'
            '<h2>Chapter 1</h2>' + (f'<p>First part prose. {filler}</p>' * 10)
            + '<h2>Chapter 2</h2>' + (f'<p>Second part prose. {filler}</p>' * 10)
            + '</body></html>'
        )
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            books = tmp_p / "books"
            books.mkdir()
            ep = tmp_p / "degenerate.epub"
            with zipfile.ZipFile(ep, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>My Classic</dc:title>
    <dc:creator>graf Leo Tolstoy</dc:creator>
    <dc:subject>Adultery -- Fiction</dc:subject>
    <dc:date>1998-07-01</dc:date>
    <dc:identifier id="uid">http://www.gutenberg.org/1399</dc:identifier>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="nav" href="toc.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="h0" href="h-0.xhtml" media-type="application/xhtml+xml"/>
    <item id="h1" href="h-1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="h0"/><itemref idref="h1"/></spine>
</package>""")
                z.writestr("OEBPS/toc.xhtml", """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><nav epub:type="toc"><ol>
  <li><a href="h-0.xhtml#t0">My Classic</a></li>
  <li><a href="h-0.xhtml#c0">Contents</a></li>
  <li><a href="h-1.xhtml">Full Text</a></li>
</ol></nav></body></html>""")
                z.writestr("OEBPS/h-0.xhtml", h0)
                z.writestr("OEBPS/h-1.xhtml", h1)

            bdir = epub_mod.extract(ep, slug="my-classic", force=True, books_dir=books)

            b = Book.load(bdir)
            self.assertEqual(b.meta["author"], "Leo Tolstoy")
            self.assertEqual(b.meta["year"], 0)
            self.assertEqual(b.meta["genre"], "Fiction")
            self.assertEqual([c["title"] for c in b.chapters], ["My Classic", "Chapter 1", "Chapter 2"])
            intro_md = b.script(b.chapters[0]).read_text(encoding="utf-8")
            self.assertNotIn("Contents", intro_md)
            self.assertNotIn("PG boilerplate", intro_md)


class TestTTSAndRenderAlignment(unittest.TestCase):
    def test_canonical_voice_cache_name_and_audio_mastering(self):
        self.assertEqual(device_mod.canonical_voice_cache_name("bm_lewis"), "bm_lewis")
        self.assertEqual(
            device_mod.canonical_voice_cache_name("bm_george=60,am_onyx=40"),
            device_mod.canonical_voice_cache_name("am_onyx=40,bm_george=60"),
        )
        self.assertEqual(
            device_mod.canonical_voice_cache_name("bm_george=60,am_onyx=40"),
            device_mod.canonical_voice_cache_name("bm_george=3,am_onyx=2"),
        )

        # Edge fade ramps endpoints to 0 and preserves middle
        sig = np.ones(4000, dtype=np.float32) * 0.5
        faded = tts_mod.apply_edge_fade(sig)
        self.assertAlmostEqual(float(faded[0]), 0.0, places=5)
        self.assertAlmostEqual(float(faded[-1]), 0.0, places=5)
        self.assertAlmostEqual(float(faded[2000]), 0.5, places=5)

        # Soft limiter leaves normal audio bit-exact and bounds hot peaks to ceiling (~0.98, strictly < 1.0)
        hot = np.array([-1.5, -0.5, 0.5, 1.5], dtype=np.float32)
        lim = tts_mod.soft_limit(hot)
        self.assertAlmostEqual(float(lim[1]), -0.5, places=6)
        self.assertAlmostEqual(float(lim[2]), 0.5, places=6)
        self.assertLessEqual(float(np.max(np.abs(lim))), float(np.float32(0.98)))
        self.assertLess(float(np.max(np.abs(lim))), 0.99)

    def test_balanced_packing_avoids_tiny_tail(self):
        # 5 sentences of 110 phonemes -> total 554 (> 510), minimum 2 chunks:
        # balanced packing chooses 3 + 2 (332 & 221) instead of greedy 4 + 1 (443 & 110).
        seen_chunks: list[str] = []

        class _RecordingModel:
            device = "mlx"
            vocab = {" ": 1, "a": 2}

            def infer(self, ps: str, _pack, _speed: float):
                seen_chunks.append(ps)
                return np.ones(2400, dtype=np.float32) * 0.1, [1] * (len(ps) + 2)

        with tempfile.TemporaryDirectory() as tmp:
            k = _FixedPhonemeKokoro(
                lambda _t: "a" * 110,
                "bm_lewis",
                "b",
                speed=1.0,
                device="mlx",
                model=_RecordingModel(),
                pack="p",
                cache_root=Path(tmp),
            )
            audio, spans = k.speak_aligned([(f"p001-s000{i}", "chunk", ()) for i in range(5)])
            tts_mod.flush_tts_cache_writes()

        self.assertEqual(len(seen_chunks), 2)
        self.assertEqual(sorted(len(c) for c in seen_chunks), [221, 332])
        self.assertEqual([s.seg_id for s in spans], [f"p001-s000{i}" for i in range(5)])
        self.assertEqual(len(audio), 4800)

    def test_speak_aligned_pred_dur_onset_clamp_and_cache_self_heal(self):
        # 9 vocab tokens ("həlo həlo") -> pred_dur length = 9 + 2 = 11
        fake_audio = np.ones(24000, dtype=np.float32) * 0.25
        fake_dur = [1, 4, 4, 4, 4, 2, 4, 4, 4, 4, 1]
        infer_calls = 0

        class _CountingModel:
            device = "mlx"
            vocab = {c: i for i, c in enumerate(" həlo")}

            def infer(self, _ps: str, _pack, _speed: float):
                nonlocal infer_calls
                infer_calls += 1
                return fake_audio, fake_dur

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            items = [("p001-s0001", "hello", ()), ("p001-s0002", "hello", ())]
            k1 = _FixedPhonemeKokoro(
                lambda _t: "həlo",
                "bm_lewis",
                "b",
                speed=1.0,
                device="mlx",
                model=_CountingModel(),
                pack="p",
                cache_root=root,
            )
            k1.speak_aligned(items)
            tts_mod.flush_tts_cache_writes()
            self.assertEqual(infer_calls, 1)

            # Corrupt the written cache files on disk and verify a fresh instance self-heals
            flacs = list(root.rglob("*.flac"))
            durs = list(root.rglob("*.dur.json"))
            self.assertEqual(len(flacs), 1)
            self.assertEqual(len(durs), 1)
            flacs[0].write_bytes(b"corrupt")
            durs[0].write_text("{bad json", encoding="utf-8")

            k2 = _FixedPhonemeKokoro(
                lambda _t: "həlo",
                "bm_lewis",
                "b",
                speed=1.0,
                device="mlx",
                model=_CountingModel(),
                pack="p",
                cache_root=root,
            )
            audio, spans = k2.speak_aligned(items)
            tts_mod.flush_tts_cache_writes()
            self.assertEqual(infer_calls, 2)
            self.assertEqual(len(audio), 24000)
            self.assertEqual([s.seg_id for s in spans], ["p001-s0001", "p001-s0002"])
            # Non-overlapping monotonic bounds after onset_lead shift
            self.assertLessEqual(spans[0].end_sample, spans[1].start_sample)

            # A third fresh instance reloads the self-healed files from disk without re-inferring
            k3 = _FixedPhonemeKokoro(
                lambda _t: "həlo",
                "bm_lewis",
                "b",
                speed=1.0,
                device="mlx",
                model=_CountingModel(),
                pack="p",
                cache_root=root,
            )
            k3.speak_aligned(items)
            self.assertEqual(infer_calls, 2)
            self.assertEqual(k3.hits, 1)

    def test_render_chapter_no_doubled_heading_to_subheading_pause(self):
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "demo"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                """
title = "Demo"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[pauses]
heading = 1.0
subheading = 0.8
paragraph = 0.5
section = 1.4
chapter_start = 0.5
chapter_end = 2.0

[[chapters]]
title = "Ch 1"
file = "01.md"
""",
                encoding="utf-8",
            )
            (bdir / "script" / "01.md").write_text(
                "# [p001-s0001] Chapter One.\n\n## [p001-s0002] Subheading.\n\n[p001-s0003] Body.\n",
                encoding="utf-8",
            )
            book = Book.load(bdir)
            lex = text_mod.Lexicon([], "b")

            class _StubTTS:
                def speak_aligned(self, items):
                    return np.zeros(2400, dtype=np.float32), [tts_mod.AlignedSpan(items[0][0], 0, 2400)]

            audio, aligned = render_mod.render_chapter(book, book.chapters[0], _StubTTS(), lex)
            # Heading ends at 500 + 100 = 600ms; subheading should start after 1.4s (section) at 2000ms, NOT 3000ms (1.0+1.4)!
            self.assertEqual(aligned[0]["start_ms"], 500)
            self.assertEqual(aligned[1]["start_ms"], 2000)

    def test_render_chapter_reports_intra_block_chunk_progress(self):
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "demo"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                '[[chapters]]\ntitle = "Part One"\nfile = "01.md"\n',
                encoding="utf-8",
            )
            # Single multi-sentence block that synthesizes across 4 chunks (total 40 chars)
            (bdir / "script" / "01.md").write_text(
                "[p001-s0001] Alpha one.\n[p001-s0002] Bravo two.\n"
                "[p001-s0003] Delta six.\n[p001-s0004] Gamma ten.\n",
                encoding="utf-8",
            )
            book = Book.load(bdir)
            lex = text_mod.Lexicon([], "b")

            class _MultiChunkTTS:
                def speak_aligned(self, items, on_chunk=None):
                    for idx in range(1, 5):
                        if on_chunk:
                            on_chunk(idx, 4)
                    return np.zeros(4800, dtype=np.float32), [
                        tts_mod.AlignedSpan(it[0], i * 1200, (i + 1) * 1200) for i, it in enumerate(items)
                    ]

            seen: list[tuple[int, int]] = []
            render_mod.render_chapter(book, book.chapters[0], _MultiChunkTTS(), lex, on_chunk=lambda d, t: seen.append((d, t)))
            # Must report progressive intra-block increments strictly before reaching 100%
            self.assertEqual(len(seen), 4)
            pcts = [int(d * 100 / t) for d, t in seen]
            self.assertEqual(pcts, [25, 50, 75, 100])

    def test_render_chapter_to_wav_matches_in_memory_and_cleans_up_on_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "demo"
            (bdir / "script").mkdir(parents=True)
            (bdir / "out" / "wav").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                '[[chapters]]\ntitle = "Ch 1"\nfile = "01.md"\n',
                encoding="utf-8",
            )
            (bdir / "script" / "01.md").write_text(
                "# [p001-s0001] Heading.\n\n[p001-s0002] Hot peak sentence.\n\n* * *\n\n[p001-s0003] Final sentence.\n",
                encoding="utf-8",
            )
            book = Book.load(bdir)
            lex = text_mod.Lexicon([], "b")

            class _HotTTS:
                def speak_aligned(self, items):
                    # Include >1.0 peak so soft_limit is exercised identically in streaming vs buffered paths
                    sig = np.linspace(-1.4, 1.4, 2400, dtype=np.float32)
                    return sig, [tts_mod.AlignedSpan(items[0][0], 0, 2400)]

            buf_audio, buf_aligned = render_mod.render_chapter(book, book.chapters[0], _HotTTS(), lex)
            ref_wav = bdir / "out" / "wav" / "ref.wav"
            render_mod._atomic_write_wav(ref_wav, buf_audio, tts_mod.SR)

            stream_wav = bdir / "out" / "wav" / "stream.wav"
            total_samples, stream_aligned = render_mod.render_chapter_to_wav(
                book, book.chapters[0], _HotTTS(), lex, stream_wav
            )

            self.assertEqual(total_samples, len(buf_audio))
            self.assertEqual(stream_aligned, buf_aligned)
            self.assertEqual(stream_wav.read_bytes(), ref_wav.read_bytes())

            # Error mid-chapter must not leave temp wav files behind or touch destination
            class _FailingTTS:
                def speak_aligned(self, items):
                    raise RuntimeError("boom mid-chapter")

            fail_wav = bdir / "out" / "wav" / "fail.wav"
            with self.assertRaises(RuntimeError):
                render_mod.render_chapter_to_wav(book, book.chapters[0], _FailingTTS(), lex, fail_wav)
            self.assertFalse(fail_wav.exists())
            self.assertEqual(list((bdir / "out" / "wav").glob("*.tmp.wav")), [])


class TestPackageReadaloudScanAndWorker(unittest.TestCase):
    def test_package_safe_name_sanitizes_traversal(self):
        self.assertEqual(book_mod.safe_name(".."), "book")
        self.assertEqual(book_mod.safe_name("..."), "book")
        self.assertEqual(book_mod.safe_name("a/b\\c"), "a-b-c")

    def test_readaloud_xxe_blocked_and_url_encoded_ncx(self):
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "enc-book"
            (bdir / "xhtml" / "OEBPS").mkdir(parents=True)
            (bdir / "out" / "audio").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Demo"\nauthor = "Author"\nvoice = "bm_lewis"\nlang = "b"\n\n'
                '[[chapters]]\ntitle = "Opening"\nfile = "01-ch1.md"\n',
                encoding="utf-8",
            )
            orig_epub = bdir / "original.epub"
            with zipfile.ZipFile(orig_epub, "w") as z:
                z.writestr("mimetype", "application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE package [<!ENTITY xxe "EXPANDED_SECRET">]>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>&xxe; Demo</dc:title></metadata>
  <manifest>
    <item id="ncx" href="Table%20of%20Contents.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx"><itemref idref="ch1"/></spine>
</package>""")
                z.writestr("OEBPS/Table of Contents.ncx", """<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE ncx [<!ENTITY xxe "EXPANDED_SECRET">]>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap><navPoint id="n1" playOrder="1"><navLabel><text>Opening &xxe;</text></navLabel><content src="ch1.xhtml"/></navPoint></navMap>
</ncx>""")
                z.writestr("OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello.</p></body></html>')
            (bdir / "xhtml" / "OEBPS" / "ch1.xhtml").write_text(
                '<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span id="p001-s0001">Hello.</span></p></body></html>',
                encoding="utf-8",
            )
            (bdir / "segments.json").write_text(json.dumps({
                "version": 1,
                "opf_path": "OEBPS/content.opf",
                "spine": [{"index": 0, "id": "ch1", "href": "OEBPS/ch1.xhtml"}],
                "segments": [{"id": "p001-s0001", "spine_index": 0, "spine_href": "OEBPS/ch1.xhtml"}],
            }), encoding="utf-8")
            (bdir / "out" / "audio" / "01-ch1.m4a").write_bytes(b"fake-m4a")
            (bdir / "out" / "alignment.json").write_text(json.dumps({
                "version": 1, "sample_rate": 24000, "voice": "bm_lewis", "lang": "b", "speed": 1.0,
                "chapters": [{
                    "index": 1, "title": "Opening", "file": "01-ch1.md", "stem": "01-ch1",
                    "audio": "audio/01-ch1.m4a", "duration_ms": 1000,
                    "segments": [{"id": "p001-s0001", "kind": "para", "start_ms": 0, "end_ms": 1000, "spine_index": 0, "spine_href": "OEBPS/ch1.xhtml"}],
                }],
            }), encoding="utf-8")

            book = Book.load(str(bdir))
            out_epub = ra_mod.package_readaloud(book)
            with zipfile.ZipFile(out_epub, "r") as z:
                opf_bytes = z.read("OEBPS/content.opf")
                opf_root = etree.fromstring(opf_bytes, parser=etree.XMLParser(resolve_entities=False, recover=True))
                nav_item = opf_root.find(".//{http://www.idpf.org/2007/opf}item[@properties='nav']")
                self.assertIsNotNone(nav_item)
                nav_bytes = z.read(f"OEBPS/{nav_item.get('href')}")
            self.assertIn(b"Opening", nav_bytes)
            self.assertNotIn(b"Section 1", nav_bytes)
            self.assertNotIn(b"EXPANDED_SECRET", nav_bytes)
            self.assertNotIn(b"EXPANDED_SECRET", opf_bytes)

    def test_scan_restores_fallback_on_exception(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            broken_dir = root / "broken"
            (broken_dir / "script").mkdir(parents=True)
            (broken_dir / "book.toml").write_text(
                'title = "Broken"\nvoice = "bm_lewis"\nlang = "b"\n[[chapters]]\ntitle = "Ch1"\nfile = "missing.md"\n',
                encoding="utf-8",
            )
            good_dir = root / "good"
            (good_dir / "script").mkdir(parents=True)
            (good_dir / "book.toml").write_text(
                'title = "Good"\nvoice = "bm_lewis"\nlang = "b"\n[[chapters]]\ntitle = "Ch1"\nfile = "01.md"\n',
                encoding="utf-8",
            )
            (good_dir / "script" / "01.md").write_text("[p001-s0001] Xyzzy arrived.\n", encoding="utf-8")

            fallback_calls: list[str] = []

            def orig_fallback(tk):
                fallback_calls.append(tk.text)
                return ("zˈɪzi", None)

            g2p_obj = types.SimpleNamespace(fallback=orig_fallback)

            class _FakeScanTTS:
                g2p_pipe = types.SimpleNamespace(g2p=g2p_obj)

                def phonemize(self, text: str):
                    toks = []
                    for word in text.replace(".", "").split():
                        if word == "Xyzzy":
                            ph, _ = self.g2p_pipe.g2p.fallback(types.SimpleNamespace(text=word))
                        else:
                            ph = "əɹˈIvd"
                        toks.append(types.SimpleNamespace(text=word, phonemes=ph))
                    return toks, [(text, "ph")]

            fake_tts = _FakeScanTTS()
            with self.assertRaises(FileNotFoundError):
                scan_mod.scan(Book.load(broken_dir), tts=fake_tts)
            self.assertIs(g2p_obj.fallback, orig_fallback)

            # Subsequent scan on the same TTS instance works cleanly with no leaked wrapper state
            with contextlib.redirect_stdout(io.StringIO()):
                summary = scan_mod.scan(Book.load(good_dir), tts=fake_tts)
            self.assertEqual(summary["unknown"], 1)
            self.assertEqual(fallback_calls, ["Xyzzy"])
            self.assertIs(g2p_obj.fallback, orig_fallback)

    def test_worker_say_with_unsaved_ipa_override_and_model_retained_on_error(self):
        captured_spoken: list[str] = []
        fail_synth = {"flag": False}

        class _FakeG2PPipe:
            def __init__(self, lang_code: str, repo_id: str = "", model: bool = False):
                self.lang_code = lang_code

            def g2p(self, text: str):
                captured_spoken.append(text)
                return text, [text]

            def en_tokenize(self, tokens):
                text = "".join(tokens)
                if not any(ch.isalnum() for ch in text):
                    return []
                ps = "nˈɪkləs" if "Nicklaus" in text else "həlˈQ"
                return [(text, ps, [])]

        class _FakeMLXModel:
            def __init__(self, repo_id: str = ""):
                self.device = "mlx"
                self.vocab = {c: i for i, c in enumerate(" nˈɪkləshQ")}

            def infer(self, ps: str, _pack, _speed: float):
                if fail_synth["flag"]:
                    raise RuntimeError("boom")
                return np.zeros(2400, dtype=np.float32), [1] * (len(ps) + 2)

        fake_kokoro = types.SimpleNamespace(KPipeline=_FakeG2PPipe)

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bdir = root / "books" / "demo"
            (bdir / "out").mkdir(parents=True)
            (bdir / "book.toml").write_text('title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n', encoding="utf-8")

            ov_wav = bdir / "out" / "ov.wav"
            with (
                mock.patch.dict(sys.modules, {"kokoro": fake_kokoro}),
                mock.patch.object(mlx_kokoro, "MLXKokoroModel", _FakeMLXModel),
                mock.patch.object(mlx_kokoro, "load_mlx_voice_pack", side_effect=lambda _p, v: f"pack:{v}"),
            ):
                pool = runtime_mod.ModelPool(device="mlx", cache_root=root / "cache")

                # 1. Unsaved IPA override applies inline Misaki phonemes and writes WAV
                in1 = io.StringIO(
                    json.dumps({
                        "id": 1,
                        "cmd": "say",
                        "book": "demo",
                        "text": "Jack Nicklaus putted.",
                        "override": {"word": "Nicklaus", "ipa": {"b": "ˈnɪkləs"}},
                        "out": str(ov_wav),
                    }) + "\n"
                    + json.dumps({"id": 2, "cmd": "say", "book": "demo", "text": "Hello", "speed": -1.0}) + "\n"
                )
                out1 = io.StringIO()
                with contextlib.redirect_stderr(io.StringIO()):
                    worker_mod.serve_stdio(in1, out1, pool=pool, books_dir=root / "books")
                tts_mod.flush_tts_cache_writes()

                # 2. Starting from an unloaded pool, a synthesis failure still retains the loaded model
                pool.release_tts()
                fail_synth["flag"] = True
                in2 = io.StringIO(
                    json.dumps({"id": 3, "cmd": "say", "book": "demo", "text": "Hello", "out": str(bdir / "out" / "err.wav")}) + "\n"
                    + json.dumps({"id": 4, "cmd": "ping"}) + "\n"
                )
                out2 = io.StringIO()
                with contextlib.redirect_stderr(io.StringIO()):
                    worker_mod.serve_stdio(in2, out2, pool=pool, books_dir=root / "books")

            msgs1 = {m["id"]: m for m in (json.loads(ln) for ln in out1.getvalue().splitlines()[1:])}
            self.assertTrue(msgs1[1]["ok"])
            self.assertEqual(msgs1[1]["data"]["duration_ms"], 100)
            self.assertTrue(ov_wav.exists())
            self.assertIn("[Nicklaus](/nˈɪkləs/)", captured_spoken[0])
            self.assertFalse(msgs1[2]["ok"])
            self.assertIn("speed", msgs1[2]["error"].lower())

            msgs2 = {m["id"]: m for m in (json.loads(ln) for ln in out2.getvalue().splitlines()[1:])}
            self.assertFalse(msgs2[3]["ok"])
            self.assertIn("boom", msgs2[3]["error"])
            self.assertTrue(msgs2[4]["data"]["model_loaded"])

    def test_async_cache_writer_in_place_soft_limit_and_lru_pruning(self):
        # 1. soft_limit(in_place=True) mutates caller's array without allocating a copy
        hot = np.array([-1.4, 0.3, 1.4], dtype=np.float32)
        out = tts_mod.soft_limit(hot, in_place=True)
        self.assertIs(out, hot)
        self.assertLess(float(np.max(np.abs(out))), 0.99)

        # 2. Async cache writer serves immediate pending hits and flushes atomically to disk
        fake_audio = np.ones(4800, dtype=np.float32) * 0.2
        fake_dur = [2, 2, 2]
        infer_calls = 0

        class _CountingModel:
            device = "mlx"
            vocab = {"h": 1, "ə": 2, "l": 3, "o": 4}

            def infer(self, _ps: str, _pack, _speed: float):
                nonlocal infer_calls
                infer_calls += 1
                return fake_audio, fake_dur

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            k = tts_mod.Kokoro(
                "bm_lewis",
                "b",
                speed=1.0,
                device="mlx",
                g2p_pipe=object(),
                model=_CountingModel(),
                pack="p",
                cache_root=root,
            )
            a1, d1 = k.synth_with_dur("həlo")
            a2, d2 = k.synth_with_dur("həlo")
            self.assertEqual(infer_calls, 1)
            self.assertEqual(k.hits, 1)
            self.assertEqual(len(a1), 4800)
            self.assertEqual(len(a2), 4800)
            self.assertEqual(d1, fake_dur)
            self.assertEqual(d2, fake_dur)
            tts_mod.flush_tts_cache_writes()
            self.assertEqual(len(list(root.rglob("*.flac"))), 1)
            self.assertEqual(len(list(root.rglob("*.dur.json"))), 1)

            # 3. LRU pruning keeps cache within max_bytes, evicts oldest pairs, preserves newest and reserved dirs
            (root / "hf").mkdir(exist_ok=True)
            hf_file = root / "hf" / "weights.bin"
            hf_file.write_bytes(b"W" * 50000)
            (root / "prep").mkdir(exist_ok=True)
            prep_file = root / "prep" / "ipa_dict.sqlite"
            prep_file.write_bytes(b"P" * 50000)

            shard = root / "am_puck" / "ab"
            shard.mkdir(parents=True)
            now = 1700000000.0
            for idx in range(5):
                fp = shard / f"00000{idx}.flac"
                dp = shard / f"00000{idx}.dur.json"
                fp.write_bytes(b"X" * 10000)
                dp.write_text("[1,2]", encoding="utf-8")
                os.utime(fp, (now + idx * 100, now + idx * 100))

            max_bytes = 30000
            with contextlib.redirect_stderr(io.StringIO()):
                stats = tts_mod.prune_tts_cache(root, max_bytes=max_bytes)
            self.assertGreater(stats["pruned_chunks"], 0)
            self.assertLessEqual(stats["remaining_bytes"], max_bytes)
            self.assertGreater(stats["remaining_bytes"], 0)
            self.assertFalse((shard / "000000.flac").exists())
            self.assertFalse((shard / "000000.dur.json").exists())
            self.assertTrue((shard / "000004.flac").exists())
            self.assertTrue((shard / "000004.dur.json").exists())
            self.assertTrue(hf_file.exists())
            self.assertTrue(prep_file.exists())


class TestPreLaunchSecurityPass5(unittest.TestCase):
    def test_readaloud_hostile_item_id_cannot_escape_and_drops_active_files(self):
        import subprocess
        from varrovox import readaloud as ra_mod
        from varrovox.xmlutil import inside_container

        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            books = tmp_p / "books"
            books.mkdir()
            ep = tmp_p / "hostile.epub"
            with zipfile.ZipFile(ep, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Hostile IDs</dc:title>
    <dc:creator>Test Author</dc:creator>
    <dc:identifier id="uid">urn:uuid:hostile-ids</dc:identifier>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="nav" href="nav.xht" media-type="application/xhtml+xml" properties="nav"/>
    <item id="../../../escape" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="/abs/path" href="ch2.xhtml" media-type="application/xhtml+xml"/>
    <item id="eviljs" href="evil.js" media-type="application/javascript"/>
    <item id="evilsvgz" href="pic.svgz" media-type="image/svg+xml"/>
    <item id="theme" href="theme.css" media-type="text/css"/>
  </manifest>
  <spine>
    <itemref idref="../../../escape"/>
    <itemref idref="/abs/path"/>
  </spine>
</package>""")
                z.writestr("OEBPS/nav.xht", """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><script>alert(1)</script><nav epub:type="toc"><ol>
  <li><a href="ch1.xhtml">One</a></li>
  <li><a href="ch2.xhtml">Two</a></li>
</ol></nav></body></html>""")
                z.writestr("OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>One</h1><p>First sentence here.</p></body></html>')
                z.writestr("OEBPS/ch2.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>Two</h1><p>Second sentence here.</p></body></html>')
                z.writestr("OEBPS/evil.js", b"alert('xss');")
                z.writestr("OEBPS/pic.svgz", b"\x1f\x8b\x08\x00fake")
                z.writestr(
                    "OEBPS/theme.css",
                    b'@\\69 mport "https://evil.test/a.css";\n'
                    b'body { background: u\\72 l("h\\74 tps://evil.test/b.png"); color: #222; }\n'
                    b'div { background-image: image-set("https://evil.test/c.png" 1x); }\n'
                    b'p { background: url("images/local.png"); }\n',
                )

            bdir = epub_mod.extract(ep, slug="hostile-ids", force=True, books_dir=books)
            book = Book.load(bdir)
            seg_doc = json.loads(book.segments_path.read_text(encoding="utf-8"))
            audio_dir = book.out / "audio"
            audio_dir.mkdir(parents=True, exist_ok=True)
            chapters_align = []
            for idx, ch in enumerate(book.chapters, 1):
                stem = Path(ch["file"]).stem
                m4a = audio_dir / f"{stem}.m4a"
                subprocess.run(
                    ["ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", "1.0", "-c:a", "aac", str(m4a)],
                    check=True,
                )
                spine_href = seg_doc["spine"][idx - 1]["href"]
                seg_id = next(s["id"] for s in seg_doc["segments"] if s["spine_href"] == spine_href)
                chapters_align.append({
                    "file": ch["file"],
                    "stem": stem,
                    "audio": f"audio/{stem}.m4a",
                    "duration_ms": 1000,
                    "segments": [{"id": seg_id, "spine_href": spine_href, "start_ms": 0, "end_ms": 900}],
                })
            book.alignment_path.write_text(json.dumps({"version": 2, "chapters": chapters_align}), encoding="utf-8")

            out_epub = ra_mod.package_readaloud(book)
            with zipfile.ZipFile(out_epub, "r") as zout:
                names = zout.namelist()
                for n in names:
                    self.assertTrue(inside_container(n), f"unsafe archive member: {n!r}")
                smils = [n for n in names if n.endswith(".smil")]
                self.assertEqual(sorted(smils), ["OEBPS/varrovox-smil/ch0001.smil", "OEBPS/varrovox-smil/ch0002.smil"])
                self.assertNotIn("OEBPS/evil.js", names)
                self.assertNotIn("OEBPS/pic.svgz", names)
                nav_text = zout.read("OEBPS/nav.xht").decode("utf-8")
                self.assertNotIn("<script", nav_text.lower())
                css_text = zout.read("OEBPS/theme.css").decode("utf-8")
                self.assertNotIn("evil.test", css_text)
                self.assertNotIn("@import", css_text.lower())
                self.assertIn("color: #222", css_text)
                self.assertIn('url("images/local.png")', css_text)

    def test_uri_pi_css_pause_zlib_and_worker_model_hardening(self):
        import zlib
        from varrovox import convert as conv_mod
        from varrovox import epub_build, segment as seg_mod, worker as worker_mod

        # Protocol-relative `/\` and root-relative `/...` URIs are rejected.
        self.assertEqual(epub_build.sanitize_uri("href", r"/\evil.example/x"), "")
        self.assertEqual(epub_build.sanitize_uri("src", r"/\evil.example/x.png"), "")
        self.assertEqual(epub_build.sanitize_uri("src", "/api/secret"), "")
        self.assertEqual(seg_mod._sanitize_relative_only_uri(r"/\evil.example/x"), "")
        self.assertEqual(seg_mod._sanitize_relative_only_uri("/api/secret"), "")
        self.assertEqual(seg_mod._sanitize_relative_only_uri("images/cover.png"), "images/cover.png")

        # Processing Instructions and external CSS @import/url() are stripped.
        dirty_svg = b'<svg xmlns="http://www.w3.org/2000/svg"><?xml-stylesheet href="https://evil.test/x.xsl"?><rect style="background:url(https://evil.test/p.png)"/></svg>'
        clean_svg = seg_mod.sanitize_svg(dirty_svg).decode("utf-8")
        self.assertNotIn("xml-stylesheet", clean_svg)
        self.assertNotIn("https://evil.test", clean_svg)

        dirty_xhtml = (
            b'<html xmlns="http://www.w3.org/1999/xhtml"><head><style>'
            b'/*ok*/<!-- split -->@import url("https://evil.test/a.css"); '
            b'@\\69 mport "https://evil.test/a2.css"; '
            b'body { background: url(https://evil.test/b.png); '
            b'border-image: u\\72 l("h\\74 tps://evil.test/b2.png"); '
            b'background-image: image-set("https://evil.test/c.png" 1x); '
            b'list-style-image: url("images/bullet.png"); '
            b'font-family: serif; }'
            b'</style></head><body><?pi evil?><p>Hello.</p></body></html>'
        )
        clean_xhtml = seg_mod.serialize_xhtml(seg_mod.parse_xhtml(dirty_xhtml)).decode("utf-8")
        self.assertNotIn("<?pi", clean_xhtml)
        self.assertNotIn("@import", clean_xhtml.lower())
        self.assertNotIn("evil.test", clean_xhtml)
        self.assertIn('url("images/bullet.png")', clean_xhtml)
        self.assertIn("font-family: serif", clean_xhtml)

        # Book.pause() and tts.silence() clamp hostile/non-finite values safely.
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "pbook"
            bdir.mkdir()
            (bdir / "book.toml").write_text(
                'title = "P"\nauthor = "A"\nvoice = "bm_lewis"\nlang = "b"\n'
                '[pauses]\nheading = 1e9\nparagraph = -5.0\nsection = nan\n',
                encoding="utf-8",
            )
            b = Book.load(bdir)
            self.assertEqual(b.pause("heading"), 30.0)
            self.assertEqual(b.pause("paragraph"), 0.0)
            self.assertEqual(b.pause("section"), float(book_mod.DEFAULT_PAUSES["section"]))
        self.assertEqual(len(tts_mod.silence(1e9)), 30 * tts_mod.SR)
        self.assertEqual(len(tts_mod.silence(float("nan"))), 0)
        self.assertEqual(len(tts_mod.silence(-3.0)), 0)

        # Bounded zlib proxy rejects decompression bombs.
        bomb = zlib.compress(b"A" * 2048)
        proxy = conv_mod._BoundedZlibProxy(max_bytes=512)
        with self.assertRaises(ValueError):
            proxy.decompress(bomb)
        self.assertEqual(proxy.decompress(zlib.compress(b"ok")), b"ok")

        # Worker model ID validation blocks traversal/flags.
        self.assertEqual(worker_mod._validate_model_id("facebook/wav2vec2-base-960h"), "facebook/wav2vec2-base-960h")
        for bad in ("../evil", "-flag", "https://evil.test/model", "a/b/c"):
            with self.assertRaises(ValueError):
                worker_mod._validate_model_id(bad)

    def test_failed_extract_leaves_no_orphan_dir_and_mlx_limit_rejects_non_finite(self):
        from varrovox import device as device_mod, epub as epub_mod

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            epub_path = root / "notoc.epub"
            books_dir = root / "books"
            books_dir.mkdir()
            with zipfile.ZipFile(epub_path, "w") as zf:
                zf.writestr("mimetype", "application/epub+zip")
                zf.writestr(
                    "META-INF/container.xml",
                    '<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                    '<rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>',
                )
                zf.writestr(
                    "content.opf",
                    '<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0">'
                    '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>No TOC Book</dc:title></metadata>'
                    '<manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest>'
                    '<spine><itemref idref="c1"/></spine></package>',
                )
                zf.writestr(
                    "ch1.xhtml",
                    '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello world.</p></body></html>',
                )
            with self.assertRaises(ValueError):
                epub_mod.extract(epub_path, books_dir=books_dir)
            self.assertEqual(list(books_dir.iterdir()), [])

        for bad_val in ("nan", "inf", "-inf", "-10"):
            with mock.patch.dict(os.environ, {"VARROVOX_MLX_CACHE_LIMIT_MB": bad_val}):
                self.assertIsNone(mlx_kokoro.configure_mlx_memory_limits())

        self.assertTrue(device_mod.is_fatal_accelerator_error("UR_RESULT_ERROR_OUT_OF_HOST_MEMORY"))
        self.assertTrue(device_mod.is_fatal_accelerator_error("[METAL] Command buffer execution failed"))
        self.assertFalse(device_mod.is_fatal_accelerator_error("plain syntax error"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
