"""Zero-ML book folder layout, TOML I/O, slug/path helpers, and atomic file primitives."""
from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import tempfile
import tomllib
from dataclasses import dataclass
from pathlib import Path
from typing import Iterable

DEFAULT_VOICE = "bm_lewis"
DEFAULT_LANG = "b"
DEFAULT_SPEED = 1.0
DEFAULT_PAUSES: dict[str, float] = {
    "heading": 1.0,
    "subheading": 0.8,
    "paragraph": 0.5,
    "section": 1.4,
    "chapter_start": 0.5,
    "chapter_end": 2.0,
}

_TOML_BAD_CTRL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
SAFE_SLUG_RE = re.compile(r"[a-zA-Z0-9._-]+")  # mirrors fsutil.ValidateSlug in the Go server


def env_get(suffix: str, default: str = "") -> str:
    """Read VARROVOX_<suffix>, falling back to legacy E2A_<suffix>."""
    for prefix in ("VARROVOX_", "E2A_"):
        v = os.environ.get(prefix + suffix)
        if v is not None and v != "":
            return v
    return default


def _default_root() -> Path:
    configured = env_get("ROOT")
    if configured:
        return Path(configured)
    pkg_parent = Path(__file__).resolve().parents[1]
    if (pkg_parent / "pyproject.toml").exists() or (pkg_parent / "lexicons").is_dir():
        return pkg_parent
    return Path.cwd()


def _default_lexicons(base_state_dir: Path) -> Path:
    configured = env_get("LEXICONS_DIR")
    if configured:
        return Path(configured)
    candidate = base_state_dir / "lexicons"
    if candidate.is_dir():
        return candidate
    bundled = Path(__file__).resolve().parent / "_bundled_lexicons"
    if bundled.is_dir():
        return bundled
    return candidate


ROOT = _default_root()
_DATA_DIR = env_get("DATA_DIR")
_BASE_STATE_DIR = Path(_DATA_DIR) if _DATA_DIR else ROOT

BOOKS = Path(env_get("BOOKS_DIR") or (_BASE_STATE_DIR / "books"))
LEXICONS = _default_lexicons(_BASE_STATE_DIR)
CACHE = Path(env_get("CACHE_DIR") or (_BASE_STATE_DIR / "cache"))

MAX_SLUG_LEN = 80
MAX_SAFE_NAME_CHARS = 120
MAX_SAFE_NAME_BYTES = 200


def slugify(s: str) -> str:
    return re.sub(r"[^a-z0-9]+", "-", s.lower().replace("’", "").replace("'", "")).strip("-")


def book_slug(title: str) -> str:
    """Slug for a book directory. Never empty and bounded to avoid OS filename length limits."""
    raw = slugify(title)
    if not raw:
        return "book-" + hashlib.sha1(title.encode("utf-8")).hexdigest()[:10]
    if len(raw) > MAX_SLUG_LEN:
        h = hashlib.sha1(title.encode("utf-8")).hexdigest()[:8]
        prefix = raw[: MAX_SLUG_LEN - len(h) - 1].rstrip("-") or "book"
        return f"{prefix}-{h}"
    return raw


def validate_slug(slug: str) -> str:
    if slug in ("", ".", "..") or len(slug) > 128 or not SAFE_SLUG_RE.fullmatch(slug):
        raise ValueError(f"invalid slug {slug!r}")
    return slug


def safe_name(s: str) -> str:
    cleaned = re.sub(r'[\\/:*?"<>|\x00-\x1f]', "-", (s or "").replace(": ", " - ")).strip(" .")
    if len(cleaned) > MAX_SAFE_NAME_CHARS:
        cleaned = cleaned[:MAX_SAFE_NAME_CHARS].rstrip(" .")
    while len(cleaned.encode("utf-8")) > MAX_SAFE_NAME_BYTES and cleaned:
        cleaned = cleaned[:-1].rstrip(" .")
    if cleaned in ("", ".", ".."):
        return "book"
    return cleaned


def chapter_slug_stem(
    index: int,
    title: str,
    used: set[str],
    *,
    width: int = 2,
    fallback: str = "chapter",
) -> str:
    """Return a unique numbered chapter filename stem like `01-the-beginning`."""
    base_slug = slugify(title.replace("Chapter ", "ch ")) or fallback
    if len(base_slug) > MAX_SLUG_LEN:
        h = hashlib.sha1(title.encode("utf-8")).hexdigest()[:6]
        base_slug = (base_slug[: MAX_SLUG_LEN - len(h) - 1].rstrip("-") or fallback) + "-" + h
    stem = f"{index:0{width}d}-{base_slug}"
    if stem in used:
        suffix = 2
        while f"{index:0{width}d}-{base_slug}-{suffix}" in used:
            suffix += 1
        stem = f"{index:0{width}d}-{base_slug}-{suffix}"
    used.add(stem)
    return stem


