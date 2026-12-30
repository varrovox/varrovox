"""EPUB -> books/<slug>/ : original.epub, book.toml, cover, xhtml/, segments.json, source/*.md, script/*.md.

Chapters come from the EPUB's table of contents. Each chapter takes every spine file from its TOC
entry up to the next one, so unlisted files (half-title pages, photo recaps) land in the chapter
before them for the prep pass to keep or cut.
"""
from __future__ import annotations

import io
import math
import os
import posixpath
import re
import shutil
import tempfile
import threading
import tomllib
import zipfile
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path

from .book import (
    BOOKS,
    DEFAULT_LANG,
    DEFAULT_SPEED,
    DEFAULT_VOICE,
    atomic_write_json,
    atomic_write_text,
    book_slug,
    chapter_slug_stem,
    format_pauses_toml,
    read_book_toml,
    sanitize_toml_ctrl,
    toml_str,
    validate_slug,
    write_book_toml,
)
from .convert import convert_to_epub, needs_conversion
from .roman import roman_to_int
from .segment import BlockResult, segment_xhtml
from .text import ensure_stop
from .xmlutil import (
    EPUB_NSMAP as NS,
    MAX_ZIP_ENTRY_BYTES,
    MAX_ZIP_TOTAL_BYTES,
    TocNode,
    localname,
    parse_epub_toc_tree,
    read_epub_package,
    safe_zip_read,
    strip_html_text,
)

_SAFE_COVER_FORMAT_EXT = {
    "JPEG": ".jpg",
    "PNG": ".png",
    "WEBP": ".webp",
    "GIF": ".gif",
}
MAX_COVER_BYTES = 32 * 1024 * 1024
_PIL_PIXEL_LIMIT_LOCK = threading.Lock()


def _validate_raster_cover(raw: bytes) -> str | None:
    """Validate untrusted EPUB cover bytes with Pillow and return a safe raster extension."""
    if not raw or len(raw) > MAX_COVER_BYTES:
        return None
    try:
        from PIL import Image

        with _PIL_PIXEL_LIMIT_LOCK:
            prev_max = Image.MAX_IMAGE_PIXELS
            Image.MAX_IMAGE_PIXELS = 40_000_000
            try:
                with Image.open(io.BytesIO(raw)) as img:
                    fmt = (img.format or "").upper()
                    ext = _SAFE_COVER_FORMAT_EXT.get(fmt)
                    if not ext:
                        return None
                    img.verify()
                    return ext
            finally:
                Image.MAX_IMAGE_PIXELS = prev_max
    except Exception:
        return None
SKIP_TOC = re.compile(
    r"^\s*(cover|title\s*page|copyright|(table\s+of\s+)?contents|also\s+by|index|colophon|"
    r"about\s+the\s+publisher|newsletter|(?:the\s+)?(?:full\s+)?project\s+gutenberg\b.*\blicense)\b",
    re.I,
)
FRAGMENT_SPLIT_MIN_WORDS = 10_000
DEGENERATE_TOC_SPLIT_MIN_WORDS = 15_000
SUBSECTION_NUM_RE = re.compile(r"^\s*\d+\.\d+\b")
FALLBACK_CHAPTER_HEADING_RE = re.compile(
    r"^\s*(?:chapter|part|book|act|stave|letter|prologue|epilogue|section)\b",
    re.I,
)
AUTHOR_ROLE_RE = re.compile(r"\s*\[[^\]]+\]")
AUTHOR_YEARS_RE = re.compile(
    r",?\s*(?:active\s+|ca\.\s+|fl\.\s+|b\.\s+|d\.\s+)?\d{1,4}\??\s*(?:B\.?C\.?E?\.?|C\.?E\.?|A\.?D\.?)?\s*-\s*(?:\d{1,4}\??\s*(?:B\.?C\.?E?\.?|C\.?E\.?|A\.?D\.?)?)?",
    re.I,
)
AUTHOR_SINGLE_YR_RE = re.compile(r",?\s*(?:b\.|d\.|fl\.|ca\.)\s*\d{3,4}\??", re.I)
GUTENBERG_TITLE_RE = re.compile(
    r"(?i),?\s*\b(?:graf|gräfin|baron|baroness|comte|comtesse|viscount|marquis|marquess|duchess|duke|earl|lord|lady|sir|saint|st\.|emperor of rome|king of [a-z\s]+|queen of [a-z\s]+|prince of [a-z\s]+)\b\.?"
)
AUTHOR_SUFFIXES = frozenset({"jr", "jr.", "sr", "sr.", "ii", "iii", "iv", "phd", "ph.d.", "md", "m.d."})
SURNAME_PARTICLES = frozenset({"de", "del", "della", "da", "di", "du", "la", "le", "van", "von", "der", "st", "st."})
BROAD_GENRES = frozenset({
    "fiction", "poetry", "drama", "history", "biography", "autobiography",
    "philosophy", "essays", "humor", "science", "travel", "fantasy", "mystery",
    "short stories", "juvenile fiction", "historical fiction", "science fiction",
})
BYLINE = re.compile(r"\*?(by [^*]{2,60})\*?", re.I)
NUMBER_WORDS = [
    "zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
    "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen",
    "eighteen", "nineteen", "twenty", "twenty-one", "twenty-two", "twenty-three",
    "twenty-four", "twenty-five", "twenty-six", "twenty-seven", "twenty-eight",
    "twenty-nine", "thirty",
]
SMALL_WORDS = {"a", "an", "and", "as", "at", "but", "by", "for", "in", "of", "on", "or", "the", "to", "vs", "with"}
ISBN13_RE = re.compile(r"(?<!\d)(97[89]\d{10})(?!\d)")
ISBN10_RE = re.compile(r"(?<!\d)(\d{9}[\dXx])(?!\d)")


