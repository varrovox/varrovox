"""Fast unit tests for ModelPool, worker NDJSON stdio dispatch, voice blending, and device selection."""
from __future__ import annotations

import contextlib
import io
import json
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

import numpy as np
import soundfile as sf

from varrovox import device as device_mod
from varrovox import mlx_kokoro, render as render_mod, runtime, tts as tts_mod, worker
from varrovox.book import Book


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


class _FakeTTS:
    def __init__(self, voice: str = "am_michael", lang: str = "a", speed: float = 1.0):
        self.voice = voice
        self.lang = lang
        self.speed = speed
        self.phonemized_texts: list[str] = []

    def phonemize(self, text: str):
        self.phonemized_texts.append(text)
        if not any(ch.isalnum() for ch in text):
            return [], []
        return [], [(text, "tˈɛst")]

    def synth(self, ps: str):
        return np.full(2400, 0.1, dtype=np.float32)


def _make_fake_kokoro_backend():
    """Create a pure-Python fake `kokoro` module recording model/G2P/voice loads."""
    state = {
        "g2p_langs": [],
        "model_loads": 0,
        "voice_loads": [],
        "phonemized_texts": [],
    }

    class _FakeG2PPipe:
        def __init__(self, lang_code: str, repo_id: str = "", model: bool = False):
            self.lang_code = lang_code
            state["g2p_langs"].append(lang_code)

        def g2p(self, text: str):
            state["phonemized_texts"].append(text)
            return text, [text]

        def en_tokenize(self, tokens):
            text = "".join(tokens)
            if not any(ch.isalnum() for ch in text):
                return []
            return [(text, "tˈɛst", [])]

        def load_single_voice(self, name: str):
            state["voice_loads"].append(name)
            seed = float(sum(ord(c) for c in name) % 50 + 1)
            return _FakeTensor([seed, seed * 2.0])

    class _FakeKModel:
        def __init__(self, repo_id: str = ""):
            state["model_loads"] += 1
            self.device = "cpu"
            self.vocab = {c: i for i, c in enumerate(" tˈɛst")}

        def to(self, device: str):
            self.device = device
            return self

        def eval(self):
            return self

    fake_mod = types.SimpleNamespace(KPipeline=_FakeG2PPipe, KModel=_FakeKModel)
    return fake_mod, state