def sanitize_toml_ctrl(s: str) -> str:
    return _TOML_BAD_CTRL_RE.sub("", s)


def toml_str(s: str) -> str:
    # JSON allows raw 0x7F (DEL), whereas TOML 1.0 forbids unescaped 0x7F in basic strings.
    return json.dumps(s, ensure_ascii=False).replace("\x7f", "\\u007f")


def atomic_write_bytes(path: Path, data: bytes, *, mode: int | None = None) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=path.parent, suffix=".tmp")
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        if mode is not None:
            os.chmod(tmp_name, mode)
        os.replace(tmp_name, path)
    except BaseException:
        Path(tmp_name).unlink(missing_ok=True)
        raise


def atomic_write_text(path: Path, text: str, *, encoding: str = "utf-8") -> None:
    atomic_write_bytes(path, text.encode(encoding))


def atomic_write_json(path: Path, payload: object, *, indent: int | None = 2) -> None:
    encoded = json.dumps(payload, ensure_ascii=False, indent=indent)
    if indent is not None:
        encoded += "\n"
    atomic_write_text(path, encoded)


def emit_event(payload: dict) -> None:
    print(json.dumps(payload, ensure_ascii=False), flush=True)


def resolve_book_dir(ref: str, *, books_dir: Path | None = None) -> Path:
    if books_dir is not None:
        p = Path(ref)
        if p.is_absolute() and (p / "book.toml").exists():
            return p
        cand = books_dir / ref
        if (cand / "book.toml").exists():
            return cand
        if (p / "book.toml").exists():
            return p
        return cand
    d = Path(ref)
    if not (d / "book.toml").exists():
        d = BOOKS / ref
    return d


def read_book_toml(path: Path) -> dict:
    raw = path.read_text(encoding="utf-8")
    return tomllib.loads(sanitize_toml_ctrl(raw))


def format_pauses_toml(pauses: dict[str, float] | None = None, *, commented: bool = False) -> list[str]:
    vals = pauses if pauses is not None else DEFAULT_PAUSES
    header = "[pauses]             # seconds" if commented else "[pauses]"
    return [header, *(f"{k} = {v}" for k, v in vals.items())]


def write_book_toml(
    path: Path,
    *,
    header_comment: str,
    title: str,
    author: str,
    chapters: Iterable[tuple[str, str]],
    subtitle: str = "",
    narrator: str | None = None,
    audio_source: str | None = None,
    series: str = "",
    series_index: float = 0.0,
    source_epub: str | None = None,
    source_format: str | None = None,
    conversion_warnings: list[str] | None = None,
    year: int = 0,
    genre: str = "",
    language: str = "en",
    isbn: str = "",
    identifiers: list[str] | None = None,
    description: str = "",
    cover: str = "",
    voice: str = DEFAULT_VOICE,
    lang: str = DEFAULT_LANG,
    speed: float = DEFAULT_SPEED,
    lexicons: list[str] | None = None,
    include_pauses: bool = False,
    commented_defaults: bool = False,
) -> None:
    """Serialize a canonical `book.toml` atomically."""
    safe_comment = re.sub(r"[\x00-\x1f\x7f]+", " ", header_comment)
    lines = [
        f"# {safe_comment}",
        f"title = {toml_str(sanitize_toml_ctrl(title))}",
        f"subtitle = {toml_str(sanitize_toml_ctrl(subtitle))}",
        f"author = {toml_str(sanitize_toml_ctrl(author))}",
    ]
    if narrator is not None:
        lines.append(f"narrator = {toml_str(sanitize_toml_ctrl(narrator))}")
    if audio_source is not None:
        lines.append(f"audio_source = {toml_str(sanitize_toml_ctrl(audio_source))}")
    series_clean = sanitize_toml_ctrl(series)
    if series_clean:
        lines.append(f"series = {toml_str(series_clean)}")
        if series_index > 0:
            idx_val = int(series_index) if float(series_index).is_integer() else series_index
            lines.append(f"series_index = {idx_val}")
    if source_epub:
        lines.append(f"source_epub = {toml_str(source_epub)}")
    if source_format and source_format != "epub":
        lines.append(f"source_format = {toml_str(sanitize_toml_ctrl(source_format))}")
    if conversion_warnings:
        warns = "[" + ", ".join(toml_str(sanitize_toml_ctrl(w)) for w in conversion_warnings) + "]"
        lines.append(f"conversion_warnings = {warns}")

    ids_toml = "[" + ", ".join(toml_str(sanitize_toml_ctrl(x)) for x in (identifiers or [])) + "]"
    lex_toml = "[" + ", ".join(toml_str(sanitize_toml_ctrl(x)) for x in (lexicons or [])) + "]"
    lines += [
        f"year = {int(year)}",
        f"genre = {toml_str(sanitize_toml_ctrl(genre))}",
        f"language = {toml_str(sanitize_toml_ctrl(language or 'en'))}",
        f"isbn = {toml_str(sanitize_toml_ctrl(isbn))}",
        f"identifiers = {ids_toml}",
        f"description = {toml_str(sanitize_toml_ctrl(description))}",
        f"cover = {toml_str(sanitize_toml_ctrl(cover))}",
        "",
    ]
    if commented_defaults:
        lines += [
            f"voice = {toml_str(voice)}   # Kokoro voice (bm_* / bf_* British, am_* / af_* American)",
            f"lang = {toml_str(lang)}           # G2P dialect: \"a\" American, \"b\" British (match the voice)",
            f"speed = {speed}",
            f"lexicons = {lex_toml}        # shared files in lexicons/<name>.toml; this book's lexicon.toml is applied last",
        ]
    else:
        lines += [
            f"voice = {toml_str(voice)}",
            f"lang = {toml_str(lang)}",
            f"speed = {speed}",
            f"lexicons = {lex_toml}",
        ]
    if include_pauses:
        lines.append("")
        lines.extend(format_pauses_toml(commented=commented_defaults))
    for cname, cfile in chapters:
        lines += ["", "[[chapters]]", f"title = {toml_str(cname)}", f"file = {toml_str(cfile)}"]
    atomic_write_text(path, "\n".join(lines) + "\n")


