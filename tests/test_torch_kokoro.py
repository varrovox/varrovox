"""Offline unit tests for `varrovox.torch_kokoro` and ROCm accelerator detection."""
from __future__ import annotations

import os
import unittest
import warnings
from unittest import mock

import torch
import torch.nn as nn

from varrovox import device as device_mod
from varrovox import torch_kokoro


def _tiny_kokoro_config() -> dict:
    return {
        "istftnet": {
            "upsample_kernel_sizes": [4, 4],
            "upsample_rates": [2, 2],
            "gen_istft_hop_size": 5,
            "gen_istft_n_fft": 20,
            "resblock_dilation_sizes": [[1, 3, 5]],
            "resblock_kernel_sizes": [3],
            "upsample_initial_channel": 64,
        },
        "dim_in": 64,
        "dropout": 0.0,
        "hidden_dim": 64,
        "max_conv_dim": 64,
        "max_dur": 10,
        "multispeaker": True,
        "n_layer": 2,
        "n_mels": 20,
        "n_token": 32,
        "style_dim": 16,
        "text_encoder_kernel_size": 3,
        "plbert": {
            "hidden_size": 64,
            "num_attention_heads": 2,
            "intermediate_size": 128,
            "max_position_embeddings": 64,
            "num_hidden_layers": 1,
            "dropout": 0.0,
        },
        "vocab": {"a": 1, "b": 2, "c": 3, " ": 4},
    }


def _build_tiny_kmodel(*, style_dim: int = 128, seed: int = 99):
    """Instantiate a tiny real `kokoro.KModel` with deterministic random weights (no HF download)."""
    from kokoro.istftnet import AdainResBlk1d, Decoder
    from kokoro.model import KModel
    from kokoro.modules import CustomAlbert, ProsodyPredictor, TextEncoder
    from transformers import AlbertConfig

    torch.manual_seed(seed)
    cfg = _tiny_kokoro_config()
    cfg["style_dim"] = style_dim
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        m = KModel.__new__(KModel)
        nn.Module.__init__(m)
        m.repo_id = "test/tiny-kokoro"
        m.vocab = dict(cfg["vocab"])
        m.bert = CustomAlbert(AlbertConfig(vocab_size=cfg["n_token"], **cfg["plbert"]))
        m.context_length = m.bert.config.max_position_embeddings
        m.bert_encoder = nn.Linear(m.bert.config.hidden_size, 512)
        m.predictor = ProsodyPredictor(
            style_dim=style_dim,
            d_hid=512,
            nlayers=1,
            max_dur=cfg["max_dur"],
            dropout=0.0,
        )
        m.text_encoder = TextEncoder(
            channels=512,
            kernel_size=3,
            depth=1,
            n_symbols=cfg["n_token"],
        )
        m.decoder = Decoder(
            dim_in=512,
            style_dim=style_dim,
            dim_out=cfg["n_mels"],
            disable_complex=False,
            **cfg["istftnet"],
        )
        # Shrink Decoder's heavy 1024-channel ResBlks so offline CPU unit tests finish in < 0.5s
        m.decoder.encode = AdainResBlk1d(514, 64, style_dim)
        m.decoder.decode = nn.ModuleList([
            AdainResBlk1d(64 + 2 + 64, 64, style_dim, upsample=True),
        ])
        m.eval()
        return m


class TestTorchKokoroConfig(unittest.TestCase):
    def test_resolve_vocoder_dtype_auto_across_accelerators(self):
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("VARROVOX_TORCH_VOCODER_DTYPE", None)
            os.environ.pop("E2A_TORCH_VOCODER_DTYPE", None)

            # AMD ROCm -> FP16
            with mock.patch.object(torch.version, "hip", "7.14.0"):
                self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cuda"), torch.float16)

            # NVIDIA Volta+ (sm >= 7.0) -> FP16
            with (
                mock.patch.object(torch.version, "hip", None),
                mock.patch.object(torch.cuda, "get_device_capability", return_value=(8, 6)),
            ):
                self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cuda"), torch.float16)

            # NVIDIA Pascal (sm_61, slow 1/64 FP16) -> FP32
            with (
                mock.patch.object(torch.version, "hip", None),
                mock.patch.object(torch.cuda, "get_device_capability", return_value=(6, 1)),
            ):
                self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cuda"), torch.float32)

            # XPU, MPS, CPU -> FP32 by default
            for dev in ("xpu", "mps", "cpu"):
                self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype(dev), torch.float32)

    def test_resolve_vocoder_dtype_explicit_and_invalid(self):
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "fp16"}):
            self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cpu"), torch.float16)
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "bf16"}):
            self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cpu"), torch.bfloat16)
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "fp32"}):
            self.assertEqual(torch_kokoro.resolve_torch_vocoder_dtype("cuda"), torch.float32)
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "off"}):
            self.assertIsNone(torch_kokoro.resolve_torch_vocoder_dtype("cuda"))
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "fp8"}):
            with self.assertRaises(ValueError):
                torch_kokoro.resolve_torch_vocoder_dtype("cuda")

    def test_resolve_rocm_conv_miopen(self):
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("VARROVOX_ROCM_CONV_MIOPEN", None)
            os.environ.pop("E2A_ROCM_CONV_MIOPEN", None)

            with mock.patch.object(torch.version, "hip", "7.14.0"):
                self.assertIs(torch_kokoro.resolve_rocm_conv_miopen("cuda"), False)
                self.assertIsNone(torch_kokoro.resolve_rocm_conv_miopen("cpu"))
            with mock.patch.object(torch.version, "hip", None):
                self.assertIsNone(torch_kokoro.resolve_rocm_conv_miopen("cuda"))

        with mock.patch.dict(os.environ, {"VARROVOX_ROCM_CONV_MIOPEN": "1"}):
            self.assertIs(torch_kokoro.resolve_rocm_conv_miopen("cuda"), True)
        with mock.patch.dict(os.environ, {"VARROVOX_ROCM_CONV_MIOPEN": "off"}):
            self.assertIs(torch_kokoro.resolve_rocm_conv_miopen("cuda"), False)
        with mock.patch.dict(os.environ, {"VARROVOX_ROCM_CONV_MIOPEN": "maybe"}):
            with self.assertRaises(ValueError):
                torch_kokoro.resolve_rocm_conv_miopen("cuda")

    def test_cudnn_context_manager_restores_on_error(self):
        orig = torch.backends.cudnn.enabled
        try:
            torch.backends.cudnn.enabled = True
            with torch_kokoro._cudnn_enabled(False):
                self.assertFalse(torch.backends.cudnn.enabled)
            self.assertTrue(torch.backends.cudnn.enabled)

            with self.assertRaises(RuntimeError):
                with torch_kokoro._cudnn_enabled(False):
                    self.assertFalse(torch.backends.cudnn.enabled)
                    raise RuntimeError("boom")
            self.assertTrue(torch.backends.cudnn.enabled)

            with torch_kokoro._cudnn_enabled(None):
                self.assertTrue(torch.backends.cudnn.enabled)
        finally:
            torch.backends.cudnn.enabled = orig

    def test_rocm_fatal_accelerator_error_markers(self):
        self.assertTrue(device_mod.is_fatal_accelerator_error("CUDA error: hipErrorInvalidImage"))
        self.assertTrue(device_mod.is_fatal_accelerator_error("HIP error: invalid device function"))
        self.assertTrue(device_mod.is_fatal_accelerator_error("MIOpen(HIP): Error executing kernel"))


