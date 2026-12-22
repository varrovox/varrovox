"""Optimized PyTorch backend patch for Kokoro-82M TTS (AMD ROCm, NVIDIA CUDA, Intel XPU, CPU/MPS).

Accelerates upstream `kokoro.KModel` in-place while preserving bit-exact `pred_dur` sentence
alignment and FP32-equivalent audio fidelity (`mel_corr ~= 0.9996` vs PyTorch FP32):

1. Permanently folds `weight_norm` across all `Conv1d` / `ConvTranspose1d` modules at load time.
2. Eliminates per-chunk CPU<->GPU sync stalls in upstream `kokoro`:
   - Replaces `pack_padded_sequence` + `input_lengths.to('cpu')` with direct unpadded `nn.LSTM`
     calls on `batch_size == 1`.
   - Replaces the dense `pred_aln_trg` alignment matrix (and CPU `torch.arange`) with direct
     index gather (`d[:, indices, :]` and `t_en[:, :, indices]`).
   - Replaces per-block CPU `torch.rsqrt(torch.tensor(2))` in `AdainResBlk1d` with a scalar
     constant, and caches `TorchSTFT.window` and `SineGen` harmonic multipliers on device.
3. Hybrid precision vocoder (`VARROVOX_TORCH_VOCODER_DTYPE`, default `auto`): keeps the
   sensitive frontend (`ALBERT`, `DurationEncoder`, `ProsodyPredictor`, `TextEncoder`, `SineGen`,
   `STFT/ISTFT`) in FP32 while running the heavy ISTFTNet `Decoder` + `Generator` Conv1d blocks
   in FP16 on AMD ROCm and NVIDIA Volta+ (`sm >= 7.0`) GPUs.
4. ROCm MIOpen hybrid dispatch (`VARROVOX_ROCM_CONV_MIOPEN`, default `auto`): keeps MIOpen
   enabled for `nn.LSTM` (fast fused BiLSTM) while routing `Conv1d` / `ConvTranspose1d` directly
   to ATen/rocBLAS so variable chunk lengths never trigger MIOpen per-shape solver compilation.
"""
from __future__ import annotations

import contextlib
import math
from typing import Any

from .book import env_get

_INV_SQRT2 = math.sqrt(0.5)


def is_rocm_device(device: str | Any) -> bool:
    """Return True when `device` targets an AMD ROCm/HIP GPU via PyTorch's CUDA API."""
    dev_str = str(device or "").strip().lower()
    if not dev_str.startswith("cuda"):
        return False
    import torch

    return bool(getattr(torch.version, "hip", None))


def resolve_torch_vocoder_dtype(device: str | Any):
    """Resolve target vocoder dtype for `optimize_torch_kokoro`.

    Controlled by `VARROVOX_TORCH_VOCODER_DTYPE`:
    - `auto` (default): `float16` on AMD ROCm and NVIDIA CUDA with compute capability >= 7.0;
      `float32` on Pascal/older CUDA (slow FP16), Intel XPU, MPS, and CPU.
    - `fp16` / `bf16` / `fp32`: explicit dtype override.
    - `off` / `none` / `disabled`: return `None` to leave upstream `KModel` completely untouched.
    """
    import torch

    raw = env_get("TORCH_VOCODER_DTYPE", "auto").strip().lower()
    if raw in ("off", "none", "disabled", "false", "0"):
        return None
    if raw in ("fp16", "float16", "f16", "half"):
        return torch.float16
    if raw in ("bf16", "bfloat16"):
        return torch.bfloat16
    if raw in ("fp32", "float32", "f32"):
        return torch.float32
    if raw not in ("", "auto"):
        raise ValueError(
            f"Unsupported VARROVOX_TORCH_VOCODER_DTYPE={raw!r} "
            "(expected auto, fp16, bf16, fp32, or off)"
        )

    dev_str = str(device or "").strip().lower()
    if not dev_str.startswith("cuda"):
        return torch.float32
    if is_rocm_device(device):
        return torch.float16
    try:
        cap = torch.cuda.get_device_capability(device)
        if isinstance(cap, tuple) and len(cap) >= 2 and cap >= (7, 0):
            return torch.float16
    except Exception:
        pass
    return torch.float32