def patch_book_toml(
    path: Path,
    updates: dict[str, str],
    *,
    after_key: str = "author",
    only_if_empty: set[str] | None = None,
) -> None:
    """In-place upsert of top-level TOML key/value lines while preserving user edits and comments.

    `updates` maps TOML key names to already-formatted TOML value strings (e.g. `toml_str(...)`).
    Uses callable `re.sub` replacements so backslashes in values are never interpreted as escapes.
    """
    if not path.exists():
        return
    text = path.read_text(encoding="utf-8")
    empty_only = only_if_empty or set()

    for key, value_toml in updates.items():
        replacement = f"{key} = {value_toml}"
        if key in empty_only:
            empty_pat = re.compile(rf'(?m)^{re.escape(key)}\s*=\s*""\s*$')
            if empty_pat.search(text):
                text = empty_pat.sub(lambda _m, r=replacement: r, text, count=1)
            continue
        pat = re.compile(rf"(?m)^{re.escape(key)}\s*=.*$")
        if pat.search(text):
            text = pat.sub(lambda _m, r=replacement: r, text, count=1)
            continue
        anchor = re.compile(rf"(?m)^({re.escape(after_key)}\s*=.*)$")
        if anchor.search(text):
            text = anchor.sub(lambda m, r=replacement: f"{m.group(1)}\n{r}", text, count=1)
        else:
            text = f"{replacement}\n" + text

    atomic_write_text(path, text)


def load_segments_index(book: "Book") -> dict[str, dict]:
    if not book.segments_path.exists():
        return {}
    data = json.loads(book.segments_path.read_text(encoding="utf-8"))
    return {s["id"]: s for s in data.get("segments", []) if s.get("id")}


def publish_output_dir(book: "Book", format_dir: str) -> Path:
    m = book.meta
    author = safe_name(m.get("author") or "Unknown Author")
    title = m["title"]
    title_dir = safe_name(f"{title} ({m['year']})" if m.get("year") else title)
    return book.out / format_dir / author / title_dir


def clear_stale_outputs(book_or_dir: "Book | Path", *, include_audio: bool = False) -> None:
    out_dir = book_or_dir.out if isinstance(book_or_dir, Book) else (Path(book_or_dir) / "out")
    names = ("audio", "wav", "m4b", "mp3", "readaloud") if include_audio else ("wav", "m4b", "mp3", "readaloud")
    for name in names:
        stale_dir = out_dir / name
        if stale_dir.exists():
            shutil.rmtree(stale_dir, ignore_errors=True)


