# AGENTS.md — Working Context for `Varrovox` (`varrovox`)

This file captures the architecture, test commands, and non-obvious invariants so agent sessions and contributors can work safely and quickly without re-discovering past pitfalls. *(Keep any private server/deployment details in a gitignored `AGENTS.local.md`.)*

## Project Overview

`Varrovox` (`varrovox.com`) is a self-hosted EPUB & synced audiobook library, narration studio, and Readaloud EPUB3 publisher:
- **Python pipeline (`varrovox/`):** EPUB extraction & DOM sentence segmentation (`segment.py`, `epub.py`), multi-format/PDF conversion (`convert.py`, `pdf_import.py`), audiobook ingest & zero-copy CTC forced alignment (`audiobook.py`, `align.py`), pronunciation scanning & lexicons (`scan.py`, `text.py`, `phonemes.py`), contextual Roman-numeral normalization (`roman.py`), local non-LLM Auto-Prep (`prep.py`), Kokoro-82M synthesis with `pred_dur` alignment (`tts.py`, `mlx_kokoro.py`, `torch_kokoro.py`, `device.py`, `render.py`), packaging to M4B/MP3/EPUB3 Media Overlays (`package.py`, `readaloud.py`), warm JSON-RPC worker (`worker.py`), and pull-based remote worker daemon (`agent.py`).
- **Go server & CLI (`server/`):** Pure-Go (zero-CGO) SQLite + HTTP API + embedded Svelte SPA (`server/internal/api/dist/`), resumable checkpointed job runner with graceful shutdown (`server/internal/jobs/`), external Plex/ABS/Calibre library scanner (`server/internal/scanner/`), watch-folder auto-import (`server/internal/watch/`), optional LLM auto-prep (`server/internal/prep/`), built-in Argon2id + SQLite session / Cloudflare Access RS256 JWT / proxy-header / scoped API-token multi-user auth (`server/internal/auth/`), and the `vv` control CLI (`server/cmd/vv/`).
- **Svelte 5 PWA (`web/`):** Quiet Shelf library & unified `foliate-js` EPUB3 reader/player (`EpubReader.svelte`, `web/src/screens/`, `web/src/shell/`), tap-to-fix pronunciation hot-swap, highlights/bookmarks, family shelf/user management, offline downloads, and PWA install UI (`public/sw.js`).
- **Specs & design docs:** `PRODUCT.md`, `DESIGN.md`, `docs/roadmap.md`, `docs/milestone-1-spec.md`, `docs/milestone-2-spec.md`, `docs/milestone-3-spec.md`, `docs/external-libraries-spec.md`, `docs/library-organization-spec.md`, `docs/remote-worker-spec.md`, `docs/cli-api-tokens-spec.md`.

## Local Build & Verification Commands

Run these before committing changes:

```bash
# 1. Frontend typecheck & unit tests (target: 0 errors, 0 warnings)
npm --prefix web run check
npm --prefix web test

# 2. Python offline unit tests (matches CI)
.venv/bin/python -m unittest \
  tests.test_worker \
  tests.test_agent \
  tests.test_torch_kokoro \
  tests.test_roman \
  tests.test_prep \
  tests.test_align \
  tests.test_zero_copy_align \
  tests.test_convert \
  tests.test_external_extract \
  tests.test_m4b_publish \
  tests.test_pipeline_hardening \
  tests.test_milestone1.TestPhonemesAndLexicon \
  tests.test_milestone1.TestSegmentation \
  tests.test_milestone1.TestScriptParsingAndLegacyCompat \
  tests.test_milestone1.TestUntrustedEpubPaths -v

# 3. Go test suite with race detector (includes warm local worker + multi-user + JWT + checkpoint recovery tests)
cd server && go vet ./... && go test -race ./...

# 4. Production build (compiles web/ into server/internal/api/dist/ and builds bin/varrovox-server + bin/vv)
make build
```

Notes on local development:
- Never commit `books/`, `ebooks/`, `cache/`, `data/`, `bin/`, `AGENTS.local.md`, or generated SPA files under `server/internal/api/dist/` (all gitignored; only `server/internal/api/dist/.gitkeep` is tracked and `make build` populates `dist/`).
- Kokoro-82M synthesis auto-selects the fastest available accelerator (`mlx` on Apple Silicon when installed → `cuda` → `xpu` → `mps` → `cpu`; override via `VARROVOX_DEVICE`).