def chapter_number(word: str) -> int | None:
    raw = word.strip().rstrip(".:")
    w = raw.lower()
    if w.isdigit():
        return int(w)
    if w in NUMBER_WORDS:
        return NUMBER_WORDS.index(w)
    # Accept strict canonical Roman numerals (up to 99) only when written all-caps ("IV", "XII")
    # or unambiguous lowercase Roman ("i".."xii"), never mixed-case words like "Ill" or "Liv".
    if raw and (raw.isupper() or w in {"i", "ii", "iii", "iv", "v", "vi", "vii", "viii", "ix", "x", "xi", "xii"}):
        val = roman_to_int(raw.upper())
        if val is not None and val <= 99:
            return val
    return None


def title_case(s: str) -> str:
    if not s.isupper():
        return s
    words = s.lower().split()
    return " ".join(w if (i and w in SMALL_WORDS) else w[:1].upper() + w[1:] for i, w in enumerate(words))


class Epub:
    def __init__(self, path: Path):
        self.path = path
        self.zip = zipfile.ZipFile(path)
        self._zip_budget = [MAX_ZIP_TOTAL_BYTES]
        try:
            (
                self.opf_path,
                self.base,
                self.opf,
                self.version,
                self.manifest,
                self.spine_ids,
                self.spine,
            ) = read_epub_package(self.zip, budget=self._zip_budget)
        except BaseException:
            self.zip.close()
            raise

    def read_entry(self, name: str, *, max_bytes: int = MAX_ZIP_ENTRY_BYTES) -> bytes:
        return safe_zip_read(self.zip, name, max_bytes=max_bytes, budget=self._zip_budget)

    def close(self):
        self.zip.close()

    def __enter__(self) -> "Epub":
        return self

    def __exit__(self, *_args):
        self.close()

    def dc(self, name: str) -> str:
        el = self.opf.find(f".//dc:{name}", namespaces=NS)
        return (el.text or "").strip() if el is not None else ""

    def identifiers(self) -> list[str]:
        out = []
        for el in self.opf.iterfind(".//dc:identifier", namespaces=NS):
            val = (el.text or "").strip()
            if val and val not in out:
                out.append(val)
        return out

    def is_gutenberg(self) -> bool:
        for val in self.identifiers():
            if "gutenberg.org" in val.lower():
                return True
        if "gutenberg.org" in self.dc("source").lower():
            return True
        return False

    def isbn(self) -> str:
        """Scan all dc:identifier elements and return a normalized ISBN-13 (preferred) or ISBN-10."""
        isbn10 = ""
        for raw in self.identifiers():
            cleaned = re.sub(r"[\s-]+", "", raw)
            m13 = ISBN13_RE.search(cleaned)
            if m13:
                return m13.group(1)
            if not isbn10 and ("isbn" in raw.lower() or re.fullmatch(r"\d{9}[\dXx]", cleaned)):
                m10 = ISBN10_RE.search(cleaned)
                if m10:
                    isbn10 = m10.group(1).upper()
        return isbn10

    def series(self) -> tuple[str, float]:
        """Extract (series_name, series_index) from Calibre or EPUB3 OPF metadata."""
        name = ""
        idx = 0.0
        for el in self.opf.iter():
            if localname(el) != "meta":
                continue
            mname = (el.get("name") or "").strip().lower()
            mcontent = (el.get("content") or "").strip()
            mprop = (el.get("property") or "").strip().lower()
            mtext = (el.text or "").strip()
            if mname == "calibre:series" and mcontent:
                name = " ".join(mcontent.split())
            elif mname == "calibre:series_index" and mcontent:
                try:
                    v = float(mcontent)
                    if math.isfinite(v) and v > 0:
                        idx = v
                except ValueError:
                    pass
            elif mprop == "belongs-to-collection" and mtext and not name:
                name = " ".join(mtext.split())
            elif mprop == "group-position" and mtext and idx == 0.0:
                try:
                    v = float(mtext)
                    if math.isfinite(v) and v > 0:
                        idx = v
                except ValueError:
                    pass
        return name, idx

    def toc_tree(self) -> list[TocNode]:
        """Hierarchical TOC tree preserving `#fragment` targets for both EPUB3 nav and NCX."""
        return parse_epub_toc_tree(self.zip, self.manifest, budget=self._zip_budget)

    def cover(self) -> tuple[bytes, str] | None:
        cover_id = None
        meta = self.opf.find(".//opf:metadata/opf:meta[@name='cover']", namespaces=NS)
        if meta is not None:
            cover_id = meta.get("content")
        names = set(self.zip.namelist())
        candidates = [
            v for k, v in self.manifest.items()
            if v["href"] in names and v["type"].startswith("image/") and (
                k == cover_id or "cover-image" in v["props"].split() or "cover" in k.lower()
            )
        ]
        if not candidates:
            return None
        # Validate decoded raster bytes and derive extension from the detected format,
        # never trusting untrusted OPF media-type or href extensions (e.g. .js/.svg/.html).
        for cand in sorted(candidates, key=lambda v: self.zip.getinfo(v["href"]).file_size, reverse=True):
            try:
                raw = self.read_entry(cand["href"], max_bytes=MAX_COVER_BYTES)
            except (KeyError, ValueError):
                continue
            safe_ext = _validate_raster_cover(raw)
            if safe_ext:
                return raw, safe_ext
        return None


