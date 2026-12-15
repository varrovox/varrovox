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
import contextlib
import html
import io
import math
import mimetypes
import os
import posixpath
import re
import shutil
import struct
import tempfile
import urllib.parse
import uuid
import warnings
import zipfile
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Iterable

from bs4 import BeautifulSoup, Comment, Declaration, Doctype, NavigableString, ProcessingInstruction, Tag, XMLParsedAsHTMLWarning
from lxml import etree

warnings.filterwarnings("ignore", category=XMLParsedAsHTMLWarning)
warnings.filterwarnings("ignore", message=".*imghdr.*", category=DeprecationWarning)

NATIVE_EBOOK_EXTS = frozenset({".epub"})
REFLOWABLE_EBOOK_EXTS = frozenset({".azw3", ".kf8", ".mobi", ".fb2"})
DOC_CONVERT_EXTS = frozenset({".docx", ".md", ".markdown", ".txt", ".html", ".htm", ".rtf"})
PDF_EXTS = frozenset({".pdf"})
CONVERTIBLE_EBOOK_EXTS = REFLOWABLE_EBOOK_EXTS | DOC_CONVERT_EXTS | PDF_EXTS
ALL_EBOOK_EXTS = NATIVE_EBOOK_EXTS | CONVERTIBLE_EBOOK_EXTS

XHTML_NS = "http://www.w3.org/1999/xhtml"
EPUB_NS = "http://www.idpf.org/2007/ops"
OPF_NS = "http://www.idpf.org/2007/opf"
DC_NS = "http://purl.org/dc/elements/1.1/"
NCX_NS = "http://www.daisy.org/z3986/2005/ncx/"

# Bounds protecting the single-threaded worker from zip bombs and oversized raw documents
MAX_DOC_RAW_BYTES = 100 * 1024 * 1024         # 100 MiB raw text/XML/FB2/HTML/RTF/MD
MAX_ZIP_UNCOMPRESSED_BYTES = 200 * 1024 * 1024  # 200 MiB uncompressed ZIP payload (DOCX / unpacked EPUB)

SAFE_XML_PARSER = etree.XMLParser(resolve_entities=False, no_network=True, huge_tree=False)
SAFE_XML_RECOVER_PARSER = etree.XMLParser(recover=True, resolve_entities=False, no_network=True, huge_tree=False)

ALLOWED_IMAGE_MEDIA_TYPES = frozenset({"image/jpeg", "image/png", "image/gif", "image/webp"})
RESERVED_EPUB_FILENAMES = frozenset({"nav.xhtml", "toc.ncx", "content.opf", "style.css"})

DEFAULT_CSS = """\
body {
  font-family: Georgia, "Times New Roman", serif;
  line-height: 1.6;
  margin: 0;
  padding: 0;
}
h1, h2, h3, h4 {
  line-height: 1.25;
  margin-top: 1.4em;
  margin-bottom: 0.6em;
  page-break-after: avoid;
}
p {
  margin: 0 0 0.9em;
}
blockquote {
  margin: 1em 1.5em;
  font-style: italic;
}
hr {
  border: 0;
  border-top: 1px solid currentColor;
  opacity: 0.3;
  margin: 1.5em auto;
  width: 35%;
}
img {
  max-width: 100%;
  height: auto;
}
aside.footnote {
  font-size: 0.9em;
  margin-top: 1.2em;
  padding-top: 0.6em;
  border-top: 1px solid currentColor;
  opacity: 0.85;
}
"""

_UNSAFE_TAGS = frozenset({
    "script", "style", "iframe", "frame", "frameset", "object", "embed",
    "applet", "form", "input", "button", "select", "textarea", "meta", "link",
    "base", "noscript", "svg", "template", "head", "title",
})
_BAD_XML_CTRL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
_ASCII_WS_CTRL_RE = re.compile(r"[\x00-\x20]+")
_DATA_RASTER_RE = re.compile(r"^data:image/(?:png|jpe?g|gif|webp);base64,[a-z0-9+/=]+$", re.I)
_CHAPTER_LINE_RE = re.compile(
    r"^\s*(?:chapter|part|book|act|stave|letter|section)\s+(?:\d+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty)\b.*$"
    r"|^\s*(?:prologue|epilogue|preface|introduction|foreword|afterword|conclusion|acknowledgments?|appendix(?:\s+[a-z0-9]+)?)\s*:?\s*$",
    re.I,
)
_SCENE_BREAK_RE = re.compile(r"^\s*(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:~\s*){3,}|(?:•\s*){3,}|(?:#\s*){3,})\s*$")
_FRONTMATTER_RE = re.compile(r"\A---\s*\r?\n(.*?)\r?\n---\s*(?:\r?\n|\Z)", re.S)
_MBP_PAGEBREAK_RE = re.compile(r"<mbp:pagebreak\b[^>]*?(?:/>|>\s*</mbp:pagebreak>|>)", re.I)
_MBP_MARKER = '<div data-vv-pagebreak="1"></div>'


class DRMProtectedError(ValueError):
    """Raised when a user supplies a DRM-encrypted file."""


@dataclass
class ChapterContent:
    title: str
    body_html: str
    filename: str = ""


@dataclass
class ConvertedBook:
    title: str
    author: str = ""
    language: str = "en"
    description: str = ""
    year: int = 0
    genre: str = ""
    series: str = ""
    series_index: float = 0.0
    identifiers: list[str] = field(default_factory=list)
    cover: tuple[bytes, str] | None = None  # (bytes, media_type)
    chapters: list[ChapterContent] = field(default_factory=list)
    resources: dict[str, tuple[bytes, str]] = field(default_factory=dict)  # rel href -> (bytes, media_type)
    css: str = DEFAULT_CSS
    warnings: list[str] = field(default_factory=list)


@dataclass
class ConversionResult:
    epub_path: Path
    source_format: str
    warnings: list[str] = field(default_factory=list)


def is_supported_ebook(path: Path | str) -> bool:
    return Path(path).suffix.lower() in ALL_EBOOK_EXTS


