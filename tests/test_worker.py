"""Fast unit tests for varrovox.worker voice preview pooling and validation."""
from __future__ import annotations

import tempfile
import unittest
from pathlib import Path
from unittest import mock

import numpy as np

from varrovox import worker


class _FakeTTS:
    def __init__(self, voice: str, lang: str, speed: float, pack=None):
        self.voice = voice
        self.lang = lang
        self.speed = speed
        self.model = object()
        self.pack = pack if pack is not None else f"pack:{voice}"
        self.phonemized_texts: list[str] = []

    def phonemize(self, text: str):
        self.phonemized_texts.append(text)
        if not any(ch.isalnum() for ch in text):
            return [], []
        return [], [(text, "tˈɛst")]

    def synth(self, ps: str):
        return np.zeros(2400, dtype=np.float32)


class TestWorkerVoicePreview(unittest.TestCase):
    def test_pool_reuses_cached_pack_across_requests(self):
        import types
        from varrovox import tts as tts_mod

        with tempfile.TemporaryDirectory() as tmp:
            orig_cache = tts_mod.CACHE
            tts_mod.CACHE = Path(tmp)
            try:
                pool = worker._ModelPool()
                fake_pipe = mock.MagicMock()
                fake_model = types.SimpleNamespace(device="cpu", vocab={})
                sentinel_pack = object()
                pool.g2p_pipes["b"] = fake_pipe
                pool.model = fake_model

                with mock.patch.object(worker, "load_voice_pack", return_value=sentinel_pack) as mock_load:
                    tts1 = pool.get_tts("bm_george", "b", speed=1.0, need_model=True)
                    tts2 = pool.get_tts("bm_george", "b", speed=1.1, need_model=True)

                mock_load.assert_called_once_with(fake_pipe, "bm_george", "cpu")
                self.assertIs(tts1.pack, sentinel_pack)
                self.assertIs(tts2.pack, sentinel_pack)
                self.assertEqual(tts2.speed, 1.1)
            finally:
                tts_mod.CACHE = orig_cache

    def test_say_validates_voice_cleans_text_and_writes_preview_wav(self):
        with tempfile.TemporaryDirectory() as tmp:
            book_dir = Path(tmp) / "demo"
            (book_dir / "out").mkdir(parents=True)
            (book_dir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n',
                encoding="utf-8",
            )
            out_wav = book_dir / "out" / "preview.wav"
            fake_tts = _FakeTTS("am_michael", "a", 1.15)
            pool = mock.MagicMock()
            pool.get_tts.return_value = fake_tts

            # 1. Invalid voice rejected
            with self.assertRaises(ValueError):
                worker._handle(
                    {"cmd": "say", "book": str(book_dir), "text": "Hello", "voice": "../evil"},
                    pool,
                    lambda _: None,
                )

            # 2. Empty speakable text rejected
            with self.assertRaises(ValueError):
                worker._handle(
                    {"cmd": "say", "book": str(book_dir), "text": "---", "voice": "am_michael", "lang": "a", "raw": True},
                    pool,
                    lambda _: None,
                )

            # 3. Valid voice override cleans markdown emphasis, writes WAV, and returns duration
            fake_tts.phonemized_texts.clear()
            res = worker._handle(
                {
                    "cmd": "say",
                    "book": str(book_dir),
                    "text": "Testing *italic* voice preview.",
                    "voice": "am_michael",
                    "lang": "a",
                    "speed": 1.15,
                    "raw": True,
                    "out": str(out_wav),
                },
                pool,
                lambda _: None,
            )
            self.assertEqual(fake_tts.phonemized_texts, ["Testing italic voice preview."])
            self.assertEqual(res["duration_ms"], 100)
            self.assertTrue(out_wav.exists())
            pool.sync_after.assert_called_with(fake_tts)

            # 4. Weighted blend voice spec is accepted by say
            res_blend = worker._handle(
                {
                    "cmd": "say",
                    "book": str(book_dir),
                    "text": "Testing blended voice preview.",
                    "voice": "bm_george=60,am_onyx=40",
                    "lang": "b",
                    "speed": 1.0,
                    "raw": True,
                    "out": str(out_wav),
                },
                pool,
                lambda _: None,
            )
            self.assertEqual(res_blend["duration_ms"], 100)


