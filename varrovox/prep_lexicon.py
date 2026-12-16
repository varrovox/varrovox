"""Offline SQLite IPA dictionary (WikiPron + ipa-dict) and cached MediaWiki IPA lookup.

Zero ML dependencies and zero third-party HTTP dependencies (uses stdlib `urllib.request`).
Also provides phonetic diffing/plausibility filters shared across Auto-Prep stages.
"""
from __future__ import annotations

import json
import os
import re
import sqlite3
import sys
import tempfile
import time
import unicodedata
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Callable

from .phonemes import VOWELS, exact_lexicon_key, ipa_to_misaki, normalize_lexicon_key

IPA_DICT_SOURCES: tuple[tuple[str, str, int, str, str], ...] = (
    # (source_name, lang, priority, format, url)
    (
        "wikipron_us",
        "a",
        1,
        "wikipron",
        "https://raw.githubusercontent.com/CUNY-CL/wikipron/master/data/scrape/tsv/eng_latn_us_broad.tsv",
    ),
    (
        "wikipron_uk",
        "b",
        1,
        "wikipron",
        "https://raw.githubusercontent.com/CUNY-CL/wikipron/master/data/scrape/tsv/eng_latn_uk_broad.tsv",
    ),
    (
        "ipadict_us",
        "a",
        2,
        "ipadict",
        "https://raw.githubusercontent.com/open-dict-data/ipa-dict/master/data/en_US.txt",
    ),
    (
        "ipadict_uk",
        "b",
        2,
        "ipadict",
        "https://raw.githubusercontent.com/open-dict-data/ipa-dict/master/data/en_UK.txt",
    ),
)

_WIKI_USER_AGENT = "Varrovox/1.0 (https://varrovox.com; audiobook pronunciation prep)"
_IPAC_EN_SKIP_TOKENS = frozenset({
    "", "us", "uk", "en", "pron", "also", "locally", "local", "or", "formerly",
    "usually", "commonly", "rarely", "sometimes", "archaic", "often", "informal",
    "formal", "and", ",", ";", ",_", "-", "–", "—", "!",
})
_IPAC_EN_ALT_SEPARATORS = frozenset({"or", "also", ",", ";", ",_"})
_IPAC_EN_NEXT_ALT_MARKERS = frozenset({
    "or", "also", "us", "uk", "ga", "rp", "ssb", "genam", "locally", "local",
    "formerly", "usually", "commonly", "rarely", "sometimes", "archaic", "often",
})
_IPAC_EN_RE = re.compile(r"\{\{\s*IPAc-en\s*\|([^}]+)\}\}", re.I)
_WIKI_IPA_EN_RE = re.compile(r"\{\{\s*(?:IPA-en|IPA\s*\|\s*en)\s*\|([^}]+)\}\}", re.I)
_RESPELL_RE = re.compile(r"\{\{\s*respell\s*\|([^}]+)\}\}", re.I)
_WIKT_EN_SECTION_RE = re.compile(r"==\s*English\s*==(.*?)(?:\n==[^=]|$)", re.S)
_WIKT_IPA_RE = re.compile(r"\{\{\s*IPA\s*\|\s*en\s*\|([^}]+)\}\}", re.I)
_WIKI_PARENS_SUFFIX_RE = re.compile(r"\s*\([^)]*\)\s*$")


MAX_HTTP_TEXT_BYTES = 16 * 1024 * 1024  # 16 MiB cap for dictionary/wiki text fetches


class _HTTPSOnlyRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        resolved = urllib.parse.urljoin(req.full_url, newurl)
        if urllib.parse.urlparse(resolved).scheme != "https":
            raise ValueError(f"Refusing non-HTTPS redirect: {resolved!r}")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


_HTTPS_OPENER = urllib.request.build_opener(_HTTPSOnlyRedirectHandler())


