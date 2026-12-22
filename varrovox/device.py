"""Accelerator detection, VRAM cache clearing, HuggingFace cached downloads, and voice/speed specs."""
from __future__ import annotations

import ctypes
import ctypes.util
import gc
import math
import os
import re
import select
import shutil
import socket
import struct
import subprocess
import sys
import threading
import time
from pathlib import Path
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

_LINUX_IDLE_LOCK = threading.Lock()
_WAYLAND_IDLE_MONITOR: "_WaylandIdleMonitor | None" = None
_WAYLAND_IDLE_NEXT_TRY = 0.0
_DBUS_IDLE_METHOD: str | None = None
_DBUS_IDLE_PROBED = False

# Process names that indicate an active game or heavy interactive 3D runtime on Linux
# (deliberately excludes idle launchers like `steam` or `lutris`).
_GAME_PROCESS_NAMES = frozenset({
    "gamescope",
    "gamemoderun",
    "wine64-preloader",
    "wine-preloader",
    "wineserver",
    "umu-run",
    "rpcs3",
    "ryujinx",
    "yuzu",
    "suyu",
    "dolphin-emu",
    "pcsx2",
    "pcsx2-qt",
    "retroarch",
    "cemu",
    "ppsspp",
    "ppssppsdl",
    "shadps4",
    "xemu",
    "citra",
    "azahar",
    "melonds",
    "duckstation-qt",
})

# Desktop shells, compositors, browsers, and chat apps excluded from the external VRAM heuristic.
_DESKTOP_VRAM_ALLOWLIST = frozenset({
    "kwin_wayland",
    "kwin_x11",
    "plasmashell",
    "xwayland",
    "gnome-shell",
    "mutter",
    "sway",
    "hyprland",
    "waybar",
    "firefox",
    "firefox-bin",
    "librewolf",
    "zen-bin",
    "chromium",
    "chrome",
    "brave",
    "vivaldi-bin",
    "opera",
    "electron",
    "steam",
    "steamwebhelper",
    "discord",
    "vesktop",
    "slack",
    "spotify",
    "code",
})

DEFAULT_GAME_VRAM_MB = 768.0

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
    "hip error",
    "hiperror",
    "miopen",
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


def _wl_pack_str(s: str) -> bytes:
    raw = s.encode("utf-8") + b"\x00"
    pad = (-len(raw)) & 3
    return struct.pack("<I", len(raw)) + raw + (b"\x00" * pad)


def _wl_msg(obj_id: int, opcode: int, payload: bytes = b"") -> bytes:
    size = 8 + len(payload)
    return struct.pack("<II", obj_id, (size << 16) | opcode) + payload


def _find_wayland_socket() -> str | None:
    runtime_dir = os.environ.get("XDG_RUNTIME_DIR", "").strip()
    if not runtime_dir and hasattr(os, "getuid"):
        cand_dir = f"/run/user/{os.getuid()}"
        if os.path.isdir(cand_dir):
            runtime_dir = cand_dir
    if not runtime_dir:
        return None
    wl_disp = os.environ.get("WAYLAND_DISPLAY", "").strip()
    if wl_disp:
        p = wl_disp if os.path.isabs(wl_disp) else os.path.join(runtime_dir, wl_disp)
        return p if os.path.exists(p) else None
    # Auto-discover wayland-0 / wayland-1 for lingered systemd services started before login.
    try:
        for name in sorted(os.listdir(runtime_dir)):
            if name.startswith("wayland-") and not name.endswith(".lock"):
                p = os.path.join(runtime_dir, name)
                if os.path.exists(p):
                    return p
    except OSError:
        pass
    return None


