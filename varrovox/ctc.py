"""Fast encoder-only CTC acoustic word-timestamp extractor (`Wav2Vec2ForCTC`) + disk cache.

Streams overlapping 30-second 16 kHz mono audio windows through Wav2Vec2 on CUDA/XPU/MPS/CPU
with bounded producer/consumer prefetching, emitting ~20 ms frame-level `AudioWord` spans.
"""
from __future__ import annotations

import hashlib
import json
import threading
import time
from collections import deque
from dataclasses import dataclass
from pathlib import Path
from typing import Callable

import numpy as np

from .audiobook import AudiobookProbe, AudioTrack, iter_audio_16k_mono_window_batches
from .book import atomic_write_text, env_get
from .device import clear_device_cache, configure_xpu_memory_limits, detect_device, hf_from_pretrained_cached

DEFAULT_CTC_MODEL = "facebook/wav2vec2-base-960h"
TRANSCRIPT_CACHE_VERSION = 2
TRANSCRIPT_CACHE_SAVE_EVERY_TRACKS = 8
TRANSCRIPT_CACHE_SAVE_INTERVAL_S = 30.0
ASR_SR = 16000
CTC_FRAME_SAMPLES = 320  # Wav2Vec2 CNN stride = 320 samples = 20 ms at 16 kHz


@dataclass(frozen=True)
class AudioWord:
    word: str
    start_ms: int
    end_ms: int
    track_idx: int


class _BoundedChannel:
    """Bounded thread-safe FIFO channel whose `close()` wakes blocked producers/consumers immediately."""

    def __init__(self, maxsize: int = 2):
        self._maxsize = maxsize
        self._buf: deque[tuple] = deque()
        self._closed = False
        self._cond = threading.Condition()

    def put(self, item: tuple) -> bool:
        with self._cond:
            while len(self._buf) >= self._maxsize and not self._closed:
                self._cond.wait()
            if self._closed:
                return False
            self._buf.append(item)
            self._cond.notify_all()
            return True

    def get(self) -> tuple | None:
        with self._cond:
            while not self._buf and not self._closed:
                self._cond.wait()
            if not self._buf:
                return None
            item = self._buf.popleft()
            self._cond.notify_all()
            return item

    def close(self) -> None:
        with self._cond:
            self._closed = True
            self._buf.clear()
            self._cond.notify_all()


def decode_ctc_frames_to_words(
    pred_ids: np.ndarray,
    *,
    blank_id: int,
    delim_id: int,
    id_to_char: dict[int, str],
    duration_ms: int,
    timeline_offset_ms: int,
    track_idx: int,
    max_blank_gap_ms: int = 260,
) -> list[AudioWord]:
    """Convert frame-level CTC argmax IDs into global-timeline `AudioWord` spans (~20 ms precision)."""
    n_frames = len(pred_ids)
    if n_frames == 0 or duration_ms <= 0:
        return []
    ms_per_frame = duration_ms / float(n_frames)
    max_blank_frames = max(2, int(round(max_blank_gap_ms / ms_per_frame)))

    words: list[AudioWord] = []
    cur_chars: list[str] = []
    word_start_f = -1
    word_end_f = -1
    prev_id = -1
    blank_run = 0

    def flush():
        nonlocal cur_chars, word_start_f, word_end_f
        if not cur_chars or word_start_f < 0:
            cur_chars = []
            word_start_f = -1
            word_end_f = -1
            return
        raw = "".join(cur_chars).lower().replace("'", "")
        if raw:
            s_ms = timeline_offset_ms + round(word_start_f * ms_per_frame)
            e_ms = timeline_offset_ms + round((word_end_f + 1) * ms_per_frame)
            if e_ms <= s_ms:
                e_ms = s_ms + 20
            words.append(AudioWord(word=raw, start_ms=s_ms, end_ms=e_ms, track_idx=track_idx))
        cur_chars = []
        word_start_f = -1
        word_end_f = -1

    for f_idx, raw_tok in enumerate(pred_ids.tolist()):
        tok = int(raw_tok)
        if tok == blank_id:
            blank_run += 1
            if cur_chars and blank_run >= max_blank_frames:
                # Never glue stray vocal/music noise across a long silence onto the next real word
                flush()
            prev_id = blank_id
            continue
        blank_run = 0
        if tok == delim_id:
            flush()
            prev_id = delim_id
            continue
        ch = id_to_char.get(tok, "")
        if not ch:
            prev_id = tok
            continue
        if tok != prev_id:
            if word_start_f < 0:
                word_start_f = f_idx
            cur_chars.append(ch)
        if word_start_f >= 0:
            word_end_f = f_idx
        prev_id = tok

    flush()
    return words


