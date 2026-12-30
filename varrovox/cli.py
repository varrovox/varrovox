"""varrovox: ebook -> audiobook (+ Readaloud EPUB3 with Media Overlays).

  varrovox extract EBOOK [--slug S] [--force] [--json]
      EPUB / AZW3 / MOBI / FB2 / DOCX / MD / TXT / HTML / RTF / PDF -> books/<slug>/
      (original.epub, book.toml, xhtml/, segments.json, source/, script/)
  varrovox import-audio AUDIO... [--slug S] [--title T] [--author A] [--narrator N] [--force] [--json]
      DRM-free audiobook (.m4b/.m4a/.mp3/.opus/.flac or folder) -> standalone audio-only book
  varrovox align [BOOK] [AUDIO...] [--epub EPUB] [--slug S] [--narrator N] [--model M] [--device D] [--no-cache] [--json]
      align an existing audiobook with an EPUB -> out/audio/<stem>.m4a + out/alignment.json
  varrovox scan BOOK [--json]
      prep report -> scan.txt + scan.json (unknown words, heteronyms, numbers, figure refs, IDs)
  varrovox prep BOOK [--offline] [--json]
      local non-LLM auto-prep proposals (IPA dictionary + neural G2P + ModernBERT + cleanup)
  varrovox say BOOK "text" [--raw]
      speak one line with the book's voice + lexicons (out/say.wav)
  varrovox proof BOOK [--compare]
      every lexicon example in one clip (out/proof.wav)
  varrovox render BOOK [--only 1,4] [--json]
      script/*.md -> out/wav/<stem>.wav + out/audio/<stem>.m4a + out/alignment.json
  varrovox package BOOK [--mp3] [--readaloud] [--readaloud-only] [--json]
      out/wav + out/audio -> M4B, optional MP3s, and optional Readaloud EPUB3 (SMIL)
  varrovox build BOOK [--mp3] [--readaloud] [--readaloud-only] [--only 1,4] [--json]
      render + package
  varrovox worker
      warm stdio JSON-RPC worker mode (used by varrovox-server)
  varrovox agent --url URL [--token-file PATH] [--name NAME] [--ac-only] [--idle-timeout 300]
      outbound pull-based remote render worker daemon (reads VARROVOX_WORKER_TOKEN or --token-file)

BOOK is a folder under books/ (e.g. the-histories) or a path.
"""
import argparse
import importlib.metadata
import json
import sys
from pathlib import Path


def _package_version() -> str:
    try:
        return importlib.metadata.version("varrovox")
    except importlib.metadata.PackageNotFoundError:
        return "0.1.0"