class _WaylandIdleMonitor:
    """Zero-dependency Wayland `ext_idle_notifier_v1` client for continuous desktop idle tracking.

    Works on KDE Plasma 6 (`kwin_wayland`), GNOME 45+ (`mutter`), Sway, Hyprland, and wlroots.
    Registers notifications at 1s, 60s, and 300s so both continuous post-activity idle time and
    already-idle sessions on startup are reported accurately without polling or subprocesses.
    """

    _THRESHOLDS_MS = (1000, 60000, 300000)

    def __init__(self, sock_path: str):
        self.sock_path = sock_path
        self._lock = threading.Lock()
        self._sock: socket.socket | None = None
        self._alive = False
        self._ready = False
        self._idle_since: float | None = None
        self._notif_thresholds: dict[int, float] = {}
        self._thread: threading.Thread | None = None

    def start(self, *, handshake_timeout_s: float = 1.0) -> bool:
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            sock.settimeout(handshake_timeout_s)
            sock.connect(self.sock_path)
            # obj 1 = wl_display: get_registry(new_id=2), sync(new_id=3)
            sock.sendall(_wl_msg(1, 1, struct.pack("<I", 2)) + _wl_msg(1, 0, struct.pack("<I", 3)))

            buf = b""
            globals_found: dict[str, tuple[int, int]] = {}
            done_sync = False
            deadline = time.monotonic() + handshake_timeout_s
            while not done_sync:
                rem = deadline - time.monotonic()
                if rem <= 0:
                    break
                r, _, _ = select.select([sock], [], [], rem)
                if not r:
                    break
                chunk = sock.recv(8192)
                if not chunk:
                    break
                buf += chunk
                while len(buf) >= 8:
                    obj_id, word = struct.unpack_from("<II", buf, 0)
                    size = word >> 16
                    op = word & 0xFFFF
                    if size < 8 or len(buf) < size:
                        break
                    payload = buf[8:size]
                    buf = buf[size:]
                    if obj_id == 2 and op == 0 and len(payload) >= 8:
                        name, slen = struct.unpack_from("<II", payload, 0)
                        if slen > 0 and 8 + slen <= len(payload):
                            iface = payload[8 : 8 + slen - 1].decode("utf-8", errors="replace")
                            ver_off = 8 + ((slen + 3) & ~3)
                            if ver_off + 4 <= len(payload):
                                ver = struct.unpack_from("<I", payload, ver_off)[0]
                                if iface in ("wl_seat", "ext_idle_notifier_v1"):
                                    globals_found[iface] = (name, ver)
                    elif obj_id == 3 and op == 0:
                        done_sync = True

            if "wl_seat" not in globals_found or "ext_idle_notifier_v1" not in globals_found:
                sock.close()
                return False

            seat_name, seat_ver = globals_found["wl_seat"]
            idle_name, idle_ver = globals_found["ext_idle_notifier_v1"]
            msgs = [
                _wl_msg(2, 0, struct.pack("<I", seat_name) + _wl_pack_str("wl_seat") + struct.pack("<II", min(seat_ver, 1), 4)),
                _wl_msg(2, 0, struct.pack("<I", idle_name) + _wl_pack_str("ext_idle_notifier_v1") + struct.pack("<II", min(idle_ver, 1), 5)),
            ]
            next_id = 6
            for ms in self._THRESHOLDS_MS:
                self._notif_thresholds[next_id] = ms / 1000.0
                # ext_idle_notifier_v1.get_idle_notification(id, timeout_ms, seat=4)
                msgs.append(_wl_msg(5, 1, struct.pack("<III", next_id, ms, 4)))
                next_id += 1
            sync_id = next_id
            msgs.append(_wl_msg(1, 0, struct.pack("<I", sync_id)))
            sock.sendall(b"".join(msgs))

            sync2_done = False
            deadline2 = time.monotonic() + 0.5
            while not sync2_done:
                rem = deadline2 - time.monotonic()
                if rem <= 0:
                    break
                r, _, _ = select.select([sock], [], [], rem)
                if not r:
                    break
                chunk = sock.recv(4096)
                if not chunk:
                    sock.close()
                    return False
                buf += chunk
                while len(buf) >= 8:
                    obj_id, word = struct.unpack_from("<II", buf, 0)
                    size = word >> 16
                    op = word & 0xFFFF
                    if size < 8 or len(buf) < size:
                        break
                    buf = buf[size:]
                    if obj_id == sync_id and op == 0:
                        sync2_done = True
                    else:
                        self._handle_event_locked(obj_id, op, time.monotonic())

            sock.settimeout(None)
            self._sock = sock
            self._alive = True
            self._ready = True
            t = threading.Thread(
                target=self._reader_loop,
                args=(sock, buf),
                name="varrovox-wayland-idle",
                daemon=True,
            )
            self._thread = t
            t.start()
            return True
        except OSError:
            try:
                sock.close()
            except OSError:
                pass
            return False

    def _handle_event_locked(self, obj_id: int, op: int, now: float) -> None:
        thresh = self._notif_thresholds.get(obj_id)
        if thresh is None:
            return
        if op == 0:  # idled
            cand = now - thresh
            if self._idle_since is None or cand < self._idle_since:
                self._idle_since = cand
        elif op == 1:  # resumed
            self._idle_since = None

    def _reader_loop(self, sock: socket.socket, initial_buf: bytes) -> None:
        buf = initial_buf
        try:
            while True:
                chunk = sock.recv(4096)
                if not chunk:
                    break
                buf += chunk
                now = time.monotonic()
                with self._lock:
                    while len(buf) >= 8:
                        obj_id, word = struct.unpack_from("<II", buf, 0)
                        size = word >> 16
                        op = word & 0xFFFF
                        if size < 8 or len(buf) < size:
                            break
                        buf = buf[size:]
                        self._handle_event_locked(obj_id, op, now)
        except OSError:
            pass
        finally:
            with self._lock:
                self._alive = False
                self._sock = None
            try:
                sock.close()
            except OSError:
                pass

    @property
    def alive(self) -> bool:
        with self._lock:
            return self._alive and self._ready

    def idle_seconds(self) -> float | None:
        with self._lock:
            if not (self._alive and self._ready):
                return None
            if self._idle_since is None:
                return 0.0
            return max(0.0, time.monotonic() - self._idle_since)


