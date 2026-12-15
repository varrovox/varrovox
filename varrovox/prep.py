"""Local non-LLM Auto-Prep engine for Kokoro TTS (runs on Intel Arc XPU / MPS / CUDA / CPU).

Generates the exact same reviewable proposal schema as the cloud LLM prep service
(`lexicon`, `sentence_edits`, `sentence_skips`) using four lightweight, purpose-built stages:

1. Cached Curated IPA Lookup:
   - Offline SQLite dictionary (WikiPron + open-dict-data/ipa-dict), with cross-dialect
     outlier rejection so single-dialect homographs don't override valid pronunciations.
   - Exact-headword Wikipedia + Wiktionary proper-noun IPA lookup cached permanently in
     SQLite (rejecting redirects to different headwords and multi-word phrases).
2. Optional Neural G2P Fallback (`charsiu/g2p_multilingual_byT5_tiny_16_layers_100`, ~83 MB)
   — off by default so "Accept all" only applies curated dictionary/Wiki pronunciations;
   opt in via `VARROVOX_LOCAL_PREP_G2P_MODEL=on` (or an explicit model ID).
3. Contextual Heteronym Disambiguation (`MoritzLaurer/ModernBERT-base-zeroshot-v2.0`, ~149M)
   — semantic NLI scoring over full chapter sentences to catch Misaki/spaCy heteronym errors
   (e.g. `lead` metal vs verb, `live` verb vs adj, `wind` up vs breeze, `bow`, `bass`, `read`),
   plus visual-only caption/credit skip classification on `scan.json` refs.
4. Deterministic Spoken-Flow Cleanup
   — catches standalone URL/figure/page skips, tilde approximations (`~4%` -> `about 4%`),
   glued trailing footnote digits (`out.”1` -> `out.”`), inline bare URLs, parenthetical
   figure refs (`(Fig. 3)`), and retirement plan codes (`401(k)` -> `"four oh one K"`).

Models are loaded sequentially and released after each stage so peak extra VRAM stays
well under ~700 MB (safe alongside Kokoro-82M on 4 GB Intel Arc A310 cards).
"""
from __future__ import annotations

import gc
import json
import os
import re
import sqlite3
import sys
import tempfile
import time
import unicodedata
import urllib.parse
from dataclasses import dataclass
from pathlib import Path
from typing import Callable

from .book import CACHE, Book, env_get
from .phonemes import VOWELS, ipa_to_misaki, validate_misaki
from .text import LINK, SEG_ID_PREFIX, Lexicon
from .tts import detect_device

DEFAULT_G2P_MODEL = "charsiu/g2p_multilingual_byT5_tiny_16_layers_100"
DEFAULT_NLI_MODEL = "MoritzLaurer/ModernBERT-base-zeroshot-v2.0"

IPA_DICT_SOURCES: tuple[tuple[str, str, int, str, str], ...] = (
    # (source_name, lang, priority, format, url)
    (
        "wikipron_us",
        "a",
        1,
        "wikipron",
        "https://raw.githubusercontent.com/CUNY-CL/wikipron/master/data/scrape/tsv/eng_latn_us_broad.tsv",
    ),
    (
        "wikipron_uk",
        "b",
        1,
        "wikipron",
        "https://raw.githubusercontent.com/CUNY-CL/wikipron/master/data/scrape/tsv/eng_latn_uk_broad.tsv",
    ),
    (
        "ipadict_us",
        "a",
        2,
        "ipadict",
        "https://raw.githubusercontent.com/open-dict-data/ipa-dict/master/data/en_US.txt",
    ),
    (
        "ipadict_uk",
        "b",
        2,
        "ipadict",
        "https://raw.githubusercontent.com/open-dict-data/ipa-dict/master/data/en_UK.txt",
    ),
)

_CLEAN_WORD_RE = re.compile(r"^[A-Za-zÀ-ÖØ-öø-ÿ][A-Za-zÀ-ÖØ-öø-ÿ'’-]*[A-Za-zÀ-ÖØ-öø-ÿ]$")
_POSSESSIVE_RE = re.compile(r"['’]s$")
_URL_RE = re.compile(r"https?://(?:www\.)?([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+)(?:/[^\s)\]}\"”’>,;]*)?", re.I)
_TILDE_NUM_RE = re.compile(r"(?<!\w)~(?=\$?\d)")
_GLUED_QUOTE_FOOTNOTE_RE = re.compile(r"((?<=[.!?A-Za-z])[”\"\)]|(?<=[.!?])’)(\d{1,2})(?=(?:\s|$|[,;—–]))")
_GLUED_PUNCT_FOOTNOTE_RE = re.compile(r"((?:[a-z]{2,}|(?:19|20)\d{2}|\d+%)[.!?])(\d{1,2})(?=(?:\s+[A-Z“\"‘'•(\[]|\s*$))")
_PAREN_FIG_REF_RE = re.compile(
    r"\s*\(\s*(?:see\s+)?(?:fig(?:ure)?\.?\s*\d+[\w.\-]*|table\s+\d+[\w.\-]*|p{1,2}\.\s*\d+(?:[–-]\d+)?|page\s+\d+)\s*\)",
    re.I,
)
_STANDALONE_CAPTION_RE = re.compile(
    r"^(?:(?:figure|fig\.|table|chart|diagram|photo(?:graph)?|illustration|plate|map)\s*\d+[\w.\-]*(?:\s*[:.—–-]|\s*$)"
    r"|(?:photo|image|illustration|figure|source)\s*(?:credit|by|courtesy(?:\s+of)?)\s*:"
    r"|(?:page|p\.|pp\.)\s*\d+\s*\.?$)",
    re.I,
)
_URL_BOILERPLATE_RE = re.compile(
    r"^(?:\d+[.)]?\s*)?(?:(?:calculator|link|source|see|url|reference|ref|note|website)\s*[A-Za-z0-9]{0,3}\s*[:\-–—]?\s*)?$",
    re.I,
)

# Common tax/retirement plan codes espeak reads literally ("four hundred and one k")
_SPOKEN_CODE_LEXICON: dict[str, tuple[str, str]] = {
    "401(k)": ("four oh one K", "Spoken retirement plan code (avoids espeak reading 'four hundred and one k')"),
    "401(k)s": ("four oh one Ks", "Spoken plural retirement plan code"),
    "403(b)": ("four oh three B", "Spoken retirement plan code (avoids espeak reading 'four hundred and three b')"),
    "403(b)s": ("four oh three Bs", "Spoken plural retirement plan code"),
    "457(b)": ("four fifty-seven B", "Spoken retirement plan code"),
    "457(b)s": ("four fifty-seven Bs", "Spoken plural retirement plan code"),
}


@dataclass(frozen=True)
class HeteronymSense:
    a: str  # Misaki US phonemes
    b: str  # Misaki GB phonemes
    label: str
    hypothesis: str
    min_rel: float = 0.74   # normalized pairwise confidence: best / (best + other)
    min_raw: float = 0.15   # minimum raw entailment probability (or >= 0.08 when min_rel >= 0.88)


