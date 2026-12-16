"""Narration script parsing and lexicon substitution.

Script format (Markdown subset):
  # [p004-s0001] Heading       chapter heading (consecutive # lines form one heading block)
  ## [p004-s0002] Subheading   spoken, `pauses.section` before and `pauses.subheading` after
  [p004-s0003] Sentence text.  anchored sentence line inside a paragraph
  ---                          section break (`pauses.section`)
  > [p004-s0004] text          caption/aside, spoken like a paragraph
  <!-- note -->                ignored
  *italic*                     markers stripped
  [word](/phonemes/)           misaki inline pronunciation (takes precedence over lexicons)

Untagged scripts (without `[pXXX-sYYYY]` prefixes) remain fully supported for backwards compatibility.

Lexicon format (TOML), one table per word or phrase:
  [Nicklaus]
  ipa = "ˈnɪkləs"                        # canonical IPA (or dialect map: ipa = { b = "...", a = "..." })
  respell = "NICK-lus"                   # human-readable & fallback pronunciation
  ph = "nˈɪkləs"                         # exact misaki phonemes (or dialect map: ph = { b = "...", a = "..." })
  say = "Nick-lus"                       # replacement text to speak instead
  example = "I played with Jack Nicklaus at the Canadian Open."
  case = true                            # optional: match case exactly (default: case-insensitive)
"""
from __future__ import annotations

import re
import sys
import tomllib
from dataclasses import dataclass
from pathlib import Path

from .phonemes import (
    LIGATURES,
    apply_outside_links,
    exact_lexicon_key,
    ipa_to_misaki,
    normalize_lexicon_key,
    validate_misaki,
)
from .roman import normalize_roman_numerals

COMMENT = re.compile(r"<!--.*?-->", re.S)
# Anchored sentence ID prefix like `[p004-s0012] ` — negative lookahead avoids `[word](/ph/)` links
SEG_ID_PREFIX = re.compile(r"^\[([A-Za-z]\d+-[A-Za-z]\d+(?:,[A-Za-z]\d+-[A-Za-z]\d+)*)\](?!\()\s*")


@dataclass
class Entry:
    word: str
    ph: str | None = None
    say: str | None = None
    example: str | None = None
    case: bool = False


@dataclass
class ScriptLine:
    seg_id: str | None
    text: str
    extra_ids: tuple[str, ...] = ()


@dataclass
class ScriptBlock:
    kind: str  # "heading" | "subheading" | "para" | "section"
    lines: list[ScriptLine]


def _resolve_dialect_field(val, lang: str, file_lang: str | None) -> tuple[str | None, bool]:
    """Return `(resolved_value, mismatch)` for a string or `{a=..., b=...}` table field."""
    if isinstance(val, dict):
        chosen = val.get(lang)
        return (chosen if isinstance(chosen, str) else None), False
    if isinstance(val, str):
        mismatch = bool(file_lang and file_lang != lang)
        return val, mismatch
    return None, False


