# Remote Pull-Based Worker Spec (`varrovox agent`)

> **Status:** Ready for implementation (handoff spec)  
> **Primary goal:** Allow an always-on low-power server (e.g., Intel Arc A310, ~5.6× RT, or CPU-only NAS) to transparently delegate chapter rendering to an outbound pull-based worker daemon running on faster hardware (e.g., an **Apple Silicon Mac running Kokoro MLX/MPS** or a workstation GPU)—with seamless automatic fallback to the local worker when the remote machine sleeps or disconnects, and full reusability for ephemeral **Vast.ai / cloud GPU** workers later.

---

## 1. Why Pull-Based & Why It Fits `varrovox` Cleanly

A laptop sleeps, changes IPs, and leaves the home network; the library server stays online 24/7. A **pull-based worker** connects outbound to the server whenever awake—no inbound SSH/ports into the laptop and no brittle live SMB/NFS mounts.

Existing codebase seams that make this clean and small:
- **Chapter-by-chapter dispatch already exists:** `server/internal/jobs/jobs.go` (`runOne` → `case "render"`, lines 590–665) already invokes `m.Worker.Render(ctx, j.BookSlug, []int{chIdx}, onProgress)` **one chapter at a time**, with SQLite checkpointing (`params["completed_chapters"]`), high-priority chapter-first preemption, cancellation, and SSE publishing.
- **Worker abstraction already exists:** `server/internal/worker/worker.go` defines `ConversionWorker` specifically for swapping local vs. remote compute.
- **M4A-only packaging already works:** `varrovox/package.py` (`book.existing_chapter_source(i)`, line 137) accepts `out/audio/<stem>.m4a` without requiring raw `.wav` files, so the remote worker only uploads compact 64 kbps mono AAC `.m4a` files (~3–8 MB/chapter) rather than 50+ MB WAVs.
- **Per-chapter alignment merge already has a canonical schema:** `varrovox/render.py` (`_merge_and_write_alignment`, lines 164–203) atomically merges single-chapter records into `out/alignment.json`.

---

## 2. Scope

### In Scope (v1)
1. **Go `RemoteBroker` + `HybridWorker`** (`server/internal/worker/remote.go`) behind `ConversionWorker`:
   - Local-only fast ops (`Extract`, `Scan`, `Prep`, `Say`, `Proof`, `Package`, `ImportAudio`) continue executing directly via `LocalWorker`.
   - `Render` delegates single-chapter calls to an online remote worker via `RemoteBroker` when one is connected and matches required capabilities; **automatically falls back to `LocalWorker`** if no remote worker is connected, if the Mac fails with `retryable: true`, or if its lease times out mid-chapter.
2. **Authenticated `/worker/*` HTTP API** (`server/internal/api/worker_remote.go`):
   - Bearer-token authenticated, **fail-closed** when `VARROVOX_WORKER_TOKEN` is unset.
   - Long-poll claim, per-chapter `.tar.gz` input bundle download, heartbeat + live progress forwarding + cancel signaling, atomic `.m4a` + alignment JSON upload, and explicit fail/release endpoint.
3. **Python pull-worker daemon (`varrovox/agent.py` + `varrovox agent` CLI):**
   - Reuses `_ModelPool` and `render_chapter()` / `encode_chapter_m4a()` from `varrovox/worker.py` and `varrovox/render.py`, keeping a warm local Kokoro MPS model and local phoneme audio cache (`cache/`) on the Mac SSD.
   - macOS ergonomics: `caffeinate -i` only while a lease is active, optional `--ac-only` battery guard (`pmset -g batt`), and `--idle-timeout` model unloading (`pool.release_tts()`).
   - Ready-to-use `launchd` user agent template (`contrib/com.varrovox.agent.plist`).
4. **Minimal Web UI status visibility:**
   - Expose connected remote worker summary in `GET /api/meta` (admin-visible or summary count) so the UI/Settings can show when the Mac worker is online/active.

### Out of Scope for v1 (Enabled Cleanly by This Design)
- Remote `align` / `prep` delegation (can reuse the exact same lease protocol later).
- New TTS engines (`Qwen3-TTS` MLX, `Fish Audio Drama 3` mood anchors) — enabled cleanly via the `capabilities` field and a `require_remote` routing policy when those engines are added.
- Vast.ai orchestration scripts — Vast.ai containers will simply run `varrovox agent --url ... --token ...`.

