"""Warm-on-demand stdio JSON-RPC worker for the Go server.

Reads one JSON request per line on stdin and writes strictly pure NDJSON responses/progress
events to the original stdout fd (redirecting Python `sys.stdout` to `sys.stderr` so stray
library prints never corrupt the wire protocol).

Pools a single loaded Kokoro KModel + per-language Misaki G2P pipelines + voice packs in
memory so repeated `say` / `proof` previews run in ~100-200 ms, while Go shuts this process
down after idle timeout so resting server RAM stays ~25-40 MB.
"""
from __future__ import annotations

import json
import math
import os
import sys
import traceback
from pathlib import Path

import numpy as np
import soundfile as sf

from .align import CTCTranscriber, DEFAULT_CTC_MODEL, pair_and_align
from .audiobook import import_audio
from .book import BOOKS, Book, env_get
from .convert import needs_conversion
from .epub import extract_with_info
from .package import package
from .prep import prep_book
from .render import render
from .scan import scan
from .text import Lexicon, clean
from .tts import (
    REPO,
    SR,
    Kokoro,
    apply_edge_fade,
    clear_device_cache,
    load_voice_pack,
    parse_voice_spec,
    silence,
    soft_limit,
)


def format_exception(ex: BaseException) -> str:
    """Return a guaranteed non-empty, human-readable error string for worker RPC responses."""
    if isinstance(ex, SystemExit):
        code = ex.code
        if isinstance(code, str) and code.strip():
            return code.strip()
        if code is not None and code != "":
            return f"SystemExit({code!r})"
        return "SystemExit"
    cls = type(ex).__name__
    msg = str(ex).strip()
    if not msg:
        return cls
    if msg.startswith(f"{cls}:"):
        return msg
    return f"{cls}: {msg}"


class _ModelPool:
    """Lazy shared pool for G2P pipelines, KModel weights, voice packs, and CTC aligner."""

    def __init__(self):
        self.g2p_pipes: dict[str, object] = {}
        self.model = None
        self.device: str | None = env_get("DEVICE") or None
        self.packs: dict[str, object] = {}
        self.ctc_transcriber: CTCTranscriber | None = None
        self.ctc_key: tuple[str, str | None, int | None] | None = None

    def get_g2p(self, lang: str):
        pipe = self.g2p_pipes.get(lang)
        if pipe is None:
            from kokoro import KPipeline

            pipe = KPipeline(lang_code=lang, repo_id=REPO, model=False)
            self.g2p_pipes[lang] = pipe
        return pipe

    def get_tts(self, voice: str, lang: str, speed: float = 1.0, need_model: bool = False) -> Kokoro:
        if need_model:
            self.release_ctc()
        pipe = self.get_g2p(lang)
        pack = self.packs.get(voice) if self.model is not None else None
        tts = Kokoro(
            voice=voice,
            lang=lang,
            speed=speed,
            device=self.device,
            g2p_pipe=pipe,
            model=self.model,
            pack=pack,
        )
        if need_model and tts.model is None:
            tts._load_model()
            self.sync_after(tts)
        elif need_model and tts.pack is None:
            tts.pack = load_voice_pack(pipe, voice, tts.model.device)
            self.sync_after(tts)
        return tts

    def sync_after(self, tts: Kokoro):
        """Capture lazily loaded model/pack if `tts` loaded them on a cache miss."""
        if self.model is None and tts.model is not None:
            self.model = tts.model
            self.device = str(tts.model.device)
        if tts.pack is not None and tts.voice not in self.packs:
            self.packs[tts.voice] = tts.pack

    def release_tts(self):
        """Free Kokoro model & packs before loading a separate ML model (e.g. Wav2Vec2 on 4 GB GPUs)."""
        if self.model is not None or self.packs:
            self.model = None
            self.packs.clear()
            clear_device_cache()

    def get_ctc(
        self,
        model_id: str = DEFAULT_CTC_MODEL,
        device: str | None = None,
        batch_size: int | None = None,
    ) -> CTCTranscriber:
        """Return a pooled CTCTranscriber kept warm across consecutive align jobs."""
        self.release_tts()
        key = (model_id, device, batch_size)
        if self.ctc_transcriber is not None and self.ctc_key == key:
            return self.ctc_transcriber
        self.release_ctc()
        tr = CTCTranscriber(model_id=model_id, device=device, batch_size=batch_size)
        self.ctc_transcriber = tr
        self.ctc_key = key
        return tr

    def release_ctc(self):
        """Free Wav2Vec2 CTC model before loading Kokoro TTS (keeps 4 GB GPUs mutually exclusive)."""
        if self.ctc_transcriber is not None:
            try:
                self.ctc_transcriber.unload()
            finally:
                self.ctc_transcriber = None
                self.ctc_key = None


