"""Outbound pull-based remote render worker daemon (`varrovox agent`).

Connects outbound to a Varrovox server's `/worker/*` endpoints over LAN/Tailscale (or HTTPS),
long-polls for single-chapter render leases, synthesizes chapters locally with a warm Kokoro
`ModelPool` (MLX/MPS/CUDA/XPU/CPU) and local phoneme cache, encodes compact 64 kbps mono AAC
`.m4a` audio, and uploads audio + alignment metadata atomically back to the server.

macOS ergonomics:
- Runs `caffeinate -i` ONLY while actively processing a lease (normal sleep when idle).
- Optional `--ac-only` guard pauses claiming while running on battery (`pmset -g batt`).
- Adaptive GPU duty-cycle pacing (`--gpu-duty-cycle`, default 0.45 on macOS) yields between
  MLX stages while the user is actively interacting with the Mac, and ramps to 100% speed
  after `--idle-after` seconds (default 60s) of inactivity.
- Lowers process CPU niceness and disk I/O priority by default so foreground apps stay snappy.
- `--idle-timeout` releases Kokoro weights from unified memory / VRAM after inactivity.
"""
from __future__ import annotations

import contextlib
import gzip
import io
import ipaddress
import json
import os
import posixpath
import re
import shutil
import signal
import socket
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
from typing import Callable

from .alignment import clamp_segments_to_duration
from .book import Book, env_get, load_segments_index
from .device import (
    DEFAULT_AGENT_IDLE_AFTER_S,
    DEFAULT_MACOS_AGENT_GPU_DUTY_CYCLE,
    GPUPacer,
    clear_device_cache,
    detect_active_game,
    format_exception,
    is_fatal_accelerator_error,
    lower_process_priority,
    user_idle_seconds,
    validate_gpu_duty_cycle,
    validate_idle_after,
)
from .media import encode_chapter_m4a, encode_pcm_to_m4a
from .render import render_chapter, render_chapter_to_wav
from .runtime import ModelPool
from .text import Lexicon
from .tts import (
    SR,
    detect_tts_device,
    flush_tts_cache_writes,
    maybe_prune_tts_cache_async,
)

MAX_BUNDLE_MEMBER_BYTES = 32 * 1024 * 1024
MAX_BUNDLE_TOTAL_BYTES = 64 * 1024 * 1024
_SAFE_ARC_NAME_RE = re.compile(r"^[A-Za-z0-9._ -]+$")


class BundleSecurityError(ValueError):
    """Raised when a chapter bundle archive contains unsafe paths or non-regular members."""


class LeaseCancelledError(Exception):
    """Raised internally to unwind chapter synthesis promptly on server cancel or agent shutdown."""


class LeasePausedError(Exception):
    """Raised internally to yield a chapter lease cleanly when a game or GPU workload starts."""


class AgentHTTPError(RuntimeError):
    def __init__(self, status: int, message: str):
        super().__init__(f"HTTP {status}: {message}")
        self.status = status
        self.body = message


def _log(msg: str):
    ts = time.strftime("%H:%M:%S")
    print(f"[{ts}] [varrovox-agent] {msg}", file=sys.stderr, flush=True)


def default_worker_id() -> str:
    host = socket.gethostname().split(".")[0].lower()
    cleaned = re.sub(r"[^a-z0-9._-]+", "-", host).strip("-")
    return cleaned or "varrovox-agent"


def default_worker_name() -> str:
    host = socket.gethostname().split(".")[0].strip()
    return host or "Varrovox Agent"


def detect_capabilities(device: str | None = None) -> list[str]:
    """Return advertised capabilities for `/worker/claim`, always including `'render'`."""
    try:
        dev = detect_tts_device(device)
    except Exception:
        dev = "cpu"
    dev_key = dev.split(":", 1)[0].strip().lower() or "cpu"
    if dev_key not in ("mlx", "mps", "cuda", "xpu", "cpu"):
        dev_key = "cpu"
    return [f"kokoro-{dev_key}", "render"]


def is_on_ac_power() -> bool:
    """Return True when connected to AC power (or on non-macOS / desktop hosts without a battery)."""
    if sys.platform != "darwin":
        return True
    try:
        r = subprocess.run(
            ["pmset", "-g", "batt"],
            capture_output=True,
            text=True,
            timeout=5,
        )
        if r.returncode != 0:
            return True
        pmset_output = r.stdout
    except (OSError, subprocess.SubprocessError):
        return True
    first_line = (pmset_output or "").splitlines()[0].lower() if pmset_output else ""
    if "battery power" in first_line:
        return False
    if "ac power" in first_line:
        return True
    return True


@contextlib.contextmanager
def caffeinate_while_active(enabled: bool = True):
    """Prevent macOS idle sleep strictly while executing inside the context block."""
    proc = None
    if enabled and sys.platform == "darwin":
        caffeinate_bin = shutil.which("caffeinate")
        if caffeinate_bin:
            try:
                proc = subprocess.Popen(
                    [caffeinate_bin, "-i", "-w", str(os.getpid())],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                )
            except (OSError, subprocess.SubprocessError):
                proc = None
    try:
        yield
    finally:
        if proc is not None:
            try:
                proc.terminate()
                proc.wait(timeout=2)
            except (OSError, subprocess.SubprocessError):
                try:
                    proc.kill()
                    proc.wait(timeout=2)
                except (OSError, subprocess.SubprocessError):
                    pass


