---
name: Varrovox — Quiet Shelf
description: Visual and interaction design system for Varrovox (Quiet Shelf, approved 2026-12-12).
colors:
  narrator-amber-light: "#9e5b04"
  narrator-amber-dark: "#e8a848"
  narrator-amber-sepia: "#8a4f03"
  paper-stone: "#f7f7f5"
  paper-white: "#ffffff"
  stone-subtle: "#efefec"
  ink-primary: "#16171a"
  ink-primary-hover: "#2d2f36"
  ink-secondary: "#52555c"
  ink-tertiary: "#636770"
  hairline-light: "#e2e2de"
  hairline-strong-light: "#c8c9c4"
  danger-light: "#b42318"
  reader-ink: "#111214"
  slate-surface: "#181a1e"
  slate-subtle: "#202329"
  parchment-ink: "#efede8"
  parchment-ink-hover: "#d8d5ce"
  parchment-secondary: "#a5a39c"
  parchment-tertiary: "#8e8c86"
  hairline-dark: "#262930"
  hairline-strong-dark: "#3a3f4a"
  narrator-track-dark: "#2a2d35"
  danger-dark: "#f07167"
  sepia-bg: "#f6eedc"
  sepia-surface: "#fbf6e9"
  sepia-subtle: "#ede3cb"
  sepia-ink: "#2c2419"
  sepia-secondary: "#5a4f3f"
  sepia-tertiary: "#6b5f4c"
  sepia-danger: "#a3271b"
typography:
  meta:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "0.8125rem"
    fontWeight: 400
    lineHeight: 1.32
  mono:
    fontFamily: "ui-monospace, 'SF Mono', Menlo, Consolas, monospace"
    fontSize: "0.8125rem"
    fontWeight: 400
    lineHeight: 1.32
  label:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "0.875rem"
    fontWeight: 500
    lineHeight: 1.32
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "1rem"
    fontWeight: 400
    lineHeight: 1.5
  section:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "1.125rem"
    fontWeight: 600
    lineHeight: 1.18
    letterSpacing: "-0.02em"
  title-compact:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "1.375rem"
    fontWeight: 600
    lineHeight: 1.18
    letterSpacing: "-0.02em"
  title-wide:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif"
    fontSize: "2rem"
    fontWeight: 600
    lineHeight: 1.18
    letterSpacing: "-0.02em"
rounded:
  sm: "4px"
  md: "8px"
  lg: "12px"
spacing:
  space-1: "4px"
  space-2: "8px"
  space-3: "12px"
  space-4: "16px"
  space-5: "20px"
  space-6: "24px"
  space-7: "28px"
  space-8: "32px"
  space-10: "40px"
  space-12: "48px"
  space-14: "56px"
components:
  button-primary:
    backgroundColor: "{colors.ink-primary}"
    textColor: "{colors.paper-stone}"
    rounded: "{rounded.md}"
    padding: "0 16px"
    height: "44px"
  button-primary-hover:
    backgroundColor: "{colors.ink-primary-hover}"
    textColor: "{colors.paper-stone}"
  button-primary-dark:
    backgroundColor: "{colors.parchment-ink}"
    textColor: "{colors.reader-ink}"
    rounded: "{rounded.md}"
    padding: "0 16px"
    height: "44px"
  button-primary-dark-hover:
    backgroundColor: "{colors.parchment-ink-hover}"
    textColor: "{colors.reader-ink}"
  button-secondary:
    backgroundColor: "transparent"
    textColor: "{colors.ink-primary}"
    rounded: "{rounded.md}"
    padding: "0 16px"
    height: "44px"
  button-danger:
    backgroundColor: "transparent"
    textColor: "{colors.danger-light}"
    rounded: "{rounded.md}"
    padding: "0 16px"
    height: "44px"
  input-field:
    backgroundColor: "{colors.stone-subtle}"
    textColor: "{colors.ink-primary}"
    rounded: "{rounded.md}"
    padding: "0 12px"
    height: "44px"
  dialog-sheet:
    backgroundColor: "{colors.paper-white}"
    textColor: "{colors.ink-primary}"
    rounded: "{rounded.lg}"
    width: "560px"
  narrator-bar:
    backgroundColor: "{colors.narrator-amber-light}"
    rounded: "{rounded.sm}"
    height: "3px"
---

# Design System: Varrovox — Quiet Shelf

## Overview

Varrovox is designed around a physical library shelf and a calm reading room: book covers carry the colour while interface chrome recedes. Surfaces stay strictly neutral in daylight and evening reading modes, organized by whitespace, typographic weight, and 1 px hairlines rather than card boxes, tinted pills, or glowing accents.