def needs_conversion(path: Path | str) -> bool:
    return Path(path).suffix.lower() in CONVERTIBLE_EBOOK_EXTS


def _check_file_size_limit(path: Path, max_bytes: int = MAX_DOC_RAW_BYTES) -> None:
    sz = path.stat().st_size
    if sz > max_bytes:
        raise ValueError(f"{path.name} is too large ({sz // (1024 * 1024)} MiB; limit {max_bytes // (1024 * 1024)} MiB)")


def _check_zip_uncompressed_limit(path: Path, max_bytes: int = MAX_ZIP_UNCOMPRESSED_BYTES) -> None:
    with zipfile.ZipFile(path, "r") as zf:
        total = 0
        for info in zf.infolist():
            total += max(0, int(info.file_size))
            if total > max_bytes:
                raise ValueError(
                    f"{path.name} expands past the {max_bytes // (1024 * 1024)} MiB uncompressed safety limit"
                )


def _clean_xml_text(s: str) -> str:
    return _BAD_XML_CTRL_RE.sub("", s or "")


def _clean_title(raw: str, fallback: str = "Untitled") -> str:
    s = " ".join(_clean_xml_text(raw).split()).strip()
    return s or fallback


def _title_from_filename(path: Path) -> str:
    stem = path.stem
    stem = re.sub(r"[_]+", " ", stem)
    stem = re.sub(r"\s+", " ", stem).strip(" -_")
    return stem or "Untitled"


def _ext_for_media_type(mt: str) -> str:
    mt = (mt or "").split(";", 1)[0].strip().lower()
    if mt in ("image/jpeg", "image/jpg"):
        return ".jpg"
    if mt == "image/png":
        return ".png"
    if mt == "image/webp":
        return ".webp"
    if mt == "image/gif":
        return ".gif"
    return mimetypes.guess_extension(mt) or ".bin"


def _media_type_for_bytes(data: bytes, filename: str = "") -> str:
    if data.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if data.startswith((b"GIF87a", b"GIF89a")):
        return "image/gif"
    if len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    mt, _ = mimetypes.guess_type(filename)
    return mt or "application/octet-stream"


def _sanitize_uri(attr: str, raw_val: str) -> str:
    """Allowlist safe URIs for href/src after stripping ASCII whitespace/control characters
    (preventing WHATWG tab/newline bypasses such as `java\\tscript:` or `data:image/svg+xml`)."""
    val = _clean_xml_text(raw_val).strip()
    if not val:
        return ""
    compact = _ASCII_WS_CTRL_RE.sub("", val).lower()
    if not compact:
        return ""
    if attr == "href":
        if compact.startswith("#"):
            return val
        if compact.startswith(("http://", "https://", "mailto:")):
            return val
        # Allow relative local references (no scheme colon before first '/', '?', or '#')
        first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
        if ":" not in compact[:first_sep] and not compact.startswith("//"):
            return val
        return ""
    if attr == "src":
        if _DATA_RASTER_RE.match(compact):
            return compact
        first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
        if ":" not in compact[:first_sep] and not compact.startswith("//"):
            return val
        return ""
    return ""


def _sanitize_html_fragment(raw_html: str) -> str:
    """Parse an HTML fragment and emit strictly well-formed, script-free XHTML body inner markup."""
    cleaned = _clean_xml_text(raw_html)
    soup = BeautifulSoup(cleaned, "lxml")
    body = soup.body or soup

    for tag in list(body.find_all(True)):
        name = (tag.name or "").lower()
        if name in _UNSAFE_TAGS:
            tag.decompose()
            continue
        for attr in list(tag.attrs.keys()):
            alow = attr.lower()
            if alow.startswith("on") or alow in ("xmlns", "xml:base"):
                del tag.attrs[attr]
                continue
            if alow in ("href", "src"):
                safe = _sanitize_uri(alow, str(tag.attrs.get(attr) or ""))
                if safe:
                    tag.attrs[attr] = safe
                else:
                    del tag.attrs[attr]
        if name == "font":
            tag.name = "span"
            tag.attrs.clear()
        elif name == "center":
            tag.name = "div"

    parts: list[str] = []
    for child in body.contents:
        # Must check non-text NavigableString subclasses BEFORE str, because Comment inherits from str!
        if isinstance(child, (Comment, Declaration, Doctype, ProcessingInstruction)):
            continue
        if isinstance(child, str):
            text = _clean_xml_text(str(child))
            if text.strip():
                parts.append(f"<p>{html.escape(text.strip())}</p>")
        else:
            rendered = _bs_to_xhtml(child)
            if rendered:
                parts.append(rendered)
    return "\n".join(parts)


_VOID_XHTML_TAGS = frozenset({"br", "hr", "img", "col", "wbr"})
_ALLOWED_XHTML_TAGS = frozenset({
    "h1", "h2", "h3", "h4", "h5", "h6",
    "p", "div", "section", "article", "aside", "blockquote", "pre", "code",
    "ul", "ol", "li", "dl", "dt", "dd",
    "table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption",
    "figure", "figcaption", "hr", "br",
    "span", "em", "i", "strong", "b", "u", "s", "del", "ins", "sup", "sub",
    "small", "mark", "abbr", "cite", "q", "dfn", "kbd", "samp", "var", "time",
    "a", "img",
})
_ALLOWED_ATTRS = frozenset({
    "id", "class", "href", "src", "alt", "title", "colspan", "rowspan", "lang", "dir",
})


