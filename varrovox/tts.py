"""Kokoro synthesis with a per-chunk audio + pred_dur cache keyed by (voice, speed, phonemes).

G2P is cheap and runs every time; synthesis is the slow part and only runs for phoneme chunks
not already in cache/. Paragraph sentences are packed into <=510-phoneme chunks to preserve
Kokoro's long-context voice stability and prosody, while Kokoro's internal `pred_dur` gives
exact per-sentence timestamps (~25 ms frame grid) with zero amplitude-trimming heuristics.
"""
from __future__ import annotations

import atexit
import contextlib
import hashlib
import json
import math
import os
import queue
import re
import sys
import tempfile
import threading
import time
import warnings
from dataclasses import dataclass
from pathlib import Path
from typing import Callable

import numpy as np
import soundfile as sf

from .book import CACHE, Book, atomic_write_text, env_get
from .device import (
    KOKORO_REPO as REPO,
    GPUPacer,
    canonical_voice_cache_name,
    clear_device_cache,
    clear_mlx_cache,
    configure_xpu_memory_limits,
    detect_device,
    hf_download_cached,
    pacer_from_env,
    parse_voice_spec,
    validate_speed,
)
from .text import Lexicon

SR = 24000
os.environ.setdefault("PYTORCH_ENABLE_MPS_FALLBACK", "1")


def load_voice_pack(pipe, voice: str, device):
    """Load a single Kokoro voice tensor or compute a weighted blend onto `device`."""
    if str(device).strip().lower() == "mlx":
        from .mlx_kokoro import load_mlx_voice_pack

        return load_mlx_voice_pack(pipe, voice)
    parts = parse_voice_spec(voice)
    loader = getattr(pipe, "load_single_voice", None) or pipe.load_voice
    if len(parts) == 1:
        return loader(parts[0][0]).to(device)
    blended = None
    for name, weight in parts:
        tensor = loader(name).to(device)
        scaled = tensor * weight
        blended = scaled if blended is None else (blended + scaled)
    return blended


@dataclass
class AlignedSpan:
    seg_id: str | None
    start_sample: int
    end_sample: int
    extra_ids: tuple[str, ...] = ()


def detect_tts_device(explicit: str | None = None) -> str:
    """Pick the best Kokoro TTS backend/device: explicit/env -> Apple MLX -> PyTorch CUDA/XPU/MPS/CPU."""
    chosen = (explicit or env_get("DEVICE") or "").strip() or None
    if chosen:
        return chosen.lower() if chosen.lower() == "mlx" else chosen
    from .mlx_kokoro import is_mlx_available

    if is_mlx_available():
        return "mlx"
    return detect_device()


def _atomic_write_flac(path: Path, audio: np.ndarray):
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=path.parent, suffix=".tmp.flac")
    os.close(fd)
    try:
        sf.write(tmp_name, audio, SR, subtype="PCM_16", format="FLAC")
        os.replace(tmp_name, path)
    except BaseException:
        Path(tmp_name).unlink(missing_ok=True)
        raise


def apply_edge_fade(audio: np.ndarray, fade_ms: float = 4.0) -> np.ndarray:
    """Apply a subtle 4ms cosine-like linear fade-in/out to prevent splice clicks at silence edges."""
    n_fade = int(round(fade_ms * SR / 1000.0))
    if n_fade <= 1 or len(audio) < 2 * n_fade:
        return audio
    out = audio.copy()
    ramp = np.linspace(0.0, 1.0, n_fade, dtype=np.float32)
    out[:n_fade] *= ramp
    out[-n_fade:] *= ramp[::-1]
    return out


def soft_limit(audio: np.ndarray, knee: float = 0.92, ceiling: float = 0.98, *, in_place: bool = False) -> np.ndarray:
    """Leave samples within [-knee, knee] untouched and smoothly compress peaks below ceiling."""
    if len(audio) == 0:
        return audio
    peak = float(np.max(np.abs(audio)))
    if peak <= knee:
        return audio
    out = audio if in_place else audio.copy()
    headroom = ceiling - knee
    mag = np.abs(out)
    mask = mag > knee
    excess = (mag[mask] - knee) / headroom
    out[mask] = np.sign(out[mask]) * (knee + headroom * np.tanh(excess))
    return out