def format_heading_piece(text: str, is_first: bool = False) -> str:
    clean = title_case(text.strip().rstrip("."))
    if is_first and chapter_number(clean) is not None and len(clean.split()) == 1:
        n = chapter_number(clean)
        clean = f"Chapter {NUMBER_WORDS[n].title() if n < len(NUMBER_WORDS) else n}"
    return ensure_stop(clean)


def clean_author(raw: str, is_gutenberg: bool = False) -> str:
    """Normalize EPUB dc:creator strings (strip roles/dates, Gutenberg titles, and single-author 'Last, First')."""
    s = (raw or "").strip()
    if not s:
        return ""
    s = AUTHOR_ROLE_RE.sub("", s)
    s = AUTHOR_YEARS_RE.sub("", s)
    s = AUTHOR_SINGLE_YR_RE.sub("", s)
    if is_gutenberg:
        s = GUTENBERG_TITLE_RE.sub("", s)
    s = s.strip(" ,;")
    if not s:
        return ""
    if s.count(",") == 1:
        left, right = [p.strip(" ,") for p in s.split(",", 1)]
        left_words = left.split()
        right_words = right.split()
        is_surname = len(left_words) == 1 or (len(left_words) == 2 and left_words[0].lower() in SURNAME_PARTICLES)
        if is_surname and right_words and right.lower() not in AUTHOR_SUFFIXES and len(right_words) <= 3:
            s = f"{right} {left}"
    return re.sub(r"\s+", " ", s).strip()


def clean_genre(raw: str, is_gutenberg: bool = False) -> str:
    """Simplify verbose MARC subject headings (e.g. 'Adultery -- Fiction' -> 'Fiction') on Gutenberg EPUBs."""
    s = re.sub(r"\s+", " ", (raw or "")).strip()
    if not s or not is_gutenberg or " -- " not in s:
        return s
    parts = [p.strip() for p in s.split(" -- ") if p.strip()]
    for part in reversed(parts):
        if part.lower() in BROAD_GENRES:
            return part
    return " · ".join(parts)


def display_title(toc_title: str) -> str:
    m = re.match(r"^\s*(?:chapter\s+)?(\S+)\s*[-–—:.]\s*(.+)$", toc_title, re.I)
    if m and chapter_number(m.group(1)) is not None:
        return f"Chapter {chapter_number(m.group(1))}: {m.group(2).strip()}"
    return title_case(toc_title)


def _safe_md_comment(text: str) -> str:
    """Make untrusted text safe inside a single-line HTML comment in script markdown."""
    cleaned = re.sub(r"[\r\n]+", " ", str(text or "")).strip()
    while "--" in cleaned:
        cleaned = cleaned.replace("--", "—")
    return cleaned.rstrip("-")