@dataclass
class Book:
    dir: Path
    meta: dict

    @classmethod
    def load(cls, ref: str | Path, *, books_dir: Path | None = None) -> "Book":
        d = resolve_book_dir(str(ref), books_dir=books_dir)
        return cls(d.resolve(), read_book_toml(d / "book.toml"))

    @property
    def chapters(self) -> list[dict]:
        raw = self.meta.get("chapters")
        return raw if isinstance(raw, list) else []

    @property
    def out(self) -> Path:
        return self.dir / "out"

    @property
    def original_epub(self) -> Path:
        local = self.dir / "original.epub"
        if local.exists():
            return local
        src = str(self.meta.get("source_epub") or "").strip()
        if src:
            return Path(src)
        return local

    @property
    def segments_path(self) -> Path:
        return self.dir / "segments.json"

    @property
    def xhtml_dir(self) -> Path:
        return self.dir / "xhtml"

    @property
    def alignment_path(self) -> Path:
        return self.out / "alignment.json"

    @property
    def scan_json_path(self) -> Path:
        return self.dir / "scan.json"

    @property
    def source_audio_dir(self) -> Path:
        return self.dir / "source_audio"

    @property
    def audio_source(self) -> str:
        """Return `'imported'` for human-narrated/paired audiobooks, or `'tts'` (default)."""
        return str(self.meta.get("audio_source") or "tts").strip().lower() or "tts"

    @property
    def narrator(self) -> str:
        return str(self.meta.get("narrator") or "").strip()

    @property
    def has_epub(self) -> bool:
        return self.original_epub.exists() and self.segments_path.exists()

    def script(self, chapter: dict) -> Path:
        script_root = (self.dir / "script").resolve()
        cand = (script_root / str(chapter["file"])).resolve()
        if not cand.is_relative_to(script_root) or cand == script_root:
            raise ValueError(f"Chapter script path escapes book directory: {chapter.get('file')!r}")
        return self.dir / "script" / chapter["file"]

    @staticmethod
    def chapter_stem(chapter: dict) -> str:
        return Path(chapter["file"]).stem

    def chapter_wav(self, index_or_chapter: int | dict) -> Path:
        ch = index_or_chapter if isinstance(index_or_chapter, dict) else self.chapters[index_or_chapter]
        return self.out / "wav" / f"{self.chapter_stem(ch)}.wav"

    def existing_chapter_wav(self, index: int) -> Path:
        """Stem-named WAV path, falling back to legacy NN.wav for pre-M1 books."""
        stem_path = self.chapter_wav(index)
        if stem_path.exists():
            return stem_path
        legacy = self.out / "wav" / f"{index + 1:02d}.wav"
        return legacy if legacy.exists() else stem_path

    def chapter_audio(self, index_or_chapter: int | dict) -> Path:
        ch = index_or_chapter if isinstance(index_or_chapter, dict) else self.chapters[index_or_chapter]
        return self.out / "audio" / f"{self.chapter_stem(ch)}.m4a"

    def existing_chapter_source(self, index: int) -> Path:
        """Return existing WAV if present, else existing chapter M4A (for imported/paired books)."""
        wav = self.existing_chapter_wav(index)
        if wav.exists():
            return wav
        m4a = self.chapter_audio(index)
        if m4a.exists():
            return m4a
        return wav

    def lexicon_paths(self, lexicons_dir: Path | None = None, *, ignore_missing: bool = False) -> list[Path]:
        base = (lexicons_dir if lexicons_dir is not None else LEXICONS).resolve()
        paths: list[Path] = []
        for name in self.meta.get("lexicons", []):
            raw_name = str(name or "").strip()
            if not raw_name or "/" in raw_name or "\\" in raw_name or ".." in raw_name or "\x00" in raw_name:
                raise ValueError(f"Invalid shared lexicon name: {name!r}")
            cand = (base / f"{raw_name}.toml").resolve()
            if not cand.is_relative_to(base):
                raise ValueError(f"Shared lexicon path escapes lexicons dir: {name!r}")
            paths.append(cand)
        if ignore_missing:
            paths = [p for p in paths if p.exists()]
        own = self.dir / "lexicon.toml"
        return paths + ([own] if own.exists() else [])

    def pause(self, kind: str) -> float:
        import math

        default = float(DEFAULT_PAUSES[kind])
        pauses = self.meta.get("pauses")
        raw = pauses.get(kind, default) if isinstance(pauses, dict) else default
        try:
            val = float(raw)
        except (TypeError, ValueError):
            return default
        if not math.isfinite(val):
            return default
        return max(0.0, min(val, 30.0))
