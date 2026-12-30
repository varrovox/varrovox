"""Milestone 1 automated verification suite for Varrovox."""
from __future__ import annotations

import io
import json
import os
import posixpath
import shutil
import subprocess
import sys
import tempfile
import unittest
import urllib.parse
import zipfile
from collections import Counter
from contextlib import redirect_stderr
from pathlib import Path

from lxml import etree

from varrovox.book import Book, book_slug, toml_str
from varrovox.epub import Epub, extract
from varrovox.phonemes import ipa_to_misaki, restress, validate_misaki
from varrovox.readaloud import package_readaloud
from varrovox.render import render
from varrovox.scan import scan
from varrovox.segment import find_body, parse_xhtml, segment_xhtml, split_sentences
from varrovox.text import Lexicon, parse_script_blocks

ROOT = Path(__file__).resolve().parents[1]

NS = {
    "c": "urn:oasis:names:tc:opendocument:xmlns:container",
    "opf": "http://www.idpf.org/2007/opf",
    "smil": "http://www.w3.org/ns/SMIL",
    "epub": "http://www.idpf.org/2007/ops",
}


def parse_smil_ms(clock: str) -> int:
    h, m, rest = clock.split(":")
    s, ms = rest.split(".")
    return ((int(h) * 60 + int(m)) * 60 + int(s)) * 1000 + int(ms)


def assert_valid_readaloud_epub(tc: unittest.TestCase, epub_path: Path, min_smil_files: int = 1):
    """Strict structural & EPUB3 Media Overlays validator (Thorium / Readium / Storyteller invariants)."""
    tc.assertTrue(epub_path.exists(), f"Missing Readaloud EPUB: {epub_path}")
    with zipfile.ZipFile(epub_path) as z:
        infos = z.infolist()
        tc.assertEqual(infos[0].filename, "mimetype")
        tc.assertEqual(infos[0].compress_type, zipfile.ZIP_STORED)
        tc.assertEqual(z.read("mimetype"), b"application/epub+zip")
        names = set(z.namelist())

        container = etree.fromstring(z.read("META-INF/container.xml"))
        opf_path = container.find(".//c:rootfile", NS).get("full-path")
        opf_base = posixpath.dirname(opf_path)
        opf = etree.fromstring(z.read(opf_path))
        tc.assertEqual(opf.get("version"), "3.0")

        mods = opf.findall(".//opf:metadata/opf:meta[@property='dcterms:modified']", NS)
        tc.assertEqual(len(mods), 1)
        ac = opf.findall(".//opf:metadata/opf:meta[@property='media:active-class']", NS)
        tc.assertEqual(len(ac), 1)
        tc.assertEqual(ac[0].text, "-epub-media-overlay-active")

        manifest = {}
        nav_hrefs = []
        for item in opf.findall(".//opf:manifest/opf:item", NS):
            iid = item.get("id")
            href = posixpath.normpath(posixpath.join(opf_base, urllib.parse.unquote(item.get("href"))))
            tc.assertIn(href, names, f"Manifest file missing from zip: {href}")
            props = item.get("properties", "").split()
            manifest[iid] = (href, item.get("media-type"), props, item.get("media-overlay"))
            if "nav" in props:
                nav_hrefs.append(href)
            if item.get("media-type") == "audio/mp4":
                tc.assertEqual(z.getinfo(href).compress_type, zipfile.ZIP_STORED, f"Audio must be ZIP_STORED: {href}")

        tc.assertEqual(len(nav_hrefs), 1, f"Expected exactly 1 EPUB3 nav item, got {nav_hrefs}")
        nav_doc = etree.fromstring(z.read(nav_hrefs[0]), parser=etree.XMLParser(recover=False))
        # Verify EPUB3 nav <ol><li> direct <a> child rule (no <span> wrapping <a> inside <nav>)
        for nav_el in nav_doc.iter():
            if isinstance(nav_el.tag, str) and nav_el.tag.endswith("}nav"):
                for li in nav_el.iter():
                    if isinstance(li.tag, str) and li.tag.endswith("}li"):
                        for ch in li:
                            if isinstance(ch.tag, str) and ch.tag.endswith("}span") and ch.get("id", "").startswith("p"):
                                tc.fail(f"Nav <li> was wrongly wrapped with sentence <span> in {nav_hrefs[0]}")

        xhtml_ids: dict[str, set[str]] = {}
        for iid, (href, mt, props, mo) in manifest.items():
            if mt == "application/xhtml+xml":
                doc = etree.fromstring(z.read(href), parser=etree.XMLParser(recover=False))
                ids = [el.get("id") for el in doc.iter() if el.get("id")]
                dups = [k for k, v in Counter(ids).items() if v > 1]
                tc.assertEqual(dups, [], f"Duplicate IDs in {href}: {dups[:5]}")
                xhtml_ids[href] = set(ids)

        dur_metas = {
            m.get("refines"): m.text
            for m in opf.findall(".//opf:metadata/opf:meta[@property='media:duration']", NS)
        }
        smil_count = 0
        total_smil_ms = 0
        for iid, (href, mt, props, mo) in manifest.items():
            if not mo:
                continue
            smil_count += 1
            tc.assertIn(mo, manifest)
            smil_href, smil_mt, _, _ = manifest[mo]
            tc.assertEqual(smil_mt, "application/smil+xml")
            smil_doc = etree.fromstring(z.read(smil_href), parser=etree.XMLParser(recover=False))
            pars = smil_doc.findall(".//smil:par", NS)
            tc.assertGreater(len(pars), 0)
            smil_ms = 0
            prev_end = None
            prev_audio = None
            for par in pars:
                t_src = par.find("smil:text", NS).get("src")
                t_file, frag = t_src.split("#", 1)
                t_abs = posixpath.normpath(posixpath.join(posixpath.dirname(smil_href), urllib.parse.unquote(t_file)))
                tc.assertIn(t_abs, xhtml_ids, f"SMIL targets missing XHTML {t_abs}")
                tc.assertIn(frag, xhtml_ids[t_abs], f"SMIL targets missing fragment {t_abs}#{frag}")
                a_el = par.find("smil:audio", NS)
                a_abs = posixpath.normpath(
                    posixpath.join(posixpath.dirname(smil_href), urllib.parse.unquote(a_el.get("src")))
                )
                tc.assertIn(a_abs, names, f"SMIL targets missing audio {a_abs}")
                b_ms = parse_smil_ms(a_el.get("clipBegin"))
                e_ms = parse_smil_ms(a_el.get("clipEnd"))
                tc.assertLess(b_ms, e_ms)
                if prev_audio == a_abs and prev_end is not None:
                    tc.assertEqual(b_ms, prev_end, f"Non-contiguous SMIL gap in {smil_href}: {prev_end} != {b_ms}")
                prev_end, prev_audio = e_ms, a_abs
                smil_ms += (e_ms - b_ms)
            tc.assertIn(f"#{mo}", dur_metas)
            tc.assertEqual(parse_smil_ms(dur_metas[f"#{mo}"]), smil_ms)
            total_smil_ms += smil_ms

        tc.assertGreaterEqual(smil_count, min_smil_files)
        tc.assertIn(None, dur_metas)
        tc.assertEqual(parse_smil_ms(dur_metas[None]), total_smil_ms)


