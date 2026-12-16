"""Audiobook probing, track ordering, chapter slicing/remuxing, and audio-only book import.

Handles single-file audiobooks (`.m4b` with or without chapter markers, `.mp3`, `.opus`, `.flac`)
and multi-file audiobook folders (e.g. `Chapter 1.m4a`..`Chapter 17.m4a`), using only `ffmpeg`/`ffprobe`
(zero ML dependencies). Shared by both standalone `import_audio()` and EPUB forced alignment (`align.py`).
"""
from __future__ import annotations

import json
import math
import os
import re
import shutil
import subprocess
import tempfile
import threading
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable

import numpy as np

from .alignment import build_alignment_doc, write_alignment
from .book import (
    BOOKS,
    book_slug,
    chapter_slug_stem,
    clear_stale_outputs,
    validate_slug,
    write_book_toml,
)
from .media import (
    AAC_CONTAINER_EXTS,
    AUDIO_EXTS,
    COVER_EXTS,
    COVER_NAMES,
    probe_duration_ms,
    run_ffmpeg_aac,
)

_NATURAL_RE = re.compile(r"(\d+)")
_UNABRIDGED_RE = re.compile(r"\s*[\(\[]\s*(?:unabridged|abridged|audiobook)\s*[\)\]]\s*$", re.I)
_YEAR_RE = re.compile(r"\b((?:19|20)\d{2})\b")
_READ_BY_RE = re.compile(r"(?:read|narrated)\s+by\s+([^.;\n]+)", re.I)
_LEADING_INDEX_RE = re.compile(r"^\s*\d{1,3}\s*[.\-_)]\s+")
_ADBL_JUNK_RE = re.compile(r"\|adbl\|", re.I)
_URL_OR_DOMAIN_TITLE_RE = re.compile(
    r"(?:https?://|www\.\S+|^(?:[a-z0-9-]+\.)+(?:com|net|org|io|info|biz|co|uk|ru|de|fr)(?:/\S*)?$)",
    re.I,
)
_WRAPPER_JUNK_RE = re.compile(r"\b(?:mp3wrap|mp3splt)\b", re.I)
_JUNK_TITLE_RE = re.compile(
    r"^(?:(?:disc|disk|cd|track|part|chapter)[_\s\-]*\d+|unknown\s+(?:album|title|book|audiobook)(?:\b|$)|untitled(?:\s+audiobook)?$)",
    re.I,
)
_JUNK_AUTHOR_RE = re.compile(
    r"(?:https?://|www\.\S+|\b(?:mp3wrap|mp3splt|audiobooksforfree)\b|^(?:[a-z0-9-]+\.)+(?:com|net|org|io|info|biz)(?:/\S*)?$)",
    re.I,
)


@dataclass
class EmbeddedChapter:
    title: str
    start_ms: int
    end_ms: int


@dataclass
class AudioTrack:
    path: Path
    duration_ms: int
    codec: str
    sample_rate: int
    channels: int
    bit_rate: int
    tags: dict[str, str] = field(default_factory=dict)
    chapters: list[EmbeddedChapter] = field(default_factory=list)
    has_attached_pic: bool = False
    attached_pic_codec: str = ""
    timeline_start_ms: int = 0
    timeline_end_ms: int = 0


@dataclass
class AudioChapterSpec:
    index: int
    title: str
    source_path: Path
    start_ms: int
    end_ms: int
    duration_ms: int
    whole_file: bool
    codec: str


@dataclass
class AudiobookProbe:
    tracks: list[AudioTrack]
    chapters: list[AudioChapterSpec]
    total_duration_ms: int
    title: str
    author: str
    narrator: str
    year: int
    genre: str
    description: str
    series: str = ""
    series_index: float = 0.0
    cover_path: Path | None = None
    embedded_cover_track: Path | None = None
    embedded_cover_codec: str = ""


def natural_sort_key(text: str) -> list[int | str]:
    """Natural alphanumeric sort key (`Chapter 2.m4a` < `Chapter 10.m4a`)."""
    parts = _NATURAL_RE.split(text.lower())
    return [int(p) if p.isdigit() else p for p in parts]


def _parse_pos_int_tag(val: str | None) -> int | None:
    if not val:
        return None
    head = val.strip().split("/", 1)[0].strip()
    if head.isdigit():
        n = int(head)
        return n if n > 0 else None
    return None


def _parse_disc_tag(val: str | None) -> int:
    if not val:
        return 0
    head = val.strip().split("/", 1)[0].strip()
    return int(head) if head.isdigit() else 0


def _clean_title(raw: str) -> str:
    s = _UNABRIDGED_RE.sub("", (raw or "").strip())
    return " ".join(s.split())