class TestModelPoolAndWorkerStdio(unittest.TestCase):
    def test_pool_reuses_g2p_model_and_voice_packs_and_releases_cleanly(self):
        fake_kokoro, state = _make_fake_kokoro_backend()
        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(sys.modules, {"kokoro": fake_kokoro}):
            pool = runtime.ModelPool(device="cpu", cache_root=Path(tmp))

            tts1 = pool.acquire_tts("bm_george", "b", speed=1.0, need_model=True)
            tts2 = pool.acquire_tts("bm_george", "b", speed=1.1, need_model=True)
            tts3 = pool.acquire_tts("am_onyx", "b", speed=1.0, need_model=True)
            tts_us = pool.acquire_tts("am_onyx", "a", speed=1.0, need_model=True)

            self.assertEqual(state["model_loads"], 1)
            self.assertEqual(state["voice_loads"], ["bm_george", "am_onyx"])
            self.assertEqual(state["g2p_langs"], ["b", "a"])
            self.assertIs(tts1.model, tts2.model)
            self.assertIs(tts2.model, tts3.model)
            self.assertIs(tts3.model, tts_us.model)
            self.assertIs(tts1.pack, tts2.pack)
            self.assertIsNot(tts1.pack, tts3.pack)
            self.assertEqual(tts2.speed, 1.1)

            pool.release_tts()
            tts4 = pool.acquire_tts("bm_george", "b", speed=1.0, need_model=True)
            self.assertEqual(state["model_loads"], 2)
            self.assertIsNot(tts4.model, tts1.model)

            with self.assertRaises(ValueError):
                pool.acquire_tts("../evil", "b", speed=1.0)
            with self.assertRaises(ValueError):
                pool.acquire_tts("bm_george", "b", speed=0.1)

    def test_render_say_validates_inputs_applies_override_and_writes_wav(self):
        with tempfile.TemporaryDirectory() as tmp:
            book_dir = Path(tmp) / "demo"
            (book_dir / "out").mkdir(parents=True)
            (book_dir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n',
                encoding="utf-8",
            )
            book = Book.load(book_dir)
            fake_tts = _FakeTTS("am_michael", "a", 1.15)
            out_wav = book_dir / "out" / "preview.wav"

            with self.assertRaises(ValueError):
                render_mod.say(book, "Hello", voice="../evil", tts=fake_tts)
            with self.assertRaises(ValueError):
                render_mod.say(book, "Hello", speed=-1.0, tts=fake_tts)
            with self.assertRaises(ValueError):
                render_mod.say(book, "---", raw=True, tts=fake_tts)

            fake_tts.phonemized_texts.clear()
            res = render_mod.say(
                book,
                "Testing *italic* voice preview.",
                raw=True,
                voice="am_michael",
                lang="a",
                speed=1.15,
                out_path=out_wav,
                tts=fake_tts,
            )
            self.assertEqual(fake_tts.phonemized_texts, ["Testing italic voice preview."])
            self.assertEqual(res["duration_ms"], 100)
            samples, sr = sf.read(out_wav, dtype="float32")
            self.assertEqual(sr, tts_mod.SR)
            self.assertEqual(len(samples), 2400)

            res_blend = render_mod.say(
                book,
                "Testing blended voice preview.",
                raw=True,
                voice="bm_george=60,am_onyx=40",
                lang="b",
                speed=1.0,
                out_path=out_wav,
                tts=fake_tts,
            )
            self.assertEqual(res_blend["duration_ms"], 100)

            fake_tts.phonemized_texts.clear()
            res_ov = render_mod.say(
                book,
                "Jack Nicklaus putted.",
                override={"word": "Nicklaus", "ipa": {"b": "ˈnɪkləs"}},
                out_path=book_dir / "out" / "ov.wav",
                tts=fake_tts,
            )
            self.assertEqual(res_ov["duration_ms"], 100)
            self.assertIn("[Nicklaus](/nˈɪkləs/)", fake_tts.phonemized_texts[0])

    def test_worker_stdio_ndjson_protocol_say_ping_error_sync_and_shutdown(self):
        fake_kokoro, state = _make_fake_kokoro_backend()
        fail_next = {"flag": False}

        class _FakeMLXModel:
            def __init__(self, repo_id: str = ""):
                self.device = "mlx"
                self.vocab = {c: i for i, c in enumerate(" tˈɛst")}

            def infer(self, ps: str, pack, speed: float):
                if fail_next["flag"]:
                    raise RuntimeError("synth boom")
                return np.full(2400, 0.1, dtype=np.float32), [1] * (len(ps) + 2)

        def _fake_load_mlx_pack(_pipe, voice: str):
            return f"mlx-pack:{voice}"

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            books_dir = root / "books"
            book_dir = books_dir / "demo"
            (book_dir / "out").mkdir(parents=True)
            (book_dir / "book.toml").write_text(
                'title = "Demo"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n',
                encoding="utf-8",
            )
            out_wav = book_dir / "out" / "preview.wav"
            blend_wav = book_dir / "out" / "blend.wav"

            requests = [
                {"id": 1, "cmd": "ping"},
                {"id": 2, "cmd": "say", "book": "demo", "text": "Hello", "voice": "../evil"},
                {"id": 3, "cmd": "say", "book": "demo", "text": "---", "raw": True},
                {
                    "id": 4,
                    "cmd": "say",
                    "book": "demo",
                    "text": "Testing *italic* voice preview.",
                    "voice": "am_michael",
                    "lang": "a",
                    "speed": 1.15,
                    "raw": True,
                    "out": str(out_wav),
                },
                {"id": 5, "cmd": "ping"},
                {
                    "id": 6,
                    "cmd": "say",
                    "book": "demo",
                    "text": "Blended preview.",
                    "voice": "bm_george=60,am_onyx=40",
                    "lang": "b",
                    "speed": 1.0,
                    "raw": True,
                    "out": str(blend_wav),
                },
                {"id": 7, "cmd": "not_a_real_command"},
                {"id": 8, "cmd": "shutdown"},
                {"id": 9, "cmd": "ping"},
            ]
            in_stream = io.StringIO("\n".join(json.dumps(r) for r in requests) + "\n")
            out_stream = io.StringIO()

            with (
                mock.patch.dict(sys.modules, {"kokoro": fake_kokoro}),
                mock.patch.object(mlx_kokoro, "MLXKokoroModel", _FakeMLXModel),
                mock.patch.object(mlx_kokoro, "load_mlx_voice_pack", side_effect=_fake_load_mlx_pack),
            ):
                pool = runtime.ModelPool(device="mlx", cache_root=root / "cache")
                with contextlib.redirect_stderr(io.StringIO()):
                    worker.serve_stdio(in_stream, out_stream, pool=pool, books_dir=books_dir)
                tts_mod.flush_tts_cache_writes()

                # Verify synthesis failure still retains loaded model in pool across worker calls
                pool.release_tts()
                fail_next["flag"] = True
                err_in = io.StringIO(
                    json.dumps({"id": 10, "cmd": "say", "book": "demo", "text": "Fail once", "raw": True, "out": str(root / "err.wav")}) + "\n"
                    + json.dumps({"id": 11, "cmd": "ping"}) + "\n"
                )
                err_out = io.StringIO()
                with contextlib.redirect_stderr(io.StringIO()):
                    worker.serve_stdio(err_in, err_out, pool=pool, books_dir=books_dir)

            msgs = [json.loads(line) for line in out_stream.getvalue().splitlines()]
            self.assertEqual(msgs[0]["type"], "ready")
            self.assertEqual(msgs[0]["books_dir"], str(books_dir))

            by_id = {m["id"]: m for m in msgs[1:]}
            self.assertEqual(by_id[1]["ok"], True)
            self.assertFalse(by_id[1]["data"]["model_loaded"])
            self.assertFalse(by_id[2]["ok"])
            self.assertIn("Invalid voice", by_id[2]["error"])
            self.assertFalse(by_id[3]["ok"])
            self.assertTrue(by_id[4]["ok"])
            self.assertEqual(by_id[4]["data"]["duration_ms"], 100)
            self.assertTrue(out_wav.exists())
            samples, sr = sf.read(out_wav, dtype="float32")
            self.assertEqual((sr, len(samples)), (tts_mod.SR, 2400))
            self.assertIn("Testing italic voice preview.", state["phonemized_texts"])
            self.assertTrue(by_id[5]["data"]["model_loaded"])
            self.assertTrue(by_id[6]["ok"])
            self.assertTrue(blend_wav.exists())
            self.assertFalse(by_id[7]["ok"])
            self.assertTrue(by_id[8]["ok"])
            self.assertEqual(by_id[8]["data"], {"bye": True})
            self.assertNotIn(9, by_id)

            err_msgs = [json.loads(line) for line in err_out.getvalue().splitlines()][1:]
            err_by_id = {m["id"]: m for m in err_msgs}
            self.assertFalse(err_by_id[10]["ok"])
            self.assertIn("synth boom", err_by_id[10]["error"])
            self.assertTrue(err_by_id[11]["data"]["model_loaded"])