# Curated English heteronyms with validated Misaki phonemes (both US 'a' and GB 'b')
# and concise natural-language NLI hypotheses tuned for ModernBERT zero-shot scoring.
HETERONYM_SENSES: dict[str, tuple[HeteronymSense, HeteronymSense]] = {
    "lead": (
        HeteronymSense("lˈɛd", "lˈɛd", "heavy metal (lead)", "This sentence mentions lead metal, lead pipes, or pencil lead.", 0.75, 0.25),
        HeteronymSense("lˈid", "lˈiːd", "guide / go first", "This sentence is about leading, guiding, going first, or causing an outcome."),
    ),
    "leads": (
        HeteronymSense("lˈɛdz", "lˈɛdz", "metal / pencil leads", "This sentence mentions metal lead pieces, pencil leads, or wire leads.", 0.82, 0.30),
        HeteronymSense("lˈidz", "lˈiːdz", "guides / results in", "This sentence is about guiding, resulting in something, or clues and prospects."),
    ),
    "read": (
        HeteronymSense("ɹˈid", "ɹˈiːd", "present / infinitive", "The word read refers to reading now, habitually, or in the future."),
        HeteronymSense("ɹˈɛd", "ɹˈɛd", "past tense / participle", "The word read refers to having already read something in the past."),
    ),
    "live": (
        HeteronymSense("lˈɪv", "lˈɪv", "verb: dwell / reside", "The word live means to stay alive, reside, or live a lifestyle."),
        HeteronymSense("lˈIv", "lˈIv", "adj: alive / in-person", "The word live describes a live event, live broadcast, or living thing."),
    ),
    "lives": (
        HeteronymSense("lˈIvz", "lˈIvz", "plural noun: lifetimes", "The word lives refers to people's lifetimes or personal lives."),
        HeteronymSense("lˈɪvz", "lˈɪvz", "verb: resides / is alive", "The word lives means a person resides or stays alive somewhere."),
    ),
    "wind": (
        HeteronymSense("wˈInd", "wˈInd", "verb: coil / wind up", "The phrase means winding up, turning, or coiling.", 0.80, 0.08),
        HeteronymSense("wˈɪnd", "wˈɪnd", "noun: moving air", "This sentence mentions wind, moving air, or a breeze."),
    ),
    "winds": (
        HeteronymSense("wˈIndz", "wˈIndz", "verb: coils / curves", "The word winds means curves, twists, or coils.", 0.80, 0.15),
        HeteronymSense("wˈɪndz", "wˈɪndz", "plural noun: breezes", "This sentence mentions blowing winds, air currents, or breezes."),
    ),
    "wound": (
        HeteronymSense("wˈund", "wˈuːnd", "injury / hurt", "The word wound refers to a physical injury, cut, or emotional hurt."),
        HeteronymSense("wˈWnd", "wˈWnd", "past of wind / coiled", "The word wound means coiled, wrapped, twisted, or ended up."),
    ),
    "bow": (
        HeteronymSense("bˈW", "bˈW", "bend / ship's front", "The word bow means bending forward in respect or the front of a ship."),
        HeteronymSense("bˈO", "bˈQ", "ribbon / archery / violin", "The word bow refers to a ribbon knot, archery weapon, or violin bow."),
    ),
    "bows": (
        HeteronymSense("bˈWz", "bˈWz", "bends / ship prows", "The word bows means bending forward or the fronts of ships."),
        HeteronymSense("bˈOz", "bˈQz", "ribbons / archery bows", "The word bows refers to tied ribbons, archery weapons, or violin bows."),
    ),
    "row": (
        HeteronymSense("ɹˈW", "ɹˈW", "noisy argument", "The word row refers to a loud argument, quarrel, or fight.", 0.88, 0.40),
        HeteronymSense("ɹˈO", "ɹˈQ", "line / paddle a boat", "The word row refers to a straight line of things or paddling a boat."),
    ),
    "rows": (
        HeteronymSense("ɹˈWz", "ɹˈWz", "arguments / quarrels", "The word rows refers to loud arguments or noisy quarrels.", 0.88, 0.40),
        HeteronymSense("ɹˈOz", "ɹˈQz", "lines / paddles", "The word rows refers to lines of items or paddling a boat."),
    ),
    "tear": (
        HeteronymSense("tˈɛɹ", "tˈɛː", "rip / pull apart", "The word tear means ripping, splitting, or a hole torn in fabric."),
        HeteronymSense("tˈɪɹ", "tˈɪə", "drop from crying", "The word tear refers to crying or a teardrop from an eye."),
    ),
    "tears": (
        HeteronymSense("tˈɛɹz", "tˈɛːz", "rips / tears apart", "The word tears means rips, splits, or tearing something apart."),
        HeteronymSense("tˈɪɹz", "tˈɪəz", "drops from crying", "The word tears refers to crying, weeping, or teardrops."),
    ),
    "bass": (
        HeteronymSense("bˈAs", "bˈAs", "low musical pitch / guitar", "The word bass refers to low musical sound, deep voice, or a bass guitar."),
        HeteronymSense("bˈæs", "bˈas", "type of fish", "The word bass refers to catching or eating a type of fish."),
    ),
    "minute": (
        HeteronymSense("mInˈut", "mInjˈuːt", "adj: tiny / very small", "The word minute means extremely tiny, small, or minor."),
        HeteronymSense("mˈɪnət", "mˈɪnɪt", "noun: 60 seconds", "The word minute refers to sixty seconds or a short amount of time."),
    ),
    "close": (
        HeteronymSense("klˈOs", "klˈQs", "adj/adv: near / intimate", "The word close means nearby, almost, tight, or emotionally intimate."),
        HeteronymSense("klˈOz", "klˈQz", "verb/noun: shut / end", "The word close means shutting, closing down, or the end of a market day."),
    ),
    "use": (
        HeteronymSense("jˈuz", "jˈuːz", "verb: employ / utilize", "Use means the action of using, applying, or employing something."),
        HeteronymSense("jˈus", "jˈuːs", "noun: purpose / usage", "Use refers to usage, purpose, or usefulness as a noun."),
    ),
    "used": (
        HeteronymSense("jˈust", "jˈuːst", "accustomed / formerly did", "Used to means being accustomed to or formerly doing something."),
        HeteronymSense("jˈuzd", "jˈuːzd", "utilized / secondhand", "Used means something was utilized for a task or bought secondhand."),
    ),
    "separate": (
        HeteronymSense("sˈɛpəɹət", "sˈɛpəɹət", "adj: distinct / apart", "Separate describes things that are apart, distinct, or independent."),
        HeteronymSense("sˈɛpəɹAt", "sˈɛpəɹAt", "verb: divide / split", "Separate means the action of dividing or splitting things apart."),
    ),
    "desert": (
        HeteronymSense("dˈɛzəɹt", "dˈɛzət", "noun: dry sandy region", "Desert refers to a dry sandy region or arid wilderness."),
        HeteronymSense("dəzˈɜɹt", "dɪzˈɜːt", "verb: abandon", "Desert means abandoning or leaving someone or a post behind."),
    ),
    "refuse": (
        HeteronymSense("ɹˈɛfjˌus", "ɹˈɛfjuːs", "noun: trash / waste", "Refuse refers to garbage, trash, rubbish, or waste.", 0.85, 0.35),
        HeteronymSense("ɹəfjˈuz", "ɹɪfjˈuːz", "verb: decline / say no", "Refuse means declining, rejecting, or saying no."),
    ),
    "produce": (
        HeteronymSense("pɹˈOdˌus", "pɹˈɒdjuːs", "noun: fruits & vegetables", "Produce refers to fresh fruits and vegetables.", 0.82, 0.30),
        HeteronymSense("pɹədˈus", "pɹədjˈuːs", "verb: create / generate", "Produce means creating, making, or generating something."),
    ),
    "present": (
        HeteronymSense("pɹˈɛzᵊnt", "pɹˈɛzᵊnt", "noun/adj: current / gift / here", "Present refers to the current time, being here, or a gift."),
        HeteronymSense("pɹizˈɛnt", "pɹɪzˈɛnt", "verb: introduce / show", "Present means showing, offering, or delivering a talk or idea."),
    ),
    "record": (
        HeteronymSense("ɹˈɛkəɹd", "ɹˈɛkɔːd", "noun: log / album / best mark", "Record refers to a documented history, vinyl album, or best mark."),
        HeteronymSense("ɹəkˈɔɹd", "ɹɪkˈɔːd", "verb: capture / write down", "Record means capturing audio or video, or writing data down."),
    ),
    "object": (
        HeteronymSense("ˈɑbʤəkt", "ˈɒbʤɛkt", "noun: thing / goal", "Object refers to a physical item, target, or goal."),
        HeteronymSense("əbʤˈɛkt", "əbʤˈɛkt", "verb: protest / oppose", "Object means protesting, opposing, or disagreeing with something."),
    ),
    "project": (
        HeteronymSense("pɹˈɑʤˌɛkt", "pɹˈɒʤɛkt", "noun: undertaking / plan", "Project refers to a planned task, initiative, or undertaking."),
        HeteronymSense("pɹəʤˈɛkt", "pɹəʤˈɛkt", "verb: forecast / cast outward", "Project means forecasting future results or casting light outward."),
    ),
    "contract": (
        HeteronymSense("kˈɑntɹˌækt", "kˈɒntɹakt", "noun: legal agreement", "Contract refers to a legal agreement or formal deal."),
        HeteronymSense("kəntɹˈækt", "kəntɹˈakt", "verb: shrink / catch illness", "Contract means shrinking, tightening, or catching an illness."),
    ),
    "invalid": (
        HeteronymSense("ˈɪnvəlɪd", "ˈɪnvəlɪd", "noun: sick or disabled person", "Invalid refers to a sick, bedridden, or disabled person.", 0.85, 0.35),
        HeteronymSense("ɪnvˈælɪd", "ɪnvˈalɪd", "adj: void / not valid", "Invalid means incorrect, flawed, or not legally valid."),
    ),
    "dove": (
        HeteronymSense("dˈʌv", "dˈʌv", "noun: white bird", "Dove refers to a white bird or symbol of peace."),
        HeteronymSense("dˈOv", "dˈQv", "verb: past tense of dive", "Dove means plunged downward or jumped into water."),
    ),
    "sow": (
        HeteronymSense("sˈW", "sˈW", "noun: female pig", "Sow refers to an adult female pig.", 0.88, 0.40),
        HeteronymSense("sˈO", "sˈQ", "verb: plant seeds", "Sow means planting seeds or spreading doubt."),
    ),
    "console": (
        HeteronymSense("kˈɑnsˌOl", "kˈɒnsQl", "noun: control panel / device", "Console refers to a control panel, cabinet, or gaming system."),
        HeteronymSense("kənsˈOl", "kənsˈQl", "verb: comfort someone", "Console means comforting or soothing someone who is upset."),
    ),
    "content": (
        HeteronymSense("kˈɑntɛnt", "kˈɒntɛnt", "noun: material inside", "Content refers to the information or material inside something."),
        HeteronymSense("kəntˈɛnt", "kəntˈɛnt", "adj/verb: satisfied", "Content means feeling satisfied, pleased, or happy with things."),
    ),
    "polish": (
        HeteronymSense("pˈOlɪʃ", "pˈQlɪʃ", "nationality / language of Poland", "Polish refers to the country of Poland, Polish people, or Polish language.", 0.82, 0.35),
        HeteronymSense("pˈɑlɪʃ", "pˈɒlɪʃ", "shine / refine", "Polish means shining, buffing a surface, or refining something."),
    ),
    "putting": (
        HeteronymSense("pˈʌɾɪŋ", "pˈʌtɪŋ", "golf stroke on a green", "Putting refers to playing golf and rolling a golf ball toward the hole."),
        HeteronymSense("pˈʊɾɪŋ", "pˈʊtɪŋ", "placing / setting down", "Putting means placing, setting, or investing something somewhere."),
    ),
    "does": (
        HeteronymSense("dˈOz", "dˈQz", "plural noun: female deer", "Does refers to female deer, rabbits, or antelope.", 0.92, 0.55),
        HeteronymSense("dˈʌz", "dˈʌz", "verb: third-person of do", "Does is the ordinary verb form of do."),
    ),
    "permit": (
        HeteronymSense("pˈɜɹmɪt", "pˈɜːmɪt", "noun: official license", "Permit refers to an official pass, document, or license."),
        HeteronymSense("pəɹmˈɪt", "pəmˈɪt", "verb: allow", "Permit means allowing or making something possible."),
    ),
    "conduct": (
        HeteronymSense("kˈɑndʌkt", "kˈɒndʌkt", "noun: behavior", "Conduct refers to personal behavior, ethics, or manner."),
        HeteronymSense("kəndˈʌkt", "kəndˈʌkt", "verb: carry out / direct", "Conduct means carrying out a task, leading an orchestra, or conducting electricity."),
    ),
    "increase": (
        HeteronymSense("ˈɪnkɹis", "ˈɪnkɹiːs", "noun: a rise / gain", "Increase refers to a rise, growth, or gain as a noun."),
        HeteronymSense("ɪnkɹˈis", "ɪnkɹˈiːs", "verb: grow larger", "Increase means the action of growing larger or raising an amount."),
    ),
    "progress": (
        HeteronymSense("pɹˈɑɡɹɛs", "pɹˈQɡɹɛs", "noun: forward movement", "Progress refers to forward movement or improvement as a noun."),
        HeteronymSense("pɹəɡɹˈɛs", "pɹəɡɹˈɛs", "verb: advance / develop", "Progress means advancing or moving forward over time."),
    ),
    "address": (
        HeteronymSense("ˈædɹɛs", "ˈadɹɛs", "noun: location / speech", "Address refers to a street location, web address, or formal speech."),
        HeteronymSense("ədɹˈɛs", "ədɹˈɛs", "verb: speak to / tackle", "Address means speaking to someone or tackling an issue."),
    ),
    "graduate": (
        HeteronymSense("ɡɹˈæʤuət", "ɡɹˈaʤuət", "noun/adj: degree holder", "Graduate refers to a person holding a degree or graduate-level study."),
        HeteronymSense("ɡɹˈæʤuAt", "ɡɹˈaʤuAt", "verb: finish a degree", "Graduate means finishing school or earning a degree."),
    ),
    "estimate": (
        HeteronymSense("ˈɛstəmət", "ˈɛstɪmət", "noun: rough figure", "Estimate refers to an approximate number or quote as a noun."),
        HeteronymSense("ˈɛstəmAt", "ˈɛstɪmAt", "verb: calculate roughly", "Estimate means roughly calculating or judging a value."),
    ),
    "moderate": (
        HeteronymSense("mˈɑdəɹət", "mˈɒdəɹət", "adj/noun: reasonable / mild", "Moderate describes something mild, average, or not extreme."),
        HeteronymSense("mˈɑdəɹAt", "mˈɒdəɹAt", "verb: temper / chair", "Moderate means softening something or chairing a discussion."),
    ),
    "deliberate": (
        HeteronymSense("dəlˈɪbəɹət", "dɪlˈɪbəɹət", "adj: intentional / careful", "Deliberate describes something intentional or done on purpose."),
        HeteronymSense("dəlˈɪbəɹAt", "dɪlˈɪbəɹAt", "verb: discuss carefully", "Deliberate means thinking carefully or debating a decision."),
    ),
    "alternate": (
        HeteronymSense("ˈɔltəɹnət", "ˈɔːltənət", "adj/noun: substitute / every other", "Alternate refers to a substitute option or every second item."),
        HeteronymSense("ˈɔltəɹnAt", "ˈɔːltənAt", "verb: take turns", "Alternate means switching back and forth or taking turns."),
    ),
    "associate": (
        HeteronymSense("əsˈOʃiət", "əsˈQʃiət", "noun/adj: colleague / partner", "Associate refers to a colleague, partner, or junior rank."),
        HeteronymSense("əsˈOʃiAt", "əsˈQʃiAt", "verb: connect mentally", "Associate means linking or connecting ideas together."),
    ),
    "resume": (
        HeteronymSense("ɹˈɛzəmA", "ɹˈɛzjʊmA", "noun: job CV", "Resume refers to a job CV or work history document.", 0.82, 0.30),
        HeteronymSense("ɹəzˈum", "ɹɪzjˈuːm", "verb: start again", "Resume means starting again or continuing after a pause."),
    ),
}

