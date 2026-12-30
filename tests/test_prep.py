"""Offline unit tests for local non-LLM Auto-Prep (`varrovox/prep.py`)."""
from __future__ import annotations

import json
import os
import sqlite3
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from varrovox.book import Book
from varrovox.heteronyms import HETERONYM_SENSES
from varrovox.phonemes import ipa_to_misaki, validate_misaki
from varrovox.prep import (
    detect_backmatter_chapters,
    prep_book,
)
from varrovox.prep_lexicon import (
    IPADictionary,
    WikiIPALookup,
    build_ipa_dict_db,
)


class _StubG2P:
    def __init__(self, mapping: dict[str, dict[str, str]]):
        self.mapping = mapping
        self.called_words: list[str] = []

    def predict(self, words: list[str], batch_size: int = 32) -> dict[str, dict[str, str]]:
        self.called_words.extend(words)
        return {w: self.mapping.get(w, {}) for w in words}


class _StubNLI:
    def __init__(self, scorer):
        self.scorer = scorer

    def score_groups(self, groups: list[tuple[str, list[str]]], batch_size: int = 32) -> list[list[float]]:
        return [self.scorer(premise, hyps) for premise, hyps in groups]

    def close(self):
        pass


def _make_prep_book(
    root: Path,
    slug: str,
    script_text: str,
    *,
    unknown: list[dict] | None = None,
    heteronyms: list[dict] | None = None,
    lang: str = "b",
) -> Book:
    bdir = root / slug
    (bdir / "script").mkdir(parents=True, exist_ok=True)
    (bdir / "book.toml").write_text(
        f'title = "Demo"\nauthor = "Author"\nvoice = "bm_lewis"\nlang = "{lang}"\nspeed = 1.0\n'
        '[[chapters]]\ntitle = "Book One"\nfile = "01.md"\n',
        encoding="utf-8",
    )
    (bdir / "script" / "01.md").write_text(script_text, encoding="utf-8")
    (bdir / "scan.json").write_text(
        json.dumps({
            "version": 1,
            "title": "Demo",
            "voice": "bm_lewis",
            "lang": lang,
            "lexicon_entries": 0,
            "unknown": unknown or [],
            "heteronyms": heteronyms or [],
            "numeric": [],
            "refs": [],
            "symbols": [],
            "id_issues": [],
        }),
        encoding="utf-8",
    )
    return Book.load(str(bdir))