class CTCTranscriber:
    """Encoder-only CTC transcriber using `transformers.Wav2Vec2ForCTC` (~200x RT on MPS/GPU)."""

    def __init__(
        self,
        model_id: str = DEFAULT_CTC_MODEL,
        device: str | None = None,
        batch_size: int | None = None,
        *,
        processor=None,
        model=None,
    ):
        self.model_id = model_id
        self.device = detect_device(device)
        dev_type = self._device_type
        if batch_size is None:
            env_bs = env_get("ALIGN_BATCH_SIZE", "").strip()
            if env_bs.isdigit() and int(env_bs) > 0:
                batch_size = int(env_bs)
            elif dev_type == "cuda":
                batch_size = 12
            elif dev_type == "mps":
                batch_size = 8
            else:
                # Safe < 1 GB VRAM on 4 GB Intel Arc A310 LP (xpu) and steady RAM on CPU
                batch_size = 4
        self.batch_size = max(1, int(batch_size))
        self.processor = processor
        self.model = model
        self.dtype = None
        self.blank_id = 0
        self.delim_id = 4
        self.id_to_char: dict[int, str] = {}
        if self.processor is not None:
            self._configure_tokenizer()

    @property
    def _device_type(self) -> str:
        return self.device.split(":", 1)[0].strip().lower()

    def _configure_tokenizer(self) -> None:
        tok = self.processor.tokenizer
        self.blank_id = int(tok.pad_token_id if tok.pad_token_id is not None else 0)
        self.delim_id = int(tok.word_delimiter_token_id if tok.word_delimiter_token_id is not None else 4)
        vocab = tok.get_vocab()
        self.id_to_char = {}
        specials = {self.blank_id, self.delim_id}
        for attr in ("bos_token_id", "eos_token_id", "unk_token_id"):
            val = getattr(tok, attr, None)
            if val is not None:
                specials.add(int(val))
        for token_str, tid in vocab.items():
            if tid in specials:
                continue
            if len(token_str) == 1 and (token_str.isalpha() or token_str == "'"):
                self.id_to_char[int(tid)] = token_str

    def load(self):
        import torch

        if self.dtype is None:
            self.dtype = torch.float16 if self._device_type in ("cuda", "mps", "xpu") else torch.float32
        if self.model is not None:
            return
        from transformers import Wav2Vec2ForCTC, Wav2Vec2Processor

        if self._device_type == "xpu":
            configure_xpu_memory_limits(self.device)
        self.processor = hf_from_pretrained_cached(Wav2Vec2Processor.from_pretrained, self.model_id)
        self.model = hf_from_pretrained_cached(
            Wav2Vec2ForCTC.from_pretrained, self.model_id, dtype=self.dtype
        ).to(self.device)
        self.model.eval()
        self._configure_tokenizer()

    def unload(self):
        if self.model is None:
            return
        self.model = None
        self.processor = None
        clear_device_cache()

    def transcribe_track(
        self,
        track: AudioTrack,
        track_idx: int,
        *,
        core_sec: float = 26.0,
        margin_sec: float = 2.0,
        on_progress: Callable[[float], None] | None = None,
    ) -> list[AudioWord]:
        """Stream-decode one audio track with overlapping context margins -> seamless frame-level words."""
        import torch

        self.load()
        core_n = int(round(core_sec * ASR_SR))
        margin_n = int(round(margin_sec * ASR_SR))
        expected_samples = round(track.duration_ms * ASR_SR / 1000.0) if track.duration_ms > 0 else 0

        stitched_ids: list[np.ndarray] = []
        total_samples = 0
        batch_num = 0
        last_prog_frac = -1.0
        last_prog_t = 0.0

        # Overlap ffmpeg PCM decoding + CPU feature normalization with GPU inference
        # using a tiny bounded channel (~2 batches ≈ 30-40 MB RAM).
        chan = _BoundedChannel(maxsize=2)

        def _producer():
            gen = iter_audio_16k_mono_window_batches(
                track.path,
                core_samples=core_n,
                margin_samples=margin_n,
                batch_size=self.batch_size,
                sample_rate=ASR_SR,
            )
            try:
                for batch, processed_samples, final_total in gen:
                    arrays = [w[0] for w in batch]
                    meta = [(w[1], w[2], w[3]) for w in batch]
                    enc = self.processor(
                        arrays,
                        sampling_rate=ASR_SR,
                        return_tensors="pt",
                        padding=True,
                    )
                    del arrays, batch
                    if not chan.put(("batch", enc.input_values, meta, processed_samples, final_total)):
                        return
                chan.put(("done",))
            except BaseException as exc:
                chan.put(("error", exc))
            finally:
                try:
                    gen.close()
                except Exception:
                    pass

        producer = threading.Thread(target=_producer, name="varrovox-align-prefetch", daemon=True)
        producer.start()

        try:
            with torch.no_grad():
                while True:
                    item = chan.get()
                    if item is None or item[0] == "done":
                        break
                    if item[0] == "error":
                        raise item[1]
                    _, input_values, meta, processed_samples, final_total = item
                    inp = input_values.to(self.device, dtype=self.dtype)
                    del input_values
                    logits = self.model(inp).logits
                    preds = torch.argmax(logits, dim=-1).cpu().numpy()
                    del inp, logits

                    feat_len_fn = getattr(self.model, "_get_feat_extract_output_lengths", None)
                    for b_idx, (left_s, right_s, raw_len) in enumerate(meta):
                        valid_frames = (
                            int(feat_len_fn(raw_len))
                            if callable(feat_len_fn)
                            else max(1, raw_len // CTC_FRAME_SAMPLES)
                        )
                        valid_frames = min(valid_frames, preds.shape[1])
                        if valid_frames <= 0:
                            continue
                        left_f = round(left_s / CTC_FRAME_SAMPLES) if left_s > 0 else 0
                        right_f = round(right_s / CTC_FRAME_SAMPLES) if right_s > 0 else 0
                        end_f = max(left_f, valid_frames - right_f)
                        if end_f > left_f:
                            stitched_ids.append(preds[b_idx, left_f:end_f].astype(np.int32, copy=True))
                    del preds

                    batch_num += 1
                    total_samples = final_total if final_total is not None else processed_samples
                    if self._device_type in ("cuda", "mps", "xpu") and batch_num % 8 == 0:
                        clear_device_cache()

                    if on_progress is not None and expected_samples > 0:
                        frac = min(0.99, processed_samples / float(expected_samples))
                        now = time.monotonic()
                        if frac - last_prog_frac >= 0.02 or (now - last_prog_t >= 1.5 and frac > last_prog_frac):
                            last_prog_frac = frac
                            last_prog_t = now
                            on_progress(frac)
        finally:
            chan.close()
            producer.join(timeout=5.0)
            if self._device_type in ("cuda", "mps", "xpu"):
                clear_device_cache()

        if not stitched_ids:
            return []
        all_frames = np.concatenate(stitched_ids)
        dur_ms = track.duration_ms or round(total_samples * 1000 / ASR_SR)
        return decode_ctc_frames_to_words(
            all_frames,
            blank_id=self.blank_id,
            delim_id=self.delim_id,
            id_to_char=self.id_to_char,
            duration_ms=dur_ms,
            timeline_offset_ms=track.timeline_start_ms,
            track_idx=track_idx,
        )


def transcript_fingerprint(probe: AudiobookProbe, model_id: str) -> str:
    h = hashlib.sha1()
    h.update(model_id.encode("utf-8"))
    for tr in probe.tracks:
        st = tr.path.stat()
        h.update(f"|{tr.path.name}:{st.st_size}:{tr.duration_ms}".encode("utf-8"))
    return h.hexdigest()[:16]


def load_cached_transcript(cache_path: Path, fingerprint: str) -> dict[int, list[AudioWord]]:
    if not cache_path.exists():
        return {}
    try:
        doc = json.loads(cache_path.read_text(encoding="utf-8"))
        if doc.get("version") != TRANSCRIPT_CACHE_VERSION or doc.get("fingerprint") != fingerprint:
            return {}
        out: dict[int, list[AudioWord]] = {}
        for k, raw_words in (doc.get("tracks") or {}).items():
            ti = int(k)
            out[ti] = [AudioWord(w[0], int(w[1]), int(w[2]), ti) for w in raw_words]
        return out
    except (OSError, ValueError, TypeError, KeyError, IndexError):
        return {}


def save_cached_transcript(
    cache_path: Path,
    fingerprint: str,
    model_id: str,
    by_track: dict[int, list[AudioWord]],
) -> None:
    payload = {
        "version": TRANSCRIPT_CACHE_VERSION,
        "fingerprint": fingerprint,
        "model": model_id,
        "tracks": {
            str(ti): [[w.word, w.start_ms, w.end_ms] for w in words]
            for ti, words in sorted(by_track.items())
        },
    }
    atomic_write_text(cache_path, json.dumps(payload, ensure_ascii=False, separators=(",", ":")))
