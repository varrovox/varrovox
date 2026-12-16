# Varrovox Documentation & Design Specs

For current setup, usage, architecture, and contributor guidance, start with:
- [README.md](../README.md) — installation, Docker, CLI, environment variables, and feature overview
- [AGENTS.md](../AGENTS.md) — architecture map, test/build commands, and critical invariants
- [PRODUCT.md](../PRODUCT.md) & [DESIGN.md](../DESIGN.md) — product direction and "Quiet Shelf" UI design system
- [SECURITY.md](../SECURITY.md) — security model and vulnerability reporting

## Engineering Specs & Roadmap

The files in this directory are the project's roadmap and historical/reference design specifications written during implementation:

- [roadmap.md](roadmap.md) — Phased product and technical roadmap
- [milestone-1-spec.md](milestone-1-spec.md) — EPUB extraction, sentence segmentation, lexicons, Kokoro synthesis, and Readaloud EPUB3 packaging
- [milestone-2-spec.md](milestone-2-spec.md) — Go server, SQLite index, job runner, and warm Python worker
- [milestone-3-spec.md](milestone-3-spec.md) — Unified `foliate-js` synced EPUB3 reader, tap-to-fix pronunciation hot-swap, and PWA
- [external-libraries-spec.md](external-libraries-spec.md) — Zero-copy Plex / Audiobookshelf / Calibre scanning, matching, and provenance-tagged M4B publishing
- [library-organization-spec.md](library-organization-spec.md) — Multi-author normalization, series ordering, and collections
- [remote-worker-spec.md](remote-worker-spec.md) — Pull-based outbound remote render worker (`varrovox agent`)
- [cli-api-tokens-spec.md](cli-api-tokens-spec.md) — `vv` control CLI and scoped Personal API Tokens (`vv_...`)
