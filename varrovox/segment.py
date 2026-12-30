"""XML-safe XHTML parsing, book sentence splitting, and DOM sentence <span> wrapping.

Single-pass segmentation ensures `xhtml/`, `segments.json`, and `source/*.md` stay
100% anchored to the exact same spine-based sentence IDs (`p{spine:03d}-s{seq:04d}`).
"""
from __future__ import annotations

import copy
import hashlib
import html.entities
import posixpath
import re
from dataclasses import dataclass
from lxml import etree, html as lxml_html

from .xmlutil import EPUB_NS, XHTML_NS, localname, safe_xml_parser

XML_BUILTINS = frozenset({"amp", "lt", "gt", "quot", "apos"})

BLOCK_TAGS = frozenset({
    "p", "div", "h1", "h2", "h3", "h4", "h5", "h6",
    "li", "blockquote", "figcaption", "pre", "td", "th", "caption", "dt", "dd",
})
SEPARATED_INLINE = frozenset({"strong", "b", "span", "em", "i"})
HEADING_CLASS = re.compile(r"^(ct|cn|cst|ctt|chap|chapter|title|head|fmh|bmh|h\d|sub)", re.I)
FOOTNOTE_CLASS = re.compile(r"(foot|end|note|fn|ref)", re.I)
ORDINAL_SUFFIX = re.compile(r"^(st|nd|rd|th)$", re.I)
PAGENUM_CLASS = re.compile(r"\b(?:page[-_]?num(?:ber)?|pageno|page[-_]?break)\b", re.I)
PAGENUM_TEXT = re.compile(r"^\s*[\[(]?\s*(?:p(?:g|age)?\.?\s*)?(?:\d{1,5}|[ivxlcdm]{1,8})\s*[\])]?\s*$", re.I)
PG_BOILERPLATE_IDS = frozenset({
    "pg-header", "pg-footer", "pg-machine-header", "pg-start-separator", "pg-end-separator",
})
PG_BOILERPLATE_CLASSES = frozenset({"pg-boilerplate", "pgheader", "pgfooter"})

# Abbreviations that should not end a sentence when followed by whitespace.
# Lowercased without trailing period.
ABBREV_NEVER_SPLIT = frozenset({
    # Honorifics / titles
    "mr", "mrs", "ms", "dr", "prof", "col", "maj", "capt",
    "lt", "sgt", "cpl", "pvt", "gov", "sen", "rep", "pres", "st", "fr", "br",
    "messrs", "mmes", "msgr",
    # Scholarly / book / classical citations (unambiguous abbreviations)
    "c", "ca", "cf", "cc", "ch", "chs", "chap", "p", "pp", "pg", "pgs",
    "figs", "nos", "vol", "vols", "eds", "trans", "tr",
    "bk", "bks", "secs", "pt", "pts", "eq", "eqs",
    "vs", "v", "eg", "ie", "e.g", "i.e", "viz", "ibid", "op", "cit", "ff",
    "hdt", "lyc", "plut", "thuc", "xen", "hom", "arist", "plat", "dem", "cic",
    "liv", "tac", "strab", "paus", "diod", "dion", "aristoph", "eur", "soph", "aesch",
    # Months & common units/org prefixes
    "jan", "feb", "mar", "apr", "aug", "sep", "sept", "oct", "nov", "dec",
    "mt", "ft", "ave", "blvd", "rd", "ln", "dept", "univ", "assn", "est", "approx",
})
# Honorifics that are also common English words when lowercase (only suppress split when capitalized: "Gen. Grant", "Rev. King")
ABBREV_TITLE_CAP = frozenset({"gen", "rev", "hon"})
# Abbreviations that are also ordinary English words ("no.", "par.", "art.", "fig.", "ed.", "sec.", "app."):
# only suppress split when followed by a number, lowercase continuation, or Roman numeral.
ABBREV_CONTEXT_REF = frozenset({"no", "par", "art", "fig", "ed", "sec", "app"})
# Abbreviations that CAN end a sentence if followed by a new capitalized sentence,
# but should not split before lowercase or numbers.
ABBREV_ENDABLE = frozenset({
    "etc", "inc", "ltd", "corp", "co", "jr", "sr",
    "yd", "yds", "in", "lb", "lbs", "oz", "mi", "km", "cm", "mm", "hr", "hrs", "min",
})
_ROMAN_FOLLOW_RE = re.compile(r"^(?:[IVXLCDM]+)\b")

ENTITY_RE = re.compile(r"&([A-Za-z][A-Za-z0-9]+);")
LEADING_GARBAGE_BEFORE_XML = re.compile(r"^\s*(?:<[^>]+>\s*)+(?=<\?xml(?:\s|\?>))", re.S)
# Sentence boundary candidates: terminal punctuation + optional closing quotes/brackets + whitespace
BOUNDARY_RE = re.compile(
    r"""
    (?P<punct>
        (?:\.\s*\.\s*\.|…)       # ellipsis
        |[.!?]+                  # period, bang, question (or combinations like ?!)
    )
    (?P<close>[”"'’)\]}»*]*)     # optional closing quotes / brackets
    (?P<ws>\s+)                  # whitespace separating sentences
    """,
    re.X,
)


def _replace_html_entity(m: re.Match) -> str:
    name = m.group(1)
    if name.lower() in XML_BUILTINS:
        return f"&{name.lower()};"
    val = html.entities.html5.get(name + ";") or html.entities.html5.get(name)
    if val is None:
        return m.group(0)
    # Never expand into raw XML markup characters (`<`, `&`) that would break strict XML parsing
    if "<" in val or "&" in val:
        return val.replace("&", "&amp;").replace("<", "&lt;")
    return val


