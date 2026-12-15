"""Tests for Phase B zero-copy forced alignment (alignment.json v2 clips) and on-demand Readaloud EPUB3 export."""
from __future__ import annotations

import json
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

import numpy as np
import soundfile as sf

from varrovox import align as align_mod
from varrovox import audiobook as audiobook_mod
from varrovox import book as book_mod
from varrovox import epub as epub_mod
from varrovox import readaloud as readaloud_mod


def _write_two_chapter_epub(path: Path):
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("mimetype", "application/epub+zip", compress_type=zipfile.ZIP_STORED)
        zf.writestr(
            "META-INF/container.xml",
            """<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>""",
        )
        zf.writestr(
            "OEBPS/content.opf",
            """<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Zero Copy Saga</dc:title>
    <dc:creator>Ada Tester</dc:creator>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="ch2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="ch1"/>
    <itemref idref="ch2"/>
  </spine>
</package>""",
        )
        zf.writestr(
            "OEBPS/nav.xhtml",
            """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><nav epub:type="toc"><ol>
  <li><a href="ch1.xhtml">Chapter One</a></li>
  <li><a href="ch2.xhtml">Chapter Two</a></li>
</ol></nav></body>
</html>""",
        )
        zf.writestr(
            "OEBPS/ch1.xhtml",
            """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<body><h1>Chapter One</h1><p>Alpha bravo charlie delta echo foxtrot golf hotel india juliet.</p></body>
</html>""",
        )
        zf.writestr(
            "OEBPS/ch2.xhtml",
            """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<body><h1>Chapter Two</h1><p>Kilo lima mike november oscar papa quebec romeo sierra tango.</p></body>
</html>""",
        )


def _write_tone_m4a(path: Path, dur_sec: float = 4.0):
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


def _write_tone_vbr_mp3(path: Path, dur_sec: float = 4.0):
    sr = 22050
    t = np.linspace(0, dur_sec, int(sr * dur_sec), endpoint=False, dtype=np.float32)
    # Modulate amplitude & frequency so LAME produces genuine VBR frames
    samples = (0.04 * np.sin(2.0 * np.pi * (220.0 + 180.0 * t / max(dur_sec, 0.1)) * t)).astype(np.float32)
    wav_tmp = path.with_suffix(".wav")
    sf.write(wav_tmp, samples, sr, subtype="PCM_16")
    r = subprocess.run(
        ["ffmpeg", "-y", "-v", "error", "-i", str(wav_tmp), "-c:a", "libmp3lame", "-q:a", "5", str(path)],
        capture_output=True,
        text=True,
    )
    wav_tmp.unlink(missing_ok=True)
    if r.returncode != 0:
        raise RuntimeError(f"ffmpeg mp3 encode failed: {r.stderr}")


class _StubMultiTrackTranscriber:
    """Emits Chapter One words in track 0 [200..2600ms] and Chapter Two words spanning track 0 [3200..3900ms] -> track 1 [4100..6500ms]."""

    def transcribe_track(self, track, track_idx: int, on_progress=None):
        if track_idx == 0:
            ch1_words = ["chapter", "one", "alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliet"]
            out = []
            for i, w in enumerate(ch1_words):
                s = 200 + i * 200
                out.append(align_mod.AudioWord(w, s, s + 160, 0))
            # Start Chapter Two near the end of track 0 so Chapter Two spans across track 0 -> track 1!
            ch2_head = ["chapter", "two", "kilo", "lima"]
            for i, w in enumerate(ch2_head):
                s = 3200 + i * 180
                out.append(align_mod.AudioWord(w, s, s + 140, 0))
            return out
        ch2_tail = ["mike", "november", "oscar", "papa", "quebec", "romeo", "sierra", "tango"]
        out = []
        base = track.timeline_start_ms
        for i, w in enumerate(ch2_tail):
            s = base + 200 + i * 250
            out.append(align_mod.AudioWord(w, s, s + 180, 1))
        return out

    def unload(self):
        pass


