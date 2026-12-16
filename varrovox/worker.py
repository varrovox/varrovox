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
import os
import re
import sys
import traceback
from pathlib import Path

from .align import pair_and_align
from .audiobook import import_audio
from .book import BOOKS, Book, validate_slug
from .convert import needs_conversion
from .ctc import DEFAULT_CTC_MODEL
from .device import format_exception
from .epub import extract_with_info
from .package import package
from .prep import prep_book
from .render import proof, render, say
from .runtime import ModelPool
from .scan import scan


_SAFE_MODEL_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*(?:/[A-Za-z0-9][A-Za-z0-9._-]*)?$")


def _validate_model_id(raw: object) -> str:
    val = str(raw or "").strip()
    if not val:
        return DEFAULT_CTC_MODEL
    if ".." in val or not _SAFE_MODEL_ID_RE.match(val):
        raise ValueError(f"Invalid alignment model identifier: {val!r}")
    return val


def _handle(req: dict, pool: ModelPool, send_progress, *, books_dir: Path | None = None):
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
        info = extract_with_info(epub_path, slug=slug, force=force, copy_epub=copy_epub, books_dir=books_dir)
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
            books_dir=books_dir,
            emit=send_progress,
        )
        return {"book_dir": str(book_dir), "slug": book_dir.name}

    if cmd == "align":
        raw_audio = req.get("audio") or []
        if isinstance(raw_audio, str):
            raw_audio = [raw_audio]
        audio_paths = [Path(x) for x in raw_audio if x]
        raw_track_ids = req.get("track_ids") or []
        track_ids = [str(x) for x in raw_track_ids if x] or None
        epub_raw = req.get("epub")
        model_id = _validate_model_id(req.get("model"))
        book_ref_raw = req.get("book")
        book_ref = validate_slug(str(book_ref_raw)) if book_ref_raw else None
        slug_raw = req.get("slug")
        align_slug = validate_slug(str(slug_raw)) if slug_raw else None
        batch_size = req.get("batch_size")
        transcriber = pool.acquire_ctc(model_id=model_id, device=req.get("device"), batch_size=batch_size)
        return pair_and_align(
            book_ref=book_ref,
            epub_path=Path(epub_raw) if epub_raw else None,
            audio_inputs=audio_paths,
            slug=align_slug,
            force_extract=bool(req.get("force", False)),
            copy_epub=bool(req.get("copy_epub", True)),
            zero_copy=bool(req.get("zero_copy", False)),
            track_ids=track_ids,
            model_id=model_id,
            device=transcriber.device,
            batch_size=batch_size,
            narrator=req.get("narrator"),
            use_cache=bool(req.get("use_cache", True)),
            transcriber=transcriber,
            books_dir=books_dir,
            json_progress=False,
            emit=send_progress,
        )

    slug = validate_slug(str(req.get("book") or ""))
    book = Book.load(slug, books_dir=books_dir)
    m = book.meta

    if cmd == "scan":
        tts = pool.acquire_tts(
            m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False, release_other=False
        )
        return scan(book, json_output=False, tts=tts)

    if cmd == "prep":
        pool.release_all()
        tts = pool.acquire_tts(
            m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False, release_other=False
        )
        return prep_book(book, emit=send_progress, tts=tts)

    if cmd == "say":
        voice = req.get("voice") or m["voice"]
        lang = req.get("lang") or m["lang"]
        speed = req.get("speed") if req.get("speed") is not None else m.get("speed", 1.0)
        tts = pool.acquire_tts(voice, lang, speed, need_model=False)
        try:
            return say(
                book,
                req["text"],
                raw=bool(req.get("raw", False)),
                voice=voice,
                lang=lang,
                speed=speed,
                override=req.get("override"),
                out_path=req.get("out"),
                tts=tts,
            )
        finally:
            pool.sync_after(tts)

    if cmd == "proof":
        voice = req.get("voice") or m["voice"]
        lang = req.get("lang") or m["lang"]
        speed = req.get("speed") if req.get("speed") is not None else m.get("speed", 1.0)
        tts = pool.acquire_tts(voice, lang, speed, need_model=False)
        try:
            return proof(
                book,
                compare=bool(req.get("compare", True)),
                voice=voice,
                lang=lang,
                speed=speed,
                out_path=req.get("out"),
                tts=tts,
            )
        finally:
            pool.sync_after(tts)

    if cmd == "render":
        only_raw = req.get("only")
        only = {int(x) for x in only_raw} if only_raw else None
        tts = pool.acquire_tts(m["voice"], m["lang"], float(m.get("speed", 1.0)), need_model=False)
        try:
            return render(book, only=only, json_progress=False, tts=tts, emit=send_progress)
        finally:
            pool.sync_after(tts)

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


def serve_stdio(
    in_stream,
    out_stream,
    *,
    pool: ModelPool | None = None,
    books_dir: Path | None = None,
) -> None:
    """Serve NDJSON JSON-RPC worker requests from `in_stream` to `out_stream` until `shutdown` or EOF."""
    def write_msg(obj: dict):
        out_stream.write(json.dumps(obj, ensure_ascii=False) + "\n")
        out_stream.flush()

    active_pool = pool if pool is not None else ModelPool()
    write_msg({"type": "ready", "pid": os.getpid(), "books_dir": str(books_dir or BOOKS)})

    for raw_line in in_stream:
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

            data = _handle(req, active_pool, send_progress, books_dir=books_dir)
            write_msg({"id": req_id, "type": "result", "ok": True, "data": data})
        except SystemExit as ex:
            write_msg({"id": req_id, "type": "result", "ok": False, "error": format_exception(ex)})
        except Exception as ex:
            traceback.print_exc(file=sys.stderr)
            write_msg({"id": req_id, "type": "result", "ok": False, "error": format_exception(ex)})


def run_worker():
    """Run the stdio JSON-RPC loop until `shutdown` or EOF."""
    # Reserve real stdout for protocol JSON; route any stray prints/warnings to stderr
    proto_out = os.fdopen(os.dup(1), "w", encoding="utf-8", buffering=1)
    os.dup2(2, 1)
    sys.stdout = sys.stderr
    try:
        serve_stdio(sys.stdin, proto_out)
    finally:
        proto_out.close()