_HEX2_RE = re.compile(r"^[0-9a-f]{2}$")
_RESERVED_CACHE_DIRS = frozenset({"hf", "prep", "covers", "tmp"})
_DEFAULT_TTS_CACHE_MAX_GB = 10.0


class _AsyncCacheWriter:
    """Bounded background writer for Kokoro chunk `.flac` + `.dur.json` cache pairs.

    Hides synchronous FLAC compression and atomic-rename I/O latency off the GPU synthesis
    thread while keeping in-flight items immediately visible to same-process lookups.
    """

    def __init__(self, maxsize: int = 16):
        self._lock = threading.Lock()
        self._pending: dict[Path, tuple[np.ndarray, list[int], int]] = {}
        self._seq = 0
        self._q: queue.Queue[tuple[Path, Path, np.ndarray, list[int], int]] = queue.Queue(maxsize=maxsize)
        self._thread: threading.Thread | None = None

    def _ensure_started_locked(self):
        if self._thread is None or not self._thread.is_alive():
            t = threading.Thread(target=self._run, name="varrovox-cache-writer", daemon=True)
            t.start()
            self._thread = t

    def get_pending(self, audio_path: Path) -> tuple[np.ndarray, list[int]] | None:
        with self._lock:
            entry = self._pending.get(audio_path)
            if entry is None:
                return None
            return entry[0].copy(), list(entry[1])

    def enqueue(self, audio_path: Path, dur_path: Path, audio: np.ndarray, pred_dur: list[int]):
        dur_copy = list(pred_dur)
        with self._lock:
            self._seq += 1
            seq = self._seq
            self._pending[audio_path] = (audio, dur_copy, seq)
            self._ensure_started_locked()
        self._q.put((audio_path, dur_path, audio, dur_copy, seq))

    def _run(self):
        while True:
            audio_path, dur_path, audio, pred_dur, seq = self._q.get()
            try:
                _atomic_write_flac(audio_path, audio)
                atomic_write_text(dur_path, json.dumps(pred_dur))
            except Exception as exc:
                print(f"[tts-cache] warning: failed to write cache chunk {audio_path.name}: {exc}", file=sys.stderr)
            finally:
                with self._lock:
                    cur = self._pending.get(audio_path)
                    if cur is not None and cur[2] == seq:
                        del self._pending[audio_path]
                self._q.task_done()

    def flush(self):
        self._q.join()


_CACHE_WRITER = _AsyncCacheWriter()
atexit.register(_CACHE_WRITER.flush)


def flush_tts_cache_writes():
    """Block until all queued background TTS cache writes have landed on disk."""
    _CACHE_WRITER.flush()


def _tts_cache_max_bytes() -> int:
    raw = env_get("TTS_CACHE_MAX_GB", str(_DEFAULT_TTS_CACHE_MAX_GB)).strip()
    try:
        gb = float(raw)
    except ValueError:
        gb = _DEFAULT_TTS_CACHE_MAX_GB
    if not math.isfinite(gb) or gb <= 0:
        return 0
    return int(gb * (1024 ** 3))


def _touch_cache_lru(path: Path, *, min_age_s: float = 3600.0):
    """Refresh mtime at most once per hour so LRU pruning stays accurate even on noatime mounts."""
    try:
        st = path.stat()
        if time.time() - st.st_mtime >= min_age_s:
            os.utime(path, None)
    except OSError:
        pass


