"""Unit & integration tests for audiobook probing, audio-only import, and EPUB forced alignment."""
from __future__ import annotations

import json
import os
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

import numpy as np

from varrovox import align, audiobook, book as book_mod, epub as epub_mod, package as pkg_mod, worker
from tests.test_milestone1 import assert_valid_readaloud_epub


def _make_m4a(path: Path, duration_s: float = 2.0, freq: int = 440, tags: dict[str, str] | None = None):
    cmd = [
        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
        "-f", "lavfi", "-i", f"sine=frequency={freq}:sample_rate=22050:duration={duration_s}",
    ]
    for k, v in (tags or {}).items():
        cmd += ["-metadata", f"{k}={v}"]
    cmd += ["-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", str(path)]
    subprocess.run(cmd, check=True)


def _make_chaptered_m4b(path: Path, chapters: list[tuple[str, int, int]]):
    total_s = max(e for _, _, e in chapters) / 1000.0
    with tempfile.TemporaryDirectory() as tmp:
        meta = Path(tmp) / "meta.txt"
        lines = [
            ";FFMETADATA1",
            "title=Synthetic Chronicle",
            "album=Synthetic Chronicle (Unabridged)",
            "album_artist=Jane Author",
            "composer=Toby Narrator",
            "date=2024",
            "genre=Sci-Fi",
        ]
        for title, s_ms, e_ms in chapters:
            lines += [
                "[CHAPTER]",
                "TIMEBASE=1/1000",
                f"START={s_ms}",
                f"END={e_ms}",
                f"title={title}",
            ]
        meta.write_text("\n".join(lines) + "\n", encoding="utf-8")
        subprocess.run(
            [
                "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
                "-f", "lavfi", "-i", f"sine=frequency=330:sample_rate=22050:duration={total_s}",
                "-i", str(meta),
                "-map", "0:a", "-map_metadata", "1", "-map_chapters", "1",
                "-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", "-f", "mp4", str(path),
            ],
            check=True,
        )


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
<p>The Warmaster Horus, Commander of the Sons of Horus Legion and supreme leader of the sixty-third expedition fleet.</p>
<p>Kyril Sindermann, Primary Iterator of the expedition fleet, keeper of ancient secular archives and lore.</p>
<p>Saul Tarvitz, Captain of the Tenth Company of the Emperor's Children Legion, veteran of Isstvan.</p>
</body></html>"""
    ch1 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Part One</title></head><body>
<h1>PART ONE</h1>
<h2>LONG KNIVES</h2>
</body></html>"""
    ch2 = """<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>One</title></head><body>
<h1>ONE</h1>
<p>‘I was there,’ said Titus Cassar, his wavering voice barely reaching the back of the chamber. ‘I was there the day that Horus turned his face from the Emperor.’</p>
<p>From the back of the chamber, deep in the under-decks of the Warmaster’s flagship, Kyril Sindermann watched someone who truly believed in the things he was saying.</p>
<p>As the primary iterator of the 63rd Expedition on Isstvan III, he envied that certainty.</p>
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
    def __init__(self, track_words: dict[int, list[align.AudioWord]]):
        self.track_words = track_words
        self.calls: list[int] = []

    def transcribe_track(self, track: audiobook.AudioTrack, track_idx: int) -> list[align.AudioWord]:
        self.calls.append(track_idx)
        return list(self.track_words.get(track_idx, []))

    def unload(self):
        pass


class TestAudiobookProbingAndImport(unittest.TestCase):
    def test_natural_sort_and_multifile_import_and_m4b_package(self):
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
                        "album_artist": "Ben Counter",
                        "composer": "Toby Longworth",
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
            self.assertEqual(probe.author, "Ben Counter")
            self.assertEqual(probe.narrator, "Toby Longworth")
            self.assertEqual(probe.year, 2017)

            book_dir = audiobook.import_audio([src_dir], books_dir=books_dir)
            self.assertEqual(book_dir.name, "galaxy-test")
            b = book_mod.Book.load(str(book_dir))
            self.assertEqual(b.audio_source, "imported")
            self.assertEqual(b.narrator, "Toby Longworth")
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
            self.assertEqual(reprobed.tags.get("composer"), "Toby Longworth")
            self.assertNotIn("Kokoro", reprobed.tags.get("comment", ""))

    def test_single_chaptered_m4b_import(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            m4b_in = tmp_p / "chronicle.m4b"
            _make_chaptered_m4b(m4b_in, [("Prologue", 0, 1500), ("Chapter One", 1500, 3200)])

            book_dir = audiobook.import_audio([m4b_in], books_dir=tmp_p / "books")
            b = book_mod.Book.load(str(book_dir))
            self.assertEqual(b.meta["title"], "Synthetic Chronicle")
            self.assertEqual(b.narrator, "Toby Narrator")
            self.assertEqual([c["title"] for c in b.chapters], ["Prologue", "Chapter One"])
            al = json.loads(b.alignment_path.read_text(encoding="utf-8"))
            self.assertEqual(len(al["chapters"]), 2)
            self.assertGreater(al["chapters"][0]["duration_ms"], 1200)
            self.assertGreater(al["chapters"][1]["duration_ms"], 1400)

    def test_infer_metadata_rejects_audible_reels_and_mp3wrap_junk(self):
        phm_track = audiobook.AudioTrack(
            path=Path("/media/Andy Weir/Project Hail Mary/Project Hail Mary.m4b"),
            duration_ms=1000,
            codec="aac",
            sample_rate=44100,
            channels=2,
            bit_rate=128000,
            tags={
                "title": "Project Hail Mary",
                "album": "https://m.media-amazon.com/images/I/C1IwwWbQscL.mp4 |adbl| A lone astronaut must save the earth.",
                "artist": "Andy Weir",
                "album_artist": "Andy Weir",
                "composer": "Ray Porter",
                "series": "The Empyrean",
                "part": "3",
            },
        )
        title, author, narrator, _year, _genre, _desc, series, series_idx = audiobook._infer_metadata(
            [phm_track], [phm_track.path]
        )
        self.assertEqual(title, "Project Hail Mary")
        self.assertEqual(author, "Andy Weir")
        self.assertEqual(narrator, "Ray Porter")
        self.assertEqual(series, "The Empyrean")
        self.assertEqual(series_idx, 3.0)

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
        title2, author2, *_ = audiobook._infer_metadata([mp3wrap_track], [mp3wrap_track.path])
        self.assertEqual(title2, "Edward II")
        self.assertEqual(author2, "")


class TestAlignmentPipeline(unittest.TestCase):
    def test_normalize_words_numbers_roman_and_contractions(self):
        self.assertEqual(
            align.normalize_words("As the 63rd Expedition on Isstvan III, Dr. Horus’s under-decks shone in 1984."),
            [
                "as", "the", "sixty", "third", "expedition", "on", "isstvan", "three",
                "doctor", "horuss", "under", "decks", "shone", "in", "nineteen", "eighty", "four",
            ],
        )

    def test_ctc_frame_decoding_timestamps(self):
        # 20 frames over 400 ms => 20 ms/frame
        # blank=0, |=4, H=5, I=6, T=7, O=8
        frames = np.array([0, 0, 5, 5, 0, 6, 4, 0, 0, 7, 8, 8, 0, 0, 0, 0, 0, 0, 0, 0], dtype=np.int64)
        words = align._decode_ctc_frames_to_words(
            frames,
            blank_id=0,
            delim_id=4,
            id_to_char={5: "H", 6: "I", 7: "T", 8: "O"},
            duration_ms=400,
            timeline_offset_ms=1000,
            track_idx=0,
        )
        self.assertEqual([(w.word, w.start_ms, w.end_ms) for w in words], [("hi", 1040, 1120), ("to", 1180, 1240)])

        # Long blank silence (>= max_blank_gap_ms) without delimiter must flush so stray noise
        # never glues across a 20s music intro onto the next word
        frames_gap = np.array([8] + [0] * 20 + [5, 6], dtype=np.int64)
        words_gap = align._decode_ctc_frames_to_words(
            frames_gap,
            blank_id=0,
            delim_id=4,
            id_to_char={5: "H", 6: "I", 8: "O"},
            duration_ms=len(frames_gap) * 20,
            timeline_offset_ms=0,
            track_idx=0,
            max_blank_gap_ms=260,
        )
        self.assertEqual([(w.word, w.start_ms, w.end_ms) for w in words_gap], [("o", 0, 20), ("hi", 420, 460)])

    def test_end_to_end_alignment_skips_front_matter_slices_chapters_and_builds_readaloud(self):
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
                tags={"album": "Flames of Test", "album_artist": "Ben Tester", "composer": "Toby Longworth"},
            )

            spoken_sequence = [
                # 0.2s - 2.0s: Audible intro (not in EPUB)
                ("this", 200, 400), ("is", 400, 550), ("audible", 550, 900),
                ("read", 1100, 1300), ("by", 1300, 1450), ("toby", 1450, 1700), ("longworth", 1700, 2000),
                # 3.0s - 4.2s: Part One / Long Knives (Dramatis Personae completely skipped!)
                ("pat", 3000, 3250), ("one", 3250, 3500), ("long", 3600, 3850), ("nives", 3850, 4200),
                # 5.5s - 13.0s: Chapter One (with misspelled Cassar/Horus/Sindermann + split "some one")
                ("chapter", 5500, 5800), ("one", 5800, 6050),
                ("i", 6200, 6300), ("was", 6300, 6450), ("there", 6450, 6650),
                ("said", 6650, 6800), ("titus", 6800, 7050), ("chassah", 7050, 7300),
                ("his", 7300, 7450), ("wavering", 7450, 7700), ("voice", 7700, 7900),
                ("barely", 7900, 8100), ("reaching", 8100, 8300), ("the", 8300, 8400),
                ("back", 8400, 8550), ("of", 8550, 8650), ("the", 8650, 8750), ("chamber", 8750, 9000),
                ("i", 9100, 9200), ("was", 9200, 9320), ("there", 9320, 9460), ("the", 9460, 9560),
                ("day", 9560, 9700), ("that", 9700, 9820), ("horas", 9820, 10020), ("turned", 10020, 10180),
                ("his", 10180, 10280), ("face", 10280, 10440), ("from", 10440, 10560),
                ("the", 10560, 10660), ("emperor", 10660, 10950),
                ("from", 11050, 11180), ("the", 11180, 11260), ("back", 11260, 11380), ("of", 11380, 11440),
                ("the", 11440, 11520), ("chamber", 11520, 11700), ("deep", 11700, 11820), ("in", 11820, 11880),
                ("the", 11880, 11940), ("under", 11940, 12060), ("decks", 12060, 12180), ("of", 12180, 12240),
                ("the", 12240, 12300), ("warmasters", 12300, 12460), ("flagship", 12460, 12620),
                ("kiral", 12620, 12760), ("cindemen", 12760, 12920), ("watched", 12920, 13040),
                ("some", 13040, 13140), ("one", 13140, 13220), ("who", 13220, 13300), ("truly", 13300, 13420),
                ("believed", 13420, 13560), ("in", 13560, 13620), ("the", 13620, 13680),
                ("things", 13680, 13800), ("he", 13800, 13860), ("was", 13860, 13940), ("saying", 13940, 14100),
                ("as", 14200, 14280), ("the", 14280, 14340), ("primary", 14340, 14480), ("iterator", 14480, 14640),
                ("of", 14640, 14700), ("the", 14700, 14760), ("sixty", 14760, 14880), ("third", 14880, 15000),
                ("expedition", 15000, 15180), ("on", 15180, 15240), ("istvan", 15240, 15400), ("three", 15400, 15540),
                ("he", 15540, 15600), ("envied", 15600, 15740), ("that", 15740, 15840), ("certainty", 15840, 16050),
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
            fake_words = [align.AudioWord(w, s, e, 0) for w, s, e in spoken_sequence]
            fake_tr = _FakeTranscriber({0: fake_words})

            with mock.patch.object(book_mod, "BOOKS", tmp_p / "books"), mock.patch.object(epub_mod, "BOOKS", tmp_p / "books"):
                bdir = epub_mod.extract(epub_path, slug="flames-of-test")
                # Plant stale Kokoro WAVs and old packaged exports to ensure align_book cleans them up
                for stale_rel in ("out/wav/01-old.wav", "out/m4b/old.m4b", "out/mp3/01.mp3", "out/readaloud/old.epub"):
                    sp = bdir / stale_rel
                    sp.parent.mkdir(parents=True, exist_ok=True)
                    sp.write_bytes(b"stale-kokoro")

                b = book_mod.Book.load(str(bdir))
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

                # Re-running with cache must NOT invoke transcriber again
                fake_tr.calls.clear()
                align.align_book(b, [audio_file], transcriber=fake_tr)
                self.assertEqual(fake_tr.calls, [])

                # Reload book.toml -> audio_source updated to "imported" & narrator populated
                b2 = book_mod.Book.load(str(bdir))
                self.assertEqual(b2.audio_source, "imported")
                self.assertEqual(b2.narrator, "Toby Longworth")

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
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "flames.epub"
            _make_test_epub(epub_path)
            src_audio = tmp_p / "ch1.m4a"
            _make_m4a(
                src_audio,
                duration_s=8.0,
                tags={"album": "Flames of Test", "album_artist": "Ben Tester", "composer": "Toby Longworth"},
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
            fake_tr = _FakeTranscriber({0: [align.AudioWord(w, s, e, 0) for w, s, e in spoken]})

            with mock.patch.object(book_mod, "BOOKS", tmp_p / "books"), \
                 mock.patch.object(epub_mod, "BOOKS", tmp_p / "books"), \
                 mock.patch.object(align, "CTCTranscriber", return_value=fake_tr):
                # 1. Start with standalone audio-only import
                bdir = audiobook.import_audio([src_audio], books_dir=tmp_p / "books")
                b = book_mod.Book.load(str(bdir))
                self.assertFalse(b.has_epub)
                self.assertEqual(b.narrator, "Toby Longworth")

                # 2. Later attach EPUB & align against the existing book audio
                summary = align.pair_and_align(book_ref=bdir.name, epub_path=epub_path)
                self.assertEqual(summary["aligned_chapters"], 1)
                b_up = book_mod.Book.load(str(bdir))
                self.assertTrue(b_up.has_epub)
                self.assertEqual(b_up.audio_source, "imported")
                self.assertEqual(b_up.narrator, "Toby Longworth")

                arts = pkg_mod.package(b_up, m4b=True, readaloud=True)
                assert_valid_readaloud_epub(self, Path(arts["readaloud"]), min_smil_files=1)

    def test_acoustic_boundary_snapping_for_unmatched_edge_words(self):
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp) / "snap"
            bdir.mkdir()
            (bdir / "book.toml").write_text(
                'title = "Snap"\n[[chapters]]\ntitle = "Ch 1"\nfile = "01-ch.md"\n',
                encoding="utf-8",
            )
            b = book_mod.Book.load(str(bdir))
            # Sentence starts with an unmatched sci-fi word "xyzzy" followed by matched "marched forward"
            segs = [
                align.BookSegment(0, "p001-s0001", "para", "Hello world.", (), 1, "ch1.html", 0, 2),
                align.BookSegment(0, "p001-s0002", "para", "Xyzzy marched forward.", (), 1, "ch1.html", 2, 5),
            ]
            # Audio words: "hello"(100..300) "world"(320..600) [pause] "blorpf"(1400..1780) "marched"(1820..2100) "forward"(2120..2400)
            audio_words = [
                align.AudioWord("hello", 100, 300, 0),
                align.AudioWord("world", 320, 600, 0),
                align.AudioWord("blorpf", 1400, 1780, 0),
                align.AudioWord("marched", 1820, 2100, 0),
                align.AudioWord("forward", 2120, 2400, 0),
            ]
            # Word 2 ("xyzzy") is unmatched; words 0,1,3,4 are matched
            word_times = {
                0: (100, 300),
                1: (320, 600),
                3: (1820, 2100),
                4: (2120, 2400),
            }
            timings = align._compute_chapter_timings(b, segs, word_times, audio_words=audio_words)
            self.assertEqual(len(timings), 1)
            # Second sentence must snap directly to acoustic AudioWord "blorpf" onset (1400 ms), not 1820-260=1560 ms
            self.assertEqual(timings[0].raw_segments[1][1], 1400)
            self.assertEqual(timings[0].raw_segments[1][2], 2400)

    def test_import_audio_m4b_slice_copy_events_and_epub_collision(self):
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

    def test_streaming_window_batches_match_full_decode_and_batch_defaults(self):
        with tempfile.TemporaryDirectory() as tmp:
            wav_m4a = Path(tmp) / "stream_test.m4a"
            _make_m4a(wav_m4a, duration_s=11.0, freq=520)

            full = audiobook.decode_audio_16k_mono(wav_m4a)
            core_n = 3 * 16000
            margin_n = 1 * 16000

            # Build reference windows from full in-memory decode
            ref_windows = []
            pos = 0
            while pos < len(full):
                core_end = min(len(full), pos + core_n)
                win_start = max(0, pos - margin_n)
                win_end = min(len(full), core_end + margin_n)
                chunk = full[win_start:win_end]
                ref_windows.append((chunk, pos - win_start, win_end - core_end, len(chunk)))
                pos = core_end

            # Compare against streaming ffmpeg pipe in batches of 2
            streamed = []
            final_totals = []
            for batch, _proc, fin in audiobook.iter_audio_16k_mono_window_batches(
                wav_m4a,
                core_samples=core_n,
                margin_samples=margin_n,
                batch_size=2,
            ):
                streamed.extend(batch)
                if fin is not None:
                    final_totals.append(fin)

            self.assertEqual(final_totals, [len(full)])
            self.assertEqual(len(streamed), len(ref_windows))
            for (sc, sl, sr, slen), (rc, rl, rr, rlen) in zip(streamed, ref_windows):
                self.assertEqual((sl, sr, slen), (rl, rr, rlen))
                np.testing.assert_array_equal(sc, rc)

            # Verify conservative memory-safe batch defaults per device + env override
            self.assertEqual(align.CTCTranscriber(device="mps").batch_size, 8)
            self.assertEqual(align.CTCTranscriber(device="xpu").batch_size, 4)
            self.assertEqual(align.CTCTranscriber(device="cuda").batch_size, 12)
            self.assertEqual(align.CTCTranscriber(device="cpu").batch_size, 4)
            with mock.patch.dict(os.environ, {"VARROVOX_ALIGN_BATCH_SIZE": "6"}):
                self.assertEqual(align.CTCTranscriber(device="xpu").batch_size, 6)

    def test_worker_align_releases_tts_and_pools_ctc_transcriber(self):
        pool = worker._ModelPool()
        pool.device = "cpu"
        pool.model = object()
        pool.packs["bm_lewis"] = object()

        with mock.patch.object(worker, "clear_device_cache") as mock_clear, \
             mock.patch.object(worker, "pair_and_align", return_value={"aligned_chapters": 2}) as mock_pa:
            res1 = worker._handle(
                {"cmd": "align", "book": "demo1", "audio": ["/tmp/ch1.m4a"], "narrator": "Toby"},
                pool,
                lambda _: None,
            )
            tr1 = mock_pa.call_args.kwargs["transcriber"]
            res2 = worker._handle(
                {"cmd": "align", "book": "demo2", "audio": ["/tmp/ch2.m4a"], "narrator": "Toby"},
                pool,
                lambda _: None,
            )
            tr2 = mock_pa.call_args.kwargs["transcriber"]

        mock_clear.assert_called_once()
        self.assertIsNone(pool.model)
        self.assertEqual(pool.packs, {})
        self.assertIsNotNone(tr1)
        self.assertIs(tr1, tr2)
        self.assertEqual(res1["aligned_chapters"], 2)
        self.assertEqual(res2["aligned_chapters"], 2)

        # Calling get_tts(need_model=True) or release_ctc() unloads the pooled CTC model
        with mock.patch.object(tr1, "unload") as mock_unload:
            pool.release_ctc()
        mock_unload.assert_called_once()
        self.assertIsNone(pool.ctc_transcriber)

    def test_ctc_transcriber_prefetch_pipeline_and_error_cleanup(self):
        import types
        import torch

        tr = align.CTCTranscriber(device="cpu", batch_size=2)
        tr.blank_id = 0
        tr.delim_id = 4
        tr.id_to_char = {1: "h", 2: "i"}
        tr.dtype = torch.float32

        class _FakeProc:
            def __call__(self, arrays, sampling_rate, return_tensors, padding):
                max_len = max(len(a) for a in arrays)
                t = torch.zeros((len(arrays), max_len), dtype=torch.float32)
                return types.SimpleNamespace(input_values=t)

        class _FakeModel:
            def _get_feat_extract_output_lengths(self, raw_len):
                return max(1, raw_len // align.CTC_FRAME_SAMPLES)

            def __call__(self, inp):
                bsz = inp.shape[0]
                frames = max(1, inp.shape[1] // align.CTC_FRAME_SAMPLES)
                logits = torch.full((bsz, frames, 5), -10.0)
                logits[:, 0, 1] = 10.0  # 'h'
                if frames > 1:
                    logits[:, 1, 2] = 10.0  # 'i'
                if frames > 2:
                    logits[:, 2:, 4] = 10.0  # word delimiter
                return types.SimpleNamespace(logits=logits)

        tr.processor = _FakeProc()
        tr.model = _FakeModel()

        track = align.AudioTrack(
            path=Path("/tmp/fake.m4b"),
            duration_ms=2000,
            codec="aac",
            sample_rate=16000,
            channels=1,
            bit_rate=64000,
            timeline_start_ms=0,
            timeline_end_ms=2000,
        )
        fake_batches = [
            ([(np.zeros(3200, dtype=np.float32), 0, 0, 3200)], 16000, None),
            ([(np.zeros(3200, dtype=np.float32), 0, 0, 3200)], 32000, 32000),
        ]
        progress_seen: list[float] = []
        with mock.patch.object(align, "iter_audio_16k_mono_window_batches", return_value=iter(fake_batches)):
            words = tr.transcribe_track(track, 0, on_progress=progress_seen.append)
        self.assertEqual([w.word for w in words], ["hi", "hi"])
        self.assertTrue(len(progress_seen) >= 1)

        # Producer exceptions propagate cleanly to caller
        def _boom_gen(*args, **kwargs):
            yield fake_batches[0]
            raise RuntimeError("ffmpeg decode error")

        with mock.patch.object(align, "iter_audio_16k_mono_window_batches", side_effect=_boom_gen):
            with self.assertRaisesRegex(RuntimeError, "ffmpeg decode error"):
                tr.transcribe_track(track, 0)

        # Consumer exceptions close the producer generator cleanly
        closed = []

        def _tracked_gen(*args, **kwargs):
            try:
                while True:
                    yield fake_batches[0]
            finally:
                closed.append(True)

        class _ExplodingModel(_FakeModel):
            def __call__(self, inp):
                raise RuntimeError("gpu failure")

        tr.model = _ExplodingModel()
        with mock.patch.object(align, "iter_audio_16k_mono_window_batches", side_effect=_tracked_gen):
            with self.assertRaisesRegex(RuntimeError, "gpu failure"):
                tr.transcribe_track(track, 0)
        self.assertEqual(closed, [True])

    def test_align_book_throttles_cache_writes_and_keeps_pooled_transcriber_loaded(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_p = Path(tmp)
            epub_path = tmp_p / "multi.epub"
            _make_test_epub(epub_path)
            with mock.patch.object(book_mod, "BOOKS", tmp_p / "books"), \
                 mock.patch.object(epub_mod, "BOOKS", tmp_p / "books"):
                bdir = epub_mod.extract(epub_path, slug="multi")
                book = book_mod.Book.load(str(bdir))

            audio_files = []
            for i in range(10):
                p = tmp_p / f"track_{i:02d}.m4a"
                p.write_bytes(b"0" * (16 + i))
                audio_files.append(p)

            tracks = []
            offset = 0
            for i, p in enumerate(audio_files):
                tracks.append(
                    align.AudioTrack(
                        path=p,
                        duration_ms=2000,
                        codec="aac",
                        sample_rate=24000,
                        channels=1,
                        bit_rate=64000,
                        timeline_start_ms=offset,
                        timeline_end_ms=offset + 2000,
                    )
                )
                offset += 2000
            probe = align.AudiobookProbe(
                tracks=tracks,
                chapters=[],
                total_duration_ms=offset,
                title="Multi",
                author="A",
                narrator="N",
                year=0,
                genre="",
                description="",
            )

            # Emit words covering chapter "One" on track 0 and chapter "Two" on track 5
            ch1_words = align.normalize_words(
                "One I was there said Titus Cassar his wavering voice barely reaching the back of the chamber "
                "I was there the day that Horus turned his face from the Emperor "
                "From the back of the chamber deep in the under decks of the Warmasters flagship "
                "Kyril Sindermann watched someone who truly believed in the things he was saying"
            )
            ch2_words = align.normalize_words(
                "Two Perfection was never a simple goal for the warriors standing in the quiet hall "
                "Every blade gleamed under the bright lanterns of the vault "
                "They marched forward into the storm without fear or hesitation knowing the long night had already begun"
            )

            class _CountingPooledTranscriber:
                device = "cpu"

                def __init__(self):
                    self.unloaded = False

                def transcribe_track(self, tr, ti):
                    if ti == 0:
                        return [
                            align.AudioWord(w, tr.timeline_start_ms + idx * 30, tr.timeline_start_ms + (idx + 1) * 30, ti)
                            for idx, w in enumerate(ch1_words)
                        ]
                    if ti == 5:
                        return [
                            align.AudioWord(w, tr.timeline_start_ms + idx * 30, tr.timeline_start_ms + (idx + 1) * 30, ti)
                            for idx, w in enumerate(ch2_words)
                        ]
                    return [align.AudioWord("filler", tr.timeline_start_ms + 100, tr.timeline_start_ms + 200, ti)]

                def unload(self):
                    self.unloaded = True

            tr = _CountingPooledTranscriber()
            save_calls = []
            orig_save = align._save_cached_transcript

            def _counting_save(*args, **kwargs):
                save_calls.append(len(args[3]))
                return orig_save(*args, **kwargs)

            with mock.patch.object(align, "probe_audiobook", return_value=probe), \
                 mock.patch.object(align, "_save_cached_transcript", side_effect=_counting_save):
                summary = align.align_book(
                    book,
                    audio_files,
                    transcriber=tr,
                    zero_copy=True,
                    track_ids=[f"t{i:03d}" for i in range(10)],
                )

            self.assertEqual(summary["aligned_chapters"], 2)
            # 10 tracks with save-every-8 => 1 checkpoint at track 8 + 1 final flush at 10 (not 10 writes!)
            self.assertEqual(save_calls, [8, 10])
            # Pooled transcriber must stay loaded for the next queued book
            self.assertFalse(tr.unloaded)


if __name__ == "__main__":
    unittest.main()
