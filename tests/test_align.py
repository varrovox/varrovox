"""Unit & integration tests for audiobook probing, audio-only import, and EPUB forced alignment."""
from __future__ import annotations

import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import types
import unittest
import zipfile
from pathlib import Path
from unittest import mock

import numpy as np
import soundfile as sf

from varrovox import align, align_dp, audiobook, book as book_mod, ctc, epub as epub_mod, package as pkg_mod, runtime, worker
from tests.test_milestone1 import assert_valid_readaloud_epub


def _require_ffmpeg(tc: unittest.TestCase, *, need_ffprobe: bool = True) -> None:
    if not shutil.which("ffmpeg") or (need_ffprobe and not shutil.which("ffprobe")):
        tc.skipTest("ffmpeg/ffprobe not available")


def _make_m4a(path: Path, duration_s: float = 2.0, freq: int = 440, tags: dict[str, str] | None = None):
    cmd = [
        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
        "-f", "lavfi", "-i", f"sine=frequency={freq}:sample_rate=22050:duration={duration_s}",
    ]
    for k, v in (tags or {}).items():
        cmd += ["-metadata", f"{k}={v}"]
    cmd += ["-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", str(path)]
    subprocess.run(cmd, check=True)


def _make_test_epub(path: Path):
    """Build a minimal valid EPUB2 with unread Dramatis Personae + Part One + 2 story chapters."""
    container_xml = (
        '<?xml version="1.0" encoding="UTF-8"?>'
        '<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
        '<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>'
        "</container>"
    )
    opf_xml = """<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Flames of Test</dc:title>
    <dc:creator>Ben Tester</dc:creator>
    <dc:language>en</dc:language>
    <dc:date>2006</dc:date>
    <dc:identifier id="uid">urn:uuid:11111111-2222-3333-4444-555555555555</dc:identifier>
  </metadata>
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch0" href="Text/001.html" media-type="application/xhtml+xml"/>
    <item id="ch1" href="Text/002.html" media-type="application/xhtml+xml"/>
    <item id="ch2" href="Text/003.html" media-type="application/xhtml+xml"/>
    <item id="ch3" href="Text/004.html" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="ch0"/>
    <itemref idref="ch1"/>
    <itemref idref="ch2"/>
    <itemref idref="ch3"/>
  </spine>
</package>"""
    ncx_xml = """<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap>
    <navPoint id="np0" playOrder="1"><navLabel><text>DRAMATIS PERSONAE</text></navLabel><content src="Text/001.html"/></navPoint>
    <navPoint id="np1" playOrder="2"><navLabel><text>PART ONE</text></navLabel><content src="Text/002.html"/></navPoint>
    <navPoint id="np2" playOrder="3"><navLabel><text>ONE</text></navLabel><content src="Text/003.html"/></navPoint>
    <navPoint id="np3" playOrder="4"><navLabel><text>TWO</text></navLabel><content src="Text/004.html"/></navPoint>
  </navMap>
</ncx>"""
    ch0 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Dramatis Personae</title></head><body>
<h1>DRAMATIS PERSONAE</h1>
<p>Miltiades, Commander of the Athenian phalanx and strategist of the sixty-third coastal fleet.</p>
<p>Callimachus, Polemarch of the eastern assembly, keeper of ancient civic archives and decrees.</p>
<p>Aristides, Captain of the Tenth Tribal Regiment of Athens, veteran of Delos.</p>
</body></html>"""
    ch1 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Part One</title></head><body>
<h1>PART ONE</h1>
<h2>IRON HARBOR</h2>
</body></html>"""
    ch2 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>One</title></head><body>
<h1>ONE</h1>
<p>‘We held the ridge,’ said Marcus Valen, his steady voice carrying to the rear of the council room. ‘We held the ridge the morning that Darius steered his fleet toward the bay.’</p>
<p>From the rear of the council room, beside the bronze lamp of the harbor hall, Callimachus watched someone who truly believed in the words he was speaking.</p>
<p>As the chief chronicler of the Third Aegean Survey on Delos III, he admired that certainty.</p>
</body></html>"""
    ch3 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Two</title></head><body>
<h1>TWO</h1>
<p>Perfection was never a simple goal for the warriors standing in the quiet hall. Every blade gleamed under the bright lanterns of the vault.</p>
<p>They marched forward into the storm without fear or hesitation, knowing the long night had already begun.</p>
</body></html>"""

    with zipfile.ZipFile(path, "w") as z:
        z.writestr("mimetype", b"application/epub+zip", compress_type=zipfile.ZIP_STORED)
        z.writestr("META-INF/container.xml", container_xml)
        z.writestr("OEBPS/content.opf", opf_xml)
        z.writestr("OEBPS/toc.ncx", ncx_xml)
        z.writestr("OEBPS/Text/001.html", ch0)
        z.writestr("OEBPS/Text/002.html", ch1)
        z.writestr("OEBPS/Text/003.html", ch2)
        z.writestr("OEBPS/Text/004.html", ch3)


class _FakeTranscriber:
    def __init__(self, track_words: dict[int, list[ctc.AudioWord]]):
        self.track_words = track_words
        self.calls: list[int] = []
        self.unloaded = False

    def transcribe_track(self, track: audiobook.AudioTrack, track_idx: int, on_progress=None) -> list[ctc.AudioWord]:
        self.calls.append(track_idx)
        return list(self.track_words.get(track_idx, []))

    def unload(self):
        self.unloaded = True


