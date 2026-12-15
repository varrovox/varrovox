# Product & Technical Roadmap

A phased roadmap for evolving **Varrovox** (`varrovox.com`) from a local CLI prototype into an open-source, self-hostable **"Plex for digital books"**—a unified library where users store their DRM-free ebooks and audiobooks, generate synced AI audiobooks, align existing human-narrated audiobooks with ebooks, and read or listen seamlessly across devices—with a clean, low-friction path to paid cloud conversion and managed single-tenant hosting later.

## Guiding Principles

- **Unified shelf, open-source & self-hostable:** Aim for Plex-level polish (library UX, metadata, multi-user profiles, e-reader sync, PWA/mobile) with Jellyfin/Immich openness—100% self-hostable with zero lock-in.
- **Files-first, eject anywhere:** Keep original EPUBs immutable and store all book state in plain, inspectable files on disk (`books/<slug>/`). Users can import from existing tools and export standard `.m4b` or Readaloud `.epub` files at any time.
- **Synthesis-time sync (and unified alignment contract):** Capture exact text-to-audio timestamps *during* TTS rendering, and use the exact same `alignment.json` + chapter audio contract when aligning existing human-narrated audiobooks with ebooks.
- **DRM-free only:** Never bundle, host, or document DRM circumvention/stripping tools (Kindle, Audible `.aax`, Adobe ADE, etc.). Support standard DRM-free formats (`.epub`, `.m4b`, `.mp3`, `.opus`, `.flac`) and let users bring their own files.
- **Shared pronunciation intelligence, never shared copyrighted media:** Treat lexicons and non-expressive narration rules (pronunciations, heteronym context anchors, skip rules) as a reusable, legally clean public layer. Never deduplicate or share copyrighted EPUBs or rendered audio across separate cloud users (public-domain works are the only exception).
- **Pluggable compute behind `ConversionWorker`:** Keep every heavy Python/ML step (TTS synthesis, forced alignment, local Auto-Prep) stateless, file-driven, and strictly behind Go's `ConversionWorker` interface so local execution today and remote cloud GPU workers tomorrow share the exact same contract.
- **Single-tenant cloud over multi-tenant SaaS rewrite:** Preserve the lean Go + SQLite + files-first architecture instead of prematurely rewriting to multi-tenant Postgres + S3. Self-hosted and managed cloud should run the exact same `server-only` binary.

## Chosen Stack

- **Always-on Server:** **Go** + **SQLite** (pure-Go, zero CGO, WAL mode) — single low-memory binary (~25–40 MB idle), native HTTP Range streaming for audio, SSE for live job progress, rebuildable index over plain files on disk.
- **Web Frontend:** **Svelte 5 + TypeScript** compiled to static assets and embedded directly into the Go binary (`embed.FS`), using **`foliate-js`** for the synced EPUB3 reader.
- **Conversion Worker:** **Python (`varrovox`)** invoked on demand as a warm local subprocess (`LocalWorker`, auto-exiting on idle) — cleanly swappable for a remote stateless GPU API (`RemoteCloudWorker`) behind the same `ConversionWorker` interface.
- **Contract between Server & Worker:** Self-contained files in `books/<slug>/` (`book.toml`, `xhtml/`, `script/`, `lexicon.toml`, `out/alignment.json`, `out/audio/*.m4a`) + structured JSON progress events. Python never touches SQLite directly.

## High-Level Architecture

```mermaid
flowchart TD
    S["Book Sources (Web Upload, Watch Folder, Project Gutenberg, Calibre/NAS, DRM-Free Audiobooks)"] --> B["Open Book Bundle on Disk (original.epub, narration script, lexicon.toml, alignment.json, audio)"]
    B <--> W["ConversionWorker Interface (Local GPU/CPU Worker or Remote Ephemeral Cloud GPU)"]
    W <--> R["Pronunciation Registry (Local TOML now, Public Community API later)"]
    B --> E["Eject / Open Exports (.m4b for Plex/ABS, Readaloud EPUB3 SMIL, OPDS, Kobo/KOReader Sync)"]
    B <--> A["First-Party Apps (Embedded Svelte 5 PWA now, Native Mobile later: tap-to-fix, chapter-first play, unified highlights)"]
```