def _decode_bytes(raw: bytes) -> str:
    if raw.startswith(b"\xef\xbb\xbf"):
        return raw[3:].decode("utf-8", errors="replace")
    m = re.search(rb'encoding=["\']([^"\']+)["\']', raw[:256], re.I)
    enc = m.group(1).decode("ascii", errors="ignore") if m else "utf-8"
    try:
        return raw.decode(enc)
    except (LookupError, UnicodeDecodeError):
        return raw.decode("utf-8", errors="replace")


_SVG_NS = "http://www.w3.org/2000/svg"
_STRIP_TAGS = frozenset({
    "script", "iframe", "frame", "frameset", "object", "embed", "applet",
    "base", "form", "input", "button", "textarea", "select",
    "set", "animate", "animatecolor", "animatetransform", "animatemotion", "handler", "foreignobject",
})
_STRIP_ATTRS = frozenset({"srcset", "imagesrcset", "ping", "background", "action", "formaction", "base"})
_SVG_URL_ATTRS = frozenset({
    "fill", "stroke", "filter", "clip-path", "mask",
    "marker-start", "marker-mid", "marker-end", "cursor",
})


def _empty_xhtml_root() -> etree._Element:
    safe_root = etree.Element(f"{{{XHTML_NS}}}html", nsmap={None: XHTML_NS})
    etree.SubElement(safe_root, f"{{{XHTML_NS}}}body")
    return safe_root


_CSS_COMMENT_RE = re.compile(r"/\*[\s\S]*?(?:\*/|$)")
_CSS_LINE_CONT_RE = re.compile(r"\\(?:\r\n|[\r\n\f])")
_CSS_ESCAPE_RE = re.compile(r"\\(?:([0-9a-fA-F]{1,6})[ \t\r\n\f]?|([^\r\n\f]))")
_CSS_IMPORT_RE = re.compile(r"@import\b(?:[^;\"']|\"(?:\\[\s\S]|[^\"\\])*\"|'(?:\\[\s\S]|[^'\\])*')*(?:;|$)", re.I)
_CSS_EXTERNAL_URL_RE = re.compile(
    r"\b(?:url|src)\(\s*(?:\"(?:\\[\s\S]|[^\"\\])*\"|'(?:\\[\s\S]|[^'\\])*'|[^)]*)\s*\)",
    re.I,
)
_CSS_IMAGE_SET_START_RE = re.compile(r"(?<![a-zA-Z0-9_-])(?:-[a-z]+-)?image-set\(", re.I)
_CSS_QUOTED_STR_RE = re.compile(r"\"(?:\\[\s\S]|[^\"\\])*\"|'(?:\\[\s\S]|[^'\\])*'")


def _unescape_css(text: str, *, preserve_quotes: bool) -> str:
    # CSS Syntax §4.3.5: a backslash followed by a newline inside strings is a line continuation.
    text = _CSS_LINE_CONT_RE.sub("", text)

    def _sub(m: re.Match) -> str:
        hex_part = m.group(1)
        if hex_part is not None:
            cp = int(hex_part, 16)
            ch = "\ufffd" if (cp == 0 or cp > 0x10FFFF or 0xD800 <= cp <= 0xDFFF) else chr(cp)
        else:
            ch = m.group(2)
        if preserve_quotes and ch in ('"', "'", "\\"):
            return m.group(0)
        return ch

    return _CSS_ESCAPE_RE.sub(_sub, text)


def _is_safe_css_uri(raw_inner: str) -> bool:
    inner = raw_inner.strip()
    if len(inner) >= 2 and inner[0] == inner[-1] and inner[0] in ("'", '"'):
        inner = inner[1:-1]
    inner = _unescape_css(inner, preserve_quotes=False).strip()
    compact = re.sub(r"[\x00-\x20]+", "", inner).lower()
    if not compact:
        return True
    if compact.startswith(("/", "\\")):
        return False
    if compact.startswith("data:"):
        return bool(re.match(r"^data:image/(?:png|jpe?g|gif|webp);base64,", compact))
    first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
    return ":" not in compact[:first_sep]


def _sanitize_css_image_sets(css: str) -> str:
    parts: list[str] = []
    pos = 0
    n = len(css)
    while pos < n:
        m = _CSS_IMAGE_SET_START_RE.search(css, pos)
        if not m:
            parts.append(css[pos:])
            break
        parts.append(css[pos : m.start()])
        i = m.end()
        depth = 1
        quote = ""
        while i < n and depth > 0:
            ch = css[i]
            if quote:
                if ch == "\\" and i + 1 < n:
                    i += 2
                    continue
                if ch == quote:
                    quote = ""
            else:
                if ch in ("'", '"'):
                    quote = ch
                elif ch == "(":
                    depth += 1
                elif ch == ")":
                    depth -= 1
            i += 1
        inner = css[m.end() : i - 1 if depth == 0 else i]
        if quote:
            parts.append("none")
            pos = i
            continue
        matched = list(_CSS_QUOTED_STR_RE.finditer(inner))
        remainder = _CSS_QUOTED_STR_RE.sub("", inner)
        unsafe = (
            '"' in remainder
            or "'" in remainder
            or any(not _is_safe_css_uri(qm.group(0)) for qm in matched)
        )
        parts.append("none" if unsafe else css[m.start() : i])
        pos = i
    return "".join(parts)


def _sanitize_css_text(css: str) -> str:
    """Strip CSS `@import` directives and external/protocol-relative/root-relative `url(...)` / `image-set(...)` references."""
    if not css:
        return css
    out = _CSS_COMMENT_RE.sub("", css)
    out = _unescape_css(out, preserve_quotes=True)
    out = _CSS_IMPORT_RE.sub("", out)

    def _clean_url(m: re.Match) -> str:
        raw = m.group(0)
        lp = raw.find("(")
        inner = raw[lp + 1 : -1]
        return raw if _is_safe_css_uri(inner) else "none"

    out = _CSS_EXTERNAL_URL_RE.sub(_clean_url, out)
    return _sanitize_css_image_sets(out)


