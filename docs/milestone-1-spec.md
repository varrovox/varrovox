# Milestone 1 Specification — Synced Core & Open Formats (`varrovox`) *(Revised after Review)*

> **Status:** Implemented (historical milestone specification).

**Goal:** Evolve `varrovox` so converting an EPUB produces sentence-level synced audio and a standards-compliant **Readaloud EPUB3 (Media Overlays / SMIL)** alongside `.m4b`/`.mp3`, plus clean disk/JSON contracts ready for the Phase 2 Go server.

**Dogfooding Exit Criteria:**
- Convert real EPUBs (both EPUB 2 like *The Histories* / *The Odyssey* and EPUB 3 like *Pride and Prejudice*) end-to-end with `varrovox`.
- Produce valid, zero-drift `out/alignment.json`, per-chapter `out/audio/<stem>.m4a`, and `out/readaloud/<Author>/<Title (Year)>/<Title>.epub`.
- Verify Readaloud EPUB3 structure (valid XML/XHTML, unique IDs, contiguous SMIL `<par>` spans preserving pauses, valid OPF 3.0 manifest + `nav.xhtml` + exact `media:duration`, uncompressed `.m4a` entries) and confirm audio/sync quality.
- Existing `.m4b` and `--mp3` workflows on legacy untagged books in `books/` continue working without regressions.

---

## Key Revisions Adopted from Engineering Review

1. **Paragraph-chunk synthesis + Kokoro’s built-in `pred_dur` (replaces single-sentence synthesis + amplitude trimming):** Kokoro indexes its voice pack by phoneme length (`pack[len(ps) - 1]`), causing voice/timbre drift on short isolated sentences and ~1.07s of dead air per call. Packing sentences within a paragraph into `≤ 510`-phoneme chunks and reading Kokoro’s exact `pred_dur` frame durations (`600 samples = 25.0 ms/frame`) preserves full prosody while delivering exact sentence-level `start_ms` / `end_ms` with zero fragile trimming.
2. **Pre-segmented XHTML written once during `extract`:** Eliminates extract-vs-package drift and gives Phase 2/3 `foliate-js` tagged XHTML immediately without waiting for Readaloud packaging.
3. **Spine-anchored IDs (`p{spine_idx:03d}-s{seq:04d}`) & stem-named audio (`out/wav/<stem>.wav`, `out/audio/<stem>.m4a`):** Immutable even when chapters are dropped or reordered in `book.toml`.
4. **Strictly contiguous SMIL `<par>` spans:** Readium/Thorium skip gaps between `par[i].clipEnd` and `par[i+1].clipBegin`. Storing tight speech spans in `alignment.json` while extending SMIL `clipEnd` across trailing pauses preserves every heading/paragraph/section pause in Thorium and Storyteller.
5. **Real EPUB corpus fixes:** XML-safe `lxml.etree` parsing (not HTML parser), stripping `id` on split inline continuations, excluding footnote `<sup>` tags from spoken extraction, flattening nested EPUB3 `nav.xhtml` `<ol>`s, deduplicating `#fragment` TOC targets, and scanning *all* `dc:identifier` tags for ISBNs.
6. **Dialect-aware IPA + strict `KModel.vocab` validation:** Support dialect-keyed `ipa = { b = "...", a = "..." }` (since non-rhotic UK IPA cannot reliably infer US `r`), normalize ASCII `g → ɡ` / `r → ɹ`, apply Misaki’s `restress()` algorithm, and validate against `GB_VOCAB`/`US_VOCAB`.

---

## 1. Open Book Bundle Layout (`books/<slug>/`)

