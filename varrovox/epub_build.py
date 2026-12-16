"""EPUB 3.0 archive builder, BeautifulSoup XHTML sanitizer, URI allowlister, and line dehyphenation."""
from __future__ import annotations

import html
import math
import mimetypes
import os
import posixpath
import re
import tempfile
import uuid
import warnings
import zipfile
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Iterable

from bs4 import BeautifulSoup, Comment, Declaration, Doctype, NavigableString, ProcessingInstruction, Tag, XMLParsedAsHTMLWarning
from lxml import etree

from .xmlutil import (
    CONTAINER_NS,
    DC_NS,
    EPUB_NS,
    NCX_NS,
    OPF_NS,
    XHTML_NS,
    TocNode,
    build_nav_xhtml,
    clean_title,
    clean_xml_text,
    safe_xml_parser,
)

warnings.filterwarnings("ignore", category=XMLParsedAsHTMLWarning)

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
_ASCII_WS_CTRL_RE = re.compile(r"[\x00-\x20]+")
_DATA_RASTER_RE = re.compile(r"^data:image/(?:png|jpe?g|gif|webp);base64,[a-z0-9+/=]+$", re.I)

KEEP_HYPHEN_PREFIXES = frozenset({
    "self", "well", "co", "non", "pre", "post", "re", "ex", "anti", "multi",
    "semi", "sub", "mid", "cross", "half", "all", "vice", "inter", "intra",
    "over", "under", "counter", "pseudo", "quasi", "ultra", "super", "neo",
    "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
})


class DRMProtectedError(ValueError):
    """Raised when a user supplies a DRM-encrypted file."""


@dataclass
class ChapterContent:
    title: str
    body_html: str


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


@dataclass
class ConversionResult:
    epub_path: Path
    source_format: str
    warnings: list[str] = field(default_factory=list)


def dehyphenate_join(prev_text: str, next_text: str) -> str:
    prev_text = prev_text.rstrip()
    next_text = next_text.lstrip()
    if not prev_text:
        return next_text
    if not next_text:
        return prev_text
    if prev_text.endswith("\u00ad"):
        return prev_text[:-1] + next_text
    if prev_text.endswith("-") and not prev_text.endswith(("--", " -")) and next_text[0].islower():
        m = re.search(r"([A-Za-z]+)-$", prev_text)
        if m and m.group(1).lower() not in KEEP_HYPHEN_PREFIXES:
            return prev_text[:-1] + next_text
    return prev_text + " " + next_text


def unwrap_lines(lines: Iterable[str]) -> str:
    out = ""
    for raw in lines:
        s = raw.strip()
        if not s:
            continue
        out = dehyphenate_join(out, s) if out else s
    return re.sub(r"\s+", " ", out).strip()


def ext_for_media_type(mt: str) -> str:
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


def media_type_for_bytes(data: bytes, filename: str = "") -> str:
    """Strictly sniff raster image media types from magic bytes (never trusting filename extensions)."""
    if data.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if data.startswith((b"GIF87a", b"GIF89a")):
        return "image/gif"
    if len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    return "application/octet-stream"


def sanitize_uri(attr: str, raw_val: str) -> str:
    """Allowlist safe URIs for href/src after stripping ASCII whitespace/control characters
    (preventing WHATWG tab/newline bypasses such as `java\\tscript:` or `data:image/svg+xml`)."""
    val = clean_xml_text(raw_val).strip()
    if not val:
        return ""
    compact = _ASCII_WS_CTRL_RE.sub("", val).lower()
    if not compact:
        return ""
    if attr == "href":
        if compact.startswith("#") or compact.startswith(("http://", "https://", "mailto:")):
            return val
        first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
        if ":" not in compact[:first_sep] and not compact.startswith(("//", "\\")):
            return val
        return ""
    if attr == "src":
        if _DATA_RASTER_RE.match(compact):
            return compact
        first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
        if ":" not in compact[:first_sep] and not compact.startswith(("//", "\\")):
            return val
        return ""
    return ""


def _bs_to_xhtml(node) -> str:
    """Single-pass recursive serialization of a BeautifulSoup node to script-free XHTML5."""
    # Check non-text NavigableString subclasses BEFORE NavigableString/str (Comment inherits from str).
    if isinstance(node, (Comment, Declaration, Doctype, ProcessingInstruction)):
        return ""
    if isinstance(node, NavigableString):
        return html.escape(clean_xml_text(str(node)), quote=False)
    if not isinstance(node, Tag):
        return ""

    name = (node.name or "").lower()
    if name in _UNSAFE_TAGS:
        return ""

    strip_attrs = False
    if name == "font":
        name = "span"
        strip_attrs = True
    elif name == "center":
        name = "div"

    children_xml = "".join(_bs_to_xhtml(c) for c in node.contents)
    if name not in _ALLOWED_XHTML_TAGS:
        return children_xml

    attrs_parts: list[str] = []
    if not strip_attrs:
        for k, v in node.attrs.items():
            klow = k.lower()
            if klow not in _ALLOWED_ATTRS:
                continue
            val = " ".join(str(x) for x in v if x) if isinstance(v, list) else str(v)
            val = clean_xml_text(val).strip()
            if klow in ("href", "src"):
                val = sanitize_uri(klow, val)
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


