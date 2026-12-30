"""Canonical English heteronym sense definitions and Misaki phonemes (zero ML dependencies)."""
from __future__ import annotations

from dataclasses import dataclass


@dataclass(frozen=True)
class HeteronymSense:
    a: str  # Misaki US phonemes
    b: str  # Misaki GB phonemes
    label: str
    hypothesis: str
    min_rel: float = 0.74   # normalized pairwise confidence: best / (best + other)
    min_raw: float = 0.15   # minimum raw entailment probability
    high_risk: bool = True  # prioritized first when capping heteronym checks on large books


# Canonical English heteronyms with validated Misaki phonemes (both US 'a' and GB 'b')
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
    "resume": (
        HeteronymSense("ɹˈɛzəmA", "ɹˈɛzjʊmA", "noun: job CV", "Resume refers to a job CV or work history document.", 0.82, 0.30),
        HeteronymSense("ɹəzˈum", "ɹɪzjˈuːm", "verb: start again", "Resume means starting again or continuing after a pause."),
    ),
    "does": (
        HeteronymSense("dˈOz", "dˈQz", "plural noun: female deer", "Does refers to female deer, rabbits, or antelope.", 0.92, 0.55, high_risk=False),
        HeteronymSense("dˈʌz", "dˈʌz", "verb: third-person of do", "Does is the ordinary verb form of do.", high_risk=False),
    ),
    "permit": (
        HeteronymSense("pˈɜɹmɪt", "pˈɜːmɪt", "noun: official license", "Permit refers to an official pass, document, or license.", high_risk=False),
        HeteronymSense("pəɹmˈɪt", "pəmˈɪt", "verb: allow", "Permit means allowing or making something possible.", high_risk=False),
    ),
    "conduct": (
        HeteronymSense("kˈɑndʌkt", "kˈɒndʌkt", "noun: behavior", "Conduct refers to personal behavior, ethics, or manner.", high_risk=False),
        HeteronymSense("kəndˈʌkt", "kəndˈʌkt", "verb: carry out / direct", "Conduct means carrying out a task, leading an orchestra, or conducting electricity.", high_risk=False),
    ),
    "increase": (
        HeteronymSense("ˈɪnkɹis", "ˈɪnkɹiːs", "noun: a rise / gain", "Increase refers to a rise, growth, or gain as a noun.", high_risk=False),
        HeteronymSense("ɪnkɹˈis", "ɪnkɹˈiːs", "verb: grow larger", "Increase means the action of growing larger or raising an amount.", high_risk=False),
    ),
    "progress": (
        HeteronymSense("pɹˈɑɡɹɛs", "pɹˈQɡɹɛs", "noun: forward movement", "Progress refers to forward movement or improvement as a noun.", high_risk=False),
        HeteronymSense("pɹəɡɹˈɛs", "pɹəɡɹˈɛs", "verb: advance / develop", "Progress means advancing or moving forward over time.", high_risk=False),
    ),
    "address": (
        HeteronymSense("ˈædɹɛs", "ˈadɹɛs", "noun: location / speech", "Address refers to a street location, web address, or formal speech.", high_risk=False),
        HeteronymSense("ədɹˈɛs", "ədɹˈɛs", "verb: speak to / tackle", "Address means speaking to someone or tackling an issue.", high_risk=False),
    ),
    "graduate": (
        HeteronymSense("ɡɹˈæʤuət", "ɡɹˈaʤuət", "noun/adj: degree holder", "Graduate refers to a person holding a degree or graduate-level study.", high_risk=False),
        HeteronymSense("ɡɹˈæʤuAt", "ɡɹˈaʤuAt", "verb: finish a degree", "Graduate means finishing school or earning a degree.", high_risk=False),
    ),
    "estimate": (
        HeteronymSense("ˈɛstəmət", "ˈɛstɪmət", "noun: rough figure", "Estimate refers to an approximate number or quote as a noun.", high_risk=False),
        HeteronymSense("ˈɛstəmAt", "ˈɛstɪmAt", "verb: calculate roughly", "Estimate means roughly calculating or judging a value.", high_risk=False),
    ),
    "moderate": (
        HeteronymSense("mˈɑdəɹət", "mˈɒdəɹət", "adj/noun: reasonable / mild", "Moderate describes something mild, average, or not extreme.", high_risk=False),
        HeteronymSense("mˈɑdəɹAt", "mˈɒdəɹAt", "verb: temper / chair", "Moderate means softening something or chairing a discussion.", high_risk=False),
    ),
    "deliberate": (
        HeteronymSense("dəlˈɪbəɹət", "dɪlˈɪbəɹət", "adj: intentional / careful", "Deliberate describes something intentional or done on purpose.", high_risk=False),
        HeteronymSense("dəlˈɪbəɹAt", "dɪlˈɪbəɹAt", "verb: discuss carefully", "Deliberate means thinking carefully or debating a decision.", high_risk=False),
    ),
    "alternate": (
        HeteronymSense("ˈɔltəɹnət", "ˈɔːltənət", "adj/noun: substitute / every other", "Alternate refers to a substitute option or every second item.", high_risk=False),
        HeteronymSense("ˈɔltəɹnAt", "ˈɔːltənAt", "verb: take turns", "Alternate means switching back and forth or taking turns.", high_risk=False),
    ),
    "associate": (
        HeteronymSense("əsˈOʃiət", "əsˈQʃiət", "noun/adj: colleague / partner", "Associate refers to a colleague, partner, or junior rank.", high_risk=False),
        HeteronymSense("əsˈOʃiAt", "əsˈQʃiAt", "verb: connect mentally", "Associate means linking or connecting ideas together.", high_risk=False),
    ),
}

# Additional English heteronyms surfaced in scan reports without NLI sense definitions yet
_SCAN_ONLY_HETERONYMS = frozenset({
    "closer", "closes", "compact", "conflict", "contest", "convert", "digest",
    "entrance", "excuse", "extract", "insult", "lay", "lie", "lies", "objects",
    "perfect", "putt", "putted", "putter", "putters", "putts", "records",
    "reject", "subject", "teardown", "torn", "upset",
})
HETERONYMS: frozenset[str] = frozenset(HETERONYM_SENSES) | _SCAN_ONLY_HETERONYMS
