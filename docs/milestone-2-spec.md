# Milestone 2 Specification — Self-Hosted Library & Prep Studio

> **Status:** Implemented (historical milestone specification).

**Goal:** Build the lean, low-resource **Go + SQLite + embedded Svelte/TS** self-hosted server on top of Milestone 1’s `books/` folder contract so you can drop in EPUBs, prep/proof pronunciations in the browser (with optional AI proposals), render locally via an on-demand `varrovox` worker, export `.m4b` / Readaloud `.epub`, and preview synced audio + text immediately in your browser.

**Exit Criteria:**
- Single compiled Go binary (`varrovox-server`) serves the embedded Svelte SPA, indexes `books/` into SQLite (rebuildable from disk), and idles at `< 50 MB` RAM when no TTS job is active.
- Drop an EPUB into the web UI or watch folder → automatically runs `extract` + `scan` and displays the book on your shelf with live SSE progress.
- Open the **Prep & Proof Studio** → run optional BYO-key AI prep proposals, preview individual words or the full `proof --compare` reel in `< 200ms` (warm-on-demand worker), edit lexicon entries or heteronym/skip rules cleanly on disk.
- Trigger `render` (all chapters or selected chapters) with live per-chapter + intra-chapter SSE progress, stream chapter audio + synced sentence highlighting right in the browser, and eject `.m4b` / Readaloud `.epub` via download or configured export folders.

---

## 1. Repository & Process Architecture

```text
varrovox/
├── varrovox/                     # Existing Python TTS/EPUB worker (+ warm idle-timeout worker mode)
├── lexicons/                     # Shared topic lexicons (*.toml)
├── server/                       # Go 1.26+ server (single static binary, pure-Go SQLite)
│   ├── go.mod
│   ├── cmd/varrovox-server/main.go
│   └── internal/
│       ├── config/               # Env vars & CLI flags
│       ├── db/                   # modernc.org/sqlite (WAL mode, zero CGO) + migrations
│       ├── library/              # Disk-first scanner/reconciler (books/ <-> SQLite) & book.toml/script editors
│       ├── worker/               # ConversionWorker interface + LocalWorker (on-demand + idle timeout)
│       ├── jobs/                 # Persistent job queue (SQLite-backed) + SSE event hub
│       ├── prep/                 # Optional BYO-key LLM prep client (scan.json -> reviewable proposals)
│       ├── watch/                # Inbound watch folder + outbound auto-export adapters
│       └── api/                  # net/http REST API + HTTP Range audio streaming + embedded server/internal/api/dist
├── web/                          # Svelte 5 + Vite + TypeScript SPA (compiled to static assets)
└── docker-compose.yml            # All-in-one local-worker service + lean Go-only profile
```

### Low-Resource "Warm-on-Demand" Local Worker Design
Spawning cold Python + PyTorch + Kokoro takes ~3–4 seconds, which feels sluggish when clicking "Listen" across 15 pronunciation fixes—but keeping PyTorch loaded 24/7 wastes ~1.5 GB RAM.

**Solution:** Add a tiny `varrovox worker` mode (local Unix socket or stdio JSON-RPC) managed by Go’s `LocalWorker`:
- **At idle:** `varrovox worker` is **not running** → server uses **~25–40 MB RAM**.
- **On first job / `say` click:** Go spawns `varrovox worker`; Kokoro loads once (~3s), then every subsequent `say` / `proof` preview responds in **~100–200 ms**.
- **Auto-unload:** After a configurable idle timeout (default **5 minutes**), Go shuts down the worker cleanly and RAM drops right back to ~30 MB.
- **Remote compute swap:** Go talks exclusively to a `ConversionWorker` interface (`Extract`, `Scan`, `Say`, `Proof`, `Render`, `Package`), enabling `RemoteBroker` + `HybridWorker` (`varrovox agent`) without changing job orchestration.

---

## 2. Files-First Storage & SQLite Schema (`server/internal/db`)

**Files on disk (`books/<slug>/` + `lexicons/*.toml`) remain the single source of truth.** Deleting the SQLite file and restarting `varrovox-server` rebuilds the entire library index cleanly from disk.