def sanitize_css_bytes(raw: bytes) -> bytes:
    """Decode and sanitize an external CSS stylesheet for safe Readaloud export."""
    return _sanitize_css_text(_decode_bytes(raw)).encode("utf-8")


def _sanitize_relative_only_uri(raw_val: str) -> str:
    """Allow only fragment or container-relative URIs (no external http(s)://, mailto:, data:, or javascript:)."""
    from .xmlutil import clean_xml_text

    val = clean_xml_text(raw_val).strip()
    if not val:
        return ""
    compact = re.sub(r"[\x00-\x20]+", "", val).lower()
    if not compact:
        return ""
    if compact.startswith("#"):
        return val
    first_sep = min((i for i in (compact.find("/"), compact.find("?"), compact.find("#")) if i >= 0), default=len(compact))
    if ":" not in compact[:first_sep] and not compact.startswith(("/", "\\")):
        return val
    return ""


def _sanitize_xml_tree(root: etree._Element, *, allow_external_links: bool) -> etree._Element:
    from .epub_build import sanitize_uri

    to_remove = []
    for n in root.iter():
        if isinstance(n, etree._ProcessingInstruction):
            to_remove.append(n)
            continue
        tag = localname(n)
        if tag in _STRIP_TAGS:
            to_remove.append(n)
        elif tag == "meta" and any(k.rsplit("}", 1)[-1].lower() == "http-equiv" for k in n.attrib):
            to_remove.append(n)
    for el in to_remove:
        parent = el.getparent()
        if parent is None:
            continue
        if el.tail:
            prev = el.getprevious()
            if prev is not None:
                prev.tail = (prev.tail or "") + el.tail
            else:
                parent.text = (parent.text or "") + el.tail
        parent.remove(el)

    for el in root.iter():
        if not isinstance(el.tag, str):
            continue
        el_tag = localname(el)
        if el_tag == "style":
            full_css = "".join(el.itertext())
            for child in list(el):
                el.remove(child)
            el.text = _sanitize_css_text(full_css) if full_css else None
        for attr_name in list(el.attrib):
            attr_local = attr_name.rsplit("}", 1)[-1].lower()
            if attr_local.startswith("on") or attr_local in _STRIP_ATTRS:
                del el.attrib[attr_name]
                continue
            if attr_local == "style":
                el.attrib[attr_name] = _sanitize_css_text(el.attrib.get(attr_name) or "")
                continue
            if attr_local in _SVG_URL_ATTRS:
                raw_svg_val = el.attrib.get(attr_name) or ""
                if "(" in raw_svg_val or "\\" in raw_svg_val:
                    el.attrib[attr_name] = _sanitize_css_text(raw_svg_val)
                continue
            if attr_local == "href":
                raw_href = el.attrib.get(attr_name) or ""
                if allow_external_links and el_tag in ("a", "area"):
                    safe = sanitize_uri("href", raw_href)
                elif el_tag in ("image", "feimage"):
                    safe = sanitize_uri("src", raw_href)
                else:
                    safe = _sanitize_relative_only_uri(raw_href)
                if safe:
                    el.attrib[attr_name] = safe
                else:
                    del el.attrib[attr_name]
            elif attr_local in ("src", "poster"):
                safe = sanitize_uri("src", el.attrib.get(attr_name) or "")
                if safe:
                    el.attrib[attr_name] = safe
                else:
                    del el.attrib[attr_name]
    return root


def sanitize_svg(raw: bytes) -> bytes:
    """Parse and sanitize an SVG asset while preserving the SVG namespace."""
    from .xmlutil import clean_xml_text

    text = clean_xml_text(_decode_bytes(raw))
    text = LEADING_GARBAGE_BEFORE_XML.sub("", text)
    text_no_decl = re.sub(r"^\s*<\?xml[^?]*\?>\s*", "", text, flags=re.I)
    text_no_dt = re.sub(r"<!DOCTYPE\s+[^[>]*(?:\[[^\]]*\])?\s*>\s*", "", text_no_decl, count=1, flags=re.I | re.S).strip()
    if not text_no_dt:
        raise ValueError("empty SVG document")
    parser = safe_xml_parser(recover=False, remove_comments=False)
    root = etree.fromstring(text_no_dt.encode("utf-8"), parser=parser)
    if localname(root) != "svg":
        raise ValueError(f"unexpected SVG root tag: {root.tag!r}")
    if isinstance(root.tag, str) and not root.tag.startswith("{"):
        for n in root.iter():
            if isinstance(n.tag, str) and not n.tag.startswith("{"):
                n.tag = f"{{{_SVG_NS}}}{n.tag}"
    _sanitize_xml_tree(root, allow_external_links=False)
    return etree.tostring(root, xml_declaration=True, encoding="utf-8")


def parse_xhtml(raw: bytes) -> etree._Element:
    """Parse EPUB HTML/XHTML into a well-formed lxml Element in XHTML namespace."""
    from .xmlutil import clean_xml_text

    text = clean_xml_text(_decode_bytes(raw))
    text = LEADING_GARBAGE_BEFORE_XML.sub("", text)
    text = ENTITY_RE.sub(_replace_html_entity, text)
    # Strip DOCTYPE (including optional internal DTD subset `[...]`) so lxml doesn't try to load external DTDs
    text_no_decl = re.sub(r"^\s*<\?xml[^?]*\?>\s*", "", text, flags=re.I)
    text_no_dt = re.sub(r"<!DOCTYPE\s+[^[>]*(?:\[[^\]]*\])?\s*>\s*", "", text_no_decl, count=1, flags=re.I | re.S)
    if not text_no_dt.strip():
        return _empty_xhtml_root()

    parser = safe_xml_parser(recover=False, remove_comments=False)
    try:
        root = etree.fromstring(text_no_dt.encode("utf-8"), parser=parser)
    except (etree.XMLSyntaxError, etree.ParserError):
        # Malformed EPUB2 HTML fallback: parse with HTML parser and convert to XHTML tree
        try:
            hdoc = lxml_html.fromstring(text_no_dt)
        except (etree.ParserError, etree.XMLSyntaxError, ValueError):
            return _empty_xhtml_root()
        root = _html_to_xhtml(hdoc)

    # Ensure root and unnamespaced HTML descendants are in XHTML_NS
    if isinstance(root.tag, str) and not root.tag.startswith("{"):
        _apply_xhtml_ns(root)

    if localname(root) in _STRIP_TAGS:
        return _empty_xhtml_root()

    return _sanitize_xml_tree(root, allow_external_links=True)