class TestPhonemesAndLexicon(unittest.TestCase):
    def test_ipa_to_misaki_uk_and_us(self):
        # ASCII g -> IPA ɡ, stress moves before vowel
        self.assertEqual(ipa_to_misaki("/ˈnɪkləs/", "b"), "nˈɪkləs")
        self.assertEqual(ipa_to_misaki("ˈgaɪbəgə", "b"), "ɡˈIbəɡə")
        self.assertEqual(ipa_to_misaki("ˈgaɪbɜːrgər", "a"), "ɡˈIbɜɹɡəɹ")
        # Affricates, diphthongs, dialect vowels, length stripping for US
        self.assertEqual(ipa_to_misaki("tʃeɪndʒ", "b"), "ʧAnʤ")
        self.assertEqual(ipa_to_misaki("ˈspɑːtiˌeɪts", "b"), "spˈɑːtiˌAts")
        self.assertEqual(ipa_to_misaki("ˈhoʊk", "a"), "hˈOk")
        self.assertEqual(ipa_to_misaki("ˈhəʊk", "b"), "hˈQk")
        self.assertEqual(ipa_to_misaki("ˈkæt", "b"), "kˈat")
        self.assertEqual(ipa_to_misaki("ˈkæt", "a"), "kˈæt")
        self.assertEqual(validate_misaki(ipa_to_misaki("ˈgaɪbəgə", "b"), "b"), [])
        self.assertEqual(validate_misaki(ipa_to_misaki("ˈgaɪbɜːrgər", "a"), "a"), [])

    def test_validate_catches_bad_chars(self):
        # ASCII g is missing from KModel.vocab and Misaki vocabs
        self.assertIn("g", validate_misaki("gˈIbəgə", "b"))
        # UK length mark and Q are invalid in US
        self.assertIn("ː", validate_misaki("pˈɔːdɹɪɡ", "a"))
        self.assertIn("Q", validate_misaki("hˈQk", "a"))

    def test_restress_safe_without_vowels(self):
        self.assertEqual(restress("ˈʃʃ"), "ˈʃʃ")
        self.assertEqual(restress("ˈspɑːt"), "spˈɑːt")

    def test_lexicon_dialect_resolution_and_existing_files(self):
        # Intentional read-only validation: bundled repository lexicons must parse & validate cleanly for UK ('b')
        buf = io.StringIO()
        with redirect_stderr(buf):
            lex = Lexicon(
                [ROOT / "lexicons/english.toml", ROOT / "lexicons/greek.toml"],
                "b",
            )
        self.assertEqual(buf.getvalue(), "", f"Unexpected warnings on existing lexicons: {buf.getvalue()}")
        self.assertGreater(len(lex.entries), 0)

        # Test dialect-keyed ipa, ph, respell priority
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / "custom.toml"
            p.write_text(
                """
[Miltiades]
ipa = { b = "mɪlˈtaɪədiːz", a = "mɪlˈtaɪədiːz" }
respell = "mil-TYE-uh-deez"

[FallbackOnly]
respell = "FAWL-bak"
""",
                encoding="utf-8",
            )
            lex_b = Lexicon([p], "b")
            lex_a = Lexicon([p], "a")
            self.assertEqual(lex_b.apply("Miltiades led."), "[Miltiades](/mɪltˈIədiːz/) led.")
            self.assertEqual(lex_a.apply("Miltiades led."), "[Miltiades](/mɪltˈIədiz/) led.")
            self.assertEqual(lex_b.apply("FallbackOnly works."), "FAWL-bak works.")


class TestSegmentation(unittest.TestCase):
    def test_sentence_splitter_edge_cases(self):
        cases = [
            ("Dr. Bob Rotella met Mr. Nicklaus at St. Andrews. They talked golf.", 2),
            ("Plutarch wrote in c. 120 AD (cf. Hdt. 1.5 and pp. 12–15). Prior to that, little is known.", 2),
            ("J. K. Rowling and John F. Kennedy were cited. Nor did I. He left early.", 3),
            ('“Wait!” he said. “Let’s go.” He walked away.', 3),
            ("I blew a three-footer… hmm, maybe left. Next hole was easier.", 2),
            ("He shot 3.14 strokes gained on the U.S. Tour. Great round!", 2),
            ("1. First rule of putting. 2. Second rule.", 2),
        ]
        for text, expected in cases:
            spans = split_sentences(text)
            sents = [text[a:b] for a, b in spans]
            self.assertEqual(len(sents), expected, f"Expected {expected} sentences for {text!r}, got {sents}")

    def test_dom_wrapping_preserves_markup_and_unique_ids(self):
        raw = b"""<span style="color:black"><?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head><title>Test</title></head>
<body>
  <nav epub:type="toc"><ol><li><a href="ch1.xhtml">Chapter 1</a></li></ol></nav>
  <p><a id="page_2"/><span id="outer" class="tx">First sentence in <em>italics</em>.<sup><a href="fn.xhtml#n1">1</a></sup> Second sentence has 2<sup>nd</sup> place and 10<sup>6</sup> meters.</span></p>
</body>
</html>"""
        tagged, blocks = segment_xhtml(raw, 3, "OEBPS/ch1.xhtml")
        root = etree.fromstring(tagged, parser=etree.XMLParser(recover=False))
        # No duplicate IDs (outer id must appear once, page_2 once)
        ids = [el.get("id") for el in root.iter() if el.get("id")]
        self.assertEqual(len(ids), len(set(ids)), f"Duplicate IDs: {ids}")
        self.assertIn("page_2", ids)
        self.assertIn("outer", ids)
        # Nav must be untouched
        nav_li = root.xpath(".//*[local-name()='nav']//*[local-name()='li']")[0]
        self.assertTrue(nav_li[0].tag.endswith("}a"))
        # Two spoken sentences, footnote `1` stripped, `2nd` and `106` preserved
        segs = [s for b in blocks for s in b.segments]
        self.assertEqual(len(segs), 2)
        self.assertEqual(segs[0].id, "p003-s0001")
        self.assertEqual(segs[0].spoken_text, "First sentence in *italics*.")
        self.assertEqual(segs[1].id, "p003-s0002")
        self.assertIn("2nd", segs[1].spoken_text)
        self.assertIn("106", segs[1].spoken_text)
        # Zero display text loss (footnote `1` still present in display XHTML)
        self.assertEqual(
            "".join(find_body(parse_xhtml(raw)).itertext()).split(),
            "".join(find_body(root).itertext()).split(),
        )

    def test_chapter_div_wrapper_not_collapsed_into_single_block(self):
        """Regression test for lxml ephemeral _Element proxy GC causing container <div>s
        (like Project Gutenberg's <div class="chapter">) to be misclassified as leaf blocks."""
        paras = "\n".join(
            f'<p>Paragraph {i} first sentence. Paragraph {i} <em id="em-{i}">second</em> sentence.</p>'
            for i in range(1, 201)
        )
        raw = f"""<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>PART ONE</title></head>
<body>
  <div class="chapter" id="pgepubid00003">
    <h2><a id="chap01"/>PART ONE</h2>
    <h3 id="pgepubid00004">Chapter 1</h3>
    {paras}
  </div>
</body>
</html>""".encode("utf-8")

        tagged, blocks = segment_xhtml(raw, 2, "OEBPS/ch1.xhtml")
        root = etree.fromstring(tagged, parser=etree.XMLParser(recover=False))

        # 2 headings + 200 paragraphs = 202 distinct blocks (never collapsed into 1 div block)
        self.assertEqual(len(blocks), 202)
        self.assertEqual(blocks[0].kind, "heading")
        self.assertEqual(blocks[1].kind, "heading")
        self.assertTrue(all(b.kind == "para" for b in blocks[2:]))

        # Sentence spans must sit strictly inside leaf blocks, never wrapping <p> or <h*>
        block_tags = {"p", "h1", "h2", "h3", "h4", "h5", "h6", "div"}
        for span in root.xpath(".//*[local-name()='span' and starts-with(@id, 'p002-s')]"):
            for child in span.iterdescendants():
                if isinstance(child.tag, str):
                    self.assertNotIn(child.tag.rsplit("}", 1)[-1].lower(), block_tags)


