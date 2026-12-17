---
name: varrovox
description: Manage a Varrovox EPUB & synced audiobook library via the `vv` CLI — organize books, series, collections, and authors, triage external library matches, fix pronunciations and lexicons, and trigger Kokoro TTS audio generation or forced alignment.
---

# Varrovox Library Management (`vv`)

Use `vv` to inspect and manage a running Varrovox server safely over HTTP+JSON using scoped Personal API Tokens (`vv_...`).

## Setup & First Check

Before mutating anything, verify connectivity, active profile, role, and token scope:

```bash
vv whoami
```

- When stdout is not a TTY (standard in agent shells), `vv` emits **JSON automatically** and unwraps list responses (`[...]`). Pass `--table` for human tables or `--fields slug,title,author` to keep output small.
- Global flags (`--profile`, `--url`, `--json`, `--fields`, `--dry-run`, `--quiet`) work **anywhere** before `--`.
- Predictable exit codes: `0` ok, `1` error, `2` usage, `3` auth/permission (including read-only token or Cloudflare Access login block), `4` not found, `5` conflict/precondition (e.g. external EPUB needs `vv books prepare`), `6` async job failed/cancelled under `--wait`.

If no profile is configured yet, create an API token in the Varrovox web UI (**Admin → System**, or on phones **Manage → Admin dashboard → System**) and run:

```bash
vv config init --profile home --url https://books.example.com --token-stdin
# If accessing remotely through Cloudflare Access, also add a CF Service Token:
vv config set --profile home --cf-client-id "$CF_ID" --cf-client-secret "$CF_SECRET"
```

## Context-Budget Habits (Important)

Large libraries can have hundreds of books. Always filter and project fields first instead of dumping full objects:

```bash
# Compact scan of unassigned books (not in any series)
vv books list --unassigned --fields slug,title,author,audio_source,tags

# Find TTS-eligible EPUBs that still need audio rendered
vv books list --needs-audio --fields slug,title,author,epub_extracted,chapter_count,rendered_chapters

# Search by title/author/tag
vv books list --query "sherlock" --limit 25 --fields slug,title,author,series,series_index
```

Fetch full details (`vv books get <slug>`) only for the specific books you are working on.

## Safety Habits

- Always preview destructive or bulk actions with `--dry-run` first (`books delete`, `books bulk`, `books update`, `series merge`, `series set-books`, `authors merge`, `authors swap-narrator`, `libraries reorganize`, `lexicon set/remove`, `users upsert/delete`).
- `vv series merge <from> --into <to>` and `vv authors merge <from> --into <to>` keep `--into` and delete `<from>`. Double-check direction with `--dry-run`.
- `vv users upsert` preserves omitted fields for existing users, so partial edits will not wipe a child's shelf tags. Always verify with `--dry-run` first.
- API tokens cannot access `/api/me/sync`, `/api/auth/*`, `/api/users/{id}/invite|password|sessions`, or create/revoke tokens; those remain interactive-session-only in the web UI.

---

## Common Workflows

### 1. Organize Books into a Series & Reading Order

```bash
# 1. Inspect candidate books
vv books list --query "sherlock" --fields slug,title,author,series,series_index

# 2. Create or reuse the series idempotently
vv series ensure "Sherlock Holmes"

# 3. Preview setting ordered books (slug:number pairs), then apply
vv series set-books sherlock-holmes a-study-in-scarlet:1 the-sign-of-the-four:2 the-hound-of-the-baskervilles:3 --dry-run
vv series set-books sherlock-holmes a-study-in-scarlet:1 the-sign-of-the-four:2 the-hound-of-the-baskervilles:3

# Optional: preview online reading order & original publication years
vv series sync-order sherlock-holmes
# Apply matched numbers/years when preview looks right:
vv series sync-order sherlock-holmes --apply
```

### 2. Clean Up Authors, Narrator Mixups, and Collections

```bash
# Inspect server cleanup hints (duplicate authors, narrator-as-author suspects, etc.)
vv libraries cleanup

# Merge duplicate author spelling into the canonical entry
vv authors merge "a-conan-doyle" --into "arthur-conan-doyle" --dry-run
vv authors merge "a-conan-doyle" --into "arthur-conan-doyle"

# Fix a narrator accidentally credited as author
vv authors swap-narrator "librivox-reader" --replacement-author "Jane Austen" --dry-run
vv authors swap-narrator "librivox-reader" --replacement-author "Jane Austen"

# Curate a collection and tag a whole series for a family shelf
vv collections create "Classic Mysteries" --kind manual --series sherlock-holmes
vv series tag sherlock-holmes --add family --add kids
```

### 3. Triage External Libraries & Ebook/Audiobook Pairing

```bash
# Trigger external library scan and wait for completion
vv libraries scan --wait

# Inspect suggested ebook <-> audiobook pairs
vv libraries matches
vv libraries accept-match <match-id>
# Or manually link an EPUB book and audio-only book:
vv books link <epub-slug> <audio-slug>
```

### 4. Audit Pronunciations, Edit Lexicons, and Hot-Fix Audio

```bash
# 1. For external EPUBs, prepare/extract scripts first (no-op if already ready)
vv books prepare <slug> --wait

# 2. Run or inspect pronunciation scan (limit arrays to keep context small)
vv audio scan <slug> --run --wait
vv audio scan <slug> --section unknown --limit 40

# 3. Run Auto-Prep and review proposals
vv audio prep <slug> --wait
vv audio proposals <slug>
vv audio apply-proposal <slug> <proposal-id> --accept

# 4. Add/update a single lexicon entry without overwriting other words
vv lexicon set <slug> "Kazan" --respell "kuh-ZAHN" --example "Kazan marched north." --dry-run
vv lexicon set <slug> "Kazan" --respell "kuh-ZAHN" --example "Kazan marched north."

# 5. Live hot-fix a word or sentence and incrementally re-render a chapter
vv audio hotfix <slug> --word "Kazan" --respell "kuh-ZAHN" --chapter 3 --wait
```

### 5. Generate TTS Audio or Forced-Align an Audiobook

```bash
# Check available Kokoro voices and configure voice/speed
vv audio voices
vv books update <slug> --voice bm_lewis --lang b --speed 1.0

# Ensure external EPUB is prepared, then render (specific chapters or full book)
vv books prepare <slug> --wait
vv audio render <slug> --only 1 --priority --wait   # quick chapter-1 check
vv audio render <slug>                              # queue full book in background

# Package M4B + Readaloud EPUB3 when rendered
vv audio package <slug> --wait

# Or align an already-linked (or newly uploaded) human-narrated audiobook with an EPUB
vv audio align <slug> --wait

# Monitor active jobs
vv jobs list --status running
vv jobs watch <job-id>
```

### 6. Raw API Escape Hatch

For any server endpoint not yet wrapped by a subcommand, use `vv api` (always relative `/api/...` paths; auth & profile headers are handled automatically):

```bash
vv api GET /api/meta
vv api GET /api/libraries/missing
```