def _http_get_text(url: str, *, headers: dict[str, str] | None = None, timeout: float = 45.0) -> str:
    """Fetch a UTF-8 text resource over HTTPS using stdlib `urllib.request` with a size cap."""
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != "https":
        raise ValueError(f"Refusing non-HTTPS URL: {url!r}")
    req_headers = dict(headers or {})
    if not any(k.lower() == "user-agent" for k in req_headers):
        req_headers["User-Agent"] = _WIKI_USER_AGENT
    req = urllib.request.Request(url, headers=req_headers)
    with _HTTPS_OPENER.open(req, timeout=timeout) as resp:
        raw = resp.read(MAX_HTTP_TEXT_BYTES + 1)
        if len(raw) > MAX_HTTP_TEXT_BYTES:
            raise ValueError(f"Response from {parsed.netloc} exceeds {MAX_HTTP_TEXT_BYTES} bytes")
        charset = resp.headers.get_content_charset() or "utf-8"
    return raw.decode(charset, errors="replace")


def normalize_ipa_str(raw: str) -> str:
    """Clean raw IPA string (from dictionary or neural G2P) for storage in lexicon."""
    s = raw.strip()
    if "," in s:
        s = s.split(",", 1)[0].strip()
    if len(s) >= 2 and ((s[0] == "/" and s[-1] == "/") or (s[0] == "[" and s[-1] == "]")):
        s = s[1:-1].strip()
    return s.replace(" ", "").replace("g", "ɡ")


def _primary_stress_vowel_idx(ph: str) -> int:
    """Return 0-based vowel index carrying primary stress `ˈ`, or -1 if none."""
    v_idx = 0
    saw_primary = False
    for ch in ph:
        if ch == "ˈ":
            saw_primary = True
        elif ch in VOWELS:
            if saw_primary:
                return v_idx
            v_idx += 1
    return -1


def _phonetic_signature(ph: str) -> str:
    """Reduce a Misaki phoneme string to a coarse phonetic signature for diffing.

    Preserves stressed vowels and consonants strictly while collapsing minor allophonic
    differences that Kokoro renders near-identically (secondary stress, length marks,
    tapped r/t, cot-caught vowel variants, and unstressed schwa/ɪ/ᵊ reduction).
    """
    out: list[str] = []
    stressed_next = False
    for ch in ph.replace("ᵊ", "ə"):
        if ch in ("ˌ", "ː", " ", "ʔ"):
            continue
        if ch == "ˈ":
            stressed_next = True
            continue
        if ch in VOWELS:
            if stressed_next:
                mapped = {"æ": "a", "ɒ": "ɑ", "ɔ": "ɑ", "O": "Q", "ᵻ": "ɪ"}.get(ch, ch)
                out.append(mapped)
                stressed_next = False
            else:
                # Unstressed reduced vowels frequently vary between espeak and Wiktionary
                mapped = {"ɪ": "ə", "ᵻ": "ə", "æ": "a", "ɒ": "ɑ", "ɔ": "ɑ", "O": "Q"}.get(ch, ch)
                out.append(mapped)
        else:
            out.append("t" if ch == "ɾ" else ch)
    return "".join(out)


def _consonant_skeleton(ph: str) -> str:
    return "".join(ch for ch in _phonetic_signature(ph) if ch not in VOWELS)


def _rhotic_agnostic_consonants(ph: str) -> str:
    """Consonant skeleton ignoring rhotic `ɹ` so US and UK dialects can be cross-checked."""
    return _consonant_skeleton(ph).replace("ɹ", "")


def _stressed_vowel(ph: str) -> str:
    sig = _phonetic_signature(ph)
    idx = _primary_stress_vowel_idx(ph)
    vowels = [ch for ch in sig if ch in VOWELS]
    if 0 <= idx < len(vowels):
        return vowels[idx]
    return vowels[0] if vowels else ""


def _levenshtein(a: str, b: str) -> int:
    if a == b:
        return 0
    if not a:
        return len(b)
    if not b:
        return len(a)
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, 1):
        curr = [i]
        for j, cb in enumerate(b, 1):
            cost = 0 if ca == cb else 1
            curr.append(min(curr[j - 1] + 1, prev[j] + 1, prev[j - 1] + cost))
        prev = curr
    return prev[-1]


