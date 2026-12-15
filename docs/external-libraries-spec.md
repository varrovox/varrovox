# External Libraries, Zero-Copy Playback & Safe M4B Publishing Spec

> **Status:** Design spec (ready for review)  
> **Primary goal:** Let self-hosters drop **Varrovox** directly on top of existing Plex, Jellyfin, Audiobookshelf, or Calibre libraries (e.g. `/media/books` and `/media/audiobooks`) so their entire collection appears on Day 1 with **zero audio duplication**, **zero-copy streaming & forced alignment**, **automatic cross-library ebook↔audiobook matching**, and **safe, opt-in publishing of newly generated TTS/Full-Cast `.m4b` files** back into their audiobook library.

---

## 1. Design Principles & Non-Negotiables

1. **Index fast in place, enrich on demand:** Scanning 800 EPUBs + 500+ audiobooks (400+ GB) must complete in seconds with zero file copying or upfront transcoding. Heavy operations (EPUB DOM segmentation, TTS rendering, forced alignment, incompatible-codec transcoding) happen **lazily** only for books the user opens or acts on.
2. **External files are sacred:** Varrovox **never** modifies, moves, renames, or deletes user-owned files in mounted library folders. Deleting/hiding an external book in Varrovox never touches disk. The *only* write ever permitted into a media folder is opt-in, atomic, non-clobbering `.m4b` publishing for Varrovox-generated audiobooks when the folder is explicitly mounted `:rw` and enabled as a publish target.
3. **Zero-copy end-to-end:** Both unaligned external audiobooks and forced-aligned EPUB+audiobook pairs stream directly from their original source files via byte-range requests and time-offset clips—never duplicating hundreds of gigabytes of audio.
4. **Coexist cleanly with Plex, Audiobookshelf & Calibre:**
   - Read Calibre `metadata.opf` and `cover.jpg` when present, but **never** write back into Calibre folders.
   - Recognize Varrovox-published `.m4b` files via provenance metadata + DB tracking so scanning a `:rw` audiobook root never creates duplicate books or feedback loops.
   - Survive unmounted NAS/ZFS drives gracefully without pruning library entries or losing reading progress/highlights.
5. **Preserve existing Varrovox invariants:**
   - Managed uploads, Gutenberg imports, and `VARROVOX_WATCH_DIR` inbox continue working unchanged.
   - Files-first sidecar state (`books/<slug>/`) remains inspectable for any enriched book.
   - CSP `script-src 'self'` remains strictly unchanged; all external file paths are server-resolved and symlink-containment checked against enabled roots.

---

## 2. High-Level Architecture

```mermaid
flowchart TD
    subgraph External["External Media Mounts (Plex / ABS / Calibre)"]
        EB["Ebook Root(s) (:ro)<br/>e.g. /media/books"]
        AB["Audiobook Root(s) (:ro or :rw)<br/>e.g. /media/audiobooks"]
        EX["Optional Separate M4B Export Dir (:rw)<br/>e.g. /media/audiobooks-varrovox"]
    end

    subgraph Varrovox["Varrovox Server (Go + SQLite)"]
        SC["Pure-Go Scanner & Matcher<br/>(metadata.opf, EPUB OPF, ffprobe pool)"]
        DB[("SQLite<br/>library_roots, book_sources,<br/>book_audio_tracks, match_suggestions,<br/>published_exports")]
        STR["Streaming & Lazy Layer<br/>(Direct Range 206, Lazy Extract,<br/>LRU Transcode Cache)"]
        ST["Writable State Dir (/data)<br/>books/<slug>/ (only when enriched)<br/>cache/covers/, cache/transcode/"]
    end

    EB -->|"Read-only scan"| SC
    AB -->|"Read-only scan<br/>(skip Varrovox provenance)"| SC
    SC --> DB
    DB --> STR
    EB -->|"Direct EPUB / Lazy Extract"| STR
    AB -->|"Zero-copy Range 206"| STR
    ST <--> STR
    ST -->|"Opt-in atomic M4B publish<br/>(provenance-tagged, non-clobber)"| AB
    ST -->|"Or publish if main root is :ro"| EX
```

### Managed vs. External Book Lifecycle

| State | Managed Book (Upload / Gutenberg / Watch Inbox) | External Book (Mounted Library Root) |
| --- | --- | --- |
| **Day 1 on disk** | Copies into `books/<slug>/` immediately | **No folder in `books/` yet.** Metadata + tracks stored in SQLite; cover thumbnail cached in `cache/covers/` |
| **Reading EPUB** | Uses `books/<slug>/original.epub` + `xhtml/` | OPDS/Kobo streams `source_epub_path` directly. Opening Web Reader / Prep / Render / Align **lazily extracts** `xhtml/`, `segments.json`, `script/` into `books/<slug>/` without duplicating `original.epub` |
| **Listening to Audio** | Streams `books/<slug>/out/audio/*.m4a` | Streams external tracks directly via HTTP Range 206 + `[clip_start_ms, clip_end_ms]` offsets (lazy-transcodes `.wma` into `cache/transcode/`) |
| **Forced Alignment** | Aligns and writes `alignment.json` | Runs streaming CTC directly against external tracks; writes **zero-copy `alignment.json` v2** (~150 KB) referencing original track offsets |
| **Delete in UI** | Deletes `books/<slug>/` + DB rows | **Hides** from Varrovox (`hidden = 1`) or **resets Varrovox sidecar state**—never deletes source files |

