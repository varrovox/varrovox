"""Forced alignment of existing human-narrated audiobooks with extracted EPUBs.

Produces the exact same `out/audio/<stem>.m4a` + `out/alignment.json` contract as `varrovox/render.py`,
so paired audiobooks work seamlessly in the synced `foliate-js` reader, offline PWA cache,
and Readaloud EPUB3 (`varrovox/readaloud.py`) / M4B (`varrovox/package.py`) exports.

Pipeline:
1. Probe & naturally order input audio tracks (`audiobook.py`), building a unified timeline.
2. Run fast encoder-only CTC acoustic recognition (`facebook/wav2vec2-base-960h` by default,
   using PyTorch CUDA / Intel XPU / Apple MPS / CPU via `detect_device()`) over overlapping
   30-second windows -> seamless 20 ms frame-level word timestamps (cached on disk for instant
   re-alignment).
3. Two-pass monotone alignment against DOM-segmented EPUB text (`segments.json` + `script/*.md`):
   - Pass 1: Rare n-gram global anchoring with Weighted LIS + local rate-corridor filtering
     (robust to Audible intros, skipped Dramatis Personae / part dividers, and misaligned tracks).
   - Pass 2: Recursive local anchoring + banded fuzzy DP word alignment (handling proper nouns,
     hyphens, contractions, and 1-to-2 word splits) -> monotonic sentence timestamps.
4. Slice or losslessly remux (`-c:a copy` for 1:1 AAC tracks) per-EPUB-chapter `.m4a` files into
   `out/audio/<stem>.m4a` and atomically write `out/alignment.json`.
"""
from __future__ import annotations

import bisect
import gc
import hashlib
import inspect
import json
import os
import queue
import re
import shutil
import tempfile
import threading
import time
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from difflib import SequenceMatcher
from pathlib import Path
from typing import Callable

import numpy as np

from .audiobook import (
    AudiobookProbe,
    AudioTrack,
    _parallel_workers,
    decode_audio_16k_mono,
    extract_cover,
    iter_audio_16k_mono_window_batches,
    materialize_timeline_span_m4a,
    probe_audiobook,
)
from .book import Book, env_get
from .epub import extract as extract_epub, toml_str
from .roman import normalize_roman_numerals
from .text import clean, parse_script_blocks
from .tts import detect_device

DEFAULT_CTC_MODEL = "facebook/wav2vec2-base-960h"
TRANSCRIPT_CACHE_VERSION = 2
TRANSCRIPT_CACHE_SAVE_EVERY_TRACKS = 8
TRANSCRIPT_CACHE_SAVE_INTERVAL_S = 30.0
ASR_SR = 16000
CTC_FRAME_SAMPLES = 320  # Wav2Vec2 CNN stride = 320 samples = 20 ms at 16 kHz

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
    from .roman import roman_to_int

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


@dataclass(frozen=True)
class AudioWord:
    word: str
    start_ms: int
    end_ms: int
    track_idx: int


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


@dataclass(frozen=True)
class BookWord:
    word: str
    chapter_idx: int
    seg_idx: int


# ---------------------------------------------------------------------------
# Fast CTC Acoustic Word Timestamp Extractor (Wav2Vec2ForCTC)
# ---------------------------------------------------------------------------

def _decode_ctc_frames_to_words(
    pred_ids: np.ndarray,
    *,
    blank_id: int,
    delim_id: int,
    id_to_char: dict[int, str],
    duration_ms: int,
    timeline_offset_ms: int,
    track_idx: int,
    max_blank_gap_ms: int = 260,
) -> list[AudioWord]:
    """Convert frame-level CTC argmax IDs into global-timeline `AudioWord` spans (~20 ms precision)."""
    n_frames = len(pred_ids)
    if n_frames == 0 or duration_ms <= 0:
        return []
    ms_per_frame = duration_ms / float(n_frames)
    max_blank_frames = max(2, int(round(max_blank_gap_ms / ms_per_frame)))

    words: list[AudioWord] = []
    cur_chars: list[str] = []
    word_start_f = -1
    word_end_f = -1
    prev_id = -1
    blank_run = 0

    def flush():
        nonlocal cur_chars, word_start_f, word_end_f
        if not cur_chars or word_start_f < 0:
            cur_chars = []
            word_start_f = -1
            word_end_f = -1
            return
        raw = "".join(cur_chars).lower().replace("'", "")
        if raw:
            s_ms = timeline_offset_ms + round(word_start_f * ms_per_frame)
            e_ms = timeline_offset_ms + round((word_end_f + 1) * ms_per_frame)
            if e_ms <= s_ms:
                e_ms = s_ms + 20
            words.append(AudioWord(word=raw, start_ms=s_ms, end_ms=e_ms, track_idx=track_idx))
        cur_chars = []
        word_start_f = -1
        word_end_f = -1

    for f_idx, raw_tok in enumerate(pred_ids.tolist()):
        tok = int(raw_tok)
        if tok == blank_id:
            blank_run += 1
            if cur_chars and blank_run >= max_blank_frames:
                # Never glue stray vocal/music noise across a long silence onto the next real word
                flush()
            prev_id = blank_id
            continue
        blank_run = 0
        if tok == delim_id:
            flush()
            prev_id = delim_id
            continue
        ch = id_to_char.get(tok, "")
        if not ch:
            prev_id = tok
            continue
        if tok != prev_id:
            if word_start_f < 0:
                word_start_f = f_idx
            cur_chars.append(ch)
        if word_start_f >= 0:
            word_end_f = f_idx
        prev_id = tok

    flush()
    return words


def _empty_device_cache(dev: str):
    try:
        import torch
        if dev == "cuda" and torch.cuda.is_available():
            torch.cuda.empty_cache()
        elif dev == "mps" and hasattr(torch, "mps"):
            torch.mps.empty_cache()
        elif dev == "xpu" and hasattr(torch, "xpu") and torch.xpu.is_available():
            torch.xpu.empty_cache()
    except Exception:
        pass