def meaningful_phoneme_diff(cand_ph: str, current_phs: list[str], *, strict: bool = False) -> bool:
    """Return True if `cand_ph` meaningfully differs from every current phoneme in `current_phs`."""
    if not cand_ph:
        return False
    if not current_phs:
        return True
    cand_sig = _phonetic_signature(cand_ph)
    cand_stress = _primary_stress_vowel_idx(cand_ph)
    cand_cons = _consonant_skeleton(cand_ph)
    cand_sv = _stressed_vowel(cand_ph)

    for cur in current_phs:
        if not cur or cur == "∅":
            continue
        cur_sig = _phonetic_signature(cur)
        cur_stress = _primary_stress_vowel_idx(cur)
        if cand_sig == cur_sig and (cand_stress == cur_stress or cand_stress == -1 or cur_stress == -1):
            return False
        dist = _levenshtein(cand_sig, cur_sig)
        stress_shifted = cand_stress != -1 and cur_stress != -1 and cand_stress != cur_stress
        if strict:
            # For neural G2P, require a clear difference (stress shift, different stressed vowel,
            # different consonant skeleton, or edit distance >= 2) to minimize noise.
            cur_cons = _consonant_skeleton(cur)
            cur_sv = _stressed_vowel(cur)
            if not (stress_shifted or cand_sv != cur_sv or cand_cons != cur_cons or dist >= 2):
                return False
        elif dist == 0 and not stress_shifted:
            return False
    return True


def select_best_dict_ipa(
    hits: dict[str, tuple[str, str]],
    lang: str,
    current_phs: list[str],
) -> tuple[str, str, dict[str, str]] | None:
    """Pick the best dialect IPA from `hits`, rejecting single-dialect homograph outliers.

    Example: UK WikiPron lists "Barca" as Spanish "Barça" (/bɑːsə/, consonant skeleton `bs`),
    whereas US WikiPron (/bɑɹkə/) and eSpeak (/bˈɑːkə/) both agree on `bk`. When the target
    dialect disagrees with BOTH the other dialect and eSpeak while the other dialect matches
    eSpeak's consonants, prefer the consensus dialect.
    """
    other = "a" if lang == "b" else "b"
    target_hit = hits.get(lang)
    other_hit = hits.get(other)
    if not target_hit and not other_hit:
        return None
    if not target_hit:
        assert other_hit is not None
        return other_hit[0], other_hit[1], {other: other_hit[0]}

    ipa_map = {k: v[0] for k, v in hits.items()}
    if not other_hit:
        return target_hit[0], target_hit[1], ipa_map

    target_ph = ipa_to_misaki(target_hit[0], lang)
    other_ph = ipa_to_misaki(other_hit[0], other)
    t_cons = _rhotic_agnostic_consonants(target_ph)
    o_cons = _rhotic_agnostic_consonants(other_ph)
    if t_cons and o_cons and t_cons != o_cons:
        espeak_cons = {_rhotic_agnostic_consonants(p) for p in current_phs if p and p != "∅"}
        if o_cons in espeak_cons and t_cons not in espeak_cons:
            return other_hit[0], other_hit[1], {lang: other_hit[0], other: other_hit[0]}
    return target_hit[0], target_hit[1], ipa_map


