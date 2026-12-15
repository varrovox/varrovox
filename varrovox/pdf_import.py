"""Layout-aware PDF -> canonical EPUB3 importer for Varrovox narration and reading.

Designed for best-effort extraction of text PDFs (articles, essays, briefs, reports,
and non-fiction books) into clean, TTS-friendly reflowable EPUB3:
  - Strips repeating running headers, footers, page numbers, and transcript margin line numbers
  - Reconstructs reading order on single- and multi-column pages with per-column margin bounds
  - Infers body font size, headings, blockquotes, lists, and separates bottom-of-page footnotes
  - De-hyphenates wrapped line breaks and stitches paragraphs cleanly across page breaks
  - Splits chapters using PDF outlines/bookmarks, major headings, or balanced page chunks
  - Detects password-protected and scanned/image-only PDFs with clear diagnostics/warnings
  - Renders page 1 as a bounded shelf cover thumbnail via pypdfium2
"""
from __future__ import annotations

import html
import io
import logging
import re
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path
from statistics import median

from .convert import (
    ChapterContent,
    ConversionResult,
    ConvertedBook,
    DRMProtectedError,
    _clean_title,
    _clean_xml_text,
    _title_from_filename,
    build_epub3,
)
from .roman import roman_to_int

# Safety cap preventing multi-thousand-page PDFs from wedging the single-threaded worker
MAX_PDF_PAGES = 2000

# Common typographic ligatures that trip up phonemizers / pronunciation scans
_LIGATURES = str.maketrans({
    "\ufb00": "ff",
    "\ufb01": "fi",
    "\ufb02": "fl",
    "\ufb03": "ffi",
    "\ufb04": "ffl",
    "\ufb05": "st",
    "\ufb06": "st",
    "\u00a0": " ",
})

_ARABIC_PAGE_NUM_RE = re.compile(
    r"^\s*(?:[-–—•·|]\s*)?(?:p(?:g|age)?\.?\s*)?\d{1,5}(?:\s*(?:of|/)\s*\d{1,5})?(?:\s*[-–—•·|])?\s*$",
    re.I,
)
_LOWER_ROMAN_PAGE_NUM_RE = re.compile(
    r"^\s*(?:[-–—•·|]\s*)?(?:p(?:g|age)?\.?\s*)?([ivxlc]{1,7})(?:\s*[-–—•·|])?\s*$"
)
_DIGITS_RE = re.compile(r"\d+")
_BOLD_FONT_RE = re.compile(r"(?:bold|black|heavy|demi|semi[-_]?bold|extrabold|medi(?:um)?)", re.I)
_ITALIC_FONT_RE = re.compile(r"(?:italic|oblique|slant)", re.I)
_LIST_ITEM_RE = re.compile(r"^\s*(?:[•▪◦‣–—*-]\s+|\(?[0-9]{1,3}[.)]\s+|\(?[a-zA-Z][.)]\s+)")
_FOOTNOTE_START_RE = re.compile(r"^\s*(?:\d{1,3}|[*†‡§])(?:\s+|\.\s+)\S")
_SECTION_HEADING_RE = re.compile(
    r"^\s*(?:chapter|part|book|section|appendix)\s+(?:\d+|[ivxlcdm]+|[a-z])\b"
    r"|^\s*(?:[IVXLCDM]{1,5}\.\s+[A-Z]|(?:prologue|epilogue|preface|introduction|abstract|summary|background|argument|discussion|conclusion|references|bibliography|table of contents|statement of)\b)",
    re.I,
)
_KEEP_HYPHEN_PREFIXES = frozenset({
    "self", "well", "co", "non", "pre", "post", "re", "ex", "anti", "multi",
    "semi", "sub", "mid", "cross", "half", "all", "vice", "inter", "intra",
    "over", "under", "counter", "pseudo", "quasi", "ultra", "super", "neo",
    "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
})
_TERMINAL_PUNCT = (".", "!", "?", ":", "”", '"', "’", ")", "]", "…")
_TOC_DOT_LEADER_RE = re.compile(r"\.{4,}\s*\d+\s*$")


@dataclass
class _PdfLine:
    page_num: int  # 1-based
    x0: float
    x1: float
    top: float
    bottom: float
    text: str
    font_size: float
    is_bold: bool
    is_italic: bool
    char_count: int


@dataclass
class _PdfPageData:
    page_num: int
    width: float
    height: float
    lines: list[_PdfLine] = field(default_factory=list)
    image_area_ratio: float = 0.0
    raw_word_count: int = 0


@dataclass
class _Block:
    kind: str  # "h1" | "h2" | "p" | "blockquote" | "li" | "footnote"
    text: str
    page_num: int
    is_italic: bool = False


def _is_page_number_line(text: str) -> bool:
    s = text.strip()
    if not s or len(s) > 24:
        return False
    if _ARABIC_PAGE_NUM_RE.match(s):
        return True
    # Only treat strict lowercase canonical Roman numerals (i..c) as front-matter page numbers,
    # avoiding false positives on uppercase "I" or words like "did", "mix", "dim", "mild", "civil".
    m = _LOWER_ROMAN_PAGE_NUM_RE.match(s)
    if m:
        val = roman_to_int(m.group(1).upper())
        return val is not None and 1 <= val <= 100
    return False


