"""Local non-LLM Auto-Prep engine for Kokoro TTS (runs on Intel Arc XPU / MPS / CUDA / CPU).

Generates the exact same reviewable proposal schema as the cloud LLM prep service
(`lexicon`, `sentence_edits`, `sentence_skips`) using four lightweight, purpose-built stages:

1. Cached Curated IPA Lookup (`prep_lexicon.py`):
   - Offline SQLite dictionary (WikiPron + open-dict-data/ipa-dict), with cross-dialect
     outlier rejection so single-dialect homographs don't override valid pronunciations.
   - Optional exact-headword Wikipedia + Wiktionary proper-noun IPA lookup cached
     permanently in SQLite (off by default so book proper nouns are never sent to external
     APIs unless opted in via `VARROVOX_LOCAL_PREP_WIKI_LOOKUP=1`; local cache still used).
2. Optional Neural G2P Fallback (`prep_models.py`, ByT5-tiny ~83 MB)
   — off by default so "Accept all" only applies curated dictionary/Wiki pronunciations;
   opt in via `VARROVOX_LOCAL_PREP_G2P_MODEL=on` (or an explicit model ID).
3. Deterministic Spoken-Flow Cleanup
   — catches standalone URL/figure/page skips, tilde approximations (`~4%` -> `roughly 4%`),
   glued trailing footnote digits (`out.”1` -> `out.”`), inline bare URLs, parenthetical
   figure refs (`(Fig. 3)`), and retirement plan codes (`401(k)` -> `"four oh one K"`).
4. Contextual Heteronym & Visual-Ref Disambiguation (`prep_models.py`, ModernBERT-base-zeroshot-v2.0 ~149M)
   — semantic NLI scoring over full chapter sentences to catch Misaki/spaCy heteronym errors
   plus visual-only caption/credit skip classification on `scan.json` refs.
"""
from __future__ import annotations

import json
import re
import sys
from pathlib import Path
from typing import Callable

from .book import CACHE, Book, env_get
from .device import detect_device
from .heteronyms import HETERONYM_SENSES
from .phonemes import LINK, apply_outside_links, ipa_to_misaki, strip_links, validate_misaki
from .prep_lexicon import (
    IPADictionary,
    WikiIPALookup,
    g2p_plausible_for_word,
    meaningful_phoneme_diff,
    same_heteronym_sense,
    select_best_dict_ipa,
)
from .prep_models import (
    DEFAULT_G2P_MODEL,
    DEFAULT_NLI_MODEL,
    LocalNeuralG2P,
    LocalZeroShotNLI,
)
from .text import Lexicon, parse_script_blocks

_CLEAN_WORD_RE = re.compile(r"^[A-Za-zÀ-ÖØ-öø-ÿ][A-Za-zÀ-ÖØ-öø-ÿ'’-]*[A-Za-zÀ-ÖØ-öø-ÿ]$")
_POSSESSIVE_RE = re.compile(r"['’]s$")
_URL_RE = re.compile(r"https?://(?:www\.)?([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+)(?:/[^\s)\]}\"”’>,;]*)?", re.I)
_TILDE_NUM_RE = re.compile(r"(?<!\w)~(?=\$?\d)")
_GLUED_QUOTE_FOOTNOTE_RE = re.compile(r"((?<=[.!?A-Za-z])[”\"\)]|(?<=[.!?])’)(\d{1,2})(?=(?:\s|$|[,;—–]))")
_GLUED_PUNCT_FOOTNOTE_RE = re.compile(r"((?:[a-z]{2,}|(?:19|20)\d{2}|\d+%)[.!?])(\d{1,2})(?=(?:\s+[A-Z“\"‘'•(\[]|\s*$))")
_PAREN_FIG_REF_RE = re.compile(
    r"\s*\(\s*(?:see\s+)?(?:fig(?:ure)?\.?\s*\d+[\w.\-]*|table\s+\d+[\w.\-]*|p{1,2}\.\s*\d+(?:[–-]\d+)?|page\s+\d+)\s*\)",
    re.I,
)
_STANDALONE_CAPTION_RE = re.compile(
    r"^(?:(?:figure|fig\.|table|chart|diagram|photo(?:graph)?|illustration|plate|map)\s*\d+[\w.\-]*(?:\s*[:.—–-]|\s*$)"
    r"|(?:photo|image|illustration|figure|source)\s*(?:credit|by|courtesy(?:\s+of)?)\s*:"
    r"|(?:page|p\.|pp\.)\s*\d+\s*\.?$)",
    re.I,
)
_URL_BOILERPLATE_RE = re.compile(
    r"^(?:\d+[.)]?\s*)?(?:(?:calculator|link|source|see|url|reference|ref|note|website)\s*[A-Za-z0-9]{0,3}\s*[:\-–—]?\s*)?$",
    re.I,
)

