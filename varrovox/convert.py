"""Convert DRM-free reflowable ebooks, prose documents, and PDFs into canonical EPUB3.

Supported inputs:
  - Native:       .epub
  - Ebooks:       .azw3, .kf8, .mobi, .fb2
  - Documents:    .docx, .md, .markdown, .txt, .html, .htm, .rtf
  - Best-effort:  .pdf (layout-aware text extraction in varrovox.pdf_import)

Every converted output is a standards-compliant EPUB 3.0 archive with clean XHTML5
chapters, OPF 3.0 metadata, EPUB3 `nav.xhtml` + EPUB2 `toc.ncx`, and optional cover
and embedded images, ready for `varrovox.epub.extract()` and `varrovox.segment`.
"""
from __future__ import annotations

import base64
import binascii
import contextlib
import html
import io
import math
import os
import posixpath
import re
import shutil
import struct
import tempfile
import threading
import urllib.parse
import warnings
import zipfile
import zlib
from pathlib import Path

from bs4 import BeautifulSoup, Comment, Declaration, Doctype, ProcessingInstruction
from lxml import etree

from .epub_build import (
    ALLOWED_IMAGE_MEDIA_TYPES,
    ChapterContent,
    ConversionResult,
    ConvertedBook,
    DRMProtectedError,
    build_epub3,
    ext_for_media_type,
    media_type_for_bytes,
    unwrap_lines,
)
from .xmlutil import (
    EPUB_NSMAP,
    MAX_ZIP_ENTRY_BYTES,
    MAX_ZIP_TOTAL_BYTES,
    NAV_FILENAME,
    OPF_NS,
    TocNode,
    build_nav_xhtml,
    clean_title,
    clean_xml_text,
    inside_container,
    localname,
    parse_epub_toc_tree,
    parse_opf_metadata_bytes,
    read_epub_package,
    safe_xml_parser,
    safe_zip_read,
    title_from_filename,
)

warnings.filterwarnings("ignore", message=".*imghdr.*", category=DeprecationWarning)

NATIVE_EBOOK_EXTS = frozenset({".epub"})
REFLOWABLE_EBOOK_EXTS = frozenset({".azw3", ".kf8", ".mobi", ".fb2"})
DOC_CONVERT_EXTS = frozenset({".docx", ".md", ".markdown", ".txt", ".html", ".htm", ".rtf"})
PDF_EXTS = frozenset({".pdf"})
CONVERTIBLE_EBOOK_EXTS = REFLOWABLE_EBOOK_EXTS | DOC_CONVERT_EXTS | PDF_EXTS
ALL_EBOOK_EXTS = NATIVE_EBOOK_EXTS | CONVERTIBLE_EBOOK_EXTS

# Bounds protecting the single-threaded worker from zip bombs and oversized raw documents
MAX_DOC_RAW_BYTES = 100 * 1024 * 1024         # 100 MiB raw text/XML/FB2/HTML/RTF/MD
MAX_ZIP_UNCOMPRESSED_BYTES = 200 * 1024 * 1024  # 200 MiB uncompressed ZIP payload (DOCX / unpacked EPUB)

_CHAPTER_LINE_RE = re.compile(
    r"^\s*(?:chapter|part|book|act|stave|letter|section)\s+(?:\d+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty)\b.*$"
    r"|^\s*(?:prologue|epilogue|preface|introduction|foreword|afterword|conclusion|acknowledgments?|appendix(?:\s+[a-z0-9]+)?)\s*:?\s*$",
    re.I,
)
_SCENE_BREAK_RE = re.compile(r"^\s*(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:~\s*){3,}|(?:•\s*){3,}|(?:#\s*){3,})\s*$")
_FRONTMATTER_RE = re.compile(r"\A---\s*\r?\n(.*?)\r?\n---\s*(?:\r?\n|\Z)", re.S)
_MBP_PAGEBREAK_RE = re.compile(r"<mbp:pagebreak\b[^>]*?(?:/>|>\s*</mbp:pagebreak>|>)", re.I)
_MBP_MARKER = '<div data-vv-pagebreak="1"></div>'


def needs_conversion(path: Path | str) -> bool:
    return Path(path).suffix.lower() in CONVERTIBLE_EBOOK_EXTS


def _check_file_size_limit(path: Path, max_bytes: int = MAX_DOC_RAW_BYTES) -> None:
    sz = path.stat().st_size
    if sz > max_bytes:
        raise ValueError(f"{path.name} is too large ({sz // (1024 * 1024)} MiB; limit {max_bytes // (1024 * 1024)} MiB)")


def _check_zip_uncompressed_limit(
    path: Path,
    max_bytes: int = MAX_ZIP_UNCOMPRESSED_BYTES,
    max_entry_bytes: int = MAX_ZIP_ENTRY_BYTES,
) -> None:
    """Stream-verify actual decompressed ZIP bytes (never trusting spoofable central-directory headers)."""
    from .xmlutil import MAX_ZIP_ENTRIES

    with zipfile.ZipFile(path, "r") as zf:
        infos = zf.infolist()
        if len(infos) > MAX_ZIP_ENTRIES:
            raise ValueError(f"{path.name} exceeds the {MAX_ZIP_ENTRIES} ZIP entry safety limit")
        total = 0
        for info in infos:
            if info.is_dir():
                continue
            if info.file_size > max_entry_bytes:
                raise ValueError(
                    f"{path.name} entry {info.filename!r} exceeds the {max_entry_bytes // (1024 * 1024)} MiB entry safety limit"
                )
            entry_total = 0
            with zf.open(info, "r") as fp:
                while True:
                    chunk = fp.read(65536)
                    if not chunk:
                        break
                    n = len(chunk)
                    entry_total += n
                    total += n
                    if entry_total > max_entry_bytes:
                        raise ValueError(
                            f"{path.name} entry {info.filename!r} expands past the {max_entry_bytes // (1024 * 1024)} MiB safety limit"
                        )
                    if total > max_bytes:
                        raise ValueError(
                            f"{path.name} expands past the {max_bytes // (1024 * 1024)} MiB uncompressed safety limit"
                        )


def _check_mobi_drm(src_path: Path) -> None:
    """Inspect PalmDB/PalmDOC record 0 header and reject DRM-encrypted files cleanly."""
    with src_path.open("rb") as f:
        header = f.read(78)
        if len(header) < 78:
            raise ValueError(f"{src_path.name} is not a valid MOBI/AZW3 file (file too short)")
        ident = header[60:68]
        if ident not in (b"BOOKMOBI", b"TEXtREAd"):
            raise ValueError(f"{src_path.name} is not a valid MOBI/AZW3 file (unexpected header {ident!r})")
        num_records = struct.unpack(">H", header[76:78])[0]
        if num_records == 0:
            raise ValueError(f"{src_path.name} has no PalmDB records")
        rec0_entry = f.read(8)
        if len(rec0_entry) < 8:
            raise ValueError(f"{src_path.name} has truncated PalmDB record table")
        rec0_offset = struct.unpack(">I", rec0_entry[:4])[0]
        f.seek(rec0_offset)
        rec0_head = f.read(16)
        if len(rec0_head) < 14:
            raise ValueError(f"{src_path.name} has truncated PalmDOC header")
        encryption_type = struct.unpack(">H", rec0_head[12:14])[0]
        if encryption_type != 0:
            raise DRMProtectedError(
                f"{src_path.name} is DRM-protected (encryption type {encryption_type}). "
                "Varrovox only supports DRM-free ebooks."
            )


