"""Unit and integration tests for multi-format ebook, document, and PDF -> EPUB3 conversion."""
from __future__ import annotations

import base64
import io
import struct
import tempfile
import tomllib
import unittest
from pathlib import Path
from unittest import mock

from PIL import Image

from varrovox.convert import (
    DRMProtectedError,
    convert_to_epub,
)
from varrovox.epub import Epub, extract_with_info


def _tiny_jpeg_bytes() -> bytes:
    buf = io.BytesIO()
    Image.new("RGB", (64, 96), color=(140, 80, 30)).save(buf, format="JPEG")
    return buf.getvalue()


def _build_minimal_mobi(
    html_body: bytes,
    title: str = "Test MOBI Book",
    author: str = "Jane Doe",
    encryption: int = 0,
    cover_bytes: bytes | None = None,
) -> bytes:
    """Construct a valid minimal uncompressed PalmDOC + MOBI7 (+ optional EXTH/cover) binary."""
    # Split text into <= 4096-byte uncompressed records
    rec_size = 4096
    text_recs = [html_body[i : i + rec_size] for i in range(0, len(html_body), rec_size)] or [b" "]
    text_len = sum(len(r) for r in text_recs)

    # EXTH payload (author + title + optional cover offset 0)
    exth_items: list[tuple[int, bytes]] = [
        (100, author.encode("utf-8")),
        (503, title.encode("utf-8")),
    ]
    if cover_bytes is not None:
        exth_items.append((201, struct.pack(">I", 0)))
    exth_body = b"".join(struct.pack(">II", t, 8 + len(v)) + v for t, v in exth_items)
    exth_len = 12 + len(exth_body)
    exth_pad = (4 - (exth_len % 4)) % 4
    exth = b"EXTH" + struct.pack(">II", exth_len + exth_pad, len(exth_items)) + exth_body + (b"\x00" * exth_pad)

    mobi_header_len = 232
    full_name_bytes = title.encode("utf-8")
    full_name_off = 16 + mobi_header_len + len(exth)
    first_img_idx = 1 + len(text_recs) if cover_bytes is not None else 0xFFFFFFFF

    # PalmDOC header (16 bytes): compression=1 (none), unused=0, text_len, record_count, record_size=4096, encryption, unknown
    palmdoc = struct.pack(">HHIHHHH", 1, 0, text_len, len(text_recs), rec_size, encryption, 0)

    # MOBI header (232 bytes, starting at record 0 offset 16)
    mobi_hdr = bytearray(mobi_header_len)
    mobi_hdr[0:4] = b"MOBI"
    struct.pack_into(">I", mobi_hdr, 4, mobi_header_len)
    struct.pack_into(">I", mobi_hdr, 8, 2)  # mobi_type = Mobipocket Book
    struct.pack_into(">I", mobi_hdr, 12, 65001)  # UTF-8
    struct.pack_into(">I", mobi_hdr, 16, 123456)  # unique_id
    struct.pack_into(">I", mobi_hdr, 20, 6)  # file_version
    for off in range(24, 64, 4):
        struct.pack_into(">I", mobi_hdr, off, 0xFFFFFFFF)
    struct.pack_into(">I", mobi_hdr, 64, 1 + len(text_recs))  # first_non_book_index
    struct.pack_into(">I", mobi_hdr, 68, full_name_off)
    struct.pack_into(">I", mobi_hdr, 72, len(full_name_bytes))
    struct.pack_into(">I", mobi_hdr, 76, 9)  # English locale
    struct.pack_into(">I", mobi_hdr, 92, first_img_idx)
    struct.pack_into(">I", mobi_hdr, 112, 0x40)  # EXTH flag
    struct.pack_into(">I", mobi_hdr, 176, 0xFFFFFFFF)  # FCIS
    struct.pack_into(">I", mobi_hdr, 184, 0xFFFFFFFF)  # FLIS
    struct.pack_into(">I", mobi_hdr, 228, 0xFFFFFFFF)  # INDX/NCX (none)

    rec0 = palmdoc + bytes(mobi_hdr) + exth + full_name_bytes + b"\x00\x00"
    records = [rec0] + text_recs
    if cover_bytes is not None:
        records.append(cover_bytes)
    # EOF record
    records.append(b"\xe9\x8e\x0d\x0a")

    num_recs = len(records)
    pdb_name = title.encode("ascii", "ignore")[:31].ljust(32, b"\x00")
    pdb_hdr = pdb_name + struct.pack(">HHIIIIII4s4sIIH", 0, 0, 0, 0, 0, 0, 0, 0, b"BOOK", b"MOBI", 0, 0, num_recs)
    # Record info table + 2 padding bytes
    data_offset = len(pdb_hdr) + num_recs * 8 + 2
    table = bytearray()
    cur_off = data_offset
    for i, rec in enumerate(records):
        table += struct.pack(">II", cur_off, i)
        cur_off += len(rec)
    return pdb_hdr + bytes(table) + b"\x00\x00" + b"".join(records)