class TestAudiobookProbingAndImport(unittest.TestCase):
    def test_natural_sort_and_multifile_import_and_m4b_package(self):
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            src_dir = tmp_p / "03. Galaxy Test"
            src_dir.mkdir()
            books_dir = tmp_p / "books"
            books_dir.mkdir()

            # Deliberately create tracks 1, 2, 10 to verify natural + track-tag ordering
            for trk, name in [(10, "Chapter 10.m4a"), (2, "Chapter 2.m4a"), (1, "Chapter 1.m4a")]:
                _make_m4a(
                    src_dir / name,
                    duration_s=1.2,
                    tags={
                        "album": "Galaxy Test  (Unabridged)",
                        "album_artist": "Alex Author",
                        "composer": "Jordan Narrator",
                        "title": f"Chapter {trk}",
                        "track": str(trk),
                        "date": "2017",
                    },
                )
            # Minimal valid 1x1 PNG sidecar cover
            (src_dir / "cover.png").write_bytes(
                bytes.fromhex(
                    "89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de"
                    "0000000c4944415408d763f8cfc000000301010018dd8db00000000049454e44ae426082"
                )
            )

            probe = audiobook.probe_audiobook([src_dir])
            self.assertEqual([t.path.name for t in probe.tracks], ["Chapter 1.m4a", "Chapter 2.m4a", "Chapter 10.m4a"])
            self.assertEqual(probe.title, "Galaxy Test")
            self.assertEqual(probe.author, "Alex Author")
            self.assertEqual(probe.narrator, "Jordan Narrator")
            self.assertEqual(probe.year, 2017)

            book_dir = audiobook.import_audio([src_dir], books_dir=books_dir)
            self.assertEqual(book_dir.name, "galaxy-test")
            b = book_mod.Book.load(str(book_dir))
            self.assertEqual(b.audio_source, "imported")
            self.assertEqual(b.narrator, "Jordan Narrator")
            self.assertFalse(b.has_epub)
            self.assertEqual(len(b.chapters), 3)
            self.assertTrue((book_dir / "cover.png").exists())

            al = json.loads(b.alignment_path.read_text(encoding="utf-8"))
            self.assertEqual(al["source"], "imported")
            self.assertEqual(len(al["chapters"]), 3)
            for ch in al["chapters"]:
                self.assertEqual(ch["segments"], [])
                self.assertGreater(ch["duration_ms"], 1000)
                self.assertTrue((b.out / ch["audio"]).exists())

            # Package M4B directly from out/audio/*.m4a without any WAVs
            arts = pkg_mod.package(b, m4b=True, mp3=False, readaloud=False)
            m4b_path = Path(arts["m4b"])
            self.assertTrue(m4b_path.exists())
            reprobed = audiobook.probe_track(m4b_path)
            self.assertEqual(len(reprobed.chapters), 3)
            self.assertEqual(reprobed.tags.get("composer"), "Jordan Narrator")
            self.assertNotIn("Kokoro", reprobed.tags.get("comment", ""))

    def test_probe_audiobook_rejects_audible_reels_and_mp3wrap_junk(self):
        phm_track = audiobook.AudioTrack(
            path=Path("/media/Alex Author/Orbital Rescue/Orbital Rescue.m4b"),
            duration_ms=1000,
            codec="aac",
            sample_rate=44100,
            channels=2,
            bit_rate=128000,
            tags={
                "title": "Orbital Rescue",
                "album": "https://m.media-amazon.com/images/I/ExampleClip01.mp4 |adbl| Synthetic promotional synopsis for orbital story.",
                "artist": "Alex Author",
                "album_artist": "Alex Author",
                "composer": "Morgan Voice",
                "series": "Skyward",
                "part": "3",
            },
        )
        with mock.patch.object(audiobook, "discover_audio_files", return_value=[phm_track.path]), \
             mock.patch.object(audiobook, "probe_track", return_value=phm_track):
            probe = audiobook.probe_audiobook([phm_track.path])
        self.assertEqual(probe.title, "Orbital Rescue")
        self.assertEqual(probe.author, "Alex Author")
        self.assertEqual(probe.narrator, "Morgan Voice")
        self.assertEqual(probe.series, "Skyward")
        self.assertEqual(probe.series_index, 3.0)

        mp3wrap_track = audiobook.AudioTrack(
            path=Path("/media/Christopher Marlowe/Edward II/Edward II.mp3"),
            duration_ms=1000,
            codec="mp3",
            sample_rate=44100,
            channels=1,
            bit_rate=64000,
            tags={
                "album": "http://mp3splt.sourceforge.net",
                "title": "Use Mp3Splt to obtain original tracks",
                "artist": "File wrapped with Mp3Wrap",
            },
        )
        with mock.patch.object(audiobook, "discover_audio_files", return_value=[mp3wrap_track.path]), \
             mock.patch.object(audiobook, "probe_track", return_value=mp3wrap_track):
            probe2 = audiobook.probe_audiobook([mp3wrap_track.path])
        self.assertEqual(probe2.title, "Edward II")
        self.assertEqual(probe2.author, "")


