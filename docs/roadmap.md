# Product & Technical Roadmap

A phased roadmap for **Varrovox** (`varrovox.com`) — an open-source, self-hosted EPUB & synced audiobook library, narration studio, and Readaloud EPUB3 publisher that unifies DRM-free ebooks, human-narrated audiobooks, and locally synthesized AI audiobooks on one shelf.

## Guiding Principles

- **Unified shelf, open-source & self-hostable:** Aim for polished library UX (unified reading/listening progress, metadata, multi-user household shelves, e-reader sync, installable PWA) with 100% self-hostable, zero-lock-in openness under AGPL-3.0.
- **Files-first, eject anywhere:** Keep original EPUBs and mounted external folders untouched and store book state in plain, inspectable files on disk (`books/<slug>/`). Export standard `.m4b`, `.mp3`, or Readaloud `.epub` (SMIL Media Overlays) at any time.
- **Unified sentence-level alignment contract:** Capture exact text-to-audio timestamps *during* TTS synthesis (`pred_dur`), and use the exact same `alignment.json` + chapter audio contract when forced-aligning existing human-narrated audiobooks with EPUBs.
- **DRM-free only:** Never bundle, host, or document DRM circumvention/stripping tools. Support standard DRM-free formats (`.epub`, `.m4b`, `.mp3`, `.opus`, `.flac`, etc.) and public-domain imports.
- **Shared pronunciation intelligence, never shared copyrighted media:** Treat lexicons and non-expressive narration rules (pronunciations, heteronym context anchors, skip rules) as a reusable, legally clean layer separate from book text and audio.
- **Pluggable compute behind `ConversionWorker`:** Keep heavy Python/ML steps (TTS synthesis, forced alignment, local Auto-Prep) stateless, file-driven, and behind Go's `ConversionWorker` interface so local workers and remote machines share the same contract.

## Architecture

- **Always-on Server:** **Go** + **SQLite** (pure-Go, zero CGO, WAL mode) — single low-memory binary (~25–40 MB idle RAM), native HTTP Range 206 audio streaming, SSE live job progress, rebuildable index over plain files on disk.
- **Web Frontend:** **Svelte 5 + TypeScript** compiled to static assets and embedded directly into the Go binary (`embed.FS`), using **`foliate-js`** for the synced EPUB3 reader, with strict CSP isolation (`script-src 'self'`) and zero external runtime CDNs.
- **Conversion Worker:** **Python (`varrovox`)** invoked on demand as a warm local subprocess (`LocalWorker`, auto-exiting on idle) — plus an outbound pull-based remote worker (`varrovox agent`) for offloading chapter rendering to faster hardware.
- **Contract between Server & Worker:** Self-contained files in `books/<slug>/` (`book.toml`, `xhtml/`, `script/`, `lexicon.toml`, `out/alignment.json`, `out/audio/*.m4a`) + structured JSON progress events. Python never touches SQLite directly.

```mermaid
flowchart TD
    S["Book Sources (Web Upload, Watch Folder, Project Gutenberg, Plex/ABS/Calibre, DRM-Free Audiobooks)"] --> B["Open Book Bundle on Disk (original.epub, narration script, lexicon.toml, alignment.json, audio)"]
    B <--> W["ConversionWorker Interface (Local GPU/CPU Worker or Remote varrovox agent)"]
    W <--> R["Shared Lexicons (Local TOML now, Community Registry planned)"]
    B --> E["Eject / Open Exports (.m4b for Plex/ABS, Readaloud EPUB3 SMIL, OPDS, Kobo/KOReader Sync)"]
    B <--> A["Apps & Automation (Embedded Svelte 5 PWA, vv CLI, Native Mobile planned)"]
```

---

## Shipped Milestones

### Phase 0 — CLI Prototype *(Done)*
- EPUB extraction into editable chapter markdown (`source/` vs. `script/`).
- Deterministic G2P pre-flight scan (`varrovox scan`) surfacing espeak fallbacks, heteronyms, numbers/acronyms, figure refs, and symbols.
- Shared topic lexicons (`lexicons/*.toml`) + per-book `lexicon.toml` + inline overrides.
- Proof reel generation (`varrovox proof --compare`) for fast ear-checking.
- Kokoro-82M rendering with phoneme-keyed audio chunk caching and M4B/MP3 packaging.

### Phase 1 — Synced Core & Open Formats *(Done)*
- **DOM-anchored extraction (sentence-level):** Immutable `original.epub` with deterministic sentence IDs (`[pXXX-sYYYY]`) anchoring narration edits in `script/` back to display XHTML.
- **Synthesis-time alignment:** Paragraph-packed synthesis capturing exact per-sentence timestamps (`alignment.json`) from Kokoro `pred_dur` with onset-offset compensation.
- **Readaloud EPUB3 export (Media Overlays / SMIL):** Self-contained synced `.epub` alongside `.m4b` and `.mp3` for Thorium, Storyteller mobile, and Readium readers.
- **Canonical lexicon schema:** Book identifiers (ISBN/metadata), IPA + human respelling + dialect tags compiled to Misaki phonemes with strict vocabulary validation.