class Lexicon:
    def __init__(self, paths: list[Path], lang: str, extra_entries: list[dict] | None = None):
        self.lang = lang
        self.entries: dict[str, Entry] = {}
        self._cs_entries: dict[str, Entry] = {}
        self._ci_entries: dict[str, Entry] = {}
        for path in paths:
            with open(path, "rb") as f:
                data = tomllib.load(f)
            file_lang = data.pop("lang", None)
            for word, v in data.items():
                if not isinstance(v, dict):
                    continue
                self._add_raw_entry(word, v, lang, file_lang, path.name)
        for item in extra_entries or []:
            word = (item.get("word") or "").strip()
            if word:
                self._add_raw_entry(word, item, lang, None, "<override>")
        self._rebuild_patterns()

    def _add_raw_entry(self, word: str, v: dict, lang: str, file_lang: str | None, source: str):
        resolved_ph = None
        raw_ph = v.get("ph")
        raw_ipa = v.get("ipa")
        raw_say = v.get("say")
        raw_respell = v.get("respell")

        # Priority: 1. explicit ph[lang] (or matching-lang ph) -> 2. compiled ipa[lang]/ipa
        # -> 3. fallback mismatched ph (with warning) -> 4. say -> 5. respell
        ph_val, ph_mismatch = _resolve_dialect_field(raw_ph, lang, file_lang)
        ipa_val, ipa_mismatch = _resolve_dialect_field(raw_ipa, lang, file_lang)

        if ph_val and not ph_mismatch:
            resolved_ph = ph_val
        elif ipa_val and not ipa_mismatch:
            resolved_ph = ipa_to_misaki(ipa_val, lang)
        elif ph_val:
            print(
                f"warning: {source} phonemes are lang {file_lang!r}, book is {lang!r}: {word}",
                file=sys.stderr,
            )
            resolved_ph = ph_val
        elif ipa_val:
            print(
                f"warning: {source} IPA is lang {file_lang!r}, compiling for {lang!r}: {word}",
                file=sys.stderr,
            )
            resolved_ph = ipa_to_misaki(ipa_val, lang)

        if resolved_ph:
            bad = validate_misaki(resolved_ph, lang)
            if bad:
                print(
                    f"warning: {source} invalid lang={lang!r} phoneme chars {bad!r} in {word!r}: {resolved_ph!r}",
                    file=sys.stderr,
                )

        say_str = raw_say if isinstance(raw_say, str) else None
        respell_str = raw_respell if isinstance(raw_respell, str) else None
        example_str = v.get("example") if isinstance(v.get("example"), str) else None
        effective_say = say_str if say_str is not None else (respell_str if not resolved_ph else None)
        entry = Entry(
            word=word,
            ph=resolved_ph,
            say=effective_say,
            example=example_str,
            case=bool(v.get("case", False)),
        )
        norm_key = self.key(word)
        if entry.case:
            self._cs_entries[self.exact_key(word)] = entry
            self._ci_entries.pop(norm_key, None)
        else:
            self._ci_entries[norm_key] = entry
            for k in [k for k in self._cs_entries if self.key(k) == norm_key]:
                del self._cs_entries[k]
        self.entries[norm_key] = entry

    def _rebuild_patterns(self):
        cs_words = sorted((e.word for e in self._cs_entries.values()), key=lambda w: -len(w))
        ci_words = sorted((e.word for e in self._ci_entries.values()), key=lambda w: -len(w))
        self._cs = self._pattern(cs_words, 0)
        self._ci = self._pattern(ci_words, re.I)

    @staticmethod
    def _pattern(words, flags):
        if not words:
            return None
        alts = "|".join(re.sub(r"['’]", "['’]", re.escape(w)) for w in words)
        return re.compile(rf"(?<![\w'’])({alts})(['’]s(?![\w'’])|['’](?![\w'’])|(?![\w'’]))", flags)

    key = staticmethod(normalize_lexicon_key)
    exact_key = staticmethod(exact_lexicon_key)

    def all_keys(self) -> set[str]:
        return set(self.entries.keys()) | {self.key(w) for w in self._cs_entries}

    @staticmethod
    def possessive(ph: str) -> str:
        last = ph.rstrip("ˈˌː")[-1:]
        return ph + ("ɪz" if last in "szʃʒʧʤ" else "s" if last in "ptkfθ" else "z")

    def _sub_entry(self, m: re.Match, e: Entry) -> str:
        text, poss = m.group(1), m.group(2) or ""
        if e.ph:  # "Xerxes’" (bare apostrophe) sounds like the name; "Darius’s" adds -iz
            return f"[{text}{poss}](/{self.possessive(e.ph) if len(poss) == 2 else e.ph}/)"
        return (e.say if e.say is not None else text) + poss

    def _sub_cs(self, m: re.Match) -> str:
        return self._sub_entry(m, self._cs_entries[self.exact_key(m.group(1))])

    def _sub_ci(self, m: re.Match) -> str:
        return self._sub_entry(m, self._ci_entries[self.key(m.group(1))])

    def apply(self, text: str, *, is_heading: bool = False) -> str:
        """Normalize contextual Roman numerals and substitute lexicon words, leaving [word](/ph/) overrides untouched."""
        text = normalize_roman_numerals(text, is_heading=is_heading, skip_keys=self.all_keys())
        return self._apply_preserving_links(text)

    def _apply_preserving_links(self, text: str) -> str:
        # Apply case-sensitive pass first, then re-protect any newly created [word](/ph/) links
        # before applying the case-insensitive pass so entries never nest inside each other.
        for pat, sub_fn in ((self._cs, self._sub_cs), (self._ci, self._sub_ci)):
            if pat:
                text = apply_outside_links(text, lambda seg, p=pat, fn=sub_fn: p.sub(fn, seg))
        return text


def ensure_stop(s: str) -> str:
    s = s.rstrip()
    return s if s and s[-1] in ".!?…:;" else s + "."