def _html_to_xhtml(node: etree._Element) -> etree._Element:
    from .xmlutil import clean_xml_text

    nsmap = {None: XHTML_NS}
    def convert(el: etree._Element, is_root: bool = False) -> etree._Element:
        if not isinstance(el.tag, str):
            return copy.deepcopy(el)
        tag = clean_xml_text(el.tag.rsplit("}", 1)[-1].lower())
        if not tag or not re.match(r"^[a-z_][a-z0-9_.-]*$", tag):
            tag = "span"
        new_el = etree.Element(f"{{{XHTML_NS}}}{tag}", nsmap=nsmap if is_root else None)
        for k, v in el.attrib.items():
            if not isinstance(k, str) or k == "xmlns" or k.startswith("xmlns:"):
                continue
            clean_v = clean_xml_text(str(v))
            if ":" in k and not k.startswith("{"):
                if k.startswith("epub:"):
                    attr_name = clean_xml_text(k[5:])
                    if re.match(r"^[A-Za-z_][A-Za-z0-9_.-]*$", attr_name):
                        new_el.set(f"{{{EPUB_NS}}}{attr_name}", clean_v)
                elif k.startswith("xml:"):
                    attr_name = clean_xml_text(k[4:])
                    if attr_name.lower() != "base" and re.match(r"^[A-Za-z_][A-Za-z0-9_.-]*$", attr_name):
                        new_el.set(f"{{http://www.w3.org/XML/1998/namespace}}{attr_name}", clean_v)
                continue
            clean_k = clean_xml_text(k)
            if re.match(r"^[A-Za-z_][A-Za-z0-9_.-]*$", clean_k):
                new_el.set(clean_k, clean_v)
        if el.text is not None:
            new_el.text = clean_xml_text(el.text)
        for child in el:
            c = convert(child)
            if child.tail is not None:
                c.tail = clean_xml_text(child.tail)
            new_el.append(c)
        return new_el

    tag = localname(node)
    if tag != "html":
        root = etree.Element(f"{{{XHTML_NS}}}html", nsmap=nsmap)
        etree.SubElement(root, f"{{{XHTML_NS}}}head")
        body = etree.SubElement(root, f"{{{XHTML_NS}}}body")
        body.append(convert(node))
        return root
    return convert(node, is_root=True)


def _apply_xhtml_ns(root: etree._Element):
    for el in root.iter():
        if isinstance(el.tag, str) and not el.tag.startswith("{"):
            el.tag = f"{{{XHTML_NS}}}{el.tag}"
    etree.cleanup_namespaces(root, top_nsmap={None: XHTML_NS})


def serialize_xhtml(root: etree._Element) -> bytes:
    """Serialize an XHTML element tree as valid UTF-8 XHTML5 bytes."""
    body_bytes = etree.tostring(root, encoding="utf-8", xml_declaration=False, method="xml")
    return b'<?xml version="1.0" encoding="utf-8"?>\n<!DOCTYPE html>\n' + body_bytes


def find_body(root: etree._Element) -> etree._Element:
    for el in root.iter():
        if localname(el) == "body":
            return el
    return root


def is_footnote_sup(el: etree._Element, prev_text: str) -> bool:
    """True when a <sup> element is a footnote/endnote reference rather than spoken text."""
    if localname(el) != "sup":
        return False
    txt = "".join(el.itertext()).strip()
    if not txt:
        return True
    if ORDINAL_SUFFIX.match(txt):
        return False
    epub_type = el.get(f"{{{EPUB_NS}}}type", "") or el.get("epub:type", "")
    role = el.get("role", "")
    cls = el.get("class", "")
    if "noteref" in epub_type or "noteref" in role or FOOTNOTE_CLASS.search(cls):
        return True
    has_link = any(localname(c) == "a" for c in el.iter())
    cleaned = re.sub(r"[\[\]()*†‡§\s]", "", txt)
    if has_link:
        # Links inside <sup> containing footnote numbers, symbols, or short markers
        if not cleaned or cleaned.isdigit() or len(cleaned) <= 3:
            return True
        if any(FOOTNOTE_CLASS.search(c.get("class", "") + c.get("href", "") + c.get("id", ""))
               for c in el.iter() if localname(c) == "a"):
            return True
    # Bare <sup> without link: digits/symbols right after punctuation or a word (not math like 10^6 / m^2)
    if re.fullmatch(r"(?:\d{1,4}|[*†‡§]+)", cleaned):
        prev_stripped = prev_text.rstrip()
        if not prev_stripped:
            return True
        last_ch = prev_stripped[-1]
        if last_ch in ".,;:?!\"”'’)]—–":
            return True
        # Avoid stripping exponents on numbers (10^6) or short metric units (m^2, cm^3, ft^2)
        if last_ch.isdigit():
            return False
        if re.search(r"\b(?:m|cm|mm|km|ft|in|yd|mi|x|y|n)$", prev_stripped, re.I):
            return False
        return True
    return False


def _prev_word(text: str, punct_start: int) -> str:
    """Extract the word token immediately preceding punct_start."""
    i = punct_start - 1
    while i >= 0 and text[i] in "'’\"”)]}":
        i -= 1
    j = i
    while j >= 0 and (text[j].isalpha() or text[j] in ".-'’"):
        j -= 1
    return text[j + 1: i + 1]


