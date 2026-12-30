# Varrovox

Self-hosted EPUB & synced audiobook library, narration studio, and Readaloud EPUB3 publisher ([varrovox.com](https://varrovox.com)).

Varrovox unifies DRM-free ebooks, human-narrated audiobooks, and locally synthesized [Kokoro-82M](https://huggingface.co/hexgrad/Kokoro-82M) AI audiobooks on one shelf—backed by a lean pure-Go + SQLite server (~25–40 MB idle RAM), an embedded Svelte 5 PWA ("Quiet Shelf"), and an on-demand Python worker for TTS, forced alignment, and Auto-Prep.

> **Project status & scope:** Built and proven for personal/family self-hosting. English-first TTS and forced alignment; **DRM-free files only** (Varrovox never includes or documents DRM removal tools). Best-effort maintenance—bug reports and PRs are welcome.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="site/assets/shelf-dark.webp">
    <source media="(prefers-color-scheme: light)" srcset="site/assets/shelf-light.webp">
    <img alt="Varrovox Quiet Shelf library view showing public-domain books across Synced, Audio, and Text-only states" src="site/assets/shelf-light.webp" width="900">
  </picture>
</p>

---

## Highlights

- **Unified Library & "Quiet Shelf" PWA:** Browse ebooks, human audiobooks, and synced books together across **Library**, **Series** (ordered reading sequences with optional shelf collapse), **Authors** (normalized multi-author entities), and **Collections** (universes, catalogs, playlists), with genre filtering, multi-provider metadata/cover matching, offline downloads, and light/sepia/dark reading themes.
- **Synced EPUB3 Reader & Audio Player (`foliate-js`):** Paginated or scrolled reading with real-time sentence highlighting synced to chapter audio, seamless switching between reading and listen-only playback, Media Session lock-screen controls, sentence-anchored highlights & audio bookmarks (Markdown export), chapter-first progressive synthesis, and **live tap-to-fix pronunciation** with incremental audio hot-swap.
- **Drop-In External Libraries (Zero Copy):** Mount existing **Plex**, **Audiobookshelf**, or **Calibre** media folders read-only (`:ro`) for fast in-place indexing, zero-copy HTTP Range 206 streaming, automatic cross-library ebook↔audiobook matching, and safe opt-in provenance-tagged `.m4b` publishing.
- **Human Audiobook Forced Alignment:** Pair existing DRM-free audiobooks (`.m4b`, `.m4a`, `.mp3`, `.opus`, `.flac`) with matching EPUBs via streaming CTC forced alignment—producing the exact same sentence-level `alignment.json` contract used by TTS books.
- **Kokoro-82M Synthesis & Narration Studio:** Fast local TTS with `pred_dur` synthesis-time alignment (auto-selecting Apple Silicon **MLX** ~65× RT → **CUDA** → **Intel Arc XPU** → **MPS** → **CPU**), deterministic G2P pre-flight scanning, shared & per-book TOML lexicons, local non-LLM Auto-Prep (WikiPron + Wikipedia/Wiktionary IPA + ModernBERT heteronym disambiguation + optional neural G2P), and optional BYO-key LLM Auto-Prep.
- **Multi-Format & Public-Domain Ingest:** Upload `.epub`, `.azw3`, `.kf8`, `.mobi`, `.fb2`, `.docx`, `.md`, `.txt`, `.html`, `.rtf`, or layout-aware `.pdf` (converted to EPUB3), auto-import via watch folder, or 1-click import from **Project Gutenberg**.
- **Eject Anywhere & E-Reader Sync:** Original files stay immutable and book state lives in plain files on disk. Export standard `.m4b`, per-chapter `.mp3`, or **Readaloud EPUB3 (Media Overlays / SMIL)** for Thorium and Storyteller; built-in **OPDS**, **KOReader KoSync**, and **selective Kobo Sync**.
- **Family Multi-User & Automation:** Built-in username/email + password accounts enabled by default (Argon2id + SQLite sessions, first-run setup wizard, one-time family invite/reset links with no SMTP required), optional Cloudflare Access RS256 JWT or Authelia/Authentik/Tailscale reverse-proxy header auth, admin vs. reader roles, private per-user progress/annotations, tag-based access shelves (`kids`, `family`), household book requests, and the **`vv` control CLI** backed by scoped Personal API Tokens (`vv_...`).

### How Varrovox Pairs With Other Self-Hosted Tools

- **Plex & Audiobookshelf:** Varrovox does not require migrating your existing media server. Mount Plex or Audiobookshelf folders read-only (`:ro`) for fast in-place indexing, zero-copy streaming, automatic ebook↔audiobook matching, and optional provenance-tagged `.m4b` publishing back into your audiobook library.
- **Calibre / Calibre-Web / Kavita:** Point Varrovox at a Calibre library read-only or import DRM-free files directly. Where ebook managers focus on cataloging and reading, Varrovox focuses on unified reading + listening (human audiobook forced alignment or local Kokoro-82M TTS), pronunciation editing, and synced Readaloud EPUB3 / `.m4b` exports—while leaving original files untouched.
- **Storyteller:** Both projects support standards-based **Readaloud EPUB3** (Media Overlays / SMIL) for syncing ebooks with audiobooks. Storyteller focuses on aligning existing human audiobooks and offers dedicated mobile apps; Varrovox combines streaming CTC forced alignment with local Kokoro-82M synthesis, a browser Narration studio with live tap-to-fix pronunciation hot-swap, zero-copy external library mounts, and exports Readaloud EPUB3 files you can open in Storyteller or Thorium.

---

## Quick Start

### Docker Compose (Recommended)

```bash
docker compose up --build
# Open http://localhost:8080
```

On first start the server log prints a one-time **setup code** (`first-run setup required — … enter setup code XXXX-XXXX-XXXX`; with `-d`, read it via `docker compose logs varrovox`). The setup screen asks for it before creating the first admin account, so nobody else who can reach port 8080 can claim your server first.

- **Default (`local-worker`):** All-in-one Go server + on-demand Python Kokoro/alignment worker (CPU). The Python worker spawns on demand, stays warm across Studio previews (~200 ms), and auto-exits after `VARROVOX_WORKER_IDLE` (default `5m`).
- **Prebuilt GHCR images:** Multi-arch (`linux/amd64`, `linux/arm64`) release images are published as `ghcr.io/varrovox/varrovox:latest` (all-in-one) and `ghcr.io/varrovox/varrovox:lean` (Go-only). To pull instead of building locally, uncomment `image:` and comment out `build:` on the service you want in [docker-compose.yml](docker-compose.yml), then run `docker compose up -d` (or `docker compose --profile lean up -d varrovox-lean` for `:lean`).
- **Lean Go-only (`--profile lean`):** `docker compose --profile lean up --build varrovox-lean` (~25–40 MB RAM, includes `ffmpeg`/`ffprobe` without Python; ideal for browsing, streaming, external audiobook scanning/transcoding, e-reader sync, or offloading chapter rendering to a remote `varrovox agent` via `VARROVOX_WORKER_TOKEN`—pass the `varrovox-lean` service name so Compose doesn't also launch `varrovox` on port 8080, and use the default `local-worker` image for EPUB extraction, scanning, Auto-Prep, forced alignment, and packaging).
- **Intel Arc GPU (`local-worker-xpu`):** Build [Dockerfile](Dockerfile) target `local-worker-xpu` locally (`docker build --target local-worker-xpu -t varrovox:xpu .`; not published to GHCR because PyTorch XPU wheels bundle third-party Intel runtime libraries) and pass both `/dev/dri:/dev/dri` and the host's `render`/`video` group IDs so the non-root container user can open `/dev/dri/renderD128` (e.g., `--device /dev/dri:/dev/dri --group-add $(stat -c '%g' /dev/dri/renderD128) --group-add $(stat -c '%g' /dev/dri/card0)` or `group_add:` in Compose; includes Small-BAR-safe Intel Level Zero driver pins).
- **NVIDIA CUDA / Apple Silicon:** The default Docker image is CPU-only; for CUDA or Apple Silicon MLX acceleration, run from source (`.venv`) or attach a remote `varrovox agent` running on the GPU/Mac host.

To mount existing Plex, Audiobookshelf, or Calibre libraries with zero audio duplication, uncomment the external library volumes/vars in [docker-compose.yml](docker-compose.yml):

```yaml
services:
  varrovox:
    # On NAS/Linux hosts whose media isn't owned by UID/GID 1000:
    # - To keep the default `varrovox_data:/data` volume (UID 1000), use `group_add:` alone for your media group GID.
    # - If you override `user:` to a non-1000 UID (pass explicit IDs or set PUID/PGID in `.env`), also switch `/data`
    #   below to a bind mount chowned to `${PUID}:${PGID}` (named volumes initialize as 1000:1000).
    # group_add: ["100"]
    # user: "${PUID:-1000}:${PGID:-1000}"
    environment:
      VARROVOX_LIBRARY_EBOOK_DIRS: "/media/books"
      VARROVOX_LIBRARY_AUDIOBOOK_DIRS: "/media/audiobooks"
      VARROVOX_MEDIA_ROOT: "/media"
    volumes:
      - /path/to/books:/media/books:ro
      - /path/to/audiobooks:/media/audiobooks:ro # or :rw if opting into M4B publishing
      - varrovox_data:/data # or ./data:/data (run `mkdir -p data && chown -R 1000:1000 data` — or match `${PUID}:${PGID}` — before first start; bundled lexicons seed on boot)
```

### Build from Source

Requires **Go 1.26+**, **Node 22.18+**, **Python 3.12** ([uv](https://docs.astral.sh/uv/)), **ffmpeg**, and **espeak-ng**.

```bash
uv sync                          # install Python pipeline dependencies into .venv/
uv run python -m spacy download en_core_web_sm
npm --prefix web ci              # install frontend dependencies
make build                       # compiles web/ SPA (embedded into Go) -> bin/varrovox-server + bin/vv
./bin/varrovox-server            # binds 127.0.0.1:8080 by default -> open http://localhost:8080
```

> **Network binding:** `varrovox-server` defaults to `VARROVOX_ADDR=127.0.0.1:8080` on bare metal (Docker images set `VARROVOX_ADDR=:8080` with built-in sign-in enabled by default). Pass `VARROVOX_ADDR=:8080` on bare metal to serve your LAN, and bind loopback-only (`127.0.0.1:8080`) if you explicitly disable sign-in via `VARROVOX_AUTH_MODE=none`.

> **Linux CPU / Intel Arc source builds:** On Linux `x86_64`, `uv sync` installs PyPI's CUDA-enabled PyTorch wheels (~3.5+ GB). For a smaller CPU-only or Intel Arc XPU `.venv`, install `torch` from `https://download.pytorch.org/whl/cpu` (or `/whl/xpu`) as shown in [Dockerfile](Dockerfile), then invoke `.venv/bin/varrovox ...` or `uv run --no-sync varrovox ...` so `uv run` does not re-sync PyPI's CUDA wheel from `uv.lock`.

> **Re-syncing Python dependencies:** `uv sync` removes unlisted packages (such as `en_core_web_sm`) by default; use `uv sync --inexact` (or `uv sync --extra mlx --inexact` on Apple Silicon) after `git pull`, or re-run the spaCy download step.

> **Apple Silicon acceleration:** Sync with the optional `mlx` extra (`uv sync --extra mlx --inexact`) to automatically enable Varrovox's fused Metal MLX Kokoro backend (~65× real time on Apple M4 Pro, ~2× faster than PyTorch MPS). Override any accelerator via `VARROVOX_DEVICE=mlx|cuda|xpu|mps|cpu`, or tune the Metal buffer cache limit via `VARROVOX_MLX_CACHE_LIMIT_MB` (default `256`).

---

## Remote Render Worker (`varrovox agent`)

Run the always-on server on a low-power NAS or mini-PC and transparently offload Kokoro chapter rendering to a faster workstation or Mac laptop—with automatic fallback to the local worker whenever the remote machine sleeps or disconnects.

1. Set a random secret `VARROVOX_WORKER_TOKEN` on the server (when unset, `/worker/*` stays disabled / `404`). Default [docker-compose.yml](docker-compose.yml) publishes port `8080` on the host; for bare-metal `varrovox-server` (which binds `127.0.0.1:8080` by default) or loopback-bound Docker setups, expose port `8080` on your LAN/Tailscale IP or reverse-proxy `/worker/*` over HTTPS so the remote worker can reach it.
2. On the faster machine, install **Python 3.12** (`uv`), **`ffmpeg`**, and **`espeak-ng`**, clone the repo, and set up `.venv` (`uv sync --extra mlx` on Apple Silicon or `uv sync` elsewhere, plus `uv run python -m spacy download en_core_web_sm`). Then start the outbound pull-based agent:

```bash
export VARROVOX_WORKER_TOKEN="<your-32-byte-token>"   # or pass --token-file ~/.config/varrovox/worker.token
uv run varrovox agent \
  --url http://your-server:8080 \
  --ac-only
```

- Uses `caffeinate -i` only while actively rendering on macOS, pauses on battery with `--ac-only` (macOS only; Linux hosts default to always-on), lowers background CPU/disk I/O priority, adaptively paces GPU usage while you are actively using a macOS or Linux desktop (via CoreGraphics on macOS and Wayland `ext_idle_notifier_v1` / D-Bus on Linux: `--gpu-duty-cycle 0.45`, ramping back to 100% after `--idle-after 60` seconds of inactivity; pass `--gpu-duty-cycle 1.0` to disable), optionally pauses and immediately yields/unloads VRAM when a game starts (`--pause-on-game`) or whenever you are active at the keyboard (`--idle-only`), and unloads Kokoro weights after `--idle-timeout` (default `300s`).
- A ready-to-edit macOS `launchd` template is included at [contrib/com.varrovox.agent.plist](contrib/com.varrovox.agent.plist) and a multi-worker Linux `systemd` user-unit template at [contrib/varrovox-agent@.service](contrib/varrovox-agent@.service).

---

## `vv` Control CLI & Scoped API Tokens

`vv` is a zero-Python Go CLI for inspecting and managing a running Varrovox server over HTTP+JSON (designed for operators, scripts, and LLM agents). Download a prebuilt binary from [GitHub Releases](https://github.com/varrovox/varrovox/releases), use the bundled `/usr/local/bin/vv` inside Docker, or build from source:

```bash
make install-cli                 # installs bin/vv to ~/.local/bin/vv (ensure ~/.local/bin is on your PATH)
```

Create a revocable `read` or `write` Personal API Token (`vv_...`) in the web UI (**Admin → System**, or on phones **Manage → Admin dashboard → System**), then initialize a profile:

```bash
vv config init --profile home --url https://books.example.com --token-stdin
vv whoami
vv books list --needs-audio --fields slug,title,author
vv series ensure "Sherlock Holmes"
vv audio prep <slug> --wait
vv audio render <slug> --only 1 --priority --wait
vv audio align <slug> --wait
vv jobs list
```

- Emits compact JSON automatically when stdout is not a TTY (use `--table` for humans), supports `--dry-run` on mutations, and pairs cleanly with Cloudflare Access Service Tokens (`--cf-client-id` / `--cf-client-secret`).
- A companion agent skill is included at [contrib/skills/varrovox/SKILL.md](contrib/skills/varrovox/SKILL.md).

---

## Family Multi-User & Auth

By default (`VARROVOX_AUTH_MODE=auto`), `varrovox-server` starts with **built-in accounts (`local`)** enabled whenever no external SSO variables are configured:

- **First-run setup:** Open Varrovox in your browser, enter the setup code printed in the server log (it changes on every restart until setup is finished), and create the first admin account (username or email + password). If you are upgrading from an older single-user database, setup offers to move your existing reading progress, notes, and collections onto the new admin account.
- **Adding family members (no SMTP required):** In **Admin → People**, add household members with either a **one-time invite link** (so they choose their own password) or a password set directly (handy for kids’ tablets), choose their role (`admin` vs. `reader`), and optionally restrict them to shelves like `kids` or `family`.
- **Headless / automated seeding:** Optionally pass `VARROVOX_INITIAL_ADMIN_USER` and `VARROVOX_INITIAL_ADMIN_PASSWORD` (or `VARROVOX_INITIAL_ADMIN_PASSWORD_FILE`) on first boot to create the initial admin non-interactively (skipped once accounts exist).
- **Operator password recovery:** Reset any user’s password (signing out their sessions and revoking their API tokens and e-reader sync links) directly from the server or container:

```bash
docker compose exec varrovox varrovox-server --reset-password <username-or-email>
# Or create/promote an admin account:
docker compose exec varrovox varrovox-server --create-admin <username-or-email>
```

- **Cloudflare Access (`VARROVOX_CF_ACCESS_TEAM_DOMAIN` + `VARROVOX_CF_ACCESS_AUD`):** Auto-selected when both vars are set. Cryptographically verifies RS256 `Cf-Access-Jwt-Assertion` / `CF_Authorization` JWTs against Cloudflare's JWKS endpoint.
- **Reverse-proxy header (`VARROVOX_TRUST_PROXY_USER_HEADER`):** Auto-selected when set—for Authelia, Authentik (`Remote-User`), or Tailscale (`Tailscale-User-Login`). Accepted from loopback by default; list proxy IPs/CIDRs in `VARROVOX_TRUSTED_PROXIES` (e.g., `172.18.0.0/16`) when running behind Docker/LAN proxies.
- **No-login local mode (`VARROVOX_AUTH_MODE=none`):** Explicit opt-in for single-user local development or private loopback setups.
- **Fail-closed startup:** The server refuses to start if Cloudflare Access or initial-admin env vars are half-configured or `VARROVOX_AUTH_MODE` is unrecognized, rather than silently downgrading to no-auth mode.

Example Cloudflare Access configuration:

```bash
export VARROVOX_ADDR="127.0.0.1:8080"
export VARROVOX_CF_ACCESS_TEAM_DOMAIN="your-team.cloudflareaccess.com"
export VARROVOX_CF_ACCESS_AUD="your-access-application-aud-tag"
export VARROVOX_ADMIN_USERS="you@example.com,spouse@example.com"
export VARROVOX_DEFAULT_READER_TAGS="kids,family" # optional default shelves for new non-admin readers
./bin/varrovox-server
```

---

## Key Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `VARROVOX_ADDR` | `127.0.0.1:8080` (`:8080` in Docker) | HTTP listen address |
| `VARROVOX_AUTH_MODE` | `auto` (`local` unless SSO vars set) | Authentication mode: `auto`, `local`, `cloudflare`, `proxy`, or `none` |
| `VARROVOX_INITIAL_ADMIN_USER` | `""` | Optional first-boot local admin username/email (pair with `VARROVOX_INITIAL_ADMIN_PASSWORD` or `_PASSWORD_FILE`) |
| `VARROVOX_TRUSTED_PROXIES` | loopback | Comma-separated proxy IPs/CIDRs trusted for `X-Forwarded-*` headers (`Secure` cookies, rate limiting, `proxy` auth) |
| `VARROVOX_PUBLIC_URL` | `""` | Optional canonical `http(s)` origin (e.g. `https://books.example.com`) pinning OPDS/Kobo/sync URLs instead of relying on proxy `X-Forwarded-Host` |
| `VARROVOX_SOURCE_URL` | `https://github.com/varrovox/varrovox` | Optional `http(s)` URL for the UI **Source** link (set this to your own repository if hosting a modified build under AGPLv3 §13) |
| `VARROVOX_DATA_DIR` | `""` (`/data` in Docker) | When set, stores SQLite DB, `books/`, `lexicons/`, and `cache/` together under one directory (otherwise repo root + `./data/varrovox.db`) |
| `VARROVOX_LIBRARY_EBOOK_DIRS` | `""` | External read-only ebook library roots (Plex/Calibre) |
| `VARROVOX_LIBRARY_AUDIOBOOK_DIRS` | `""` | External audiobook library roots (Plex/Audiobookshelf) |
| `VARROVOX_LIBRARY_DIRS` | `""` | Mixed external ebook + audiobook library roots |
| `VARROVOX_MEDIA_ROOT` | `""` | Recommended when mounting external libraries: confines Admin UI folder browsing and root registration to this directory |
| `VARROVOX_AUTO_PUBLISH_M4B` | `false` | Opt-in provenance-tagged `.m4b` publishing for generated audiobooks |
| `VARROVOX_WATCH_DIR` | `""` | Inbox folder for automatic ebook/document import |
| `VARROVOX_EXPORT_M4B_DIR` / `VARROVOX_EXPORT_READALOUD_DIR` | `""` | Outbound eject folders for `.m4b` / Readaloud `.epub` |
| `VARROVOX_DEVICE` | auto | Force TTS/alignment accelerator (`mlx`, `cuda`, `xpu`, `mps`, `cpu`) |
| `VARROVOX_TORCH_VOCODER_DTYPE` | `auto` | PyTorch Kokoro vocoder precision (`auto` = `fp16` on ROCm & CUDA sm>=7.0, `fp32` elsewhere; set `fp16`, `bf16`, `fp32`, or `off`) |
| `VARROVOX_ROCM_CONV_MIOPEN` | `auto` | ROCm MIOpen Conv1d toggle (`auto` disables MIOpen on Conv1d while keeping MIOpen BiLSTMs to avoid per-shape compilation stalls; `0`/`1` to override) |
| `VARROVOX_XPU_MEMORY_FRACTION` | `0.80` | Intel Arc XPU PyTorch VRAM allocator cap (`0.1`–`1.0`, or `unlimited`/`off` to disable) |
| `VARROVOX_WORKER_IDLE` | `5m` | Idle timeout before unloading the local Python worker |
| `VARROVOX_WORKER_TOKEN` | `""` | Shared bearer token enabling `/worker/*` for `varrovox agent` |
| `VARROVOX_LLM_PROVIDER` | `local` | Auto-Prep backend (`local`, `anthropic`, `openai`, or `off`) |
| `VARROVOX_LLM_API_KEY` | `""` | API key for cloud Auto-Prep (ambient `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` are used only when `VARROVOX_LLM_PROVIDER` explicitly opts into that provider) |
| `VARROVOX_DISCOVER_ENABLED` | `true` | Enable Open Library / Project Gutenberg discovery |

---

## Python Pipeline CLI (`varrovox`) & Book Bundle

The standalone Python CLI works directly on local files without running the Go server:

```bash
uv run varrovox extract "ebooks/Some Book.epub"              # EPUB/MOBI/AZW3/DOCX/PDF/... -> books/some-book/
uv run varrovox import-audio "audiobooks/Some Book.m4b"      # standalone DRM-free audiobook
uv run varrovox align "Some Book.epub" "Some Book.m4b"       # forced-align human audiobook with EPUB
uv run varrovox scan some-book                               # pre-flight pronunciation report (scan.txt + scan.json)
uv run varrovox prep some-book                               # local non-LLM Auto-Prep proposals
uv run varrovox proof some-book --compare                    # proof reel of all lexicon fixes (out/proof.wav)
uv run varrovox say some-book "One line to check"            # print phonemes and write out/say.wav
uv run varrovox build some-book --readaloud --mp3            # render + package M4B, Readaloud EPUB3, and MP3
uv run varrovox build some-book --only 1,4 --readaloud       # quick partial render for specific chapters
```

### On-Disk Book Folder (`books/<slug>/`)

| Path | What it is |
| --- | --- |
| `original.epub` | Immutable copy of the source EPUB (omitted for zero-copy external books) |
| `book.toml` | Metadata (+ ISBN/identifiers), voice, dialect, speed, pauses, lexicons, chapter list |
| `xhtml/` | Pre-segmented XHTML5 spine files (`<span id="pXXX-sYYYY">`) |
| `segments.json` | Spine manifest and deterministic sentence ID index |
| `source/` | Verbatim ID-tagged extraction (`diff -ru source script` shows narration edits) |
| `script/` | Spoken narration script (`[pXXX-sYYYY]` anchors edits back to display XHTML) |
| `lexicon.toml` | Per-book pronunciation fixes (applied after shared `lexicons/*.toml`) |
| `scan.txt` / `scan.json` | Latest `varrovox scan` report |
| `out/alignment.json` | Per-sentence `start_ms` / `end_ms` (from Kokoro `pred_dur` or CTC forced alignment) |
| `out/audio/*.m4a` | Per-chapter AAC audio (`-movflags +faststart`, omitted for zero-copy external audio) |

### Pronunciation Fixes

- **Every occurrence:** Add an entry to `lexicons/<topic>.toml` (shared) or `books/<slug>/lexicon.toml`:
  - `ipa = { b = "mɪlˈtaɪədiːz", a = "mɪlˈtaɪədiːz" }` (or `ipa = "..."`) — compiled automatically to Misaki phonemes with `restress()` and strict `KModel.vocab` validation.
  - `ph = "..."` or `ph = { b = "...", a = "..." }` — direct Misaki phonemes.
  - `say = "..."` / `respell = "..."` — replacement text / human-readable respelling.
  - Possessives (`Miltiades’`, `Xerxes’`, `Herodotus’s`) are handled automatically.
- **Single occurrence** (heteronyms like *read*, *wound*, or *lead*): inline override in `script/*.md`, e.g. `[read](/ɹˈiːd/)`. Inline overrides take precedence over lexicons.

---

## Documentation & Specs

- [AGENTS.md](AGENTS.md) — Architecture overview, local test/build commands, and critical codebase invariants.
- [CONTRIBUTING.md](CONTRIBUTING.md) — Development setup, test checklist, and contribution guidelines.
- [PRODUCT.md](PRODUCT.md) & [DESIGN.md](DESIGN.md) — Product brief and "Quiet Shelf" design system.
- [docs/README.md](docs/README.md) & [docs/roadmap.md](docs/roadmap.md) — Index of engineering specs and phased product roadmap.
- Feature specs: [external-libraries-spec.md](docs/external-libraries-spec.md), [library-organization-spec.md](docs/library-organization-spec.md), [remote-worker-spec.md](docs/remote-worker-spec.md), [cli-api-tokens-spec.md](docs/cli-api-tokens-spec.md), plus Milestones [1](docs/milestone-1-spec.md), [2](docs/milestone-2-spec.md), and [3](docs/milestone-3-spec.md).

---

## Contributing

Varrovox is built and maintained as a side project. Bug reports, hardware/EPUB edge cases, shared pronunciation fixes (`lexicons/*.toml`), and focused pull requests are welcome — please open an issue to discuss larger changes before writing code.

See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) for setup, critical invariants, and verification commands. Contributions are licensed under the project's `AGPL-3.0-only` license. To report a security vulnerability privately, see [SECURITY.md](SECURITY.md).

---

## License & Acknowledgments

Copyright (C) 2026 Varrovox contributors.

Varrovox is licensed under the **GNU Affero General Public License v3.0** (`AGPL-3.0-only`). See [LICENSE](LICENSE) for the full license text and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for third-party software, model, and container runtime notices.

> **Hosting modified versions (AGPLv3 §13):** If you modify Varrovox and run it over a network for other users, AGPLv3 §13 requires prominently offering your modified Corresponding Source to those users. Set `VARROVOX_SOURCE_URL` to your public source repository URL (or update the footer links in `web/src/shell/ManageSheet.svelte` and `web/src/screens/admin/AdminSystem.svelte`) so the web UI's **Source** link points to your modified source.

Built with [Kokoro-82M](https://huggingface.co/hexgrad/Kokoro-82M), [Misaki](https://github.com/hexgrad/misaki), [espeak-ng](https://github.com/espeak-ng/espeak-ng), [FFmpeg](https://ffmpeg.org), [PyTorch](https://pytorch.org), [Hugging Face Transformers](https://github.com/huggingface/transformers) (`wav2vec2-base-960h`, `ModernBERT-base-zeroshot-v2.0`, optional [CharsiuG2P](https://huggingface.co/charsiu/g2p_multilingual_byT5_tiny_16_layers_100) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)), [foliate-js](https://github.com/johnfactotum/foliate-js), [Svelte 5](https://svelte.dev), and [modernc.org/sqlite](https://gitlab.com/cznic/sqlite). Local Auto-Prep and discovery optionally retrieve data from [WikiPron](https://github.com/CUNY-CL/wikipron), [ipa-dict](https://github.com/open-dict-data/ipa-dict), [Wikipedia](https://www.wikipedia.org) & [Wiktionary](https://www.wiktionary.org) ([CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)), [Project Gutenberg](https://www.gutenberg.org), and [Open Library](https://openlibrary.org).
