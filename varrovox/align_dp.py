"""Pure-Python text normalization and two-pass monotone word alignment (global n-gram LIS + banded fuzzy DP)."""
from __future__ import annotations

import re
from collections import defaultdict
from dataclasses import dataclass
from difflib import SequenceMatcher
from typing import TYPE_CHECKING, Sequence

from .roman import normalize_roman_numerals, roman_to_int
from .text import clean

if TYPE_CHECKING:
    from .ctc import AudioWord

_WORD_RE = re.compile(r"[a-z0-9']+")
_ORDINAL_RE = re.compile(r"\b(\d+)(st|nd|rd|th)\b", re.I)
_NUMBER_RE = re.compile(r"\b\d+(?:,\d{3})*\b")
_STANDALONE_ROMAN_RE = re.compile(r"\b(II|III|IV|VI|VII|VIII|IX|XI|XII|XIII|XIV|XV|XVI|XVII|XVIII|XIX|XX)\b")
_ABBREVS: tuple[tuple[re.Pattern, str], ...] = (
    (re.compile(r"\bmr\.?", re.I), "mister"),
    (re.compile(r"\bmrs\.?", re.I), "missus"),
    (re.compile(r"\bms\.?", re.I), "miss"),
    (re.compile(r"\bdr\.?", re.I), "doctor"),
    (re.compile(r"\bst\.?\b", re.I), "saint"),
    (re.compile(r"\bprof\.?", re.I), "professor"),
    (re.compile(r"\bcapt\.?", re.I), "captain"),
    (re.compile(r"\bcol\.?", re.I), "colonel"),
    (re.compile(r"\bgen\.?", re.I), "general"),
    (re.compile(r"\blt\.?", re.I), "lieutenant"),
    (re.compile(r"\bsgt\.?", re.I), "sergeant"),
    (re.compile(r"&"), " and "),
)