```text
books/<slug>/
├── original.epub          # immutable copy of source EPUB
├── book.toml              # metadata (+ isbn/identifiers), voice, dialect, pauses, lexicons, chapters
├── cover.jpg              # extracted cover image
├── lexicon.toml           # book-specific pronunciations
├── segments.json          # epub metadata, spine manifest, deterministic sentence IDs & hashes
├── xhtml/                 # pre-segmented XHTML files (mirroring spine paths, with <span id="pXXX-sYYYY">)
├── source/                # verbatim ID-tagged chapter scripts (regenerated on extract)
├── script/                # editable ID-tagged narration scripts (diffable vs. source/)
├── scan.txt               # human-readable prep report
├── scan.json              # full machine-readable prep report (every occurrence, with sentence IDs)
└── out/
    ├── alignment.json     # exact tight speech spans (start_ms, end_ms) + chapter audio metadata
    ├── wav/               # rendered chapter WAVs (<stem>.wav)
    ├── audio/             # encoded per-chapter AAC (<stem>.m4a, -movflags +faststart)
    ├── m4b/...            # Plex / Audiobookshelf export
    ├── mp3/...            # optional per-chapter MP3 export
    └── readaloud/...      # Readaloud EPUB3 (.epub with Media Overlays + ZIP_STORED .m4a)
```

---

## 2. DOM-Anchored Extraction & Pre-Segmented XHTML (`varrovox/segment.py`, `varrovox/epub.py`)

- **XML-safe XHTML parsing:** Parse spine documents with `lxml.etree` XML parser (recovering cleanly if pre-`<?xml?>` garbage or EPUB2 HTML entities like `&nbsp;` appear, converting entities to UTF-8).
- **TOC fixes:** Flatten nested `<ol>` lists in EPUB3 `nav.xhtml` (matching NCX part-flattening) and deduplicate TOC entries pointing to the same spine file.
- **ISBN & identifier extraction:** Scan *all* `dc:identifier` elements, normalizing `URN:ISBN:` / hyphens to extract ISBN-13/ISBN-10 alongside full identifier list.
- **Footnote exclusion:** Skip footnote marker `<sup>` tags (digits/letters/footnote links) when extracting spoken text so numbers aren't glued to punctuation, while leaving display XHTML untouched.
- **Zero-dependency book sentence splitter (`varrovox/segment.py`):** Handles common English & classical abbreviations (`Mr.`, `Dr.`, `St.`, `U.S.`, `c.`, `cf.`, `cc.`, `p.`, `pp.`, `ch.`, `fig.`, `vol.`, `Hdt.`, `Lyc.`, initials, decimals, ellipses, closing quotes/parens) cleanly without loading spaCy/PyTorch.
- **DOM `<span>` wrapping (written once to `xhtml/`):**
  - Operate on exact same leaf `BLOCK_TAGS` as extraction (including leaf `<div>` paragraphs).
  - Wrap each sentence in one contiguous `<span id="p{spine_idx:03d}-s{seq:04d}">`.
  - When splitting an inline tag across a sentence boundary, strip `id` from cloned continuation elements (keeping `class`/`style`/`href`/`lang`) and never clone empty anchors (`<a id="page_2"/>`).
- **Keep separate DOM headings distinct:** Consecutive `# [p004-s0001] ...` / `# [p004-s0002] ...` lines stay separate in the same heading block so each DOM element gets its own highlight target while synthesizing smoothly together.

---

## 3. ID-Tagged Narration Script Format (`varrovox/text.py`)

```markdown
<!-- source: ch04.xhtml -->

# [p004-s0001] Chapter Four.
# [p004-s0002] The Harbor at Dawn.

[p004-s0003] Regardless of the tide, the northern pier stays sheltered from the wind.
[p004-s0004] When you [read](/ɹˈiːd/) the harbor chart by lamplight, the shoals are easy to spot.

---

> [p004-s0005] Every passage begins with a clear map and a steady heading.
```

- `parse_script()` returns paragraph-grouped blocks containing sentence items `(seg_id | None, text)`, preserving full backwards compatibility with untagged legacy scripts in `books/`.
- Spoken-only lines (no `[id]`, e.g., `# Dedication.`) synthesize normally; deleted lines are skipped without drifting downstream anchors.

---

## 4. Paragraph-Chunk Synthesis, `pred_dur` Alignment & Audio Encoding (`varrovox/tts.py`, `varrovox/render.py`)

