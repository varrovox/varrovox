"""Book folder layout and book.toml loading."""
import os
import re
import tomllib
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
_TOML_BAD_CTRL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")


def env_get(suffix: str, default: str = "") -> str:
    """Read VARROVOX_<suffix>, falling back to legacy E2A_<suffix>."""
    for prefix in ("VARROVOX_", "E2A_"):
        v = os.environ.get(prefix + suffix)
        if v is not None and v != "":
            return v
    return default


BOOKS = Path(env_get("BOOKS_DIR") or (ROOT / "books"))
LEXICONS = Path(env_get("LEXICONS_DIR") or (ROOT / "lexicons"))
CACHE = Path(env_get("CACHE_DIR") or (ROOT / "cache"))


@dataclass
class Book:
    dir: Path
    meta: dict

    @classmethod
    def load(cls, ref: str) -> "Book":
        d = Path(ref)
        if not (d / "book.toml").exists():
            d = BOOKS / ref
        raw = (d / "book.toml").read_text(encoding="utf-8")
        return cls(d.resolve(), tomllib.loads(_TOML_BAD_CTRL_RE.sub("", raw)))

    @property
    def chapters(self) -> list[dict]:
        return self.meta["chapters"]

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
    def series(self) -> str:
        return str(self.meta.get("series") or "").strip()

    @property
    def narrator(self) -> str:
        return str(self.meta.get("narrator") or "").strip()

    @property
    def has_epub(self) -> bool:
        return self.original_epub.exists() and self.segments_path.exists()

    def script(self, chapter: dict) -> Path:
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

    def lexicon_paths(self) -> list[Path]:
        paths = [LEXICONS / f"{name}.toml" for name in self.meta.get("lexicons", [])]
        own = self.dir / "lexicon.toml"
        return paths + ([own] if own.exists() else [])

    def pause(self, kind: str) -> float:
        defaults = {
            "heading": 1.0,
            "subheading": 0.8,
            "paragraph": 0.5,
            "section": 1.4,
            "sentence": 0.0,
            "chapter_start": 0.5,
            "chapter_end": 2.0,
        }
        return float(self.meta.get("pauses", {}).get(kind, defaults[kind]))