- **Borderless books on neutral ground:** Covers sit directly on `--color-bg` with only a whisper-thin 1 px `--color-line-cover` edge on the artwork itself.
- **System-first Light and Dark themes:** Light is default (`#f7f7f5`) and Dark (`#111214`) follows `prefers-color-scheme`. The EPUB reader additionally supports explicit Light, Sepia, and Dark overrides via scope classes.
- **One chromatic signal:** Amber (`--color-narrator`) marks only where the narrator is; primary buttons, navigation marks, focus rings, switches, and the top-bar brand mark are neutral ink.
- **Separated reader and operator workspaces:** Reader pages hold only reading, listening, and browsing; device tools, server tools, metadata editing, audio generation, organization, and pronunciation proofing live in native `<dialog>` sheets and dedicated manage pages.
- **Mobile-native ergonomics:** Minimum 44 px hit targets, 16 px inputs on phones, `@media (hover: hover) and (pointer: fine)` hover gating, `prefers-reduced-motion` parity, native `<dialog>` overlays, and one unified 24×24 SVG icon sprite at `1.75` stroke width.

## Named Rules

1. **The Narrator-Only Amber Rule.** Amber means the narrator's position and nothing else. Buttons, links, active tabs, filters, focus rings, toggles, badges, the brand mark, and operator tools never use amber. Any screen without an active playback or reading position contains zero amber pixels.
2. **The Dual-Theme Contrast Rule.** Light, Dark, and Sepia are first-class themes. Normal text and placeholders maintain ≥ 4.5:1 contrast against every surface they sit on; large text and non-text UI marks maintain ≥ 3:1; narrator amber clears ≥ 4.5:1 on every surface across all three themes.
3. **The Separate Places Rule.** Reader screens never mix inline settings forms or server controls with covers or chapters. Server-wide operator workflows live on the dedicated `#/admin/*` dashboard (`Admin` on desktop TopBar, top of `Manage` on phones), personal/device tools sit behind `More`, and per-entity operator tasks sit on dedicated `#/.../manage` and `#/books/:slug/studio` routes. Intentional admin exception on the Book page: when a book still needs audio setup (text-only, paired-unsynced, audio-only, or pending audiobook match), admins see one quiet contextual hairline action (`Add audio`, `Sync audiobook`, `Pair with ebook`, or `Link & sync`) right on the Book page; non-admin readers and books that already have synced audio keep the pure reading-room surface.
4. **The Inside-Bar Tab Marker Rule.** Active navigation indicators draw strictly inside the navigation bar bounds (`top: 0` inside the phone tab bar; `bottom: 0` inside the desktop top bar) and never cross content behind the bar.
5. **The Flat Ground Rule.** Page content carries no shadows and no framing cards. Shadows (`--shadow-overlay`) belong exclusively to modal `<dialog>` overlays and transient toasts.

## Tokens (`web/src/styles/tokens.css`, `web/src/styles/base.css`)

All colour, typography, spacing, radius, geometry, elevation, z-index, and motion values live in `web/src/styles/tokens.css`. The only raw length literals outside `tokens.css` are the two responsive breakpoints (`640px` and `960px`). Global base rules in `web/src/styles/base.css` scope under `html.qs` (`font-size: 100%`, `color-scheme: light dark`, `scrollbar-gutter: stable`, neutral `:focus-visible`, pointer-focus ring suppression, background scroll lock while `dialog.vv-dialog[open]` is active, and reduced-motion smooth-scroll reset).

### Colour Palette & Measured Contrast