def _dbus_idle_seconds() -> float | None:
    global _DBUS_IDLE_METHOD, _DBUS_IDLE_PROBED
    if not os.environ.get("DBUS_SESSION_BUS_ADDRESS"):
        return None
    busctl = shutil.which("busctl")
    if not busctl:
        return None

    methods = {
        "mutter": [
            busctl, "--user", "call",
            "org.gnome.Mutter.IdleMonitor",
            "/org/gnome/Mutter/IdleMonitor/Core",
            "org.gnome.Mutter.IdleMonitor",
            "GetIdletime",
        ],
        "screensaver": [
            busctl, "--user", "call",
            "org.freedesktop.ScreenSaver",
            "/org/freedesktop/ScreenSaver",
            "org.freedesktop.ScreenSaver",
            "GetSessionIdleTime",
        ],
    }

    def _query(cmd: list[str]) -> float | None:
        try:
            r = subprocess.run(cmd, capture_output=True, text=True, timeout=1.5)
        except (OSError, subprocess.SubprocessError):
            return None
        if r.returncode != 0:
            return None
        parts = (r.stdout or "").strip().split()
        if len(parts) >= 2:
            try:
                val = float(parts[-1])
                if math.isfinite(val) and val >= 0.0:
                    return val / 1000.0
            except ValueError:
                pass
        return None

    if _DBUS_IDLE_METHOD is not None:
        return _query(methods[_DBUS_IDLE_METHOD])
    if _DBUS_IDLE_PROBED:
        return None
    with _LINUX_IDLE_LOCK:
        if _DBUS_IDLE_METHOD is not None:
            return _query(methods[_DBUS_IDLE_METHOD])
        if _DBUS_IDLE_PROBED:
            return None
        for key, cmd in methods.items():
            res = _query(cmd)
            if res is not None:
                _DBUS_IDLE_METHOD = key
                _DBUS_IDLE_PROBED = True
                return res
        _DBUS_IDLE_PROBED = True
    return None