---

## 3. Security, Networking & Auth

### Endpoint Placement & Auth
- Mount all worker endpoints under **`/worker/*`** (outside `/api/*`, mirroring `/opds/*`, `/kosync/*`, and `/kobo/*` in `server/internal/api/api.go` lines 321–348).
- Add config field `WorkerToken string` (`VARROVOX_WORKER_TOKEN`) and optional `WorkerLeaseTimeout time.Duration` (`VARROVOX_WORKER_LEASE_TIMEOUT`, default `60s`) to `server/internal/config/config.go`.
- **Fail-closed:** If `WorkerToken == ""`, `/worker/*` returns `404 Not Found` (feature completely disabled).
- Every `/worker/*` request MUST include `Authorization: Bearer <token>`, compared with `crypto/subtle.ConstantTimeCompare`.
- **Body size limit (`server/internal/api/api.go` `Handler()`):** Keep `maxJSONBodyBytes` for JSON endpoints, and allow up to `maxChapterUploadBytes = 64 << 20` (64 MiB) specifically on `POST /worker/leases/{id}/result`.
- **CSRF check:** Non-browser bearer-token requests to `/worker/*` have no `Origin` header, so Go's `http.NewCrossOriginProtection()` allows them cleanly; verify in tests.
- **CSP invariant:** Do **not** modify `contentSecurityPolicy` (`script-src 'self'`).

### Network Deployment Choices (No Code Change Between Them)
1. **LAN / Tailscale direct (recommended when the worker is on LAN or Tailscale):** Point `varrovox agent` directly at `http://<server-lan-or-tailscale-ip>:8080` (requires publishing or proxying port 8080 on the LAN/Tailscale interface, keeping `/worker/*` off the public internet).
2. **Via `https://books.example.com` (works anywhere):** Add `/worker/*` to the Cloudflare Access bypass app (`Varrovox E-Reader Sync`), relying on a 32+ byte random `VARROVOX_WORKER_TOKEN` stored in your server `.env` (`chmod 600`).

---

## 4. Wire Protocol (`/worker/*`)

All JSON payloads use `Content-Type: application/json`.

### 4.1 `POST /worker/claim` (Long-Poll Work Claim + Presence Heartbeat)
Agent announces readiness and waits up to `wait_sec` (clamped `1..30`, default `25`) for a pending chapter lease.

**Request:**
```json
{
  "worker_id": "mac-m4-pro",
  "name": "Mac M4 Pro",
  "capabilities": ["kokoro-mps", "render"],
  "wait_sec": 25
}
```

**Responses:**
- `204 No Content`: No work available within `wait_sec`. Still refreshes worker's `last_seen` timestamp so `HybridWorker` knows an eligible worker is online (worker is considered online if `last_seen` within `45s` or actively holding a lease).
- `200 OK`: Lease assigned:
```json
{
  "lease_id": "uuid",
  "kind": "render",
  "slug": "book-slug",
  "chapter": 3,
  "chapter_file": "ch03.md",
  "title": "Chapter Three",
  "stem": "03-chapter-three",
  "lease_ttl_sec": 60,
  "bundle_url": "/worker/leases/<lease_id>/bundle"
}
```

### 4.2 `GET /worker/leases/{id}/bundle`
Streams a `.tar.gz` containing **only** the files required to render that single chapter:
- `book.toml`
- `segments.json` (if present in `books/<slug>/`)
- `lexicon.toml` (if present in `books/<slug>/`)
- `lexicons/<name>.toml` (only shared lexicons referenced in `book.toml`, resolved safely inside `LexiconsDir`)
- `script/<chapter_file>` (validated to stay strictly inside `books/<slug>/script/`)

Server verifies the lease exists, is active, and matches the requesting `X-Worker-Id` (or valid bearer token).

### 4.3 `POST /worker/leases/{id}/heartbeat`
Sent by the agent on `chapter_start` and every ~1–2s during synthesis (whenever `on_chunk` fires or at least every `15s` while encoding).

