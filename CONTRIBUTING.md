# Contributing to Varrovox

Thanks for your interest in contributing to Varrovox! Varrovox is a self-hosted, DRM-free EPUB & synced audiobook library maintained on a best-effort basis. Focused bug fixes, hardware/EPUB edge cases, shared lexicon entries (`lexicons/*.toml`), and well-scoped pull requests are always welcome.

For larger features or architectural changes, please open an issue first so we can align on scope and design.

## Development Setup

Prerequisites: **Go 1.26+**, **Node 22.18+**, **Python 3.12** ([uv](https://docs.astral.sh/uv/)), **ffmpeg**, and **espeak-ng**.

```bash
uv sync
uv run python -m spacy download en_core_web_sm
npm --prefix web ci
make build
```

Run the Go API and Vite dev server side-by-side during frontend development:

```bash
make dev-server   # terminal 1 (binds 127.0.0.1:8080 with VARROVOX_DEV_ORIGIN=http://localhost:5173; pass VARROVOX_AUTH_MODE=none to skip sign-in locally)
make dev-web      # terminal 2 (http://localhost:5173)
```

## Verification Before Opening a PR

Run the full test suite (matching `.github/workflows/ci.yml`):

```bash
make test
```

Or individually:
- **Web:** `npm --prefix web run check && npm --prefix web test` (target: 0 errors, 0 warnings)
- **Go:** `cd server && go vet ./... && go test -race ./...`
- **Python:** `make test-py`

## Critical Invariants

Please read [AGENTS.md](AGENTS.md) before changing sensitive areas. Key invariants that must not be broken:
1. **CSP is the EPUB script barrier:** `script-src` in `server/internal/api/server.go` must stay `'self'` (no `'unsafe-inline'`, `blob:`, or `data:`), and `web/index.html` must never contain inline `<script>` tags.
2. **Untrusted EPUB & media inputs:** Keep path-containment checks (`inside_container`, `fsutil.ValidateSlug`, `EvalSymlinks`), Pillow/magic-byte raster cover validation, ZIP decompression caps, and FFmpeg `-protocol_whitelist file`.
3. **Service Worker pass-through:** `web/public/sw.js` must pass `/api/*`, `/worker/*`, `/opds/*`, `/kosync/*`, `/kobo/*`, `/cdn-cgi/*`, and non-GET requests straight through untouched.
4. **Intel Arc Small BAR driver pin:** Do not unpin `libze-intel-gpu1` / `intel-opencl-icd` in `Dockerfile` (`local-worker-xpu`) without testing `torch.xpu.is_available()` on a 256 MB Small-BAR host.
5. **DRM-free & copyright hygiene:** Never include DRM-removal instructions/tools or copyrighted book excerpts in tests, lexicons, or docs (use original sentences or public-domain classics).

## Security & Licensing

- To report a security vulnerability privately, see [SECURITY.md](SECURITY.md).
- By submitting a contribution, you agree that your work is licensed under the project's **GNU Affero General Public License v3.0** (`AGPL-3.0-only`). See [LICENSE](LICENSE).
