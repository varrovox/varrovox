"""Optimized Apple Silicon MLX backend for Kokoro-82M TTS.

Accelerates Kokoro-82M to ~65x real time on Apple M4 Pro (~2x faster than PyTorch MPS
and ~2.5x faster than stock `mlx-audio`) while preserving bit-exact `pred_dur` sentence
alignment and FP32-equivalent audio fidelity (`mel_corr ~= 0.9974` vs PyTorch FP32):

1. Fused Metal BiLSTM kernel (`mx.fast.metal_kernel`) executing forward and backward
   directions in parallel on 2 threadgroups (clamped sigmoid/tanh for NaN-free Apple GPU
   execution even when LSTM cell states exceed 44).
2. Hybrid precision: FP32 frontend (`ALBERT` + `DurationEncoder` + `ProsodyPredictor` +
   `TextEncoder` + `SineGen` + `STFT/ISTFT`) paired with an FP16 ISTFTNet vocoder
   (`Decoder` + `Generator` Conv1d blocks). Configurable via `VARROVOX_MLX_VOCODER_DTYPE`.
3. One-time weight-norm folding for all `ConvWeighted` layers and fast `mx.fast.layer_norm`
   for `AdaIN1d`.
4. Exact polyphase GEMM replacement for `Generator.ups` (`ConvTranspose1d` with
   `kernel_size == 2 * stride`) and vectorized gather alignment (eliminating the dense
   `pred_aln_trg` alignment matrix and per-phoneme Python loops).

Loads weights directly from the standard `hexgrad/Kokoro-82M` snapshot (`config.json` +
`kokoro-v1_0.pth`) so no second HuggingFace model download is required.
"""
from __future__ import annotations

import json
import math
import sys
import time
from pathlib import Path
from typing import Callable

import numpy as np

from .book import env_get
from .device import KOKORO_REPO, hf_download_cached, parse_voice_spec

_MLX_AVAILABLE: bool | None = None
_BILSTM_KERNEL = None
_FAST_MODULE_CLASSES: tuple | None = None

# Default MLX Metal buffer recycling cache ceiling (MiB). Kokoro-82M chunks have variable
# phoneme/frame lengths (`sum(pred_dur)`), so leaving MLX's cache at its ~75%-of-RAM default
# causes dead unrecycled buffers to accumulate into multi-GB swap pressure on desktop Macs.
DEFAULT_MLX_CACHE_LIMIT_MB = 256

# Fused 1024-thread Metal BiLSTM kernel for Kokoro's hidden_size=256 BiLSTMs.
# Grid: (1024, 2, B) -> tg.y=0 runs forward (0..T-1), tg.y=1 runs backward (T-1..0) in parallel.
# Pre-projected input x_proj has shape (B, T, 2 * 4 * H) = (B, T, 2048);
# Wh has shape (2, H, 4 * H) laid out for 100% coalesced SIMD reads across tid=0..1023.
# Clamping tanh/sigmoid inputs prevents Metal GPU NaN when cell states exceed ~44.
_BILSTM_H256_SOURCE = r"""
    constexpr uint H = 256;
    uint tid = thread_position_in_threadgroup.x;
    uint k = tid & 255;
    uint dir = threadgroup_position_in_grid.y;
    uint b = threadgroup_position_in_grid.z;
    uint T = x_proj_shape[1];

    threadgroup float h_shared[H];
    threadgroup float gates[4 * H];
    if (tid < H) h_shared[tid] = 0.0f;
    threadgroup_barrier(mem_flags::mem_threadgroup);

    float c_val = 0.0f;
    const device T_W* wh_base = Wh + dir * (H * 4 * H) + tid;

    for (uint step = 0; step < T; ++step) {
        uint t = (dir == 0) ? step : (T - 1 - step);
        uint xp_off = ((b * T + t) * 2 + dir) * (4 * H);
        float acc = float(x_proj[xp_off + tid]);

        if (step > 0) {
            for (uint j = 0; j < H; j += 4) {
                const device T_W* w0 = wh_base + j * (4 * H);
                acc += h_shared[j]     * float(w0[0])
                     + h_shared[j + 1] * float(w0[4 * H])
                     + h_shared[j + 2] * float(w0[8 * H])
                     + h_shared[j + 3] * float(w0[12 * H]);
            }
        }
        gates[tid] = acc;
        threadgroup_barrier(mem_flags::mem_threadgroup);

        if (tid < H) {
            float g0 = metal::clamp(gates[0 * H + k], -40.0f, 40.0f);
            float g1 = metal::clamp(gates[1 * H + k], -40.0f, 40.0f);
            float g2 = metal::clamp(gates[2 * H + k], -15.0f, 15.0f);
            float g3 = metal::clamp(gates[3 * H + k], -40.0f, 40.0f);
            float gi = 1.0f / (1.0f + metal::exp(-g0));
            float gf = 1.0f / (1.0f + metal::exp(-g1));
            float gg = metal::tanh(g2);
            float go = 1.0f / (1.0f + metal::exp(-g3));
            c_val = gf * c_val + gi * gg;
            float h_val = go * metal::tanh(metal::clamp(c_val, -15.0f, 15.0f));
            h_shared[k] = h_val;
            out[((b * T + t) * 2 + dir) * H + k] = T_W(h_val);
        }
        threadgroup_barrier(mem_flags::mem_threadgroup);
    }
"""


