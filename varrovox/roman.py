"""Contextual Roman-numeral normalization for TTS narration.

Converts unambiguous Roman numerals into spoken Arabic numerals or English ordinal words
without mutating source EPUBs or script files, and without corrupting English words,
the pronoun "I", alphabetic labels ("Appendix C", "Section D"), medical "IV", or
placeholder masks like "$XX,XXX".
"""
from __future__ import annotations

import re

LINK = re.compile(r"\[[^\]]+\]\([^)]*\)")

_ROMAN_VALID = re.compile(
    r"^(?:M{0,3}(?:CM|CD|D?C{0,3})(?:XC|XL|L?X{0,3})(?:IX|IV|V?I{0,3}))$"
)
_ROMAN_VALUES = {"I": 1, "V": 5, "X": 10, "L": 50, "C": 100, "D": 500, "M": 1000}

# Single-letter Roman numerals that are overwhelmingly alphabetic letters in English labels
# ("Appendix C", "Section D", "Size L", "Class M"), not 50 / 100 / 500 / 1000.
_AMBIGUOUS_SINGLE = frozenset({"L", "C", "D", "M"})

_ORDINAL_ONES = [
    "", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth",
    "tenth", "eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth", "sixteenth",
    "seventeenth", "eighteenth", "nineteenth",
]
_ORDINAL_TENS = [
    "", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety",
]
_ORDINAL_TENS_EXACT = [
    "", "", "twentieth", "thirtieth", "fortieth", "fiftieth", "sixtieth", "seventieth",
    "eightieth", "ninetieth",
]


def roman_to_int(token: str) -> int | None:
    """Parse a strict canonical uppercase Roman numeral (1..3999), or return None."""
    if not token or not _ROMAN_VALID.match(token):
        return None
    total = 0
    prev = 0
    for ch in reversed(token):
        val = _ROMAN_VALUES[ch]
        if val < prev:
            total -= val
        else:
            total += val
            prev = val
    return total if 1 <= total <= 3999 else None


def int_to_ordinal_word(n: int) -> str:
    """Return spoken English ordinal word ('first', 'second', 'fourteenth', 'twenty-first')."""
    if 1 <= n < 20:
        return _ORDINAL_ONES[n]
    if 20 <= n < 100:
        tens, rem = divmod(n, 10)
        if rem == 0:
            return _ORDINAL_TENS_EXACT[tens]
        return f"{_ORDINAL_TENS[tens]}-{_ORDINAL_ONES[rem]}"
    if 11 <= (n % 100) <= 13:
        return f"{n}th"
    suffix = {1: "st", 2: "nd", 3: "rd"}.get(n % 10, "th")
    return f"{n}{suffix}"


# Labels that naturally introduce cardinal Roman numerals ("Part IV" -> "Part 4", "Parts I and II" -> "Parts 1 and 2")
_STRUCTURAL_LABELS = (
    r"World War|Super Bowl|"
    r"Parts?|Chapters?|Books?|Sections?|Acts?|Scenes?|Volumes?|Levels?|Phases?|Stages?|Steps?|Tiers?|"
    r"Grades?|Class|Types?|Cantos?|Sonnets?|Psalms?|Articles?|Rules?|Lessons?|Modules?|Units?|Episodes?|"
    r"Figures?|Tables?|Plates?|Appendix|Appendices|Schedules?|Exhibits?|Annex(?:es)?|Amendments?|"
    r"Protocols?|Tracks?|Discs?|Sides?|Mark|Apollo|Saturn|Gemini|Mercury|Olympiads?|Libro|Tomes?"
)
_ABBREV_LABELS = r"(?:Vol|Pt|Ch|Sec|App|Fig)\."

# Single-letter X is avoided on labels where "X" is commonly a letter/tier/category rather than 10
_NO_SINGLE_X_LABELS = frozenset({
    "grade", "grades", "class", "type", "types", "tier", "tiers",
    "schedule", "schedules", "exhibit", "exhibits", "annex", "annexes",
    "appendix", "appendices", "figure", "figures", "table", "tables",
})

# Matches a structural label followed by a Roman numeral, plus optional range ("I–IV") or list ("I and II", "I, II, and III")
_ROMAN_TOK = r"[IVXLCDM]+"
_LABEL_ROMAN_RE = re.compile(
    rf"(?<![\w'’])(?P<label>{_ABBREV_LABELS}|{_STRUCTURAL_LABELS})\s+"
    rf"(?P<seq>{_ROMAN_TOK}"
    rf"(?:"
    rf"\s*[–—-]\s*{_ROMAN_TOK}"
    rf"|(?:\s*,\s*{_ROMAN_TOK})*(?:\s*,?\s+(?:and|or|to|through)\s+{_ROMAN_TOK})"
    rf")?)"
    rf"(?![\w'’])",
    re.IGNORECASE,
)