---

## 3. Configuration & Admin Management (Env Vars + UI)

### 3.1 Environment Variables (Declarative Seeding for Docker Compose)

Added to `server/internal/config/config.go` (preserving `VARROVOX_*` / legacy `E2A_*` fallback):

| Variable | Default | Purpose |
| --- | --- | --- |
| `VARROVOX_LIBRARY_EBOOK_DIRS` | `""` | Comma- or path-list-separated ebook roots (e.g. `/media/books`) |
| `VARROVOX_LIBRARY_AUDIOBOOK_DIRS` | `""` | Comma- or path-list-separated audiobook roots (e.g. `/media/audiobooks`) |
| `VARROVOX_LIBRARY_DIRS` | `""` | Mixed ebook+audiobook roots (Audiobookshelf / Storyteller style) |
| `VARROVOX_MEDIA_ROOT` | `""` | Optional parent directory confining the Admin UI folder browser (e.g. `/media`) |
| `VARROVOX_LIBRARY_SCAN_INTERVAL` | `15m` | Background incremental rescan cadence (`0` = startup + manual only) |
| `VARROVOX_AUTO_PUBLISH_M4B` | `false` | Auto-package & publish `.m4b` when a full TTS / Full-Cast book render completes |
| `VARROVOX_TRANSCODE_CACHE_MAX_GB` | `5` | LRU size cap for `cache/transcode/` (non-native codecs like `.wma`) |

Existing `VARROVOX_EXPORT_M4B_DIR`, `VARROVOX_EXPORT_READALOUD_DIR`, and `VARROVOX_WATCH_DIR` continue working unchanged.

Example Docker Compose drop-in (`compose.yaml`):
```yaml
volumes:
  - /path/to/books:/media/books:ro
  - /path/to/audiobooks:/media/audiobooks:rw   # or :ro if using a separate export folder
  - ./data:/data
environment:
  VARROVOX_LIBRARY_EBOOK_DIRS: "/media/books"
  VARROVOX_LIBRARY_AUDIOBOOK_DIRS: "/media/audiobooks"
  VARROVOX_MEDIA_ROOT: "/media"
  VARROVOX_AUTO_PUBLISH_M4B: "true"
```

### 3.2 Reconciling Env Roots & Admin UI Roots
- On startup, env-declared roots are upserted into `library_roots` with `from_env = 1` (never duplicating paths; removing an env var marks the env root disabled/removed only when the root is online).
- Admins can add, remove, disable, configure folder exclusions (`exclude_globs`), toggle `publish_target` (only allowed when write-probe succeeds), and trigger **Rescan Now** from the **Libraries** admin drawer in the Web UI.
- **Mount-Health / NAS-Offline Guard:** Before pruning any missing book for a root, the scanner verifies that the root directory itself `os.Stat`s as a directory and is non-empty if it previously contained books (or contains a non-empty entry). If a root disappears (e.g., unmounted ZFS/NFS/USB volume), the scanner marks `library_roots.status = 'offline'`, emits an admin warning banner, and **preserves all books, progress, highlights, and alignments** until the mount returns.

---

## 4. SQLite Schema Extensions (`server/internal/db/`)

All migrations stay idempotent in `db.Open()`.