def is_mlx_available() -> bool:
    """Return True on Apple Silicon macOS when MLX Metal and `mlx-audio` Kokoro are usable."""
    global _MLX_AVAILABLE
    if _MLX_AVAILABLE is not None:
        return _MLX_AVAILABLE
    if sys.platform != "darwin":
        _MLX_AVAILABLE = False
        return False
    try:
        import mlx.core as mx
        import mlx_audio.tts.models.kokoro.kokoro  # noqa: F401

        metal_ok = bool(mx.metal.is_available()) if hasattr(mx, "metal") else False
        _MLX_AVAILABLE = metal_ok
    except Exception:
        _MLX_AVAILABLE = False
    return _MLX_AVAILABLE


def _get_bilstm_kernel():
    global _BILSTM_KERNEL
    if _BILSTM_KERNEL is None:
        import mlx.core as mx

        _BILSTM_KERNEL = mx.fast.metal_kernel(
            name="varrovox_kokoro_bilstm_h256",
            input_names=["x_proj", "Wh"],
            output_names=["out"],
            source=_BILSTM_H256_SOURCE,
        )
    return _BILSTM_KERNEL


def configure_mlx_memory_limits() -> int | None:
    """Cap MLX's Metal buffer cache so variable-length chunks don't balloon into swap.

    Controlled by `VARROVOX_MLX_CACHE_LIMIT_MB` (default: 256 MiB; set to `unlimited`
    or `none` to leave MLX's system default untouched, or `0` to disable buffer caching).
    Returns the configured byte limit, or `None` if left uncapped / unavailable.
    """
    raw = env_get("MLX_CACHE_LIMIT_MB", str(DEFAULT_MLX_CACHE_LIMIT_MB)).strip().lower()
    if raw in ("unlimited", "none", "off", "-1"):
        return None
    try:
        mb = float(raw)
    except ValueError:
        mb = float(DEFAULT_MLX_CACHE_LIMIT_MB)
    if not math.isfinite(mb) or mb < 0:
        return None
    limit_bytes = int(round(mb * 1024 * 1024))
    try:
        import mlx.core as mx

        if hasattr(mx, "set_cache_limit"):
            mx.set_cache_limit(limit_bytes)
        elif hasattr(mx, "metal") and hasattr(mx.metal, "set_cache_limit"):
            mx.metal.set_cache_limit(limit_bytes)
        else:
            return None
        return limit_bytes
    except Exception:
        return None


