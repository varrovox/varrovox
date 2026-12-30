"""Unit tests for automatic contextual Roman-numeral normalization."""
from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from varrovox.roman import int_to_ordinal_word, normalize_roman_numerals, roman_to_int
from varrovox.text import Lexicon


class TestRomanNumeralNormalization(unittest.TestCase):
    def test_roman_to_int(self):
        self.assertEqual(roman_to_int("I"), 1)
        self.assertEqual(roman_to_int("IV"), 4)
        self.assertEqual(roman_to_int("IX"), 9)
        self.assertEqual(roman_to_int("XIV"), 14)
        self.assertEqual(roman_to_int("XLII"), 42)
        self.assertEqual(roman_to_int("LVIII"), 58)
        self.assertEqual(roman_to_int("MCMXCIX"), 1999)
        for bad in ("", "iv", "IIII", "VV", "IC", "ABCD", "XXXX"):
            self.assertIsNone(roman_to_int(bad), f"Should reject {bad!r}")

    def test_int_to_ordinal_word(self):
        self.assertEqual(int_to_ordinal_word(1), "first")
        self.assertEqual(int_to_ordinal_word(2), "second")
        self.assertEqual(int_to_ordinal_word(3), "third")
        self.assertEqual(int_to_ordinal_word(8), "eighth")
        self.assertEqual(int_to_ordinal_word(14), "fourteenth")
        self.assertEqual(int_to_ordinal_word(20), "twentieth")
        self.assertEqual(int_to_ordinal_word(21), "twenty-first")

    def test_structural_labels_lists_and_ranges(self):
        cases = [
            ("Part I.", "Part 1."),
            ("Part IV.", "Part 4."),
            ("(We will revisit this topic in Part IV.)", "(We will revisit this topic in Part 4.)"),
            ("Parts I and II", "Parts 1 and 2"),
            ("Parts I, II, and III", "Parts 1, 2, and 3"),
            ("Books I–IV", "Books 1 to 4"),
            ("Level I: Foundations of cartography.", "Level 1: Foundations of cartography."),
            ("Level III: Practical coastal navigation.", "Level 3: Practical coastal navigation."),
            ("Chapter XII: The Finale", "Chapter 12: The Finale"),
            ("Act III, Scene II", "Act 3, Scene 2"),
            ("World War I and World War II", "World War 1 and World War 2"),
            ("Super Bowl LVIII", "Super Bowl 58"),
            ("Type I and Type II diabetes", "Type 1 and Type 2 diabetes"),
            ("Stage IV cancer", "Stage 4 cancer"),
            ("Macan’s app. XIII and pt. III, vol. II", "Macan’s app. 13 and pt. 3, vol. 2"),
            ("in part II we saw", "in part 2 we saw"),
        ]
        for raw, expected in cases:
            self.assertEqual(normalize_roman_numerals(raw), expected, raw)

    def test_headings_standalone_and_prefix(self):
        self.assertEqual(normalize_roman_numerals("I.", is_heading=True), "1.")
        self.assertEqual(normalize_roman_numerals("IV.", is_heading=True), "4.")
        self.assertEqual(normalize_roman_numerals("XII.", is_heading=True), "12.")
        self.assertEqual(normalize_roman_numerals("IV: The Return.", is_heading=True), "4: The Return.")
        self.assertEqual(normalize_roman_numerals("II — Rising Action.", is_heading=True), "2 — Rising Action.")
        self.assertEqual(normalize_roman_numerals("I. Introduction.", is_heading=True), "1. Introduction.")
        # Alphabetic outline headings must NOT turn into 50 / 100 / 500 / 1000
        for keep in ("A.", "B.", "C.", "D.", "L.", "M.", "C: Overview."):
            self.assertEqual(normalize_roman_numerals(keep, is_heading=True), keep)
        # Body text standalone "I." must remain untouched
        self.assertEqual(normalize_roman_numerals("I.", is_heading=False), "I.")

    def test_monarchs_popes_and_generational_suffixes(self):
        cases = [
            ("King Henry VIII ruled England.", "King Henry the eighth ruled England."),
            ("Queen Elizabeth I and Queen Elizabeth II.", "Queen Elizabeth the first and Queen Elizabeth the second."),
            ("Pope John Paul II visited.", "Pope John Paul the second visited."),
            ("Henry VIII’s court was lavish.", "Henry the eighth’s court was lavish."),
            ("King Louis XIV's palace.", "King Louis the fourteenth's palace."),
            ("Philip II of Macedon and Ptolemy III.", "Philip the second of Macedon and Ptolemy the third."),
            ("Catherine II of Russia and Nekos II of Egypt.", "Catherine the second of Russia and Nekos the second of Egypt."),
            ("Davis Love III is playing.", "Davis Love the third is playing."),
            ("Arthur Sterling II and I started working.", "Arthur Sterling the second and I started working."),
        ]
        for raw, expected in cases:
            self.assertEqual(normalize_roman_numerals(raw), expected, raw)

    def test_false_positive_guards(self):
        unchanged = [
            "Throughout this book I’ve kept notes in the margins.",
            "The book I read last summer was great.",
            "The part I liked best was the ending.",
            "The level I reached took years.",
            "I told George I was running late.",
            "See Appendix C and Section D for Schedule C details.",
            "Part C and Grade D and Class X stay letters.",
            "The nurse started an IV drip and checked the IV line.",
            "Hospital IV therapy and Mobile IV fluids.",
            "The form displays $XX,XXX as a placeholder.",
            "Play the CD in Washington, DC at 5 PM.",
            "Malcolm X gave a speech.",
            "Philosophia Togata II: Plato and Aristotle.",
        ]
        for s in unchanged:
            self.assertEqual(normalize_roman_numerals(s), s, f"Unexpectedly modified: {s!r}")

    def test_lexicon_interaction_and_precedence(self):
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / "custom.toml"
            p.write_text(
                """
[Darius]
ph = { b = "dˈaɹiəs", a = "dˈɛɹiəs" }

["Part IV"]
say = "Part fourth"
""",
                encoding="utf-8",
            )
            lex = Lexicon([p], "b")
            # Lexicon entry on monarch name composes cleanly with Roman ordinal normalization
            self.assertEqual(lex.apply("Darius III fled."), "[Darius](/dˈaɹiəs/) the third fled.")
            # Explicit book lexicon entry for "Part IV" takes precedence over automatic normalization
            self.assertEqual(lex.apply("Read Part IV now."), "Read Part fourth now.")
            # Other Parts still normalize automatically
            self.assertEqual(lex.apply("Read Part II now."), "Read Part 2 now.")
            # Inline Misaki overrides are never modified
            self.assertEqual(lex.apply("See [Part IV](/pˈɑːt fˈɔː/) now."), "See [Part IV](/pˈɑːt fˈɔː/) now.")


if __name__ == "__main__":
    unittest.main(verbosity=2)