**Request:**
```json
{
  "event": "chapter_progress",
  "percent": 45,
  "title": "Chapter Three",
  "elapsed_s": 4.2
}
```
- Extends lease expiry by `WorkerLeaseTimeout` (60s).
- Translates `chapter_start` / `chapter_progress` into the exact `map[string]any` format `jobs.go` expects (`event`, `chapter`, `progress`, `total`, `title`, `percent`) and invokes `onProgress`.

**Response (`200 OK`):**
```json
{
  "ok": true,
  "cancelled": false
}
```
If the Go `ctx` for `Render(...)` was cancelled (user cancelled job, server shutting down, or lease expired), `cancelled` is `true` so the agent aborts synthesis immediately.

### 4.4 `POST /worker/leases/{id}/result`
Uploads the finished chapter audio and alignment metadata as `multipart/form-data`:
- Field `meta` (JSON):
  ```json
  {
    "file": "ch03.md",
    "index": 3,
    "title": "Chapter Three",
    "stem": "03-chapter-three",
    "wav_duration_ms": 412340,
    "duration_ms": 412380,
    "wall_s": 13.1,
    "chunks_new": 48,
    "chunks_cached": 2,
    "segments": [
      {"id": "p001-s0001", "kind": "paragraph", "start_ms": 600, "end_ms": 3420, "spine_index": 2, "spine_href": "ch03.xhtml"}
    ]
  }
  ```
- Field `audio` (binary file): encoded 64 kbps mono AAC `.m4a` (`+faststart`).

**Server-side validation & atomic persistence (critical):**
1. Reject if lease is unknown, expired, or cancelled (`409 Conflict`).
2. **Never trust client paths:** Re-derive target `stem` and `out/audio/<stem>.m4a` path strictly from the server's own lease record / `book.toml` (not from `meta.stem` or uploaded filename).
3. Write `out/audio/<stem>.m4a` to a temp file in `out/audio/` and `os.Rename` atomically.
4. Atomically merge the single chapter entry into `books/<slug>/out/alignment.json` under a per-book mutex in Go, preserving exact schema compatibility with `varrovox/render.py`'s `_merge_and_write_alignment` (`version: 1`, `sample_rate`, `voice`, `lang`, `speed`, `chapters` ordered by `book.toml` chapter list, `audio: "audio/<stem>.m4a"`).
5. Fire `onProgress` with `chapter_done` event (`event`, `chapter`, `total`, `title`, `audio`, `duration_ms`, `segments`, `wall_s`, `chunks_new`, `chunks_cached`) and resolve the blocked `RemoteBroker.RenderChapter` call cleanly.

### 4.5 `POST /worker/leases/{id}/fail`
**Request:**
```json
{
  "error": "MPS out of memory",
  "retryable": true
}
```
Immediately releases the lease and unblocks `HybridWorker.Render` to fall back to `LocalWorker` (when `retryable: true` and fallback is permitted) without waiting 60s for lease expiration.

---

## 5. Failure Modes & Edge Cases

| Scenario | Expected Behavior |
| --- | --- |
| **Mac is asleep when Render starts** | `RemoteBroker.HasOnlineWorker("render")` is `false` → `HybridWorker` calls `LocalWorker.Render` immediately (zero delay). |
| **Mac lid closes mid-chapter** | No heartbeat for `60s` → `RemoteBroker` expires lease, returns `ErrLeaseLost` → `HybridWorker` falls back to `LocalWorker.Render` for that chapter (and subsequent chapters until Mac reconnects). Zero half-written files on ZFS. |
| **User clicks Cancel or Priority-Play chapter 7** | `jobs.go` cancels `ctx` → `RemoteBroker` marks lease cancelled → next heartbeat returns `{"cancelled": true}` → Mac aborts chapter, discards temp dir, and immediately claims chapter 7. |
| **Mac wakes up mid-book while Arc A310 is rendering ch 4** | Mac registers via `/worker/claim`. Chapter 4 finishes on Arc A310; `jobs.go` starts chapter 5 → `HybridWorker` sees Mac online and dispatches chapter 5+ to Mac automatically! |
| **Multi-chapter `Render(ctx, slug, []int{1,2,3}, ...)` call** | `jobs.go` already splits into single-chapter `[]int{chIdx}` calls; if `HybridWorker.Render` ever receives `len(only) != 1`, either loop chapter-by-chapter or delegate to `LocalWorker`. |
| **Stale `.wav` left from an earlier local render** | On remote `.m4a` upload, remove any stale `books/<slug>/out/wav/<stem>.wav` so `package.py`'s `existing_chapter_source()` never picks an outdated WAV over the newly uploaded M4A! *(Important subtlety — verify in tests!)* |
| **Tar-slip / malicious archive paths** | Python agent rejects any tar member with absolute path, `..` traversal, symlink/hardlink, or non-regular file outside allowed subdirs. |