_ONES = [
    "zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
    "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen",
    "seventeen", "eighteen", "nineteen",
]
_TENS = ["", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"]
_ORDINAL_ONES = {
    "one": "first", "two": "second", "three": "third", "five": "fifth",
    "eight": "eighth", "nine": "ninth", "twelve": "twelfth",
}


@dataclass
class BookSegment:
    chapter_idx: int
    seg_id: str | None
    kind: str
    text: str
    extra_ids: tuple[str, ...]
    spine_index: int | None
    spine_href: str
    word_start: int
    word_end: int


def _int_to_words(n: int) -> str:
    if n < 0:
        return "minus " + _int_to_words(-n)
    if n < 20:
        return _ONES[n]
    if n < 100:
        t, r = divmod(n, 10)
        return _TENS[t] + (f" {_ONES[r]}" if r else "")
    if n < 1000:
        h, r = divmod(n, 100)
        return f"{_ONES[h]} hundred" + (f" {_int_to_words(r)}" if r else "")
    if n < 1_000_000:
        th, r = divmod(n, 1000)
        return f"{_int_to_words(th)} thousand" + (f" {_int_to_words(r)}" if r else "")
    return " ".join(_ONES[int(d)] for d in str(n))


def _ordinal_to_words(n: int) -> str:
    base = _int_to_words(n)
    parts = base.split()
    last = parts[-1]
    if last in _ORDINAL_ONES:
        parts[-1] = _ORDINAL_ONES[last]
    elif last.endswith("y"):
        parts[-1] = last[:-1] + "ieth"
    else:
        parts[-1] = last + "th"
    return " ".join(parts)


def normalize_words(text: str) -> list[str]:
    """Normalize display/script or ASR text into clean spoken lowercase words for alignment."""
    s = clean(text)
    s = normalize_roman_numerals(s)
    s = _STANDALONE_ROMAN_RE.sub(lambda m: _int_to_words(roman_to_int(m.group(1)) or 0), s)
    s = s.replace("\u2019", "'").replace("\u2018", "'").replace("\u2014", " ").replace("\u2013", " ").replace("-", " ")
    for pat, repl in _ABBREVS:
        s = pat.sub(repl, s)

    def _repl_ord(m: re.Match) -> str:
        val = int(m.group(1))
        return _ordinal_to_words(val) if val <= 10_000 else m.group(0)

    def _repl_num(m: re.Match) -> str:
        raw = m.group(0).replace(",", "")
        val = int(raw)
        if 1100 <= val <= 2099 and val % 100 != 0:
            hi, lo = divmod(val, 100)
            if lo < 10:
                return f"{_int_to_words(hi)} oh {_int_to_words(lo)}"
            return f"{_int_to_words(hi)} {_int_to_words(lo)}"
        return _int_to_words(val) if val <= 999_999 else raw

    s = _ORDINAL_RE.sub(_repl_ord, s)
    s = _NUMBER_RE.sub(_repl_num, s)
    s = s.lower()

    out: list[str] = []
    for tok in _WORD_RE.findall(s):
        cleaned = tok.replace("'", "")
        if cleaned:
            out.append(cleaned)
    return out


def _weighted_lis_anchors(candidates: list[tuple[int, int, int]]) -> list[tuple[int, int]]:
    """Find maximum-weight strictly increasing subsequence of `(book_pos, audio_pos, weight)`."""
    if not candidates:
        return []
    # Sort by book_pos ascending, audio_pos descending (so equal book_pos cannot chain)
    cands = sorted(candidates, key=lambda x: (x[0], -x[1]))

    # Coordinate-compress audio_pos for O(N log N) Fenwick tree (BIT) max-prefix query
    unique_a = sorted({a for _, a, _ in cands})
    a_rank = {a: i + 1 for i, a in enumerate(unique_a)}
    m = len(unique_a)

    bit_val = [0] * (m + 1)
    bit_idx = [-1] * (m + 1)
    parent = [-1] * len(cands)
    best_total = 0
    best_end = -1

    for i, (b, a, w) in enumerate(cands):
        r = a_rank[a]
        q = r - 1
        prev_best = 0
        prev_i = -1
        while q > 0:
            if bit_val[q] > prev_best:
                prev_best = bit_val[q]
                prev_i = bit_idx[q]
            q -= q & -q

        score = prev_best + w
        parent[i] = prev_i
        if score > best_total:
            best_total = score
            best_end = i

        u = r
        while u <= m:
            if score > bit_val[u]:
                bit_val[u] = score
                bit_idx[u] = i
            u += u & -u

    chain: list[tuple[int, int]] = []
    cur = best_end
    while cur >= 0:
        chain.append((cands[cur][0], cands[cur][1]))
        cur = parent[cur]
    chain.reverse()
    return chain


def _find_ngram_anchors(
    b_words: list[str],
    a_words: list[str],
    b_off: int,
    a_off: int,
    n: int,
    max_occ: int = 2,
) -> list[tuple[int, int, int]]:
    """Find rare n-gram matches between slices `b_words` and `a_words`."""
    if len(b_words) < n or len(a_words) < n:
        return []
    b_idx: dict[tuple[str, ...], list[int]] = defaultdict(list)
    for i in range(len(b_words) - n + 1):
        gram = tuple(b_words[i : i + n])
        lst = b_idx[gram]
        if len(lst) <= max_occ:
            lst.append(i)

    a_idx: dict[tuple[str, ...], list[int]] = defaultdict(list)
    for j in range(len(a_words) - n + 1):
        gram = tuple(a_words[j : j + n])
        if gram not in b_idx or len(b_idx[gram]) > max_occ:
            continue
        lst = a_idx[gram]
        if len(lst) <= max_occ:
            lst.append(j)

    cands: list[tuple[int, int, int]] = []
    weight = n * n
    for gram, a_positions in a_idx.items():
        if len(a_positions) > max_occ:
            continue
        for bp in b_idx[gram]:
            for ap in a_positions:
                cands.append((b_off + bp, a_off + ap, weight))
    return cands


def _prune_isolated_anchors(
    anchors: list[tuple[int, int]],
    *,
    max_neighbor_dist: int = 250,
) -> list[tuple[int, int]]:
    """Remove isolated stray false-positive anchors that lack a rate-consistent neighbor."""
    if len(anchors) <= 2:
        return anchors
    kept: list[tuple[int, int]] = []
    n = len(anchors)
    for i, (b, a) in enumerate(anchors):
        supported = False
        for j in (i - 1, i + 1):
            if 0 <= j < n:
                db = abs(anchors[j][0] - b)
                da = abs(anchors[j][1] - a)
                if db <= max_neighbor_dist and da <= max_neighbor_dist:
                    if db == 0 or da == 0:
                        continue
                    if 0.35 <= (da / db) <= 2.8:
                        supported = True
                        break
        if supported:
            kept.append((b, a))
    return kept


def _global_anchors(book_strs: list[str], audio_strs: list[str]) -> list[tuple[int, int]]:
    """Pass 1: Global n-gram anchoring + recursive gap refinement with shorter n-grams."""
    cands: list[tuple[int, int, int]] = []
    cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=5, max_occ=2))
    cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=4, max_occ=1))
    if len(cands) < 10:
        cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=3, max_occ=2))
    if len(cands) < 4:
        cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=2, max_occ=1))

    best_w: dict[tuple[int, int], int] = {}
    for b, a, w in cands:
        key = (b, a)
        if w > best_w.get(key, 0):
            best_w[key] = w
    deduped = [(b, a, w) for (b, a), w in best_w.items()]

    anchors = _weighted_lis_anchors(deduped)
    if len(anchors) >= 6:
        anchors = _prune_isolated_anchors(anchors)

    for gram_n in (3, 2):
        refined: list[tuple[int, int]] = []
        bounds = [(0, 0)] + anchors + [(len(book_strs), len(audio_strs))]
        for idx in range(len(bounds) - 1):
            b1, a1 = bounds[idx]
            b2, a2 = bounds[idx + 1]
            if idx > 0:
                refined.append((b1, a1))
            db, da = b2 - b1, a2 - a1
            if db >= gram_n + 2 and da >= gram_n + 2 and (db > 20 or da > 20):
                if (db > 400 and da < 15) or (da > 400 and db < 15):
                    continue
                sub_b_start = b1 + 1 if idx > 0 else 0
                sub_a_start = a1 + 1 if idx > 0 else 0
                if b2 - sub_b_start < gram_n or a2 - sub_a_start < gram_n:
                    continue
                sub_cands = _find_ngram_anchors(
                    book_strs[sub_b_start:b2],
                    audio_strs[sub_a_start:a2],
                    sub_b_start,
                    sub_a_start,
                    n=gram_n,
                    max_occ=1,
                )
                if sub_cands:
                    refined.extend(_weighted_lis_anchors(sub_cands))
        anchors = refined

    return anchors