def _resolve_vocoder_dtype():
    import mlx.core as mx

    raw = env_get("MLX_VOCODER_DTYPE", "fp16").strip().lower()
    if raw in ("fp16", "float16", "f16", "half"):
        return mx.float16
    if raw in ("bf16", "bfloat16"):
        return mx.bfloat16
    if raw in ("fp32", "float32", "f32"):
        return mx.float32
    raise ValueError(f"Unsupported VARROVOX_MLX_VOCODER_DTYPE={raw!r} (expected fp16, bf16, or fp32)")


def load_mlx_voice_pack(pipe, voice: str):
    """Load a Kokoro voice tensor or weighted blend from `pipe` as an FP32 `mx.array`."""
    import mlx.core as mx

    parts = parse_voice_spec(voice)
    loader = getattr(pipe, "load_single_voice", None) or pipe.load_voice
    blended: np.ndarray | None = None
    for name, weight in parts:
        raw = loader(name)
        if hasattr(raw, "detach"):
            arr = raw.detach().cpu().numpy().astype(np.float32, copy=False)
        else:
            arr = np.asarray(raw, dtype=np.float32)
        scaled = arr * float(weight)
        blended = scaled if blended is None else (blended + scaled)
    assert blended is not None
    pack = mx.array(blended, dtype=mx.float32)
    mx.eval(pack)
    return pack


class _FastPolyphaseUpsample:
    """Exact polyphase GEMM replacement for ConvTranspose1d when kernel_size == 2 * stride."""

    def __init__(self, orig, dt):
        import mlx.core as mx
        from mlx_audio.tts.models.kokoro.istftnet import weight_norm

        w = weight_norm(orig.weight_v.astype(mx.float32), orig.weight_g.astype(mx.float32), dim=0).astype(dt)
        w_t = w.T  # (C_out, K, C_in)
        self.c_out, self.k, self.c_in = w_t.shape
        self.stride = int(orig.stride)
        self.padding = int(orig.padding)
        if self.k != 2 * self.stride:
            raise ValueError(f"Expected k == 2 * stride, got k={self.k}, stride={self.stride}")
        self.W_mat = w_t.transpose(2, 1, 0).reshape(self.c_in, self.k * self.c_out)
        self.bias = orig.bias.astype(dt).reshape(1, 1, -1) if orig.bias is not None else None
        mx.eval(self.W_mat)
        if self.bias is not None:
            mx.eval(self.bias)

    def __call__(self, x_nlc):
        import mlx.core as mx

        if x_nlc.dtype != self.W_mat.dtype:
            x_nlc = x_nlc.astype(self.W_mat.dtype)
        B, L, _ = x_nlc.shape
        s = self.stride
        p = self.padding
        y = (x_nlc @ self.W_mat).reshape(B, L, 2, s, self.c_out)
        a = y[:, :, 0, :, :]
        bp = y[:, :, 1, :, :]
        mid = a[:, 1:, :, :] + bp[:, :-1, :, :]
        full = mx.concatenate([a[:, :1, :, :], mid, bp[:, -1:, :, :]], axis=1)
        full = full.reshape(B, (L + 1) * s, self.c_out)
        out = full[:, p : (L + 1) * s - p, :]
        return out + self.bias if self.bias is not None else out