| Role | Token | Light (`:root`, `.theme-light`) | Dark (`prefers-color-scheme: dark`, `.theme-dark`) | Sepia (`.theme-sepia`) |
|---|---|---|---|---|
| Page ground | `--color-bg` | `#f7f7f5` | `#111214` | `#f6eedc` |
| Overlay / focused input | `--color-surface` | `#ffffff` | `#181a1e` | `#fbf6e9` |
| Subtle fill / resting input | `--color-surface-subtle` | `#efefec` | `#202329` | `#ede3cb` |
| Primary ink / primary fill | `--color-ink`, `--color-btn-bg` | `#16171a` (16.71:1) | `#efede8` (16.02:1) | `#2c2419` (13.3:1) |
| Primary hover fill | `--color-btn-bg-hover` | `#2d2f36` | `#d8d5ce` | `#45392a` |
| Primary button ink | `--color-btn-ink` | `#f7f7f5` | `#111214` | `#f6eedc` |
| Secondary ink | `--color-ink-secondary` | `#52555c` (6.96:1) | `#a5a39c` (7.42:1) | `#5a4f3f` (6.95:1) |
| Tertiary ink & placeholders | `--color-ink-tertiary` | `#636770` (5.28:1 bg / 4.92:1 subtle) | `#8e8c86` (5.57:1 bg / 4.68:1 subtle) | `#6b5f4c` (5.40:1 bg / 4.89:1 subtle) |
| Hairline divider | `--color-line` | `#e2e2de` | `#262930` | `#e3d8bf` |
| Strong hairline (controls) | `--color-line-strong` | `#c8c9c4` | `#3a3f4a` | `#c9bb9d` |
| Cover edge (1 px) | `--color-line-cover` | `rgba(22, 23, 26, 0.11)` | `rgba(239, 237, 232, 0.11)` | `rgba(44, 36, 25, 0.11)` |
| **Narrator amber** | `--color-narrator` | `#9e5b04` (4.95 bg / 5.31 surf / 4.61 sub) | `#e8a848` (9.04 bg / 8.40 surf / 7.59 sub) | `#8a4f03` (5.68 bg / 6.08 surf / 5.14 sub) |
| Narrator track | `--color-narrator-track` | `#e2e2de` | `#2a2d35` | `#e3d8bf` |
| Danger (destructive only) | `--color-danger` | `#b42318` (6.13 bg / 6.57 surf) | `#f07167` (6.48 bg / 6.03 surf) | `#a3271b` (6.35 bg / 6.80 surf) |
| Danger border / wash | `--color-danger-line`, `--color-danger-bg` | `rgba(180,35,24,.34)` / `.08` | `rgba(240,113,103,.38)` / `.12` | `rgba(163,39,27,.34)` / `.08` |
| Modal scrim & selection | `--color-scrim`, `--color-selection` | `rgba(17,18,20,.44)` / `rgba(22,23,26,.12)` | `rgba(0,0,0,.7)` / `rgba(239,237,232,.18)` | `rgba(44,36,25,.44)` / `.12` |

Each theme scope also defines `--shadow-overlay`, `--color-narrator-wash` (active sentence wash inside the EPUB iframe), and `--color-hl-{yellow,green,blue}-{bg,line,swatch}` (stored `amber` highlights render as cool lemon **Yellow** so they stay distinct from the warm narrator wash). `readerTheme.ts` reads these computed properties directly from `.reader-shell`.

### Scale, Geometry & Motion

- **Spacing (4 px grid):** `--space-1` (4 px) through `--space-8` (32 px), plus `--space-10` (40 px), `--space-12` (48 px), and `--space-14` (56 px).
- **Radii (3 steps only; no 999 px pill badges):** `--radius-sm` (4 px: covers, tracks, segmented controls), `--radius-md` (8 px: buttons, fields, toasts), `--radius-lg` (12 px: `<dialog>` sheets).
- **Layout & sizes:** `--tap-min: 44px`, `--topbar-height: 52px`, `--tabbar-height: 56px`, `--container-max: 1120px`, `--sidebar-width: 320px`, `--prose-max: 62ch`, `--cover-min-w: 152px`, `--cover-thumb: 40px`, `--cover-continue-sm/lg: 52px / 72px`, `--cover-hero-sm/lg: 92px / 212px`, `--dialog-max-w: 560px`, `--dialog-side-w / -wide: 380px / 440px`, `--dialog-max-h: 88dvh`, `--dialog-peek-max-h: 45dvh`, `--z-chrome: 20`, `--z-toast: 95` (above page chrome; over a native dialog, `Toasts.svelte` re-shows its popover when the list changes so a new toast lands on top).
- **Opacity & motion:** `--opacity-disabled: 0.45`, `--opacity-press: 0.78`, `--hover-cover-scale: 1.02`, `--press-scale: 0.98`, `--duration-press: 120ms`, `--duration-ui: 180ms`, `--ease-out: cubic-bezier(0.22, 1, 0.36, 1)`. Every animated or transitioned control degrades cleanly under `@media (prefers-reduced-motion: reduce)`.

## Typography & Copy

