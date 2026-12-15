"""Render narration scripts to chapter WAVs + M4As + alignment.json, plus `say` and `proof` clips."""
from __future__ import annotations

import contextlib
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path
from typing import Callable

import numpy as np
import soundfile as sf

try:
    import fcntl
except ImportError:  # pragma: no cover - Windows fallback
    fcntl = None  # type: ignore[assignment]

from .book import Book
from .text import Lexicon, ScriptBlock, parse_script_blocks
from .tts import (
    SR,
    Kokoro,
    clear_device_cache,
    flush_tts_cache_writes,
    maybe_prune_tts_cache_async,
    silence,
    soft_limit,
)


def voice_for(book: Book) -> tuple[Kokoro, Lexicon]:
    m = book.meta
    return Kokoro(m["voice"], m["lang"], float(m.get("speed", 1.0))), Lexicon(book.lexicon_paths(), m["lang"])


def _load_segment_index(book: Book) -> dict[str, dict]:
    if not book.segments_path.exists():
        return {}
    data = json.loads(book.segments_path.read_text(encoding="utf-8"))
    return {s["id"]: s for s in data.get("segments", [])}


_AAC_ENCODER_LOCK = threading.Lock()
_AAC_ENCODER_CACHE: str | None = None


def _select_aac_encoder() -> str:
    """Prefer macOS hardware-accelerated CoreAudio `aac_at` when available (exact duration, ~2x faster)."""
    global _AAC_ENCODER_CACHE
    with _AAC_ENCODER_LOCK:
        if _AAC_ENCODER_CACHE is not None:
            return _AAC_ENCODER_CACHE
        chosen = "aac"
        if sys.platform == "darwin":
            try:
                r = subprocess.run(
                    ["ffmpeg", "-hide_banner", "-encoders"],
                    capture_output=True,
                    text=True,
                    timeout=5,
                )
                if r.returncode == 0 and " aac_at " in r.stdout:
                    chosen = "aac_at"
            except Exception:
                pass
        _AAC_ENCODER_CACHE = chosen
        return chosen


def encode_chapter_m4a(wav_path: Path, m4a_path: Path) -> int:
    """Encode a chapter WAV to 64kbps mono AAC (.m4a) with exact duration and `-movflags +faststart`,
    returning actual probed duration in milliseconds.
    """
    m4a_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = m4a_path.with_suffix(".tmp.m4a")
    codec = _select_aac_encoder()
    cmd = [
        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
        "-i", str(wav_path),
        "-c:a", codec, "-b:a", "64k", "-ac", "1",
        "-movflags", "+faststart",
        str(tmp_path),
    ]
    r = subprocess.run(cmd, capture_output=True, text=True)
    if r.returncode:
        tmp_path.unlink(missing_ok=True)
        raise SystemExit(f"ffmpeg chapter m4a encoding failed:\n{r.stderr[-2000:]}")
    os.replace(tmp_path, m4a_path)
    return probe_duration_ms(m4a_path, wav_fallback=wav_path)


def encode_pcm_to_m4a(audio: np.ndarray, m4a_path: Path, *, sample_rate: int = SR) -> int:
    """Stream float32 mono PCM directly into `ffmpeg` stdin -> 64kbps mono AAC (.m4a),
    avoiding writing hundreds of MB of temporary uncompressed WAV audio to disk.
    """
    m4a_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = m4a_path.with_suffix(".tmp.m4a")
    codec = _select_aac_encoder()
    cmd = [
        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
        "-f", "s16le", "-ar", str(int(sample_rate)), "-ac", "1",
        "-i", "pipe:0",
        "-c:a", codec, "-b:a", "64k", "-ac", "1",
        "-movflags", "+faststart",
        str(tmp_path),
    ]
    proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    stderr_chunks: list[bytes] = []

    def _drain_stderr():
        assert proc.stderr is not None
        stderr_chunks.append(proc.stderr.read())

    err_thread = threading.Thread(target=_drain_stderr, daemon=True)
    err_thread.start()
    broken_pipe = False
    try:
        assert proc.stdin is not None
        chunk_samples = int(sample_rate) * 2  # ~96 KB per write
        n = len(audio)
        for off in range(0, n, chunk_samples):
            seg = audio[off : off + chunk_samples]
            pcm = np.clip(seg * 32767.0, -32768.0, 32767.0).astype("<i2").tobytes()
            try:
                proc.stdin.write(pcm)
            except BrokenPipeError:
                broken_pipe = True
                break
        try:
            proc.stdin.close()
        except OSError:
            pass
    finally:
        rc = proc.wait()
        err_thread.join(timeout=5.0)
        if proc.stderr is not None:
            try:
                proc.stderr.close()
            except OSError:
                pass

    if rc != 0 or broken_pipe:
        tmp_path.unlink(missing_ok=True)
        err_text = b"".join(stderr_chunks).decode("utf-8", errors="replace")[-2000:]
        raise SystemExit(f"ffmpeg piped chapter m4a encoding failed (rc={rc}):\n{err_text}")

    os.replace(tmp_path, m4a_path)
    dur_ms = probe_duration_ms(m4a_path)
    if dur_ms <= 0 and len(audio) > 0:
        dur_ms = round(len(audio) * 1000 / sample_rate)
    return dur_ms


