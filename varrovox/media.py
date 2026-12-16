"""Zero-ML FFmpeg/FFprobe audio helpers and MP4/M4B atom patching."""
from __future__ import annotations

import json
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import threading
import wave
from pathlib import Path
from typing import Callable

AUDIO_EXTS = frozenset({
    ".m4b", ".m4a", ".mp3", ".opus", ".flac", ".ogg", ".oga", ".wav", ".aac", ".wma",
})
AAC_CONTAINER_EXTS = frozenset({".m4a", ".m4b", ".mp4"})
COVER_EXTS = frozenset({".jpg", ".jpeg", ".png", ".webp"})
COVER_NAMES = ("cover", "folder", "front", "artwork", "album")

_AAC_ENCODER_LOCK = threading.Lock()
_AAC_ENCODER_CACHE: str | None = None


def aac_encoder() -> str:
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
            except (OSError, subprocess.SubprocessError):
                pass
        _AAC_ENCODER_CACHE = chosen
        return chosen


def run_ffmpeg(cmd: list[str], *, context: str = "ffmpeg") -> subprocess.CompletedProcess[str]:
    r = subprocess.run(cmd, capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(f"{context} failed:\n{r.stderr[-2000:]}")
    return r


def run_ffmpeg_aac(
    build_cmd: Callable[[str], list[str]],
    tmp_path: Path,
    *,
    context: str = "ffmpeg",
) -> subprocess.CompletedProcess[str]:
    """Run an AAC encoding ffmpeg command with automatic `aac_at` -> native `aac` fallback."""
    enc = aac_encoder()
    r = subprocess.run(build_cmd(enc), capture_output=True, text=True)
    if r.returncode != 0 and enc != "aac":
        r = subprocess.run(build_cmd("aac"), capture_output=True, text=True)
    if r.returncode != 0:
        tmp_path.unlink(missing_ok=True)
        raise RuntimeError(f"{context} failed:\n{r.stderr[-2000:]}")
    return r


def wav_frames_and_rate(path: Path) -> tuple[int, int]:
    try:
        with wave.open(str(path), "rb") as wf:
            return wf.getnframes(), wf.getframerate()
    except wave.Error:
        import soundfile as sf

        info = sf.info(path)
        return info.frames, info.samplerate


def wav_duration_ms(path: Path) -> int:
    frames, rate = wav_frames_and_rate(path)
    return round(frames * 1000 / rate) if rate else 0


def probe_duration_ms(audio_path: Path, wav_fallback: Path | None = None) -> int:
    try:
        r = subprocess.run(
            [
                "ffprobe", "-v", "error",
                "-protocol_whitelist", "file",
                "-show_entries", "format=duration",
                "-of", "default=noprint_wrappers=1:nokey=1",
                "-i", str(audio_path.resolve()),
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
    except subprocess.TimeoutExpired:
        r = None
    if r is not None and r.returncode == 0 and r.stdout.strip():
        try:
            return round(float(r.stdout.strip()) * 1000)
        except ValueError:
            pass
    if wav_fallback and wav_fallback.exists():
        return wav_duration_ms(wav_fallback)
    return 0


def source_duration_ms(path: Path) -> int:
    if path.suffix.lower() == ".wav":
        return wav_duration_ms(path)
    return probe_duration_ms(path)


def audio_stream_sig(p: Path) -> tuple[str, int, int] | None:
    """Return `(codec_name, sample_rate, channels)` for `p` via ffprobe, or None."""
    try:
        r = subprocess.run(
            [
                "ffprobe", "-v", "error",
                "-protocol_whitelist", "file",
                "-select_streams", "a:0",
                "-show_entries", "stream=codec_name,sample_rate,channels",
                "-of", "json", "-i", str(p.resolve()),
            ],
            capture_output=True,
            text=True,
            timeout=60,
        )
    except subprocess.TimeoutExpired:
        return None
    if r.returncode != 0 or not r.stdout.strip():
        return None
    try:
        streams = json.loads(r.stdout).get("streams", [])
        if not streams:
            return None
        s = streams[0]
        return (str(s.get("codec_name") or "").lower(), int(s.get("sample_rate") or 0), int(s.get("channels") or 0))
    except (ValueError, KeyError, TypeError):
        return None


def encode_chapter_m4a(wav_path: Path, m4a_path: Path) -> int:
    """Encode a chapter WAV to 64kbps mono AAC (.m4a) with `-movflags +faststart`."""
    m4a_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.m4a", dir=str(m4a_path.parent.resolve()))
    os.close(fd)
    tmp_path = Path(tmp_name).resolve()

    def _build(codec: str) -> list[str]:
        return [
            "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
            "-protocol_whitelist", "file",
            "-i", str(wav_path.resolve()),
            "-c:a", codec, "-b:a", "64k", "-ac", "1",
            "-movflags", "+faststart",
            str(tmp_path),
        ]

    try:
        run_ffmpeg_aac(_build, tmp_path, context="ffmpeg chapter m4a encoding")
        os.chmod(tmp_path, 0o644)
        os.replace(tmp_path, m4a_path)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    return probe_duration_ms(m4a_path, wav_fallback=wav_path)


def _stream_pcm_encode(audio, tmp_path: Path, codec: str, sample_rate: int) -> tuple[int, bool, str]:
    import numpy as np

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
    completed_writes = False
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
        completed_writes = True
    finally:
        if proc.stdin is not None:
            try:
                proc.stdin.close()
            except OSError:
                pass
        if not completed_writes and proc.poll() is None:
            try:
                proc.terminate()
            except OSError:
                pass
        rc = proc.wait()
        err_thread.join(timeout=5.0)
        if proc.stderr is not None:
            try:
                proc.stderr.close()
            except OSError:
                pass

    err_text = b"".join(stderr_chunks).decode("utf-8", errors="replace")[-2000:]
    return rc, broken_pipe, err_text


def encode_pcm_to_m4a(audio, m4a_path: Path, *, sample_rate: int = 24000) -> int:
    """Stream float32 mono PCM directly into `ffmpeg` stdin -> 64kbps mono AAC (.m4a),
    avoiding writing hundreds of MB of temporary uncompressed WAV audio to disk.
    """
    m4a_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".varrovox-", suffix=".tmp.m4a", dir=str(m4a_path.parent.resolve()))
    os.close(fd)
    tmp_path = Path(tmp_name).resolve()
    try:
        codec = aac_encoder()
        rc, broken_pipe, err_text = _stream_pcm_encode(audio, tmp_path, codec, sample_rate)
        if (rc != 0 or broken_pipe) and codec != "aac":
            rc, broken_pipe, err_text = _stream_pcm_encode(audio, tmp_path, "aac", sample_rate)
        if rc != 0 or broken_pipe:
            tmp_path.unlink(missing_ok=True)
            raise RuntimeError(f"ffmpeg piped chapter m4a encoding failed (rc={rc}):\n{err_text}")

        os.chmod(tmp_path, 0o644)
        os.replace(tmp_path, m4a_path)
    except BaseException:
        tmp_path.unlink(missing_ok=True)
        raise
    dur_ms = probe_duration_ms(m4a_path)
    if dur_ms <= 0 and len(audio) > 0:
        dur_ms = round(len(audio) * 1000 / sample_rate)
    return dur_ms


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
    mdir_hdlr = _pack_mp4_box(b"hdlr", b"\x00\x00\x00\x00\x00\x00\x00\x00mdirappl\x00\x00\x00\x00\x00\x00\x00\x00\x00")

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
            return b"\x00\x00\x00\x00" + mdir_hdlr + _pack_mp4_box(b"ilst", extra_atoms)
        out = bytearray(meta_payload[:4])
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
            out += _pack_mp4_box(b"meta", b"\x00\x00\x00\x00" + mdir_hdlr + _pack_mp4_box(b"ilst", extra_atoms))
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
                    if hdr + 8 > sz:
                        raise RuntimeError("Malformed MP4 stco box while injecting provenance tags")
                    count = struct.unpack(">I", new_moov[pos + hdr + 4:pos + hdr + 8])[0]
                    if hdr + 8 + count * 4 > sz:
                        raise RuntimeError("Truncated MP4 stco table while injecting provenance tags")
                    for i in range(count):
                        off_pos = pos + hdr + 8 + i * 4
                        val = struct.unpack(">I", new_moov[off_pos:off_pos + 4])[0]
                        if val >= old_moov_end:
                            updated = val + delta
                            if updated < 0 or updated > 0xFFFFFFFF:
                                raise RuntimeError("MP4 stco offset overflow while injecting provenance tags")
                            struct.pack_into(">I", new_moov, off_pos, updated)
                elif typ == b"co64":
                    if hdr + 8 > sz:
                        raise RuntimeError("Malformed MP4 co64 box while injecting provenance tags")
                    count = struct.unpack(">I", new_moov[pos + hdr + 4:pos + hdr + 8])[0]
                    if hdr + 8 + count * 8 > sz:
                        raise RuntimeError("Truncated MP4 co64 table while injecting provenance tags")
                    for i in range(count):
                        off_pos = pos + hdr + 8 + i * 8
                        val = struct.unpack(">Q", new_moov[off_pos:off_pos + 8])[0]
                        if val >= old_moov_end:
                            struct.pack_into(">Q", new_moov, off_pos, val + delta)

        shift_offsets(0, len(new_moov))
    return bytes(new_moov)


def inject_itunes_freeform_tags(src_path: Path, dst_path: Path, tags: dict[str, str]) -> None:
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
            if moov_pos > 0:
                fin.seek(0)
                remaining = moov_pos
                while remaining > 0:
                    chunk = fin.read(min(1024 * 1024, remaining))
                    if not chunk:
                        break
                    fout.write(chunk)
                    remaining -= len(chunk)
            fout.write(patched_moov)
            fin.seek(moov_pos + moov_sz)
            shutil.copyfileobj(fin, fout, 1024 * 1024)