- **Stacks (zero network fonts):** `--font-sans` (`-apple-system, BlinkMacSystemFont, 'Inter', 'Segoe UI', sans-serif`) for all UI; `--font-serif` (`'Iowan Old Style', Georgia, 'Palatino Linotype', serif`) reserved for EPUB prose and quoted passages; `--font-mono` (`ui-monospace, 'SF Mono', Menlo, Consolas, monospace`) strictly for tabular durations, indices, paths, URLs, ISBNs, and phonemes (`dir="ltr"`).
- **6 fixed sizes:** `--text-xs` (13 px: meta, compact tile titles, counts, tab labels), `--text-sm` (14 px: labels, buttons, phone subtitles, desktop inputs, wide tile titles), `--text-base` (16 px: body, chapter titles, desktop subtitles, mobile inputs to prevent iOS auto-zoom), `--text-md` (18 px: section & dialog headings), `--text-lg` (22 px: phone page titles), `--text-xl` (32 px: desktop book & detail titles). Weights: `400` / `500` / `600`. Line heights: `1.18` / `1.32` / `1.5`. Tight display tracking: `-0.02em`.
- **Title & subtitle splitting (`web/src/lib/format.ts`):** `splitDisplayTitle` / `displayBookTitle` peels trailing `(…)`/`[…]` groups right-to-left (dropping series annotations while preserving numbered parts like `(Book 2)` or `(2)`), strips matching leading series prefixes (with a Roman 1–39 guard and small volume-number guard), and splits remaining subtitles outside brackets without mutating stored metadata. Tiles, Continue strips, player, and reader display the main title only; the Book page displays the main title at title size with the subtitle beneath in `--color-ink-secondary` (`14px` clamped to 3 lines on `< 640px`, `16px` unclamped on `>= 640px`).
- **Voice & terminology:** Plain sentence case everywhere; no uppercase kickers or eyebrows; no environment-variable names or engine jargon in user-facing copy. `"Synced"` names books with aligned audio on the shelf; `"Read-along EPUB"` names the Media Overlays export.

## Primitives (`web/src/lib/ui/`)

All screens and overlays compose from 16 shared primitives exported through `web/src/lib/ui/index.ts`, plus `lib/focus.ts` (re-exported) and `icons.ts`:

- **Actions:** `Button` (`primary` / `secondary` / `ghost` / `danger`, `busy` keeps focus anchored with `aria-busy` + `aria-disabled`), `IconButton` (44×44 square control with required `label`), `Icon` (24×24 inline SVG sprite at `1.75` stroke in `sm` 14 px / `md` 18 px / `lg` 20 px; zero text glyphs).
- **Media & status:** `Cover` (strict 2:3 ratio, `--radius-sm`, `--color-line-cover`, neutral fallback, hover zoom gated by fine pointer and reduced motion), `StackCover` (2:3 stepped hairline plates matching sibling cover height with zero shadow), `StatusLine` (14 px icon + monochrome status text with compact phone variant), `ProgressBar` (`narrator` amber for playback/reading progress only; `neutral` ink for storage, downloads, uploads, and jobs; `bar` or `hairline`, determinate or indeterminate), `Skeleton` (static under reduced motion).
- **Forms & rows:** `Field` (text/search/number/email/url/password/textarea/select via `as="select"`, optional `<datalist>`, leading icon, inline action, error `aria-invalid` + `aria-describedby`), `ToggleRow` (44 px controlled switch with neutral ink track), `RadioList` (`rows` or `inline` segmented bar with full-contrast tabular counts), `ListRow` (44 px hairline row; titles never break mid-word, meta drops onto a second line when narrow; optional `active` narrator amber styling), `Tabs` (wrapping hairline `role="tablist"` with roving `tabindex` and single Tab stop), `Disclosure` (native `<details>`).
- **Overlays:** `Dialog` (native `<dialog>` via `showModal()`; bottom sheet on `< 640px`; `center` 560 px or `start`/`end` 380–440 px side sheet on `>= 640px`; `scrim="none"` transparent peek mode for live reader Appearance; backdrop press-start check, `[autofocus]` respect, single `onclose` cleanup, opener focus restore across stacks and handoffs), `ConfirmDialog` (built on `Dialog`, Back-layer registered unless `manageBackLayer={false}`, locked while confirming, inline `role="alert"` on error, `onafterconfirm` post-close hook).

## Cross-Cutting Patterns