### Core SQLite Tables
- `books`: `slug` (PK), `title`, `author`, `year`, `genre`, `isbn`, `voice`, `lang`, `speed`, `cover_path`, `epub_sha256`, `is_legacy` (pre-M1 untagged book), `has_alignment`, `chapter_count`, `rendered_chapters`, `total_duration_ms`, `updated_at`.
- `jobs`: `id` (UUID), `book_slug`, `kind` (`extract | scan | prep_ai | render | package`), `status` (`queued | running | done | failed | cancelled`), `params_json`, `progress_pct`, `progress_msg`, `error`, `created_at`, `started_at`, `finished_at`.
- `prep_proposals`: `id`, `book_slug`, `kind` (`lexicon | sentence_edit | sentence_skip`), `target` (word or `sentence_id`), `payload_json`, `rationale`, `status` (`pending | accepted | rejected`), `created_at`.
- `progress` *(minimal stub ready for Phase 3)*: `book_slug` (PK), `chapter_file`, `sentence_id`, `position_ms`, `updated_at`.

---

## 3. Inbound & Outbound "Eject" Adapters (`server/internal/watch`)

- **Inbound:**
  - Drag-and-drop `.epub` upload in the web UI (`POST /api/books/import`).
  - Optional `VARROVOX_WATCH_DIR`: polls/watches for `.epub` files (works cleanly with Calibre exports, Booklore, Kavita, or a NAS share), deduplicates by file SHA-256, and enqueues `extract` → `scan`.
- **Outbound (Eject anywhere):**
  - On-demand HTTP download of `.m4b`, `.mp3` zip, Readaloud `.epub`, or `original.epub`.
  - Optional `VARROVOX_EXPORT_M4B_DIR` (Plex / Audiobookshelf `<Author>/<Title (Year)>/<Title>.m4b` folder layout) and `VARROVOX_EXPORT_READALOUD_DIR` with one-click or auto-copy-on-build toggle.

---

## 4. Browser Prep & Proof Studio (`web/` + `server/internal/api`)

### Views in the Svelte SPA
1. **Bookshelf (`/`)**
   - Grid/list of books with cover art, author, chapter render progress (`4 / 17 chapters`), status badges (`Needs Prep`, `Ready`, `Rendering`, `Legacy M4B-only`), search/filter, drag-and-drop EPUB upload, and a live **Jobs Drawer** fed by `GET /api/events` (SSE).
2. **Book Overview & Exports (`/books/:slug`)**
   - Metadata, voice/dialect/speed/pauses editor (`book.toml`), shared lexicon selector (`lexicons/*.toml`), chapter checklist (enable/disable chapters, render all or selected chapters), export buttons (Download / Export to ABS or Readaloud dir).
3. **Prep & Proof Studio (`/books/:slug/studio`)**
   - **Scan Triage tabs** backed by `scan.json`: Unknown Words, Heteronyms (every occurrence with sentence context), Numbers/Acronyms, Figure Refs, Symbols, and Segment ID Issues.
   - **Lexicon Drawer/Editor:** Add or edit entries (`ipa` per dialect, `ph`, `say`, `respell`, `example`, `case`) in book `lexicon.toml` or shared `lexicons/*.toml` with live validation warnings.
   - **Instant Audio Preview:** Click **Play** next to any word/example (`POST /api/books/:slug/say`) or **Play Proof Reel** (`POST /api/books/:slug/proof?compare=true`) to ear-check directly in the browser.
   - **Sentence Editor:** Click any heteronym/figure-ref occurrence to edit that specific `[pXXX-sYYYY]` line in `script/*.md` (inline `[word](/ph/)`, wording fix, or skip toggle) with diff highlighting against `source/*.md`.
   - **AI Auto-Prep Review Panel:** Trigger `POST /api/books/:slug/prep` (when an LLM API key is configured) → displays proposed lexicon entries & sentence edits in an Accept / Edit / Reject queue with one-click audio previews before writing to disk.
4. **Synced Chapter Preview Player (`/books/:slug/listen/:chapter`) *(Bridge until Phase 3 `foliate-js`)*:**
   - Streams `out/audio/<stem>.m4a` with native HTTP `Range` support (`Accept-Ranges: bytes`).
   - Renders the chapter’s aligned sentences alongside the audio player using `alignment.json`, highlighting the active sentence in real time, clicking any sentence to seek immediately, and remembering last position in SQLite.
   - *(Lets you immediately dogfood synced listening/reading in any desktop or mobile browser—even without Storyteller installed—while Milestone 3 upgrades this into full paginated `foliate-js` EPUB rendering + live tap-to-fix + highlights.)*

---

## 5. Automated LLM Prep (`server/internal/prep`)