def _normalize_line_text(raw: str) -> str:
    s = _clean_xml_text(raw).translate(_LIGATURES)
    s = re.sub(r"[ \t\r\f\v]+", " ", s).strip()
    return s


def _margin_signature(text: str) -> str:
    s = _DIGITS_RE.sub("#", text.strip().lower())
    return re.sub(r"\s+", " ", s).strip()


def _decode_pdf_meta_val(val) -> str:
    if val is None:
        return ""
    if isinstance(val, bytes):
        if val.startswith((b"\xfe\xff", b"\xff\xfe")):
            try:
                return val.decode("utf-16").strip()
            except Exception:
                pass
        for enc in ("utf-8", "cp1252", "latin-1"):
            try:
                return val.decode(enc).strip()
            except Exception:
                continue
        return val.decode("utf-8", errors="replace").strip()
    return str(val).strip()


def _render_pdf_cover(src_path: Path, max_width: int = 600, max_height: int = 1200) -> tuple[bytes, str] | None:
    """Render page 1 of a PDF as a bounded JPEG cover thumbnail via pypdfium2 + Pillow."""
    try:
        import pypdfium2 as pdfium
        from PIL import Image

        pdf = pdfium.PdfDocument(str(src_path))
        page = None
        bitmap = None
        try:
            if len(pdf) == 0:
                return None
            page = pdf[0]
            pw, ph = page.get_size()
            if pw <= 0 or ph <= 0:
                return None
            # Bound BOTH width and height so extreme MediaBox aspect ratios cannot OOM the worker
            scale = min(2.0, max_width / float(pw), max_height / float(ph))
            if scale <= 0:
                return None
            bitmap = page.render(scale=scale)
            img = bitmap.to_pil()
            if img.mode != "RGB":
                img = img.convert("RGB")
            if img.width > max_width or img.height > max_height:
                img.thumbnail((max_width, max_height), Image.Resampling.LANCZOS)
            buf = io.BytesIO()
            img.save(buf, format="JPEG", quality=84, optimize=True)
            return buf.getvalue(), "image/jpeg"
        finally:
            if bitmap is not None:
                try:
                    bitmap.close()
                except Exception:
                    pass
            if page is not None:
                try:
                    page.close()
                except Exception:
                    pass
            pdf.close()
    except Exception:
        return None


def _extract_metadata_and_outlines(src_path: Path) -> tuple[dict, list[tuple[int, str, int]], int]:
    """Read PDF info metadata, page count, and top-level outlines -> [(level, title, page_num_1based)]."""
    from pdfminer.pdfdocument import PDFDocument, PDFEncryptionError, PDFNoOutlines, PDFPasswordIncorrect
    from pdfminer.pdfpage import PDFPage
    from pdfminer.pdfparser import PDFParser
    from pdfminer.pdftypes import PDFObjRef, resolve1
    from pdfminer.psparser import PSLiteral

    logging.getLogger("pdfminer").setLevel(logging.ERROR)
    meta = {"title": "", "author": "", "description": "", "year": 0}
    outlines: list[tuple[int, str, int]] = []

    with src_path.open("rb") as f:
        parser = PDFParser(f)
        try:
            doc = PDFDocument(parser)
        except (PDFPasswordIncorrect, PDFEncryptionError) as ex:
            raise DRMProtectedError(
                f"{src_path.name} is password-protected or encrypted. Varrovox only supports DRM-free files."
            ) from ex

        if not getattr(doc, "is_extractable", True):
            raise DRMProtectedError(
                f"{src_path.name} disallows text extraction (PDF DRM/permissions). Varrovox only supports DRM-free files."
            )

        if doc.info:
            info = doc.info[0] if isinstance(doc.info, list) else doc.info
            if isinstance(info, dict):
                meta["title"] = _decode_pdf_meta_val(info.get("Title"))
                meta["author"] = _decode_pdf_meta_val(info.get("Author"))
                meta["description"] = _decode_pdf_meta_val(info.get("Subject"))
                cdate = _decode_pdf_meta_val(info.get("CreationDate"))
                m_yr = re.search(r"(?:D:)?((?:19|20)\d{2})", cdate)
                if m_yr:
                    meta["year"] = int(m_yr.group(1))

        page_id_to_num: dict[int, int] = {}
        page_count = 0
        for idx, page in enumerate(PDFPage.create_pages(doc), 1):
            page_count = idx
            if page_count > MAX_PDF_PAGES:
                raise ValueError(
                    f"{src_path.name} exceeds the {MAX_PDF_PAGES}-page PDF import limit."
                )
            if hasattr(page, "pageid") and page.pageid is not None:
                page_id_to_num[page.pageid] = idx

        try:
            for level, title, dest, action, _se in doc.get_outlines():
                clean_t = _clean_title(_decode_pdf_meta_val(title), fallback="")
                if not clean_t:
                    continue
                page_num = _resolve_outline_page(doc, dest, action, page_id_to_num, resolve1, PDFObjRef, PSLiteral)
                if page_num > 0:
                    outlines.append((int(level), clean_t, page_num))
        except PDFNoOutlines:
            pass
        except Exception:
            pass

    return meta, outlines, page_count