def g2p_plausible_for_word(word: str, cand_ph: str, current_phs: list[str]) -> bool:
    """Reject obvious neural G2P hallucinations (e.g., turning initial 'Adr-' into 'Eye-dr-')."""
    alpha = re.sub(r"[^A-Za-z]", "", word).lower()
    if len(alpha) < 3 or not cand_ph:
        return False
    cand_sig = _phonetic_signature(cand_ph)
    if len(cand_sig) < max(2, int(len(alpha) * 0.4)) or len(cand_sig) > int(len(alpha) * 1.8) + 2:
        return False

    # Reject ByT5 hallucinating leading /aɪ/ ("eye-") on single initial 'a' + consonant (e.g. Adrastus)
    if (
        len(alpha) >= 4
        and alpha[0] == "a"
        and alpha[1] not in "aeiouyh"
        and cand_sig.startswith("I")
    ):
        espeak_starts_i = any(_phonetic_signature(p).startswith("I") for p in current_phs if p and p != "∅")
        if not espeak_starts_i:
            return False

    # Reject extreme consonant-skeleton drift relative to eSpeak
    cand_cons = _rhotic_agnostic_consonants(cand_ph)
    valid_cur = [_rhotic_agnostic_consonants(p) for p in current_phs if p and p != "∅"]
    if cand_cons and valid_cur:
        best_dist = min(_levenshtein(cand_cons, c) for c in valid_cur)
        max_allowed = max(2, min(len(cand_cons), min(len(c) for c in valid_cur)) // 2)
        if best_dist > max_allowed:
            return False
    return True


def same_heteronym_sense(cur_ph: str, sense_ph: str) -> bool:
    """Check whether Misaki's current phonemes already match a target heteronym sense."""
    if not cur_ph or not sense_ph:
        return False
    if cur_ph == sense_ph:
        return True
    return (
        _phonetic_signature(cur_ph) == _phonetic_signature(sense_ph)
        and _primary_stress_vowel_idx(cur_ph) == _primary_stress_vowel_idx(sense_ph)
    )


def _parse_ipa_lines(lines, fmt: str) -> list[tuple[str, str]]:
    """Parse word -> IPA pairs from WikiPron TSV or ipa-dict TXT lines."""
    pairs: list[tuple[str, str]] = []
    for raw in lines:
        line = raw.strip()
        if not line or line.startswith("#") or "\t" not in line:
            continue
        word, ipa_raw = line.split("\t", 1)
        word = word.strip()
        if not word or " " in word or "\t" in word:
            continue
        ipa = normalize_ipa_str(ipa_raw.replace(" ", "") if fmt == "wikipron" else ipa_raw)
        if ipa:
            pairs.append((word, ipa))
    return pairs


def build_ipa_dict_db(
    db_path: Path,
    source_rows: list[tuple[str, str, int, list[tuple[str, str]]]],
) -> int:
    """Atomically write parsed `(source, lang, priority, [(word, ipa), ...])` into SQLite."""
    db_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".ipa_dict_", suffix=".sqlite", dir=str(db_path.parent))
    os.close(fd)
    tmp_path = Path(tmp_name)
    total = 0
    try:
        conn = sqlite3.connect(str(tmp_path))
        try:
            conn.execute("PRAGMA journal_mode=OFF")
            conn.execute("PRAGMA synchronous=OFF")
            conn.execute("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)")
            conn.execute(
                """
                CREATE TABLE entries (
                    word TEXT NOT NULL,
                    word_lower TEXT NOT NULL,
                    lang TEXT NOT NULL,
                    ipa TEXT NOT NULL,
                    priority INTEGER NOT NULL,
                    source TEXT NOT NULL,
                    PRIMARY KEY (word, lang, source)
                )
                """
            )
            for source, lang, priority, pairs in source_rows:
                batch = [
                    (w, normalize_lexicon_key(w), lang, ipa, priority, source)
                    for w, ipa in pairs
                ]
                conn.executemany(
                    "INSERT OR IGNORE INTO entries (word, word_lower, lang, ipa, priority, source) VALUES (?, ?, ?, ?, ?, ?)",
                    batch,
                )
                total += len(batch)
            conn.execute("CREATE INDEX idx_entries_lower ON entries(word_lower, lang, priority)")
            conn.execute("INSERT OR REPLACE INTO meta (key, value) VALUES ('version', '1')")
            conn.commit()
        finally:
            conn.close()
        os.replace(tmp_path, db_path)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    return total