# Common tax/retirement plan codes espeak reads literally ("four hundred and one k")
_SPOKEN_CODE_LEXICON: dict[str, tuple[str, str]] = {
    "401(k)": ("four oh one K", "Spoken retirement plan code (avoids espeak reading 'four hundred and one k')"),
    "401(k)s": ("four oh one Ks", "Spoken plural retirement plan code"),
    "403(b)": ("four oh three B", "Spoken retirement plan code (avoids espeak reading 'four hundred and three b')"),
    "403(b)s": ("four oh three Bs", "Spoken plural retirement plan code"),
    "457(b)": ("four fifty-seven B", "Spoken retirement plan code"),
    "457(b)s": ("four fifty-seven Bs", "Spoken plural retirement plan code"),
}

_BACKMATTER_TITLE_RE = re.compile(
    r"^(?:"
    r"(?:select(?:ed)?\s+)?bibliograph(?:y|ies)(?:\b.*)?"
    r"|further\s+reading(?:\b.*)?|works\s+cited(?:\b.*)?|references|sources"
    r"|(?:explanatory|textual|chapter|source|bibliographical)\s+notes?(?:\b.*)?"
    r"|notes?(?:\s+(?:and\s+references|on\s+the\s+text|to\s+the\s+text))?"
    r"|endnotes?(?:\b.*)?|footnotes?(?:\b.*)?"
    r"|index(?:\s+of\b.*)?|(?:general|subject|name)\s+index"
    r"|glossar(?:y|ies)(?:\s+of\b.*)?"
    r"|appendi(?:x|ces)(?:\b.*)?"
    r"|(?:list\s+of\s+)?(?:maps?|illustrations?|figures?|tables?|plates?|abbreviations?)"
    r"|copyright(?:\s+page)?|colophon|imprint|permissions?|credits?"
    r"|acknowledg(?:e)?ments?|about\s+the\s+(?:author|authors|translator|publisher|book)"
    r"|(?:also|other\s+books?|books?)\s+by\b.*|praise\s+for\b.*"
    r"|(?:table\s+of\s+)?contents|title\s+page|half[\s-]+title|cover|dedication"
    r"|timeline(?:\s+(?:for|of)\b.*)?|chronolog(?:y|ical\s+table)(?:\s+of\b.*)?"
    r")$",
    re.I,
)
_BACKMATTER_CONT_PREV_RE = re.compile(
    r"(?:notes?|endnotes?|footnotes?|maps?|illustrations?|plates?|appendi(?:x|ces)|glossar(?:y|ies))",
    re.I,
)

_DISABLED_VALUES = frozenset({"", "none", "off", "disabled", "false", "0"})
_MAX_DICT_PROPOSALS = 250


def _is_disabled(val: str | None) -> bool:
    return (val or "").strip().lower() in _DISABLED_VALUES


def _env_truthy(suffix: str, default: bool = False) -> bool:
    raw = env_get(suffix)
    if not raw:
        return default
    return raw.strip().lower() in ("1", "true", "yes", "on")


def is_backmatter_chapter(title: str) -> bool:
    """Return True when a chapter title looks like frontmatter or scholarly apparatus."""
    t = re.sub(r"\s+", " ", (title or "").strip()).rstrip(".:")
    if not t:
        return False
    if t.startswith("*"):
        return True
    return bool(_BACKMATTER_TITLE_RE.match(t))


def detect_backmatter_chapters(chapters: list[dict]) -> set[str]:
    """Identify frontmatter/backmatter chapter files, including split apparatus sections."""
    if not chapters:
        return set()
    titles = [str(ch.get("title") or "") for ch in chapters]
    flags = [is_backmatter_chapter(t) for t in titles]
    n = len(chapters)
    # Catch split sub-sections sandwiched inside backmatter apparatus in the second half
    # (e.g. a split "Books Five and Six" notes section between "Explanatory Notes" and "Textual Notes").
    if n >= 6:
        half = n // 2
        for i in range(half, n - 1):
            if not flags[i] and flags[i - 1] and flags[i + 1] and _BACKMATTER_CONT_PREV_RE.search(titles[i - 1]):
                flags[i] = True
    excluded = {str(ch.get("file") or "") for ch, is_bm in zip(chapters, flags) if is_bm and ch.get("file")}
    return set() if len(excluded) >= n else excluded