def _repair_epub_toc_if_needed(epub_path: Path, fallback_title: str, *, check_limit: bool = True) -> bool:
    """Verify an unpacked EPUB opens cleanly and has a usable TOC.
    Returns True if valid (or repaired in place), False if a full rebuild is needed.
    """
    try:
        if check_limit:
            _check_zip_uncompressed_limit(epub_path)
        with zipfile.ZipFile(epub_path, "r") as zf:
            opf_path, opf_base, opf, _ver, manifest, _spine_ids, spine = read_epub_package(zf)
            if not spine:
                return False
            try:
                if parse_epub_toc_tree(zf, manifest):
                    return True
            except (ValueError, KeyError, etree.XMLSyntaxError):
                pass
            spine_nodes: list[TocNode] = []
            read_budget = [MAX_ZIP_TOTAL_BYTES]
            for idx, href in enumerate(spine, 1):
                raw = safe_zip_read(zf, href, budget=read_budget)
                soup = BeautifulSoup(raw, "lxml")
                h = soup.find(["h1", "h2", "h3", "title"])
                ch_title = clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Section {idx}")
                spine_nodes.append(TocNode(title=ch_title, href=href))
            title_el = opf.find(".//dc:title", namespaces=EPUB_NSMAP)
            lang_el = opf.find(".//dc:language", namespaces=EPUB_NSMAP)
            title = (title_el.text or "").strip() if title_el is not None else fallback_title
            lang = ((lang_el.text or "").strip() if lang_el is not None else "") or "en"
    except (OSError, zipfile.BadZipFile, ValueError, KeyError, etree.XMLSyntaxError):
        return False

    nav_rel = NAV_FILENAME
    nav_href = posixpath.normpath(posixpath.join(opf_base, nav_rel))
    nav_bytes = build_nav_xhtml(title or fallback_title, spine_nodes, lang=lang, nav_zip_path=nav_href)

    fd, tmp_name = tempfile.mkstemp(dir=str(epub_path.parent), prefix=".varrovox-repair-", suffix=".epub")
    os.close(fd)
    tmp_path = Path(tmp_name)
    try:
        with zipfile.ZipFile(epub_path, "r") as zin, zipfile.ZipFile(tmp_path, "w") as zout:
            copy_budget = [MAX_ZIP_TOTAL_BYTES]
            opf_raw = safe_zip_read(zin, opf_path, budget=copy_budget)
            opf_root = etree.fromstring(opf_raw, parser=safe_xml_parser())
            manifest_el = opf_root.find(f"{{{OPF_NS}}}manifest")
            if manifest_el is None:
                return False
            # Strip `nav` from any pre-existing broken/empty nav item so parse_epub_toc_tree picks ours
            for item in list(manifest_el):
                if item.tag == f"{{{OPF_NS}}}item":
                    if (item.get("href") or "").strip() == nav_rel:
                        manifest_el.remove(item)
                        continue
                    props = [p for p in (item.get("properties") or "").split() if p != "nav"]
                    if props:
                        item.set("properties", " ".join(props))
                    elif "properties" in item.attrib:
                        del item.attrib["properties"]
            nav_el = etree.SubElement(manifest_el, f"{{{OPF_NS}}}item")
            nav_el.set("id", "varrovox-synthesized-nav")
            nav_el.set("href", nav_rel)
            nav_el.set("media-type", "application/xhtml+xml")
            nav_el.set("properties", "nav")
            new_opf = etree.tostring(opf_root, xml_declaration=True, encoding="utf-8")

            zout.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
            seen_names: set[str] = set()
            for info in zin.infolist():
                raw_name = info.filename
                if info.is_dir() or "\\" in raw_name or "\x00" in raw_name or raw_name.startswith("/"):
                    continue
                norm = posixpath.normpath(raw_name)
                if not inside_container(norm) or norm in ("mimetype", nav_href) or norm in seen_names:
                    continue
                seen_names.add(norm)
                if norm == opf_path:
                    zout.writestr(norm, new_opf, compress_type=zipfile.ZIP_DEFLATED)
                else:
                    comp = zipfile.ZIP_STORED if info.compress_type == zipfile.ZIP_STORED else zipfile.ZIP_DEFLATED
                    zout.writestr(norm, safe_zip_read(zin, info, budget=copy_budget), compress_type=comp)
            zout.writestr(nav_href, nav_bytes, compress_type=zipfile.ZIP_DEFLATED)
        os.replace(tmp_path, epub_path)
        return True
    except (OSError, zipfile.BadZipFile, ValueError, KeyError, etree.XMLSyntaxError):
        return False
    finally:
        tmp_path.unlink(missing_ok=True)


def _serialize_contents_no_comments(container) -> str:
    """Serialize BeautifulSoup child nodes while dropping Comments/PIs (whose str() strips <!-- -->!)."""
    out: list[str] = []
    for c in container.contents:
        if isinstance(c, (Comment, Declaration, Doctype, ProcessingInstruction)):
            continue
        out.append(str(c))
    return "".join(out)


def _split_html_by_headings_or_breaks(soup_body, fallback_title: str) -> list[ChapterContent]:
    """Split a single HTML body into chapters on page breaks, h1, or h2 elements."""
    raw_html = _serialize_contents_no_comments(soup_body)
    if 'data-vv-pagebreak="1"' in raw_html or re.search(r"<mbp:pagebreak\b", raw_html, re.I):
        normalized = _MBP_PAGEBREAK_RE.sub(_MBP_MARKER, raw_html)
        chunks = re.split(r'<div\s+data-vv-pagebreak="1"\s*>\s*</div>', normalized)
        chapters: list[ChapterContent] = []
        for idx, chunk in enumerate(chunks, 1):
            sub = BeautifulSoup(chunk, "lxml")
            body = sub.body or sub
            text = body.get_text(" ", strip=True)
            if not text and not body.find("img"):
                continue
            h = body.find(["h1", "h2", "h3"])
            ch_title = clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Chapter {idx}")
            chapters.append(ChapterContent(title=ch_title, body_html=chunk))
        if len(chapters) >= 2:
            return chapters

    h1s = soup_body.find_all("h1")
    h2s = soup_body.find_all("h2")
    split_tag = "h1" if len(h1s) >= 2 else ("h2" if len(h2s) >= 2 else "")
    if split_tag:
        container = soup_body
        while True:
            non_empty = [
                c for c in container.contents
                if getattr(c, "name", None)
                or (not isinstance(c, (Comment, Declaration, Doctype, ProcessingInstruction)) and str(c).strip())
            ]
            if len(non_empty) == 1 and getattr(non_empty[0], "name", None) in ("div", "main", "article", "section"):
                container = non_empty[0]
            else:
                break
        chapters = []
        cur_title = fallback_title
        cur_nodes: list[str] = []
        for child in container.contents:
            if isinstance(child, (Comment, Declaration, Doctype, ProcessingInstruction)):
                continue
            cname = getattr(child, "name", None)
            if cname == split_tag:
                joined = "".join(cur_nodes)
                if BeautifulSoup(joined, "lxml").get_text(" ", strip=True):
                    chapters.append(ChapterContent(title=cur_title, body_html=joined))
                cur_title = clean_title(child.get_text(" ", strip=True), fallback=f"Section {len(chapters) + 1}")
                cur_nodes = [str(child)]
            else:
                cur_nodes.append(str(child))
        joined = "".join(cur_nodes)
        if BeautifulSoup(joined, "lxml").get_text(" ", strip=True) or (not chapters and joined.strip()):
            chapters.append(ChapterContent(title=cur_title, body_html=joined))
        if chapters:
            return chapters

    return [ChapterContent(title=fallback_title, body_html=raw_html)]


