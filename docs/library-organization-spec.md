# Library Organization Spec: Series, Collections & Authors

> **Status:** Active implementation spec  
> **Primary goal:** Turn large, real-world, messy ebook & audiobook libraries (1,000+ books across Calibre, Plex, Audiobookshelf, LibriVox, multi-author series, and lecture catalogs) into a clean, browsable, Plex/Audiobookshelf-grade shelf—**both visually and under the covers**—without ever moving or modifying user-owned external files on disk.

---

## 1. Guiding Principles & Domain Model

Instead of recursive series trees or overloading `books.tags` for everything, Varrovox separates library organization into **four distinct primitives**:

| Primitive | Purpose | Rules & Examples |
| --- | --- | --- |
| **Series** | Canonical **ordered** sequence (`#1`, `#2`, `#2.5`, …). Supports multi-author series and books belonging to >1 series, with one **primary series** used to collapse on the shelf. | *The Horus Heresy* (#1–54 across 18+ authors), *The Wheel of Time* (#1–14), *Mistborn* (#1–7), *Hardy Boys* (#1–142), *A to Z Mysteries*, *Magic Tree House*. |
| **Collections** | Curated or catalog groupings that can hold **Books AND/OR entire Series**, with an optional **`collapse_on_shelf`** switch (Plex Collections style). | **Universes:** *Warhammer 40,000* (*Horus Heresy* + *Siege of Terra* + standalones), *Cosmere* (*Mistborn* + *Stormlight Archive* + *Elantris*).<br>**Catalogs (collapsed):** *The Teaching Company / Great Courses* (274 courses → 1 shelf card).<br>**Playlists (uncollapsed):** *Up Next*, *Favorites*, *Road Trip* (shared or per-user). |
| **Authors** | Normalized, **multi-author-aware** entities (not raw `GROUP BY books.author` strings). | *Robert Jordan* lists all 15 books including the 3 co-authored with *Brandon Sanderson*; *Brown, Dan* ↔ *Dan Brown* and *J.K. Rowling* ↔ *J. K. Rowling* unify automatically. |
| **Access Shelves (`tags`)** | Existing household permission boundaries (`users.allowed_tags`: `kids`, `family`). | Remains clean & backward-compatible for multi-user auth, OPDS, and Kobo—enhanced with 1-click **"Apply shelf tag to Series / Collection"**. |

### Non-Negotiable Invariants
1. **External files remain read-only:** Organization lives in SQLite (and `book.toml` only when a sidecar already exists). Varrovox never renames/moves external files and never creates 1,000+ empty `books/<slug>/` sidecar folders just to store edited metadata.
2. **Manual edits are sacred:** Every field edited by an admin in the UI is recorded in `books.locked_fields_json` so rescans never overwrite or resurrect cleared metadata.
3. **Strict multi-user isolation:** Every Series, Collection, Author, and OPDS endpoint filters through `user.CanAccessTags(book.Tags)`. Restricted family users never see counts, titles, or collections referencing books outside their permitted shelves.
4. **Offline resilience:** Collapsing series and browsing `Library`, `Series`, and `Authors` still degrade gracefully offline using cached `BookSummary` snapshots.
5. **CSP & path safety:** Preserve `script-src 'self'` and `ValidateSlug` / `IsPathInsideDir` invariants everywhere.

---

## 2. SQLite Schema (`server/internal/db/organize.go`)

All tables and column additions migrate idempotently in `db.Open()`:

```sql
-- Canonical Series entities
CREATE TABLE IF NOT EXISTS series (
    id TEXT PRIMARY KEY,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL DEFAULT '',
    norm_key TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    cover_path TEXT NOT NULL DEFAULT '',
    auto_created INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_series_sort ON series(sort_name COLLATE NOCASE);

-- Many-to-many ordered book <-> series links (books.series / series_index stay synced to primary)
CREATE TABLE IF NOT EXISTS book_series (
    book_slug TEXT NOT NULL,
    series_id TEXT NOT NULL,
    sequence REAL NOT NULL DEFAULT 0,
    sequence_label TEXT NOT NULL DEFAULT '',
    is_primary INTEGER NOT NULL DEFAULT 1,
    source TEXT NOT NULL DEFAULT 'scan',      -- 'scan' | 'manual'
    PRIMARY KEY (book_slug, series_id)
);
CREATE INDEX IF NOT EXISTS idx_book_series_series ON book_series(series_id, sequence);

-- Shared or personal Collections (can contain Books and/or entire Series)
CREATE TABLE IF NOT EXISTS collections (
    id TEXT PRIMARY KEY,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    cover_path TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'manual',      -- 'manual' | 'universe' | 'catalog'
    collapse_on_shelf INTEGER NOT NULL DEFAULT 0,
    owner_user_id TEXT NOT NULL DEFAULT '',   -- '' = shared library collection; else personal user collection
    auto_created INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collections_owner ON collections(owner_user_id, sort_name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS collection_items (
    collection_id TEXT NOT NULL,
    item_type TEXT NOT NULL,                  -- 'book' | 'series'
    item_id TEXT NOT NULL,                    -- book_slug (when 'book') or series_id (when 'series')
    position INTEGER NOT NULL DEFAULT 0,
    added_at TEXT NOT NULL,
    PRIMARY KEY (collection_id, item_type, item_id)
);
CREATE INDEX IF NOT EXISTS idx_collection_items_target ON collection_items(item_type, item_id);

-- Normalized Author entities
CREATE TABLE IF NOT EXISTS authors (
    id TEXT PRIMARY KEY,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL DEFAULT '',
    norm_key TEXT NOT NULL UNIQUE,
    bio TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_authors_sort ON authors(sort_name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS book_authors (
    book_slug TEXT NOT NULL,
    author_id TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'author',      -- 'author' | 'translator' | 'editor'
    position INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (book_slug, author_id, role)
);
CREATE INDEX IF NOT EXISTS idx_book_authors_author ON book_authors(author_id);
```

Additional column on `books`:
- `locked_fields_json TEXT NOT NULL DEFAULT '[]'` — fields manually edited by an admin (`title`, `subtitle`, `author`, `series`, `narrator`, `year`, `genre`, `description`, `tags`).

**Denormalized projection:** `books.series`, `books.series_index`, and `books.author` stay continuously synchronized with each book's primary `book_series` entry and ordered `book_authors` (`role='author'`), so existing search, sorting, Kobo/KoSync, offline snapshots, and tests remain fast and 100% compatible.

---

## 3. Mess-Resilient Scanner & Metadata Heuristics (`server/internal/scanner/`)

### Stage 1 — Per-Book Extraction (Go Scanner + Python Extract/Import)
1. **Audio tags (`audio_probe.go` & `audiobook.py`):**
   - Extract `series` / `series_name` / `mvnm` / `movementname` / `grouping` and `series-part` / `series_index` / `mvin` / `movement` / `part`.
2. **EPUB / Calibre OPF (`epub_meta.go` & `epub.py`):**
   - Extract `calibre:series` / `calibre:series_index` and EPUB3 `belongs-to-collection` / `group-position` in both Go external scans and Python managed extracts.
3. **Title & Filename Pattern Parser (`organize_heuristics.go`):**
   - Recognizes:
     - `Title: Book Seven of The Wheel of Time` (English words `One`–`Twenty`, Roman numerals `I`–`XX`, and digits)
     - `Titandeath: The Horus Heresy, Book 53` / `The Final Empire: Mistborn Book 1` / `Title (Series, Book 1)`
     - `Magic Tree House 1 - Dinosaurs Before Dark` / `04. The Flight of the Eisenstein`
   - Strips redundant leading numbering (`04. `) from clean display title once captured in `series_index`.
4. **Author & Narrator Hygiene:**
   - Splits co-authors (`Robert Jordan, Brandon Sanderson`, `Neil Gaiman & Terry Pratchett`, `;`-separated lists) while flipping single `Last, First` (`Brown, Dan` → `Dan Brown`), normalizing initials (`J.K.` → `J. K.`), extracting `- translator` / `(translator)` into `role='translator'`, and stripping folder noise (`Audiobooks`, `Books`, `~ReleaseGroup~`).
   - Detects `"<Title> by <Author>"` when `artist` is generic/narrator/publisher.

### Stage 2 — Sibling-Folder Context Pass (`ApplyFolderHeuristics`)
Runs after each root scan (and on-demand via `POST /api/libraries/scan { "reorganize": true }`) across all unlocked books grouped by their parent directory on disk:

1. **Numbered Series Folder Detection** (e.g. `Warhammer 40k The Horus Heresy - complete/01. Horus Rising` … `54. The Buried Dagger`):
   - Trigger: ≥3 sibling books under one parent directory with numeric folder/filename prefixes (or ≥2 numbered siblings with distinct authors).
   - Action: Derive clean Series name from parent folder (stripping `- complete`, `Complete Series`, `Audiobooks`, `Books`, `~...~`, and preferring a cleaner shared series substring found in child tags/titles such as `"The Horus Heresy"` when present). Assign `series` + `series_index`, strip leading `"NN. "` from titles, and remove the series name if it polluted `author`.
2. **Broken / Identical Tag Override** (e.g. `Magic Tree House Books/Magic Tree House 1 - Dinosaurs Before Dark` where ID3 tags all say `album="Magic Tree House"` or `Disc_111505_1`):
   - Trigger: ≥3 distinct sibling subfolders whose scanned titles collide identically or look like disc/track placeholders (`Disc_*`, `Track*`) while folder names are distinct.
   - Action: Parse each child's folder name for `(series, series_index, title)` and recover clean titles + sequence numbers.
3. **Shared-Prefix Flat Multi-Book Folder** (e.g. `A to Z Mysteries/A-Z Mysteries - The Absent Author.m4b` …):
   - Trigger: ≥3 books in the same folder whose titles/filenames share `<Prefix> - <Title>`.
   - Action: Extract `<Prefix>` (or cleaned folder name) as `Series`, strip `<Prefix> - ` from `Title`, and assign natural/alphabetical `series_index` if unnumbered.
4. **Sibling Author/Narrator Disambiguation** (e.g. `James Swallow/Jonathan Keeble` or `Wolfsbane by Guy Haley` with `artist=Jonathan Keeble`):
   - Collect names appearing as `narrator` across ≥2 siblings; split `<Author>/<KnownNarrator>` into `author` + `narrator`, and recover `<Title> by <RealAuthor>` when `author` matches a sibling narrator.
5. **Large Publisher / Course Catalog Collection** (e.g. `The Teaching Company~Burnedheal~/` with 274 unnumbered courses):
   - Trigger: Non-series parent folder containing ≥15 unnumbered books matching publisher/course folder patterns (`Teaching Company`, `Great Courses`, `Lectures`, `Courses`) or ≥30 unnumbered books with uniform publisher/generic author.
   - Action: Auto-create a `catalog` Collection with `collapse_on_shelf = true` so those 274 courses collapse to 1 card on the main Library shelf.

### M4B Export & Publishing Parity (`package.py`, `publish.go`)
- Write `series`, `series-part`, `mvnm`, `mvin` MP4 tags when packaging `.m4b` files.
- When publishing an M4B for a book with a primary series, organize cleanly under `<PublishDir>/<Author>/<Series>/<NN - Title>/<Title>.m4b` (preserving existing non-clobber & provenance checks).

---

## 4. HTTP API Surface (`server/internal/api/organize.go`)

### Read Endpoints (all authenticated users; filtered by `user.CanAccessTags`)
- `GET /api/series` — List visible `SeriesSummary[]` with book counts, read counts, total duration, sample covers, next unread book, and author preview.
- `GET /api/series/{slug}` — `SeriesDetail` (series metadata, ordered visible books with user progress, next-up recommendation, member collections).
- `GET /api/collections` — List visible shared collections + current user's personal collections (`CollectionSummary[]`).
- `GET /api/collections/{slug}` — `CollectionDetail` (collection metadata, member `SeriesSummary[]` and standalone `BookSummary[]`).
- `GET /api/authors` — List visible normalized `AuthorSummary[]` with book count, series list, read count, and sample covers.
- `GET /api/authors/{slug}` — `AuthorDetail` (author metadata, grouped `SeriesSummary[]` + standalone `BookSummary[]`).
- `GET /api/books/{slug}` — Extended `BookDetail` includes `series_memberships`, `authors`, `collections`, `locked_fields`, and `series_nav` (`prev_book`, `next_book`, `position`, `total`).

### Admin & User Write Endpoints
- **Series (admin):**
  - `POST /api/series`, `PATCH /api/series/{slug}`, `DELETE /api/series/{slug}`
  - `POST /api/series/{slug}/merge` (`{ source_slug }`) — merge duplicate series cleanly
  - `PUT /api/series/{slug}/books` — set/reorder/renumber member books (`[{ book_slug, sequence, sequence_label }]`)
  - `POST /api/series/{slug}/tags` — bulk apply/remove access shelf tags across all books in the series
- **Collections (admin for shared; any authenticated user for their own personal collections):**
  - `POST /api/collections`, `PATCH /api/collections/{slug}`, `DELETE /api/collections/{slug}`
  - `POST /api/collections/{slug}/items` (`{ books?: string[], series?: string[] }`)
  - `DELETE /api/collections/{slug}/items` (`{ books?: string[], series?: string[] }`)
  - `POST /api/collections/{slug}/tags` (admin only) — bulk apply/remove access shelf tags across all books in the collection
- **Authors (admin):**
  - `PATCH /api/authors/{slug}` — rename author (updates all linked books & locks author)
  - `POST /api/authors/{slug}/merge` (`{ source_slug }`) — merge duplicate author entities
  - `POST /api/authors/{slug}/swap-narrator` — move mis-tagged narrator out of Author into Narrator and optionally assign a new Author
- **Bulk Organize & Cleanup (admin):**
  - `POST /api/books/bulk` — apply series (with optional auto-numbering), collection membership, author/narrator edits, or shelf tags to multiple selected `slugs[]` in one transaction
  - `PATCH /api/books/{slug}/config` — extended with `series_index`, `clear_series`, `authors`, `unlock_fields`, and `collections`
  - `GET /api/libraries/cleanup` — returns detected cleanup suggestions (duplicate series, duplicate authors, narrator-as-author candidates, large uncollapsed catalog folders)
  - `POST /api/libraries/reorganize` — runs the non-destructive Stage 2 heuristic pass across unlocked external books

### OPDS 1.2 Navigation Feeds (`server/internal/api/opds.go`)
- `GET /opds/{token}` — Root navigation catalog (`All Books`, `Series`, `Authors`, `Collections`, plus backward-compatible `?q=` search and direct acquisition fallback if `?all=1`)
- `GET /opds/{token}/all`, `/series`, `/series/{slug}`, `/authors`, `/authors/{slug}`, `/collections`, `/collections/{slug}`

---

## 5. Visual UX (`web/src/components/`)

1. **Unified Library Tabs (`Bookshelf.svelte`):**
   - Clean segmented tabs: **`Library`** · **`Series`** · **`Authors`** · **`Collections`** (persisted in URL hash `#/`, `#/series`, `#/authors`, `#/collections`).
   - **`Collapse series` toggle** on the `Library` tab (default **ON**, persisted in `localStorage`), plus automatic collapsing of Collections with `collapse_on_shelf = true`.
   - **Stacked-cover cards** for collapsed Series & Collections: layered edge silhouette + cover collage, `N books` pill, progress bar, `"Next: #5 Fulgrim"`, and distinct visual hierarchy vs single books.
   - **Flat search bypass:** Typing in search surfaces matching Series, Collections, Authors, and individual Books directly.
   - **Continue Reading + "Up Next in Series":** Active in-progress books stay at top; if the user recently finished a book in a series and the next unread installment exists, show a sleek **"Up next in <Series>: #<N> <Title>"** card.
2. **Dedicated Detail Views:**
   - `SeriesDetail.svelte` (`#/series/<slug>`): Hero collage, series progress, Continue/Start CTA, ordered `#N` book grid/list, and Admin controls (Rename, Merge Series, Renumber/Reorder, Add Books, Add to Collection, Apply Shelf Tags).
   - `CollectionDetail.svelte` (`#/collections/<slug>`): Renders member Series as stacked cards alongside standalone Books, `Collapse on Library shelf` toggle, Add Books/Series modal, and Bulk Shelf Tags.
   - `AuthorDetail.svelte` (`#/authors/<slug>`): Grouped by Series + Standalone Books, plus Admin Rename / Merge Author / Swap to Narrator tools.
3. **Upgraded `BookDetail.svelte`:**
   - Hero series & collection pills (`The Horus Heresy · Book 1 of 54`), **← Prev / Next in series →** bar.
   - Full **Metadata & Organization** section in Settings for **all** book types (TTS, imported, external): Title, Author, Narrator, Series (autocomplete + create), Book `#`, Collections picker, Shelf Tags, and Reset Overrides.
4. **Multi-Select Bulk Organize & Cleanup Suggestions:**
   - `Select` toggle on `Bookshelf.svelte` with floating bottom action bar (`Set Series` with auto-numbering preview, `Add to Collection`, `Edit Author`, `Set Shelf Tags`).
   - Cleanup Suggestions section in `LibrariesDrawer.svelte` for 1-click duplicate Series/Author merges and catalog Collection creation.
