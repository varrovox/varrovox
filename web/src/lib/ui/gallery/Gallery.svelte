<script lang="ts">
  import {
    Button,
    ConfirmDialog,
    Cover,
    Dialog,
    Disclosure,
    Field,
    ICON_NAMES,
    Icon,
    IconButton,
    ListRow,
    ProgressBar,
    RadioList,
    Skeleton,
    StackCover,
    StatusLine,
    Tabs,
    ToggleRow,
    type FieldOption,
    type RadioOption,
    type TabItem,
  } from '../index';

  // Dev-only sentinel verified absent from production builds.
  const GALLERY_MARKER = '__VARROVOX_UI_GALLERY_DEV_ONLY_MARKER__';

  // Self-contained SVG cover specimens (no network calls, no copyrighted assets).
  const SAMPLE_COVER_DARK =
    'data:image/svg+xml,' +
    encodeURIComponent(
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 360">
        <rect width="240" height="360" fill="#233240"/>
        <rect x="18" y="18" width="204" height="324" fill="none" stroke="#c7a96b" stroke-width="2"/>
        <text x="120" y="128" fill="#f4efe6" font-family="Georgia, serif" font-size="22" text-anchor="middle">THE QUIET</text>
        <text x="120" y="158" fill="#f4efe6" font-family="Georgia, serif" font-size="22" text-anchor="middle">SHELF</text>
        <line x1="72" y1="184" x2="168" y2="184" stroke="#c7a96b" stroke-width="1.5"/>
        <text x="120" y="218" fill="#d5cbb7" font-family="Georgia, serif" font-size="13" text-anchor="middle">Sample Edition</text>
      </svg>`
    );

  const SAMPLE_COVER_LIGHT =
    'data:image/svg+xml,' +
    encodeURIComponent(
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 360">
        <rect width="240" height="360" fill="#ffffff"/>
        <rect x="22" y="22" width="196" height="316" fill="#f1f0ec" stroke="#1f2024" stroke-width="2"/>
        <text x="120" y="132" fill="#16171a" font-family="Georgia, serif" font-size="20" text-anchor="middle">LIGHT JACKET</text>
        <text x="120" y="160" fill="#52555c" font-family="Georgia, serif" font-size="13" text-anchor="middle">Edge contrast test</text>
      </svg>`
    );

  const VOICE_OPTIONS: readonly FieldOption[] = [
    { value: 'bm_lewis', label: 'Lewis (British)' },
    { value: 'bm_george', label: 'George (British)' },
    { value: 'af_heart', label: 'Heart (American)' },
  ];

  const SPEED_OPTIONS: readonly FieldOption[] = [
    { value: '0.9', label: '0.9×' },
    { value: '1.0', label: '1.0×' },
    { value: '1.1', label: '1.1×' },
  ];

  const SORT_RADIO_OPTIONS: readonly RadioOption[] = [
    { value: 'recent', label: 'Recently read', count: 9 },
    { value: 'added', label: 'Recently added' },
    { value: 'title', label: 'Title (A–Z)' },
  ];

  const DENSITY_OPTIONS: readonly RadioOption[] = [
    { value: 'compact', label: 'Compact' },
    { value: 'comfortable', label: 'Comfortable' },
  ];

  const STUDIO_TABS: readonly TabItem[] = [
    { id: 'unknown', label: 'Unknown words', count: 185 },
    { id: 'heteronyms', label: 'Heteronyms', count: 12 },
    { id: 'numbers', label: 'Numbers', count: 24 },
    { id: 'symbols', label: 'Symbols', count: 6 },
    { id: 'script', label: 'Script' },
    { id: 'suggestions', label: 'Suggestions', count: 4 },
    { id: 'fixes', label: 'Fixes', count: 9 },
  ];

  let searchValue = $state('');
  let galleryTab = $state('unknown');
  let sortRadioValue = $state('recent');
  let densityRadioValue = $state('compact');
  let groupSeriesChecked = $state(true);
  let savedOfflineOnly = $state(false);
  let titleValue = $state('Putting Out of Your Mind');
  let isbnValue = $state('978-0-7432');
  let voiceValue = $state('bm_lewis');
  let speedValue = $state('1.0');
  let synopsisValue = $state('A quiet sample synopsis showing multiline textarea ergonomics.');
  let isPlaying = $state(false);
  let savedOffline = $state(false);
  let manageBookOpen = $state(false);
  let manageBookCloseCount = $state(0);
  let manageOpen = $state(false);
  let startSheetOpen = $state(false);
  let endSheetOpen = $state(false);
  let transparentSheetOpen = $state(false);
  let confirmDefaultOpen = $state(false);
  let confirmDangerOpen = $state(false);
  let disclosureOpen = $state(false);
  let lastAction = $state('No action triggered yet.');

  function closeContainingDialog(e: MouseEvent) {
    const dialog = (e.currentTarget as HTMLElement | null)?.closest('dialog');
    dialog?.close();
  }

  let activeChapterSub = $derived(
    isPlaying ? 'Playing · 12:40 of 17:35' : 'Paused at 12:40 of 17:35'
  );
