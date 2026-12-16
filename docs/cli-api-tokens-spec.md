# Varrovox CLI (`vv`) & Scoped API Tokens Spec

> **Status:** Implemented  
> **Primary goal:** Give LLM agents, automation scripts, and operators a first-class, context-efficient CLI (`vv`) backed by revocable, scoped Personal API Tokens (`vv_...`) so agents can inspect and manage a Varrovox library (books, series, collections, authors, external libraries, metadata, pronunciation lexicons/hotfixes, audio synthesis/alignment, and jobs) over LAN/Tailscale or through Cloudflare Access—without needing host SSH access, browser cookies, or direct SQLite/filesystem access.

---

## 1. Why This Architecture Fits Varrovox

- **The REST API already exists:** `server/internal/api/` (`server.go` and domain handlers) already exposes ~85 endpoints covering books, series, collections, authors, external libraries, metadata enrichment, pronunciation scanning/lexicons/scripts/proposals/hotfixes, TTS rendering, forced alignment, packaging, jobs, SSE events, discovery, users, and requests.
- **Keep Python `varrovox` focused on local ML/media work:** `varrovox` (`pyproject.toml` → `varrovox/cli.py`) stays the local pipeline & remote render worker CLI (`extract`, `render`, `align`, `worker`, `agent`). The new Go binary **`vv`** (`server/cmd/vv/`) is the fast, zero-Python server control CLI.
- **CLI beats a massive MCP schema for library management:** Coding and desktop agents use shell CLIs with near-zero context overhead, compose cleanly with `jq` / local files / web lookup, and benefit from `--json`, compact listings, `--dry-run`, and `--wait`. If a chat-only client ever needs MCP later, `vv mcp` can wrap the exact same `server/internal/cli` client.
- **No SSH required, defense-in-depth over the public internet:** Personal API tokens work identically in `none`, `proxy`, and `cloudflare` auth modes—directly over LAN/Tailscale or through `https://books.example.com` paired with a Cloudflare Access Service Token.

---

## 2. Scope

### In Scope (v1)
1. **Scoped Personal API Tokens (Go server + SQLite):**
   - `api_tokens` table storing SHA-256 hashes (`vv_<43-char base64url>` raw secret shown once at creation).
   - `Authorization: Bearer vv_...` authentication in `server/internal/auth/auth.go` with `read` and `write` scopes, inheriting the owning user's `IsAdmin` and `AllowedTags` permissions.
   - Strict security & anti-escalation guardrails (fail-closed `Authorization` parsing, `DefaultUserID` mode isolation, explicit CF Service Token JWT rejection when no bearer token is supplied, blocking ALL `/api/me/sync*` routes and `/api/me/tokens` mutations for API-token sessions).
   - Token management API (`/api/me/tokens`), plus `GET /api/jobs/{id}` and optional `?limit=` on `GET /api/jobs` for clean async job tracking.
2. **Quiet Shelf Web UI (`ApiTokensDialog.svelte`):**
   - Linked from `ManageSheet.svelte` under `"Server and activity"` (`"API tokens"`, admin-focused in UI to keep reader/kid shelves uncluttered while `/api/me/tokens` works for any authenticated user), with `Dialog.svelte` managing the back-stack automatically.
   - List active tokens (prefix, scope, last used, expiry), create new tokens with one-time copy reveal + ready-to-paste `vv config init` snippet (cleared immediately on dialog close), and revoke tokens with confirmation.
3. **Go CLI (`vv` — `server/cmd/vv/` + `server/internal/cli/`):**
   - Single static binary built with zero new Go dependencies (reusing Go stdlib + promoting existing `BurntSushi/toml` and `mattn/go-isatty` in `server/go.mod`).
   - Custom interspersed flag parser so global and subcommand flags work in any position (before or after positional arguments, stopping strictly at `--`).
   - Named profiles (`${XDG_CONFIG_HOME:-~/.config}/varrovox/config.toml`, dir `0700`, file `0600` atomic write) supporting `url`, `token`, and optional Cloudflare Access Service Token headers (`cf_client_id`, `cf_client_secret`).
   - LLM-ergonomic defaults: auto-JSON when non-TTY, unwrapped JSON arrays for list commands, `--json`/`--table`/`--fields`/`--limit` filters, predictable exit codes (`0/1/2/3/4/5/6`), `--dry-run` on mutations, race-free `--wait` via SSE + polling fallback (with unbounded line reading for large `scan.json` payloads), read-modify-write `lexicon set/remove` and `users upsert`, idempotent `series ensure`, chunked upload with cleanup on error, and a host-locked `vv api <METHOD> <path>` raw escape hatch.
