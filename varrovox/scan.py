"""Prep report for the narration pass: what G2P will actually say for risky words.

Sections: words misaki doesn't know (espeak fallback), heteronyms with the phonemes chosen per
context, numbers and acronyms, figure/page references, symbols, and script segment-ID checks.
Writes both human-readable `<book>/scan.txt` and complete untruncated `<book>/scan.json`.
"""
from __future__ import annotations

import re
import sys
from collections import defaultdict

from .book import Book, atomic_write_json, atomic_write_text, emit_event, load_segments_index
from .heteronyms import HETERONYMS
from .phonemes import strip_links
from .text import Lexicon, parse_script_blocks
from .tts import track_g2p_fallbacks, voice_for

REFS = re.compile(
    r"\(\d+\)|\bphoto(graph)?s?\b|\bfig(ure|\.)\s*\d|\bpage\s+\d|\bsee (above|below)\b|"
    r"\bpictured\b|\bshown (here|above|below)\b|\billustrat",
    re.I,
)
SYMBOLS = re.compile(r"[%$°/&+#=@~^]|\d+\s*(?:ft|yd|yds|mph)\b|\d+(?:in|\")(?!\w)")


def snippet(text: str, word: str, width: int = 50, nth: int = 0) -> str:
    """Context around the nth whole-word occurrence of `word` in text."""
    hits = [m.start() for m in re.finditer(rf"(?<!\w){re.escape(word)}(?!\w)", text)] or [max(text.find(word), 0)]
    i = hits[min(nth, len(hits) - 1)]
    s = text[max(0, i - width): i + len(word) + width]
    return ("…" if i > width else "") + s + "…"


