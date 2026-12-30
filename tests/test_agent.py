"""Unit tests for the pull-based remote render agent (`varrovox.agent`)."""
from __future__ import annotations

import io
import json
import tarfile
import tempfile
import threading
import time
import unittest
from email.parser import BytesParser
from email.policy import default as email_policy
from pathlib import Path
from unittest import mock

import numpy as np

from varrovox import agent as agent_mod
from varrovox.agent import (
    AgentClient,
    BundleSecurityError,
    detect_capabilities,
    is_on_ac_power,
    process_lease,
    safe_extract_bundle,
)


def _make_tar_gz(entries: list[tuple[str, bytes | None, int, str]]) -> bytes:
    """Create a .tar.gz from `(name, data, typeflag, linkname)` tuples."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        for name, data, typeflag, linkname in entries:
            ti = tarfile.TarInfo(name=name)
            ti.type = typeflag
            if linkname:
                ti.linkname = linkname
            if data is not None:
                ti.size = len(data)
                tf.addfile(ti, io.BytesIO(data))
            else:
                tf.addfile(ti)
    return buf.getvalue()


def _valid_bundle_bytes() -> bytes:
    book_toml = (
        'title = "Demo Book"\n'
        'author = "Author"\n'
        'voice = "bm_lewis"\n'
        'lang = "b"\n'
        'speed = 1.0\n'
        'lexicons = ["golf"]\n\n'
        '[[chapters]]\n'
        'title = "Chapter One"\n'
        'file = "01-ch1.md"\n'
    ).encode("utf-8")
    segments = json.dumps({
        "version": 1,
        "segments": [{"id": "p001-s0001", "spine_index": 0, "spine_href": "ch1.xhtml"}],
    }).encode("utf-8")
    book_lex = b'lang = "b"\n\n[Varrovox]\nsay = "Varo-vox"\n'
    shared_lex = b'lang = "b"\n\n[Nicklaus]\nph = "n\xc9\xaa\x6bl\xc9\x99s"\n'
    script = b"# [p001-s0001] Chapter One.\n\n[p001-s0002] Jack Nicklaus spoke of Varrovox.\n"
    return _make_tar_gz([
        ("book.toml", book_toml, tarfile.REGTYPE, ""),
        ("segments.json", segments, tarfile.REGTYPE, ""),
        ("lexicon.toml", book_lex, tarfile.REGTYPE, ""),
        ("lexicons/golf.toml", shared_lex, tarfile.REGTYPE, ""),
        ("script/01-ch1.md", script, tarfile.REGTYPE, ""),
    ])


class _FakeHTTPResponse:
    def __init__(self, status: int, body: bytes):
        self.status = status
        self._body = body

    def getcode(self) -> int:
        return self.status

    def read(self, n: int | None = None) -> bytes:
        if n is None or n < 0:
            return self._body
        return self._body[:n]

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False


class _FakeTTS:
    def __init__(self):
        self.hits = 2
        self.misses = 5
        self.model = None
        self.pack = None
        self.voice = "bm_lewis"


class _FakePool:
    def __init__(self):
        self.tts = _FakeTTS()
        self.synced = False

    def acquire_tts(self, voice: str, lang: str, speed: float = 1.0, need_model: bool = False):
        self.tts.voice = voice
        return self.tts

    def sync_after(self, tts):
        self.synced = True


class TestSafeExtractBundle(unittest.TestCase):
    def test_valid_bundle_extracts_cleanly(self):
        with tempfile.TemporaryDirectory() as tmp:
            dest = Path(tmp)
            extracted = safe_extract_bundle(_valid_bundle_bytes(), dest)
            self.assertEqual(
                set(extracted),
                {"book.toml", "segments.json", "lexicon.toml", "lexicons/golf.toml", "script/01-ch1.md"},
            )
            self.assertTrue((dest / "book.toml").is_file())
            self.assertTrue((dest / "lexicons" / "golf.toml").is_file())
            self.assertTrue((dest / "script" / "01-ch1.md").is_file())

    def test_rejects_tar_slip_and_unsafe_members(self):
        bad_cases = [
            ("absolute", [("/etc/passwd", b"root", tarfile.REGTYPE, "")]),
            ("dotdot_root", [("../escape.toml", b"x", tarfile.REGTYPE, "")]),
            ("dotdot_nested", [("script/../../escape.md", b"x", tarfile.REGTYPE, "")]),
            ("symlink", [("lexicon.toml", None, tarfile.SYMTYPE, "/etc/passwd")]),
            ("hardlink", [("lexicon.toml", None, tarfile.LNKTYPE, "/etc/passwd")]),
            ("disallowed_file", [("original.epub", b"PK", tarfile.REGTYPE, "")]),
            ("nested_script", [("script/sub/01.md", b"hi", tarfile.REGTYPE, "")]),
            ("non_toml_lexicon", [("lexicons/evil.sh", b"echo hi", tarfile.REGTYPE, "")]),
            ("backslash", [("script\\01.md", b"hi", tarfile.REGTYPE, "")]),
        ]
        for label, entries in bad_cases:
            with self.subTest(label):
                bundle = _make_tar_gz(entries)
                with tempfile.TemporaryDirectory() as tmp:
                    with self.assertRaises(BundleSecurityError):
                        safe_extract_bundle(bundle, Path(tmp))

    def test_rejects_cross_origin_bundle_url(self):
        client = AgentClient("http://127.0.0.1:8080", "tok", "mac", opener=lambda *_a: None)
        with self.assertRaises(BundleSecurityError):
            client.download_bundle("https://evil.example/worker/leases/1/bundle")
        with self.assertRaises(BundleSecurityError):
            client.download_bundle("/api/books/secret")

    def test_rejects_gzip_bomb_and_excess_member_count(self):
        # 1. Excess member count must fail streamingly before extracting the archive.
        entries = [(f"script/{i:04d}.md", b"hi", tarfile.REGTYPE, "") for i in range(agent_mod.MAX_BUNDLE_MEMBERS + 5)]
        bundle = _make_tar_gz(entries)
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(BundleSecurityError):
                safe_extract_bundle(bundle, Path(tmp))

        # 2. Highly compressible gzip bomb must abort on decompressed stream cap.
        with mock.patch.object(agent_mod, "MAX_BUNDLE_TOTAL_BYTES", 1024 * 1024):
            big_tar = _make_tar_gz([("script/01-ch1.md", b"\x00" * (4 * 1024 * 1024), tarfile.REGTYPE, "")])
            with tempfile.TemporaryDirectory() as tmp:
                with self.assertRaises(BundleSecurityError):
                    safe_extract_bundle(big_tar, Path(tmp))

        # 3. URL userinfo redaction hides embedded credentials from logs.
        self.assertEqual(
            agent_mod._redact_url_userinfo("https://user:secret@books.example.com:8443/"),
            "https://books.example.com:8443",
        )


class TestMacOSErgonomics(unittest.TestCase):
    def test_ac_power_parsing(self):
        ac_out = (
            "Now drawing from 'AC Power'\n"
            " -InternalBattery-0 (id=12345)\t100%; charged; 0:00 remaining present: true\n"
        )
        batt_out = (
            "Now drawing from 'Battery Power'\n"
            " -InternalBattery-0 (id=12345)\t84%; discharging; 6:12 remaining present: true\n"
        )
        with mock.patch.object(agent_mod.sys, "platform", "darwin"):
            with mock.patch.object(agent_mod.subprocess, "run", return_value=mock.Mock(returncode=0, stdout=ac_out)):
                self.assertTrue(is_on_ac_power())
            with mock.patch.object(agent_mod.subprocess, "run", return_value=mock.Mock(returncode=0, stdout=batt_out)):
                self.assertFalse(is_on_ac_power())
            with mock.patch.object(agent_mod.subprocess, "run", return_value=mock.Mock(returncode=0, stdout="")):
                self.assertTrue(is_on_ac_power())
            with mock.patch.object(agent_mod.subprocess, "run", return_value=mock.Mock(returncode=1, stdout=batt_out)):
                self.assertTrue(is_on_ac_power())
        with mock.patch.object(agent_mod.sys, "platform", "linux"):
            self.assertTrue(is_on_ac_power())

    def test_detect_capabilities(self):
        self.assertEqual(detect_capabilities("mlx"), ["kokoro-mlx", "render"])
        self.assertEqual(detect_capabilities("mps"), ["kokoro-mps", "render"])
        self.assertEqual(detect_capabilities("cuda:0"), ["kokoro-cuda", "render"])
        self.assertEqual(detect_capabilities("xpu"), ["kokoro-xpu", "render"])
        self.assertEqual(detect_capabilities("cpu"), ["kokoro-cpu", "render"])

    def test_resolve_agent_pacer_defaults_and_overrides(self):
        import os

        clean_env = {"VARROVOX_GPU_DUTY_CYCLE": "", "E2A_GPU_DUTY_CYCLE": "", "VARROVOX_IDLE_AFTER": "", "E2A_IDLE_AFTER": ""}
        with mock.patch.dict(os.environ, clean_env, clear=False):
            with mock.patch.object(agent_mod.sys, "platform", "darwin"):
                p = agent_mod.resolve_agent_pacer()
                self.assertIsNotNone(p)
                assert p is not None
                self.assertAlmostEqual(p.active_duty_cycle, 0.45)
                self.assertAlmostEqual(p.idle_after_s, 60.0)
                self.assertIsNone(agent_mod.resolve_agent_pacer(gpu_duty_cycle=1.0))

            with mock.patch.object(agent_mod.sys, "platform", "linux"):
                self.assertIsNone(agent_mod.resolve_agent_pacer())
                p_exp = agent_mod.resolve_agent_pacer(gpu_duty_cycle=0.5, idle_after=0.0)
                self.assertIsNotNone(p_exp)
                assert p_exp is not None
                self.assertAlmostEqual(p_exp.active_duty_cycle, 0.5)
                self.assertEqual(p_exp.idle_after_s, 0.0)

        with (
            mock.patch.object(agent_mod.sys, "platform", "linux"),
            mock.patch.dict(os.environ, {"VARROVOX_GPU_DUTY_CYCLE": "0.6", "VARROVOX_IDLE_AFTER": "30"}, clear=False),
        ):
            p_env = agent_mod.resolve_agent_pacer()
            self.assertIsNotNone(p_env)
            assert p_env is not None
            self.assertAlmostEqual(p_env.active_duty_cycle, 0.6)
            self.assertAlmostEqual(p_env.idle_after_s, 30.0)


class TestProcessLeaseEndToEnd(unittest.TestCase):
    def test_claim_render_heartbeat_and_multipart_upload(self):
        bundle = _valid_bundle_bytes()
        recorded: list[tuple[str, str, dict, bytes]] = []

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            headers = {k.lower(): v for k, v in req.header_items()}
            self.assertEqual(headers.get("authorization"), "Bearer secret-tok")
            self.assertEqual(headers.get("x-worker-id"), "mac-m4-pro")
            raw_data = req.data
            if raw_data is None:
                body = b""
            elif hasattr(raw_data, "read"):
                chunks = []
                while True:
                    blk = raw_data.read(4096)
                    if not blk:
                        break
                    chunks.append(blk)
                body = b"".join(chunks)
                self.assertEqual(int(headers["content-length"]), len(body))
            else:
                body = raw_data
            recorded.append((req.get_method(), path, headers, body))

            if path == "/worker/claim":
                return _FakeHTTPResponse(204, b"")
            if path == "/worker/leases/lease-123/bundle":
                return _FakeHTTPResponse(200, bundle)
            if path == "/worker/leases/lease-123/heartbeat":
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "cancelled": False}).encode())
            if path == "/worker/leases/lease-123/result":
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "audio": "audio/01-ch1.m4a"}).encode())
            raise AssertionError(f"unexpected request {req.get_method()} {path}")

        client = AgentClient("http://homeserver:8080", "secret-tok", "mac-m4-pro", opener=fake_opener)
        self.assertIsNone(client.claim("Mac M4 Pro", ["kokoro-mps", "render"], wait_sec=5))

        seen_lex_words: set[str] = set()

        def fake_render(book, ch, tts, lex, seg_index=None, on_chunk=None):
            seen_lex_words.update(lex.entries.keys())
            self.assertIn("p001-s0001", seg_index or {})
            tts.misses += 3
            tts.hits += 1
            if on_chunk:
                on_chunk(1, 2)
                on_chunk(2, 2)
            audio = np.zeros(24000, dtype=np.float32)  # 1.0s
            segments = [
                {"id": "p001-s0001", "kind": "heading", "start_ms": 0, "end_ms": 5000, "spine_index": 0, "spine_href": "ch1.xhtml"},
            ]
            return audio, segments

        def fake_encode(_audio, m4a_path: Path) -> int:
            m4a_path.write_bytes(b"FAKE-M4A-DATA")
            return 1020

        pool = _FakePool()
        lease = {
            "lease_id": "lease-123",
            "kind": "render",
            "slug": "demo-book",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-123/bundle",
        }
        with mock.patch.object(agent_mod, "encode_pcm_to_m4a", side_effect=fake_encode):
            ok = process_lease(
                client,
                pool,
                lease,
                use_caffeinate=False,
                render_fn=fake_render,
                progress_interval=0.1,
                keepalive_interval=0.5,
            )
        self.assertTrue(ok)
        self.assertTrue(pool.synced)
        # Verify BOTH bundled shared lexicon ("nicklaus") and book lexicon ("varrovox") were loaded!
        self.assertIn("nicklaus", seen_lex_words)
        self.assertIn("varrovox", seen_lex_words)

        hb_calls = [json.loads(b.decode()) for m, p, _h, b in recorded if p.endswith("/heartbeat")]
        self.assertGreaterEqual(len(hb_calls), 1)
        self.assertEqual(hb_calls[0]["event"], "chapter_start")

        result_calls = [(h, b) for _m, p, h, b in recorded if p.endswith("/result")]
        self.assertEqual(len(result_calls), 1)
        res_headers, res_body = result_calls[0]
        raw_msg = f"Content-Type: {res_headers['content-type']}\r\nMIME-Version: 1.0\r\n\r\n".encode() + res_body
        msg = BytesParser(policy=email_policy).parsebytes(raw_msg)
        parts = {part.get_param("name", header="content-disposition"): part for part in msg.iter_parts()}
        self.assertIn("meta", parts)
        self.assertIn("audio", parts)
        self.assertEqual(parts["audio"].get_payload(decode=True), b"FAKE-M4A-DATA")
        meta = json.loads(parts["meta"].get_payload(decode=True).decode("utf-8"))
        self.assertEqual(meta["file"], "01-ch1.md")
        self.assertEqual(meta["index"], 1)
        self.assertEqual(meta["stem"], "01-ch1")
        self.assertEqual(meta["duration_ms"], 1020)
        self.assertEqual(meta["chunks_new"], 3)
        self.assertEqual(meta["chunks_cached"], 1)
        # Segment end_ms clamped to actual encoded duration (1020ms)
        self.assertEqual(meta["segments"][0]["end_ms"], 1020)

    def test_server_cancel_aborts_synthesis_without_upload_or_fail(self):
        bundle = _valid_bundle_bytes()
        hb_count = 0
        uploaded = False
        failed = False
        cancel_sent = threading.Event()

        def fake_opener(req, _timeout):
            nonlocal hb_count, uploaded, failed
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                hb_count += 1
                # First heartbeat (chapter_start) succeeds; second heartbeat returns cancelled=true
                cancelled = hb_count >= 2
                if cancelled:
                    cancel_sent.set()
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "cancelled": cancelled}).encode())
            if path.endswith("/result"):
                uploaded = True
                return _FakeHTTPResponse(200, b'{"ok":true}')
            if path.endswith("/fail"):
                failed = True
                return _FakeHTTPResponse(200, b'{"ok":true}')
            raise AssertionError(f"unexpected {path}")

        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)
        encoded = False
        render_completed = False

        def slow_render(book, ch, tts, lex, seg_index=None, on_chunk=None):
            nonlocal render_completed
            if on_chunk:
                on_chunk(1, 20)
            self.assertTrue(cancel_sent.wait(timeout=5.0), "server never received second heartbeat")
            # Poll on_chunk until the heartbeat thread flips cancel_event (sub-millisecond after cancel_sent)
            deadline = time.monotonic() + 5.0
            step = 2
            while time.monotonic() < deadline:
                if on_chunk:
                    on_chunk(step, 20)
                step = min(19, step + 1)
                threading.Event().wait(0.005)
            render_completed = True
            return np.zeros(100, dtype=np.float32), []

        def fake_encode(_audio, _m4a_path: Path) -> int:
            nonlocal encoded
            encoded = True
            return 100

        lease = {
            "lease_id": "lease-cancel",
            "kind": "render",
            "slug": "demo-book",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-cancel/bundle",
        }
        with mock.patch.object(agent_mod, "encode_pcm_to_m4a", side_effect=fake_encode):
            ok = process_lease(
                client,
                _FakePool(),
                lease,
                use_caffeinate=False,
                render_fn=slow_render,
                progress_interval=0.01,
                keepalive_interval=0.01,
            )
        self.assertFalse(ok)
        self.assertFalse(render_completed)
        self.assertFalse(encoded)
        self.assertFalse(uploaded)
        self.assertFalse(failed)

    def test_render_exception_reports_retryable_fail(self):
        bundle = _valid_bundle_bytes()
        fail_payloads: list[dict] = []

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                return _FakeHTTPResponse(200, b'{"ok":true,"cancelled":false}')
            if path.endswith("/fail"):
                fail_payloads.append(json.loads((req.data or b"{}").decode()))
                return _FakeHTTPResponse(200, b'{"ok":true}')
            raise AssertionError(f"unexpected {path}")

        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)

        def boom_render(*_a, **_kw):
            raise RuntimeError("MPS out of memory")

        lease = {
            "lease_id": "lease-oom",
            "kind": "render",
            "slug": "demo-book",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-oom/bundle",
        }
        ok = process_lease(
            client,
            _FakePool(),
            lease,
            use_caffeinate=False,
            render_fn=boom_render,
        )
        self.assertFalse(ok)
        self.assertEqual(len(fail_payloads), 1)
        self.assertTrue(fail_payloads[0]["retryable"])
        self.assertIn("MPS out of memory", fail_payloads[0]["error"])

    def test_local_shutdown_releases_lease_retryable(self):
        bundle = _valid_bundle_bytes()
        fail_payloads: list[dict] = []

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                return _FakeHTTPResponse(200, b'{"ok":true,"cancelled":false}')
            if path.endswith("/fail"):
                fail_payloads.append(json.loads((req.data or b"{}").decode()))
                return _FakeHTTPResponse(200, b'{"ok":true}')
            raise AssertionError(f"unexpected {path}")

        stop_ev = threading.Event()
        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)

        def stopping_render(book, ch, tts, lex, seg_index=None, on_chunk=None):
            stop_ev.set()
            if on_chunk:
                on_chunk(1, 5)
            return np.zeros(100, dtype=np.float32), []

        lease = {
            "lease_id": "lease-stop",
            "kind": "render",
            "slug": "demo-book",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-stop/bundle",
        }
        ok = process_lease(
            client,
            _FakePool(),
            lease,
            stop_event=stop_ev,
            use_caffeinate=False,
            render_fn=stopping_render,
        )
        self.assertFalse(ok)
        self.assertEqual(len(fail_payloads), 1)
        self.assertTrue(fail_payloads[0]["retryable"])

    def test_safe_redirect_handler_blocks_cross_origin_and_downgrade(self):
        import urllib.error
        import urllib.request
        from varrovox.agent import _SafeRedirectHandler

        handler = _SafeRedirectHandler()
        req = urllib.request.Request(
            "https://server.example.com/worker/claim",
            headers={"Authorization": "Bearer secret-worker-token"},
        )
        with self.assertRaises(urllib.error.HTTPError) as ctx:
            handler.redirect_request(req, None, 302, "Found", {}, "https://evil.example.net/steal")
        self.assertIn("cross-origin", str(ctx.exception.reason))

        with self.assertRaises(urllib.error.HTTPError) as ctx2:
            handler.redirect_request(req, None, 302, "Found", {}, "http://server.example.com/worker/claim")
        self.assertIn("cross-origin", str(ctx2.exception.reason))

    def test_process_lease_rejects_escaping_script_path_in_book_toml(self):
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as tf:
            def add(name: str, data: bytes):
                ti = tarfile.TarInfo(name=name)
                ti.size = len(data)
                tf.addfile(ti, io.BytesIO(data))

            add(
                "book.toml",
                b'title = "Escape"\nauthor = "Tester"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                b'lexicons = []\n\n[[chapters]]\ntitle = "Ch 1"\nfile = "../../etc/passwd"\n',
            )
            add("script/01-ch1.md", b"[p001-s0001] Hi.\n")
        bundle = buf.getvalue()
        fail_payloads: list[dict] = []

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/fail"):
                fail_payloads.append(json.loads((req.data or b"{}").decode()))
                return _FakeHTTPResponse(200, b'{"ok":true}')
            raise AssertionError(f"unexpected {path}")

        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)
        lease = {
            "lease_id": "lease-esc",
            "kind": "render",
            "slug": "demo-book",
            "chapter": 1,
            "chapter_file": "../../etc/passwd",
            "title": "Ch 1",
            "stem": "passwd",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-esc/bundle",
        }
        ok = process_lease(client, _FakePool(), lease, use_caffeinate=False)
        self.assertFalse(ok)
        self.assertEqual(len(fail_payloads), 1)
        self.assertFalse(fail_payloads[0]["retryable"])
        self.assertIn("escapes bundle", fail_payloads[0]["error"])


class TestHybridM4BPackaging(unittest.TestCase):
    def test_package_m4b_handles_mixed_remote_m4a_and_local_wav(self):
        import shutil
        import soundfile as sf

        if not shutil.which("ffmpeg") or not shutil.which("ffprobe"):
            self.skipTest("ffmpeg/ffprobe not available")

        from varrovox.book import Book
        from varrovox.media import encode_chapter_m4a
        from varrovox.package import package

        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "hybrid-book"
            (bdir / "out" / "wav").mkdir(parents=True)
            (bdir / "out" / "audio").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Hybrid Book"\n'
                'author = "Author"\n'
                'year = 2026\n'
                'voice = "bm_lewis"\n'
                'lang = "b"\n'
                'speed = 1.0\n\n'
                '[[chapters]]\n'
                'title = "Remote Ch 1"\n'
                'file = "01-ch1.md"\n\n'
                '[[chapters]]\n'
                'title = "Local Ch 2"\n'
                'file = "02-ch2.md"\n',
                encoding="utf-8",
            )
            tone = (0.1 * np.sin(2 * np.pi * 440.0 * np.arange(12000) / 24000.0)).astype(np.float32)
            # Chapter 1: remote M4A-only (no WAV)
            ch1_tmp_wav = Path(tmp) / "ch1.wav"
            sf.write(ch1_tmp_wav, tone, 24000, subtype="PCM_16")
            encode_chapter_m4a(ch1_tmp_wav, bdir / "out" / "audio" / "01-ch1.m4a")
            # Chapter 2: local fallback has WAV + M4A
            ch2_wav = bdir / "out" / "wav" / "02-ch2.wav"
            sf.write(ch2_wav, tone, 24000, subtype="PCM_16")
            encode_chapter_m4a(ch2_wav, bdir / "out" / "audio" / "02-ch2.m4a")

            book = Book.load(str(bdir))
            artifacts = package(book, m4b=True, mp3=False, readaloud=False)
            m4b_path = Path(artifacts["m4b"])
            self.assertTrue(m4b_path.exists())
            self.assertGreater(m4b_path.stat().st_size, 1000)

    def test_encode_pcm_to_m4a(self):
        import shutil

        from varrovox.media import encode_pcm_to_m4a

        if not shutil.which("ffmpeg") or not shutil.which("ffprobe"):
            self.skipTest("ffmpeg/ffprobe not available")

        with tempfile.TemporaryDirectory() as tmp:
            m4a = Path(tmp) / "streamed.m4a"
            tone = (0.15 * np.sin(2 * np.pi * 330.0 * np.arange(24000) / 24000.0)).astype(np.float32)
            dur_ms = encode_pcm_to_m4a(tone, m4a)
            self.assertTrue(m4a.exists())
            self.assertGreater(m4a.stat().st_size, 1000)
            self.assertAlmostEqual(dur_ms, 1000, delta=60)

    def test_agent_client_rejects_non_http_schemes_and_oversized_control_response(self):
        with self.assertRaises(ValueError):
            AgentClient("file:///etc/passwd", "tok", "w1")
        with self.assertRaises(ValueError):
            AgentClient("ftp://example.com", "tok", "w1")

        client = AgentClient(
            "http://homeserver:8080",
            "tok",
            "w1",
            opener=lambda _req, _t: _FakeHTTPResponse(200, b"x" * (agent_mod.DEFAULT_CONTROL_RESPONSE_BYTES + 10)),
        )
        with self.assertRaises(BundleSecurityError):
            client.claim("worker", ["render"], wait_sec=1)

    def test_loopback_host_and_cli_token_warning(self):
        self.assertTrue(agent_mod._is_loopback_host("localhost"))
        self.assertTrue(agent_mod._is_loopback_host("127.0.0.1"))
        self.assertTrue(agent_mod._is_loopback_host("::1"))
        self.assertFalse(agent_mod._is_loopback_host("books.example.com"))
        self.assertFalse(agent_mod._is_loopback_host("192.168.1.50"))

        buf = io.StringIO()
        with mock.patch("sys.stderr", buf):
            tok = agent_mod.resolve_agent_token("secret-cli-tok", None)
        self.assertEqual(tok, "secret-cli-tok")
        self.assertIn("--token-file", buf.getvalue())

    def test_download_bundle_rejects_dot_segments_and_warns_on_world_readable_token_file(self):
        client = AgentClient(
            "http://homeserver:8080",
            "tok",
            "w1",
            opener=lambda _req, _t: _FakeHTTPResponse(200, b"ok"),
        )
        for bad in ("/worker/../api/books", "/worker/..%2fapi", "/worker/a\\b", "/worker/lease\nX"):
            with self.assertRaises(BundleSecurityError):
                client.download_bundle(bad)

        with tempfile.TemporaryDirectory() as tmp:
            import os

            tf = Path(tmp) / "worker.token"
            tf.write_text("file-tok\n", encoding="utf-8")
            os.chmod(tf, 0o644)
            buf = io.StringIO()
            with mock.patch("sys.stderr", buf):
                tok = agent_mod.resolve_agent_token(None, str(tf))
            self.assertEqual(tok, "file-tok")
            if os.name == "posix":
                self.assertIn("chmod 600", buf.getvalue())

    def test_malformed_lease_payload_returns_false_without_crashing(self):
        client = AgentClient("http://127.0.0.1:8080", "tok", "w1")
        pool = mock.MagicMock()
        self.assertFalse(agent_mod.process_lease(client, pool, {}))
        self.assertFalse(agent_mod.process_lease(client, pool, {"lease_id": "   "}))

    def test_process_lease_attaches_lease_scoped_pacer(self):
        from varrovox.device import GPUPacer

        bundle = _valid_bundle_bytes()

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "cancelled": False}).encode())
            if path.endswith("/result"):
                return _FakeHTTPResponse(200, json.dumps({"ok": True}).encode())
            raise AssertionError(path)

        seen_pacer = []

        def fake_render(book, ch, tts, lex, seg_index=None, on_chunk=None):
            seen_pacer.append(getattr(tts, "pacer", None))
            return np.zeros(24000, dtype=np.float32), []

        def fake_encode(_audio, m4a_path: Path) -> int:
            m4a_path.write_bytes(b"FAKE-M4A")
            return 1000

        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)
        pool = _FakePool()
        base_pacer = GPUPacer(active_duty_cycle=0.5, idle_after_s=45.0)
        stop_ev = threading.Event()
        lease = {
            "lease_id": "lease-pace",
            "kind": "render",
            "slug": "demo",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-pace/bundle",
        }
        with mock.patch.object(agent_mod, "encode_pcm_to_m4a", side_effect=fake_encode):
            ok = process_lease(
                client,
                pool,
                lease,
                stop_event=stop_ev,
                use_caffeinate=False,
                render_fn=fake_render,
                pacer=base_pacer,
            )
        self.assertTrue(ok)
        self.assertEqual(len(seen_pacer), 1)
        attached = seen_pacer[0]
        self.assertIsInstance(attached, GPUPacer)
        self.assertIsNot(attached, base_pacer)
        self.assertAlmostEqual(attached.active_duty_cycle, 0.5)
        self.assertAlmostEqual(attached.idle_after_s, 45.0)
        self.assertIs(attached._stop_event, stop_ev)
        self.assertIsNotNone(attached._cancel_event)

    def test_process_lease_clears_pacer_when_disabled_and_releases_gpu_on_fatal_error(self):
        from varrovox.device import GPUPacer

        bundle = _valid_bundle_bytes()

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "cancelled": False}).encode())
            if path.endswith("/result") or path.endswith("/fail"):
                return _FakeHTTPResponse(200, json.dumps({"ok": True}).encode())
            raise AssertionError(path)

        client = AgentClient("http://homeserver:8080", "tok", "mac", opener=fake_opener)
        lease = {
            "lease_id": "lease-clear-pacer",
            "kind": "render",
            "slug": "demo",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-clear-pacer/bundle",
        }

        # 1. Passing pacer=None clears an ambient pacer already attached to tts.
        pool = _FakePool()
        orig_acquire = pool.acquire_tts

        def acquire_with_ambient(*args, **kwargs):
            tts = orig_acquire(*args, **kwargs)
            tts.pacer = GPUPacer(active_duty_cycle=0.4, idle_after_s=30.0)
            return tts

        pool.acquire_tts = acquire_with_ambient
        seen_pacer = []

        def fake_render(_book, _ch, tts, _lex, seg_index=None, on_chunk=None):
            seen_pacer.append(getattr(tts, "pacer", None))
            return np.zeros(24000, dtype=np.float32), []

        with mock.patch.object(agent_mod, "encode_pcm_to_m4a", side_effect=lambda _a, p: (p.write_bytes(b"M4A"), 1000)[1]):
            ok = process_lease(client, pool, lease, use_caffeinate=False, render_fn=fake_render, pacer=None)
        self.assertTrue(ok)
        self.assertEqual(seen_pacer, [None])

        # 2. Fatal accelerator error triggers pool.release_tts() before returning False.
        released = []
        pool.release_tts = lambda: released.append(True)
        stop_ev = threading.Event()

        def failing_render(_book, _ch, _tts, _lex, seg_index=None, on_chunk=None):
            raise RuntimeError("[METAL] Command buffer execution failed")

        with mock.patch.object(stop_ev, "wait", return_value=True):
            ok = process_lease(client, pool, lease, stop_event=stop_ev, use_caffeinate=False, render_fn=failing_render, pacer=None)
        self.assertFalse(ok)
        self.assertEqual(released, [True])


class TestLinuxDesktopIdleAndGameGuard(unittest.TestCase):
    def test_detect_active_game_process_and_vram_heuristics(self):
        from varrovox.device import detect_active_game

        with tempfile.TemporaryDirectory() as tmp:
            proc = Path(tmp)

            def add_proc(pid: int, comm: str, cmdline: str = "", fdinfos: dict[str, str] | None = None):
                pdir = proc / str(pid)
                pdir.mkdir(parents=True)
                (pdir / "comm").write_text(comm + "\n", encoding="utf-8")
                (pdir / "cmdline").write_bytes(cmdline.replace(" ", "\x00").encode("utf-8"))
                if fdinfos:
                    fdir = pdir / "fdinfo"
                    fdir.mkdir()
                    for name, text in fdinfos.items():
                        (fdir / name).write_text(text, encoding="utf-8")

            # Idle desktop apps, Reaper DAW (no SteamLaunch), Steam tray, and sibling Varrovox worker
            add_proc(100, "steam", "/usr/bin/steam")
            add_proc(101, "reaper", "/usr/bin/reaper project.rpp")
            add_proc(
                102,
                "firefox",
                "/usr/bin/firefox",
                {"12": "drm-client-id:\t9\ndrm-memory-vram:\t1200 MiB\n"},
            )
            add_proc(
                103,
                "python",
                "/home/u/varrovox/.venv/bin/python -m varrovox.cli agent",
                {"7": "drm-client-id:\t11\ndrm-memory-vram:\t2400 MiB\n"},
            )
            self.assertIsNone(detect_active_game(proc_root=proc, self_pid=999, self_uid=-1))

            # Active Steam game via reaper SteamLaunch
            add_proc(200, "reaper", "/home/u/.steam/reaper SteamLaunch AppId=1091500 -- game")
            self.assertEqual(detect_active_game(proc_root=proc, self_pid=999, self_uid=-1), "steam-game (reaper)")
            (proc / "200" / "comm").write_text("idle\n", encoding="utf-8")

            # Proton / gamescope process
            add_proc(201, "wine64-preloader", "wine64-preloader game.exe")
            self.assertEqual(detect_active_game(proc_root=proc, self_pid=999, self_uid=-1), "wine64-preloader")
            (proc / "201" / "comm").write_text("idle\n", encoding="utf-8")

            # Native Linux game detected via external DRM VRAM (deduplicated across multiple fds)
            add_proc(
                202,
                "factorio",
                "/opt/factorio/bin/factorio",
                {
                    "5": "drm-client-id:\t42\ndrm-memory-vram:\t1536 MiB\n",
                    "6": "drm-client-id:\t42\ndrm-memory-vram:\t1536 MiB\n",
                },
            )
            res = detect_active_game(proc_root=proc, self_pid=999, self_uid=-1, vram_threshold_mb=768.0)
            self.assertIsNotNone(res)
            self.assertIn("factorio", res)
            self.assertIn("1536 MB", res)

            # Disabling VRAM heuristic skips native VRAM match, while custom extra_names still matches
            self.assertIsNone(detect_active_game(proc_root=proc, self_pid=999, self_uid=-1, vram_threshold_mb=0.0))
            self.assertEqual(
                detect_active_game(proc_root=proc, self_pid=999, self_uid=-1, vram_threshold_mb=0.0, extra_names=frozenset({"factorio"})),
                "factorio",
            )

    def test_wayland_idle_monitor_handshake_and_events(self):
        import socket
        import struct
        from varrovox.device import _WaylandIdleMonitor, _wl_msg, _wl_pack_str

        with tempfile.TemporaryDirectory() as tmp:
            sock_path = str(Path(tmp) / "wayland-test")
            srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            srv.bind(sock_path)
            srv.listen(1)

            def server_thread():
                conn, _ = srv.accept()
                try:
                    # Read get_registry + sync
                    conn.recv(4096)
                    # Advertise wl_seat (name=11) and ext_idle_notifier_v1 (name=21), then sync done (obj=3)
                    g1 = _wl_msg(2, 0, struct.pack("<I", 11) + _wl_pack_str("wl_seat") + struct.pack("<I", 5))
                    g2 = _wl_msg(2, 0, struct.pack("<I", 21) + _wl_pack_str("ext_idle_notifier_v1") + struct.pack("<I", 1))
                    cb1 = _wl_msg(3, 0, struct.pack("<I", 0))
                    conn.sendall(g1 + g2 + cb1)

                    # Read binds + 3 get_idle_notification calls + sync2 (obj=9)
                    conn.recv(4096)
                    # Emit immediate idled on 60s notification (obj=7), then sync2 done (obj=9)
                    conn.sendall(_wl_msg(7, 0) + _wl_msg(9, 0, struct.pack("<I", 0)))

                    # Brief pause then emit resumed (op=1) on obj=6
                    time.sleep(0.08)
                    conn.sendall(_wl_msg(6, 1))
                    time.sleep(0.15)
                finally:
                    conn.close()
                    srv.close()

            t = threading.Thread(target=server_thread, daemon=True)
            t.start()

            mon = _WaylandIdleMonitor(sock_path)
            self.assertTrue(mon.start(handshake_timeout_s=1.0))
            idle_initial = mon.idle_seconds()
            self.assertIsNotNone(idle_initial)
            self.assertGreaterEqual(idle_initial, 59.5)

            # Wait for resumed event -> idle resets to 0.0
            deadline = time.monotonic() + 1.0
            while time.monotonic() < deadline and mon.idle_seconds() != 0.0:
                time.sleep(0.02)
            self.assertEqual(mon.idle_seconds(), 0.0)
            t.join(timeout=1.0)

    def test_process_lease_yields_and_frees_vram_when_game_starts_mid_chapter(self):
        bundle = _valid_bundle_bytes()
        failed_payloads: list[dict] = []

        def fake_opener(req, _timeout):
            path = req.full_url.removeprefix("http://homeserver:8080")
            if path.endswith("/bundle"):
                return _FakeHTTPResponse(200, bundle)
            if path.endswith("/heartbeat"):
                return _FakeHTTPResponse(200, json.dumps({"ok": True, "cancelled": False}).encode())
            if path.endswith("/fail"):
                failed_payloads.append(json.loads(req.data.decode("utf-8")))
                return _FakeHTTPResponse(200, json.dumps({"ok": True}).encode())
            raise AssertionError(path)

        client = AgentClient("http://homeserver:8080", "tok", "cachy-1", opener=fake_opener)
        lease = {
            "lease_id": "lease-game-yield",
            "kind": "render",
            "slug": "demo",
            "chapter": 1,
            "chapter_file": "01-ch1.md",
            "title": "Chapter One",
            "stem": "01-ch1",
            "lease_ttl_sec": 60,
            "bundle_url": "/worker/leases/lease-game-yield/bundle",
        }
        pool = _FakePool()
        released: list[bool] = []
        pool.release_tts = lambda: released.append(True)

        checks = iter([None, "steam-game (reaper)"])

        def fake_render(_book, _ch, _tts, _lex, seg_index=None, on_chunk=None):
            assert on_chunk is not None
            on_chunk(1, 10)  # clear
            on_chunk(2, 10)  # game launched -> raises LeasePausedError
            raise AssertionError("should have aborted on game start")

        ok = process_lease(
            client,
            pool,
            lease,
            use_caffeinate=False,
            render_fn=fake_render,
            game_check_fn=lambda: next(checks),
            game_check_interval=0.0,
        )
        self.assertFalse(ok)
        self.assertEqual(released, [True])
        self.assertEqual(len(failed_payloads), 1)
        self.assertTrue(failed_payloads[0]["retryable"])
        self.assertIn("steam-game (reaper)", failed_payloads[0]["error"])

    def test_run_agent_skips_claim_when_game_or_desktop_active_with_guards(self):
        claimed: list[bool] = []
        released: list[bool] = []

        class _FakeClient:
            base_url = "https://ancient.example:8444"

            def __init__(self, *args, **kwargs):
                pass

            def claim(self, *args, **kwargs):
                claimed.append(True)
                return None

        class _TrackingPool:
            def __init__(self, *args, **kwargs):
                self.model = object()

            def release_tts(self):
                if self.model is not None:
                    self.model = None
                    released.append(True)

        # 1. --pause-on-game pauses claiming and immediately unloads model
        with (
            mock.patch.object(agent_mod, "AgentClient", _FakeClient),
            mock.patch.object(agent_mod, "ModelPool", _TrackingPool),
            mock.patch.object(agent_mod, "detect_active_game", return_value="gamescope"),
        ):
            rc = agent_mod.run_agent(
                "https://ancient.example:8444",
                "tok",
                once=True,
                low_priority=False,
                pause_on_game=True,
            )
        self.assertEqual(rc, 0)
        self.assertEqual(claimed, [])
        self.assertEqual(released, [True])

        # 2. --idle-only pauses claiming while desktop user is active (< idle_after)
        released.clear()
        with (
            mock.patch.object(agent_mod, "AgentClient", _FakeClient),
            mock.patch.object(agent_mod, "ModelPool", _TrackingPool),
            mock.patch.object(agent_mod, "user_idle_seconds", return_value=12.0),
        ):
            rc = agent_mod.run_agent(
                "https://ancient.example:8444",
                "tok",
                once=True,
                low_priority=False,
                idle_only=True,
                idle_after=60.0,
            )
        self.assertEqual(rc, 0)
        self.assertEqual(claimed, [])
        self.assertEqual(released, [True])


if __name__ == "__main__":
    unittest.main()
