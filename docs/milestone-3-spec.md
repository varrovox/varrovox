# Milestone 3 Specification — First-Party Synced Reader & Player (Web / PWA)

> **Status:** Implemented (historical milestone specification).

**Goal:** Upgrade Milestone 2’s chapter transcript preview into a genuine, daily-driver **synced EPUB3 reader and audiobook player** (`foliate-js` + Svelte 5 PWA) that unlocks the four "live" superpowers static `.m4b` / Readaloud `.epub` exports cannot do—while keeping every file on disk open and ejectable.

**Dogfooding Exit Criteria:**
- Open any synced book on desktop or iPhone (over LAN or Tailscale HTTPS PWA) and read with real publisher EPUB typography, images, footnotes, pagination/scroll toggle, and dark/sepia/light themes.
- Switch seamlessly between reading and listening at any sentence: flipping pages updates your resume point; playing audio highlights sentences in real time and turns pages automatically.
- Tap a mispronounced word while reading (or tap **Flag** while listening), fix it in the Quick Fix sheet, and watch the server re-render only the changed chunk(s) and hot-swap chapter audio in a few seconds without losing your place.
- Open an unrendered chapter, hit Play, and have the server prioritize rendering that chapter first and start playback automatically.
- Create highlights while reading and audio bookmarks while listening—both anchored to immutable `pXXX-sYYYY` sentence IDs and exportable as Markdown.

---

## 1. How `foliate-js` Connects to Your Open Book Bundle

Milestone 1 already pre-segmented every spine XHTML file into `books/<slug>/xhtml/` with `<span id="pXXX-sYYYY">`. Instead of making the browser download a 250 MB Readaloud EPUB with embedded audio:

- **Lightweight `GET /api/books/{slug}/segmented.epub` (Go endpoint):**
  - Packages `original.epub` assets (CSS, images, fonts, cover, TOC) + pre-segmented `xhtml/` files + minimal highlight CSS **without `.m4a` audio** (typically 200 KB – 3 MB, cached in `out/segmented.epub` and rebuilt automatically if `xhtml/` changes).
  - `foliate-js` opens `segmented.epub` cleanly in the browser, rendering authentic EPUB layout, images, footnotes, and pagination—with every `<span id="pXXX-sYYYY">` directly addressable inside the active iframe DOM.
- **Audio & Timing stay decoupled:**
  - `GET /api/books/{slug}/alignment` provides exact tight `start_ms` / `end_ms` per sentence ID.
  - `GET /api/books/{slug}/audio/{file}?v=<mtime>` streams chapter `.m4a` audio independently with HTTP `Range` (206) seeking and `?v=<mtime>` cache-busting so live audio hot-swaps never serve stale audio in Safari.

---

## 2. Core Reader & Player Experience (`web/src/components/EpubReader.svelte`)

### Authentic EPUB Rendering (`foliate-js`)
- **View modes:** Paginated (horizontal swipe / arrow keys / tap margins) and Scrolled (vertical flow).
- **Reader typography & themes** (persisted in `localStorage`):
  - Themes: **Ink Dark**, **Warm Sepia**, **Paper Light**.
  - Font family (Serif / Sans / Publisher default), font size (`80%–160%`), line height, max column width.
- **Navigation:** Table of Contents drawer, chapter progress indicator, book progress bar, and unified **Annotations / Flags** drawer.

### Seamless Read ↔ Listen Sync
- **Listen → Read:**
  - While `<audio>` plays, map `currentTime * 1000` against `alignment.json` to find the active `sentence_id`.
  - Highlight `<span id="pXXX-sYYYY">` inside the active `foliate-js` document (`class="vv-active"`).
  - If the active sentence is off-page (paginated mode) or in the next spine XHTML file, automatically turn the page or navigate `foliate-js` to that fragment.
- **Read → Listen:**
  - On `foliate-js` `relocate` events, detect the first visible `<span id="pXXX-sYYYY">` in the viewport and save `(chapter_file, sentence_id, position_ms)` to SQLite `progress`.
  - Hitting **Play** at any time seeks `<audio>` to the `start_ms` of the sentence currently at the top of the page (or the last tapped sentence) and starts playback.
- **Cross-chapter continuity:** Reuse the same `<audio>` element across chapter transitions (critical for iOS Safari background playback) and auto-advance to the next rendered chapter on `ended`.

---

## 3. The 4 Integrated "Live" Superpowers

### A. Live Tap-to-Fix Pronunciation + Instant Audio Hot-Swap
- **While reading:** Tap any sentence in `foliate-js` → sleek floating action bar appears:
  - **▶ Play from here**
  - **✎ Fix pronunciation**
  - **★ Highlight / Note**
  - **✕ Skip in audio**
- **While listening (hands-free / walking):** Tap a prominent **⚑ Flag pronunciation** button in the transport bar → immediately creates a `pronunciation_flag` annotation anchored to the *currently spoken* `sentence_id` (plus quote snippet) with zero interruption, so you can fix flagged spots in bulk later.
- **Quick Fix Sheet (in-reader modal):**
  - Displays the original text and current spoken script line for `[pXXX-sYYYY]`.
  - Two tabs: **Word Everywhere** (adds/updates `ipa` / `ph` / `say` / `respell` in `lexicon.toml`) or **This Sentence Only** (edits inline `[word](/ph/)` or wording in `script/<chapter>.md`, or skips).
  - **▶ Test Speak** calls warm `POST /api/books/{slug}/say` (~200 ms).
  - **Save & Hot-Swap Audio** calls `POST /api/books/{slug}/hotfix` (or `PATCH script` / `PUT lexicon` + priority single-chapter `render`):
    - Kokoro’s phoneme cache re-synthesizes **only the changed chunk** (~0.5–2s on M4 Pro).
    - On SSE `chapter_done`, the reader fetches fresh `alignment.json`, reloads `<audio>` with a bumped `?v=<mtime>`, seeks cleanly to the new `start_ms` of the exact `sentence_id`, and resumes playback seamlessly.
  - Marks any matching `pronunciation_flag` as `resolved = true`.