4. **Companion Agent Skill (`contrib/skills/varrovox/SKILL.md`):**
   - Concise operational playbook teaching any LLM agent the `vv` conventions and multi-step library recipes.

### Out of Scope for v1 (Cleanly Enabled Later)
- `vv mcp` stdio MCP server mode (can wrap `server/internal/cli.Client` later).
- Fine-grained per-endpoint/per-book token ACLs beyond `read` vs. `write` + user role/tags.
- Server-side SQL pagination/search query params on `GET /api/books` (v1 filters client-side on the existing endpoint).

---

## 3. Part 1 — Scoped Personal API Tokens & Server Changes

### 3.1 Token Format & SQLite Schema (`server/internal/db/tokens.go`)

- **Raw token format:** `vv_` + 43 chars of `base64.RawURLEncoding` over 32 bytes from `crypto/rand` (256 bits of entropy).
- **Display prefix:** first 12 characters of the raw token (e.g. `vv_8fK2a9LmN`), stored in plaintext so users can identify tokens without exposing the secret.
- **Stored hash:** lowercase hex SHA-256 of the full raw token (`token_hash TEXT NOT NULL UNIQUE`). Raw secret is **never** persisted or logged.
- **Per-user cap:** Maximum 100 active (non-revoked) tokens per user.

```sql
CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    scope TEXT NOT NULL DEFAULT 'read', -- 'read' | 'write'
    created_at TEXT NOT NULL,
    last_used_at TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '', -- RFC3339 UTC or '' for never
    revoked_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);
```

- **Expiry checking:** Compare `expires_at` in Go via `time.Parse(time.RFC3339, row.ExpiresAt)` (not lexical SQL string comparison). Treat malformed non-empty timestamps as expired (fail closed).
- **Throttled `last_used_at`:** Mirror `shouldTouchSeen` / `markSeen` in `users.go` with an in-memory per-token-ID timestamp map updating synchronously at most once per minute (no background goroutines racing with `db.Close()`). Clean up map entries on `RevokeAPIToken` and `DeleteUser`.
- **User deletion cleanup:** `DeleteUser(id)` in `users.go` also deletes/revokes rows in `api_tokens` for that `user_id` so deleted users' tokens stop working immediately.

### 3.2 Authentication & Scope Enforcement (`server/internal/auth/auth.go`, `server/internal/api/server.go`)

Add optional token metadata to `auth.User`:
```go
type User struct {
    // ... existing fields ...
    TokenID    string `json:"token_id,omitempty"`
    TokenScope string `json:"token_scope,omitempty"` // "" (interactive) | "read" | "write"
}
```

**Request auth flow in `Authenticator.Authenticate(r)`:**
1. Check `strings.TrimSpace(r.Header.Get("Authorization"))`. If non-empty:
   - Parse `<scheme> <credential>` (splitting on whitespace; case-insensitive `Bearer`).
   - **Fail closed:** If scheme is not `Bearer`, credential is empty, `a.DB == nil`, or hash lookup returns no active/unexpired token, immediately return `401 Unauthorized` (never fall through to `none`, `proxy`, or `cloudflare` auth).
   - **Cross-mode `DefaultUserID` guard:** Reject `tok.UserID == DefaultUserID` with `401 Unauthorized` whenever `a.Mode != "" && a.Mode != "none"` (prevents a leftover local-mode `"default"` token from becoming an undeletable admin in `cloudflare`/`proxy` mode).
   - **No user auto-creation:** Look up the owning user with `a.DB.GetUser(tok.UserID)` (NEVER `resolveDBUser` / `EnsureUser`). If `row == nil`, fail closed with `401 Unauthorized`.
   - Compute `envAdmin := a.IsEnvAdmin(row.ID)`, `isAdmin := row.Role == "admin" || envAdmin || ((a.Mode == "" || a.Mode == "none") && row.ID == DefaultUserID)`, `role := "reader"` (or `"admin"` if `isAdmin`), `canDiscover := isAdmin || row.CanDiscover`.
   - Touch `last_used_at` (throttled), populate `User.TokenID = tok.ID` and `User.TokenScope = tok.Scope`, and return the user.