def _bs_to_xhtml(node) -> str:
    """Recursively serialize a BeautifulSoup node to strictly valid XHTML5."""
    if isinstance(node, (Comment, Declaration, Doctype, ProcessingInstruction)):
        return ""
    if isinstance(node, NavigableString):
        return html.escape(_clean_xml_text(str(node)), quote=False)
    if not isinstance(node, Tag):
        return ""

    name = (node.name or "").lower()
    if name in _UNSAFE_TAGS:
        return ""

    children_xml = "".join(_bs_to_xhtml(c) for c in node.contents)
    if name not in _ALLOWED_XHTML_TAGS:
        return children_xml

    attrs_parts: list[str] = []
    for k, v in node.attrs.items():
        klow = k.lower()
        if klow not in _ALLOWED_ATTRS:
            continue
        if isinstance(v, list):
            val = " ".join(str(x) for x in v if x)
        else:
            val = str(v)
        val = _clean_xml_text(val).strip()
        if klow in ("href", "src"):
            val = _sanitize_uri(klow, val)
            if not val:
                continue
        if not val and klow != "alt":
            continue
        if klow == "id":
            val = re.sub(r"[^A-Za-z0-9_.-]+", "-", val).strip("-")
            if not val or not val[0].isalpha():
                val = "id-" + val if val else ""
            if not val:
                continue
        attrs_parts.append(f' {klow}="{html.escape(val, quote=True)}"')
    attr_str = "".join(attrs_parts)

    if name in _VOID_XHTML_TAGS:
        return f"<{name}{attr_str}/>"
    return f"<{name}{attr_str}>{children_xml}</{name}>"


def _chapter_xhtml_bytes(title: str, body_inner_xhtml: str, lang: str = "en", has_css: bool = True) -> bytes:
    css_link = '<link rel="stylesheet" type="text/css" href="style.css"/>' if has_css else ""
    doc = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang or "en", quote=True)}" lang="{html.escape(lang or "en", quote=True)}">\n'
        "<head>\n"
        f"  <title>{html.escape(_clean_xml_text(title), quote=False)}</title>\n"
        f"  {css_link}\n"
        "</head>\n"
        "<body>\n"
        f"{body_inner_xhtml}\n"
        "</body>\n"
        "</html>\n"
    )
    raw = doc.encode("utf-8")
    try:
        etree.fromstring(raw, parser=SAFE_XML_PARSER)
        return raw
    except etree.XMLSyntaxError:
        safe_body = _sanitize_html_fragment(body_inner_xhtml)
        fallback = (
            '<?xml version="1.0" encoding="utf-8"?>\n'
            f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang or "en", quote=True)}">\n'
            f"<head><title>{html.escape(_clean_xml_text(title), quote=False)}</title>{css_link}</head>\n"
            f"<body>\n{safe_body}\n</body>\n</html>\n"
        )
        return fallback.encode("utf-8")