# Standalone heading numeral: "IV." / "XII" / "IV: The Return" / "II — Rising Action"
_HEADING_STANDALONE_RE = re.compile(rf"^(?P<num>{_ROMAN_TOK})(?P<trail>[.:]?)$")
_HEADING_PREFIX_RE = re.compile(
    rf"^(?P<num>{_ROMAN_TOK})(?P<sep>(?:[:.]\s+|\s+[–—-]\s+))"
)

# Royal / noble / papal titles + 1-2 proper names + regnal Roman numeral (1..23, including "I")
_ROYAL_TITLES = (
    r"King|Queen|Emperor|Empress|Pope|Tsar|Czar|Kaiser|Sultan|Pharaoh|"
    r"Prince|Princess|Duke|Duchess|Archduke|Marquis|Viscount|Baron|Earl|Saint|St\."
)
_REGNAL_ROMAN = r"(?:XX(?:III|II|I)?|X(?:IX|IV|V?I{0,3})|IX|IV|VI{0,3}|I{1,3})"
_REGNAL_ROMAN_2_23 = r"(?:XX(?:III|II|I)?|X(?:IX|IV|V?I{0,3})|IX|IV|VI{0,3}|I{2,3})"
_TITLE_WORD = r"[A-ZÀ-ÖØ-Þ][a-zà-öø-ÿ'’-]+"

_TITLE_MONARCH_RE = re.compile(
    rf"(?<![\w'’])(?P<prefix>(?:{_ROYAL_TITLES})\s+{_TITLE_WORD}(?:\s+{_TITLE_WORD})?)\s+"
    rf"(?P<num>{_REGNAL_ROMAN})(?P<poss>['’]s)?(?![\w'’])"
)

# Well-known historical monarchs / popes / ancient rulers ("Henry VIII", "Philip II", "Ptolemy III", "Louis XIV")
_MONARCH_NAMES = (
    r"John Paul|Victor Emmanuel|"
    r"Henry|Louis|Elizabeth|Charles|George|Edward|Richard|James|William|Philip|Frederick|"
    r"Napoleon|Alexander|Nicholas|Catherine|Peter|Ivan|Ferdinand|Alfonso|Ptolemy|Darius|"
    r"Xerxes|Artaxerxes|Antiochus|Seleucus|Ramesses|Ramses|Constantine|Justinian|Pius|"
    r"Benedict|Gregory|Innocent|Urban|Clement|Sixtus|Julius|Leo|Agis|Cleomenes|Archidamus|"
    r"Battus|Arcesilaus|Necho|Nekos|Psammetichus|Amenemhet|Senwosret|Nebuchadrezzar|"
    r"Nebuchadnezzar|Cyrus|Cambyses|Thutmose|Cleopatra|Herod|Augustus|Tiberius|Claudius|"
    r"Otto|Gustavus|Christian|Haakon|Olav|Harald|Casimir|Sigismund|Suleiman|Mehmed|Murad|"
    r"Selim|Isabella|Leopold|Maximilian|Rudolf|Francis|Franz|Wilhelm|Friedrich|Ludwig|"
    r"Heinrich|Karl"
)
_KNOWN_MONARCH_RE = re.compile(
    rf"(?<![\w'’])(?P<name>{_MONARCH_NAMES})\s+"
    rf"(?P<num>{_REGNAL_ROMAN_2_23})"
    rf"(?P<poss>['’]s)?(?![\w'’])"
)

# "<ProperName> <Roman 2..23> of ..." (e.g. "Catherine II of Russia", "Nekos II of Egypt", "Amenemhet III of the Twelfth Dynasty")
_NAME_OF_STOP = frozenset({
    "the", "in", "of", "to", "for", "with", "on", "at", "by", "from", "as", "and", "or",
    "part", "parts", "chapter", "chapters", "book", "books", "section", "sections",
    "volume", "volumes", "act", "acts", "scene", "scenes", "level", "levels",
    "phase", "phases", "stage", "stages", "step", "steps", "tier", "tiers",
    "type", "grade", "class", "series", "war", "bowl", "world", "super", "mark",
    "appendix", "schedule", "exhibit", "figure", "table", "article", "protocol",
    "hospital", "mobile", "home", "emergency", "medical", "direct", "oral",
    "factor", "vitamin", "size", "model", "version", "option", "plan",
})
_NAME_OF_MONARCH_RE = re.compile(
    rf"(?<![\w'’])(?P<name>{_TITLE_WORD})\s+"
    rf"(?P<num>{_REGNAL_ROMAN_2_23})"
    rf"(?P<after>\s+of\b)"
)