def load_script_sentences(
    book: Book,
    allowed_chapters: set[str] | None = None,
) -> dict[tuple[str, str], str]:
    """Return `{(chapter_file, seg_id): raw_sentence_text}` from `script/*.md`."""
    sentences: dict[tuple[str, str], str] = {}
    for ch in book.chapters:
        ch_file = ch["file"]
        if allowed_chapters is not None and ch_file not in allowed_chapters:
            continue
        script_path = book.script(ch)
        if not script_path.exists():
            continue
        for blk in parse_script_blocks(script_path.read_text(encoding="utf-8"), clean_text=False):
            for ln in blk.lines:
                if ln.seg_id and ln.text:
                    sentences[(ch_file, ln.seg_id)] = ln.text
    return sentences


def _locate_occurrence_nth(plain: str, token_text: str, context: str, fallback_nth: int = 0) -> int:
    """Find which 0-based whole-word occurrence of `token_text` in `plain` matches `context`."""
    word_re = re.compile(rf"(?<!\w){re.escape(token_text)}(?!\w)")
    hits = list(word_re.finditer(plain))
    if len(hits) <= 1:
        return 0
    needle = (context or "").strip().strip("…").strip()
    if needle:
        pos = plain.find(needle)
        if pos != -1:
            end = pos + len(needle)
            mid = pos + len(needle) // 2
            inside = [i for i, m in enumerate(hits) if pos <= m.start() and m.end() <= end]
            if inside:
                return min(inside, key=lambda i: abs(hits[i].start() - mid))
    return fallback_nth if 0 <= fallback_nth < len(hits) else 0


def _replace_word_outside_links(text: str, word: str, replacement: str, target_nth: int = 0) -> str | None:
    """Replace the `target_nth` occurrence of whole-word `word` outside `[word](/ph/)` links.

    Counts occurrences in plain-text order (ignoring phoneme payloads inside `(/.../)`) so
    multiple edits to the same word in one sentence keep stable indices, and refuses to
    double-wrap an occurrence that is already inside a `[word](/ph/)` link.
    """
    word_re = re.compile(rf"(?<!\w){re.escape(word)}(?!\w)")
    link_spans: list[tuple[int, int]] = []
    payload_spans: list[tuple[int, int]] = []
    for lm in LINK.finditer(text):
        link_spans.append((lm.start(), lm.end()))
        paren_pos = text.find("](", lm.start(), lm.end())
        if paren_pos != -1:
            payload_spans.append((paren_pos + 1, lm.end()))

    def in_spans(pos: int, spans: list[tuple[int, int]]) -> bool:
        return any(s <= pos < e for s, e in spans)

    visible_hits = [m for m in word_re.finditer(text) if not in_spans(m.start(), payload_spans)]
    if not visible_hits:
        return None
    idx = target_nth if 0 <= target_nth < len(visible_hits) else 0
    m = visible_hits[idx]
    if in_spans(m.start(), link_spans):
        return None
    return text[: m.start()] + replacement + text[m.end() :]


def _is_standalone_url_line(plain: str) -> bool:
    if not _URL_RE.search(plain):
        return False
    without_urls = _URL_RE.sub("", plain).strip(" .,:;•-–—()[]\"'“”‘’")
    if not without_urls or _URL_BOILERPLATE_RE.match(without_urls):
        return True
    return sum(1 for c in without_urls if c.isalpha()) < 12


def _clean_sentence_deterministic(raw_text: str) -> tuple[str, list[str]]:
    """Apply safe, high-precision spoken-flow cleanups to a single raw script sentence."""
    reasons: list[str] = []
    text = raw_text

    new_text = apply_outside_links(text, lambda seg: _TILDE_NUM_RE.sub("roughly ", seg))
    if new_text != text:
        text = re.sub(r"\b(about|roughly|approximately)\s+roughly\b", r"\1", new_text, flags=re.I)
        reasons.append("Replace '~' before number with 'roughly'")

    def _sub_url(seg: str) -> str:
        return _URL_RE.sub(lambda m: m.group(1) + ("." if m.group(0).endswith(".") else ""), seg)

    new_text = apply_outside_links(text, _sub_url)
    if new_text != text:
        text = new_text
        reasons.append("Shorten bare URL to domain name for narration")

    def _sub_footnote(seg: str) -> str:
        return _GLUED_PUNCT_FOOTNOTE_RE.sub(r"\1", _GLUED_QUOTE_FOOTNOTE_RE.sub(r"\1", seg))

    new_text = apply_outside_links(text, _sub_footnote)
    if new_text != text:
        text = new_text
        reasons.append("Remove glued footnote superscript digit")

    new_text = apply_outside_links(text, lambda seg: _PAREN_FIG_REF_RE.sub("", seg))
    if new_text != text:
        text = re.sub(r"\s{2,}", " ", new_text).replace(" .", ".").replace(" ,", ",").strip()
        reasons.append("Remove parenthetical figure/page reference")

    return text, reasons