### B. Chapter-First Progressive Synthesis ("Start Listening Now")
- Opening any **unrendered chapter** in the reader lets you read the EPUB text immediately.
- Tapping **▶ Play** on an unrendered chapter:
  - Enqueues a **priority single-chapter render** (`POST /api/books/{slug}/render` with `{ only: [chapterIdx], priority: true }`, jumping ahead of any lower-priority background queue).
  - Shows a compact progress pill in the transport bar (*"Synthesizing Chapter 7… 45%"* via SSE).
  - Auto-starts playback (or shows a ready-to-tap Play prompt on iOS Safari if gesture expired) the moment the chapter finishes, with an optional toggle to **render remaining chapters in the background**.

### C. Unified Highlights, Notes & Audio Bookmarks
- **SQLite `annotations` table (`server/internal/db`):**
  - `id`, `book_slug`, `kind` (`highlight | bookmark | pronunciation_flag`), `chapter_file`, `sentence_id`, `quote_text`, `note`, `color`, `resolved`, `created_at`, `updated_at`.
- **Unified UX:**
  - Tapping **★ Highlight** on a sentence while reading OR tapping **🔖 Bookmark** in the audio player while listening both store an annotation anchored to the exact `sentence_id`.
  - Highlighted sentences render with subtle color tinting directly inside `foliate-js`.
  - Clicking any annotation in the side drawer jumps **both** the ebook page and the audio player to that exact sentence.
- **Zero lock-in Markdown export:** `GET /api/books/{slug}/annotations.md` downloads all highlights, notes, and bookmarks as clean Markdown.

### D. Non-Destructive Voice / Speed Re-Render
- Switching voice/dialect/speed in Book Settings and clicking **Re-render Audio** regenerates chapter `.m4a` files and `alignment.json` while keeping **100% of progress, highlights, bookmarks, and pronunciation fixes intact** (because every anchor references immutable `pXXX-sYYYY` IDs rather than audio timestamps!).

---

## 4. Mobile & PWA Polish (iPhone Dogfooding over LAN / Tailscale)

- **Installable PWA:** Add `manifest.webmanifest`, touch icons, and Apple mobile web app meta tags so Safari’s **Share → Add to Home Screen** opens a clean full-screen app experience.
- **Media Session API:** Populate `navigator.mediaSession.metadata` (book title, author, chapter title, cover artwork from `/api/books/{slug}/cover`) and wire lock-screen / AirPods / Bluetooth handlers (`play`, `pause`, `seekbackward`, `seekforward`, `previoustrack`, `nexttrack`).
- **Touch ergonomics:** Responsive bottom transport bar with safe-area padding (`env(safe-area-inset-bottom)`), compact mini-player mode while reading visually, and swipe/tap zone navigation.

---

## 5. New / Updated Backend Endpoints (`server/internal/api`)

| Endpoint | Purpose |
| --- | --- |
| `GET /api/books/{slug}/segmented.epub` | Streams audio-free EPUB3 with pre-segmented `<span id="pXXX-sYYYY">` XHTML for `foliate-js` |
| `POST /api/books/{slug}/render` | Add `priority: true` support to jump chapter-first renders ahead of background batch jobs |
| `GET /api/books/{slug}/annotations` | List highlights, audio bookmarks, and pronunciation flags |
| `POST /api/books/{slug}/annotations` | Create a highlight, audio bookmark, or pronunciation flag anchored to `sentence_id` |
| `PATCH /api/books/{slug}/annotations/{id}` | Edit note/color or mark pronunciation flag resolved |
| `DELETE /api/books/{slug}/annotations/{id}` | Delete annotation |
| `GET /api/books/{slug}/annotations.md` | Export all highlights/notes/bookmarks as portable Markdown |

---

## 6. Suggested Implementation Order Inside Milestone 3

1. **Step 1 — Backend foundations:** Add `annotations` SQLite table + CRUD + Markdown export, priority queue lane in `jobs.Manager`, and `GET /api/books/{slug}/segmented.epub` (lightweight Go zip builder merging `original.epub` + `xhtml/`, zero Python needed!).
2. **Step 2 — `foliate-js` Synced EPUB Reader:** Install `foliate-js` in `web/`, build `EpubReader.svelte` with paginated/scrolled modes, Dark/Sepia/Light themes, TOC drawer, bi-directional Read ↔ Listen sentence sync, Media Session lock-screen controls, and PWA manifest.
3. **Step 3 — Live Tap-to-Fix + Chapter-First Streaming:** Add sentence action popover, hands-free **Flag** button, Quick Fix sheet with warm `say` preview + incremental single-chapter re-render & seamless `<audio>` hot-swap, and "Play unrendered chapter now" priority synthesis.
4. **Step 4 — Unified Highlights & Bookmarks:** Render saved highlights inside `foliate-js`, add Annotations/Flags drawer + Markdown export, and verify non-destructive voice re-render preserves anchors.
5. **Step 5 — End-to-End Verification:** Go `-race` tests (segmented EPUB builder, annotations CRUD/export, priority queue), `svelte-check`, `make build`, and live interactive browser verification.
