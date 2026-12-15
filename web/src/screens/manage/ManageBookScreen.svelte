<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    isNetworkError,
    type BookDetail,
    type JobRow,
    type MatchSuggestionRow,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { leaveGuard } from '../../lib/leaveGuard';
  import {
    buildBookSettingsPatch,
    draftFromBookConfig,
    isBookSettingsDirty,
    rebaseBookDetailsDraft,
    validateBookDetailsDraft,
    type BookDetailsDraft,
  } from '../../lib/manage';
  import {
    computeManageAudioState,
    summarizeBookAudioRow,
    summarizeStudioRow,
  } from '../../lib/manageAudio';
  import { splitDisplayTitle } from '../../lib/shelf';
  import {
    ConfirmDialog,
    Cover,
    Icon,
    ListRow,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import MatchSuggestionRowItem from '../../shell/MatchSuggestionRow.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import ShelfPicker from '../../shell/ShelfPicker.svelte';
  import CoverDialog from './CoverDialog.svelte';
  import ManageDetails from './ManageDetails.svelte';
  import ManageFiles from './ManageFiles.svelte';
  import ManageRemove from './ManageRemove.svelte';
  import MatchMetadataDialog from './MatchMetadataDialog.svelte';

  interface Props {
    slug: string;
    meta: ServerMeta | null;
    allSeries?: readonly SeriesSummary[];
    allGenres?: readonly string[];
    jobs?: readonly JobRow[];
    onBack: () => void;
    onOpenBook: (slug: string) => void;
    onOpenManageBook: (slug: string) => void;
    onOpenAudio: (slug: string) => void;
    onOpenStudio?: (slug: string) => void;
    onRemovedToLibrary: () => void;
    onJobCreated?: (job: JobRow) => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    meta,
    allSeries = [],
    allGenres = [],
    jobs = [],
    onBack,
    onOpenBook,
    onOpenManageBook,
    onOpenAudio,
    onOpenStudio,
    onRemovedToLibrary,
    onJobCreated,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let detail = $state<BookDetail | null>(null);
  let draft = $state<BookDetailsDraft | null>(null);
  let customTag = $state('');
  let busyShelfTag = $state('');
  let shelfError = $state('');
  let pendingMatches = $state<MatchSuggestionRow[]>([]);
  let matchBusy = $state<{ id: string; kind: 'accept' | 'dismiss' } | null>(null);
  let matchErrors = $state<Record<string, string>>({});
  let dismissMatchTarget = $state<{ match: MatchSuggestionRow; idx: number } | null>(null);
  let dismissMatchConfirmOpen = $state(false);

  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');

  let matchDialogOpen = $state(false);
  let coverDialogOpen = $state(false);
  let coverVersionBump = $state(0);

  let shellRef = $state<ManagePageShell | null>(null);
  let matchesSectionEl = $state<HTMLElement | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  let removingBook = false;
  const leaveGuardId = leaveGuard.createId('manage-book');

  function isTransitioningAway(): boolean {
    return removingBook || matchBusy?.kind === 'accept';
  }

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  let isDirty = $derived(
    Boolean(detail && draft && isBookSettingsDirty(detail.config, draft))
  );

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty && !isTransitioningAway());
  });

  let bookSeriesName = $derived(
    detail?.summary.series || detail?.series_links?.[0]?.series_name || ''
  );
  let titleParts = $derived(
    detail
      ? splitDisplayTitle(detail.summary.title, detail.summary.subtitle, bookSeriesName)
      : { main: '', sub: '' }
  );
  let coverSrc = $derived(
    detail?.summary.cover_path
      ? bookCoverUrl(
          detail.summary.slug,
          coverVersionBump > 0
            ? `${detail.summary.updated_at || ''}-${coverVersionBump}`
            : detail.summary.updated_at,
          detail.summary.cover_path
        )
      : ''
  );
  let audioState = $derived(detail ? computeManageAudioState(detail) : null);
  let audioSummary = $derived(
    detail ? summarizeBookAudioRow(detail, meta?.voices || []) : ''
  );
  let studioSummary = $derived(detail ? summarizeStudioRow(detail) : '');

  /**
   * Take a newer copy of the book. Unless `reset`, a draft is carried over field by field:
   * untouched fields follow the server, touched fields keep what was typed, so a reload under
   * unsaved edits can neither lose them nor make server-side changes look like edits.
   */
  function adoptDetail(updated: BookDetail, reset = false, fromReload = false) {
    // An action's answer is newer than any reload still in flight; that reload must not land on it.
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const prev = detail;
    detail = updated;
    draft =
      !reset && prev && draft && prev.summary.slug === updated.summary.slug
        ? rebaseBookDetailsDraft(draft, prev.config, updated.config)
        : draftFromBookConfig(updated.config);
    if (!isBookSettingsDirty(updated.config, draft)) saveError = '';
  }

  /** After an action removed the control that had focus, put focus somewhere sensible. */
  async function restoreLostFocus(target?: HTMLElement | null) {
    await tick();
    if (!focusIsLost()) return;
    if (target) target.focus({ preventScroll: true });
    else shellRef?.focusHeading();
  }

  export async function reload(resetDraftState = false, forceAttempt = false) {
    if (isTransitioningAway()) return;
    const reqSlug = slug;
    const seq = ++reloadSeq;
    const retryingFromError = Boolean(loadError && !detail);

    if (!forceAttempt && typeof navigator !== 'undefined' && navigator.onLine === false) {
      loading = false;
      return;
    }

    const sameBook = detail?.summary.slug === reqSlug;
    if (!sameBook || retryingFromError) {
      loading = true;
    }

    try {
      const d = await api.getBook(reqSlug);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || isTransitioningAway()) return;
      offline.setServerReachable(true);
      adoptDetail(d, resetDraftState, true);
      loadError = '';
      notFound = false;

      api
        .listMatches(reqSlug)
        .then((res) => {
          if (!destroyed && slug === reqSlug) {
            pendingMatches = res.matches || [];
          }
        })
        .catch(() => {});

      if (retryingFromError) {
        await tick();
        shellRef?.focusHeading();
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || isTransitioningAway()) {
        return;
      }
      if (e instanceof ApiError && e.status === 404) {
        detail = null;
        draft = null;
        pendingMatches = [];
        loadError = '';
        notFound = true;
        return;
      }
      if (isNetworkError(e)) {
        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
          offline.setServerReachable(false);
          return;
        }
        if (!detail || detail.summary.slug !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg =
        e instanceof Error && e.message ? e.message : 'Couldn’t load book settings.';
      if (!detail || detail.summary.slug !== reqSlug) {
        loadError = msg;
      }
    } finally {
      if (!destroyed && seq === reloadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    void slug;
    untrack(() => {
      detail = null;
      draft = null;
      customTag = '';
      busyShelfTag = '';
      shelfError = '';
      pendingMatches = [];
      matchBusy = null;
      matchErrors = {};
      dismissMatchTarget = null;
      dismissMatchConfirmOpen = false;
      loadError = '';
      notFound = false;
      removingBook = false;
      saveError = '';
      matchDialogOpen = false;
      coverDialogOpen = false;
      void reload(true);
    });
  });

  function handleDiscard() {
    if (!detail || saving) return;
    draft = draftFromBookConfig(detail.config);
    saveError = '';
    void restoreLostFocus();
  }

  async function handleSave() {
    if (!detail || !draft || saving) return;
    const reqSlug = slug;
    if (Object.keys(validateBookDetailsDraft(draft, detail.config)).length > 0) {
      // The message is under the field; a refused save moves focus to it.
      shellRef?.getPageEl()?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
      return;
    }
    const patch = buildBookSettingsPatch(detail.config, draft);
    if (Object.keys(patch).length === 0) return;
    saving = true;
    saveError = '';
    // A reload issued before this save must not land after it with the older copy.
    reloadSeq++;
    loading = false;
    try {
      const updated = await api.patchConfig(reqSlug, patch);
      if (destroyed || slug !== reqSlug) return;
      detail = updated;
      draft = draftFromBookConfig(updated.config);
      customTag = '';
      onOrganizationChanged?.();
      onNotify('Book settings saved.');
      void restoreLostFocus();
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not save book settings.';
      saveError = msg;
      onNotify(msg, true);
      // The save stood down any reload in flight; ask again so the page is not left stale.
      void reload();
    } finally {
      if (!destroyed && slug === reqSlug) saving = false;
    }
  }

  function handleDetailUpdated(updated: BookDetail) {
    adoptDetail(updated);
    onOrganizationChanged?.();
  }

  function handleMetadataOrCoverApplied(updated: BookDetail) {
    adoptDetail(updated);
    coverVersionBump++;
    onOrganizationChanged?.();
  }

  async function applyShelfChange(tag: string, enabled: boolean, busyKey: string) {
    if (!detail || saving || busyShelfTag) return;
    const reqSlug = slug;
    const clean = tag.trim().toLowerCase();
    if (!clean) return;
    const current = Array.from(
      new Set((detail.config.tags || []).map((t) => t.trim().toLowerCase()).filter(Boolean))
    );
    const hasTag = current.includes(clean);
    if (enabled && hasTag) {
      onNotify(`Already on “${clean}”.`);
      return;
    }
    if (!enabled && !hasTag) return;
    const nextTags = enabled ? [...current, clean] : current.filter((t) => t !== clean);

    busyShelfTag = busyKey;
    shelfError = '';
    try {
      const updated = await api.patchConfig(reqSlug, { tags: nextTags });
      if (destroyed || slug !== reqSlug) return;
      adoptDetail(updated);
      onOrganizationChanged?.();
      onNotify(enabled ? `Added to “${clean}”.` : `Removed from “${clean}”.`);
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not update shelves.';
      shelfError = msg;
      onNotify(msg, true);
    } finally {
      if (!destroyed && slug === reqSlug) busyShelfTag = '';
    }
  }

  async function acceptSuggestedMatch(m: MatchSuggestionRow, idx: number) {
    if (matchBusy) return;
    const reqSlug = slug;
    matchBusy = { id: m.id, kind: 'accept' };
    if (matchErrors[m.id]) {
      const next = { ...matchErrors };
      delete next[m.id];
      matchErrors = next;
    }
    let removed = false;
    try {
      const res = await api.acceptMatch(m.id, { sync: true });
      if (destroyed || slug !== reqSlug) return;
      pendingMatches = pendingMatches.filter(
        (x) => x.id !== m.id && x.epub_slug !== m.epub_slug && x.audio_slug !== m.audio_slug
      );
      removed = true;
      if (res.job) onJobCreated?.(res.job);
      onOrganizationChanged?.();
      if (res.sync_error) {
        onNotify(`Linked, but sync could not start: ${res.sync_error}`, true);
      } else if (res.job) {
        onNotify('Linked and syncing audiobook in the background.');
      } else {
        onNotify('Linked. Ready to sync.');
      }
      if (res.epub_slug && res.epub_slug !== reqSlug) {
        leaveGuard.unregister(leaveGuardId);
        onOpenManageBook(res.epub_slug);
        return;
      }
      if (res.book) {
        adoptDetail(res.book);
      } else {
        // reload() stands down while an accept is in flight; this one is over.
        matchBusy = null;
        void reload();
      }
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not link match.';
      matchErrors = { ...matchErrors, [m.id]: msg };
      onNotify(msg, true);
    } finally {
      if (!destroyed && slug === reqSlug) matchBusy = null;
    }
    if (removed) {
      await tick();
      if (pendingMatches.length > 0) {
        focusAfterRowRemoval(matchesSectionEl, '[data-focus-action="match-link"]', idx);
      } else {
        shellRef?.getPageEl()?.querySelector<HTMLElement>('#mb-details-heading')?.focus({ preventScroll: true });
      }
    }
  }

  function requestDismissSuggestedMatch(m: MatchSuggestionRow, idx: number) {
    if (matchBusy) return;
    dismissMatchTarget = { match: m, idx };
    dismissMatchConfirmOpen = true;
  }

  async function confirmDismissSuggestedMatch() {
    const target = dismissMatchTarget;
    if (!target) return;
    const { match: m } = target;
    const reqSlug = slug;
    matchBusy = { id: m.id, kind: 'dismiss' };
    if (matchErrors[m.id]) {
      const next = { ...matchErrors };
      delete next[m.id];
      matchErrors = next;
    }
    try {
      await api.dismissMatch(m.id);
      if (destroyed || slug !== reqSlug) return;
      pendingMatches = pendingMatches.filter((x) => x.id !== m.id);
      onOrganizationChanged?.();
      onNotify('Match dismissed.');
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Could not dismiss match.';
        matchErrors = { ...matchErrors, [m.id]: msg };
        onNotify(msg, true);
      }
      throw e;
    } finally {
      if (!destroyed && slug === reqSlug) matchBusy = null;
    }
  }

  async function handleAfterDismissSuggestedMatch() {
    const target = dismissMatchTarget;
    dismissMatchTarget = null;
    if (!target || destroyed) return;
    await tick();
    if (pendingMatches.length > 0) {
      focusAfterRowRemoval(matchesSectionEl, '[data-focus-action="match-dismiss"]', target.idx);
    } else {
      shellRef
        ?.getPageEl()
        ?.querySelector<HTMLElement>('#mb-details-heading')
        ?.focus({ preventScroll: true });
    }
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title="Book settings"
  backLabel="Book"
  offlineMessage="You’re offline. Book settings need the server."
  loadingLabel="Loading book settings"
  notFoundTitle="Book not found"
  notFoundMessage="This book is no longer in the library."
  notFoundBackLabel="Back to library"
  notFoundIcon="library"
  errorTitle="Couldn’t load book settings"
  errorBackLabel="Back to book"
  isOffline={offline.isOffline}
  {loading}
  hasData={Boolean(detail && draft)}
  {notFound}
  {loadError}
  hasBottomBar={isDirty}
  itemHref={`#/books/${encodeURIComponent(slug)}`}
  itemTitle={detail ? titleParts.main || detail.summary.title : ''}
  itemSubtitle={detail ? titleParts.sub : ''}
  itemMeta={detail ? detail.summary.author || 'Unknown author' : ''}
  {onBack}
  onNotFoundBack={onRemovedToLibrary}
  onRetry={() => void reload(true, true)}
  onOpenItem={() => onOpenBook(slug)}
>
  {#snippet itemMedia()}
    {#if detail}
      <Cover src={coverSrc} title={titleParts.main || detail.summary.title} size="thumb" decorative />
    {/if}
  {/snippet}

  {#if detail && draft}

    {#if pendingMatches.length > 0}
      <section
        class="mb-section"
        aria-labelledby="mb-matches-heading"
        bind:this={matchesSectionEl}
      >
        <div class="mb-section-head">
          <h2 id="mb-matches-heading" class="mb-section-title" tabindex="-1">
            {pendingMatches.length === 1 ? 'Suggested match' : 'Suggested matches'}
          </h2>
          <span class="mb-section-count">{pendingMatches.length}</span>
        </div>
        <div class="mb-match-list">
          {#each pendingMatches as m, idx (m.id)}
            <MatchSuggestionRowItem
              match={m}
              acceptBusy={matchBusy?.id === m.id && matchBusy.kind === 'accept'}
              dismissBusy={matchBusy?.id === m.id && matchBusy.kind === 'dismiss'}
              otherBusy={Boolean(matchBusy)}
              error={matchErrors[m.id] || ''}
              {onOpenBook}
              onAccept={() => void acceptSuggestedMatch(m, idx)}
              onDismiss={() => requestDismissSuggestedMatch(m, idx)}
            />
          {/each}
        </div>
      </section>
    {/if}

    <ManageDetails
      {slug}
      {detail}
      bind:draft
      {meta}
      {allSeries}
      allGenres={allGenres.length > 0 ? allGenres : meta?.all_genres || []}
      isOffline={offline.isOffline}
      {saving}
      {isDirty}
      onOpenMatchMetadata={() => (matchDialogOpen = true)}
      onOpenCover={() => (coverDialogOpen = true)}
      onSave={() => void handleSave()}
      onUpdated={handleDetailUpdated}
      {onNotify}
    />

    <section class="mb-section" aria-labelledby="mb-shelves-heading">
      <h2 id="mb-shelves-heading" class="mb-section-title">Shelves</h2>
      <p class="mb-hint">People limited to shelves see only the books on them.</p>
      <ShelfPicker
        selectedTags={detail.config.tags || []}
        allTags={meta?.all_tags || []}
        bind:customTag
        busy={saving}
        busyTag={busyShelfTag}
        error={shelfError}
        onToggleTag={(tag, enabled) => void applyShelfChange(tag, enabled, tag)}
        onAddTag={(tag) => void applyShelfChange(tag, true, '__custom__')}
      />
    </section>

    <section class="mb-section" aria-labelledby="mb-narration-heading">
      <h2 id="mb-narration-heading" class="mb-section-title">Narration and audio</h2>
      <div class="mb-row-wrap">
        <ListRow
          title="Voice, audio and pairing"
          subtitle={audioSummary}
          onclick={() => onOpenAudio(slug)}
        >
          {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
        </ListRow>
        {#if onOpenStudio && audioState?.showStudio}
          <ListRow
            title="Narration studio"
            subtitle={studioSummary}
            onclick={() => onOpenStudio(slug)}
          >
            {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
          </ListRow>
        {/if}
      </div>
    </section>

    <ManageFiles {slug} {detail} {meta} {jobs} {onNotify} />

    <ManageRemove
      {slug}
      {detail}
      onReset={(updated) => {
        adoptDetail(updated);
        onOrganizationChanged?.();
      }}
      onRemovingChange={(active) => {
        removingBook = active;
      }}
      onRemoved={(msg) => {
        leaveGuard.unregister(leaveGuardId);
        onNotify(msg);
        onRemovedToLibrary();
        onOrganizationChanged?.();
      }}
      {onNotify}
    />

    {#if isDirty}
      <SaveBar
        label="Unsaved changes"
        error={saveError}
        secondaryLabel="Discard"
        primaryLabel={saving ? 'Saving…' : 'Save'}
        primaryBusy={saving}
        onSecondary={handleDiscard}
        onPrimary={() => void handleSave()}
      />
    {/if}

    <MatchMetadataDialog
      bind:open={matchDialogOpen}
      {detail}
      onApplied={handleMetadataOrCoverApplied}
      {onNotify}
    />

    <CoverDialog
      bind:open={coverDialogOpen}
      {detail}
      {coverSrc}
      onApplied={handleMetadataOrCoverApplied}
      onOpenMatchMetadata={() => (matchDialogOpen = true)}
      {onNotify}
    />

    <ConfirmDialog
      bind:open={dismissMatchConfirmOpen}
      title="Dismiss suggested match?"
      message={dismissMatchTarget
        ? `“${dismissMatchTarget.match.epub_book?.title || dismissMatchTarget.match.epub_slug}” and “${dismissMatchTarget.match.audio_book?.title || dismissMatchTarget.match.audio_slug}” will not be suggested as a pair again. You can still link them manually later from Narration and audio.`
        : ''}
      confirmLabel="Dismiss match"
      cancelLabel="Keep"
      tone="danger"
      onconfirm={confirmDismissSuggestedMatch}
      onafterconfirm={() => void handleAfterDismissSuggestedMatch()}
      oncancel={() => {
        dismissMatchTarget = null;
      }}
    />
  {/if}
</ManagePageShell>

<style>
  .mb-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mb-section-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .mb-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .mb-section-title:focus {
    outline: none;
  }

  .mb-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .mb-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .mb-match-list {
    display: flex;
    flex-direction: column;
  }

  .mb-row-wrap {
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