class TestLocalPrep(unittest.TestCase):
    def test_all_heteronym_senses_valid_misaki(self):
        for word, (s0, s1) in HETERONYM_SENSES.items():
            for sense in (s0, s1):
                for lang in ("a", "b"):
                    ph = getattr(sense, lang)
                    self.assertTrue(ph, f"empty phoneme for {word} ({lang})")
                    self.assertEqual(
                        validate_misaki(ph, lang),
                        [],
                        f"invalid Misaki chars in {word} ({lang}, {sense.label}): {ph!r}",
                    )
            self.assertNotEqual(s0.a, s1.a, f"US senses identical for {word}")
            self.assertNotEqual(s0.b, s1.b, f"GB senses identical for {word}")

    def test_ipa_dictionary_build_and_lookup(self):
        wikipron_us_tsv = (
            "# comment\n"
            "Polish\tˈ p oʊ l ɪ ʃ\n"
            "polish\tˈ p ɑ l ɪ ʃ\n"
            "Claus\tˈ k l ɔ z\n"
            "multi word\tˈ m ʌ l t i\n"
        )
        ipadict_uk_txt = "claus\t/ˈklɔːz/, /ˈklaʊz/\no'hair\t/əʊˈhɛə/\n"

        def fake_get(url: str, **_kwargs) -> str:
            if "eng_latn_us_broad.tsv" in url:
                return wikipron_us_tsv
            if "en_UK.txt" in url:
                return ipadict_uk_txt
            return ""

        with tempfile.TemporaryDirectory() as tmp:
            dict_dir = Path(tmp)
            d = IPADictionary(dict_dir, offline=False, fetcher=fake_get)
            try:
                self.assertTrue(d.ensure_ready())
                # Exact case wins over lowercase; multi-word entries skipped
                self.assertEqual(d.lookup("Polish")["a"][0], "ˈpoʊlɪʃ")
                self.assertEqual(d.lookup("polish")["a"][0], "ˈpɑlɪʃ")
                self.assertEqual(d.lookup("multi word"), {})
                # Case-insensitive fallback + first pronunciation extracted from comma list
                claus = d.lookup("Claus")
                self.assertEqual(claus["a"], ("ˈklɔz", "wikipron_us"))
                self.assertEqual(claus["b"], ("ˈklɔːz", "ipadict_uk"))
                # Smart apostrophe normalized
                self.assertEqual(d.lookup("O’Hair")["b"][0], "əʊˈhɛə")
            finally:
                d.close()

    def test_prep_book_filters_trivial_allophones_cross_dialect_outliers_and_g2p_hallucinations(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            book = _make_prep_book(
                root,
                "filters",
                "[p001-s0001] Kathy Arnold Walter Barca Claus Nicklaus Adrastus Artemisium Mikkelsen.\n",
                unknown=[
                    # Trivial allophone / identical diffs -> must NOT propose
                    {"word": "Kathy", "count": 2, "phonemes": ["kˈaθi"], "occurrences": []},
                    {"word": "Arnold", "count": 2, "phonemes": ["ˈɑːnᵊld"], "occurrences": []},
                    {"word": "Walter", "count": 2, "phonemes": ["wˈɒltə"], "occurrences": []},
                    # Cross-dialect outlier: UK WikiPron has Barça (/bɑːsə/) while US WikiPron & UK eSpeak agree on /k/
                    {"word": "Barca", "count": 2, "phonemes": ["bˈɑːkə"], "occurrences": []},
                    # Real vowel/stress diffs -> must propose (and Claus keeps UK entry when both dialects agree)
                    {"word": "Claus", "count": 2, "phonemes": ["klˈWs"], "occurrences": []},
                    {"word": "Nicklaus", "count": 2, "phonemes": ["nˈɪklWs"], "occurrences": []},
                    # Neural G2P: hallucinated leading /aɪ/ on Adrastus & trivial unstressed wobble on Mikkelsen rejected; Artemisium accepted
                    {"word": "Adrastus", "count": 2, "phonemes": ["ədɹˈastəs"], "occurrences": []},
                    {"word": "Mikkelsen", "count": 2, "phonemes": ["mˈɪkɛlsən"], "occurrences": []},
                    {"word": "Artemisium", "count": 2, "phonemes": ["ˌɑːtɪmˈɪsiəm"], "occurrences": []},
                ],
            )
            dict_dir = root / "dict"
            build_ipa_dict_db(
                dict_dir / "ipa_dict.sqlite",
                [
                    ("wikipron_uk", "b", 1, [
                        ("Kathy", "kˈaθi"),
                        ("Arnold", "ˈɑːnəld"),
                        ("Walter", "wˈɔːltə"),
                        ("Barca", "bɑːsə"),
                        ("Nicklaus", "ˈnɪkləs"),
                    ]),
                    ("wikipron_us", "a", 1, [
                        ("Barca", "bɑɹkə"),
                        ("Claus", "ˈklɔz"),
                    ]),
                    ("ipadict_uk", "b", 2, [("Claus", "ˈklɔːz")]),
                ],
            )
            stub_g2p = _StubG2P({
                "Adrastus": {"b": "ˈaɪdɹɑːstəs"},
                "Mikkelsen": {"b": "ˈmɪkəlsən"},
                "Artemisium": {"b": "ˌɑːtəmˈɪziəm"},
            })
            res = prep_book(
                book,
                offline=True,
                dict_dir=dict_dir,
                g2p_runner=stub_g2p,
                nli_runner=_StubNLI(lambda _p, _h: [0.5, 0.5]),
            )
            lex = {x["word"]: x for x in res["lexicon"]}
            self.assertNotIn("Kathy", lex)
            self.assertNotIn("Arnold", lex)
            self.assertNotIn("Walter", lex)
            # Barca rejects UK Spanish outlier (/bɑːsə/) and selects US hard-/k/ entry
            self.assertIn("Barca", lex)
            self.assertEqual(lex["Barca"]["ipa"]["b"], "bɑɹkə")
            self.assertNotIn("Adrastus", lex)
            self.assertNotIn("Mikkelsen", lex)
            self.assertIn("Claus", lex)
            self.assertEqual(lex["Claus"]["ipa"]["b"], "ˈklɔːz")
            self.assertIn("Nicklaus", lex)
            self.assertIn("Artemisium", lex)

    def test_prep_book_deterministic_cleanup_and_multi_occurrence_heteronyms(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            book = _make_prep_book(
                root,
                "cleanup",
                "[p001-s0001] From 1968 to ’72, average rainfall hit 12.2%.3 Observers checked the gauges.”1\n"
                "[p001-s0002] Use version v2.1 or 3.14 for 1968 to ’72.\n"
                "[p001-s0003] Check the tool here: https://www.tools.example.org/calc.html.\n"
                "[p001-s0004] The curve rises (Fig. 3) when (1) you enter dates.\n"
                "[p001-s0005] 1 Reference A: https://stats.example.org/annual-return/.\n"
                "[p001-s0006] Read more on their website at https://example.com/guide.\n"
                "[p001-s0007] He wound the watch carefully around his wound.\n",
                heteronyms=[{
                    "word": "wound",
                    "variants": [
                        {
                            "phonemes": "wˈund",
                            "count": 1,
                            "occurrences": [
                                {"chapter_file": "01.md", "sentence_id": "p001-s0007", "text": "wound", "phonemes": "wˈund", "context": "He wound the watch…"},
                            ],
                        },
                        {
                            "phonemes": "wˈWnd",
                            "count": 1,
                            "occurrences": [
                                {"chapter_file": "01.md", "sentence_id": "p001-s0007", "text": "wound", "phonemes": "wˈWnd", "context": "…around his wound."},
                            ],
                        },
                    ],
                }],
            )

            wound_calls = 0

            def fake_nli(premise: str, _hyps: list[str]) -> list[float]:
                nonlocal wound_calls
                if "watch" in premise:
                    wound_calls += 1
                    # 1st occurrence -> past tense of wind (/wˈWnd/); 2nd occurrence -> injury (/wˈund/)
                    return [0.05, 0.95] if wound_calls == 1 else [0.95, 0.05]
                return [0.5, 0.5]

            res = prep_book(
                book,
                offline=True,
                dict_dir=root / "empty",
                nli_runner=_StubNLI(fake_nli),
            )
            edits = {e["sentence_id"]: e["new_text"] for e in res["sentence_edits"]}
            skips = {s["sentence_id"] for s in res["sentence_skips"]}

            # Glued footnote digits stripped without mangling years or decimals
            self.assertEqual(edits["p001-s0001"], "From 1968 to ’72, average rainfall hit 12.2%. Observers checked the gauges.”")
            # Decimals and versions left untouched
            self.assertNotIn("p001-s0002", edits)
            # Inline URL shortened to domain; standalone URL line skipped while prose URL stays
            self.assertEqual(edits["p001-s0003"], "Check the tool here: tools.example.org.")
            self.assertEqual(edits["p001-s0004"], "The curve rises when (1) you enter dates.")
            self.assertIn("p001-s0005", skips)
            self.assertNotIn("p001-s0006", skips)
            self.assertEqual(edits["p001-s0006"], "Read more on their website at example.com.")
            # Two heteronym occurrences in the same sentence both resolve cleanly without double-wrapping
            self.assertEqual(
                edits["p001-s0007"],
                "He [wound](/wˈWnd/) the watch carefully around his [wound](/wˈuːnd/).",
            )

    def test_prep_book_end_to_end_offline(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bdir = root / "demo"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Demo Book"\nauthor = "Author"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                '[[chapters]]\ntitle = "Ch 1"\nfile = "01.md"\n',
                encoding="utf-8",
            )
            (bdir / "script" / "01.md").write_text(
                "[p001-s0001] Santa Claus invested ~4% in his 401(k) and lived near a lead pipe.\n"
                "[p001-s0002] Louis Rukeyser hosted the show.\n"
                "[p001-s0003] 1 https://www.stats.example.org/data/index_table.htm.\n"
                "[p001-s0004] Shown here: the S&P 500 chart from 1975 to 2025.\n"
                "[p001-s0005] Figure 2: Annual return distribution.\n",
                encoding="utf-8",
            )
            scan_doc = {
                "version": 1,
                "title": "Demo Book",
                "voice": "bm_lewis",
                "lang": "b",
                "lexicon_entries": 0,
                "unknown": [
                    {
                        "word": "Claus",
                        "count": 2,
                        "phonemes": ["klˈWs"],
                        "occurrences": [{"chapter_file": "01.md", "sentence_id": "p001-s0001", "context": "Santa Claus invested"}],
                    },
                    {
                        "word": "Rukeyser",
                        "count": 3,
                        "phonemes": ["ɹˈuːkɪsə"],
                        "occurrences": [{"chapter_file": "01.md", "sentence_id": "p001-s0002", "context": "Louis Rukeyser hosted"}],
                    },
                ],
                "heteronyms": [
                    {
                        "word": "lead",
                        "variants": [
                            {
                                "phonemes": "lˈiːd",
                                "count": 1,
                                "occurrences": [
                                    {
                                        "chapter_file": "01.md",
                                        "sentence_id": "p001-s0001",
                                        "text": "lead",
                                        "phonemes": "lˈiːd",
                                        "context": "…near a lead pipe.",
                                    }
                                ],
                            }
                        ],
                    }
                ],
                "numeric": [],
                "refs": [
                    {
                        "chapter_file": "01.md",
                        "sentence_id": "p001-s0004",
                        "match": "Shown here",
                        "context": "Shown here: the S&P 500 chart from 1975 to 2025.",
                    }
                ],
                "symbols": [],
                "id_issues": [],
            }
            (bdir / "scan.json").write_text(json.dumps(scan_doc), encoding="utf-8")

            dict_dir = root / "dict"
            build_ipa_dict_db(
                dict_dir / "ipa_dict.sqlite",
                [("wikipron_uk", "b", 1, [("Claus", "ˈklɔːz")])],
            )
            stub_g2p = _StubG2P({"Rukeyser": {"a": "ˈɹukaɪzɚ", "b": "ˈɹuːkaɪzə"}})

            def fake_nli(premise: str, hyps: list[str]) -> list[float]:
                if "lead pipe" in premise:
                    return [0.95, 0.05]  # metal sense wins
                if "Shown here:" in premise:
                    return [0.91, 0.09]  # visual-only skip wins
                return [0.5, 0.5]

            events: list[dict] = []
            book = Book.load(str(bdir))
            res = prep_book(
                book,
                emit=events.append,
                offline=True,
                dict_dir=dict_dir,
                g2p_runner=stub_g2p,
                nli_runner=_StubNLI(fake_nli),
            )

            lex_by_word = {x["word"]: x for x in res["lexicon"]}
            self.assertIn("Claus", lex_by_word)
            self.assertIn("Rukeyser", lex_by_word)
            self.assertIn("401(k)", lex_by_word)
            self.assertEqual(lex_by_word["401(k)"]["say"], "four oh one K")
            # Claus was found in dictionary, so G2P should only be asked for Rukeyser
            self.assertEqual(stub_g2p.called_words, ["Rukeyser"])

            # p001-s0001 gets BOTH tilde cleanup AND heteronym fix merged into a single edit!
            self.assertEqual(len(res["sentence_edits"]), 1)
            ed = res["sentence_edits"][0]
            self.assertEqual(ed["sentence_id"], "p001-s0001")
            self.assertIn("roughly 4%", ed["new_text"])
            self.assertIn("[lead](/lˈɛd/)", ed["new_text"])

            # Skips include standalone URL, deterministic Figure 2 caption, and NLI-detected "Shown here:" caption
            skip_ids = {s["sentence_id"] for s in res["sentence_skips"]}
            self.assertEqual(skip_ids, {"p001-s0003", "p001-s0004", "p001-s0005"})
            self.assertGreater(len(events), 0)

    def test_backmatter_detection_preserves_main_chapters(self):
        chapters = [
            {"title": "Title Page", "file": "01-title.md"},
            {"title": "Introduction", "file": "02-intro.md"},
            {"title": "Translator’s Note", "file": "03-trans.md"},
            {"title": "Select Bibliography", "file": "04-bib.md"},
            {"title": "Timeline for Herodotus’ Histories", "file": "05-timeline.md"},
            {"title": "Book One", "file": "06-book1.md"},
            {"title": "Book Two", "file": "07-book2.md"},
            {"title": "Appendix 1 Notes on Chronology", "file": "08-app1.md"},
            {"title": "Explanatory Notes", "file": "09-notes.md"},
            {"title": "Books Five and Six", "file": "10-notes-part2.md"},  # sandwiched in backmatter
            {"title": "Textual Notes", "file": "11-textual.md"},
            {"title": "Glossary of Greek Terms", "file": "12-glossary.md"},
            {"title": "Maps", "file": "13-maps.md"},
            {"title": "Footnotes", "file": "14-footnotes.md"},
            {"title": "* Editorial remarks on variant readings", "file": "15-star.md"},
        ]
        excluded = detect_backmatter_chapters(chapters)
        self.assertNotIn("02-intro.md", excluded)
        self.assertNotIn("03-trans.md", excluded)
        self.assertNotIn("06-book1.md", excluded)
        self.assertNotIn("07-book2.md", excluded)
        self.assertIn("01-title.md", excluded)
        self.assertIn("04-bib.md", excluded)
        self.assertIn("05-timeline.md", excluded)
        self.assertIn("08-app1.md", excluded)
        self.assertIn("09-notes.md", excluded)
        self.assertIn("10-notes-part2.md", excluded)
        self.assertIn("11-textual.md", excluded)
        self.assertIn("12-glossary.md", excluded)
        self.assertIn("13-maps.md", excluded)
        self.assertIn("14-footnotes.md", excluded)
        self.assertIn("15-star.md", excluded)

    def test_wiki_ipa_lookup_templates_redirects_and_cache(self):
        # Single MediaWiki HTTP mock covering Wikipedia & Wiktionary templates, redirects, multi-word rejection,
        # alt separators, lead-only scoping, and SQLite caching.
        wiki_calls: list[str] = []

        def fake_get(url: str, **_kwargs) -> str:
            wiki_calls.append(url)
            if "en.wikipedia.org" in url:
                payload = {
                    "query": {
                        "redirects": [
                            {"from": "Zancle", "to": "Messina"},
                            {"from": "Sicyonians", "to": "Sicyon"},
                            {"from": "Sicyon", "to": "Sicyon (ancient city)"},
                            {"from": "Croesus", "to": "Crœsus"},
                        ],
                        "pages": [
                            {
                                "title": "Crœsus",
                                "revisions": [{"slots": {"main": {"content": "'''Croesus''' ({{IPAc-en|ˈ|k|r|iː|s|ə|s}} {{respell|KREE|səs}}) was king of Lydia."}}}],
                            },
                            {
                                "title": "Themistocles",
                                "revisions": [{"slots": {"main": {"content": "'''Themistocles''' ({{IPAc-en|θ|ə|ˈ|m|ɪ|s|t|ə|k|l|iː|z}}; audio=En-themistocles.ogg)"}}}],
                            },
                            {
                                "title": "Sicyon (ancient city)",
                                "revisions": [{"slots": {"main": {"content": "'''Sicyon''' ({{IPAc-en|ˈ|s|ɪ|k|i|ˌ|ɒ|n}})"}}}],
                            },
                            {
                                "title": "Messina",
                                "revisions": [{"slots": {"main": {"content": "'''Messina''' ({{IPAc-en|m|ɛ|ˈ|s|iː|n|ə}})"}}}],
                            },
                            {
                                "title": "Multiword",
                                "revisions": [{"slots": {"main": {"content": "'''Reggio Calabria''' ({{IPAc-en|ˈ|r|ɛ|dʒ|i|oʊ|_|d|iː|_|k|ə|ˈ|l|æ|b|r|i|ə}} {{respell|REH|jee-oh|_|dee|_|kə|LAB|ree-ə}})"}}}],
                            },
                            {
                                "title": "AltWord",
                                "revisions": [{"slots": {"main": {"content": "'''AltWord''' ({{IPAc-en|US|_|ˈ|k|r|iː|s|ə|s|_|or|_|ˈ|k|r|eɪ|s|ə|s}})"}}}],
                            },
                            {
                                "title": "CommaWord",
                                "revisions": [{"slots": {"main": {"content": "'''CommaWord''' ({{IPAc-en|ˈ|k|r|iː|s|ə|s|,|_|ˈ|k|r|eɪ|s|ə|s}})"}}}],
                            },
                            {
                                "title": "Abdera",
                                "revisions": [{"slots": {"main": {"content": "'''Abdera''' was a Greek polis.\n\nIts neighbour '''Maroneia''' ({{IPAc-en|m|ə|ˈ|r|oʊ|n|i|ə}}) lay east."}}}],
                            },
                        ],
                    }
                }
            else:
                payload = {
                    "query": {
                        "pages": [
                            {
                                "title": "Paeonia",
                                "revisions": [{"slots": {"main": {"content": "==English==\n===Pronunciation===\n* {{IPA|en|/piːˈəʊ.ni.ə/|a=RP}}\n* {{IPA|en|/piˈoʊ.ni.ə/|a=GA}}\n==Latin==\n* {{IPA|la|/pae/}}"}}}],
                            },
                        ],
                    }
                }
            return json.dumps(payload)

        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "wiki_ipa_cache.sqlite"
            wl = WikiIPALookup(db_path, offline=False, fetcher=fake_get)
            words = ["Croesus", "Themistocles", "Paeonia", "Sicyon", "Zancle", "Sicyonians", "Multiword", "AltWord", "CommaWord", "Abdera", "Unknownia"]
            first = wl.lookup_many(words)
            calls_after_first = len(wiki_calls)
            self.assertGreaterEqual(calls_after_first, 2)

            # Valid Wikipedia & Wiktionary hits parsed accurately
            self.assertEqual(first["Croesus"]["source"], "wikipedia")
            self.assertEqual(first["Croesus"]["ipa"]["b"], "ˈkriːsəs")
            self.assertEqual(first["Croesus"]["respell"], "KREE-səs")
            self.assertEqual(first["Themistocles"]["ipa"]["b"], "θəˈmɪstəkliːz")
            self.assertEqual(validate_misaki(ipa_to_misaki(first["Themistocles"]["ipa"]["b"], "b"), "b"), [])
            self.assertEqual(first["Paeonia"]["source"], "wiktionary")
            self.assertEqual(first["Paeonia"]["ipa"], {"b": "piːˈəʊ.ni.ə", "a": "piˈoʊ.ni.ə"})
            self.assertIn("Sicyon", first)
            self.assertEqual(first["AltWord"]["ipa"]["a"], "ˈkriːsəs")
            self.assertEqual(first["CommaWord"]["ipa"]["b"], "ˈkriːsəs")

            # Mismatched redirects, multi-word IPAc-en, later-paragraph IPA, and unknowns rejected
            for rejected in ("Zancle", "Sicyonians", "Multiword", "Abdera", "Unknownia"):
                self.assertNotIn(rejected, first, f"{rejected} should not be resolved")

            # Repeated online lookup serves both hits and cached misses from SQLite with zero network calls
            wl_cached = WikiIPALookup(db_path, offline=False, fetcher=fake_get)
            second = wl_cached.lookup_many(["Croesus", "Paeonia", "Unknownia"])
            self.assertEqual(len(wiki_calls), calls_after_first)
            self.assertEqual(second["Croesus"]["ipa"]["b"], "ˈkriːsəs")
            self.assertEqual(second["Paeonia"]["ipa"]["b"], "piːˈəʊ.ni.ə")
            self.assertNotIn("Unknownia", second)

            # Offline lookup reads cached entries without network access
            wl_offline = WikiIPALookup(db_path, offline=True)
            third = wl_offline.lookup_many(["Croesus", "Paeonia", "Unknownia"])
            self.assertEqual(third, second)

        # Legacy v1 cache (user_version=0) with poisoned redirect row auto-purges on open
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "wiki_ipa_cache.sqlite"
            conn = sqlite3.connect(str(db_path))
            conn.execute(
                """
                CREATE TABLE wiki_cache (
                    word_lower TEXT PRIMARY KEY,
                    status TEXT NOT NULL,
                    ipa_a TEXT NOT NULL DEFAULT '',
                    ipa_b TEXT NOT NULL DEFAULT '',
                    respell TEXT NOT NULL DEFAULT '',
                    source TEXT NOT NULL DEFAULT '',
                    updated_at INTEGER NOT NULL
                )
                """
            )
            conn.execute(
                "INSERT INTO wiki_cache VALUES ('zancle', 'hit', 'mɛˈsiːnə', 'mɛˈsiːnə', '', 'wikipedia', 1700000000)"
            )
            conn.commit()
            conn.close()

            wl_offline = WikiIPALookup(db_path, offline=True)
            self.assertEqual(wl_offline.lookup_many(["Zancle"]), {})

    def test_prep_book_keeps_neural_g2p_disabled_by_default(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            book = _make_prep_book(
                root,
                "g2p_off",
                "[p001-s0001] Cyprians sailed from Thasos.\n",
                unknown=[{
                    "word": "Cyprians",
                    "count": 8,
                    "phonemes": ["sˈɪpɹiənz"],
                    "occurrences": [{"chapter_file": "01.md", "sentence_id": "p001-s0001", "context": "Cyprians sailed"}],
                }],
            )
            with (
                mock.patch.dict(os.environ, {"VARROVOX_LOCAL_PREP_G2P_MODEL": "", "E2A_LOCAL_PREP_G2P_MODEL": ""}, clear=False),
                mock.patch("varrovox.prep.LocalNeuralG2P", side_effect=AssertionError("G2P must stay off by default")),
            ):
                res = prep_book(
                    book,
                    offline=True,
                    dict_dir=root / "empty_dict",
                    nli_runner=_StubNLI(lambda p, h: [0.5, 0.5]),
                )
            self.assertEqual(res["stats"]["g2p_hits"], 0)
            self.assertEqual(res["lexicon"], [])

    def test_prep_book_excludes_backmatter_scans_past_100_and_uses_wiki(self):
        class _StubWiki:
            def lookup_many(self, words: list[str], emit=None):
                out = {}
                if "Zopyrus" in words:
                    out["Zopyrus"] = {
                        "ipa": {"a": "ˈzoʊpɪrəs", "b": "ˈzoʊpɪrəs"},
                        "respell": "ZOH-pih-rus",
                        "source": "wikipedia",
                    }
                return out

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bdir = root / "hist"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Histories"\nauthor = "Herodotus"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                '[[chapters]]\ntitle = "Book One"\nfile = "01-book-one.md"\n'
                '[[chapters]]\ntitle = "Select Bibliography"\nfile = "02-bib.md"\n',
                encoding="utf-8",
            )
            (bdir / "script" / "01-book-one.md").write_text(
                "[p001-s0001] Zopyrus and Claus spoke.\n",
                encoding="utf-8",
            )
            (bdir / "script" / "02-bib.md").write_text(
                "[p002-s0001] Lloyd cited vol. iv in ch. 3.\n",
                encoding="utf-8",
            )
            # Put 110 filler proper nouns ahead of Claus so Claus sits past index 100
            unknowns = [
                {
                    "word": f"Filler{i:03d}",
                    "count": 10,
                    "phonemes": ["fˈɪlə"],
                    "occurrences": [{"chapter_file": "01-book-one.md", "sentence_id": "p001-s0001", "context": "filler"}],
                }
                for i in range(110)
            ]
            unknowns.extend([
                {
                    "word": "Lloyd",
                    "count": 94,
                    "phonemes": ["lˈYd"],
                    "occurrences": [{"chapter_file": "02-bib.md", "sentence_id": "p002-s0001", "context": "Lloyd cited"}],
                },
                {
                    "word": "Zopyrus",
                    "count": 5,
                    "phonemes": ["zɒpˈIɹəs"],
                    "occurrences": [{"chapter_file": "01-book-one.md", "sentence_id": "p001-s0001", "context": "Zopyrus spoke"}],
                },
                {
                    "word": "Claus",
                    "count": 2,
                    "phonemes": ["klˈWs"],
                    "occurrences": [{"chapter_file": "01-book-one.md", "sentence_id": "p001-s0001", "context": "Claus spoke"}],
                },
            ])
            (bdir / "scan.json").write_text(json.dumps({
                "version": 1,
                "title": "Histories",
                "voice": "bm_lewis",
                "lang": "b",
                "lexicon_entries": 0,
                "unknown": unknowns,
                "heteronyms": [],
                "numeric": [],
                "refs": [],
                "symbols": [],
                "id_issues": [],
            }), encoding="utf-8")

            dict_dir = root / "dict"
            build_ipa_dict_db(
                dict_dir / "ipa_dict.sqlite",
                [
                    ("wikipron_uk", "b", 1, [("Claus", "ˈklɔːz"), ("Lloyd", "lˈɔɪd")]),
                ],
            )
            stub_g2p = _StubG2P({})
            book = Book.load(str(bdir))
            res = prep_book(
                book,
                offline=True,
                dict_dir=dict_dir,
                wiki_lookup=_StubWiki(),  # type: ignore[arg-type]
                g2p_runner=stub_g2p,
                nli_runner=_StubNLI(lambda p, h: [0.5, 0.5]),
            )
            lex_by_word = {x["word"]: x for x in res["lexicon"]}
            # Claus is past word #100 yet still resolved by offline dictionary!
            self.assertIn("Claus", lex_by_word)
            # Zopyrus is resolved by Wikipedia lookup with respelling and NOT sent to G2P!
            self.assertIn("Zopyrus", lex_by_word)
            self.assertEqual(lex_by_word["Zopyrus"].get("respell"), "ZOH-pih-rus")
            self.assertNotIn("Zopyrus", stub_g2p.called_words)
            # Backmatter-only word "Lloyd" was excluded completely!
            self.assertNotIn("Lloyd", lex_by_word)
            self.assertEqual(res["stats"]["excluded_chapters"], 1)
            self.assertEqual(res["stats"]["wiki_hits"], 1)

    def test_prep_book_wiki_lookup_is_offline_by_default_until_opted_in(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            book = _make_prep_book(
                root,
                "wiki_optin",
                "[p001-s0001] Zopyrus met Zopyrus.\n",
                unknown=[
                    {
                        "word": "Zopyrus",
                        "count": 3,
                        "phonemes": ["zɒpˈIɹəs"],
                        "occurrences": [{"chapter_file": "01.md", "sentence_id": "p001-s0001", "context": "Zopyrus met Zopyrus."}],
                    }
                ],
            )
            dict_dir = root / "dict"
            build_ipa_dict_db(dict_dir / "ipa_dict.sqlite", [("wikipron_uk", "b", 1, [])])
            seen_offline: list[bool] = []
            orig_cls = WikiIPALookup

            def spy_wiki(db_path: Path, *, offline: bool = False, **_kwargs):
                seen_offline.append(offline)
                return orig_cls(db_path, offline=True)

            with (
                mock.patch("varrovox.prep.WikiIPALookup", side_effect=spy_wiki),
                mock.patch.dict(
                    os.environ,
                    {
                        "VARROVOX_LOCAL_PREP_OFFLINE": "",
                        "E2A_LOCAL_PREP_OFFLINE": "",
                        "VARROVOX_LOCAL_PREP_WIKI_LOOKUP": "",
                        "E2A_LOCAL_PREP_WIKI_LOOKUP": "",
                    },
                    clear=False,
                ),
            ):
                prep_book(
                    book,
                    offline=False,
                    dict_dir=dict_dir,
                    g2p_runner=_StubG2P({}),
                    nli_runner=_StubNLI(lambda p, h: [0.5, 0.5]),
                )
            self.assertEqual(seen_offline, [True], "live Wikipedia/Wiktionary lookup must stay offline by default")

            seen_offline.clear()
            with (
                mock.patch("varrovox.prep.WikiIPALookup", side_effect=spy_wiki),
                mock.patch.dict(
                    os.environ,
                    {"VARROVOX_LOCAL_PREP_WIKI_LOOKUP": "1"},
                    clear=False,
                ),
            ):
                prep_book(
                    book,
                    offline=False,
                    dict_dir=dict_dir,
                    g2p_runner=_StubG2P({}),
                    nli_runner=_StubNLI(lambda p, h: [0.5, 0.5]),
                )
            self.assertEqual(seen_offline, [False], "opting into VARROVOX_LOCAL_PREP_WIKI_LOOKUP=1 enables online wiki lookup")


if __name__ == "__main__":
    unittest.main()