def _xprintidle_seconds() -> float | None:
    if not os.environ.get("DISPLAY"):
        return None
    bin_path = shutil.which("xprintidle")
    if not bin_path:
        return None
    try:
        r = subprocess.run([bin_path], capture_output=True, text=True, timeout=1.5)
        if r.returncode == 0 and r.stdout.strip():
            val = float(r.stdout.strip())
            if math.isfinite(val) and val >= 0.0:
                return val / 1000.0
    except (OSError, subprocess.SubprocessError, ValueError):
        pass
    return None


def linux_user_idle_seconds() -> float | None:
    """Return seconds since last Linux desktop keyboard/mouse activity, or `None` on headless hosts.

    Tries Wayland `ext_idle_notifier_v1` (KDE Plasma 6, GNOME 45+, Sway, Hyprland) first,
    then GNOME/FreeDesktop D-Bus idle monitors, then `xprintidle` on X11.
    """
    global _WAYLAND_IDLE_MONITOR, _WAYLAND_IDLE_NEXT_TRY
    if not sys.platform.startswith("linux"):
        return None

    mon = _WAYLAND_IDLE_MONITOR
    if mon is not None and mon.alive:
        return mon.idle_seconds()

    now = time.monotonic()
    if now >= _WAYLAND_IDLE_NEXT_TRY:
        sock_path = _find_wayland_socket()
        if sock_path:
            with _LINUX_IDLE_LOCK:
                mon = _WAYLAND_IDLE_MONITOR
                if mon is not None and mon.alive:
                    return mon.idle_seconds()
                if time.monotonic() >= _WAYLAND_IDLE_NEXT_TRY:
                    cand = _WaylandIdleMonitor(sock_path)
                    if cand.start():
                        _WAYLAND_IDLE_MONITOR = cand
                        return cand.idle_seconds()
                    _WAYLAND_IDLE_NEXT_TRY = time.monotonic() + 15.0
        else:
            _WAYLAND_IDLE_NEXT_TRY = now + 15.0

    dbus_val = _dbus_idle_seconds()
    if dbus_val is not None:
        return dbus_val
    return _xprintidle_seconds()


def user_idle_seconds() -> float | None:
    """Return desktop HID idle seconds on macOS or Linux, or `None` on headless/unsupported hosts."""
    if sys.platform == "darwin":
        return macos_user_idle_seconds()
    if sys.platform.startswith("linux"):
        return linux_user_idle_seconds()
    return None


def _parse_drm_vram_mb(fdinfo_text: str) -> tuple[str | None, float]:
    """Parse `(drm_client_id, vram_mb)` from a Linux `/proc/<pid>/fdinfo/<fd>` entry."""
    client_id: str | None = None
    vram_mb = 0.0
    for line in fdinfo_text.splitlines():
        if line.startswith("drm-client-id:"):
            client_id = line.split(":", 1)[1].strip()
        elif line.startswith("drm-memory-vram:"):
            rest = line.split(":", 1)[1].strip().split()
            if rest:
                try:
                    num = float(rest[0])
                except ValueError:
                    continue
                unit = rest[1].lower() if len(rest) > 1 else "kib"
                if unit in ("b", "bytes"):
                    vram_mb = num / (1024.0 * 1024.0)
                elif unit in ("kb", "kib"):
                    vram_mb = num / 1024.0
                elif unit in ("mb", "mib"):
                    vram_mb = num
                elif unit in ("gb", "gib"):
                    vram_mb = num * 1024.0
    return client_id, vram_mb


def _extra_game_process_names() -> frozenset[str]:
    raw = env_get("GAME_PROCESSES", "").strip()
    if not raw:
        return frozenset()
    return frozenset(part.strip().lower() for part in raw.split(",") if part.strip())


def _game_vram_threshold_mb() -> float:
    raw = env_get("GAME_VRAM_MB", "").strip()
    if not raw:
        return DEFAULT_GAME_VRAM_MB
    try:
        val = float(raw)
        return val if math.isfinite(val) and val >= 0.0 else DEFAULT_GAME_VRAM_MB
    except ValueError:
        return DEFAULT_GAME_VRAM_MB