- **Per-sentence G2P, per-paragraph synthesis:**
  - Within each paragraph/heading group, phonemize each sentence individually with Misaki, filter to `KModel.vocab`, and pack consecutive sentences into chunks `≤ 510` phonemes.
  - Synthesize each chunk once with `KModel.forward(..., return_output=True)` so voice embeddings stay in the stable long-context regime (`len(ps) ≥ ~100–400`).
  - Cache raw `.flac` + compact `<hash>.dur.json` (integer `pred_dur` frame counts) in `cache/<voice>/`.
  - Derive exact per-sentence `start_ms` / `end_ms` from `np.cumsum(pred_dur) * 600` (25.0 ms/frame), excluding `pred_dur[0]` leading silence from sentence 1's onset.
- **Per-chapter `.m4a` encoding & atomic `alignment.json` merge:**
  - Encode `out/audio/<stem>.m4a` right after rendering each chapter WAV (64 kbps mono native `-c:a aac -movflags +faststart` for exact duration without `aac_at` padding), verifying actual duration via `ffprobe`.
  - When `--only` renders a subset of chapters, load and merge updated chapters into `out/alignment.json` atomically (`tmp` + `os.replace`).

---

## 5. Readaloud EPUB3 Packaging (`varrovox/readaloud.py`, `varrovox/package.py`)

Invoked via `varrovox package <book> --readaloud` (or `varrovox build <book> --readaloud`):
- **EPUB 2 → 3 normalization:** Upgrade `<package version="3.0">`, add/update UTC `dcterms:modified`, add `properties="cover-image"` and `properties="svg"` where applicable, generate `nav.xhtml` (`properties="nav"`) from NCX if missing (keeping `.ncx`).
- **Pre-segmented XHTML + highlight CSS:** Use `books/<slug>/xhtml/` files, inject dedicated `varrovox-overlay.css` (`.-epub-media-overlay-active { background-color: rgba(255, 230, 100, 0.4); }`) into `<head>` of overlay-enabled XHTML files.
- **1:1 SMIL per active spine item (`MediaOverlays/{item_id}.smil`):**
  - Compute `<text src>` and `<audio src>` via `posixpath.relpath`.
  - Make `<par>` clips **strictly contiguous** across trailing pauses (`par[i].clipEnd = par[i+1].clipBegin`, clamping `par[-1].clipEnd` to actual `.m4a` duration) so Thorium/Readium never skip pauses.
  - Handle leading spoken-only additions (e.g., `# Dedication.`) via an inline zero-width anchor `<span id="pXXX-intro" class="varrovox-spoken">&#8203;</span>` at the top of `<body>` so spoken intros play cleanly without highlighting the entire chapter.
  - Omit `.smil` / `media-overlay` for spine files with no spoken segments.
- **Exact `media:duration` metadata** per SMIL item and total book duration (`HH:MM:SS.mmm`).
- **Zip layout:** `mimetype` first (`ZIP_STORED`), `.m4a` audio (`ZIP_STORED`), XML/XHTML/CSS/SMIL (`ZIP_DEFLATED`).

---

## 6. Dialect-Aware IPA Lexicon Compiler & Go Worker Outputs (`varrovox/phonemes.py`, `varrovox/scan.py`, `varrovox/cli.py`)

- **Lexicon resolution for dialect `d` (`"a"` or `"b"`):**
  1. `ph[d]` (or legacy string `ph` when file `lang == d`)
  2. `ipa[d]` (or string `ipa` with matching/default dialect) compiled via `varrovox/phonemes.py`: normalize ASCII `g → ɡ` and `r → ɹ`, map affricates/diphthongs (`tʃ→ʧ`, `dʒ→ʤ`, `eɪ→A`, `aɪ→I`, `aʊ→W`, `ɔɪ→Y`, `əʊ→Q` [UK], `oʊ→O` [US]), apply Misaki’s `restress()`, and strip UK `ː` when targeting US.
  3. `say` → `respell`.
- **Strict vocab validation:** Check all phoneme outputs against `GB_VOCAB` / `US_VOCAB` and `KModel.vocab`, logging warnings to `sys.stderr`.
- **`scan.json`:** Full, untruncated JSON output (every occurrence with `chapter_file`, `sentence_id`, `text`, `phonemes`, `context`) + warn on unknown/duplicate `[id]` tags in `script/*.md`.
- **`--json` NDJSON progress:** Emit structured progress events (including intra-chapter chunk progress) to stdout while routing all warnings/logs to `sys.stderr`.