def chapter_markdown(blocks: list[BlockResult], source_files: list[str]) -> str:
    """Format segmented blocks into ID-tagged chapter markdown (`# [pXXX-sYYYY] ...`)."""
    safe_sources = ", ".join(_safe_md_comment(f) for f in source_files)
    chunks: list[str] = [f"<!-- source: {safe_sources} -->"]

    # Collect leading heading blocks (and optional immediate byline) without merging separate DOM IDs
    lead_lines: list[str] = []
    i = 0
    while i < len(blocks) and blocks[i].kind in ("heading", "blank"):
        if blocks[i].kind == "heading":
            for seg in blocks[i].segments:
                txt = format_heading_piece(seg.spoken_text, is_first=(len(lead_lines) == 0))
                lead_lines.append(f"# [{seg.id}] {txt}")
        i += 1
    if lead_lines and i < len(blocks) and blocks[i].kind == "para" and len(blocks[i].segments) == 1:
        byline = BYLINE.fullmatch(blocks[i].segments[0].spoken_text)
        if byline:
            seg = blocks[i].segments[0]
            txt = ensure_stop(byline.group(1)[0].upper() + byline.group(1)[1:])
            lead_lines.append(f"# [{seg.id}] {txt}")
            i += 1
    if lead_lines:
        chunks.append("\n".join(lead_lines))

    para_classes = Counter(b.css_class for b in blocks if b.kind == "para")
    body_class = para_classes.most_common(1)[0][0] if para_classes else ""
    pending_break = False
    after_image = False

    for b in blocks[i:]:
        if b.kind == "blank":
            pending_break = True
            continue
        if b.kind == "image":
            chunks.append(f"<!-- image: {_safe_md_comment(b.image_alt)} -->")
            after_image = True
            continue
        if pending_break and chunks[-1] != "---" and not chunks[-1].startswith("#"):
            chunks.append("---")
        pending_break = False
        if b.kind == "heading":
            chunks.append("\n".join(
                f"## [{seg.id}] {format_heading_piece(seg.spoken_text)}" for seg in b.segments
            ))
        elif after_image and b.css_class != body_class:
            chunks.append("\n".join(f"> [{seg.id}] {seg.spoken_text}" for seg in b.segments))
        else:
            chunks.append("\n".join(f"[{seg.id}] {seg.spoken_text}" for seg in b.segments))
        after_image = False

    while chunks and chunks[-1] == "---":
        chunks.pop()
    return "\n\n".join(chunks) + "\n"


@dataclass
class _TocMarker:
    raw_title: str
    title: str
    spine_idx: int
    gpos: int
    fragment: str = ""
    parent_id: int | None = None
    parent_title: str = ""
    from_parent_expand: bool = False
    is_parent_intro: bool = False
    node_id: int = 0
    order: int = 0