def _snippet_preview(plain: str, limit: int = 90) -> str:
    s = re.sub(r"\s+", " ", plain).strip()
    return s if len(s) <= limit else s[: limit - 1].rstrip() + "…"


def _pick_example(cand: dict, sentences: dict[tuple[str, str], str]) -> str:
    for occ in cand["occurrences"]:
        ch_f = occ.get("chapter_file") or ""
        sid = occ.get("sentence_id") or ""
        full = sentences.get((ch_f, sid))
        if full:
            plain = strip_links(full, strip_emphasis=True)
            if len(plain) <= 180:
                return plain
        ctx = (occ.get("context") or "").strip()
        if ctx:
            return ctx
    return cand["word"]


def _propose_spoken_codes(
    sentences: dict[tuple[str, str], str],
    existing_lex_keys: set[str],
    proposed_lex_keys: set[str],
) -> list[dict]:
    # Match exact codes across raw sentences so e.g. `401(k` from Misaki subtokenization still detects `401(k)`
    full_script_blob = "\n".join(sentences.values())
    proposals: list[dict] = []
    for code, (spoken, rationale) in _SPOKEN_CODE_LEXICON.items():
        code_key = Lexicon.key(code)
        if code_key in existing_lex_keys or code_key in proposed_lex_keys:
            continue
        if code in full_script_blob:
            example = ""
            for raw_sent in sentences.values():
                if code in raw_sent:
                    example = _snippet_preview(strip_links(raw_sent, strip_emphasis=True), 160)
                    break
            proposals.append({
                "word": code,
                "say": spoken,
                "case": False,
                "example": example,
                "rationale": rationale,
            })
            proposed_lex_keys.add(code_key)
    return proposals


def _collect_unknown_candidates(
    scan_doc: dict,
    active_chapters: set[str],
    existing_lex_keys: set[str],
    proposed_lex_keys: set[str],
) -> list[dict]:
    unknown_candidates: list[dict] = []
    seen_base_words: set[str] = set()
    for item in scan_doc.get("unknown", []):
        raw_word = (item.get("word") or "").strip()
        if not raw_word:
            continue
        raw_occs = item.get("occurrences") or []
        if raw_occs:
            scoped_occs = [o for o in raw_occs if (o.get("chapter_file") or "") in active_chapters]
            if not scoped_occs:
                continue
            scoped_count = (
                max(int(item.get("count") or 0), len(scoped_occs))
                if len(scoped_occs) == len(raw_occs)
                else len(scoped_occs)
            )
            scoped_phs = sorted({
                o.get("phonemes") for o in scoped_occs
                if o.get("phonemes") and o.get("phonemes") != "∅"
            }) or [p for p in (item.get("phonemes") or []) if p and p != "∅"]
        else:
            scoped_occs = []
            scoped_count = int(item.get("count") or 1)
            scoped_phs = [p for p in (item.get("phonemes") or []) if p and p != "∅"]

        # Strip possessive `'s` / `’s` because Lexicon automatically inflects possessives
        base_word = _POSSESSIVE_RE.sub("", raw_word)
        if not _CLEAN_WORD_RE.match(base_word):
            continue
        key = Lexicon.key(base_word)
        if key in existing_lex_keys or key in proposed_lex_keys or key in seen_base_words:
            continue
        seen_base_words.add(key)
        is_proper = base_word[0].isupper() or any(ord(c) > 127 for c in base_word)
        unknown_candidates.append({
            "word": base_word,
            "raw_word": raw_word,
            "count": scoped_count,
            "phonemes": scoped_phs,
            "occurrences": scoped_occs,
            "is_proper": is_proper,
        })

    unknown_candidates.sort(key=lambda c: (not c["is_proper"], -c["count"], c["word"].lower()))
    return unknown_candidates


