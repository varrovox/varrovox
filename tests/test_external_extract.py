"""Tests for zero-copy external EPUB extraction (`copy_epub=False`) and `Book.original_epub` resolution."""
from __future__ import annotations

import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

from varrovox import book as book_mod
from varrovox import epub as epub_mod


def _write_minimal_epub(path: Path, title: str = "External Test Book", author: str = "Test Author"):
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("mimetype", "application/epub+zip", compress_type=zipfile.ZIP_STORED)
        zf.writestr(
            "META-INF/container.xml",
            """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>""",
        )
        zf.writestr(
            "OEBPS/content.opf",
            f"""<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>{title}</dc:title>
    <dc:creator>{author}</dc:creator>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="ch1"/>
  </spine>
</package>""",
        )
        zf.writestr(
            "OEBPS/nav.xhtml",
            """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><nav epub:type="toc"><ol><li><a href="ch1.xhtml">Chapter 1</a></li></ol></nav></body>
</html>""",
        )
        zf.writestr(
            "OEBPS/ch1.xhtml",
            """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<body><h1>Chapter 1</h1><p>First sentence here. Second sentence follows.</p></body>
</html>""",
        )


class TestExternalEPUBExtract(unittest.TestCase):
    def test_extract_no_copy_epub_links_external_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            ext_epub = root / "plex" / "Author" / "External.epub"
            ext_epub.parent.mkdir(parents=True)
            _write_minimal_epub(ext_epub)

            books_dir = root / "books"
            books_dir.mkdir()

            with mock.patch.object(epub_mod, "BOOKS", books_dir), mock.patch.object(book_mod, "BOOKS", books_dir):
                bdir = epub_mod.extract(ext_epub, slug="external-test", copy_epub=False)
                self.assertFalse((bdir / "original.epub").exists(), "original.epub must not be duplicated")
                self.assertTrue((bdir / "segments.json").exists())
                self.assertTrue((bdir / "book.toml").exists())

                loaded = book_mod.Book.load(str(bdir))
                self.assertEqual(loaded.original_epub.resolve(), ext_epub.resolve())
                self.assertTrue(loaded.has_epub)

    def test_extract_merges_chapters_into_existing_unextracted_book_toml(self):
        """Regression C2: editing settings before extraction creates a chapterless book.toml;
        lazy extract(force=False, copy_epub=False) must merge [[chapters]] & source_epub cleanly."""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            ext_epub = root / "plex" / "Author" / "PreEdited.epub"
            ext_epub.parent.mkdir(parents=True)
            _write_minimal_epub(ext_epub, title="Original EPUB Title", author="Original Author")

            books_dir = root / "books"
            bdir = books_dir / "pre-edited"
            bdir.mkdir(parents=True)
            # Simulate Go UpdateBookConfig writing book.toml before extraction (with [pauses] and no [[chapters]]).
            (bdir / "book.toml").write_text(
                'title = "User Custom Title"\n'
                'author = "User Custom Author"\n'
                'voice = "bf_emma"\n'
                'tags = ["favorites", "fantasy"]\n'
                "\n"
                "[pauses]\n"
                "paragraph_ms = 550\n",
                encoding="utf-8",
            )

            with mock.patch.object(epub_mod, "BOOKS", books_dir), mock.patch.object(book_mod, "BOOKS", books_dir):
                epub_mod.extract(ext_epub, slug="pre-edited", force=False, copy_epub=False)
                self.assertFalse((bdir / "original.epub").exists())
                loaded = book_mod.Book.load(str(bdir))
                self.assertEqual(loaded.meta["title"], "User Custom Title")
                self.assertEqual(loaded.meta["author"], "User Custom Author")
                self.assertEqual(loaded.meta["voice"], "bf_emma")
                self.assertEqual(loaded.original_epub.resolve(), ext_epub.resolve())
                self.assertGreaterEqual(len(loaded.chapters), 1)
                self.assertEqual(loaded.meta["pauses"]["paragraph_ms"], 550)


if __name__ == "__main__":
    unittest.main()