def _safe_contained_file(root_dir: Path, raw_rel: str) -> Path | None:
    """Resolve a relative href strictly inside root_dir (rejecting symlinks and sibling prefix bypasses)."""
    unquoted = urllib.parse.unquote(raw_rel or "").split("#", 1)[0].split("?", 1)[0].strip()
    if not unquoted or unquoted.startswith(("/", "\\")) or "\x00" in unquoted:
        return None
    root_res = root_dir.resolve()
    cand = root_dir / unquoted
    if cand.is_symlink():
        return None
    try:
        resolved = cand.resolve()
    except OSError:
        return None
    if not resolved.is_relative_to(root_res) or not resolved.is_file():
        return None
    return resolved


_MOBI_ZLIB_LOCK = threading.Lock()
MAX_MOBI_FONT_BYTES = 32 * 1024 * 1024  # 32 MiB cap on zlib-compressed embedded fonts inside MOBI


class _BoundedZlibProxy:
    """Drop-in proxy for `zlib` inside `mobi.kindleunpack` that bounds `decompress()`."""

    def __init__(self, max_bytes: int = MAX_MOBI_FONT_BYTES):
        self._max_bytes = max_bytes

    def decompress(self, data: bytes, wbits: int = zlib.MAX_WBITS, bufsize: int = zlib.DEF_BUF_SIZE) -> bytes:
        dobj = zlib.decompressobj(wbits)
        out = dobj.decompress(data, self._max_bytes + 1)
        if len(out) > self._max_bytes or dobj.unconsumed_tail:
            raise ValueError(f"MOBI embedded resource exceeds {self._max_bytes} byte decompression limit")
        tail = dobj.flush(self._max_bytes - len(out) + 1)
        if len(out) + len(tail) > self._max_bytes:
            raise ValueError(f"MOBI embedded resource exceeds {self._max_bytes} byte decompression limit")
        return out + tail

    def __getattr__(self, name: str):
        return getattr(zlib, name)


MAX_UNCOMPRESSED_MOBI_BYTES = 128 * 1024 * 1024  # 128 MiB cumulative MOBI text/resource unpack cap
MAX_HUFFCDIC_DEPTH = 64


@contextlib.contextmanager
def _bounded_kindleunpack_zlib():
    import mobi.kindleunpack as ku
    import mobi.mobi_uncompress as mu

    with _MOBI_ZLIB_LOCK:
        orig_zlib = getattr(ku, "zlib", zlib)
        orig_huff_unpack = mu.HuffcdicReader.unpack
        orig_palm_unpack = mu.PalmdocReader.unpack
        budget = [MAX_UNCOMPRESSED_MOBI_BYTES]

        def _bounded_huff_unpack(self, data, _depth: int = 0):
            if _depth > MAX_HUFFCDIC_DEPTH:
                raise ValueError("MOBI HUFF/CDIC dictionary nesting exceeds limit")
            q = mu.HuffcdicReader.q
            bitsleft = len(data) * 8
            padded = data + b"\x00\x00\x00\x00\x00\x00\x00\x00"
            pos = 0
            (x,) = q(padded, pos)
            n = 32
            out = bytearray()
            while True:
                if n <= 0:
                    pos += 4
                    (x,) = q(padded, pos)
                    n += 32
                code = (x >> n) & ((1 << 32) - 1)
                codelen, term, maxcode = self.dict1[code >> 24]
                if not term:
                    while code < self.mincode[codelen]:
                        codelen += 1
                    maxcode = self.maxcode[codelen]
                n -= codelen
                bitsleft -= codelen
                if bitsleft < 0:
                    break
                r = (maxcode - code) >> (32 - codelen)
                if r < 0 or r >= len(self.dictionary):
                    raise ValueError("MOBI HUFF/CDIC dictionary index out of range")
                entry = self.dictionary[r]
                if entry is None:
                    raise ValueError("MOBI HUFF/CDIC cyclic dictionary reference")
                piece, flag = entry
                if not flag:
                    self.dictionary[r] = None
                    piece = _bounded_huff_unpack(self, piece, _depth + 1)
                    self.dictionary[r] = (piece, 1)
                budget[0] -= len(piece)
                if budget[0] < 0 or len(out) + len(piece) > MAX_UNCOMPRESSED_MOBI_BYTES:
                    raise ValueError(
                        f"MOBI HUFF/CDIC decompressed content exceeds {MAX_UNCOMPRESSED_MOBI_BYTES} byte limit"
                    )
                out.extend(piece)
            return bytes(out)

        def _bounded_palmdoc_unpack(self, i):
            out = bytearray()
            p = 0
            n_in = len(i)
            while p < n_in:
                c = i[p]
                p += 1
                if 1 <= c <= 8:
                    chunk = i[p : p + c]
                    p += c
                    out.extend(chunk)
                    added = len(chunk)
                elif c < 128:
                    out.append(c)
                    added = 1
                elif c >= 192:
                    out.append(0x20)
                    out.append(c ^ 128)
                    added = 2
                else:
                    added = 0
                    if p < n_in:
                        c = (c << 8) | i[p]
                        p += 1
                        m = (c >> 3) & 0x07FF
                        run = (c & 7) + 3
                        if m == 0 or m > len(out):
                            continue
                        if m > run:
                            out.extend(out[-m : run - m])
                        else:
                            for _ in range(run):
                                out.append(out[-m])
                        added = run
                budget[0] -= added
                if budget[0] < 0 or len(out) > MAX_UNCOMPRESSED_MOBI_BYTES:
                    raise ValueError(
                        f"MOBI PalmDOC decompressed content exceeds {MAX_UNCOMPRESSED_MOBI_BYTES} byte limit"
                    )
            return bytes(out)

        ku.zlib = _BoundedZlibProxy()
        mu.HuffcdicReader.unpack = _bounded_huff_unpack
        mu.PalmdocReader.unpack = _bounded_palmdoc_unpack
        try:
            yield
        finally:
            ku.zlib = orig_zlib
            mu.HuffcdicReader.unpack = orig_huff_unpack
            mu.PalmdocReader.unpack = orig_palm_unpack