def _resolve_dict_proposals(
    unknown_candidates: list[dict],
    dict_dir: Path,
    lang: str,
    offline: bool,
    sentences: dict[tuple[str, str], str],
    proposed_lex_keys: set[str],
    max_remaining: int,
    emit: Callable[[dict], None] | None,
    progress: Callable[[int, str], None],
) -> tuple[list[dict], list[dict]]:
    ipa_dict = IPADictionary(dict_dir, offline=offline)
    proposals: list[dict] = []
    unresolved: list[dict] = []
    try:
        progress(12, f"Checking offline pronunciation dictionary ({len(unknown_candidates)} words)…")
        if ipa_dict.ensure_ready(emit=emit):
            for cand in unknown_candidates:
                hits = ipa_dict.lookup(cand["word"])
                selected = select_best_dict_ipa(hits, lang, cand["phonemes"]) if hits else None
                if not selected:
                    unresolved.append(cand)
                    continue
                target_ipa, src_name, ipa_map = selected
                cand_ph = ipa_to_misaki(target_ipa, lang)
                if not cand_ph or validate_misaki(cand_ph, lang):
                    unresolved.append(cand)
                    continue
                if not meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=False):
                    continue
                if len(proposals) >= max_remaining:
                    continue
                proposals.append({
                    "word": cand["word"],
                    "ipa": ipa_map,
                    "case": False,
                    "example": _pick_example(cand, sentences),
                    "rationale": f"Dictionary pronunciation ({src_name})",
                })
                proposed_lex_keys.add(Lexicon.key(cand["word"]))
        else:
            unresolved = list(unknown_candidates)
    finally:
        ipa_dict.close()
    return proposals, unresolved


def _resolve_wiki_proposals(
    unresolved: list[dict],
    dict_dir: Path,
    lang: str,
    offline: bool,
    sentences: dict[tuple[str, str], str],
    proposed_lex_keys: set[str],
    max_remaining: int,
    wiki_lookup: WikiIPALookup | None,
    emit: Callable[[dict], None] | None,
) -> tuple[list[dict], set[str]]:
    wiki_candidates = [
        c for c in unresolved
        if c["is_proper"] and len(c["word"]) >= 3 and c["count"] >= 2
    ][:250]
    proposals: list[dict] = []
    resolved_keys: set[str] = set()
    if not wiki_candidates or max_remaining <= 0:
        return proposals, resolved_keys

    wl = wiki_lookup or WikiIPALookup(dict_dir / "wiki_ipa_cache.sqlite", offline=offline)
    wiki_hits = wl.lookup_many([c["word"] for c in wiki_candidates], emit=emit)
    for cand in wiki_candidates:
        hit = wiki_hits.get(cand["word"])
        if not hit:
            continue
        raw_ipa_map = hit.get("ipa") or {}
        if not isinstance(raw_ipa_map, dict) or not raw_ipa_map:
            continue
        target_ipa = str(raw_ipa_map.get(lang) or raw_ipa_map.get("a" if lang == "b" else "b") or "")
        if not target_ipa:
            continue
        cand_ph = ipa_to_misaki(target_ipa, lang)
        if not cand_ph or validate_misaki(cand_ph, lang):
            continue
        resolved_keys.add(Lexicon.key(cand["word"]))
        if not meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=False):
            continue
        if len(proposals) >= max_remaining:
            continue
        src_label = "Wikipedia" if hit.get("source") == "wikipedia" else "Wiktionary"
        entry_payload: dict[str, object] = {
            "word": cand["word"],
            "ipa": {k: str(v) for k, v in raw_ipa_map.items() if v},
            "case": False,
            "example": _pick_example(cand, sentences),
            "rationale": f"{src_label} pronunciation",
        }
        respell = str(hit.get("respell") or "").strip()
        if respell:
            entry_payload["respell"] = respell
        proposals.append(entry_payload)
        proposed_lex_keys.add(Lexicon.key(cand["word"]))
    return proposals, resolved_keys


def _resolve_g2p_proposals(
    unresolved: list[dict],
    wiki_resolved_keys: set[str],
    proposed_lex_keys: set[str],
    g2p_model: str,
    device: str,
    lang: str,
    offline: bool,
    sentences: dict[tuple[str, str], str],
    g2p_runner,
    progress: Callable[[int, str], None],
) -> list[dict]:
    g2p_enabled = g2p_runner is not None or not _is_disabled(g2p_model)
    g2p_targets = [
        c for c in unresolved
        if Lexicon.key(c["word"]) not in wiki_resolved_keys
        and Lexicon.key(c["word"]) not in proposed_lex_keys
        and c["count"] >= 2
        and len(c["word"]) >= 3
    ][:40]
    if not g2p_enabled or not g2p_targets:
        return []

    progress(35, f"Checking {len(g2p_targets)} remaining recurring word(s) ({device})…")
    runner = g2p_runner or LocalNeuralG2P(g2p_model, device, offline=offline)
    proposals: list[dict] = []
    try:
        preds = runner.predict([c["word"] for c in g2p_targets])
        for cand in g2p_targets:
            ipa_map = preds.get(cand["word"]) or {}
            target_ipa = ipa_map.get(lang) or ipa_map.get("a" if lang == "b" else "b")
            if not target_ipa:
                continue
            cand_ph = ipa_to_misaki(target_ipa, lang)
            if not cand_ph or validate_misaki(cand_ph, lang):
                continue
            if not g2p_plausible_for_word(cand["word"], cand_ph, cand["phonemes"]):
                continue
            if not meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=True):
                continue
            proposals.append({
                "word": cand["word"],
                "ipa": ipa_map,
                "case": False,
                "example": _pick_example(cand, sentences),
                "rationale": "Estimated pronunciation — listen before accepting",
            })
            proposed_lex_keys.add(Lexicon.key(cand["word"]))
    except Exception as ex:
        print(f"warning: local neural G2P skipped due to error: {ex}", file=sys.stderr)
    return proposals


