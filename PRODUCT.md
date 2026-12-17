# Product

## Platform

web

## Users

- **Readers and listeners:** Members of a household, mostly on phones through the installed PWA. They come to continue a book—read, listen, or read with synced narration—with private per-user reading progress, highlights, and audio bookmarks. Non-admin readers see only shelves permitted to them (`allowed_tags`) and can flag mispronunciations or request books.
- **The operator:** The person who runs the server, mostly on a desktop. They add or link books and external libraries, fix pronunciations in the Narration studio, match metadata and covers, trigger synthesis or forced alignment, manage household users, shelves, jobs, requests, and exports, and maintain the self-hosted deployment.

## Product Purpose

Varrovox is a self-hosted EPUB and synced audiobook library, narration studio, and Readaloud EPUB3 publisher (`varrovox.com`). It unifies DRM-free ebooks, human-narrated audiobooks, and locally synthesized AI audiobooks on one shelf so a household can read, listen, or follow sentence-highlighted narration seamlessly across devices without vendor lock-in.

Success means:
- A reader opens the app and resumes reading or listening within seconds without wading through server controls.
- Human-narrated audiobooks paired with EPUBs and AI-narrated books generated with Kokoro-82M share the same sentence-level alignment contract and playback experience.
- Mispronounced names and heteronyms can be fixed once—either in the Narration studio or via live tap-to-fix while reading—and incrementally re-rendered without losing place or re-synthesizing an entire book.
- All library state stays inspectable and ejectable on disk (`.m4b`, Readaloud EPUB3 with SMIL Media Overlays, `.mp3`, OPDS, KOReader KoSync, and Kobo Sync).

## Positioning

A lean, files-first, self-hosted library ("Plex for digital books") that combines sentence-level synthesis-time alignment (Kokoro-82M `pred_dur`), zero-copy forced alignment of existing DRM-free human audiobooks with EPUBs, and live tap-to-fix pronunciation hot-swapping inside a single low-memory Go + SQLite + Svelte 5 binary (~25–40 MB idle RAM) with an on-demand Python conversion worker. Unlike closed ebook/audiobook ecosystems or static audiobook servers, original files remain immutable, pronunciation intelligence lives in inspectable shared and per-book TOML lexicons, and every synced book can be exported to standard open formats.

## Operating Context

- **Deployment:** Self-hosted on a Linux server, NAS, or cloud pod with built-in multi-user sign-in enabled by default (or optionally behind Cloudflare Tunnel + Access, Authelia/Authentik, or Tailscale), plus an optional pull-based remote worker (`varrovox agent`) on faster hardware (e.g., Apple Silicon Mac or GPU host) for rapid synthesis. Explicit no-login single-user mode (`VARROVOX_AUTH_MODE=none`) is also supported for private loopback use.
- **Primary reading environments:** Phones (iOS and Android installed PWA in standalone mode, including offline reading/listening and lock-screen Media Session controls), desktop web browsers, and dedicated e-readers via OPDS, KOReader KoSync, and selective Kobo Sync.
- **Primary operator environments:** Desktop web browser for library management, metadata matching, Narration studio proofing, and job monitoring, alongside NAS/Calibre/Plex/Audiobookshelf media folders mounted read-only or watch-folder imports.
- **Media rituals:** Switching mid-book between eyes-on reading and eyes-free listening; pausing to fix or flag a mispronounced name; saving books offline for travel; organizing large libraries by Series, Authors, Collections, and household access shelves.

## Capabilities and Constraints

### Confirmed Capabilities
- **Library browsing & organization:** Unified shelf across ebooks, audiobooks, and synced books, organized into four views: Library, Series (ordered sequences, optional collapse on shelf), Authors (normalized multi-author entities), and Collections (curated universes, catalogs, or personal playlists), plus tag-based household access shelves (`kids`, `family`, etc.).
- **Synced PWA reader (`foliate-js`) & audio player:** Paginated or scrolled EPUB3 reading with Auto, Light, Sepia, and Dark reading themes, real-time sentence highlighting synced to chapter audio, Media Session controls, chapter-first priority synthesis, offline device downloads with sync-on-reconnect, unified sentence-anchored highlights and audio bookmarks exportable as Markdown, and live tap-to-fix pronunciation with incremental chapter audio updates.
- **Audio creation & alignment:** Local Kokoro-82M TTS synthesis with voice selection/preview/blending, speed and pause controls, phoneme-keyed audio caching, and zero-copy CTC forced alignment for pairing existing DRM-free human audiobooks (`.m4b`, `.mp3`, `.opus`, `.flac`) with EPUBs.
- **Narration studio & Auto-Prep:** Deterministic pre-flight scanning (unknown words, heteronyms, numbers/acronyms, Roman numerals, symbols), shared topic lexicons (`lexicons/*.toml`), per-book `lexicon.toml`, inline script overrides, proof audio reel, local non-LLM Auto-Prep, and optional BYO-key LLM Auto-Prep.
- **Ingestion, external libraries & discovery:** Web upload, watch-folder auto-import, read-only external library mounting (Plex/Audiobookshelf/Calibre) with zero-copy playback and automatic ebook-to-audiobook matching, Project Gutenberg discovery/import, and household book requests.
- **Eject & e-reader sync:** Download or auto-export `.m4b` audiobooks, Readaloud EPUB3 (SMIL), and original EPUBs; built-in OPDS feed, KOReader KoSync, and selective Kobo Sync.
- **Multi-user & jobs:** Built-in Argon2id + SQLite session auth (first-run setup, one-time invite/reset links, self-service password changes) plus Cloudflare Access RS256 JWT or trusted proxy-header auth, `admin` vs. `reader` roles, private per-user progress and annotations, and a resumable checkpointed job queue with SSE updates.