- **Shell (`TopBar`, `TabBar`, `StatusIndicators`, `Toasts`):** Breakpoints at `640px` (medium) and `960px` (desktop). Phones (`< 960px`) use the 52 px fixed top bar and 56 px bottom tab bar (`Library`, `Series`, `Authors`, `Collections`) with safe-area and iOS standalone handling; desktop (`>= 960px`) moves navigation inline beside the neutral `BrandMark` (`currentColor` + `--color-ink-secondary`) and pins direct `Admin` (for online admins, with inside-bar active marker) beside `More` on the right across every screen. `StatusIndicators` show only when offline, saving/syncing, or running jobs (icon-only 44×44 with full `aria-label` below `640px`; tapping an active job navigates admins to `#/admin/jobs` and opens read-only `ActivitySheet` for non-admin readers). Admin attention dots on `Admin` / mobile `Manage` use `--color-danger` (failed jobs) or `--color-ink` (pending requests, matches, or unresolved pronunciation flags) with `aria-describedby`—never amber. `Toasts` promote via `popover="manual"` above modal scrims, clear tab bars and reader transport/selection bars, and put `role="status"` / `role="alert"` on each item (single screen-reader announcement).
- **Page titles, arrival focus & history memory (`routeTitle.ts`, `navMemory.ts`, `backStack.ts`, `focus.ts`):** `App.svelte` sets `document.title` centrally (`Varrovox` on Library; `<Page> · Varrovox` everywhere else, updating when entity titles arrive). On arrival at a new route (excluding dialogs over the same page, intra-page state changes, and `EpubReader`, which manages its own focus), focus moves to `<h1 tabindex="-1">` without a visible ring for pointer arrivals and with `:focus-visible` for keyboard arrivals. On browser or on-screen Back, focus restores to the control left behind when it still exists, otherwise the page heading. `history.scrollRestoration` is `'manual'`; every in-app entry is stamped (`__vvNav`) so direction, scroll restoration, per-entry view state (queries, sorts, tabs, pagination, measured clamp state), and a 24-entry detail response cache stay consistent across Back/Forward and reloads. Every screen receiving `navPos` mounts under `{#key currentNavPos}`. `backStack.ts` layers preserve `__vvNav`, skip orphaned layers on pop, and support explicit orphan handoff (`release({ orphan: true })`).
- **Unsaved-changes leave guard (`leaveGuard.ts`, `SaveBar.svelte`):** The draft screens (`ManageBookScreen`, `ManageAudioScreen`, `AudioChapters`, `SeriesManageScreen`, `CollectionManageScreen`, `AuthorManageScreen`, plus inline sentence edits in `StudioScreen` / `StudioScript`) register their dirty state with `leaveGuard`. Leaving via any in-app link, top bar back, tab bar, Manage sheet, or browser Back opens one `ConfirmDialog` (`"Leave without saving?"` / `"Your changes on this page will be lost."` / `"Leave"` / `"Keep editing"`). Reload or tab close triggers `beforeunload`. A successful save, a discard, or a delete clears the guard; a failed save leaves it armed. If the draft goes away while the prompt is open, the prompt closes. Deleting a series, collection, author, or book replaces the deleted detail entry in history so Back lands on its parent list instead of a 404. Renaming a series, author, or collection changes its slug: `slugRenames.ts` remembers the change until the page is reloaded, and Back or Forward onto an entry for the old address has its URL corrected before the arrival is handled. A merge is remembered the same way, from the merged-away entry to the one it went into. Two limits of hash routing are left as they are: two Back presses fired in the same instant, and an address typed by hand, leave without asking.
- **Form validation, focus & audio previews:** Failed dialog validations move focus to the first invalid control via `focusFirstInvalidField()`. Row removals hand focus to the next remaining row or section heading via `focusAfterRowRemoval()` and `focusIsLost()`. Descriptions and bios decide `Read more` by live overflow measurement (`measureClamp` in `web/src/lib/clamp.ts`). Single-sound previews across Voice, Compare Voices, Narration studio, and Quick Fix share `audioPreview.svelte.ts`.

## Screens

### Library, Series, Authors & Collections (`web/src/screens/shelf/`)
- **Library (`ShelfScreen.svelte`):** Fluid cover grid—Compact 3-across phone default (`repeat(3, minmax(0, 1fr))`, title + concise status, author omitted) or Comfortable 2-across; from `640px` up, `repeat(auto-fill, minmax(152px, 1fr))`. Continue strip (`52px` / `72px` cover, amber narrator bar, neutral `Continue`) and Up next lead below the single search/sort row on phones and above the `Library · count · search · view options` toolbar on desktop. `ViewOptionsSheet` houses Sort, Format, Reading state, Offline-only, Stack grouping, Tags, and phone Cover size. Admins online can enter **choosing mode** from `More → Choose books` (desktop) or `Manage → Choose books` (phones), turning tiles and stacks into `role="checkbox"` buttons (`true`/`mixed`/`false`), placing the pinned `SaveBar` (`Organize`) before the grid in DOM tab order, and launching `BulkActionsSheet` (`BulkSeriesDialog`, `BulkCollectionDialog`, `BulkAuthorDialog`, `BulkGenreDialog`, `BulkShelvesDialog`, remove from series, fill missing details).
- **Series (`SeriesScreen.svelte`) & Collections (`CollectionsScreen.svelte`):** `StackTile` grids with 60-item pagination on Series and **Shared collections** / **Personal collections** grouping on Collections. Empty stacks read `Empty` rather than `0`. `NewSeriesDialog` and `NewCollectionDialog` create and navigate straight to the new page.
- **Authors (`AuthorsScreen.svelte`):** Hairline ledger list (1 / 2 / 3 columns) with a fixed 56 px leading slot showing up to three overlapping 32 px covers (or a quiet neutral placeholder frame).