2. If `Authorization` is empty: run the existing `none` / `proxy` / `cloudflare` flow.
   - **Cloudflare Service Token hardening (`CFJWTVerifier.Verify`):** Parse `CommonName string \`json:"common_name"\`` in JWT claims and explicitly reject any JWT with `claims.CommonName != ""` (`"Cloudflare service token requires an API bearer token"`), guaranteeing a CF Service Token alone can never authenticate as a Varrovox user even if `sub` is present.

**Middleware & handler enforcement (`Server.Handler()` + handlers):**
- **Read-only scope:** If `user.TokenScope == "read"` and `r.Method` is not `GET`, `HEAD`, or `OPTIONS`, return `403 Forbidden` (`"API token is read-only"`).
- **Anti-escalation & credential-isolation boundary (when `user.TokenID != ""`):**
  - Block **all** requests under `/api/me/sync` (`GET /api/me/sync` and `POST /api/me/sync/rotate`) with `403 Forbidden`—because `GET /api/me/sync` both mints a sync token on first call and exposes a permanent, Cloudflare-Access-bypassing write credential.
  - Block mutations (`POST`, `DELETE`, `PUT`, `PATCH`) under `/api/me/tokens` with `403 Forbidden` (`"API tokens cannot create or revoke tokens; use an interactive session"`). `GET /api/me/tokens` remains allowed to inspect non-secret metadata.
  - Enforce both in `Server.Handler()` (using `path.Clean(r.URL.Path)`) **and** defense-in-depth directly inside `handleGetMySync`, `handleRotateMySync`, `handleCreateMyToken`, and `handleRevokeMyToken`.
  - Set `Cache-Control: no-store` on `/api/me/tokens*` and `/api/me/sync*` responses.
  - Note: An admin's `write` token intentionally inherits admin capabilities (including `/api/users` management via `vv users`); reader `write` tokens remain bound by all existing `requireAdmin`, `authorizeBook`, and `AllowedTags` checks.
- **CORS dev header:** Add `Authorization` to `Access-Control-Allow-Headers` when `VARROVOX_DEV_ORIGIN` is configured.
- **Unchanged invariants:** `contentSecurityPolicy` (`script-src 'self'`) and `http.NewCrossOriginProtection()` remain strictly unchanged.

### 3.3 Cloudflare Access Topology (`books.example.com`)

No server-side bypass of Cloudflare Access is required:
- **LAN / Tailscale / SSH-local:** `vv` connects to `http://<host>:8080` and sends `Authorization: Bearer vv_...`.
- **Public internet (`https://books.example.com`):** Create a Cloudflare Access Service Token (`CF-Access-Client-Id` / `CF-Access-Client-Secret`) and add a **Service Auth** policy to the existing `Varrovox` Access app. `vv` sends both the CF Service Token headers (passing Cloudflare edge) and `Authorization: Bearer vv_...` (identifying the exact Varrovox user and scope). Neither secret alone grants remote access.

### 3.4 New & Updated Server Endpoints