class CTCTranscriber:
    """Encoder-only CTC transcriber using `transformers.Wav2Vec2ForCTC` (~200x RT on MPS/GPU)."""

    def __init__(self, model_id: str = DEFAULT_CTC_MODEL, device: str | None = None, batch_size: int | None = None):
        self.model_id = model_id
        self.device = detect_device(device)
        if batch_size is None:
            env_bs = env_get("ALIGN_BATCH_SIZE", "").strip()
            if env_bs.isdigit() and int(env_bs) > 0:
                batch_size = int(env_bs)
            elif self.device == "cuda":
                batch_size = 12
            elif self.device == "mps":
                batch_size = 8
            else:
                # Safe < 1 GB VRAM on 4 GB Intel Arc A310 LP (xpu) and steady RAM on CPU
                batch_size = 4
        self.batch_size = max(1, int(batch_size))
        self.processor = None
        self.model = None
        self.dtype = None
        self.blank_id = 0
        self.delim_id = 4
        self.id_to_char: dict[int, str] = {}

    def load(self):
        if self.model is not None:
            return
        import torch
        from transformers import Wav2Vec2ForCTC, Wav2Vec2Processor

        self.dtype = torch.float16 if self.device in ("cuda", "mps", "xpu") else torch.float32
        try:
            self.processor = Wav2Vec2Processor.from_pretrained(self.model_id, local_files_only=True)
            self.model = Wav2Vec2ForCTC.from_pretrained(
                self.model_id, dtype=self.dtype, local_files_only=True
            ).to(self.device)
        except OSError:
            self.processor = Wav2Vec2Processor.from_pretrained(self.model_id)
            self.model = Wav2Vec2ForCTC.from_pretrained(self.model_id, dtype=self.dtype).to(self.device)
        self.model.eval()

        tok = self.processor.tokenizer
        self.blank_id = int(tok.pad_token_id if tok.pad_token_id is not None else 0)
        self.delim_id = int(tok.word_delimiter_token_id if tok.word_delimiter_token_id is not None else 4)
        vocab = tok.get_vocab()
        self.id_to_char = {}
        specials = {self.blank_id, self.delim_id}
        for attr in ("bos_token_id", "eos_token_id", "unk_token_id"):
            val = getattr(tok, attr, None)
            if val is not None:
                specials.add(int(val))
        for token_str, tid in vocab.items():
            if tid in specials:
                continue
            if len(token_str) == 1 and (token_str.isalpha() or token_str == "'"):
                self.id_to_char[int(tid)] = token_str

    def unload(self):
        if self.model is None:
            return
        dev = self.device
        self.model = None
        self.processor = None
        gc.collect()
        _empty_device_cache(dev)

    def transcribe_track(
        self,
        track: AudioTrack,
        track_idx: int,
        *,
        core_sec: float = 26.0,
        margin_sec: float = 2.0,
        on_progress: Callable[[float], None] | None = None,
    ) -> list[AudioWord]:
        """Stream-decode one audio track with overlapping context margins -> seamless frame-level words."""
        import torch

        self.load()
        core_n = int(round(core_sec * ASR_SR))
        margin_n = int(round(margin_sec * ASR_SR))
        expected_samples = round(track.duration_ms * ASR_SR / 1000.0) if track.duration_ms > 0 else 0

        stitched_ids: list[np.ndarray] = []
        total_samples = 0
        batch_num = 0
        last_prog_frac = -1.0
        last_prog_t = 0.0

        # Overlap ffmpeg PCM decoding + CPU feature normalization with GPU inference
        # using a tiny bounded prefetch queue (~2 batches ≈ 30-40 MB RAM).
        prefetch_q: queue.Queue[tuple] = queue.Queue(maxsize=2)
        stop_ev = threading.Event()

        def _put_item(item: tuple) -> bool:
            while not stop_ev.is_set():
                try:
                    prefetch_q.put(item, timeout=0.1)
                    return True
                except queue.Full:
                    continue
            return False

        def _producer():
            gen = iter_audio_16k_mono_window_batches(
                track.path,
                core_samples=core_n,
                margin_samples=margin_n,
                batch_size=self.batch_size,
                sample_rate=ASR_SR,
            )
            try:
                for batch, processed_samples, final_total in gen:
                    if stop_ev.is_set():
                        return
                    arrays = [w[0] for w in batch]
                    meta = [(w[1], w[2], w[3]) for w in batch]
                    enc = self.processor(
                        arrays,
                        sampling_rate=ASR_SR,
                        return_tensors="pt",
                        padding=True,
                    )
                    del arrays, batch
                    if not _put_item(("batch", enc.input_values, meta, processed_samples, final_total)):
                        return
                _put_item(("done",))
            except BaseException as exc:
                _put_item(("error", exc))
            finally:
                try:
                    gen.close()
                except Exception:
                    pass

        producer = threading.Thread(target=_producer, name="varrovox-align-prefetch", daemon=True)
        producer.start()

        try:
            with torch.no_grad():
                while True:
                    item = prefetch_q.get()
                    kind = item[0]
                    if kind == "done":
                        break
                    if kind == "error":
                        raise item[1]
                    _, input_values, meta, processed_samples, final_total = item
                    inp = input_values.to(self.device, dtype=self.dtype)
                    del input_values
                    logits = self.model(inp).logits
                    preds = torch.argmax(logits, dim=-1).cpu().numpy()
                    del inp, logits

                    for b_idx, (left_s, right_s, raw_len) in enumerate(meta):
                        valid_frames = int(self.model._get_feat_extract_output_lengths(raw_len))
                        valid_frames = min(valid_frames, preds.shape[1])
                        if valid_frames <= 0:
                            continue
                        left_f = round(left_s / CTC_FRAME_SAMPLES) if left_s > 0 else 0
                        right_f = round(right_s / CTC_FRAME_SAMPLES) if right_s > 0 else 0
                        end_f = max(left_f, valid_frames - right_f)
                        if end_f > left_f:
                            stitched_ids.append(preds[b_idx, left_f:end_f].astype(np.int32, copy=True))
                    del preds

                    batch_num += 1
                    total_samples = final_total if final_total is not None else processed_samples
                    if self.device in ("cuda", "mps", "xpu") and batch_num % 8 == 0:
                        _empty_device_cache(self.device)

                    if on_progress is not None and expected_samples > 0:
                        frac = min(0.99, processed_samples / float(expected_samples))
                        now = time.monotonic()
                        if frac - last_prog_frac >= 0.02 or (now - last_prog_t >= 1.5 and frac > last_prog_frac):
                            last_prog_frac = frac
                            last_prog_t = now
                            on_progress(frac)
        finally:
            stop_ev.set()
            while True:
                try:
                    prefetch_q.get_nowait()
                except queue.Empty:
                    break
            producer.join(timeout=5.0)
            if self.device in ("cuda", "mps", "xpu"):
                _empty_device_cache(self.device)

        if not stitched_ids:
            return []
        all_frames = np.concatenate(stitched_ids)
        dur_ms = track.duration_ms or round(total_samples * 1000 / ASR_SR)
        return _decode_ctc_frames_to_words(
            all_frames,
            blank_id=self.blank_id,
            delim_id=self.delim_id,
            id_to_char=self.id_to_char,
            duration_ms=dur_ms,
            timeline_offset_ms=track.timeline_start_ms,
            track_idx=track_idx,
        )


# ---------------------------------------------------------------------------
# Transcript Disk Cache (instant re-alignment + resumable transcription)
# ---------------------------------------------------------------------------

def _transcript_fingerprint(probe: AudiobookProbe, model_id: str) -> str:
    h = hashlib.sha1()
    h.update(model_id.encode("utf-8"))
    for tr in probe.tracks:
        st = tr.path.stat()
        h.update(f"|{tr.path.name}:{st.st_size}:{tr.duration_ms}".encode("utf-8"))
    return h.hexdigest()[:16]


def _load_cached_transcript(cache_path: Path, fingerprint: str) -> dict[int, list[AudioWord]]:
    if not cache_path.exists():
        return {}
    try:
        doc = json.loads(cache_path.read_text(encoding="utf-8"))
        if doc.get("version") != TRANSCRIPT_CACHE_VERSION or doc.get("fingerprint") != fingerprint:
            return {}
        out: dict[int, list[AudioWord]] = {}
        for k, raw_words in (doc.get("tracks") or {}).items():
            ti = int(k)
            out[ti] = [AudioWord(w[0], int(w[1]), int(w[2]), ti) for w in raw_words]
        return out
    except Exception:
        return {}