class TestScriptParsingAndLegacyCompat(unittest.TestCase):
    def test_id_tagged_and_inline_override_parsing(self):
        md = """<!-- source: ch04.xhtml -->

# [p004-s0001] Chapter Four.
# [p004-s0002] Crossing the Strait.

[p004-s0003] [Miltiades](/mɪltˈIədiːz/) addressed the council.
[p004-s0004] When you [read](/ɹˈiːd/) the chart, check the current.

---

# Dedication.

> [p004-s0005] Caption text.
"""
        blocks = parse_script_blocks(md)
        self.assertEqual([b.kind for b in blocks], ["heading", "para", "section", "heading", "para"])
        self.assertEqual([(l.seg_id, l.text) for l in blocks[0].lines], [
            ("p004-s0001", "Chapter Four."),
            ("p004-s0002", "Crossing the Strait."),
        ])
        self.assertEqual(blocks[1].lines[0].seg_id, "p004-s0003")
        self.assertTrue(blocks[1].lines[0].text.startswith("[Miltiades](/mɪltˈIədiːz/)"))
        self.assertIsNone(blocks[3].lines[0].seg_id)
        self.assertEqual(blocks[3].lines[0].text, "Dedication.")

    def test_legacy_untagged_script_and_book_compat(self):
        md = "# Foreword.\n\n[Miltiades](/mɪltˈIədiːz/) starts here.\nSecond wrapped line.\n"
        blocks = parse_script_blocks(md)
        self.assertEqual(len(blocks), 2)
        self.assertIsNone(blocks[1].lines[0].seg_id)
        self.assertEqual(blocks[1].lines[0].text, "[Miltiades](/mɪltˈIədiːz/) starts here. Second wrapped line.")

        with tempfile.TemporaryDirectory() as tmp:
            legacy_dir = Path(tmp) / "legacy-odyssey"
            (legacy_dir / "script").mkdir(parents=True)
            (legacy_dir / "book.toml").write_text(
                'title = "The Odyssey"\nauthor = "Homer"\nvoice = "bm_lewis"\nlang = "b"\n\n'
                '[[chapters]]\ntitle = "Book I"\nfile = "01-book-1.md"\n',
                encoding="utf-8",
            )
            (legacy_dir / "script" / "01-book-1.md").write_text("# Book I.\n\nSing in me, Muse.\n", encoding="utf-8")
            b = Book.load(str(legacy_dir))
            with self.assertRaises(RuntimeError) as cm:
                package_readaloud(b)
            self.assertIn("Re-extract", str(cm.exception))

    def test_clean_strips_scholarly_bracket_section_and_footnote_numbers(self):
        from varrovox.text import clean

        self.assertEqual(clean("[1] According to learned Persians."), "According to learned Persians.")
        self.assertEqual(clean("[113] ‘He sailed to Egypt.’[12]"), "‘He sailed to Egypt.’")
        self.assertEqual(clean("They arrived in Argos.[4]"), "They arrived in Argos.")
        # Never strip Misaki inline overrides or code-style array indices
        self.assertEqual(clean("[Putting](/pˈʌtɪŋ/) starts here."), "[Putting](/pˈʌtɪŋ/) starts here.")
        self.assertEqual(clean("Read arr[0] from memory."), "Read arr[0] from memory.")

    def test_toml_str_escapes_del_control_char(self):
        import tomllib

        raw = "Across the wine-dark\x7f-- sea\x00and\x1fharbor"
        encoded = f"description = {toml_str(raw)}\n"
        self.assertNotIn("\x7f", encoded)
        parsed = tomllib.loads(encoded)
        self.assertEqual(parsed["description"], raw)