def _next_nonspace_char(text: str, pos: int) -> str:
    i = pos
    while i < len(text) and text[i] in " \t\n\r\"“'‘([{«*—–":
        i += 1
    return text[i] if i < len(text) else ""


def split_sentences(text: str) -> list[tuple[int, int]]:
    """Return exact (start, end) character spans of sentences within `text`.

    Every returned span is stripped of leading/trailing whitespace and non-empty.
    """
    n = len(text)
    if not text or not text.strip():
        return []

    cuts: list[int] = [0]
    for m in BOUNDARY_RE.finditer(text):
        punct = m.group("punct")
        close = m.group("close")
        next_pos = m.end("ws")
        if next_pos >= n:
            continue

        next_ch = _next_nonspace_char(text, next_pos)
        # Don't split before a lowercase continuation after quotes/ellipsis/punctuation:
        # e.g., '"Wait!" he said.' or 'three-footer… hmm'
        if next_ch and next_ch.islower():
            if close or "…" in punct or ".." in punct or "." in punct:
                continue

        # Ellipsis handling: split on `.…` or `...` / `…` only when next sentence starts uppercase/digit
        if "…" in punct or len(punct.replace(" ", "")) >= 2 and set(punct.replace(" ", "")) == {"."}:
            if not (next_ch and (next_ch.isupper() or next_ch.isdigit())):
                continue
            cuts.append(next_pos)
            continue

        if punct == ".":
            word = _prev_word(text, m.start("punct"))
            w_low = word.lower().strip(".")
            # Dotted multi-letter abbreviations (U.S., Ph.D., e.g.): only a.m./p.m./B.C./A.D. may end a sentence
            if "." in word and re.fullmatch(r"(?:[A-Za-z]{1,3}\.)+[A-Za-z]{1,3}", word):
                if w_low not in ("a.m", "p.m", "b.c", "a.d") or not (next_ch and next_ch.isupper()):
                    continue
            if w_low in ABBREV_NEVER_SPLIT:
                continue
            if w_low in ABBREV_TITLE_CAP and word[:1].isupper():
                continue
            if w_low in ABBREV_CONTEXT_REF:
                if not next_ch or next_ch.isdigit() or next_ch.islower() or _ROMAN_FOLLOW_RE.match(text[next_pos:]):
                    continue
            if w_low == "al":
                before_al = text[:m.start("punct") - len(word)].rstrip()
                if before_al.lower().endswith("et") and (len(before_al) == 2 or not before_al[-3].isalpha()):
                    if not (next_ch and next_ch.isupper()):
                        continue
            if w_low in ABBREV_ENDABLE:
                if not (next_ch and next_ch.isupper()):
                    continue
            # Single-letter initial: "J. K. Rowling", "John F. Kennedy"
            if len(word) == 1 and word.isupper():
                if word not in ("I", "A", "O"):
                    continue
                # "I. A. Richards" vs "So did I. He left."
                if re.match(r"[A-Z]\.", text[next_pos:]):
                    continue
                # Look back for a preceding capitalized initial like "W. I. Thomas"
                before = text[:m.start("punct") - 1].rstrip()
                if before.endswith(".") and len(before) >= 2 and before[-2].isupper():
                    continue
            # Numbered list marker at start of block like "1. First item"
            prefix = text[cuts[-1]: m.start("punct")].strip()
            if prefix.isdigit() and len(prefix) <= 3:
                continue

        cuts.append(next_pos)

    cuts.append(n)
    spans: list[tuple[int, int]] = []
    for a, b in zip(cuts, cuts[1:]):
        while a < b and text[a].isspace():
            a += 1
        while b > a and text[b - 1].isspace():
            b -= 1
        if a < b:
            spans.append((a, b))
    return spans


@dataclass
class _Run:
    kind: str  # "text" | "opaque"
    text: str  # raw display text (for "text") or spoken separator (" " for <br>, "" otherwise)
    stack: tuple  # tuple of (tag, attrib_items, orig_obj_id)
    node: etree._Element | None = None
    in_small: bool = False
    in_italic: bool = False
    in_bold: bool = False


@dataclass
class Segment:
    id: str
    spine_index: int
    spine_href: str
    block_index: int
    paragraph_index: int
    kind: str  # "heading" | "para"
    display_text: str
    spoken_text: str
    css_class: str
    text_sha1: str


@dataclass
class BlockResult:
    kind: str  # "heading" | "para" | "image" | "blank"
    css_class: str
    segments: list[Segment]
    image_alt: str = ""
    anchor_ids: tuple[str, ...] = ()


def is_pagebreak(el: etree._Element) -> bool:
    """True when an element is an EPUB pagebreak or print page-number marker (keep in DOM, don't speak)."""
    epub_type = (el.get(f"{{{EPUB_NS}}}type", "") or el.get("epub:type", "")).split()
    role = el.get("role", "").split()
    if "pagebreak" in epub_type or "doc-pagebreak" in role:
        return True
    cls = el.get("class", "")
    if cls and PAGENUM_CLASS.search(cls):
        txt = "".join(el.itertext()).strip()
        if not txt or PAGENUM_TEXT.match(txt):
            return True
    return False


def is_non_spoken_container(el: etree._Element) -> bool:
    """True for navigation or mechanical ebook boilerplate (e.g. Project Gutenberg header/footer)
    that should remain untouched in display XHTML but never be narrated."""
    if not isinstance(el.tag, str):
        return False
    if localname(el) == "nav":
        return True
    el_id = (el.get("id") or "").strip().lower()
    if el_id in PG_BOILERPLATE_IDS:
        return True
    classes = {c.lower() for c in (el.get("class") or "").split()}
    if classes & PG_BOILERPLATE_CLASSES:
        return True
    return False


def _copy_opaque(el: etree._Element) -> etree._Element:
    c = copy.deepcopy(el)
    c.tail = None
    return c


