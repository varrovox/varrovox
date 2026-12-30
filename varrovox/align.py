"""Forced alignment of existing human-narrated audiobooks with extracted EPUBs.

Produces the exact same `out/audio/<stem>.m4a` + `out/alignment.json` contract as `varrovox/render.py`,
so paired audiobooks work seamlessly in the synced `foliate-js` reader, offline PWA cache,
and Readaloud EPUB3 (`varrovox/readaloud.py`) / M4B (`varrovox/package.py`) exports.

Pipeline:
1. Probe & naturally order input audio tracks (`audiobook.py`), building a unified timeline.
2. Run fast encoder-only CTC acoustic recognition (`ctc.py`) over overlapping 30-second windows
   -> seamless ~20 ms frame-level word timestamps (cached on disk for instant re-alignment).
3. Two-pass monotone alignment (`align_dp.py`) against DOM-segmented EPUB text (`segments.json`
   + `script/*.md`) -> monotonic sentence timestamps.
4. Either emit zero-copy `alignment.json` v2 track clips (when every track supports sample-accurate
   Range seeking) OR slice/remux per-EPUB-chapter `.m4a` files into `out/audio/<stem>.m4a`, and
   atomically write `out/alignment.json`.
"""
from __future__ import annotations

import bisect
import re
import shutil
import tempfile
import threading
import time
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from pathlib import Path
from typing import Callable

from .align_dp import BookSegment, align_words, normalize_words
from .alignment import (
    build_alignment_doc,
    clear_external_tracks,
    compute_chapter_clips,
    write_alignment,
    write_external_tracks,
)
from .audiobook import (
    AudioTrack,
    extract_cover,
    materialize_timeline_span_m4a,
    parallel_workers,
    probe_audiobook,
)
from .book import (
    Book,
    clear_stale_outputs,
    emit_event,
    load_segments_index,
    patch_book_toml,
    resolve_book_dir,
    toml_str,
)
from .ctc import (
    DEFAULT_CTC_MODEL,
    TRANSCRIPT_CACHE_SAVE_EVERY_TRACKS,
    TRANSCRIPT_CACHE_SAVE_INTERVAL_S,
    AudioWord,
    CTCTranscriber,
    load_cached_transcript,
    save_cached_transcript,
    transcript_fingerprint,
)
from .device import clear_device_cache
from .epub import extract as extract_epub
from .text import parse_script_blocks

_UNINDEXED_SEEK_EXTS = {".mp3", ".aac"}
_UNINDEXED_SEEK_CODECS = {"mp3", "aac_latm"}
MIN_OVERALL_MATCH_PCT = 70.0
MIN_SINGLE_CHAPTER_SPAN_MATCH_PCT = 85.0
MIN_AUDIO_COVERAGE_PCT = 35.0
MIN_AUDIO_COVERAGE_CHECK_MS = 10 * 60_000
MIN_BOOK_COVERAGE_PCT = 70.0
MIN_BOOK_COVERAGE_CHECK_WORDS = 300