## Critical Codebase & Hardware Invariants (Do Not Break)

1. **Intel Arc Small BAR Driver Pin (`Dockerfile`):**
   - Older PCIe hosts with 256 MB Small BAR (no BIOS ReBAR) hit a regression in newer Intel Level Zero (`libze-intel-gpu1 >= 25.18`) where `zeInit` fails and `torch.xpu.is_available()` silently becomes `False`.
   - `Dockerfile` (`local-worker-xpu`) **intentionally pins** `libze-intel-gpu1=25.13.33276.22-1133~24.04` and `intel-opencl-icd=25.13.33276.22-1133~24.04`. Never unpin or upgrade these without verifying `torch.xpu.is_available() == True` on a Small-BAR Intel Arc host.
2. **`foliate-js` Viewport Math (`web/src/components/EpubReader.svelte`, `web/src/components/reader/foliateController.ts`):**
   - `foliate-js` renders an entire chapter inside a single wide (paginated) or tall (scrolled) iframe, so `doc.defaultView.innerWidth` / `innerHeight` equals the *entire chapter*, **not** the visible viewport.
   - Always use `renderer.scrolled`, `renderer.page`, `renderer.size`, `renderer.start`, and `renderer.end` when deciding whether to call `renderer.scrollToAnchor(el, false)`.
3. **Kokoro ISTFTNet Onset Offset & Sentence Pre-Roll (`varrovox/tts.py`, `web/src/lib/readerSync.ts`, `EpubReader.svelte`):**
   - Kokoro's vocoder starts acoustic speech 20–100 ms before nominal `pred_dur` boundaries (preceded by ~500 ms of pause silence), and browser/iOS audio decoders add ~80–120 ms of seek ramp mid-playback.
   - `varrovox/tts.py` shifts new alignment starts earlier by `62.5 ms` (`0.0625 * SR`, clamped non-overlapping).
   - `web/src/lib/readerSync.ts` / `EpubReader.svelte` pre-roll sentence jumps by `SEEK_PREROLL_MS = 180` (with `seekGuard` to avoid highlight flicker during silence lead-in) and use `HIGHLIGHT_LEAD_MS = 60` so both existing and newly rendered books never clip the first word.
4. **PWA Service Worker Pass-Through (`web/public/sw.js`, `server/internal/api/spa.go`):**
   - `sw.js` MUST pass `/api/*`, `/worker/*`, `/opds/*`, `/kosync/*`, `/kobo/*`, `/cdn-cgi/*`, and non-GET requests straight through untouched so Cloudflare Access cookies, audio `Range` (206) streaming, and SSE `/api/events` are never intercepted or cached.
   - `handleSPA` in `spa.go` explicitly sets `Content-Type: application/manifest+json; charset=utf-8` on `/manifest.webmanifest` and `Cache-Control: no-cache` on `/sw.js`.
5. **Go `auth_test.go` Sandbox Compatibility:**
   - Keep `server/internal/auth/auth_test.go` using an in-memory `http.RoundTripper` (not `httptest.NewServer` TCP listeners) so `go test -race ./...` passes cleanly inside restricted sandboxes.
6. **CSP Is the Only EPUB Script Barrier (`server/internal/api/server.go`, `playback.go`, `sync_api.go`):**
   - `foliate-js` renders EPUB content in same-origin `blob:` iframes whose sandbox must allow scripts (WebKit bug 218086), so the `Content-Security-Policy` header set in `Handler()` is what stops a book's JavaScript from running as the signed-in user.
   - `script-src` MUST stay exactly `'self'`. Never add `'unsafe-inline'`, `blob:`, or `data:` to it, and never add an inline `<script>` to `web/index.html`. Untrusted EPUB assets (`/epub/file`, `/cover`) must stay sandboxed (`sandbox; default-src 'none'`) and raster-validated. `hardening_test.go` asserts this.
7. **EPUB-Derived Paths Are Untrusted (`varrovox/xmlutil.py`, `varrovox/epub.py`, `varrovox/book.py`):**
   - Manifest hrefs are reused as on-disk paths under `xhtml/` and titles become book slugs. Keep `inside_container()` filtering in `varrovox/xmlutil.py`, Pillow raster cover validation in `Epub.cover()`, and `validate_slug()` / `book_slug()` in `varrovox/book.py`; the Go upload handler (`server/internal/api/books.go`) must keep calling `fsutil.ValidateSlug` on the form slug.
