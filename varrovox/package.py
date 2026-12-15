"""Chapter WAVs/M4As -> M4B (with chapter markers/cover/tags), optional MP3s, and Readaloud EPUB3.

Output layouts:
  out/m4b/<Author>/<Title> (<Year>)/<Title>.m4b
  out/mp3/<Author>/<Title> (<Year>)/NN - <Chapter>.mp3          (--mp3)
  out/readaloud/<Author>/<Title> (<Year>)/<Title>.epub          (--readaloud)
"""
from __future__ import annotations

import json
import os
import re
import shutil
import struct
import subprocess
import tempfile
from pathlib import Path

import soundfile as sf

from .book import Book
from .readaloud import package_readaloud
from .render import encode_chapter_m4a, probe_duration_ms


def _audio_stream_sig(p: Path) -> tuple[str, int, int] | None:
    """Return `(codec_name, sample_rate, channels)` for `p` via ffprobe, or None."""
    r = subprocess.run(
        [
            "ffprobe", "-v", "error", "-select_streams", "a:0",
            "-show_entries", "stream=codec_name,sample_rate,channels",
            "-of", "json", str(p),
        ],
        capture_output=True, text=True,
    )
    if r.returncode != 0 or not r.stdout.strip():
        return None
    try:
        streams = json.loads(r.stdout).get("streams", [])
        if not streams:
            return None
        s = streams[0]
        return (str(s.get("codec_name") or "").lower(), int(s.get("sample_rate") or 0), int(s.get("channels") or 0))
    except Exception:
        return None


def _source_duration_ms(p: Path) -> int:
    if p.suffix.lower() == ".wav":
        info = sf.info(p)
        return round(info.frames * 1000 / info.samplerate)
    return probe_duration_ms(p)


def ffmeta(value) -> str:
    return re.sub(r"([=;#\\\n])", r"\\\1", str(value))


def safe_name(s: str) -> str:
    cleaned = re.sub(r'[\\/:*?"<>|\x00-\x1f]', "-", (s or "").replace(": ", " - ")).strip(" .")
    if cleaned in ("", ".", ".."):
        return "book"
    return cleaned


def _concat_line(p: Path) -> str:
    escaped = str(p).replace("'", r"'\''")
    return f"file '{escaped}'\n"


def _cover_video_codec(cover: Path) -> str:
    # MP4/M4B and ID3v2.3 attached covers accept JPEG and PNG natively; transcode WebP/GIF/etc.
    return "copy" if cover.suffix.lower() in (".jpg", ".jpeg", ".png") else "mjpeg"


def aac_encoder() -> str:
    encoders = subprocess.run(["ffmpeg", "-hide_banner", "-encoders"], capture_output=True, text=True).stdout
    return "aac_at" if " aac_at " in encoders else "aac"  # AudioToolbox AAC on macOS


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


def run(cmd: list[str]):
    r = subprocess.run(cmd, capture_output=True, text=True)
    if r.returncode:
        raise SystemExit(f"ffmpeg failed:\n{r.stderr[-2000:]}")


def _emit(payload: dict):
    print(json.dumps(payload, ensure_ascii=False), flush=True)


def provenance_tags(book: Book) -> dict[str, str]:
    source = "aligned" if book.audio_source == "imported" else "tts"
    return {
        "varrovox_slug": book.dir.name,
        "varrovox_source": source,
        "varrovox_version": "1",
    }


def _pack_mp4_box(box_type: bytes, payload: bytes) -> bytes:
    total = 8 + len(payload)
    if total > 0xFFFFFFFF:
        return struct.pack(">I4sQ", 1, box_type, total + 8) + payload
    return struct.pack(">I4s", total, box_type) + payload


def _iter_mp4_boxes(buf: bytes | bytearray, start: int = 0, end: int | None = None):
    if end is None:
        end = len(buf)
    pos = start
    while pos + 8 <= end:
        sz, typ = struct.unpack(">I4s", buf[pos:pos + 8])
        hdr = 8
        if sz == 1:
            if pos + 16 > end:
                break
            sz = struct.unpack(">Q", buf[pos + 8:pos + 16])[0]
            hdr = 16
        elif sz == 0:
            sz = end - pos
        if sz < hdr or pos + sz > end:
            break
        yield pos, sz, typ, hdr
        pos += sz