def _pdf_escape(s: str) -> str:
    return s.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")


def _build_minimal_pdf(pages_ops: list[list[tuple[str, float, float, float, str]]], title: str = "") -> bytes:
    """Build a valid multi-page PDF 1.4 with positioned text lines: (font_key, size, x, y, text)."""
    # Objects:
    # 1: Catalog, 2: Pages, 3: Font F1 (Helvetica), 4: Font F2 (Helvetica-Bold), 5: Info
    # Then pairs of (Page, Content) starting at object 6
    objs: list[bytes] = []
    page_ids: list[int] = []
    next_id = 6
    page_objs: list[tuple[int, bytes, int, bytes]] = []
    for ops in pages_ops:
        p_id = next_id
        c_id = next_id + 1
        next_id += 2
        page_ids.append(p_id)
        stream_lines = ["BT"]
        for font_key, size, x, y, text in ops:
            stream_lines.append(f"/{font_key} {size:.1f} Tf")
            stream_lines.append(f"1 0 0 1 {x:.1f} {y:.1f} Tm")
            stream_lines.append(f"({_pdf_escape(text)}) Tj")
        stream_lines.append("ET")
        stream_bytes = ("\n".join(stream_lines) + "\n").encode("latin-1")
        c_obj = f"<< /Length {len(stream_bytes)} >>\nstream\n".encode("ascii") + stream_bytes + b"endstream"
        p_obj = (
            f"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "
            f"/Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents {c_id} 0 R >>"
        ).encode("ascii")
        page_objs.append((p_id, p_obj, c_id, c_obj))

    kids = " ".join(f"{pid} 0 R" for pid in page_ids)
    objs.append(b"<< /Type /Catalog /Pages 2 0 R >>")
    objs.append(f"<< /Type /Pages /Kids [{kids}] /Count {len(page_ids)} >>".encode("ascii"))
    objs.append(b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
    objs.append(b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>")
    info_entries = f"/Title ({_pdf_escape(title)}) " if title else ""
    objs.append(f"<< {info_entries}/Author (Ada Lovelace) >>".encode("latin-1"))
    for _pid, p_obj, _cid, c_obj in page_objs:
        objs.append(p_obj)
        objs.append(c_obj)

    out = bytearray(b"%PDF-1.4\n")
    offsets = [0]
    for idx, body in enumerate(objs, 1):
        offsets.append(len(out))
        out += f"{idx} 0 obj\n".encode("ascii") + body + b"\nendobj\n"
    xref_pos = len(out)
    out += f"xref\n0 {len(objs) + 1}\n0000000000 65535 f \n".encode("ascii")
    for off in offsets[1:]:
        out += f"{off:010d} 00000 n \n".encode("ascii")
    out += (
        f"trailer\n<< /Size {len(objs) + 1} /Root 1 0 R /Info 5 0 R >>\n"
        f"startxref\n{xref_pos}\n%%EOF\n"
    ).encode("ascii")
    return bytes(out)


class TestFormatConversion(unittest.TestCase):
    def test_fb2_conversion_and_extract(self):
        cover_b64 = base64.b64encode(_tiny_jpeg_bytes()).decode("ascii")
        fb2_xml = f"""<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
  <description>
    <title-info>
      <genre>sf_history</genre>
      <author><first-name>Clara</first-name><last-name>Vane</last-name></author>
      <book-title>Archipelago Notes</book-title>
      <annotation><p>Short fictional notes from an island voyage.</p></annotation>
      <date value="1968">1968</date>
      <coverpage><image l:href="#cover.jpg"/></coverpage>
      <lang>en</lang>
      <sequence name="Island Chronicles" number="1"/>
    </title-info>
  </description>
  <body>
    <section>
      <title><p>Chapter One</p></title>
      <epigraph><p>Calm water keeps the compass true.</p></epigraph>
      <p>The headland of Veria rises high above the <emphasis>North Channel</emphasis>.</p>
    </section>
    <section>
      <title><p>Chapter Two</p></title>
      <p>The lookout steered south into open water.</p>
    </section>
  </body>
  <binary id="cover.jpg" content-type="image/jpeg">{cover_b64}</binary>
</FictionBook>
"""
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "archipelago.fb2"
            src.write_text(fb2_xml, encoding="utf-8")
            books_dir = Path(td) / "books"
            info = extract_with_info(src, copy_epub=False, books_dir=books_dir)
            self.assertEqual(info.source_format, "fb2")
            self.assertEqual(info.warnings, [])
            self.assertTrue((info.book_dir / "original.epub").exists())
            self.assertTrue((info.book_dir / "segments.json").exists())
            self.assertTrue((info.book_dir / "cover.jpg").exists())
            meta = tomllib.loads((info.book_dir / "book.toml").read_text(encoding="utf-8"))
            self.assertEqual(meta["title"], "Archipelago Notes")
            self.assertEqual(meta["author"], "Clara Vane")
            self.assertEqual(meta["series"], "Island Chronicles")
            self.assertEqual(meta["series_index"], 1)
            self.assertEqual(meta["source_format"], "fb2")
            self.assertNotIn("source_epub", meta)
            self.assertEqual(len(meta["chapters"]), 2)

    def test_docx_conversion_and_extract(self):
        from docx import Document

        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "draft.docx"
            doc = Document()
            doc.core_properties.title = "Field Manual"
            doc.core_properties.author = "Grace Hopper"
            doc.add_heading("Chapter 1: Compilers", level=1)
            p = doc.add_paragraph("Early compilers translated ")
            run = p.add_run("symbolic formulas")
            run.italic = True
            p.add_run(" into machine instructions.")
            doc.add_heading("Chapter 2: Debugging", level=1)
            doc.add_paragraph("A moth was taped into the relay logbook.")
            doc.save(str(src))

            books_dir = Path(td) / "books"
            info = extract_with_info(src, books_dir=books_dir)
            self.assertEqual(info.source_format, "docx")
            meta = tomllib.loads((info.book_dir / "book.toml").read_text(encoding="utf-8"))
            self.assertEqual(meta["title"], "Field Manual")
            self.assertEqual(meta["author"], "Grace Hopper")
            self.assertEqual(len(meta["chapters"]), 2)
            ch1_md = (info.book_dir / "script" / meta["chapters"][0]["file"]).read_text(encoding="utf-8")
            self.assertIn("symbolic formulas", ch1_md)

    def test_markdown_with_frontmatter(self):
        md_text = """---
title: Quiet Essays
author: Michel de Montaigne
year: 1580
series: Collected Essays
series_index: 2
---

# On Reading

Books are a reliable companion on every long journey.

# On Solitude

A calm room restores attention better than any crowd.
"""
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "essays.md"
            src.write_text(md_text, encoding="utf-8")
            out = Path(td) / "essays.epub"
            res = convert_to_epub(src, out)
            self.assertEqual(res.source_format, "md")
            with Epub(out) as ep:
                self.assertEqual(ep.dc("title"), "Quiet Essays")
                self.assertEqual(ep.dc("creator"), "Michel de Montaigne")
                self.assertEqual(ep.series(), ("Collected Essays", 2.0))
                self.assertEqual(len(ep.toc_tree()), 2)

    def test_html_strips_scripts_and_extracts_article(self):
        raw_html = """<!doctype html>
<html lang="en">
<head>
  <title>Clean Article</title>
  <meta name="author" content="Alan Turing"/>
  <script>alert("xss")</script>
</head>
<body>
  <nav><a href="/">Navigation Noise</a></nav>
  <article>
    <h1 onclick="evil()">Part One</h1>
    <p>Computing machinery and intelligence starts with a simple imitation game.</p>
    <h1>Part Two</h1>
    <p>Careful experiments help verify every step of the design.</p>
  </article>
</body>
</html>"""
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "article.html"
            src.write_text(raw_html, encoding="utf-8")
            out = Path(td) / "article.epub"
            convert_to_epub(src, out)
            with Epub(out) as ep:
                self.assertEqual(ep.dc("title"), "Clean Article")
                self.assertEqual(ep.dc("creator"), "Alan Turing")
                all_xml = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                self.assertNotIn("<script", all_xml)
                self.assertNotIn("onclick", all_xml)
                self.assertNotIn("Navigation Noise", all_xml)
                self.assertIn("imitation game", all_xml)

    def test_txt_and_rtf_conversion(self):
        txt = (
            "Title: Odyssey Excerpt\n"
            "Author: Homer\n"
            "*** START OF THE PROJECT GUTENBERG EBOOK SAMPLE ***\n\n"
            "CHAPTER I\n\n"
            "Sing in me, Muse, and through me tell the story of that man skilled in all ways of con-\n"
            "tending across the wine-dark sea.\n\n"
            "***\n\n"
            "CHAPTER II\n\n"
            "Dawn rose with rosy fingers above the harbor.\n"
            "*** END OF THE PROJECT GUTENBERG EBOOK SAMPLE ***\n"
        )
        rtf = r"{\rtf1\ansi\deff0 {\b Chapter 1}\par Hello from an RTF document.\par\par {\b Chapter 2}\par Second chapter prose.}"
        with tempfile.TemporaryDirectory() as td:
            src_txt = Path(td) / "odyssey.txt"
            src_txt.write_text(txt, encoding="utf-8")
            out_txt = Path(td) / "odyssey.epub"
            convert_to_epub(src_txt, out_txt)
            with Epub(out_txt) as ep:
                self.assertEqual(len(ep.toc_tree()), 2)
                body = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                self.assertIn("contending", body)
                self.assertIn("<hr/>", body)

            src_rtf = Path(td) / "note.rtf"
            src_rtf.write_text(rtf, encoding="utf-8")
            out_rtf = Path(td) / "note.epub"
            res_rtf = convert_to_epub(src_rtf, out_rtf)
            self.assertEqual(res_rtf.source_format, "rtf")
            with Epub(out_rtf) as ep:
                body = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                self.assertIn("Hello from an RTF document.", body)

    def test_mobi_drm_rejected_and_drm_free_converted(self):
        with tempfile.TemporaryDirectory() as td:
            # DRM-encrypted MOBI must fail cleanly with DRMProtectedError
            drm_path = Path(td) / "locked.azw3"
            drm_path.write_bytes(_build_minimal_mobi(b"<html><body>Encrypted</body></html>", encryption=2))
            with self.assertRaises(DRMProtectedError):
                convert_to_epub(drm_path, Path(td) / "out-drm.epub")

            # DRM-free MOBI converts cleanly to EPUB3 and extracts
            html_body = (
                b"<html><body><h1>Chapter 1</h1><p>Call me Ishmael.</p>"
                b"<mbp:pagebreak/><h1>Chapter 2</h1><p>The carpet-bag was packed for Nantucket.</p></body></html>"
            )
            clean_path = Path(td) / "moby.mobi"
            clean_path.write_bytes(
                _build_minimal_mobi(html_body, title="Moby Mini", author="Herman Melville", cover_bytes=_tiny_jpeg_bytes())
            )
            books_dir = Path(td) / "books"
            info = extract_with_info(clean_path, books_dir=books_dir)
            self.assertEqual(info.source_format, "mobi")
            meta = tomllib.loads((info.book_dir / "book.toml").read_text(encoding="utf-8"))
            self.assertEqual(meta["title"], "Moby Mini")
            self.assertEqual(meta["author"], "Herman Melville")
            self.assertEqual(meta["source_format"], "mobi")
            self.assertGreaterEqual(len(meta["chapters"]), 2)

    def test_pdf_layout_aware_headers_dehyphenation_and_scanned_error(self):
        # 4-page PDF with repeating running headers, page numbers, hyphenated wrap, and cross-page sentence
        pages = [
            [
                ("F1", 9.0, 72, 760, "RUNNING HEADER REPORT"),
                ("F2", 18.0, 72, 690, "Chapter 1: Foundations"),
                ("F1", 11.0, 72, 650, "This report examines constitu-"),
                ("F1", 11.0, 72, 634, "tional design across modern systems and continues"),
                ("F1", 9.0, 300, 36, "Page 1 of 4"),
            ],
            [
                ("F1", 9.0, 72, 760, "RUNNING HEADER REPORT"),
                ("F1", 11.0, 72, 690, "smoothly onto the second page without artificial breaks."),
                ("F1", 9.0, 300, 36, "Page 2 of 4"),
            ],
            [
                ("F1", 9.0, 72, 760, "RUNNING HEADER REPORT"),
                ("F2", 18.0, 72, 690, "Chapter 2: Practice"),
                ("F1", 11.0, 72, 650, "Engineers inspect every script before synthesis begins."),
                ("F1", 9.0, 300, 36, "Page 3 of 4"),
            ],
            [
                ("F1", 9.0, 72, 760, "RUNNING HEADER REPORT"),
                ("F1", 11.0, 72, 690, "Final remarks wrap up the second chapter cleanly."),
                ("F1", 9.0, 300, 36, "Page 4 of 4"),
            ],
        ]
        with tempfile.TemporaryDirectory() as td:
            src_pdf = Path(td) / "report.pdf"
            src_pdf.write_bytes(_build_minimal_pdf(pages, title="Systems Report"))
            books_dir = Path(td) / "books"
            info = extract_with_info(src_pdf, books_dir=books_dir)
            self.assertEqual(info.source_format, "pdf")
            self.assertTrue(any("Best-effort PDF" in w for w in info.warnings))
            meta = tomllib.loads((info.book_dir / "book.toml").read_text(encoding="utf-8"))
            self.assertEqual(meta["title"], "Systems Report")
            self.assertEqual(meta["author"], "Ada Lovelace")
            self.assertEqual(meta["source_format"], "pdf")
            self.assertTrue(meta.get("conversion_warnings"))
            self.assertEqual(len(meta["chapters"]), 2)

            all_scripts = "\n".join(
                (info.book_dir / "script" / ch["file"]).read_text(encoding="utf-8") for ch in meta["chapters"]
            )
            self.assertNotIn("RUNNING HEADER REPORT", all_scripts)
            self.assertNotIn("Page 1 of 4", all_scripts)
            self.assertIn("constitutional design", all_scripts)
            self.assertIn("continues smoothly onto the second page", all_scripts)

            # Empty / scanned PDF (no selectable text) must fail with OCR guidance
            empty_pdf = Path(td) / "scanned.pdf"
            empty_pdf.write_bytes(_build_minimal_pdf([[]], title="Scanned"))
            with self.assertRaises(ValueError) as ctx:
                convert_to_epub(empty_pdf, Path(td) / "scanned.epub")
            self.assertIn("OCR", str(ctx.exception))

    def test_security_comments_uri_allowlist_and_svg_stripping(self):
        raw_html = """<!doctype html>
<html><body>
<!-- SECRET COMMENT MUST NOT BE SPOKEN -->
<p>Safe text <a href="java&#x09;script:alert(1)">click</a> and <a href="https://example.com/ok">ok</a>.</p>
<p><img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=" alt="bad"/></p>
<svg><title>SVG TITLE LEAK</title><text>SVG BODY</text></svg>
</body></html>"""
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "xss.html"
            src.write_text(raw_html, encoding="utf-8")
            out = Path(td) / "xss.epub"
            convert_to_epub(src, out)
            with Epub(out) as ep:
                body = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                self.assertNotIn("SECRET COMMENT", body)
                self.assertNotIn("javascript:", body.lower())
                self.assertNotIn("java\tscript", body.lower())
                self.assertNotIn("image/svg+xml", body.lower())
                self.assertNotIn("SVG TITLE LEAK", body)
                self.assertIn("https://example.com/ok", body)
                self.assertIn("Safe text", body)

    def test_fb2_adversarial_ids_inf_sequence_nested_sections_and_isbn(self):
        cover_b64 = base64.b64encode(_tiny_jpeg_bytes()).decode("ascii")
        fb2_xml = f"""<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
  <description>
    <title-info>
      <author><first-name>Leo</first-name><last-name>Tolstoy</last-name></author>
      <book-title>Nested Novel</book-title>
      <coverpage><image l:href="#c1"/></coverpage>
      <sequence name="Epic" number="inf"/>
    </title-info>
    <publish-info><isbn>978-0-14-044793-4</isbn></publish-info>
  </description>
  <body>
    <section>
      <title><p>Part I</p></title>
      <section><title><p>Chapter 1</p></title><p>First chapter text.</p></section>
      <section><title><p>Chapter 2</p></title><p>Second chapter text.</p></section>
    </section>
  </body>
  <binary id=".." content-type="image/jpeg">{cover_b64}</binary>
  <binary id="c1" content-type="image/jpeg">{cover_b64}</binary>
</FictionBook>"""
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "nested.fb2"
            src.write_text(fb2_xml, encoding="utf-8")
            out = Path(td) / "nested.epub"
            convert_to_epub(src, out)
            with Epub(out) as ep:
                # No OEBPS/. zip entry and no duplicate cover in resources
                names = set(ep.zip.namelist())
                self.assertNotIn("OEBPS/.", names)
                self.assertEqual(ep.isbn(), "9780140447934")
                self.assertEqual(ep.series(), ("Epic", 0.0))
                self.assertEqual(len(ep.toc_tree()), 2)

    def test_docx_preserves_hyperlinks_tables_and_h2_split(self):
        from docx import Document
        from docx.oxml import OxmlElement

        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "linked.docx"
            doc = Document()
            doc.add_heading("Document Title", level=1)
            doc.add_heading("First Section", level=2)
            p = doc.add_paragraph("Visit ")
            # Insert a real <w:hyperlink> element containing a <w:r><w:t>
            hl = OxmlElement("w:hyperlink")
            r = OxmlElement("w:r")
            t = OxmlElement("w:t")
            t.text = "Varrovox Docs"
            r.append(t)
            hl.append(r)
            p._p.append(hl)
            p.add_run(" today.")
            tbl = doc.add_table(rows=2, cols=2)
            tbl.cell(0, 0).text = "Key"
            tbl.cell(0, 1).text = "Value"
            tbl.cell(1, 0).text = "Mode"
            tbl.cell(1, 1).text = "Synced"
            doc.add_heading("Second Section", level=2)
            doc.add_paragraph("More content in section two.")
            doc.save(str(src))

            out = Path(td) / "linked.epub"
            convert_to_epub(src, out)
            with Epub(out) as ep:
                self.assertGreaterEqual(len(ep.toc_tree()), 2)
                body = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                self.assertIn("Varrovox Docs", body)
                self.assertIn("Synced", body)

    def test_mobi7_unclosed_pagebreak_and_path_containment(self):
        with tempfile.TemporaryDirectory() as td:
            td_path = Path(td)
            # Prefix-bypass check: a sibling dir sharing string prefix with mobi7 must not be embedded via ../
            secret_bytes = _tiny_jpeg_bytes()

            def _fake_unpack(_src: str, outdir: str, **_kw):
                root = Path(outdir)
                mobi7 = root / "mobi7"
                evil = root / "mobi7_evil"
                mobi7.mkdir(parents=True, exist_ok=True)
                evil.mkdir(parents=True, exist_ok=True)
                (evil / "secret.jpg").write_bytes(secret_bytes)
                html = (
                    b'<html><body><h1>First</h1><p>Alpha prose.</p>'
                    b'<img src="../mobi7_evil/secret.jpg"/>'
                    b'<mbp:pagebreak><h1>Second</h1><p>Beta prose.</p></body></html>'
                )
                (mobi7 / "book.html").write_bytes(html)

            src = td_path / "unclosed.mobi"
            src.write_bytes(_build_minimal_mobi(b"<html><body><p>stub</p></body></html>", title="Unclosed Breaks"))
            out = td_path / "unclosed.epub"
            with mock.patch("mobi.kindleunpack.unpackBook", side_effect=_fake_unpack):
                convert_to_epub(src, out)
            with Epub(out) as ep:
                # HTML4 unclosed <mbp:pagebreak> still splits chapters cleanly
                self.assertEqual(len(ep.toc_tree()), 2)
                # External ../mobi7_evil/secret.jpg was never embedded in the EPUB
                self.assertFalse(any("secret" in name or name.endswith(".jpg") for name in ep.zip.namelist()))

    def test_pdf_two_column_margins_and_shared_page_footnotes(self):
        # Single two-column page: full-width title, left column (x=50..270), right column (x=330..550),
        # plus bottom footnote. Must NOT shatter left column or wrap right column in <blockquote>.
        pages = [
            [
                ("F2", 16.0, 50, 740, "Two Column Technical Brief"),
                # Left column
                ("F1", 10.5, 50, 690, "Left column opens with a complete line."),
                ("F1", 10.5, 50, 675, "It continues naturally into a second line"),
                ("F1", 10.5, 50, 660, "and finishes the first paragraph cleanly."),
                ("F1", 10.5, 50, 635, "A second left paragraph appears below."),
                ("F1", 10.5, 50, 620, "More text in the left column here."),
                # Right column (note shorter ending line)
                ("F1", 10.5, 330, 690, "Right column starts after the left column."),
                ("F1", 10.5, 330, 675, "It wraps across lines inside its column"),
                ("F1", 10.5, 330, 660, "and ends cleanly here."),
                ("F1", 10.5, 330, 635, "Another right column paragraph follows."),
                ("F1", 10.5, 330, 620, "Short end."),
                # Footnote near bottom
                ("F1", 8.0, 50, 90, "1 See appendix notes for details."),
            ]
        ]
        with tempfile.TemporaryDirectory() as td:
            src_pdf = Path(td) / "twocol.pdf"
            src_pdf.write_bytes(_build_minimal_pdf(pages, title="Two Col"))
            out = Path(td) / "twocol.epub"
            convert_to_epub(src_pdf, out)
            with Epub(out) as ep:
                body = b"".join(ep.zip.read(h) for h in ep.spine).decode("utf-8")
                # Left column precedes right column in reading order
                self.assertLess(body.index("Left column opens"), body.index("Right column starts"))
                # Right column short line must NOT be misclassified as a blockquote
                self.assertNotIn("<blockquote>", body)
                # Footnote appears exactly once
                self.assertEqual(body.count("See appendix notes"), 1)

    def test_preexisting_empty_chapters_toml_stays_valid(self):
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "notes.md"
            src.write_text("# Chapter One\n\nHello world from markdown.\n", encoding="utf-8")
            books_dir = Path(td) / "books"
            book_dir = books_dir / "custom-slug"
            book_dir.mkdir(parents=True)
            (book_dir / "book.toml").write_text('title = "Custom"\nchapters = []\n', encoding="utf-8")
            extract_with_info(src, slug="custom-slug", force=False, books_dir=books_dir)
            meta = tomllib.loads((book_dir / "book.toml").read_text(encoding="utf-8"))
            self.assertEqual(meta["title"], "Custom")
            self.assertEqual(meta["source_format"], "md")
            self.assertEqual(len(meta["chapters"]), 1)

    def test_check_zip_uncompressed_limit_streams_actual_bytes(self):
        import zipfile
        from varrovox.convert import _check_zip_uncompressed_limit

        with tempfile.TemporaryDirectory() as td:
            zp = Path(td) / "bomb.zip"
            with zipfile.ZipFile(zp, "w", compression=zipfile.ZIP_DEFLATED) as zf:
                zf.writestr("big.txt", b"A" * 2048)
            # Even with tight byte limit (512 bytes), streaming verification catches actual size.
            with self.assertRaises(ValueError):
                _check_zip_uncompressed_limit(zp, max_bytes=512, max_entry_bytes=4096)
            with self.assertRaises(ValueError):
                _check_zip_uncompressed_limit(zp, max_bytes=4096, max_entry_bytes=512)
            # Passes when limits exceed actual uncompressed size.
            _check_zip_uncompressed_limit(zp, max_bytes=4096, max_entry_bytes=4096)

    def test_repair_epub_toc_synthesizes_nav_and_drops_traversal_entries(self):
        import zipfile
        from varrovox.convert import _repair_epub_toc_if_needed

        with tempfile.TemporaryDirectory() as td:
            ep_path = Path(td) / "no-toc.epub"
            with zipfile.ZipFile(ep_path, "w") as z:
                z.writestr("mimetype", "application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr(
                    "META-INF/container.xml",
                    """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>""",
                )
                z.writestr(
                    "OEBPS/content.opf",
                    """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>No TOC Book</dc:title></metadata>
  <manifest>
    <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="c1"/><itemref idref="c2"/></spine>
</package>""",
                )
                z.writestr("OEBPS/ch1.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>Chapter One</h1><p>First.</p></body></html>')
                z.writestr("OEBPS/ch2.xhtml", '<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>Chapter Two</h1><p>Second.</p></body></html>')
                z.writestr("../../escape.txt", "bad")

            repaired = _repair_epub_toc_if_needed(ep_path, "No TOC Book")
            self.assertTrue(repaired)
            with zipfile.ZipFile(ep_path, "r") as z:
                names = z.namelist()
                self.assertNotIn("../../escape.txt", names)
                self.assertIn("OEBPS/varrovox-nav.xhtml", names)
            with Epub(ep_path) as ep:
                toc = ep.toc_tree()
                self.assertEqual([n.title for n in toc], ["Chapter One", "Chapter Two"])


if __name__ == "__main__":
    unittest.main()