class TestTorchKokoroParity(unittest.TestCase):
    def test_noop_on_non_kmodel_test_double(self):
        class FakeModel:
            vocab = {"a": 1}
            device = "cpu"

        fake = FakeModel()
        out = torch_kokoro.optimize_torch_kokoro(fake, device="cpu")
        self.assertIs(out, fake)
        self.assertFalse(getattr(fake, "_varrovox_torch_optimized", False))

    def test_off_env_skips_patching(self):
        model = _build_tiny_kmodel()
        with mock.patch.dict(os.environ, {"VARROVOX_TORCH_VOCODER_DTYPE": "off"}):
            torch_kokoro.optimize_torch_kokoro(model, device="cpu")
        self.assertNotIn("forward_with_tokens", model.__dict__)
        self.assertFalse(getattr(model, "_varrovox_torch_optimized", False))

    def test_weight_norm_folding_and_idempotence(self):
        opt_model = _build_tiny_kmodel(seed=1234)

        has_wn_before = any(hasattr(m, "weight_g") for m in opt_model.modules())
        self.assertTrue(has_wn_before)

        torch_kokoro.optimize_torch_kokoro(opt_model, device="cpu", vocoder_dtype=torch.float32, conv_cudnn=None)
        self.assertTrue(getattr(opt_model, "_varrovox_torch_optimized", False))

        # Idempotent on repeat call
        fwd_after_first = opt_model.forward_with_tokens
        torch_kokoro.optimize_torch_kokoro(opt_model, device="cpu", vocoder_dtype=torch.float32, conv_cudnn=None)
        self.assertIs(opt_model.forward_with_tokens, fwd_after_first)

        # All weight_norm hooks folded permanently
        has_wn_after = any(hasattr(m, "weight_g") for m in opt_model.modules())
        self.assertFalse(has_wn_after)

    def test_exact_forward_parity_with_real_style_dim(self):
        m = _build_tiny_kmodel(style_dim=128, seed=99)
        opt = _build_tiny_kmodel(style_dim=128, seed=99)
        opt.load_state_dict(m.state_dict())
        torch_kokoro.optimize_torch_kokoro(opt, device="cpu", vocoder_dtype=torch.float32, conv_cudnn=None)

        input_ids = torch.LongTensor([[0, 1, 2, 4, 3, 1, 2, 0]])
        ref_s = torch.randn(1, 256)

        with torch.inference_mode():
            torch.manual_seed(777)
            ref_audio, ref_dur = m.forward_with_tokens(input_ids, ref_s, speed=1.0)

            with (
                mock.patch.object(
                    nn.utils.rnn,
                    "pack_padded_sequence",
                    side_effect=AssertionError("pack_padded_sequence should not run on B=1"),
                ),
                mock.patch.object(
                    torch,
                    "rsqrt",
                    side_effect=AssertionError("torch.rsqrt should not run inside AdainResBlk1d"),
                ),
            ):
                torch.manual_seed(777)
                opt_audio, opt_dur = opt.forward_with_tokens(input_ids, ref_s, speed=1.0)

        self.assertEqual(ref_dur.tolist(), opt_dur.tolist())
        self.assertEqual(tuple(ref_audio.shape), tuple(opt_audio.shape))
        self.assertTrue(
            torch.allclose(ref_audio, opt_audio, atol=1e-4, rtol=1e-4),
            f"max abs diff={(ref_audio - opt_audio).abs().max().item()}",
        )


if __name__ == "__main__":
    unittest.main()
