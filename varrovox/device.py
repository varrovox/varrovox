"""Accelerator detection, VRAM cache clearing, HuggingFace cached downloads, and voice/speed specs."""
from __future__ import annotations

import gc
import math
import re
import sys
from typing import Callable, TypeVar

from .book import env_get

KOKORO_REPO = "hexgrad/Kokoro-82M"
SPEED_MIN = 0.5
SPEED_MAX = 2.0

SAFE_VOICE_RE = re.compile(r"^[A-Za-z0-9_,=-]{1,120}$")
_VOICE_PART_RE = re.compile(r"^([A-Za-z0-9_-]{1,40})(?:=([1-9][0-9]{0,3}))?$")

T = TypeVar("T")


def format_exception(ex: BaseException) -> str:
    """Return a guaranteed non-empty, human-readable error string for worker/agent responses."""
    if isinstance(ex, SystemExit):
        code = ex.code
        if isinstance(code, str) and code.strip():
            return code.strip()
        if code is not None and code != "":
            return f"SystemExit({code!r})"
        return "SystemExit"
    cls = type(ex).__name__
    msg = str(ex).strip()
    if not msg:
        return cls
    if msg.startswith(f"{cls}:"):
        return msg
    return f"{cls}: {msg}"


def validate_speed(speed: float | int | str) -> float:
    speed_f = float(speed)
    if not math.isfinite(speed_f) or speed_f < SPEED_MIN or speed_f > SPEED_MAX:
        raise ValueError(f"Invalid speed {speed!r}: must be between {SPEED_MIN} and {SPEED_MAX}")
    return speed_f


def _parse_voice_weights(voice: str) -> list[tuple[str, int]]:
    spec = (voice or "").strip()
    if not spec or not SAFE_VOICE_RE.match(spec):
        raise ValueError(f"Invalid voice identifier: {voice!r}")
    raw_parts = spec.split(",")
    if len(raw_parts) > 8:
        raise ValueError(f"Too many voices in blend (max 8): {voice!r}")
    parsed: list[tuple[str, int]] = []
    for part in raw_parts:
        m = _VOICE_PART_RE.match(part)
        if not m:
            raise ValueError(f"Invalid voice component {part!r} in {voice!r}")
        name = m.group(1)
        weight = int(m.group(2)) if m.group(2) is not None else 1
        parsed.append((name, weight))
    return parsed


def parse_voice_spec(voice: str) -> list[tuple[str, float]]:
    """Parse a Kokoro voice ID or blend spec into normalized `(voice_id, weight)` pairs.

    Supports single voices (`am_puck`), equal-weight comma blends (`bm_george,am_fenrir`),
    and integer-weighted blends (`bm_george=60,am_onyx=40`, `am_fenrir=45,bm_george=40,af_heart=15`).
    """
    parsed = _parse_voice_weights(voice)
    total = float(sum(w for _, w in parsed))
    return [(name, w / total) for name, w in parsed]


def canonical_voice_cache_name(voice: str) -> str:
    """Return a canonical filesystem-safe cache directory name for a voice or blend spec.

    Single voices preserve their exact ID (backwards-compatible with existing caches).
    Multi-voice blends are sorted and integer-weight reduced by GCD so equivalent blends
    like `bm_george=60,am_onyx=40` and `am_onyx=40,bm_george=60` share the same cache.
    """
    weights: dict[str, int] = {}
    for name, w in _parse_voice_weights(voice):
        weights[name] = weights.get(name, 0) + w
    if len(weights) == 1:
        return next(iter(weights))
    g = 0
    for w in weights.values():
        g = math.gcd(g, w)
    g = max(g, 1)
    return ",".join(f"{name}={weights[name] // g}" for name in sorted(weights))


def detect_device(explicit: str | None = None) -> str:
    """Pick the best available PyTorch accelerator: explicit/env -> CUDA -> Intel XPU -> Apple MPS -> CPU."""
    chosen = (explicit or env_get("DEVICE") or "").strip() or None
    if chosen and chosen.lower() != "mlx":
        return chosen
    import torch

    if torch.cuda.is_available():
        return "cuda"
    if hasattr(torch, "xpu") and torch.xpu.is_available():
        return "xpu"
    if hasattr(torch.backends, "mps") and torch.backends.mps.is_available():
        return "mps"
    return "cpu"


def clear_mlx_cache() -> None:
    """Release unused MLX Metal cache buffers without unloading resident model weights."""
    mx = sys.modules.get("mlx.core")
    if mx is None:
        return
    try:
        if hasattr(mx, "clear_cache"):
            mx.clear_cache()
        elif hasattr(mx, "metal") and hasattr(mx.metal, "clear_cache"):
            mx.metal.clear_cache()
    except Exception:
        pass


def clear_device_cache(*, collect: bool = True) -> None:
    """Release unused GPU/Metal allocator cache blocks between stages while keeping model weights resident."""
    if collect:
        gc.collect()
    if "mlx.core" in sys.modules:
        clear_mlx_cache()
    torch = sys.modules.get("torch")
    if torch is None:
        return
    try:
        if torch.cuda.is_available():
            torch.cuda.empty_cache()
        elif hasattr(torch, "xpu") and torch.xpu.is_available():
            torch.xpu.empty_cache()
        elif hasattr(torch, "mps") and hasattr(torch.backends, "mps") and torch.backends.mps.is_available():
            torch.mps.empty_cache()
    except Exception:
        pass


def hf_download_cached(repo_id: str, filename: str) -> str:
    """Download a single HuggingFace Hub file, preferring the local cache without network traffic."""
    from huggingface_hub import hf_hub_download

    try:
        return hf_hub_download(repo_id=repo_id, filename=filename, local_files_only=True)
    except (OSError, ValueError):
        return hf_hub_download(repo_id=repo_id, filename=filename)


def hf_from_pretrained_cached(loader: Callable[..., T], model_id: str, *, offline: bool = False, **kwargs) -> T:
    """Invoke a transformers `.from_pretrained` loader preferring local cache first."""
    try:
        return loader(model_id, local_files_only=True, **kwargs)
    except OSError:
        if offline:
            raise
        return loader(model_id, **kwargs)
