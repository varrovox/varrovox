## Summary

- What changed and why?

## Verification

- [ ] `npm --prefix web run check && npm --prefix web test`
- [ ] Python offline unit tests (`make test-py`)
- [ ] Go tests with race detector & vet (`cd server && go vet ./... && go test -race ./...`)
- [ ] If touching UI/EPUB/auth/Docker: verified critical invariants in `AGENTS.md` (CSP `script-src 'self'`, SW `/api/*` pass-through, untrusted path containment, Intel Arc Small-BAR pin)
- [ ] Contributions are original / DRM-free and licensed under `AGPL-3.0-only`