def main(argv=None):
    p = argparse.ArgumentParser(
        prog="varrovox",
        description=__doc__,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    p.add_argument("--version", action="version", version=f"%(prog)s {_package_version()}")
    sub = p.add_subparsers(dest="cmd", required=True)

    s = sub.add_parser("extract", help="extract an EPUB or convert AZW3/MOBI/FB2/DOCX/MD/TXT/HTML/RTF/PDF into a book")
    s.add_argument("epub", help="source ebook, document, or PDF file")
    s.add_argument("--slug")
    s.add_argument("--force", action="store_true", help="overwrite script/ and book.toml")
    s.add_argument("--json", action="store_true", help="emit NDJSON result to stdout")

    s = sub.add_parser("import-audio", help="import a standalone DRM-free audiobook (no EPUB required)")
    s.add_argument("audio", nargs="+", help="audio file(s) (.m4b/.m4a/.mp3/.opus/.flac) or audiobook folder")
    s.add_argument("--slug")
    s.add_argument("--title")
    s.add_argument("--author")
    s.add_argument("--narrator")
    s.add_argument("--force", action="store_true", help="overwrite existing book directory")
    s.add_argument("--json", action="store_true", help="emit NDJSON progress events to stdout")

    s = sub.add_parser("align", help="align an existing audiobook with an extracted book or EPUB")
    s.add_argument("inputs", nargs="*", help="[BOOK] [AUDIO...] (pass --epub to extract & align in one step)")
    s.add_argument("--book", help="existing extracted book slug or path (optional if given as first positional arg)")
    s.add_argument("--epub", help="source EPUB to extract (or attach to an existing audio-only book) before aligning")
    s.add_argument("--slug", help="book slug when extracting via --epub")
    s.add_argument("--force", action="store_true", help="overwrite existing script/ and book.toml when using --epub")
    s.add_argument("--narrator", help="override narrator name in book.toml / alignment.json")
    s.add_argument("--model", default=None, help="HuggingFace CTC acoustic model ID (default: wav2vec2-base-960h)")
    s.add_argument("--device", help="PyTorch device override (cuda, xpu, mps, cpu)")
    s.add_argument("--batch-size", type=int, help="batch size of 30s audio windows")
    s.add_argument("--no-cache", action="store_true", help="ignore cached ASR transcript and re-transcribe")
    s.add_argument("--json", action="store_true", help="emit NDJSON progress events to stdout")

    s = sub.add_parser("scan")
    s.add_argument("book")
    s.add_argument("--json", action="store_true", help="emit NDJSON summary to stdout")

    s = sub.add_parser("prep")
    s.add_argument("book")
    s.add_argument("--offline", action="store_true", help="skip downloading IPA dictionaries or HF models")
    s.add_argument("--json", action="store_true", help="emit proposal JSON to stdout")

    s = sub.add_parser("say")
    s.add_argument("book")
    s.add_argument("text")
    s.add_argument("--raw", action="store_true", help="skip lexicons")

    s = sub.add_parser("proof")
    s.add_argument("book")
    s.add_argument("--compare", action="store_true", help="play each example without the fix first")

    s = sub.add_parser("render")
    s.add_argument("book")
    s.add_argument("--only")
    s.add_argument("--json", action="store_true", help="emit NDJSON progress events to stdout")

    for name in ("package", "build"):
        s = sub.add_parser(name)
        s.add_argument("book")
        s.add_argument("--mp3", action="store_true", help="also package per-chapter MP3s")
        s.add_argument("--readaloud", action="store_true", help="also package Readaloud EPUB3 (Media Overlays)")
        s.add_argument("--readaloud-only", action="store_true", help="package Readaloud EPUB3 only (skip M4B)")
        s.add_argument("--json", action="store_true", help="emit NDJSON progress events to stdout")
        if name == "build":
            s.add_argument("--only")

    sub.add_parser("worker", help="warm stdio JSON-RPC worker mode")

    s = sub.add_parser("agent", help="outbound pull-based remote render worker daemon")
    s.add_argument("--url", help="Varrovox server base URL (or VARROVOX_AGENT_URL)")
    s.add_argument("--token", help="Bearer token matching server VARROVOX_WORKER_TOKEN (prefer --token-file or VARROVOX_WORKER_TOKEN env var)")
    s.add_argument("--token-file", help="Path to file containing the worker bearer token")
    s.add_argument("--worker-id", help="Stable worker identifier (default: slugified hostname)")
    s.add_argument("--name", help="Display name shown in Varrovox UI (default: hostname)")
    s.add_argument("--ac-only", action="store_true", help="On macOS, pause claiming while on battery power")
    s.add_argument("--idle-timeout", type=float, default=300.0, help="Seconds idle before unloading Kokoro weights (default: 300)")
    s.add_argument("--wait-sec", type=int, default=25, help="Long-poll claim duration in seconds (1..30, default: 25)")
    s.add_argument("--device", help="Synthesis backend/device override (mlx, mps, cuda, xpu, cpu)")
    s.add_argument(
        "--gpu-duty-cycle",
        type=float,
        default=None,
        help="Target GPU duty cycle (0.1..1.0) while user is active; 1.0 disables pacing (macOS default: 0.45, or VARROVOX_GPU_DUTY_CYCLE)",
    )
    s.add_argument(
        "--idle-after",
        type=float,
        default=None,
        help="Seconds of desktop user inactivity before ramping GPU to 100%% speed (or resuming --idle-only); 0 = always pace (default: 60, or VARROVOX_IDLE_AFTER)",
    )
    s.add_argument(
        "--pause-on-game",
        action="store_true",
        default=None,
        help="On Linux desktops, pause claiming and immediately yield/unload VRAM when a game or heavy GPU workload starts (or VARROVOX_AGENT_PAUSE_ON_GAME=1)",
    )
    s.add_argument(
        "--idle-only",
        action="store_true",
        default=None,
        help="Pause claiming new chapters and unload VRAM while the desktop user is active (or VARROVOX_AGENT_IDLE_ONLY=1)",
    )
    s.add_argument(
        "--no-low-priority",
        action="store_true",
        help="Keep default OS CPU/disk I/O priority instead of lowering background worker priority",
    )
    s.add_argument("--once", action="store_true", help="Process at most one poll/lease then exit")

    args = p.parse_args(argv)

    if args.cmd == "worker":
        from .worker import run_worker
        run_worker()
        return

    if args.cmd == "agent":
        from .agent import resolve_agent_token, run_agent
        from .book import env_get

        url = (args.url or env_get("AGENT_URL", "")).strip()
        token = resolve_agent_token(args.token, args.token_file)
        return run_agent(
            url=url,
            token=token,
            worker_id=args.worker_id,
            name=args.name,
            ac_only=args.ac_only,
            idle_timeout=args.idle_timeout,
            wait_sec=args.wait_sec,
            device=args.device,
            once=args.once,
            gpu_duty_cycle=args.gpu_duty_cycle,
            idle_after=args.idle_after,
            low_priority=not args.no_low_priority,
            pause_on_game=True if args.pause_on_game else None,
            idle_only=True if args.idle_only else None,
        )

    if args.cmd == "extract":
        from .epub import extract_with_info
        info = extract_with_info(Path(args.epub), args.slug, args.force)
        if args.json:
            payload = {
                "event": "extract_done",
                "book_dir": str(info.book_dir),
                "source_format": info.source_format,
            }
            if info.warnings:
                payload["warnings"] = info.warnings
            print(json.dumps(payload, ensure_ascii=False), flush=True)
        else:
            print(f"Extracted to {info.book_dir}")
            for w in info.warnings:
                print(f"Warning: {w}", file=sys.stderr)
        return

    if args.cmd == "import-audio":
        from .audiobook import import_audio
        from .book import emit_event
        emit = emit_event if args.json else None
        d = import_audio(
            [Path(x) for x in args.audio],
            slug=args.slug,
            force=args.force,
            title=args.title,
            author=args.author,
            narrator=args.narrator,
            emit=emit,
        )
        if not args.json:
            print(f"Imported audio-only book to {d}")
        return

    if args.cmd == "align":
        from .align import pair_and_align
        from .book import resolve_book_dir
        from .convert import ALL_EBOOK_EXTS
        from .ctc import DEFAULT_CTC_MODEL
        from .media import AUDIO_EXTS

        book_ref = args.book
        epub_path = Path(args.epub).expanduser() if args.epub else None
        audio_paths: list[Path] = []

        for idx, raw in enumerate(args.inputs):
            p = Path(raw).expanduser()
            # Allow `varrovox align book.epub audio_dir/` (or .azw3/.mobi/etc.) convenience syntax
            if epub_path is None and p.is_file() and p.suffix.lower() in ALL_EBOOK_EXTS:
                epub_path = p
                continue
            is_book_dir = (resolve_book_dir(raw) / "book.toml").exists() and (not p.exists() or p.is_dir())
            if idx == 0 and book_ref is None and is_book_dir and not (p.is_file() and p.suffix.lower() in AUDIO_EXTS):
                book_ref = raw
                continue
            audio_paths.append(p)

        pair_and_align(
            book_ref=book_ref,
            epub_path=epub_path,
            audio_inputs=audio_paths,
            slug=args.slug,
            force_extract=args.force,
            model_id=args.model or DEFAULT_CTC_MODEL,
            device=args.device,
            batch_size=args.batch_size,
            narrator=args.narrator,
            use_cache=not args.no_cache,
            json_progress=args.json,
        )
        return

    from .book import Book
    book = Book.load(args.book)

    if args.cmd == "scan":
        from .scan import scan
        scan(book, json_output=args.json)
    elif args.cmd == "prep":
        from .prep import prep_book
        res = prep_book(book, offline=True if args.offline else None)
        if args.json:
            print(json.dumps(res, ensure_ascii=False, indent=2), flush=True)
        else:
            st = res.get("stats", {})
            print(
                f"{len(res['lexicon'])} lexicon, {len(res['sentence_edits'])} edit, "
                f"{len(res['sentence_skips'])} skip proposals "
                f"(device={st.get('device')}, dict={st.get('dict_hits')}, g2p={st.get('g2p_hits')}, "
                f"heteronyms={st.get('heteronym_hits')}, cleanup={st.get('cleanup_hits')})"
            )
    elif args.cmd == "say":
        from .render import say
        res = say(book, args.text, raw=args.raw)
        print(res["phonemes"])
        print(f"-> {res['audio_path']}")
    elif args.cmd == "proof":
        from .render import proof
        res = proof(book, compare=args.compare)
        for item in res["entries"]:
            print(f"{item['word']:18s} {item['example']}\n{'':18s} {item['phonemes']}")
        print(f"-> {res['audio_path']}" + ("  (each example: before, then after)" if args.compare else ""))
    elif args.cmd in ("render", "build"):
        from .render import render
        only = {int(x) for x in args.only.split(",")} if args.only else None
        render(book, only, json_progress=args.json)
        if args.cmd == "build":
            from .package import package
            ra = args.readaloud or args.readaloud_only
            want_m4b = not args.readaloud_only and not (only and ra and not args.mp3)
            package(book, mp3=args.mp3, readaloud=ra, m4b=want_m4b, json_progress=args.json)
    elif args.cmd == "package":
        from .package import package
        ra = args.readaloud or args.readaloud_only
        package(book, mp3=args.mp3, readaloud=ra, m4b=not args.readaloud_only, json_progress=args.json)


if __name__ == "__main__":
    sys.exit(main())