def build_epub3(book: ConvertedBook, out_path: Path) -> Path:
    """Write a standards-compliant EPUB 3.0 archive from a ConvertedBook."""
    out_path = Path(out_path)
    out_path.parent.mkdir(parents=True, exist_ok=True)

    title = _clean_title(book.title)
    author = _clean_xml_text(book.author).strip()
    lang = (_clean_xml_text(book.language).strip() or "en").split("_")[0]
    uid = _clean_xml_text(book.identifiers[0]).strip() if book.identifiers else ""
    if not uid:
        uid = f"urn:uuid:{uuid.uuid4()}"
    modified = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    chapters = [c for c in book.chapters if (c.body_html or "").strip()]
    if not chapters:
        chapters = [ChapterContent(title=title, body_html=f"<h1>{html.escape(title)}</h1><p>(Empty document)</p>")]

    # Reserve EPUB structural filenames so no chapter or resource can collide with them
    used_names: set[str] = set(RESERVED_EPUB_FILENAMES)
    numbered_chapters: list[tuple[str, str, bytes]] = []
    for idx, ch in enumerate(chapters, 1):
        fname = ch.filename or f"ch{idx:04d}.xhtml"
        if not fname.endswith(".xhtml"):
            fname = f"ch{idx:04d}.xhtml"
        fname = posixpath.basename(fname)
        if fname in used_names:
            fname = f"ch{idx:04d}.xhtml"
        while fname in used_names:
            fname = f"ch{idx:04d}-{uuid.uuid4().hex[:6]}.xhtml"
        used_names.add(fname)
        ch_title = _clean_title(ch.title, fallback=f"Chapter {idx}")
        body_xhtml = _sanitize_html_fragment(ch.body_html)
        if not body_xhtml.strip():
            body_xhtml = f"<h1>{html.escape(ch_title)}</h1>"
        xhtml_bytes = _chapter_xhtml_bytes(ch_title, body_xhtml, lang=lang, has_css=bool(book.css))
        numbered_chapters.append((fname, ch_title, xhtml_bytes))

    manifest_lines: list[str] = [
        '    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>',
        '    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>',
    ]
    if book.css:
        manifest_lines.append('    <item id="css" href="style.css" media-type="text/css"/>')

    cover_href = ""
    cover_bytes: bytes | None = None
    if book.cover and book.cover[0]:
        c_bytes, c_mt = book.cover
        c_ext = _ext_for_media_type(c_mt)
        cover_href = f"images/cover{c_ext}"
        cover_bytes = c_bytes
        used_names.add(cover_href)
        manifest_lines.append(
            f'    <item id="cover-image" href="{cover_href}" media-type="{html.escape(c_mt, quote=True)}" properties="cover-image"/>'
        )

    spine_lines: list[str] = []
    nav_items: list[str] = []
    ncx_points: list[str] = []
    for idx, (fname, ch_title, _) in enumerate(numbered_chapters, 1):
        cid = f"ch{idx:04d}"
        manifest_lines.append(f'    <item id="{cid}" href="{html.escape(fname, quote=True)}" media-type="application/xhtml+xml"/>')
        spine_lines.append(f'    <itemref idref="{cid}"/>')
        esc_title = html.escape(ch_title, quote=False)
        esc_href = html.escape(fname, quote=True)
        nav_items.append(f'      <li><a href="{esc_href}">{esc_title}</a></li>')
        ncx_points.append(
            f'    <navPoint id="navPoint-{idx}" playOrder="{idx}">'
            f"<navLabel><text>{esc_title}</text></navLabel>"
            f'<content src="{esc_href}"/>'
            "</navPoint>"
        )

    safe_resources: list[tuple[str, bytes, str]] = []
    for r_idx, (href, (rdata, rmt)) in enumerate(sorted(book.resources.items()), 1):
        if not href or "\\" in href or "\x00" in href:
            continue
        norm = posixpath.normpath(href.lstrip("/"))
        if norm in ("", ".", "..") or norm.startswith("..") or norm in used_names:
            continue
        used_names.add(norm)
        safe_resources.append((norm, rdata, rmt))
        manifest_lines.append(
            f'    <item id="res{r_idx:04d}" href="{html.escape(norm, quote=True)}" media-type="{html.escape(rmt, quote=True)}"/>'
        )

    meta_lines = [
        f'    <dc:identifier id="bookid">{html.escape(uid, quote=False)}</dc:identifier>',
        f"    <dc:title>{html.escape(title, quote=False)}</dc:title>",
        f"    <dc:language>{html.escape(lang, quote=False)}</dc:language>",
        f'    <meta property="dcterms:modified">{modified}</meta>',
    ]
    for extra_id in book.identifiers[1:]:
        cleaned_id = _clean_xml_text(extra_id).strip()
        if cleaned_id:
            meta_lines.append(f"    <dc:identifier>{html.escape(cleaned_id, quote=False)}</dc:identifier>")
    if author:
        meta_lines.append(f"    <dc:creator>{html.escape(author, quote=False)}</dc:creator>")
    if book.description:
        meta_lines.append(f"    <dc:description>{html.escape(_clean_xml_text(book.description), quote=False)}</dc:description>")
    if book.year and book.year >= 1000:
        meta_lines.append(f"    <dc:date>{int(book.year):04d}</dc:date>")
    if book.genre:
        meta_lines.append(f"    <dc:subject>{html.escape(_clean_xml_text(book.genre), quote=False)}</dc:subject>")
    if book.series:
        s_clean = _clean_xml_text(book.series).strip()
        meta_lines.append(f'    <meta property="belongs-to-collection" id="series">{html.escape(s_clean, quote=False)}</meta>')
        meta_lines.append(f'    <meta name="calibre:series" content="{html.escape(s_clean, quote=True)}"/>')
        if math.isfinite(book.series_index) and book.series_index > 0:
            sidx = str(int(book.series_index)) if float(book.series_index).is_integer() else f"{book.series_index:g}"
            meta_lines.append(f'    <meta refines="#series" property="group-position">{sidx}</meta>')
            meta_lines.append(f'    <meta name="calibre:series_index" content="{sidx}"/>')
    if cover_href:
        meta_lines.append('    <meta name="cover" content="cover-image"/>')

    opf_xml = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<package xmlns="{OPF_NS}" xmlns:dc="{DC_NS}" version="3.0" unique-identifier="bookid">\n'
        "  <metadata>\n"
        + "\n".join(meta_lines) + "\n"
        "  </metadata>\n"
        "  <manifest>\n"
        + "\n".join(manifest_lines) + "\n"
        "  </manifest>\n"
        '  <spine toc="ncx">\n'
        + "\n".join(spine_lines) + "\n"
        "  </spine>\n"
        "</package>\n"
    )

    nav_xhtml = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang, quote=True)}">\n'
        f"<head><title>{html.escape(title, quote=False)}</title></head>\n"
        "<body>\n"
        '  <nav epub:type="toc" id="toc">\n'
        "    <h1>Table of Contents</h1>\n"
        "    <ol>\n"
        + "\n".join(nav_items) + "\n"
        "    </ol>\n"
        "  </nav>\n"
        "</body>\n"
        "</html>\n"
    )

    ncx_xml = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<ncx xmlns="{NCX_NS}" version="2005-1">\n'
        "  <head>\n"
        f'    <meta name="dtb:uid" content="{html.escape(uid, quote=True)}"/>\n'
        '    <meta name="dtb:depth" content="1"/>\n'
        '    <meta name="dtb:totalPageCount" content="0"/>\n'
        '    <meta name="dtb:maxPageNumber" content="0"/>\n'
        "  </head>\n"
        f"  <docTitle><text>{html.escape(title, quote=False)}</text></docTitle>\n"
        "  <navMap>\n"
        + "\n".join(ncx_points) + "\n"
        "  </navMap>\n"
        "</ncx>\n"
    )

    container_xml = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        '<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">\n'
        "  <rootfiles>\n"
        '    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>\n'
        "  </rootfiles>\n"
        "</container>\n"
    )

    fd, tmp_name = tempfile.mkstemp(dir=str(out_path.parent), prefix=".varrovox-epub-", suffix=".tmp")
    os.close(fd)
    tmp_path = Path(tmp_name)
    try:
        with zipfile.ZipFile(tmp_path, "w") as zf:
            zf.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
            zf.writestr("META-INF/container.xml", container_xml.encode("utf-8"), compress_type=zipfile.ZIP_DEFLATED)
            zf.writestr("OEBPS/content.opf", opf_xml.encode("utf-8"), compress_type=zipfile.ZIP_DEFLATED)
            zf.writestr("OEBPS/nav.xhtml", nav_xhtml.encode("utf-8"), compress_type=zipfile.ZIP_DEFLATED)
            zf.writestr("OEBPS/toc.ncx", ncx_xml.encode("utf-8"), compress_type=zipfile.ZIP_DEFLATED)
            if book.css:
                zf.writestr("OEBPS/style.css", book.css.encode("utf-8"), compress_type=zipfile.ZIP_DEFLATED)
            for fname, _, xbytes in numbered_chapters:
                zf.writestr(f"OEBPS/{fname}", xbytes, compress_type=zipfile.ZIP_DEFLATED)
            if cover_href and cover_bytes is not None:
                zf.writestr(f"OEBPS/{cover_href}", cover_bytes, compress_type=zipfile.ZIP_STORED)
            for rhref, rbytes, _ in safe_resources:
                zf.writestr(f"OEBPS/{rhref}", rbytes, compress_type=zipfile.ZIP_STORED)
        os.replace(tmp_path, out_path)
    finally:
        if tmp_path.exists():
            tmp_path.unlink(missing_ok=True)
    return out_path