---

## Phased Roadmap

### Phase 0 — CLI Prototype *(Done)*
- EPUB extraction into editable chapter markdown (`source/` vs. `script/`).
- Deterministic G2P pre-flight scan (`varrovox scan`) surfacing espeak fallbacks, heteronyms, numbers/acronyms, figure refs, and symbols.
- Shared topic lexicons (`lexicons/*.toml`) + per-book `lexicon.toml` + inline overrides.
- Proof reel generation (`varrovox proof --compare`) for fast ear-checking.
- Kokoro-82M rendering with phoneme-keyed audio chunk caching and M4B/MP3 packaging.

---

### Phase 1 — Synced Core & Open Formats *(Done)*
- **DOM-anchored extraction (sentence-level):** Immutable `original.epub` with deterministic sentence IDs (`[pXXX-sYYYY]`) anchoring narration edits in `script/` back to display XHTML.
- **Synthesis-time alignment:** Paragraph-packed synthesis capturing exact per-sentence timestamps (`alignment.json`) from Kokoro `pred_dur` with onset-offset compensation.
- **Readaloud EPUB3 export (Media Overlays / SMIL):** Self-contained synced `.epub` alongside `.m4b` and `.mp3` for Thorium, Storyteller mobile, and Readium readers.
- **Canonical lexicon schema:** Book identifiers (ISBN/metadata), IPA + human respelling + dialect tags compiled to Misaki phonemes with strict vocabulary validation.

---

### Phase 2 — Self-Hosted Library & Prep Studio *(Done)*
- **Lean Go + SQLite server (`server-only` & all-in-one Docker):** ~25–40 MB idle RAM, warm on-demand Python worker with idle shutdown, resumable checkpointed job queue with graceful shutdown, and GPU auto-detection (CUDA, Intel Arc XPU, Apple MPS, CPU).
- **Pluggable I/O & e-reader ecosystem:** Drag-and-drop EPUB upload, watch folder (`VARROVOX_WATCH_DIR`), auto-export to `.m4b` / Readaloud `.epub`, plus **OPDS**, **KOReader KoSync**, and **selective Kobo Sync**.
- **Automated Prep & Browser Studio:** Both **local non-LLM Auto-Prep** (IPA dict + ByT5 G2P + ModernBERT NLI) and optional **LLM Auto-Prep** (BYO API key), paired with a browser Prep & Proof Studio to review scan hits, preview audio clips, edit scripts/lexicons, and choose/blend voices.

---

### Phase 3 — First-Party Synced Reader & Family Multi-User *(Done)*
- **Unified bookshelf & synced PWA reader (`foliate-js`):** Installable PWA with Ink/Sepia/Light themes, paginated/scrolled reading, synchronized sentence highlighting, Media Session lock-screen controls, and unified reading/listening progress across devices (including KOReader/Kobo).
- **Live pronunciation hot-fixing:** Tap a mispronounced word while reading (or flag while listening) to edit pronunciation, incrementally re-render only affected chunks via cache, and hot-swap chapter audio.
- **Chapter-first progressive synthesis:** Priority-render the active chapter first while remaining chapters synthesize in the background (with chapter-boundary preemption).
- **Unified highlights, bookmarks & flags:** Sentence-anchored highlights/bookmarks exportable to Markdown.
- **Family multi-user & shelf access:** Cloudflare Access RS256 JWT + reverse-proxy auth, admin vs. reader roles, private per-user progress/annotations, and tag-based shelf visibility (e.g., kids-only shelves).

---

### Phase 4 — Unified Book Library, Audio Sync & Open-Source Launch *(Next)*
**Goal:** Complete the "Plex for digital books" self-hosted experience, build a community pronunciation moat, and validate demand for paid cloud conversion before building heavy cloud infrastructure.

