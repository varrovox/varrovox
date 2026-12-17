"""Shared runtime model pool with VRAM mutual exclusion."""
from __future__ import annotations

from pathlib import Path

from .book import env_get
from .device import clear_device_cache, parse_voice_spec, validate_speed
from .tts import Kokoro, create_g2p_pipeline


class ModelPool:
    """Lazy shared pool for G2P pipelines, Kokoro weights/packs, and the Wav2Vec2 CTC aligner.

    Enforces GPU VRAM mutual exclusion across heavy models (Kokoro TTS, Wav2Vec2 CTC,
    and Auto-Prep models) so 4 GB GPUs and unified-memory hosts never hold two large
    models resident simultaneously.
    """

    def __init__(self, device: str | None = None, *, cache_root: Path | None = None):
        self.g2p_pipes: dict[str, object] = {}
        self.model = None
        self.device: str | None = device or env_get("DEVICE") or None
        self.cache_root: Path | None = Path(cache_root) if cache_root is not None else None
        self.packs: dict[str, object] = {}
        self.ctc_transcriber = None
        self.ctc_key: tuple[str, str | None, int | None] | None = None

    def get_g2p(self, lang: str):
        pipe = self.g2p_pipes.get(lang)
        if pipe is None:
            pipe = create_g2p_pipeline(lang)
            self.g2p_pipes[lang] = pipe
        return pipe

    def acquire_tts(
        self,
        voice: str,
        lang: str,
        speed: float = 1.0,
        *,
        need_model: bool = False,
        release_other: bool = True,
        pacer=None,
    ) -> Kokoro:
        """Return a Kokoro instance backed by pooled G2P, model weights, and voice packs."""
        parse_voice_spec(voice)
        speed_f = validate_speed(speed)
        if release_other or need_model:
            self.release_ctc()
        pipe = self.get_g2p(lang)
        pack = self.packs.get(voice) if self.model is not None else None
        tts = Kokoro(
            voice=voice,
            lang=lang,
            speed=speed_f,
            device=self.device,
            g2p_pipe=pipe,
            model=self.model,
            pack=pack,
            cache_root=self.cache_root,
            pacer=pacer,
        )
        if need_model:
            tts.ensure_loaded()
            self.sync_after(tts)
        return tts

    def sync_after(self, tts: Kokoro) -> None:
        """Capture lazily loaded model/pack if `tts` loaded them on a cache miss."""
        if self.model is None and tts.model is not None:
            self.model = tts.model
            self.device = str(tts.model.device)
        if tts.pack is not None and tts.voice not in self.packs:
            self.packs[tts.voice] = tts.pack

    def release_tts(self) -> None:
        """Free Kokoro model & packs before loading a separate ML model."""
        if self.model is not None or self.packs:
            self.model = None
            self.packs.clear()
            clear_device_cache()

    def acquire_ctc(
        self,
        model_id: str | None = None,
        device: str | None = None,
        batch_size: int | None = None,
    ):
        """Return a pooled CTCTranscriber kept warm across consecutive align jobs."""
        from .ctc import CTCTranscriber, DEFAULT_CTC_MODEL

        self.release_tts()
        eff_model = model_id or DEFAULT_CTC_MODEL
        eff_device = device or (self.device if str(self.device or "").lower() != "mlx" else None)
        key = (eff_model, eff_device, batch_size)
        if self.ctc_transcriber is not None and self.ctc_key == key:
            return self.ctc_transcriber
        self.release_ctc()
        tr = CTCTranscriber(model_id=eff_model, device=eff_device, batch_size=batch_size)
        self.ctc_transcriber = tr
        self.ctc_key = key
        return tr

    def release_ctc(self) -> None:
        """Free Wav2Vec2 CTC model before loading another heavy model."""
        if self.ctc_transcriber is not None:
            try:
                self.ctc_transcriber.unload()
            finally:
                self.ctc_transcriber = None
                self.ctc_key = None

    def release_all(self) -> None:
        """Release all heavy GPU/accelerator models (TTS + CTC) before running standalone ML jobs."""
        self.release_tts()
        self.release_ctc()
