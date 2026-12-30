# Security Policy

## Supported Versions

Security fixes are applied to the `main` branch and the latest tagged release.

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Instead, use **GitHub Security Advisories** ("Report a vulnerability" under the **Security** tab of [varrovox/varrovox](https://github.com/varrovox/varrovox/security/advisories/new)) to disclose the issue privately.

Please include:
- A clear description of the issue and affected component (Go server, auth/tokens, EPUB/file ingestion, Python worker, remote worker agent, or PWA).
- Steps to reproduce or a minimal proof of concept.
- Any relevant configuration (`VARROVOX_AUTH_MODE`, proxy setup, Docker target, etc.).

As a side project maintained on a best-effort basis, response times may vary, but security reports affecting authentication, authorization, EPUB script isolation (CSP), or path traversal are prioritized.

## Security Model & Self-Hosting Notes

- **Built-in authentication by default (`VARROVOX_AUTH_MODE=local`):** Passwords are stored with Argon2id, sessions are opaque SHA-256-hashed tokens in SQLite delivered via `HttpOnly; SameSite=Lax` cookies (auto-setting `Secure` over HTTPS / trusted HTTPS proxies), and login/invite/password endpoints are rate-limited by both IP and account. External SSO (`cloudflare` or `proxy` with `VARROVOX_TRUSTED_PROXIES`) is auto-selected when configured. First-run admin creation requires a one-time setup code that is printed only to the server log (or seed the admin with `VARROVOX_INITIAL_ADMIN_*`), so reaching the port is not enough to claim a fresh instance. Never expose `VARROVOX_AUTH_MODE=none` to the public internet.
- **EPUB script isolation:** Untrusted EPUBs are rendered inside `foliate-js` iframes protected by a strict `Content-Security-Policy` (`script-src 'self'; form-action 'none'; base-uri 'none'`), server-side stripping of `<script>`, `<form>`, `<iframe>`, and `on*` attributes during extraction, and external link URI-scheme allowlisting in the reader.
- **External library browsing:** Set `VARROVOX_MEDIA_ROOT` (e.g., `/media` in Docker) whenever external libraries are mounted so the Admin UI folder browser and library registration stay confined to your media directory.
- **Remote worker tokens:** `/worker/*` endpoints are disabled (`404`) unless `VARROVOX_WORKER_TOKEN` is configured; use a strong random secret (32+ bytes), pass it via `VARROVOX_WORKER_TOKEN` or `--token-file` (avoid `--token` on the command line), and prefer LAN/Tailscale or TLS transport.
- **Scoped API tokens (`vv_...`):** Personal API tokens cannot access `/api/me/sync` e-reader credentials, mint/revoke API tokens, change passwords, or manage user login invites/sessions. Changing or resetting a password (web UI, reset link, or `--reset-password`) and an admin’s “Sign out all devices” also revoke that user’s API tokens and e-reader sync links.
- **External LLM APIs are strictly opt-in:** Auto-Prep defaults to `"local"` (non-LLM). Ambient `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` environment variables are ignored unless `VARROVOX_LLM_PROVIDER` explicitly selects that provider.