</script>

<div class="gallery-page" data-gallery-marker={GALLERY_MARKER}>
  <header class="gallery-header">
    <div class="gallery-header-inner">
      <div>
        <h1 class="gallery-title">Quiet Shelf primitives</h1>
        <p class="gallery-sub">
          Dev-only component gallery · follows system light and dark themes
        </p>
      </div>
      <p class="gallery-status" role="status">{lastAction}</p>
    </div>
  </header>

  <main class="gallery-main">
    <!-- 1. Icon -->
    <section class="gallery-section" aria-labelledby="sec-icon">
      <h2 id="sec-icon" class="gallery-heading">Icon</h2>
      <p class="gallery-desc">Single 24×24 stroke set (1.75px) in sm (14px), md (18px), and lg (20px).</p>
      <div class="icon-sizes">
        <span class="size-sample"><Icon name="headphones" size="sm" /> <span>sm</span></span>
        <span class="size-sample"><Icon name="headphones" size="md" /> <span>md</span></span>
        <span class="size-sample"><Icon name="headphones" size="lg" /> <span>lg</span></span>
      </div>
      <div class="icon-grid">
        {#each ICON_NAMES as name (name)}
          <div class="icon-cell">
            <Icon {name} size="md" />
            <span class="icon-name">{name}</span>
          </div>
        {/each}
      </div>
    </section>

    <!-- 2. Button & IconButton -->
    <section class="gallery-section" aria-labelledby="sec-buttons">
      <h2 id="sec-buttons" class="gallery-heading">Button and IconButton</h2>
      <p class="gallery-desc">Neutral ink primary actions; zero amber. All controls at least 44px tall.</p>
      <div class="row-wrap">
        <Button
          variant="primary"
          icon={isPlaying ? 'pause' : 'play'}
          onclick={() => {
            isPlaying = !isPlaying;
            lastAction = isPlaying ? 'Toggled to playing' : 'Toggled to paused';
          }}
        >
          {isPlaying ? 'Pause' : 'Continue'}
        </Button>
        <Button variant="secondary" icon="sliders" onclick={() => (lastAction = 'Secondary clicked')}>
          Open studio
        </Button>
        <Button variant="ghost" icon="check" onclick={() => (lastAction = 'Ghost clicked')}>
          Mark finished
        </Button>
        <Button variant="danger" onclick={() => (lastAction = 'Danger clicked')}>
          Delete book
        </Button>
        <Button variant="secondary" href="#sec-buttons" icon="download">
          Link button
        </Button>
        <Button variant="primary" disabled>Disabled</Button>
      </div>

      <div class="row-wrap row-spacer">
        <IconButton
          icon={savedOffline ? 'check' : 'download'}
          label={savedOffline ? 'Saved offline' : 'Save offline'}
          variant="secondary"
          pressed={savedOffline}
          onclick={() => {
            savedOffline = !savedOffline;
            lastAction = savedOffline ? 'Saved offline' : 'Removed offline copy';
          }}
        />
        <IconButton icon="x" label="Close panel" variant="ghost" onclick={() => (lastAction = 'Close clicked')} />
        <IconButton icon="sliders" label="Manage book" variant="ghost" onclick={() => (manageBookOpen = true)} />
        <IconButton icon="x" label="Remove item" variant="danger" onclick={() => (lastAction = 'Danger icon clicked')} />
        <IconButton icon="download" label="Unavailable" variant="secondary" disabled />
      </div>

      <div class="narrow-box row-spacer">
        <Button variant="primary" icon="play" fullWidth onclick={() => (lastAction = 'Full-width CTA clicked')}>
          Start reading
        </Button>
      </div>
    </section>

    <!-- 3. Field -->
    <section class="gallery-section" aria-labelledby="sec-field">
      <h2 id="sec-field" class="gallery-heading">Field</h2>
      <p class="gallery-desc">Input, select, and textarea with wired label, hint, and error IDs (16px on phones).</p>
      <div class="field-grid">
        <Field
          label="Search library"
          hideLabel
          type="search"
          leadingIcon="search"
          placeholder="Search library…"
          bind:value={searchValue}
        />
        <Field
          label="Title"
          bind:value={titleValue}
          hint="Split at the first colon or middle dot on shelf tiles."
        />
        <Field
          label="ISBN"
          bind:value={isbnValue}
          mono
          error="Enter a valid 10- or 13-digit ISBN."
        />
        <Field
          label="Voice"
          as="select"
          options={VOICE_OPTIONS}
          bind:value={voiceValue}
        />
        <Field
          label="Speed"
          as="select"
          options={SPEED_OPTIONS}
          bind:value={speedValue}
        />
        <Field label="Disabled field" value="Read-only metadata" disabled />
      </div>
      <div class="row-spacer">
        <Field
          label="Synopsis"
          as="textarea"
          rows={3}
          bind:value={synopsisValue}
          hint="Shown beneath actions on desktop and inside About this book on phones."
        />
      </div>
    </section>

    <!-- 4. Cover & StatusLine -->
    <section class="gallery-section" aria-labelledby="sec-cover">
      <h2 id="sec-cover" class="gallery-heading">Cover and StatusLine</h2>
      <p class="gallery-desc">2:3 borderless covers with whisper hairline edges, quiet fallbacks, and monochrome statuses.</p>
      <div class="cover-showcase">
        <div class="cover-sample">
          <Cover src={SAMPLE_COVER_DARK} title="The Quiet Shelf" author="Sample Edition" size="fluid" hoverZoom />
          <span class="cover-caption">Dark jacket (fluid)</span>
          <StatusLine icon="headphones" text="Synced · 19h 20m" />
        </div>
        <div class="cover-sample">
          <Cover src={SAMPLE_COVER_LIGHT} title="Light Jacket" author="Edge test" size="fluid" hoverZoom />
          <span class="cover-caption">Light jacket (fluid)</span>
          <StatusLine icon="check" text="Finished" />
        </div>
        <div class="cover-sample">
          <Cover src={null} title="Missing Cover Fallback" author="Unknown Author" size="fluid" />
          <span class="cover-caption">Missing cover</span>
          <StatusLine icon="clock" text="Rendering · 6 of 24" compactText="6 of 24" compact />
        </div>
        <div class="cover-sample">
          <Cover src="data:image/png;base64,invalid" title="Broken Image Fallback" author="Error recovery" size="fluid" />
          <span class="cover-caption">Errored image</span>
          <StatusLine icon="headphones" text="In progress · 21%" compactText="21%" compact />
        </div>
        <div class="cover-sample">
          <StackCover
            primarySrc={SAMPLE_COVER_DARK}
            secondarySrc={SAMPLE_COVER_LIGHT}
            title="The Horus Heresy"
            kind="series"
            hoverZoom
          />
          <span class="cover-caption">Series · 5 books (StackCover)</span>
          <StatusLine icon="series" text="Next #3" />
        </div>
        <div class="cover-sample">
          <StackCover
            primarySrc={null}
            title="Great Courses"
            kind="collection"
          />
          <span class="cover-caption">Collection · 3 books (fallback)</span>
          <StatusLine icon="collections" text="1 of 3 read" />
        </div>
      </div>

      <div class="cover-sizes row-spacer">
        <div class="cover-size-item">
          <Cover src={SAMPLE_COVER_DARK} title="Continue size" size="continue" />
          <span class="cover-caption">continue</span>
        </div>
        <div class="cover-size-item">
          <Cover src={null} title="Continue fallback" size="continue" />
          <span class="cover-caption">continue fallback</span>
        </div>
        <div class="cover-size-item">
          <Cover src={SAMPLE_COVER_LIGHT} title="Hero size" size="hero" />
          <span class="cover-caption">hero</span>
        </div>
      </div>
    </section>

    <!-- 5. ProgressBar -->
    <section class="gallery-section" aria-labelledby="sec-progress">
      <h2 id="sec-progress" class="gallery-heading">ProgressBar</h2>
      <p class="gallery-desc">The narrator's position — the only place amber appears outside the active chapter mark.</p>
      <div class="progress-stack">
        <div class="progress-item">
          <span class="cover-caption">21% (bar)</span>
          <ProgressBar value={21} label="Narrator progress through book" />
        </div>
        <div class="progress-item">
          <span class="cover-caption">72% (bar)</span>
          <ProgressBar value={72} label="Narrator progress through chapter" />
        </div>
        <div class="progress-item">
          <span class="cover-caption">100% (bar)</span>
          <ProgressBar value={100} label="Book complete" />
        </div>
        <div class="progress-item">
          <span class="cover-caption">64% (hairline variant)</span>
          <ProgressBar value={64} label="Chapter hairline progress" variant="hairline" />
        </div>
      </div>
    </section>

    <!-- 6. ListRow -->
    <section class="gallery-section" aria-labelledby="sec-list">
      <h2 id="sec-list" class="gallery-heading">ListRow</h2>
      <p class="gallery-desc">Hairline-divided rows for chapters, directories, Manage navigation, and Manage book actions.</p>
      <div class="list-frame">
        <ListRow
          title="The Heart of the Game"
          meta="22:45"
          metaMono
          muted
          onclick={() => (lastAction = 'Selected chapter 4')}
        >
          {#snippet leading()}<span class="mono-idx">04</span>{/snippet}
        </ListRow>

        <ListRow
          title="The Putter Jack Nicklaus Sees in the Mirror"
          subtitle={activeChapterSub}
          meta="17:35"
          metaMono
          current
          progress={72}
          onclick={() => {
            isPlaying = !isPlaying;
            lastAction = isPlaying ? 'Chapter 5 playing' : 'Chapter 5 paused';
          }}
        />

        <ListRow
          title="How Good Putters Think"
          meta="25:30"
          metaMono
          onclick={() => (lastAction = 'Selected chapter 6')}
        >
          {#snippet leading()}<span class="mono-idx">06</span>{/snippet}
        </ListRow>

        <ListRow
          title="Connect an e-reader"
          meta="OPDS · Kobo · KOReader"
          href="#sec-list"
        >
          {#snippet leading()}<Icon name="device" size="md" />{/snippet}
        </ListRow>

        <ListRow
          title="Read-along EPUB"
          subtitle="Text with synced chapter audio"
          truncateTitle={false}
        >
          {#snippet trailing()}
            <Button variant="ghost" onclick={() => (lastAction = 'Rebuild queued')}>Rebuild</Button>
            <Button variant="secondary" href="#sec-list">Download</Button>
          {/snippet}
        </ListRow>
      </div>
    </section>

    <!-- 7. Disclosure -->
    <section class="gallery-section" aria-labelledby="sec-disclosure">
      <h2 id="sec-disclosure" class="gallery-heading">Disclosure</h2>
      <p class="gallery-desc">Progressive disclosure for secondary metadata fields and phone book synopses.</p>
      <div class="disclosure-frame">
        <Disclosure label="Edit title, author, ISBN, and shelves" bind:open={disclosureOpen}>
          <p class="gallery-desc">
            Collapsed by default so primary actions stay immediately reachable.
          </p>
        </Disclosure>
        <Disclosure label="About this book" open>
          <p class="gallery-desc">
            Expanded state shows full bibliographic notes and long subtitles without crowding the first viewport.
          </p>
        </Disclosure>
      </div>
    </section>

    <!-- 8. RadioList, ToggleRow & Skeleton -->
    <section class="gallery-section" aria-labelledby="sec-controls">
      <h2 id="sec-controls" class="gallery-heading">RadioList, ToggleRow, and Skeleton</h2>
      <p class="gallery-desc">Quiet neutral selection controls for View options and zero-shift loading placeholders.</p>
      <div class="controls-showcase">
        <div class="controls-col">
          <RadioList
            legend="Sort by"
            options={SORT_RADIO_OPTIONS}
            bind:value={sortRadioValue}
            onchange={(v) => (lastAction = `Sort set to ${v}`)}
          />
        </div>
        <div class="controls-col">
          <RadioList
            legend="Cover size"
            layout="inline"
            options={DENSITY_OPTIONS}
            bind:value={densityRadioValue}
            onchange={(v) => (lastAction = `Density set to ${v}`)}
          />
          <div class="row-spacer">
            <ToggleRow
              label="Group series into stacks"
              hint="Collapse multi-book series on the shelf"
              bind:checked={groupSeriesChecked}
              onchange={(v) => (lastAction = `Group series: ${v ? 'on' : 'off'}`)}
            />
            <ToggleRow
              label="Saved offline only"
              bind:checked={savedOfflineOnly}
              onchange={(v) => (lastAction = `Saved offline only: ${v ? 'on' : 'off'}`)}
            />
          </div>
        </div>
      </div>
      <div class="skeleton-showcase row-spacer" aria-label="Loading tile placeholders">
        {#each [1, 2, 3] as idx (idx)}
          <div class="cover-sample">
            <Skeleton variant="cover" />
            <Skeleton variant="line" width="title" size="md" />
            <Skeleton variant="line" width="short" size="sm" />
          </div>
        {/each}
      </div>
    </section>

    <!-- 9. Tabs -->
    <section class="gallery-section" aria-labelledby="sec-tabs">
      <h2 id="sec-tabs" class="gallery-heading">Tabs</h2>
      <p class="gallery-desc">
        Wrapping hairline tablist with roving tabindex, arrow keys, Home/End, plain tabular meta counts, and a 2px ink indicator.
      </p>
      <Tabs
        items={STUDIO_TABS}
        bind:value={galleryTab}
        label="Sample studio views"
        idPrefix="gal-tabs"
        onchange={(id) => (lastAction = `Selected tab: ${id}`)}
      />
    </section>

    <!-- 10. Dialog -->
    <section class="gallery-section" aria-labelledby="sec-dialog">
      <h2 id="sec-dialog" class="gallery-heading">Dialog</h2>
      <p class="gallery-desc">
        Native modal &lt;dialog&gt; via showModal(): bottom sheet under 640px, centred modal from 640px up, Escape and backdrop close, focus returns to opener.
      </p>
      <div class="row-wrap">
        <Button variant="secondary" icon="sliders" onclick={() => (manageBookOpen = true)}>
          Open Manage book dialog
        </Button>
        <Button variant="secondary" icon="sliders" onclick={() => (manageOpen = true)}>
          Open Manage sheet
        </Button>
        <Button variant="secondary" icon="list" onclick={() => (startSheetOpen = true)}>
          Start side sheet
        </Button>
        <Button variant="secondary" icon="search" onclick={() => (endSheetOpen = true)}>
          End side sheet
        </Button>
        <Button variant="secondary" onclick={() => (transparentSheetOpen = true)}>
          No-scrim sheet (Aa)
        </Button>
        <Button variant="secondary" onclick={() => (confirmDefaultOpen = true)}>
          Confirm mark unread
        </Button>
        <Button variant="danger" onclick={() => (confirmDangerOpen = true)}>
          Confirm remove offline
        </Button>
      </div>
    </section>
  </main>

  <Dialog
    bind:open={manageBookOpen}
    title="Manage book"
    subtitle="Putting Out of Your Mind"
    onclose={() => {
      manageBookCloseCount += 1;
      lastAction = `Closed Manage book dialog (${manageBookCloseCount})`;
    }}
  >
    <div class="dialog-stack">
      <Field label="Display title" bind:value={titleValue} autofocus />
      <Field label="Voice" as="select" options={VOICE_OPTIONS} bind:value={voiceValue} />
      <Field label="Speed" as="select" options={SPEED_OPTIONS} bind:value={speedValue} />
      <div class="dialog-rows">
        <ListRow title="Narration studio" subtitle="Fix how names, numbers, and rare words are spoken." truncateTitle={false}>
          {#snippet trailing()}
            <Button variant="secondary" onclick={() => (lastAction = 'Opened Narration studio')}>
              Open studio
            </Button>
          {/snippet}
        </ListRow>
        <Disclosure label="Edit title, author, ISBN, and shelves">
          <div class="dialog-stack">
            <Field label="Title" bind:value={titleValue} />
            <Field label="ISBN" bind:value={isbnValue} mono />
          </div>
        </Disclosure>
        <ListRow title="Delete from server" subtitle="Removes this book and its generated audio files." truncateTitle={false}>
          {#snippet trailing()}
            <Button variant="danger" onclick={() => (lastAction = 'Delete requested')}>Delete book</Button>
          {/snippet}
        </ListRow>
      </div>
    </div>

    {#snippet footer()}
      <Button variant="ghost" onclick={closeContainingDialog}>Close natively</Button>
      <Button variant="ghost" onclick={() => (manageBookOpen = false)}>Cancel</Button>
      <Button
        variant="primary"
        onclick={() => {
          lastAction = 'Saved changes';
          manageBookOpen = false;
        }}
      >
        Save changes
      </Button>
    {/snippet}
  </Dialog>

  <Dialog
    bind:open={manageOpen}
    title="Manage"
    subtitle="Device, library, and server tools"
    onclose={() => (lastAction = 'Closed Manage sheet')}
  >
    <div class="dialog-group">
      <h3 class="dialog-group-title">This device</h3>
      <ListRow title="Saved offline" meta="0 on this device" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="download" size="md" />{/snippet}
      </ListRow>
      <ListRow title="Connect an e-reader" meta="OPDS · Kobo · KOReader" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="device" size="md" />{/snippet}
      </ListRow>
      <ListRow title="Install app" meta="Add to home screen" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="install" size="md" />{/snippet}
      </ListRow>
    </div>
    <div class="dialog-group">
      <h3 class="dialog-group-title">Library and server</h3>
      <ListRow title="Add book" meta="Upload EPUB or audiobook" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="plus" size="md" />{/snippet}
      </ListRow>
      <ListRow title="External libraries" meta="Mounted folders & rescans" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="folder" size="md" />{/snippet}
      </ListRow>
      <ListRow title="Activity and jobs" meta="1 rendering" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="activity" size="md" />{/snippet}
      </ListRow>
      <ListRow title="Family and users" meta="Roles & shelf access" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="authors" size="md" />{/snippet}
      </ListRow>
      <ListRow title="Book requests" meta="Household queue" onclick={() => (manageOpen = false)}>
        {#snippet leading()}<Icon name="request" size="md" />{/snippet}
      </ListRow>
    </div>
  </Dialog>

  <Dialog
    bind:open={startSheetOpen}
    title="Chapters"
    subtitle="Start-edge side sheet at >= 640px"
    placement="start"
    onclose={() => (lastAction = 'Closed start side sheet')}
  >
    <div class="dialog-rows">
      <ListRow title="Chapter 1 · Prologue" meta="12:14" onclick={() => (startSheetOpen = false)} />
      <ListRow title="Chapter 2 · The Journey" meta="17:35" onclick={() => (startSheetOpen = false)} />
    </div>
  </Dialog>

  <Dialog
    bind:open={endSheetOpen}
    title="Search book"
    subtitle="End-edge side sheet at >= 640px"
    placement="end"
    onclose={() => (lastAction = 'Closed end side sheet')}
  >
    <div class="dialog-stack">
      <Field label="Find in book" bind:value={searchValue} autofocus />
      <p class="gallery-desc">Matches appear here as hairline rows.</p>
    </div>
  </Dialog>

  <Dialog
    bind:open={transparentSheetOpen}
    title="Appearance"
    subtitle="scrim='none', placement='end' (45dvh peek on phones)"
    placement="end"
    scrim="none"
    onclose={() => (lastAction = 'Closed transparent sheet')}
  >
    <div class="dialog-stack">
      <RadioList
        legend="Theme"
        options={[
          { value: 'auto', label: 'Auto' },
          { value: 'light', label: 'Light' },
          { value: 'sepia', label: 'Sepia' },
          { value: 'dark', label: 'Dark' },
        ]}
        value="auto"
        layout="inline"
      />
      <p class="gallery-desc">The page behind stays bright and readable while settings change.</p>
    </div>
  </Dialog>

  <ConfirmDialog
    bind:open={confirmDefaultOpen}
    title="Mark as unread?"
    message="Your reading position will reset to the beginning. Highlights and bookmarks stay intact."
    confirmLabel="Mark unread"
    onconfirm={() => {
      lastAction = 'Confirmed mark unread';
    }}
  />

  <ConfirmDialog
    bind:open={confirmDangerOpen}
    title="Remove offline copy?"
    message="This frees local storage on this device. The book remains in your library."
    confirmLabel="Remove"
    tone="danger"
    onconfirm={() => {
      lastAction = 'Confirmed remove offline copy';
    }}
  />
</div>

<style>
  :global(*),
  :global(*::before),
  :global(*::after) {
    box-sizing: border-box;
  }

  :global(html),
  :global(body) {
    margin: 0;
    padding: 0;
    min-height: 100dvh;
    background: var(--color-bg);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    -webkit-font-smoothing: antialiased;
    -webkit-tap-highlight-color: transparent;
    accent-color: var(--color-ink);
  }

  .gallery-page {
    min-height: 100dvh;
    background: var(--color-bg);
    color: var(--color-ink);
  }

  .gallery-header {
    position: sticky;
    top: 0;
    z-index: var(--z-chrome);
    background: var(--color-bg);
    border-bottom: var(--border-hairline) solid var(--color-line);
    padding-top: env(safe-area-inset-top, 0px);
  }

  .gallery-header-inner {
    max-width: var(--container-max);
    margin: 0 auto;
    padding: var(--space-3) var(--space-4);
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2) var(--space-4);
  }

  .gallery-title {
    margin: 0;
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
  }

  .gallery-sub,
  .gallery-status {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .gallery-main {
    max-width: var(--container-max);
    margin: 0 auto;
    padding: var(--space-4) var(--space-4) var(--space-14);
  }

  .gallery-section {
    padding: var(--space-6) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .gallery-section:first-child {
    padding-top: var(--space-2);
  }

  .gallery-section:last-child {
    border-bottom: 0;
  }

  .gallery-heading {
    margin: 0 0 var(--space-1);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
  }

  .gallery-desc {
    margin: 0 0 var(--space-4);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .icon-sizes {
    display: flex;
    align-items: center;
    gap: var(--space-5);
    margin-bottom: var(--space-4);
  }

  .size-sample {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .icon-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(var(--cover-hero-sm), 1fr));
    gap: var(--space-3);
  }

  .icon-cell {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-1);
    padding: var(--space-2) 0;
    color: var(--color-ink);
  }

  .icon-name {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .row-wrap {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-3);
  }

  .row-spacer {
    margin-top: var(--space-4);
  }

  .narrow-box {
    max-width: var(--sidebar-width);
  }

  .field-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--space-4);
  }

  .cover-showcase {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-4);
  }

  .controls-showcase {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--space-6);
    max-width: var(--dialog-max-w);
  }

  .controls-col {
    min-width: 0;
  }

  .skeleton-showcase {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: var(--space-4);
    max-width: var(--dialog-max-w);
  }

  .cover-sample {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    min-width: 0;
  }

  .cover-caption {
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .cover-sizes {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-6);
  }

  .cover-size-item {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .progress-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    max-width: var(--sidebar-width);
  }

  .progress-item {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .list-frame {
    border-top: var(--border-hairline) solid var(--color-line);
    max-width: var(--dialog-max-w);
  }

  .disclosure-frame {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mono-idx {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .dialog-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .dialog-rows {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .dialog-group {
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .dialog-group:first-child {
    padding-top: 0;
  }

  .dialog-group:last-child {
    padding-bottom: 0;
    border-bottom: 0;
  }

  .dialog-group-title {
    margin: 0 0 var(--space-1);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  @media (min-width: 640px) {
    .gallery-header-inner,
    .gallery-main {
      padding-inline: var(--space-6);
    }

    .field-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .cover-showcase {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      gap: var(--space-5);
    }
  }

  @media (min-width: 960px) {
    .gallery-header-inner,
    .gallery-main {
      padding-inline: var(--space-8);
    }

    .field-grid {
      grid-template-columns: repeat(3, minmax(0, 1fr));
    }
  }
</style>