def _flatten_block(block_el: etree._Element, is_heading: bool) -> list[_Run]:
    """Flatten a leaf block into ordered text and opaque inline runs."""
    runs: list[_Run] = []
    spoken_acc: list[str] = []
    node_seq = 0

    def walk(el: etree._Element, stack: tuple, in_small: bool, in_italic: bool, in_bold: bool):
        nonlocal node_seq
        if el.text:
            runs.append(_Run(
                kind="text", text=el.text, stack=stack,
                in_small=in_small, in_italic=in_italic, in_bold=in_bold,
            ))
            spoken_acc.append(el.text)
        prev_sep = False
        for child in el:
            if not isinstance(child.tag, str):
                # Comment or PI: preserve as opaque
                runs.append(_Run(kind="opaque", text="", stack=stack, node=_copy_opaque(child)))
                if child.tail:
                    runs.append(_Run(
                        kind="text", text=child.tail, stack=stack,
                        in_small=in_small, in_italic=in_italic, in_bold=in_bold,
                    ))
                    spoken_acc.append(child.tail)
                continue

            lname = localname(child)
            is_empty = len(child) == 0 and not (child.text or "")
            if lname == "br":
                runs.append(_Run(kind="opaque", text=" ", stack=stack, node=_copy_opaque(child)))
                spoken_acc.append(" ")
                prev_sep = False
            elif lname in ("img", "svg", "hr") or is_empty or is_pagebreak(child):
                runs.append(_Run(kind="opaque", text="", stack=stack, node=_copy_opaque(child)))
                prev_sep = False
            elif is_footnote_sup(child, "".join(spoken_acc)):
                # Preserve footnote superscript untouched in display DOM, exclude from spoken text
                runs.append(_Run(kind="opaque", text="", stack=stack, node=_copy_opaque(child)))
                prev_sep = False
            else:
                if is_heading and el is block_el and prev_sep and lname in SEPARATED_INLINE:
                    # Adjacent <strong>/<span> children in headings represent line breaks
                    runs.append(_Run(kind="opaque", text=" ", stack=stack, node=None))
                    spoken_acc.append(" ")
                node_seq += 1
                c_stack = stack + ((child.tag, tuple(child.attrib.items()), node_seq),)
                walk(
                    child, c_stack,
                    in_small or lname == "small",
                    in_italic or lname in ("i", "em"),
                    in_bold or lname in ("b", "strong"),
                )
                prev_sep = (el is block_el and lname in SEPARATED_INLINE)

            if child.tail:
                runs.append(_Run(
                    kind="text", text=child.tail, stack=stack,
                    in_small=in_small, in_italic=in_italic, in_bold=in_bold,
                ))
                spoken_acc.append(child.tail)
                if child.tail.strip():
                    prev_sep = False

    walk(block_el, (), False, False, False)
    return runs


def _spoken_from_slice(slice_items: list[_Run], is_heading: bool) -> str:
    """Build clean spoken markdown text from a slice of runs."""
    parts: list[str] = []
    for r in slice_items:
        if r.kind == "opaque":
            if r.text:
                parts.append(r.text)
            continue
        t = r.text
        if t.strip() and r.in_small:
            prev = "".join(parts)[-1:]
            if prev.isalpha() or len(t.split()) >= 2 or re.search(r"\w['’]\w", t):
                t = t.lower()
        if not is_heading and t.strip() and r.in_italic:
            t = f"*{t}*"
        parts.append(t)
    s = re.sub(r"\s+", " ", "".join(parts)).strip()
    if is_heading:
        return s.replace("*", "").strip()
    return re.sub(r"\*(\s*)\*", r"\1", s)


def _display_from_slice(slice_items: list[_Run]) -> str:
    parts = [r.text for r in slice_items if r.text]
    return re.sub(r"\s+", " ", "".join(parts)).strip()


def _append_runs_to_parent(parent: etree._Element, items: list[_Run], emitted_ids: set[int]):
    """Reconstruct minimal nested inline XML elements inside `parent` without duplicating `id`."""
    open_stack: list[tuple[tuple, etree._Element]] = []

    def append_text(target: etree._Element, txt: str):
        if not txt:
            return
        if len(target) == 0:
            target.text = (target.text or "") + txt
        else:
            last = target[-1]
            last.tail = (last.tail or "") + txt

    for r in items:
        if r.kind == "opaque" and r.node is None:
            continue
        common = 0
        while common < len(open_stack) and common < len(r.stack) and open_stack[common][0] == r.stack[common]:
            common += 1
        del open_stack[common:]
        cur = open_stack[-1][1] if open_stack else parent
        for entry in r.stack[common:]:
            tag, attrib_items, orig_id = entry
            el = etree.SubElement(cur, tag)
            first_emit = orig_id not in emitted_ids
            emitted_ids.add(orig_id)
            for k, v in attrib_items:
                if k == "id" and not first_emit:
                    continue
                el.set(k, v)
            open_stack.append((entry, el))
            cur = el
        if r.kind == "text":
            append_text(cur, r.text)
        elif r.node is not None:
            cur.append(copy.deepcopy(r.node))


def _slice_runs(runs: list[_Run], char_map: list[tuple[int, int]], start: int, end: int) -> list[_Run]:
    """Extract the exact sub-list of _Runs covering plain-text range [start, end)."""
    if start >= end:
        return []
    out: list[_Run] = []
    first_run, _ = char_map[start]
    last_run, _ = char_map[end - 1]
    run_ranges: dict[int, list[int]] = {}
    for pos in range(start, end):
        ri, ci = char_map[pos]
        if ri not in run_ranges:
            run_ranges[ri] = [ci, ci + 1]
        else:
            run_ranges[ri][1] = ci + 1

    for ri in range(first_run, last_run + 1):
        r = runs[ri]
        if r.kind == "opaque":
            out.append(r)
        elif ri in run_ranges:
            lo, hi = run_ranges[ri]
            out.append(_Run(
                kind="text", text=r.text[lo:hi], stack=r.stack,
                in_small=r.in_small, in_italic=r.in_italic, in_bold=r.in_bold,
            ))
    return out