class _FakeTensor:
    def __init__(self, vals):
        self.arr = np.array(vals, dtype=np.float32)
        self.device = "cpu"

    def to(self, device):
        out = _FakeTensor(self.arr.copy())
        out.device = device
        return out

    def __mul__(self, scalar):
        out = _FakeTensor(self.arr * scalar)
        out.device = self.device
        return out

    def __add__(self, other):
        out = _FakeTensor(self.arr + other.arr)
        out.device = self.device
        return out


class TestVoiceBlending(unittest.TestCase):
    def test_parse_voice_spec_single_equal_and_weighted(self):
        from varrovox.tts import parse_voice_spec

        self.assertEqual(parse_voice_spec("am_puck"), [("am_puck", 1.0)])
        self.assertEqual(
            parse_voice_spec("bm_george,am_fenrir"),
            [("bm_george", 0.5), ("am_fenrir", 0.5)],
        )
        weighted = parse_voice_spec("am_fenrir=45,bm_george=40,af_heart=15")
        self.assertEqual([n for n, _ in weighted], ["am_fenrir", "bm_george", "af_heart"])
        self.assertAlmostEqual(weighted[0][1], 0.45)
        self.assertAlmostEqual(weighted[1][1], 0.40)
        self.assertAlmostEqual(weighted[2][1], 0.15)

    def test_parse_voice_spec_rejects_invalid_specs(self):
        from varrovox.tts import parse_voice_spec

        for bad in [
            "",
            "../evil",
            "bm_george,",
            ",bm_george",
            "bm_george=0,am_onyx=100",
            "bm_george=60.5,am_onyx=39.5",
            "bm_george=60=40",
            ",".join(["am_puck"] * 9),
        ]:
            with self.assertRaises(ValueError, msg=f"expected rejection for {bad!r}"):
                parse_voice_spec(bad)

    def test_load_voice_pack_computes_weighted_average(self):
        from varrovox.tts import load_voice_pack

        base = {
            "bm_george": _FakeTensor([10.0, 20.0]),
            "am_onyx": _FakeTensor([0.0, 100.0]),
            "af_heart": _FakeTensor([100.0, 0.0]),
        }

        class _FakePipe:
            def load_single_voice(self, name):
                return base[name]

        pack = load_voice_pack(_FakePipe(), "bm_george=60,am_onyx=40", "xpu")
        self.assertEqual(pack.device, "xpu")
        np.testing.assert_allclose(pack.arr, np.array([6.0, 52.0], dtype=np.float32), rtol=1e-5)

        pack3 = load_voice_pack(_FakePipe(), "bm_george=50,am_onyx=30,af_heart=20", "mps")
        self.assertEqual(pack3.device, "mps")
        np.testing.assert_allclose(pack3.arr, np.array([25.0, 40.0], dtype=np.float32), rtol=1e-5)


class TestWorkerErrorFormattingAndCacheCleanup(unittest.TestCase):
    def test_format_exception_never_returns_empty_string(self):
        self.assertEqual(worker.format_exception(AssertionError()), "AssertionError")
        self.assertEqual(worker.format_exception(MemoryError()), "MemoryError")
        self.assertEqual(worker.format_exception(RuntimeError("xpu failed")), "RuntimeError: xpu failed")
        self.assertEqual(
            worker.format_exception(RuntimeError("RuntimeError: already prefixed")),
            "RuntimeError: already prefixed",
        )
        self.assertEqual(worker.format_exception(SystemExit()), "SystemExit")
        self.assertEqual(worker.format_exception(SystemExit(2)), "SystemExit(2)")
        self.assertEqual(worker.format_exception(SystemExit("ffmpeg failed")), "ffmpeg failed")

    def test_clear_device_cache_calls_xpu_empty_cache_when_loaded(self):
        import sys
        import types
        from varrovox.tts import clear_device_cache

        fake_torch = types.SimpleNamespace(
            cuda=types.SimpleNamespace(is_available=lambda: False, empty_cache=mock.MagicMock()),
            xpu=types.SimpleNamespace(is_available=lambda: True, empty_cache=mock.MagicMock()),
            backends=types.SimpleNamespace(mps=types.SimpleNamespace(is_available=lambda: False)),
        )
        with mock.patch.dict(sys.modules, {"torch": fake_torch}):
            clear_device_cache()
        fake_torch.xpu.empty_cache.assert_called_once()
        fake_torch.cuda.empty_cache.assert_not_called()

    def test_render_clears_device_cache_even_on_chapter_failure(self):
        from varrovox.book import Book
        from varrovox import render as render_mod

        with tempfile.TemporaryDirectory() as tmp:
            book_dir = Path(tmp) / "demo"
            (book_dir / "script").mkdir(parents=True)
            (book_dir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n\n'
                '[[chapters]]\ntitle = "Ch 1"\nfile = "01-ch1.md"\n',
                encoding="utf-8",
            )
            (book_dir / "script" / "01-ch1.md").write_text("[p001-s0001] Hello.\n", encoding="utf-8")
            book = Book.load(book_dir)
            fake_tts = _FakeTTS("bm_lewis", "b", 1.0)
            fake_tts.hits = 0
            fake_tts.misses = 0

            with (
                mock.patch.object(render_mod, "render_chapter", side_effect=AssertionError()),
                mock.patch.object(render_mod, "clear_device_cache") as mock_clear,
            ):
                with self.assertRaises(AssertionError):
                    render_mod.render(book, tts=fake_tts)
                mock_clear.assert_called_once()