def _collect_deterministic_cleanups(
    sentences: dict[tuple[str, str], str],
) -> tuple[dict[tuple[str, str], dict], dict[tuple[str, str], dict]]:
    skips_by_key: dict[tuple[str, str], dict] = {}
    edits_by_key: dict[tuple[str, str], dict] = {}
    for (ch_file, sid), raw_text in sentences.items():
        plain = strip_links(raw_text, strip_emphasis=True).strip()
        if not plain:
            continue
        if _is_standalone_url_line(plain):
            skips_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "rationale": f"Standalone URL citation: \"{_snippet_preview(plain)}\"",
            }
            continue
        if len(plain) <= 180 and _STANDALONE_CAPTION_RE.match(plain):
            skips_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "rationale": f"Visual-only figure/table/page label: \"{_snippet_preview(plain)}\"",
            }
            continue

        cleaned_text, reasons = _clean_sentence_deterministic(raw_text)
        if reasons and cleaned_text != raw_text:
            edits_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "new_text": cleaned_text,
                "reasons": list(reasons),
            }
    return skips_by_key, edits_by_key


def _run_nli_proposals(
    scan_doc: dict,
    sentences: dict[tuple[str, str], str],
    active_chapters: set[str],
    lang: str,
    nli_model: str,
    device: str,
    offline: bool,
    nli_runner,
    skips_by_key: dict[tuple[str, str], dict],
    edits_by_key: dict[tuple[str, str], dict],
    progress: Callable[[int, str], None],
) -> tuple[int, int]:
    if nli_runner is None and _is_disabled(nli_model):
        return 0, 0

    hetero_tasks: list[dict] = []
    seen_hetero_occ: set[tuple[str, str, str, int]] = set()
    for h_item in scan_doc.get("heteronyms", []):
        word_low = (h_item.get("word") or "").lower()
        if word_low not in HETERONYM_SENSES:
            continue
        occ_counter: dict[tuple[str, str, str], int] = {}
        priority = 0 if HETERONYM_SENSES[word_low][0].high_risk else 1
        for var in h_item.get("variants", []):
            cur_ph = var.get("phonemes") or ""
            for occ in var.get("occurrences", []):
                ch_file = occ.get("chapter_file") or ""
                sid = occ.get("sentence_id") or ""
                tok_text = occ.get("text") or word_low
                if not ch_file or ch_file not in active_chapters or not sid or (ch_file, sid) in skips_by_key:
                    continue
                raw_sent = sentences.get((ch_file, sid))
                if not raw_sent:
                    continue
                plain = strip_links(raw_sent, strip_emphasis=True)
                nth_key = (ch_file, sid, tok_text)
                fallback_nth = occ_counter.get(nth_key, 0)
                occ_counter[nth_key] = fallback_nth + 1
                nth = _locate_occurrence_nth(plain, tok_text, occ.get("context") or "", fallback_nth)
                dedup_key = (ch_file, sid, word_low, nth)
                if dedup_key in seen_hetero_occ:
                    continue
                seen_hetero_occ.add(dedup_key)
                hetero_tasks.append({
                    "word_low": word_low,
                    "token_text": tok_text,
                    "cur_ph": cur_ph,
                    "chapter_file": ch_file,
                    "sentence_id": sid,
                    "nth": nth,
                    "plain": plain,
                    "priority": priority,
                })

    hetero_tasks.sort(key=lambda t: (t["priority"], t["chapter_file"], t["sentence_id"]))
    hetero_tasks = hetero_tasks[:240]

    ref_tasks: list[tuple[str, str, str]] = []
    seen_ref_keys: set[tuple[str, str]] = set()
    for ref in scan_doc.get("refs", []):
        ch_file = ref.get("chapter_file") or ""
        sid = ref.get("sentence_id") or ""
        key = (ch_file, sid)
        if not ch_file or ch_file not in active_chapters or not sid or key in skips_by_key or key in seen_ref_keys:
            continue
        raw_sent = sentences.get(key)
        if not raw_sent:
            continue
        plain = strip_links(raw_sent, strip_emphasis=True).strip()
        if not plain or len(plain) > 200:
            continue
        seen_ref_keys.add(key)
        ref_tasks.append((ch_file, sid, plain))
    ref_tasks = ref_tasks[:60]

    if not hetero_tasks and not ref_tasks:
        return 0, 0

    heteronym_hits = 0
    skip_hits = 0
    owns_nli = nli_runner is None
    runner = nli_runner or LocalZeroShotNLI(nli_model, device, offline=offline)
    try:
        if hetero_tasks:
            progress(64, f"Disambiguating {len(hetero_tasks)} heteronym occurrence(s) ({device})…")
            groups = [
                (t["plain"], [s.hypothesis for s in HETERONYM_SENSES[t["word_low"]]])
                for t in hetero_tasks
            ]
            scored = runner.score_groups(groups)
            for task, scores in zip(hetero_tasks, scored):
                if len(scores) < 2:
                    continue
                senses = HETERONYM_SENSES[task["word_low"]]
                best_i = 0 if scores[0] >= scores[1] else 1
                other_i = 1 - best_i
                best_sense = senses[best_i]
                best_score = scores[best_i]
                other_score = scores[other_i]
                rel_conf = best_score / (best_score + other_score + 1e-6)
                if rel_conf < best_sense.min_rel or best_score < best_sense.min_raw:
                    continue
                target_ph = getattr(best_sense, lang)
                if same_heteronym_sense(task["cur_ph"], target_ph):
                    continue
                key = (task["chapter_file"], task["sentence_id"])
                base_text = edits_by_key[key]["new_text"] if key in edits_by_key else sentences[key]
                inline_repl = f"[{task['token_text']}](/{target_ph}/)"
                patched = _replace_word_outside_links(
                    base_text, task["token_text"], inline_repl, target_nth=task["nth"]
                )
                if not patched or patched == base_text:
                    continue
                reason = (
                    f"Heteronym \"{task['token_text']}\": {best_sense.label} "
                    f"(/{target_ph}/, {rel_conf:.0%}) instead of /{task['cur_ph']}/"
                )
                if key in edits_by_key:
                    edits_by_key[key]["new_text"] = patched
                    edits_by_key[key]["reasons"].append(reason)
                else:
                    edits_by_key[key] = {
                        "chapter_file": task["chapter_file"],
                        "sentence_id": task["sentence_id"],
                        "new_text": patched,
                        "reasons": [reason],
                    }
                heteronym_hits += 1

        if ref_tasks:
            progress(85, f"Checking {len(ref_tasks)} figure/page reference(s) ({device})…")
            ref_hyps = [
                "This text is a standalone figure caption, image credit, table header, or page label that should be skipped in an audiobook.",
                "This text is part of the main narrative prose that should be read aloud to the listener.",
            ]
            ref_scores = runner.score_groups([(plain, ref_hyps) for _, _, plain in ref_tasks])
            for (ch_file, sid, plain), scores in zip(ref_tasks, ref_scores):
                if len(scores) < 2:
                    continue
                p_skip, p_keep = scores[0], scores[1]
                if p_skip >= 0.80 and (p_skip - p_keep) >= 0.35:
                    skips_by_key[(ch_file, sid)] = {
                        "chapter_file": ch_file,
                        "sentence_id": sid,
                        "rationale": f"Visual-only caption/reference ({p_skip:.0%}): \"{_snippet_preview(plain)}\"",
                    }
                    # Never emit both an edit and a skip for the same sentence
                    edits_by_key.pop((ch_file, sid), None)
                    skip_hits += 1
    except Exception as ex:
        print(f"warning: local NLI stage skipped due to error: {ex}", file=sys.stderr)
    finally:
        if owns_nli:
            runner.close()

    return heteronym_hits, skip_hits