def resolve_rocm_conv_miopen(device: str | Any) -> bool | None:
    """Return whether MIOpen should be enabled for Conv1d/ConvTranspose1d on ROCm.

    Controlled by `VARROVOX_ROCM_CONV_MIOPEN`:
    - `auto` (default): returns `False` on ROCm (route Conv1d to rocBLAS, keep MIOpen for LSTM)
      and `None` (untouched) on non-ROCm devices.
    - `0`/`false`/`off`/`no`: force `cudnn.enabled = False` around Conv1d blocks.
    - `1`/`true`/`on`/`yes`: keep `cudnn.enabled = True` around Conv1d blocks.
    """
    raw = env_get("ROCM_CONV_MIOPEN", "auto").strip().lower()
    if raw in ("0", "false", "off", "no"):
        return False
    if raw in ("1", "true", "on", "yes"):
        return True
    if raw not in ("", "auto"):
        raise ValueError(
            f"Unsupported VARROVOX_ROCM_CONV_MIOPEN={raw!r} (expected auto, 0/off, or 1/on)"
        )
    if is_rocm_device(device):
        return False
    return None


@contextlib.contextmanager
def _cudnn_enabled(enabled: bool | None):
    """Toggle `torch.backends.cudnn.enabled` without touching `benchmark_limit` (avoids MIOpen warnings)."""
    if enabled is None:
        yield
        return
    import torch

    prev = torch.backends.cudnn.enabled
    if prev == enabled:
        yield
        return
    torch.backends.cudnn.enabled = enabled
    try:
        yield
    finally:
        torch.backends.cudnn.enabled = prev


def _fold_weight_norm(module) -> int:
    """Permanently fold legacy and parametrized `weight_norm` wrappers across `module`."""
    import torch

    folded = 0
    for mod in module.modules():
        try:
            torch.nn.utils.remove_weight_norm(mod)
            folded += 1
            continue
        except ValueError:
            pass
        if hasattr(torch.nn.utils, "parametrize") and torch.nn.utils.parametrize.is_parametrized(mod, "weight"):
            try:
                torch.nn.utils.parametrize.remove_parametrizations(mod, "weight", leave_parametrized=True)
                folded += 1
            except Exception:
                pass
    return folded


def _is_kokoro_model(model) -> bool:
    """Return True when `model` exposes the real `kokoro.KModel` submodule structure."""
    import torch.nn as nn

    if not isinstance(model, nn.Module):
        return False
    required = ("bert", "bert_encoder", "predictor", "text_encoder", "decoder", "forward_with_tokens")
    if not all(hasattr(model, attr) for attr in required):
        return False
    dec = model.decoder
    pred = model.predictor
    return (
        hasattr(dec, "generator")
        and hasattr(dec, "decode")
        and hasattr(dec, "encode")
        and hasattr(dec, "F0_conv")
        and hasattr(dec, "N_conv")
        and hasattr(dec, "asr_res")
        and hasattr(pred, "text_encoder")
        and hasattr(pred, "lstm")
        and hasattr(pred, "duration_proj")
        and hasattr(pred, "F0Ntrain")
    )