# Generational suffixes after a full person name: "Davis Love III", "Michael Clark II", "Robert Griffin III"
_PERSON_FIRST_STOP = _NAME_OF_STOP | frozenset({
    "a", "an", "is", "was", "are", "were", "be", "been", "but", "if", "when", "where",
    "while", "after", "before", "during", "between", "into", "over", "under", "through",
    "about", "around", "since", "until", "without", "within", "this", "that", "these",
    "those", "there", "here", "what", "which", "who", "whose", "how", "why", "not", "all",
    "both", "each", "every", "some", "any", "many", "most", "more", "such", "other",
    "first", "second", "third", "last", "next", "new", "old", "great", "little", "big",
    "star", "rocky", "die", "toy", "final", "grand", "call", "red", "resident", "street",
    "mortal", "half", "left", "dark", "metal", "silent", "mass", "elder", "civil",
    "philosophia", "greek", "athenian", "xenophon", "continuous", "peripheral", "central",
    "intravenous", "daily", "weekly", "monthly", "slow", "rapid", "start", "place",
    "receive", "give", "remove", "check", "insert", "use", "using",
    "read", "see", "open", "close", "finish", "review", "skip", "watch", "follow",
    "recall", "remember", "compare", "consider", "discuss", "explore", "begin",
    "continue", "return", "refer", "note", "look", "try", "keep", "leave", "take", "make",
})
_MEDICAL_IV_NEXT = frozenset({
    "drip", "drips", "line", "lines", "bag", "bags", "fluid", "fluids", "tube", "tubes",
    "needle", "needles", "catheter", "catheters", "therapy", "infusion", "infusions",
    "injection", "injections", "antibiotic", "antibiotics", "saline", "access", "pump",
    "pumps", "pole", "poles", "stand", "solution", "solutions", "medication", "medications",
    "drug", "drugs", "sedation", "hydration", "iron", "vitamin", "vitamins", "user", "users",
    "use", "clinic", "bar", "lounge", "treatment", "treatments",
})
_PERSON_GEN_RE = re.compile(
    rf"(?<![\w'’])(?P<first>[A-ZÀ-ÖØ-Þ][a-zà-öø-ÿ]+)(?P<mid>(?:\s+[A-ZÀ-ÖØ-Þ]\.?)?\s+)(?P<last>{_TITLE_WORD})\s+"
    r"(?P<num>II|III|IV)(?P<poss>['’]s)?(?![\w'’])"
)


def _valid_structural_num(tok: str, label: str) -> int | None:
    if tok in _AMBIGUOUS_SINGLE:
        return None
    val = roman_to_int(tok)
    if val is None or val > 399:
        return None
    is_abbrev = label.endswith(".")
    is_cap = label[0].isupper()
    lbl_low = label.rstrip(".").lower()
    if len(tok) == 1:
        # Single-letter I/V/X require a capitalized label or explicit abbreviation ("pt. I", "vol. V")
        # so lowercase phrases like "the book I read" or "a part I liked" are never touched.
        if not (is_cap or is_abbrev):
            return None
        if tok == "X" and lbl_low in _NO_SINGLE_X_LABELS:
            return None
    return val


def _normalize_structural_seq(label: str, seq: str) -> str | None:
    # Split into tokens & separators while validating every Roman token in the sequence
    parts = re.split(r"(\s*[–—-]\s*|\s*,\s*(?:(?:and|or|to|through)\s+)?|\s+(?:and|or|to|through)\s+)", seq)
    out: list[str] = []
    for idx, part in enumerate(parts):
        if idx % 2 == 0:
            val = _valid_structural_num(part, label)
            if val is None:
                return None
            out.append(str(val))
        else:
            if any(ch in part for ch in "–—-"):
                out.append(" to ")
            else:
                out.append(part)
    return "".join(out)