def convert_mobi_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a DRM-free .azw3 / .kf8 / .mobi file into a valid EPUB3."""
    _check_file_size_limit(src_path)
    _check_mobi_drm(src_path)
    from mobi.kindleunpack import unpackBook

    fmt = src_path.suffix.lower().lstrip(".")
    # Use our own TemporaryDirectory so unpack failures never leak /tmp/mobiex* directories
    with tempfile.TemporaryDirectory(prefix="varrovox-mobi-") as td:
        td_path = Path(td)
        try:
            with _bounded_kindleunpack_zlib(), contextlib.redirect_stdout(io.StringIO()):
                unpackBook(str(src_path), str(td_path), epubver="A")
        except Exception as ex:
            msg = str(ex).lower()
            if "drm" in msg or "encrypted" in msg:
                raise DRMProtectedError(
                    f"{src_path.name} is DRM-protected. Varrovox only supports DRM-free ebooks."
                ) from ex
            raise

        base = src_path.stem
        epub_filepath = td_path / "mobi8" / f"{base}.epub"
        html_filepath = td_path / "mobi7" / "book.html"
        pdf_filepath = td_path / f"{base}.001.pdf"
        fallback_title = title_from_filename(src_path)

        if epub_filepath.exists():
            _check_zip_uncompressed_limit(epub_filepath)
            out_epub.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(epub_filepath, out_epub)
            if _repair_epub_toc_if_needed(out_epub, fallback_title, check_limit=False):
                return ConversionResult(epub_path=out_epub, source_format=fmt)
            return _rebuild_broken_epub(epub_filepath, out_epub, fmt, fallback_title, check_limit=False)

        if pdf_filepath.exists():
            from .pdf_import import convert_pdf_to_epub

            res = convert_pdf_to_epub(pdf_filepath, out_epub, source_format=fmt)
            res.warnings.insert(0, f"{src_path.name} is a Print Replica (embedded PDF) Kindle book; extracted best-effort text.")
            return res

        if html_filepath.exists():
            _check_file_size_limit(html_filepath)
            mobi_dir = html_filepath.parent
            opf_path = mobi_dir / "content.opf"
            opf_meta = parse_opf_metadata_bytes(opf_path.read_bytes() if opf_path.exists() else b"")
            title = opf_meta["title"] or fallback_title
            raw_html = html_filepath.read_bytes().decode("utf-8", errors="replace")
            # Normalize HTML4 unclosed <mbp:pagebreak> BEFORE BS4 parses so chapters don't nest
            raw_html = _MBP_PAGEBREAK_RE.sub(_MBP_MARKER, raw_html)
            soup = BeautifulSoup(raw_html, "lxml")

            resources: dict[str, tuple[bytes, str]] = {}
            cover_tuple: tuple[bytes, str] | None = None
            cover_resolved: Path | None = None
            if opf_meta["cover_href"]:
                cpath = _safe_contained_file(mobi_dir, opf_meta["cover_href"])
                if cpath is not None and cpath.stat().st_size <= 16 * 1024 * 1024:
                    cdata = cpath.read_bytes()
                    cmt = media_type_for_bytes(cdata, cpath.name)
                    if cmt in ALLOWED_IMAGE_MEDIA_TYPES:
                        cover_tuple = (cdata, cmt)
                        cover_resolved = cpath

            seen_img_map: dict[Path, str] = {}
            img_seq = 0
            for img in soup.find_all("img"):
                src = (img.get("src") or "").strip()
                if not src or src.startswith(("http://", "https://", "data:")):
                    continue
                img_path = _safe_contained_file(mobi_dir, src)
                if img_path is None or img_path.stat().st_size > 16 * 1024 * 1024:
                    img.decompose()
                    continue
                if img_path in seen_img_map:
                    img["src"] = seen_img_map[img_path]
                    continue
                data = img_path.read_bytes()
                mt = media_type_for_bytes(data, img_path.name)
                if mt not in ALLOWED_IMAGE_MEDIA_TYPES:
                    img.decompose()
                    continue
                if cover_tuple is None and "cover" in img_path.stem.lower():
                    cover_tuple = (data, mt)
                    cover_resolved = img_path
                img_seq += 1
                safe_name = f"images/img-{img_seq:04d}{ext_for_media_type(mt)}"
                if img_path == cover_resolved:
                    # Point directly at cover asset to avoid duplicating cover bytes
                    safe_name = f"images/cover{ext_for_media_type(mt)}"
                else:
                    resources[safe_name] = (data, mt)
                seen_img_map[img_path] = safe_name
                img["src"] = safe_name

            body = soup.body or soup
            chapters = _split_html_by_headings_or_breaks(body, title)
            book = ConvertedBook(
                title=title,
                author=opf_meta["author"],
                language=opf_meta["language"],
                description=opf_meta["description"],
                year=opf_meta["year"],
                genre=opf_meta["genre"],
                identifiers=opf_meta["identifiers"],
                cover=cover_tuple,
                chapters=chapters,
                resources=resources,
            )
            build_epub3(book, out_epub)
            return ConversionResult(epub_path=out_epub, source_format=fmt)

        raise ValueError(f"Could not extract readable content from {src_path.name}")


def _rebuild_broken_epub(
    broken_epub: Path,
    out_epub: Path,
    source_format: str,
    fallback_title: str,
    *,
    check_limit: bool = True,
) -> ConversionResult:
    """Last-resort clean rebuild when an unpacked Kindle EPUB has malformed OPF/TOC."""
    if check_limit:
        _check_zip_uncompressed_limit(broken_epub)
    chapters: list[ChapterContent] = []
    meta = parse_opf_metadata_bytes(b"")
    cover_tuple: tuple[bytes, str] | None = None
    with zipfile.ZipFile(broken_epub, "r") as zf:
        rebuild_budget = [MAX_ZIP_TOTAL_BYTES]
        opf_names = [n for n in zf.namelist() if n.lower().endswith(".opf")]
        if opf_names:
            meta = parse_opf_metadata_bytes(safe_zip_read(zf, opf_names[0], budget=rebuild_budget))
            if meta["cover_href"]:
                opf_base = posixpath.dirname(opf_names[0])
                c_href = posixpath.normpath(posixpath.join(opf_base, urllib.parse.unquote(meta["cover_href"])))
                if c_href in zf.namelist():
                    cdata = safe_zip_read(zf, c_href, budget=rebuild_budget)
                    cmt = media_type_for_bytes(cdata, c_href)
                    if cmt in ALLOWED_IMAGE_MEDIA_TYPES:
                        cover_tuple = (cdata, cmt)

        html_names = sorted(
            n for n in zf.namelist()
            if n.lower().endswith((".xhtml", ".html", ".htm")) and not posixpath.basename(n).startswith(".")
        )
        for idx, name in enumerate(html_names, 1):
            raw = safe_zip_read(zf, name, budget=rebuild_budget).decode("utf-8", errors="replace")
            soup = BeautifulSoup(raw, "lxml")
            body = soup.body or soup
            if not body.get_text(" ", strip=True):
                continue
            h = body.find(["h1", "h2", "h3", "title"])
            ch_title = clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Chapter {idx}")
            chapters.append(ChapterContent(title=ch_title, body_html=_serialize_contents_no_comments(body)))
    book = ConvertedBook(
        title=meta["title"] or fallback_title,
        author=meta["author"],
        language=meta["language"],
        description=meta["description"],
        year=meta["year"],
        genre=meta["genre"],
        identifiers=meta["identifiers"],
        cover=cover_tuple,
        chapters=chapters,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format=source_format)


def _fb2_href(el) -> str:
    for k, v in el.attrib.items():
        if k.rsplit("}", 1)[-1].lower() == "href":
            return v.strip()
    return ""


def _fb2_render_inline(el, image_map: dict[str, str], used_images: set[str]) -> str:
    parts: list[str] = []
    if el.text:
        parts.append(html.escape(clean_xml_text(el.text), quote=False))
    for child in el:
        name = localname(child.tag)
        inner = _fb2_render_inline(child, image_map, used_images)
        if name == "emphasis":
            parts.append(f"<em>{inner}</em>")
        elif name == "strong":
            parts.append(f"<strong>{inner}</strong>")
        elif name == "strikethrough":
            parts.append(f"<del>{inner}</del>")
        elif name == "sup":
            parts.append(f"<sup>{inner}</sup>")
        elif name == "sub":
            parts.append(f"<sub>{inner}</sub>")
        elif name == "code":
            parts.append(f"<code>{inner}</code>")
        elif name == "image":
            ref = _fb2_href(child).lstrip("#")
            if ref in image_map:
                used_images.add(ref)
                parts.append(f'<img src="{html.escape(image_map[ref], quote=True)}" alt=""/>')
        else:
            parts.append(inner)
        if child.tail:
            parts.append(html.escape(clean_xml_text(child.tail), quote=False))
    return "".join(parts)


def _fb2_render_block(child, image_map: dict[str, str], used_images: set[str], depth: int = 1) -> str:
    name = localname(child.tag)
    if name == "title":
        heading_level = min(depth, 4)
        text = " ".join(" ".join(child.itertext()).split()).strip()
        return f"<h{heading_level}>{html.escape(clean_xml_text(text), quote=False)}</h{heading_level}>" if text else ""
    if name == "subtitle":
        inner = _fb2_render_inline(child, image_map, used_images).strip()
        return f"<h3>{inner}</h3>" if inner else ""
    if name == "p":
        inner = _fb2_render_inline(child, image_map, used_images).strip()
        return f"<p>{inner}</p>" if inner else ""
    if name == "empty-line":
        return "<hr/>"
    if name in ("epigraph", "cite"):
        inner = _fb2_render_blocks(child, image_map, used_images, depth + 1)
        return f"<blockquote>{inner}</blockquote>" if inner else ""
    if name == "text-author":
        inner = _fb2_render_inline(child, image_map, used_images).strip()
        return f"<p><em>{inner}</em></p>" if inner else ""
    if name == "poem":
        stanzas: list[str] = []
        for st in child:
            sname = localname(st.tag)
            if sname == "title":
                poem_title = clean_xml_text(" ".join(st.itertext()).strip())
                if poem_title:
                    stanzas.append(f"<h4>{html.escape(poem_title, quote=False)}</h4>")
            elif sname == "stanza":
                lines = [_fb2_render_inline(v, image_map, used_images).strip() for v in st if localname(v.tag) == "v"]
                if lines:
                    stanzas.append("<p>" + "<br/>".join(lines) + "</p>")
        return ("<blockquote>" + "\n".join(stanzas) + "</blockquote>") if stanzas else ""
    if name == "table":
        rows_html: list[str] = []
        for tr in child:
            if localname(tr.tag) != "tr":
                continue
            cells: list[str] = []
            for cell in tr:
                ctag = localname(cell.tag)
                if ctag in ("th", "td"):
                    cells.append(f"<{ctag}>{_fb2_render_inline(cell, image_map, used_images).strip()}</{ctag}>")
            if cells:
                rows_html.append("<tr>" + "".join(cells) + "</tr>")
        return ("<table>" + "".join(rows_html) + "</table>") if rows_html else ""
    if name == "image":
        ref = _fb2_href(child).lstrip("#")
        if ref in image_map:
            used_images.add(ref)
            return f'<figure><img src="{html.escape(image_map[ref], quote=True)}" alt=""/></figure>'
        return ""
    if name == "section":
        return _fb2_render_blocks(child, image_map, used_images, min(depth + 1, 4))
    return ""


def _fb2_render_blocks(el, image_map: dict[str, str], used_images: set[str], depth: int = 1) -> str:
    out = [_fb2_render_block(child, image_map, used_images, depth) for child in el]
    return "\n".join(x for x in out if x)


def _fb2_collect_section_chapters(
    sec,
    image_map: dict[str, str],
    used_images: set[str],
    chapters: list[ChapterContent],
    prefix: str = "",
) -> None:
    """Recursively split FB2 nested <section> containers (e.g. Part -> Chapter) into clean chapters."""
    t_el = next((c for c in sec if localname(c.tag) == "title"), None)
    sec_title = clean_title(
        " ".join("".join(t_el.itertext()).split()) if t_el is not None else "",
        fallback=f"Chapter {len(chapters) + 1}",
    )
    child_secs = [c for c in sec if localname(c.tag) == "section"]
    if child_secs:
        intro_parts = [
            part for child in sec
            if localname(child.tag) != "section"
            and (part := _fb2_render_block(child, image_map, used_images, depth=1).strip())
        ]
        intro_html = "\n".join(intro_parts)
        non_title_children = [c for c in sec if localname(c.tag) not in ("section", "title")]
        if non_title_children and intro_html.strip():
            full_t = f"{prefix} — {sec_title}" if prefix else sec_title
            chapters.append(ChapterContent(title=full_t, body_html=intro_html))
        next_prefix = sec_title if len(child_secs) >= 2 else prefix
        for sub in child_secs:
            _fb2_collect_section_chapters(sub, image_map, used_images, chapters, prefix=next_prefix)
        return

    sec_html = _fb2_render_blocks(sec, image_map, used_images, depth=1)
    if sec_html.strip():
        full_t = f"{prefix}: {sec_title}" if (prefix and prefix.lower() != sec_title.lower() and not sec_title.lower().startswith(prefix.lower())) else sec_title
        chapters.append(ChapterContent(title=full_t, body_html=sec_html))


def convert_fb2_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a FictionBook 2 (.fb2) XML file into EPUB3."""
    _check_file_size_limit(src_path)
    raw = src_path.read_bytes()
    root = etree.fromstring(raw, parser=safe_xml_parser(recover=True))
    if root is None:
        raise ValueError(f"Could not parse FB2 XML: {src_path.name}")

    # Extract embedded base64 raster binaries safely (never allowing SVG/HTML or dot-traversal IDs)
    image_map: dict[str, str] = {}
    binary_raw: dict[str, tuple[bytes, str]] = {}
    used_hrefs: set[str] = set()
    bin_seq = 0
    for el in root:
        if localname(el.tag) == "binary":
            bid = (el.get("id") or "").strip()
            if not bid:
                continue
            b64_text = "".join("".join(el.itertext()).split())
            if not b64_text:
                continue
            pad = (-len(b64_text)) % 4
            try:
                data = base64.b64decode(b64_text + ("=" * pad))
            except (binascii.Error, ValueError):
                continue
            if not data or len(data) > 16 * 1024 * 1024:
                continue
            mt = media_type_for_bytes(data)
            if mt not in ALLOWED_IMAGE_MEDIA_TYPES:
                continue
            binary_raw[bid] = (data, mt)
            bin_seq += 1
            safe_id = re.sub(r"[^A-Za-z0-9_-]+", "_", bid).strip("._-")
            if not safe_id:
                safe_id = f"bin-{bin_seq:04d}"
            ext = ext_for_media_type(mt)
            href = f"images/{safe_id}{ext}"
            if href in used_hrefs or safe_id == "cover":
                href = f"images/bin-{bin_seq:04d}{ext}"
            used_hrefs.add(href)
            image_map[bid] = href

    title = title_from_filename(src_path)
    authors: list[str] = []
    lang = "en"
    desc = ""
    genre = ""
    year = 0
    series = ""
    series_idx = 0.0
    identifiers: list[str] = []
    cover_tuple: tuple[bytes, str] | None = None

    desc_el = next((c for c in root if localname(c.tag) == "description"), None)
    title_info = next((c for c in desc_el if localname(c.tag) == "title-info"), None) if desc_el is not None else None
    publish_info = next((c for c in desc_el if localname(c.tag) == "publish-info"), None) if desc_el is not None else None
    if publish_info is not None:
        for child in publish_info:
            if localname(child.tag) == "isbn":
                isbn_val = " ".join("".join(child.itertext()).split()).strip()
                if isbn_val and isbn_val not in identifiers:
                    identifiers.append(isbn_val)

    if title_info is not None:
        for child in title_info:
            cname = localname(child.tag)
            if cname == "book-title":
                t = " ".join("".join(child.itertext()).split()).strip()
                if t:
                    title = t
            elif cname == "author":
                parts = []
                for sub in ("first-name", "middle-name", "last-name"):
                    sub_el = next((x for x in child if localname(x.tag) == sub), None)
                    if sub_el is not None and (sub_el.text or "").strip():
                        parts.append(sub_el.text.strip())
                if not parts:
                    nick = next((x for x in child if localname(x.tag) == "nickname"), None)
                    if nick is not None and (nick.text or "").strip():
                        parts.append(nick.text.strip())
                if parts:
                    authors.append(" ".join(parts))
            elif cname == "lang" and (child.text or "").strip():
                lang = child.text.strip()
            elif cname == "genre" and not genre and (child.text or "").strip():
                genre = child.text.strip().replace("_", " ").title()
            elif cname == "annotation":
                desc = " ".join("".join(child.itertext()).split()).strip()
            elif cname == "date":
                raw_dt = (child.get("value") or "") + " " + "".join(child.itertext())
                m_yr = re.search(r"\b((?:1[0-9]|20)\d{2})\b", raw_dt)
                if m_yr:
                    year = int(m_yr.group(1))
            elif cname == "sequence" and not series:
                sname = (child.get("name") or "").strip()
                if sname:
                    series = sname
                    try:
                        v = float((child.get("number") or "0").strip())
                        if math.isfinite(v) and v > 0:
                            series_idx = v
                    except ValueError:
                        pass
            elif cname == "coverpage" and cover_tuple is None:
                for img in child:
                    if localname(img.tag) == "image":
                        ref = _fb2_href(img).lstrip("#")
                        if ref in binary_raw:
                            cover_tuple = binary_raw[ref]
                            break

    chapters: list[ChapterContent] = []
    used_images: set[str] = set()
    for body in root:
        if localname(body.tag) != "body":
            continue
        bname = (body.get("name") or "").strip().lower()
        if bname == "notes":
            continue
        sections = [c for c in body if localname(c.tag) == "section"]
        if sections:
            for sec in sections:
                _fb2_collect_section_chapters(sec, image_map, used_images, chapters)
        else:
            b_html = _fb2_render_blocks(body, image_map, used_images, depth=1)
            if b_html.strip():
                chapters.append(ChapterContent(title=title, body_html=b_html))

    # Only pack inline-referenced images into resources (avoids duplicating unused cover bytes)
    resources: dict[str, tuple[bytes, str]] = {
        image_map[bid]: binary_raw[bid]
        for bid in sorted(used_images)
        if bid in binary_raw and bid in image_map
    }

    book = ConvertedBook(
        title=title,
        author=", ".join(authors),
        language=lang,
        description=desc,
        year=year,
        genre=genre,
        series=series,
        series_index=series_idx,
        identifiers=identifiers,
        cover=cover_tuple,
        chapters=chapters,
        resources=resources,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="fb2")