def prune_tts_cache(cache_root: Path | None = None, max_bytes: int | None = None) -> dict[str, int]:
    """Prune oldest Kokoro chunk cache entries (`.flac` + `.dur.json`) down to 85% of `max_bytes`.

    Strictly scopes deletions to 2-hex-char shard subdirectories under voice cache folders;
    never touches `hf/`, `prep/`, `covers/`, or any other non-chunk directories.
    """
    root = Path(cache_root) if cache_root is not None else CACHE
    limit = _tts_cache_max_bytes() if max_bytes is None else int(max_bytes)
    if limit <= 0 or not root.exists():
        return {"pruned_chunks": 0, "freed_bytes": 0, "remaining_bytes": 0}

    now = time.time()
    entries: list[tuple[float, int, Path, Path]] = []
    total_bytes = 0

    try:
        voice_dirs = list(root.iterdir())
    except OSError:
        return {"pruned_chunks": 0, "freed_bytes": 0, "remaining_bytes": 0}

    for vdir in voice_dirs:
        if not vdir.is_dir() or vdir.name in _RESERVED_CACHE_DIRS:
            continue
        try:
            shards = list(vdir.iterdir())
        except OSError:
            continue
        for shard in shards:
            if not shard.is_dir() or not _HEX2_RE.match(shard.name):
                continue
            try:
                with os.scandir(shard) as it:
                    for dent in it:
                        name = dent.name
                        if name.endswith(".tmp") or name.endswith(".tmp.flac"):
                            try:
                                if now - dent.stat().st_mtime > 3600.0:
                                    Path(dent.path).unlink(missing_ok=True)
                            except OSError:
                                pass
                            continue
                        if not name.endswith(".flac"):
                            continue
                        try:
                            st = dent.stat()
                        except OSError:
                            continue
                        flac_path = Path(dent.path)
                        dur_path = flac_path.with_suffix(".dur.json")
                        pair_bytes = st.st_size
                        try:
                            pair_bytes += dur_path.stat().st_size
                        except OSError:
                            pass
                        total_bytes += pair_bytes
                        entries.append((st.st_mtime, pair_bytes, flac_path, dur_path))
            except OSError:
                continue

    if total_bytes <= limit:
        return {"pruned_chunks": 0, "freed_bytes": 0, "remaining_bytes": total_bytes}

    target_bytes = int(limit * 0.85)
    entries.sort(key=lambda item: item[0])
    pruned = 0
    freed = 0
    for _mtime, pair_bytes, flac_path, dur_path in entries:
        if total_bytes <= target_bytes:
            break
        try:
            flac_path.unlink(missing_ok=True)
            dur_path.unlink(missing_ok=True)
            total_bytes -= pair_bytes
            freed += pair_bytes
            pruned += 1
        except OSError:
            continue

    if pruned > 0:
        print(
            f"[tts-cache] pruned {pruned} old chunk(s) "
            f"({freed / (1024 ** 2):.1f} MB freed; {total_bytes / (1024 ** 3):.2f} GB remaining)",
            file=sys.stderr,
        )
    return {"pruned_chunks": pruned, "freed_bytes": freed, "remaining_bytes": total_bytes}


_PRUNE_LOCK = threading.Lock()
_LAST_PRUNE_TS = 0.0
_PRUNE_INTERVAL_S = 1800.0


def maybe_prune_tts_cache_async(cache_root: Path | None = None):
    """Trigger non-blocking background LRU cache pruning at most once every 30 minutes."""
    global _LAST_PRUNE_TS
    if _tts_cache_max_bytes() <= 0:
        return
    now = time.monotonic()
    with _PRUNE_LOCK:
        if _LAST_PRUNE_TS > 0 and (now - _LAST_PRUNE_TS) < _PRUNE_INTERVAL_S:
            return
        _LAST_PRUNE_TS = now
    root = Path(cache_root) if cache_root is not None else CACHE
    threading.Thread(
        target=prune_tts_cache,
        kwargs={"cache_root": root},
        name="varrovox-cache-prune",
        daemon=True,
    ).start()


