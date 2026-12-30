"""Render narration scripts to chapter WAVs + M4As + alignment.json, plus `say` and `proof` clips."""
from __future__ import annotations

import os
import tempfile
import time
from pathlib import Path
from typing import Callable

import numpy as np
import soundfile as sf

from .alignment import clamp_segments_to_duration, merge_and_write_alignment
from .book import Book, emit_event, load_segments_index
from .device import clear_device_cache, parse_voice_spec, validate_speed
from .media import encode_chapter_m4a
from .text import Lexicon, ScriptBlock, clean, parse_script_blocks
from .tts import (
    SR,
    Kokoro,
    apply_edge_fade,
    flush_tts_cache_writes,
    maybe_prune_tts_cache_async,
    silence,
    soft_limit,
    voice_for,
)


def _atomic_write_wav(dst: Path, audio: np.ndarray, sample_rate: int = SR) -> None:
    dst.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.wav", dir=str(dst.parent))
    os.close(fd)
    tmp_wav = Path(tmp_name)
    try:
        sf.write(tmp_wav, audio, sample_rate, subtype="PCM_16", format="WAV")
        os.chmod(tmp_wav, 0o644)
        os.replace(tmp_wav, dst)
    except BaseException:
        tmp_wav.unlink(missing_ok=True)
        raise


def render_chapter_stream(
    book: Book,
    chapter: dict,
    tts: Kokoro,
    lex: Lexicon,
    on_audio: Callable[[np.ndarray], None],
    seg_index: dict[str, dict] | None = None,
    on_chunk: Callable[[int, int], None] | None = None,
) -> tuple[int, list[dict]]:
    """Render one chapter script incrementally, streaming soft-limited float32 chunks to `on_audio`.

    Returns `(total_samples, aligned_segments)` while keeping peak audio RAM O(paragraph)
    instead of holding the entire chapter in memory.
    """
    blocks: list[ScriptBlock] = parse_script_blocks(book.script(chapter).read_text(encoding="utf-8"))
    seg_index = seg_index or {}

    cursor = 0
    aligned: list[dict] = []

    def _emit_audio(chunk: np.ndarray) -> None:
        nonlocal cursor
        n = len(chunk)
        if n:
            on_audio(chunk)
            cursor += n

    _emit_audio(silence(book.pause("chapter_start")))

    block_weights = [
        sum(max(1, len(ln.text)) for ln in b.lines) if b.kind != "section" else 0
        for b in blocks
    ]
    total_weight = sum(block_weights)
    done_weight = 0
    last_reported = 0

    for i, blk in enumerate(blocks):
        if blk.kind == "section":
            _emit_audio(silence(book.pause("section")))
            continue
        if blk.kind == "subheading" and i and blocks[i - 1].kind != "section":
            _emit_audio(silence(book.pause("section")))

        is_heading = blk.kind in ("heading", "subheading")
        items = [(ln.seg_id, lex.apply(ln.text, is_heading=is_heading), ln.extra_ids) for ln in blk.lines]
        blk_weight = block_weights[i]
        if on_chunk is not None and total_weight > 0:
            base_weight = done_weight

            def _on_subchunk(chunk_done: int, chunk_total: int, _base=base_weight, _w=blk_weight):
                nonlocal last_reported
                cur = _base + (_w * chunk_done) // max(chunk_total, 1)
                if cur > last_reported:
                    last_reported = cur
                    on_chunk(cur, total_weight)

            audio, spans = tts.speak_aligned(items, on_chunk=_on_subchunk)
        else:
            audio, spans = tts.speak_aligned(items)

        audio = soft_limit(audio, in_place=True)
        start_cursor = cursor
        _emit_audio(audio)
        for sp in spans:
            start_ms = round((start_cursor + sp.start_sample) * 1000 / SR)
            end_ms = round((start_cursor + sp.end_sample) * 1000 / SR)
            entry: dict = {
                "id": sp.seg_id,
                "kind": blk.kind,
                "start_ms": start_ms,
                "end_ms": end_ms,
            }
            if sp.seg_id is None:
                entry["spoken_only"] = True
            elif sp.seg_id in seg_index:
                meta = seg_index[sp.seg_id]
                entry["spine_index"] = meta["spine_index"]
                entry["spine_href"] = meta["spine_href"]
            if sp.extra_ids:
                entry["extra_ids"] = list(sp.extra_ids)
            aligned.append(entry)
        done_weight += blk_weight
        if on_chunk is not None and total_weight > 0 and done_weight > last_reported:
            last_reported = done_weight
            on_chunk(done_weight, total_weight)

        nxt = blocks[i + 1].kind if i + 1 < len(blocks) else None
        if nxt in (None, "section", "subheading"):
            continue
        pause_key = {"heading": "heading", "subheading": "subheading"}.get(blk.kind, "paragraph")
        _emit_audio(silence(book.pause(pause_key)))

    _emit_audio(silence(book.pause("chapter_end")))
    return cursor, aligned