def _docx_render_runs(runs) -> str:
    parts: list[str] = []
    for run in runs:
        text = clean_xml_text(run.text or "")
        if not text:
            continue
        esc = html.escape(text, quote=False)
        if run.bold and run.italic:
            parts.append(f"<strong><em>{esc}</em></strong>")
        elif run.bold:
            parts.append(f"<strong>{esc}</strong>")
        elif run.italic:
            parts.append(f"<em>{esc}</em>")
        else:
            parts.append(esc)
    return "".join(parts)


def _docx_paragraph_inline_html(para) -> str:
    """Render both plain runs and <w:hyperlink> child runs so hyperlinked text is never dropped."""
    from docx.text.hyperlink import Hyperlink

    parts: list[str] = []
    for item in para.iter_inner_content():
        if isinstance(item, Hyperlink):
            parts.append(_docx_render_runs(item.runs))
        else:
            parts.append(_docx_render_runs([item]))
    return "".join(parts).strip()


def _docx_table_html(table) -> str:
    rows_html: list[str] = []
    for r_idx, row in enumerate(table.rows):
        cells_html: list[str] = []
        cell_tag = "th" if r_idx == 0 else "td"
        for cell in row.cells:
            cell_text = " ".join(clean_xml_text(p.text or "").strip() for p in cell.paragraphs if (p.text or "").strip())
            cells_html.append(f"<{cell_tag}>{html.escape(cell_text, quote=False)}</{cell_tag}>")
        if any(c != f"<{cell_tag}></{cell_tag}>" for c in cells_html):
            rows_html.append("<tr>" + "".join(cells_html) + "</tr>")
    return ("<table>" + "".join(rows_html) + "</table>") if rows_html else ""