_FRONT_OR_BACK_MATTER_RE = re.compile(
    r"^(?:"
    r"(?:front\s+|back\s+|book\s+)?cover(?:\s+page)?"
    r"|half[- ]title(?:\s+page)?|title\s+page|copyright(?:\s+page)?|imprint|colophon"
    r"|dedication|epigraph|contents|table\s+of\s+contents|toc"
    r"|acknowledgm?ents?(?:\s*[:—–\-].*)?"
    r"|preface(?:\b.*)?|foreword(?:\b.*)?|introduction(?:\b.*)?|afterword(?:\b.*)?|postscript(?:\b.*)?"
    r"|appendi(?:x|ces)(?:\b.*)?"
    r"|(?:endnotes?|footnotes?|chapter\s+notes|source\s+notes)(?:\b.*)?"
    r"|notes(?:\s*[:—–\-].*|\s+(?:to|for|on)\b.*|\s+\d.*)?"
    r"|(?:selected\s+)?bibliography(?:\b.*)?|works\s+cited(?:\b.*)?|references(?:\b.*)?|sources(?:\b.*)?"
    r"|glossary(?:\b.*)?|index(?:\s*[:—–\-].*|\s+of\b.*)?"
    r"|chronology(?:\b.*)?|timeline(?:\b.*)?"
    r"|dramatis\s+personae(?:\b.*)?|cast\s+of\s+characters(?:\b.*)?|characters(?:\s*[:—–\-].*)?"
    r"|list\s+of\s+(?:characters|illustrations|maps|figures|tables)(?:\b.*)?"
    r"|pronunciation\s+guide(?:\b.*)?|maps?(?:\s*[:—–\-].*)?|illustrations?(?:\s*[:—–\-].*)?"
    r"|credits(?:\s*[:—–\-].*)?|permissions(?:\s*[:—–\-].*)?"
    r"|about\s+(?:the\s+(?:author|publisher|translator|book|illustrator|narrator)|this\s+book)(?:\b.*)?"
    r"|praise(?:\s+for\b.*)?|acclaim(?:\s+for\b.*)?|also\s+by\b.*|other\s+books\b.*|books\s+by\b.*|by\s+the\s+same\s+author\b.*"
    r"|(?:for\s+)?further\s+reading(?:\b.*)?|suggested\s+reading(?:\b.*)?"
    r"|reading\s+group(?:\s+guide)?(?:\b.*)?|discussion\s+questions(?:\b.*)?|study\s+guide(?:\b.*)?"
    r"|comments(?:\s*[:—–\-].*)?|commentary(?:\b.*)?|annotations(?:\b.*)?"
    r"|(?:author|translator|editor|publisher)[’']s\s+note(?:\b.*)?"
    r"|(?:biographical|historical)\s+note(?:\b.*)?|note\s+on\s+(?:the\s+)?(?:text|translation|edition)(?:\b.*)?"
    r"|(?:sample|bonus|preview)\s+chapters?\b.*|(?:an?\s+)?excerpt\s+from\b.*|preview\b.*|teaser\b.*|sneak\s+peek\b.*"
    r")$",
    re.I,
)


def _is_front_or_back_matter_title(title: str) -> bool:
    norm = re.sub(r"\s+", " ", (title or "").strip())
    if not norm:
        return False
    return bool(_FRONT_OR_BACK_MATTER_RE.match(norm))


def _compute_book_coverage(
    timings: list[_ChapterTiming],
    chapter_stats: list[tuple[int, str, int]],
) -> tuple[float, int, int, int]:
    """Measure what share of non-front/back-matter EPUB body words matched narration audio."""
    aligned_idxs = {ct.chapter_idx for ct in timings}
    aligned_words = sum(ct.total_words for ct in timings)
    unaligned_body_words = 0
    unaligned_body_chapters = 0
    for ch_idx, ch_title, ch_words in chapter_stats:
        if ch_idx in aligned_idxs or ch_words <= 0:
            continue
        if _is_front_or_back_matter_title(ch_title):
            continue
        unaligned_body_words += ch_words
        if ch_words >= 50:
            unaligned_body_chapters += 1
    effective_book_words = aligned_words + unaligned_body_words
    if effective_book_words <= 0:
        return 100.0, aligned_words, 0, 0
    pct = round(100.0 * aligned_words / effective_book_words, 1)
    return pct, aligned_words, effective_book_words, unaligned_body_chapters


def _load_book_segments(book: Book) -> tuple[list[BookSegment], list[str]]:
    """Extract ordered DOM-anchored segments and normalized words from `book.chapters` + `script/*.md`."""
    seg_index = load_segments_index(book)
    segments: list[BookSegment] = []
    words: list[str] = []

    for ch_idx, ch in enumerate(book.chapters):
        script_path = book.script(ch)
        if not script_path.exists():
            continue
        for blk in parse_script_blocks(script_path.read_text(encoding="utf-8")):
            if blk.kind == "section":
                continue
            for ln in blk.lines:
                w_start = len(words)
                words.extend(normalize_words(ln.text))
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