# Prioritization order when capping heteronym occurrences on very large books
_HIGH_RISK_HETERONYMS = frozenset({
    "lead", "leads", "read", "live", "lives", "wind", "winds", "wound", "bow", "bows",
    "row", "rows", "tear", "tears", "bass", "minute", "close", "use", "used", "separate",
    "polish", "putting", "desert", "refuse", "produce", "present", "record", "object",
    "project", "contract", "invalid", "dove", "sow", "console", "content", "resume",
})


def _env_truthy(suffix: str, default: bool = False) -> bool:
    raw = env_get(suffix)
    if not raw:
        return default
    return raw.strip().lower() in ("1", "true", "yes", "on")


def _release_torch(model, device: str):
    """Delete a model and reclaim accelerator VRAM immediately."""
    del model
    gc.collect()
    try:
        import torch

        if device.startswith("cuda") and torch.cuda.is_available():
            torch.cuda.empty_cache()
        elif device.startswith("xpu") and hasattr(torch, "xpu") and torch.xpu.is_available():
            torch.xpu.empty_cache()
        elif device.startswith("mps") and hasattr(torch, "mps") and hasattr(torch.mps, "empty_cache"):
            torch.mps.empty_cache()
    except Exception:
        pass


# ---------------------------------------------------------------------------
# Phoneme comparison & normalization
# ---------------------------------------------------------------------------

def _normalize_ipa_str(raw: str) -> str:
    """Clean raw IPA string (from dictionary or neural G2P) for storage in lexicon."""
    s = raw.strip()
    if "," in s:
        s = s.split(",", 1)[0].strip()
    if len(s) >= 2 and ((s[0] == "/" and s[-1] == "/") or (s[0] == "[" and s[-1] == "]")):
        s = s[1:-1].strip()
    s = s.replace(" ", "").replace("g", "ɡ")
    return s


def _primary_stress_vowel_idx(ph: str) -> int:
    """Return 0-based vowel index carrying primary stress `ˈ`, or -1 if none."""
    v_idx = 0
    saw_primary = False
    for ch in ph:
        if ch == "ˈ":
            saw_primary = True
        elif ch in VOWELS:
            if saw_primary:
                return v_idx
            v_idx += 1
    return -1


def _phonetic_signature(ph: str) -> str:
    """Reduce a Misaki phoneme string to a coarse phonetic signature for diffing.

    Preserves stressed vowels and consonants strictly while collapsing minor allophonic
    differences that Kokoro renders near-identically (secondary stress, length marks,
    tapped r/t, cot-caught vowel variants, and unstressed schwa/ɪ/ᵊ reduction).
    """
    out: list[str] = []
    stressed_next = False
    for ch in ph.replace("ᵊ", "ə"):
        if ch in ("ˌ", "ː", " ", "ʔ"):
            continue
        if ch == "ˈ":
            stressed_next = True
            continue
        if ch in VOWELS:
            if stressed_next:
                # Keep stressed vowels distinct except trivial dialect pairs
                mapped = {"æ": "a", "ɒ": "ɑ", "ɔ": "ɑ", "O": "Q", "ᵻ": "ɪ"}.get(ch, ch)
                out.append(mapped)
                stressed_next = False
            else:
                # Unstressed reduced vowels frequently vary between espeak and Wiktionary
                mapped = {"ɪ": "ə", "ᵻ": "ə", "æ": "a", "ɒ": "ɑ", "ɔ": "ɑ", "O": "Q"}.get(ch, ch)
                out.append(mapped)
        else:
            mapped = {"ɾ": "t"}.get(ch, ch)
            out.append(mapped)
    return "".join(out)


def _consonant_skeleton(ph: str) -> str:
    return "".join(ch for ch in _phonetic_signature(ph) if ch not in VOWELS)


def _rhotic_agnostic_consonants(ph: str) -> str:
    """Consonant skeleton ignoring rhotic `ɹ` so US and UK dialects can be cross-checked."""
    return _consonant_skeleton(ph).replace("ɹ", "")


def _stressed_vowel(ph: str) -> str:
    sig = _phonetic_signature(ph)
    idx = _primary_stress_vowel_idx(ph)
    vowels = [ch for ch in sig if ch in VOWELS]
    if 0 <= idx < len(vowels):
        return vowels[idx]
    return vowels[0] if vowels else ""


def _levenshtein(a: str, b: str) -> int:
    if a == b:
        return 0
    if not a:
        return len(b)
    if not b:
        return len(a)
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, 1):
        curr = [i]
        for j, cb in enumerate(b, 1):
            cost = 0 if ca == cb else 1
            curr.append(min(curr[j - 1] + 1, prev[j] + 1, prev[j - 1] + cost))
        prev = curr
    return prev[-1]


def _meaningful_phoneme_diff(cand_ph: str, current_phs: list[str], *, strict: bool = False) -> bool:
    """Return True if `cand_ph` meaningfully differs from every current phoneme in `current_phs`."""
    if not cand_ph:
        return False
    if not current_phs:
        return True
    cand_sig = _phonetic_signature(cand_ph)
    cand_stress = _primary_stress_vowel_idx(cand_ph)
    cand_cons = _consonant_skeleton(cand_ph)
    cand_sv = _stressed_vowel(cand_ph)

    for cur in current_phs:
        if not cur or cur == "∅":
            continue
        cur_sig = _phonetic_signature(cur)
        cur_stress = _primary_stress_vowel_idx(cur)
        if cand_sig == cur_sig and (cand_stress == cur_stress or cand_stress == -1 or cur_stress == -1):
            return False
        dist = _levenshtein(cand_sig, cur_sig)
        stress_shifted = cand_stress != -1 and cur_stress != -1 and cand_stress != cur_stress
        if strict:
            # For neural G2P, require a clear difference (stress shift, different stressed vowel,
            # different consonant skeleton, or edit distance >= 2) to minimize noise.
            cur_cons = _consonant_skeleton(cur)
            cur_sv = _stressed_vowel(cur)
            if not (stress_shifted or cand_sv != cur_sv or cand_cons != cur_cons or dist >= 2):
                return False
        else:
            # For human-curated dictionaries, any non-trivial phonetic or stress difference counts.
            if dist == 0 and not stress_shifted:
                return False
    return True


_BACKMATTER_TITLE_RE = re.compile(
    r"^(?:"
    r"(?:select(?:ed)?\s+)?bibliograph(?:y|ies)(?:\b.*)?"
    r"|further\s+reading(?:\b.*)?|works\s+cited(?:\b.*)?|references|sources"
    r"|(?:explanatory|textual|chapter|source|bibliographical)\s+notes?(?:\b.*)?"
    r"|notes?(?:\s+(?:and\s+references|on\s+the\s+text|to\s+the\s+text))?"
    r"|endnotes?(?:\b.*)?|footnotes?(?:\b.*)?"
    r"|index(?:\s+of\b.*)?|(?:general|subject|name)\s+index"
    r"|glossar(?:y|ies)(?:\s+of\b.*)?"
    r"|appendi(?:x|ces)(?:\b.*)?"
    r"|(?:list\s+of\s+)?(?:maps?|illustrations?|figures?|tables?|plates?|abbreviations?)"
    r"|copyright(?:\s+page)?|colophon|imprint|permissions?|credits?"
    r"|acknowledg(?:e)?ments?|about\s+the\s+(?:author|authors|translator|publisher|book)"
    r"|(?:also|other\s+books?|books?)\s+by\b.*|praise\s+for\b.*"
    r"|(?:table\s+of\s+)?contents|title\s+page|half[\s-]+title|cover|dedication"
    r"|timeline(?:\s+(?:for|of)\b.*)?|chronolog(?:y|ical\s+table)(?:\s+of\b.*)?"
    r")$",
    re.I,
)


_BACKMATTER_CONT_PREV_RE = re.compile(
    r"(?:notes?|endnotes?|footnotes?|maps?|illustrations?|plates?|appendi(?:x|ces)|glossar(?:y|ies))",
    re.I,
)


def is_backmatter_chapter(title: str, file_name: str = "") -> bool:
    """Return True when a chapter title looks like frontmatter or scholarly apparatus."""
    t = re.sub(r"\s+", " ", (title or "").strip()).rstrip(".:")
    if not t:
        return False
    if t.startswith("*"):
        return True
    return bool(_BACKMATTER_TITLE_RE.match(t))


def detect_backmatter_chapters(chapters: list[dict]) -> set[str]:
    """Identify frontmatter/backmatter chapter files, including split apparatus sections."""
    if not chapters:
        return set()
    titles = [str(ch.get("title") or "") for ch in chapters]
    flags = [is_backmatter_chapter(t, str(ch.get("file") or "")) for t, ch in zip(titles, chapters)]
    n = len(chapters)
    # Catch split sub-sections sandwiched inside backmatter apparatus in the second half
    # (e.g. a split "Books Five and Six" notes section between "Explanatory Notes" and "Textual Notes").
    if n >= 6:
        half = n // 2
        for i in range(half, n - 1):
            if not flags[i] and flags[i - 1] and flags[i + 1] and _BACKMATTER_CONT_PREV_RE.search(titles[i - 1]):
                flags[i] = True
    excluded = {str(ch.get("file") or "") for ch, is_bm in zip(chapters, flags) if is_bm and ch.get("file")}
    # Never exclude every chapter in a book.
    if len(excluded) >= n:
        return set()
    return excluded


def select_prep_chapters(
    chapters: list[dict],
    *,
    include_chapters: set[str] | None = None,
    exclude_backmatter: bool = True,
) -> tuple[set[str], set[str]]:
    """Return `(active_chapter_files, excluded_chapter_files)` for Auto-Prep."""
    all_files = {str(ch.get("file") or "") for ch in chapters if ch.get("file")}
    if include_chapters is not None:
        active = all_files & set(include_chapters)
        if not active:
            return all_files, set()
        return active, all_files - active
    if not exclude_backmatter:
        return all_files, set()
    excluded = detect_backmatter_chapters(chapters)
    active = all_files - excluded
    if not active:
        return all_files, set()
    return active, excluded


def _select_best_dict_ipa(
    hits: dict[str, tuple[str, str]],
    lang: str,
    current_phs: list[str],
) -> tuple[str, str, dict[str, str]] | None:
    """Pick the best dialect IPA from `hits`, rejecting single-dialect homograph outliers.

    Example: UK WikiPron lists "Barca" as Spanish "Barça" (/bɑːsə/, consonant skeleton `bs`),
    whereas US WikiPron (/bɑɹkə/) and eSpeak (/bˈɑːkə/) both agree on `bk`. When the target
    dialect disagrees with BOTH the other dialect and eSpeak while the other dialect matches
    eSpeak's consonants, prefer the consensus dialect.
    """
    other = "a" if lang == "b" else "b"
    target_hit = hits.get(lang)
    other_hit = hits.get(other)
    if not target_hit and not other_hit:
        return None
    if not target_hit:
        assert other_hit is not None
        return other_hit[0], other_hit[1], {other: other_hit[0]}

    ipa_map = {k: v[0] for k, v in hits.items()}
    if not other_hit:
        return target_hit[0], target_hit[1], ipa_map

    target_ph = ipa_to_misaki(target_hit[0], lang)
    other_ph = ipa_to_misaki(other_hit[0], other)
    t_cons = _rhotic_agnostic_consonants(target_ph)
    o_cons = _rhotic_agnostic_consonants(other_ph)
    if t_cons and o_cons and t_cons != o_cons:
        espeak_cons = {_rhotic_agnostic_consonants(p) for p in current_phs if p and p != "∅"}
        if o_cons in espeak_cons and t_cons not in espeak_cons:
            return other_hit[0], other_hit[1], {lang: other_hit[0], other: other_hit[0]}
    return target_hit[0], target_hit[1], ipa_map