def probe_duration_ms(audio_path: Path, wav_fallback: Path | None = None) -> int:
    r = subprocess.run(
        [
            "ffprobe", "-v", "error",
            "-show_entries", "format=duration",
            "-of", "default=noprint_wrappers=1:nokey=1",
            str(audio_path),
        ],
        capture_output=True, text=True,
    )
    if r.returncode == 0 and r.stdout.strip():
        try:
            return round(float(r.stdout.strip()) * 1000)
        except ValueError:
            pass
    if wav_fallback and wav_fallback.exists():
        info = sf.info(wav_fallback)
        return round(info.frames * 1000 / info.samplerate)
    return 0


def render_chapter(
    book: Book,
    chapter: dict,
    tts: Kokoro,
    lex: Lexicon,
    seg_index: dict[str, dict] | None = None,
    on_chunk: Callable[[int, int], None] | None = None,
) -> tuple[np.ndarray, list[dict]]:
    """Render one chapter script and return `(audio_float32, aligned_segments)`."""
    blocks: list[ScriptBlock] = parse_script_blocks(book.script(chapter).read_text(encoding="utf-8"))
    seg_index = seg_index or {}

    parts: list[np.ndarray] = [silence(book.pause("chapter_start"))]
    cursor = len(parts[0])
    aligned: list[dict] = []

    block_weights = [
        sum(max(1, len(ln.text)) for ln in b.lines) if b.kind != "section" else 0
        for b in blocks
    ]
    total_weight = sum(block_weights)
    done_weight = 0
    last_reported = 0

    for i, blk in enumerate(blocks):
        if blk.kind == "section":
            s = silence(book.pause("section"))
            parts.append(s)
            cursor += len(s)
            continue
        if blk.kind == "subheading" and i and blocks[i - 1].kind != "section":
            s = silence(book.pause("section"))
            parts.append(s)
            cursor += len(s)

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
        parts.append(audio)
        for sp in spans:
            start_ms = round((cursor + sp.start_sample) * 1000 / SR)
            end_ms = round((cursor + sp.end_sample) * 1000 / SR)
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
        cursor += len(audio)
        done_weight += blk_weight
        if on_chunk is not None and total_weight > 0 and done_weight > last_reported:
            last_reported = done_weight
            on_chunk(done_weight, total_weight)

        nxt = blocks[i + 1].kind if i + 1 < len(blocks) else None
        if nxt in (None, "section", "subheading"):
            continue
        pause_key = {"heading": "heading", "subheading": "subheading"}.get(blk.kind, "paragraph")
        s = silence(book.pause(pause_key))
        parts.append(s)
        cursor += len(s)

    end_sil = silence(book.pause("chapter_end"))
    parts.append(end_sil)
    total_samples = sum(len(p) for p in parts)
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
    return soft_limit(out, in_place=True), aligned


@contextlib.contextmanager
def _alignment_file_lock(out_dir: Path):
    """Cross-process advisory lock coordinating `alignment.json` writes between Python and Go."""
    out_dir.mkdir(parents=True, exist_ok=True)
    if fcntl is None:
        yield
        return
    lock_path = out_dir / ".alignment.lock"
    fd = os.open(str(lock_path), os.O_CREAT | os.O_RDWR, 0o644)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        try:
            yield
        finally:
            fcntl.flock(fd, fcntl.LOCK_UN)
    finally:
        os.close(fd)