```sql
-- Configured external library roots (from env vars and/or Admin UI)
CREATE TABLE IF NOT EXISTS library_roots (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    path TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL,                        -- 'ebooks' | 'audiobooks' | 'mixed'
    from_env INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    writable INTEGER NOT NULL DEFAULT 0,       -- probed on startup/scan
    publish_target INTEGER NOT NULL DEFAULT 0, -- at most one active M4B publish root
    exclude_globs_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'idle',       -- 'idle' | 'scanning' | 'ok' | 'offline' | 'error'
    last_error TEXT NOT NULL DEFAULT '',
    last_scan_at TEXT NOT NULL DEFAULT '',
    last_scan_summary_json TEXT NOT NULL DEFAULT '{}'
);

-- External source bindings attached to a canonical book_slug (0..1 epub + 0..1 audiobook)
CREATE TABLE IF NOT EXISTS book_sources (
    id TEXT PRIMARY KEY,
    book_slug TEXT NOT NULL,
    root_id TEXT NOT NULL,
    media_kind TEXT NOT NULL,                  -- 'epub' | 'audiobook'
    source_path TEXT NOT NULL UNIQUE,          -- file path (epub/single m4b) or dir path (multi-file audio)
    fast_fingerprint TEXT NOT NULL DEFAULT '', -- v1:<size>:<first64k>:<last64k> or dir-v1:...
    size_bytes INTEGER NOT NULL DEFAULT 0,
    mtime_ns INTEGER NOT NULL DEFAULT 0,
    manual_link INTEGER NOT NULL DEFAULT 0,    -- 1 if user explicitly linked
    missing INTEGER NOT NULL DEFAULT 0,
    scanned_at TEXT NOT NULL DEFAULT '',
    UNIQUE(book_slug, media_kind)
);
CREATE INDEX IF NOT EXISTS idx_book_sources_slug ON book_sources(book_slug);
CREATE INDEX IF NOT EXISTS idx_book_sources_root ON book_sources(root_id);
CREATE INDEX IF NOT EXISTS idx_book_sources_fp ON book_sources(fast_fingerprint);

-- Ordered external audio tracks for a book (0-copy playback & alignment source of truth)
CREATE TABLE IF NOT EXISTS book_audio_tracks (
    book_slug TEXT NOT NULL,
    track_id TEXT NOT NULL,                    -- deterministic safe ID: 't000', 't001', ...
    track_index INTEGER NOT NULL,
    source_path TEXT NOT NULL,
    ext TEXT NOT NULL,                         -- '.mp3', '.m4b', '.m4a', '.ogg', '.wma', ...
    codec TEXT NOT NULL DEFAULT '',
    sample_rate INTEGER NOT NULL DEFAULT 0,
    channels INTEGER NOT NULL DEFAULT 1,
    bit_rate INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    timeline_start_ms INTEGER NOT NULL DEFAULT 0,
    timeline_end_ms INTEGER NOT NULL DEFAULT 0,
    chapters_json TEXT NOT NULL DEFAULT '[]',  -- embedded M4B/MP3 chapters [{title, start_ms, end_ms}]
    fast_fingerprint TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL DEFAULT 0,
    mtime_ns INTEGER NOT NULL DEFAULT 0,
    needs_transcode INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (book_slug, track_id)
);
CREATE INDEX IF NOT EXISTS idx_audio_tracks_path ON book_audio_tracks(source_path);

-- Cross-library fuzzy match queue & persistent user Unlink/Dismiss memory
CREATE TABLE IF NOT EXISTS match_suggestions (
    id TEXT PRIMARY KEY,
    epub_slug TEXT NOT NULL,
    audio_slug TEXT NOT NULL,
    score REAL NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',    -- 'pending' | 'accepted' | 'rejected'
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(epub_slug, audio_slug)
);

-- Varrovox-generated M4B/Readaloud exports (prevents scanner feedback loops & clobbering)
CREATE TABLE IF NOT EXISTS published_exports (
    book_slug TEXT NOT NULL,
    format TEXT NOT NULL,                      -- 'm4b' | 'readaloud'
    dest_path TEXT NOT NULL,
    fast_fingerprint TEXT NOT NULL DEFAULT '',
    stale INTEGER NOT NULL DEFAULT 0,          -- 1 after pronunciation hot-fix until republished
    published_at TEXT NOT NULL,
    PRIMARY KEY (book_slug, format)
);
CREATE INDEX IF NOT EXISTS idx_published_exports_path ON published_exports(dest_path);
```

Additional idempotent columns on `books`:
- `series TEXT NOT NULL DEFAULT ''`
- `series_index REAL NOT NULL DEFAULT 0`
- `origin TEXT NOT NULL DEFAULT 'managed'` (`'managed'` | `'external'`)
- `epub_extracted INTEGER NOT NULL DEFAULT 1` (`0` for newly scanned external EPUBs until lazy extraction)
- `hidden INTEGER NOT NULL DEFAULT 0`
- `missing INTEGER NOT NULL DEFAULT 0`

**Critical `library.SyncAll()` update:** `PruneMissingBooks` must ONLY prune `origin = 'managed'` rows whose `books/<slug>/book.toml` disappeared. External books are pruned/marked-missing strictly by the library scanner (subject to the root-offline guard).

---

## 5. Pure-Go Scanner & Real-World Folder Heuristics (`server/internal/scanner/`)

Designed specifically around messy, real-world self-hosted media layouts (Calibre + Plex + LibriVox + multi-disc CD rips + flat series folders + mixed comics/PDFs):

### 5.1 Walking & Filtering
- Walk each enabled root with `filepath.WalkDir`.
- Skip hidden files/dirs (`.*`, `__MACOSX`), `.varrovoxignore` matches (checked per directory, inherited downward), and root `exclude_globs` (e.g. `! Art Bell`, `! Coast to Coast`, `Bob Kane`).
- Unsupported extensions (`.cbr`, `.cbz`, `.pdf`, `.mobi`, `.azw3`, `.avi`, `.gz`, `.sqlite`, `.zip`, `.txt`, `.m3u`, etc.) are silently counted for the scan summary (`skipped_by_ext`) rather than producing errors.
- Incremental skip: if a source's `(source_path, size_bytes, mtime_ns)` is unchanged in `book_sources` / `book_audio_tracks`, skip re-reading ZIPs and skip `ffprobe` completely.

### 5.2 EPUB Discovery & Calibre `metadata.opf` Enrichment
- Every `.epub` file is one book unit (unless inside a `mixed` root folder alongside audio files, in which case both form one paired unit).
- Pure-Go parser opens the `.epub` with `archive/zip`, parses `META-INF/container.xml` and the OPF XML (~1–3 ms/file; ~800 EPUBs in ~2 seconds, zero Python).
- **Calibre sidecar boost:** If `metadata.opf` exists in the same directory as the `.epub` (and only one `.epub` is in that directory), parse it to enrich `title`, `author`, `series` (`calibre:series`), `series_index` (`calibre:series_index`), `year`, `description`, `isbn`, and `tags` (`dc:subject` mapped optionally).
- **Cover caching:** Prefer adjacent `cover.jpg`/`cover.png` if present; otherwise extract the cover image entry from the EPUB zip, downscale to max `600px` wide JPEG, and store at `cache/covers/<fast_fingerprint>.jpg`.
- **KOReader compatibility:** Compute `epub_partial_md5` (reads only ~12 KB of sparse chunks, <0.5 ms) during scan so KoSync matches immediately even before lazy extraction!