def _rebuild_block_dom(
    block_el: etree._Element,
    runs: list[_Run],
    char_map: list[tuple[int, int]],
    spans: list[tuple[int, int]],
    seg_ids: list[str],
):
    """Replace `block_el` children with sentence `<span id="...">` wrappers, preserving all markup."""
    block_el.text = None
    for child in list(block_el):
        block_el.remove(child)

    span_tag = f"{{{XHTML_NS}}}span" if isinstance(block_el.tag, str) and block_el.tag.startswith(f"{{{XHTML_NS}}}") else "span"
    emitted_ids: set[int] = set()

    run_plain_bounds: dict[int, tuple[int, int]] = {}
    for pos, (ri, _) in enumerate(char_map):
        if ri not in run_plain_bounds:
            run_plain_bounds[ri] = (pos, pos + 1)
        else:
            run_plain_bounds[ri] = (run_plain_bounds[ri][0], pos + 1)

    char_to_span = [-1] * len(char_map)
    for si, (a, b) in enumerate(spans):
        for p in range(a, b):
            char_to_span[p] = si

    emitted_items: list[tuple[int, _Run]] = []
    last_span_seen = -1
    for ri, r in enumerate(runs):
        if r.kind == "opaque":
            next_span = -1
            for rj in range(ri + 1, len(runs)):
                if rj in run_plain_bounds:
                    next_span = char_to_span[run_plain_bounds[rj][0]]
                    break
            if last_span_seen != -1 and next_span == last_span_seen:
                emitted_items.append((last_span_seen, r))
            else:
                emitted_items.append((-1, r))
            continue

        if ri not in run_plain_bounds:
            emitted_items.append((-1, r))
            continue

        p_lo, p_hi = run_plain_bounds[ri]
        pos = p_lo
        while pos < p_hi:
            si = char_to_span[pos]
            start_ci = char_map[pos][1]
            q = pos + 1
            while q < p_hi and char_to_span[q] == si:
                q += 1
            end_ci = char_map[q - 1][1] + 1
            emitted_items.append((si, _Run(
                kind="text", text=r.text[start_ci:end_ci], stack=r.stack,
                in_small=r.in_small, in_italic=r.in_italic, in_bold=r.in_bold,
            )))
            if si != -1:
                last_span_seen = si
            pos = q

    i = 0
    while i < len(emitted_items):
        si = emitted_items[i][0]
        j = i + 1
        while j < len(emitted_items) and emitted_items[j][0] == si:
            j += 1
        group = [r for _, r in emitted_items[i:j]]
        if si == -1:
            _append_runs_to_parent(block_el, group, emitted_ids)
        else:
            span_el = etree.SubElement(block_el, span_tag)
            span_el.set("id", seg_ids[si])
            _append_runs_to_parent(span_el, group, emitted_ids)
        i = j


def _collect_leaf_blocks_with_anchors(body: etree._Element) -> list[tuple[etree._Element, tuple[str, ...]]]:
    """Collect `(leaf_block_el, anchor_ids)` pairs in document order (O(N)), preserving any
    direct text or inline runs inside non-leaf blocks (e.g. `<li>Main point<ul><li>Sub</li></ul></li>`)
    by wrapping those inline spans so they are segmented and highlighted without layout shifts.

    `anchor_ids` captures DOM `id` (and `<a name=...>`) attributes on opening wrapper ancestors,
    preceding empty anchor siblings, the leaf block itself, and its inline descendants so TOC
    `#fragment` links can be mapped back to exact `BlockResult` boundaries.
    """
    # Hold strong references to lxml _Element proxies (never id(el)): lxml allocates wrappers
    # lazily and frees them when unreferenced, so a second traversal gets fresh proxies with
    # different id()s unless the original proxy stays alive in this set.
    has_block_desc: set[etree._Element] = set()

    def mark_blocks(el: etree._Element) -> bool:
        if not isinstance(el.tag, str):
            return False
        if is_non_spoken_container(el):
            return False
        lname = localname(el)
        child_has = False
        for child in el:
            if mark_blocks(child):
                child_has = True
        if child_has:
            has_block_desc.add(el)
        return child_has or (lname in BLOCK_TAGS)

    mark_blocks(body)

    span_tag = (
        f"{{{XHTML_NS}}}span"
        if isinstance(body.tag, str) and body.tag.startswith(f"{{{XHTML_NS}}}")
        else "span"
    )
    leaves: list[tuple[etree._Element, tuple[str, ...]]] = []
    pending_ids: list[str] = []
    seen_pending: set[str] = set()

    def record_anchor(node: etree._Element):
        if not isinstance(node.tag, str):
            return
        attrs = ("id", "name") if localname(node) == "a" else ("id",)
        for attr in attrs:
            val = (node.get(attr) or "").strip()
            if val and val not in seen_pending:
                seen_pending.add(val)
                pending_ids.append(val)

    def claim_anchors_for(leaf_el: etree._Element) -> tuple[str, ...]:
        record_anchor(leaf_el)
        for desc in leaf_el.iterdescendants():
            record_anchor(desc)
        out = tuple(pending_ids)
        pending_ids.clear()
        seen_pending.clear()
        return out

    def wrap_inline_segment(
        parent: etree._Element,
        insert_idx: int,
        lead_text: str | None,
        inline_nodes: list[etree._Element],
    ) -> etree._Element:
        wrapper = etree.Element(span_tag)
        wrapper.text = lead_text
        for node in inline_nodes:
            parent.remove(node)
            wrapper.append(node)
        parent.insert(insert_idx, wrapper)
        return wrapper

    def walk(el: etree._Element):
        if not isinstance(el.tag, str):
            return
        if is_non_spoken_container(el):
            return
        lname = localname(el)
        record_anchor(el)
        is_block = lname in BLOCK_TAGS
        has_desc = el in has_block_desc
        if is_block and not has_desc:
            leaves.append((el, claim_anchors_for(el)))
            return
        if not (is_block and has_desc):
            for child in list(el):
                walk(child)
            return

        # Non-leaf block: preserve direct text / inline children around child blocks
        # by wrapping each non-empty contiguous inline span in an inline <span>.
        children = list(el)
        buf_lead: str | None = el.text if (el.text and el.text.strip()) else None
        buf_nodes: list[etree._Element] = []
        buf_has_text = bool(buf_lead)
        if buf_lead is not None:
            el.text = None

        def flush_before(ref_child: etree._Element | None):
            nonlocal buf_lead, buf_nodes, buf_has_text
            if buf_has_text:
                idx = list(el).index(ref_child) if ref_child is not None else len(el)
                wrapper = wrap_inline_segment(el, idx, buf_lead, buf_nodes)
                leaves.append((wrapper, claim_anchors_for(wrapper)))
            else:
                for node in buf_nodes:
                    record_anchor(node)
                    for desc in node.iterdescendants():
                        record_anchor(desc)
            buf_lead = None
            buf_nodes = []
            buf_has_text = False

        for child in children:
            child_is_block_branch = isinstance(child.tag, str) and (
                localname(child) in BLOCK_TAGS or child in has_block_desc or is_non_spoken_container(child)
            )
            if child_is_block_branch:
                flush_before(child)
                walk(child)
                if child.tail and child.tail.strip():
                    buf_lead = child.tail
                    child.tail = None
                    buf_has_text = True
            else:
                buf_nodes.append(child)
                if (isinstance(child.tag, str) and ("".join(child.itertext()).strip() or localname(child) == "img")) or (
                    child.tail and child.tail.strip()
                ):
                    buf_has_text = True

        flush_before(None)

    walk(body)
    return leaves