def _merge_and_write_alignment(book: Book, updated_chapters: dict[str, dict]):
    """Atomically merge `updated_chapters` (keyed by chapter `file`) into `out/alignment.json`."""
    book.alignment_path.parent.mkdir(parents=True, exist_ok=True)
    with _alignment_file_lock(book.alignment_path.parent):
        existing_by_file: dict[str, dict] = {}
        if book.alignment_path.exists():
            try:
                old = json.loads(book.alignment_path.read_text(encoding="utf-8"))
                for ch in old.get("chapters", []):
                    if ch.get("file"):
                        existing_by_file[ch["file"]] = ch
            except Exception:
                pass

        existing_by_file.update(updated_chapters)
        ordered_chapters = []
        for idx, ch in enumerate(book.chapters, 1):
            fname = ch["file"]
            if fname in existing_by_file:
                rec = dict(existing_by_file[fname])
                rec["index"] = idx
                rec["title"] = ch["title"]
                ordered_chapters.append(rec)

        doc = {
            "version": 1,
            "sample_rate": SR,
            "voice": book.meta["voice"],
            "lang": book.meta["lang"],
            "speed": float(book.meta.get("speed", 1.0)),
            "chapters": ordered_chapters,
        }
        fd, tmp_name = tempfile.mkstemp(dir=book.alignment_path.parent, suffix=".tmp")
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as f:
                json.dump(doc, f, ensure_ascii=False, indent=2)
                f.write("\n")
            os.replace(tmp_name, book.alignment_path)
        except Exception:
            Path(tmp_name).unlink(missing_ok=True)
            raise


def _emit_json(payload: dict):
    print(json.dumps(payload, ensure_ascii=False), flush=True)


def render(
    book: Book,
    only: set[int] | None = None,
    json_progress: bool = False,
    tts: Kokoro | None = None,
    emit: Callable[[dict], None] | None = None,
) -> dict:
    if tts is None:
        tts, lex = voice_for(book)
    else:
        lex = Lexicon(book.lexicon_paths(), book.meta["lang"])
    send_ev = emit or (_emit_json if json_progress else None)
    seg_index = _load_segment_index(book)
    (book.out / "wav").mkdir(parents=True, exist_ok=True)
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
            audio, segments = render_chapter(book, ch, tts, lex, seg_index=seg_index, on_chunk=on_chunk)
        finally:
            clear_device_cache()
        tmp_wav = wav_path.with_suffix(".tmp.wav")
        try:
            sf.write(tmp_wav, audio, SR, subtype="PCM_16", format="WAV")
            os.replace(tmp_wav, wav_path)
        except Exception:
            tmp_wav.unlink(missing_ok=True)
            raise
        wav_ms = round(len(audio) * 1000 / SR)
        m4a_ms = encode_chapter_m4a(wav_path, m4a_path)

        # Clamp segment end_ms to actual encoded m4a duration
        for seg in segments:
            if m4a_ms > 0:
                seg["start_ms"] = min(seg["start_ms"], m4a_ms)
                seg["end_ms"] = min(seg["end_ms"], m4a_ms)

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
        # Persist incrementally so partial progress survives interruption
        _merge_and_write_alignment(book, updated_chapters)
        flush_tts_cache_writes()
        maybe_prune_tts_cache_async()

        secs, wall = len(audio) / SR, time.time() - t0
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


def say(book: Book, text: str, raw: bool = False):
    tts, lex = voice_for(book)
    spoken = text if raw else lex.apply(text)
    _, chunks = tts.phonemize(spoken)
    print(" ".join(ps for _, ps in chunks))
    book.out.mkdir(exist_ok=True)
    sf.write(book.out / "say.wav", tts.speak(spoken), SR, subtype="PCM_16")
    print(f"-> {book.out / 'say.wav'}")


def proof(book: Book, compare: bool = False):
    """One clip with every lexicon example, so all pronunciation fixes can be checked in one listen."""
    tts, lex = voice_for(book)
    parts, listing = [silence(0.3)], []
    for e in lex.entries.values():
        if not e.example:
            continue
        if compare:
            parts += [tts.speak(e.example), silence(0.5)]
        parts += [tts.speak(lex.apply(e.example)), silence(1.0)]
        _, chunks = tts.phonemize(lex.apply(e.example))
        listing.append(f"{e.word:18s} {e.example}\n{'':18s} {' '.join(ps for _, ps in chunks)}")
    book.out.mkdir(exist_ok=True)
    sf.write(book.out / "proof.wav", np.concatenate(parts), SR, subtype="PCM_16")
    print("\n".join(listing))
    print(f"-> {book.out / 'proof.wav'}" + ("  (each example: before, then after)" if compare else ""))