| Method & Path | Auth | Behavior |
|---|---|---|
| `GET /api/me/tokens` | Any authenticated user | Lists current user's active (non-revoked, non-expired) tokens: `id`, `name`, `token_prefix`, `scope`, `created_at`, `last_used_at`, `expires_at`. Never returns hashes or raw secrets. Sets `Cache-Control: no-store`. |
| `POST /api/me/tokens` | Interactive session only (`TokenID == ""`) | Body: `{"name": "...", "scope": "read"\|"write", "expires_in_days": 0\|N}`. Validates name (1–80 chars), scope, expiry (`0..3650` days), and active cap (100). Returns `201 Created` with token metadata + one-time `"token": "vv_..."`. Sets `Cache-Control: no-store`. |
| `DELETE /api/me/tokens/{id}` | Interactive session only (`TokenID == ""`) | Revokes token `{id}` where `id = ? AND user_id = ? AND revoked_at = ''`. Returns `200 {"ok": true}` or `404` when `RowsAffected == 0`. Sets `Cache-Control: no-store`. |
| `GET /api/jobs/{id}` | Any authenticated user | Returns a single `db.JobRow`. For non-admins, returns `404` if `j.BookSlug == ""` or `!s.canAccessSlug(user, j.BookSlug)` and sanitizes via `sanitizeJobForUser` (matching `handleListJobs`). |
| `GET /api/jobs` *(minor update)* | Existing | Accepts optional `?limit=N` (default `50`, clamped `1..200`). |
| `GET /api/meta` *(minor update)* | Existing | Existing `current_user` payload automatically includes `token_id` and `token_scope` when authenticated via API token, powering `vv whoami`. |

---

## 4. Part 2 — Web UI (`ApiTokensDialog.svelte`)

- **Icon:** Add a Quiet Shelf `key` icon (24×24, `stroke-width="1.75"`, round caps/joins) to `web/src/lib/ui/icons.ts`.
- **Entry point:** Add an `"API tokens"` row (meta `"Tools and automation"`) to `web/src/shell/ManageSheet.svelte` under `"Server and activity"` (admin-only in the UI so household/kid reader menus stay clean per `PRODUCT.md`, while `/api/me/tokens` still works for any authenticated user). Gate on `{#if !isOffline}` via `showAdminSections`.
- **Back-stack wiring (`web/src/App.svelte`):** Add `tokensOpen` state (`Dialog.svelte` owns `pushBackLayer` automatically).
- **Dialog design (`web/src/shell/ApiTokensDialog.svelte`):**
  - Reuses Quiet Shelf primitives (`Dialog`, `Button`, `Field`, `RadioList`, `ConfirmDialog`, `Skeleton`, `focusAfterRowRemoval`), sentence-case copy, 44×44 px touch targets, accessible live announcements, and zero env-var/schema jargon.
  - **Lifecycle hygiene:** Reloads the token list every time the dialog opens (so `last_used_at` stays fresh) and **clears the one-time raw `vv_...` token from component state immediately on close**.
  - **Create section:** Name field (e.g. `"MacBook CLI"` or `"Library assistant"`), Scope `RadioList` (`Read only` vs `Read and write` with plain-English hints), Expiration `Field as="select"` (`Never`, `30 days`, `90 days`, `1 year`), and `"Create token"` button.
  - **One-time reveal card:** Shown immediately after creation with the raw `vv_...` token, `"Copy token"` button, `"Copy setup command"` button (`vv config init --url <origin> --token-stdin`), and a clear notice that the secret won't be shown again. When `auth_mode === 'cloudflare'`, includes a short plain-English note that remote access also uses a Cloudflare service token.
  - **Active tokens list:** Shows each token's name, masked 12-char prefix (`vv_8fK2a9LmN…`), scope label, last-used / created / expiry metadata, and a `"Revoke"` button backed by `ConfirmDialog`.

---

## 5. Part 3 — Go CLI (`vv`)

### 5.1 Package Layout & Build