class IPADictionary:
    """Fast SQLite-backed IPA dictionary built lazily from WikiPron + ipa-dict."""

    def __init__(self, dict_dir: Path, *, offline: bool = False, fetcher: Callable[..., str] | None = None):
        self.dict_dir = dict_dir
        self.db_path = dict_dir / "ipa_dict.sqlite"
        self.offline = offline
        self._fetcher = fetcher or _http_get_text
        self._conn: sqlite3.Connection | None = None

    def ensure_ready(self, emit: Callable[[dict], None] | None = None) -> bool:
        if self.db_path.exists():
            return True
        if self.offline:
            return False

        source_rows: list[tuple[str, str, int, list[tuple[str, str]]]] = []
        for idx, (name, lang, priority, fmt, url) in enumerate(IPA_DICT_SOURCES):
            if emit:
                emit({
                    "event": "prep_progress",
                    "pct": 10 + idx * 4,
                    "msg": f"Downloading IPA dictionary ({name})…",
                })
            try:
                text = self._fetcher(url, timeout=45.0)
                pairs = _parse_ipa_lines(text.splitlines(), fmt)
                if pairs:
                    source_rows.append((name, lang, priority, pairs))
            except Exception as ex:
                print(f"warning: failed to fetch IPA dictionary {name} ({url}): {ex}", file=sys.stderr)

        if not source_rows:
            return False
        if emit:
            emit({"event": "prep_progress", "pct": 28, "msg": "Indexing local IPA dictionary…"})
        count = build_ipa_dict_db(self.db_path, source_rows)
        print(f"prep: indexed {count} IPA dictionary entries -> {self.db_path}", file=sys.stderr)
        return True

    def _connect(self) -> sqlite3.Connection | None:
        if self._conn is not None:
            return self._conn
        if not self.db_path.exists():
            return None
        self._conn = sqlite3.connect(f"{self.db_path.resolve().as_uri()}?mode=ro", uri=True)
        return self._conn

    def lookup(self, word: str) -> dict[str, tuple[str, str]]:
        """Look up `word` across US ('a') and UK ('b') dialects. Returns {lang: (ipa, source)}."""
        conn = self._connect()
        if conn is None:
            return {}
        norm_word = exact_lexicon_key(word)
        lower_word = normalize_lexicon_key(word)
        out: dict[str, tuple[str, str]] = {}
        for lang in ("a", "b"):
            row = conn.execute(
                "SELECT ipa, source FROM entries WHERE word = ? AND lang = ? ORDER BY priority ASC LIMIT 1",
                (norm_word, lang),
            ).fetchone()
            if row is None:
                row = conn.execute(
                    "SELECT ipa, source FROM entries WHERE word_lower = ? AND lang = ? ORDER BY priority ASC LIMIT 1",
                    (lower_word, lang),
                ).fetchone()
            if row is not None:
                out[lang] = (row[0], row[1])
        return out

    def close(self):
        if self._conn is not None:
            self._conn.close()
            self._conn = None


def _norm_wiki_headword(text: str) -> str:
    """Normalize a word or Wikipedia/Wiktionary title for exact headword comparison."""
    s = _WIKI_PARENS_SUFFIX_RE.sub("", (text or "").strip())
    s = s.replace("’", "'").replace("‘", "'")
    s = (
        s.replace("Æ", "Ae")
        .replace("æ", "ae")
        .replace("Œ", "Oe")
        .replace("œ", "oe")
        .replace("ß", "ss")
    )
    s = unicodedata.normalize("NFKD", s)
    s = "".join(ch for ch in s if not unicodedata.combining(ch))
    return re.sub(r"\s+", " ", s).strip().lower()


def _wiki_title_matches_word(word: str, resolved_title: str) -> bool:
    """Return True only when a resolved Wikipedia/Wiktionary title matches `word` itself.

    Accepts case/diacritic/ligature differences and trailing disambiguation suffixes
    like `Sicyon (ancient city)`, while rejecting redirects to different words such as
    `Zancle -> Messina`, `Branchidae -> Didyma`, or `Megarians -> Megara`.
    """
    w = _norm_wiki_headword(word)
    t = _norm_wiki_headword(resolved_title)
    return bool(w) and w == t


def _extract_wiki_lead_opening(wikitext: str) -> str:
    """Scope Wikipedia lead parsing to the opening clause right around the bold headword."""
    if not wikitext:
        return ""
    for para in re.split(r"\n\s*\n", wikitext):
        # Skip infobox / table-only blocks where lines start with `|`, `!`, or `{|`
        prose_lines = [
            ln for ln in para.splitlines()
            if not ln.lstrip().startswith(("|", "!", "{|"))
        ]
        prose = "\n".join(prose_lines)
        bold_idx = prose.find("'''")
        if bold_idx >= 0:
            return prose[bold_idx : bold_idx + 500]
    return wikitext.split("\n\n", 1)[0]


def _extract_ipa_from_slash(raw: str) -> str:
    m = re.search(r"[/\[]([^/\[\]|]+)[/\]]", raw)
    return normalize_ipa_str(m.group(1)) if m else ""