def _resolve_outline_page(doc, dest, action, page_id_to_num: dict[int, int], resolve1, PDFObjRef, PSLiteral) -> int:
    try:
        target = dest
        if target is None and action is not None:
            act = resolve1(action)
            if isinstance(act, dict):
                target = act.get("D")
        target = resolve1(target)
        if isinstance(target, PSLiteral):
            target = resolve1(doc.get_dest(target.name))
        elif isinstance(target, (bytes, str)):
            target = resolve1(doc.get_dest(target))
        if isinstance(target, dict) and "D" in target:
            target = resolve1(target["D"])
        if isinstance(target, list) and target:
            first = target[0]
            if isinstance(first, PDFObjRef):
                if first.objid in page_id_to_num:
                    return page_id_to_num[first.objid]
            elif isinstance(first, int) and first >= 0:
                return first + 1
    except Exception:
        pass
    return 0


def _collect_page_items(container, page_num: int, page_h: float, lines_out: list[_PdfLine], img_areas: list[float]) -> None:
    from pdfminer.layout import LTChar, LTContainer, LTFigure, LTImage, LTTextLine

    for elem in container:
        if isinstance(elem, LTTextLine):
            raw_text = elem.get_text()
            text = _normalize_line_text(raw_text)
            if not text:
                continue
            sizes: list[float] = []
            bold_chars = 0
            italic_chars = 0
            total_chars = 0
            for ch in elem:
                if isinstance(ch, LTChar):
                    t = ch.get_text()
                    if t.strip():
                        total_chars += 1
                        if ch.size > 0:
                            sizes.append(float(ch.size))
                        fname = getattr(ch, "fontname", "") or ""
                        if _BOLD_FONT_RE.search(fname):
                            bold_chars += 1
                        if _ITALIC_FONT_RE.search(fname):
                            italic_chars += 1
            fsize = median(sizes) if sizes else max(6.0, float(elem.y1 - elem.y0))
            is_bold = total_chars > 0 and (bold_chars / total_chars) >= 0.6
            is_italic = total_chars > 0 and (italic_chars / total_chars) >= 0.6
            lines_out.append(
                _PdfLine(
                    page_num=page_num,
                    x0=float(elem.x0),
                    x1=float(elem.x1),
                    top=float(page_h - elem.y1),
                    bottom=float(page_h - elem.y0),
                    text=text,
                    font_size=fsize,
                    is_bold=is_bold,
                    is_italic=is_italic,
                    char_count=max(total_chars, len(text)),
                )
            )
        elif isinstance(elem, LTImage):
            img_areas.append(max(0.0, float((elem.x1 - elem.x0) * (elem.y1 - elem.y0))))
        elif isinstance(elem, LTFigure):
            sub_lines: list[_PdfLine] = []
            sub_imgs: list[float] = []
            _collect_page_items(elem, page_num, page_h, sub_lines, sub_imgs)
            if sub_lines:
                lines_out.extend(sub_lines)
            if sub_imgs:
                img_areas.extend(sub_imgs)
            elif not sub_lines:
                img_areas.append(max(0.0, float((elem.x1 - elem.x0) * (elem.y1 - elem.y0))))
        elif isinstance(elem, LTContainer):
            _collect_page_items(elem, page_num, page_h, lines_out, img_areas)


def _extract_pages_layout(src_path: Path) -> list[_PdfPageData]:
    from pdfminer.high_level import extract_pages
    from pdfminer.layout import LAParams

    logging.getLogger("pdfminer").setLevel(logging.ERROR)
    laparams = LAParams(line_margin=0.4, char_margin=2.0, word_margin=0.1, boxes_flow=0.5)
    pages: list[_PdfPageData] = []
    for idx, lt_page in enumerate(extract_pages(str(src_path), laparams=laparams, maxpages=MAX_PDF_PAGES), 1):
        w = float(lt_page.width) or 612.0
        h = float(lt_page.height) or 792.0
        lines: list[_PdfLine] = []
        img_areas: list[float] = []
        _collect_page_items(lt_page, idx, h, lines, img_areas)
        page_area = max(1.0, w * h)
        img_ratio = min(1.0, sum(img_areas) / page_area)
        words = sum(len(ln.text.split()) for ln in lines)
        pages.append(_PdfPageData(page_num=idx, width=w, height=h, lines=lines, image_area_ratio=img_ratio, raw_word_count=words))
    return pages