class TestVoiceBlending(unittest.TestCase):
    def test_parse_voice_spec_single_equal_and_weighted(self):
        self.assertEqual(device_mod.parse_voice_spec("am_puck"), [("am_puck", 1.0)])
        self.assertEqual(
            device_mod.parse_voice_spec("bm_george,am_fenrir"),
            [("bm_george", 0.5), ("am_fenrir", 0.5)],
        )
        weighted = device_mod.parse_voice_spec("am_fenrir=45,bm_george=40,af_heart=15")
        self.assertEqual([n for n, _ in weighted], ["am_fenrir", "bm_george", "af_heart"])
        self.assertAlmostEqual(weighted[0][1], 0.45)
        self.assertAlmostEqual(weighted[1][1], 0.40)
        self.assertAlmostEqual(weighted[2][1], 0.15)

    def test_parse_voice_spec_rejects_invalid_specs(self):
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
                device_mod.parse_voice_spec(bad)

    def test_load_voice_pack_computes_weighted_average(self):
        base = {
            "bm_george": _FakeTensor([10.0, 20.0]),
            "am_onyx": _FakeTensor([0.0, 100.0]),
            "af_heart": _FakeTensor([100.0, 0.0]),
        }

        class _FakePipe:
            def load_single_voice(self, name):
                return base[name]

        pack = tts_mod.load_voice_pack(_FakePipe(), "bm_george=60,am_onyx=40", "xpu")
        self.assertEqual(pack.device, "xpu")
        np.testing.assert_allclose(pack.arr, np.array([6.0, 52.0], dtype=np.float32), rtol=1e-5)

        pack3 = tts_mod.load_voice_pack(_FakePipe(), "bm_george=50,am_onyx=30,af_heart=20", "mps")
        self.assertEqual(pack3.device, "mps")
        np.testing.assert_allclose(pack3.arr, np.array([25.0, 40.0], dtype=np.float32), rtol=1e-5)


