"""Tests for Phase C M4B provenance metadata atoms, iTunes tag/cover preservation, permissions, and zero double-copy."""
from __future__ import annotations

import json
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import numpy as np
import soundfile as sf

from varrovox import book as book_mod
from varrovox import package as package_mod


def _write_tone_m4a(path: Path, dur_sec: float = 1.5):
    sr = 24000
    t = np.linspace(0, dur_sec, int(sr * dur_sec), endpoint=False, dtype=np.float32)
    samples = 0.05 * np.sin(2.0 * np.pi * 220.0 * t).astype(np.float32)
    wav_tmp = path.with_suffix(".wav")
    sf.write(wav_tmp, samples, sr, subtype="PCM_16")
    r = subprocess.run(
        ["ffmpeg", "-y", "-v", "error", "-i", str(wav_tmp), "-c:a", "aac", "-b:a", "64k", str(path)],
        capture_output=True,
        text=True,
    )
    wav_tmp.unlink(missing_ok=True)
    if r.returncode != 0:
        raise RuntimeError(f"ffmpeg failed: {r.stderr}")


def _write_cover_jpg(path: Path):
    r = subprocess.run(
        ["ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "color=c=orange:s=64x64:d=0.1", "-frames:v", "1", str(path)],
        capture_output=True,
        text=True,
    )
    if r.returncode != 0:
        raise RuntimeError(f"ffmpeg cover failed: {r.stderr}")


def _ffprobe_json(path: Path) -> dict:
    r = subprocess.run(
        ["ffprobe", "-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", "-show_chapters", str(path)],
        capture_output=True,
        text=True,
        check=True,
    )
    return json.loads(r.stdout)


class TestM4BProvenanceAndDirectPublish(unittest.TestCase):
    def test_package_preserves_itunes_tags_cover_art_permissions_and_stamps_freeform_provenance(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            books_dir = root / "books"
            bdir = books_dir / "the-hobbit"
            (bdir / "out" / "audio").mkdir(parents=True)
            _write_cover_jpg(bdir / "cover.jpg")
            (bdir / "book.toml").write_text(
                'title = "The Hobbit"\n'
                'author = "J.R.R. Tolkien"\n'
                'year = 1937\n'
                'cover = "cover.jpg"\n'
                'voice = "bm_lewis"\n'
                'lang = "b"\n'
                'speed = 1.0\n'
                '\n'
                '[[chapters]]\n'
                'title = "An Unexpected Party"\n'
                'file = "01-party.md"\n'
                '\n'
                '[[chapters]]\n'
                'title = "Roast Mutton"\n'
                'file = "02-mutton.md"\n',
                encoding="utf-8",
            )
            _write_tone_m4a(bdir / "out" / "audio" / "01-party.m4a", 1.2)
            _write_tone_m4a(bdir / "out" / "audio" / "02-mutton.m4a", 1.2)

            publish_dest = root / "plex-audiobooks" / "J.R.R. Tolkien" / "The Hobbit (1937)" / "The Hobbit.m4b"

            with mock.patch.object(book_mod, "BOOKS", books_dir):
                book = book_mod.Book.load(str(bdir))
                artifacts = package_mod.package(
                    book,
                    m4b=True,
                    mp3=False,
                    readaloud=False,
                    m4b_out_path=publish_dest,
                )

            self.assertEqual(Path(artifacts["m4b"]), publish_dest)
            self.assertTrue(publish_dest.exists())
            # Regression #2: published file must be readable by Plex/Jellyfin/ABS (mode 0644, not mkstemp 0600)
            mode = stat.S_IMODE(publish_dest.stat().st_mode)
            self.assertEqual(mode & 0o444, 0o444, f"published M4B mode {oct(mode)} is not world-readable")

            # Zero double-copy: books/<slug>/out/m4b/ must NOT be populated when m4b_out_path is given!
            local_m4b_dir = bdir / "out" / "m4b"
            self.assertFalse(local_m4b_dir.exists() and any(local_m4b_dir.rglob("*.m4b")))
            # No stray temp files left behind in publish folder
            self.assertEqual(list(publish_dest.parent.glob("*.tmp.m4b")), [])

            # Regression #1: MP4 uses standard iTunes `mdir` (`©nam`, `©ART`, `covr`) + freeform `----` atoms (NOT `mdta`)
            raw_bytes = publish_dest.read_bytes()
            self.assertIn(b"mdir", raw_bytes)
            self.assertIn(b"covr", raw_bytes)
            self.assertIn(b"\xa9nam", raw_bytes)
            self.assertIn(b"\xa9ART", raw_bytes)
            self.assertIn(b"----", raw_bytes)
            self.assertIn(b"com.apple.iTunes", raw_bytes)
            self.assertNotIn(b"mdta", raw_bytes)

            # Verify ffprobe reads BOTH embedded cover art, standard tags, chapters, AND provenance tags!
            probe = _ffprobe_json(publish_dest)
            streams = probe.get("streams") or []
            self.assertTrue(
                any(s.get("codec_type") == "video" and (s.get("disposition") or {}).get("attached_pic") == 1 for s in streams),
                f"missing embedded cover art attached_pic stream in {streams}",
            )
            tags = {k.lower(): v for k, v in (probe.get("format", {}).get("tags") or {}).items()}
            self.assertEqual(tags.get("varrovox_slug"), "the-hobbit", f"missing varrovox_slug in tags={tags}")
            self.assertEqual(tags.get("varrovox_source"), "tts", f"missing varrovox_source in tags={tags}")
            self.assertEqual(tags.get("varrovox_version"), "1", f"missing varrovox_version in tags={tags}")
            self.assertEqual(tags.get("title"), "The Hobbit")
            self.assertEqual(tags.get("artist"), "J.R.R. Tolkien")
            chapters = probe.get("chapters") or []
            self.assertEqual(len(chapters), 2)

            # Verify clean decode with zero ffmpeg warnings/errors (stco offsets valid!)
            dec = subprocess.run(
                ["ffmpeg", "-v", "error", "-i", str(publish_dest), "-f", "null", "-"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(dec.returncode, 0, f"ffmpeg decode failed: {dec.stderr}")
            self.assertEqual(dec.stderr.strip(), "", f"unexpected ffmpeg decode warnings: {dec.stderr}")

            # Atomic overwrite of an existing destination + aligned provenance tag
            (bdir / "book.toml").write_text(
                'audio_source = "imported"\n' + (bdir / "book.toml").read_text(encoding="utf-8"),
                encoding="utf-8",
            )
            with mock.patch.object(book_mod, "BOOKS", books_dir):
                book2 = book_mod.Book.load(str(bdir))
                package_mod.package(book2, m4b=True, mp3=False, readaloud=False, m4b_out_path=publish_dest)
            probe2 = _ffprobe_json(publish_dest)
            tags2 = {k.lower(): v for k, v in (probe2.get("format", {}).get("tags") or {}).items()}
            self.assertEqual(tags2.get("varrovox_slug"), "the-hobbit")
            self.assertEqual(tags2.get("varrovox_source"), "aligned")
            self.assertEqual(list(publish_dest.parent.glob("*.tmp.m4b")), [])


if __name__ == "__main__":
    unittest.main()