### 5.3 Audiobook Discovery Heuristics
Audio extensions: `.m4b`, `.m4a`, `.mp3`, `.opus`, `.flac`, `.ogg`, `.oga`, `.wav`, `.aac`, `.wma`.

1. **Multi-disc collapse:** If a directory has no direct audio files (or only non-audio files) and its subdirectories containing audio all match `^(?:cd|disc|disk|part|vol(?:ume)?)\s*\d+$` (case-insensitive, e.g., `How to Be a Pirate/CD1..CD3/`), collapse those subdirectories upward into **one audiobook unit** ordered naturally (`CD1` → `CD2` → `CD3`).
2. **Multi-format deduplication inside a book folder (Internet Archive / LibriVox rule):**
   If a single book folder contains multiple audio formats (e.g. `ChildrensShortWorksVol002_librivox.m4b` + 10 `*.mp3` + 10 `*_64kb.mp3` + 10 `*.ogg`), select **one canonical format set** by preference order:
   - `.m4b` > `.m4a` > `.flac` > `.opus` > `.mp3` > `.ogg`/`.oga` > `.aac` > `.wav` > `.wma`
   - Within `.mp3`, if both `<stem>.mp3` and `<stem>_64kb.mp3` (or `<stem>_vbr.mp3`) exist, drop the lower-bitrate duplicate siblings.
   - Exception: if `.m4b` files and `.mp3` files have *different* book titles (e.g. loose mixed folder at root), do not collapse unrelated books.
3. **Multiple `.m4b` files in one directory (Series Folder vs. Multi-Part Book):**
   - Probe container tags on the `.m4b` files.
   - Group by normalized `(album, artist)` when `album` is non-empty:
     - Distinct `album` values (e.g. `A to Z Mysteries/` with 22 distinct titles) → **22 separate books** (each with `source_path` pointing to its `.m4b` file).
     - Identical `album` value (e.g. `story_mankind_0906/StoryOfMankindPart1..3.m4b` all tagged `album = "The Story of Mankind"`) → **1 multi-part book** (ordered by track/disc tag, then natural filename).
   - Fallback when `album` is empty: group files sharing a common stem with `Part \d+` / `Disc \d+` / `CD\d+` suffixes; otherwise treat each `.m4b` as an individual book.