def find_sidecar_cover(inputs: list[Path]) -> Path | None:
    """Look for a cover image alongside input audio files."""
    dirs: list[Path] = []
    seen: set[Path] = set()
    for p in inputs:
        d = p if p.is_dir() else p.parent
        resolved = d.resolve()
        if resolved not in seen and resolved.is_dir():
            seen.add(resolved)
            dirs.append(resolved)

    for d in dirs:
        images = [
            f for f in sorted(d.iterdir(), key=lambda x: natural_sort_key(x.name))
            if f.is_file() and not f.name.startswith(".") and f.suffix.lower() in COVER_EXTS
        ]
        if not images:
            continue
        for pref in COVER_NAMES:
            for img in images:
                if img.stem.lower() == pref or img.stem.lower().startswith(pref):
                    return img
        if len(images) == 1:
            return images[0]
    return None


def discover_audio_files(inputs: list[Path]) -> list[Path]:
    """Collect audio files from explicit file paths and/or directories."""
    files: list[Path] = []
    seen: set[Path] = set()

    def add_file(p: Path):
        if not p.is_file() or p.name.startswith(".") or p.suffix.lower() not in AUDIO_EXTS:
            return
        res = p.resolve()
        if res not in seen:
            seen.add(res)
            files.append(res)

    for raw in inputs:
        p = Path(raw).expanduser()
        if not p.exists():
            raise FileNotFoundError(f"Audio input not found: {raw}")
        if p.is_file():
            add_file(p)
        elif p.is_dir():
            top = sorted(
                (f for f in p.iterdir() if f.is_file() and not f.name.startswith(".") and f.suffix.lower() in AUDIO_EXTS),
                key=lambda x: natural_sort_key(x.name),
            )
            if top:
                for f in top:
                    add_file(f)
            else:
                # Multi-disc folder layout (e.g. Disc 1/, Disc 2/)
                nested = []
                for root, dirs, names in os.walk(p):
                    dirs[:] = sorted((d for d in dirs if not d.startswith(".") and d != "__MACOSX"), key=natural_sort_key)
                    for name in sorted(names, key=natural_sort_key):
                        fp = Path(root) / name
                        if not name.startswith(".") and fp.suffix.lower() in AUDIO_EXTS:
                            nested.append(fp)
                for f in nested:
                    add_file(f)

    if not files:
        raise ValueError(f"No supported audio files found in: {', '.join(str(x) for x in inputs)}")
    return files


def _parse_probe_float(*vals, default: float = 0.0) -> float:
    for v in vals:
        if v is None:
            continue
        s = str(v).strip()
        if not s or s.upper() == "N/A":
            continue
        try:
            f = float(s)
            if f == f:  # reject NaN
                return f
        except (TypeError, ValueError):
            continue
    return default


def _parse_probe_int(*vals, default: int = 0) -> int:
    for v in vals:
        if v is None:
            continue
        s = str(v).strip()
        if not s or s.upper() == "N/A":
            continue
        try:
            return int(s)
        except (TypeError, ValueError):
            try:
                return int(float(s))
            except (TypeError, ValueError):
                continue
    return default


def probe_track(path: Path) -> AudioTrack:
    """Inspect one audio file with `ffprobe` for streams, tags, duration, and embedded chapters."""
    cmd = [
        "ffprobe", "-v", "quiet",
        "-protocol_whitelist", "file",
        "-print_format", "json",
        "-show_format", "-show_streams", "-show_chapters",
        "-i", str(path.resolve()),
    ]
    r = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    if r.returncode != 0 or not r.stdout.strip():
        raise RuntimeError(f"ffprobe failed for {path}: {r.stderr.strip()}")
    info = json.loads(r.stdout)
    fmt = info.get("format", {})
    streams = info.get("streams", [])
    audio_stream = next((s for s in streams if s.get("codec_type") == "audio"), None)
    if audio_stream is None:
        raise ValueError(f"No audio stream found in {path}")

    pic_stream = next(
        (
            s for s in streams
            if s.get("codec_type") == "video"
            and (s.get("disposition", {}).get("attached_pic") == 1 or s.get("codec_name") in ("mjpeg", "png", "webp"))
        ),
        None,
    )

    tags: dict[str, str] = {}
    for src in (audio_stream.get("tags") or {}, fmt.get("tags") or {}):
        for k, v in src.items():
            if v is not None and str(v).strip():
                tags[k.lower()] = str(v).strip()

    dur_sec = _parse_probe_float(fmt.get("duration"), audio_stream.get("duration"), default=0.0)
    duration_ms = max(0, round(dur_sec * 1000))

    raw_chapters = info.get("chapters") or []
    chapters: list[EmbeddedChapter] = []
    for idx, ch in enumerate(raw_chapters, 1):
        try:
            s_ms = max(0, round(float(ch.get("start_time", 0)) * 1000))
            e_ms = max(0, round(float(ch.get("end_time", 0)) * 1000))
        except (TypeError, ValueError):
            continue
        if duration_ms > 0:
            e_ms = min(e_ms, duration_ms)
        if e_ms <= s_ms:
            continue
        ctags = {k.lower(): str(v).strip() for k, v in (ch.get("tags") or {}).items() if v is not None}
        ctitle = ctags.get("title") or f"Chapter {idx}"
        chapters.append(EmbeddedChapter(title=ctitle, start_ms=s_ms, end_ms=e_ms))

    return AudioTrack(
        path=path,
        duration_ms=duration_ms,
        codec=(audio_stream.get("codec_name") or "").lower(),
        sample_rate=max(0, _parse_probe_int(audio_stream.get("sample_rate"), default=0)),
        channels=max(1, _parse_probe_int(audio_stream.get("channels"), default=1)),
        bit_rate=max(0, _parse_probe_int(fmt.get("bit_rate"), audio_stream.get("bit_rate"), default=0)),
        tags=tags,
        chapters=chapters,
        has_attached_pic=pic_stream is not None,
        attached_pic_codec=(pic_stream.get("codec_name") or "").lower() if pic_stream else "",
    )