def _save_cached_transcript(cache_path: Path, fingerprint: str, model_id: str, by_track: dict[int, list[AudioWord]]):
    cache_path.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "version": TRANSCRIPT_CACHE_VERSION,
        "fingerprint": fingerprint,
        "model": model_id,
        "tracks": {
            str(ti): [[w.word, w.start_ms, w.end_ms] for w in words]
            for ti, words in sorted(by_track.items())
        },
    }
    fd, tmp_name = tempfile.mkstemp(dir=cache_path.parent, suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(payload, f, ensure_ascii=False, separators=(",", ":"))
        os.replace(tmp_name, cache_path)
    except Exception:
        Path(tmp_name).unlink(missing_ok=True)
        raise


# ---------------------------------------------------------------------------
# Two-Pass Global Anchor + Banded Fuzzy DP Alignment
# ---------------------------------------------------------------------------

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
        # Query strictly less than r: [1 .. r-1]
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

        # Update BIT at r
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
        gram = tuple(b_words[i:i + n])
        lst = b_idx[gram]
        if len(lst) <= max_occ:
            lst.append(i)

    a_idx: dict[tuple[str, ...], list[int]] = defaultdict(list)
    for j in range(len(a_words) - n + 1):
        gram = tuple(a_words[j:j + n])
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
        b_positions = b_idx[gram]
        for bp in b_positions:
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
                    ratio = da / db
                    if 0.35 <= ratio <= 2.8:
                        supported = True
                        break
        if supported:
            kept.append((b, a))
    return kept


def _global_anchors(book_strs: list[str], audio_strs: list[str]) -> list[tuple[int, int]]:
    """Pass 1: Global n-gram anchoring + recursive gap refinement with shorter n-grams."""
    cands: list[tuple[int, int, int]] = []
    # Use 5-grams and unique 4-grams globally for dense, high-precision skeleton
    cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=5, max_occ=2))
    cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=4, max_occ=1))
    if len(cands) < 10:
        # Short test books / tiny snippets: allow 3-grams and 2-grams globally
        cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=3, max_occ=2))
    if len(cands) < 4:
        cands.extend(_find_ngram_anchors(book_strs, audio_strs, 0, 0, n=2, max_occ=1))

    # Deduplicate same (b, a) keeping highest weight
    best_w: dict[tuple[int, int], int] = {}
    for b, a, w in cands:
        key = (b, a)
        if w > best_w.get(key, 0):
            best_w[key] = w
    deduped = [(b, a, w) for (b, a), w in best_w.items()]

    anchors = _weighted_lis_anchors(deduped)
    if len(anchors) >= 6:
        anchors = _prune_isolated_anchors(anchors)

    # Recursive gap refinement with 3-grams, then 2-grams inside every anchor interval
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
                # Skip clearly skipped huge gaps (>8x mismatch when large)
                if db > 400 and da < 15:
                    continue
                if da > 400 and db < 15:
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
                    sub_chain = _weighted_lis_anchors(sub_cands)
                    refined.extend(sub_chain)
        anchors = refined

    return anchors


def _word_similarity(bw: str, aw: str) -> float:
    if bw == aw:
        return 1.0
    if not bw or not aw:
        return 0.0
    # Quick length-difference short-circuit before SequenceMatcher
    la, lb = len(bw), len(aw)
    if abs(la - lb) > max(la, lb) * 0.6 + 1:
        return 0.0
    if bw[0] != aw[0] and max(la, lb) <= 3:
        return 0.0
    return SequenceMatcher(None, bw, aw).ratio()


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
    if m > 400 or n > 400:
        # Huge unanchored gap (e.g. unread epilogue/appendix or different edition passage):
        # avoid quadratic DP allocation; global + recursive n-gram anchoring handles real prose.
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

    ratio = n / float(m) if m else 1.0
    for i in range(1, m + 1):
        center = int(round(i * ratio))
        j_lo = max(1, center - band)
        j_hi = min(n, center + band)
        bw = b_slice[i - 1]
        for j in range(j_lo, j_hi + 1):
            aw = a_slice[j - 1]
            sim = _word_similarity(bw, aw)
            sub_score = (2.2 if sim == 1.0 else (2.0 * sim if sim >= 0.58 else -0.8))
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
                joined_a = a_slice[j - 2] + aw
                sim12 = _word_similarity(bw, joined_a)
                if sim12 >= 0.78:
                    cand = dp[i - 1][j - 2] + 2.0 * sim12
                    if cand > best:
                        best = cand
                        move = 4

            # 2 book words <-> 1 audio word (e.g. "under decks" <-> "underdecks")
            if i >= 2:
                joined_b = b_slice[i - 2] + bw
                sim21 = _word_similarity(joined_b, aw)
                if sim21 >= 0.78:
                    cand = dp[i - 2][j - 1] + 2.0 * sim21
                    if cand > best:
                        best = cand
                        move = 5

            dp[i][j] = best
            bt[i][j] = move

    # Backtrace
    matches: list[tuple[int, int, int]] = []
    i, j = m, n
    while i > 0 and j > 0:
        move = bt[i][j]
        if move == 1:
            sim = _word_similarity(b_slice[i - 1], a_slice[j - 1])
            if sim >= 0.58:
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


def align_words(book_words: list[BookWord], audio_words: list[AudioWord]) -> dict[int, tuple[int, int]]:
    """Map `book_word_idx -> (global_start_ms, global_end_ms)` for all matched book words."""
    if not book_words or not audio_words:
        return {}

    book_strs = [bw.word for bw in book_words]
    audio_strs = [aw.word for aw in audio_words]

    anchors = _global_anchors(book_strs, audio_strs)
    word_times: dict[int, tuple[int, int]] = {}

    if not anchors:
        # Fallback for very short books where no repeated n-gram formed
        if len(book_strs) <= 600 and len(audio_strs) <= 600:
            for bi, a0, a1 in _align_gap_dp(book_strs, audio_strs, 0, 0):
                word_times[bi] = (audio_words[a0].start_ms, audio_words[a1].end_ms)
        return word_times

    # Lock every confirmed anchor point (and contiguous matching run starting at each anchor)
    for bp, ap in anchors:
        word_times[bp] = (audio_words[ap].start_ms, audio_words[ap].end_ms)

    # Align leading window before first anchor, interior gaps, and trailing window after last anchor
    n_b, n_a = len(book_strs), len(audio_strs)
    b0, a0 = anchors[0]
    lead_b = max(0, b0 - 60)
    lead_a = max(0, a0 - 80)
    for bi, ai0, ai1 in _align_gap_dp(book_strs[lead_b:b0], audio_strs[lead_a:a0], lead_b, lead_a):
        word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    for idx in range(len(anchors) - 1):
        b1, a1 = anchors[idx]
        b2, a2 = anchors[idx + 1]
        sb, sa = b1 + 1, a1 + 1
        if sb < b2 and sa < a2:
            for bi, ai0, ai1 in _align_gap_dp(book_strs[sb:b2], audio_strs[sa:a2], sb, sa):
                word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    bl, al = anchors[-1]
    tail_b_end = min(n_b, bl + 1 + 60)
    tail_a_end = min(n_a, al + 1 + 80)
    if bl + 1 < tail_b_end and al + 1 < tail_a_end:
        for bi, ai0, ai1 in _align_gap_dp(
            book_strs[bl + 1:tail_b_end], audio_strs[al + 1:tail_a_end], bl + 1, al + 1
        ):
            word_times[bi] = (audio_words[ai0].start_ms, audio_words[ai1].end_ms)

    return word_times


# ---------------------------------------------------------------------------
# Book Segment Extraction, Sentence Timing & Chapter Audio Materialization
# ---------------------------------------------------------------------------

def _load_book_segments(book: Book) -> tuple[list[BookSegment], list[BookWord]]:
    """Extract ordered DOM-anchored segments and normalized words from `book.chapters` + `script/*.md`."""
    seg_index: dict[str, dict] = {}
    if book.segments_path.exists():
        data = json.loads(book.segments_path.read_text(encoding="utf-8"))
        seg_index = {s["id"]: s for s in data.get("segments", []) if s.get("id")}

    segments: list[BookSegment] = []
    words: list[BookWord] = []

    for ch_idx, ch in enumerate(book.chapters):
        script_path = book.script(ch)
        if not script_path.exists():
            continue
        blocks = parse_script_blocks(script_path.read_text(encoding="utf-8"))
        for blk in blocks:
            if blk.kind == "section":
                continue
            for ln in blk.lines:
                w_start = len(words)
                seg_idx = len(segments)
                norm = normalize_words(ln.text)
                for w in norm:
                    words.append(BookWord(word=w, chapter_idx=ch_idx, seg_idx=seg_idx))
                meta = seg_index.get(ln.seg_id) if ln.seg_id else None
                segments.append(BookSegment(
                    chapter_idx=ch_idx,
                    seg_id=ln.seg_id,
                    kind=blk.kind,
                    text=ln.text,
                    extra_ids=ln.extra_ids,
                    spine_index=meta["spine_index"] if meta else None,
                    spine_href=meta["spine_href"] if meta else "",
                    word_start=w_start,
                    word_end=len(words),
                ))

    return segments, words