class TestAlignmentPipeline(unittest.TestCase):
    def test_normalize_words_numbers_roman_and_contractions(self):
        self.assertEqual(
            align_dp.normalize_words("As the 63rd Expedition on Delos III, Dr. Darius’s under-decks shone in 1984."),
            [
                "as", "the", "sixty", "third", "expedition", "on", "delos", "three",
                "doctor", "dariuss", "under", "decks", "shone", "in", "nineteen", "eighty", "four",
            ],
        )

    def test_ctc_frame_decoding_timestamps_and_long_blank_flush(self):
        id_to_char = {5: "H", 6: "I", 7: "T", 8: "O"}

        # 20 frames over 400 ms => 20 ms/frame, offset by timeline_offset_ms=1000
        words = ctc.decode_ctc_frames_to_words(
            np.array([0, 0, 5, 5, 0, 6, 4, 0, 0, 7, 8, 8, 0, 0, 0, 0, 0, 0, 0, 0], dtype=np.int32),
            blank_id=0,
            delim_id=4,
            id_to_char=id_to_char,
            duration_ms=400,
            timeline_offset_ms=1000,
            track_idx=0,
        )
        self.assertEqual([(w.word, w.start_ms, w.end_ms) for w in words], [("hi", 1040, 1120), ("to", 1180, 1240)])

        # Long blank silence without delimiter must flush so stray noise never glues across a music intro
        gap_frames = np.array([8] + [0] * 20 + [5, 6], dtype=np.int32)
        words_gap = ctc.decode_ctc_frames_to_words(
            gap_frames,
            blank_id=0,
            delim_id=4,
            id_to_char=id_to_char,
            duration_ms=len(gap_frames) * 20,
            timeline_offset_ms=0,
            track_idx=0,
        )
        self.assertEqual([(w.word, w.start_ms, w.end_ms) for w in words_gap], [("o", 0, 20), ("hi", 420, 460)])

    def test_end_to_end_alignment_skips_front_matter_slices_chapters_and_builds_readaloud(self):
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "flames.epub"
            _make_test_epub(epub_path)

            # Build a single monolithic 20s .m4a covering Audible intro + Part One + Ch 1 + Ch 2
            # (simulating an unchaptered M4B with skipped Dramatis Personae + misspelled proper nouns)
            audio_file = tmp_p / "flames.m4a"
            _make_m4a(
                audio_file,
                duration_s=20.0,
                tags={"album": "Flames of Test", "album_artist": "Alex Tester", "composer": "Jordan Narrator"},
            )

            spoken_sequence = [
                # 0.2s - 2.0s: Audiobook intro (not in EPUB)
                ("this", 200, 400), ("is", 400, 550), ("audible", 550, 900),
                ("read", 1100, 1300), ("by", 1300, 1450), ("jordan", 1450, 1700), ("narrator", 1700, 2000),
                # 3.0s - 4.2s: Part One / Iron Harbor (Dramatis Personae completely skipped!)
                ("pat", 3000, 3250), ("one", 3250, 3500), ("iron", 3600, 3850), ("harbor", 3850, 4200),
                # 5.5s - 16.0s: Chapter One (with misspelled Valen/Darius/Callimachus + split "some one")
                ("chapter", 5500, 5800), ("one", 5800, 6050),
                ("we", 6200, 6300), ("held", 6300, 6450), ("the", 6450, 6550), ("ridge", 6550, 6650),
                ("said", 6650, 6800), ("marcus", 6800, 7050), ("valin", 7050, 7300),
                ("his", 7300, 7450), ("steady", 7450, 7700), ("voice", 7700, 7900),
                ("carrying", 7900, 8100), ("to", 8100, 8250), ("the", 8250, 8400),
                ("rear", 8400, 8550), ("of", 8550, 8650), ("the", 8650, 8750), ("council", 8750, 8900), ("room", 8900, 9000),
                ("we", 9100, 9200), ("held", 9200, 9320), ("the", 9320, 9400), ("ridge", 9400, 9460), ("the", 9460, 9560),
                ("morning", 9560, 9700), ("that", 9700, 9820), ("darias", 9820, 10020), ("steered", 10020, 10180),
                ("his", 10180, 10280), ("fleet", 10280, 10440), ("toward", 10440, 10560),
                ("the", 10560, 10660), ("bay", 10660, 10950),
                ("from", 11050, 11180), ("the", 11180, 11260), ("rear", 11260, 11380), ("of", 11380, 11440),
                ("the", 11440, 11520), ("council", 11520, 11610), ("room", 11610, 11700), ("beside", 11700, 11820), ("the", 11820, 11880),
                ("bronze", 11880, 12020), ("lamp", 12020, 12180), ("of", 12180, 12240),
                ("the", 12240, 12300), ("harbor", 12300, 12460), ("hall", 12460, 12620),
                ("kalimakus", 12620, 12920), ("watched", 12920, 13040),
                ("some", 13040, 13140), ("one", 13140, 13220), ("who", 13220, 13300), ("truly", 13300, 13420),
                ("believed", 13420, 13560), ("in", 13560, 13620), ("the", 13620, 13680),
                ("words", 13680, 13800), ("he", 13800, 13860), ("was", 13860, 13940), ("speaking", 13940, 14100),
                ("as", 14200, 14280), ("the", 14280, 14340), ("chief", 14340, 14480), ("chronicler", 14480, 14640),
                ("of", 14640, 14700), ("the", 14700, 14760), ("third", 14760, 14900), ("aegean", 14900, 15050),
                ("survey", 15050, 15180), ("on", 15180, 15240), ("deloss", 15240, 15400), ("three", 15400, 15540),
                ("he", 15540, 15600), ("admired", 15600, 15740), ("that", 15740, 15840), ("certainty", 15840, 16050),
                # 16.8s - 19.6s: Chapter Two
                ("chapter", 16800, 17000), ("two", 17000, 17150),
                ("perfection", 17200, 17400), ("was", 17400, 17500), ("never", 17500, 17620), ("a", 17620, 17660),
                ("simple", 17660, 17780), ("goal", 17780, 17900), ("for", 17900, 17980), ("the", 17980, 18040),
                ("warriors", 18040, 18200), ("standing", 18200, 18340), ("in", 18340, 18400), ("the", 18400, 18460),
                ("quiet", 18460, 18580), ("hall", 18580, 18700),
                ("every", 18720, 18820), ("blade", 18820, 18940), ("gleamed", 18940, 19060),
                ("under", 19060, 19160), ("the", 19160, 19220), ("bright", 19220, 19320),
                ("lanterns", 19320, 19460), ("of", 19460, 19520), ("the", 19520, 19580), ("vault", 19580, 19700),
                ("they", 19710, 19760), ("marched", 19760, 19820), ("forward", 19820, 19880), ("into", 19880, 19920),
                ("the", 19920, 19950), ("storm", 19950, 19990),
            ]
            fake_words = [ctc.AudioWord(w, s, e, 0) for w, s, e in spoken_sequence]
            fake_tr = _FakeTranscriber({0: fake_words})

            books_dir = tmp_p / "books"
            bdir = epub_mod.extract(epub_path, slug="flames-of-test", books_dir=books_dir)
            # Plant stale Kokoro WAVs and old packaged exports to ensure align_book cleans them up
            for stale_rel in ("out/wav/01-old.wav", "out/m4b/old.m4b", "out/mp3/01.mp3", "out/readaloud/old.epub"):
                sp = bdir / stale_rel
                sp.parent.mkdir(parents=True, exist_ok=True)
                sp.write_bytes(b"stale-kokoro")

            b = book_mod.Book.load(bdir)
            align_events: list[dict] = []
            summary = align.align_book(b, [audio_file], transcriber=fake_tr, emit=align_events.append)

            start_evs = [e for e in align_events if e.get("event") == "align_start"]
            self.assertEqual(len(start_evs), 1)
            self.assertEqual(start_evs[0].get("title"), "Flames of Test")
            mat_evs = [e for e in align_events if e.get("event") == "align_materialize_start"]
            self.assertEqual(len(mat_evs), 1)
            self.assertEqual(mat_evs[0].get("total"), 3)
            self.assertFalse((bdir / "out" / "wav").exists())
            self.assertFalse((bdir / "out" / "m4b").exists())
            self.assertFalse((bdir / "out" / "mp3").exists())
            self.assertFalse((bdir / "out" / "readaloud").exists())

            # Dramatis Personae (chapter 1) should be skipped; Part One + One + Two aligned!
            self.assertEqual(summary["aligned_chapters"], 3)
            self.assertEqual(len(summary["unaligned_chapters"]), 1)
            self.assertIn("Dramatis", summary["unaligned_chapters"][0]["title"])
            self.assertGreaterEqual(summary["overall_match_pct"], 80.0)

            # Caller-supplied pooled transcriber must stay loaded for the next queued book
            self.assertFalse(fake_tr.unloaded)

            # Re-running with cache must NOT invoke transcriber again
            fake_tr.calls.clear()
            align.align_book(b, [audio_file], transcriber=fake_tr)
            self.assertEqual(fake_tr.calls, [])

            # Reload book.toml -> audio_source updated to "imported" & narrator populated
            b2 = book_mod.Book.load(bdir)
            self.assertEqual(b2.audio_source, "imported")
            self.assertEqual(b2.narrator, "Jordan Narrator")

            # Validate strictly monotonic segments inside alignment.json
            al = json.loads(b2.alignment_path.read_text(encoding="utf-8"))
            self.assertEqual(al["source"], "imported")
            self.assertEqual(len(al["chapters"]), 3)
            for ch in al["chapters"]:
                self.assertTrue((b2.out / ch["audio"]).exists())
                prev_s = -1
                for seg in ch["segments"]:
                    self.assertGreaterEqual(seg["start_ms"], prev_s)
                    self.assertGreater(seg["end_ms"], seg["start_ms"])
                    self.assertLessEqual(seg["end_ms"], ch["duration_ms"])
                    prev_s = seg["start_ms"]

            # Both Readaloud EPUB3 (SMIL) and M4B package must work seamlessly without WAVs
            arts = pkg_mod.package(b2, m4b=True, mp3=False, readaloud=True)
            assert_valid_readaloud_epub(self, Path(arts["readaloud"]), min_smil_files=3)
            self.assertTrue(Path(arts["m4b"]).exists())

    def test_upgrade_audio_only_book_with_epub(self):
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "flames.epub"
            _make_test_epub(epub_path)
            src_audio = tmp_p / "ch1.m4a"
            _make_m4a(
                src_audio,
                duration_s=8.0,
                tags={"album": "Flames of Test", "album_artist": "Alex Tester", "composer": "Jordan Narrator"},
            )

            spoken = [
                ("chapter", 200, 500), ("two", 500, 750),
                ("perfection", 900, 1200), ("was", 1200, 1350), ("never", 1350, 1550), ("a", 1550, 1600),
                ("simple", 1600, 1800), ("goal", 1800, 2000), ("for", 2000, 2150), ("the", 2150, 2250),
                ("warriors", 2250, 2500), ("standing", 2500, 2750), ("in", 2750, 2850), ("the", 2850, 2950),
                ("quiet", 2950, 3200), ("hall", 3200, 3450),
                ("every", 3600, 3800), ("blade", 3800, 4050), ("gleamed", 4050, 4300),
                ("under", 4300, 4500), ("the", 4500, 4600), ("bright", 4600, 4800),
                ("lanterns", 4800, 5100), ("of", 5100, 5200), ("the", 5200, 5300), ("vault", 5300, 5600),
            ]
            fake_tr = _FakeTranscriber({0: [ctc.AudioWord(w, s, e, 0) for w, s, e in spoken]})
            books_dir = tmp_p / "books"

            # 1. Start with standalone audio-only import
            bdir = audiobook.import_audio([src_audio], books_dir=books_dir)
            b = book_mod.Book.load(bdir)
            self.assertFalse(b.has_epub)
            self.assertEqual(b.narrator, "Jordan Narrator")

            # 2. Later attach EPUB & align against the existing book audio
            summary = align.pair_and_align(
                book_ref=bdir.name,
                epub_path=epub_path,
                transcriber=fake_tr,
                books_dir=books_dir,
            )
            self.assertEqual(summary["aligned_chapters"], 1)
            b_up = book_mod.Book.load(bdir)
            self.assertTrue(b_up.has_epub)
            self.assertEqual(b_up.audio_source, "imported")
            self.assertEqual(b_up.narrator, "Jordan Narrator")

            arts = pkg_mod.package(b_up, m4b=True, readaloud=True)
            assert_valid_readaloud_epub(self, Path(arts["readaloud"]), min_smil_files=1)

    def test_acoustic_boundary_snapping_for_unmatched_edge_words(self):
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            bdir = tmp_p / "books" / "snap"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Snap"\nauthor = "Author"\n[[chapters]]\ntitle = "Ch 1"\nfile = "01-ch.md"\n',
                encoding="utf-8",
            )
            (bdir / "original.epub").write_bytes(b"PK\x03\x04")
            (bdir / "segments.json").write_text(json.dumps({
                "version": 1,
                "segments": [
                    {"id": "p001-s0001", "spine_index": 0, "spine_href": "ch1.xhtml"},
                    {"id": "p001-s0002", "spine_index": 0, "spine_href": "ch1.xhtml"},
                ],
            }), encoding="utf-8")
            (bdir / "script" / "01-ch.md").write_text(
                "[p001-s0001] Hello world today my dear friend.\n"
                "[p001-s0002] Xyzzy marched forward boldly into dawn.\n",
                encoding="utf-8",
            )
            audio_file = tmp_p / "snap.m4a"
            _make_m4a(audio_file, duration_s=5.0)
            b = book_mod.Book.load(str(bdir))

            # Sentence 2 starts with unmatched sci-fi word "xyzzy" (transcribed as "blorpf" at 1400..1780ms)
            audio_words = [
                ctc.AudioWord("hello", 100, 250, 0),
                ctc.AudioWord("world", 260, 400, 0),
                ctc.AudioWord("today", 410, 550, 0),
                ctc.AudioWord("my", 560, 680, 0),
                ctc.AudioWord("dear", 690, 820, 0),
                ctc.AudioWord("friend", 830, 1000, 0),
                ctc.AudioWord("blorpf", 1400, 1780, 0),
                ctc.AudioWord("marched", 1820, 2100, 0),
                ctc.AudioWord("forward", 2120, 2400, 0),
                ctc.AudioWord("boldly", 2420, 2700, 0),
                ctc.AudioWord("into", 2720, 2950, 0),
                ctc.AudioWord("dawn", 2960, 3300, 0),
            ]
            align.align_book(b, [audio_file], transcriber=_FakeTranscriber({0: audio_words}), zero_copy=True, track_ids=["t0"], use_cache=False)
            al = json.loads(b.alignment_path.read_text(encoding="utf-8"))
            segs = al["chapters"][0]["segments"]
            self.assertEqual(len(segs), 2)
            # Second sentence snaps directly to acoustic AudioWord "blorpf" onset (1400 ms) relative to chapter clip start (0 ms)
            self.assertEqual(segs[1]["start_ms"], 1400)
            self.assertEqual(segs[1]["end_ms"], 3300)

    def test_import_audio_m4b_slice_copy_events_and_epub_collision(self):
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            meta_file = tmp_p / "ffmeta.txt"
            meta_file.write_text(
                ";FFMETADATA1\n"
                "album=Embedded Chapters Tale\n"
                "album_artist=Jane Author\n"
                "composer=Mark Narrator\n"
                "[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=3000\ntitle=Opening\n"
                "[CHAPTER]\nTIMEBASE=1/1000\nSTART=3000\nEND=6000\ntitle=Ending\n",
                encoding="utf-8",
            )
            m4b_path = tmp_p / "embedded.m4b"
            r = subprocess.run(
                [
                    "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
                    "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=6",
                    "-i", str(meta_file), "-map_metadata", "1", "-map", "0:a:0",
                    "-c:a", "aac", "-b:a", "64k", str(m4b_path),
                ],
                capture_output=True, text=True,
            )
            self.assertEqual(r.returncode, 0, r.stderr)

            events: list[dict] = []
            bdir = audiobook.import_audio([m4b_path], books_dir=tmp_p / "books", emit=events.append)
            start_evs = [e for e in events if e.get("event") == "import_start"]
            self.assertEqual(len(start_evs), 1)
            self.assertEqual(start_evs[0]["title"], "Embedded Chapters Tale")
            self.assertEqual(start_evs[0]["total"], 2)

            done_evs = [e for e in events if e.get("event") == "import_chapter_done"]
            self.assertEqual(sorted(e["completed"] for e in done_evs), [1, 2])

            al = json.loads((bdir / "out" / "alignment.json").read_text(encoding="utf-8"))
            b = book_mod.Book.load(str(bdir))
            self.assertEqual(b.meta["title"], "Embedded Chapters Tale")
            self.assertEqual(b.narrator, "Mark Narrator")
            self.assertEqual([c["title"] for c in b.chapters], ["Opening", "Ending"])
            self.assertEqual([c["title"] for c in al["chapters"]], ["Opening", "Ending"])
            for c in al["chapters"]:
                self.assertGreaterEqual(c["duration_ms"], 2500)

            # Collision with an existing EPUB book yields a friendly actionable message
            epub_clash_dir = tmp_p / "books" / "clash-book"
            epub_clash_dir.mkdir(parents=True)
            (epub_clash_dir / "book.toml").write_text('title = "Clash Book"\n', encoding="utf-8")
            (epub_clash_dir / "original.epub").write_bytes(b"PK\x03\x04")
            with self.assertRaises(FileExistsError) as ctx:
                audiobook.import_audio([m4b_path], slug="clash-book", books_dir=tmp_p / "books")
            self.assertIn("already in your library as an EPUB", str(ctx.exception))

    def test_streaming_window_batches_preserve_exact_samples(self):
        _require_ffmpeg(self, need_ffprobe=False)
        with tempfile.TemporaryDirectory() as tmp:
            wav_path = Path(tmp) / "stream_test.wav"
            # 11.0s at 16 kHz mono with a deterministic ramp so every window slice is uniquely verifiable
            total_n = 11 * 16000
            full = (np.arange(total_n, dtype=np.float32) / float(total_n) - 0.5).astype(np.float32)
            sf.write(wav_path, full, 16000, subtype="FLOAT")

            core_n = 3 * 16000
            margin_n = 1 * 16000
            streamed = []
            final_totals = []
            for batch, _proc, fin in audiobook.iter_audio_16k_mono_window_batches(
                wav_path,
                core_samples=core_n,
                margin_samples=margin_n,
                batch_size=2,
            ):
                streamed.extend(batch)
                if fin is not None:
                    final_totals.append(fin)

            self.assertEqual(final_totals, [total_n])
            # 11s with 3s core -> 4 windows: [0..4s], [2..7s], [5..10s], [8..11s]
            expected_specs = [
                (0, 4 * 16000, 0, margin_n),
                (2 * 16000, 7 * 16000, margin_n, margin_n),
                (5 * 16000, 10 * 16000, margin_n, margin_n),
                (8 * 16000, 11 * 16000, margin_n, 0),
            ]
            self.assertEqual(len(streamed), len(expected_specs))
            reconstructed = []
            for (sc, sl, sr, slen), (ws, we, el, er) in zip(streamed, expected_specs):
                self.assertEqual((sl, sr, slen), (el, er, we - ws))
                np.testing.assert_allclose(sc, full[ws:we], atol=1e-5)
                reconstructed.append(sc[sl : slen - sr])
            np.testing.assert_allclose(np.concatenate(reconstructed), full, atol=1e-5)

    def test_ctc_transcriber_batch_size_env_override(self):
        with mock.patch.dict(os.environ, {"VARROVOX_ALIGN_BATCH_SIZE": "6"}):
            self.assertEqual(ctc.CTCTranscriber(device="cpu").batch_size, 6)

    def test_model_pool_and_worker_align_mutual_exclusion(self):
        class _FakeTensor:
            def to(self, _device):
                return self

        class _FakeG2PPipe:
            def __init__(self, lang_code: str, repo_id: str = "", model: bool = False):
                self.lang_code = lang_code

            def load_single_voice(self, _name: str):
                return _FakeTensor()

        class _FakeKModel:
            def __init__(self, repo_id: str = ""):
                self.device = "cpu"
                self.vocab = {"a": 1}

            def to(self, device: str):
                self.device = device
                return self

            def eval(self):
                return self

        fake_kokoro = types.SimpleNamespace(KPipeline=_FakeG2PPipe, KModel=_FakeKModel)
        seen_transcribers: list[ctc.CTCTranscriber] = []

        def fake_pair_and_align(**kwargs):
            seen_transcribers.append(kwargs["transcriber"])
            return {"aligned_chapters": 2}

        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(sys.modules, {"kokoro": fake_kokoro}):
            pool = runtime.ModelPool(device="cpu", cache_root=Path(tmp))
            # 1. Warm TTS model via public acquire_tts
            tts1 = pool.acquire_tts("bm_lewis", "b", 1.0, need_model=True)
            self.assertIsNotNone(tts1.model)

            # 2. Dispatch align jobs through public worker NDJSON stdio:
            #    ping confirms TTS loaded -> align #1 releases TTS & creates CTC -> ping confirms TTS unloaded -> align #2 reuses CTC
            reqs = [
                {"id": 1, "cmd": "ping"},
                {"id": 2, "cmd": "align", "book": "demo1", "audio": ["/tmp/ch1.m4a"], "narrator": "Toby"},
                {"id": 3, "cmd": "ping"},
                {"id": 4, "cmd": "align", "book": "demo2", "audio": ["/tmp/ch2.m4a"], "narrator": "Toby"},
                {"id": 5, "cmd": "shutdown"},
            ]
            in_stream = io.StringIO("\n".join(json.dumps(r) for r in reqs) + "\n")
            out_stream = io.StringIO()
            with mock.patch.object(worker, "pair_and_align", side_effect=fake_pair_and_align):
                with contextlib.redirect_stderr(io.StringIO()):
                    worker.serve_stdio(in_stream, out_stream, pool=pool)

            msgs = [json.loads(ln) for ln in out_stream.getvalue().splitlines()][1:]
            by_id = {m["id"]: m for m in msgs}
            self.assertTrue(by_id[1]["data"]["model_loaded"])
            self.assertTrue(by_id[2]["ok"])
            self.assertFalse(by_id[3]["data"]["model_loaded"])
            self.assertTrue(by_id[4]["ok"])
            self.assertEqual(len(seen_transcribers), 2)
            self.assertIs(seen_transcribers[0], seen_transcribers[1])

            # 3. G2P-only TTS acquire (release_other=False, used by scan) preserves the pooled CTC transcriber
            g2p_tts = pool.acquire_tts("bm_lewis", "b", 1.0, need_model=False, release_other=False)
            self.assertIsNone(g2p_tts.model)
            self.assertIs(pool.acquire_ctc(device="cpu"), seen_transcribers[0])

            # 4. Subsequent heavy TTS request releases the pooled CTC transcriber (mutual exclusion)
            pool.acquire_tts("bm_lewis", "b", 1.0, need_model=True)
            fresh_tr = pool.acquire_ctc(device="cpu")
            self.assertIsNot(fresh_tr, seen_transcribers[0])

    def test_ctc_transcriber_prefetch_pipeline_and_error_cleanup(self):
        _require_ffmpeg(self, need_ffprobe=False)
        import torch

        class _FakeTokenizer:
            pad_token_id = 0
            word_delimiter_token_id = 4

            def get_vocab(self):
                return {"<pad>": 0, "|": 4, "H": 1, "I": 2}

        class _FakeProcessor:
            tokenizer = _FakeTokenizer()

            def __call__(self, arrays, sampling_rate, return_tensors, padding):
                max_len = max(len(a) for a in arrays)
                t = torch.zeros((len(arrays), max_len), dtype=torch.float32)
                return types.SimpleNamespace(input_values=t)

        class _FakeModel:
            def __call__(self, inp):
                bsz = inp.shape[0]
                frames = max(1, inp.shape[1] // ctc.CTC_FRAME_SAMPLES)
                logits = torch.full((bsz, frames, 5), -10.0)
                # Emit "HI" in the core of each window, surrounded by word delimiters so margin trimming keeps clean words
                mid = frames // 2
                logits[:, :, 4] = 10.0
                if frames >= 3:
                    logits[:, mid - 1, 1] = 10.0  # 'H'
                    logits[:, mid - 1, 4] = -10.0
                    logits[:, mid, 2] = 10.0      # 'I'
                    logits[:, mid, 4] = -10.0
                return types.SimpleNamespace(logits=logits)

        with tempfile.TemporaryDirectory() as tmp:
            wav_path = Path(tmp) / "clip.wav"
            # 1.2s of 16 kHz mono audio -> 3 core windows of 0.4s across 2 batches (batch_size=2)
            sf.write(wav_path, np.zeros(int(1.2 * 16000), dtype=np.float32), 16000, subtype="PCM_16")
            track = audiobook.AudioTrack(
                path=wav_path,
                duration_ms=1200,
                codec="pcm_s16le",
                sample_rate=16000,
                channels=1,
                bit_rate=256000,
                timeline_start_ms=0,
                timeline_end_ms=1200,
            )

            tr = ctc.CTCTranscriber(device="cpu", batch_size=2, processor=_FakeProcessor(), model=_FakeModel())
            progress_seen: list[float] = []
            words = tr.transcribe_track(track, 0, core_sec=0.4, margin_sec=0.1, on_progress=progress_seen.append)
            self.assertEqual([w.word for w in words], ["hi", "hi", "hi"])
            self.assertGreaterEqual(len(progress_seen), 1)
            self.assertTrue(all(0.0 < p <= 1.0 for p in progress_seen))

            # Producer decode error (missing/unreadable media) propagates cleanly from prefetch thread
            missing_track = audiobook.AudioTrack(
                path=Path(tmp) / "does-not-exist.m4a",
                duration_ms=1000,
                codec="aac",
                sample_rate=16000,
                channels=1,
                bit_rate=64000,
                timeline_start_ms=0,
                timeline_end_ms=1000,
            )
            with self.assertRaisesRegex(RuntimeError, "ffmpeg decode failed"):
                tr.transcribe_track(missing_track, 0, core_sec=0.4, margin_sec=0.1)

            # Consumer inference error terminates producer cleanly without deadlock
            class _ExplodingModel:
                def __call__(self, _inp):
                    raise RuntimeError("gpu failure")

            tr_err = ctc.CTCTranscriber(device="cpu", batch_size=1, processor=_FakeProcessor(), model=_ExplodingModel())
            with self.assertRaisesRegex(RuntimeError, "gpu failure"):
                tr_err.transcribe_track(track, 0, core_sec=0.2, margin_sec=0.05)

    def test_image_only_epub_fails_fast_before_asr_and_render(self):
        from varrovox import render as render_mod

        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "graphic-novel.epub"
            with zipfile.ZipFile(epub_path, "w") as z:
                z.writestr("mimetype", "application/epub+zip", compress_type=zipfile.ZIP_STORED)
                z.writestr(
                    "META-INF/container.xml",
                    '<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
                    '<rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>',
                )
                z.writestr(
                    "content.opf",
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<package xmlns="http://www.idpf.org/2007/opf" version="2.0">'
                    '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">'
                    '<dc:title>02 - The Light Fantastic</dc:title>'
                    '<dc:creator>Graphic Novel</dc:creator>'
                    '<dc:language>en</dc:language>'
                    '</metadata>'
                    '<manifest>'
                    '<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>'
                    '<item id="id1" href="index.html" media-type="application/xhtml+xml"/>'
                    '<item id="img1" href="page1.jpg" media-type="image/jpeg"/>'
                    '</manifest>'
                    '<spine toc="ncx"><itemref idref="id1"/></spine>'
                    '</package>',
                )
                z.writestr(
                    "toc.ncx",
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">'
                    '<navMap><navPoint id="np1" playOrder="1"><navLabel><text>Start</text></navLabel>'
                    '<content src="index.html"/></navPoint></navMap></ncx>',
                )
                z.writestr(
                    "index.html",
                    '<?xml version="1.0" encoding="utf-8"?>'
                    '<html xmlns="http://www.w3.org/1999/xhtml"><head><title>index</title></head>'
                    '<body><p><img src="page1.jpg"/></p></body></html>',
                )
                z.writestr("page1.jpg", b"\xff\xd8\xff\xd9")

            books_dir = tmp_p / "books"
            bdir = epub_mod.extract(epub_path, slug="graphic-novel", books_dir=books_dir)
            b = book_mod.Book.load(bdir)
            # book.toml has no [[chapters]] entries; Book.chapters must return [] instead of KeyError
            self.assertEqual(b.chapters, [])

            class _MustNotRunTranscriber:
                def __init__(self):
                    self.called = False

                def transcribe_track(self, *_a, **_kw):
                    self.called = True
                    raise AssertionError("transcriber should not run for image-only EPUB")

                def unload(self):
                    pass

            tr = _MustNotRunTranscriber()
            # Pass a non-existent audio path too: text validation must fail before probing or ASR
            with self.assertRaisesRegex(ValueError, r"no extractable text chapters to align.*image-only"):
                align.align_book(b, [tmp_p / "missing.mp3"], transcriber=tr)
            self.assertFalse(tr.called)

            # render() must also fail immediately before attempting to load Kokoro TTS
            with self.assertRaisesRegex(ValueError, r"no extractable text chapters to render.*image-only"):
                render_mod.render(b)

    def test_alignment_quality_gate_rejects_mismatched_translation_and_low_coverage(self):
        # 1. Different translation / abridged (~35% word match across 2 chapters) -> must fail before writing alignment
        ch1_segs = [align.BookSegment(chapter_idx=0, seg_id=f"p1-s{i:04d}", kind="para", text="", extra_ids=(), spine_index=0, spine_href="c1.xhtml", word_start=i * 10, word_end=(i + 1) * 10) for i in range(10)]
        ch2_segs = [align.BookSegment(chapter_idx=1, seg_id=f"p2-s{i:04d}", kind="para", text="", extra_ids=(), spine_index=1, spine_href="c2.xhtml", word_start=100 + i * 10, word_end=100 + (i + 1) * 10) for i in range(10)]
        word_times_low = {wi: (wi * 300, wi * 300 + 250) for wi in range(0, 200, 3)}  # ~33.5% matched
        t_low = [
            align._ChapterTiming(
                chapter_idx=0, matched_words=34, total_words=100, matched_segments=10, total_segments=10,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in ch1_segs],
                first_ms=0, last_ms=30000,
            ),
            align._ChapterTiming(
                chapter_idx=1, matched_words=33, total_words=100, matched_segments=10, total_segments=10,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in ch2_segs],
                first_ms=31000, last_ms=60000,
            ),
        ]
        with self.assertRaisesRegex(RuntimeError, r"Alignment match too low \(33\.5%"):
            align._validate_alignment_quality(t_low, [(0, 30000), (31000, 60000)], 60000, word_times_low)

        # Explicit opt-out (min_match_pct=0) allows callers to force low-match alignment when requested
        pct, cov = align._validate_alignment_quality(t_low, [(0, 30000), (31000, 60000)], 60000, word_times_low, min_match_pct=0)
        self.assertEqual(pct, 33.5)
        self.assertGreater(cov, 95.0)

        # 2. Illustrated/excerpt EPUB: high word match (92%) on tiny 2-min fragment out of a 20-min audiobook -> must reject!
        word_times_high = {wi: (wi * 300, wi * 300 + 250) for wi in range(92)}
        t_tiny = [
            align._ChapterTiming(
                chapter_idx=0, matched_words=92, total_words=100, matched_segments=10, total_segments=10,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in ch1_segs],
                first_ms=0, last_ms=120000,
            ),
        ]
        with self.assertRaisesRegex(RuntimeError, r"Aligned text covers only 10\.0% of the audiobook"):
            align._validate_alignment_quality(t_tiny, [(0, 120000)], 20 * 60_000, word_times_high)

        # 3. Single-chapter EPUB with unread trailing Appendix (like The Abolition of Man):
        #    first 62% of file matches at 95% verbatim (overall 59%), covers 100% of audio -> MUST PASS!
        app_segs = [align.BookSegment(chapter_idx=0, seg_id=f"p1-s{i:04d}", kind="para", text="", extra_ids=(), spine_index=0, spine_href="c1.xhtml", word_start=i * 10, word_end=(i + 1) * 10) for i in range(12)]
        wt_app = {wi: (wi * 300, wi * 300 + 250) for wi in range(120) if wi % 20 != 0}  # 114/120 = 95% in matched span
        t_app = [
            align._ChapterTiming(
                chapter_idx=0, matched_words=114, total_words=195, matched_segments=12, total_segments=20,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in app_segs],
                first_ms=0, last_ms=90 * 60_000,
            ),
        ]
        pct_app, cov_app = align._validate_alignment_quality(t_app, [(0, 90 * 60_000)], 90 * 60_000, wt_app)
        self.assertEqual(pct_app, 58.5)
        self.assertEqual(cov_app, 100.0)

        # 4. End-to-end align_book leaves no alignment.json or audio outputs on disk when quality gate rejects
        _require_ffmpeg(self)
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "book.epub"
            _make_test_epub(epub_path)
            bdir = epub_mod.extract(epub_path, slug="flames-mismatch", books_dir=tmp_p / "books")
            b = book_mod.Book.load(bdir)
            m4a = tmp_p / "audio.m4a"
            _make_m4a(m4a, duration_s=8.0)

            # Feed a transcript with ~30% overlapping words + mostly different words (simulating another translation)
            segs, bwords = align._load_book_segments(b)
            # Keep every 3rd word from ch2/ch3 (the story chapters) and replace the rest with unrelated words
            story_words = [
                bwords[wi] if (i % 3 == 0) else f"otherword{i}"
                for i, wi in enumerate(range(segs[0].word_start, len(bwords)))
            ]
            dt = max(10, 7500 // max(len(story_words), 1))
            fake_words = [
                ctc.AudioWord(word=w, start_ms=i * dt, end_ms=(i + 1) * dt - 2, track_idx=0)
                for i, w in enumerate(story_words)
            ]
            tr = _FakeTranscriber({0: fake_words})
            with self.assertRaisesRegex(RuntimeError, r"Alignment match too low"):
                align.align_book(b, [m4a], transcriber=tr, use_cache=False)
            self.assertFalse(b.alignment_path.exists())
            self.assertFalse((b.out / "audio").exists())

    def test_alignment_quality_gate_rejects_truncated_audiobook_but_allows_unread_backmatter(self):
        ch1_segs = [align.BookSegment(chapter_idx=0, seg_id=f"p1-s{i:04d}", kind="para", text="", extra_ids=(), spine_index=0, spine_href="c1.xhtml", word_start=i * 20, word_end=(i + 1) * 20) for i in range(10)]
        ch2_segs = [align.BookSegment(chapter_idx=1, seg_id=f"p2-s{i:04d}", kind="para", text="", extra_ids=(), spine_index=1, spine_href="c2.xhtml", word_start=200 + i * 20, word_end=200 + (i + 1) * 20) for i in range(10)]
        wt_full = {wi: (wi * 300, wi * 300 + 250) for wi in range(400)}
        t_half = [
            align._ChapterTiming(
                chapter_idx=0, matched_words=195, total_words=200, matched_segments=10, total_segments=10,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in ch1_segs],
                first_ms=0, last_ms=60_000,
            ),
            align._ChapterTiming(
                chapter_idx=1, matched_words=195, total_words=200, matched_segments=10, total_segments=10,
                raw_segments=[(s, s.word_start * 300, s.word_end * 300, False) for s in ch2_segs],
                first_ms=60_000, last_ms=120_000,
            ),
        ]

        # 1. Volume 1 audio (400 words) vs 2-volume EPUB (400 aligned + 400 unaligned body words = 50% coverage) -> reject!
        chapter_stats_truncated = [
            (0, "Chapter 1: Beginning", 200),
            (1, "Chapter 2: Middle", 200),
            (2, "Volume Two: Chapter 1", 200),
            (3, "Volume Two: Chapter 2", 200),
        ]
        with self.assertRaisesRegex(RuntimeError, r"Audiobook covers only 50\.0% of the EPUB's body text.*2 body chapter"):
            align._validate_alignment_quality(
                t_half, [(0, 60_000), (60_000, 120_000)], 120_000, wt_full,
                chapter_stats=chapter_stats_truncated,
            )

        # 2. Same aligned body chapters + large unread scholarly front/back matter (Intro, Notes, Index, Appendix) -> PASS!
        chapter_stats_backmatter = [
            (0, "Chapter 1: Beginning", 200),
            (1, "Chapter 2: Middle", 200),
            (2, "Introduction by Jane Scholar", 180),
            (3, "Notes to Chapters 1–2", 220),
            (4, "Appendix A: Chronology", 150),
            (5, "Index of Names", 150),
        ]
        pct, cov = align._validate_alignment_quality(
            t_half, [(0, 60_000), (60_000, 120_000)], 120_000, wt_full,
            chapter_stats=chapter_stats_backmatter,
        )
        self.assertEqual(pct, 97.5)
        self.assertEqual(cov, 100.0)

        # 3. Story chapter titles containing words like "Cover" or "Notes" must NOT be mistaken for front/back matter
        self.assertFalse(align._is_front_or_back_matter_title("Chapter 7: Cover of Night"))
        self.assertFalse(align._is_front_or_back_matter_title("Cover of Night"))
        self.assertFalse(align._is_front_or_back_matter_title("Notes from Underground"))
        self.assertTrue(align._is_front_or_back_matter_title("Notes"))
        self.assertTrue(align._is_front_or_back_matter_title("Notes to Chapter 4"))
        self.assertTrue(align._is_front_or_back_matter_title("Preface to the Tenth Anniversary Edition"))
        self.assertTrue(align._is_front_or_back_matter_title("Dramatis Personae"))
        self.assertTrue(align._is_front_or_back_matter_title("Sample Chapter: Book Two"))


if __name__ == "__main__":
    unittest.main()