def sort_tracks(tracks: list[AudioTrack]) -> list[AudioTrack]:
    """Order multi-file tracks reliably by (disc, track) metadata when complete, else natural filename."""
    if len(tracks) <= 1:
        return list(tracks)

    track_nums = [
        _parse_pos_int_tag(t.tags.get("track") or t.tags.get("tracknumber"))
        for t in tracks
    ]
    all_have_track = all(n is not None for n in track_nums)
    if all_have_track:
        disc_track_pairs = [
            (_parse_disc_tag(t.tags.get("disc") or t.tags.get("discnumber")), n)
            for t, n in zip(tracks, track_nums)
        ]
        # Only trust tag sorting if (disc, track) pairs are actually unique across files
        if len(set(disc_track_pairs)) == len(tracks):
            return sorted(
                tracks,
                key=lambda t: (
                    _parse_disc_tag(t.tags.get("disc") or t.tags.get("discnumber")),
                    _parse_pos_int_tag(t.tags.get("track") or t.tags.get("tracknumber")) or 0,
                    natural_sort_key(t.path.name),
                ),
            )

    return sorted(tracks, key=lambda t: natural_sort_key(str(t.path)))


def _is_junk_audio_title(raw: str) -> bool:
    s = (raw or "").strip()
    if not s:
        return True
    return bool(
        _ADBL_JUNK_RE.search(s)
        or _URL_OR_DOMAIN_TITLE_RE.search(s)
        or _WRAPPER_JUNK_RE.search(s)
        or _JUNK_TITLE_RE.search(s)
    )


def _looks_like_blurb_album(raw_album: str, raw_title: str) -> bool:
    a = _clean_title(raw_album)
    t = _clean_title(raw_title)
    if not a or not t or _is_junk_audio_title(t):
        return False
    if len(a) <= 120:
        return False
    if t.lower() in a.lower():
        return False
    return any(p in a for p in (". ", "! ", "? ")) or a.endswith((".", "!", "?"))


def _parse_series_index(tags: dict[str, str], keys: tuple[str, ...]) -> float:
    for k in keys:
        v = (tags.get(k) or "").strip().lstrip("#").split("/", 1)[0].strip()
        if not v:
            continue
        try:
            f = float(v)
            if math.isfinite(f) and f > 0:
                return f
        except ValueError:
            pass
    return 0.0


def _infer_series_tags(tags: dict[str, str]) -> tuple[str, float]:
    series = ""
    for k in ("series", "series_name", "series-name", "mvnm", "movementname", "com.apple.itunes:series"):
        v = (tags.get(k) or "").strip()
        if v:
            series = " ".join(v.split())
            break
    idx = _parse_series_index(
        tags,
        ("series-part", "series_part", "series_index", "mvin", "movement", "com.apple.itunes:series-part"),
    )
    if series and idx == 0.0:
        idx = _parse_series_index(tags, ("part", "com.apple.itunes:part"))
    return series, idx


def _infer_metadata(tracks: list[AudioTrack], inputs: list[Path]) -> tuple[str, str, str, int, str, str, str, float]:
    """Infer `(title, author, narrator, year, genre, description, series, series_index)` from audio tags + path fallback."""
    first = tracks[0]
    tags = first.tags

    # Title: prefer `album` for multi-file audiobooks (since `title` is often "Chapter 1"),
    # but reject Audible Reels URLs (`|adbl|`), Mp3Wrap/domain junk, or promo-blurb album tags.
    raw_album = (tags.get("album") or "").strip()
    raw_track_title = (tags.get("title") or "").strip()
    raw_title = ""
    if raw_album and not _is_junk_audio_title(raw_album) and not raw_album.endswith(":"):
        if len(tracks) == 1 and _looks_like_blurb_album(raw_album, raw_track_title):
            raw_title = raw_track_title
        else:
            raw_title = raw_album
    if not raw_title and len(tracks) == 1 and raw_track_title and not _is_junk_audio_title(raw_track_title) and not raw_track_title.endswith(":"):
        raw_title = raw_track_title
    if not raw_title:
        first_in = Path(inputs[0]).expanduser()
        fallback = first_in.name if first_in.is_dir() else first_in.stem
        raw_title = _LEADING_INDEX_RE.sub("", fallback)
    title = _clean_title(raw_title) or "Untitled Audiobook"

    album_artist = (tags.get("album_artist") or tags.get("albumartist") or "").strip()
    artist = (tags.get("artist") or "").strip()
    composer = tags.get("composer") or tags.get("narrator") or tags.get("performer") or ""

    if _JUNK_AUTHOR_RE.search(album_artist):
        album_artist = ""
    if _JUNK_AUTHOR_RE.search(artist):
        artist = ""

    author = album_artist or artist or ""
    narrator = composer
    if not narrator and artist and album_artist and artist.lower() != album_artist.lower():
        narrator = artist
    if not narrator:
        for field_name in ("comment", "description", "synopsis"):
            m = _READ_BY_RE.search(tags.get(field_name, ""))
            if m:
                narrator = m.group(1).strip()
                break

    year = 0
    for k in ("date", "year", "creation_time"):
        m = _YEAR_RE.search(tags.get(k, ""))
        if m:
            year = int(m.group(1))
            break

    genre = tags.get("genre") or "Audiobook"
    description = tags.get("description") or tags.get("synopsis") or ""
    series, series_index = _infer_series_tags(tags)
    return title, author, narrator, year, genre, description, series, series_index