def render_chapter_to_wav(
    book: Book,
    chapter: dict,
    tts: Kokoro,
    lex: Lexicon,
    wav_path: Path,
    seg_index: dict[str, dict] | None = None,
    on_chunk: Callable[[int, int], None] | None = None,
) -> tuple[int, list[dict]]:
    """Stream-render one chapter directly to an atomic PCM_16 WAV file without buffering the full chapter in RAM."""
    wav_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.wav", dir=str(wav_path.parent))
    os.close(fd)
    tmp_wav = Path(tmp_name)
    try:
        with sf.SoundFile(tmp_wav, mode="w", samplerate=SR, channels=1, subtype="PCM_16", format="WAV") as wf:
            total_samples, aligned = render_chapter_stream(
                book,
                chapter,
                tts,
                lex,
                wf.write,
                seg_index=seg_index,
                on_chunk=on_chunk,
            )
        os.chmod(tmp_wav, 0o644)
        os.replace(tmp_wav, wav_path)
        return total_samples, aligned
    except BaseException:
        tmp_wav.unlink(missing_ok=True)
        raise


def render_chapter(
    book: Book,
    chapter: dict,
    tts: Kokoro,
    lex: Lexicon,
    seg_index: dict[str, dict] | None = None,
    on_chunk: Callable[[int, int], None] | None = None,
) -> tuple[np.ndarray, list[dict]]:
    """Render one chapter script and return `(audio_float32, aligned_segments)`."""
    parts: list[np.ndarray] = []
    total_samples, aligned = render_chapter_stream(
        book,
        chapter,
        tts,
        lex,
        parts.append,
        seg_index=seg_index,
        on_chunk=on_chunk,
    )
    out = np.empty(total_samples, dtype=np.float32)
    off = 0
    for idx in range(len(parts)):
        seg = parts[idx]
        n_seg = len(seg)
        if n_seg:
            out[off : off + n_seg] = seg
            off += n_seg
        parts[idx] = np.empty(0, dtype=np.float32)
    parts.clear()
    return out, aligned


def render(
    book: Book,
    only: set[int] | None = None,
    json_progress: bool = False,
    tts: Kokoro | None = None,
    emit: Callable[[dict], None] | None = None,
) -> dict:
    if not book.chapters:
        raise ValueError(
            f"Book {book.dir.name!r} has no extractable text chapters to render "
            f"(it may be an image-only, scanned, or graphic-novel EPUB)."
        )
    if tts is None:
        tts, lex = voice_for(book)
    else:
        lex = Lexicon(book.lexicon_paths(), book.meta["lang"])
    send_ev = emit or (emit_event if json_progress else None)
    seg_index = load_segments_index(book)
    wav_dir = book.out / "wav"
    wav_dir.mkdir(parents=True, exist_ok=True)
    # Sweep any stale temp WAVs left behind if a previous render worker was SIGKILLed mid-chapter.
    for stale_tmp in wav_dir.glob(".varrovox-*.tmp.wav"):
        stale_tmp.unlink(missing_ok=True)
    (book.out / "audio").mkdir(parents=True, exist_ok=True)

    target_indices = [i for i in range(len(book.chapters)) if not only or (i + 1) in only]
    total_targets = len(target_indices)
    total_audio = total_wall = 0.0
    updated_chapters: dict[str, dict] = {}

    for pos, i in enumerate(target_indices, 1):
        ch = book.chapters[i]
        stem = book.chapter_stem(ch)
        wav_path = book.chapter_wav(ch)
        m4a_path = book.chapter_audio(ch)

        if send_ev:
            send_ev({
                "event": "chapter_start",
                "chapter": i + 1,
                "progress": pos,
                "total": total_targets,
                "title": ch["title"],
                "file": ch["file"],
            })

        last_pct = 0
        last_emit = 0.0

        def on_chunk(done_units: int, total_units: int):
            nonlocal last_pct, last_emit
            if not send_ev or total_units <= 0:
                return
            pct = min(100, int(done_units * 100 / total_units))
            now = time.monotonic()
            if pct > last_pct and (done_units >= total_units or now - last_emit >= 0.5 or pct >= last_pct + 10):
                last_pct = pct
                last_emit = now
                send_ev({
                    "event": "chapter_progress",
                    "chapter": i + 1,
                    "percent": pct,
                })

        t0, h0, m0 = time.time(), tts.hits, tts.misses
        try:
            total_samples, segments = render_chapter_to_wav(
                book, ch, tts, lex, wav_path, seg_index=seg_index, on_chunk=on_chunk
            )
        finally:
            flush_tts_cache_writes()
            clear_device_cache()
        wav_ms = round(total_samples * 1000 / SR)
        m4a_ms = encode_chapter_m4a(wav_path, m4a_path)
        clamp_segments_to_duration(segments, m4a_ms)

        updated_chapters[ch["file"]] = {
            "index": i + 1,
            "title": ch["title"],
            "file": ch["file"],
            "stem": stem,
            "audio": f"audio/{m4a_path.name}",
            "wav_duration_ms": wav_ms,
            "duration_ms": m4a_ms,
            "segments": segments,
        }
        merge_and_write_alignment(book, updated_chapters, sample_rate=SR)
        maybe_prune_tts_cache_async()

        secs, wall = total_samples / SR, time.time() - t0
        total_audio += secs
        total_wall += wall
        if send_ev:
            send_ev({
                "event": "chapter_done",
                "chapter": i + 1,
                "total": total_targets,
                "title": ch["title"],
                "audio": f"audio/{m4a_path.name}",
                "duration_ms": m4a_ms,
                "segments": len(segments),
                "wall_s": round(wall, 2),
                "chunks_new": tts.misses - m0,
                "chunks_cached": tts.hits - h0,
            })
        else:
            print(
                f"{i + 1:2d} {ch['title'][:48]:48s} {secs / 60:5.1f} min  {wall:5.1f}s  "
                f"chunks: {tts.misses - m0} new, {tts.hits - h0} cached",
                flush=True,
            )

    summary = {
        "event": "render_done",
        "chapters": total_targets,
        "audio_s": round(total_audio, 2),
        "wall_s": round(total_wall, 2),
        "realtime_x": round(total_audio / total_wall, 1) if total_wall else 0.0,
        "alignment": str(book.alignment_path),
    }
    if total_wall:
        if send_ev:
            send_ev(summary)
        else:
            print(
                f"Rendered {total_audio / 60:.1f} min of audio in {total_wall:.0f}s "
                f"({total_audio / total_wall:.1f}x real time) -> {book.out / 'wav'} + {book.out / 'audio'}",
                flush=True,
            )
    return summary