def _g2p_plausible_for_word(word: str, cand_ph: str, current_phs: list[str]) -> bool:
    """Reject obvious neural G2P hallucinations (e.g., turning initial 'Adr-' into 'Eye-dr-')."""
    alpha = re.sub(r"[^A-Za-z]", "", word).lower()
    if len(alpha) < 3 or not cand_ph:
        return False
    cand_sig = _phonetic_signature(cand_ph)
    if len(cand_sig) < max(2, int(len(alpha) * 0.4)) or len(cand_sig) > int(len(alpha) * 1.8) + 2:
        return False

    # Reject ByT5 hallucinating leading /aɪ/ ("eye-") on single initial 'a' + consonant (e.g. Adrastus)
    if (
        len(alpha) >= 4
        and alpha[0] == "a"
        and alpha[1] not in "aeiouyh"
        and cand_sig.startswith("I")
    ):
        espeak_starts_i = any(_phonetic_signature(p).startswith("I") for p in current_phs if p and p != "∅")
        if not espeak_starts_i:
            return False

    # Reject extreme consonant-skeleton drift relative to eSpeak
    cand_cons = _rhotic_agnostic_consonants(cand_ph)
    valid_cur = [_rhotic_agnostic_consonants(p) for p in current_phs if p and p != "∅"]
    if cand_cons and valid_cur:
        best_dist = min(_levenshtein(cand_cons, c) for c in valid_cur)
        max_allowed = max(2, min(len(cand_cons), min(len(c) for c in valid_cur)) // 2)
        if best_dist > max_allowed:
            return False
    return True


def _same_heteronym_sense(cur_ph: str, sense_ph: str) -> bool:
    """Check whether Misaki's current phonemes already match a target heteronym sense."""
    if not cur_ph or not sense_ph:
        return False
    if cur_ph == sense_ph:
        return True
    return (
        _phonetic_signature(cur_ph) == _phonetic_signature(sense_ph)
        and _primary_stress_vowel_idx(cur_ph) == _primary_stress_vowel_idx(sense_ph)
    )


# ---------------------------------------------------------------------------
# Stage 1: Cached SQLite IPA Dictionary (WikiPron + open-dict-data/ipa-dict)
# ---------------------------------------------------------------------------

def _parse_ipa_lines(lines, fmt: str) -> list[tuple[str, str]]:
    """Parse word -> IPA pairs from WikiPron TSV or ipa-dict TXT lines."""
    pairs: list[tuple[str, str]] = []
    for raw in lines:
        line = raw.strip()
        if not line or line.startswith("#") or "\t" not in line:
            continue
        word, ipa_raw = line.split("\t", 1)
        word = word.strip()
        if not word or " " in word or "\t" in word:
            continue
        if fmt == "wikipron":
            ipa = _normalize_ipa_str(ipa_raw.replace(" ", ""))
        else:
            ipa = _normalize_ipa_str(ipa_raw)
        if not ipa:
            continue
        pairs.append((word, ipa))
    return pairs


def build_ipa_dict_db(
    db_path: Path,
    source_rows: list[tuple[str, str, int, list[tuple[str, str]]]],
) -> int:
    """Atomically write parsed `(source, lang, priority, [(word, ipa), ...])` into SQLite."""
    db_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".ipa_dict_", suffix=".sqlite", dir=str(db_path.parent))
    os.close(fd)
    tmp_path = Path(tmp_name)
    total = 0
    try:
        conn = sqlite3.connect(str(tmp_path))
        try:
            conn.execute("PRAGMA journal_mode=OFF")
            conn.execute("PRAGMA synchronous=OFF")
            conn.execute("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)")
            conn.execute(
                """
                CREATE TABLE entries (
                    word TEXT NOT NULL,
                    word_lower TEXT NOT NULL,
                    lang TEXT NOT NULL,
                    ipa TEXT NOT NULL,
                    priority INTEGER NOT NULL,
                    source TEXT NOT NULL,
                    PRIMARY KEY (word, lang, source)
                )
                """
            )
            for source, lang, priority, pairs in source_rows:
                batch = [
                    (w, w.lower().replace("’", "'"), lang, ipa, priority, source)
                    for w, ipa in pairs
                ]
                conn.executemany(
                    "INSERT OR IGNORE INTO entries (word, word_lower, lang, ipa, priority, source) VALUES (?, ?, ?, ?, ?, ?)",
                    batch,
                )
                total += len(batch)
            conn.execute("CREATE INDEX idx_entries_lower ON entries(word_lower, lang, priority)")
            conn.execute("INSERT OR REPLACE INTO meta (key, value) VALUES ('version', '1')")
            conn.commit()
        finally:
            conn.close()
        os.replace(tmp_path, db_path)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise
    return total


class IPADictionary:
    """Fast SQLite-backed IPA dictionary built lazily from WikiPron + ipa-dict."""

    def __init__(self, dict_dir: Path, *, offline: bool = False):
        self.dict_dir = dict_dir
        self.db_path = dict_dir / "ipa_dict.sqlite"
        self.offline = offline
        self._conn: sqlite3.Connection | None = None

    def ensure_ready(self, emit: Callable[[dict], None] | None = None) -> bool:
        if self.db_path.exists():
            return True
        if self.offline:
            return False

        import requests

        source_rows: list[tuple[str, str, int, list[tuple[str, str]]]] = []
        for idx, (name, lang, priority, fmt, url) in enumerate(IPA_DICT_SOURCES):
            if emit:
                emit({
                    "event": "prep_progress",
                    "pct": 10 + idx * 4,
                    "msg": f"Downloading IPA dictionary ({name})…",
                })
            try:
                resp = requests.get(url, timeout=(10, 45))
                resp.raise_for_status()
                pairs = _parse_ipa_lines(resp.text.splitlines(), fmt)
                if pairs:
                    source_rows.append((name, lang, priority, pairs))
            except Exception as ex:
                print(f"warning: failed to fetch IPA dictionary {name} ({url}): {ex}", file=sys.stderr)

        if not source_rows:
            return False
        if emit:
            emit({"event": "prep_progress", "pct": 28, "msg": "Indexing local IPA dictionary…"})
        count = build_ipa_dict_db(self.db_path, source_rows)
        print(f"prep: indexed {count} IPA dictionary entries -> {self.db_path}", file=sys.stderr)
        return True

    def _connect(self) -> sqlite3.Connection | None:
        if self._conn is not None:
            return self._conn
        if not self.db_path.exists():
            return None
        self._conn = sqlite3.connect(f"file:{self.db_path}?mode=ro", uri=True)
        return self._conn

    def lookup(self, word: str) -> dict[str, tuple[str, str]]:
        """Look up `word` across US ('a') and UK ('b') dialects. Returns {lang: (ipa, source)}."""
        conn = self._connect()
        if conn is None:
            return {}
        norm_word = word.replace("’", "'")
        lower_word = norm_word.lower()
        out: dict[str, tuple[str, str]] = {}
        for lang in ("a", "b"):
            row = conn.execute(
                "SELECT ipa, source FROM entries WHERE word = ? AND lang = ? ORDER BY priority ASC LIMIT 1",
                (norm_word, lang),
            ).fetchone()
            if row is None:
                row = conn.execute(
                    "SELECT ipa, source FROM entries WHERE word_lower = ? AND lang = ? ORDER BY priority ASC LIMIT 1",
                    (lower_word, lang),
                ).fetchone()
            if row is not None:
                out[lang] = (row[0], row[1])
        return out

    def close(self):
        if self._conn is not None:
            self._conn.close()
            self._conn = None


# ---------------------------------------------------------------------------
# Stage 1b: Cached Wikipedia + Wiktionary Proper-Noun IPA Lookup
# ---------------------------------------------------------------------------

_WIKI_USER_AGENT = "Varrovox/1.0 (https://varrovox.com; audiobook pronunciation prep)"
_IPAC_EN_SKIP_TOKENS = frozenset({
    "", "us", "uk", "en", "pron", "also", "locally", "local", "or", "formerly",
    "usually", "commonly", "rarely", "sometimes", "archaic", "often", "informal",
    "formal", "and", ",", ";", ",_", "-", "–", "—", "!",
})
_IPAC_EN_ALT_SEPARATORS = frozenset({"or", "also", ",", ";", ",_"})
_IPAC_EN_NEXT_ALT_MARKERS = frozenset({
    "or", "also", "us", "uk", "ga", "rp", "ssb", "genam", "locally", "local",
    "formerly", "usually", "commonly", "rarely", "sometimes", "archaic", "often",
})
_IPAC_EN_RE = re.compile(r"\{\{\s*IPAc-en\s*\|([^}]+)\}\}", re.I)
_WIKI_IPA_EN_RE = re.compile(r"\{\{\s*(?:IPA-en|IPA\s*\|\s*en)\s*\|([^}]+)\}\}", re.I)
_RESPELL_RE = re.compile(r"\{\{\s*respell\s*\|([^}]+)\}\}", re.I)
_WIKT_EN_SECTION_RE = re.compile(r"==\s*English\s*==(.*?)(?:\n==[^=]|$)", re.S)
_WIKT_IPA_RE = re.compile(r"\{\{\s*IPA\s*\|\s*en\s*\|([^}]+)\}\}", re.I)
_WIKI_PARENS_SUFFIX_RE = re.compile(r"\s*\([^)]*\)\s*$")


def _norm_wiki_headword(text: str) -> str:
    """Normalize a word or Wikipedia/Wiktionary title for exact headword comparison."""
    s = _WIKI_PARENS_SUFFIX_RE.sub("", (text or "").strip())
    s = s.replace("’", "'").replace("‘", "'")
    s = (
        s.replace("Æ", "Ae")
        .replace("æ", "ae")
        .replace("Œ", "Oe")
        .replace("œ", "oe")
        .replace("ß", "ss")
    )
    s = unicodedata.normalize("NFKD", s)
    s = "".join(ch for ch in s if not unicodedata.combining(ch))
    return re.sub(r"\s+", " ", s).strip().lower()


def _wiki_title_matches_word(word: str, resolved_title: str) -> bool:
    """Return True only when a resolved Wikipedia/Wiktionary title matches `word` itself.

    Accepts case/diacritic/ligature differences and trailing disambiguation suffixes
    like `Sicyon (ancient city)`, while rejecting redirects to different words such as
    `Zancle -> Messina`, `Branchidae -> Didyma`, or `Megarians -> Megara`.
    """
    w = _norm_wiki_headword(word)
    t = _norm_wiki_headword(resolved_title)
    return bool(w) and w == t


def _extract_wiki_lead_opening(wikitext: str) -> str:
    """Scope Wikipedia lead parsing to the opening clause right around the bold headword."""
    if not wikitext:
        return ""
    for para in re.split(r"\n\s*\n", wikitext):
        # Skip infobox / table-only blocks where lines start with `|`, `!`, or `{|`
        prose_lines = [
            ln for ln in para.splitlines()
            if not ln.lstrip().startswith(("|", "!", "{|"))
        ]
        prose = "\n".join(prose_lines)
        bold_idx = prose.find("'''")
        if bold_idx >= 0:
            return prose[bold_idx : bold_idx + 500]
    return wikitext.split("\n\n", 1)[0]


def _extract_ipa_from_slash(raw: str) -> str:
    m = re.search(r"[/\[]([^/\[\]|]+)[/\]]", raw)
    if not m:
        return ""
    return _normalize_ipa_str(m.group(1))