def _pack_balanced(
    pieces: list[tuple[str | None, tuple[str, ...], str, int]],
    space_in_vocab: int,
    limit: int = 510,
) -> list[tuple[str, int, list[tuple[str | None, tuple[str, ...], int, int]]]]:
    """Pack phoneme pieces into the minimum number of <=510-phoneme chunks with balanced lengths
    so Kokoro's length-indexed voice vectors don't suffer abrupt timbre shifts on tiny tail chunks.
    Single-chunk paragraphs remain byte-identical to greedy packing.
    """
    n = len(pieces)
    if n == 0:
        return []

    def build_chunk(lo_idx: int, hi_idx: int):
        cur_ps = ""
        cur_vlen = 0
        cur_slices: list[tuple[str | None, tuple[str, ...], int, int]] = []
        for idx in range(lo_idx, hi_idx):
            seg_id, extra_ids, ps, vlen = pieces[idx]
            sep = " " if cur_ps else ""
            sep_v = space_in_vocab if cur_ps else 0
            lo = cur_vlen + sep_v
            hi = lo + vlen
            cur_ps = cur_ps + sep + ps
            cur_vlen = hi
            cur_slices.append((seg_id, extra_ids, lo, hi))
        return (cur_ps, cur_vlen, cur_slices)

    tot_len = sum(len(p[2]) for p in pieces) + max(0, n - 1)
    tot_vlen = sum(p[3] for p in pieces) + space_in_vocab * max(0, n - 1)
    if tot_len <= limit and tot_vlen <= limit:
        return [build_chunk(0, n)]

    pref_len = [0] * (n + 1)
    pref_vlen = [0] * (n + 1)
    for i, (_, _, ps, vlen) in enumerate(pieces):
        pref_len[i + 1] = pref_len[i] + len(ps)
        pref_vlen[i + 1] = pref_vlen[i] + vlen

    def span_len(i: int, j: int) -> int:
        return (pref_len[j] - pref_len[i]) + max(0, j - i - 1)

    def span_vlen(i: int, j: int) -> int:
        return (pref_vlen[j] - pref_vlen[i]) + space_in_vocab * max(0, j - i - 1)

    k = 0
    pos = 0
    while pos < n:
        nxt = pos + 1
        while nxt < n and span_len(pos, nxt + 1) <= limit and span_vlen(pos, nxt + 1) <= limit:
            nxt += 1
        k += 1
        pos = nxt

    target = tot_len / max(k, 1)
    inf = (n + 1, float("inf"), -1)
    dp: list[tuple[int, float, int]] = [inf] * (n + 1)
    dp[n] = (0, 0.0, n)
    for i in range(n - 1, -1, -1):
        best = inf
        for j in range(i + 1, n + 1):
            slen = span_len(i, j)
            svlen = span_vlen(i, j)
            if j > i + 1 and (slen > limit or svlen > limit):
                break
            sub_k, sub_cost, _ = dp[j]
            if sub_k >= n + 1:
                continue
            cand = (sub_k + 1, sub_cost + (slen - target) ** 2, j)
            if cand < best:
                best = cand
        dp[i] = best

    out = []
    pos = 0
    while pos < n:
        nxt = dp[pos][2]
        if nxt <= pos:
            nxt = pos + 1
        out.append(build_chunk(pos, nxt))
        pos = nxt
    return out


@contextlib.contextmanager
def track_g2p_fallbacks(tts):
    """Record words misaki delegates to espeak fallback while keeping `g2p.fallback` cleanly restored."""
    g2p = tts.g2p_pipe.g2p
    fallback_words: set[str] = set()
    real_fallback = g2p.fallback
    if real_fallback:
        g2p.fallback = lambda tk: (fallback_words.add(tk.text), real_fallback(tk))[1]
    try:
        yield fallback_words
    finally:
        if real_fallback:
            g2p.fallback = real_fallback


def create_g2p_pipeline(lang: str):
    """Create a model-free Misaki G2P `KPipeline` with noisy upstream deprecation warnings suppressed."""
    with warnings.catch_warnings():
        warnings.simplefilter("ignore", UserWarning)
        warnings.simplefilter("ignore", FutureWarning)
        from kokoro import KPipeline

        return KPipeline(lang_code=lang, repo_id=REPO, model=False)