def _interpolate_run(
    run_segs: list[BookSegment],
    start_ms: int,
    end_ms: int,
) -> list[tuple[BookSegment, int, int, bool]]:
    span_ms = end_ms - start_ms
    weights = [max(1, len(s.text)) for s in run_segs]
    tot_w = sum(weights)
    cur = start_ms
    out: list[tuple[BookSegment, int, int, bool]] = []
    for seg_item, w in zip(run_segs, weights):
        dur = max(20, round(span_ms * w / tot_w))
        nxt = min(end_ms, cur + dur)
        if nxt > cur:
            out.append((seg_item, cur, nxt, True))
            cur = nxt
    return out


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

        n_s = len(ch_segs)
        resolved: list[tuple[BookSegment, int, int, bool]] = []
        i = 0
        while i < n_s:
            if direct[i] is not None:
                s_ms, e_ms = direct[i]
                resolved.append((ch_segs[i], s_ms, e_ms, False))
                i += 1
                continue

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
                    resolved.extend(_interpolate_run(run_segs, prev_end, next_start))
            elif prev_end is None and next_start is not None and run_words <= 15:
                # Short leading heading right before the first matched sentence (e.g. chapter title)
                est_ms = min(next_start, max(400, run_words * 320))
                if est_ms >= 100:
                    resolved.extend(_interpolate_run(run_segs, max(0, next_start - est_ms), next_start))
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
        idx = bisect.bisect_left(boundaries, lo - 150)
        best: int | None = None
        mid = (lo + hi) // 2
        while idx < len(boundaries) and boundaries[idx] <= hi + 150:
            cand = boundaries[idx]
            if best is None or abs(cand - mid) < abs(best - mid):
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
                gap = hi - lo
                cut = (hi - 400) if gap >= 700 else (lo + gap // 2)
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


def _tracks_support_zero_copy_seek(tracks: list[AudioTrack]) -> bool:
    """Return True iff every track uses a container format with sample-accurate browser Range seeking.

    Raw unindexed bitstreams (`.mp3`, raw ADTS `.aac`) carry no per-frame timestamps and VBR
    MP3 Xing TOCs only store 100 8-bit entries, causing browser `<audio>` seeks in synced
    read-along to drift by tens of seconds to several minutes and land inconsistently on each
    skip. Materializing per-chapter faststart `.m4a` files gives exact `moov` sample-table
    seeking across Chrome, Safari/iOS, Firefox, and offline PWA playback.
    """
    for tr in tracks:
        if tr.path.suffix.lower() in _UNINDEXED_SEEK_EXTS or (tr.codec or "").lower() in _UNINDEXED_SEEK_CODECS:
            return False
    return True


def _track_needs_transcode(ext: str, codec: str) -> bool:
    if (ext or "").lower() in (".wma", ".asf"):
        return True
    codec_l = (codec or "").lower()
    return any(codec_l.startswith(bad) for bad in ("wma", "wmav", "amr", "ac3", "eac3", "dts", "alac", "pcm_"))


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


def _build_chapter_records(
    ct: _ChapterTiming,
    ch: dict,
    stem: str,
    audio_ref: str,
    actual_ms: int,
    out_segs: list[dict],
    *,
    clips: list[dict] | None = None,
) -> tuple[dict, dict, float]:
    match_pct = round(100.0 * ct.matched_words / ct.total_words, 1) if ct.total_words else 0.0
    aligned_entry: dict = {
        "index": ct.chapter_idx + 1,
        "title": ch["title"],
        "file": ch["file"],
        "stem": stem,
        "audio": audio_ref,
        "duration_ms": actual_ms,
        "match_pct": match_pct,
        "segments": out_segs,
    }
    if clips is not None:
        aligned_entry["clips"] = clips
    report_entry = {
        "index": ct.chapter_idx + 1,
        "title": ch["title"],
        "duration_ms": actual_ms,
        "segments": len(out_segs),
        "matched_segments": ct.matched_segments,
        "total_segments": ct.total_segments,
        "match_pct": match_pct,
    }
    return aligned_entry, report_entry, match_pct


def _chapter_done_event(
    ct: _ChapterTiming,
    ch: dict,
    completed: int,
    total: int,
    actual_ms: int,
    seg_count: int,
    match_pct: float,
) -> dict:
    return {
        "event": "align_chapter_done",
        "chapter": ct.chapter_idx + 1,
        "progress": completed,
        "completed": completed,
        "total": total,
        "title": ch["title"],
        "duration_ms": actual_ms,
        "segments": seg_count,
        "match_pct": match_pct,
    }


def _validate_alignment_quality(
    timings: list[_ChapterTiming],
    windows: list[tuple[int, int]],
    total_audio_ms: int,
    word_times: dict[int, tuple[int, int]],
    *,
    min_match_pct: float = MIN_OVERALL_MATCH_PCT,
    chapter_stats: list[tuple[int, str, int]] | None = None,
) -> tuple[float, float]:
    """Validate that alignment represents a genuine same-edition match before writing outputs.

    Catches different translations (typically 25-66% shared words), unmarked abridged editions,
    truncated/single-volume audiobooks missing trailing EPUB chapters, and illustrated/excerpt EPUBs
    where only a tiny fraction of a long audiobook matches.
    Returns `(overall_match_pct, audio_coverage_pct)`.
    """
    total_book_words = sum(ct.total_words for ct in timings)
    total_matched_words = sum(ct.matched_words for ct in timings)
    overall_match_pct = round(100.0 * total_matched_words / total_book_words, 1) if total_book_words else 0.0
    aligned_audio_ms = sum(max(0, we - ws) for ws, we in windows)
    audio_coverage_pct = (
        round(min(100.0, 100.0 * aligned_audio_ms / total_audio_ms), 1)
        if total_audio_ms > 0
        else 100.0
    )

    if min_match_pct > 0 and total_book_words >= 50 and overall_match_pct < min_match_pct:
        # Allow a single-chapter EPUB whose spoken body matched verbatim (>=85% inside its matched span)
        # while unread front/back matter (e.g. an Appendix in the same HTML file) lowered the whole-file %.
        single_ch_appendix_ok = False
        if len(timings) == 1 and audio_coverage_pct >= 80.0:
            ct0 = timings[0]
            matched_wis = [
                wi
                for seg, _, _, _ in ct0.raw_segments
                for wi in range(seg.word_start, seg.word_end)
                if wi in word_times
            ]
            if matched_wis:
                span_words = matched_wis[-1] - matched_wis[0] + 1
                if span_words >= 50 and (100.0 * ct0.matched_words / span_words) >= MIN_SINGLE_CHAPTER_SPAN_MATCH_PCT:
                    single_ch_appendix_ok = True
        if not single_ch_appendix_ok:
            raise RuntimeError(
                f"Alignment match too low ({overall_match_pct:.1f}% word match across "
                f"{len(timings)} chapter(s), minimum {min_match_pct:.0f}%). "
                f"The audiobook and EPUB are likely different translations, an abridged edition, "
                f"or different books. Unlink them and pair matching editions."
            )

    if min_match_pct > 0 and total_audio_ms >= MIN_AUDIO_COVERAGE_CHECK_MS and audio_coverage_pct < MIN_AUDIO_COVERAGE_PCT:
        raise RuntimeError(
            f"Aligned text covers only {audio_coverage_pct:.1f}% of the audiobook "
            f"({aligned_audio_ms / 60000:.1f} min of {total_audio_ms / 60000:.1f} min, "
            f"{total_matched_words} matched words across {len(timings)} chapter(s)). "
            f"The EPUB may be an illustrated/image-heavy edition, excerpt, or different edition from the audiobook."
        )

    if min_match_pct > 0 and chapter_stats:
        book_coverage_pct, aligned_body_words, effective_book_words, unaligned_body_chapters = _compute_book_coverage(
            timings, chapter_stats
        )
        if (
            effective_book_words >= MIN_BOOK_COVERAGE_CHECK_WORDS
            and unaligned_body_chapters >= 1
            and book_coverage_pct < MIN_BOOK_COVERAGE_PCT
        ):
            raise RuntimeError(
                f"Audiobook covers only {book_coverage_pct:.1f}% of the EPUB's body text "
                f"({aligned_body_words:,} of {effective_book_words:,} words across {len(timings)} aligned chapter(s); "
                f"{unaligned_body_chapters} body chapter(s) have no matching audio, minimum {MIN_BOOK_COVERAGE_PCT:.0f}%). "
                f"The audiobook may be abridged, missing trailing tracks, or only one volume of a multi-volume EPUB."
            )

    return overall_match_pct, audio_coverage_pct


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
    min_match_pct: float = MIN_OVERALL_MATCH_PCT,
    json_progress: bool = False,
    emit: Callable[[dict], None] | None = None,
    transcriber: CTCTranscriber | None = None,
) -> dict:
    """Align an existing audiobook to an extracted EPUB `book`.

    When `zero_copy=True` and every source track supports sample-accurate browser seeking,
    skips writing `out/audio/*.m4a` and emits `alignment.json` v2 with per-chapter track `clips`
    referencing the external audio tracks directly (unindexed formats like MP3 still materialize
    per-chapter faststart `.m4a` files while keeping `source="external"`).
    """
    if not book.has_epub:
        raise ValueError(f"Book {book.dir.name!r} has no extracted EPUB; pass --epub to extract first.")

    segments, book_words = _load_book_segments(book)
    if not segments or not book_words:
        raise ValueError(
            f"Book {book.dir.name!r} has no extractable text chapters to align "
            f"(it may be an image-only, scanned, or graphic-novel EPUB)."
        )

    send_ev = emit or (emit_event if json_progress else None)
    t_start = time.time()

    is_external = bool(zero_copy)
    preserve_order = bool(is_external and track_ids)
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

    cache_path = book.out / "align_transcript_cache.json"
    fingerprint = transcript_fingerprint(probe, model_id)
    cached_by_track = load_cached_transcript(cache_path, fingerprint) if use_cache else {}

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

                words = tr_engine.transcribe_track(tr, ti, on_progress=_on_track_progress if send_ev else None)
                cached_by_track[ti] = words
                dirty_cache_tracks += 1
                now_mono = time.monotonic()
                if use_cache and (
                    dirty_cache_tracks >= TRANSCRIPT_CACHE_SAVE_EVERY_TRACKS
                    or (now_mono - last_cache_save) >= TRANSCRIPT_CACHE_SAVE_INTERVAL_S
                ):
                    save_cached_transcript(cache_path, fingerprint, model_id, cached_by_track)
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
                save_cached_transcript(cache_path, fingerprint, model_id, cached_by_track)
            except OSError:
                pass
        if own_transcriber:
            tr_engine.unload()
        else:
            clear_device_cache()

    asr_wall = time.time() - t_asr0

    t_match0 = time.time()
    word_times = align_words(book_words, all_audio_words)
    timings = _compute_chapter_timings(book, segments, word_times, audio_words=all_audio_words)
    if not timings:
        raise RuntimeError(
            "Could not align audiobook to EPUB text (too few matching words). "
            "Check that the audio files belong to the same book and language."
        )
    match_wall = time.time() - t_match0

    chapter_word_counts: dict[int, int] = defaultdict(int)
    for seg in segments:
        chapter_word_counts[seg.chapter_idx] += seg.word_end - seg.word_start
    chapter_stats = [
        (i, str(ch.get("title") or "").strip(), chapter_word_counts.get(i, 0))
        for i, ch in enumerate(book.chapters)
    ]

    windows = _compute_chapter_audio_windows(timings, probe.tracks)
    overall_match_pct, audio_coverage_pct = _validate_alignment_quality(
        timings,
        windows,
        probe.total_duration_ms,
        word_times,
        min_match_pct=min_match_pct,
        chapter_stats=chapter_stats,
    )
    book_coverage_pct = _compute_book_coverage(timings, chapter_stats)[0]
    total_timings = len(timings)
    aligned_chapters: list[dict] = []
    chapter_reports: list[dict] = []
    tracks_manifest: list[dict] | None = None

    if is_external and track_ids is not None and len(track_ids) != len(probe.tracks):
        raise ValueError(
            f"External track_ids count ({len(track_ids)}) does not match probed tracks ({len(probe.tracks)})"
        )
    use_v2_clips = is_external and _tracks_support_zero_copy_seek(probe.tracks)

    if use_v2_clips:
        eff_track_ids = list(track_ids) if track_ids is not None else [f"t{i:03d}" for i in range(len(probe.tracks))]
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
            clips = compute_chapter_clips(probe.tracks, eff_track_ids, win_s, win_e)
            if not clips:
                continue
            actual_ms = sum(c["track_end_ms"] - c["track_start_ms"] for c in clips)
            out_segs = _build_chapter_segments_payload(ct.raw_segments, win_s, actual_ms)
            aligned_entry, report_entry, match_pct = _build_chapter_records(
                ct, ch, stem, f"tracks/{clips[0]['track_file']}", actual_ms, out_segs, clips=clips
            )
            aligned_chapters.append(aligned_entry)
            chapter_reports.append(report_entry)
            if send_ev:
                send_ev(_chapter_done_event(ct, ch, pos, total_timings, actual_ms, len(out_segs), match_pct))

        clear_stale_outputs(book, include_audio=True)
        write_external_tracks(book, external_tracks_map)
    else:
        audio_dir = book.out / "audio"
        audio_dir.mkdir(parents=True, exist_ok=True)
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
            aligned_entry, report_entry, match_pct = _build_chapter_records(
                ct, ch, stem, f"audio/{m4a_path.name}", actual_ms, out_segs
            )
            with emit_lock:
                done_chapters += 1
                if send_ev:
                    send_ev(_chapter_done_event(ct, ch, done_chapters, total_timings, actual_ms, len(out_segs), match_pct))
            return pos, aligned_entry, report_entry

        mat_items = [(pos, ct, win) for pos, (ct, win) in enumerate(zip(timings, windows), 1)]
        workers = parallel_workers(total_timings)
        if send_ev and total_timings > 0:
            send_ev({"event": "align_materialize_start", "total": total_timings, "workers": workers})
        if workers > 1:
            with ThreadPoolExecutor(max_workers=workers) as ex:
                mat_results = list(ex.map(_materialize_one, mat_items))
        else:
            mat_results = [_materialize_one(it) for it in mat_items]

        mat_results.sort(key=lambda r: r[0])
        aligned_chapters = [r[1] for r in mat_results]
        chapter_reports = [r[2] for r in mat_results]

        for existing in audio_dir.glob("*.m4a"):
            if existing.name not in target_m4a_names:
                existing.unlink(missing_ok=True)

        clear_stale_outputs(book, include_audio=False)
        clear_external_tracks(book)

    cover_name = "" if book.meta.get("cover") else extract_cover(probe, book.dir)
    toml_updates = {"audio_source": toml_str("imported")}
    if eff_narrator:
        toml_updates["narrator"] = toml_str(eff_narrator)
    if cover_name:
        toml_updates["cover"] = toml_str(cover_name)
    patch_book_toml(book.dir / "book.toml", toml_updates, after_key="author", only_if_empty={"cover"})

    sample_rate = probe.tracks[0].sample_rate if probe.tracks else 24000
    align_lang = book.meta.get("language") or book.meta.get("lang") or "en"
    align_doc = build_alignment_doc(
        source="external" if is_external else "imported",
        engine=model_id,
        sample_rate=sample_rate,
        narrator=eff_narrator,
        voice="",
        lang=align_lang,
        speed=1.0,
        tracks=(tracks_manifest or []) if use_v2_clips else None,
        chapters=aligned_chapters,
    )
    write_alignment(book.alignment_path, align_doc)

    total_wall = time.time() - t_start
    aligned_idxs = {ct.chapter_idx for ct in timings}
    unaligned_chapters = [
        {"index": i + 1, "title": ch["title"], "file": ch["file"]}
        for i, ch in enumerate(book.chapters)
        if i not in aligned_idxs
    ]

    summary = {
        "event": "align_done",
        "book_dir": str(book.dir),
        "slug": book.dir.name,
        "model": model_id,
        "narrator": eff_narrator,
        "zero_copy": use_v2_clips,
        "aligned_chapters": len(aligned_chapters),
        "total_chapters": len(book.chapters),
        "unaligned_chapters": unaligned_chapters,
        "audio_s": round(probe.total_duration_ms / 1000.0, 2),
        "audio_coverage_pct": audio_coverage_pct,
        "book_coverage_pct": book_coverage_pct,
        "asr_wall_s": round(asr_wall, 2),
        "match_wall_s": round(match_wall, 2),
        "wall_s": round(total_wall, 2),
        "overall_match_pct": overall_match_pct,
        "alignment": str(book.alignment_path),
        "chapters": chapter_reports,
    }
    if send_ev:
        send_ev(summary)
    else:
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


