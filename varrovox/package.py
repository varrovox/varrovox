"""Chapter WAVs/M4As -> M4B (with chapter markers/cover/tags), optional MP3s, and Readaloud EPUB3.

Output layouts:
  out/m4b/<Author>/<Title> (<Year>)/<Title>.m4b
  out/mp3/<Author>/<Title> (<Year>)/NN - <Chapter>.mp3          (--mp3)
  out/readaloud/<Author>/<Title> (<Year>)/<Title>.epub          (--readaloud)
"""
from __future__ import annotations

import os
import re
import tempfile
from pathlib import Path

from .book import Book, emit_event, publish_output_dir, safe_name
from .media import (
    audio_stream_sig,
    encode_chapter_m4a,
    inject_itunes_freeform_tags,
    run_ffmpeg,
    run_ffmpeg_aac,
    source_duration_ms,
    wav_frames_and_rate,
)
from .readaloud import package_readaloud


def ffmeta(value) -> str:
    normalized = str(value).replace("\r\n", "\n").replace("\r", "\n")
    return re.sub(r"([=;#\\\n])", r"\\\1", normalized)


def _concat_line(p: Path) -> str:
    resolved = str(p.resolve())
    if "\n" in resolved or "\r" in resolved or "\x00" in resolved:
        raise ValueError(f"Refusing unsafe path in ffmpeg concat list: {resolved!r}")
    escaped = resolved.replace("'", r"'\''")
    return f"file '{escaped}'\n"


def _cover_video_codec(cover: Path) -> str:
    # MP4/M4B and ID3v2.3 attached covers accept JPEG and PNG natively; transcode WebP/GIF/etc.
    return "copy" if cover.suffix.lower() in (".jpg", ".jpeg", ".png") else "mjpeg"


def tags(book: Book) -> dict:
    m = book.meta
    if book.audio_source == "imported":
        narrator = book.narrator
        parts = []
        if narrator:
            parts.append(f"Narrated by {narrator}.")
        if m.get("subtitle"):
            parts.append(f"{m['subtitle']}.")
        comment = " ".join(parts)
    else:
        narrator = f"Kokoro TTS ({m.get('voice', '')})"
        comment = f"Narrated by {narrator}." + (f" {m['subtitle']}." if m.get("subtitle") else "")
    out = {
        "title": m["title"],
        "album": m["title"],
        "artist": m.get("author", ""),
        "album_artist": m.get("author", ""),
        "composer": narrator,
        "genre": m.get("genre") or "Audiobook",
        "date": m.get("year") or "",
        "comment": comment,
        "description": m.get("description", ""),
    }
    series = str(m.get("series") or "").strip()
    if series:
        out["series"] = series
        out["mvnm"] = series
        s_idx = m.get("series_index") or 0
        try:
            s_val = float(s_idx)
            if s_val > 0:
                s_str = str(int(s_val)) if s_val.is_integer() else f"{s_val:g}"
                out["series-part"] = s_str
                out["mvin"] = s_str
        except (TypeError, ValueError):
            pass
    return out


def provenance_tags(book: Book) -> dict[str, str]:
    source = "aligned" if book.audio_source == "imported" else "tts"
    return {
        "varrovox_slug": book.dir.name,
        "varrovox_source": source,
        "varrovox_version": "1",
    }


def _prune_empty_created_dirs(created_dirs: list[Path]):
    for d in reversed(created_dirs):
        try:
            d.rmdir()
        except OSError:
            break


def _mkdir_tracking(target_dir: Path) -> list[Path]:
    """Create `target_dir` and return newly created directories in top-down order so failed
    packaging runs don't leave empty folders behind in mounted Plex/ABS roots."""
    missing: list[Path] = []
    cur = target_dir
    while not cur.exists():
        missing.append(cur)
        parent = cur.parent
        if parent == cur:
            break
        cur = parent
    missing.reverse()
    target_dir.mkdir(parents=True, exist_ok=True)
    return missing


