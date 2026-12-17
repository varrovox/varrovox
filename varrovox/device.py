"""Accelerator detection, VRAM cache clearing, HuggingFace cached downloads, and voice/speed specs."""
from __future__ import annotations

import ctypes
import ctypes.util
import gc
import math
import os
import re
import sys
import threading
import time
from typing import Callable, TypeVar

from .book import env_get

KOKORO_REPO = "hexgrad/Kokoro-82M"
DEFAULT_XPU_MEMORY_FRACTION = 0.80
SPEED_MIN = 0.5
SPEED_MAX = 2.0
GPU_DUTY_CYCLE_MIN = 0.1
GPU_DUTY_CYCLE_MAX = 1.0
DEFAULT_MACOS_AGENT_GPU_DUTY_CYCLE = 0.45
DEFAULT_AGENT_IDLE_AFTER_S = 60.0

_COREGRAPHICS_LOCK = threading.Lock()
_COREGRAPHICS_FN = None
_COREGRAPHICS_TRIED = False

# macOS <sys/resource.h> constants for setiopolicy_np
_IOPOL_TYPE_DISK = 0
_IOPOL_SCOPE_PROCESS = 0
_IOPOL_THROTTLE = 3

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


def configure_xpu_memory_limits(device: str | None = None) -> float | None:
    """Cap PyTorch's XPU caching allocator fraction so variable-length chunks reclaim cached
    VRAM blocks before Intel Level Zero hits fatal UR_RESULT_ERROR_OUT_OF_HOST_MEMORY.

    Controlled by `VARROVOX_XPU_MEMORY_FRACTION` (default: 0.80; set to `unlimited`, `none`,
    `off`, or `0` to leave PyTorch's default untouched). Returns the applied fraction or `None`.
    """
    if device is not None and not str(device).strip().lower().startswith("xpu"):
        return None
    raw = env_get("XPU_MEMORY_FRACTION", str(DEFAULT_XPU_MEMORY_FRACTION)).strip().lower()
    if raw in ("unlimited", "none", "off", "0", "-1"):
        return None
    try:
        frac = float(raw)
    except ValueError:
        frac = DEFAULT_XPU_MEMORY_FRACTION
    if not math.isfinite(frac) or frac <= 0.0:
        return None
    frac = min(1.0, max(0.1, frac))
    try:
        import torch

        if (
            hasattr(torch, "xpu")
            and torch.xpu.is_available()
            and hasattr(torch.xpu, "set_per_process_memory_fraction")
        ):
            torch.xpu.set_per_process_memory_fraction(frac, device)
            return frac
    except Exception:
        return None
    return None


_FATAL_ACCELERATOR_MARKERS = (
    "level_zero",
    "ur_result_error_",
    "ze_result_error_",
    "pi_error_",
    "xpu out of memory",
    "xpu error",
    "cuda error:",
    "cuda out of memory",
    "cublas_status_",
    "cudnn_status_",
    "mps backend out of memory",
    "mtlcommandbuffer",
    "[metal]",
    "metal::",
    "command buffer execution failed",
    "outofmemoryerror",
)


def is_fatal_accelerator_error(err_msg: str) -> bool:
    """Return True when an error string indicates a GPU/accelerator runtime failure that may
    leave the driver context wedged until the model/context is unloaded or the worker restarts."""
    lower = (err_msg or "").lower()
    return any(marker in lower for marker in _FATAL_ACCELERATOR_MARKERS)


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


def validate_gpu_duty_cycle(duty_cycle: float | int | str) -> float:
    val = float(duty_cycle)
    if not math.isfinite(val) or val < GPU_DUTY_CYCLE_MIN or val > GPU_DUTY_CYCLE_MAX:
        raise ValueError(
            f"Invalid GPU duty cycle {duty_cycle!r}: must be between {GPU_DUTY_CYCLE_MIN} and {GPU_DUTY_CYCLE_MAX}"
        )
    return val


