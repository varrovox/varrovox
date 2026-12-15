"""Offline unit tests for local non-LLM Auto-Prep (`varrovox/prep.py`)."""
from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path

from varrovox.book import Book
from varrovox.phonemes import ipa_to_misaki, validate_misaki
from varrovox.prep import (
    HETERONYM_SENSES,
    IPADictionary,
    WikiIPALookup,
    _clean_sentence_deterministic,
    _g2p_plausible_for_word,
    _is_standalone_url_line,
    _locate_occurrence_nth,
    _meaningful_phoneme_diff,
    _parse_ipa_lines,
    _parse_ipac_en_template,
    _parse_respell_template,
    _parse_wiktionary_english_ipa,
    _replace_word_outside_links,
    _select_best_dict_ipa,
    _wiki_title_matches_word,
    build_ipa_dict_db,
    detect_backmatter_chapters,
    is_backmatter_chapter,
    prep_book,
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
        wp_us = _parse_ipa_lines(
            [
                "Polish\tˈ p oʊ l ɪ ʃ",
                "polish\tˈ p ɑ l ɪ ʃ",
                "Claus\tˈ k l ɔ z",
                "multi word\tˈ m ʌ l t i",
            ],
            "wikipron",
        )
        ipadict_uk = _parse_ipa_lines(
            [
                "claus\t/ˈklɔːz/, /ˈklaʊz/",
                "o'hair\t/əʊˈhɛə/",
            ],
            "ipadict",
        )
        with tempfile.TemporaryDirectory() as tmp:
            dict_dir = Path(tmp)
            n = build_ipa_dict_db(
                dict_dir / "ipa_dict.sqlite",
                [
                    ("wikipron_us", "a", 1, wp_us),
                    ("ipadict_uk", "b", 2, ipadict_uk),
                ],
            )
            self.assertEqual(n, 5)
            d = IPADictionary(dict_dir, offline=True)
            try:
                self.assertTrue(d.ensure_ready())
                # Exact case wins over lowercase
                self.assertEqual(d.lookup("Polish")["a"][0], "ˈpoʊlɪʃ")
                self.assertEqual(d.lookup("polish")["a"][0], "ˈpɑlɪʃ")
                # Case-insensitive fallback + first pronunciation extracted from comma list
                claus = d.lookup("Claus")
                self.assertEqual(claus["a"], ("ˈklɔz", "wikipron_us"))
                self.assertEqual(claus["b"], ("ˈklɔːz", "ipadict_uk"))
                # Smart apostrophe normalized
                self.assertEqual(d.lookup("O’Hair")["b"][0], "əʊˈhɛə")
            finally:
                d.close()

    def test_phoneme_diff_filters_noise_and_catches_real_fixes(self):
        # Identical / trivial allophone diffs filtered out
        self.assertFalse(_meaningful_phoneme_diff("kˈaθi", ["kˈaθi"]))
        self.assertFalse(_meaningful_phoneme_diff("ˈɑːnəld", ["ˈɑːnᵊld"]))
        self.assertFalse(_meaningful_phoneme_diff("wˈɔːltə", ["wˈɒltə"]))
        # Real vowel / consonant / stress differences caught
        self.assertTrue(_meaningful_phoneme_diff(ipa_to_misaki("ˈklɔːz", "b"), ["klˈWs"]))
        self.assertTrue(_meaningful_phoneme_diff(ipa_to_misaki("ˈnɪkləs", "b"), ["nˈɪklWs"]))
        self.assertTrue(_meaningful_phoneme_diff("pɹəzˈɛnt", ["pɹˈɛzənt"], strict=True))
        # Strict neural G2P filter rejects trivial single unstressed vowel wobble
        self.assertFalse(_meaningful_phoneme_diff("mˈɪkəlsən", ["mˈɪkɛlsən"], strict=True))

    def test_deterministic_cleanup_and_skips(self):
        # Tilde approximation
        out, reasons = _clean_sentence_deterministic("Spend only the ~1.25% dividend and ~$1.6 trillion.")
        self.assertEqual(out, "Spend only the roughly 1.25% dividend and roughly $1.6 trillion.")
        self.assertTrue(reasons)

        # Glued footnotes stripped without mangling abbreviated years or decimals
        out, reasons = _clean_sentence_deterministic("From 1968 to ’72, returns hit 12.2%.3 People danced in and out.”1")
        self.assertEqual(out, "From 1968 to ’72, returns hit 12.2%. People danced in and out.”")
        self.assertEqual(reasons, ["Remove glued footnote superscript digit"])

        # Decimals and versions untouched
        unchanged, reasons = _clean_sentence_deterministic("Use version v2.1 or 3.14 for 1968 to ’72.")
        self.assertEqual(unchanged, "Use version v2.1 or 3.14 for 1968 to ’72.")
        self.assertEqual(reasons, [])

        # Inline URL shortened to domain
        out, reasons = _clean_sentence_deterministic("Test yourself here: https://www.calculator.net/rmd-calculator.html.")
        self.assertEqual(out, "Test yourself here: calculator.net.")
        self.assertIn("Shorten bare URL to domain name for narration", reasons)

        # Parenthetical figure ref removed without touching numbered list items
        out, reasons = _clean_sentence_deterministic("The curve rises (Fig. 3) when (1) you enter dates.")
        self.assertEqual(out, "The curve rises when (1) you enter dates.")
        self.assertIn("Remove parenthetical figure/page reference", reasons)

        # Standalone URL skip detection
        self.assertTrue(_is_standalone_url_line("1 https://www.bls.gov/data/inflation_calculator.htm."))
        self.assertTrue(_is_standalone_url_line("1 Calculator A: https://dqydj.net/sp-500-return-calculator/."))
        self.assertFalse(_is_standalone_url_line("Read more on their website at https://example.com/guide."))

    def test_replace_word_outside_links_stable_indices(self):
        sent = "He wound the watch carefully around his wound."
        n0 = _locate_occurrence_nth(sent, "wound", "He wound the watch…", 0)
        n1 = _locate_occurrence_nth(sent, "wound", "…around his wound.", 1)
        self.assertEqual((n0, n1), (0, 1))

        # Apply edit to occurrence 0 first, then occurrence 1 on the already-patched line
        step1 = _replace_word_outside_links(sent, "wound", "[wound](/wˈWnd/)", target_nth=n0)
        self.assertEqual(step1, "He [wound](/wˈWnd/) the watch carefully around his wound.")
        # Refuses to double-wrap occurrence 0
        self.assertIsNone(_replace_word_outside_links(step1, "wound", "[wound](/wˈund/)", target_nth=0))
        # Occurrence 1 still resolves cleanly
        step2 = _replace_word_outside_links(step1, "wound", "[wound](/wˈund/)", target_nth=n1)
        self.assertEqual(step2, "He [wound](/wˈWnd/) the watch carefully around his [wound](/wˈund/).")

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
                "[p001-s0003] 1 https://www.bls.gov/data/inflation_calculator.htm.\n"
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
            {"title": "Appendix 1 A Note on Greek Clothing", "file": "08-app1.md"},
            {"title": "Explanatory Notes", "file": "09-notes.md"},
            {"title": "Books Five and Six", "file": "10-notes-part2.md"},  # sandwiched in backmatter
            {"title": "Textual Notes", "file": "11-textual.md"},
            {"title": "Glossary of Greek Terms", "file": "12-glossary.md"},
            {"title": "Maps", "file": "13-maps.md"},
            {"title": "Footnotes", "file": "14-footnotes.md"},
            {"title": "* For enareis and other", "file": "15-star.md"},
        ]
        self.assertFalse(is_backmatter_chapter("Introduction"))
        self.assertFalse(is_backmatter_chapter("Translator’s Note"))
        self.assertFalse(is_backmatter_chapter("Book One"))
        self.assertTrue(is_backmatter_chapter("Select Bibliography"))
        self.assertTrue(is_backmatter_chapter("Explanatory Notes"))
        self.assertTrue(is_backmatter_chapter("* For enareis and other"))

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

    def test_cross_dialect_outlier_rejects_barca_homograph(self):
        # UK WikiPron has Spanish "Barça" (/bɑːsə/) while US WikiPron and UK eSpeak agree on hard /k/.
        hits = {
            "a": ("bɑɹkə", "wikipron_us"),
            "b": ("bɑːsə", "wikipron_uk"),
        }
        selected = _select_best_dict_ipa(hits, "b", ["bˈɑːkə"])
        self.assertIsNotNone(selected)
        target_ipa, src_name, _ = selected
        self.assertEqual(src_name, "wikipron_us")
        self.assertEqual(target_ipa, "bɑɹkə")

        # When both dialects agree (Claus -> klɔz / klɔːz), UK entry is preserved.
        claus_hits = {"a": ("ˈklɔz", "wikipron_us"), "b": ("ˈklɔːz", "ipadict_uk")}
        claus_sel = _select_best_dict_ipa(claus_hits, "b", ["klˈWs"])
        self.assertIsNotNone(claus_sel)
        self.assertEqual(claus_sel[0], "ˈklɔːz")

    def test_g2p_plausibility_rejects_adrastus_hallucination(self):
        self.assertFalse(_g2p_plausible_for_word("Adrastus", "ˈIdɹɑːstəs", ["ədɹˈastəs"]))
        self.assertTrue(_g2p_plausible_for_word("Rukeyser", "ɹˈuːkIzə", ["ɹˈuːkɪsə"]))
        self.assertTrue(_g2p_plausible_for_word("Artemisium", "ˌɑːtəmˈɪziəm", ["ˌɑːtɪmˈɪsiəm"]))

    def test_wikipedia_and_wiktionary_template_parsers_and_cache(self):
        wp_ipa, wp_respell = _parse_ipac_en_template(
            "'''Croesus''' ({{IPAc-en|ˈ|k|r|iː|s|ə|s}} {{respell|KREE|səs}}) was king of Lydia."
        )
        self.assertEqual(wp_ipa.get("b"), "ˈkriːsəs")
        self.assertEqual(wp_respell, "KREE-səs")

        them_ipa, _ = _parse_ipac_en_template(
            "'''Themistocles''' ({{IPAc-en|θ|ə|ˈ|m|ɪ|s|t|ə|k|l|iː|z}}; audio=En-themistocles.ogg)"
        )
        self.assertEqual(them_ipa.get("b"), "θəˈmɪstəkliːz")
        self.assertEqual(validate_misaki(ipa_to_misaki(them_ipa["b"], "b"), "b"), [])

        wikt_ipa = _parse_wiktionary_english_ipa(
            "==English==\n===Pronunciation===\n* {{IPA|en|/piːˈəʊ.ni.ə/|a=RP}}\n* {{IPA|en|/piˈoʊ.ni.ə/|a=GA}}\n==Latin==\n* {{IPA|la|/pae/}}"
        )
        self.assertEqual(wikt_ipa, {"b": "piːˈəʊ.ni.ə", "a": "piˈoʊ.ni.ə"})

        # Test persistent SQLite cache hits and misses
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "wiki_ipa_cache.sqlite"
            wl = WikiIPALookup(db_path, offline=False)
            fetch_calls: list[tuple[str, list[str]]] = []

            def fake_fetch(host: str, titles: list[str], *, lead_only: bool) -> dict[str, str]:
                fetch_calls.append((host, list(titles)))
                if "wikipedia" in host:
                    return {
                        "Croesus": "{{IPAc-en|ˈ|k|r|iː|s|ə|s}} {{respell|KREE|səs}}",
                    }
                return {
                    "Paeonia": "==English==\n* {{IPA|en|/piːˈəʊ.ni.ə/|a=RP}}",
                }

            wl._fetch_mediawiki_batch = fake_fetch  # type: ignore[method-assign]
            first = wl.lookup_many(["Croesus", "Paeonia", "Unknownia"])
            self.assertEqual(first["Croesus"]["source"], "wikipedia")
            self.assertEqual(first["Croesus"]["respell"], "KREE-səs")
            self.assertEqual(first["Paeonia"]["source"], "wiktionary")
            self.assertNotIn("Unknownia", first)
            self.assertEqual(len(fetch_calls), 2)

            # Second lookup (even offline!) reads directly from cache with zero network calls
            wl_offline = WikiIPALookup(db_path, offline=True)
            second = wl_offline.lookup_many(["Croesus", "Paeonia", "Unknownia"])
            self.assertEqual(second["Croesus"]["ipa"]["b"], "ˈkriːsəs")
            self.assertEqual(second["Paeonia"]["ipa"]["b"], "piːˈəʊ.ni.ə")
            self.assertNotIn("Unknownia", second)

    def test_wikipedia_redirect_guard_multiword_and_cache_version_upgrade(self):
        import sqlite3
        from unittest.mock import patch

        # Exact matches, diacritics, ligatures, and parenthetical disambiguations pass
        self.assertTrue(_wiki_title_matches_word("Sicyon", "Sicyon"))
        self.assertTrue(_wiki_title_matches_word("Sicyon", "Sicyon (ancient city)"))
        self.assertTrue(_wiki_title_matches_word("Croesus", "Crœsus"))
        self.assertTrue(_wiki_title_matches_word("Atarneus", "Atarnēus"))

        # Redirects to different headwords / demonyms / modern names are rejected
        self.assertFalse(_wiki_title_matches_word("Zancle", "Messina"))
        self.assertFalse(_wiki_title_matches_word("Branchidae", "Didyma"))
        self.assertFalse(_wiki_title_matches_word("Cyrnus", "Corsica"))
        self.assertFalse(_wiki_title_matches_word("Rhegium", "Reggio Calabria"))
        self.assertFalse(_wiki_title_matches_word("Megarians", "Megara"))
        self.assertFalse(_wiki_title_matches_word("Sicyonians", "Sicyon"))
        self.assertFalse(_wiki_title_matches_word("Aeacidae", "Aeacus"))

        # _resolve_mediawiki_query filters out mismatched redirects while keeping valid ones
        fake_response = {
            "query": {
                "redirects": [
                    {"from": "Zancle", "to": "Messina"},
                    {"from": "Sicyonians", "to": "Sicyon"},
                    {"from": "Sicyon", "to": "Sicyon (ancient city)"},
                ],
                "pages": [
                    {
                        "title": "Messina",
                        "revisions": [{"slots": {"main": {"content": "'''Messina''' ({{IPAc-en|m|ɛ|ˈ|s|iː|n|ə}})"}}}],
                    },
                    {
                        "title": "Sicyon (ancient city)",
                        "revisions": [{"slots": {"main": {"content": "'''Sicyon''' ({{IPAc-en|ˈ|s|ɪ|k|i|ˌ|ɒ|n}})"}}}],
                    },
                ],
            }
        }
        resolved = WikiIPALookup._resolve_mediawiki_query(
            ["Zancle", "Sicyonians", "Sicyon"],
            fake_response,
        )
        self.assertIn("Sicyon", resolved)
        self.assertNotIn("Zancle", resolved)
        self.assertNotIn("Sicyonians", resolved)

        # Multi-word IPAc-en (with `_` word separator) is rejected for single-word lookups,
        # while `_` before `or` / `,` alternative separators still parses the first pronunciation.
        mw_ipa, mw_respell = _parse_ipac_en_template(
            "'''Reggio Calabria''' ({{IPAc-en|ˈ|r|ɛ|dʒ|i|oʊ|_|d|iː|_|k|ə|ˈ|l|æ|b|r|i|ə}} {{respell|REH|jee-oh|_|dee|_|kə|LAB|ree-ə}})"
        )
        self.assertEqual(mw_ipa, {})
        self.assertEqual(mw_respell, "")

        alt_ipa, _ = _parse_ipac_en_template(
            "'''Croesus''' ({{IPAc-en|US|_|ˈ|k|r|iː|s|ə|s|_|or|_|ˈ|k|r|eɪ|s|ə|s}})"
        )
        self.assertEqual(alt_ipa.get("a"), "ˈkriːsəs")

        comma_ipa, _ = _parse_ipac_en_template(
            "'''Croesus''' ({{IPAc-en|ˈ|k|r|iː|s|ə|s|,|_|ˈ|k|r|eɪ|s|ə|s}})"
        )
        self.assertEqual(comma_ipa.get("b"), "ˈkriːsəs")

        # IPA appearing only in a second paragraph (for a different word) is ignored
        later_para_ipa, _ = _parse_ipac_en_template(
            "'''Abdera''' was a Greek polis on the coast of Thrace.\n\nIts neighbour '''Maroneia''' ({{IPAc-en|m|ə|ˈ|r|oʊ|n|i|ə}}) lay east."
        )
        self.assertEqual(later_para_ipa, {})

        # Legacy v1 cache (user_version=0) with poisoned redirect row auto-purges on v2 open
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
            conn = sqlite3.connect(str(db_path))
            self.assertEqual(conn.execute("PRAGMA user_version").fetchone()[0], WikiIPALookup.CACHE_VERSION)
            conn.close()

        # Default prep_book() keeps neural G2P disabled so speculative guesses are not proposed
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bdir = root / "g2p_off"
            (bdir / "script").mkdir(parents=True)
            (bdir / "book.toml").write_text(
                'title = "Histories"\nauthor = "Herodotus"\nvoice = "bm_lewis"\nlang = "b"\nspeed = 1.0\n'
                '[[chapters]]\ntitle = "Book One"\nfile = "01.md"\n',
                encoding="utf-8",
            )
            (bdir / "script" / "01.md").write_text("[p001-s0001] Cyprians sailed from Thasos.\n", encoding="utf-8")
            (bdir / "scan.json").write_text(json.dumps({
                "version": 1,
                "title": "Histories",
                "voice": "bm_lewis",
                "lang": "b",
                "lexicon_entries": 0,
                "unknown": [
                    {
                        "word": "Cyprians",
                        "count": 8,
                        "phonemes": ["sˈɪpɹiənz"],
                        "occurrences": [{"chapter_file": "01.md", "sentence_id": "p001-s0001", "context": "Cyprians sailed"}],
                    },
                ],
                "heteronyms": [],
                "numeric": [],
                "refs": [],
                "symbols": [],
                "id_issues": [],
            }), encoding="utf-8")
            book = Book.load(str(bdir))
            with patch("varrovox.prep.LocalNeuralG2P", side_effect=AssertionError("G2P must stay off by default")):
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


if __name__ == "__main__":
    unittest.main()