### Phase 2 — Self-Hosted Library & Prep Studio *(Done)*
- **Lean Go + SQLite server (`server-only` & all-in-one Docker):** ~25–40 MB idle RAM, warm on-demand Python worker with idle shutdown, resumable checkpointed job queue with graceful shutdown, and accelerator auto-detection (Apple Silicon MLX, CUDA, Intel Arc XPU, MPS, CPU).
- **Pluggable I/O & e-reader ecosystem:** Multi-format upload (`.epub`, `.azw3`, `.mobi`, `.fb2`, `.docx`, `.md`, `.txt`, `.html`, `.rtf`, layout-aware `.pdf`), watch folder (`VARROVOX_WATCH_DIR`), auto-export to `.m4b` / Readaloud `.epub`, plus **OPDS**, **KOReader KoSync**, and **selective Kobo Sync**.
- **Automated Prep & Browser Studio:** Both **local non-LLM Auto-Prep** (WikiPron + Wikipedia/Wiktionary IPA + ModernBERT NLI heteronym disambiguation + optional neural G2P) and optional **BYO-key LLM Auto-Prep**, paired with a browser Narration studio to review scan hits, preview audio clips, edit scripts/lexicons, and choose/blend voices.

### Phase 3 — First-Party Synced Reader & Family Multi-User *(Done)*
- **Quiet Shelf PWA & synced reader (`foliate-js`):** Installable offline-capable PWA with Light/Sepia/Dark themes, paginated/scrolled reading, synchronized sentence highlighting, listen-only player with Media Session lock-screen controls, and unified reading/listening progress across devices (including KOReader/Kobo).
- **Live pronunciation hot-fixing:** Tap a mispronounced word while reading (or flag while listening) to edit pronunciation, incrementally re-render only affected chunks via cache, and hot-swap chapter audio.
- **Chapter-first progressive synthesis:** Priority-render the active chapter first while remaining chapters synthesize in the background with chapter-boundary preemption.
- **Unified highlights, bookmarks & flags:** Sentence-anchored highlights/bookmarks exportable to Markdown.
- **Family multi-user, built-in auth & Admin dashboard:** Built-in Argon2id + SQLite session accounts by default (first-run setup, one-time invite/reset links without SMTP, self-service password changes) plus Cloudflare Access RS256 JWT and reverse-proxy auth, unified **Admin** workspace with live reading activity, admin vs. reader roles, private per-user progress/annotations, household book requests, and tag-based shelf visibility (`kids`, `family`).

### Phase 4 — External Libraries, Forced Alignment, Organization & Public Launch *(Done)*
- **Drop-in external libraries (zero copy):** Mount Plex, Audiobookshelf, or Calibre media folders read-only (`:ro`) for fast in-place indexing, zero-copy HTTP Range 206 streaming, automatic cross-library ebook↔audiobook matching, and opt-in provenance-tagged `.m4b` publishing.
- **Human audiobook ingest & zero-copy CTC forced alignment:** Import standalone DRM-free audiobooks (`.m4b`, `.m4a`, `.mp3`, `.opus`, `.flac`) or pair them with matching EPUBs via streaming CTC forced alignment—producing the exact same `out/alignment.json` contract used by synthesized books.
- **Rich library organization:** Normalized **Series** (ordered sequences + optional shelf collapse), multi-author **Authors**, curated **Collections**, **Genres**, bulk actions, and multi-provider metadata/cover matching locked against rescans.
- **Remote render worker (`varrovox agent`) & Apple Silicon MLX:** Offload chapter synthesis from a low-power NAS/server to a faster Mac (~65× RT on M4 Pro MLX) or GPU host with automatic fallback to the local worker.
- **`vv` control CLI & scoped API tokens:** Zero-Python Go CLI backed by revocable `read`/`write` Personal API Tokens (`vv_...`) for scripts and coding agents.
- **1-click public-domain starter catalog:** Built-in discovery and 1-click EPUB import from **Project Gutenberg**.
- **Public AGPL-3.0 release:** Open-source release at [github.com/varrovox/varrovox](https://github.com/varrovox/varrovox) and landing page at [varrovox.com](https://varrovox.com).

---

## Up Next & Future Exploration

- **Public Pronunciation Registry:** An open, versioned repository of domain lexicons and book-specific pronunciation/skip patches (strictly non-copyrighted rules + ISBN/context anchors—zero copyrighted prose), with opt-in submission from the Narration studio.
- **Broader remote worker delegation:** Extend `varrovox agent` beyond chapter rendering to optionally handle forced alignment, Auto-Prep, extraction, and packaging so a `server-only` NAS can offload all Python/ML work cleanly.
- **Multi-language & next-gen open TTS backends:** Expand G2P scanning, forced alignment, and synthesis options beyond English as fast open-weight TTS models mature.
- **Native mobile apps (iOS & Android):** Deeper background audio reliability, native offline storage management, and CarPlay / Android Auto support—while keeping the PWA and open exports first-class.

### Explicitly Deferred
- **Audiobook-only → Ebook transcription:** Generating follow-along text from a standalone audiobook without a matching EPUB (requires careful ASR formatting to avoid prose drift; paired EPUB + audiobook alignment remains the primary focus).