def _strip_running_headers_footers_and_margin_nums(pages: list[_PdfPageData]) -> None:
    """Remove repeating top/bottom running headers, footers, page numbers, and margin line numbers."""
    n_pages = len(pages)
    top_sig_pages: dict[str, set[int]] = {}
    bot_sig_pages: dict[str, set[int]] = {}

    for pg in pages:
        top_cut = pg.height * 0.12
        bot_cut = pg.height * 0.88
        for ln in pg.lines:
            sig = _margin_signature(ln.text)
            if not sig or len(sig) > 120:
                continue
            if ln.top < top_cut:
                top_sig_pages.setdefault(sig, set()).add(pg.page_num)
            elif ln.bottom > bot_cut:
                bot_sig_pages.setdefault(sig, set()).add(pg.page_num)

    min_repeat = 3 if n_pages >= 7 else (2 if n_pages >= 3 else n_pages + 1)
    repeated_top = {s for s, ps in top_sig_pages.items() if len(ps) >= min_repeat and (len(ps) / max(n_pages, 1)) >= 0.22}
    repeated_bot = {s for s, ps in bot_sig_pages.items() if len(ps) >= min_repeat and (len(ps) / max(n_pages, 1)) >= 0.22}

    for pg in pages:
        top_band = pg.height * 0.13
        bot_band = pg.height * 0.87

        margin_num_ids: set[int] = set()
        left_ints = [
            (i, ln) for i, ln in enumerate(pg.lines)
            if ln.x1 < pg.width * 0.14 and re.fullmatch(r"\d{1,2}", ln.text) and 1 <= int(ln.text) <= 40
        ]
        if len(left_ints) >= 8:
            left_ints.sort(key=lambda pair: pair[1].top)
            vals = [int(ln.text) for _, ln in left_ints]
            ascending = sum(1 for a, b in zip(vals, vals[1:]) if b == a + 1 or (b > a and b - a <= 3))
            if ascending >= len(vals) * 0.65:
                margin_num_ids = {i for i, _ in left_ints}

        kept: list[_PdfLine] = []
        for idx, ln in enumerate(pg.lines):
            if idx in margin_num_ids:
                continue
            sig = _margin_signature(ln.text)
            if ln.top < top_band:
                if _is_page_number_line(ln.text) or sig in repeated_top:
                    continue
            if ln.bottom > bot_band:
                if _is_page_number_line(ln.text) or sig in repeated_bot:
                    continue
            kept.append(ln)
        pg.lines = kept


def _merge_same_baseline_fragments(lines: list[_PdfLine], body_size: float) -> list[_PdfLine]:
    """Merge short fragments that pdfminer split horizontally on the same visual line."""
    if len(lines) <= 1:
        return list(lines)
    ordered = sorted(lines, key=lambda l: (round(l.top, 1), l.x0))
    merged: list[_PdfLine] = [ordered[0]]
    for ln in ordered[1:]:
        prev = merged[-1]
        y_tol = max(2.5, min(prev.font_size, ln.font_size) * 0.45)
        x_gap = ln.x0 - prev.x1
        if abs(ln.top - prev.top) <= y_tol and -2.0 <= x_gap <= max(body_size * 2.2, 24.0):
            no_space = (
                prev.text.endswith(("-", "(", "[", "“", "‘", "/"))
                or ln.text.startswith((")", "]", ",", ".", ";", ":", "!", "?", "”", "’"))
            )
            sep = "" if (x_gap < 2.5 and no_space) else " "
            merged[-1] = _PdfLine(
                page_num=prev.page_num,
                x0=min(prev.x0, ln.x0),
                x1=max(prev.x1, ln.x1),
                top=min(prev.top, ln.top),
                bottom=max(prev.bottom, ln.bottom),
                text=(prev.text + sep + ln.text).strip(),
                font_size=(prev.font_size * prev.char_count + ln.font_size * ln.char_count) / max(prev.char_count + ln.char_count, 1),
                is_bold=prev.is_bold and ln.is_bold,
                is_italic=prev.is_italic and ln.is_italic,
                char_count=prev.char_count + ln.char_count,
            )
        else:
            merged.append(ln)
    return merged


def _column_bounds(lines: list[_PdfLine], body_size: float) -> tuple[float, float]:
    """Return (col_left, col_right) for a homogeneous column of lines."""
    if not lines:
        return 0.0, 612.0
    body_cands = [ln for ln in lines if abs(ln.font_size - body_size) <= max(1.5, body_size * 0.15) and ln.char_count >= 20]
    src = body_cands or lines
    return min(ln.x0 for ln in src), max(ln.x1 for ln in src)