def convert_docx_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a .docx Word document into clean semantic EPUB3."""
    from docx import Document
    from docx.table import Table

    _check_zip_uncompressed_limit(src_path)
    doc = Document(str(src_path))
    props = doc.core_properties
    title = clean_title(props.title or "", fallback=title_from_filename(src_path))
    author = clean_xml_text(props.author or "").strip()
    desc = clean_xml_text(props.comments or props.subject or "").strip()
    year = props.created.year if props.created and props.created.year >= 1000 else 0

    h1_count = 0
    h2_count = 0
    for p in doc.paragraphs:
        sname = (p.style.name if p.style else "") or ""
        if sname.lower() == "heading 1" and p.text.strip():
            h1_count += 1
        elif sname.lower() == "heading 2" and p.text.strip():
            h2_count += 1

    # If a doc has 1 Heading 1 (title) and multiple Heading 2 chapters, split on Heading 2
    split_style = "heading 1" if (h1_count >= 2 or (h1_count == 1 and h2_count < 2)) else ("heading 2" if h2_count >= 2 else "")

    chapters: list[ChapterContent] = []
    cur_title = title
    cur_blocks: list[str] = []
    in_list: str | None = None

    def close_list():
        nonlocal in_list
        if in_list:
            cur_blocks.append(f"</{in_list}>")
            in_list = None

    def flush_chapter():
        nonlocal cur_blocks
        close_list()
        if cur_blocks:
            chapters.append(ChapterContent(title=cur_title, body_html="\n".join(cur_blocks)))
            cur_blocks = []

    for item in doc.iter_inner_content():
        if isinstance(item, Table):
            tbl = _docx_table_html(item)
            if tbl:
                close_list()
                cur_blocks.append(tbl)
            continue

        p = item
        sname = ((p.style.name if p.style else "") or "").strip().lower()
        if sname.startswith("toc"):
            continue
        raw_text = " ".join(clean_xml_text(p.text or "").split()).strip()
        if not raw_text:
            continue
        if _SCENE_BREAK_RE.match(raw_text):
            close_list()
            cur_blocks.append("<hr/>")
            continue

        if sname == "title" and not chapters and not cur_blocks:
            title = raw_text
            cur_title = raw_text
            cur_blocks.append(f"<h1>{html.escape(raw_text, quote=False)}</h1>")
            continue

        if split_style and sname == split_style:
            if cur_blocks:
                flush_chapter()
            cur_title = raw_text
            cur_blocks.append(f"<h1>{html.escape(raw_text, quote=False)}</h1>")
            continue

        if sname.startswith("heading "):
            close_list()
            try:
                lvl = max(2, min(4, int(sname.split()[-1])))
            except ValueError:
                lvl = 2
            cur_blocks.append(f"<h{lvl}>{html.escape(raw_text, quote=False)}</h{lvl}>")
            continue

        inline = _docx_paragraph_inline_html(p) or html.escape(raw_text, quote=False)
        if "list bullet" in sname:
            if in_list != "ul":
                close_list()
                cur_blocks.append("<ul>")
                in_list = "ul"
            cur_blocks.append(f"<li>{inline}</li>")
        elif "list number" in sname:
            if in_list != "ol":
                close_list()
                cur_blocks.append("<ol>")
                in_list = "ol"
            cur_blocks.append(f"<li>{inline}</li>")
        elif "quote" in sname:
            close_list()
            cur_blocks.append(f"<blockquote><p>{inline}</p></blockquote>")
        else:
            close_list()
            cur_blocks.append(f"<p>{inline}</p>")

    flush_chapter()

    book = ConvertedBook(
        title=title,
        author=author,
        description=desc,
        year=year,
        chapters=chapters,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="docx")


def _parse_yaml_frontmatter(text: str) -> tuple[dict[str, str], str]:
    m = _FRONTMATTER_RE.match(text)
    if not m:
        return {}, text
    meta: dict[str, str] = {}
    for line in m.group(1).splitlines():
        if ":" not in line or line.lstrip().startswith("#"):
            continue
        k, v = line.split(":", 1)
        k = k.strip().lower()
        v = v.strip().strip('"').strip("'")
        if k and v:
            meta[k] = v
    return meta, text[m.end():]


def convert_markdown_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert Markdown (.md / .markdown) with optional YAML frontmatter into EPUB3."""
    from markdown_it import MarkdownIt

    raw_text = _decode_text_file(src_path)
    fm, body_md = _parse_yaml_frontmatter(raw_text)

    md = MarkdownIt("commonmark", {"html": False, "typographer": False}).enable(["table", "strikethrough"])
    rendered_html = md.render(body_md)
    soup = BeautifulSoup(rendered_html, "lxml")
    body = soup.body or soup

    fallback_title = title_from_filename(src_path)
    title = fm.get("title") or ""
    if not title:
        first_h1 = body.find("h1")
        if first_h1:
            title = clean_title(first_h1.get_text(" ", strip=True), fallback=fallback_title)
        else:
            title = fallback_title
    author = fm.get("author") or fm.get("creator") or ""
    lang = fm.get("language") or fm.get("lang") or "en"
    desc = fm.get("description") or fm.get("summary") or ""
    series = fm.get("series") or ""
    series_idx = 0.0
    if fm.get("series_index"):
        try:
            v = float(fm["series_index"])
            if math.isfinite(v) and v > 0:
                series_idx = v
        except ValueError:
            pass
    year = 0
    m_yr = re.search(r"\b((?:1[0-9]|20)\d{2})\b", fm.get("year") or fm.get("date") or "")
    if m_yr:
        year = int(m_yr.group(1))

    chapters = _split_html_by_headings_or_breaks(body, title)
    book = ConvertedBook(
        title=title,
        author=author,
        language=lang,
        description=desc,
        year=year,
        series=series,
        series_index=series_idx,
        chapters=chapters,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="md")