def prep_book(
    book: Book,
    *,
    emit: Callable[[dict], None] | None = None,
    tts=None,
    offline: bool | None = None,
    wiki_online: bool | None = None,
    g2p_model: str | None = None,
    nli_model: str | None = None,
    dict_dir: Path | None = None,
    wiki_lookup: WikiIPALookup | None = None,
    g2p_runner=None,
    nli_runner=None,
) -> dict:
    """Run local non-LLM Auto-Prep on `book` and return proposal lists matching `prep.go`."""

    def progress(pct: int, msg: str):
        if emit:
            emit({"event": "prep_progress", "pct": pct, "msg": msg})

    if offline is None:
        offline = _env_truthy("LOCAL_PREP_OFFLINE", False)
    if wiki_online is None:
        wiki_online = _env_truthy("LOCAL_PREP_WIKI_LOOKUP", False)
    wiki_offline = offline or (not wiki_online)
    if g2p_model is None:
        g2p_model = env_get("LOCAL_PREP_G2P_MODEL", "off").strip()
    if g2p_model.lower() in ("on", "true", "1", "yes", "default"):
        g2p_model = DEFAULT_G2P_MODEL
    if nli_model is None:
        nli_model = env_get("LOCAL_PREP_NLI_MODEL", DEFAULT_NLI_MODEL).strip()
    if dict_dir is None:
        dict_dir = Path(env_get("PREP_DICT_DIR") or (CACHE / "prep"))

    if not book.scan_json_path.exists():
        progress(5, "Running scan before local prep…")
        from .scan import scan

        scan(book, json_output=False, tts=tts)

    scan_doc = json.loads(book.scan_json_path.read_text(encoding="utf-8"))
    lang = book.meta.get("lang", "a")
    if lang not in ("a", "b"):
        lang = "a"

    all_chapter_files = {str(ch.get("file") or "") for ch in book.chapters if ch.get("file")}
    excluded_chapters = detect_backmatter_chapters(book.chapters)
    active_chapters = (all_chapter_files - excluded_chapters) or all_chapter_files

    lex = Lexicon(book.lexicon_paths(), lang)
    existing_lex_keys = lex.all_keys()
    sentences = load_script_sentences(book, allowed_chapters=active_chapters)
    device = detect_device()

    proposed_lex_keys: set[str] = set()
    progress(8, "Checking spoken codes and script cleanup rules…")
    code_proposals = _propose_spoken_codes(sentences, existing_lex_keys, proposed_lex_keys)
    lexicon_proposals: list[dict] = list(code_proposals)

    unknown_candidates = _collect_unknown_candidates(scan_doc, active_chapters, existing_lex_keys, proposed_lex_keys)
    dict_proposals, unresolved_after_dict = _resolve_dict_proposals(
        unknown_candidates,
        dict_dir,
        lang,
        offline,
        sentences,
        proposed_lex_keys,
        max(0, _MAX_DICT_PROPOSALS - len(lexicon_proposals)),
        emit,
        progress,
    )
    lexicon_proposals.extend(dict_proposals)

    wiki_proposals, wiki_resolved_keys = _resolve_wiki_proposals(
        unresolved_after_dict,
        dict_dir,
        lang,
        wiki_offline,
        sentences,
        proposed_lex_keys,
        max(0, _MAX_DICT_PROPOSALS - len(lexicon_proposals)),
        wiki_lookup,
        emit,
    )
    lexicon_proposals.extend(wiki_proposals)

    g2p_proposals = _resolve_g2p_proposals(
        unresolved_after_dict,
        wiki_resolved_keys,
        proposed_lex_keys,
        g2p_model,
        device,
        lang,
        offline,
        sentences,
        g2p_runner,
        progress,
    )
    lexicon_proposals.extend(g2p_proposals)

    progress(52, "Scanning for standalone URLs, captions, and spoken-flow cleanups…")
    skips_by_key, edits_by_key = _collect_deterministic_cleanups(sentences)
    det_skip_hits = len(skips_by_key)
    cleanup_hits = len(edits_by_key)

    heteronym_hits, nli_skip_hits = _run_nli_proposals(
        scan_doc,
        sentences,
        active_chapters,
        lang,
        nli_model,
        device,
        offline,
        nli_runner,
        skips_by_key,
        edits_by_key,
        progress,
    )

    sentence_edits = [
        {
            "chapter_file": ed["chapter_file"],
            "sentence_id": ed["sentence_id"],
            "new_text": ed["new_text"],
            "rationale": "; ".join(ed["reasons"]),
        }
        for key, ed in sorted(edits_by_key.items())
        if key not in skips_by_key
    ]
    sentence_skips = [skips_by_key[k] for k in sorted(skips_by_key)]
    stats = {
        "engine": "local",
        "device": device,
        "excluded_chapters": len(excluded_chapters),
        "dict_hits": len(dict_proposals),
        "wiki_hits": len(wiki_proposals),
        "g2p_hits": len(g2p_proposals),
        "code_lex_hits": len(code_proposals),
        "heteronym_hits": heteronym_hits,
        "cleanup_hits": cleanup_hits,
        "skip_hits": det_skip_hits + nli_skip_hits,
    }

    progress(98, f"Generated {len(lexicon_proposals)} lexicon, {len(sentence_edits)} edit, {len(sentence_skips)} skip proposal(s)")
    return {
        "lexicon": lexicon_proposals,
        "sentence_edits": sentence_edits,
        "sentence_skips": sentence_skips,
        "stats": stats,
    }