def segment_xhtml(raw: bytes, spine_index: int, spine_href: str) -> tuple[bytes, list[BlockResult]]:
    """Parse one spine XHTML file, wrap sentences with `p{spine:03d}-s{seq:04d}`, and return
    `(tagged_xhtml_bytes, block_results)` in a single deterministic pass.
    """
    root = parse_xhtml(raw)
    body = find_body(root)

    leaf_blocks = _collect_leaf_blocks_with_anchors(body)

    results: list[BlockResult] = []
    seq = 0
    para_idx = 0
    carry_ids: list[str] = []

    def claim_carry() -> tuple[str, ...]:
        if not carry_ids:
            return ()
        out = tuple(carry_ids)
        carry_ids.clear()
        return out

    for block_idx, (el, el_anchors) in enumerate(leaf_blocks):
        for aid in el_anchors:
            if aid not in carry_ids:
                carry_ids.append(aid)
        if is_pagebreak(el):
            continue
        cls = el.get("class", "").strip()
        imgs = [c for c in el.iter() if localname(c) == "img"]
        for img in imgs:
            alt = img.get("alt") or posixpath.basename(img.get("src", ""))
            results.append(BlockResult(
                kind="image", css_class=cls, segments=[], image_alt=alt,
                anchor_ids=claim_carry(),
            ))

        raw_runs = _flatten_block(el, is_heading=False)
        plain_check = _spoken_from_slice(raw_runs, is_heading=False).replace("*", "").strip()
        # Skip empty blocks and pure typographic scene-break ornaments (e.g. "· · ·", "— — —", "❖")
        if not plain_check or not any(ch.isalnum() for ch in plain_check):
            if not imgs:
                results.append(BlockResult(kind="blank", css_class=cls, segments=[]))
            continue

        text_runs = [r for r in raw_runs if r.kind == "text" and r.text.strip()]
        whole_bold = bool(text_runs) and all(r.in_bold for r in text_runs)
        lname = localname(el)
        is_heading = lname in {"h1", "h2", "h3", "h4", "h5", "h6"} or (
            len(plain_check) < 120 and (
                bool(HEADING_CLASS.match(cls)) or whole_bold or (plain_check.isupper() and len(plain_check) < 60)
            )
        )
        runs = _flatten_block(el, is_heading=True) if is_heading else raw_runs

        plain_chars: list[str] = []
        char_map: list[tuple[int, int]] = []
        for ri, r in enumerate(runs):
            if r.kind == "text":
                for ci, ch in enumerate(r.text):
                    plain_chars.append(ch)
                    char_map.append((ri, ci))
            elif r.text:
                plain_chars.append(" ")
                char_map.append((ri, 0))
        plain = "".join(plain_chars)

        if is_heading:
            a, b = 0, len(plain)
            while a < b and plain[a].isspace():
                a += 1
            while b > a and plain[b - 1].isspace():
                b -= 1
            spans = [(a, b)] if a < b else []
        else:
            spans = split_sentences(plain)

        if not spans:
            continue

        block_segs: list[Segment] = []
        seg_ids: list[str] = []
        for a, b in spans:
            seq += 1
            seg_id = f"p{spine_index:03d}-s{seq:04d}"
            seg_ids.append(seg_id)
            sl = _slice_runs(runs, char_map, a, b)
            spoken = _spoken_from_slice(sl, is_heading=is_heading)
            display = _display_from_slice(sl)
            sha1 = hashlib.sha1(display.encode("utf-8")).hexdigest()[:12]
            block_segs.append(Segment(
                id=seg_id,
                spine_index=spine_index,
                spine_href=spine_href,
                block_index=block_idx,
                paragraph_index=para_idx,
                kind="heading" if is_heading else "para",
                display_text=display,
                spoken_text=spoken,
                css_class=cls,
                text_sha1=sha1,
            ))

        _rebuild_block_dom(el, runs, char_map, spans, seg_ids)
        results.append(BlockResult(
            kind="heading" if is_heading else "para",
            css_class=cls,
            segments=block_segs,
            anchor_ids=claim_carry(),
        ))
        para_idx += 1

    return serialize_xhtml(root), results