def convert_html_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a standalone HTML article or ebook into clean EPUB3."""
    raw = _decode_text_file(src_path)
    soup = BeautifulSoup(raw, "lxml")

    # Strip non-content / unsafe elements first (e.g. so <svg><title> is never mistaken for <head><title>)
    for tag in soup.find_all(["script", "style", "noscript", "nav", "footer", "aside", "form", "iframe", "svg", "template"]):
        tag.decompose()

    fallback_title = title_from_filename(src_path)
    title = ""
    head_title = soup.head.find("title") if soup.head else None
    if head_title and head_title.string:
        title = clean_title(head_title.string, fallback="")
    author = ""
    desc = ""
    lang = (soup.html.get("lang") or soup.html.get("xml:lang") or "en") if soup.html else "en"

    for m in soup.find_all("meta"):
        mname = (m.get("name") or m.get("property") or "").strip().lower()
        content = (m.get("content") or "").strip()
        if not content:
            continue
        if mname in ("og:title", "dc.title") and not title:
            title = content
        elif mname in ("author", "dc.creator", "article:author") and not author:
            author = content
        elif mname in ("description", "og:description", "dc.description") and not desc:
            desc = content

    body = soup.body or soup
    total_len = len(body.get_text(" ", strip=True))
    best_root = body
    for cand_tag in ("article", "main"):
        cand = body.find(cand_tag)
        if cand is not None:
            cand_len = len(cand.get_text(" ", strip=True))
            if cand_len >= max(200, int(total_len * 0.4)):
                best_root = cand
                break

    if not title:
        h1 = best_root.find("h1")
        title = clean_title(h1.get_text(" ", strip=True) if h1 else "", fallback=fallback_title)

    chapters = _split_html_by_headings_or_breaks(best_root, title)
    book = ConvertedBook(
        title=title,
        author=author,
        language=lang,
        description=desc,
        chapters=chapters,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="html")


def _decode_text_file(path: Path) -> str:
    _check_file_size_limit(path)
    raw = path.read_bytes()
    if raw.startswith(b"\xef\xbb\xbf"):
        return raw[3:].decode("utf-8", errors="replace")
    if raw.startswith((b"\xff\xfe", b"\xfe\xff")):
        try:
            return raw.decode("utf-16")
        except UnicodeDecodeError:
            pass
    try:
        return raw.decode("utf-8")
    except UnicodeDecodeError:
        pass
    try:
        from charset_normalizer import from_bytes

        best = from_bytes(raw).best()
        if best is not None:
            return str(best)
    except (ImportError, LookupError, ValueError, UnicodeError):
        pass
    return raw.decode("cp1252", errors="replace")


def _extract_gutenberg_txt_meta(text: str) -> tuple[dict[str, str], str]:
    """Strip Project Gutenberg boilerplate header/footer if present and extract Title/Author."""
    meta: dict[str, str] = {}
    start_m = re.search(r"^\*{3}\s*START OF (?:THIS|THE) PROJECT GUTENBERG EBOOK[^\n]*\*{3}\s*$", text, re.I | re.M)
    if start_m:
        head = text[:start_m.start()]
        for key in ("Title", "Author", "Language"):
            km = re.search(rf"^{key}:\s*(.+)$", head, re.I | re.M)
            if km:
                meta[key.lower()] = km.group(1).strip()
        text = text[start_m.end():]
    end_m = re.search(r"^\*{3}\s*END OF (?:THIS|THE) PROJECT GUTENBERG EBOOK[^\n]*\*{3}\s*$", text, re.I | re.M)
    if end_m:
        text = text[:end_m.start()]
    return meta, text


def _heading_kind(para_lines: list[str]) -> str:
    """Return 'explicit' for Chapter/Part/underlined headings, 'caps' for short ALL-CAPS headings, else ''."""
    if not para_lines or len(para_lines) > 2:
        return ""
    joined = " ".join(l.strip() for l in para_lines).strip()
    if not joined or len(joined) > 120:
        return ""
    if _CHAPTER_LINE_RE.match(joined):
        return "explicit"
    if len(para_lines) == 2 and re.fullmatch(r"[=-]{3,}", para_lines[1].strip()):
        return "explicit"
    if (
        len(para_lines) == 1
        and 3 <= len(joined) <= 70
        and joined.isupper()
        and any(c.isalpha() for c in joined)
        and not joined.endswith((".", "!", "?", ","))
        and len(joined.split()) <= 10
    ):
        return "caps"
    return ""


def _plain_text_to_book(text: str, fallback_title: str) -> ConvertedBook:
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    pg_meta, text = _extract_gutenberg_txt_meta(text)

    title = pg_meta.get("title") or fallback_title
    author = pg_meta.get("author") or ""
    lang = pg_meta.get("language") or "en"
    if lang.lower().startswith("english"):
        lang = "en"

    raw_blocks: list[list[str]] = []
    cur: list[str] = []
    for line in text.split("\n"):
        if line.strip():
            cur.append(line.rstrip())
        else:
            if cur:
                raw_blocks.append(cur)
                cur = []
    if cur:
        raw_blocks.append(cur)

    # Only use ALL-CAPS lines as chapter splits if there are no explicit Chapter/Part headings
    has_explicit_headings = any(_heading_kind(b) == "explicit" for b in raw_blocks)

    chapters: list[ChapterContent] = []
    cur_ch_title = title
    cur_html: list[str] = []
    cur_prose_words = 0

    def flush():
        nonlocal cur_html, cur_prose_words
        if cur_html:
            chapters.append(ChapterContent(title=cur_ch_title, body_html="\n".join(cur_html)))
            cur_html = []
            cur_prose_words = 0

    for blk in raw_blocks:
        if len(blk) == 1 and _SCENE_BREAK_RE.match(blk[0]):
            cur_html.append("<hr/>")
            continue

        hkind = _heading_kind(blk)
        if hkind == "explicit" or (hkind == "caps" and not has_explicit_headings):
            heading_text = blk[0].strip() if (len(blk) == 2 and re.fullmatch(r"[=-]{3,}", blk[1].strip())) else " ".join(l.strip() for l in blk)
            cleaned_h = clean_title(heading_text, fallback=f"Chapter {len(chapters) + 1}")
            # Avoid turning consecutive ALL-CAPS title/byline blocks into 1-line stub chapters
            if cur_html and (hkind == "explicit" and cur_prose_words > 0 or cur_prose_words >= 20):
                flush()
                cur_ch_title = cleaned_h
                cur_html.append(f"<h1>{html.escape(cleaned_h, quote=False)}</h1>")
            elif not cur_html:
                cur_ch_title = cleaned_h
                cur_html.append(f"<h1>{html.escape(cleaned_h, quote=False)}</h1>")
            else:
                cur_html.append(f"<h2>{html.escape(cleaned_h, quote=False)}</h2>")
            continue

        joined = unwrap_lines(blk)
        if joined:
            cur_html.append(f"<p>{html.escape(joined, quote=False)}</p>")
            cur_prose_words += len(joined.split())

    flush()
    return ConvertedBook(title=title, author=author, language=lang, chapters=chapters)


def convert_txt_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a plain text (.txt) book or document into clean semantic EPUB3."""
    text = _decode_text_file(src_path)
    book = _plain_text_to_book(text, title_from_filename(src_path))
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="txt")