def detect_active_game(
    *,
    proc_root: Path | None = None,
    extra_names: frozenset[str] | None = None,
    vram_threshold_mb: float | None = None,
    self_pid: int | None = None,
    self_uid: int | None = None,
) -> str | None:
    """Return a short reason string if an active game or heavy external GPU workload is running.

    On Linux, inspects `/proc` (zero subprocesses) for:
    1. Active Steam game wrappers (`reaper` with `SteamLaunch` in cmdline)
    2. Known game runtimes / Wine / Proton / gamescope / emulator processes
    3. Any other user-owned non-desktop/non-Varrovox process holding >= `vram_threshold_mb`
       of DRM VRAM via `/proc/<pid>/fdinfo/*` (catches native Linux games & 3D workloads).
    """
    if proc_root is None and not sys.platform.startswith("linux"):
        return None
    root = Path(proc_root) if proc_root is not None else Path("/proc")
    if not root.is_dir():
        return None

    my_pid = os.getpid() if self_pid is None else int(self_pid)
    my_uid = (os.getuid() if hasattr(os, "getuid") else -1) if self_uid is None else int(self_uid)
    names = _GAME_PROCESS_NAMES | (_extra_game_process_names() if extra_names is None else extra_names)
    vram_limit = _game_vram_threshold_mb() if vram_threshold_mb is None else float(vram_threshold_mb)

    try:
        entries = list(os.scandir(root))
    except OSError:
        return None

    for dent in entries:
        if not dent.name.isdigit() or not dent.is_dir(follow_symlinks=False):
            continue
        pid = int(dent.name)
        if pid == my_pid:
            continue
        pdir = Path(dent.path)
        try:
            comm = (pdir / "comm").read_text(encoding="utf-8", errors="ignore").strip()
        except OSError:
            continue
        if not comm:
            continue
        comm_l = comm.lower()

        if comm_l in names:
            return comm

        if comm_l == "reaper":
            try:
                cmdline = (pdir / "cmdline").read_bytes().decode("utf-8", errors="ignore")
            except OSError:
                cmdline = ""
            if "SteamLaunch" in cmdline or "steamlaunch" in cmdline.lower():
                return "steam-game (reaper)"

        if vram_limit <= 0.0 or comm_l in _DESKTOP_VRAM_ALLOWLIST:
            continue
        try:
            st = pdir.stat()
        except OSError:
            continue
        if my_uid >= 0 and st.st_uid != my_uid:
            continue

        # Skip sibling Varrovox agents/workers so parallel workers never pause each other.
        if comm_l.startswith("python") or comm_l == "varrovox":
            try:
                cmdline = (pdir / "cmdline").read_bytes().decode("utf-8", errors="ignore")
                if "varrovox" in cmdline.lower():
                    continue
            except OSError:
                continue

        fdinfo_dir = pdir / "fdinfo"
        try:
            fds = list(os.scandir(fdinfo_dir))
        except OSError:
            continue
        seen_clients: dict[str, float] = {}
        anon_max_mb = 0.0
        for fd_ent in fds:
            try:
                txt = Path(fd_ent.path).read_text(encoding="utf-8", errors="ignore")
            except OSError:
                continue
            if "drm-memory-vram:" not in txt:
                continue
            cid, mb = _parse_drm_vram_mb(txt)
            if cid is not None:
                if mb > seen_clients.get(cid, 0.0):
                    seen_clients[cid] = mb
            elif mb > anon_max_mb:
                anon_max_mb = mb
        total_vram_mb = sum(seen_clients.values()) + anon_max_mb
        if total_vram_mb >= vram_limit:
            return f"gpu-vram ({comm}: {int(round(total_vram_mb))} MB)"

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

    When `idle_after_s > 0`, polls `idle_seconds_fn` (macOS HID / Linux Wayland/D-Bus idle
    seconds by default):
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
        self._idle_seconds_fn = idle_seconds_fn if idle_seconds_fn is not None else user_idle_seconds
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