def _make_itunes_freeform_atom(key: str, value: str, mean: str = "com.apple.iTunes") -> bytes:
    mean_box = _pack_mp4_box(b"mean", b"\x00\x00\x00\x00" + mean.encode("utf-8"))
    name_box = _pack_mp4_box(b"name", b"\x00\x00\x00\x00" + key.encode("utf-8"))
    data_box = _pack_mp4_box(b"data", struct.pack(">II", 1, 0) + value.encode("utf-8"))
    return _pack_mp4_box(b"----", mean_box + name_box + data_box)


def _freeform_key_if_itunes(box_bytes: bytes) -> str | None:
    """If `box_bytes` is a `----` freeform box with `mean == com.apple.iTunes`, return its `name`."""
    hdr = 16 if struct.unpack(">I", box_bytes[:4])[0] == 1 else 8
    mean_val: str | None = None
    name_val: str | None = None
    for pos, sz, typ, ch_hdr in _iter_mp4_boxes(box_bytes, hdr, len(box_bytes)):
        payload = box_bytes[pos + ch_hdr:pos + sz]
        if typ == b"mean" and len(payload) >= 4:
            mean_val = payload[4:].decode("utf-8", errors="ignore")
        elif typ == b"name" and len(payload) >= 4:
            name_val = payload[4:].decode("utf-8", errors="ignore")
    if mean_val == "com.apple.iTunes":
        return name_val
    return None


def _patch_moov_itunes_freeform(moov: bytes, tags: dict[str, str], old_moov_end: int) -> bytes:
    """Inject iTunes `----:com.apple.iTunes:<key>` freeform atoms into `moov/udta/meta/ilst`
    without switching MP4 metadata out of iTunes `mdir` mode (keeping `©nam`, `©ART`, `covr`, etc.),
    and shift `stco`/`co64` chunk offsets >= `old_moov_end` by the size delta."""
    replace_keys = set(tags.keys())
    extra_atoms = b"".join(_make_itunes_freeform_atom(k, v) for k, v in tags.items())

    def patch_ilst(ilst_payload: bytes) -> bytes:
        kept = bytearray()
        for pos, sz, typ, _ in _iter_mp4_boxes(ilst_payload):
            raw_item = ilst_payload[pos:pos + sz]
            if typ == b"----" and _freeform_key_if_itunes(raw_item) in replace_keys:
                continue
            kept += raw_item
        kept += extra_atoms
        return bytes(kept)

    def patch_meta(meta_payload: bytes) -> bytes:
        if len(meta_payload) < 4:
            hdlr = _pack_mp4_box(b"hdlr", b"\x00\x00\x00\x00\x00\x00\x00\x00mdirappl\x00\x00\x00\x00\x00\x00\x00\x00\x00")
            return b"\x00\x00\x00\x00" + hdlr + _pack_mp4_box(b"ilst", extra_atoms)
        ver_flags = meta_payload[:4]
        out = bytearray(ver_flags)
        found = False
        for pos, sz, typ, hdr in _iter_mp4_boxes(meta_payload, 4):
            if typ == b"ilst":
                out += _pack_mp4_box(b"ilst", patch_ilst(meta_payload[pos + hdr:pos + sz]))
                found = True
            else:
                out += meta_payload[pos:pos + sz]
        if not found:
            out += _pack_mp4_box(b"ilst", extra_atoms)
        return bytes(out)

    def patch_udta(udta_payload: bytes) -> bytes:
        out = bytearray()
        found = False
        for pos, sz, typ, hdr in _iter_mp4_boxes(udta_payload):
            if typ == b"meta":
                out += _pack_mp4_box(b"meta", patch_meta(udta_payload[pos + hdr:pos + sz]))
                found = True
            else:
                out += udta_payload[pos:pos + sz]
        if not found:
            hdlr = _pack_mp4_box(b"hdlr", b"\x00\x00\x00\x00\x00\x00\x00\x00mdirappl\x00\x00\x00\x00\x00\x00\x00\x00\x00")
            out += _pack_mp4_box(b"meta", b"\x00\x00\x00\x00" + hdlr + _pack_mp4_box(b"ilst", extra_atoms))
        return bytes(out)

    moov_hdr = 16 if struct.unpack(">I", moov[:4])[0] == 1 else 8
    moov_body = bytearray()
    found_udta = False
    for pos, sz, typ, hdr in _iter_mp4_boxes(moov, moov_hdr):
        if typ == b"udta":
            moov_body += _pack_mp4_box(b"udta", patch_udta(moov[pos + hdr:pos + sz]))
            found_udta = True
        else:
            moov_body += moov[pos:pos + sz]
    if not found_udta:
        moov_body += _pack_mp4_box(b"udta", patch_udta(b""))

    new_moov = bytearray(_pack_mp4_box(b"moov", bytes(moov_body)))
    delta = len(new_moov) - len(moov)
    if delta != 0:
        containers = {b"moov", b"trak", b"mdia", b"minf", b"stbl"}

        def shift_offsets(start: int, end: int):
            for pos, sz, typ, hdr in _iter_mp4_boxes(new_moov, start, end):
                if typ in containers:
                    shift_offsets(pos + hdr, pos + sz)
                elif typ == b"stco":
                    count = struct.unpack(">I", new_moov[pos + hdr + 4:pos + hdr + 8])[0]
                    for i in range(count):
                        off_pos = pos + hdr + 8 + i * 4
                        val = struct.unpack(">I", new_moov[off_pos:off_pos + 4])[0]
                        if val >= old_moov_end:
                            updated = val + delta
                            if updated < 0 or updated > 0xFFFFFFFF:
                                raise RuntimeError("MP4 stco offset overflow while injecting provenance tags")
                            struct.pack_into(">I", new_moov, off_pos, updated)
                elif typ == b"co64":
                    count = struct.unpack(">I", new_moov[pos + hdr + 4:pos + hdr + 8])[0]
                    for i in range(count):
                        off_pos = pos + hdr + 8 + i * 8
                        val = struct.unpack(">Q", new_moov[off_pos:off_pos + 8])[0]
                        if val >= old_moov_end:
                            struct.pack_into(">Q", new_moov, off_pos, val + delta)

        shift_offsets(0, len(new_moov))
    return bytes(new_moov)