### Book Page (`web/src/screens/book/`)
- **Layout:** Phone uses `TopBar` leading back (`← Library`/`Series`/`Author`/`Collection`) and trailing `Manage book` / `More`, keeping the tab bar visible; desktop (`>= 960px`) splits into a sticky 320 px left bibliographic column (`212px` cover, title, subtitle, author, position, primary CTA, secondary action row, quiet `Manage book`/`More`, synopsis, series links) beside a 56 px gutter and the hairline `ChapterList`. For admins online on unfinished books, the secondary row surfaces one direct action (`Sync audiobook`, `Add audio`, or `Pair with ebook`), a neutral hairline progress indicator appears during active book jobs, and a pending external audiobook match surfaces inline with one-click `Link & sync` + `Dismiss`. Unextracted external EPUBs omit any manual "Prepare chapters" button and extract automatically when opened or when audio is added.
- **Chapter rows (`ChapterRow.svelte`):** Shared between `BookScreen` and `PlayerScreen`. Active chapter carries the amber soundwave mark, state wording (`Paused at …` / `Playing · …` / `Current chapter`), and a 2 px amber bottom progress hairline.
- **Book sheet (`BookSheet.svelte`):** Native `Dialog` with Reading (`Mark unread` when in progress), On your devices (Kobo sync, update check, remove offline), reader Downloads, My collections toggles, and (admins online) suggested matches plus direct entries for `Narration and audio` (live audio & active voice summary), `Narration studio` (available even before extraction, surfacing scan unknowns), and `Book settings`.

### Synced EPUB Reader (`web/src/components/EpubReader.svelte`, `AnnotationsDrawer.svelte`, `pronunciation/QuickFixDialog.svelte`)
- **Full-screen reading & synced playback:** Hides global `TopBar` and `TabBar`; applies `Auto`, `Light`, `Sepia`, or `Dark` tokens to chrome, nested dialogs, and the `foliate-js` EPUB stylesheet.
- **Transport & chrome:** Top bar (`Back`, `Chapters`, `Return`, `Search`, `Notes`, `Appearance`) and docked `PlaybackScrubber` + `TransportControls` (`variant="docked"`) share playback primitives with `PlayerScreen`. Transport remains gated until saved position restores. Hidden chrome is `inert`, and `Tab` reveals it. Keyboard shortcuts keep inputs/dialogs native while letting `ArrowLeft`/`ArrowRight` turn pages and `Space` toggle playback (unless a button is `:focus-visible`).
- **Sentence bar & sheets:** Single-row floating `--color-surface` bar (flipping above when near the bottom, 44 px targets down to 320 px) with `Play from here`, `Fix`/`Flag pronunciation`, yellow/green/blue highlight swatches, bookmark, and dismiss. Sentence colour precedence: fine-pointer hover < neutral selection < highlight fill < amber narrator wash. Reader sheets (`Appearance` peek sheet, `More`, `Chapters`, `Search`, `Notes` / `AnnotationsDrawer`, and admin `QuickFixDialog` with explicit Back-layer handoff from `Notes` and shared `PronunciationFixForm`) are all native `<dialog>`s.

### Audio Player (`web/src/screens/player/`, shared controls in `web/src/components/playback/`)
- **Layout:** Phone/tablet portrait fills the viewport cleanly with cover, 2-line reserved chapter headline, `PlaybackScrubber` (backed by pure state machine `lib/scrubber.ts`), `TransportControls` (five sprite icons, 400 ms-delayed busy spinner), and `SpeedSheet` / `SleepSheet` in thumb reach; phone landscape uses a two-column car-mount split; desktop mirrors the Book page's 320 px sticky column beside `PlayerChaptersList`.
- **Playback integrity (`lib/player.ts`):** `desiredPlaying` is the single source of truth reconciled on every settle and media event; periodic saves run only during active playback with verified metadata and track identity; cross-chapter skips, multi-clip boundaries, offline gaps, sleep fades, and Media Session actions are covered by pure unit tests.