def optimize_torch_kokoro(
    model,
    device: str | Any | None = None,
    *,
    vocoder_dtype=None,
    conv_cudnn: bool | None = None,
):
    """Apply in-place inference optimizations to a loaded `kokoro.KModel`.

    Safe no-op when `VARROVOX_TORCH_VOCODER_DTYPE=off` or when `model` is a test double
    without full `KModel` submodules. Idempotent if called more than once.
    """
    if getattr(model, "_varrovox_torch_optimized", False):
        return model
    if not _is_kokoro_model(model):
        return model

    import torch
    import torch.nn.functional as F

    eff_device = device if device is not None else getattr(model, "device", "cpu")
    eff_dtype = resolve_torch_vocoder_dtype(eff_device) if vocoder_dtype is None else vocoder_dtype
    if eff_dtype is None:
        return model
    eff_conv_cudnn = resolve_rocm_conv_miopen(eff_device) if conv_cudnn is None else conv_cudnn
    lstm_cudnn = True if eff_conv_cudnn is False else None

    _fold_weight_norm(model)

    dec = model.decoder
    gen = dec.generator
    pred = model.predictor
    te = model.text_encoder
    de = pred.text_encoder

    # Pre-bind TorchSTFT Hann window on target device (keeps CPU fallback working for MPS).
    stft = getattr(gen, "stft", None)
    if (
        stft is not None
        and hasattr(stft, "window")
        and isinstance(stft.window, torch.Tensor)
        and not hasattr(stft, "weight_forward_real")
    ):
        win = stft.window.to(device=eff_device, dtype=torch.float32)
        stft.window = win

        def _fast_transform(input_data, _s=stft):
            w = _s.window if input_data.device == _s.window.device else _s.window.to(input_data.device)
            ft = torch.stft(
                input_data,
                _s.filter_length,
                _s.hop_length,
                _s.win_length,
                window=w,
                return_complex=True,
            )
            return torch.abs(ft), torch.angle(ft)

        def _fast_inverse(magnitude, phase, _s=stft):
            w = _s.window if magnitude.device == _s.window.device else _s.window.to(magnitude.device)
            inv = torch.istft(
                magnitude * torch.exp(phase * 1j),
                _s.filter_length,
                _s.hop_length,
                _s.win_length,
                window=w,
            )
            return inv.unsqueeze(-2)

        stft.transform = _fast_transform
        stft.inverse = _fast_inverse

    # Pre-allocate SineGen harmonic multiplier vector on device (avoids per-chunk CPU->GPU copy).
    m_source = getattr(gen, "m_source", None)
    sgen = getattr(m_source, "l_sin_gen", None)
    if sgen is not None and hasattr(sgen, "harmonic_num") and hasattr(sgen, "_f02sine") and hasattr(sgen, "_f02uv"):
        harmonics = torch.arange(1, int(sgen.harmonic_num) + 2, device=eff_device, dtype=torch.float32).view(1, 1, -1)

        def _fast_sinegen_fwd(f0, _sg=sgen, _h=harmonics):
            h = _h if f0.device == _h.device else _h.to(f0.device)
            fn = f0 * h
            sine_waves = _sg._f02sine(fn) * _sg.sine_amp
            uv = _sg._f02uv(f0)
            noise_amp = uv * _sg.noise_std + (1.0 - uv) * (_sg.sine_amp / 3.0)
            noise = noise_amp * torch.randn_like(sine_waves)
            sine_waves = sine_waves * uv + noise
            return sine_waves, uv, noise

        sgen.forward = _fast_sinegen_fwd

    # Replace per-block CPU `torch.rsqrt(torch.tensor(2))` in AdainResBlk1d with a scalar constant.
    for mod in model.modules():
        if type(mod).__name__ == "AdainResBlk1d" and hasattr(mod, "_residual") and hasattr(mod, "_shortcut"):
            def _fast_resblk_fwd(x, s, _m=mod):
                return (_m._residual(x, s) + _m._shortcut(x)) * _INV_SQRT2

            mod.forward = _fast_resblk_fwd

    # Cast Decoder + Generator Conv1d weights to vocoder dtype, keeping SineGen + STFT in FP32.
    if eff_dtype != torch.float32:
        dec.to(dtype=eff_dtype)
        if m_source is not None:
            m_source.to(dtype=torch.float32)
        if stft is not None and hasattr(stft, "window") and isinstance(stft.window, torch.Tensor):
            stft.window = stft.window.to(dtype=torch.float32)

    orig_forward_with_tokens = model.forward_with_tokens

    def _run_duration_encoder_unpadded(d_en, style):
        x = d_en.permute(2, 0, 1)
        s = style.expand(x.shape[0], x.shape[1], -1)
        x = torch.cat([x, s], dim=-1).transpose(0, 1).transpose(-1, -2)
        s_t = s.permute(1, 2, 0)
        with _cudnn_enabled(lstm_cudnn):
            for block in de.lstms:
                if type(block).__name__ == "AdaLayerNorm":
                    x = block(x.transpose(-1, -2), style).transpose(-1, -2)
                    x = torch.cat([x, s_t], dim=1)
                else:
                    x, _ = block(x.transpose(-1, -2))
                    x = x.transpose(-1, -2)
        return x.transpose(-1, -2)

    def _run_text_encoder_unpadded(input_ids):
        x = te.embedding(input_ids).transpose(1, 2)
        with _cudnn_enabled(eff_conv_cudnn):
            for conv_block in te.cnn:
                x = conv_block(x)
        x = x.transpose(1, 2)
        with _cudnn_enabled(lstm_cudnn):
            x, _ = te.lstm(x)
        return x.transpose(-1, -2)

    def _run_f0n(en, style):
        with _cudnn_enabled(lstm_cudnn):
            x, _ = pred.shared(en.transpose(-1, -2))
        with _cudnn_enabled(eff_conv_cudnn):
            x_t = x.transpose(-1, -2)
            f0 = x_t
            for block in pred.F0:
                f0 = block(f0, style)
            f0 = pred.F0_proj(f0)
            n = x_t
            for block in pred.N:
                n = block(n, style)
            n = pred.N_proj(n)
        return f0.squeeze(1), n.squeeze(1)

    @torch.no_grad()
    def _fast_forward_with_tokens(input_ids, ref_s, speed: float = 1.0):
        if input_ids.shape[0] != 1:
            return orig_forward_with_tokens(input_ids, ref_s, speed)
        if ref_s.ndim == 1:
            ref_s = ref_s.unsqueeze(0)

        t_tok = input_ids.shape[-1]
        attn_mask = torch.ones((1, t_tok), device=input_ids.device, dtype=torch.int32)
        bert_dur = model.bert(input_ids, attention_mask=attn_mask)
        d_en = model.bert_encoder(bert_dur).transpose(-1, -2)
        s_front = ref_s[:, 128:]
        d = _run_duration_encoder_unpadded(d_en, s_front)
        with _cudnn_enabled(lstm_cudnn):
            x, _ = pred.lstm(d)
        duration = torch.sigmoid(pred.duration_proj(x)).sum(dim=-1) / float(speed)
        pred_dur = torch.round(duration).clamp(min=1).long().squeeze(0)

        indices = torch.repeat_interleave(torch.arange(t_tok, device=input_ids.device), pred_dur)
        en = d[:, indices, :].transpose(-1, -2)
        f0_pred, n_pred = _run_f0n(en, s_front)
        t_en = _run_text_encoder_unpadded(input_ids)
        asr = t_en[:, :, indices]

        # Harmonic source + STFT always stay FP32 for phase precision.
        f0_up = gen.f0_upsamp(f0_pred[:, None]).transpose(1, 2)
        har_source, _, _ = gen.m_source(f0_up)
        har_source = har_source.transpose(1, 2).squeeze(1)
        har_spec, har_phase = gen.stft.transform(har_source)
        har = torch.cat([har_spec, har_phase], dim=1)

        with _cudnn_enabled(eff_conv_cudnn):
            f0_v = f0_pred.to(eff_dtype)
            n_v = n_pred.to(eff_dtype)
            asr_v = asr.to(eff_dtype)
            s_dec = ref_s[:, :128].to(eff_dtype)
            har_v = har.to(eff_dtype)

            f0_c = dec.F0_conv(f0_v.unsqueeze(1))
            n_c = dec.N_conv(n_v.unsqueeze(1))
            x = torch.cat([asr_v, f0_c, n_c], dim=1)
            x = dec.encode(x, s_dec)
            asr_res = dec.asr_res(asr_v)
            res = True
            for block in dec.decode:
                if res:
                    x = torch.cat([x, asr_res, f0_c, n_c], dim=1)
                x = block(x, s_dec)
                if getattr(block, "upsample_type", "none") != "none":
                    res = False

            for i in range(gen.num_upsamples):
                x = F.leaky_relu(x, negative_slope=0.1)
                x_source = gen.noise_convs[i](har_v)
                x_source = gen.noise_res[i](x_source, s_dec)
                x = gen.ups[i](x)
                if i == gen.num_upsamples - 1:
                    x = gen.reflection_pad(x)
                x = x + x_source
                xs = None
                for j in range(gen.num_kernels):
                    r = gen.resblocks[i * gen.num_kernels + j](x, s_dec)
                    xs = r if xs is None else (xs + r)
                x = xs * (1.0 / gen.num_kernels)

            x = F.leaky_relu(x, negative_slope=0.01)
            post = gen.conv_post(x).float()

        spec = torch.exp(post[:, : gen.post_n_fft // 2 + 1, :])
        phase = torch.sin(post[:, gen.post_n_fft // 2 + 1 :, :])
        audio = gen.stft.inverse(spec, phase).squeeze()
        return audio, pred_dur

    model.forward_with_tokens = _fast_forward_with_tokens
    model._varrovox_torch_optimized = True
    model._varrovox_vocoder_dtype = str(eff_dtype)
    model._varrovox_conv_cudnn = eff_conv_cudnn
    return model