def _parse_respell_template(wikitext: str) -> str:
    m = _RESPELL_RE.search(wikitext or "")
    if not m:
        return ""
    parts: list[str] = []
    for tok in m.group(1).split("|"):
        tok = tok.strip()
        if not tok or "=" in tok:
            continue
        if tok in ("_", " "):
            parts.append(" ")
        else:
            parts.append(tok)
    if not parts:
        return ""
    out = ""
    for p in parts:
        if p == " ":
            out += " "
        elif out and not out.endswith(" "):
            out += "-" + p
        else:
            out += p
    return out.strip()


def _parse_ipac_en_template(wikitext: str, *, single_word: bool = True) -> tuple[dict[str, str], str]:
    """Extract English IPA (dialect map) and optional respelling from Wikipedia lead wikitext."""
    if not wikitext:
        return {}, ""
    lead = _extract_wiki_lead_opening(wikitext)
    respell = _parse_respell_template(lead)
    if single_word and " " in respell:
        respell = ""
    ipa_map: dict[str, str] = {}

    for m in _IPAC_EN_RE.finditer(lead):
        raw_params = [
            p.strip()
            for p in m.group(1).split("|")
            if p.strip() and "=" not in p
        ]
        dialect = ""
        tokens: list[str] = []
        multi_word = False
        for idx, p_clean in enumerate(raw_params):
            low = p_clean.lower()
            if low in ("us", "ga", "genam") and not tokens:
                dialect = "a"
                continue
            if low in ("uk", "rp", "ssb") and not tokens:
                dialect = "b"
                continue
            if p_clean == "_":
                if not tokens:
                    continue
                next_low = raw_params[idx + 1].lower() if idx + 1 < len(raw_params) else ""
                if next_low in _IPAC_EN_NEXT_ALT_MARKERS or next_low in _IPAC_EN_ALT_SEPARATORS:
                    break
                if single_word:
                    multi_word = True
                    break
                tokens.append(" ")
                continue
            # Stop at alternative pronunciation separators once we have IPA content
            if low in _IPAC_EN_ALT_SEPARATORS and tokens:
                break
            if low in _IPAC_EN_SKIP_TOKENS:
                continue
            if single_word and any(ch.isspace() for ch in p_clean):
                multi_word = True
                break
            tokens.append(p_clean)
        if multi_word:
            continue
        ipa = _normalize_ipa_str("".join(tokens))
        if not ipa or (single_word and any(ch.isspace() for ch in ipa)):
            continue
        if dialect:
            ipa_map.setdefault(dialect, ipa)
        else:
            ipa_map.setdefault("a", ipa)
            ipa_map.setdefault("b", ipa)
        if "a" in ipa_map and "b" in ipa_map:
            break

    if not ipa_map:
        for m in _WIKI_IPA_EN_RE.finditer(lead):
            raw_params = [p.strip() for p in m.group(1).split("|") if p.strip()]
            for p in raw_params:
                if "=" in p:
                    continue
                ipa = _extract_ipa_from_slash(p) or (
                    _normalize_ipa_str(p) if re.search(r"[ˈˌəɪɛæɑɒɔʊʌʃʒθðŋɹː]", p) else ""
                )
                if ipa and not (single_word and any(ch.isspace() for ch in ipa)):
                    ipa_map.setdefault("a", ipa)
                    ipa_map.setdefault("b", ipa)
                    break
            if ipa_map:
                break

    return ipa_map, respell


def _parse_wiktionary_english_ipa(wikitext: str) -> dict[str, str]:
    """Extract English US ('a') and UK ('b') IPA from a Wiktionary page's ==English== section."""
    if not wikitext:
        return {}
    sec = _WIKT_EN_SECTION_RE.search(wikitext)
    if not sec:
        return {}
    etxt = sec.group(1)
    ipa_map: dict[str, str] = {}
    neutral = ""
    for m in _WIKT_IPA_RE.finditer(etxt):
        params = [p.strip() for p in m.group(1).split("|") if p.strip()]
        accent = ""
        ipas: list[str] = []
        for p in params:
            if "=" in p:
                k, v = p.split("=", 1)
                if k.strip().lower() in ("a", "accent"):
                    accent = v.strip().lower()
                continue
            cand = _extract_ipa_from_slash(p)
            if cand:
                ipas.append(cand)
        if not ipas:
            continue
        first_ipa = ipas[0]
        if any(tag in accent for tag in ("us", "ga", "genam", "american")):
            ipa_map.setdefault("a", first_ipa)
        elif any(tag in accent for tag in ("uk", "rp", "ssb", "british")):
            ipa_map.setdefault("b", first_ipa)
        elif not neutral:
            neutral = first_ipa
    if neutral:
        ipa_map.setdefault("a", neutral)
        ipa_map.setdefault("b", neutral)
    return ipa_map