def validate_idle_after(seconds: float | int | str) -> float:
    val = float(seconds)
    if not math.isfinite(val) or val < 0.0:
        raise ValueError(f"Invalid idle_after {seconds!r}: must be >= 0")
    return val


def macos_user_idle_seconds() -> float | None:
    """Return seconds since the last macOS keyboard/mouse/trackpad event, or `None` if unavailable."""
    global _COREGRAPHICS_FN, _COREGRAPHICS_TRIED
    if sys.platform != "darwin":
        return None
    if not _COREGRAPHICS_TRIED:
        with _COREGRAPHICS_LOCK:
            if not _COREGRAPHICS_TRIED:
                try:
                    cg = ctypes.CDLL("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
                    fn = cg.CGEventSourceSecondsSinceLastEventType
                    fn.argtypes = [ctypes.c_int32, ctypes.c_uint32]
                    fn.restype = ctypes.c_double
                    _COREGRAPHICS_FN = fn
                except Exception:
                    _COREGRAPHICS_FN = None
                finally:
                    _COREGRAPHICS_TRIED = True
    fn = _COREGRAPHICS_FN
    if fn is None:
        return None
    try:
        # kCGEventSourceStateCombinedSessionState = 0, kCGAnyInputEventType = 0xFFFFFFFF
        idle = float(fn(0, 0xFFFFFFFF))
        if math.isfinite(idle) and idle >= 0.0:
            return idle
    except Exception:
        pass
    return None


def lower_process_priority(*, nice: int = 10, low_priority_io: bool = True) -> None:
    """Best-effort CPU nice + macOS disk I/O throttling for background worker daemons."""
    if hasattr(os, "nice") and nice > 0:
        try:
            cur = os.nice(0)
            if cur < nice:
                os.nice(nice - cur)
        except OSError:
            pass
    if low_priority_io and sys.platform == "darwin":
        try:
            libc_path = ctypes.util.find_library("c") or "/usr/lib/libSystem.B.dylib"
            libc = ctypes.CDLL(libc_path)
            setiopolicy = libc.setiopolicy_np
            setiopolicy.argtypes = [ctypes.c_int, ctypes.c_int, ctypes.c_int]
            setiopolicy.restype = ctypes.c_int
            setiopolicy(_IOPOL_TYPE_DISK, _IOPOL_SCOPE_PROCESS, _IOPOL_THROTTLE)
        except Exception:
            pass


class GPUPacer:
    """Adaptive GPU duty-cycle pacer that yields between compute bursts while a desktop user is active.

    When `idle_after_s > 0`, polls `idle_seconds_fn` (macOS HID idle seconds by default):
    - Active desktop user (`idle_s < idle_after_s`): sleeps `elapsed * (1 - d) / d` (capped at
      `max_sleep_s`) after each GPU burst so `WindowServer` retains smooth GPU and memory-bandwidth
      access without long stutter freezes.
    - Idle user (`idle_s >= idle_after_s`): sleeps 0s (100% full GPU throughput).
    - No desktop sensor (`idle_s is None`): sleeps 0s when `idle_after_s > 0`.
    When `idle_after_s == 0`, always enforces `active_duty_cycle` regardless of user idle state.
    """

    def __init__(
        self,
        active_duty_cycle: float = DEFAULT_MACOS_AGENT_GPU_DUTY_CYCLE,
        *,
        idle_after_s: float = DEFAULT_AGENT_IDLE_AFTER_S,
        max_sleep_s: float = 0.35,
        idle_poll_interval_s: float = 0.25,
        idle_seconds_fn: Callable[[], float | None] | None = None,
        cancel_event: threading.Event | None = None,
        stop_event: threading.Event | None = None,
        sleep_fn: Callable[[float], None] | None = None,
    ):
        self.active_duty_cycle = validate_gpu_duty_cycle(active_duty_cycle)
        self.idle_after_s = validate_idle_after(idle_after_s)
        self.max_sleep_s = max(0.0, float(max_sleep_s))
        self.idle_poll_interval_s = max(0.0, float(idle_poll_interval_s))
        self._idle_seconds_fn = idle_seconds_fn if idle_seconds_fn is not None else macos_user_idle_seconds
        self._cancel_event = cancel_event
        self._stop_event = stop_event
        self._sleep_fn = sleep_fn
        self._last_idle_check_at = -1.0
        self._last_idle_val: float | None = None

    @property
    def enabled(self) -> bool:
        return self.active_duty_cycle < 1.0

    def with_events(
        self,
        *,
        cancel_event: threading.Event | None = None,
        stop_event: threading.Event | None = None,
    ) -> "GPUPacer":
        return GPUPacer(
            active_duty_cycle=self.active_duty_cycle,
            idle_after_s=self.idle_after_s,
            max_sleep_s=self.max_sleep_s,
            idle_poll_interval_s=self.idle_poll_interval_s,
            idle_seconds_fn=self._idle_seconds_fn,
            cancel_event=cancel_event if cancel_event is not None else self._cancel_event,
            stop_event=stop_event if stop_event is not None else self._stop_event,
            sleep_fn=self._sleep_fn,
        )

    def _current_idle_seconds(self) -> float | None:
        if self.idle_poll_interval_s > 0.0:
            now = time.monotonic()
            if self._last_idle_check_at >= 0.0 and (now - self._last_idle_check_at) < self.idle_poll_interval_s:
                return self._last_idle_val
            val = self._idle_seconds_fn()
            self._last_idle_check_at = now
            self._last_idle_val = val
            return val
        return self._idle_seconds_fn()

    def is_user_active(self) -> bool:
        if self.idle_after_s <= 0.0:
            return True
        idle_s = self._current_idle_seconds()
        if idle_s is None:
            return False
        return idle_s < self.idle_after_s

    def sleep_duration_for(self, elapsed_s: float) -> float:
        if not self.enabled or not math.isfinite(elapsed_s) or elapsed_s <= 0.0:
            return 0.0
        if not self.is_user_active():
            return 0.0
        d = self.active_duty_cycle
        return min(self.max_sleep_s, elapsed_s * (1.0 - d) / d)

    def _is_cancelled(self) -> bool:
        return bool(
            (self._cancel_event is not None and self._cancel_event.is_set())
            or (self._stop_event is not None and self._stop_event.is_set())
        )

    def pace(self, elapsed_s: float) -> float:
        """Sleep proportionally to `elapsed_s` if pacing is active; returns seconds slept."""
        if self._is_cancelled():
            return 0.0
        wait_s = self.sleep_duration_for(elapsed_s)
        if wait_s <= 0.0:
            return 0.0
        if self._sleep_fn is not None:
            self._sleep_fn(wait_s)
            return wait_s
        if self._cancel_event is None and self._stop_event is None:
            time.sleep(wait_s)
            return wait_s
        deadline = time.monotonic() + wait_s
        while True:
            if self._is_cancelled():
                return max(0.0, wait_s - max(0.0, deadline - time.monotonic()))
            remaining = deadline - time.monotonic()
            if remaining <= 0.0:
                return wait_s
            slice_s = min(remaining, 0.05) if (self._cancel_event is not None and self._stop_event is not None) else remaining
            primary = self._cancel_event if self._cancel_event is not None else self._stop_event
            assert primary is not None
            if primary.wait(timeout=slice_s):
                return max(0.0, wait_s - max(0.0, deadline - time.monotonic()))


def pacer_from_env() -> GPUPacer | None:
    """Build a `GPUPacer` only when `VARROVOX_GPU_DUTY_CYCLE` is explicitly set below 1.0."""
    raw_duty = env_get("GPU_DUTY_CYCLE", "").strip()
    if not raw_duty:
        return None
    duty = validate_gpu_duty_cycle(raw_duty)
    if duty >= 1.0:
        return None
    raw_idle = env_get("IDLE_AFTER", "").strip()
    idle_after = validate_idle_after(raw_idle) if raw_idle else DEFAULT_AGENT_IDLE_AFTER_S
    return GPUPacer(active_duty_cycle=duty, idle_after_s=idle_after)