- `server/cmd/vv/main.go` — CLI entrypoint, dispatch, exit-code mapping.
- `server/internal/cli/flags.go` — Zero-dependency interspersed flag parser/normalizer supporting global + command flags anywhere relative to positional args (stopping strictly at `--`), repeatable flags, and explicit set-tracking (`changed` map) so boolean/optional flags never accidentally overwrite defaults.
- `server/internal/cli/config.go` — Profile config loading/saving (`${XDG_CONFIG_HOME:-~/.config}/varrovox/config.toml`, dir `0700`, atomic `0600` write), secret redaction, and flag/env/profile precedence.
- `server/internal/cli/client.go` — HTTP client (no global short timeout; per-request contexts), auth + optional CF Service Token headers, cross-host redirect rejection (`CheckRedirect`) with Cloudflare login `302`/HTML → exit code `3`, typed API errors, multipart & 32 MiB chunked upload helpers (with `DELETE /api/uploads/{id}` cleanup on failure + duplicate-basename detection), and race-free SSE job/scan watcher using `bufio.Reader.ReadBytes('\n')`.
- `server/internal/cli/format.go` — TTY-aware table/JSON renderer, unwrapped JSON list output, `--fields` projection, compact book summaries, structured JSON stderr errors.
- `server/internal/cli/cmd_*.go` — Focused command groups (`config`, `books`, `series`, `collections`, `authors`, `audio`, `lexicon`, `script`, `libraries`, `metadata`, `jobs`, `discover`, `requests`, `users`, `api`).
- `Makefile`: add `build-cli` (`bin/vv`) and `install-cli` (`~/.local/bin/vv`), and include `build-cli` in `build`. Promote `BurntSushi/toml` and `mattn/go-isatty` to direct deps via `go mod tidy` (zero new modules).

### 5.2 Configuration & Precedence

Config path: explicitly resolve `${XDG_CONFIG_HOME:-~/.config}/varrovox/config.toml` (not `os.UserConfigDir()` which differs on macOS).

```toml
default_profile = "home"

[profiles.home]
url = "https://books.example.com"
token = "vv_..."
cf_client_id = ""
cf_client_secret = ""

[profiles.local]
url = "http://localhost:8080"
```

Precedence (highest wins):
1. CLI flags (`--profile`, `--url`, `--token`, `--cf-client-id`, `--cf-client-secret`)
2. Environment variables (`VARROVOX_PROFILE`, `VARROVOX_URL`, `VARROVOX_TOKEN`, `VARROVOX_CF_CLIENT_ID`, `VARROVOX_CF_CLIENT_SECRET`)
3. Active profile in `config.toml`

Secret hygiene:
- `vv config show` redacts `token` (first 12 chars + `…`) and `cf_client_secret` (`****`) unless `--show-secrets` is passed.
- `vv config init` supports `--token-stdin` (reading from stdin or an interactive prompt) in addition to `--token` so secrets don't have to appear in shell history.

### 5.3 LLM-First Ergonomics & Safety

- **Output format:**
  - Interactive TTY → aligned human tables / concise summaries.
  - Non-TTY / piped → clean JSON (overridable with `--json` or `--table`).
  - List commands unwrap server envelopes (`{"books": [...]}` → `[...]`) so `--fields` and `jq` compose uniformly across all commands.
  - Raw-text endpoints (`vv books annotations <slug> --export-md`) output raw Markdown directly without JSON wrapping even when non-TTY.
  - `--fields a,b,c` projects arbitrary top-level keys on JSON objects and arrays of objects.
- **Context-budget protection:**
  - `vv books list`: client-side filters `--query` (matches slug, title, subtitle, author, series, narrator, isbn, tags), `--author`, `--series`, `--tag`, `--unassigned` (no series), `--audio-source tts|imported|none` (where `none` is derived: `audio_source == "tts" && rendered_chapters == 0 && !has_alignment && !has_external_audio`), `--needs-audio` (`has_epub && audio_source == "tts" && (chapter_count == 0 || rendered_chapters < chapter_count)`), `--extracted`, `--missing`, `--sort title|author|added|updated`, `--limit N`. Emits compact summary records by default (pass `--full` for raw `BookRow`).
  - `vv audio scan <slug>`: supports `--section` (`unknown` [alias `unknowns`], `heteronyms`, `numeric`, `refs`, `symbols`, `id_issues`) and `--limit N`.
  - `vv script get <slug> <chapter-file>`: omits `raw_script` by default (pass `--raw` to include it).
  - `vv books sync`: returns a concise count summary by default (pass `--full` for the entire books array).