def _get_fast_module_classes():
    """Build and cache MLX replacement subclasses once (keeps import safe when `mlx` isn't installed)."""
    global _FAST_MODULE_CLASSES
    if _FAST_MODULE_CLASSES is not None:
        return _FAST_MODULE_CLASSES

    import mlx.core as mx
    import mlx.nn as nn
    from mlx_audio.tts.models.kokoro.istftnet import AdaIN1d, ConvWeighted, weight_norm
    from mlx_audio.tts.models.kokoro.modules import LSTM

    kernel = _get_bilstm_kernel()

    class _FastBiLSTM(nn.Module):
        def __init__(self, orig: LSTM, dt):
            super().__init__()
            self.hidden_size = orig.hidden_size
            self._dt = dt
            self.Wx_both_T = mx.concatenate([orig.Wx_forward, orig.Wx_backward], axis=0).T.astype(dt)
            if orig.bias_ih_forward is not None and orig.bias_hh_forward is not None:
                b_f = orig.bias_ih_forward + orig.bias_hh_forward
                b_b = orig.bias_ih_backward + orig.bias_hh_backward
                self.b_both = mx.concatenate([b_f, b_b], axis=0).astype(dt)
            else:
                self.b_both = None
            self.Wh_both = mx.stack([orig.Wh_forward.T, orig.Wh_backward.T], axis=0).astype(dt)
            mx.eval(self.Wx_both_T, self.Wh_both)
            if self.b_both is not None:
                mx.eval(self.b_both)

        def __call__(self, x, *args, **kwargs):
            if x.ndim == 2:
                x = mx.expand_dims(x, axis=0)
            if x.dtype != self._dt:
                x = x.astype(self._dt)
            B, T, _ = x.shape
            if T == 0:
                return mx.zeros((B, 0, 2 * self.hidden_size), dtype=self._dt), None
            xp = mx.addmm(self.b_both, x, self.Wx_both_T) if self.b_both is not None else (x @ self.Wx_both_T)
            out = kernel(
                inputs=[xp, self.Wh_both],
                template=[("T_W", self._dt)],
                grid=(1024, 2, B),
                threadgroup=(1024, 1, 1),
                output_shapes=[(B, T, 2 * self.hidden_size)],
                output_dtypes=[self._dt],
            )[0]
            return out, None

    class _FoldedConvWeighted(ConvWeighted):
        def __init__(self, orig: ConvWeighted, dt):
            nn.Module.__init__(self)
            self.stride = orig.stride
            self.padding = orig.padding
            self.dilation = orig.dilation
            self.groups = orig.groups
            w = weight_norm(orig.weight_v.astype(mx.float32), orig.weight_g.astype(mx.float32), dim=0).astype(dt)
            self.w = w
            self.w_T = w.T if w.ndim == 3 else w
            self.b = orig.bias.astype(dt).reshape(1, 1, -1) if orig.bias is not None else None
            mx.eval(self.w, self.w_T)
            if self.b is not None:
                mx.eval(self.b)

        def __call__(self, x, conv):
            if x.dtype != self.w.dtype:
                x = x.astype(self.w.dtype)
            w_use = self.w if (x.shape[-1] == self.w.shape[-1] or self.groups > 1) else self.w_T
            y = conv(
                x,
                w_use,
                stride=self.stride,
                padding=self.padding,
                dilation=self.dilation,
                groups=self.groups,
            )
            return y + self.b if self.b is not None else y

    class _FastAdaIN1d(AdaIN1d):
        def __init__(self, orig: AdaIN1d, dt):
            nn.Module.__init__(self)
            self.norm = orig.norm
            self.fc = orig.fc
            self.fc.weight = self.fc.weight.astype(dt)
            if self.fc.bias is not None:
                self.fc.bias = self.fc.bias.astype(dt)
            self._c = int(orig.norm.num_features)
            self._eps = float(orig.norm.eps)

        def __call__(self, x, s):
            h = mx.expand_dims(self.fc(s), axis=2)
            gamma = h[:, : self._c, :]
            beta = h[:, self._c :, :]
            xn = mx.fast.layer_norm(x, None, None, self._eps)
            return (1 + gamma) * xn + beta

    _FAST_MODULE_CLASSES = (_FastBiLSTM, _FoldedConvWeighted, _FastAdaIN1d, LSTM, ConvWeighted, AdaIN1d)
    return _FAST_MODULE_CLASSES