class TestZeroCopyAlignAndReadaloud(unittest.TestCase):
    def test_zero_copy_align_v2_and_ondemand_readaloud(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            epub_path = root / "plex" / "books" / "ZeroCopySaga.epub"
            epub_path.parent.mkdir(parents=True)
            _write_two_chapter_epub(epub_path)

            t0 = root / "plex" / "audiobooks" / "Disc1.m4a"
            t1 = root / "plex" / "audiobooks" / "Disc2.m4a"
            t0.parent.mkdir(parents=True)
            _write_tone_m4a(t0, dur_sec=4.0)
            _write_tone_m4a(t1, dur_sec=4.0)

            books_dir = root / "books"
            books_dir.mkdir()

            with mock.patch.object(epub_mod, "BOOKS", books_dir), mock.patch.object(book_mod, "BOOKS", books_dir):
                bdir = epub_mod.extract(epub_path, slug="zero-copy-saga", copy_epub=False)
                self.assertFalse((bdir / "original.epub").exists())
                book = book_mod.Book.load(str(bdir))

                summary = align_mod.align_book(
                    book,
                    [t0, t1],
                    zero_copy=True,
                    track_ids=["t000", "t001"],
                    narrator="Human Narrator",
                    use_cache=False,
                    transcriber=_StubMultiTrackTranscriber(),
                )
                self.assertEqual(summary["aligned_chapters"], 2)

                # Zero audio files materialized under out/audio/
                out_audio = bdir / "out" / "audio"
                self.assertFalse(out_audio.exists() and any(out_audio.glob("*.m4a")), "zero-copy align must not write out/audio/*.m4a")

                # Validate alignment.json v2 schema and zero host path leakage
                al_raw = (bdir / "out" / "alignment.json").read_text(encoding="utf-8")
                self.assertNotIn(str(t0), al_raw, "alignment.json must not leak external host paths")
                self.assertNotIn(str(t1), al_raw, "alignment.json must not leak external host paths")
                al = json.loads(al_raw)
                self.assertEqual(al["version"], 2)
                self.assertEqual(al["source"], "external")
                self.assertEqual([tr["id"] for tr in al["tracks"]], ["t000", "t001"])
                self.assertEqual(len(al["chapters"]), 2)

                ch1, ch2 = al["chapters"]
                self.assertEqual(len(ch1["clips"]), 1)
                self.assertEqual(ch1["clips"][0]["track_id"], "t000")
                # Chapter 2 spans across t000 and t001 -> 2 clips with contiguous chapter_offset_ms!
                self.assertEqual(len(ch2["clips"]), 2)
                self.assertEqual(ch2["clips"][0]["track_id"], "t000")
                self.assertEqual(ch2["clips"][1]["track_id"], "t001")
                self.assertEqual(ch2["clips"][0]["chapter_offset_ms"], 0)
                clip0_dur = ch2["clips"][0]["track_end_ms"] - ch2["clips"][0]["track_start_ms"]
                self.assertEqual(ch2["clips"][1]["chapter_offset_ms"], clip0_dur)

                # Server-only external_tracks.json enables on-demand Readaloud EPUB3 export
                self.assertTrue((bdir / "out" / "external_tracks.json").exists())
                ra_path = readaloud_mod.package_readaloud(book_mod.Book.load(str(bdir)))
                self.assertTrue(ra_path.exists())
                # Still no persistent sliced files left under out/audio/
                self.assertFalse(out_audio.exists() and any(out_audio.glob("*.m4a")))

                with zipfile.ZipFile(ra_path, "r") as zf:
                    names = zf.namelist()
                    self.assertTrue(any(n.endswith(".smil") for n in names), f"missing SMIL in {names}")
                    audio_entries = [n for n in names if "varrovox-audio/" in n and n.endswith(".m4a")]
                    self.assertEqual(len(audio_entries), 2, f"expected 2 sliced .m4a entries, got {audio_entries}")

    def test_pair_and_align_unextracted_external_book_and_track_id_mismatch(self):
        """Regression C1 + H5: pair_and_align extracts an unextracted external EPUB cleanly,
        and align_book raises ValueError when track_ids count mismatches probed tracks."""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            epub_path = root / "plex" / "books" / "ZeroCopySaga.epub"
            epub_path.parent.mkdir(parents=True)
            _write_two_chapter_epub(epub_path)

            t0 = root / "plex" / "audiobooks" / "Disc1.m4a"
            t1 = root / "plex" / "audiobooks" / "Disc2.m4a"
            t0.parent.mkdir(parents=True)
            _write_tone_m4a(t0, dur_sec=4.0)
            _write_tone_m4a(t1, dur_sec=4.0)

            books_dir = root / "books"
            books_dir.mkdir()

            with mock.patch.object(epub_mod, "BOOKS", books_dir), mock.patch.object(book_mod, "BOOKS", books_dir):
                # C1: Call pair_and_align directly WITHOUT pre-extracting book.toml (passing book_ref="zero-copy-saga" AND slug="zero-copy-saga")
                with mock.patch.object(align_mod, "CTCTranscriber", return_value=_StubMultiTrackTranscriber()):
                    summary = align_mod.pair_and_align(
                        book_ref="zero-copy-saga",
                        epub_path=epub_path,
                        audio_inputs=[t0, t1],
                        slug="zero-copy-saga",
                        narrator="Human Narrator",
                        use_cache=False,
                        copy_epub=False,
                        zero_copy=True,
                        track_ids=["t000", "t001"],
                    )
                book_obj = book_mod.Book.load(str(books_dir / "zero-copy-saga"))
                self.assertEqual(summary["aligned_chapters"], 2)
                self.assertFalse((book_obj.dir / "original.epub").exists())
                self.assertTrue((book_obj.dir / "out" / "alignment.json").exists())

                # H5: Explicit track_ids length mismatch raises ValueError (fail closed)
                with self.assertRaises(ValueError):
                    align_mod.align_book(
                        book_obj,
                        [t0, t1],
                        zero_copy=True,
                        track_ids=["only-one"],
                        use_cache=False,
                        transcriber=_StubMultiTrackTranscriber(),
                    )

    def test_zero_copy_align_materializes_mp3_tracks_for_exact_seeking(self):
        """External MP3 tracks must materialize per-chapter faststart .m4a files instead of
        zero-copy v2 clips, because raw VBR MP3 bitstreams cannot seek accurately in browsers."""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            epub_path = root / "plex" / "books" / "ZeroCopyMp3Saga.epub"
            epub_path.parent.mkdir(parents=True)
            _write_two_chapter_epub(epub_path)

            t0 = root / "plex" / "audiobooks" / "Disc1.mp3"
            t1 = root / "plex" / "audiobooks" / "Disc2.mp3"
            t0.parent.mkdir(parents=True)
            _write_tone_vbr_mp3(t0, dur_sec=4.0)
            _write_tone_vbr_mp3(t1, dur_sec=4.0)

            books_dir = root / "books"
            books_dir.mkdir()

            with mock.patch.object(epub_mod, "BOOKS", books_dir), mock.patch.object(book_mod, "BOOKS", books_dir):
                bdir = epub_mod.extract(epub_path, slug="zero-copy-mp3-saga", copy_epub=False)
                # Plant a stale external_tracks.json to verify upgrading cleans it up
                stale_ext = bdir / "out" / "external_tracks.json"
                stale_ext.parent.mkdir(parents=True, exist_ok=True)
                stale_ext.write_text('{"version": 1, "tracks": []}\n', encoding="utf-8")

                book = book_mod.Book.load(str(bdir))
                summary = align_mod.align_book(
                    book,
                    [t0, t1],
                    zero_copy=True,
                    track_ids=["t000", "t001"],
                    narrator="Human Narrator",
                    use_cache=False,
                    transcriber=_StubMultiTrackTranscriber(),
                )
                self.assertEqual(summary["aligned_chapters"], 2)
                self.assertFalse(summary["zero_copy"])
                self.assertFalse(stale_ext.exists(), "stale external_tracks.json should be removed when materializing .m4a")

                out_audio = bdir / "out" / "audio"
                m4as = sorted(p.name for p in out_audio.glob("*.m4a"))
                self.assertEqual(len(m4as), 2, f"expected 2 materialized .m4a chapter files, got {m4as}")
                for name in m4as:
                    self.assertGreater((out_audio / name).stat().st_size, 0)

                al_raw = (bdir / "out" / "alignment.json").read_text(encoding="utf-8")
                self.assertNotIn(str(t0), al_raw)
                self.assertNotIn(str(t1), al_raw)
                al = json.loads(al_raw)
                self.assertEqual(al["version"], 1)
                self.assertEqual(al["source"], "external")
                self.assertNotIn("tracks", al)
                self.assertEqual(len(al["chapters"]), 2)
                for ch in al["chapters"]:
                    self.assertTrue(ch["audio"].startswith("audio/") and ch["audio"].endswith(".m4a"))
                    self.assertNotIn("clips", ch)
                    self.assertGreater(ch["duration_ms"], 0)

                # Fail-closed track_ids check still holds even when MP3 triggers materialization
                with self.assertRaises(ValueError):
                    align_mod.align_book(
                        book,
                        [t0, t1],
                        zero_copy=True,
                        track_ids=["only-one"],
                        use_cache=False,
                        transcriber=_StubMultiTrackTranscriber(),
                    )

    def test_target_aac_bitrate_preserves_stereo_and_mp3_headroom(self):
        self.assertEqual(audiobook_mod._target_aac_bitrate(0, 1), "96k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(64_000, 1), "96k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(128_000, 1), "128k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(0, 2), "128k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(64_000, 2), "128k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(128_000, 2), "128k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(160_000, 2), "160k")
        self.assertEqual(audiobook_mod._target_aac_bitrate(320_000, 2), "192k")


if __name__ == "__main__":
    unittest.main()