class TestUntrustedEpubPaths(unittest.TestCase):
    """EPUBs are untrusted input: manifest hrefs and titles become on-disk paths."""

    def _write_epub(self, path: Path, title: str, extra_item: str = "", extra_ref: str = "", extra_files: dict | None = None):
        with zipfile.ZipFile(path, "w") as z:
            z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
            z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
            z.writestr("OEBPS/content.opf", f"""<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>{title}</dc:title><dc:language>en</dc:language></metadata>
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="ch1.html" media-type="application/xhtml+xml"/>
    {extra_item}
  </manifest>
  <spine toc="ncx"><itemref idref="ch1"/>{extra_ref}</spine>
</package>""")
            z.writestr("OEBPS/toc.ncx", """<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap><navPoint id="n1" playOrder="1"><navLabel><text>One</text></navLabel><content src="ch1.html"/></navPoint></navMap>
</ncx>""")
            page = '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello there.</p></body></html>'
            z.writestr("OEBPS/ch1.html", page)
            for name, data in (extra_files or {}).items():
                z.writestr(name, data)

    def test_manifest_href_cannot_escape_book_dir(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp).resolve()
            books = tmp / "books"
            books.mkdir()
            abs_target = tmp / "abs-evil.xhtml"
            epub_path = tmp / "evil.epub"
            page = '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Pwned.</p></body></html>'
            self._write_epub(
                epub_path, "Evil Book",
                extra_item=f'<item id="up" href="../../../../up-evil.xhtml" media-type="application/xhtml+xml"/>'
                           f'<item id="abs" href="{abs_target}" media-type="application/xhtml+xml"/>',
                extra_ref='<itemref idref="up"/><itemref idref="abs"/>',
                extra_files={"../../../up-evil.xhtml": page, str(abs_target): page},
            )
            self.assertEqual([posixpath.basename(h) for h in Epub(epub_path).spine], ["ch1.html"])
            book_dir = extract(epub_path, slug="evil", force=True, books_dir=books)
            self.assertTrue((book_dir / "xhtml" / "OEBPS" / "ch1.html").exists())
            outside = [p for p in tmp.rglob("*evil.xhtml")]
            self.assertEqual(outside, [], f"extract wrote outside the book dir: {outside}")

    def test_non_ascii_title_and_bad_slug_never_target_books_root(self):
        for title in ("三体", "Конец игры", "!!!"):
            self.assertRegex(book_slug(title), r"^book-[0-9a-f]{10}$")
        self.assertEqual(book_slug("Tiny Test Book"), "tiny-test-book")

        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp).resolve()
            books = tmp / "books"
            (books / "xhtml").mkdir(parents=True)  # would be rmtree'd if the slug were empty
            epub_path = tmp / "cjk.epub"
            self._write_epub(epub_path, "三体")
            book_dir = extract(epub_path, force=True, books_dir=books)
            self.assertEqual(book_dir.parent, books)
            self.assertTrue((books / "xhtml").is_dir())
            for bad in ("../escape", "a/b", ".."):
                with self.assertRaises(ValueError):
                    extract(epub_path, slug=bad, force=True, books_dir=books)
            self.assertFalse((tmp / "escape").exists())

    def test_untrusted_cover_rejects_script_and_retypes_valid_png(self):
        import io
        import tomllib
        from PIL import Image

        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp).resolve()
            books = tmp / "books"
            books.mkdir()

            # 1. JavaScript disguised as image/jpeg cover must never be written to disk.
            js_epub = tmp / "js-cover.epub"
            self._write_epub(
                js_epub,
                "JS Cover Book",
                extra_item='<item id="cover" href="pwn.js" media-type="image/jpeg" properties="cover-image"/>',
                extra_files={"OEBPS/pwn.js": b"alert(document.cookie);"},
            )
            b1 = extract(js_epub, slug="js-cover", force=True, books_dir=books)
            self.assertFalse((b1 / "cover.js").exists())
            self.assertEqual(tomllib.loads((b1 / "book.toml").read_text())["cover"], "")

            # 2. Valid PNG bytes declared with a misleading .js href must be saved with canonical .png extension.
            png_buf = io.BytesIO()
            Image.new("RGB", (8, 8), color=(40, 80, 120)).save(png_buf, format="PNG")
            png_epub = tmp / "png-cover.epub"
            self._write_epub(
                png_epub,
                "PNG Cover Book",
                extra_item='<item id="cover" href="cover.js" media-type="image/png" properties="cover-image"/>',
                extra_files={"OEBPS/cover.js": png_buf.getvalue()},
            )
            b2 = extract(png_epub, slug="png-cover", force=True, books_dir=books)
            self.assertFalse((b2 / "cover.js").exists())
            self.assertTrue((b2 / "cover.png").exists())
            self.assertEqual(tomllib.loads((b2 / "book.toml").read_text())["cover"], "cover.png")

    def test_segment_strips_script_tags_and_safe_zip_read_caps_size(self):
        from varrovox.xmlutil import safe_zip_read

        html_with_script = (
            b'<html xmlns="http://www.w3.org/1999/xhtml"><head>'
            b'<script src="/api/books/x/cover"></script>'
            b'<meta http-equiv="refresh" content="0;url=https://evil.example"/>'
            b'<base href="https://evil.example/"/>'
            b'</head>'
            b'<body>'
            b'<form method="POST" action="/api/books/sync"><button type="submit">Go</button></form>'
            b'<iframe src="/api/meta"></iframe>'
            b'<p onclick="alert(2)">Before.<script>alert(1)</script> '
            b'<a href="javascript:alert(3)">Bad</a> '
            b'<img src="data:image/png;base64,iVBORw0KGgo=" alt="ok"/> After.</p>'
            b'</body></html>'
        )
        tagged, blocks = segment_xhtml(html_with_script, 0, "ch1.xhtml")
        for forbidden in (b"<script", b"alert(1)", b"<form", b"<iframe", b"http-equiv", b"<base", b"onclick", b"javascript:"):
            self.assertNotIn(forbidden, tagged)
        self.assertIn(b"data:image/png;base64,", tagged)
        spoken = " ".join(seg.spoken_text for b in blocks for seg in b.segments)
        self.assertIn("Before.", spoken)
        self.assertIn("After.", spoken)

        # Audiobook sidecar cover extraction must reject non-image files (e.g. HTML/JS disguised as cover.jpg).
        from varrovox.audiobook import AudiobookProbe, extract_cover
        with tempfile.TemporaryDirectory() as tmp:
            tpath = Path(tmp)
            fake_cover = tpath / "cover.jpg"
            fake_cover.write_bytes(b"<html><script>alert(1)</script></html>")
            out_dir = tpath / "book"
            out_dir.mkdir()
            probe = AudiobookProbe(
                title="T", author="A", narrator="", year=None, genre="", description="",
                tracks=[], chapters=[], total_duration_ms=0, cover_path=fake_cover,
            )
            self.assertEqual(extract_cover(probe, out_dir), "")
            self.assertFalse((out_dir / "cover.jpg").exists())

        with tempfile.TemporaryDirectory() as tmp:
            zpath = Path(tmp) / "bomb.epub"
            with zipfile.ZipFile(zpath, "w", compression=zipfile.ZIP_DEFLATED) as zf:
                zf.writestr("big.xhtml", b"A" * 1024)
            with zipfile.ZipFile(zpath, "r") as zf:
                with self.assertRaises(ValueError):
                    safe_zip_read(zf, "big.xhtml", max_bytes=256)
                budget = [512]
                with self.assertRaises(ValueError):
                    safe_zip_read(zf, "big.xhtml", max_bytes=4096, budget=budget)

    def test_xhtml_allowlist_svg_smil_opf_path_and_strict_image_sniff(self):
        from varrovox.epub_build import media_type_for_bytes, sanitize_uri
        from varrovox.package import _concat_line, ffmeta
        from varrovox.xmlutil import TocNode, build_nav_xhtml, read_epub_package

        # 1. SVG SMIL tags, data:image/svg+xml, srcset, and root <script> are stripped.
        svg_html = (
            b'<html xmlns="http://www.w3.org/1999/xhtml"><body>'
            b'<svg xmlns="http://www.w3.org/2000/svg">'
            b'<a href="x"><set attributeName="href" to="javascript:alert(1)"/></a>'
            b'<foreignObject><div>hidden</div></foreignObject>'
            b'</svg>'
            b'<p><a href="data:image/svg+xml;base64,PHN2Zz4=">bad</a>'
            b'<img src="data:image/svg+xml;base64,PHN2Zz4=" srcset="evil.jpg 2x" alt="x"/>'
            b'<a href="\\\\evil.example/pwn">bslash</a> Safe text.</p>'
            b'</body></html>'
        )
        tagged, _ = segment_xhtml(svg_html, 0, "ch1.xhtml")
        for forbidden in (b"<set", b"javascript:", b"foreignObject", b"data:image/svg+xml", b"srcset", b"evil.example"):
            self.assertNotIn(forbidden, tagged)
        self.assertIn(b"Safe text.", tagged)

        root_script, _ = segment_xhtml(b"<script>alert(1)</script>", 0, "ch1.xhtml")
        self.assertNotIn(b"alert(1)", root_script)
        self.assertNotIn(b"<script", root_script)

        # 2. sanitize_uri rejects leading backslash protocol-relative URLs.
        self.assertEqual(sanitize_uri("href", r"\\evil.example/x"), "")
        self.assertEqual(sanitize_uri("src", r"\\evil.example/x.png"), "")

        # 3. media_type_for_bytes never trusts .jpg/.png filename extensions over magic bytes.
        self.assertEqual(media_type_for_bytes(b"<html>not an image</html>", "fake.jpg"), "application/octet-stream")
        self.assertEqual(media_type_for_bytes(b"\xff\xd8\xff\xe0rest", "anything.bin"), "image/jpeg")

        # 4. read_epub_package rejects escaping opf_path; build_nav_xhtml drops javascript:/escaping hrefs.
        with tempfile.TemporaryDirectory() as tmp:
            bad_epub = Path(tmp) / "bad-opf.epub"
            with zipfile.ZipFile(bad_epub, "w") as zf:
                zf.writestr(
                    "META-INF/container.xml",
                    '<?xml version="1.0"?><container version="1.0" '
                    'xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                    '<rootfiles><rootfile full-path="../escape.opf" media-type="application/oebps-package+xml"/></rootfiles>'
                    '</container>',
                )
                zf.writestr("../escape.opf", "<package/>")
            with zipfile.ZipFile(bad_epub, "r") as zf:
                with self.assertRaises(ValueError):
                    read_epub_package(zf)

        nav = build_nav_xhtml("T", [
            TocNode(title="Bad JS", href="javascript:alert(1)"),
            TocNode(title="Bad Esc", href="../../etc/passwd"),
            TocNode(title="Good", href="OEBPS/ch1.xhtml"),
        ], nav_zip_path="OEBPS/nav.xhtml")
        self.assertNotIn(b"javascript:", nav)
        self.assertNotIn(b"etc/passwd", nav)
        self.assertIn(b"ch1.xhtml", nav)

        # 5. ffmpeg concat & metadata escaping harden against newline/CR injection.
        self.assertEqual(ffmeta("a\r\nb=c"), "a\\\nb\\=c")
        with self.assertRaises(ValueError):
            _concat_line(Path("/tmp/bad\nfile 'http://evil'"))

        # 6. Book path helpers reject escaping chapter scripts and lexicon names.
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "demo"
            (bdir / "script").mkdir(parents=True)
            b = Book(dir=bdir, meta={"title": "Demo", "lexicons": ["../evil"], "chapters": [{"file": "../secret.txt"}]})
            with self.assertRaises(ValueError):
                b.script(b.chapters[0])
            with self.assertRaises(ValueError):
                b.lexicon_paths(Path(tmp) / "lexicons")

    def test_xhtml_control_chars_empty_svg_namespace_zip_entries_and_slug_bounds(self):
        from lxml import etree

        from varrovox.book import book_slug, chapter_slug_stem, safe_name
        from varrovox.readaloud import package_readaloud
        from varrovox.segment import parse_xhtml, sanitize_svg
        from varrovox.xmlutil import MAX_ZIP_ENTRIES, read_epub_package

        # 1. Control chars in HTML attributes never cause parse_xhtml to fail open or preserve <script>.
        ctrl_html = b'<html xmlns="http://www.w3.org/1999/xhtml"><body a="\x01"><script>alert(1)</script><p>Hi</p></body></html>'
        sanitized = etree.tostring(parse_xhtml(ctrl_html))
        self.assertNotIn(b"<script", sanitized)
        self.assertIn(b"Hi", sanitized)

        # 2. Empty and comment-only XHTML do not crash with etree.ParserError.
        for empty_doc in (b"", b"   \n ", b"<!-- only comment -->"):
            out = etree.tostring(parse_xhtml(empty_doc))
            self.assertIn(b"<body", out)

        # 3. Non-anchor hrefs reject external http(s):// while <a href="https://..."> stays allowed.
        ext_href = (
            b'<html xmlns="http://www.w3.org/1999/xhtml"><head>'
            b'<link rel="stylesheet" href="https://tracker.example/x.css"/>'
            b'<link rel="stylesheet" href="styles/book.css"/>'
            b'</head><body><a href="https://example.org">ok</a></body></html>'
        )
        out_href = etree.tostring(parse_xhtml(ext_href))
        self.assertNotIn(b"tracker.example", out_href)
        self.assertIn(b"styles/book.css", out_href)
        self.assertIn(b"https://example.org", out_href)

        # 4. sanitize_svg preserves http://www.w3.org/2000/svg namespace while stripping scripts/external refs.
        svg_in = (
            b'<svg viewBox="0 0 10 10"><script>alert(1)</script>'
            b'<image href="https://tracker.example/p.png"/><path d="M0 0 L10 10" onclick="evil()"/></svg>'
        )
        svg_out = sanitize_svg(svg_in)
        self.assertIn(b"http://www.w3.org/2000/svg", svg_out)
        self.assertNotIn(b"http://www.w3.org/1999/xhtml", svg_out)
        self.assertNotIn(b"<script", svg_out)
        self.assertNotIn(b"tracker.example", svg_out)
        self.assertNotIn(b"onclick", svg_out)

        # 5. Slug and filename helpers bound lengths cleanly so verbose titles never trigger ENAMETOOLONG.
        long_title = "A Very Long Historical Treatise " * 25
        self.assertLessEqual(len(book_slug(long_title)), 80)
        self.assertLessEqual(len(safe_name(long_title).encode("utf-8")), 200)
        used: set[str] = set()
        stem = chapter_slug_stem(1, long_title, used)
        self.assertLessEqual(len(stem), 90)

        # 6. read_epub_package enforces MAX_ZIP_ENTRIES.
        class _FakeZip:
            def infolist(self):
                return [object()] * (MAX_ZIP_ENTRIES + 1)

        with self.assertRaises(ValueError):
            read_epub_package(_FakeZip())

        # 7. package_readaloud fails closed on broken SVG, sanitizes control-char HTML, and normalizes ./ paths.
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_p = tmp_p / "tricky.epub"
            with zipfile.ZipFile(epub_p, "w") as zf:
                zf.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                zf.writestr(
                    "META-INF/container.xml",
                    '<?xml version="1.0"?><container version="1.0" '
                    'xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                    '<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>'
                    '</container>',
                )
                zf.writestr(
                    "OEBPS/content.opf",
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">'
                    '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Tricky</dc:title><dc:identifier id="uid">id1</dc:identifier></metadata>'
                    '<manifest>'
                    '<item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>'
                    '<item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>'
                    '</manifest>'
                    '<spine><itemref idref="c1"/></spine></package>',
                )
                zf.writestr(
                    "OEBPS/nav.xhtml",
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">'
                    '<body><nav epub:type="toc"><ol><li><a href="ch1.xhtml">Chapter 1</a></li></ol></nav></body></html>',
                )
                zf.writestr("OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello world.</p></body></html>')
                zf.writestr("./OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><script>dup()</script></body></html>')
                zf.writestr("OEBPS/extra.html", b'<html xmlns="http://www.w3.org/1999/xhtml"><body a="\x01"><script>alert(1)</script><p>Extra</p></body></html>')
                zf.writestr("OEBPS/good.svg", b'<svg xmlns="http://www.w3.org/2000/svg"><script>x()</script><rect width="1" height="1"/></svg>')
                zf.writestr("OEBPS/broken.svg", b'<svg><script>alert(1)</script>')
            books_dir = tmp_p / "books"
            extract(epub_p, slug="tricky", force=True, books_dir=books_dir)
            b = Book.load("tricky", books_dir=books_dir)
            # Minimal valid alignment + dummy m4a file for packaging test
            ch_stem = Path(b.chapters[0]["file"]).stem
            (b.out / "audio").mkdir(parents=True, exist_ok=True)
            (b.out / "audio" / f"{ch_stem}.m4a").write_bytes(b"ftypM4A ")
            seg_data = json.loads(b.segments_path.read_text(encoding="utf-8"))
            first_seg = seg_data["segments"][0]
            b.alignment_path.write_text(json.dumps({
                "version": 1,
                "chapters": [{
                    "index": 1,
                    "title": b.chapters[0]["title"],
                    "file": b.chapters[0]["file"],
                    "audio": f"audio/{ch_stem}.m4a",
                    "duration_ms": 1000,
                    "segments": [{
                        "id": first_seg["id"],
                        "spine_href": first_seg["spine_href"],
                        "start_ms": 0,
                        "end_ms": 1000,
                    }],
                }],
            }), encoding="utf-8")
            ra = package_readaloud(b)
            with zipfile.ZipFile(ra, "r") as zout:
                names = zout.namelist()
                self.assertNotIn("./OEBPS/ch1.xhtml", names)
                self.assertNotIn("OEBPS/broken.svg", names)
                self.assertNotIn(b"<script", zout.read("OEBPS/extra.html"))
                good_svg = zout.read("OEBPS/good.svg")
                self.assertIn(b"http://www.w3.org/2000/svg", good_svg)
                self.assertNotIn(b"<script", good_svg)

    def test_pass7_css_continuations_svg_attrs_lexicon_apostrophe_toml_and_bombs(self):
        import tomllib
        import zlib
        from unittest import mock

        from varrovox import audiobook as ab_mod
        from varrovox.convert import _bounded_kindleunpack_zlib
        from varrovox.pdf_import import _bounded_pdfminer_decode
        from varrovox.segment import _sanitize_css_text, parse_xhtml, sanitize_svg
        from varrovox.text import Lexicon

        # 1. CSS line continuations inside @import and image-set() must not bypass sanitizer.
        css_attack = '@import "\\\nhttps://evil.example/a.css"; .x { background: image-set("\\\nhttps://evil.example/t.png" 1x); }'
        sanitized_css = _sanitize_css_text(css_attack)
        self.assertNotIn("evil.example", sanitized_css)
        self.assertNotIn("@import", sanitized_css.lower())

        # 2. SVG URL presentation attrs, <link imagesrcset>, xml:base, and <animateColor> are neutralized.
        svg_raw = (
            b'<svg xmlns="http://www.w3.org/2000/svg" xml:base="https://evil.example/">'
            b'<animateColor attributeName="fill" values="red;blue"/>'
            b'<rect fill="url(https://evil.example/p.svg#g)" filter="url(#local)" width="1" height="1"/>'
            b'</svg>'
        )
        svg_out = sanitize_svg(svg_raw).decode("utf-8")
        self.assertNotIn("evil.example", svg_out)
        self.assertNotIn("animateColor", svg_out)
        self.assertNotIn("xml:base", svg_out)
        self.assertIn("url(#local)", svg_out)

        xhtml_raw = (
            b'<html xmlns="http://www.w3.org/1999/xhtml" xml:base="https://evil.example/">'
            b'<head><link rel="preload" as="image" imagesrcset="https://evil.example/px.png 1x"/></head>'
            b'<body><p>Hello.</p></body></html>'
        )
        xhtml_out = etree.tostring(parse_xhtml(xhtml_raw), encoding="unicode")
        self.assertNotIn("evil.example", xhtml_out)
        self.assertNotIn("imagesrcset", xhtml_out)

        # 3. Straight-apostrophe lexicon entries match both straight and curly apostrophes without KeyError.
        with tempfile.TemporaryDirectory() as tmp:
            lex_path = Path(tmp) / "lexicon.toml"
            lex_path.write_text(
                'lang = "a"\n'
                '["O\'Neill"]\n'
                'say = "Oh Neel"\n'
                '[BadNum]\n'
                'ph = { a = 123 }\n'
                'say = 456\n',
                encoding="utf-8",
            )
            lex = Lexicon([lex_path], "a")
            self.assertIn("Oh Neel", lex.apply("Meet O'Neill and O’Neill."))
            self.assertEqual(lex.apply("Literal O']Neill stays safe."), "Literal O']Neill stays safe.")

            # 4. Lazy extraction with force=False and pre-existing empty voice / [pauses] stays valid TOML.
            epub_p = Path(tmp) / "src.epub"
            with zipfile.ZipFile(epub_p, "w") as zf:
                zf.writestr("mimetype", "application/epub+zip")
                zf.writestr(
                    "META-INF/container.xml",
                    '<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                    '<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>',
                )
                zf.writestr(
                    "OEBPS/content.opf",
                    '<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">'
                    '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Lazy</dc:title><dc:identifier id="uid">1</dc:identifier></metadata>'
                    '<manifest>'
                    '<item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>'
                    '<item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>'
                    '</manifest>'
                    '<spine><itemref idref="c1"/></spine></package>',
                )
                zf.writestr(
                    "OEBPS/nav.xhtml",
                    '<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">'
                    '<body><nav epub:type="toc"><ol><li><a href="ch1.xhtml">Chapter 1</a></li></ol></nav></body></html>',
                )
                zf.writestr("OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Body text.</p></body></html>')

            books_dir = Path(tmp) / "books"
            bdir = books_dir / "lazy-book"
            bdir.mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Lazy"\nauthor = "Author"\nvoice = ""\nlang = ""\nchapters = []\n\n[pauses]\n',
                encoding="utf-8",
            )
            extract(epub_p, slug="lazy-book", force=False, copy_epub=False, books_dir=books_dir)
            parsed = tomllib.loads((bdir / "book.toml").read_text(encoding="utf-8"))
            self.assertTrue(parsed.get("voice"))
            self.assertTrue(parsed.get("source_epub"))
            self.assertEqual(len(parsed.get("chapters") or []), 1)

        # 5. probe_track tolerates ffprobe "N/A" strings for duration/bit_rate/sample_rate.
        fake_probe = json.dumps({
            "format": {"duration": "N/A", "bit_rate": "N/A"},
            "streams": [{"codec_type": "audio", "codec_name": "opus", "duration": "12.5", "sample_rate": "N/A", "channels": 2, "bit_rate": "N/A"}],
            "chapters": [],
        })
        with mock.patch("subprocess.run", return_value=mock.Mock(returncode=0, stdout=fake_probe, stderr="")):
            tr = ab_mod.probe_track(Path("/tmp/demo.opus"))
            self.assertEqual(tr.duration_ms, 12500)
            self.assertEqual(tr.bit_rate, 0)
            self.assertEqual(tr.sample_rate, 0)
            self.assertEqual(tr.channels, 2)

        # 6. Bounded PDF FlateDecode rejects decompression bombs before allocating unbounded RAM.
        import pdfminer.pdftypes as pt

        bomb = zlib.compress(b"A" * (2 * 1024 * 1024))
        with _bounded_pdfminer_decode(max_stream=64 * 1024, max_total=64 * 1024):
            with self.assertRaises(ValueError):
                pt.zlib.decompress(bomb)

        # 7. Bounded MOBI HUFF/CDIC rejects cyclic dictionary references cleanly.
        import mobi.mobi_uncompress as mu

        with _bounded_kindleunpack_zlib():
            reader = mu.HuffcdicReader.__new__(mu.HuffcdicReader)
            reader.dict1 = [(1, 1, 1 << 31)] * 256
            reader.mincode = [0] * 33
            reader.maxcode = [1 << 31] * 33
            reader.dictionary = [(b"\x00", 0)]
            with self.assertRaises(ValueError):
                reader.unpack(b"\x00")


class TestRealEpubEndToEnd(unittest.TestCase):
    def test_epub2_multi_spine_and_epub3_readaloud_builds(self):
        if not shutil.which("ffmpeg") or not shutil.which("ffprobe"):
            self.skipTest("ffmpeg/ffprobe not available")

        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp).resolve()
            books_dir = tmp_path / "books"
            books_dir.mkdir()
            env = {**os.environ, "VARROVOX_BOOKS_DIR": str(books_dir)}

            # 1. EPUB 2 with multi-spine chapter (ch 1 Foreword + ch 3 Intro spanning 2 spine files)
            epub2_path = tmp_path / "multi-spine.epub"
            with zipfile.ZipFile(epub2_path, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Classical Inquiries</dc:title>
    <dc:creator>Herodotus</dc:creator>
    <dc:language>en</dc:language>
    <dc:identifier id="uid">urn:uuid:11111111-2222-3333-4444-555555555555</dc:identifier>
  </metadata>
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="fw" href="foreword.html" media-type="application/xhtml+xml"/>
    <item id="pf" href="preface.html" media-type="application/xhtml+xml"/>
    <item id="in1" href="intro1.html" media-type="application/xhtml+xml"/>
    <item id="in2" href="intro2.html" media-type="application/xhtml+xml"/>
    <item id="c1" href="ch1.html" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="fw"/>
    <itemref idref="pf"/>
    <itemref idref="in1"/>
    <itemref idref="in2"/>
    <itemref idref="c1"/>
  </spine>
</package>""")
                z.writestr("OEBPS/toc.ncx", """<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap>
    <navPoint id="n1" playOrder="1"><navLabel><text>Foreword</text></navLabel><content src="foreword.html"/></navPoint>
    <navPoint id="n2" playOrder="2"><navLabel><text>Preface</text></navLabel><content src="preface.html"/></navPoint>
    <navPoint id="n3" playOrder="3"><navLabel><text>Introduction</text></navLabel><content src="intro1.html"/></navPoint>
    <navPoint id="n4" playOrder="4"><navLabel><text>Chapter 1</text></navLabel><content src="ch1.html"/></navPoint>
  </navMap>
</ncx>""")
                for fname, heading, body in [
                    ("foreword.html", "Foreword", "This inquiry preserves the memory of ancient deeds."),
                    ("preface.html", "Preface", "Many cities rose and fell across the sea."),
                    ("intro1.html", "Introduction", "First came the voyages along the Ionian coast."),
                    ("intro2.html", "Continued", "Then ambassadors arrived at Sardis before winter."),
                    ("ch1.html", "Chapter 1", "Croesus ruled Lydia west of the river Halys."),
                ]:
                    z.writestr(
                        f"OEBPS/{fname}",
                        f'<html xmlns="http://www.w3.org/1999/xhtml"><head><title>{heading}</title></head>'
                        f"<body><h1>{heading}</h1><p>{body}</p></body></html>",
                    )

            # 2. Native EPUB 3.0 (flattened Parts TOC, existing nav.xhtml, footnotes, ISBN-13)
            epub3_path = tmp_path / "parts-epub3.epub"
            with zipfile.ZipFile(epub3_path, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Peloponnesian Chronicles</dc:title>
    <dc:creator>Thucydides</dc:creator>
    <dc:language>en</dc:language>
    <dc:identifier id="uid">urn:isbn:978-0-14-044908-2</dc:identifier>
    <meta property="dcterms:modified">2024-01-01T00:00:00Z</meta>
  </metadata>
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
    <item id="c3" href="ch3.xhtml" media-type="application/xhtml+xml"/>
    <item id="c4" href="ch4.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="c1"/>
    <itemref idref="c2"/>
    <itemref idref="c3"/>
    <itemref idref="c4"/>
  </spine>
</package>""")
                z.writestr("OEBPS/nav.xhtml", """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head><title>Contents</title></head>
<body>
  <nav epub:type="toc" id="toc">
    <h1>Contents</h1>
    <ol>
      <li><span>Part I: Origins</span>
        <ol>
          <li><a href="ch1.xhtml">Chapter 1: Corcyra</a></li>
          <li><a href="ch2.xhtml">Chapter 2: Potidaea</a></li>
        </ol>
      </li>
      <li><span>Part II: The Archidamian War</span>
        <ol>
          <li><a href="ch3.xhtml">Chapter 3: Plataea</a></li>
          <li><a href="ch4.xhtml">Chapter 4: Mytilene</a></li>
        </ol>
      </li>
    </ol>
  </nav>
</body></html>""")
                for idx, (title, sentence) in enumerate([
                    ("Chapter 1: Corcyra", "The ships sailed at dawn.<sup><a href=\"#fn1\">1</a></sup>"),
                    ("Chapter 2: Potidaea", "Envoys debated before the assembly in Sparta."),
                    ("Chapter 3: Plataea", "Watchmen lit beacons along the ridge."),
                    ("Chapter 4: Mytilene", "Messengers rowed through the night without stopping."),
                ], 1):
                    z.writestr(
                        f"OEBPS/ch{idx}.xhtml",
                        f'<html xmlns="http://www.w3.org/1999/xhtml"><head><title>{title}</title></head>'
                        f"<body><h1>{title}</h1><p>{sentence}</p></body></html>",
                    )

            slug1 = "_test-m1-epub2"
            extract(epub2_path, slug=slug1, force=True, books_dir=books_dir)
            book = Book.load(slug1, books_dir=books_dir)
            self.assertTrue(book.original_epub.exists())
            self.assertTrue(book.segments_path.exists())
            # Inject a fake unknown ID to confirm scan.json flags it, then restore
            ch1_path = book.script(book.chapters[0])
            orig_ch1 = ch1_path.read_text(encoding="utf-8")
            ch1_path.write_text(orig_ch1 + "\n[p999-s9999] Bogus line.\n", encoding="utf-8")
            buf = io.StringIO()
            with redirect_stderr(buf):
                scan(book)
            sdata = json.loads(book.scan_json_path.read_text(encoding="utf-8"))
            self.assertTrue(any(x["id"] == "p999-s9999" for x in sdata["id_issues"]))
            ch1_path.write_text(orig_ch1, encoding="utf-8")

            # Render ch 1 (Foreword) & ch 3 (multi-spine Introduction) via CLI --json to test pure NDJSON stdout
            proc = subprocess.run(
                [sys.executable, "-m", "varrovox.cli", "build", slug1, "--only", "1,3", "--readaloud", "--json"],
                cwd=ROOT, env=env, capture_output=True, text=True, check=True,
            )
            events = [json.loads(line) for line in proc.stdout.strip().splitlines()]
            self.assertTrue(any(e["event"] == "render_done" for e in events))
            pkg_ev = next(e for e in events if e["event"] == "package_done" and e["format"] == "readaloud")
            assert_valid_readaloud_epub(self, Path(pkg_ev["path"]), min_smil_files=3)

            slug2 = "_test-m1-epub3"
            extract(epub3_path, slug=slug2, force=True, books_dir=books_dir)
            book3 = Book.load(slug2, books_dir=books_dir)
            self.assertEqual(len(book3.chapters), 4, "EPUB3 Parts should be flattened into chapters")
            self.assertEqual(book3.meta["isbn"], "9780140449082")
            render(book3, only={1, 2})
            ra_path = package_readaloud(book3)
            assert_valid_readaloud_epub(self, ra_path, min_smil_files=2)


class TestSyntheticFullPipeline(unittest.TestCase):
    """Fast self-contained test exercising extract -> scan -> render -> package (M4B + MP3 + Readaloud)."""

    def test_full_m4b_mp3_readaloud_pipeline(self):
        if not shutil.which("ffmpeg") or not shutil.which("ffprobe"):
            self.skipTest("ffmpeg/ffprobe not available")

        slug = "_test-m1-synth"
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp).resolve()
            books_dir = tmp_path / "books"
            books_dir.mkdir()
            env = {**os.environ, "VARROVOX_BOOKS_DIR": str(books_dir)}

            epub_path = tmp_path / "tiny.epub"
            with zipfile.ZipFile(epub_path, "w") as z:
                z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr("META-INF/container.xml", """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""")
                z.writestr("OEBPS/content.opf", """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Tiny Test Book</dc:title>
    <dc:creator>Test Author</dc:creator>
    <dc:language>en</dc:language>
    <dc:identifier id="uid">urn:isbn:978-0-123456-78-9</dc:identifier>
    <dc:date>2024</dc:date>
  </metadata>
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="Chapter%201.html" media-type="application/xhtml+xml"/>
    <item id="ch2" href="Chapter%202.html" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="ch1"/>
    <itemref idref="ch2"/>
  </spine>
</package>""")
                z.writestr("OEBPS/toc.ncx", """<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap>
    <navPoint id="n1" playOrder="1"><navLabel><text>Chapter 1: Start</text></navLabel><content src="Chapter%201.html"/></navPoint>
    <navPoint id="n2" playOrder="2"><navLabel><text>Chapter 2: Finish</text></navLabel><content src="Chapter%202.html"/></navPoint>
  </navMap>
</ncx>""")
                z.writestr("OEBPS/Chapter 1.html", """<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Ch 1</title></head><body>
  <h1>Chapter 1</h1>
  <p>Good seamanship&nbsp;comes from calm preparation.<sup><a href="#fn1">1</a></sup> Miltiades agreed.</p>
  <p>Skip this line in narration.</p>
</body></html>""")
                z.writestr("OEBPS/Chapter 2.html", """<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Ch 2</title></head><body>
  <h1>Chapter 2</h1>
  <p>When you read a chart, check the tide. Then steer steadily.</p>
</body></html>""")

            extract(epub_path, slug=slug, force=True, books_dir=books_dir)
            book = Book.load(slug, books_dir=books_dir)
            self.assertEqual(book.meta["isbn"], "9780123456789")
            # Edit ch 1: add spoken-only intro, drop the "Skip this line" sentence
            ch1_p = book.script(book.chapters[0])
            lines = [ln for ln in ch1_p.read_text(encoding="utf-8").splitlines() if "Skip this line" not in ln]
            ch1_p.write_text("# Spoken Intro.\n\n" + "\n".join(lines) + "\n", encoding="utf-8")

            # Build all three formats (M4B + MP3 + Readaloud EPUB3) with --json strictly inside temp books_dir
            proc = subprocess.run(
                [sys.executable, "-m", "varrovox.cli", "build", slug, "--mp3", "--readaloud", "--json"],
                cwd=ROOT, env=env, capture_output=True, text=True, check=True,
            )
            events = [json.loads(line) for line in proc.stdout.strip().splitlines()]
            formats = {e["format"]: Path(e["path"]) for e in events if e["event"] == "package_done"}
            self.assertEqual(set(formats), {"m4b", "mp3", "readaloud"})
            self.assertTrue(formats["m4b"].exists() and formats["m4b"].stat().st_size > 1000)
            self.assertEqual(len(list(formats["mp3"].glob("*.mp3"))), 2)
            assert_valid_readaloud_epub(self, formats["readaloud"], min_smil_files=2)


if __name__ == "__main__":
    unittest.main(verbosity=2)