class Kokoro:
    def __init__(
        self,
        voice: str,
        lang: str,
        speed: float = 1.0,
        device: str | None = None,
        g2p_pipe=None,
        model=None,
        pack=None,
        *,
        cache_root: Path | None = None,
        pacer: GPUPacer | None = None,
    ):
        parse_voice_spec(voice)
        self.voice = voice
        self.lang = lang
        self.speed = validate_speed(speed)
        self.device = device or env_get("DEVICE") or None
        self.g2p_pipe = g2p_pipe if g2p_pipe is not None else create_g2p_pipeline(lang)
        self.model = model
        self.pack = pack
        self.pacer: GPUPacer | None = pacer if pacer is not None else pacer_from_env()
        self._vocab: dict[str, int] | None = model.vocab if model is not None else None
        base_cache = Path(cache_root) if cache_root is not None else CACHE
        self.cache_dir = base_cache / canonical_voice_cache_name(voice)
        self.cache_dir.mkdir(parents=True, exist_ok=True)
        self.hits = self.misses = 0
        self._infer_count = 0

    @property
    def vocab(self) -> dict[str, int]:
        if self._vocab is None:
            if self.model is not None:
                self._vocab = self.model.vocab
            else:
                cfg_path = hf_download_cached(REPO, "config.json")
                with open(cfg_path, "r", encoding="utf-8") as f:
                    self._vocab = json.load(f)["vocab"]
        return self._vocab

    def phonemize(self, text: str):
        """-> (tokens, [(graphemes, phonemes)]) chunked to Kokoro's 510-phoneme limit."""
        _, tokens = self.g2p_pipe.g2p(text)
        chunks = [(gs, ps) for gs, ps, _ in self.g2p_pipe.en_tokenize(tokens) if ps]
        return tokens, chunks

    def ensure_loaded(self) -> None:
        """Ensure backend model weights and voice pack are resident."""
        if self.model is None:
            self._load_model()
        elif self.pack is None:
            self.pack = load_voice_pack(self.g2p_pipe, self.voice, self.model.device)

    def _load_model(self):
        explicit_device = self.device
        chosen = detect_tts_device(explicit_device)
        if chosen == "mlx":
            try:
                from .mlx_kokoro import MLXKokoroModel

                self.device = "mlx"
                self.model = MLXKokoroModel(repo_id=REPO)
                self._vocab = self.model.vocab
                self.pack = load_voice_pack(self.g2p_pipe, self.voice, "mlx")
                return
            except Exception as exc:
                if explicit_device and explicit_device.strip().lower() == "mlx":
                    raise
                print(
                    f"[tts] warning: MLX backend failed to initialize ({exc}); falling back to PyTorch",
                    file=sys.stderr,
                )
                chosen = detect_device()

        with warnings.catch_warnings():
            warnings.simplefilter("ignore", UserWarning)
            warnings.simplefilter("ignore", FutureWarning)
            from kokoro import KModel

            self.device = chosen
            if str(self.device).strip().lower().startswith("xpu"):
                configure_xpu_memory_limits(self.device)
            self.model = KModel(repo_id=REPO).to(self.device).eval()
            from .torch_kokoro import optimize_torch_kokoro

            optimize_torch_kokoro(self.model, device=self.device)
        self._vocab = self.model.vocab
        if str(self.device).startswith("mps"):
            # PyTorch MPS torch.stft emits -0.0 in imag for DC/Nyquist bins, flipping torch.angle
            # from +pi to -pi and distorting noise_convs in Kokoro's ISTFTNet vocoder.
            stft = self.model.decoder.generator.stft
            orig_transform = stft.transform

            def _cpu_transform(x):
                mag, phase = orig_transform(x.cpu())
                return mag.to(x.device), phase.to(x.device)

            stft.transform = _cpu_transform
        self.pack = load_voice_pack(self.g2p_pipe, self.voice, self.device)

    def _cache_paths(self, ps: str):
        key = hashlib.sha1(f"{REPO}|{self.speed}|{ps}".encode()).hexdigest()
        sub = self.cache_dir / key[:2]
        return sub / f"{key}.flac", sub / f"{key}.dur.json"

    def _infer(self, ps: str) -> tuple[np.ndarray, list[int]]:
        self.ensure_loaded()
        pacer = self.pacer

        if str(getattr(self.model, "device", self.device)) == "mlx":
            if pacer is not None and pacer.enabled:
                if getattr(self.model, "_supports_stage_pacing", False):
                    audio, pred_dur = self.model.infer(
                        ps[:510], self.pack, self.speed, on_stage_done=pacer.pace
                    )
                else:
                    t0 = time.monotonic()
                    audio, pred_dur = self.model.infer(ps[:510], self.pack, self.speed)
                    pacer.pace(time.monotonic() - t0)
            else:
                audio, pred_dur = self.model.infer(ps[:510], self.pack, self.speed)
            self._infer_count += 1
            if self._infer_count % 16 == 0:
                clear_mlx_cache()
            return audio, pred_dur

        import torch
        from kokoro import KPipeline

        t0 = time.monotonic() if (pacer is not None and pacer.enabled) else 0.0
        with torch.inference_mode():
            out = KPipeline.infer(self.model, ps[:510], self.pack, self.speed)
        audio = out.audio.detach().cpu().numpy().astype(np.float32)
        pred_dur = [int(x) for x in out.pred_dur.detach().cpu().tolist()] if out.pred_dur is not None else []
        del out
        if pacer is not None and pacer.enabled:
            pacer.pace(time.monotonic() - t0)
        self._infer_count += 1
        dev_str = str(getattr(self.model, "device", self.device) or self.device or "").strip().lower()
        # Keep XPU (4 GB discrete cards / Level Zero), MPS unified-memory, and CUDA/ROCm
        # allocators bounded across multi-hour chapters where variable phoneme lengths fragment blocks.
        if dev_str.startswith("xpu") and self._infer_count % 16 == 0:
            clear_device_cache(collect=False)
        elif dev_str.startswith("mps") and self._infer_count % 32 == 0:
            clear_device_cache(collect=False)
        elif dev_str.startswith("cuda") and self._infer_count % 64 == 0:
            clear_device_cache(collect=False)
        return audio, pred_dur

    def _synth_cached(self, ps: str, *, need_dur: bool) -> tuple[np.ndarray, list[int] | None]:
        ps = ps[:510]
        audio_path, dur_path = self._cache_paths(ps)
        pending = _CACHE_WRITER.get_pending(audio_path)
        if pending is not None:
            self.hits += 1
            return pending
        if audio_path.exists() and (not need_dur or dur_path.exists()):
            try:
                audio = sf.read(audio_path, dtype="float32")[0]
                pred_dur = json.loads(dur_path.read_text(encoding="utf-8")) if need_dur else None
                _touch_cache_lru(audio_path)
                self.hits += 1
                return audio, pred_dur
            except Exception:
                # Corrupt/partial cache entry from an earlier crash: regenerate cleanly
                audio_path.unlink(missing_ok=True)
                dur_path.unlink(missing_ok=True)
        self.misses += 1
        audio, pred_dur = self._infer(ps)
        _CACHE_WRITER.enqueue(audio_path, dur_path, audio, pred_dur)
        return audio, pred_dur

    def synth_with_dur(self, ps: str) -> tuple[np.ndarray, list[int]]:
        audio, pred_dur = self._synth_cached(ps, need_dur=True)
        assert pred_dur is not None
        return audio, pred_dur

    def synth(self, ps: str) -> np.ndarray:
        audio, _ = self._synth_cached(ps, need_dur=False)
        return audio

    def speak(self, text: str) -> np.ndarray:
        _, chunks = self.phonemize(text)
        parts = [apply_edge_fade(self.synth(ps)) for _, ps in chunks]
        return soft_limit(np.concatenate(parts)) if parts else np.zeros(0, np.float32)

    def speak_aligned(
        self,
        items: list[tuple[str | None, str, tuple[str, ...]]],
        on_chunk: Callable[[int, int], None] | None = None,
    ) -> tuple[np.ndarray, list[AlignedSpan]]:
        """Synthesize a paragraph's sentences packed into <=510-phoneme chunks and return
        `(audio, spans)` with exact sample bounds derived from Kokoro's `pred_dur`.
        """
        vocab = self.vocab
        pieces: list[tuple[str | None, tuple[str, ...], str, int]] = []
        for seg_id, text, extra_ids in items:
            if not text.strip():
                continue
            _, chunks = self.phonemize(text)
            for _, ps in chunks:
                ps = ps[:510]
                vlen = sum(1 for c in ps if c in vocab)
                if vlen > 0:
                    pieces.append((seg_id, extra_ids, ps, vlen))

        if not pieces:
            return np.zeros(0, np.float32), []

        space_in_vocab = 1 if " " in vocab else 0
        packed = _pack_balanced(pieces, space_in_vocab, limit=510)

        audio_parts: list[np.ndarray] = []
        raw_spans: list[AlignedSpan] = []
        sample_offset = 0

        total_chunks = len(packed)
        for chunk_idx, (chunk_ps, chunk_vlen, slices) in enumerate(packed, 1):
            audio, pred_dur = self.synth_with_dur(chunk_ps)
            n_samples = len(audio)
            audio_parts.append(apply_edge_fade(audio))
            if on_chunk:
                on_chunk(chunk_idx, total_chunks)

            if pred_dur and len(pred_dur) == chunk_vlen + 2 and sum(pred_dur) > 0:
                total_frames = sum(pred_dur)
                spf = n_samples / total_frames
                cum = [0]
                acc = 0
                for f in pred_dur:
                    acc += f
                    cum.append(acc)
                # Kokoro's ISTFTNet vocoder begins acoustic speech onset ~20-75 ms before the
                # nominal pred_dur frame boundary (preceded by trailing pause silence).
                # Shift start earlier by 62.5 ms (clamped so spans remain monotonic/non-overlapping)
                # so sentence seeks and Readaloud SMIL clips do not clip the opening syllable.
                onset_lead = int(round(0.0625 * SR))
                for seg_id, extra_ids, lo, hi in slices:
                    raw_s0 = sample_offset + min(n_samples, max(0, round(cum[1 + lo] * spf)))
                    raw_s1 = sample_offset + min(n_samples, max(raw_s0 - sample_offset, round(cum[1 + hi] * spf)))
                    s0 = max(sample_offset, raw_s0 - onset_lead)
                    if raw_spans and raw_spans[-1].end_sample > s0:
                        s0 = max(s0, raw_spans[-1].start_sample)
                        raw_spans[-1].end_sample = min(raw_spans[-1].end_sample, s0)
                    s1 = max(s0, raw_s1)
                    raw_spans.append(AlignedSpan(seg_id, s0, s1, extra_ids))
            else:
                denom = max(chunk_vlen, 1)
                for seg_id, extra_ids, lo, hi in slices:
                    s0 = sample_offset + round(n_samples * lo / denom)
                    s1 = sample_offset + round(n_samples * hi / denom)
                    raw_spans.append(AlignedSpan(seg_id, s0, max(s0, s1), extra_ids))

            sample_offset += n_samples

        # Merge consecutive spans belonging to the same non-None seg_id (mega-sentence split)
        merged: list[AlignedSpan] = []
        for sp in raw_spans:
            if merged and sp.seg_id is not None and merged[-1].seg_id == sp.seg_id:
                merged[-1].end_sample = sp.end_sample
            else:
                merged.append(sp)

        return np.concatenate(audio_parts), merged


def voice_for(book: Book) -> tuple[Kokoro, Lexicon]:
    m = book.meta
    return Kokoro(m["voice"], m["lang"], float(m.get("speed", 1.0))), Lexicon(book.lexicon_paths(), m["lang"])


def silence(seconds: float) -> np.ndarray:
    import math

    if not isinstance(seconds, (int, float)) or not math.isfinite(seconds):
        return np.zeros(0, np.float32)
    samples = max(0, min(int(round(seconds * SR)), 30 * SR))
    return np.zeros(samples, np.float32)