def _word_similarity(bw: str, aw: str) -> float:
    if bw == aw:
        return 1.0
    if not bw or not aw:
        return 0.0
    la, lb = len(bw), len(aw)
    if abs(la - lb) > max(la, lb) * 0.6 + 1:
        return 0.0
    if bw[0] != aw[0] and max(la, lb) <= 3:
        return 0.0
    return SequenceMatcher(None, bw, aw).ratio()


_MAX_DP_GAP = 400


def _align_gap_dp(
    b_slice: list[str],
    a_slice: list[str],
    b_off: int,
    a_off: int,
) -> list[tuple[int, int, int]]:
    """Banded fuzzy DP aligning `b_slice` to `a_slice`.

    Returns list of `(book_idx, audio_start_idx, audio_end_idx_inclusive)`.
    Handles 1:1 fuzzy proper-noun matches AND 1:2 / 2:1 compound word splits (`someone` <-> `some one`).
    """
    m, n = len(b_slice), len(a_slice)
    if m == 0 or n == 0:
        return []
    # Guard against huge skipped sections (e.g. unread 400-word Dramatis Personae vs 2 stray words)
    if m > 120 and n < max(6, m // 8):
        return []
    if n > 120 and m < max(6, n // 8):
        return []
    if m > _MAX_DP_GAP or n > _MAX_DP_GAP:
        return []

    NEG = -1e9
    dp = [[NEG] * (n + 1) for _ in range(m + 1)]
    bt = [[0] * (n + 1) for _ in range(m + 1)]
    # Backtrace codes: 1=diag(1,1), 2=up(skip b), 3=left(skip a), 4=1b:2a, 5=2b:1a
    dp[0][0] = 0.0
    gap_pen = -0.55

    for i in range(1, m + 1):
        dp[i][0] = dp[i - 1][0] + gap_pen
        bt[i][0] = 2
    for j in range(1, n + 1):
        dp[0][j] = dp[0][j - 1] + gap_pen
        bt[0][j] = 3

    band = max(40, abs(m - n) + 30) if m * n > 60_000 else (max(m, n) + 1)

    ratio = n / float(m)
    for i in range(1, m + 1):
        center = int(round(i * ratio))
        j_lo = max(1, center - band)
        j_hi = min(n, center + band)
        bw = b_slice[i - 1]
        for j in range(j_lo, j_hi + 1):
            aw = a_slice[j - 1]
            sim = _word_similarity(bw, aw)
            sub_score = 2.2 if sim == 1.0 else (2.0 * sim if sim >= 0.58 else -0.8)
            best = dp[i - 1][j - 1] + sub_score
            move = 1

            up = dp[i - 1][j] + gap_pen
            if up > best:
                best = up
                move = 2

            left = dp[i][j - 1] + gap_pen
            if left > best:
                best = left
                move = 3

            # 1 book word <-> 2 audio words (e.g. "someone" <-> "some one")
            if j >= 2:
                sim12 = _word_similarity(bw, a_slice[j - 2] + aw)
                if sim12 >= 0.78:
                    cand = dp[i - 1][j - 2] + 2.0 * sim12
                    if cand > best:
                        best = cand
                        move = 4

            # 2 book words <-> 1 audio word (e.g. "under decks" <-> "underdecks")
            if i >= 2:
                sim21 = _word_similarity(b_slice[i - 2] + bw, aw)
                if sim21 >= 0.78:
                    cand = dp[i - 2][j - 1] + 2.0 * sim21
                    if cand > best:
                        best = cand
                        move = 5

            dp[i][j] = best
            bt[i][j] = move

    matches: list[tuple[int, int, int]] = []
    i, j = m, n
    while i > 0 and j > 0:
        move = bt[i][j]
        if move == 1:
            if _word_similarity(b_slice[i - 1], a_slice[j - 1]) >= 0.58:
                matches.append((b_off + i - 1, a_off + j - 1, a_off + j - 1))
            i -= 1
            j -= 1
        elif move == 4:
            matches.append((b_off + i - 1, a_off + j - 2, a_off + j - 1))
            i -= 1
            j -= 2
        elif move == 5:
            matches.append((b_off + i - 1, a_off + j - 1, a_off + j - 1))
            matches.append((b_off + i - 2, a_off + j - 1, a_off + j - 1))
            i -= 2
            j -= 1
        elif move == 2:
            i -= 1
        else:
            j -= 1

    matches.reverse()
    return matches


def align_words(book_words: list[str], audio_words: Sequence[AudioWord]) -> dict[int, tuple[int, int]]:
    """Map `book_word_idx -> (global_start_ms, global_end_ms)` for all matched book words."""
    if not book_words or not audio_words:
        return {}

    audio_strs = [aw.word for aw in audio_words]
    anchors = _global_anchors(book_words, audio_strs)
    word_times: dict[int, tuple[int, int]] = {}

    if not anchors:
        for bi, a0, a1 in _align_gap_dp(book_words, audio_strs, 0, 0):
            word_times[bi] = (audio_words[a0].start_ms, audio_words[a1].end_ms)
        return word_times

    for bp, ap in anchors:
        word_times[bp] = (audio_words[ap].start_ms, audio_words[ap].end_ms)

    n_b, n_a = len(book_words), len(audio_strs)
    b0, a0 = anchors[0]
    lead_b = max(0, b0 - 60)
    lead_a = max(0, a0 - 80)
    for bi, ai0, ai1 in _align_gap_dp(book_words[lead_b:b0], audio_strs[lead_a:a0], lead_b, lead_a):
        word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    for idx in range(len(anchors) - 1):
        b1, a1 = anchors[idx]
        b2, a2 = anchors[idx + 1]
        sb, sa = b1 + 1, a1 + 1
        if sb < b2 and sa < a2:
            for bi, ai0, ai1 in _align_gap_dp(book_words[sb:b2], audio_strs[sa:a2], sb, sa):
                word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    bl, al = anchors[-1]
    tail_b_end = min(n_b, bl + 1 + 60)
    tail_a_end = min(n_a, al + 1 + 80)
    if bl + 1 < tail_b_end and al + 1 < tail_a_end:
        for bi, ai0, ai1 in _align_gap_dp(
            book_words[bl + 1 : tail_b_end], audio_strs[al + 1 : tail_a_end], bl + 1, al + 1
        ):
            word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    return word_times