def convert_rtf_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a Rich Text Format (.rtf) document into clean semantic EPUB3."""
    from striprtf.striprtf import rtf_to_text

    raw = _decode_text_file(src_path)
    plain = rtf_to_text(raw)
    book = _plain_text_to_book(plain, title_from_filename(src_path))
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="rtf")


def convert_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert any supported non-EPUB ebook, document, or PDF into a valid EPUB3 at `out_epub`."""
    src_path = Path(src_path)
    out_epub = Path(out_epub)
    ext = src_path.suffix.lower()

    if ext == ".epub":
        if src_path.resolve() != out_epub.resolve():
            out_epub.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src_path, out_epub)
        return ConversionResult(epub_path=out_epub, source_format="epub")
    if ext in (".azw3", ".kf8", ".mobi"):
        return convert_mobi_to_epub(src_path, out_epub)
    if ext == ".fb2":
        return convert_fb2_to_epub(src_path, out_epub)
    if ext == ".docx":
        return convert_docx_to_epub(src_path, out_epub)
    if ext in (".md", ".markdown"):
        return convert_markdown_to_epub(src_path, out_epub)
    if ext in (".html", ".htm"):
        return convert_html_to_epub(src_path, out_epub)
    if ext == ".rtf":
        return convert_rtf_to_epub(src_path, out_epub)
    if ext == ".txt":
        return convert_txt_to_epub(src_path, out_epub)
    if ext == ".pdf":
        from .pdf_import import convert_pdf_to_epub

        return convert_pdf_to_epub(src_path, out_epub)

    supported = ", ".join(sorted(ALL_EBOOK_EXTS))
    raise ValueError(f"Unsupported ebook format {ext or src_path.name!r}. Supported formats: {supported}")