class TestMLXBackendSelectionAndDispatch(unittest.TestCase):
    def test_detect_device_ignores_mlx_while_detect_tts_device_selects_it(self):
        import os
        import sys
        import types
        from varrovox import mlx_kokoro, tts as tts_mod

        fake_torch = types.SimpleNamespace(
            cuda=types.SimpleNamespace(is_available=lambda: False),
            xpu=types.SimpleNamespace(is_available=lambda: False),
            backends=types.SimpleNamespace(mps=types.SimpleNamespace(is_available=lambda: True)),
        )
        with (
            mock.patch.dict(sys.modules, {"torch": fake_torch}),
            mock.patch.dict(os.environ, {"VARROVOX_DEVICE": "mlx"}, clear=False),
        ):
            self.assertEqual(tts_mod.detect_device(), "mps")
            self.assertEqual(tts_mod.detect_device("mlx"), "mps")
            self.assertEqual(tts_mod.detect_tts_device(), "mlx")
            self.assertEqual(tts_mod.detect_tts_device("cpu"), "cpu")

        with (
            mock.patch.dict(sys.modules, {"torch": fake_torch}),
            mock.patch.dict(os.environ, {"VARROVOX_DEVICE": "", "E2A_DEVICE": ""}, clear=False),
            mock.patch.object(mlx_kokoro, "is_mlx_available", return_value=True),
        ):
            self.assertEqual(tts_mod.detect_tts_device(), "mlx")

        with (
            mock.patch.dict(sys.modules, {"torch": fake_torch}),
            mock.patch.dict(os.environ, {"VARROVOX_DEVICE": "", "E2A_DEVICE": ""}, clear=False),
            mock.patch.object(mlx_kokoro, "is_mlx_available", return_value=False),
        ):
            self.assertEqual(tts_mod.detect_tts_device(), "mps")

    def test_kokoro_dispatches_to_mlx_model_and_clears_mlx_cache(self):
        import sys
        import types
        from varrovox import tts as tts_mod

        fake_model = types.SimpleNamespace(
            device="mlx",
            vocab={"a": 1},
            infer=mock.MagicMock(return_value=(np.ones(1200, dtype=np.float32) * 0.1, [1, 2, 1])),
        )
        fake_g2p = mock.MagicMock()
        with tempfile.TemporaryDirectory() as tmp:
            orig_cache = tts_mod.CACHE
            tts_mod.CACHE = Path(tmp)
            try:
                k = tts_mod.Kokoro("bf_emma", "b", speed=1.1, device="mlx", g2p_pipe=fake_g2p, model=fake_model, pack="fake-pack")
                k.synth_with_dur("a")
                tts_mod.flush_tts_cache_writes()
            finally:
                tts_mod.CACHE = orig_cache
        fake_model.infer.assert_called_once_with("a", "fake-pack", 1.1)

        fake_mx = types.SimpleNamespace(clear_cache=mock.MagicMock())
        with mock.patch.dict(sys.modules, {"mlx.core": fake_mx}):
            tts_mod.clear_device_cache()
        fake_mx.clear_cache.assert_called_once()


if __name__ == "__main__":
    unittest.main(verbosity=2)