def _patch_and_cast(obj, dt, skip_names=()):
    import mlx.core as mx
    import mlx.nn as nn

    FastBiLSTM, FoldedConvWeighted, FastAdaIN1d, LSTM, ConvWeighted, AdaIN1d = _get_fast_module_classes()
    if isinstance(obj, (FastBiLSTM, FoldedConvWeighted, FastAdaIN1d)):
        return None
    if isinstance(obj, list):
        new_items = []
        changed = False
        for item in obj:
            if isinstance(item, LSTM) and item.hidden_size == 256:
                new_items.append(FastBiLSTM(item, dt))
                changed = True
            elif isinstance(item, ConvWeighted):
                new_items.append(FoldedConvWeighted(item, dt))
                changed = True
            elif isinstance(item, AdaIN1d):
                new_items.append(FastAdaIN1d(item, dt))
                changed = True
            elif isinstance(item, (nn.Module, list)):
                res = _patch_and_cast(item, dt)
                new_items.append(res if res is not None else item)
                if res is not None:
                    changed = True
            elif isinstance(item, mx.array) and mx.issubdtype(item.dtype, mx.floating):
                new_items.append(item.astype(dt))
                changed = True
            else:
                new_items.append(item)
        return new_items if changed else None

    if not isinstance(obj, nn.Module):
        return None

    for k, v in list(obj.items()):
        if k in skip_names:
            continue
        if isinstance(v, LSTM) and v.hidden_size == 256:
            obj[k] = FastBiLSTM(v, dt)
        elif isinstance(v, ConvWeighted):
            obj[k] = FoldedConvWeighted(v, dt)
        elif isinstance(v, AdaIN1d):
            obj[k] = FastAdaIN1d(v, dt)
        elif isinstance(v, nn.Module):
            _patch_and_cast(v, dt)
        elif isinstance(v, list):
            patched = _patch_and_cast(v, dt)
            if patched is not None:
                obj[k] = patched
        elif isinstance(v, mx.array) and mx.issubdtype(v.dtype, mx.floating):
            obj[k] = v.astype(dt)
    return None


