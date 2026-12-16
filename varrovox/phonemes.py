"""IPA-to-Misaki phoneme compiler and strict dialect/KModel vocabulary validation.

Handles standard IPA (e.g. from dictionaries or LLMs) and compiles it cleanly to Misaki's
American ("a") or British ("b") phoneme alphabet, including Misaki's vowel-adjacent stress
placement (`restress`) and normalization of characters silently dropped by Kokoro's KModel.vocab
(notably ASCII `g` U+0067 -> IPA `ɡ` U+0261).
"""
from __future__ import annotations

import re
from typing import Callable

# Inline pronunciation override link: `[word](/phonemes/)`
LINK = re.compile(r"\[[^\]]+\]\([^)]*\)")
_LINK_VISIBLE = re.compile(r"\[([^\]]+)\]\([^)]*\)")

# Canonical Unicode typographic ligature expansions (U+FB05 is LATIN SMALL LIGATURE LONG S T -> "st").
LIGATURES: dict[str, str] = {
    "\ufb00": "ff",
    "\ufb01": "fi",
    "\ufb02": "fl",
    "\ufb03": "ffi",
    "\ufb04": "ffl",
    "\ufb05": "st",
    "\ufb06": "st",
}


def apply_outside_links(text: str, fn: Callable[[str], str]) -> str:
    """Apply `fn` only to segments outside `[word](/phonemes/)` inline pronunciation links."""
    if "[" not in text:
        return fn(text)
    parts: list[str] = []
    last = 0
    for m in LINK.finditer(text):
        parts.append(fn(text[last : m.start()]))
        parts.append(m.group(0))
        last = m.end()
    parts.append(fn(text[last:]))
    return "".join(parts)


def strip_links(text: str, *, strip_emphasis: bool = False) -> str:
    """Replace `[word](/phonemes/)` links with their visible `word` text."""
    out = _LINK_VISIBLE.sub(r"\1", text)
    return out.replace("*", "") if strip_emphasis else out


def normalize_lexicon_key(word: str) -> str:
    """Case-insensitive canonical lexicon key (curly apostrophes folded to straight)."""
    return word.lower().replace("’", "'")


def exact_lexicon_key(word: str) -> str:
    """Case-sensitive canonical lexicon key (curly apostrophes folded to straight)."""
    return word.replace("’", "'")

# Exact Misaki English phoneme vocabularies (from misaki/en.py)
US_VOCAB = frozenset("AIOTWYbdfhijklmnpstuvwzæðŋɑɔəɛɜɡɪɹɾʃʊʌʒʤʧˈˌθᵊᵻʔ")
GB_VOCAB = frozenset("AIQWYabdfhijklmnpstuvwzðŋɑɒɔəɛɜɡɪɹʃʊʌʒʤʧˈˌːθᵊ")
VOWELS = frozenset("AIOQWYaiuæɑɒɔəɛɜɪʊʌᵻ")
STRESSES = frozenset("ˈˌ")

# Ordered longest-first multi-character IPA mappings common to both dialects
_COMMON_MULTI = [
    ("tʃ", "ʧ"),
    ("dʒ", "ʤ"),
    ("eɪ", "A"),
    ("aɪ", "I"),
    ("aʊ", "W"),
    ("ɔɪ", "Y"),
    ("əl", "ᵊl"),
]


def restress_word(ps: str) -> str:
    """Move IPA stress marks (`ˈ`, `ˌ`) from syllable onset to immediately before the stressed vowel.

    Matches misaki/en.py `apply_stress.restress`, safe when no vowel follows a stress mark.
    """
    ips: list[tuple[float, str]] = list(enumerate(ps))
    for i, p in list(enumerate(ps)):
        if p in STRESSES:
            v_idx = next((j for j, ch in enumerate(ps[i + 1:], start=i + 1) if ch in VOWELS), None)
            if v_idx is not None:
                ips[i] = (v_idx - 0.5, p)
    return "".join(ch for _, ch in sorted(ips, key=lambda x: x[0]))


def restress(ps: str) -> str:
    return " ".join(restress_word(w) for w in ps.split(" "))


def ipa_to_misaki(ipa: str, lang: str) -> str:
    """Compile an IPA transcription string to Misaki phonemes for `lang` ('a' US or 'b' UK)."""
    s = ipa.strip()
    if len(s) >= 2 and ((s[0] == "/" and s[-1] == "/") or (s[0] == "[" and s[-1] == "]")):
        s = s[1:-1].strip()

    # Strip IPA tie bars, syllable breaks, combining nasal/dental/non-syllabic/aspiration diacritics
    s = s.replace("\u0361", "").replace("\u035c", "").replace("^", "").replace(".", "")
    s = s.replace("\u0303", "").replace("\u032a", "").replace("\u032f", "").replace("ʰ", "")
    # Syllabic consonant diacritic (U+0329) -> Misaki superscript schwa + consonant
    s = re.sub(r"(\S)\u0329", r"ᵊ\1", s)
    # Normalize ASCII g -> IPA ɡ (KModel.vocab drops ASCII g!) and ASCII r -> ɹ
    s = s.replace("g", "ɡ").replace("r", "ɹ")
    s = s.replace("ɫ", "l").replace("ɐ", "ə").replace("ᵿ", "ʊ").replace("ɨ", "ɪ").replace("x", "k").replace("ç", "k")
    s = s.replace("ˑ", "ː").replace(":", "ː")  # normalize half-long & ASCII colon length marks

    # Dialect-specific multi-character vowels before general multi-char replacements
    if lang == "b":
        s = s.replace("eə", "ɛː").replace("ɛə", "ɛː")
        s = s.replace("əʊ", "Q").replace("oʊ", "Q")
        s = s.replace("ɚ", "ə").replace("ɝ", "ɜː")
    else:
        s = s.replace("eə", "ɛɹ").replace("ɛə", "ɛɹ")
        s = s.replace("oʊ", "O").replace("əʊ", "O")
        s = s.replace("ɜːɹ", "ɜɹ").replace("ɜː", "ɜɹ")
        s = s.replace("ɚ", "əɹ").replace("ɝ", "ɜɹ")

    for old, new in _COMMON_MULTI:
        s = s.replace(old, new)

    # Single-character dialect normalization (after diphthongs are collapsed)
    if lang == "b":
        s = s.replace("æ", "a").replace("e", "ɛ").replace("o", "ɔ")
        s = s.replace("ɾ", "t").replace("ʔ", "t").replace("ᵻ", "ɪ")
    else:
        s = s.replace("a", "æ").replace("ɒ", "ɑ").replace("e", "ɛ").replace("o", "ɔ")
        s = s.replace("ː", "")

    return restress(s)


def validate_misaki(ph: str, lang: str) -> list[str]:
    """Return sorted unique characters in `ph` that are invalid for Misaki `lang` ('a' or 'b')."""
    vocab = GB_VOCAB if lang == "b" else US_VOCAB
    allowed = vocab | {" "}
    return sorted({c for c in ph if c not in allowed})