class WikiIPALookup:
    """Batch Wikipedia + Wiktionary proper-noun IPA lookup cached in `wiki_ipa_cache.sqlite`."""

    BATCH_SIZE = 50
    MISS_TTL_SECONDS = 30 * 24 * 3600  # re-check misses after 30 days
    # Bump whenever redirect/title-matching rules tighten so stale entries auto-purge
    CACHE_VERSION = 2

    def __init__(self, db_path: Path, *, offline: bool = False):
        self.db_path = db_path
        self.offline = offline

    def _open_rw(self) -> sqlite3.Connection | None:
        if self.offline and not self.db_path.exists():
            return None
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        conn = sqlite3.connect(str(self.db_path), timeout=10)
        ver = int(conn.execute("PRAGMA user_version").fetchone()[0] or 0)
        if ver < self.CACHE_VERSION:
            conn.execute("DROP TABLE IF EXISTS wiki_cache")
            conn.execute(f"PRAGMA user_version = {self.CACHE_VERSION}")
        conn.execute(
            """
            CREATE TABLE IF NOT EXISTS wiki_cache (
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
        conn.commit()
        return conn

    @staticmethod
    def _resolve_mediawiki_query(titles: list[str], data: dict) -> dict[str, str]:
        """Map requested titles to matching page wikitext, rejecting redirects to other words."""
        query = data.get("query") or {}
        norm_map = {
            n["from"]: n["to"]
            for n in query.get("normalized") or []
            if "from" in n and "to" in n
        }
        redir_map = {
            r["from"]: r["to"]
            for r in query.get("redirects") or []
            if "from" in r and "to" in r
        }
        by_title: dict[str, str] = {}
        for page in query.get("pages") or []:
            t = page.get("title") or ""
            revs = page.get("revisions") or []
            if not t or not revs:
                continue
            content = ((revs[0].get("slots") or {}).get("main") or {}).get("content") or ""
            if content:
                by_title[t] = content

        resolved: dict[str, str] = {}
        for orig in titles:
            cur = norm_map.get(orig, orig)
            seen: set[str] = set()
            while cur in redir_map and cur not in seen:
                seen.add(cur)
                cur = redir_map[cur]
            if cur in by_title and _wiki_title_matches_word(orig, cur):
                resolved[orig] = by_title[cur]
        return resolved

    def _fetch_mediawiki_batch(
        self,
        host: str,
        titles: list[str],
        *,
        lead_only: bool,
    ) -> dict[str, str]:
        import requests

        params = {
            "action": "query",
            "titles": "|".join(titles),
            "prop": "revisions",
            "rvprop": "content",
            "rvslots": "main",
            "redirects": "1",
            "format": "json",
            "formatversion": "2",
        }
        if lead_only:
            params["rvsection"] = "0"
        url = f"https://{host}/w/api.php?{urllib.parse.urlencode(params)}"
        resp = requests.get(
            url,
            headers={"User-Agent": _WIKI_USER_AGENT},
            timeout=(6, 15),
        )
        resp.raise_for_status()
        return self._resolve_mediawiki_query(titles, resp.json())

    def lookup_many(
        self,
        words: list[str],
        emit: Callable[[dict], None] | None = None,
    ) -> dict[str, dict[str, object]]:
        """Look up proper nouns in cache, then Wikipedia/Wiktionary in batches of 50.

        Returns `{word: {"ipa": {"a": ..., "b": ...}, "respell": ..., "source": "wikipedia"|"wiktionary"}}`.
        """
        if not words:
            return {}
        now = int(time.time())
        results: dict[str, dict[str, object]] = {}
        to_fetch: list[str] = []

        conn = self._open_rw()
        try:
            if conn is not None:
                for w in words:
                    low = w.lower().replace("’", "'")
                    row = conn.execute(
                        "SELECT status, ipa_a, ipa_b, respell, source, updated_at FROM wiki_cache WHERE word_lower = ?",
                        (low,),
                    ).fetchone()
                    if row is not None:
                        status, ipa_a, ipa_b, respell, source, updated_at = row
                        if status == "hit":
                            ipa_map = {}
                            if ipa_a:
                                ipa_map["a"] = ipa_a
                            if ipa_b:
                                ipa_map["b"] = ipa_b
                            if ipa_map:
                                results[w] = {"ipa": ipa_map, "respell": respell, "source": source or "wikipedia"}
                            continue
                        if status == "miss" and (now - int(updated_at or 0)) < self.MISS_TTL_SECONDS:
                            continue
                    to_fetch.append(w)
            else:
                to_fetch = list(words)

            if self.offline or not to_fetch:
                return results

            to_cache: list[tuple[str, str, str, str, str, str, int]] = []
            for start in range(0, len(to_fetch), self.BATCH_SIZE):
                batch = to_fetch[start : start + self.BATCH_SIZE]
                if emit:
                    emit({
                        "event": "prep_progress",
                        "pct": 24 + min(10, (start // self.BATCH_SIZE) * 4),
                        "msg": f"Checking Wikipedia & Wiktionary for {len(batch)} proper noun(s)…",
                    })
                unresolved_wikt: list[str] = []
                try:
                    wp_pages = self._fetch_mediawiki_batch("en.wikipedia.org", batch, lead_only=True)
                except Exception as ex:
                    print(f"warning: Wikipedia IPA batch lookup skipped: {ex}", file=sys.stderr)
                    wp_pages = {}
                    # Network error — do not poison miss cache for this batch
                    continue

                for w in batch:
                    ipa_map, respell = _parse_ipac_en_template(
                        wp_pages.get(w, ""),
                        single_word=" " not in w,
                    )
                    if ipa_map:
                        results[w] = {"ipa": ipa_map, "respell": respell, "source": "wikipedia"}
                        to_cache.append((
                            w.lower().replace("’", "'"),
                            "hit",
                            ipa_map.get("a", ""),
                            ipa_map.get("b", ""),
                            respell,
                            "wikipedia",
                            now,
                        ))
                    else:
                        unresolved_wikt.append(w)

                if unresolved_wikt:
                    try:
                        wt_pages = self._fetch_mediawiki_batch("en.wiktionary.org", unresolved_wikt, lead_only=False)
                    except Exception as ex:
                        print(f"warning: Wiktionary IPA batch lookup skipped: {ex}", file=sys.stderr)
                        wt_pages = None

                    if wt_pages is not None:
                        for w in unresolved_wikt:
                            ipa_map = _parse_wiktionary_english_ipa(wt_pages.get(w, ""))
                            if ipa_map:
                                results[w] = {"ipa": ipa_map, "respell": "", "source": "wiktionary"}
                                to_cache.append((
                                    w.lower().replace("’", "'"),
                                    "hit",
                                    ipa_map.get("a", ""),
                                    ipa_map.get("b", ""),
                                    "",
                                    "wiktionary",
                                    now,
                                ))
                            else:
                                to_cache.append((
                                    w.lower().replace("’", "'"),
                                    "miss",
                                    "",
                                    "",
                                    "",
                                    "",
                                    now,
                                ))

            if conn is not None and to_cache:
                conn.executemany(
                    """
                    INSERT OR REPLACE INTO wiki_cache
                        (word_lower, status, ipa_a, ipa_b, respell, source, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    """,
                    to_cache,
                )
                conn.commit()
        finally:
            if conn is not None:
                conn.close()
        return results


# ---------------------------------------------------------------------------
# Stage 2: Small Neural G2P (Charsiu ByT5-tiny, ~83 MB)
# ---------------------------------------------------------------------------

class LocalNeuralG2P:
    """Runs `charsiu/g2p_multilingual_byT5_tiny_16_layers_100` on XPU/MPS/CUDA/CPU."""

    def __init__(self, model_id: str, device: str, *, offline: bool = False):
        self.model_id = model_id
        self.device = device
        self.offline = offline

    def predict(self, words: list[str], batch_size: int = 32) -> dict[str, dict[str, str]]:
        """Predict US ('a') and GB ('b') IPA for each word. Returns {word: {'a': ipa, 'b': ipa}}."""
        if not words:
            return {}
        import torch
        from transformers import ByT5Tokenizer, T5ForConditionalGeneration

        tokenizer = ByT5Tokenizer()
        model = T5ForConditionalGeneration.from_pretrained(
            self.model_id,
            local_files_only=self.offline,
        )
        run_device = self.device
        try:
            model = model.to(run_device)
        except Exception as ex:
            print(f"warning: moving G2P model to {run_device} failed ({ex}); falling back to cpu", file=sys.stderr)
            run_device = "cpu"
            model = model.to(run_device)
        model.eval()

        results: dict[str, dict[str, str]] = {w: {} for w in words}
        try:
            for lang, prefix in (("a", "<eng-us>: "), ("b", "<eng-uk>: ")):
                prompts = [f"{prefix}{w}" for w in words]
                for start in range(0, len(prompts), batch_size):
                    chunk_words = words[start : start + batch_size]
                    chunk_prompts = prompts[start : start + batch_size]
                    encoded = tokenizer(
                        chunk_prompts,
                        padding=True,
                        add_special_tokens=False,
                        return_tensors="pt",
                    )
                    encoded = {k: v.to(run_device) for k, v in encoded.items()}
                    try:
                        with torch.no_grad():
                            out_ids = model.generate(
                                **encoded,
                                num_beams=1,
                                max_new_tokens=64,
                            )
                    except Exception as ex:
                        if run_device == "cpu":
                            raise
                        print(f"warning: G2P inference failed on {run_device} ({ex}); retrying on cpu", file=sys.stderr)
                        run_device = "cpu"
                        model = model.to("cpu")
                        encoded = {k: v.to("cpu") for k, v in encoded.items()}
                        with torch.no_grad():
                            out_ids = model.generate(**encoded, num_beams=1, max_new_tokens=64)

                    decoded = tokenizer.batch_decode(out_ids, skip_special_tokens=True)
                    for w, raw_ipa in zip(chunk_words, decoded):
                        ipa = _normalize_ipa_str(raw_ipa)
                        if not ipa or len(ipa) > max(24, len(w) * 3):
                            continue
                        ph = ipa_to_misaki(ipa, lang)
                        if not ph or validate_misaki(ph, lang):
                            continue
                        if not any(ch in VOWELS for ch in ph):
                            continue
                        results[w][lang] = ipa
        finally:
            _release_torch(model, run_device)
        return results


# ---------------------------------------------------------------------------
# Stage 3: Zero-Shot NLI (ModernBERT-base-zeroshot-v2.0, ~149M)
# ---------------------------------------------------------------------------

class LocalZeroShotNLI:
    """Batched NLI scorer using `MoritzLaurer/ModernBERT-base-zeroshot-v2.0` on XPU/MPS/CUDA/CPU."""

    def __init__(self, model_id: str, device: str, *, offline: bool = False):
        self.model_id = model_id
        self.device = device
        self.offline = offline
        self._tokenizer = None
        self._model = None
        self._run_device = device
        self._entail_idx = 0
        self._contra_idx: int | None = None

    def _load(self):
        if self._model is not None:
            return
        from transformers import AutoModelForSequenceClassification, AutoTokenizer

        self._tokenizer = AutoTokenizer.from_pretrained(self.model_id, local_files_only=self.offline)
        model = AutoModelForSequenceClassification.from_pretrained(
            self.model_id,
            attn_implementation="sdpa",
            local_files_only=self.offline,
        )
        # Dynamically locate entailment / contradiction label indices from config.id2label
        id2label = {int(k): str(v).lower() for k, v in (model.config.id2label or {}).items()}
        entail = next((i for i, lbl in id2label.items() if "entail" in lbl and "not" not in lbl), 0)
        contra = next((i for i, lbl in id2label.items() if "contra" in lbl), None)
        self._entail_idx = entail
        self._contra_idx = contra

        run_device = self.device
        try:
            model = model.to(run_device)
        except Exception as ex:
            print(f"warning: moving NLI model to {run_device} failed ({ex}); falling back to cpu", file=sys.stderr)
            run_device = "cpu"
            model = model.to(run_device)
        model.eval()
        self._model = model
        self._run_device = run_device

    def score_groups(self, groups: list[tuple[str, list[str]]], batch_size: int = 32) -> list[list[float]]:
        """Score `(premise, [hyp_0, hyp_1, ...])` groups and return entailment probabilities per group."""
        if not groups:
            return []
        self._load()
        import torch

        flat_premises: list[str] = []
        flat_hyps: list[str] = []
        spans: list[tuple[int, int]] = []
        for premise, hyps in groups:
            s = len(flat_premises)
            for h in hyps:
                flat_premises.append(premise)
                flat_hyps.append(h)
            spans.append((s, len(flat_premises)))

        flat_scores: list[float] = []
        for start in range(0, len(flat_premises), batch_size):
            p_batch = flat_premises[start : start + batch_size]
            h_batch = flat_hyps[start : start + batch_size]
            enc = self._tokenizer(
                p_batch,
                h_batch,
                padding=True,
                truncation=True,
                max_length=384,
                return_tensors="pt",
            )
            enc = {k: v.to(self._run_device) for k, v in enc.items()}
            try:
                with torch.no_grad():
                    logits = self._model(**enc).logits
            except Exception as ex:
                if self._run_device == "cpu":
                    raise
                print(f"warning: NLI inference failed on {self._run_device} ({ex}); retrying on cpu", file=sys.stderr)
                self._run_device = "cpu"
                self._model = self._model.to("cpu")
                enc = {k: v.to("cpu") for k, v in enc.items()}
                with torch.no_grad():
                    logits = self._model(**enc).logits

            if logits.shape[-1] == 3 and self._contra_idx is not None:
                pair_logits = torch.stack([logits[:, self._entail_idx], logits[:, self._contra_idx]], dim=-1)
                probs = torch.softmax(pair_logits, dim=-1)[:, 0]
            else:
                probs = torch.softmax(logits, dim=-1)[:, self._entail_idx]
            flat_scores.extend(float(x) for x in probs.detach().cpu().tolist())

        return [flat_scores[s:e] for s, e in spans]

    def close(self):
        if self._model is not None:
            model = self._model
            self._model = None
            self._tokenizer = None
            _release_torch(model, self._run_device)


# ---------------------------------------------------------------------------
# Script sentence indexing & safe text patching (preserving [word](/ph/) links)
# ---------------------------------------------------------------------------

def load_script_sentences(
    book: Book,
    allowed_chapters: set[str] | None = None,
) -> dict[tuple[str, str], str]:
    """Return `{(chapter_file, seg_id): raw_sentence_text}` directly from `script/*.md`."""
    sentences: dict[tuple[str, str], str] = {}
    for ch in book.chapters:
        ch_file = ch["file"]
        if allowed_chapters is not None and ch_file not in allowed_chapters:
            continue
        script_path = book.script(ch)
        if not script_path.exists():
            continue
        for raw in script_path.read_text(encoding="utf-8").splitlines():
            ln = raw.strip()
            if not ln or ln.startswith("<!--") or ln in ("---", "***"):
                continue
            body = ln
            if body.startswith("#"):
                body = body.lstrip("#").strip()
            elif body.startswith(">"):
                body = body[1:].strip()
            m = SEG_ID_PREFIX.match(body)
            if not m:
                continue
            ids = m.group(1).split(",")
            text = body[m.end() :].strip()
            if text:
                sentences[(ch_file, ids[0])] = text
    return sentences


def _strip_links_for_plain(text: str) -> str:
    return re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", text).replace("*", "")


def _locate_occurrence_nth(plain: str, token_text: str, context: str, fallback_nth: int = 0) -> int:
    """Find which 0-based whole-word occurrence of `token_text` in `plain` matches `context`."""
    word_re = re.compile(rf"(?<!\w){re.escape(token_text)}(?!\w)")
    hits = list(word_re.finditer(plain))
    if len(hits) <= 1:
        return 0
    needle = (context or "").strip().strip("…").strip()
    if needle:
        pos = plain.find(needle)
        if pos != -1:
            end = pos + len(needle)
            mid = pos + len(needle) // 2
            inside = [i for i, m in enumerate(hits) if pos <= m.start() and m.end() <= end]
            if inside:
                return min(inside, key=lambda i: abs(hits[i].start() - mid))
    return fallback_nth if 0 <= fallback_nth < len(hits) else 0


def _replace_word_outside_links(text: str, word: str, replacement: str, target_nth: int = 0) -> str | None:
    """Replace the `target_nth` occurrence of whole-word `word` outside `[word](/ph/)` links.

    Counts occurrences in plain-text order (ignoring phoneme payloads inside `(/.../)`) so
    multiple edits to the same word in one sentence keep stable indices, and refuses to
    double-wrap an occurrence that is already inside a `[word](/ph/)` link.
    """
    word_re = re.compile(rf"(?<!\w){re.escape(word)}(?!\w)")
    link_spans: list[tuple[int, int]] = []
    payload_spans: list[tuple[int, int]] = []
    for lm in LINK.finditer(text):
        link_spans.append((lm.start(), lm.end()))
        paren_pos = text.find("](", lm.start(), lm.end())
        if paren_pos != -1:
            payload_spans.append((paren_pos + 1, lm.end()))

    def in_spans(pos: int, spans: list[tuple[int, int]]) -> bool:
        return any(s <= pos < e for s, e in spans)

    visible_hits = [m for m in word_re.finditer(text) if not in_spans(m.start(), payload_spans)]
    if not visible_hits:
        return None
    idx = target_nth if 0 <= target_nth < len(visible_hits) else 0
    m = visible_hits[idx]
    if in_spans(m.start(), link_spans):
        return None
    return text[: m.start()] + replacement + text[m.end() :]


def _apply_outside_links(text: str, fn: Callable[[str], str]) -> str:
    """Apply `fn` only to segments outside existing `[word](/ph/)` inline pronunciation links."""
    parts: list[str] = []
    last = 0
    for m in LINK.finditer(text):
        parts.append(fn(text[last : m.start()]))
        parts.append(m.group(0))
        last = m.end()
    parts.append(fn(text[last:]))
    return "".join(parts)


# ---------------------------------------------------------------------------
# Stage 4: Deterministic Spoken-Flow Cleanup & Visual-Only Skip Detection
# ---------------------------------------------------------------------------

def _is_standalone_url_line(plain: str) -> bool:
    if not _URL_RE.search(plain):
        return False
    without_urls = _URL_RE.sub("", plain).strip(" .,:;•-–—()[]\"'“”‘’")
    if not without_urls:
        return True
    if _URL_BOILERPLATE_RE.match(without_urls):
        return True
    alpha_left = sum(1 for c in without_urls if c.isalpha())
    return alpha_left < 12


def _clean_sentence_deterministic(raw_text: str) -> tuple[str, list[str]]:
    """Apply safe, high-precision spoken-flow cleanups to a single raw script sentence."""
    reasons: list[str] = []
    text = raw_text

    # 1. Tilde before numbers/currency: ~4% -> roughly 4%, ~$1.6 -> roughly $1.6
    def _sub_tilde(seg: str) -> str:
        return _TILDE_NUM_RE.sub("roughly ", seg)

    new_text = _apply_outside_links(text, _sub_tilde)
    if new_text != text:
        text = re.sub(r"\b(about|roughly|approximately)\s+roughly\b", r"\1", new_text, flags=re.I)
        reasons.append("Replace '~' before number with 'roughly'")

    # 2. Inline bare URLs in narrative prose -> clean domain name
    def _sub_url(seg: str) -> str:
        def _repl(m: re.Match) -> str:
            full = m.group(0)
            domain = m.group(1)
            trailing = "." if full.endswith(".") else ""
            return domain + trailing
        return _URL_RE.sub(_repl, seg)

    new_text = _apply_outside_links(text, _sub_url)
    if new_text != text:
        text = new_text
        reasons.append("Shorten bare URL to domain name for narration")

    # 3. Glued trailing footnote digits after closing quotes/punctuation
    def _sub_footnote(seg: str) -> str:
        seg = _GLUED_QUOTE_FOOTNOTE_RE.sub(r"\1", seg)
        seg = _GLUED_PUNCT_FOOTNOTE_RE.sub(r"\1", seg)
        return seg

    new_text = _apply_outside_links(text, _sub_footnote)
    if new_text != text:
        text = new_text
        reasons.append("Remove glued footnote superscript digit")

    # 4. Parenthetical visual-only figure/page cross-references: (Fig. 3), (see page 42)
    def _sub_figref(seg: str) -> str:
        return _PAREN_FIG_REF_RE.sub("", seg)

    new_text = _apply_outside_links(text, _sub_figref)
    if new_text != text:
        text = re.sub(r"\s{2,}", " ", new_text).replace(" .", ".").replace(" ,", ",").strip()
        reasons.append("Remove parenthetical figure/page reference")

    return text, reasons


def _snippet_preview(plain: str, limit: int = 90) -> str:
    s = re.sub(r"\s+", " ", plain).strip()
    return s if len(s) <= limit else s[: limit - 1].rstrip() + "…"


# ---------------------------------------------------------------------------
# Main Local Prep Pipeline
# ---------------------------------------------------------------------------

def prep_book(
    book: Book,
    *,
    emit: Callable[[dict], None] | None = None,
    tts=None,
    offline: bool | None = None,
    g2p_model: str | None = None,
    nli_model: str | None = None,
    dict_dir: Path | None = None,
    ipa_dict: IPADictionary | None = None,
    wiki_lookup: WikiIPALookup | None = None,
    g2p_runner=None,
    nli_runner=None,
    include_chapters: set[str] | None = None,
    exclude_backmatter: bool = True,
) -> dict:
    """Run local non-LLM Auto-Prep on `book` and return proposal lists matching `prep.go`."""

    def progress(pct: int, msg: str):
        if emit:
            emit({"event": "prep_progress", "pct": pct, "msg": msg})

    if offline is None:
        offline = _env_truthy("LOCAL_PREP_OFFLINE", False)
    if g2p_model is None:
        g2p_model = env_get("LOCAL_PREP_G2P_MODEL", "off").strip()
    if g2p_model.lower() in ("on", "true", "1", "yes", "default"):
        g2p_model = DEFAULT_G2P_MODEL
    if nli_model is None:
        nli_model = env_get("LOCAL_PREP_NLI_MODEL", DEFAULT_NLI_MODEL).strip()
    if dict_dir is None:
        dict_dir = Path(env_get("PREP_DICT_DIR") or (CACHE / "prep"))

    # Ensure scan.json exists
    if not book.scan_json_path.exists():
        progress(5, "Running scan before local prep…")
        from .scan import scan

        scan(book, json_output=False, tts=tts)

    scan_doc = json.loads(book.scan_json_path.read_text(encoding="utf-8"))
    lang = book.meta.get("lang", "a")
    if lang not in ("a", "b"):
        lang = "a"

    active_chapters, excluded_chapters = select_prep_chapters(
        book.chapters,
        include_chapters=include_chapters,
        exclude_backmatter=exclude_backmatter,
    )

    lex = Lexicon(book.lexicon_paths(), lang)
    existing_lex_keys = set(lex.entries.keys()) | {Lexicon.key(w) for w in lex._cs_entries}
    sentences = load_script_sentences(book, allowed_chapters=active_chapters)
    device = detect_device()

    lexicon_proposals: list[dict] = []
    proposed_lex_keys: set[str] = set()
    skips_by_key: dict[tuple[str, str], dict] = {}
    edits_by_key: dict[tuple[str, str], dict] = {}
    stats = {
        "engine": "local",
        "device": device,
        "excluded_chapters": len(excluded_chapters),
        "dict_hits": 0,
        "wiki_hits": 0,
        "g2p_hits": 0,
        "code_lex_hits": 0,
        "heteronym_hits": 0,
        "cleanup_hits": 0,
        "skip_hits": 0,
    }

    # ------------------------------------------------------------------
    # Stage 0: Spoken retirement/tax plan codes (e.g., 401(k), 403(b))
    # ------------------------------------------------------------------
    progress(8, "Checking spoken codes and script cleanup rules…")
    all_scan_text_tokens: set[str] = set()
    for item in scan_doc.get("unknown", []):
        w = item.get("word", "")
        if w:
            all_scan_text_tokens.add(w)
    for item in scan_doc.get("numeric", []):
        w = item.get("word", "")
        if w:
            all_scan_text_tokens.add(w)
    # Match exact codes across raw sentences so e.g. `401(k` from Misaki subtokenization still detects `401(k)`
    full_script_blob = "\n".join(sentences.values())
    for code, (spoken, rationale) in _SPOKEN_CODE_LEXICON.items():
        if Lexicon.key(code) in existing_lex_keys or Lexicon.key(code) in proposed_lex_keys:
            continue
        if code in full_script_blob:
            example = ""
            for raw_sent in sentences.values():
                if code in raw_sent:
                    example = _snippet_preview(_strip_links_for_plain(raw_sent), 160)
                    break
            lexicon_proposals.append({
                "word": code,
                "say": spoken,
                "case": False,
                "example": example,
                "rationale": rationale,
            })
            proposed_lex_keys.add(Lexicon.key(code))
            stats["code_lex_hits"] += 1

    # ------------------------------------------------------------------
    # Stage 1 + 1b + 2: Unknown Words -> IPA Dict + Wikipedia/Wiktionary + Neural G2P
    # ------------------------------------------------------------------
    unknown_candidates: list[dict] = []
    seen_base_words: set[str] = set()
    for item in scan_doc.get("unknown", []):
        raw_word = (item.get("word") or "").strip()
        if not raw_word:
            continue
        raw_occs = item.get("occurrences") or []
        if raw_occs:
            scoped_occs = [o for o in raw_occs if (o.get("chapter_file") or "") in active_chapters]
            if not scoped_occs:
                continue
            if len(scoped_occs) == len(raw_occs):
                scoped_count = max(int(item.get("count") or 0), len(scoped_occs))
            else:
                scoped_count = len(scoped_occs)
            scoped_phs = sorted({
                o.get("phonemes") for o in scoped_occs
                if o.get("phonemes") and o.get("phonemes") != "∅"
            }) or [p for p in (item.get("phonemes") or []) if p and p != "∅"]
        else:
            scoped_occs = []
            scoped_count = int(item.get("count") or 1)
            scoped_phs = [p for p in (item.get("phonemes") or []) if p and p != "∅"]

        # Strip possessive `'s` / `’s` because Lexicon automatically inflects possessives
        base_word = _POSSESSIVE_RE.sub("", raw_word)
        if not _CLEAN_WORD_RE.match(base_word):
            continue
        key = Lexicon.key(base_word)
        if key in existing_lex_keys or key in proposed_lex_keys or key in seen_base_words:
            continue
        seen_base_words.add(key)
        is_proper = base_word[0].isupper() or any(ord(c) > 127 for c in base_word)
        unknown_candidates.append({
            "word": base_word,
            "raw_word": raw_word,
            "count": scoped_count,
            "phonemes": scoped_phs,
            "occurrences": scoped_occs,
            "is_proper": is_proper,
        })

    # Prioritize proper nouns / accented terms and high-frequency unknown words
    unknown_candidates.sort(key=lambda c: (not c["is_proper"], -c["count"], c["word"].lower()))
    max_dict_proposals = 250

    def _pick_example(cand: dict) -> str:
        for occ in cand["occurrences"]:
            ch_f = occ.get("chapter_file") or ""
            sid = occ.get("sentence_id") or ""
            full = sentences.get((ch_f, sid))
            if full:
                plain = _strip_links_for_plain(full)
                if len(plain) <= 180:
                    return plain
            ctx = (occ.get("context") or "").strip()
            if ctx:
                return ctx
        return cand["word"]

    owns_dict = ipa_dict is None
    if ipa_dict is None:
        ipa_dict = IPADictionary(dict_dir, offline=offline)

    unresolved_after_dict: list[dict] = []
    try:
        progress(12, f"Checking offline pronunciation dictionary ({len(unknown_candidates)} words)…")
        dict_available = ipa_dict.ensure_ready(emit=emit)
        if dict_available:
            for cand in unknown_candidates:
                hits = ipa_dict.lookup(cand["word"])
                if not hits:
                    unresolved_after_dict.append(cand)
                    continue
                selected = _select_best_dict_ipa(hits, lang, cand["phonemes"])
                if not selected:
                    unresolved_after_dict.append(cand)
                    continue
                target_ipa, src_name, ipa_map = selected
                cand_ph = ipa_to_misaki(target_ipa, lang)
                if not cand_ph or validate_misaki(cand_ph, lang):
                    unresolved_after_dict.append(cand)
                    continue
                if not _meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=False):
                    continue
                if len(lexicon_proposals) >= max_dict_proposals:
                    continue
                lexicon_proposals.append({
                    "word": cand["word"],
                    "ipa": ipa_map,
                    "case": False,
                    "example": _pick_example(cand),
                    "rationale": f"Dictionary pronunciation ({src_name})",
                })
                proposed_lex_keys.add(Lexicon.key(cand["word"]))
                stats["dict_hits"] += 1
        else:
            unresolved_after_dict = list(unknown_candidates)
    finally:
        if owns_dict:
            ipa_dict.close()

    # Stage 1b: Cached Wikipedia + Wiktionary proper-noun IPA lookup (batched, offline-safe)
    wiki_candidates = [
        c for c in unresolved_after_dict
        if c["is_proper"] and len(c["word"]) >= 3 and c["count"] >= 2
    ][:250]
    wiki_resolved_keys: set[str] = set()
    if wiki_candidates and len(lexicon_proposals) < max_dict_proposals:
        wl = wiki_lookup or WikiIPALookup(dict_dir / "wiki_ipa_cache.sqlite", offline=offline)
        wiki_hits = wl.lookup_many([c["word"] for c in wiki_candidates], emit=emit)
        for cand in wiki_candidates:
            hit = wiki_hits.get(cand["word"])
            if not hit:
                continue
            raw_ipa_map = hit.get("ipa") or {}
            if not isinstance(raw_ipa_map, dict) or not raw_ipa_map:
                continue
            target_ipa = str(raw_ipa_map.get(lang) or raw_ipa_map.get("a" if lang == "b" else "b") or "")
            if not target_ipa:
                continue
            cand_ph = ipa_to_misaki(target_ipa, lang)
            if not cand_ph or validate_misaki(cand_ph, lang):
                continue
            wiki_resolved_keys.add(Lexicon.key(cand["word"]))
            if not _meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=False):
                continue
            if len(lexicon_proposals) >= max_dict_proposals:
                continue
            src_label = "Wikipedia" if hit.get("source") == "wikipedia" else "Wiktionary"
            entry_payload: dict[str, object] = {
                "word": cand["word"],
                "ipa": {k: str(v) for k, v in raw_ipa_map.items() if v},
                "case": False,
                "example": _pick_example(cand),
                "rationale": f"{src_label} pronunciation",
            }
            respell = str(hit.get("respell") or "").strip()
            if respell:
                entry_payload["respell"] = respell
            lexicon_proposals.append(entry_payload)
            proposed_lex_keys.add(Lexicon.key(cand["word"]))
            stats["wiki_hits"] += 1

    # Tier 2 (opt-in only): Neural G2P on remaining unresolved words when explicitly enabled
    unresolved_for_g2p = [
        c for c in unresolved_after_dict
        if Lexicon.key(c["word"]) not in wiki_resolved_keys
        and Lexicon.key(c["word"]) not in proposed_lex_keys
    ]
    g2p_enabled = bool(
        g2p_runner is not None
        or (g2p_model and g2p_model.lower() not in ("none", "off", "disabled", "false", "0"))
    )
    g2p_targets = [
        c for c in unresolved_for_g2p
        if (c["is_proper"] or c["count"] >= 2) and c["count"] >= 2 and len(c["word"]) >= 3
    ][:40]
    if g2p_enabled and g2p_targets:
        progress(35, f"Checking {len(g2p_targets)} remaining recurring word(s) ({device})…")
        runner = g2p_runner or LocalNeuralG2P(g2p_model, device, offline=offline)
        try:
            preds = runner.predict([c["word"] for c in g2p_targets])
            for cand in g2p_targets:
                ipa_map = preds.get(cand["word"]) or {}
                target_ipa = ipa_map.get(lang) or ipa_map.get("a" if lang == "b" else "b")
                if not target_ipa:
                    continue
                cand_ph = ipa_to_misaki(target_ipa, lang)
                if not cand_ph or validate_misaki(cand_ph, lang):
                    continue
                if not _g2p_plausible_for_word(cand["word"], cand_ph, cand["phonemes"]):
                    continue
                if not _meaningful_phoneme_diff(cand_ph, cand["phonemes"], strict=True):
                    continue
                lexicon_proposals.append({
                    "word": cand["word"],
                    "ipa": ipa_map,
                    "case": False,
                    "example": _pick_example(cand),
                    "rationale": "Estimated pronunciation — listen before accepting",
                })
                proposed_lex_keys.add(Lexicon.key(cand["word"]))
                stats["g2p_hits"] += 1
        except Exception as ex:
            print(f"warning: local neural G2P skipped due to error: {ex}", file=sys.stderr)

    # ------------------------------------------------------------------
    # Stage 4a: Deterministic Skips & Cleanup across script sentences
    # ------------------------------------------------------------------
    progress(52, "Scanning for standalone URLs, captions, and spoken-flow cleanups…")
    for (ch_file, sid), raw_text in sentences.items():
        plain = _strip_links_for_plain(raw_text).strip()
        if not plain:
            continue
        if _is_standalone_url_line(plain):
            skips_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "rationale": f"Standalone URL citation: \"{_snippet_preview(plain)}\"",
            }
            stats["skip_hits"] += 1
            continue
        if len(plain) <= 180 and _STANDALONE_CAPTION_RE.match(plain):
            skips_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "rationale": f"Visual-only figure/table/page label: \"{_snippet_preview(plain)}\"",
            }
            stats["skip_hits"] += 1
            continue

        cleaned_text, reasons = _clean_sentence_deterministic(raw_text)
        if reasons and cleaned_text != raw_text:
            edits_by_key[(ch_file, sid)] = {
                "chapter_file": ch_file,
                "sentence_id": sid,
                "new_text": cleaned_text,
                "reasons": list(reasons),
            }
            stats["cleanup_hits"] += 1

    # ------------------------------------------------------------------
    # Stage 3: ModernBERT Zero-Shot NLI (Heteronyms + Visual-Only Refs)
    # ------------------------------------------------------------------
    nli_enabled = bool(nli_runner is not None or (nli_model and nli_model.lower() not in ("none", "off", "disabled")))
    if nli_enabled:
        # Build prioritized list of heteronym occurrences to verify
        hetero_tasks: list[dict] = []
        seen_hetero_occ: set[tuple[str, str, str, int]] = set()
        for h_item in scan_doc.get("heteronyms", []):
            word_low = (h_item.get("word") or "").lower()
            if word_low not in HETERONYM_SENSES:
                continue
            occ_counter: dict[tuple[str, str, str], int] = {}
            for var in h_item.get("variants", []):
                cur_ph = var.get("phonemes") or ""
                for occ in var.get("occurrences", []):
                    ch_file = occ.get("chapter_file") or ""
                    sid = occ.get("sentence_id") or ""
                    tok_text = occ.get("text") or word_low
                    if not ch_file or ch_file not in active_chapters or not sid or (ch_file, sid) in skips_by_key:
                        continue
                    raw_sent = sentences.get((ch_file, sid))
                    if not raw_sent:
                        continue
                    plain = _strip_links_for_plain(raw_sent)
                    nth_key = (ch_file, sid, tok_text)
                    fallback_nth = occ_counter.get(nth_key, 0)
                    occ_counter[nth_key] = fallback_nth + 1
                    nth = _locate_occurrence_nth(plain, tok_text, occ.get("context") or "", fallback_nth)
                    dedup_key = (ch_file, sid, word_low, nth)
                    if dedup_key in seen_hetero_occ:
                        continue
                    seen_hetero_occ.add(dedup_key)
                    hetero_tasks.append({
                        "word_low": word_low,
                        "token_text": tok_text,
                        "cur_ph": cur_ph,
                        "chapter_file": ch_file,
                        "sentence_id": sid,
                        "nth": nth,
                        "plain": plain,
                        "priority": 0 if word_low in _HIGH_RISK_HETERONYMS else 1,
                    })

        hetero_tasks.sort(key=lambda t: (t["priority"], t["chapter_file"], t["sentence_id"]))
        hetero_tasks = hetero_tasks[:240]

        # Build candidate ref lines for visual-only skip classification
        ref_tasks: list[tuple[str, str, str]] = []
        seen_ref_keys: set[tuple[str, str]] = set()
        for ref in scan_doc.get("refs", []):
            ch_file = ref.get("chapter_file") or ""
            sid = ref.get("sentence_id") or ""
            key = (ch_file, sid)
            if not ch_file or ch_file not in active_chapters or not sid or key in skips_by_key or key in seen_ref_keys:
                continue
            raw_sent = sentences.get(key)
            if not raw_sent:
                continue
            plain = _strip_links_for_plain(raw_sent).strip()
            if not plain or len(plain) > 200:
                continue
            seen_ref_keys.add(key)
            ref_tasks.append((ch_file, sid, plain))
        ref_tasks = ref_tasks[:60]

        if hetero_tasks or ref_tasks:
            owns_nli = nli_runner is None
            runner = nli_runner or LocalZeroShotNLI(nli_model, device, offline=offline)
            try:
                if hetero_tasks:
                    progress(64, f"Disambiguating {len(hetero_tasks)} heteronym occurrence(s) ({device})…")
                    groups = [
                        (t["plain"], [s.hypothesis for s in HETERONYM_SENSES[t["word_low"]]])
                        for t in hetero_tasks
                    ]
                    scored = runner.score_groups(groups)
                    for task, scores in zip(hetero_tasks, scored):
                        if len(scores) < 2:
                            continue
                        senses = HETERONYM_SENSES[task["word_low"]]
                        best_i = 0 if scores[0] >= scores[1] else 1
                        other_i = 1 - best_i
                        best_sense = senses[best_i]
                        best_score = scores[best_i]
                        other_score = scores[other_i]
                        rel_conf = best_score / (best_score + other_score + 1e-6)
                        if rel_conf < best_sense.min_rel or best_score < best_sense.min_raw:
                            continue
                        target_ph = getattr(best_sense, lang)
                        if _same_heteronym_sense(task["cur_ph"], target_ph):
                            continue
                        # Apply inline [word](/phonemes/) onto current working version of sentence
                        key = (task["chapter_file"], task["sentence_id"])
                        base_text = edits_by_key[key]["new_text"] if key in edits_by_key else sentences[key]
                        inline_repl = f"[{task['token_text']}](/{target_ph}/)"
                        patched = _replace_word_outside_links(
                            base_text, task["token_text"], inline_repl, target_nth=task["nth"]
                        )
                        if not patched or patched == base_text:
                            continue
                        reason = (
                            f"Heteronym \"{task['token_text']}\": {best_sense.label} "
                            f"(/{target_ph}/, {rel_conf:.0%}) instead of /{task['cur_ph']}/"
                        )
                        if key in edits_by_key:
                            edits_by_key[key]["new_text"] = patched
                            edits_by_key[key]["reasons"].append(reason)
                        else:
                            edits_by_key[key] = {
                                "chapter_file": task["chapter_file"],
                                "sentence_id": task["sentence_id"],
                                "new_text": patched,
                                "reasons": [reason],
                            }
                        stats["heteronym_hits"] += 1

                if ref_tasks:
                    progress(85, f"Checking {len(ref_tasks)} figure/page reference(s) ({device})…")
                    ref_hyps = [
                        "This text is a standalone figure caption, image credit, table header, or page label that should be skipped in an audiobook.",
                        "This text is part of the main narrative prose that should be read aloud to the listener.",
                    ]
                    ref_scores = runner.score_groups([(plain, ref_hyps) for _, _, plain in ref_tasks])
                    for (ch_file, sid, plain), scores in zip(ref_tasks, ref_scores):
                        if len(scores) < 2:
                            continue
                        p_skip, p_keep = scores[0], scores[1]
                        if p_skip >= 0.80 and (p_skip - p_keep) >= 0.35:
                            skips_by_key[(ch_file, sid)] = {
                                "chapter_file": ch_file,
                                "sentence_id": sid,
                                "rationale": f"Visual-only caption/reference ({p_skip:.0%}): \"{_snippet_preview(plain)}\"",
                            }
                            # Never emit both an edit and a skip for the same sentence
                            edits_by_key.pop((ch_file, sid), None)
                            stats["skip_hits"] += 1
            except Exception as ex:
                print(f"warning: local NLI stage skipped due to error: {ex}", file=sys.stderr)
            finally:
                if owns_nli:
                    runner.close()

    # Finalize ordered proposal lists (ensure skipped sentences aren't also in edits)
    sentence_edits = [
        {
            "chapter_file": ed["chapter_file"],
            "sentence_id": ed["sentence_id"],
            "new_text": ed["new_text"],
            "rationale": "; ".join(ed["reasons"]),
        }
        for key, ed in sorted(edits_by_key.items())
        if key not in skips_by_key
    ]
    sentence_skips = [skips_by_key[k] for k in sorted(skips_by_key)]

    progress(98, f"Generated {len(lexicon_proposals)} lexicon, {len(sentence_edits)} edit, {len(sentence_skips)} skip proposal(s)")
    return {
        "lexicon": lexicon_proposals,
        "sentence_edits": sentence_edits,
        "sentence_skips": sentence_skips,
        "stats": stats,
    }