def scan(book: Book, json_output: bool = False, tts=None) -> dict:
    if tts is None:
        tts, lex = voice_for(book)
    else:
        lex = Lexicon(book.lexicon_paths(), book.meta["lang"])

    known_seg_ids = set(load_segments_index(book).keys())

    unknown: dict[str, dict] = defaultdict(lambda: {"n": 0, "ps": set(), "ctx": "", "occurrences": []})
    hetero: dict[str, dict[str, list[dict]]] = defaultdict(lambda: defaultdict(list))
    numeric: dict[str, dict] = defaultdict(lambda: {"n": 0, "ps": "", "ctx": "", "occurrences": []})
    refs: list[dict] = []
    symbols: list[dict] = []
    seen_script_ids: dict[str, str] = {}
    id_issues: list[dict] = []

    with track_g2p_fallbacks(tts) as fallback_words:
        for ch in book.chapters:
            tag = ch["file"].split("-", 1)[0] or ch["file"][:2]
            ch_file = ch["file"]
            for blk in parse_script_blocks(book.script(ch).read_text(encoding="utf-8")):
                if blk.kind == "section":
                    continue
                for ln in blk.lines:
                    sid = ln.seg_id
                    all_line_ids = ([sid] if sid else []) + list(ln.extra_ids)
                    for lid in all_line_ids:
                        if known_seg_ids and lid not in known_seg_ids:
                            id_issues.append({"kind": "unknown_id", "id": lid, "chapter_file": ch_file})
                        if lid in seen_script_ids:
                            id_issues.append({
                                "kind": "duplicate_id",
                                "id": lid,
                                "chapter_file": ch_file,
                                "first_chapter_file": seen_script_ids[lid],
                            })
                        else:
                            seen_script_ids[lid] = ch_file

                    spoken = lex.apply(ln.text, is_heading=(blk.kind in ("heading", "subheading")))
                    fallback_words.clear()
                    tokens, _ = tts.phonemize(spoken)
                    plain = strip_links(spoken)
                    seen = defaultdict(int)
                    for tk in tokens:
                        w = tk.text
                        if not re.search(r"[A-Za-z0-9]", w):
                            continue
                        nth, low = seen[w], w.lower()
                        seen[w] += 1
                        ps = tk.phonemes or "∅"
                        if w in fallback_words:
                            u = unknown[w]
                            u["n"] += 1
                            u["ps"].add(ps)
                            ctx = snippet(plain, w, nth=nth)
                            u["ctx"] = u["ctx"] or f"[{tag}] {ctx}"
                            u["occurrences"].append({
                                "chapter_file": ch_file,
                                "sentence_id": sid,
                                "text": w,
                                "phonemes": ps,
                                "context": ctx,
                            })
                        if low in HETERONYMS:
                            ctx = snippet(plain, w, 40, nth)
                            hetero[low][ps].append({
                                "chapter_file": ch_file,
                                "sentence_id": sid,
                                "text": w,
                                "phonemes": ps,
                                "context": ctx,
                                "display": f"[{tag}] {ctx}",
                            })
                        if re.search(r"\d", w) or (w.isupper() and len(w) > 1):
                            d = numeric[w]
                            d["n"] += 1
                            ctx = snippet(plain, w, 35, nth)
                            if not d["ctx"]:
                                d["ps"] = ps
                                d["ctx"] = f"[{tag}] {ctx}"
                            d["occurrences"].append({
                                "chapter_file": ch_file,
                                "sentence_id": sid,
                                "text": w,
                                "phonemes": ps,
                                "context": ctx,
                            })
                    ref_seen = defaultdict(int)
                    for m in REFS.finditer(plain):
                        tok = m.group(0)
                        ctx = snippet(plain, tok, 60, nth=ref_seen[tok])
                        ref_seen[tok] += 1
                        refs.append({
                            "chapter_file": ch_file,
                            "sentence_id": sid,
                            "match": tok,
                            "context": ctx,
                            "display": f"[{tag}] {ctx}",
                        })
                    sym_seen = defaultdict(int)
                    for m in SYMBOLS.finditer(plain):
                        tok = m.group(0)
                        ctx = snippet(plain, tok, 40, nth=sym_seen[tok])
                        sym_seen[tok] += 1
                        symbols.append({
                            "chapter_file": ch_file,
                            "sentence_id": sid,
                            "match": tok,
                            "context": ctx,
                            "display": f"[{tag}] {ctx}",
                        })

    if id_issues:
        print(
            f"warning: {len(id_issues)} segment ID issue(s) in script/ (see scan.txt / scan.json)",
            file=sys.stderr,
        )

    out = [
        f"# Scan: {book.meta['title']}  (voice {book.meta['voice']}, lang {book.meta['lang']}, "
        f"{len(lex.entries)} lexicon entries)",
        "",
        "## Unknown to misaki (espeak fallback)",
    ]
    for w, u in sorted(unknown.items(), key=lambda kv: -kv[1]["n"]):
        out.append(f"{w:22s} x{u['n']:<3d} {'/'.join(sorted(u['ps'])):22s} {u['ctx']}")
    out += ["", "## Heteronyms: phonemes chosen in context"]
    for w in sorted(hetero):
        for ps, occs in sorted(hetero[w].items(), key=lambda kv: -len(kv[1])):
            out.append(f"{w:12s} {ps:14s} x{len(occs):<3d} {occs[0]['display']}")
            if len(hetero[w]) > 1:
                out += [f"{'':31s} {o['display']}" for o in occs[1:3]]
    out += ["", "## Numbers and acronyms"]
    for w, d in sorted(numeric.items(), key=lambda kv: kv[0].lower()):
        out.append(f"{w:16s} x{d['n']:<3d} {d['ps']:28s} {d['ctx']}")
    out += ["", f"## Figure / page references ({len(refs)})"] + [r["display"] for r in refs]
    out += ["", f"## Symbols and units ({len(symbols)})"] + [s["display"] for s in symbols]
    if id_issues:
        out += ["", f"## Segment ID issues ({len(id_issues)})"] + [
            f"{iss['kind']:14s} {iss['id']:14s} {iss['chapter_file']}" for iss in id_issues
        ]
    atomic_write_text(book.dir / "scan.txt", "\n".join(out) + "\n")

    scan_json = {
        "version": 1,
        "title": book.meta["title"],
        "voice": book.meta["voice"],
        "lang": book.meta["lang"],
        "lexicon_entries": len(lex.entries),
        "unknown": [
            {
                "word": w,
                "count": u["n"],
                "phonemes": sorted(u["ps"]),
                "occurrences": u["occurrences"],
            }
            for w, u in sorted(unknown.items(), key=lambda kv: -kv[1]["n"])
        ],
        "heteronyms": [
            {
                "word": w,
                "variants": [
                    {
                        "phonemes": ps,
                        "count": len(occs),
                        "occurrences": [
                            {k: o[k] for k in ("chapter_file", "sentence_id", "text", "phonemes", "context")}
                            for o in occs
                        ],
                    }
                    for ps, occs in sorted(hetero[w].items(), key=lambda kv: -len(kv[1]))
                ],
            }
            for w in sorted(hetero)
        ],
        "numeric": [
            {
                "word": w,
                "count": d["n"],
                "phonemes": d["ps"],
                "occurrences": d["occurrences"],
            }
            for w, d in sorted(numeric.items(), key=lambda kv: kv[0].lower())
        ],
        "refs": [
            {k: r[k] for k in ("chapter_file", "sentence_id", "match", "context")}
            for r in refs
        ],
        "symbols": [
            {k: s[k] for k in ("chapter_file", "sentence_id", "match", "context")}
            for s in symbols
        ],
        "id_issues": id_issues,
    }
    atomic_write_json(book.scan_json_path, scan_json)

    summary = {
        "event": "scan_done",
        "unknown": len(unknown),
        "heteronyms": len(hetero),
        "numeric": len(numeric),
        "refs": len(refs),
        "symbols": len(symbols),
        "id_issues": len(id_issues),
        "scan_txt": str(book.dir / "scan.txt"),
        "scan_json": str(book.scan_json_path),
    }
    if json_output:
        emit_event(summary)
    else:
        print(
            f"{len(unknown)} unknown words, {len(hetero)} heteronyms, {len(numeric)} numbers/acronyms, "
            f"{len(refs)} figure refs, {len(symbols)} symbols -> {book.dir / 'scan.txt'} + scan.json"
        )
    return summary