def _handle(req: dict, pool: _ModelPool, send_progress):
    cmd = req.get("cmd")
    if cmd == "ping":
        return {
            "ready": True,
            "model_loaded": pool.model is not None,
            "ctc_loaded": pool.ctc_transcriber is not None and pool.ctc_transcriber.model is not None,
        }

    if cmd == "extract":
        epub_path = Path(req["epub"])
        slug = req.get("slug") or None
        force = bool(req.get("force", False))
        copy_epub = bool(req.get("copy_epub", True))
        if needs_conversion(epub_path):
            fmt_label = epub_path.suffix.lstrip(".").upper()
            send_progress({"event": "extract_progress", "phase": "convert", "format": fmt_label})
        info = extract_with_info(epub_path, slug=slug, force=force, copy_epub=copy_epub)
        res = {
            "book_dir": str(info.book_dir),
            "slug": info.book_dir.name,
            "source_format": info.source_format,
        }
        if info.warnings:
            res["warnings"] = info.warnings
        return res

    if cmd == "import_audio":
        raw_audio = req.get("audio") or []
        if isinstance(raw_audio, str):
            raw_audio = [raw_audio]
        audio_paths = [Path(x) for x in raw_audio if x]
        book_dir = import_audio(
            audio_paths,
            slug=req.get("slug") or None,
            force=bool(req.get("force", False)),
            title=req.get("title") or None,
            author=req.get("author"),
            narrator=req.get("narrator"),
            emit=send_progress,
        )
        return {"book_dir": str(book_dir), "slug": book_dir.name}

    if cmd == "align":
        pool.release_tts()
        raw_audio = req.get("audio") or []
        if isinstance(raw_audio, str):
            raw_audio = [raw_audio]
        audio_paths = [Path(x) for x in raw_audio if x]
        raw_track_ids = req.get("track_ids") or []
        track_ids = [str(x) for x in raw_track_ids if x] or None
        epub_raw = req.get("epub")
        align_device = req.get("device") or (pool.device if str(pool.device or "").lower() != "mlx" else None)
        model_id = req.get("model") or DEFAULT_CTC_MODEL
        batch_size = req.get("batch_size")
        transcriber = pool.get_ctc(model_id=model_id, device=align_device, batch_size=batch_size)
        return pair_and_align(
            book_ref=req.get("book") or None,
            epub_path=Path(epub_raw) if epub_raw else None,
            audio_inputs=audio_paths,
            slug=req.get("slug") or None,
            force_extract=bool(req.get("force", False)),
            copy_epub=bool(req.get("copy_epub", True)),
            zero_copy=bool(req.get("zero_copy", False)),
            track_ids=track_ids,
            model_id=model_id,
            device=align_device,
            batch_size=batch_size,
            narrator=req.get("narrator"),
            use_cache=bool(req.get("use_cache", True)),
            transcriber=transcriber,
            json_progress=False,
            emit=send_progress,
        )

    book = Book.load(req["book"])
    m = book.meta

    if cmd == "scan":
        tts = pool.get_tts(m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False)
        return scan(book, json_output=False, tts=tts)

    if cmd == "prep":
        tts = pool.get_tts(m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False)
        return prep_book(book, emit=send_progress, tts=tts)

    if cmd == "say":
        text = req["text"]
        raw = bool(req.get("raw", False))
        voice = req.get("voice") or m["voice"]
        parse_voice_spec(voice)
        lang = req.get("lang") or m["lang"]
        speed = float(req.get("speed") or m.get("speed", 1.0))
        if not math.isfinite(speed) or speed < 0.5 or speed > 2.0:
            raise ValueError(f"Invalid speed: {speed!r}")
        override = req.get("override")
        extra_entries = [override] if isinstance(override, dict) and override.get("word") else None
        pool.release_ctc()
        tts = pool.get_tts(voice, lang, speed, need_model=False)
        try:
            if raw and not extra_entries:
                spoken = clean(text)
            else:
                lex_paths = [] if raw else book.lexicon_paths()
                spoken = Lexicon(lex_paths, lang, extra_entries=extra_entries).apply(clean(text))
            _, chunks = tts.phonemize(spoken)
            if not chunks:
                raise ValueError("No speakable text to synthesize")
            parts = [apply_edge_fade(tts.synth(ps)) for _, ps in chunks]
            audio = soft_limit(np.concatenate(parts)) if parts else np.zeros(0, np.float32)
        finally:
            pool.sync_after(tts)
        out_path = Path(req["out"]) if req.get("out") else (book.out / "say.wav")
        out_path.parent.mkdir(parents=True, exist_ok=True)
        sf.write(out_path, audio, SR, subtype="PCM_16")
        return {
            "phonemes": " ".join(ps for _, ps in chunks),
            "audio_path": str(out_path),
            "duration_ms": round(len(audio) * 1000 / SR),
        }

    if cmd == "proof":
        compare = bool(req.get("compare", True))
        voice = req.get("voice") or m["voice"]
        parse_voice_spec(voice)
        lang = req.get("lang") or m["lang"]
        speed = float(req.get("speed") or m.get("speed", 1.0))
        if not math.isfinite(speed) or speed < 0.5 or speed > 2.0:
            raise ValueError(f"Invalid speed: {speed!r}")
        pool.release_ctc()
        tts = pool.get_tts(voice, lang, speed, need_model=False)
        lex = Lexicon(book.lexicon_paths(), lang)
        parts = [silence(0.3)]
        entries = []
        try:
            for e in lex.entries.values():
                if not e.example:
                    continue
                if compare:
                    parts += [tts.speak(e.example), silence(0.5)]
                applied = lex.apply(e.example)
                _, chunks = tts.phonemize(applied)
                spoken_parts = [apply_edge_fade(tts.synth(ps)) for _, ps in chunks]
                if spoken_parts:
                    parts += [np.concatenate(spoken_parts), silence(1.0)]
                entries.append({
                    "word": e.word,
                    "example": e.example,
                    "phonemes": " ".join(ps for _, ps in chunks),
                })
        finally:
            pool.sync_after(tts)
        audio = soft_limit(np.concatenate(parts))
        out_path = Path(req["out"]) if req.get("out") else (book.out / "proof.wav")
        out_path.parent.mkdir(parents=True, exist_ok=True)
        sf.write(out_path, audio, SR, subtype="PCM_16")
        return {
            "audio_path": str(out_path),
            "entries": entries,
            "duration_ms": round(len(audio) * 1000 / SR),
        }

    if cmd == "render":
        only_raw = req.get("only")
        only = {int(x) for x in only_raw} if only_raw else None
        pool.release_ctc()
        tts = pool.get_tts(m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False)
        try:
            res = render(book, only=only, json_progress=False, tts=tts, emit=send_progress)
        finally:
            pool.sync_after(tts)
        return res

    if cmd == "package":
        mp3 = bool(req.get("mp3", False))
        readaloud = bool(req.get("readaloud", False))
        m4b = bool(req.get("m4b", True))
        m4b_out_raw = req.get("m4b_out_path")
        m4b_out_path = Path(m4b_out_raw) if m4b_out_raw else None
        artifacts = package(
            book,
            mp3=mp3,
            readaloud=readaloud,
            m4b=m4b,
            m4b_out_path=m4b_out_path,
            json_progress=False,
            emit=send_progress,
        )
        return {"artifacts": artifacts}

    raise ValueError(f"Unknown worker command: {cmd!r}")