def _validate_bundle_member_path(raw_name: str, is_dir: bool) -> str:
    if not raw_name or "\x00" in raw_name or "\\" in raw_name:
        raise BundleSecurityError(f"invalid archive path: {raw_name!r}")
    if raw_name.startswith("/") or re.match(r"^[A-Za-z]:", raw_name):
        raise BundleSecurityError(f"absolute archive path rejected: {raw_name!r}")

    stripped = raw_name.rstrip("/")
    parts = [p for p in stripped.split("/") if p != ""]
    if not parts:
        raise BundleSecurityError(f"empty archive path: {raw_name!r}")
    for p in parts:
        if p in (".", ".."):
            raise BundleSecurityError(f"path traversal rejected: {raw_name!r}")

    norm = posixpath.normpath(stripped)
    if norm.startswith("/") or norm in (".", "..") or norm.startswith("../"):
        raise BundleSecurityError(f"unsafe normalized archive path: {raw_name!r}")

    if is_dir:
        if norm not in ("lexicons", "script"):
            raise BundleSecurityError(f"disallowed directory in bundle: {raw_name!r}")
        return norm

    if norm in ("book.toml", "segments.json", "lexicon.toml"):
        return norm
    if len(parts) == 2 and parts[0] == "lexicons" and parts[1].endswith(".toml") and _SAFE_ARC_NAME_RE.match(parts[1]):
        return norm
    if len(parts) == 2 and parts[0] == "script" and _SAFE_ARC_NAME_RE.match(parts[1]):
        return norm

    raise BundleSecurityError(f"file outside allowed bundle layout: {raw_name!r}")


MAX_BUNDLE_MEMBERS = 512


class _BoundedDecompressStream:
    """Wrap a decompressed stream and abort immediately if total bytes exceed `limit`."""

    def __init__(self, inner, limit: int):
        self._inner = inner
        self._limit = limit
        self._read = 0

    def read(self, size: int = -1) -> bytes:
        chunk = self._inner.read(size)
        if chunk:
            self._read += len(chunk)
            if self._read > self._limit:
                raise BundleSecurityError("bundle exceeds maximum decompressed stream size")
        return chunk


def _redact_text_userinfo(text: str) -> str:
    return re.sub(r"(https?://)([^/\s@]+)@", r"\1***@", str(text))


def _redact_url_userinfo(raw_url: str) -> str:
    p = urllib.parse.urlsplit(raw_url.rstrip("/"))
    if not p.username and not p.password:
        return raw_url.rstrip("/")
    host = p.hostname or ""
    if ":" in host and not host.startswith("["):
        host = f"[{host}]"
    netloc = f"{host}:{p.port}" if p.port else host
    return urllib.parse.urlunsplit((p.scheme, netloc, p.path, p.query, p.fragment))


def safe_extract_bundle(bundle_bytes: bytes, dest_dir: Path) -> list[str]:
    """Safely extract a `.tar.gz` chapter bundle into `dest_dir` with streaming gzip-bomb,
    member-count, tar-slip, and symlink defenses."""
    dest_root = dest_dir.resolve()
    dest_root.mkdir(parents=True, exist_ok=True)
    extracted: list[str] = []
    total_bytes = 0
    member_count = 0
    stream_limit = MAX_BUNDLE_TOTAL_BYTES + 2 * 1024 * 1024

    try:
        gz = gzip.GzipFile(fileobj=io.BytesIO(bundle_bytes), mode="rb")
        bounded = _BoundedDecompressStream(gz, stream_limit)
        tf = tarfile.open(fileobj=bounded, mode="r|")
    except (tarfile.TarError, OSError, EOFError) as exc:
        raise BundleSecurityError(f"invalid tar.gz archive: {exc}") from exc

    try:
        with gz, tf:
            while True:
                member = tf.next()
                if member is None:
                    break
                member_count += 1
                if member_count > MAX_BUNDLE_MEMBERS:
                    raise BundleSecurityError(f"bundle exceeds maximum member count ({MAX_BUNDLE_MEMBERS})")
                if member.issym() or member.islnk() or member.isdev() or member.isfifo():
                    raise BundleSecurityError(f"non-regular archive member rejected: {member.name!r}")
                if not (member.isfile() or member.isdir()):
                    raise BundleSecurityError(f"unsupported archive member type: {member.name!r}")

                rel = _validate_bundle_member_path(member.name, is_dir=member.isdir())
                target = (dest_root / rel).resolve()
                try:
                    target.relative_to(dest_root)
                except ValueError as exc:
                    raise BundleSecurityError(f"archive member escapes destination: {member.name!r}") from exc

                if member.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                    continue

                if member.size < 0 or member.size > MAX_BUNDLE_MEMBER_BYTES:
                    raise BundleSecurityError(f"archive member too large ({member.size} bytes): {member.name!r}")

                src = tf.extractfile(member)
                if src is None:
                    raise BundleSecurityError(f"unable to read archive member: {member.name!r}")

                target.parent.mkdir(parents=True, exist_ok=True)
                member_read = 0
                with src, open(target, "wb") as out_f:
                    while True:
                        chunk = src.read(65536)
                        if not chunk:
                            break
                        member_read += len(chunk)
                        total_bytes += len(chunk)
                        if member_read > MAX_BUNDLE_MEMBER_BYTES or total_bytes > MAX_BUNDLE_TOTAL_BYTES:
                            raise BundleSecurityError("bundle exceeds maximum extracted size")
                        out_f.write(chunk)
                extracted.append(rel)
    except BundleSecurityError:
        raise
    except (tarfile.TarError, OSError, EOFError) as exc:
        raise BundleSecurityError(f"invalid tar.gz archive: {exc}") from exc

    return extracted