@dataclass
class _ChapterTiming:
    chapter_idx: int
    matched_words: int
    total_words: int
    matched_segments: int
    total_segments: int
    raw_segments: list[tuple[BookSegment, int, int, bool]]  # (seg, global_start_ms, global_end_ms, interpolated)
    first_ms: int
    last_ms: int


def _compute_chapter_timings(
    book: Book,
    segments: list[BookSegment],
    word_times: dict[int, tuple[int, int]],
    audio_words: list[AudioWord] | None = None,
) -> list[_ChapterTiming]:
    """Derive monotonic global sentence timestamps per chapter, interpolating short unmatched gaps.

    When `audio_words` is provided, unmatched leading/trailing words in a sentence (e.g. a
    misspelled proper noun at the start of a line) snap to the actual acoustic onset/offset of
    neighboring CTC `AudioWord`s rather than a blind constant duration estimate.
    """
    by_chapter: dict[int, list[BookSegment]] = defaultdict(list)
    for seg in segments:
        by_chapter[seg.chapter_idx].append(seg)

    audio_starts = [aw.start_ms for aw in audio_words] if audio_words else []
    audio_ends = [aw.end_ms for aw in audio_words] if audio_words else []

    results: list[_ChapterTiming] = []
    for ch_idx in range(len(book.chapters)):
        ch_segs = by_chapter.get(ch_idx, [])
        if not ch_segs:
            continue
        total_words = sum(s.word_end - s.word_start for s in ch_segs)
        matched_words = sum(
            1 for s in ch_segs for wi in range(s.word_start, s.word_end) if wi in word_times
        )
        # Skip genuinely unread front/back matter (e.g. Dramatis Personae)
        min_words_needed = 2 if total_words <= 12 else max(5, int(total_words * 0.15))
        if matched_words < min_words_needed:
            continue

        # Precompute raw first/last matched bounds so boundary snapping stays strictly inside neighbor limits
        raw_bounds: list[tuple[int, int, int, int] | None] = []  # (s_ms, e_ms, lead_miss, trail_miss)
        for s in ch_segs:
            hits = [word_times[wi] for wi in range(s.word_start, s.word_end) if wi in word_times]
            if not hits:
                raw_bounds.append(None)
            else:
                first_hit_wi = next(wi for wi in range(s.word_start, s.word_end) if wi in word_times)
                last_hit_wi = next(wi for wi in range(s.word_end - 1, s.word_start - 1, -1) if wi in word_times)
                raw_bounds.append((hits[0][0], hits[-1][1], first_hit_wi - s.word_start, (s.word_end - 1) - last_hit_wi))

        # Collect direct per-segment bounds with acoustic AudioWord snapping for unmatched edge words
        direct: list[tuple[int, int] | None] = []
        for idx_s, rb in enumerate(raw_bounds):
            if rb is None:
                direct.append(None)
                continue
            s_ms, e_ms, lead_miss, trail_miss = rb
            prev_bound = next((raw_bounds[k][1] for k in range(idx_s - 1, -1, -1) if raw_bounds[k] is not None), 0)
            next_bound = next((raw_bounds[k][0] for k in range(idx_s + 1, len(raw_bounds)) if raw_bounds[k] is not None), None)

            if 0 < lead_miss <= 4:
                snapped = False
                if audio_words:
                    ai = bisect.bisect_left(audio_starts, s_ms)
                    best_s = s_ms
                    for step in range(1, lead_miss + 1):
                        ci = ai - step
                        if ci < 0:
                            break
                        cand = audio_words[ci].start_ms
                        if cand < prev_bound or (s_ms - cand) > lead_miss * 700:
                            break
                        best_s = cand
                        snapped = True
                    s_ms = best_s
                if not snapped:
                    s_ms = max(prev_bound, s_ms - lead_miss * 260)

            if 0 < trail_miss <= 4:
                snapped = False
                if audio_words:
                    ai = bisect.bisect_right(audio_ends, e_ms) - 1
                    best_e = e_ms
                    for step in range(1, trail_miss + 1):
                        ci = ai + step
                        if ci >= len(audio_words):
                            break
                        cand = audio_words[ci].end_ms
                        if (next_bound is not None and cand > next_bound) or (cand - e_ms) > trail_miss * 700:
                            break
                        best_e = cand
                        snapped = True
                    e_ms = best_e
                if not snapped:
                    padded = e_ms + trail_miss * 260
                    e_ms = min(next_bound, padded) if next_bound is not None else padded

            direct.append((s_ms, max(s_ms + 20, e_ms)))

        # Interpolate unmatched sentences lying between two matched neighbors in the same chapter
        n_s = len(ch_segs)
        resolved: list[tuple[BookSegment, int, int, bool]] = []
        i = 0
        while i < n_s:
            if direct[i] is not None:
                s_ms, e_ms = direct[i]
                resolved.append((ch_segs[i], s_ms, e_ms, False))
                i += 1
                continue

            # Find contiguous run [i .. j-1] of unmatched sentences
            j = i
            while j < n_s and direct[j] is None:
                j += 1
            prev_end = resolved[-1][2] if resolved else None
            next_start = direct[j][0] if j < n_s and direct[j] is not None else None

            run_segs = ch_segs[i:j]
            run_words = sum(max(1, s.word_end - s.word_start) for s in run_segs)

            if prev_end is not None and next_start is not None and next_start > prev_end:
                gap_ms = next_start - prev_end
                # Only interpolate if gap is consistent with spoken narration (avoid stretching across skipped text)
                if run_words <= 80 and gap_ms <= max(12_000, run_words * 1200):
                    weights = [max(1, len(s.text)) for s in run_segs]
                    tot_w = sum(weights)
                    cur = prev_end
                    for seg_item, w in zip(run_segs, weights):
                        dur = max(20, round(gap_ms * w / tot_w))
                        nxt = min(next_start, cur + dur)
                        if nxt > cur:
                            resolved.append((seg_item, cur, nxt, True))
                            cur = nxt
            elif prev_end is None and next_start is not None and run_words <= 15:
                # Short leading heading right before the first matched sentence (e.g. chapter title)
                est_ms = min(next_start, max(400, run_words * 320))
                if est_ms >= 100:
                    start_at = max(0, next_start - est_ms)
                    weights = [max(1, len(s.text)) for s in run_segs]
                    tot_w = sum(weights)
                    cur = start_at
                    for seg_item, w in zip(run_segs, weights):
                        dur = max(20, round(est_ms * w / tot_w))
                        nxt = min(next_start, cur + dur)
                        if nxt > cur:
                            resolved.append((seg_item, cur, nxt, True))
                            cur = nxt
            i = j

        if not resolved:
            continue

        # Enforce strictly monotonic non-overlapping timestamps
        cleaned: list[tuple[BookSegment, int, int, bool]] = []
        for seg_item, s_ms, e_ms, interp in resolved:
            if cleaned:
                prev_seg, ps, pe, pi = cleaned[-1]
                if s_ms < ps:
                    s_ms = pe
                elif s_ms < pe:
                    # Trim previous segment's padded tail back to the new segment's actual onset
                    new_pe = max(ps + 20, s_ms)
                    cleaned[-1] = (prev_seg, ps, new_pe, pi)
                    s_ms = max(s_ms, new_pe)
            if e_ms <= s_ms:
                e_ms = s_ms + 20
            cleaned.append((seg_item, s_ms, e_ms, interp))

        matched_segs = sum(1 for _, _, _, interp in cleaned if not interp)
        results.append(_ChapterTiming(
            chapter_idx=ch_idx,
            matched_words=matched_words,
            total_words=total_words,
            matched_segments=matched_segs,
            total_segments=len(ch_segs),
            raw_segments=cleaned,
            first_ms=cleaned[0][1],
            last_ms=cleaned[-1][2],
        ))

    return results