def _looks_like_subsections(entries: list[_TocMarker]) -> bool:
    """True when fragment entries inside a spine file are dotted numbered subsections
    (e.g. `1.1 ...`, `14.2 ...`) rather than standalone chapters."""
    if not entries:
        return False
    hits = sum(1 for e in entries if SUBSECTION_NUM_RE.match(e.raw_title))
    return hits >= max(2, len(entries) // 2)


def _plan_chapters(
    toc_tree: list[TocNode],
    spine: list[str],
    spine_blocks: dict[str, list[BlockResult]],
) -> list[tuple[str, list[BlockResult], list[str]]]:
    """Partition `spine_blocks` into ordered `(chapter_title, blocks, source_files)` entries.

    For standard 1-chapter-per-spine EPUBs this behaves identically to spine-level grouping.
    For oversized multi-chapter spine files (such as Project Gutenberg's ~300 KB Ebookmaker
    chunks that pack 15–35 chapters into one XHTML file with `#fragment` TOC anchors), it
    splits cleanly along resolved `#fragment` boundaries without altering `xhtml/` or `segments.json`.
    """
    global_blocks: list[tuple[int, str, BlockResult]] = []
    spine_start_gpos: dict[int, int] = {}
    spine_words: dict[int, int] = {}
    anchor_gpos: dict[tuple[int, str], int] = {}
    spine_index = {h: i for i, h in enumerate(spine)}

    for sp_idx, href in enumerate(spine):
        spine_start_gpos[sp_idx] = len(global_blocks)
        blocks = spine_blocks.get(href, [])
        words = 0
        for blk in blocks:
            gpos = len(global_blocks)
            global_blocks.append((sp_idx, href, blk))
            for aid in blk.anchor_ids:
                anchor_gpos.setdefault((sp_idx, aid), gpos)
            for seg in blk.segments:
                words += len(seg.display_text.split())
        spine_words[sp_idx] = words

    def resolve(node: TocNode) -> tuple[int, int] | None:
        if not node.href or node.href not in spine_index:
            return None
        sp_idx = spine_index[node.href]
        if node.fragment and (sp_idx, node.fragment) in anchor_gpos:
            return sp_idx, anchor_gpos[(sp_idx, node.fragment)]
        return sp_idx, spine_start_gpos[sp_idx]

    next_id = 0
    order = 0

    def walk(nodes: list[TocNode], parent_id: int | None = None, parent_title: str = "") -> list[_TocMarker]:
        nonlocal next_id, order
        out: list[_TocMarker] = []
        for node in nodes:
            next_id += 1
            my_id = next_id
            res = resolve(node)
            if node.children:
                my_title = display_title(node.title) if (node.title and not SKIP_TOC.match(node.title)) else parent_title
                kids = walk(node.children, parent_id=my_id, parent_title=my_title)
                distinct_kid_spines = {k.spine_idx for k in kids}
                distinct_kid_gpos = {k.gpos for k in kids}
                kid_words = sum(spine_words.get(sp, 0) for sp in distinct_kid_spines)
                multi_file = len(distinct_kid_spines) >= 2
                parent_separate_file = res is not None and bool(distinct_kid_spines) and res[0] not in distinct_kid_spines
                multi_frag_large = (
                    len(distinct_kid_gpos) >= 2
                    and kid_words >= FRAGMENT_SPLIT_MIN_WORDS
                    and not _looks_like_subsections(kids)
                )
                if multi_file or parent_separate_file or multi_frag_large:
                    for k in kids:
                        k.from_parent_expand = True
                    if res is not None:
                        first_kid_gpos = min(k.gpos for k in kids)
                        if res[0] not in distinct_kid_spines or res[1] < first_kid_gpos:
                            order += 1
                            out.append(_TocMarker(
                                raw_title=node.title,
                                title=display_title(node.title),
                                spine_idx=res[0],
                                gpos=res[1],
                                fragment=node.fragment,
                                parent_id=parent_id,
                                parent_title=parent_title,
                                is_parent_intro=True,
                                node_id=my_id,
                                order=order,
                            ))
                    out.extend(kids)
                    continue
                if res is None and kids:
                    out.extend(kids)
                    continue
            if res is not None:
                order += 1
                out.append(_TocMarker(
                    raw_title=node.title,
                    title=display_title(node.title),
                    spine_idx=res[0],
                    gpos=res[1],
                    fragment=node.fragment,
                    parent_id=parent_id,
                    parent_title=parent_title,
                    node_id=my_id,
                    order=order,
                ))
        return out

    raw_markers = walk(toc_tree)

    # Disambiguate colliding child chapter titles across multiple Parts/Books
    # (e.g., Part One..Eight each containing "Chapter 1" -> "Part One: Chapter 1", etc.).
    parents_by_title: dict[str, set[int]] = {}
    for m in raw_markers:
        if m.parent_id is not None and not m.is_parent_intro and not SKIP_TOC.match(m.raw_title):
            parents_by_title.setdefault(m.title.strip().lower(), set()).add(m.parent_id)
    colliding_parents: set[int] = set()
    for pids in parents_by_title.values():
        if len(pids) >= 2:
            colliding_parents.update(pids)
    for m in raw_markers:
        if m.parent_id in colliding_parents and m.parent_title:
            if not m.title.strip().lower().startswith(m.parent_title.strip().lower()):
                m.title = f"{m.parent_title}: {m.title}"

    # Spine-level fragment-splitting gate: only keep multiple markers inside a single spine
    # file when expanded from a parent Part/Book or when the spine file is oversized and its
    # extra entries are genuine chapters (not dotted 1.1/14.2 subsections).
    by_spine: dict[int, list[_TocMarker]] = {}
    for m in raw_markers:
        by_spine.setdefault(m.spine_idx, []).append(m)

    filtered: list[_TocMarker] = []
    for sp_idx in sorted(by_spine):
        group = sorted(by_spine[sp_idx], key=lambda m: (m.gpos, m.order))
        distinct_gpos = {m.gpos for m in group}
        any_expanded = any(m.from_parent_expand for m in group)
        allow_split = len(distinct_gpos) >= 2 and (
            any_expanded
            or (
                spine_words.get(sp_idx, 0) >= FRAGMENT_SPLIT_MIN_WORDS
                and not _looks_like_subsections(group[1:])
            )
        )
        if allow_split:
            filtered.extend(group)
        else:
            first = group[0]
            first.gpos = spine_start_gpos[sp_idx]
            filtered.append(first)
            # Keep subsequent SKIP_TOC fragment anchors (e.g. inline "Contents" table inside a
            # frontmatter spine file) as stop boundaries so boilerplate isn't narrated.
            for extra in group[1:]:
                if extra.gpos > first.gpos and SKIP_TOC.match(extra.raw_title):
                    filtered.append(extra)

    filtered.sort(key=lambda m: (m.gpos, m.order))

    deduped: list[_TocMarker] = []
    for m in filtered:
        if deduped and deduped[-1].gpos == m.gpos:
            prev = deduped[-1]
            if prev.is_parent_intro and m.parent_id == prev.node_id and not SKIP_TOC.match(m.raw_title):
                deduped[-1] = m
            continue
        deduped.append(m)

    # Fold heading-only intros (zero body paragraphs before the next marker) into their chapter
    merged: list[_TocMarker] = []
    i = 0
    while i < len(deduped):
        cur = deduped[i]
        if (
            i + 1 < len(deduped)
            and not SKIP_TOC.match(cur.raw_title)
            and not SKIP_TOC.match(deduped[i + 1].raw_title)
        ):
            nxt = deduped[i + 1]
            between = global_blocks[cur.gpos : nxt.gpos]
            has_body = any(blk.kind == "para" and blk.segments for _, _, blk in between)
            if not has_body and cur.spine_idx == nxt.spine_idx:
                if cur.is_parent_intro and nxt.parent_id == cur.node_id:
                    nxt.gpos = cur.gpos
                    nxt.spine_idx = cur.spine_idx
                    i += 1
                    continue
                deduped[i + 1] = cur
                i += 1
                continue
        merged.append(cur)
        i += 1

    planned: list[tuple[str, list[BlockResult], list[str]]] = []
    for n, cur in enumerate(merged):
        if SKIP_TOC.match(cur.raw_title):
            continue
        end_gpos = merged[n + 1].gpos if n + 1 < len(merged) else len(global_blocks)
        slice_items = global_blocks[cur.gpos : end_gpos]
        blocks = [blk for _, _, blk in slice_items]
        if not any(b.segments for b in blocks):
            continue
        name = cur.title
        if cur.raw_title.rstrip().endswith(":"):
            heading = next((b.segments[0].spoken_text for b in blocks if b.kind == "heading" and b.segments), "")
            name = display_title(heading.rstrip(".")) if heading else name.rstrip(":")
        src_files: list[str] = []
        seen_src: set[str] = set()
        for _, href, _ in slice_items:
            base = posixpath.basename(href)
            if base not in seen_src:
                seen_src.add(base)
                src_files.append(base)
        planned.append((name, blocks, src_files))

    # Safety-net fallback for broken/single-entry TOCs (common in Calibre-converted EPUBs):
    # if the entire book collapsed into <=2 chapters and a chapter is oversized (>=15k words)
    # with multiple explicit Chapter/Part headings, split at those headings.
    if len(planned) <= 2:
        expanded: list[tuple[str, list[BlockResult], list[str]]] = []
        for name, blocks, src_files in planned:
            words = sum(len(s.display_text.split()) for b in blocks for s in b.segments)
            if words < DEGENERATE_TOC_SPLIT_MIN_WORDS:
                expanded.append((name, blocks, src_files))
                continue
            cut_indices: list[int] = []
            for bi, blk in enumerate(blocks):
                if blk.kind == "heading" and blk.segments:
                    head_txt = blk.segments[0].display_text.strip()
                    if FALLBACK_CHAPTER_HEADING_RE.match(head_txt):
                        if cut_indices:
                            # Require body prose since the previous cut so Part + Chapter headings stay paired
                            if any(b.kind == "para" and b.segments for b in blocks[cut_indices[-1] : bi]):
                                cut_indices.append(bi)
                        else:
                            cut_indices.append(bi)
            if len(cut_indices) < 2:
                expanded.append((name, blocks, src_files))
                continue
            if cut_indices[0] > 0 and any(b.kind == "para" and b.segments for b in blocks[: cut_indices[0]]):
                expanded.append((name, blocks[: cut_indices[0]], src_files))
            else:
                cut_indices[0] = 0
            for ci, start_bi in enumerate(cut_indices):
                end_bi = cut_indices[ci + 1] if ci + 1 < len(cut_indices) else len(blocks)
                chunk = blocks[start_bi:end_bi]
                if not any(b.segments for b in chunk):
                    continue
                first_head = next(
                    (b.segments[0].display_text.strip() for b in chunk if b.kind == "heading" and b.segments),
                    name,
                )
                expanded.append((display_title(first_head.rstrip(".")), chunk, src_files))
        planned = expanded
    return planned


@dataclass
class ExtractInfo:
    book_dir: Path
    source_format: str = "epub"
    warnings: list[str] = field(default_factory=list)


def extract_with_info(
    epub_path: Path,
    slug: str | None = None,
    force: bool = False,
    copy_epub: bool = True,
    *,
    books_dir: Path | None = None,
) -> ExtractInfo:
    src_path = Path(epub_path)
    if needs_conversion(src_path):
        with tempfile.TemporaryDirectory(prefix="varrovox-convert-") as td:
            conv = convert_to_epub(src_path, Path(td) / "converted.epub")
            with Epub(conv.epub_path) as epub:
                # Always materialize the converted canonical EPUB into books/<slug>/original.epub
                # (never writing into external read-only roots or setting source_epub to a non-EPUB file).
                book_dir = _extract_open(
                    epub,
                    conv.epub_path,
                    slug=slug,
                    force=force,
                    copy_epub=True,
                    source_name=src_path.name,
                    source_format=conv.source_format,
                    conversion_warnings=conv.warnings,
                    books_dir=books_dir,
                )
            return ExtractInfo(
                book_dir=book_dir,
                source_format=conv.source_format,
                warnings=list(conv.warnings),
            )
    with Epub(src_path) as epub:
        book_dir = _extract_open(epub, src_path, slug=slug, force=force, copy_epub=copy_epub, books_dir=books_dir)
    return ExtractInfo(book_dir=book_dir, source_format="epub", warnings=[])


def extract(
    epub_path: Path,
    slug: str | None = None,
    force: bool = False,
    copy_epub: bool = True,
    *,
    books_dir: Path | None = None,
) -> Path:
    return extract_with_info(epub_path, slug=slug, force=force, copy_epub=copy_epub, books_dir=books_dir).book_dir


def _extract_open(
    epub: Epub,
    epub_path: Path,
    slug: str | None = None,
    force: bool = False,
    copy_epub: bool = True,
    source_name: str | None = None,
    source_format: str = "epub",
    conversion_warnings: list[str] | None = None,
    books_dir: Path | None = None,
) -> Path:
    fallback_stem = Path(source_name).stem if source_name else epub_path.stem
    title = epub.dc("title") or fallback_stem
    slug = validate_slug(slug or book_slug(title))
    # Validate TOC before creating or mutating book_dir so invalid/no-TOC EPUBs fail cleanly without orphans.
    toc_tree = epub.toc_tree()
    book_dir = (books_dir if books_dir is not None else BOOKS) / slug
    created_dir = not book_dir.exists()
    book_dir.mkdir(parents=True, exist_ok=True)
    try:
        return _extract_open_into(
            epub,
            epub_path,
            book_dir=book_dir,
            title=title,
            toc_tree=toc_tree,
            force=force,
            copy_epub=copy_epub,
            source_name=source_name,
            source_format=source_format,
            conversion_warnings=conversion_warnings,
        )
    except BaseException:
        if created_dir:
            shutil.rmtree(book_dir, ignore_errors=True)
        raise


def _extract_open_into(
    epub: Epub,
    epub_path: Path,
    *,
    book_dir: Path,
    title: str,
    toc_tree: list[dict],
    force: bool = False,
    copy_epub: bool = True,
    source_name: str | None = None,
    source_format: str = "epub",
    conversion_warnings: list[str] | None = None,
) -> Path:
    xhtml_dir = book_dir / "xhtml"
    shutil.rmtree(xhtml_dir, ignore_errors=True)
    xhtml_dir.mkdir(parents=True)

    spine_blocks: dict[str, list[BlockResult]] = {}
    all_segments: list[dict] = []
    spine_meta: list[dict] = []

    for idx, (item_id, href) in enumerate(zip(epub.spine_ids, epub.spine)):
        raw = epub.read_entry(href)
        tagged_bytes, blocks = segment_xhtml(raw, idx, href)
        out_xhtml = xhtml_dir / href
        out_xhtml.parent.mkdir(parents=True, exist_ok=True)
        out_xhtml.write_bytes(tagged_bytes)
        spine_blocks[href] = blocks
        spine_meta.append({
            "index": idx,
            "id": item_id,
            "href": href,
            "media_type": epub.manifest[item_id]["type"],
        })
        for b in blocks:
            for seg in b.segments:
                all_segments.append({
                    "id": seg.id,
                    "spine_index": seg.spine_index,
                    "spine_href": seg.spine_href,
                    "block_index": seg.block_index,
                    "paragraph_index": seg.paragraph_index,
                    "kind": seg.kind,
                    "text": seg.display_text,
                    "text_sha1": seg.text_sha1,
                })

    identifiers = epub.identifiers()
    isbn = epub.isbn()
    segments_doc = {
        "version": 1,
        "epub_version": epub.version,
        "opf_path": epub.opf_path,
        "title": title,
        "author": epub.dc("creator"),
        "language": epub.dc("language"),
        "isbn": isbn,
        "identifiers": identifiers,
        "spine": spine_meta,
        "segments": all_segments,
    }
    atomic_write_json(book_dir / "segments.json", segments_doc)

    shutil.rmtree(book_dir / "source", ignore_errors=True)
    (book_dir / "source").mkdir(parents=True)

    planned = _plan_chapters(toc_tree, epub.spine, spine_blocks)
    num_width = max(2, len(str(len(planned))))
    used_stems: set[str] = set()
    chapters: list[tuple[str, str]] = []
    for idx_ch, (name, blocks, src_files) in enumerate(planned, 1):
        stem = chapter_slug_stem(idx_ch, name, used_stems, width=num_width, fallback="chapter")
        fname = f"{stem}.md"
        (book_dir / "source" / fname).write_text(
            chapter_markdown(blocks, src_files), encoding="utf-8"
        )
        chapters.append((name, fname))

    script_dir = book_dir / "script"
    if force or not script_dir.exists():
        shutil.rmtree(script_dir, ignore_errors=True)
        shutil.copytree(book_dir / "source", script_dir)

    cover = epub.cover()
    if cover:
        (book_dir / f"cover{cover[1]}").write_bytes(cover[0])

    toml_path = book_dir / "book.toml"
    if force or not toml_path.exists():
        is_pg = epub.is_gutenberg()
        desc = strip_html_text(epub.dc("description"))
        year_int = 0
        # Project Gutenberg sets dc:date to its digitization/release date (e.g. 1998 for Anna Karenina),
        # not the original publication year, so leave year unset unless sourced elsewhere.
        if not is_pg:
            year_raw = (re.match(r"\d{4}", epub.dc("date")) or [""])[0]
            year_int = int(year_raw) if year_raw else 0
            if year_int < 1000:
                year_int = 0
            if not year_int:
                for href in epub.spine:
                    page_text = " ".join(seg.display_text for b in spine_blocks.get(href, []) for seg in b.segments)
                    m = re.search(r"(?:Copyright|©)\D{0,12}((?:19|20)\d{2})", page_text)
                    if m:
                        year_int = int(m.group(1))
                        break
        author_clean = clean_author(epub.dc("creator"), is_gutenberg=is_pg)
        genre_clean = clean_genre(epub.dc("subject"), is_gutenberg=is_pg)
        series_name, series_idx = epub.series()
        write_book_toml(
            toml_path,
            header_comment=f"Generated by `varrovox extract` from {source_name or epub_path.name}. Edit freely.",
            title=title,
            author=author_clean,
            series=series_name,
            series_index=series_idx,
            source_epub=str(epub_path.resolve()) if not copy_epub else None,
            source_format=source_format,
            conversion_warnings=conversion_warnings,
            year=year_int,
            genre=genre_clean,
            language=epub.dc("language") or "en",
            isbn=isbn,
            identifiers=identifiers,
            description=desc,
            cover=f"cover{cover[1]}" if cover else "",
            voice=DEFAULT_VOICE,
            lang=DEFAULT_LANG,
            speed=DEFAULT_SPEED,
            include_pauses=True,
            commented_defaults=True,
            chapters=chapters,
        )
    else:
        # Preserve user-edited metadata if book.toml was pre-created before lazy extraction
        # (e.g. tagging an unextracted external EPUB), while populating missing chapters / source_epub / conversion info.
        try:
            existing_meta = read_book_toml(toml_path)
        except tomllib.TOMLDecodeError:
            existing_meta = {}
        existing_raw = toml_path.read_text(encoding="utf-8").rstrip()
        need_chapters = not existing_meta.get("chapters") and bool(chapters)
        top_updates: list[tuple[str, str]] = []
        if not copy_epub and not existing_meta.get("source_epub"):
            top_updates.append(("source_epub", toml_str(str(epub_path.resolve()))))
        if source_format and source_format != "epub" and not existing_meta.get("source_format"):
            top_updates.append(("source_format", toml_str(sanitize_toml_ctrl(source_format))))
        if conversion_warnings and not existing_meta.get("conversion_warnings"):
            warns_toml = "[" + ", ".join(toml_str(sanitize_toml_ctrl(w)) for w in conversion_warnings) + "]"
            top_updates.append(("conversion_warnings", warns_toml))
        if need_chapters:
            if not existing_meta.get("voice"):
                top_updates.append(("voice", toml_str(DEFAULT_VOICE)))
            if not existing_meta.get("lang"):
                top_updates.append(("lang", toml_str(DEFAULT_LANG)))
            if not existing_meta.get("speed"):
                top_updates.append(("speed", str(DEFAULT_SPEED)))
        if top_updates or need_chapters:
            # Split into top-level preamble and table sections so key upserts never duplicate or enter a table.
            table_match = re.search(r"(?m)^\s*\[", existing_raw)
            preamble = existing_raw[: table_match.start()] if table_match else existing_raw
            rest_tables = existing_raw[table_match.start() :] if table_match else ""
            if need_chapters:
                # Strip bare `chapters = []` line so appending `[[chapters]]` stays valid TOML
                preamble = re.sub(r"(?m)^\s*chapters\s*=\s*\[\s*\]\s*$\n?", "", preamble)
            prepend_lines: list[str] = []
            for k, val_toml in top_updates:
                key_pat = re.compile(rf"(?m)^(\s*){re.escape(k)}\s*=.*$")
                if key_pat.search(preamble):
                    preamble = key_pat.sub(lambda m, r=f"{k} = {val_toml}": f"{m.group(1)}{r}", preamble, count=1)
                else:
                    prepend_lines.append(f"{k} = {val_toml}")
            if prepend_lines:
                preamble = "\n".join(prepend_lines) + ("\n" + preamble if preamble.strip() else "")
            if rest_tables:
                existing_raw = (preamble.rstrip() + "\n\n" + rest_tables.lstrip()).rstrip() if preamble.strip() else rest_tables.rstrip()
            else:
                existing_raw = preamble.rstrip()
            append_lines: list[str] = []
            if need_chapters:
                has_pauses_table = "pauses" in existing_meta or bool(
                    re.search(r"(?m)^\s*\[pauses\]\s*(?:#.*)?$", existing_raw)
                )
                if not has_pauses_table:
                    append_lines.append("")
                    append_lines.extend(format_pauses_toml())
                for name, fname in chapters:
                    append_lines += ["", "[[chapters]]", f"title = {toml_str(name)}", f"file = {toml_str(fname)}"]
            out_toml = existing_raw + ("\n" + "\n".join(append_lines) if append_lines else "") + "\n"
            atomic_write_text(toml_path, out_toml)

    # Atomically publish original.epub last so an interrupted/killed extract never leaves a truncated EPUB.
    orig_dst = book_dir / "original.epub"
    if copy_epub and epub_path.resolve() != orig_dst.resolve():
        fd, tmp_name = tempfile.mkstemp(dir=str(book_dir), prefix=".original.epub.", suffix=".tmp")
        os.close(fd)
        tmp_path = Path(tmp_name)
        try:
            shutil.copy2(epub_path, tmp_path)
            os.replace(tmp_path, orig_dst)
        except BaseException:
            tmp_path.unlink(missing_ok=True)
            raise
    return book_dir