### Organization Detail Pages (`web/src/screens/detail/`, shared `shell/DetailState.svelte`)
- `SeriesDetailScreen`, `AuthorDetailScreen`, and `CollectionDetailScreen` share the shelf `BookTile` / `StackTile` grid, measured clamped descriptions, hairline sort/view tabs, immediate cached painting with silent background revalidation, and `DetailState` skeletons/404/retryable error states.

### Global Overlays (`web/src/shell/`) & Admin Dashboard (`web/src/screens/admin/`)
- `ManageSheet` stays compact for personal and quick contextual actions: on phones (`< 960px`), online admins lead with **Server** (`Admin dashboard` carrying live failed/running/waiting counts), followed by **Quick actions** (`Add book`, `Choose books`) and **This device** (`Saved offline`, `Connect an e-reader`, `Install app`); desktop admins go straight to `#/admin` from the TopBar and use `More` for quick actions and **This device**. Non-admin readers and offline admins lead with **This device** (plus **Library → My requests** for readers when enabled). In built-in `local` auth mode, an **Account** group exposes `Change password` (`AccountDialog`, including signing out other devices) and `Sign out`.
- **Auth & first-run setup (`web/src/screens/auth/AuthScreen.svelte`):** Full-page flat `--color-bg` column (`--dialog-side-w`) with neutral `BrandMark` and zero amber pixels, covering first-run admin setup (with optional migration of legacy single-user reading history), username/email + password sign-in, one-time invite/password-reset acceptance (`#/invite/:token`), and server password-recovery instructions.
- **Admin Dashboard (`#/admin/*`, `AdminScreen.svelte`):** Full-width operator workspace with a sticky left section rail on desktop (`>= 960px`) and horizontal scrollable hairline `Tabs` on phones/tablets (`< 960px`), redirecting non-admins back to `#/`. Six focused sections: **Overview** (`AdminOverview.svelte`: summary strip, live `Active now` via SSE, unified `Needs attention` inbox including failed jobs, pending requests, pending matches, and unresolved reader pronunciation flags with one-click resolve/studio links, filterable `Recent reading and listening`, `Popular books`, and library/worker ledger), **People** (`AdminPeople.svelte`: household users with per-user reading counts, expandable reading history, `PersonFormDialog` with username/email + invite-link or initial-password setup in `local` mode, `UserAccessDialog` for one-time reset links, direct password setting, and session revocation, plus admin book requests queue & history), **Libraries** (`AdminLibraries.svelte`: external folders with live scan progress, `FolderFormDialog`, suggested matches with bulk link & confirmed permanent dismissal, managed library rescan, M4B publishing toggle, missing files & hidden books disclosures), **Organize** (`AdminOrganize.svelte`: metadata coverage & fill job, Smart organize, duplicate/narrator cleanup suggestions with `NarratorMoveDialog`), **Jobs** (`AdminJobs.svelte`: remote workers, in-progress/waiting queue, unresolved failures, and filterable recent history), and **System** (`AdminSystem.svelte`: read-only server overview, API token creation/revocation with one-time reveal & `vv` setup command, and AGPL-3.0 legal/source links).
- Shared `Dialog` overlays: `OfflineSheet`, `EreaderSyncDialog`, `InstallAppDialog`, `AddBookDialog`, `DiscoverBookDialog` (in `screens/shelf/`), reader-scoped `RequestsSheet` (`My requests`) and `ActivitySheet` (read-only active jobs for non-admin readers), plus admin form sub-dialogs (`FolderFormDialog`, `PersonFormDialog`, `UserAccessDialog`, `NarratorMoveDialog`).