- **Predictable exit codes:**
  - `0` — success
  - `1` — runtime / server / network error
  - `2` — invalid CLI usage / flags
  - `3` — auth / permission error (`401` / `403`, or Cloudflare Access login `302`/HTML redirect)
  - `4` — resource not found (`404`)
  - `5` — conflict / precondition (`409`, e.g., external EPUB needs `vv books prepare` first)
  - `6` — async job failed or cancelled while waiting (`--wait`)
  - When JSON mode is active, errors emit `{"error": "...", "status": 403}` to stderr.
- **Race-free async `--wait`:**
  - For job-spawning commands (`books import`, `books import-audio`, `books prepare`, `audio scan --run`, `audio prep`, `audio render`, `audio align`, `audio package`, `audio hotfix`, `metadata enrich`, `discover import`):
    - Unwraps `.job` for enveloped responses (`prepare`, `hotfix`), exiting `0` immediately when `ready: true` or `job == null`.
    - Opens `GET /api/events` **first** (waiting for HTTP `200 text/event-stream` headers so `Hub.Subscribe()` is active), **then** calls `GET /api/jobs/{id}` to catch fast already-terminal jobs.
    - Reads SSE lines with `bufio.Reader.ReadBytes('\n')` (no 64 KiB cap—safe for multi-MB `scan` results), matches `event: job_updated` for that `id`, prints concise progress to stderr, polls `GET /api/jobs/{id}` every 10s as a safety net against dropped SSE events, and exits `0` on `"done"` or `6` on `"failed"` / `"cancelled"`.
  - For `vv libraries scan --wait`: subscribes to `library_scan_progress` SSE and polls `GET /api/libraries` until all targeted roots finish scanning (or sends `{"root_id": ..., "sync": true}` when `--sync` is explicitly requested).
- **Safety rails (`--dry-run`):**
  - Supported on: `books delete` (inspects `origin` and reports permanent delete vs. hide-and-clear-sidecar), `books bulk`, `books update`, `books set-series`, `series merge`, `series delete`, `series set-books`, `collections delete`, `authors merge`, `authors swap-narrator`, `libraries reorganize`, `libraries accept-all-matches`, `audio revert-tts`, `lexicon set`, `lexicon remove`, `users upsert`, `users delete`.
- **Correctness helpers over server endpoints:**
  - `vv series merge <from-slug> --into <to-slug>` and `vv authors merge <from-slug> --into <to-slug>` map `--into` to the URL target `{slug}` and `<from-slug>` to `{"source_slug": ...}` (avoiding merge-direction inversion).
  - `vv lexicon set` / `remove`: read-modify-write via `GET` + `PUT` with case-insensitive word matching (mirroring `UpsertBookLexiconEntry`), properly clearing `ipa` map when setting flat `--ipa` (or supporting `--ipa b=...,a=...`), supporting `--example`, and gracefully initializing a new shared lexicon doc when `GET /api/lexicons/{name}` returns `404`.
  - `vv users upsert`: fetches `GET /api/users` first and preserves omitted `display_name`, `role`, `allowed_tags`, and `can_discover` for existing users so partial updates never wipe a child's shelf tags.
  - `vv books link <slug> <target-slug>`: inspects both books to send `{"audio_slug": ...}` or `{"epub_slug": ...}` automatically (also accepts explicit `--audio` / `--epub`).
  - `vv audio hotfix`: accepts `--chapter` as either 1-based index or chapter filename and auto-resolves the pair (`chapter_index` + `chapter_file`) from `GET /api/books/{slug}`.
  - `vv api <METHOD> <path>`: strictly requires `<path>` to start with `/` (rejecting `//`, schemes, or hosts) and sets `CheckRedirect` to reject cross-host redirects so bearer and CF tokens can never be exfiltrated.

### 5.4 Command Reference (v1)

