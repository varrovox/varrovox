---
version: 1
slug: "impeccable-mocks-quiet-shelf-index-html"
primary_target: ".impeccable/mocks/quiet-shelf/index.html"
related_targets: []
---

# Surface brief: Quiet shelf (Shelf & Book page prototype)

- **Scope:** Static prototype of the two core reader screens (Shelf / Library home and Book page, plus the opened native `<dialog>` for Manage book) in light and dark themes across phone (390×844) and desktop (1440×900) frames.
- **Mode:** Operate (primary navigation and book selection) + Read (calm bibliographic hierarchy and chapter index).
- **Audience:** Household readers/listeners mostly on phones (installed PWA) and the server operator mostly on desktop.
- **Job:** Resume an in-progress book immediately, browse the library across Library / Series / Authors / Collections, jump to any chapter, and keep book/server management cleanly out of the reader path.
- **Constraints:** System font stacks only, zero network requests, single HTML file under 2 MB, strict light/dark contrast (text ≥ 4.5:1, amber marks ≥ 3:1), neutral primary actions, native `<dialog>`, 44px touch targets, gated hover, reduced motion, sentence case, zero env-var/internal names.

## Direction contract

- **THESIS:** Quiet shelf lets book covers carry all the colour while the chrome nearly disappears into neutral surfaces, hairlines, and clean typographic hierarchy—refusing the cluttered, card-boxed, multi-pill dark dashboard that currently buries covers and mixes server settings with reading.
- **OWN-WORLD:** Neutral paper-stone light (`#f7f7f5`) and reader-ink dark (`#111214`) grounds with 1px hairlines, borderless book covers set directly on the page surface, monochrome status cues, neutral ink primary buttons, and one solitary warm amber signal (`#9e5b04` light / `#e8a848` dark) reserved strictly for where the narrator is.
- **STORY:** A reader opens Varrovox on their phone or desktop, sees their current book ready to continue at the top and covers filling the shelf below, opens a book to jump straight into a chapter or resume playback, and knows every operator tool lives quietly behind Manage / Manage book.
- **FIRST VIEWPORT:** On phone Shelf (390×844), a 52px top bar and single 44px search/sort row sit above a compact Continue strip (cover + amber narrator progress hairline + neutral Continue button) so the first row of borderless shelf covers begins in the top third above a 4-tab bottom bar. On phone Book, cover, title, author, amber narrator progress, one neutral Continue button, and the first chapters (with the current chapter marked in amber) all fit on the first screen. On desktop, a sticky bibliographic left column pairs with a hairline-divided chapter index on the right.
- **FORM:** seed: none (pinned) — "Direction, 'Quiet shelf': covers carry all the colour and the chrome nearly disappears: neutral surfaces, hairlines, no boxes around books, hierarchy from type. Amber keeps one meaning only: where the narrator is. Light and dark, following the system. Closest to what the reader view already does well."
- **FINISH:** "unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance"

## Open decisions

- Monochrome BrandMark in chrome vs. amber sound-bars exception.
- Standard reader term for synced books ("Synced", "Read-along", or "Readaloud").
- Exact book-level secondary actions on the Book page vs. inside Manage book.