class _MultipartFileStream(io.RawIOBase):
    """Zero-copy streaming multipart/form-data reader for large `.m4a` chapter uploads."""

    def __init__(self, meta: dict, m4a_path: Path):
        self.boundary = f"----varrovox-{uuid.uuid4().hex}"
        self.content_type = f"multipart/form-data; boundary={self.boundary}"
        meta_bytes = json.dumps(meta, ensure_ascii=False).encode("utf-8")
        safe_filename = re.sub(r'[^A-Za-z0-9._-]', '_', m4a_path.name) or "chapter.m4a"
        self._preamble = b"".join([
            f"--{self.boundary}\r\n".encode("ascii"),
            b'Content-Disposition: form-data; name="meta"\r\n',
            b"Content-Type: application/json; charset=utf-8\r\n\r\n",
            meta_bytes,
            b"\r\n",
            f"--{self.boundary}\r\n".encode("ascii"),
            f'Content-Disposition: form-data; name="audio"; filename="{safe_filename}"\r\n'.encode("ascii"),
            b"Content-Type: audio/mp4\r\n\r\n",
        ])
        self._epilogue = f"\r\n--{self.boundary}--\r\n".encode("ascii")
        self._file = open(m4a_path, "rb")
        self._file_size = m4a_path.stat().st_size
        self.content_length = len(self._preamble) + self._file_size + len(self._epilogue)
        self._stage = 0
        self._offset = 0

    def readable(self) -> bool:
        return True

    def read(self, size: int = -1) -> bytes:
        if size is None or size < 0:
            chunks = []
            while True:
                blk = self.read(65536)
                if not blk:
                    break
                chunks.append(blk)
            return b"".join(chunks)
        out = bytearray()
        while len(out) < size and self._stage < 3:
            need = size - len(out)
            if self._stage == 0:
                chunk = self._preamble[self._offset : self._offset + need]
                out.extend(chunk)
                self._offset += len(chunk)
                if self._offset >= len(self._preamble):
                    self._stage = 1
                    self._offset = 0
            elif self._stage == 1:
                chunk = self._file.read(need)
                if chunk:
                    out.extend(chunk)
                else:
                    self._stage = 2
                    self._offset = 0
            elif self._stage == 2:
                chunk = self._epilogue[self._offset : self._offset + need]
                out.extend(chunk)
                self._offset += len(chunk)
                if self._offset >= len(self._epilogue):
                    self._stage = 3
        return bytes(out)

    def readinto(self, b) -> int:
        data = self.read(len(b))
        n = len(data)
        b[:n] = data
        return n

    def close(self) -> None:
        try:
            self._file.close()
        finally:
            super().close()


class _SafeRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Refuse cross-origin and scheme-change redirects so Bearer worker tokens cannot leak."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        src = urllib.parse.urlsplit(req.full_url)
        dst = urllib.parse.urlsplit(urllib.parse.urljoin(req.full_url, newurl))
        if (src.scheme.lower(), src.netloc.lower()) != (dst.scheme.lower(), dst.netloc.lower()):
            safe_dst = _redact_url_userinfo(f"{dst.scheme}://{dst.netloc}")
            raise urllib.error.HTTPError(
                _redact_url_userinfo(req.full_url),
                code,
                f"refusing cross-origin redirect to {safe_dst}",
                headers,
                fp,
            )
        return super().redirect_request(req, fp, code, msg, headers, newurl)


_SAFE_URL_OPENER = urllib.request.build_opener(_SafeRedirectHandler())


def _is_loopback_host(hostname: str | None) -> bool:
    if not hostname:
        return False
    h = hostname.strip().lower()
    if h == "localhost":
        return True
    try:
        return ipaddress.ip_address(h).is_loopback
    except ValueError:
        return False


def _is_within_dir(root: Path, target: Path) -> bool:
    try:
        target.resolve().relative_to(root.resolve())
        return True
    except ValueError:
        return False


DEFAULT_CONTROL_RESPONSE_BYTES = 4 * 1024 * 1024