def sanitize_html_fragment(raw_html: str) -> str:
    """Parse an HTML fragment and emit strictly well-formed, script-free XHTML body inner markup in one pass."""
    soup = BeautifulSoup(clean_xml_text(raw_html), "lxml")
    body = soup.body or soup
    parts: list[str] = []
    for child in body.contents:
        if isinstance(child, (Comment, Declaration, Doctype, ProcessingInstruction)):
            continue
        if isinstance(child, str):
            text = clean_xml_text(str(child)).strip()
            if text:
                parts.append(f"<p>{html.escape(text)}</p>")
        else:
            rendered = _bs_to_xhtml(child)
            if rendered:
                parts.append(rendered)
    return "\n".join(parts)


def _chapter_xhtml_bytes(title: str, body_inner_xhtml: str, lang: str = "en", has_css: bool = True) -> bytes:
    css_link = '<link rel="stylesheet" type="text/css" href="style.css"/>' if has_css else ""
    doc = (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang or "en", quote=True)}" lang="{html.escape(lang or "en", quote=True)}">\n'
        "<head>\n"
        f"  <title>{html.escape(clean_xml_text(title), quote=False)}</title>\n"
        f"  {css_link}\n"
        "</head>\n"
        "<body>\n"
        f"{body_inner_xhtml}\n"
        "</body>\n"
        "</html>\n"
    )
    raw = doc.encode("utf-8")
    try:
        etree.fromstring(raw, parser=safe_xml_parser())
        return raw
    except etree.XMLSyntaxError:
        safe_body = sanitize_html_fragment(body_inner_xhtml)
        fallback = (
            '<?xml version="1.0" encoding="utf-8"?>\n'
            f'<html xmlns="{XHTML_NS}" xmlns:epub="{EPUB_NS}" xml:lang="{html.escape(lang or "en", quote=True)}">\n'
            f"<head><title>{html.escape(clean_xml_text(title), quote=False)}</title>{css_link}</head>\n"
            f"<body>\n{safe_body}\n</body>\n</html>\n"
        )
        return fallback.encode("utf-8")


def build_epub3(book: ConvertedBook, out_path: Path) -> Path:
    """Write a standards-compliant EPUB 3.0 archive from a ConvertedBook."""
    out_path = Path(out_path)
    out_path.parent.mkdir(parents=True, exist_ok=True)

    title = clean_title(book.title)
    author = clean_xml_text(book.author).strip()
    lang = (clean_xml_text(book.language).strip() or "en").split("_")[0]
    uid = clean_xml_text(book.identifiers[0]).strip() if book.identifiers else ""
    if not uid:
        uid = f"urn:uuid:{uuid.uuid4()}"
    modified = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    chapters = [c for c in book.chapters if (c.body_html or "").strip()]
    if not chapters:
        chapters = [ChapterContent(title=title, body_html=f"<h1>{html.escape(title)}</h1><p>(Empty document)</p>")]

    used_names: set[str] = set(RESERVED_EPUB_FILENAMES)
    numbered_chapters: list[tuple[str, str, bytes]] = []
    for idx, ch in enumerate(chapters, 1):
        fname = f"ch{idx:04d}.xhtml"
        while fname in used_names:
            fname = f"ch{idx:04d}-{uuid.uuid4().hex[:6]}.xhtml"
        used_names.add(fname)
        ch_title = clean_title(ch.title, fallback=f"Chapter {idx}")
        body_xhtml = sanitize_html_fragment(ch.body_html)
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
        cover_href = f"images/cover{ext_for_media_type(c_mt)}"
        cover_bytes = c_bytes
        used_names.add(cover_href)
        manifest_lines.append(
            f'    <item id="cover-image" href="{cover_href}" media-type="{html.escape(c_mt, quote=True)}" properties="cover-image"/>'
        )

    spine_lines: list[str] = []
    nav_nodes: list[TocNode] = []
    ncx_points: list[str] = []
    for idx, (fname, ch_title, _) in enumerate(numbered_chapters, 1):
        cid = f"ch{idx:04d}"
        manifest_lines.append(f'    <item id="{cid}" href="{html.escape(fname, quote=True)}" media-type="application/xhtml+xml"/>')
        spine_lines.append(f'    <itemref idref="{cid}"/>')
        nav_nodes.append(TocNode(title=ch_title, href=fname))
        esc_title = html.escape(ch_title, quote=False)
        esc_href = html.escape(fname, quote=True)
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
        cleaned_id = clean_xml_text(extra_id).strip()
        if cleaned_id:
            meta_lines.append(f"    <dc:identifier>{html.escape(cleaned_id, quote=False)}</dc:identifier>")
    if author:
        meta_lines.append(f"    <dc:creator>{html.escape(author, quote=False)}</dc:creator>")
    if book.description:
        meta_lines.append(f"    <dc:description>{html.escape(clean_xml_text(book.description), quote=False)}</dc:description>")
    if book.year and book.year >= 1000:
        meta_lines.append(f"    <dc:date>{int(book.year):04d}</dc:date>")
    if book.genre:
        meta_lines.append(f"    <dc:subject>{html.escape(clean_xml_text(book.genre), quote=False)}</dc:subject>")
    if book.series:
        s_clean = clean_xml_text(book.series).strip()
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
    nav_bytes = build_nav_xhtml(title, nav_nodes, lang=lang)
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
        f'<container version="1.0" xmlns="{CONTAINER_NS}">\n'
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
            zf.writestr("OEBPS/nav.xhtml", nav_bytes, compress_type=zipfile.ZIP_DEFLATED)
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
        tmp_path.unlink(missing_ok=True)
    return out_path