### Technical & Domain Constraints
- **DRM-free only:** Never include, host, or document DRM removal tools; users supply DRM-free files or public-domain imports.
- **External files are read-only:** Mounted library folders are never modified or deleted (except explicit opt-in atomic `.m4b` publishing to a `:rw` target). Manual metadata edits are locked against rescans.
- **Strict Content Security Policy:** `foliate-js` renders EPUBs in same-origin `blob:` iframes requiring scripts in sandbox, so the server's `Content-Security-Policy` (`script-src 'self'`, no `'unsafe-inline'`, `blob:`, or `data:`) is the sole barrier preventing EPUB JavaScript from executing as the signed-in user. No inline `<script>` tags may be added to the SPA entry HTML.
- **Zero external runtime dependencies in the web app:** Embedded static SPA inside the Go binary; works offline and on private LANs without CDNs, external fonts, or third-party analytics.
- **PWA service worker pass-through:** `/api/*`, `/worker/*`, `/opds/*`, `/kosync/*`, `/kobo/*`, `/cdn-cgi/*`, and non-GET requests bypass service worker interception so auth cookies, HTTP 206 audio range streaming, and SSE stay reliable.
- **Terminology:** Plain, user-facing language in sentence case—no environment variable names (such as `VARROVOX_*` or `E2A_*`) or internal schema identifiers in UI copy. Standard UI labels: **Narration studio** for the studio view, **Admin** for the desktop operator workspace, and **More** as the personal/quick-actions sheet entry label (desktop top bar for all users; phone top bar and book sheet for non-admin readers).

## Brand Commitments

- **Name:** Varrovox (`varrovox.com`).
- **Mark:** Geometric `V` paired with three sound-bar columns in `web/src/components/BrandMark.svelte`.
- **Existing accent:** Amber (`#9e5b04` light, `#e8a848` dark, `#8a4f03` sepia) carries one meaning only—where the narrator is.
- **UI copy style:** Sentence case across headings, navigation, buttons, and labels.
- **Aesthetic direction:** "Quiet shelf"—covers carry the colour and the chrome nearly disappears, in both light and dark modes following the system.

## References

- **Codebase & specs:** `README.md`, `AGENTS.md`, `docs/roadmap.md`, `docs/milestone-1-spec.md`, `docs/milestone-2-spec.md`, `docs/milestone-3-spec.md`, `docs/external-libraries-spec.md`, `docs/library-organization-spec.md`, `docs/remote-worker-spec.md`, `docs/cli-api-tokens-spec.md`.
- **UI source & brand assets:** `web/src/styles/tokens.css`, `web/src/styles/base.css`, `web/src/components/BrandMark.svelte`, `web/src/App.svelte`, Quiet Shelf screens under `web/src/screens/` and `web/src/shell/`, and `web/src/components/EpubReader.svelte`.

## Product Principles

1. **Books first, server second:** Readers come to open and continue a book; operator and server administration tools stay cleanly separated from the reading path.
2. **Files-first, zero lock-in:** User media remains untouched and inspectable on disk, and every synced book can leave Varrovox in open formats (`.m4b`, Readaloud EPUB3, OPDS, Kobo/KOReader).
3. **One unified reading and listening model:** Ebooks, human-narrated audiobooks, and AI-narrated books share one shelf, one chapter list, one progress bar, and one highlight/bookmark system.
4. **Fix pronunciation where you hear it:** Editing a word's pronunciation—whether in the Studio or mid-sentence in the reader—is immediate, incremental, and preserved in inspectable lexicons.
5. **Calm, private, and self-contained:** Built for long-form household reading on personal hardware, with zero external runtime trackers, zero lock-in, and strict per-user privacy.

## Accessibility & Inclusion

- **Baseline requirements (confirmed by project audit & mobile-native rules):** Minimum 44×44 px touch targets on interactive controls, keyboard-accessible native `<dialog>` overlays with focus management and `inert` background handling, visible `:focus-visible` indicators, `prefers-reduced-motion` support, system light and dark modes (`prefers-color-scheme`), minimum 16 px body and input text on phones (preventing iOS auto-zoom without disabling pinch-zoom), hover states gated by `@media (hover: hover)`, and WCAG AA contrast (at least 4.5:1 for text and 3:1 for graphical/position marks).
- **Multi-generational household inclusion:** Supports both adult readers and younger family members via restricted shelf visibility (`kids`, `family`) and legible, uncluttered controls on phones and tablets.
