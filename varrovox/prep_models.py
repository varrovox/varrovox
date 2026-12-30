"""Local ML models for non-LLM Auto-Prep (Charsiu ByT5 G2P + ModernBERT Zero-Shot NLI).

Models run sequentially and release device memory after each stage so peak extra VRAM
stays well under ~700 MB (safe alongside Kokoro-82M on 4 GB Intel Arc A310 cards).
"""
from __future__ import annotations

import sys
from typing import Callable

from .device import clear_device_cache, hf_from_pretrained_cached
from .phonemes import VOWELS, ipa_to_misaki, validate_misaki
from .prep_lexicon import normalize_ipa_str

DEFAULT_G2P_MODEL = "charsiu/g2p_multilingual_byT5_tiny_16_layers_100"
DEFAULT_NLI_MODEL = "MoritzLaurer/ModernBERT-base-zeroshot-v2.0"


def _move_to_device_with_fallback(model, device: str, label: str):
    """Move `model` onto `device`, falling back to CPU if the accelerator rejects it."""
    try:
        return model.to(device), device
    except Exception as ex:
        print(f"warning: moving {label} model to {device} failed ({ex}); falling back to cpu", file=sys.stderr)
        return model.to("cpu"), "cpu"


def _run_with_cpu_fallback(model, run_device: str, encoded: dict, fn: Callable, label: str):
    """Run `fn(model, batch)` on `run_device`, transparently retrying on CPU on accelerator failure."""
    import torch

    batch = {k: v.to(run_device) for k, v in encoded.items()}
    try:
        with torch.no_grad():
            return fn(model, batch), model, run_device
    except Exception as ex:
        if run_device == "cpu":
            raise
        print(f"warning: {label} inference failed on {run_device} ({ex}); retrying on cpu", file=sys.stderr)
        model = model.to("cpu")
        batch = {k: v.to("cpu") for k, v in encoded.items()}
        with torch.no_grad():
            return fn(model, batch), model, "cpu"


class LocalNeuralG2P:
    """Runs `charsiu/g2p_multilingual_byT5_tiny_16_layers_100` on XPU/MPS/CUDA/CPU."""

    def __init__(self, model_id: str, device: str, *, offline: bool = False):
        self.model_id = model_id
        self.device = device
        self.offline = offline

    def predict(self, words: list[str], batch_size: int = 32) -> dict[str, dict[str, str]]:
        """Predict US ('a') and GB ('b') IPA for each word. Returns {word: {'a': ipa, 'b': ipa}}."""
        if not words:
            return {}
        from transformers import ByT5Tokenizer, T5ForConditionalGeneration

        tokenizer = ByT5Tokenizer()
        model = hf_from_pretrained_cached(
            T5ForConditionalGeneration.from_pretrained,
            self.model_id,
            offline=self.offline,
        )
        model, run_device = _move_to_device_with_fallback(model, self.device, "G2P")
        model.eval()

        results: dict[str, dict[str, str]] = {w: {} for w in words}
        try:
            for lang, prefix in (("a", "<eng-us>: "), ("b", "<eng-uk>: ")):
                prompts = [f"{prefix}{w}" for w in words]
                for start in range(0, len(prompts), batch_size):
                    chunk_words = words[start : start + batch_size]
                    chunk_prompts = prompts[start : start + batch_size]
                    encoded = tokenizer(
                        chunk_prompts,
                        padding=True,
                        add_special_tokens=False,
                        return_tensors="pt",
                    )
                    out_ids, model, run_device = _run_with_cpu_fallback(
                        model,
                        run_device,
                        encoded,
                        lambda m, b: m.generate(**b, num_beams=1, max_new_tokens=64),
                        "G2P",
                    )
                    decoded = tokenizer.batch_decode(out_ids, skip_special_tokens=True)
                    for w, raw_ipa in zip(chunk_words, decoded):
                        ipa = normalize_ipa_str(raw_ipa)
                        if not ipa or len(ipa) > max(24, len(w) * 3):
                            continue
                        ph = ipa_to_misaki(ipa, lang)
                        if not ph or validate_misaki(ph, lang):
                            continue
                        if not any(ch in VOWELS for ch in ph):
                            continue
                        results[w][lang] = ipa
        finally:
            model = None
            tokenizer = None
            clear_device_cache()
        return results


class LocalZeroShotNLI:
    """Batched NLI scorer using `MoritzLaurer/ModernBERT-base-zeroshot-v2.0` on XPU/MPS/CUDA/CPU."""

    def __init__(self, model_id: str, device: str, *, offline: bool = False):
        self.model_id = model_id
        self.device = device
        self.offline = offline
        self._tokenizer = None
        self._model = None
        self._run_device = device
        self._entail_idx = 0
        self._contra_idx: int | None = None

    def _load(self):
        if self._model is not None:
            return
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        self._tokenizer = hf_from_pretrained_cached(
            AutoTokenizer.from_pretrained,
            self.model_id,
            offline=self.offline,
        )
        model = hf_from_pretrained_cached(
            AutoModelForSequenceClassification.from_pretrained,
            self.model_id,
            offline=self.offline,
            attn_implementation="sdpa",
        )
        id2label = {int(k): str(v).lower() for k, v in (model.config.id2label or {}).items()}
        self._entail_idx = next((i for i, lbl in id2label.items() if "entail" in lbl and "not" not in lbl), 0)
        self._contra_idx = next((i for i, lbl in id2label.items() if "contra" in lbl), None)

        model, run_device = _move_to_device_with_fallback(model, self.device, "NLI")
        model.eval()
        self._model = model
        self._run_device = run_device

    def score_groups(self, groups: list[tuple[str, list[str]]], batch_size: int = 32) -> list[list[float]]:
        """Score `(premise, [hyp_0, hyp_1, ...])` groups and return entailment probabilities per group."""
        if not groups:
            return []
        self._load()
        import torch

        flat_premises: list[str] = []
        flat_hyps: list[str] = []
        spans: list[tuple[int, int]] = []
        for premise, hyps in groups:
            s = len(flat_premises)
            for h in hyps:
                flat_premises.append(premise)
                flat_hyps.append(h)
            spans.append((s, len(flat_premises)))

        flat_scores: list[float] = []
        for start in range(0, len(flat_premises), batch_size):
            p_batch = flat_premises[start : start + batch_size]
            h_batch = flat_hyps[start : start + batch_size]
            enc = self._tokenizer(
                p_batch,
                h_batch,
                padding=True,
                truncation=True,
                max_length=384,
                return_tensors="pt",
            )
            logits, self._model, self._run_device = _run_with_cpu_fallback(
                self._model,
                self._run_device,
                enc,
                lambda m, b: m(**b).logits,
                "NLI",
            )
            if logits.shape[-1] == 3 and self._contra_idx is not None:
                pair_logits = torch.stack([logits[:, self._entail_idx], logits[:, self._contra_idx]], dim=-1)
                probs = torch.softmax(pair_logits, dim=-1)[:, 0]
            else:
                probs = torch.softmax(logits, dim=-1)[:, self._entail_idx]
            flat_scores.extend(float(x) for x in probs.detach().cpu().tolist())

        return [flat_scores[s:e] for s, e in spans]

    def close(self):
        if self._model is not None:
            self._model = None
            self._tokenizer = None
            clear_device_cache()