# ---------------------------------------------------------------------------
# MOBI / AZW3 / KF8 (DRM-free)
# ---------------------------------------------------------------------------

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


def _repair_epub_toc_if_needed(epub_path: Path, fallback_title: str) -> bool:
    """Verify an unpacked EPUB opens with `Epub` and has a usable TOC.
    Returns True if valid (or repaired in place), False if a full rebuild is needed.
    """
    from .epub import Epub

    try:
        _check_zip_uncompressed_limit(epub_path)
        with Epub(epub_path) as ep:
            if not ep.spine:
                return False
            try:
                toc = ep.toc_tree()
                if toc:
                    return True
            except Exception:
                pass
            spine_titles: list[tuple[str, str]] = []
            for idx, href in enumerate(ep.spine, 1):
                raw = ep.zip.read(href)
                soup = BeautifulSoup(raw, "lxml")
                h = soup.find(["h1", "h2", "h3", "title"])
                ch_title = _clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Section {idx}")
                spine_titles.append((ch_title, href))
            opf_path = ep.opf_path
            opf_base = ep.base
            title = ep.dc("title") or fallback_title
            lang = ep.dc("language") or "en"
    except Exception:
        return False

    nav_rel = "varrovox_nav.xhtml"
    nav_href = posixpath.normpath(posixpath.join(opf_base, nav_rel))
    li_lines = []
    for ch_title, href in spine_titles:
        rel = posixpath.relpath(href, opf_base) if opf_base else href
        li_lines.append(f'      <li><a href="{html.escape(rel, quote=True)}">{html.escape(ch_title, quote=False)}</a></li>')
    nav_bytes = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang, quote=True)}">\n'
        f"<head><title>{html.escape(title, quote=False)}</title></head>\n"
        '<body><nav epub:type="toc" id="toc"><h1>Table of Contents</h1><ol>\n'
        + "\n".join(li_lines) + "\n</ol></nav></body></html>\n"
    ).encode("utf-8")

    fd, tmp_name = tempfile.mkstemp(dir=str(epub_path.parent), prefix=".varrovox-repair-", suffix=".epub")
    os.close(fd)
    tmp_path = Path(tmp_name)
    try:
        with zipfile.ZipFile(epub_path, "r") as zin, zipfile.ZipFile(tmp_path, "w") as zout:
            opf_raw = zin.read(opf_path)
            opf_root = etree.fromstring(opf_raw, parser=SAFE_XML_PARSER)
            manifest = opf_root.find(f"{{{OPF_NS}}}manifest")
            if manifest is None:
                return False
            # Strip `nav` from any pre-existing broken/empty nav item so Epub.toc_tree() picks ours
            for item in list(manifest):
                if item.tag == f"{{{OPF_NS}}}item":
                    if (item.get("href") or "").strip() == nav_rel:
                        manifest.remove(item)
                        continue
                    props = [p for p in (item.get("properties") or "").split() if p != "nav"]
                    if props:
                        item.set("properties", " ".join(props))
                    elif "properties" in item.attrib:
                        del item.attrib["properties"]
            nav_el = etree.SubElement(manifest, f"{{{OPF_NS}}}item")
            nav_el.set("id", "varrovox-synthesized-nav")
            nav_el.set("href", nav_rel)
            nav_el.set("media-type", "application/xhtml+xml")
            nav_el.set("properties", "nav")
            new_opf = etree.tostring(opf_root, xml_declaration=True, encoding="utf-8")

            zout.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
            for info in zin.infolist():
                if info.filename in ("mimetype", nav_href):
                    continue
                if info.filename == opf_path:
                    zout.writestr(info.filename, new_opf, compress_type=zipfile.ZIP_DEFLATED)
                else:
                    zout.writestr(info, zin.read(info.filename))
            zout.writestr(nav_href, nav_bytes, compress_type=zipfile.ZIP_DEFLATED)
        os.replace(tmp_path, epub_path)
        return True
    except Exception:
        tmp_path.unlink(missing_ok=True)
        return False


def _parse_opf_metadata_bytes(opf_bytes: bytes) -> dict:
    meta: dict = {
        "title": "",
        "author": "",
        "language": "en",
        "description": "",
        "year": 0,
        "genre": "",
        "identifiers": [],
        "cover_href": "",
    }
    try:
        root = etree.fromstring(opf_bytes, parser=SAFE_XML_PARSER)
    except Exception:
        return meta
    ns = {"opf": OPF_NS, "dc": DC_NS}

    def dc(name: str) -> str:
        el = root.find(f".//dc:{name}", namespaces=ns)
        return (el.text or "").strip() if el is not None else ""

    meta["title"] = dc("title")
    meta["author"] = dc("creator")
    meta["language"] = dc("language") or "en"
    meta["description"] = BeautifulSoup(dc("description"), "lxml").get_text(" ", strip=True) if dc("description") else ""
    meta["genre"] = dc("subject")
    m_yr = re.search(r"\b((?:1[0-9]|20)\d{2})\b", dc("date"))
    if m_yr:
        meta["year"] = int(m_yr.group(1))
    for el in root.xpath(".//dc:identifier", namespaces=ns):
        val = (el.text or "").strip()
        if val and val not in meta["identifiers"]:
            meta["identifiers"].append(val)

    manifest_by_id: dict[str, str] = {}
    for item in root.xpath(".//opf:manifest/opf:item", namespaces=ns):
        iid = item.get("id") or ""
        href = item.get("href") or ""
        if iid and href:
            manifest_by_id[iid] = href
        if "cover-image" in (item.get("properties") or "").split() and href:
            meta["cover_href"] = href
    if not meta["cover_href"]:
        for m in root.iter():
            if isinstance(m.tag, str) and m.tag.rsplit("}", 1)[-1].lower() == "meta" and (m.get("name") or "").lower() == "cover":
                cid = m.get("content") or ""
                if cid in manifest_by_id:
                    meta["cover_href"] = manifest_by_id[cid]
                    break
    return meta