def _order_page_lines_with_columns(pg: _PdfPageData, body_size: float) -> list[tuple[_PdfLine, float, float]]:
    """Detect two-column pages and return [(line, col_left, col_right)] in true reading order.
    Guarantees every input line is placed in exactly one partition (zero duplicates, zero drops)
    and carries its actual column bounds so left/right column margins stay accurate."""
    if len(pg.lines) < 6:
        merged = _merge_same_baseline_fragments(pg.lines, body_size)
        cl, cr = _column_bounds(merged, body_size)
        return [(ln, cl, cr) for ln in merged]

    best_gutter = 0.0
    best_score = 0
    for frac in (0.44, 0.46, 0.48, 0.50, 0.52, 0.54, 0.56):
        gx = pg.width * frac
        tol = pg.width * 0.015
        # Strictly partition each line into left, right, or spanning (no overlap!)
        left: list[_PdfLine] = []
        right: list[_PdfLine] = []
        span: list[_PdfLine] = []
        for ln in pg.lines:
            crosses_gutter = ln.x0 < gx - tol and ln.x1 > gx + tol
            if crosses_gutter:
                span.append(ln)
            elif (ln.x0 + ln.x1) * 0.5 <= gx:
                left.append(ln)
            else:
                right.append(ln)
        if len(left) >= 4 and len(right) >= 4 and (len(left) + len(right)) >= len(pg.lines) * 0.65:
            l_top, l_bot = min(l.top for l in left), max(l.bottom for l in left)
            r_top, r_bot = min(r.top for r in right), max(r.bottom for r in right)
            overlap = min(l_bot, r_bot) - max(l_top, r_top)
            if overlap > max(body_size * 3.0, pg.height * 0.06):
                score = min(len(left), len(right)) * 2 - len(span)
                if score > best_score:
                    best_score = score
                    best_gutter = gx

    if best_gutter <= 0:
        merged = _merge_same_baseline_fragments(pg.lines, body_size)
        cl, cr = _column_bounds(merged, body_size)
        return [(ln, cl, cr) for ln in merged]

    tol = pg.width * 0.015
    span_lines: list[_PdfLine] = []
    left_lines: list[_PdfLine] = []
    right_lines: list[_PdfLine] = []
    for ln in pg.lines:
        if ln.x0 < best_gutter - tol and ln.x1 > best_gutter + tol:
            span_lines.append(ln)
        elif (ln.x0 + ln.x1) * 0.5 <= best_gutter:
            left_lines.append(ln)
        else:
            right_lines.append(ln)

    span_lines = _merge_same_baseline_fragments(span_lines, body_size)
    left_bounds = _column_bounds(left_lines, body_size)
    right_bounds = _column_bounds(right_lines, body_size)
    page_bounds = (min(left_bounds[0], right_bounds[0]), max(left_bounds[1], right_bounds[1]))

    # Partition vertically using monotonic cut points at each span line's `top` so NO line is ever dropped
    ordered: list[tuple[_PdfLine, float, float]] = []
    prev_cut = -1e9
    for sp in span_lines:
        cut = max(prev_cut, sp.top)
        band_left = _merge_same_baseline_fragments([ln for ln in left_lines if prev_cut <= ln.top < cut], body_size)
        band_right = _merge_same_baseline_fragments([ln for ln in right_lines if prev_cut <= ln.top < cut], body_size)
        for ln in band_left:
            ordered.append((ln, left_bounds[0], left_bounds[1]))
        for ln in band_right:
            ordered.append((ln, right_bounds[0], right_bounds[1]))
        ordered.append((sp, page_bounds[0], page_bounds[1]))
        prev_cut = cut

    tail_left = _merge_same_baseline_fragments([ln for ln in left_lines if ln.top >= prev_cut], body_size)
    tail_right = _merge_same_baseline_fragments([ln for ln in right_lines if ln.top >= prev_cut], body_size)
    for ln in tail_left:
        ordered.append((ln, left_bounds[0], left_bounds[1]))
    for ln in tail_right:
        ordered.append((ln, right_bounds[0], right_bounds[1]))
    return ordered


def _dehyphenate_join(prev_text: str, next_text: str) -> str:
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
        if m and m.group(1).lower() not in _KEEP_HYPHEN_PREFIXES:
            return prev_text[:-1] + next_text
    return prev_text + " " + next_text


def _estimate_body_font_size(pages: list[_PdfPageData]) -> float:
    weights: Counter[float] = Counter()
    for pg in pages:
        for ln in pg.lines:
            if ln.char_count >= 12:
                bucket = round(ln.font_size * 2.0) / 2.0
                weights[bucket] += ln.char_count
    if not weights:
        all_sizes = [ln.font_size for pg in pages for ln in pg.lines if ln.font_size > 0]
        return median(all_sizes) if all_sizes else 11.0
    return weights.most_common(1)[0][0]