- **Opt-in, BYO API key:** Configured via env (`VARROVOX_LLM_PROVIDER=anthropic|openai`, `VARROVOX_LLM_API_KEY`, `VARROVOX_LLM_MODEL`, optional `VARROVOX_LLM_BASE_URL` for local Ollama/OpenRouter/etc.). Disabled gracefully when unset—manual + external agent prep keep working identically.
- **Token-efficient payload:** Sends *only* filtered `scan.json` items (espeak fallbacks, multi-pronunciation heteronyms, figure refs, ambiguous symbols/abbreviations + short contexts), book metadata (`title`, `author`, `genre`, `lang`), and existing lexicon keys—never the full book prose.
- **Strict JSON output → `prep_proposals` table:** Proposals generated from Studio wait in the review queue where you can listen (`say` / `proof`) and accept/reject individually or in bulk. On first-time audio setup, the optional **Auto-prep pronunciations** toggle applies proposals before rendering; it defaults **ON** only for free Local Auto-Prep and **OFF** whenever a paid cloud LLM provider is configured, and the UI displays the active provider clearly.

---

## 6. REST + SSE API Contract (`server/internal/api`)

| Endpoint | Purpose |
| --- | --- |
| `GET /api/books` | List indexed books + render/export status |
| `POST /api/books/import` | Upload EPUB (multipart) → enqueue `extract` + `scan` |
| `GET /api/books/:slug` | Book detail (`book.toml`, chapters, alignment summary, exports) |
| `PATCH /api/books/:slug/config` | Update voice, dialect, speed, pauses, lexicons, enabled chapters |
| `GET /api/books/:slug/cover` | Serve extracted cover image |
| `GET /api/books/:slug/scan` | Serve `scan.json` |
| `GET /api/books/:slug/lexicon` / `PUT` | Read/update book `lexicon.toml` (and `GET/PUT /api/lexicons/:name` for shared lexicons) |
| `GET /api/books/:slug/chapters/:file/script` / `PATCH` | Read chapter sentences (`source` vs `script`) and patch individual `[pXXX-sYYYY]` lines or skips |
| `POST /api/books/:slug/say` | Synthesize & return short preview WAV/audio for a word or sentence |
| `POST /api/books/:slug/proof` | Synthesize & return before/after `proof.wav` |
| `POST /api/books/:slug/prep` | Enqueue AI Auto-Prep job → populates `prep_proposals` |
| `GET /api/books/:slug/proposals` / `POST .../:id/apply` | Review, accept, or reject AI proposals |
| `POST /api/books/:slug/render` | Enqueue `render` job (all chapters or `only: [1, 4]`) |
| `POST /api/books/:slug/package` | Enqueue `package` job (`m4b`, `mp3`, `readaloud`) + optional copy to export dir |
| `GET /api/books/:slug/alignment` | Serve `out/alignment.json` |
| `GET /api/books/:slug/audio/:file` | Stream chapter `.m4a` with `http.ServeContent` (HTTP Range seeking) |
| `GET /api/books/:slug/exports/:format` | Download `.m4b` or Readaloud `.epub` |
| `GET /api/jobs` / `DELETE /api/jobs/:id` | Inspect or cancel queued/running jobs |
| `GET /api/events` | Server-Sent Events stream (job status, intra-chapter `%`, library updates) |

---

## 7. Suggested Implementation Order Inside Milestone 2

1. **Step 1 — Python warm worker mode (`varrovox/worker.py`):** Add lightweight stdio JSON-RPC `varrovox worker` supporting `say`, `proof`, `scan`, `render`, `package` cleanly with `--json` progress, keeping all existing CLI commands intact.
2. **Step 2 — Go server core (`server/`):** Set up `go.mod` (`modernc.org/sqlite`, `BurntSushi/toml`), SQLite migrations, disk reconciler over `books/` + `lexicons/`, `LocalWorker` with idle-timeout shutdown, persistent job queue, SSE event broker, and core REST + Range audio streaming endpoints.
3. **Step 3 — Svelte 5 + TS SPA (`web/`):** Build Bookshelf, Book Overview/Settings, Prep & Proof Studio (scan triage, lexicon editor, instant `say`/`proof` playback, sentence editor), Jobs Drawer, and the **Synced Chapter Preview Player**, embedded cleanly into the Go binary via `embed.FS`.
4. **Step 4 — AI Auto-Prep, Watch/Export Adapters & Docker:** Add BYO-key LLM prep client + proposal review UI, inbound `WATCH_DIR` + outbound ABS/Readaloud export adapters, `Makefile`, and `docker-compose.yml` (Go-only + local-worker profiles).
5. **Step 5 — End-to-End Verification:** Go unit/API tests, Svelte build check, live browser dogfood test on *The Histories* (uploading/viewing, clicking instant `say` previews, rendering, and playing synced chapter audio + highlighting in the browser).