def say(
    book: Book,
    text: str,
    *,
    raw: bool = False,
    voice: str | None = None,
    lang: str | None = None,
    speed: float | None = None,
    override: dict | None = None,
    out_path: Path | str | None = None,
    tts: Kokoro | None = None,
) -> dict:
    """Synthesize a single preview line with optional voice/override settings and write WAV."""
    m = book.meta
    eff_voice = voice or m["voice"]
    parse_voice_spec(eff_voice)
    eff_lang = lang or m["lang"]
    eff_speed = validate_speed(speed if speed is not None else m.get("speed", 1.0))
    extra_entries = [override] if isinstance(override, dict) and override.get("word") else None
    if tts is None:
        tts = Kokoro(eff_voice, eff_lang, eff_speed)

    cleaned = clean(text)
    if raw and not extra_entries:
        spoken = cleaned
    else:
        lex_paths = [] if raw else book.lexicon_paths()
        spoken = Lexicon(lex_paths, eff_lang, extra_entries=extra_entries).apply(cleaned)

    _, chunks = tts.phonemize(spoken)
    if not chunks:
        raise ValueError("No speakable text to synthesize")
    parts = [apply_edge_fade(tts.synth(ps)) for _, ps in chunks]
    audio = soft_limit(np.concatenate(parts))

    dst = Path(out_path) if out_path else (book.out / "say.wav")
    _atomic_write_wav(dst, audio, SR)
    return {
        "phonemes": " ".join(ps for _, ps in chunks),
        "audio_path": str(dst),
        "duration_ms": round(len(audio) * 1000 / SR),
    }


def proof(
    book: Book,
    *,
    compare: bool = True,
    voice: str | None = None,
    lang: str | None = None,
    speed: float | None = None,
    out_path: Path | str | None = None,
    tts: Kokoro | None = None,
) -> dict:
    """Synthesize one clip with every lexicon example so pronunciation fixes can be checked together."""
    m = book.meta
    eff_voice = voice or m["voice"]
    parse_voice_spec(eff_voice)
    eff_lang = lang or m["lang"]
    eff_speed = validate_speed(speed if speed is not None else m.get("speed", 1.0))
    if tts is None:
        tts = Kokoro(eff_voice, eff_lang, eff_speed)

    lex = Lexicon(book.lexicon_paths(), eff_lang)
    parts: list[np.ndarray] = [silence(0.3)]
    entries: list[dict] = []
    for e in lex.entries.values():
        if not e.example:
            continue
        if compare:
            parts += [tts.speak(e.example), silence(0.5)]
        applied = lex.apply(e.example)
        _, chunks = tts.phonemize(applied)
        spoken_parts = [apply_edge_fade(tts.synth(ps)) for _, ps in chunks]
        if spoken_parts:
            parts += [np.concatenate(spoken_parts), silence(1.0)]
        entries.append({
            "word": e.word,
            "example": e.example,
            "phonemes": " ".join(ps for _, ps in chunks),
        })

    audio = soft_limit(np.concatenate(parts))
    dst = Path(out_path) if out_path else (book.out / "proof.wav")
    _atomic_write_wav(dst, audio, SR)
    return {
        "audio_path": str(dst),
        "entries": entries,
        "duration_ms": round(len(audio) * 1000 / SR),
    }