| Group | Subcommands (verified against `server/internal/api/`) |
|---|---|
| **Setup & Info** | `vv health`, `vv whoami` (uses `GET /api/meta` → `current_user`), `vv config init [--url --token --token-stdin --cf-client-id --cf-client-secret --profile]`, `set`, `show [--show-secrets]`, `profiles`, `use <name>` |
| **Books** | `vv books list [filters]`, `get <slug>`, `import <epub> [--slug --wait]`, `import-audio <files...> [--title --author --narrator --slug --wait]` (chunked 32 MiB upload w/ cleanup), `prepare <slug> [--wait]`, `update <slug> [--title --subtitle --author --narrator --series --series-index --clear-series --year --genre --isbn --description --voice --lang --speed --tags --add-tag --remove-tag --lexicons --unlock --dry-run]`, `set-series <slug> (--series <name> [--index N] \| --clear) [--dry-run]`, `bulk --slugs a,b (--series ... [--auto-number --start-index N] \| --clear-series \| --add-collection <slug> \| --remove-collection <slug> \| --author <name> [--narrator <name>] \| --swap-author-narrator \| --add-tag <t> \| --remove-tag <t> \| --hide \| --unhide) [--dry-run]`, `link <slug> <target-slug> [--audio ... \| --epub ...]`, `unlink <slug>`, `hide <slug>`, `unhide <slug>`, `delete <slug> [--dry-run]`, `sync [--full]`, `cover <slug> <image>`, `fetch-summary <slug>`, `annotations <slug> [--export-md]` |
| **Series** | `vv series list`, `get <slug>`, `create <name> [--description]`, `ensure <name> [--description]`, `update <slug> [--name --description]`, `delete <slug> [--dry-run]`, `merge <from-slug> --into <to-slug> [--dry-run]`, `set-books <slug> <book[:seq]... \| --file -> [--replace-all --dry-run]`, `sync-order <slug> [--apply]` (preview-only unless `--apply`), `tag <slug> [--add ... --remove ...]` |
| **Collections** | `vv collections list`, `get <slug>`, `create <name> [--kind --description --private \| --shared=false --collapse]`, `update <slug> [--name --description --kind --shared --collapse]`, `delete <slug> [--dry-run]`, `add <slug> [--book ... --series ...]`, `remove <slug> [--book ... --series ...]` (JSON body on DELETE), `tag <slug> [--add ... --remove ...]` |
| **Authors** | `vv authors list`, `get <slug>`, `update <slug> [--name --bio]`, `merge <from-slug> --into <to-slug> [--dry-run]`, `swap-narrator <slug> --replacement-author <name> [--dry-run]` |
| **Audio & Prep** | `vv audio voices`, `scan <slug> [--run --wait --section ... --limit N]`, `prep <slug> [--wait]`, `proposals <slug>`, `apply-proposal <slug> <id> [--accept \| --reject]`, `render <slug> [--only 1,2 --priority --wait]`, `align (<slug...> \| --ready) [--audio <files...> --epub <file> --narrator ... --force --no-cache --wait --dry-run]`, `hotfix <slug> (--word <w> [--ipa --respell --say --ph --example --note --case] \| --seg <id> --text <str> \| --seg <id> --skip) [--chapter <idx\|file>] [--no-rerender --wait]`, `package <slug> [--mp3 --no-readaloud --readaloud-only --no-publish --auto-export --wait]`, `revert-tts <slug> [--dry-run]`, `say <slug> <text> [--raw --out file.wav]`, `proof <slug> [--no-compare --out file.wav]` |
| **Lexicons** | `vv lexicon list`, `get (<slug> \| --shared <name>)`, `set (<slug> \| --shared <name>) <word> [--ipa ... --respell ... --say ... --ph ... --example ... --note ... --case] [--dry-run]`, `remove (<slug> \| --shared <name>) <word> [--dry-run]`, `recommended <slug>` |
| **Scripts** | `vv script get <slug> <chapter-file> [--raw]`, `patch <slug> <chapter-file> --seg <id> (--text <str> \| --skip \| --restore)` |
| **External Libraries** | `vv libraries list`, `scan [--root <id> --sync --wait]`, `cleanup`, `matches`, `accept-match <id>`, `dismiss-match <id>`, `accept-all-matches [--dry-run]`, `hidden`, `reorganize [--dry-run]` |
| **Metadata** | `vv metadata search <slug> [--query ...]`, `apply <slug> [--json-file - \| flags]`, `enrich [--slugs ... --series ... --scope ... --provider ... --overwrite --fields-list ... --wait]`, `stats` |
| **Jobs** | `vv jobs list [--status ... --book ... --limit N]`, `get <id>`, `watch <id>`, `retry <id>`, `cancel <id>`, `cancel-queued`, `remove <id>`, `clear [--status ...]` |
| **Discover & Requests** | `vv discover search <query>`, `detail (--gutenberg <id> \| --ol <work-id>) [--title --author --year --isbn]`, `import <gutenberg-id> [--title --author --request-id --wait]`, `vv requests list`, `create`, `update <id>`, `delete <id>` |
| **Users** | `vv users list`, `upsert <id> [--name --role --tags --can-discover=true\|false\|default --dry-run]`, `delete <id> [--dry-run]` |
| **Raw Escape Hatch** | `vv api <METHOD> <path> [-d <json> \| --data-file <path> \| -H k:v]` (strict relative `/...` paths only) |