def _reconstruct_blocks(pages: list[_PdfPageData], body_size: float) -> tuple[list[_Block], list[_Block]]:
    """Rebuild semantic blocks (headings, paragraphs, blockquotes, lists) and separate footnotes."""
    blocks: list[_Block] = []
    footnotes: list[_Block] = []

    for pg in pages:
        ordered_entries = _order_page_lines_with_columns(pg, body_size)
        if not ordered_entries:
            continue

        spacings = [
            ordered_entries[i][0].top - ordered_entries[i - 1][0].bottom
            for i in range(1, len(ordered_entries))
            if 0.0 <= (ordered_entries[i][0].top - ordered_entries[i - 1][0].bottom) <= body_size * 2.5
            and abs(ordered_entries[i][1] - ordered_entries[i - 1][1]) < 10.0
        ]
        typical_gap = median(spacings) if spacings else body_size * 0.35
        para_gap_thresh = max(typical_gap * 1.45, body_size * 0.65)

        body_entries: list[tuple[_PdfLine, float, float]] = []
        fn_lines: list[_PdfLine] = []
        in_footnotes = False
        for ln, cl, cr in ordered_entries:
            is_small = ln.font_size <= body_size * 0.86 and (body_size - ln.font_size) >= 1.0
            if is_small and ln.top > pg.height * 0.62 and (in_footnotes or _FOOTNOTE_START_RE.match(ln.text)):
                in_footnotes = True
                fn_lines.append(ln)
            else:
                if in_footnotes and ln.top > pg.height * 0.70 and is_small:
                    fn_lines.append(ln)
                else:
                    in_footnotes = False
                    body_entries.append((ln, cl, cr))

        if fn_lines:
            cur_fn = ""
            for fl in fn_lines:
                if _FOOTNOTE_START_RE.match(fl.text) and cur_fn:
                    footnotes.append(_Block(kind="footnote", text=cur_fn.strip(), page_num=pg.page_num))
                    cur_fn = fl.text
                else:
                    cur_fn = _dehyphenate_join(cur_fn, fl.text)
            if cur_fn.strip():
                footnotes.append(_Block(kind="footnote", text=cur_fn.strip(), page_num=pg.page_num))

        prev_entry: tuple[_PdfLine, float, float] | None = None
        for ln, col_left, col_right in body_entries:
            txt = ln.text.strip()
            if not txt:
                continue
            if _TOC_DOT_LEADER_RE.search(txt):
                prev_entry = (ln, col_left, col_right)
                continue

            col_width = max(80.0, col_right - col_left)
            prev_line = prev_entry[0] if prev_entry is not None else None
            prev_col_left = prev_entry[1] if prev_entry is not None else col_left
            prev_col_right = prev_entry[2] if prev_entry is not None else col_right
            prev_col_width = max(80.0, prev_col_right - prev_col_left)
            same_col = prev_entry is not None and abs(col_left - prev_col_left) < 12.0

            vgap = (ln.top - prev_line.bottom) if (prev_line is not None and same_col and ln.top >= prev_line.top) else para_gap_thresh + 1.0
            is_large = ln.font_size >= body_size * 1.18 and len(txt) <= 180
            is_bold_head = (
                ln.is_bold
                and ln.font_size >= body_size * 0.97
                and len(txt) <= 120
                and not txt.endswith((",", ";"))
                and (not txt.endswith(".") or bool(_SECTION_HEADING_RE.match(txt)))
                and (prev_line is None or vgap >= para_gap_thresh * 0.85 or (blocks and blocks[-1].kind in ("h1", "h2")))
            )
            is_caps_head = (
                len(txt) <= 85
                and txt.isupper()
                and sum(c.isalpha() for c in txt) >= 4
                and not txt.endswith((".", ",", ";"))
                and (prev_line is None or vgap >= para_gap_thresh * 0.85)
            )
            is_heading = is_large or is_bold_head or is_caps_head

            if is_heading:
                h_kind = "h1" if (ln.font_size >= body_size * 1.30 or bool(_SECTION_HEADING_RE.match(txt))) else "h2"
                if (
                    blocks
                    and blocks[-1].page_num == pg.page_num
                    and blocks[-1].kind in ("h1", "h2")
                    and prev_line is not None
                    and same_col
                    and abs(ln.font_size - prev_line.font_size) <= 1.2
                    and 0.0 <= vgap <= max(ln.font_size * 0.9, para_gap_thresh)
                    and len(blocks[-1].text) + len(txt) <= 180
                ):
                    blocks[-1].text = _dehyphenate_join(blocks[-1].text, txt)
                    if h_kind == "h1":
                        blocks[-1].kind = "h1"
                else:
                    blocks.append(_Block(kind=h_kind, text=txt, page_num=pg.page_num))
                prev_entry = (ln, col_left, col_right)
                continue

            if _LIST_ITEM_RE.match(txt):
                blocks.append(_Block(kind="li", text=txt, page_num=pg.page_num, is_italic=ln.is_italic))
                prev_entry = (ln, col_left, col_right)
                continue

            is_blockquote = (
                (ln.x0 - col_left) >= max(body_size * 2.2, 24.0)
                and (col_right - ln.x1) >= max(body_size * 1.2, 12.0)
                and not (
                    blocks
                    and blocks[-1].page_num == pg.page_num
                    and blocks[-1].kind == "li"
                    and same_col
                    and vgap <= para_gap_thresh
                )
            )
            kind = "blockquote" if is_blockquote else "p"

            can_merge = False
            if blocks and blocks[-1].kind in ("p", "blockquote", "li"):
                prev_blk = blocks[-1]
                same_page = prev_blk.page_num == pg.page_num
                if same_page and prev_line is not None:
                    indented_start = (ln.x0 - col_left) >= max(body_size * 0.85, 8.0) and (
                        (prev_line.x0 - prev_col_left) < max(body_size * 0.6, 6.0) if same_col else True
                    )
                    prev_trimmed = prev_line.text.rstrip()
                    prev_ended = prev_trimmed.endswith(_TERMINAL_PUNCT)
                    prev_short_ended = prev_line.x1 < prev_col_right - prev_col_width * 0.16 and prev_ended
                    column_jump = (not same_col) or (ln.top < prev_line.top - body_size * 2.0)
                    lowercase_cont = bool(txt) and txt[0].islower() and not prev_ended and (column_jump or vgap <= para_gap_thresh * 2.0)
                    same_kind = prev_blk.kind == kind or (prev_blk.kind == "li" and kind == "p" and same_col and (ln.x0 - col_left) >= 4.0)
                    if same_kind and (lowercase_cont or (not indented_start and not prev_short_ended and (column_jump or vgap <= para_gap_thresh))):
                        can_merge = True
                elif not same_page and prev_blk.kind == kind == "p":
                    prev_trimmed = prev_blk.text.rstrip()
                    indented_start = (ln.x0 - col_left) >= max(body_size * 0.9, 9.0)
                    if prev_trimmed and not prev_trimmed.endswith(_TERMINAL_PUNCT) and not indented_start:
                        can_merge = True

            if can_merge:
                blocks[-1].text = _dehyphenate_join(blocks[-1].text, txt)
            else:
                blocks.append(_Block(kind=kind, text=txt, page_num=pg.page_num, is_italic=ln.is_italic))
            prev_entry = (ln, col_left, col_right)

    return blocks, footnotes


