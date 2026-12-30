"""Shared `alignment.json` / `external_tracks.json` schema, locking, and clamping helpers."""
from __future__ import annotations

import contextlib
import json
import os
from pathlib import Path
from typing import Sequence

try:
    import fcntl
except ImportError:  # pragma: no cover - Windows fallback
    fcntl = None  # type: ignore[assignment]

from .book import Book, atomic_write_json


@contextlib.contextmanager
def alignment_file_lock(out_dir: Path):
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


def clamp_segments_to_duration(segments: list[dict], duration_ms: int) -> None:
    """Clamp segment `start_ms` / `end_ms` in-place to the actual encoded chapter duration."""
    if duration_ms <= 0:
        return
    for seg in segments:
        seg["start_ms"] = min(seg["start_ms"], duration_ms)
        seg["end_ms"] = min(seg["end_ms"], duration_ms)


def build_alignment_doc(
    *,
    source: str,
    sample_rate: int,
    voice: str,
    lang: str,
    speed: float,
    chapters: list[dict],
    narrator: str | None = None,
    engine: str | None = None,
    tracks: list[dict] | None = None,
) -> dict:
    doc: dict = {
        "version": 2 if tracks is not None else 1,
        "source": source,
    }
    if engine is not None:
        doc["engine"] = engine
    doc["sample_rate"] = sample_rate
    if narrator is not None:
        doc["narrator"] = narrator
    doc["voice"] = voice
    doc["lang"] = lang
    doc["speed"] = float(speed)
    if tracks is not None:
        doc["tracks"] = tracks
    doc["chapters"] = chapters
    return doc


def write_alignment(path: Path, doc: dict) -> None:
    """Atomically write `alignment.json` while holding the cross-process `.alignment.lock`."""
    path.parent.mkdir(parents=True, exist_ok=True)
    with alignment_file_lock(path.parent):
        atomic_write_json(path, doc)


def merge_and_write_alignment(
    book: Book,
    updated_chapters: dict[str, dict],
    *,
    sample_rate: int = 24000,
) -> None:
    """Atomically merge `updated_chapters` (keyed by chapter `file`) into `out/alignment.json`."""
    book.alignment_path.parent.mkdir(parents=True, exist_ok=True)
    with alignment_file_lock(book.alignment_path.parent):
        existing_by_file: dict[str, dict] = {}
        if book.alignment_path.exists():
            try:
                old = json.loads(book.alignment_path.read_text(encoding="utf-8"))
            except (json.JSONDecodeError, ValueError) as exc:
                raise RuntimeError(
                    f"Existing {book.alignment_path} is corrupt; refusing to overwrite previously rendered chapters: {exc}"
                ) from exc
            if not isinstance(old, dict):
                raise RuntimeError(
                    f"Existing {book.alignment_path} has unexpected root type {type(old).__name__}; refusing to overwrite."
                )
            for ch in old.get("chapters", []):
                if isinstance(ch, dict) and ch.get("file"):
                    existing_by_file[ch["file"]] = ch

        existing_by_file.update(updated_chapters)
        ordered_chapters = []
        for idx, ch in enumerate(book.chapters, 1):
            fname = ch["file"]
            if fname in existing_by_file:
                rec = dict(existing_by_file[fname])
                rec["index"] = idx
                rec["title"] = ch["title"]
                ordered_chapters.append(rec)

        doc = build_alignment_doc(
            source="tts",
            sample_rate=sample_rate,
            voice=book.meta["voice"],
            lang=book.meta["lang"],
            speed=float(book.meta.get("speed", 1.0)),
            chapters=ordered_chapters,
        )
        atomic_write_json(book.alignment_path, doc)


def external_tracks_path(book: Book) -> Path:
    return book.out / "external_tracks.json"


def write_external_tracks(book: Book, tracks_map: list[dict]) -> None:
    atomic_write_json(external_tracks_path(book), {"version": 1, "tracks": tracks_map})


def clear_external_tracks(book: Book) -> None:
    external_tracks_path(book).unlink(missing_ok=True)


def read_external_tracks(book: Book) -> list[dict]:
    ext_json = external_tracks_path(book)
    if not ext_json.exists():
        return []
    try:
        doc = json.loads(ext_json.read_text(encoding="utf-8"))
    except (json.JSONDecodeError, ValueError) as exc:
        raise RuntimeError(f"Corrupt external tracks manifest {ext_json}: {exc}") from exc
    if not isinstance(doc, dict):
        raise RuntimeError(f"Invalid external tracks manifest {ext_json}")
    return list(doc.get("tracks", []))


def compute_chapter_clips(
    tracks: Sequence[object],
    track_ids: Sequence[str],
    win_s: int,
    win_e: int,
) -> list[dict]:
    """Compute zero-copy `alignment.json` v2 clip spans intersecting `[win_s, win_e]` on the global timeline."""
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