def _inject_itunes_freeform_tags(src_path: Path, dst_path: Path, tags: dict[str, str]):
    """Stream-copy MP4 from `src_path` to `dst_path` while injecting iTunes `----` freeform tags
    into `moov` without buffering `mdat` in memory."""
    file_size = src_path.stat().st_size
    moov_pos = -1
    moov_sz = 0
    with src_path.open("rb") as fin:
        pos = 0
        while pos + 8 <= file_size:
            fin.seek(pos)
            hdr8 = fin.read(8)
            if len(hdr8) < 8:
                break
            sz, typ = struct.unpack(">I4s", hdr8)
            if sz == 1:
                ext = fin.read(8)
                if len(ext) < 8:
                    break
                sz = struct.unpack(">Q", ext)[0]
                min_hdr = 16
            elif sz == 0:
                sz = file_size - pos
                min_hdr = 8
            else:
                min_hdr = 8
            if sz < min_hdr or pos + sz > file_size:
                break
            if typ == b"moov":
                moov_pos = pos
                moov_sz = sz
                break
            pos += sz

        if moov_pos < 0:
            raise RuntimeError(f"MP4 moov atom not found in {src_path}")

        fin.seek(moov_pos)
        moov_bytes = fin.read(moov_sz)
        patched_moov = _patch_moov_itunes_freeform(moov_bytes, tags, moov_pos + moov_sz)

        with dst_path.open("wb") as fout:
            # Copy prefix before moov (typically ftyp)
            if moov_pos > 0:
                fin.seek(0)
                remaining = moov_pos
                while remaining > 0:
                    chunk = fin.read(min(1024 * 1024, remaining))
                    if not chunk:
                        break
                    fout.write(chunk)
                    remaining -= len(chunk)
            # Write patched moov
            fout.write(patched_moov)
            # Stream remainder after moov (mdat, etc.)
            fin.seek(moov_pos + moov_sz)
            shutil.copyfileobj(fin, fout, 1024 * 1024)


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
    send_ev = emit or (_emit if json_progress else None)
    artifacts: dict[str, str] = {}
    m = book.meta
    folder = Path(safe_name(m.get("author") or "Unknown Author")) / safe_name(
        f"{m['title']} ({m['year']})" if m.get("year") else m["title"]
    )
    cover = book.dir / m["cover"] if m.get("cover") else None
    cover = cover if cover and cover.exists() else None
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
                raise SystemExit("No chapter audio found; import or align audio first.")
        elif missing:
            raise SystemExit(f"Missing chapter audio {missing}; run `varrovox render` first.")

        active_indices = [idx for idx, _, _ in pairs]
        active_chapters = [ch for _, ch, _ in pairs]
        audio_sources = [src for _, _, src in pairs]

        if m4b:
            out = Path(m4b_out_path) if m4b_out_path is not None else (book.out / "m4b" / folder / f"{safe_name(m['title'])}.m4b")
            created_dirs = _mkdir_tracking(out.parent)
            fd_raw, tmp_raw_name = tempfile.mkstemp(prefix=".varrovox-raw-", suffix=".tmp.m4b", dir=str(out.parent))
            os.close(fd_raw)
            tmp_raw = Path(tmp_raw_name)
            fd_out, tmp_out_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.m4b", dir=str(out.parent))
            os.close(fd_out)
            tmp_out = Path(tmp_out_name)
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

                with tempfile.TemporaryDirectory() as tmp:
                    tmp = Path(tmp)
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
                        sigs = {_audio_stream_sig(p) for p in m4b_sources}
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
                            info = sf.info(src)
                            cum_frames += info.frames
                            end = round(cum_frames * 1000 / info.samplerate)
                        else:
                            end = start + _source_duration_ms(src)
                        lines += [
                            "[CHAPTER]", "TIMEBASE=1/1000", f"START={start}", f"END={end}",
                            f"title={ffmeta(ch['title'])}",
                        ]
                        start = end
                    (tmp / "meta.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
                    cmd = [
                        "ffmpeg", "-y", "-hide_banner", "-f", "concat", "-safe", "0", "-i", str(tmp / "list.txt"),
                        "-i", str(tmp / "meta.txt"),
                    ]
                    if cover:
                        cmd += ["-i", str(cover), "-map", "2:v", "-c:v", _cover_video_codec(cover), "-disposition:v", "attached_pic"]
                    cmd += ["-map", "0:a", "-map_metadata", "1", "-map_chapters", "1"]
                    if can_stream_copy:
                        cmd += ["-c:a", "copy"]
                    else:
                        cmd += ["-c:a", aac_encoder(), "-b:a", "64k"]
                    cmd += ["-movflags", "+faststart", "-f", "mp4", str(tmp_raw)]
                    run(cmd)
                _inject_itunes_freeform_tags(tmp_raw, tmp_out, provenance_tags(book))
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
            mp3_dir = book.out / "mp3" / folder
            mp3_dir.mkdir(parents=True, exist_ok=True)
            for i, (ch, src) in enumerate(zip(active_chapters, audio_sources), 1):
                name = mp3_dir / f"{i:02d} - {safe_name(ch['title'])}.mp3"
                tmp_mp3 = name.with_suffix(".tmp.mp3")
                cmd = ["ffmpeg", "-y", "-hide_banner", "-i", str(src)]
                if cover:
                    cmd += [
                        "-i", str(cover), "-map", "0:a", "-map", "1:v", "-c:v", _cover_video_codec(cover),
                        "-disposition:v", "attached_pic",
                        "-metadata:s:v", "title=Album cover", "-metadata:s:v", "comment=Cover (front)",
                    ]
                meta = {**t, "title": ch["title"], "track": f"{i}/{len(audio_sources)}"}
                meta.pop("description")
                for k, v in meta.items():
                    cmd += ["-metadata", f"{k}={v}"]
                cmd += ["-c:a", "libmp3lame", "-b:a", "96k", "-id3v2_version", "3", str(tmp_mp3)]
                try:
                    run(cmd)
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