def _blocks_to_html(blocks: list[_Block], page_footnotes: list[_Block] | None = None) -> str:
    out: list[str] = []
    in_ul = False

    def close_ul():
        nonlocal in_ul
        if in_ul:
            out.append("</ul>")
            in_ul = False

    for blk in blocks:
        esc = html.escape(_clean_xml_text(blk.text), quote=False)
        if blk.kind == "h1":
            close_ul()
            out.append(f"<h1>{esc}</h1>")
        elif blk.kind == "h2":
            close_ul()
            out.append(f"<h2>{esc}</h2>")
        elif blk.kind == "li":
            if not in_ul:
                out.append("<ul>")
                in_ul = True
            cleaned_li = re.sub(r"^[•▪◦‣–—*-]\s+", "", blk.text)
            out.append(f"<li>{html.escape(_clean_xml_text(cleaned_li), quote=False)}</li>")
        elif blk.kind == "blockquote":
            close_ul()
            out.append(f"<blockquote><p>{esc}</p></blockquote>")
        else:
            close_ul()
            if blk.is_italic:
                out.append(f"<p><em>{esc}</em></p>")
            else:
                out.append(f"<p>{esc}</p>")
    close_ul()

    if page_footnotes:
        fn_items = "\n".join(f"  <p>{html.escape(_clean_xml_text(f.text), quote=False)}</p>" for f in page_footnotes)
        out.append(f'<aside class="footnote">\n{fn_items}\n</aside>')
    return "\n".join(out)


def _split_pdf_into_chapters(
    blocks: list[_Block],
    footnotes: list[_Block],
    outlines: list[tuple[int, str, int]],
    total_pages: int,
    fallback_title: str,
) -> list[ChapterContent]:
    """Split reconstructed PDF blocks into chapters via outlines, headings, or balanced chunks,
    guaranteeing each footnote is emitted at most once (never duplicated on shared chapter pages)."""
    if not blocks:
        return []

    emitted_fn: set[int] = set()

    def take_footnotes_up_to(p_end: int, include_all_remaining: bool = False) -> list[_Block]:
        picked: list[_Block] = []
        for idx, fn in enumerate(footnotes):
            if idx in emitted_fn:
                continue
            if include_all_remaining or fn.page_num <= p_end:
                emitted_fn.add(idx)
                picked.append(fn)
        return picked

    # 1. Prefer top-level PDF outlines/bookmarks when >= 2 distinct start pages exist
    top_level = min((lvl for lvl, _, _ in outlines), default=1)
    top_outlines = [(t, p) for lvl, t, p in outlines if lvl == top_level and 1 <= p <= total_pages]
    dedup_outlines: list[tuple[str, int]] = []
    seen_p: set[int] = set()
    for t, p in sorted(top_outlines, key=lambda x: x[1]):
        if p not in seen_p:
            seen_p.add(p)
            dedup_outlines.append((t, p))

    if len(dedup_outlines) >= 2:
        raw_groups: list[tuple[str, list[_Block], int]] = []
        first_p = dedup_outlines[0][1]
        if first_p > 1:
            pre = [b for b in blocks if b.page_num < first_p]
            if pre:
                raw_groups.append((fallback_title, pre, first_p - 1))
        for idx, (ch_title, p_start) in enumerate(dedup_outlines):
            p_end = (dedup_outlines[idx + 1][1] - 1) if (idx + 1 < len(dedup_outlines)) else total_pages
            ch_blocks = [b for b in blocks if p_start <= b.page_num <= p_end]
            if ch_blocks:
                raw_groups.append((ch_title, ch_blocks, p_end))
        if raw_groups:
            return [
                ChapterContent(
                    title=t,
                    body_html=_blocks_to_html(blks, take_footnotes_up_to(p_hi, include_all_remaining=(i == len(raw_groups) - 1))),
                )
                for i, (t, blks, p_hi) in enumerate(raw_groups)
            ]

    # 2. Split on detected h1 headings (or h2 if >= 2 and no h1s)
    h1_indices = [i for i, b in enumerate(blocks) if b.kind == "h1"]
    split_indices = h1_indices if len(h1_indices) >= 2 else [i for i, b in enumerate(blocks) if b.kind in ("h1", "h2")]
    if len(split_indices) >= 2:
        raw_groups = []
        cur_title = fallback_title
        cur_blocks: list[_Block] = []
        cur_words = 0
        split_set = set(split_indices)
        for idx, blk in enumerate(blocks):
            has_prose = any(b.kind in ("p", "blockquote", "li") for b in cur_blocks)
            if idx in split_set and cur_blocks and (cur_words >= 40 or (blk.kind == "h1" and has_prose and cur_words >= 8)):
                raw_groups.append((cur_title, cur_blocks, cur_blocks[-1].page_num))
                cur_blocks = []
                cur_words = 0
                cur_title = _clean_title(blk.text, fallback=f"Section {len(raw_groups) + 1}")
            elif idx in split_set and not cur_blocks:
                cur_title = _clean_title(blk.text, fallback=cur_title)
            cur_blocks.append(blk)
            cur_words += len(blk.text.split())
        if cur_blocks:
            raw_groups.append((cur_title, cur_blocks, cur_blocks[-1].page_num))
        if len(raw_groups) >= 2:
            return [
                ChapterContent(
                    title=t,
                    body_html=_blocks_to_html(blks, take_footnotes_up_to(p_hi, include_all_remaining=(i == len(raw_groups) - 1))),
                )
                for i, (t, blks, p_hi) in enumerate(raw_groups)
            ]

    # 3. Balanced chunking for long unheaded PDFs so rendering/playback stay snappy
    total_words = sum(len(b.text.split()) for b in blocks)
    if total_words <= 3500:
        return [ChapterContent(title=fallback_title, body_html=_blocks_to_html(blocks, take_footnotes_up_to(total_pages, True)))]

    target_words = 2500
    raw_groups = []
    cur_blocks = []
    cur_words = 0
    for blk in blocks:
        cur_blocks.append(blk)
        cur_words += len(blk.text.split())
        if cur_words >= target_words and blk.kind == "p":
            p_lo, p_hi = cur_blocks[0].page_num, cur_blocks[-1].page_num
            label = f"Part {len(raw_groups) + 1} (Pages {p_lo}–{p_hi})" if p_hi > p_lo else f"Part {len(raw_groups) + 1} (Page {p_lo})"
            raw_groups.append((label, cur_blocks, p_hi))
            cur_blocks = []
            cur_words = 0
    if cur_blocks:
        p_lo, p_hi = cur_blocks[0].page_num, cur_blocks[-1].page_num
        label = f"Part {len(raw_groups) + 1} (Pages {p_lo}–{p_hi})" if p_hi > p_lo else f"Part {len(raw_groups) + 1} (Page {p_lo})"
        raw_groups.append((label, cur_blocks, p_hi))
    return [
        ChapterContent(
            title=t,
            body_html=_blocks_to_html(blks, take_footnotes_up_to(p_hi, include_all_remaining=(i == len(raw_groups) - 1))),
        )
        for i, (t, blks, p_hi) in enumerate(raw_groups)
    ]