class TestDeviceAndErrorFormatting(unittest.TestCase):
    def test_format_exception_never_returns_empty_string(self):
        self.assertEqual(device_mod.format_exception(AssertionError()), "AssertionError")
        self.assertEqual(device_mod.format_exception(MemoryError()), "MemoryError")
        self.assertEqual(device_mod.format_exception(RuntimeError("xpu failed")), "RuntimeError: xpu failed")
        self.assertEqual(
            device_mod.format_exception(RuntimeError("RuntimeError: already prefixed")),
            "RuntimeError: already prefixed",
        )
        self.assertEqual(device_mod.format_exception(SystemExit()), "SystemExit")
        self.assertEqual(device_mod.format_exception(SystemExit(2)), "SystemExit(2)")
        self.assertEqual(device_mod.format_exception(SystemExit("ffmpeg failed")), "ffmpeg failed")

    def test_detect_device_ignores_mlx_while_detect_tts_device_selects_it(self):
        fake_torch = types.SimpleNamespace(
            cuda=types.SimpleNamespace(is_available=lambda: False),
            xpu=types.SimpleNamespace(is_available=lambda: False),
            backends=types.SimpleNamespace(mps=types.SimpleNamespace(is_available=lambda: True)),
        )
        with (
            mock.patch.dict(sys.modules, {"torch": fake_torch}),
            mock.patch.dict(os.environ, {"VARROVOX_DEVICE": "mlx"}, clear=False),
        ):
            self.assertEqual(device_mod.detect_device(), "mps")
            self.assertEqual(device_mod.detect_device("mlx"), "mps")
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

    def test_clear_device_cache_is_safe_when_backends_missing_or_failing(self):
        def _boom():
            raise RuntimeError("driver busy")

        failing_torch = types.SimpleNamespace(
            cuda=types.SimpleNamespace(is_available=lambda: True, empty_cache=_boom),
        )
        failing_mx = types.SimpleNamespace(clear_cache=_boom)

        # Must swallow backend cache-clear failures cleanly and handle unloaded modules
        with mock.patch.dict(sys.modules, {"torch": failing_torch, "mlx.core": failing_mx}):
            device_mod.clear_device_cache(collect=False)

        with mock.patch.dict(sys.modules, {"torch": None, "mlx.core": None}):
            device_mod.clear_device_cache(collect=False)

    def test_kokoro_mlx_synthesis_returns_audio_and_reuses_disk_cache(self):
        infer_inputs: list[tuple[str, object, float]] = []

        class _FakeMLXModel:
            device = "mlx"
            vocab = {"a": 1}

            def infer(self, ps: str, pack, speed: float):
                infer_inputs.append((ps, pack, speed))
                return np.full(1200, 0.1, dtype=np.float32), [1, 2, 1]

        with tempfile.TemporaryDirectory() as tmp:
            cache_root = Path(tmp)
            k1 = tts_mod.Kokoro(
                "bf_emma",
                "b",
                speed=1.1,
                device="mlx",
                g2p_pipe=object(),
                model=_FakeMLXModel(),
                pack="fake-pack",
                cache_root=cache_root,
            )
            audio1, dur1 = k1.synth_with_dur("a")
            tts_mod.flush_tts_cache_writes()

            self.assertEqual(infer_inputs, [("a", "fake-pack", 1.1)])
            self.assertEqual(len(audio1), 1200)
            self.assertEqual(dur1, [1, 2, 1])

            # Fresh instance with the same cache_root reads audio + pred_dur from disk without re-inferring
            k2 = tts_mod.Kokoro(
                "bf_emma",
                "b",
                speed=1.1,
                device="mlx",
                g2p_pipe=object(),
                model=_FakeMLXModel(),
                pack="fake-pack",
                cache_root=cache_root,
            )
            audio2, dur2 = k2.synth_with_dur("a")
            self.assertEqual(len(infer_inputs), 1)
            self.assertEqual(k2.hits, 1)
            self.assertEqual(dur2, [1, 2, 1])
            np.testing.assert_allclose(audio2, audio1, atol=1e-3)


if __name__ == "__main__":
    unittest.main(verbosity=2)