- **DRM-free audiobook ingest & ebook+audiobook forced alignment:**
  - Support importing existing DRM-free human-narrated audiobooks (`.m4b`, `.mp3`, `.opus`, `.flac`) as standalone audiobooks or paired with a user-supplied `.epub`.
  - Add a forced-alignment step behind `ConversionWorker` (e.g., Whisper-based alignment) that produces the exact same `out/alignment.json` + chapter audio contract used by TTS books—so human-narrated and AI-narrated books work identically in the synced reader, highlights, and Readaloud exports.
- **1-click public-domain starter catalog *(Done — Project Gutenberg)*:** Built-in discovery and 1-click EPUB import from **Project Gutenberg** so anyone spinning up Docker can experience a synced book within 60 seconds without hunting for DRM-free files first. *(Direct Standard Ebooks OPDS/feed integration was intentionally dropped since programmatic catalog access requires a paid Patrons Circle subscription; free external web search links remain available.)*
- **Public Pronunciation Registry:** Open, versioned database of domain lexicons and book-specific pronunciation/skip patches (strictly non-copyrighted rules + context anchors/ISBNs—zero copyrighted prose), with opt-in one-click submission from the Prep Studio and live tap-to-fix flow.
- **Public open-source launch:** Licensed under **AGPL-3.0** (`LICENSE`); polish Docker Compose + reverse-proxy/NAS/PikaPods-ready container docs, and document Calibre / Audiobookshelf / Storyteller / KOReader / Kobo workflows.
- **Cloud conversion demand validation:** Add a lightweight "Convert in the Cloud" option (waitlist or small prepaid credit packs) inside the self-hosted app to measure willingness to pay from NAS/Raspberry Pi/VPS users without GPUs.

---

### Phase 5 — Paid Cloud & Native Mobile *(If Validated)*
**Goal:** Monetize via two clean cloud models that reuse the exact self-hosted codebase without taking on unnecessary multi-tenant SaaS complexity or legal exposure.

- **Model 1 — Ephemeral Cloud GPU Conversion (`RemoteCloudWorker`):**
  - Stateless autoscaling GPU worker pool behind the existing `ConversionWorker` interface for TTS synthesis, forced alignment, and Auto-Prep.
  - Strictly per-user ephemeral execution: client uploads chapter inputs/DRM-free source, receives private audio + `alignment.json`, and server deletes source & outputs after delivery. **Never deduplicate copyrighted audio or EPUBs across users.**
  - High-margin unit economics with open-weight TTS (Kokoro) plus optional premium/expressive or multi-voice dialogue tiers as open-weight models mature.
- **Model 2 — Managed Single-Tenant Cloud:**
  - Either self-operated isolated **`server-only` container + private SQLite/file volume per customer** (e.g., Fly Machines or packed VMs scaling idle pods down cheaply) *or* partner container hosting (e.g., **PikaPods / Elestio** revenue-share) paired with our Cloud GPU Conversion API.
  - Keeps 100% code parity with self-hosted (zero multi-tenant DB/S3 rewrite) and strong security/legal tenant isolation.
  - **Hosted cloud guardrails:** Strictly private single-user or bounded household-only pods (confirm exact household-seat policy with IP counsel before paid launch), no public/anonymous share links, DRM-free ToS, registered DMCA agent + takedown/repeat-infringer policy, and zero cross-user media deduplication.
- **Native iOS & Android apps:** True offline book/audio downloads, rock-solid background playback, lock-screen controls, and CarPlay / Android Auto support—while keeping open exports intact so users are never locked in.

---

## Explicitly Deferred / Future Ideas
Ideas discussed and intentionally deferred until core traction justifies them:
- **Audiobook-only → Ebook transcription (ASR follow-along transcript):** Generating readable follow-along text from a standalone audiobook without a matching EPUB (requires Whisper + careful formatting/LLM cleanup to avoid prose drift; start with paired ebook + audiobook alignment first).
- **DRM-free store affiliate links:** Linking to DRM-free-friendly stores (Libro.fm, Kobo, eBooks.com, Humble Bundle, Bookshop.org) from a public companion website (such as the Public Pronunciation Registry) rather than inside self-hosted binaries, once traffic and registry adoption make it worthwhile.