def _parse_opf_metadata_file(opf_path: Path) -> dict:
    if not opf_path.exists():
        return _parse_opf_metadata_bytes(b"")
    try:
        return _parse_opf_metadata_bytes(opf_path.read_bytes())
    except Exception:
        return _parse_opf_metadata_bytes(b"")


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
            ch_title = _clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Chapter {idx}")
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
                cur_title = _clean_title(child.get_text(" ", strip=True), fallback=f"Section {len(chapters) + 1}")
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


def convert_mobi_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a DRM-free .azw3 / .kf8 / .mobi file into a valid EPUB3."""
    _check_mobi_drm(src_path)
    from mobi.kindleunpack import unpackBook

    fmt = src_path.suffix.lower().lstrip(".")
    # Use our own TemporaryDirectory so unpack failures never leak /tmp/mobiex* directories
    with tempfile.TemporaryDirectory(prefix="varrovox-mobi-") as td:
        td_path = Path(td)
        try:
            with contextlib.redirect_stdout(io.StringIO()):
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
        fallback_title = _title_from_filename(src_path)

        if epub_filepath.exists():
            _check_zip_uncompressed_limit(epub_filepath)
            out_epub.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(epub_filepath, out_epub)
            if _repair_epub_toc_if_needed(out_epub, fallback_title):
                return ConversionResult(epub_path=out_epub, source_format=fmt)
            return _rebuild_broken_epub(epub_filepath, out_epub, fmt, fallback_title)

        if pdf_filepath.exists():
            from .pdf_import import convert_pdf_to_epub

            res = convert_pdf_to_epub(pdf_filepath, out_epub, source_format=fmt)
            res.warnings.insert(0, f"{src_path.name} is a Print Replica (embedded PDF) Kindle book; extracted best-effort text.")
            return res

        if html_filepath.exists():
            _check_file_size_limit(html_filepath)
            mobi_dir = html_filepath.parent
            opf_meta = _parse_opf_metadata_file(mobi_dir / "content.opf")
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
                    cmt = _media_type_for_bytes(cdata, cpath.name)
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
                mt = _media_type_for_bytes(data, img_path.name)
                if mt not in ALLOWED_IMAGE_MEDIA_TYPES:
                    img.decompose()
                    continue
                if cover_tuple is None and "cover" in img_path.stem.lower():
                    cover_tuple = (data, mt)
                    cover_resolved = img_path
                img_seq += 1
                safe_name = f"images/img-{img_seq:04d}{_ext_for_media_type(mt)}"
                if img_path == cover_resolved:
                    # Point directly at cover asset to avoid duplicating cover bytes
                    safe_name = f"images/cover{_ext_for_media_type(mt)}"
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


def _rebuild_broken_epub(broken_epub: Path, out_epub: Path, source_format: str, fallback_title: str) -> ConversionResult:
    """Last-resort clean rebuild when an unpacked Kindle EPUB has malformed OPF/TOC."""
    _check_zip_uncompressed_limit(broken_epub)
    chapters: list[ChapterContent] = []
    meta = _parse_opf_metadata_bytes(b"")
    cover_tuple: tuple[bytes, str] | None = None
    with zipfile.ZipFile(broken_epub, "r") as zf:
        opf_names = [n for n in zf.namelist() if n.lower().endswith(".opf")]
        if opf_names:
            meta = _parse_opf_metadata_bytes(zf.read(opf_names[0]))
            if meta["cover_href"]:
                opf_base = posixpath.dirname(opf_names[0])
                c_href = posixpath.normpath(posixpath.join(opf_base, urllib.parse.unquote(meta["cover_href"])))
                if c_href in zf.namelist():
                    cdata = zf.read(c_href)
                    cmt = _media_type_for_bytes(cdata, c_href)
                    if cmt in ALLOWED_IMAGE_MEDIA_TYPES:
                        cover_tuple = (cdata, cmt)

        html_names = sorted(
            n for n in zf.namelist()
            if n.lower().endswith((".xhtml", ".html", ".htm")) and not posixpath.basename(n).startswith(".")
        )
        for idx, name in enumerate(html_names, 1):
            raw = zf.read(name).decode("utf-8", errors="replace")
            soup = BeautifulSoup(raw, "lxml")
            body = soup.body or soup
            if not body.get_text(" ", strip=True):
                continue
            h = body.find(["h1", "h2", "h3", "title"])
            ch_title = _clean_title(h.get_text(" ", strip=True) if h else "", fallback=f"Chapter {idx}")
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


# ---------------------------------------------------------------------------
# FictionBook 2 (.fb2)
# ---------------------------------------------------------------------------

def _fb2_local(tag) -> str:
    if not isinstance(tag, str):
        return ""
    return tag.rsplit("}", 1)[-1].lower()


def _fb2_href(el) -> str:
    for k, v in el.attrib.items():
        if k.rsplit("}", 1)[-1].lower() == "href":
            return v.strip()
    return ""


def _fb2_render_inline(el, image_map: dict[str, str], used_images: set[str]) -> str:
    parts: list[str] = []
    if el.text:
        parts.append(html.escape(_clean_xml_text(el.text), quote=False))
    for child in el:
        name = _fb2_local(child.tag)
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
        elif name == "a":
            parts.append(inner)
        else:
            parts.append(inner)
        if child.tail:
            parts.append(html.escape(_clean_xml_text(child.tail), quote=False))
    return "".join(parts)


def _fb2_render_blocks(el, image_map: dict[str, str], used_images: set[str], depth: int = 1) -> str:
    out: list[str] = []
    for child in el:
        name = _fb2_local(child.tag)
        if name == "title":
            heading_level = min(depth, 4)
            text = " ".join(" ".join(child.itertext()).split()).strip()
            if text:
                out.append(f"<h{heading_level}>{html.escape(_clean_xml_text(text), quote=False)}</h{heading_level}>")
        elif name == "subtitle":
            inner = _fb2_render_inline(child, image_map, used_images).strip()
            if inner:
                out.append(f"<h3>{inner}</h3>")
        elif name == "p":
            inner = _fb2_render_inline(child, image_map, used_images).strip()
            if inner:
                out.append(f"<p>{inner}</p>")
        elif name == "empty-line":
            out.append("<hr/>")
        elif name in ("epigraph", "cite"):
            inner = _fb2_render_blocks(child, image_map, used_images, depth + 1)
            if inner:
                out.append(f"<blockquote>{inner}</blockquote>")
        elif name == "text-author":
            inner = _fb2_render_inline(child, image_map, used_images).strip()
            if inner:
                out.append(f"<p><em>{inner}</em></p>")
        elif name == "poem":
            stanzas: list[str] = []
            for st in child:
                sname = _fb2_local(st.tag)
                if sname == "title":
                    stanzas.append(f"<h4>{html.escape(' '.join(st.itertext()).strip())}</h4>")
                elif sname == "stanza":
                    lines = [_fb2_render_inline(v, image_map, used_images).strip() for v in st if _fb2_local(v.tag) == "v"]
                    if lines:
                        stanzas.append("<p>" + "<br/>".join(lines) + "</p>")
            if stanzas:
                out.append("<blockquote>" + "\n".join(stanzas) + "</blockquote>")
        elif name == "table":
            rows_html: list[str] = []
            for tr in child:
                if _fb2_local(tr.tag) != "tr":
                    continue
                cells: list[str] = []
                for cell in tr:
                    ctag = _fb2_local(cell.tag)
                    if ctag in ("th", "td"):
                        cells.append(f"<{ctag}>{_fb2_render_inline(cell, image_map, used_images).strip()}</{ctag}>")
                if cells:
                    rows_html.append("<tr>" + "".join(cells) + "</tr>")
            if rows_html:
                out.append("<table>" + "".join(rows_html) + "</table>")
        elif name == "image":
            ref = _fb2_href(child).lstrip("#")
            if ref in image_map:
                used_images.add(ref)
                out.append(f'<figure><img src="{html.escape(image_map[ref], quote=True)}" alt=""/></figure>')
        elif name == "section":
            out.append(_fb2_render_blocks(child, image_map, used_images, min(depth + 1, 4)))
    return "\n".join(x for x in out if x)


def _fb2_collect_section_chapters(
    sec,
    image_map: dict[str, str],
    used_images: set[str],
    chapters: list[ChapterContent],
    prefix: str = "",
) -> None:
    """Recursively split FB2 nested <section> containers (e.g. Part -> Chapter) into clean chapters."""
    t_el = next((c for c in sec if _fb2_local(c.tag) == "title"), None)
    sec_title = _clean_title(
        " ".join("".join(t_el.itertext()).split()) if t_el is not None else "",
        fallback=f"Chapter {len(chapters) + 1}",
    )
    child_secs = [c for c in sec if _fb2_local(c.tag) == "section"]
    if child_secs:
        # Render any direct intro blocks before child sections
        intro_parts: list[str] = []
        for child in sec:
            if _fb2_local(child.tag) == "section":
                continue
            wrapper = etree.Element("section")
            wrapper.append(etree.fromstring(etree.tostring(child), parser=SAFE_XML_PARSER))
            part = _fb2_render_blocks(wrapper, image_map, used_images, depth=1)
            if part.strip():
                intro_parts.append(part)
        # Check if intro has real prose beyond just the Part title
        intro_html = "\n".join(intro_parts)
        non_title_children = [c for c in sec if _fb2_local(c.tag) not in ("section", "title")]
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
    root = etree.fromstring(raw, parser=SAFE_XML_RECOVER_PARSER)
    if root is None:
        raise ValueError(f"Could not parse FB2 XML: {src_path.name}")

    # Extract embedded base64 raster binaries safely (never allowing SVG/HTML or dot-traversal IDs)
    image_map: dict[str, str] = {}
    binary_raw: dict[str, tuple[bytes, str]] = {}
    used_hrefs: set[str] = set()
    bin_seq = 0
    for el in root:
        if _fb2_local(el.tag) == "binary":
            bid = (el.get("id") or "").strip()
            if not bid:
                continue
            b64_text = "".join("".join(el.itertext()).split())
            if not b64_text:
                continue
            pad = (-len(b64_text)) % 4
            try:
                data = base64.b64decode(b64_text + ("=" * pad))
            except Exception:
                continue
            if not data or len(data) > 16 * 1024 * 1024:
                continue
            raw_mt = (el.get("content-type") or "").split(";", 1)[0].strip().lower()
            mt = raw_mt if raw_mt in ALLOWED_IMAGE_MEDIA_TYPES else _media_type_for_bytes(data, bid)
            if mt not in ALLOWED_IMAGE_MEDIA_TYPES:
                continue
            binary_raw[bid] = (data, mt)
            bin_seq += 1
            safe_id = re.sub(r"[^A-Za-z0-9_-]+", "_", bid).strip("._-")
            if not safe_id:
                safe_id = f"bin-{bin_seq:04d}"
            ext = _ext_for_media_type(mt)
            href = f"images/{safe_id}{ext}"
            if href in used_hrefs or safe_id == "cover":
                href = f"images/bin-{bin_seq:04d}{ext}"
            used_hrefs.add(href)
            image_map[bid] = href

    title = _title_from_filename(src_path)
    authors: list[str] = []
    lang = "en"
    desc = ""
    genre = ""
    year = 0
    series = ""
    series_idx = 0.0
    identifiers: list[str] = []
    cover_tuple: tuple[bytes, str] | None = None
    cover_bid = ""

    desc_el = next((c for c in root if _fb2_local(c.tag) == "description"), None)
    title_info = next((c for c in desc_el if _fb2_local(c.tag) == "title-info"), None) if desc_el is not None else None
    publish_info = next((c for c in desc_el if _fb2_local(c.tag) == "publish-info"), None) if desc_el is not None else None
    if publish_info is not None:
        for child in publish_info:
            if _fb2_local(child.tag) == "isbn":
                isbn_val = " ".join("".join(child.itertext()).split()).strip()
                if isbn_val and isbn_val not in identifiers:
                    identifiers.append(isbn_val)

    if title_info is not None:
        for child in title_info:
            cname = _fb2_local(child.tag)
            if cname == "book-title":
                t = " ".join("".join(child.itertext()).split()).strip()
                if t:
                    title = t
            elif cname == "author":
                parts = []
                for sub in ("first-name", "middle-name", "last-name"):
                    sub_el = next((x for x in child if _fb2_local(x.tag) == sub), None)
                    if sub_el is not None and (sub_el.text or "").strip():
                        parts.append(sub_el.text.strip())
                if not parts:
                    nick = next((x for x in child if _fb2_local(x.tag) == "nickname"), None)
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
                    if _fb2_local(img.tag) == "image":
                        ref = _fb2_href(img).lstrip("#")
                        if ref in binary_raw:
                            cover_tuple = binary_raw[ref]
                            cover_bid = ref
                            break

    chapters: list[ChapterContent] = []
    used_images: set[str] = set()
    for body in root:
        if _fb2_local(body.tag) != "body":
            continue
        bname = (body.get("name") or "").strip().lower()
        if bname == "notes":
            continue
        sections = [c for c in body if _fb2_local(c.tag) == "section"]
        if sections:
            for sec in sections:
                _fb2_collect_section_chapters(sec, image_map, used_images, chapters)
        else:
            b_html = _fb2_render_blocks(body, image_map, used_images, depth=1)
            if b_html.strip():
                chapters.append(ChapterContent(title=title, body_html=b_html))

    # Only pack inline-referenced images into resources (avoids duplicating cover bytes)
    resources: dict[str, tuple[bytes, str]] = {}
    for bid in sorted(used_images):
        if bid == cover_bid and cover_tuple is not None:
            # Inline reuse of cover image keeps its mapped href if referenced inside prose
            resources[image_map[bid]] = binary_raw[bid]
        elif bid in binary_raw and bid in image_map:
            resources[image_map[bid]] = binary_raw[bid]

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


# ---------------------------------------------------------------------------
# Microsoft Word (.docx)
# ---------------------------------------------------------------------------

def _docx_render_runs(runs) -> str:
    parts: list[str] = []
    for run in runs:
        text = _clean_xml_text(run.text or "")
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
            cell_text = " ".join(_clean_xml_text(p.text or "").strip() for p in cell.paragraphs if (p.text or "").strip())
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
    title = _clean_title(props.title or "", fallback=_title_from_filename(src_path))
    author = _clean_xml_text(props.author or "").strip()
    desc = _clean_xml_text(props.comments or props.subject or "").strip()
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
        raw_text = " ".join(_clean_xml_text(p.text or "").split()).strip()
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


# ---------------------------------------------------------------------------
# Markdown (.md / .markdown)
# ---------------------------------------------------------------------------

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

    fallback_title = _title_from_filename(src_path)
    title = fm.get("title") or ""
    if not title:
        first_h1 = body.find("h1")
        if first_h1:
            title = _clean_title(first_h1.get_text(" ", strip=True), fallback=fallback_title)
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


# ---------------------------------------------------------------------------
# HTML (.html / .htm)
# ---------------------------------------------------------------------------

def convert_html_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a standalone HTML article or ebook into clean EPUB3."""
    raw = _decode_text_file(src_path)
    soup = BeautifulSoup(raw, "lxml")

    # Strip non-content / unsafe elements first (e.g. so <svg><title> is never mistaken for <head><title>)
    for tag in soup.find_all(["script", "style", "noscript", "nav", "footer", "aside", "form", "iframe", "svg", "template"]):
        tag.decompose()

    fallback_title = _title_from_filename(src_path)
    title = ""
    head_title = soup.head.find("title") if soup.head else None
    if head_title and head_title.string:
        title = _clean_title(head_title.string, fallback="")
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
        title = _clean_title(h1.get_text(" ", strip=True) if h1 else "", fallback=fallback_title)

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