def _stage_m4a_copies(src_dir: Path, prefix: str) -> Path:
    stage = Path(tempfile.mkdtemp(prefix=prefix))
    try:
        for f in sorted(src_dir.glob("*.m4a")):
            shutil.copy2(f, stage / f.name)
    except BaseException:
        shutil.rmtree(stage, ignore_errors=True)
        raise
    return stage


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
    books_dir: Path | None = None,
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
            ref_dir = resolve_book_dir(book_ref, books_dir=books_dir)
            if not (ref_dir / "book.toml").exists():
                book_dir = extract_epub(
                    epub_path,
                    slug=slug or Path(book_ref).name,
                    force=force_extract,
                    copy_epub=copy_epub,
                    books_dir=books_dir,
                )
                book = Book.load(str(book_dir))
            else:
                existing = Book.load(book_ref, books_dir=books_dir)
                if inherited_narrator is None and existing.narrator:
                    inherited_narrator = existing.narrator
                if not effective_audio:
                    if existing.source_audio_dir.exists() and any(existing.source_audio_dir.iterdir()):
                        effective_audio = [existing.source_audio_dir]
                    else:
                        src_dir = existing.out / "audio"
                        if not src_dir.exists() or not any(src_dir.glob("*.m4a")):
                            raise ValueError(f"No audio files supplied and none found in {src_dir}")
                        temp_audio_stage = _stage_m4a_copies(src_dir, "varrovox-upgrade-audio-")
                        effective_audio = [temp_audio_stage]
                # Preserve user-edited book.toml when an EPUB book was pre-created unextracted,
                # but rewrite audio-only book.toml so newly attached EPUB chapters replace audio tracks.
                is_audio_only_upgrade = (
                    existing.audio_source == "imported"
                    and not existing.has_epub
                    and bool(existing.chapters)
                )
                want_force = force_extract or is_audio_only_upgrade
                book_dir = extract_epub(
                    epub_path,
                    slug=existing.dir.name,
                    force=want_force,
                    copy_epub=copy_epub,
                    books_dir=books_dir,
                )
                book = Book.load(str(book_dir))
        elif epub_path:
            book_dir = extract_epub(
                epub_path,
                slug=slug,
                force=force_extract,
                copy_epub=copy_epub,
                books_dir=books_dir,
            )
            book = Book.load(str(book_dir))
        elif book_ref:
            book = Book.load(book_ref, books_dir=books_dir)
        else:
            raise ValueError("Provide either an existing book or --epub <file.epub>")

        if not effective_audio:
            if book.source_audio_dir.exists() and any(book.source_audio_dir.iterdir()):
                effective_audio = [book.source_audio_dir]
            elif book.audio_source == "imported" and (book.out / "audio").exists() and any((book.out / "audio").glob("*.m4a")):
                temp_audio_stage = _stage_m4a_copies(book.out / "audio", "varrovox-realign-audio-")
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
                temp_audio_stage = _stage_m4a_copies(book.out / "audio", "varrovox-realign-audio-")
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