def _parse_respell_template(wikitext: str) -> str:
    m = _RESPELL_RE.search(wikitext or "")
    if not m:
        return ""
    parts: list[str] = []
    for tok in m.group(1).split("|"):
        tok = tok.strip()
        if not tok or "=" in tok:
            continue
        parts.append(" " if tok in ("_", " ") else tok)
    if not parts:
        return ""
    out = ""
    for p in parts:
        if p == " ":
            out += " "
        elif out and not out.endswith(" "):
            out += "-" + p
        else:
            out += p
    return out.strip()


def _parse_ipac_en_template(wikitext: str, *, single_word: bool = True) -> tuple[dict[str, str], str]:
    """Extract English IPA (dialect map) and optional respelling from Wikipedia lead wikitext."""
    if not wikitext:
        return {}, ""
    lead = _extract_wiki_lead_opening(wikitext)
    respell = _parse_respell_template(lead)
    if single_word and " " in respell:
        respell = ""
    ipa_map: dict[str, str] = {}

    for m in _IPAC_EN_RE.finditer(lead):
        raw_params = [
            p.strip()
            for p in m.group(1).split("|")
            if p.strip() and "=" not in p
        ]
        dialect = ""
        tokens: list[str] = []
        multi_word = False
        for idx, p_clean in enumerate(raw_params):
            low = p_clean.lower()
            if low in ("us", "ga", "genam") and not tokens:
                dialect = "a"
                continue
            if low in ("uk", "rp", "ssb") and not tokens:
                dialect = "b"
                continue
            if p_clean == "_":
                if not tokens:
                    continue
                next_low = raw_params[idx + 1].lower() if idx + 1 < len(raw_params) else ""
                if next_low in _IPAC_EN_NEXT_ALT_MARKERS or next_low in _IPAC_EN_ALT_SEPARATORS:
                    break
                if single_word:
                    multi_word = True
                    break
                tokens.append(" ")
                continue
            if low in _IPAC_EN_ALT_SEPARATORS and tokens:
                break
            if low in _IPAC_EN_SKIP_TOKENS:
                continue
            if single_word and any(ch.isspace() for ch in p_clean):
                multi_word = True
                break
            tokens.append(p_clean)
        if multi_word:
            continue
        ipa = normalize_ipa_str("".join(tokens))
        if not ipa:
            continue
        if dialect:
            ipa_map.setdefault(dialect, ipa)
        else:
            ipa_map.setdefault("a", ipa)
            ipa_map.setdefault("b", ipa)
        if "a" in ipa_map and "b" in ipa_map:
            break

    if not ipa_map:
        for m in _WIKI_IPA_EN_RE.finditer(lead):
            raw_params = [p.strip() for p in m.group(1).split("|") if p.strip()]
            for p in raw_params:
                if "=" in p:
                    continue
                ipa = _extract_ipa_from_slash(p) or (
                    normalize_ipa_str(p) if re.search(r"[ˈˌəɪɛæɑɒɔʊʌʃʒθðŋɹː]", p) else ""
                )
                if ipa and not (single_word and any(ch.isspace() for ch in ipa)):
                    ipa_map.setdefault("a", ipa)
                    ipa_map.setdefault("b", ipa)
                    break
            if ipa_map:
                break

    return ipa_map, respell


def _parse_wiktionary_english_ipa(wikitext: str) -> dict[str, str]:
    """Extract English US ('a') and UK ('b') IPA from a Wiktionary page's ==English== section."""
    if not wikitext:
        return {}
    sec = _WIKT_EN_SECTION_RE.search(wikitext)
    if not sec:
        return {}
    etxt = sec.group(1)
    ipa_map: dict[str, str] = {}
    neutral = ""
    for m in _WIKT_IPA_RE.finditer(etxt):
        params = [p.strip() for p in m.group(1).split("|") if p.strip()]
        accent = ""
        ipas: list[str] = []
        for p in params:
            if "=" in p:
                k, v = p.split("=", 1)
                if k.strip().lower() in ("a", "accent"):
                    accent = v.strip().lower()
                continue
            cand = _extract_ipa_from_slash(p)
            if cand:
                ipas.append(cand)
        if not ipas:
            continue
        first_ipa = ipas[0]
        if any(tag in accent for tag in ("us", "ga", "genam", "american")):
            ipa_map.setdefault("a", first_ipa)
        elif any(tag in accent for tag in ("uk", "rp", "ssb", "british")):
            ipa_map.setdefault("b", first_ipa)
        elif not neutral:
            neutral = first_ipa
    if neutral:
        ipa_map.setdefault("a", neutral)
        ipa_map.setdefault("b", neutral)
    return ipa_map