def _compute_chapter_audio_windows(
    timings: list[_ChapterTiming],
    tracks: list[AudioTrack],
) -> list[tuple[int, int]]:
    """Compute contiguous, non-overlapping `[audio_start_ms, audio_end_ms]` cuts per aligned chapter.

    When a source track boundary falls inside the silence between two consecutive chapters,
    snaps the cut to the track boundary so 1:1 AAC tracks remux losslessly (`-c:a copy`).
    """
    if not timings:
        return []
    total_dur = tracks[-1].timeline_end_ms if tracks else timings[-1].last_ms
    boundaries = sorted({tr.timeline_start_ms for tr in tracks} | {tr.timeline_end_ms for tr in tracks})

    def snap_boundary(lo: int, hi: int) -> int | None:
        # Look for an existing track boundary in [lo - 150, hi + 150]
        idx = bisect.bisect_left(boundaries, lo - 150)
        best: int | None = None
        while idx < len(boundaries) and boundaries[idx] <= hi + 150:
            cand = boundaries[idx]
            if best is None or abs(cand - (lo + hi) // 2) < abs(best - (lo + hi) // 2):
                best = cand
            idx += 1
        return best

    n = len(timings)
    starts = [0] * n
    ends = [0] * n

    # First aligned chapter: include opening intro/credits when near start of its track (<= 60s)
    t0 = timings[0]
    first_track = next((tr for tr in tracks if tr.timeline_start_ms <= t0.first_ms < tr.timeline_end_ms), None)
    if first_track and (t0.first_ms - first_track.timeline_start_ms) <= 60_000:
        starts[0] = first_track.timeline_start_ms
    else:
        starts[0] = max(0, t0.first_ms - 500)

    # Cut points between adjacent aligned chapters
    for k in range(n - 1):
        lo = timings[k].last_ms
        hi = timings[k + 1].first_ms
        if hi <= lo:
            cut = lo
        else:
            snapped = snap_boundary(lo, hi)
            if snapped is not None and lo - 150 <= snapped <= hi + 150:
                cut = snapped
            else:
                # Give next chapter a natural ~400 ms lead-in while preserving previous tail (~300 ms)
                gap = hi - lo
                if gap >= 700:
                    cut = hi - 400
                else:
                    cut = lo + gap // 2
        ends[k] = max(starts[k] + 50, cut)
        starts[k + 1] = ends[k]

    # Last aligned chapter: include track outro when within 60s of track end
    tl = timings[-1]
    last_track = next((tr for tr in tracks if tr.timeline_start_ms <= tl.last_ms <= tr.timeline_end_ms), None)
    if last_track and (last_track.timeline_end_ms - tl.last_ms) <= 60_000:
        ends[-1] = last_track.timeline_end_ms
    else:
        ends[-1] = min(total_dur, tl.last_ms + 1000)

    return [(max(0, s), max(s + 50, e)) for s, e in zip(starts, ends)]


def _update_book_toml_for_imported(book_dir: Path, narrator: str = "", cover_name: str = ""):
    """Update `audio_source = "imported"` (and optional `narrator` / `cover`) in `book.toml`."""
    toml_path = book_dir / "book.toml"
    if not toml_path.exists():
        return
    text = toml_path.read_text(encoding="utf-8")

    def upsert_key(src: str, key: str, value_toml: str, after_key: str = "author") -> str:
        pat = re.compile(rf"(?m)^{re.escape(key)}\s*=.*$")
        if pat.search(src):
            return pat.sub(f"{key} = {value_toml}", src, count=1)
        anchor = re.compile(rf"(?m)^({re.escape(after_key)}\s*=.*)$")
        if anchor.search(src):
            return anchor.sub(rf"\1\n{key} = {value_toml}", src, count=1)
        return f"{key} = {value_toml}\n" + src

    text = upsert_key(text, "audio_source", toml_str("imported"), after_key="author")
    if narrator:
        text = upsert_key(text, "narrator", toml_str(narrator), after_key="author")
    if cover_name:
        empty_cover = re.compile(r'(?m)^cover\s*=\s*""\s*$')
        if empty_cover.search(text):
            text = empty_cover.sub(f"cover = {toml_str(cover_name)}", text, count=1)
    toml_path.write_text(text, encoding="utf-8")


def _write_alignment_atomic(path: Path, doc: dict):
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=path.parent, suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(doc, f, ensure_ascii=False, indent=2)
            f.write("\n")
        os.replace(tmp_name, path)
    except Exception:
        Path(tmp_name).unlink(missing_ok=True)
        raise


_UNINDEXED_SEEK_EXTS = {".mp3", ".aac"}
_UNINDEXED_SEEK_CODECS = {"mp3", "aac_latm"}


def _tracks_support_zero_copy_seek(tracks: list[AudioTrack]) -> bool:
    """Return True iff every track uses a container format with sample-accurate browser Range seeking.

    Raw unindexed bitstreams (`.mp3`, raw ADTS `.aac`) carry no per-frame timestamps and VBR
    MP3 Xing TOCs only store 100 8-bit entries, causing browser `<audio>` seeks in synced
    read-along to drift by tens of seconds to several minutes and land inconsistently on each
    skip. Materializing per-chapter faststart `.m4a` files gives exact `moov` sample-table
    seeking across Chrome, Safari/iOS, Firefox, and offline PWA playback.
    """
    for tr in tracks:
        ext = tr.path.suffix.lower()
        codec = (tr.codec or "").lower()
        if ext in _UNINDEXED_SEEK_EXTS or codec in _UNINDEXED_SEEK_CODECS:
            return False
    return True


def _track_needs_transcode(ext: str, codec: str) -> bool:
    ext_l = (ext or "").lower()
    codec_l = (codec or "").lower()
    if ext_l in (".wma", ".asf"):
        return True
    for bad in ("wma", "wmav", "amr", "ac3", "eac3", "dts", "alac", "pcm_"):
        if codec_l.startswith(bad):
            return True
    return False


def _compute_chapter_clips(
    tracks: list[AudioTrack],
    track_ids: list[str],
    win_s: int,
    win_e: int,
) -> list[dict]:
    """Compute zero-copy track clip spans intersecting `[win_s, win_e]` on the global timeline."""
    clips: list[dict] = []
    for tr, tid in zip(tracks, track_ids):
        ov_s = max(win_s, tr.timeline_start_ms)
        ov_e = min(win_e, tr.timeline_end_ms)
        if ov_e <= ov_s:
            continue
        ext = tr.path.suffix.lower() or ".m4a"
        clips.append({
            "track_id": tid,
            "track_file": f"{tid}{ext}",
            "track_start_ms": ov_s - tr.timeline_start_ms,
            "track_end_ms": ov_e - tr.timeline_start_ms,
            "chapter_offset_ms": ov_s - win_s,
        })
    return clips


def _build_chapter_segments_payload(
    raw_segments: list[tuple[BookSegment, int, int, bool]],
    win_s: int,
    duration_ms: int,
) -> list[dict]:
    out_segs: list[dict] = []
    for seg_item, gs, ge, interp in raw_segments:
        rel_s = max(0, gs - win_s)
        rel_e = max(rel_s + 1, ge - win_s)
        if out_segs and rel_s < out_segs[-1]["start_ms"]:
            rel_s = out_segs[-1]["start_ms"]
        if duration_ms > 0:
            rel_s = min(rel_s, max(0, duration_ms - 1))
            rel_e = min(max(rel_s + 1, rel_e), duration_ms)
        entry: dict = {
            "id": seg_item.seg_id,
            "kind": seg_item.kind,
            "start_ms": rel_s,
            "end_ms": rel_e,
        }
        if seg_item.seg_id is None:
            entry["spoken_only"] = True
        elif seg_item.spine_index is not None:
            entry["spine_index"] = seg_item.spine_index
            entry["spine_href"] = seg_item.spine_href
        if seg_item.extra_ids:
            entry["extra_ids"] = list(seg_item.extra_ids)
        if interp:
            entry["interpolated"] = True
        out_segs.append(entry)
    return out_segs


def align_book(
    book: Book,
    audio_inputs: list[Path],
    *,
    model_id: str = DEFAULT_CTC_MODEL,
    device: str | None = None,
    batch_size: int | None = None,
    narrator: str | None = None,
    use_cache: bool = True,
    zero_copy: bool = False,
    track_ids: list[str] | None = None,
    json_progress: bool = False,
    emit: Callable[[dict], None] | None = None,
    transcriber: CTCTranscriber | None = None,
) -> dict:
    """Align an existing audiobook to an extracted EPUB `book`.

    When `zero_copy=True`, skips writing `out/audio/*.m4a` and emits `alignment.json` v2 with
    per-chapter track `clips` referencing the original external audio tracks directly.
    """
    if not book.has_epub:
        raise ValueError(f"Book {book.dir.name!r} has no extracted EPUB; pass --epub to extract first.")

    send_ev = emit or ((lambda ev: print(json.dumps(ev, ensure_ascii=False), flush=True)) if json_progress else None)
    t_start = time.time()

    preserve_order = bool(zero_copy and track_ids)
    probe = probe_audiobook(audio_inputs, preserve_order=preserve_order)
    eff_narrator = (narrator if narrator is not None else (probe.narrator or book.narrator)).strip()

    if send_ev:
        send_ev({
            "event": "align_start",
            "slug": book.dir.name,
            "title": str(book.meta.get("title") or "").strip(),
            "tracks": len(probe.tracks),
            "audio_duration_ms": probe.total_duration_ms,
            "model": model_id,
        })

    # Stage 1: Transcribe tracks with disk cache (resumable per track)
    cache_path = book.out / "align_transcript_cache.json"
    fingerprint = _transcript_fingerprint(probe, model_id)
    cached_by_track = _load_cached_transcript(cache_path, fingerprint) if use_cache else {}

    own_transcriber = transcriber is None
    tr_engine = transcriber or CTCTranscriber(model_id=model_id, device=device, batch_size=batch_size)
    t_asr0 = time.time()
    all_audio_words: list[AudioWord] = []
    dirty_cache_tracks = 0
    last_cache_save = time.monotonic()

    try:
        total_audio_ms = max(1, probe.total_duration_ms)
        for ti, tr in enumerate(probe.tracks):
            was_cached = ti in cached_by_track
            if was_cached:
                words = cached_by_track[ti]
            else:
                if send_ev:
                    start_pct = round(100.0 * tr.timeline_start_ms / total_audio_ms, 1)
                    send_ev({
                        "event": "align_transcribe_start",
                        "track": ti + 1,
                        "total_tracks": len(probe.tracks),
                        "file": tr.path.name,
                        "overall_pct": start_pct,
                    })

                def _on_track_progress(frac: float, _ti: int = ti, _tr: AudioTrack = tr):
                    if not send_ev:
                        return
                    overall_ms = _tr.timeline_start_ms + frac * _tr.duration_ms
                    send_ev({
                        "event": "align_transcribe_progress",
                        "track": _ti + 1,
                        "total_tracks": len(probe.tracks),
                        "file": _tr.path.name,
                        "track_pct": round(frac * 100.0, 1),
                        "overall_pct": round(min(99.9, 100.0 * overall_ms / total_audio_ms), 1),
                    })

                supports_progress = False
                if send_ev:
                    try:
                        supports_progress = "on_progress" in inspect.signature(tr_engine.transcribe_track).parameters
                    except (TypeError, ValueError):
                        supports_progress = False
                if supports_progress:
                    words = tr_engine.transcribe_track(tr, ti, on_progress=_on_track_progress)
                else:
                    words = tr_engine.transcribe_track(tr, ti)
                cached_by_track[ti] = words
                dirty_cache_tracks += 1
                now_mono = time.monotonic()
                if use_cache and (
                    dirty_cache_tracks >= TRANSCRIPT_CACHE_SAVE_EVERY_TRACKS
                    or (now_mono - last_cache_save) >= TRANSCRIPT_CACHE_SAVE_INTERVAL_S
                ):
                    _save_cached_transcript(cache_path, fingerprint, model_id, cached_by_track)
                    dirty_cache_tracks = 0
                    last_cache_save = now_mono
            all_audio_words.extend(words)
            if send_ev:
                done_pct = round(min(100.0, 100.0 * tr.timeline_end_ms / total_audio_ms), 1)
                send_ev({
                    "event": "align_transcribe_done",
                    "track": ti + 1,
                    "total_tracks": len(probe.tracks),
                    "file": tr.path.name,
                    "words": len(words),
                    "cached": was_cached,
                    "overall_pct": done_pct,
                })
    finally:
        if use_cache and dirty_cache_tracks > 0:
            try:
                _save_cached_transcript(cache_path, fingerprint, model_id, cached_by_track)
            except Exception:
                pass
        if own_transcriber:
            tr_engine.unload()
        else:
            gc.collect()
            _empty_device_cache(getattr(tr_engine, "device", ""))

    asr_wall = time.time() - t_asr0

    # Stage 2: Load EPUB segments & run two-pass global + local fuzzy alignment
    segments, book_words = _load_book_segments(book)
    if not segments:
        raise ValueError(f"No segmented sentences found in {book.dir / 'script'}")

    t_match0 = time.time()
    word_times = align_words(book_words, all_audio_words)
    timings = _compute_chapter_timings(book, segments, word_times, audio_words=all_audio_words)
    if not timings:
        raise RuntimeError(
            "Could not align audiobook to EPUB text (too few matching words). "
            "Check that the audio files belong to the same book and language."
        )
    match_wall = time.time() - t_match0

    # Stage 3: Compute chapter audio cuts & either emit zero-copy v2 clips OR materialize `out/audio/<stem>.m4a`
    windows = _compute_chapter_audio_windows(timings, probe.tracks)
    total_timings = len(timings)
    aligned_chapters: list[dict] = []
    chapter_reports: list[dict] = []
    tracks_manifest: list[dict] | None = None

    if zero_copy and track_ids is not None and len(track_ids) != len(probe.tracks):
        raise ValueError(
            f"External track_ids count ({len(track_ids)}) does not match probed tracks ({len(probe.tracks)})"
        )
    effective_zero_copy = bool(zero_copy and _tracks_support_zero_copy_seek(probe.tracks))

    if effective_zero_copy:
        if track_ids is not None:
            eff_track_ids = list(track_ids)
        else:
            eff_track_ids = [f"t{i:03d}" for i in range(len(probe.tracks))]
        tracks_manifest = []
        external_tracks_map: list[dict] = []
        for tid, tr in zip(eff_track_ids, probe.tracks):
            ext = tr.path.suffix.lower() or ".m4a"
            tracks_manifest.append({
                "id": tid,
                "file": f"{tid}{ext}",
                "codec": tr.codec,
                "duration_ms": tr.duration_ms,
                "needs_transcode": _track_needs_transcode(ext, tr.codec),
            })
            external_tracks_map.append({
                "id": tid,
                "path": str(tr.path.resolve()),
                "ext": ext,
                "codec": tr.codec,
                "sample_rate": tr.sample_rate,
                "channels": tr.channels,
                "bit_rate": tr.bit_rate,
                "duration_ms": tr.duration_ms,
                "timeline_start_ms": tr.timeline_start_ms,
                "timeline_end_ms": tr.timeline_end_ms,
            })

        total_dur_ms = probe.tracks[-1].timeline_end_ms if probe.tracks else 0
        for pos, (ct, (raw_s, raw_e)) in enumerate(zip(timings, windows), 1):
            ch = book.chapters[ct.chapter_idx]
            stem = book.chapter_stem(ch)
            win_s = max(0, min(raw_s, max(0, total_dur_ms - 1))) if total_dur_ms > 0 else max(0, raw_s)
            win_e = max(win_s + 1, min(raw_e, total_dur_ms)) if total_dur_ms > 0 else max(win_s + 1, raw_e)
            clips = _compute_chapter_clips(probe.tracks, eff_track_ids, win_s, win_e)
            if not clips:
                continue
            actual_ms = sum(c["track_end_ms"] - c["track_start_ms"] for c in clips)
            out_segs = _build_chapter_segments_payload(ct.raw_segments, win_s, actual_ms)
            match_pct = round(100.0 * ct.matched_words / ct.total_words, 1) if ct.total_words else 0.0
            aligned_chapters.append({
                "index": ct.chapter_idx + 1,
                "title": ch["title"],
                "file": ch["file"],
                "stem": stem,
                "audio": f"tracks/{clips[0]['track_file']}",
                "duration_ms": actual_ms,
                "match_pct": match_pct,
                "clips": clips,
                "segments": out_segs,
            })
            chapter_reports.append({
                "index": ct.chapter_idx + 1,
                "title": ch["title"],
                "duration_ms": actual_ms,
                "segments": len(out_segs),
                "matched_segments": ct.matched_segments,
                "total_segments": ct.total_segments,
                "match_pct": match_pct,
            })
            if send_ev:
                send_ev({
                    "event": "align_chapter_done",
                    "chapter": ct.chapter_idx + 1,
                    "progress": pos,
                    "completed": pos,
                    "total": total_timings,
                    "title": ch["title"],
                    "duration_ms": actual_ms,
                    "segments": len(out_segs),
                    "match_pct": match_pct,
                })

        # Clear any stale TTS/copied audio so handleServeAudio streams directly from external tracks
        for stale_dir in (book.out / "audio", book.out / "wav", book.out / "m4b", book.out / "mp3", book.out / "readaloud"):
            if stale_dir.exists():
                shutil.rmtree(stale_dir, ignore_errors=True)
        _write_alignment_atomic(book.out / "external_tracks.json", {"version": 1, "tracks": external_tracks_map})
    else:
        audio_dir = book.out / "audio"
        audio_dir.mkdir(parents=True, exist_ok=True)

        # Clear stale chapter audio from prior incompatible layouts (e.g. upgrading an audio-only book)
        target_m4a_names = {f"{book.chapter_stem(book.chapters[t.chapter_idx])}.m4a" for t in timings}
        emit_lock = threading.Lock()
        done_chapters = 0

        def _materialize_one(item: tuple[int, _ChapterTiming, tuple[int, int]]) -> tuple[int, dict, dict]:
            nonlocal done_chapters
            pos, ct, (win_s, win_e) = item
            ch = book.chapters[ct.chapter_idx]
            stem = book.chapter_stem(ch)
            m4a_path = book.chapter_audio(ch)

            if send_ev and total_timings == 1:
                with emit_lock:
                    send_ev({
                        "event": "align_chapter_start",
                        "chapter": ct.chapter_idx + 1,
                        "progress": pos,
                        "completed": done_chapters,
                        "total": total_timings,
                        "title": ch["title"],
                    })

            actual_ms = materialize_timeline_span_m4a(probe.tracks, win_s, win_e, m4a_path)
            out_segs = _build_chapter_segments_payload(ct.raw_segments, win_s, actual_ms)

            match_pct = round(100.0 * ct.matched_words / ct.total_words, 1) if ct.total_words else 0.0
            aligned_entry = {
                "index": ct.chapter_idx + 1,
                "title": ch["title"],
                "file": ch["file"],
                "stem": stem,
                "audio": f"audio/{m4a_path.name}",
                "duration_ms": actual_ms,
                "match_pct": match_pct,
                "segments": out_segs,
            }
            report_entry = {
                "index": ct.chapter_idx + 1,
                "title": ch["title"],
                "duration_ms": actual_ms,
                "segments": len(out_segs),
                "matched_segments": ct.matched_segments,
                "total_segments": ct.total_segments,
                "match_pct": match_pct,
            }
            with emit_lock:
                done_chapters += 1
                if send_ev:
                    send_ev({
                        "event": "align_chapter_done",
                        "chapter": ct.chapter_idx + 1,
                        "progress": done_chapters,
                        "completed": done_chapters,
                        "total": total_timings,
                        "title": ch["title"],
                        "duration_ms": actual_ms,
                        "segments": len(out_segs),
                        "match_pct": match_pct,
                    })
            return pos, aligned_entry, report_entry

        mat_items = [(pos, ct, win) for pos, (ct, win) in enumerate(zip(timings, windows), 1)]
        workers = _parallel_workers(total_timings)
        if send_ev and total_timings > 0:
            send_ev({
                "event": "align_materialize_start",
                "total": total_timings,
                "workers": workers,
            })
        if workers > 1:
            with ThreadPoolExecutor(max_workers=workers) as ex:
                mat_results = list(ex.map(_materialize_one, mat_items))
        else:
            mat_results = [_materialize_one(it) for it in mat_items]

        mat_results.sort(key=lambda r: r[0])
        aligned_chapters = [r[1] for r in mat_results]
        chapter_reports = [r[2] for r in mat_results]

        # Remove any leftover .m4a files from chapters that have no aligned audio
        for existing in audio_dir.glob("*.m4a"):
            if existing.name not in target_m4a_names:
                existing.unlink(missing_ok=True)

        # Clear stale Kokoro WAVs and outdated packaged exports (M4B / MP3 / Readaloud EPUB3) so
        # switching from TTS to an official audiobook reclaims disk space and never serves stale downloads.
        for stale_dir in (book.out / "wav", book.out / "m4b", book.out / "mp3", book.out / "readaloud"):
            if stale_dir.exists():
                shutil.rmtree(stale_dir, ignore_errors=True)
        (book.out / "external_tracks.json").unlink(missing_ok=True)

    # Copy cover from audiobook only if EPUB had no cover
    cover_name = ""
    if not book.meta.get("cover"):
        cover_name = extract_cover(probe, book.dir)
    _update_book_toml_for_imported(book.dir, narrator=eff_narrator, cover_name=cover_name)

    sample_rate = probe.tracks[0].sample_rate if probe.tracks else 24000
    if effective_zero_copy:
        align_doc = {
            "version": 2,
            "source": "external",
            "engine": model_id,
            "sample_rate": sample_rate,
            "narrator": eff_narrator,
            "voice": "",
            "lang": book.meta.get("language") or book.meta.get("lang") or "en",
            "speed": 1.0,
            "tracks": tracks_manifest or [],
            "chapters": aligned_chapters,
        }
    else:
        align_doc = {
            "version": 1,
            "source": "external" if zero_copy else "imported",
            "engine": model_id,
            "sample_rate": sample_rate,
            "narrator": eff_narrator,
            "voice": "",
            "lang": book.meta.get("language") or book.meta.get("lang") or "en",
            "speed": 1.0,
            "chapters": aligned_chapters,
        }
    _write_alignment_atomic(book.alignment_path, align_doc)

    total_wall = time.time() - t_start
    total_book_words = sum(ct.total_words for ct in timings)
    total_matched_words = sum(ct.matched_words for ct in timings)
    overall_match_pct = round(100.0 * total_matched_words / total_book_words, 1) if total_book_words else 0.0
    unaligned_chapters = [
        {"index": i + 1, "title": ch["title"], "file": ch["file"]}
        for i, ch in enumerate(book.chapters)
        if i not in {ct.chapter_idx for ct in timings}
    ]

    summary = {
        "event": "align_done",
        "book_dir": str(book.dir),
        "slug": book.dir.name,
        "model": model_id,
        "narrator": eff_narrator,
        "zero_copy": effective_zero_copy,
        "aligned_chapters": len(aligned_chapters),
        "total_chapters": len(book.chapters),
        "unaligned_chapters": unaligned_chapters,
        "audio_s": round(probe.total_duration_ms / 1000.0, 2),
        "asr_wall_s": round(asr_wall, 2),
        "match_wall_s": round(match_wall, 2),
        "wall_s": round(total_wall, 2),
        "overall_match_pct": overall_match_pct,
        "alignment": str(book.alignment_path),
        "chapters": chapter_reports,
    }
    if send_ev:
        send_ev(summary)
    elif not json_progress:
        print(
            f"Aligned {len(aligned_chapters)}/{len(book.chapters)} chapters "
            f"({overall_match_pct:.1f}% word match across aligned chapters, "
            f"{probe.total_duration_ms / 60000:.1f} min audio in {total_wall:.1f}s: "
            f"ASR {asr_wall:.1f}s + match {match_wall:.1f}s) -> {book.alignment_path}",
            flush=True,
        )
        for rep in chapter_reports:
            print(
                f"  {rep['index']:2d} {rep['title'][:42]:42s} {rep['duration_ms'] / 60000:5.1f} min  "
                f"{rep['matched_segments']:4d}/{rep['total_segments']:<4d} segs  ({rep['match_pct']:5.1f}%)",
                flush=True,
            )
        if unaligned_chapters:
            skipped_str = ", ".join(f"{c['index']}:{c['title']}" for c in unaligned_chapters)
            print(f"  Unaligned (no narration audio): {skipped_str}", flush=True)

    return summary


def pair_and_align(
    *,
    book_ref: str | None = None,
    epub_path: Path | None = None,
    audio_inputs: list[Path] | None = None,
    slug: str | None = None,
    force_extract: bool = False,
    copy_epub: bool = True,
    zero_copy: bool = False,
    track_ids: list[str] | None = None,
    model_id: str = DEFAULT_CTC_MODEL,
    device: str | None = None,
    batch_size: int | None = None,
    narrator: str | None = None,
    use_cache: bool = True,
    transcriber: CTCTranscriber | None = None,
    json_progress: bool = False,
    emit: Callable[[dict], None] | None = None,
) -> dict:
    """High-level entry point supporting:
    1. `book_ref` (extracted EPUB) + `audio_inputs`
    2. `epub_path` + `audio_inputs` (extract + align in one step)
    3. `book_ref` (existing audio-only book) + `epub_path` (upgrade audio-only book to synced Readaloud)
    """
    temp_audio_stage: Path | None = None
    try:
        effective_audio = list(audio_inputs or [])
        inherited_narrator = narrator
        if book_ref and epub_path:
            from .book import BOOKS
            ref_dir = Path(book_ref)
            if not (ref_dir / "book.toml").exists():
                ref_dir = BOOKS / book_ref
            if not (ref_dir / "book.toml").exists():
                # Unextracted external book: extract EPUB cleanly without copying original.epub when requested.
                book_dir = extract_epub(epub_path, slug=slug or Path(book_ref).name, force=force_extract, copy_epub=copy_epub)
                book = Book.load(str(book_dir))
            else:
                existing = Book.load(book_ref)
                if inherited_narrator is None and existing.narrator:
                    inherited_narrator = existing.narrator
                if not effective_audio:
                    # Upgrade an existing audio-only book using its already-imported chapter audio
                    if existing.source_audio_dir.exists() and any(existing.source_audio_dir.iterdir()):
                        effective_audio = [existing.source_audio_dir]
                    else:
                        src_dir = existing.out / "audio"
                        if not src_dir.exists() or not any(src_dir.glob("*.m4a")):
                            raise ValueError(f"No audio files supplied and none found in {src_dir}")
                        # Stage copies before overwriting out/audio with EPUB-aligned chapters
                        temp_audio_stage = Path(tempfile.mkdtemp(prefix="varrovox-upgrade-audio-"))
                        for f in sorted(src_dir.glob("*.m4a")):
                            shutil.copy2(f, temp_audio_stage / f.name)
                        effective_audio = [temp_audio_stage]
                # Preserve user-edited book.toml when an EPUB book was unextracted, but rewrite
                # audio-only book.toml so newly attached EPUB chapters replace audio-only tracks.
                want_force = force_extract or existing.segments_path.exists() or not existing.has_epub
                book_dir = extract_epub(epub_path, slug=existing.dir.name, force=want_force, copy_epub=copy_epub)
                book = Book.load(str(book_dir))
        elif epub_path:
            book_dir = extract_epub(epub_path, slug=slug, force=force_extract, copy_epub=copy_epub)
            book = Book.load(str(book_dir))
        elif book_ref:
            book = Book.load(book_ref)
        else:
            raise ValueError("Provide either an existing book or --epub <file.epub>")

        if not effective_audio:
            if book.source_audio_dir.exists() and any(book.source_audio_dir.iterdir()):
                effective_audio = [book.source_audio_dir]
            elif book.audio_source == "imported" and (book.out / "audio").exists() and any((book.out / "audio").glob("*.m4a")):
                # In-place re-alignment of an already-imported book without re-uploading audio
                temp_audio_stage = Path(tempfile.mkdtemp(prefix="varrovox-realign-audio-"))
                for f in sorted((book.out / "audio").glob("*.m4a")):
                    shutil.copy2(f, temp_audio_stage / f.name)
                effective_audio = [temp_audio_stage]
            else:
                raise ValueError("Provide at least one audio file or audiobook directory")
        elif not zero_copy:
            # If caller pointed directly inside `book.out / "audio"`, stage copies first to avoid
            # reading & overwriting the same chapter `.m4a` simultaneously.
            out_audio_resolved = (book.out / "audio").resolve()
            if any(
                p.expanduser().resolve() == out_audio_resolved
                or out_audio_resolved in p.expanduser().resolve().parents
                for p in effective_audio
            ):
                temp_audio_stage = Path(tempfile.mkdtemp(prefix="varrovox-realign-audio-"))
                for f in sorted((book.out / "audio").glob("*.m4a")):
                    shutil.copy2(f, temp_audio_stage / f.name)
                effective_audio = [temp_audio_stage]

        return align_book(
            book,
            effective_audio,
            model_id=model_id,
            device=device,
            batch_size=batch_size,
            narrator=inherited_narrator,
            use_cache=use_cache,
            zero_copy=zero_copy,
            track_ids=track_ids,
            transcriber=transcriber,
            json_progress=json_progress,
            emit=emit,
        )
    finally:
        if temp_audio_stage is not None:
            shutil.rmtree(temp_audio_stage, ignore_errors=True)