def convert_pdf_to_epub(src_path: Path, out_epub: Path, source_format: str = "pdf") -> ConversionResult:
    """Convert a text PDF into a clean reflowable EPUB3 using layout-aware extraction."""
    src_path = Path(src_path)
    out_epub = Path(out_epub)

    meta, outlines, _page_count = _extract_metadata_and_outlines(src_path)
    pages = _extract_pages_layout(src_path)
    total_pages = len(pages)
    if total_pages == 0:
        raise ValueError(f"{src_path.name} has no pages.")

    total_raw_words = sum(p.raw_word_count for p in pages)
    scanned_pages = sum(1 for p in pages if p.raw_word_count < 15 and p.image_area_ratio >= 0.35)
    low_text_pages = sum(1 for p in pages if p.raw_word_count < 15)

    if total_raw_words < 20:
        raise ValueError(
            f"{src_path.name} appears to be a scanned or image-only PDF without selectable text. "
            "Run OCR on it first (for example with ocrmypdf) before importing into Varrovox."
        )

    _strip_running_headers_footers_and_margin_nums(pages)
    body_size = _estimate_body_font_size(pages)
    blocks, footnotes = _reconstruct_blocks(pages, body_size)

    if not blocks:
        raise ValueError(
            f"Could not extract body text from {src_path.name}. "
            "It may be scanned or contain only headers/images."
        )

    fallback_title = _title_from_filename(src_path)
    title = _clean_title(meta.get("title") or "", fallback="")
    looks_like_filename = bool(title) and title.lower() in {src_path.stem.lower(), src_path.name.lower(), fallback_title.lower()}
    if not title or looks_like_filename or re.match(r"^(?:microsoft word|untitled|document\d*|slide\s*\d+|.*\.docx?)$", title, re.I):
        first_h = next((b.text for b in blocks[:5] if b.kind == "h1" and 4 <= len(b.text) <= 140), "")
        title = _clean_title(first_h, fallback=title or fallback_title)

    chapters = _split_pdf_into_chapters(blocks, footnotes, outlines, total_pages, title)
    cover = _render_pdf_cover(src_path)

    warnings: list[str] = [
        f"Best-effort PDF text extraction ({total_pages} page{'s' if total_pages != 1 else ''}). "
        "Review chapter scripts in the Studio before generating audio."
    ]
    if scanned_pages > 0:
        warnings.append(
            f"{scanned_pages} of {total_pages} pages appeared to be scanned images with little or no selectable text."
        )
    elif total_pages >= 5 and low_text_pages > total_pages * 0.5:
        warnings.append(
            f"{low_text_pages} of {total_pages} pages had very little selectable text; figures or scanned pages may have been skipped."
        )

    book = ConvertedBook(
        title=title,
        author=meta.get("author") or "",
        description=meta.get("description") or "",
        year=int(meta.get("year") or 0),
        cover=cover,
        chapters=chapters,
        warnings=warnings,
    )
    build_epub3(book, out_epub)
    return ConversionResult(epub_path=out_epub, source_format=source_format, warnings=warnings)