class MLXKokoroModel:
    """Optimized hybrid FP32-frontend / FP16-vocoder Kokoro-82M wrapper on Apple MLX."""

    device = "mlx"
    _supports_stage_pacing = True

    def __init__(self, repo_id: str = KOKORO_REPO):
        import mlx.core as mx
        import torch
        from mlx_audio.tts.models.kokoro.istftnet import ConvWeighted, leaky_relu
        from mlx_audio.tts.models.kokoro.kokoro import Model, ModelConfig

        configure_mlx_memory_limits()
        self.repo_id = repo_id
        self._frontend_dt = mx.float32
        self._vocoder_dt = _resolve_vocoder_dtype()
        self._leaky_relu = leaky_relu

        cfg_path = hf_download_cached(repo_id, "config.json")
        pth_path = hf_download_cached(repo_id, "kokoro-v1_0.pth")

        cfg = json.loads(Path(cfg_path).read_text(encoding="utf-8"))
        model = Model(ModelConfig.from_dict(cfg), repo_id=repo_id)

        raw = torch.load(pth_path, map_location="cpu", weights_only=True)
        flat: dict[str, mx.array] = {}
        for top_k, state_dict in raw.items():
            for k, v in state_dict.items():
                clean_k = k[7:] if k.startswith("module.") else k
                flat[f"{top_k}.{clean_k}"] = mx.array(v.detach().cpu().numpy())
        del raw
        sanitized = model.sanitize(flat)
        del flat
        model.load_weights(list(sanitized.items()), strict=True)
        del sanitized
        model.eval()

        # Pre-build polyphase upsamplers before folding generator.ups
        self._poly_ups: list[object | None] = []
        for up in model.decoder.generator.ups:
            if isinstance(up, ConvWeighted) and up.weight_v.shape[1] == 2 * int(up.stride):
                self._poly_ups.append(_FastPolyphaseUpsample(up, self._vocoder_dt))
            else:
                self._poly_ups.append(None)

        # Frontend stays FP32 (bit-exact pred_dur & F0); decoder + generator Conv1d run in vocoder_dt.
        # Generator m_source (SineGen phase accumulation) and stft/istft stay FP32.
        for sub in (model.bert, model.bert_encoder, model.text_encoder, model.predictor):
            _patch_and_cast(sub, self._frontend_dt)
        _patch_and_cast(model.decoder, self._vocoder_dt, skip_names=("generator",))
        _patch_and_cast(model.decoder.generator, self._vocoder_dt, skip_names=("m_source", "stft"))

        mx.eval(model.parameters())
        self.model = model
        self.vocab: dict[str, int] = dict(model.vocab)
        self.context_length: int = int(model.context_length)

    def infer(
        self,
        phonemes: str,
        pack,
        speed: float = 1.0,
        *,
        on_stage_done: Callable[[float], None] | None = None,
    ) -> tuple[np.ndarray, list[int]]:
        """Synthesize one `<=510`-phoneme chunk and return `(audio_float32, pred_dur_ints)`.

        Evaluates in bounded pipeline stages (rather than one monolithic Metal graph) to
        reduce peak GPU memory and give macOS `WindowServer` regular preemption points.
        When `on_stage_done` is provided, invokes `on_stage_done(stage_elapsed_s)` after
        each stage completes so background daemons can pace GPU duty cycle smoothly.
        """
        import mlx.core as mx

        ps = phonemes[:510]
        if not ps:
            return np.zeros(0, dtype=np.float32), []

        vocab = self.vocab
        inner_ids = [i for p in ps if (i := vocab.get(p)) is not None]
        if not inner_ids:
            return np.zeros(0, dtype=np.float32), []
        max_inner = self.context_length - 2
        if len(inner_ids) > max_inner:
            inner_ids = inner_ids[:max_inner]

        ids = [0, *inner_ids, 0]
        T_tok = len(ids)
        input_ids = mx.array([ids], dtype=mx.int32)
        input_lengths = mx.array([T_tok], dtype=mx.int32)
        text_mask = mx.zeros((1, T_tok), dtype=mx.bool_)

        pack_idx = min(max(len(ps) - 1, 0), int(pack.shape[0]) - 1)
        ref_s = pack[pack_idx]
        if ref_s.ndim == 1:
            ref_s = ref_s[None, :]
        s = ref_s[:, 128:].astype(self._frontend_dt)
        s_dec = ref_s[:, :128].astype(self._vocoder_dt)

        model = self.model
        dec = model.decoder
        gen = dec.generator
        vdt = self._vocoder_dt
        lrelu = self._leaky_relu

        stage_t0 = time.monotonic()

        def _eval_stage(*arrays) -> None:
            nonlocal stage_t0
            mx.eval(*arrays)
            if on_stage_done is not None:
                elapsed = time.monotonic() - stage_t0
                on_stage_done(elapsed)
                stage_t0 = time.monotonic()

        # Stage A: BERT + duration predictor + text encoder (FP32)
        bert_dur, _ = model.bert(input_ids, attention_mask=mx.ones((1, T_tok), dtype=mx.int32))
        d_en = model.bert_encoder(bert_dur).transpose(0, 2, 1)
        d = model.predictor.text_encoder(d_en, s, input_lengths, text_mask)
        x, _ = model.predictor.lstm(d)
        duration = model.predictor.duration_proj(x).astype(mx.float32)
        duration = mx.sigmoid(duration).sum(axis=-1) / float(speed)
        duration = mx.nan_to_num(duration, nan=1.0, posinf=100.0, neginf=1.0)
        pred_dur = mx.clip(mx.round(duration), a_min=1, a_max=100).astype(mx.int32)[0]
        t_en = model.text_encoder(input_ids, input_lengths, text_mask)
        _eval_stage(pred_dur, d, t_en)

        counts = [int(c) for c in pred_dur.tolist()]
        idx_np = np.repeat(np.arange(T_tok, dtype=np.int32), counts)
        if len(idx_np) == 0:
            return np.zeros(0, dtype=np.float32), counts
        idx_mx = mx.array(idx_np)

        # Stage B: Gather alignment + F0/N prediction + harmonic source STFT (FP32)
        en = d[:, idx_mx, :].transpose(0, 2, 1)
        asr = t_en[:, :, idx_mx].astype(vdt)
        del d, t_en, idx_mx
        F0_pred, N_pred = model.predictor.F0Ntrain(en, s)
        del en

        F0_fp32 = F0_pred.astype(mx.float32)
        f0_up = gen.f0_upsamp(F0_fp32[:, None].transpose(0, 2, 1))
        del F0_fp32
        har_source, _, _ = gen.m_source(f0_up)
        del f0_up
        har_source = mx.squeeze(har_source.transpose(0, 2, 1), axis=1)
        har_spec, har_phase = gen.stft.transform(har_source)
        del har_source
        har = mx.concatenate([har_spec, har_phase], axis=1).swapaxes(2, 1).astype(vdt)
        del har_spec, har_phase
        _eval_stage(F0_pred, N_pred, har, asr)

        # Stage C1: ISTFTNet Decoder (FP16 by default)
        F0_v = F0_pred.astype(vdt)
        N_v = N_pred.astype(vdt)
        del F0_pred, N_pred
        F0_c = dec.F0_conv(F0_v[:, None, :].swapaxes(2, 1), mx.conv1d).swapaxes(2, 1)
        N_c = dec.N_conv(N_v[:, None, :].swapaxes(2, 1), mx.conv1d).swapaxes(2, 1)
        del F0_v, N_v
        x = mx.concatenate([asr, F0_c, N_c], axis=1)
        x = dec.encode(x, s_dec)
        asr_res = dec.asr_res[0](asr.swapaxes(2, 1), mx.conv1d).swapaxes(2, 1)
        del asr
        res = True
        for block in dec.decode:
            if res:
                x = mx.concatenate([x, asr_res, F0_c, N_c], axis=1)
            x = block(x, s_dec)
            if hasattr(block, "upsample_type") and block.upsample_type != "none":
                res = False
        del asr_res, F0_c, N_c
        _eval_stage(x)

        # Stage C2: Generator upsampling + dilated ResBlocks (flush per stage / final resblock
        # so no single Metal command buffer hogs the GPU for hundreds of milliseconds)
        for i in range(gen.num_upsamples):
            x = lrelu(x, negative_slope=0.1)
            x_source = gen.noise_convs[i](har).swapaxes(2, 1)
            x_source = gen.noise_res[i](x_source, s_dec)
            poly = self._poly_ups[i]
            if poly is not None:
                x = poly(x.swapaxes(2, 1)).swapaxes(2, 1)
            else:
                x = gen.ups[i](x.swapaxes(2, 1), mx.conv_transpose1d).swapaxes(2, 1)
            if i == gen.num_upsamples - 1:
                x = gen.reflection_pad(x)
            x = x + x_source
            del x_source
            is_last_up = i == gen.num_upsamples - 1
            if is_last_up:
                har = None
                _eval_stage(x)
            xs = None
            for j in range(gen.num_kernels):
                r = gen.resblocks[i * gen.num_kernels + j](x, s_dec)
                xs = r if xs is None else xs + r
                del r
                if is_last_up:
                    _eval_stage(xs)
            x = xs * (1.0 / gen.num_kernels)
            del xs
            if not is_last_up:
                _eval_stage(x)
        del har

        x = lrelu(x, negative_slope=0.01)
        post = gen.conv_post(x.swapaxes(2, 1), mx.conv1d).swapaxes(2, 1).astype(mx.float32)

        # Stage D: Spectral inversion in FP32
        spec = mx.exp(post[:, : gen.post_n_fft // 2 + 1, :])
        phase = mx.sin(post[:, gen.post_n_fft // 2 + 1 :, :])
        audio = gen.stft.inverse(spec, phase)[0, 0]
        _eval_stage(audio)
        return np.array(audio, dtype=np.float32), counts