# ---------------------------------------------------------------------------
# Plain Text (.txt) & RTF (.rtf)
# ---------------------------------------------------------------------------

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
    except Exception:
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
            cleaned_h = _clean_title(heading_text, fallback=f"Chapter {len(chapters) + 1}")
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

        joined = _unwrap_lines(blk)
        if joined:
            cur_html.append(f"<p>{html.escape(joined, quote=False)}</p>")
            cur_prose_words += len(joined.split())

    flush()
    return ConvertedBook(title=title, author=author, language=lang, chapters=chapters)


def _unwrap_lines(lines: Iterable[str]) -> str:
    out = ""
    for raw in lines:
        s = raw.strip()
        if not s:
            continue
        if not out:
            out = s
        elif out.endswith("-") and not out.endswith("--") and s and s[0].islower():
            out = out[:-1] + s
        else:
            out = out + " " + s
    return re.sub(r"\s+", " ", out).strip()


def convert_txt_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a plain text (.txt) book or document into clean semantic EPUB3."""
    text = _decode_text_file(src_path)
    book = _plain_text_to_book(text, _title_from_filename(src_path))
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="txt")


def convert_rtf_to_epub(src_path: Path, out_epub: Path) -> ConversionResult:
    """Convert a Rich Text Format (.rtf) document into clean semantic EPUB3."""
    from striprtf.striprtf import rtf_to_text

    raw = _decode_text_file(src_path)
    plain = rtf_to_text(raw)
    book = _plain_text_to_book(plain, _title_from_filename(src_path))
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format="rtf")


# ---------------------------------------------------------------------------
# Unified Dispatcher
# ---------------------------------------------------------------------------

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