class AgentClient:
    """Stdlib HTTP client for `/worker/*` endpoints with injectable opener for offline testing."""

    def __init__(
        self,
        base_url: str,
        token: str,
        worker_id: str,
        opener: Callable[[urllib.request.Request, float], object] | None = None,
    ):
        parsed = urllib.parse.urlparse(base_url.strip())
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise ValueError(f"Agent server URL must use http:// or https://, got {base_url!r}")
        self.base_url = base_url.strip().rstrip("/")
        self.token = token
        self.worker_id = worker_id
        self._opener = opener or (lambda req, timeout: _SAFE_URL_OPENER.open(req, timeout=timeout))

    def _headers(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        h = {
            "Authorization": f"Bearer {self.token}",
            "X-Worker-Id": self.worker_id,
            "User-Agent": "varrovox-agent/1.0",
        }
        if extra:
            h.update(extra)
        return h

    def _request(
        self,
        method: str,
        path: str,
        *,
        data: bytes | None = None,
        headers: dict[str, str] | None = None,
        timeout: float = 30.0,
        max_bytes: int | None = DEFAULT_CONTROL_RESPONSE_BYTES,
    ) -> tuple[int, bytes]:
        if not path.startswith("/"):
            raise ValueError(f"Expected server-relative path, got {path!r}")
        url = self.base_url + path
        req = urllib.request.Request(url, data=data, headers=self._headers(headers), method=method)
        try:
            with self._opener(req, timeout) as resp:
                status = getattr(resp, "status", None) or resp.getcode()
                if max_bytes is not None:
                    body = resp.read(max_bytes + 1)
                    if len(body) > max_bytes:
                        raise BundleSecurityError(f"Response from {path!r} exceeds safety limit ({max_bytes} bytes)")
                else:
                    body = resp.read()
                return int(status), body
        except urllib.error.HTTPError as exc:
            body_text = ""
            try:
                body_text = exc.read(4096).decode("utf-8", errors="replace").strip()
            except Exception:
                pass
            finally:
                try:
                    exc.close()
                except Exception:
                    pass
            raise AgentHTTPError(exc.code, body_text or str(exc.reason)) from exc

    def claim(self, name: str, capabilities: list[str], wait_sec: int = 25) -> dict | None:
        wait_clamped = max(1, min(30, int(wait_sec)))
        payload = json.dumps({
            "worker_id": self.worker_id,
            "name": name,
            "capabilities": capabilities,
            "wait_sec": wait_clamped,
        }).encode("utf-8")
        status, body = self._request(
            "POST",
            "/worker/claim",
            data=payload,
            headers={"Content-Type": "application/json"},
            timeout=float(wait_clamped + 15),
        )
        if status == 204 or not body:
            return None
        return json.loads(body.decode("utf-8"))

    def download_bundle(self, bundle_url: str) -> bytes:
        if any(ord(c) < 0x20 or ord(c) == 0x7F for c in bundle_url):
            raise BundleSecurityError(f"refusing control chars in bundle_url: {bundle_url!r}")
        parsed = urllib.parse.urlparse(bundle_url)
        if parsed.scheme or parsed.netloc:
            raise BundleSecurityError(f"refusing cross-origin bundle_url: {bundle_url!r}")
        raw_path = parsed.path or ""
        unquoted_path = urllib.parse.unquote(raw_path)
        for cand in (raw_path, unquoted_path):
            if "\\" in cand or any(ord(c) < 0x20 or ord(c) == 0x7F for c in cand):
                raise BundleSecurityError(f"refusing unsafe bundle_url path: {bundle_url!r}")
            if ".." in cand.split("/"):
                raise BundleSecurityError(f"refusing dot-segment bundle_url path: {bundle_url!r}")
        norm_path = posixpath.normpath(raw_path)
        if not norm_path.startswith("/worker/") or not posixpath.normpath(unquoted_path).startswith("/worker/"):
            raise BundleSecurityError(f"refusing non-worker bundle_url path: {bundle_url!r}")
        path = norm_path + (f"?{parsed.query}" if parsed.query else "")
        status, body = self._request("GET", path, timeout=60.0, max_bytes=MAX_BUNDLE_TOTAL_BYTES)
        if status != 200:
            raise AgentHTTPError(status, "unexpected bundle status")
        return body

    def heartbeat(
        self,
        lease_id: str,
        *,
        event: str = "chapter_progress",
        percent: float = 0.0,
        title: str = "",
        elapsed_s: float = 0.0,
    ) -> bool:
        """Send a lease heartbeat; returns False if the server cancelled/expired the lease."""
        payload = json.dumps({
            "event": event,
            "percent": round(float(percent), 1),
            "title": title,
            "elapsed_s": round(float(elapsed_s), 2),
        }).encode("utf-8")
        try:
            status, body = self._request(
                "POST",
                f"/worker/leases/{urllib.parse.quote(lease_id, safe='')}/heartbeat",
                data=payload,
                headers={"Content-Type": "application/json"},
                timeout=15.0,
            )
        except AgentHTTPError as exc:
            if exc.status in (404, 409):
                return False
            raise
        if status != 200:
            return False
        data = json.loads(body.decode("utf-8")) if body else {}
        return not bool(data.get("cancelled", False))

    def upload_result(self, lease_id: str, meta: dict, m4a_path: Path) -> dict:
        path = f"/worker/leases/{urllib.parse.quote(lease_id, safe='')}/result"
        with _MultipartFileStream(meta, m4a_path) as stream:
            status, resp_body = self._request(
                "POST",
                path,
                data=stream,  # type: ignore[arg-type]
                headers={
                    "Content-Type": stream.content_type,
                    "Content-Length": str(stream.content_length),
                },
                timeout=300.0,
            )
        if status != 200:
            raise AgentHTTPError(status, resp_body.decode("utf-8", errors="replace"))
        return json.loads(resp_body.decode("utf-8")) if resp_body else {"ok": True}

    def fail(self, lease_id: str, error: str, retryable: bool = True) -> None:
        payload = json.dumps({"error": error[:1000], "retryable": bool(retryable)}).encode("utf-8")
        try:
            self._request(
                "POST",
                f"/worker/leases/{urllib.parse.quote(lease_id, safe='')}/fail",
                data=payload,
                headers={"Content-Type": "application/json"},
                timeout=15.0,
            )
        except AgentHTTPError as exc:
            if exc.status in (404, 409):
                return
            raise


class _LeaseHeartbeat:
    """Background heartbeat/progress reporter that surfaces server cancellation via `cancel_event`."""

    def __init__(
        self,
        client: AgentClient,
        lease_id: str,
        title: str,
        lease_ttl_sec: int,
        cancel_event: threading.Event,
        *,
        progress_interval: float = 1.5,
        keepalive_interval: float | None = None,
    ):
        self.client = client
        self.lease_id = lease_id
        self.title = title
        self.cancel_event = cancel_event
        self.progress_interval = max(0.1, progress_interval)
        if keepalive_interval is not None:
            self.keepalive_interval = max(0.1, keepalive_interval)
        else:
            self.keepalive_interval = max(1.0, min(15.0, float(lease_ttl_sec) / 3.0))

        self._started_at = time.monotonic()
        self._lock = threading.Lock()
        self._percent = 0
        self._dirty = False
        self._last_sent = 0.0
        self._wake = threading.Event()
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None

    def send_start(self) -> bool:
        ok = self.client.heartbeat(
            self.lease_id,
            event="chapter_start",
            percent=0,
            title=self.title,
            elapsed_s=0.0,
        )
        self._last_sent = time.monotonic()
        if not ok:
            self.cancel_event.set()
        return ok

    def start(self):
        self._thread = threading.Thread(target=self._loop, name=f"hb-{self.lease_id[:8]}", daemon=True)
        self._thread.start()

    def update_progress(self, percent: int):
        pct = max(0, min(100, int(percent)))
        with self._lock:
            if pct > self._percent:
                self._percent = pct
                self._dirty = True
                now = time.monotonic()
                if now - self._last_sent >= self.progress_interval or pct == 100:
                    self._wake.set()

    def _loop(self):
        while not self._stop.is_set() and not self.cancel_event.is_set():
            now = time.monotonic()
            with self._lock:
                dirty = self._dirty
                pct = self._percent
            since_last = now - self._last_sent
            if dirty and since_last >= self.progress_interval:
                wait_for = 0.0
            elif dirty:
                wait_for = max(0.05, self.progress_interval - since_last)
            else:
                wait_for = max(0.05, self.keepalive_interval - since_last)

            if wait_for > 0:
                self._wake.wait(timeout=wait_for)
                self._wake.clear()
            if self._stop.is_set() or self.cancel_event.is_set():
                break

            now = time.monotonic()
            with self._lock:
                dirty = self._dirty
                pct = self._percent
                if dirty or (now - self._last_sent) >= self.keepalive_interval:
                    self._dirty = False
                else:
                    continue

            try:
                ok = self.client.heartbeat(
                    self.lease_id,
                    event="chapter_progress",
                    percent=pct,
                    title=self.title,
                    elapsed_s=now - self._started_at,
                )
                self._last_sent = time.monotonic()
                if not ok:
                    self.cancel_event.set()
                    break
            except Exception as exc:
                _log(f"heartbeat warning for lease {self.lease_id[:8]}: {_redact_text_userinfo(exc)}")
                self._last_sent = time.monotonic()

    def stop(self):
        self._stop.set()
        self._wake.set()
        if self._thread is not None:
            self._thread.join(timeout=5.0)
            self._thread = None


def _resolve_chapter(book: Book, lease: dict) -> tuple[int, dict]:
    ch_idx = int(lease.get("chapter") or 0)
    ch_file = str(lease.get("chapter_file") or "")
    if 1 <= ch_idx <= len(book.chapters):
        ch = book.chapters[ch_idx - 1]
        if not ch_file or ch.get("file") == ch_file:
            return ch_idx, ch
    for idx, ch in enumerate(book.chapters, 1):
        if ch.get("file") == ch_file:
            return idx, ch
    raise ValueError(f"Chapter {ch_idx} ({ch_file!r}) not found in book.toml")


def resolve_agent_pacer(
    gpu_duty_cycle: float | None = None,
    idle_after: float | None = None,
) -> GPUPacer | None:
    """Resolve adaptive GPU pacing for `varrovox agent`.

    Defaults to `0.45` duty cycle (ramping to 100% after 60s of HID inactivity) on macOS so
    background Metal rendering doesn't starve WindowServer; defaults to `1.0` (unthrottled)
    on Linux/Windows unless overridden via CLI flags or `VARROVOX_GPU_DUTY_CYCLE`.
    """
    if gpu_duty_cycle is not None:
        duty = validate_gpu_duty_cycle(gpu_duty_cycle)
    else:
        raw_duty = env_get("GPU_DUTY_CYCLE", "").strip()
        if raw_duty:
            duty = validate_gpu_duty_cycle(raw_duty)
        else:
            duty = DEFAULT_MACOS_AGENT_GPU_DUTY_CYCLE if sys.platform == "darwin" else 1.0

    if idle_after is not None:
        idle_s = validate_idle_after(idle_after)
    else:
        raw_idle = env_get("IDLE_AFTER", "").strip()
        idle_s = validate_idle_after(raw_idle) if raw_idle else DEFAULT_AGENT_IDLE_AFTER_S

    if duty >= 1.0:
        return None
    return GPUPacer(active_duty_cycle=duty, idle_after_s=idle_s)


def process_lease(
    client: AgentClient,
    pool: ModelPool,
    lease: dict,
    *,
    stop_event: threading.Event | None = None,
    use_caffeinate: bool = True,
    render_fn=render_chapter,
    progress_interval: float = 1.5,
    keepalive_interval: float | None = None,
    pacer: GPUPacer | None = None,
    game_check_fn: Callable[[], str | None] | None = None,
    game_check_interval: float = 2.0,
) -> bool:
    """Execute one claimed chapter render lease end-to-end. Returns True if uploaded cleanly."""
    if not isinstance(lease, dict) or not str(lease.get("lease_id") or "").strip():
        _log(f"ignoring malformed lease payload from /worker/claim: {type(lease).__name__}")
        return False
    lease_id = str(lease["lease_id"]).strip()
    slug = str(lease.get("slug") or "")
    title = str(lease.get("title") or "")
    bundle_url = str(lease.get("bundle_url") or f"/worker/leases/{lease_id}/bundle")
    try:
        lease_ttl = max(5, int(lease.get("lease_ttl_sec") or 60))
    except (TypeError, ValueError):
        lease_ttl = 60
    stop_ev = stop_event or threading.Event()
    cancel_ev = threading.Event()

    _log(f"claimed {slug} ch {lease.get('chapter')} ({title}) [lease {lease_id[:8]}]")
    hb = _LeaseHeartbeat(
        client,
        lease_id,
        title,
        lease_ttl,
        cancel_ev,
        progress_interval=progress_interval,
        keepalive_interval=keepalive_interval,
    )

    try:
        with caffeinate_while_active(enabled=use_caffeinate), tempfile.TemporaryDirectory(prefix="varrovox-agent-") as tmp:
            work_dir = Path(tmp)
            if stop_ev.is_set():
                raise LeaseCancelledError("agent shutting down")

            bundle_bytes = client.download_bundle(bundle_url)
            safe_extract_bundle(bundle_bytes, work_dir)

            book = Book.load(str(work_dir))
            ch_idx, ch = _resolve_chapter(book, lease)
            try:
                script_path = book.script(ch)
            except ValueError as exc:
                raise BundleSecurityError(f"Chapter script path escapes bundle: {ch.get('file')!r}") from exc
            if not _is_within_dir(work_dir / "script", script_path):
                raise BundleSecurityError(f"Chapter script path escapes bundle: {ch.get('file')!r}")
            stem = book.chapter_stem(ch)
            if not stem or stem in (".", "..") or not _SAFE_ARC_NAME_RE.match(stem):
                raise BundleSecurityError(f"Unsafe chapter stem: {stem!r}")
            seg_index = load_segments_index(book)
            m = book.meta
            try:
                lex_paths = book.lexicon_paths(lexicons_dir=work_dir / "lexicons", ignore_missing=True)
            except ValueError as exc:
                raise BundleSecurityError(f"Lexicon path escapes bundle: {exc}") from exc
            for lp in lex_paths:
                if not _is_within_dir(work_dir, lp):
                    raise BundleSecurityError(f"Lexicon path escapes bundle: {lp!s}")
            lex = Lexicon(lex_paths, m["lang"])
            tts = pool.acquire_tts(m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False)
            # Explicitly apply agent pacing (including None for --gpu-duty-cycle 1.0) so an ambient
            # VARROVOX_GPU_DUTY_CYCLE env var cannot silently re-enable pacing after CLI override.
            tts.pacer = (
                pacer.with_events(cancel_event=cancel_ev, stop_event=stop_ev)
                if (pacer is not None and pacer.enabled)
                else None
            )

            if not hb.send_start():
                _log(f"lease {lease_id[:8]} already cancelled before synthesis started")
                return False
            hb.start()

            last_game_check = 0.0

            def on_chunk(done_units: int, total_units: int):
                nonlocal last_game_check
                if cancel_ev.is_set():
                    raise LeaseCancelledError("cancelled by server")
                if stop_ev.is_set():
                    raise LeaseCancelledError("agent shutting down")
                if game_check_fn is not None:
                    now_g = time.monotonic()
                    if last_game_check == 0.0 or (now_g - last_game_check) >= game_check_interval:
                        last_game_check = now_g
                        reason = game_check_fn()
                        if reason:
                            raise LeasePausedError(reason)
                if total_units > 0:
                    hb.update_progress(min(100, int(done_units * 100 / total_units)))

            t0, h0, m0 = time.monotonic(), tts.hits, tts.misses
            m4a_path = work_dir / f"{stem}.m4a"
            if render_fn is render_chapter:
                tmp_wav = work_dir / f".{stem}.tmp.wav"
                try:
                    total_samples, segments = render_chapter_to_wav(
                        book, ch, tts, lex, tmp_wav, seg_index=seg_index, on_chunk=on_chunk
                    )
                finally:
                    pool.sync_after(tts)
                    clear_device_cache()

                if cancel_ev.is_set():
                    tmp_wav.unlink(missing_ok=True)
                    raise LeaseCancelledError("cancelled by server")
                if stop_ev.is_set():
                    tmp_wav.unlink(missing_ok=True)
                    raise LeaseCancelledError("agent shutting down")

                wav_ms = round(total_samples * 1000 / SR)
                try:
                    m4a_ms = int(encode_chapter_m4a(tmp_wav, m4a_path))
                finally:
                    tmp_wav.unlink(missing_ok=True)
            else:
                try:
                    audio, segments = render_fn(book, ch, tts, lex, seg_index=seg_index, on_chunk=on_chunk)
                finally:
                    pool.sync_after(tts)
                    clear_device_cache()

                if cancel_ev.is_set():
                    raise LeaseCancelledError("cancelled by server")
                if stop_ev.is_set():
                    raise LeaseCancelledError("agent shutting down")

                wav_ms = round(len(audio) * 1000 / SR)
                m4a_ms = int(encode_pcm_to_m4a(audio, m4a_path))
                del audio

            clamp_segments_to_duration(segments, m4a_ms)

            if cancel_ev.is_set():
                hb.stop()
                _log(f"lease {lease_id[:8]} cancelled during encoding; skipping upload")
                return False
            if stop_ev.is_set():
                raise LeaseCancelledError("agent shutting down")

            wall_s = round(time.monotonic() - t0, 2)
            meta = {
                "file": ch["file"],
                "index": ch_idx,
                "title": ch["title"],
                "stem": stem,
                "wav_duration_ms": wav_ms,
                "duration_ms": m4a_ms,
                "wall_s": wall_s,
                "chunks_new": tts.misses - m0,
                "chunks_cached": tts.hits - h0,
                "segments": segments,
            }
            # Keep lease heartbeats active while uploading multi-hundred-MB chapter files.
            client.upload_result(lease_id, meta, m4a_path)
            hb.stop()
            flush_tts_cache_writes()
            maybe_prune_tts_cache_async()
            audio_s = m4a_ms / 1000.0
            rtx = round(audio_s / wall_s, 1) if wall_s > 0 else 0.0
            _log(
                f"uploaded {slug} ch {ch_idx} ({audio_s / 60:.1f} min in {wall_s:.1f}s, {rtx}x RT; "
                f"{meta['chunks_new']} new, {meta['chunks_cached']} cached)"
            )
            return True

    except LeasePausedError as exc:
        hb.stop()
        try:
            flush_tts_cache_writes()
        except Exception:
            pass
        _log(f"yielding lease {lease_id[:8]} due to active game/GPU workload ({exc}); freeing GPU memory")
        try:
            client.fail(lease_id, f"paused: {exc}", retryable=True)
        except Exception:
            pass
        try:
            pool.release_tts()
        except Exception:
            pass
        clear_device_cache()
        return False

    except LeaseCancelledError as exc:
        hb.stop()
        if stop_ev.is_set() and not cancel_ev.is_set():
            _log(f"releasing lease {lease_id[:8]} due to shutdown ({exc})")
            try:
                client.fail(lease_id, str(exc), retryable=True)
            except Exception:
                pass
        else:
            _log(f"aborted lease {lease_id[:8]} ({exc})")
        return False

    except (Exception, SystemExit) as exc:
        hb.stop()
        traceback.print_exc(file=sys.stderr)
        try:
            flush_tts_cache_writes()
        except Exception:
            pass
        err_msg = _redact_text_userinfo(format_exception(exc))
        _log(f"lease {lease_id[:8]} failed: {err_msg}")
        try:
            client.fail(lease_id, err_msg, retryable=not isinstance(exc, BundleSecurityError))
        except Exception as fail_exc:
            _log(f"could not report failure for lease {lease_id[:8]}: {_redact_text_userinfo(fail_exc)}")
        if is_fatal_accelerator_error(err_msg):
            _log("fatal accelerator error detected; releasing GPU model and backing off before next claim")
            try:
                pool.release_tts()
            except Exception:
                pass
            clear_device_cache()
            stop_ev.wait(timeout=3.0)
        return False


def _env_truthy(suffix: str) -> bool:
    return env_get(suffix, "").strip().lower() in ("1", "true", "yes", "on")


def run_agent(
    url: str,
    token: str,
    *,
    worker_id: str | None = None,
    name: str | None = None,
    ac_only: bool = False,
    idle_timeout: float = 300.0,
    wait_sec: int = 25,
    device: str | None = None,
    once: bool = False,
    gpu_duty_cycle: float | None = None,
    idle_after: float | None = None,
    low_priority: bool = True,
    pause_on_game: bool | None = None,
    idle_only: bool | None = None,
) -> int:
    """Run the outbound pull-worker loop until SIGINT/SIGTERM (or one cycle if `once=True`)."""
    if not url:
        raise ValueError("--url (or VARROVOX_AGENT_URL) is required")
    if not token:
        raise ValueError("--token, --token-file, or VARROVOX_WORKER_TOKEN is required")

    if low_priority:
        lower_process_priority(nice=10, low_priority_io=True)

    pacer = resolve_agent_pacer(gpu_duty_cycle=gpu_duty_cycle, idle_after=idle_after)
    eff_pause_on_game = _env_truthy("AGENT_PAUSE_ON_GAME") if pause_on_game is None else bool(pause_on_game)
    eff_idle_only = _env_truthy("AGENT_IDLE_ONLY") if idle_only is None else bool(idle_only)
    if idle_after is not None:
        eff_idle_after = validate_idle_after(idle_after)
    else:
        raw_idle = env_get("IDLE_AFTER", "").strip()
        eff_idle_after = validate_idle_after(raw_idle) if raw_idle else DEFAULT_AGENT_IDLE_AFTER_S
    game_check_fn = detect_active_game if eff_pause_on_game else None
    # Warm up the desktop idle monitor (e.g. Wayland ext_idle_notifier_v1) at daemon start
    # so an already-idle desktop runs chapter 1 at 100% speed immediately.
    if (pacer is not None and pacer.idle_after_s > 0.0) or (eff_idle_only and eff_idle_after > 0.0):
        user_idle_seconds()

    wid = (worker_id or "").strip() or default_worker_id()
    wname = (name or "").strip() or default_worker_name()
    caps = detect_capabilities(device)

    pool = ModelPool(device=device)
    client = AgentClient(url, token, wid)
    parsed_url = urllib.parse.urlparse(client.base_url)
    if parsed_url.scheme == "http" and not _is_loopback_host(parsed_url.hostname):
        _log(
            "WARNING: sending bearer token over plaintext http:// to a non-loopback host; "
            "prefer https:// or an encrypted LAN/Tailscale tunnel"
        )
    stop_event = threading.Event()
    received_signal: list[int] = []

    def _on_signal(signum, _frame):
        # Avoid writing to stderr inside a signal handler (reentrancy hazard with heartbeat thread).
        received_signal.append(signum)
        stop_event.set()

    prev_int = signal.signal(signal.SIGINT, _on_signal)
    prev_term = signal.signal(signal.SIGTERM, _on_signal)

    pacing_desc = (
        f"gpu_duty={pacer.active_duty_cycle:.2f} idle_after={int(pacer.idle_after_s)}s"
        if pacer is not None
        else "gpu_duty=1.00"
    )
    _log(
        f"starting worker_id={wid!r} name={wname!r} url={_redact_url_userinfo(url)} "
        f"caps={caps} ac_only={ac_only} idle_only={eff_idle_only} pause_on_game={eff_pause_on_game} "
        f"idle_timeout={int(idle_timeout)}s {pacing_desc}"
    )

    last_work_at = time.monotonic()
    backoff_s = 2.0
    was_on_battery = False
    was_game_paused = False
    was_active_paused = False

    def maybe_release_idle():
        if pool.model is not None and idle_timeout > 0 and (time.monotonic() - last_work_at) >= idle_timeout:
            _log(f"idle for {int(idle_timeout)}s; releasing Kokoro model from memory")
            pool.release_tts()

    def release_immediately(reason: str):
        if pool.model is not None:
            _log(f"{reason}; releasing Kokoro model from memory immediately")
            pool.release_tts()

    try:
        while not stop_event.is_set():
            if ac_only and not is_on_ac_power():
                if not was_on_battery:
                    _log("running on battery (--ac-only); pausing chapter claims until plugged in")
                    was_on_battery = True
                maybe_release_idle()
                if once:
                    break
                stop_event.wait(timeout=15.0)
                continue
            if was_on_battery:
                _log("AC power restored; resuming chapter claims")
                was_on_battery = False

            if game_check_fn is not None:
                game_reason = game_check_fn()
                if game_reason:
                    if not was_game_paused:
                        _log(f"active game/GPU workload detected ({game_reason}); pausing chapter claims")
                        was_game_paused = True
                    release_immediately(f"game active ({game_reason})")
                    if once:
                        break
                    stop_event.wait(timeout=10.0)
                    continue
                if was_game_paused:
                    _log("game/GPU workload exited; resuming chapter claims")
                    was_game_paused = False

            if eff_idle_only and eff_idle_after > 0.0:
                idle_s = user_idle_seconds()
                if idle_s is not None and idle_s < eff_idle_after:
                    if not was_active_paused:
                        _log(
                            f"desktop user active (--idle-only; waiting for {int(eff_idle_after)}s idle); "
                            f"pausing chapter claims"
                        )
                        was_active_paused = True
                    release_immediately("desktop user active (--idle-only)")
                    if once:
                        break
                    stop_event.wait(timeout=10.0)
                    continue
                if was_active_paused:
                    _log("desktop user idle; resuming chapter claims")
                    was_active_paused = False

            try:
                lease = client.claim(wname, caps, wait_sec=wait_sec)
                backoff_s = 2.0
            except Exception as exc:
                safe_exc = _redact_text_userinfo(exc)
                if isinstance(exc, AgentHTTPError) and exc.status in (401, 403, 404):
                    _log(
                        f"server rejected /worker/claim ({safe_exc}); check VARROVOX_WORKER_TOKEN "
                        f"on server and agent token — retrying in 30s"
                    )
                    wait_for = 30.0
                else:
                    label = f"claim HTTP error: {safe_exc}" if isinstance(exc, AgentHTTPError) else f"server unreachable ({safe_exc})"
                    _log(f"{label}; retrying in {backoff_s:.0f}s")
                    wait_for = backoff_s
                    backoff_s = min(30.0, backoff_s * 2.0)
                maybe_release_idle()
                if once:
                    return 1
                stop_event.wait(timeout=wait_for)
                continue

            if lease is None:
                maybe_release_idle()
                if once:
                    break
                continue

            try:
                process_lease(
                    client,
                    pool,
                    lease,
                    stop_event=stop_event,
                    pacer=pacer,
                    game_check_fn=game_check_fn,
                )
            except Exception as exc:
                _log(f"unexpected error handling lease: {_redact_text_userinfo(exc)}")
            last_work_at = time.monotonic()
            if once:
                break
    finally:
        if received_signal:
            _log(f"received signal {received_signal[-1]}; shutting down...")
        pool.release_tts()
        signal.signal(signal.SIGINT, prev_int)
        signal.signal(signal.SIGTERM, prev_term)
        _log("stopped cleanly")

    return 0


def resolve_agent_token(cli_token: str | None, token_file: str | None) -> str:
    if cli_token:
        _log(
            "WARNING: passing --token on the command line exposes the secret in process "
            "listings and shell history; prefer --token-file or VARROVOX_WORKER_TOKEN"
        )
        return cli_token.strip()
    if token_file:
        tf = Path(token_file).expanduser()
        if os.name == "posix":
            try:
                mode = tf.stat().st_mode & 0o777
                if mode & 0o077:
                    _log(
                        f"WARNING: token file {tf} has permissive permissions ({oct(mode)}); "
                        f"restrict with `chmod 600 {tf}`"
                    )
            except OSError:
                pass
        return tf.read_text(encoding="utf-8").strip()
    return env_get("WORKER_TOKEN", "").strip()