def _strip_seg_id(line: str) -> tuple[str | None, tuple[str, ...], str]:
    m = SEG_ID_PREFIX.match(line)
    if not m:
        return None, (), line
    ids = m.group(1).split(",")
    return ids[0], tuple(ids[1:]), line[m.end():]


def parse_script_blocks(md: str, *, clean_text: bool = True) -> list[ScriptBlock]:
    """Parse narration script into structured `ScriptBlock`s preserving sentence `[id]` anchors.

    Backwards-compatible with untagged legacy scripts (paragraphs without `[id]` prefixes collapse
    into a single `ScriptLine(seg_id=None, text=...)`). Pass `clean_text=False` to preserve raw
    markdown text (for in-place script patching in Auto-Prep).
    """
    md = COMMENT.sub("", md)
    blocks: list[ScriptBlock] = []
    for raw in re.split(r"\n\s*\n", md):
        block = raw.strip()
        if not block:
            continue
        if re.fullmatch(r"-{3,}|\*{3,}", block):
            blocks.append(ScriptBlock("section", []))
            continue

        raw_lines = [ln.strip() for ln in block.splitlines() if ln.strip()]
        if not raw_lines:
            continue

        if raw_lines[0].startswith("#"):
            level = len(raw_lines[0]) - len(raw_lines[0].lstrip("#"))
            kind = "heading" if level == 1 else "subheading"
            parsed: list[ScriptLine] = []
            any_id = False
            for ln in raw_lines:
                body = ln.lstrip("#").strip() if ln.startswith("#") else ln
                seg_id, extra, rest = _strip_seg_id(body)
                if seg_id is not None:
                    any_id = True
                if clean_text:
                    cleaned = clean(rest)
                    processed = ensure_stop(cleaned) if cleaned else ""
                else:
                    processed = rest.strip()
                if processed:
                    parsed.append(ScriptLine(seg_id, processed, extra))
            if clean_text and not any_id and len(parsed) > 1:
                # Legacy untagged multi-line heading: join into one spoken heading
                joined = ensure_stop(" ".join(p.text.rstrip(".") for p in parsed))
                parsed = [ScriptLine(None, joined)]
            if parsed:
                blocks.append(ScriptBlock(kind, parsed))
            continue

        stripped = [ln[1:].strip() if ln.startswith(">") else ln for ln in raw_lines]
        tagged = [_strip_seg_id(ln) for ln in stripped]
        if any(seg_id is not None for seg_id, _, _ in tagged):
            parsed = []
            for seg_id, extra, rest in tagged:
                processed = clean(rest) if clean_text else rest.strip()
                if not processed:
                    continue
                if seg_id is None and parsed and parsed[-1].seg_id is not None:
                    # Wrapped continuation line without a new [id]: append to previous sentence
                    parsed[-1].text = f"{parsed[-1].text} {processed}"
                else:
                    parsed.append(ScriptLine(seg_id, processed, extra))
            if parsed:
                blocks.append(ScriptBlock("para", parsed))
        else:
            joined_raw = " ".join(stripped)
            text = clean(joined_raw) if clean_text else joined_raw.strip()
            if text:
                blocks.append(ScriptBlock("para", [ScriptLine(None, text)]))
    return blocks


_UNICODE_CLEAN_TABLE = str.maketrans({
    "\u00ad": "",   # soft hyphen
    "\u200b": "",   # zero-width space
    "\ufeff": "",   # BOM / zero-width no-break space
    **LIGATURES,
})
# Editorial bracketed section numbers at sentence start (e.g. "[1] According to learned Persians...")
# and bracketed numeric footnote markers after punctuation (e.g. "Egypt.[12]"), never matching [word](/ph/).
_LEADING_SECTION_NUM_RE = re.compile(r"^\[\d{1,4}[a-z]?\]\s+(?=[A-Z“\"‘'(])")
_INLINE_BRACKET_FOOTNOTE_RE = re.compile(r"(?<=[.!?,;”’\")])\[\d{1,4}\](?!\()")


def _clean_plain_segment(seg: str) -> str:
    return _INLINE_BRACKET_FOOTNOTE_RE.sub("", seg.replace("*", "").translate(_UNICODE_CLEAN_TABLE))


def clean(text: str) -> str:
    joined = apply_outside_links(text, _clean_plain_segment)
    text = re.sub(r"(?<=\d)\s?[–—]\s?(?=\d)", " to ", joined)  # "5–12" -> "5 to 12"
    text = re.sub(r"\s+", " ", text).strip()
    return _LEADING_SECTION_NUM_RE.sub("", text).strip()