### Operator Manage & Studio Pages (`web/src/screens/manage/`, `organize/`, `studio/`)
All six operator pages share `ManagePageShell` (prose measure `--prose-max`, parent back link, clickable entity header row, offline/loading/404/error states, and `SaveBar` bottom clearance). Non-admins landing on admin routes are replaced back to the reader page, except `Edit collection`, which stays open to a collection's owner (`can_edit`).
- **Book settings (`ManageBookScreen`):** Suggested matches (`MatchSuggestionRow` with confirmed permanent dismissal), Details (`ManageDetails`, `MatchMetadataDialog`, `CoverDialog`, unlock confirmation) behind `SaveBar`, immediate live-saving `ShelfPicker` (matching Series and Collection), **Narration and audio** links (`Voice, audio and pairing` with live summary, plus `Narration studio` when applicable), Files (`ManageFiles`), and Remove (`ManageRemove`).
- **Add audio / Narration and audio (`ManageAudioScreen`):** Context-aware Back link (`Book`, `Narration studio`, or `Book settings`) and task-ordered sections. Unrendered EPUBs (both extracted and unextracted external books, with no manual "Prepare text" gate) open as **Add audio** with a top inline `RadioList` switching between **AI narration** and **Existing audiobook**: AI narration leads with **Voice** (`AudioVoice`, `CompareVoicesDialog`) and **Generate audio** (`AudioStatus` with `Auto-prep pronunciations` enabled by default so one click extracts, scans, applies curated fixes, and renders, alongside a `Review pronunciations` button that auto-saves dirty voice changes before entering Studio), followed by collapsed **Pronunciation and pacing** (`AudioPacing`) and **Chapters** (`AudioChapters`); **Existing audiobook** puts `AudioPairing` (`LinkBookDialog` with one-click `Link & sync`) right at the top. Rendered/active TTS books lead with **Audio**, **Pronunciation and script**, **Chapters**, **Voice**, and **Audiobook**; imported/paired books lead with **Audio**, **Audiobook**, and **Chapters**. Chapter lists collapse by default when uniform (≥ 7 identical rows) or long (> 40 chapters), staying open for partial renders and low-match sync warnings. Separate minimal-diff narration draft.
- **Narration studio (`StudioScreen`):** Context-aware Back link (`Book`, `Book settings`, or `Narration and audio`), header actions leading with `Find & suggest fixes` / `Suggest fixes` (auto-extracting and auto-scanning transparently) plus `Scan only` / `Rescan` and `Hear fixes`, single-click bulk `Accept all` (using `POST /proposals/apply-all` with no confirm modal; `Reject all` stays confirmed), live neutral progress while audio renders, post-fix hairline regeneration notice (surgical chapter regeneration for script edits on rendered chapters, `Choose chapters` + confirmed `Regenerate all` for book-wide dictionary changes on rendered books, or direct `Generate` + `Change voice` on unrendered books), optional matching shared-dictionary recommendations, seven single-row scrollable hairline `Tabs` (`Suggestions`, `Fixes`, `Unknown words`, `Heteronyms`, `Numbers`, `Symbols`, `Script`), chapter scope `Field as="select"` rendered cleanly below `Tabs` on scan tabs only (defaulting to main chapters when front/back matter is detected), frequency filter and optional phonetic-spelling toggle on `Unknown words`, before/after audio preview on pronunciation `Suggestions`, shared `PronunciationFixForm` dialog, and unsaved-edit protection (`leaveGuard` + `ConfirmDialog`) across navigation, chapter switching, editing another sentence, or jumping from `Heteronyms`/`Symbols` into `Script`.
- **Organize series / collection / author (`SeriesManageScreen`, `CollectionManageScreen`, `AuthorManageScreen`):** Draft details (plus reorderable `SeriesOrderSection` and online `SeriesOrderSyncDialog` on Series) behind `SaveBar`, separated cleanly from immediate `SearchAddList`, `ShelfPicker`, merge, move-to-narrator, and danger delete actions.

## Do's and Don'ts

### Do
- Keep every visual value inside `web/src/styles/tokens.css`, with `640px` and `960px` as the only raw lengths outside it.
- Reserve `--color-narrator` strictly for narrator progress bars, playback scrubbers, and active chapter/sentence position marks.
- Use `Dialog` / `ConfirmDialog` for every overlay, `focusFirstInvalidField` for failed form validation, and `leaveGuard` for draft pages.
- Gate every `:hover` rule inside `@media (hover: hover) and (pointer: fine)` and keep every interactive target ≥ 44 px with 16 px inputs on phones.
- Write all UI copy in plain sentence case and draw every icon from `web/src/lib/ui/icons.ts` (`24×24`, `1.75` stroke).

### Don't
- Wrap books in bordered cards, tinted surfaces, shadows, or corner badges/pills.
- Use amber on buttons, links, active tabs, search inputs, focus rings, checkboxes, brand mark, or management tools.
- Reuse the dark-mode amber on light surfaces, where it fails 3:1 contrast; each theme scope has its own `--color-narrator`.
- Draw active-tab markers outside the tab bar, where they would cross scrolled content.
- Place settings forms or server controls inline on reader Shelf, Detail, or Book pages.
- Add uppercase kickers, side-accent bars on rounded boxes, Unicode icon glyphs, external fonts, inline `<script>` tags, or env-var / engine jargon in UI copy.

## Known Edge Cases

- **History edge cases (left as-is):** Browser Forward onto a pruned back-layer entry skips backward (dead layers always skip backward); entries from an older build lacking `__vvNav` treat one Back as a fresh arrival; Back then Forward after a full reload resets the history mirror; an in-flight detail fetch started before cache eviction can briefly repopulate until revalidation completes.