4. **Provenance filter (loop prevention):**
   Before creating/updating an external audiobook, check every `.m4b`:
   - Matches `published_exports.dest_path`, OR
   - Has MP4 custom tag `varrovox_slug` matching an existing book in `books` (and `varrovox_source != 'imported'`).
   If matched, **skip** indexing it as a standalone external audiobook and record/refresh its `published_exports` link on that book. (If `varrovox_slug` points to a book that *doesn't* exist in this DB—e.g. a brand-new Varrovox instance pointed at a folder containing previously exported Varrovox M4Bs—index it normally so nothing disappears.)
5. **Fast metadata & chapter probing:**
   - Bounded worker pool (`min(8, runtime.NumCPU())`) running `ffprobe -v quiet -print_format json -show_format -show_streams -show_chapters` only on newly seen or modified files (reusing the exact tag/chapter/narrator heuristics already proven in `varrovox/audiobook.py`).
   - Extract embedded cover art (`-map 0:v:0 -frames:v 1`) or sidecar cover (`cover.*`, `folder.*`, `front.*`, `artwork.*`, `album.*`, `__ia_thumb.*` — explicitly ignoring `*_spectrogram.*` and `*_waveform.*`) into `cache/covers/<fast_fingerprint>.jpg`.
   - Flag `needs_transcode = 1` for `.wma` (and non-AAC/MP3/Opus/FLAC codecs).

### 5.4 Rename/Move Resilience & Slug Allocation
- **Move detection:** Within each scan pass, if a previously indexed `book_source` disappears and a newly discovered source has the exact same `fast_fingerprint` (size + first 64 KB + last 64 KB, matching `watch.go:fastFingerprintFile`), update `source_path` in place—preserving `book_slug`, progress, highlights, bookmarks, and alignment.
- **Slug stability:** Compute `base = book_slug(title)`. If unused, take `base`. If already taken by a book with a *different* normalized author, disambiguate with `base + "-" + slugify(authorSurname)` (and `-2`, `-3`, ... if still needed).

---

## 6. Cross-Library Auto-Matching (`server/internal/scanner/matcher.go`)

Runs after each scan pass over unmatched EPUB-only and Audiobook-only books.

### 6.1 Normalization & Scoring
Normalize titles by:
- Lowercasing, stripping diacritics/punctuation, removing trailing Calibre IDs `(\d+)`, format tags `(Unabridged)`, `(Abridged)`, `(Audiobook)`, edition suffixes (`New Classic Edition`, `Tenth Anniversary Edition`, `Deluxe Edition`), and common series suffixes/prefixes (`Book 1`, `Vol. 2`, `<Series Name>: `).
- Normalize authors by handling `Last, First`, initials (`C. S. Lewis` ↔ `C.S. Lewis`), honorifics (`Sir`, `Dr.`), and matching primary author surname + first token.

| Tier | Criteria | Action |
| --- | --- | --- |
| **Exact ID (1.00)** | Matching ISBN-13, ISBN-10, or ASIN | **Auto-merge** |
| **High Confidence (≥ 0.90)** | Normalized author match + normalized title match (or exact title after stripping series/edition tags) | **Auto-merge** into one book card |
| **Fuzzy Match (0.72–0.89)** | Same author + strong title token overlap (e.g. `Mistborn: The Final Empire` vs `The Final Empire - Mistborn Book 1`) OR abridged audio match | Insert into `match_suggestions` (`status = 'pending'`) for 1-click Confirm / Dismiss |
| **Below 0.72** | Insufficient similarity | Keep separate (still manually linkable) |

### 6.2 Guardrails
- **Box-set / Omnibus guard:** Never auto-merge if one side matches `box set | omnibus | collection | trilogy | complete series | books \d+-\d+` and the other does not (at most create a low-priority suggestion, or skip).
- **Abridged guard:** Never auto-merge an `(Abridged)` audiobook with an EPUB—surface as a suggestion with an `"Abridged"` badge.
- **Permanent Unlink memory:** Clicking **Unlink** (or **Dismiss**) marks `(epub_slug, audio_slug)` as `status = 'rejected'` in `match_suggestions`; future rescans never re-merge or re-suggest that pair.
- **No unsolicited GPU jobs:** Auto-merging combines the EPUB and Audiobook into one shelf item showing status **"Ready to Sync"** with a 1-click **Align Audiobook** button. Alignment runs only when triggered by an admin.

---

## 7. Zero-Copy Playback, Forced Alignment & Lazy Extraction

### 7.1 Backward-Compatible `alignment.json` v2

Extends v1 cleanly (existing v1 TTS / managed books remain 100% valid with zero migration):

```json
{
  "version": 2,
  "source": "external",
  "engine": "facebook/wav2vec2-base-960h",
  "narrator": "Simon Prebble",
  "sample_rate": 44100,
  "voice": "",
  "lang": "en",
  "speed": 1.0,
  "tracks": [
    {
      "id": "t000",
      "file": "t000.mp3",
      "codec": "mp3",
      "duration_ms": 40500000,
      "needs_transcode": false
    }
  ],
  "chapters": [
    {
      "index": 1,
      "title": "Chapter 1",
      "file": "01-chapter-1.md",
      "stem": "01-chapter-1",
      "audio": "tracks/t000.mp3",
      "duration_ms": 1831400,
      "match_pct": 98.4,
      "clips": [
        {
          "track_id": "t000",
          "track_file": "t000.mp3",
          "track_start_ms": 14200,
          "track_end_ms": 1845600,
          "chapter_offset_ms": 0
        }
      ],
      "segments": [
        {
          "id": "p002-s0001",
          "kind": "para",
          "start_ms": 0,
          "end_ms": 3420,
          "spine_index": 2,
          "spine_href": "OEBPS/ch01.xhtml"
        }
      ]
    }
  ]
}
```

Why this works for every case:
- **Chapter-relative coordinates everywhere:** Every `segment.start_ms`/`end_ms`, `progress.position_ms`, bookmark, and highlight stays `0..chapter.duration_ms`, keeping progress sync, KOReader/Kobo sync, and UI timers identical across TTS and external books.
- **Unaligned external audiobooks:** Generated dynamically by `GET /api/books/{slug}/alignment` straight from `book_audio_tracks` (no `alignment.json` file needed on disk!):
  - Single-file `.m4b` with 20 embedded chapters → 1 entry in `tracks`, 20 entries in `chapters` with 1 `clip` each (`track_start_ms`..`track_end_ms`).
  - Multi-file `.mp3` folder → N entries in `tracks`, N entries in `chapters` (`track_start_ms: 0`, `track_end_ms: duration_ms`).
- **Multi-track-spanning EPUB chapters:** When forced alignment discovers an EPUB chapter starts in `t002` and ends in `t003`, `clips` has 2 entries (`chapter_offset_ms: 0` on `t002`, `chapter_offset_ms: <len1>` on `t003`).
- **Tiny shared frontend helper (`web/src/lib/audioClips.ts`):**
  - `chapterTimeToClip(chapter, localMs) -> { trackFile, trackMs, clipEndMs }`
  - `trackTimeToChapterMs(chapter, trackFile, trackMs) -> localMs`
  - Both `AudioPlayer.svelte` and `EpubReader.svelte` keep the same `<audio>` element loaded when two consecutive chapters share the same `trackFile` (gapless chapter transitions with zero re-buffering!), and advance cleanly across clip boundaries when a chapter spans multiple tracks.
  - Preserves `SEEK_PREROLL_MS = 180` and `HIGHLIGHT_LEAD_MS = 60` (`AGENTS.md` invariant #3).

### 7.2 Direct Streaming & Lazy Transcode Cache (`server/internal/api/api.go`)
- `GET /api/books/{slug}/audio/{file}`:
  1. Validate `file` (`library.ValidateSlug`).
  2. If `books/<slug>/out/audio/{file}` exists → serve directly (existing behavior).
  3. Else look up `(slug, file)` in `book_audio_tracks`:
     - Resolve symlinks (`filepath.EvalSymlinks`) and verify the target path resides strictly inside an **enabled** `library_roots` directory (fail closed with `404` otherwise).
     - If `track.needs_transcode == true` OR client requests `?compat=aac` (used by `AudioPlayer`/`EpubReader` on Safari for `.ogg`/`.wma`):
       - Single-flight transcode via `ffmpeg` (`-c:a aac -b:a 64k|96k -movflags +faststart`) into `cache/transcode/<fast_fingerprint>.m4a` (atomic temp + rename, background LRU trim to `VARROVOX_TRANSCODE_CACHE_MAX_GB`).
       - Serve cached `.m4a` via `http.ServeContent` (Range 206).
     - Otherwise stream the original external file directly via `http.ServeContent` (native Range 206, zero bytes copied).

### 7.3 Zero-Copy Forced Alignment (`varrovox/align.py`) & On-Demand Readaloud Export
- Add `zero_copy: bool = True` option to `align_book()` / `pair_and_align()` (passed by Go when aligning external library tracks):
  - Runs the existing streaming Wav2Vec2 CTC pipeline (`iter_audio_16k_mono_window_batches`, ~20 MB RAM) directly against the external track paths.
  - Computes per-chapter `clips` from each chapter's `[win_start_ms, win_end_ms]` span over the global track timeline, **skipping `materialize_timeline_span_m4a` completely**.
  - Writes `alignment.json` v2 (`tracks` + per-chapter `clips` + sentence segments) into `books/<slug>/out/alignment.json`.
- **Readaloud EPUB3 export (`varrovox/readaloud.py`):** When `alignment.json` has `version == 2` and `clips` (without pre-sliced `out/audio/*.m4a`), slice each chapter's clip span into a temporary `.m4a` via `materialize_timeline_span_m4a` while building the `.epub`, then delete temps immediately after closing the zip.

### 7.4 Lazy EPUB Extraction
- Add one central resolver `library.Service.ResolveOriginalEPUB(slug) (string, error)`:
  - Returns `books/<slug>/original.epub` if it exists.
  - Otherwise looks up `book_sources` (`media_kind = 'epub'`), checks `book.toml` `source_epub`, verifies symlink-resolved containment inside an enabled `library_roots` entry, and returns that path.
- Update `EnsureSegmentedEPUB` (`segmented.go`), `xpointer.go`, `opds.go`, `kobo.go`, `api.go` (`serveOriginalEPUB`, `handleDownloadExport`), and `varrovox/book.py` to use this resolver.
- Update `varrovox/epub.py` `extract(..., copy_epub: bool = True)`: when `copy_epub=False`, skip copying `original.epub` and write `source_epub = "<abs_path>"` in `book.toml`.
- Add `POST /api/books/{slug}/prepare` (idempotent, high-priority): if `epub_extracted == 0`, enqueues a priority `extract` (`copy_epub: false`) and returns the job (or `200 { ready: true }` if already extracted).
  - `EpubReader.svelte`, `PrepStudio.svelte`, `handleStartRender`, and `handleStartAlign` call/ensure preparation transparently (~1–2s wait the first time an external EPUB is opened; instant thereafter).
  - OPDS and Kobo downloads work on Day 1 without requiring extraction at all.

### 7.5 Offline PWA Downloads (`web/src/lib/offline.svelte.ts`)
- Deduplicate audio fetches by unique `track_file` from `alignment.tracks` (so a 20-chapter single `.m4b` downloads **once**, not 20 times).
- Add an optional `GET /api/books/{slug}/audio/chapter/{idx}.m4a` lossless-slice endpoint for mobile offline downloads when a single source track exceeds 250 MB (e.g. a 45-hour 1.2 GB audiobook) so users can still download individual chapters offline within browser IndexedDB quotas.

---

## 8. Safe Opt-In Publishing of Generated M4Bs Back to the Library

### 8.1 Target Selection (Supports Both `:rw` Root and `:ro` + Separate Folder)
Resolution order for M4B publish destination:
1. Active `library_roots` row with `publish_target = 1` AND `writable = 1` (e.g. `/media/audiobooks` mounted `:rw`).
2. Else `VARROVOX_EXPORT_M4B_DIR` (e.g. `/media/audiobooks-varrovox`, allowing `/media/audiobooks` to stay `:ro` while Plex/ABS scans both).
3. Else local-only (`books/<slug>/out/m4b/`).

**Calibre rule:** Readaloud `.epub` exports NEVER write into an external ebook root (Calibre tracks files in `metadata.db`); they only write to `books/<slug>/out/readaloud/` and optional `VARROVOX_EXPORT_READALOUD_DIR`.

### 8.2 Provenance Metadata, Atomic Write & Non-Clobber Rules
- `varrovox/package.py` stamps custom MP4 atoms via ffmpeg (`-movflags use_metadata_tags`):
  - `varrovox_slug=<slug>`
  - `varrovox_source=<tts|qwen3_cast|aligned>`
  - `varrovox_version=1`
- Target path: `<PublishDir>/<Author>/<Title (Year)>/<Title>.m4b` (or `<Title>.m4b` when `year == 0`).
- **Non-clobber check before writing:**
  - If target path does not exist → write to `<dir>/.varrovox-<rand>.tmp.m4b` and atomically `os.Rename` into place.
  - If target path exists AND (matches `published_exports.dest_path` for this `slug` OR ffprobe shows `varrovox_slug == slug`) → safe atomic replacement!
  - If target path exists AND belongs to a non-Varrovox / human audiobook (or another slug) → never overwrite! Disambiguate cleanly to `<Title> (Varrovox - <VoiceName>).m4b` (or `<Title> (Varrovox Full Cast).m4b`).
- **Zero double-copy:** When a publish target is active, write the `.m4b` directly to the publish target (skipping a second copy in `books/<slug>/out/m4b/`). Record `(slug, 'm4b', dest_path, fast_fingerprint, stale=0)` in `published_exports`. `GET /api/books/{slug}/exports/m4b` serves directly from `published_exports.dest_path` (verifying containment inside the publish root) or falls back to `books/<slug>/out/m4b/`.

### 8.3 When Publishing Triggers
- **Full render completion:** When `VARROVOX_AUTO_PUBLISH_M4B=true` (or enabled in Admin Settings) and a render job completes **all enabled chapters** (`rendered == total`) on a TTS or Full-Cast book, automatically enqueue `package` (`m4b: true, readaloud: false, publish: true`). Partial/chapter-first renders never publish half-finished books to Plex/ABS.
- **Pronunciation hot-fixes:** When `POST /api/books/{slug}/hotfix` updates a chapter on an already-published book, set `published_exports.stale = 1` and start/reset a 2-minute debounce timer; once quiet (or on explicit "Republish M4B" click), atomically replace the published `.m4b` so Plex/ABS gets the fixed pronunciation without churning on rapid edits.

---

## 9. HTTP API Additions

Admin-only unless noted:

| Method & Path | Purpose |
| --- | --- |
| `GET /api/libraries` | List configured `library_roots`, mount/write status, last scan summary, and auto-publish settings |
| `POST /api/libraries` | Add a library root (`path`, `kind`, `name`, `exclude_globs`, `publish_target`) |
| `PATCH /api/libraries/{id}` | Update name, enabled, `exclude_globs`, or `publish_target` |
| `DELETE /api/libraries/{id}` | Remove a UI-added root (never touches files on disk) |
| `POST /api/libraries/scan` | Trigger incremental scan across all enabled roots (or `{ root_id }`); publishes live SSE `library_scan_progress` & `library_updated` |
| `GET /api/libraries/browse?path=...` | Directory listing for Admin UI folder picker (confined to `VARROVOX_MEDIA_ROOT` if set) |
| `GET /api/libraries/matches` | List pending cross-library `match_suggestions` |
| `POST /api/libraries/matches/{id}/accept` | Merge suggested EPUB + Audiobook into one book |
| `POST /api/libraries/matches/{id}/dismiss` | Permanently reject suggestion (`status = 'rejected'`) |
| `POST /api/books/{slug}/link` | Manually link an audiobook slug onto an EPUB book (or vice versa) |
| `POST /api/books/{slug}/unlink` | Split a paired external book back into separate entries + record rejection |
| `POST /api/books/{slug}/prepare` | Trigger/check lazy EPUB extraction for an external EPUB (authenticated user with book access) |
| `POST /api/books/{slug}/hide` / `unhide` | Non-destructively hide/restore an external book |
| `GET /api/books/{slug}/audio/chapter/{idx}.m4a` | Optional on-demand lossless chapter slice for offline mobile download of huge single-file audiobooks |

---

## 10. UI & Large-Library Scale (~1,000+ Books)

1. **`Bookshelf.svelte` upgrades:**
   - **Format/Status filter pills:** `All` · `Synced` · `Ready to Sync` (paired EPUB + unaligned audio) · `Ebooks` · `Audiobooks` · `AI-Generated`
   - **Author / Series browsing:** Show series badge (`The Stormlight Archive #1`), sort/group by Series or Author, and click an author/series pill to filter.
   - **Fast rendering for 1,000+ books:** Client-side windowed pagination (render initial 60 cards + IntersectionObserver "load more") + `loading="lazy"` on cached cover thumbnails so initial paint stays instant on mobile.
2. **`BookDetail.svelte` upgrades:**
   - Show source provenance badge (e.g. `External EPUB`, `External Audiobook`, `Synced (Zero-Copy)`, `Published to Plex/ABS M4B`, `Stale M4B — Republish`).
   - Show pending **Suggested Match** card with 1-click **Link & Sync** / **Dismiss** and **Unlink** action in Settings.
   - Replace destructive "Delete Book" on external books with **Hide from Varrovox** and **Reset Varrovox Data** (explicitly stating source files on disk will not be touched).
3. **`LibrariesDrawer.svelte` (Admin):**
   - Manage mounted roots, see writable/offline badges, toggle **Auto-publish generated M4Bs** target, edit ignored folders, trigger **Rescan**, review **Suggested Matches**, and restore **Hidden Books**.

---

## 11. Phased Implementation Plan

### Phase A — External Roots, Pure-Go Scanner, Zero-Copy Playback & Lazy Extract
- DB schema migrations (`library_roots`, `book_sources`, `book_audio_tracks`, `books` columns) + safe `SyncAll()` (don't prune external books).
- Config env vars (`VARROVOX_LIBRARY_EBOOK_DIRS`, `VARROVOX_LIBRARY_AUDIOBOOK_DIRS`, `VARROVOX_LIBRARY_DIRS`, `VARROVOX_MEDIA_ROOT`, `VARROVOX_LIBRARY_SCAN_INTERVAL`).
- `server/internal/scanner`: walker, `.varrovoxignore`, Calibre `metadata.opf` + EPUB OPF parser, audiobook heuristics (multi-disc collapse, multi-format dedup, multi-`.m4b` album grouping, spectrogram cover filter, move detection, root-offline guard), cached cover thumbnails.
- `ResolveOriginalEPUB` across `segmented.go`, `xpointer.go`, `opds.go`, `kobo.go`, `api.go`, `book.py`; `--no-copy-epub` in `epub.py`; `POST /api/books/{slug}/prepare` lazy extraction.
- `alignment.json` v2 generation for unaligned external books, symlink-checked direct streaming in `handleServeAudio` + single-flight LRU `.wma`/compat transcode cache, and `audioClips.ts` clip-offset playback in `AudioPlayer.svelte`.

### Phase B — Cross-Library Auto-Matching & Zero-Copy Forced Alignment
- `server/internal/scanner/matcher.go`: ISBN + normalized `(author, title)` scoring, box-set/abridged guardrails, auto-merge + `match_suggestions` queue, manual Link/Unlink API + UI.
- `--zero-copy` mode in `varrovox/align.py` writing `alignment.json` v2 `tracks` + `clips` with zero audio slicing; clip-offset playback in `EpubReader.svelte`; deduplicated track downloads in `offline.svelte.ts`; on-demand clip slicing in `varrovox/readaloud.py`.

### Phase C — Safe M4B Auto-Publishing & Large-Library Admin UX
- Provenance tags (`varrovox_slug`, `varrovox_source`) in `varrovox/package.py`, `published_exports` table, non-clobber atomic writer, zero double-copy publishing, scanner provenance loop filter, full-render auto-publish + hot-fix debounced republish.
- `LibrariesDrawer.svelte` (root CRUD, folder browser, scan progress via SSE, exclusions, match queue, hidden books).
- `Bookshelf.svelte` scale polish (status/format filter pills, Series/Author filtering, windowed grid rendering).

---

## 12. Verification Strategy

- **Unit & Integration Tests (Go, sandbox-safe with `go test -race ./...`):**
  - Scanner fixture suite mirroring real homeserver layouts: Calibre `Author/Title (id)/metadata.opf`, loose root EPUBs, multi-disc `CD1..CD3/`, LibriVox multi-format folder (`.m4b` + `.mp3` + `*_64kb.mp3` + `.ogg` + `*_spectrogram.png`), flat series folder (`22 distinct .m4b` vs `3-part .m4b`), comics/PDFs skipped, `.varrovoxignore`, folder rename/move fingerprint preservation, NAS root-offline no-prune guard.
  - Matcher suite: exact ISBN, `1984 (377)` ↔ `1984 (Unabridged)`, `Mistborn: The Final Empire` ↔ `The Final Empire - Mistborn Book 1`, box-set non-merge, abridged suggestion-only, permanent unlink memory.
  - Security tests: symlink escape outside enabled root rejected (`404`), invalid `track_id` rejected, non-admin blocked from `/api/libraries*`, CSP header invariant preserved (`hardening_test.go`).
  - Publish loop & clobber tests: Varrovox-tagged `.m4b` ignored by scanner on rescan; existing non-Varrovox `.m4b` disambiguated instead of overwritten; hot-fix atomically replaces Varrovox-owned `.m4b`.
- **Python Tests:**
  - `extract(..., copy_epub=False)` + `Book.load()` resolving `source_epub`.
  - `align.py` zero-copy mode producing valid `alignment.json` v2 `tracks` + `clips` (including chapter spanning 2 tracks) without writing `out/audio/*.m4a`.
  - `readaloud.py` exporting valid SMIL EPUB3 from zero-copy `alignment.json` v2.
  - `package.py` embedding `varrovox_slug` / `varrovox_source` metadata atoms verifiable via `ffprobe`.
- **Frontend Tests (`npm --prefix web run check` + Vitest):**
  - `audioClips.test.ts`: chapter↔track offset mapping across single-track chapters, multi-track-spanning chapters, and gapless boundary transitions.
  - `offlineDb` / `offline.svelte.ts`: deduplicating multi-chapter single-file `.m4b` downloads.
- **Real-World Dogfood Verification:**
  - Dry-run scan against read-only external `/media/books:ro` and `/media/audiobooks:ro` libraries, verifying scan time, match accuracy across diverse series/LibriVox layouts, zero disk duplication, and live zero-copy aligned playback of a matched book.