def package(
    book: Book,
    mp3: bool = False,
    readaloud: bool = False,
    m4b: bool = True,
    m4b_out_path: Path | None = None,
    json_progress: bool = False,
    emit=None,
) -> dict[str, str]:
    send_ev = emit or (emit_event if json_progress else None)
    artifacts: dict[str, str] = {}
    m = book.meta
    cover = None
    raw_cover = str(m.get("cover") or "").strip()
    if raw_cover and not raw_cover.startswith("@"):
        cand = (book.dir / raw_cover).resolve()
        try:
            cand.relative_to(book.dir.resolve())
        except ValueError:
            cand = None
        if cand is not None and cand.is_file() and cand.suffix.lower() in {".jpg", ".jpeg", ".png", ".webp", ".gif"}:
            cover = cand
    t = tags(book)

    if m4b or mp3:
        pairs: list[tuple[int, dict, Path]] = []
        missing: list[str] = []
        for i, ch in enumerate(book.chapters):
            src = book.existing_chapter_source(i)
            if src.exists():
                pairs.append((i, ch, src))
            else:
                missing.append(str(src.name))

        if book.audio_source == "imported":
            if not pairs:
                raise RuntimeError("No chapter audio found; import or align audio first.")
        elif missing:
            raise RuntimeError(f"Missing chapter audio {missing}; run `varrovox render` first.")

        active_indices = [idx for idx, _, _ in pairs]
        active_chapters = [ch for _, ch, _ in pairs]
        audio_sources = [src for _, _, src in pairs]

        if m4b:
            out = (
                Path(m4b_out_path)
                if m4b_out_path is not None
                else (publish_output_dir(book, "m4b") / f"{safe_name(m['title'])}.m4b")
            )
            created_dirs = _mkdir_tracking(out.parent)
            fd_raw, tmp_raw_name = tempfile.mkstemp(prefix=".varrovox-raw-", suffix=".tmp.m4b", dir=str(out.parent.resolve()))
            os.close(fd_raw)
            tmp_raw = Path(tmp_raw_name).resolve()
            fd_out, tmp_out_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.m4b", dir=str(out.parent.resolve()))
            os.close(fd_out)
            tmp_out = Path(tmp_out_name).resolve()
            try:
                m4b_sources = list(audio_sources)
                all_wav = all(p.suffix.lower() == ".wav" for p in m4b_sources)

                # ffmpeg's concat demuxer requires homogeneous codecs. When a book has mixed
                # remote (M4A-only) and local (WAV+M4A) chapters, prefer each chapter's
                # existing .m4a so all inputs share identical AAC parameters and stream-copy cleanly.
                if not all_wav:
                    m4b_sources = [
                        book.chapter_audio(idx) if book.chapter_audio(idx).exists() else src
                        for idx, src in zip(active_indices, m4b_sources)
                    ]

                with tempfile.TemporaryDirectory() as tmp_str:
                    tmp = Path(tmp_str)
                    if not all_wav and any(p.suffix.lower() == ".wav" for p in m4b_sources):
                        normalized: list[Path] = []
                        for k, src in enumerate(m4b_sources):
                            if src.suffix.lower() == ".wav":
                                tmp_m4a = tmp / f"ch-{k:04d}.m4a"
                                encode_chapter_m4a(src, tmp_m4a)
                                normalized.append(tmp_m4a)
                            else:
                                normalized.append(src)
                        m4b_sources = normalized

                    all_m4a = all(p.suffix.lower() == ".m4a" for p in m4b_sources)
                    can_stream_copy = False
                    if all_m4a and m4b_sources:
                        sigs = {audio_stream_sig(p) for p in m4b_sources}
                        if len(sigs) == 1:
                            sig = next(iter(sigs))
                            can_stream_copy = sig is not None and sig[0] == "aac"

                    (tmp / "list.txt").write_text("".join(_concat_line(p) for p in m4b_sources), encoding="utf-8")
                    # Keep standard iTunes `mdir` metadata + `covr` cover art intact (do NOT pass
                    # `+use_metadata_tags`, which switches MP4 to `mdta` and drops `covr`/iTunes tags).
                    lines = [";FFMETADATA1"] + [f"{k}={ffmeta(v)}" for k, v in t.items()]
                    cum_frames = 0
                    start = 0
                    for ch, src in zip(active_chapters, m4b_sources):
                        if all_wav:
                            frames, rate = wav_frames_and_rate(src)
                            cum_frames += frames
                            end = round(cum_frames * 1000 / rate)
                        else:
                            end = start + source_duration_ms(src)
                        lines += [
                            "[CHAPTER]", "TIMEBASE=1/1000", f"START={start}", f"END={end}",
                            f"title={ffmeta(ch['title'])}",
                        ]
                        start = end
                    (tmp / "meta.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
                    base_cmd = [
                        "ffmpeg", "-y", "-hide_banner",
                        "-protocol_whitelist", "file",
                        "-f", "concat", "-safe", "0", "-i", str((tmp / "list.txt").resolve()),
                        "-protocol_whitelist", "file",
                        "-i", str((tmp / "meta.txt").resolve()),
                    ]
                    if cover:
                        base_cmd += [
                            "-protocol_whitelist", "file",
                            "-i", str(cover.resolve()), "-map", "2:v", "-c:v", _cover_video_codec(cover),
                            "-disposition:v", "attached_pic",
                        ]
                    base_cmd += ["-map", "0:a", "-map_metadata", "1", "-map_chapters", "1"]
                    if can_stream_copy:
                        run_ffmpeg(base_cmd + ["-c:a", "copy", "-movflags", "+faststart", "-f", "mp4", str(tmp_raw)])
                    else:
                        run_ffmpeg_aac(
                            lambda enc: base_cmd + ["-c:a", enc, "-b:a", "64k", "-movflags", "+faststart", "-f", "mp4", str(tmp_raw)],
                            tmp_raw,
                            context="ffmpeg m4b packaging",
                        )
                inject_itunes_freeform_tags(tmp_raw, tmp_out, provenance_tags(book))
                tmp_raw.unlink(missing_ok=True)
                # mkstemp creates 0600; set 0644 so Plex/Jellyfin/ABS under other UIDs/groups can read published M4Bs.
                os.chmod(tmp_out, 0o644)
                os.replace(tmp_out, out)
            except BaseException:
                tmp_raw.unlink(missing_ok=True)
                tmp_out.unlink(missing_ok=True)
                _prune_empty_created_dirs(created_dirs)
                raise
            artifacts["m4b"] = str(out)
            hours = start / 3_600_000
            if send_ev:
                send_ev({
                    "event": "package_done", "format": "m4b", "path": str(out),
                    "duration_ms": start, "chapters": len(audio_sources), "bytes": out.stat().st_size,
                })
            else:
                print(f"M4B: {out}  ({hours:.1f} h, {len(audio_sources)} chapters, {out.stat().st_size / 1e6:.0f} MB)")

        if mp3:
            mp3_dir = publish_output_dir(book, "mp3")
            mp3_dir.mkdir(parents=True, exist_ok=True)
            for i, (ch, src) in enumerate(zip(active_chapters, audio_sources), 1):
                name = mp3_dir / f"{i:02d} - {safe_name(ch['title'])}.mp3"
                fd_mp3, tmp_mp3_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.mp3", dir=str(mp3_dir.resolve()))
                os.close(fd_mp3)
                tmp_mp3 = Path(tmp_mp3_name).resolve()
                cmd = ["ffmpeg", "-y", "-hide_banner", "-protocol_whitelist", "file", "-i", str(src.resolve())]
                if cover:
                    cmd += [
                        "-protocol_whitelist", "file",
                        "-i", str(cover.resolve()), "-map", "0:a", "-map", "1:v", "-c:v", _cover_video_codec(cover),
                        "-disposition:v", "attached_pic",
                        "-metadata:s:v", "title=Album cover", "-metadata:s:v", "comment=Cover (front)",
                    ]
                meta = {**t, "title": ch["title"], "track": f"{i}/{len(audio_sources)}"}
                meta.pop("description", None)
                for k, v in meta.items():
                    cmd += ["-metadata", f"{k}={v}"]
                cmd += ["-c:a", "libmp3lame", "-b:a", "96k", "-id3v2_version", "3", str(tmp_mp3)]
                try:
                    run_ffmpeg(cmd, context="ffmpeg mp3 packaging")
                    os.chmod(tmp_mp3, 0o644)
                    os.replace(tmp_mp3, name)
                except BaseException:
                    tmp_mp3.unlink(missing_ok=True)
                    raise
            artifacts["mp3"] = str(mp3_dir)
            if send_ev:
                send_ev({"event": "package_done", "format": "mp3", "path": str(mp3_dir), "chapters": len(audio_sources)})
            else:
                print(f"MP3: {mp3_dir}  ({len(audio_sources)} files)")

    if readaloud:
        ra_path = package_readaloud(book)
        artifacts["readaloud"] = str(ra_path)
        if send_ev:
            send_ev({
                "event": "package_done", "format": "readaloud", "path": str(ra_path),
                "bytes": ra_path.stat().st_size,
            })
        else:
            print(f"Readaloud EPUB3: {ra_path}  ({ra_path.stat().st_size / 1e6:.1f} MB)")

    return artifacts