def run_worker():
    """Run the stdio JSON-RPC loop until `shutdown` or EOF."""
    # Reserve real stdout for protocol JSON; route any stray prints/warnings to stderr
    proto_out = os.fdopen(os.dup(1), "w", encoding="utf-8", buffering=1)
    os.dup2(2, 1)
    sys.stdout = sys.stderr

    def write_msg(obj: dict):
        proto_out.write(json.dumps(obj, ensure_ascii=False) + "\n")
        proto_out.flush()

    pool = _ModelPool()
    write_msg({"type": "ready", "pid": os.getpid(), "books_dir": str(BOOKS)})

    for raw_line in sys.stdin:
        line = raw_line.strip()
        if not line:
            continue
        req_id = None
        try:
            req = json.loads(line)
            req_id = req.get("id")
            if req.get("cmd") == "shutdown":
                write_msg({"id": req_id, "type": "result", "ok": True, "data": {"bye": True}})
                break

            def send_progress(ev: dict):
                write_msg({"id": req_id, "type": "progress", "data": ev})

            data = _handle(req, pool, send_progress)
            write_msg({"id": req_id, "type": "result", "ok": True, "data": data})
        except SystemExit as ex:
            write_msg({"id": req_id, "type": "result", "ok": False, "error": format_exception(ex)})
        except Exception as ex:
            traceback.print_exc(file=sys.stderr)
            write_msg({"id": req_id, "type": "result", "ok": False, "error": format_exception(ex)})

    proto_out.close()