def probe_audiobook(inputs: list[Path], *, preserve_order: bool = False) -> AudiobookProbe:
    """Discover, probe, sort, and derive chapter specs + metadata for an audiobook."""
    paths = discover_audio_files(inputs)
    if len(paths) > 1:
        with ThreadPoolExecutor(max_workers=min(8, len(paths))) as ex:
            probed = list(ex.map(probe_track, paths))
    else:
        probed = [probe_track(paths[0])]

    tracks = probed if preserve_order else sort_tracks(probed)

    cursor_ms = 0
    for tr in tracks:
        tr.timeline_start_ms = cursor_ms
        cursor_ms += tr.duration_ms
        tr.timeline_end_ms = cursor_ms

    chapters: list[AudioChapterSpec] = []
    use_embedded = any(len(tr.chapters) >= 2 for tr in tracks) or (len(tracks) == 1 and len(tracks[0].chapters) >= 1)
    idx = 0
    for tr in tracks:
        if use_embedded and tr.chapters:
            for ech in tr.chapters:
                idx += 1
                chapters.append(AudioChapterSpec(
                    index=idx,
                    title=ech.title or f"Chapter {idx}",
                    source_path=tr.path,
                    start_ms=ech.start_ms,
                    end_ms=ech.end_ms,
                    duration_ms=ech.end_ms - ech.start_ms,
                    whole_file=(ech.start_ms == 0 and abs(ech.end_ms - tr.duration_ms) <= 100),
                    codec=tr.codec,
                ))
        else:
            idx += 1
            ch_title = tr.tags.get("title") or _clean_title(tr.path.stem) or f"Chapter {idx}"
            # If every track shares the book album title as its `title` tag, prefer the filename stem
            if len(tracks) > 1 and tr.tags.get("album") and ch_title.lower() == tr.tags["album"].lower():
                ch_title = _clean_title(tr.path.stem) or f"Chapter {idx}"
            chapters.append(AudioChapterSpec(
                index=idx,
                title=ch_title,
                source_path=tr.path,
                start_ms=0,
                end_ms=tr.duration_ms,
                duration_ms=tr.duration_ms,
                whole_file=True,
                codec=tr.codec,
            ))

    title, author, narrator, year, genre, description, series, series_index = _infer_metadata(tracks, inputs)
    sidecar_cover = find_sidecar_cover(inputs)
    emb_track = next((tr for tr in tracks if tr.has_attached_pic), None)

    return AudiobookProbe(
        tracks=tracks,
        chapters=chapters,
        total_duration_ms=cursor_ms,
        title=title,
        author=author,
        narrator=narrator,
        year=year,
        genre=genre,
        description=description,
        series=series,
        series_index=series_index,
        cover_path=sidecar_cover,
        embedded_cover_track=emb_track.path if emb_track else None,
        embedded_cover_codec=emb_track.attached_pic_codec if emb_track else "",
    )