---

## 6. Files to Add / Modify

### Go Server (`server/`)
- `server/internal/config/config.go`: Add `WorkerToken` (`VARROVOX_WORKER_TOKEN`) and `WorkerLeaseTimeout` (`VARROVOX_WORKER_LEASE_TIMEOUT`).
- `server/internal/worker/remote.go` *(new)*: `RemoteBroker`, `HybridWorker`, `RemoteWorkerInfo`, lease state machine, atomic Go `alignment.json` merger, stale-WAV cleanup on M4A commit.
- `server/internal/worker/remote_test.go` *(new)*: Race-tested unit tests (claim/long-poll, heartbeat progress, cancel propagation, lease expiry → `LocalWorker` fallback, alignment merge parity, stale WAV removal).
- `server/internal/api/worker_remote.go` *(new)*: `/worker/claim`, `/worker/leases/{id}/{bundle,heartbeat,result,fail}` handlers, bearer-token auth middleware, bundle `.tar.gz` streaming, multipart result upload.
- `server/internal/api/worker_remote_test.go` *(new)*: Fail-closed auth tests, upload size limit, path-traversal/spoofed-stem rejection, full HTTP round-trip using `httptest.ResponseRecorder` (no TCP sockets — sandbox-safe!).
- `server/internal/api/api.go`: Register `/worker/*` routes, add `maxChapterUploadBytes` limit exception for `/worker/leases/.../result`, include remote worker status in `GET /api/meta`.
- `server/cmd/varrovox-server/main.go`: Wire `RemoteBroker` + `HybridWorker` when `cfg.WorkerToken != ""` (passing `LocalWorker` as the fallback).

### Python Agent (`varrovox/`)
- `varrovox/agent.py` *(new)*: Pull-worker loop using stdlib `urllib` or `httpx` (check existing `.venv` deps first so we add zero heavy dependencies!), safe tar unpack, `_ModelPool` + `render_chapter()` + `encode_chapter_m4a()`, progress heartbeat thread with cancel check, `caffeinate -i` context manager on macOS, `--ac-only` power check, idle model unload.
- `varrovox/cli.py`: Add `varrovox agent --url <URL> --token <TOKEN> [--name ...] [--ac-only] [--idle-timeout 300]`.
- `tests/test_agent.py` *(new)*: Unit tests for safe tar extraction (tar-slip rejection), heartbeat/cancel handling, AC power parsing, and mock end-to-end claim → render → upload flow.
- `contrib/com.varrovox.agent.plist` *(new)*: macOS `launchd` user-agent template.

### Frontend (`web/`) — Minimal Polish
- `web/src/lib/api.ts` & header/settings UI: Optionally show a subtle indicator when a remote worker (e.g., `Mac M4 Pro`) is connected/rendering.

---

## 7. Verification Plan (Before Committing)

Follow `AGENTS.md` build & test commands:
1. `npm --prefix web run check` (0 errors, 0 warnings)
2. `.venv/bin/python -m unittest tests.test_agent tests.test_roman tests.test_milestone1.TestPhonemesAndLexicon tests.test_milestone1.TestSegmentation tests.test_milestone1.TestScriptParsingAndLegacyCompat -v`
3. `cd server && go test -race ./...` (including `hardening_test.go` and new `remote_test.go` / `worker_remote_test.go`)
4. `make build`
5. **Live end-to-end smoke test:** Start `varrovox-server` locally with `VARROVOX_WORKER_TOKEN=devtoken`, run `varrovox agent --url http://127.0.0.1:8080 --token devtoken`, trigger a 1-chapter render via Web UI, verify live SSE progress + M4A + `alignment.json` + playback + `package --m4b`, then kill the agent mid-chapter and verify automatic fallback to `LocalWorker`.