---

## 6. Part 4 — Companion LLM Skill (`contrib/skills/varrovox/SKILL.md`)

Ship a concise, action-oriented `SKILL.md` in `contrib/skills/varrovox/SKILL.md` (with instructions to symlink into `~/.agents/skills/varrovox` or `~/.claude/skills/varrovox`) covering:
- Checking connectivity & token scope first (`vv whoami`).
- Context-friendly discovery (`vv books list --unassigned --fields slug,title,author,series,audio_source` before fetching full book details).
- Safe mutation habits (use `--dry-run` before merges/bulk/deletes; verify series reading order via `series sync-order` before applying).
- Step-by-step recipes for series organization, author/narrator swaps, external library match triage, pronunciation scan/lexicon/hotfix workflows, and preparing + rendering/aligning audio with `--wait`.

---

## 7. Verification Plan

1. **Go DB, Auth & API tests (`server/internal/db/`, `server/internal/auth/`, `server/internal/api/`):**
   - Token creation, SHA-256 lookup, revocation (`404` on already-revoked/wrong-user), expiry (Go RFC3339 parsing), per-user cap, user-deletion cascade, synchronous throttled `last_used_at`.
   - `Authorization: Bearer vv_...` working across `none`, `proxy`, and `cloudflare` auth modes.
   - Fail-closed `401` on invalid/revoked/expired/malformed `Authorization` headers (even in `none` mode), deleted owning user, and `"default"` token in `cloudflare`/`proxy` mode.
   - Explicit rejection of Cloudflare Service Token JWTs (`common_name` present) without an API bearer token.
   - `403` when a `read` token attempts mutations, and `403` anti-escalation when *any* API token attempts `/api/me/sync*` (including `GET`), `POST /api/me/tokens`, or `DELETE /api/me/tokens/{id}`.
   - `Cache-Control: no-store` on `/api/me/tokens*` and `/api/me/sync*`.
   - Reader `write` token constrained by `requireAdmin` and `AllowedTags`.
   - `GET /api/jobs/{id}` access control & sanitization for non-admins (including empty `BookSlug`), plus `GET /api/jobs?limit=`.
   - Existing `hardening_test.go` CSP/CSRF assertions continue passing.
2. **Go CLI tests (`server/internal/cli/`):**
   - Interspersed flag parser tests (global + subcommand flags before/after positionals, repeatable flags, `--` separator, explicit changed-flag tracking).
   - Config precedence (flags > env > profile), explicit XDG path, `0700`/`0600` permissions, and `config show` redaction.
   - End-to-end command tests against an in-memory `api.Server` handler (`http.RoundTripper`, sandbox-safe): `whoami`, `books list` filters + derived `--audio-source none` + `--fields`, `series ensure`/`merge`/`set-books`, `lexicon set/remove` (dialect map vs flat IPA + new shared lexicon), `users upsert` preserving `allowed_tags`, `--dry-run`, `jobs watch` / `--wait` over SSE (including >100 KiB `scan` event payload and fast-finish race), `vv api` host-lock & CF `302` → exit `3`, and exit code mapping (`0/2/3/4/5/6`).
3. **Frontend & Full Build Verification:**
   - `npm --prefix web run check` (0 errors, 0 warnings)
   - `cd server && go test -race ./...`
   - `make build` (producing `bin/varrovox-server` and `bin/vv`)