def extract_cover(probe: AudiobookProbe, book_dir: Path) -> str:
    """Copy validated sidecar cover or extract embedded cover art into `book_dir`. Returns relative filename or ''."""
    if probe.cover_path and probe.cover_path.exists():
        from .epub import MAX_COVER_BYTES, _validate_raster_cover

        try:
            if probe.cover_path.stat().st_size <= MAX_COVER_BYTES:
                raw = probe.cover_path.read_bytes()
                ext = _validate_raster_cover(raw)
                if ext:
                    dst = book_dir / f"cover{ext}"
                    if probe.cover_path.resolve() != dst.resolve():
                        dst.write_bytes(raw)
                    return dst.name
        except OSError:
            pass

    if probe.embedded_cover_track and probe.embedded_cover_track.exists():
        from .epub import MAX_COVER_BYTES, _validate_raster_cover

        ext = ".png" if probe.embedded_cover_codec == "png" else ".jpg"
        book_dir.mkdir(parents=True, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-cover-", suffix=ext, dir=str(book_dir.resolve()))
        os.close(fd)
        tmp = Path(tmp_name).resolve()
        codec = "copy" if probe.embedded_cover_codec in ("mjpeg", "png") else "mjpeg"
        cmd = [
            "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
            "-protocol_whitelist", "file",
            "-i", str(probe.embedded_cover_track.resolve()),
            "-an", "-map", "0:v:0", "-frames:v", "1", "-c:v", codec,
            "-fs", str(MAX_COVER_BYTES),
            str(tmp),
        ]
        moved = False
        try:
            r = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
            if r.returncode == 0 and tmp.exists():
                sz = tmp.stat().st_size
                if 0 < sz <= MAX_COVER_BYTES:
                    raw = tmp.read_bytes()
                    valid_ext = _validate_raster_cover(raw)
                    if valid_ext:
                        dst = book_dir / f"cover{valid_ext}"
                        os.chmod(tmp, 0o644)
                        os.replace(tmp, dst)
                        moved = True
                        return dst.name
        except (OSError, subprocess.TimeoutExpired):
            pass
        finally:
            if not moved:
                tmp.unlink(missing_ok=True)
    return ""


def _target_aac_bitrate(source_bit_rate: int = 0, channels: int = 1) -> str:
    """Choose an AAC-LC target bitrate that avoids lossy-to-lossy degradation (especially
    on FFmpeg's native `aac` encoder for stereo MP3/Ogg/WMA sources)."""
    if channels >= 2:
        if source_bit_rate >= 192_000:
            return "192k"
        if source_bit_rate >= 160_000:
            return "160k"
        return "128k"
    if source_bit_rate >= 128_000:
        return "128k"
    return "96k"


def parallel_workers(n_tasks: int) -> int:
    if n_tasks <= 1:
        return 1
    return min(6, max(2, os.cpu_count() or 2), n_tasks)


def _is_mp3_source(src_path: Path, codec: str = "") -> bool:
    codec_l = (codec or "").lower()
    if codec_l == "mp3":
        return True
    return not codec_l and src_path.suffix.lower() == ".mp3"


def _hybrid_seek_args(start_ms: int, *, is_mp3: bool) -> tuple[list[str], int]:
    """Compute `(pre_input_args, post_seek_ms)` using a 5s coarse pre-seek before exact decode.
    For MP3s, adds `-usetoc 0` to bypass coarse 100-entry Xing TOCs and prime the bit reservoir."""
    pre = ["-usetoc", "0"] if is_mp3 else []
    if start_ms > 5000:
        pre += ["-ss", f"{(start_ms - 5000) / 1000.0:.3f}"]
        return pre, 5000
    return pre, max(0, start_ms)


def materialize_chapter_m4a(
    src_path: Path,
    dst_m4a: Path,
    *,
    start_ms: int = 0,
    end_ms: int | None = None,
    whole_file: bool = False,
    codec: str = "",
    source_bit_rate: int = 0,
    channels: int = 1,
) -> int:
    """Create a faststart `.m4a` chapter file by lossless remux/slice (AAC in MP4/M4B) or fast AAC encode."""
    dst_m4a.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-ch-", suffix=".tmp.m4a", dir=str(dst_m4a.parent.resolve()))
    os.close(fd)
    tmp_path = Path(tmp_name).resolve()
    src_resolved = str(src_path.resolve())
    can_copy = codec.lower() == "aac" and src_path.suffix.lower() in AAC_CONTAINER_EXTS
    try:
        if can_copy:
            cmd = ["ffmpeg", "-y", "-hide_banner", "-loglevel", "error", "-protocol_whitelist", "file"]
            if not whole_file and start_ms > 0:
                cmd += ["-ss", f"{start_ms / 1000.0:.3f}"]
            cmd += ["-i", src_resolved]
            if not whole_file and end_ms is not None and end_ms > start_ms:
                cmd += ["-t", f"{(end_ms - start_ms) / 1000.0:.3f}"]
            cmd += [
                "-vn", "-sn", "-dn", "-map", "0:a:0",
                "-map_chapters", "-1",
                "-c:a", "copy",
                "-avoid_negative_ts", "make_zero",
                "-movflags", "+faststart",
                str(tmp_path),
            ]
            r = subprocess.run(cmd, capture_output=True, text=True)
            if r.returncode != 0:
                tmp_path.unlink(missing_ok=True)
                raise RuntimeError(f"ffmpeg chapter materialization failed for {src_path.name}:\n{r.stderr[-1500:]}")
        else:
            is_mp3 = _is_mp3_source(src_path, codec)

            def _build_encode_cmd(enc: str) -> list[str]:
                c = ["ffmpeg", "-y", "-hide_banner", "-loglevel", "error", "-protocol_whitelist", "file"]
                pre_args, post_seek_ms = _hybrid_seek_args(start_ms, is_mp3=is_mp3)
                c += pre_args
                c += ["-i", src_resolved]
                if post_seek_ms > 0:
                    c += ["-ss", f"{post_seek_ms / 1000.0:.3f}"]
                if end_ms is not None and end_ms > start_ms:
                    c += ["-t", f"{(end_ms - start_ms) / 1000.0:.3f}"]
                c += [
                    "-vn", "-sn", "-dn", "-map", "0:a:0",
                    "-map_chapters", "-1",
                    "-c:a", enc, "-b:a", _target_aac_bitrate(source_bit_rate, channels),
                    "-movflags", "+faststart",
                    str(tmp_path),
                ]
                return c

            run_ffmpeg_aac(_build_encode_cmd, tmp_path, context=f"ffmpeg chapter materialization for {src_path.name}")

        os.chmod(tmp_path, 0o644)
        os.replace(tmp_path, dst_m4a)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    return probe_duration_ms(dst_m4a)


def materialize_timeline_span_m4a(
    tracks: list[AudioTrack],
    start_ms: int,
    end_ms: int,
    dst_m4a: Path,
) -> int:
    """Materialize a global timeline interval `[start_ms, end_ms]` (possibly spanning tracks) into `.m4a`."""
    if end_ms <= start_ms:
        raise ValueError(f"Invalid audio span: [{start_ms}, {end_ms}]")

    pieces: list[tuple[AudioTrack, int, int]] = []
    for tr in tracks:
        ov_start = max(start_ms, tr.timeline_start_ms)
        ov_end = min(end_ms, tr.timeline_end_ms)
        if ov_end > ov_start:
            pieces.append((tr, ov_start - tr.timeline_start_ms, ov_end - tr.timeline_start_ms))

    if not pieces:
        raise ValueError(f"Span [{start_ms}, {end_ms}] does not overlap any audio track")

    if len(pieces) == 1:
        tr, local_s, local_e = pieces[0]
        is_whole = local_s <= 100 and abs(local_e - tr.duration_ms) <= 100
        return materialize_chapter_m4a(
            tr.path,
            dst_m4a,
            start_ms=0 if is_whole else local_s,
            end_ms=None if is_whole else local_e,
            whole_file=is_whole,
            codec=tr.codec,
            source_bit_rate=tr.bit_rate,
            channels=tr.channels,
        )

    # Spans multiple tracks: trim & concatenate cleanly in one ffmpeg filter graph
    dst_m4a.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-span-", suffix=".tmp.m4a", dir=str(dst_m4a.parent.resolve()))
    os.close(fd)
    tmp_path = Path(tmp_name).resolve()
    target_sr = max((tr.sample_rate for tr, _, _ in pieces if tr.sample_rate > 0), default=24000)
    target_ch = 2 if any(tr.channels >= 2 for tr, _, _ in pieces) else 1
    target_br = _target_aac_bitrate(max((tr.bit_rate for tr, _, _ in pieces), default=0), target_ch)
    ch_layout = "stereo" if target_ch == 2 else "mono"

    base_cmd = ["ffmpeg", "-y", "-hide_banner", "-loglevel", "error"]
    filter_parts: list[str] = []
    concat_inputs: list[str] = []
    for idx, (tr, local_s, local_e) in enumerate(pieces):
        dur_s = (local_e - local_s) / 1000.0
        if _is_mp3_source(tr.path, tr.codec):
            pre_args, post_ms = _hybrid_seek_args(local_s, is_mp3=True)
            base_cmd += ["-protocol_whitelist", "file"] + pre_args + ["-i", str(tr.path.resolve())]
            trim_flt = f"atrim=start={post_ms / 1000.0:.3f}:duration={dur_s:.3f},"
        else:
            base_cmd += ["-protocol_whitelist", "file", "-ss", f"{local_s / 1000.0:.3f}", "-t", f"{dur_s:.3f}", "-i", str(tr.path.resolve())]
            trim_flt = ""
        filter_parts.append(
            f"[{idx}:a:0]{trim_flt}aformat=sample_rates={target_sr}:channel_layouts={ch_layout},asetpts=PTS-STARTPTS[a{idx}]"
        )
        concat_inputs.append(f"[a{idx}]")
    filter_parts.append(f"{''.join(concat_inputs)}concat=n={len(pieces)}:v=0:a=1[aout]")

    def _concat_cmd(enc: str) -> list[str]:
        return base_cmd + [
            "-filter_complex", ";".join(filter_parts),
            "-map", "[aout]",
            "-map_chapters", "-1",
            "-c:a", enc, "-b:a", target_br,
            "-movflags", "+faststart",
            str(tmp_path),
        ]

    try:
        run_ffmpeg_aac(_concat_cmd, tmp_path, context="ffmpeg multi-track concat")
        os.chmod(tmp_path, 0o644)
        os.replace(tmp_path, dst_m4a)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    return probe_duration_ms(dst_m4a)


def iter_audio_16k_mono_window_batches(
    path: Path,
    *,
    core_samples: int,
    margin_samples: int,
    batch_size: int,
    sample_rate: int = 16000,
    min_samples: int = 400,
):
    """Stream `path` through one `ffmpeg` pipe and yield overlapping window batches with tiny RAM.

    Each yielded item is `(windows, processed_samples, total_samples_or_none)` where `windows` is
    a list of `(chunk_f32, left_trim_samples, right_trim_samples, raw_chunk_len)` identical to
    in-memory slicing over the full decoded waveform, while keeping peak audio RAM at ~15-25 MB
    even for 20+ hour single-file audiobooks.
    """
    cmd = [
        "ffmpeg", "-v", "error",
        "-protocol_whitelist", "file",
        "-i", str(path.resolve()),
        "-vn", "-sn", "-dn", "-map", "0:a:0",
        "-f", "f32le", "-acodec", "pcm_f32le",
        "-ac", "1", "-ar", str(sample_rate),
        "-",
    ]
    proc = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    assert proc.stdout is not None and proc.stderr is not None

    stderr_tail = bytearray()
    _MAX_STDERR_TAIL = 4096

    def _drain_stderr() -> None:
        assert proc.stderr is not None
        try:
            while True:
                chunk = proc.stderr.read(4096)
                if not chunk:
                    break
                stderr_tail.extend(chunk)
                if len(stderr_tail) > _MAX_STDERR_TAIL:
                    del stderr_tail[:-_MAX_STDERR_TAIL]
        except OSError:
            pass

    err_thread = threading.Thread(target=_drain_stderr, daemon=True)
    err_thread.start()

    read_bytes = max(65536, sample_rate * 30 * 4)  # ~30s (~1.9 MB) per read
    byte_rem = b""
    buf = np.empty(0, dtype=np.float32)
    buf_start = 0
    pos = 0
    eof = False
    completed_cleanly = False

    try:
        while True:
            need_end = pos + core_samples * batch_size + margin_samples
            while not eof and (buf_start + len(buf)) < need_end:
                raw = proc.stdout.read(read_bytes)
                if not raw:
                    eof = True
                    break
                if byte_rem:
                    raw = byte_rem + raw
                    byte_rem = b""
                rem = len(raw) % 4
                if rem:
                    byte_rem = raw[-rem:]
                    raw = raw[:-rem]
                if raw:
                    piece = np.frombuffer(raw, dtype=np.float32)
                    buf = piece.copy() if len(buf) == 0 else np.concatenate((buf, piece))

            avail_end = buf_start + len(buf)
            if eof and avail_end < min_samples:
                break

            batch: list[tuple[np.ndarray, int, int, int]] = []
            while len(batch) < batch_size:
                if eof:
                    if pos >= avail_end:
                        break
                    core_end = min(avail_end, pos + core_samples)
                else:
                    if pos + core_samples + margin_samples > avail_end:
                        break
                    core_end = pos + core_samples

                win_start = max(0, pos - margin_samples)
                win_end = min(avail_end, core_end + margin_samples)
                chunk = buf[win_start - buf_start : win_end - buf_start].copy()
                if len(chunk) < min_samples:
                    chunk = np.pad(chunk, (0, min_samples - len(chunk)))
                batch.append((chunk, pos - win_start, win_end - core_end, len(chunk)))
                pos = core_end

            keep_from = max(buf_start, pos - margin_samples)
            drop = keep_from - buf_start
            if drop > 0:
                buf = buf[drop:].copy()
                buf_start = keep_from

            if batch:
                yield batch, pos, (avail_end if (eof and pos >= avail_end) else None)

            if eof and pos >= avail_end:
                break

        completed_cleanly = True
    finally:
        try:
            proc.stdout.close()
        except OSError:
            pass
        if not completed_cleanly and proc.poll() is None:
            try:
                proc.terminate()
            except OSError:
                pass
        rc = proc.wait()
        err_thread.join(timeout=5.0)
        try:
            proc.stderr.close()
        except OSError:
            pass
        if completed_cleanly and rc != 0:
            raise RuntimeError(
                f"ffmpeg decode failed for {path}: {bytes(stderr_tail).decode('utf-8', 'replace')[-1000:]}"
            )


def import_audio(
    inputs: list[Path],
    *,
    slug: str | None = None,
    force: bool = False,
    title: str | None = None,
    author: str | None = None,
    narrator: str | None = None,
    books_dir: Path | None = None,
    emit: Callable[[dict], None] | None = None,
) -> Path:
    """Import a DRM-free standalone audiobook into `books/<slug>/` without requiring an EPUB.

    Produces `book.toml` (`audio_source = "imported"`), optional `cover.*`, per-chapter
    `out/audio/<stem>.m4a`, and chapter-level `out/alignment.json` (`segments: []`).
    """
    probe = probe_audiobook(inputs)
    eff_title = (title or probe.title or "Untitled Audiobook").strip()
    eff_author = (author if author is not None else probe.author).strip()
    eff_narrator = (narrator if narrator is not None else probe.narrator).strip()

    eff_slug = validate_slug(slug or book_slug(eff_title))
    root_books = books_dir or BOOKS
    book_dir = root_books / eff_slug
    if book_dir.exists() and (book_dir / "book.toml").exists() and not force:
        if (book_dir / "original.epub").exists():
            raise FileExistsError(
                f"“{eff_title}” is already in your library as an EPUB (slug '{eff_slug}'). "
                "Open that book and use Settings to pair or replace its audio with this audiobook."
            )
        raise FileExistsError(
            f"“{eff_title}” is already in your library (slug '{eff_slug}')."
        )
    book_dir.mkdir(parents=True, exist_ok=True)

    cover_name = extract_cover(probe, book_dir)
    audio_dir = book_dir / "out" / "audio"
    audio_dir.mkdir(parents=True, exist_ok=True)

    used_stems: set[str] = set()
    total_ch = len(probe.chapters)
    track_bitrates = {t.path: t.bit_rate for t in probe.tracks}
    track_channels = {t.path: t.channels for t in probe.tracks}

    if emit:
        emit({
            "event": "import_start",
            "slug": eff_slug,
            "title": eff_title,
            "author": eff_author,
            "narrator": eff_narrator,
            "total": total_ch,
        })

    work_items: list[tuple[int, AudioChapterSpec, str, str, Path, int, int]] = []
    for pos, ch in enumerate(probe.chapters, 1):
        stem = chapter_slug_stem(pos, ch.title, used_stems, width=2, fallback=f"ch-{pos:02d}")
        fname = f"{stem}.m4a"
        work_items.append((
            pos,
            ch,
            stem,
            fname,
            audio_dir / fname,
            track_bitrates.get(ch.source_path, 0),
            track_channels.get(ch.source_path, 1),
        ))

    emit_lock = threading.Lock()
    completed_count = 0

    def _run_one(item: tuple[int, AudioChapterSpec, str, str, Path, int, int]) -> tuple[int, str, str, dict]:
        nonlocal completed_count
        pos, ch, stem, fname, dst_m4a, src_br, src_ch = item
        if emit and total_ch == 1:
            with emit_lock:
                emit({
                    "event": "import_chapter_start",
                    "chapter": pos,
                    "completed": completed_count,
                    "total": total_ch,
                    "title": ch.title,
                })
        dur_ms = materialize_chapter_m4a(
            ch.source_path,
            dst_m4a,
            start_ms=ch.start_ms,
            end_ms=None if ch.whole_file else ch.end_ms,
            whole_file=ch.whole_file,
            codec=ch.codec,
            source_bit_rate=src_br,
            channels=src_ch,
        )
        entry = {
            "index": pos,
            "title": ch.title,
            "file": fname,
            "stem": stem,
            "audio": f"audio/{fname}",
            "duration_ms": dur_ms,
            "segments": [],
        }
        with emit_lock:
            completed_count += 1
            if emit:
                emit({
                    "event": "import_chapter_done",
                    "chapter": pos,
                    "completed": completed_count,
                    "total": total_ch,
                    "title": ch.title,
                    "audio": f"audio/{fname}",
                    "duration_ms": dur_ms,
                })
        return pos, ch.title, fname, entry

    workers = parallel_workers(total_ch)
    if workers > 1:
        with ThreadPoolExecutor(max_workers=workers) as ex:
            results = list(ex.map(_run_one, work_items))
    else:
        results = [_run_one(it) for it in work_items]

    results.sort(key=lambda r: r[0])
    chapters_toml = [(ctitle, fname) for _, ctitle, fname, _ in results]
    align_chapters = [entry for _, _, _, entry in results]

    if force:
        target_names = {fname for _, fname in chapters_toml}
        for existing_m4a in audio_dir.glob("*.m4a"):
            if existing_m4a.name not in target_names:
                existing_m4a.unlink(missing_ok=True)
        clear_stale_outputs(book_dir, include_audio=False)

    write_book_toml(
        book_dir / "book.toml",
        header_comment="Generated by `varrovox import-audio`. Edit freely.",
        title=eff_title,
        author=eff_author,
        narrator=eff_narrator,
        audio_source="imported",
        series=probe.series,
        series_index=probe.series_index,
        year=probe.year,
        genre=probe.genre or "Audiobook",
        language="en",
        description=probe.description,
        cover=cover_name,
        voice="",
        lang="a",
        speed=1.0,
        chapters=chapters_toml,
    )

    sample_rate = probe.tracks[0].sample_rate if probe.tracks else 24000
    align_doc = build_alignment_doc(
        source="imported",
        sample_rate=sample_rate,
        narrator=eff_narrator,
        voice="",
        lang="a",
        speed=1.0,
        chapters=align_chapters,
    )
    write_alignment(book_dir / "out" / "alignment.json", align_doc)

    if emit:
        emit({
            "event": "import_audio_done",
            "book_dir": str(book_dir),
            "slug": eff_slug,
            "chapters": len(align_chapters),
            "duration_ms": sum(c["duration_ms"] for c in align_chapters),
        })
    return book_dir