def _normalize_plain(text: str, is_heading: bool, skip_keys: set[str], *, is_full_heading: bool = True) -> str:
    if not text or not any(ch in text for ch in "IVXLCDM"):
        return text

    def skipped(phrase: str) -> bool:
        return bool(skip_keys) and phrase.lower().replace("’", "'") in skip_keys

    # 1. Standalone heading numeral ("IV.", "I.", "XII: The Beginning", "II — Aftermath")
    if is_heading:
        stripped = text.strip()
        if is_full_heading:
            m = _HEADING_STANDALONE_RE.match(stripped)
            if m and not skipped(m.group("num")):
                tok = m.group("num")
                if tok not in _AMBIGUOUS_SINGLE:
                    val = roman_to_int(tok)
                    if val is not None and val <= 399:
                        return f"{val}{m.group('trail')}"
        m = _HEADING_PREFIX_RE.match(stripped)
        if m and not skipped(m.group("num")):
            tok = m.group("num")
            if tok not in _AMBIGUOUS_SINGLE:
                val = roman_to_int(tok)
                if val is not None and val <= 399:
                    lead_ws = text[:len(text) - len(text.lstrip())]
                    trail_ws = text[len(text.rstrip()):]
                    text = f"{lead_ws}{val}{m.group('sep')}{stripped[m.end():]}{trail_ws}"

    # 2. Structural labels ("Part IV", "Parts I and II", "Level I:", "World War II", "app. XIII")
    def sub_label(m: re.Match) -> str:
        full = m.group(0)
        if skipped(full):
            return full
        label, seq = m.group("label"), m.group("seq")
        if skipped(seq):
            return full
        # Guard against contraction after bare "I" ("Part I've" if somehow capitalized)
        tail = text[m.end():m.end() + 4]
        if seq == "I" and tail.startswith(("'", "’")):
            return full
        converted = _normalize_structural_seq(label, seq)
        if converted is None:
            return full
        return f"{label} {converted}"

    text = _LABEL_ROMAN_RE.sub(sub_label, text)

    # 3. Royal / papal / noble title + name + regnal numeral ("King Henry VIII", "Queen Elizabeth I", "Pope John Paul II")
    def sub_title_monarch(m: re.Match) -> str:
        full = m.group(0)
        tok = m.group("num")
        if skipped(full) or skipped(tok):
            return full
        poss = m.group("poss") or ""
        if tok == "I" and text[m.end():m.end() + 4].startswith(("'", "’")):
            return full
        val = roman_to_int(tok)
        if val is None or val > 23:
            return full
        return f"{m.group('prefix')} the {int_to_ordinal_word(val)}{poss}"

    text = _TITLE_MONARCH_RE.sub(sub_title_monarch, text)

    # 4. Known historical monarchs / popes ("Henry VIII", "Philip II", "Ptolemy III", "Louis XIV's")
    def sub_known_monarch(m: re.Match) -> str:
        full = m.group(0)
        tok = m.group("num")
        if skipped(full) or skipped(tok):
            return full
        poss = m.group("poss") or ""
        val = roman_to_int(tok)
        if val is None or val < 2 or val > 23:
            return full
        return f"{m.group('name')} the {int_to_ordinal_word(val)}{poss}"

    text = _KNOWN_MONARCH_RE.sub(sub_known_monarch, text)

    # 5. "<ProperName> <Roman 2..23> of ..." ("Catherine II of Russia", "Nekos II of Egypt", "Agis III of Sparta")
    def sub_name_of(m: re.Match) -> str:
        full = m.group(0)
        tok = m.group("num")
        if skipped(full) or skipped(tok) or m.group("name").lower() in _NAME_OF_STOP:
            return full
        val = roman_to_int(tok)
        if val is None or val < 2 or val > 23:
            return full
        return f"{m.group('name')} the {int_to_ordinal_word(val)}{m.group('after')}"

    text = _NAME_OF_MONARCH_RE.sub(sub_name_of, text)

    # 6. Generational person suffix ("Davis Love III", "Michael Clark II")
    def sub_person_gen(m: re.Match) -> str:
        full = m.group(0)
        tok = m.group("num")
        last = m.group("last")
        if (
            skipped(full)
            or skipped(f"{last} {tok}")
            or skipped(tok)
            or m.group("first").lower() in _PERSON_FIRST_STOP
            or last.lower() in _NAME_OF_STOP
        ):
            return full
        after = text[m.end():]
        # Avoid titles with colons ("Philosophia Togata II: Plato...")
        if after.startswith(":"):
            return full
        if tok == "IV":
            nxt = re.match(r"\s+([A-Za-z]+)", after)
            if nxt and nxt.group(1).lower() in _MEDICAL_IV_NEXT:
                return full
        val = roman_to_int(tok)
        if val is None:
            return full
        poss = m.group("poss") or ""
        return f"{m.group('first')}{m.group('mid')}{last} the {int_to_ordinal_word(val)}{poss}"

    text = _PERSON_GEN_RE.sub(sub_person_gen, text)
    return text


def normalize_roman_numerals(
    text: str,
    *,
    is_heading: bool = False,
    skip_keys: set[str] | None = None,
) -> str:
    """Normalize contextual Roman numerals while leaving `[word](/ph/)` inline overrides untouched."""
    if not text or not any(ch in text for ch in "IVXLCDM"):
        return text
    skips = skip_keys or set()
    if "[" not in text:
        return _normalize_plain(text, is_heading=is_heading, skip_keys=skips)
    out, last = [], 0
    for m in LINK.finditer(text):
        seg = text[last:m.start()]
        out.append(_normalize_plain(
            seg,
            is_heading=(is_heading and last == 0),
            skip_keys=skips,
            is_full_heading=False,
        ))
        out.append(m.group(0))
        last = m.end()
    out.append(_normalize_plain(text[last:], is_heading=False, skip_keys=skips))
    return "".join(out)