class WikiIPALookup:
    """Batch Wikipedia + Wiktionary proper-noun IPA lookup cached in `wiki_ipa_cache.sqlite`."""

    BATCH_SIZE = 50
    MISS_TTL_SECONDS = 30 * 24 * 3600  # re-check misses after 30 days
    # Bump whenever redirect/title-matching rules tighten so stale entries auto-purge
    CACHE_VERSION = 2

    def __init__(self, db_path: Path, *, offline: bool = False, fetcher: Callable[..., str] | None = None):
        self.db_path = db_path
        self.offline = offline
        self._fetcher = fetcher or _http_get_text

    def _open_rw(self) -> sqlite3.Connection | None:
        if self.offline and not self.db_path.exists():
            return None
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        conn = sqlite3.connect(str(self.db_path), timeout=10)
        ver = int(conn.execute("PRAGMA user_version").fetchone()[0] or 0)
        if ver < self.CACHE_VERSION:
            conn.execute("DROP TABLE IF EXISTS wiki_cache")
            conn.execute(f"PRAGMA user_version = {self.CACHE_VERSION}")
        conn.execute(
            """
            CREATE TABLE IF NOT EXISTS wiki_cache (
                word_lower TEXT PRIMARY KEY,
                status TEXT NOT NULL,
                ipa_a TEXT NOT NULL DEFAULT '',
                ipa_b TEXT NOT NULL DEFAULT '',
                respell TEXT NOT NULL DEFAULT '',
                source TEXT NOT NULL DEFAULT '',
                updated_at INTEGER NOT NULL
            )
            """
        )
        conn.commit()
        return conn

    @staticmethod
    def _resolve_mediawiki_query(titles: list[str], data: dict) -> dict[str, str]:
        """Map requested titles to matching page wikitext, rejecting redirects to other words."""
        query = data.get("query") or {}
        norm_map = {
            n["from"]: n["to"]
            for n in query.get("normalized") or []
            if "from" in n and "to" in n
        }
        redir_map = {
            r["from"]: r["to"]
            for r in query.get("redirects") or []
            if "from" in r and "to" in r
        }
        by_title: dict[str, str] = {}
        for page in query.get("pages") or []:
            t = page.get("title") or ""
            revs = page.get("revisions") or []
            if not t or not revs:
                continue
            content = ((revs[0].get("slots") or {}).get("main") or {}).get("content") or ""
            if content:
                by_title[t] = content

        resolved: dict[str, str] = {}
        for orig in titles:
            cur = norm_map.get(orig, orig)
            seen: set[str] = set()
            while cur in redir_map and cur not in seen:
                seen.add(cur)
                cur = redir_map[cur]
            if cur in by_title and _wiki_title_matches_word(orig, cur):
                resolved[orig] = by_title[cur]
        return resolved

    def _fetch_mediawiki_batch(
        self,
        host: str,
        titles: list[str],
        *,
        lead_only: bool,
    ) -> dict[str, str]:
        params = {
            "action": "query",
            "titles": "|".join(titles),
            "prop": "revisions",
            "rvprop": "content",
            "rvslots": "main",
            "redirects": "1",
            "format": "json",
            "formatversion": "2",
        }
        if lead_only:
            params["rvsection"] = "0"
        url = f"https://{host}/w/api.php?{urllib.parse.urlencode(params)}"
        body = self._fetcher(url, headers={"User-Agent": _WIKI_USER_AGENT}, timeout=15.0)
        return self._resolve_mediawiki_query(titles, json.loads(body))

    def lookup_many(
        self,
        words: list[str],
        emit: Callable[[dict], None] | None = None,
    ) -> dict[str, dict[str, object]]:
        """Look up proper nouns in cache, then Wikipedia/Wiktionary in batches of 50.

        Returns `{word: {"ipa": {"a": ..., "b": ...}, "respell": ..., "source": "wikipedia"|"wiktionary"}}`.
        """
        if not words:
            return {}
        now = int(time.time())
        results: dict[str, dict[str, object]] = {}
        to_fetch: list[str] = []

        conn = self._open_rw()
        try:
            if conn is not None:
                for w in words:
                    low = normalize_lexicon_key(w)
                    row = conn.execute(
                        "SELECT status, ipa_a, ipa_b, respell, source, updated_at FROM wiki_cache WHERE word_lower = ?",
                        (low,),
                    ).fetchone()
                    if row is not None:
                        status, ipa_a, ipa_b, respell, source, updated_at = row
                        if status == "hit":
                            ipa_map = {}
                            if ipa_a:
                                ipa_map["a"] = ipa_a
                            if ipa_b:
                                ipa_map["b"] = ipa_b
                            if ipa_map:
                                results[w] = {"ipa": ipa_map, "respell": respell, "source": source or "wikipedia"}
                            continue
                        if status == "miss" and (now - int(updated_at or 0)) < self.MISS_TTL_SECONDS:
                            continue
                    to_fetch.append(w)
            else:
                to_fetch = list(words)

            if self.offline or not to_fetch:
                return results

            to_cache: list[tuple[str, str, str, str, str, str, int]] = []
            for start in range(0, len(to_fetch), self.BATCH_SIZE):
                batch = to_fetch[start : start + self.BATCH_SIZE]
                if emit:
                    emit({
                        "event": "prep_progress",
                        "pct": 24 + min(10, (start // self.BATCH_SIZE) * 4),
                        "msg": f"Checking Wikipedia & Wiktionary for {len(batch)} proper noun(s)…",
                    })
                unresolved_wikt: list[str] = []
                try:
                    wp_pages = self._fetch_mediawiki_batch("en.wikipedia.org", batch, lead_only=True)
                except Exception as ex:
                    print(f"warning: Wikipedia IPA batch lookup skipped: {ex}", file=sys.stderr)
                    # Network error — do not poison miss cache for this batch
                    continue

                for w in batch:
                    ipa_map, respell = _parse_ipac_en_template(
                        wp_pages.get(w, ""),
                        single_word=" " not in w,
                    )
                    if ipa_map:
                        results[w] = {"ipa": ipa_map, "respell": respell, "source": "wikipedia"}
                        to_cache.append((
                            normalize_lexicon_key(w),
                            "hit",
                            ipa_map.get("a", ""),
                            ipa_map.get("b", ""),
                            respell,
                            "wikipedia",
                            now,
                        ))
                    else:
                        unresolved_wikt.append(w)

                if unresolved_wikt:
                    try:
                        wt_pages = self._fetch_mediawiki_batch("en.wiktionary.org", unresolved_wikt, lead_only=False)
                    except Exception as ex:
                        print(f"warning: Wiktionary IPA batch lookup skipped: {ex}", file=sys.stderr)
                        wt_pages = None

                    if wt_pages is not None:
                        for w in unresolved_wikt:
                            ipa_map = _parse_wiktionary_english_ipa(wt_pages.get(w, ""))
                            if ipa_map:
                                results[w] = {"ipa": ipa_map, "respell": "", "source": "wiktionary"}
                                to_cache.append((
                                    normalize_lexicon_key(w),
                                    "hit",
                                    ipa_map.get("a", ""),
                                    ipa_map.get("b", ""),
                                    "",
                                    "wiktionary",
                                    now,
                                ))
                            else:
                                to_cache.append((
                                    normalize_lexicon_key(w),
                                    "miss",
                                    "",
                                    "",
                                    "",
                                    "",
                                    now,
                                ))

            if conn is not None and to_cache:
                conn.executemany(
                    """
                    INSERT OR REPLACE INTO wiki_cache
                        (word_lower, status, ipa_a, ipa_b, respell, source, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    """,
                    to_cache,
                )
                conn.commit()
        finally:
            if conn is not None:
                conn.close()
        return results
