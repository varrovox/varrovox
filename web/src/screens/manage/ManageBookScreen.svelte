<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    bookCoverUrl,
    type BookDetail,
    type JobRow,
    type MatchSuggestionRow,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { createManageDraftController } from '../../lib/manageDraft.svelte';
  import { acceptSuggestedMatch, removeAcceptedMatch } from '../../lib/matches';
  import { offline } from '../../lib/offline.svelte';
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
  import { splitDisplayTitle } from '../../lib/format';
  import {
    Cover,
    Icon,
    ListRow,
    focusAfterRowRemoval,
    focusFirstInvalidField,
  } from '../../lib/ui';
  import MatchDismissConfirm from '../../components/MatchDismissConfirm.svelte';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import MatchSuggestionRowItem from '../../shell/MatchSuggestionRow.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import ShelfTagEditor from '../../components/ShelfTagEditor.svelte';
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

  let pendingMatches = $state<MatchSuggestionRow[]>([]);
  let matchBusy = $state<{ id: string; kind: 'accept' | 'dismiss' } | null>(null);
  let matchErrors = $state<Record<string, string>>({});
  let dismissMatchTarget = $state<{ match: MatchSuggestionRow; idx: number } | null>(null);
  let dismissMatchConfirmOpen = $state(false);

  let matchDialogOpen = $state(false);
  let coverDialogOpen = $state(false);
  let coverVersionBump = $state(0);

  let shellRef = $state<ManagePageShell | null>(null);
  let detailsRef = $state<ManageDetails | null>(null);
  let matchesSectionEl = $state<HTMLElement | null>(null);

  let removingBook = false;

  function isTransitioningAway(): boolean {
    return removingBook || matchBusy?.kind === 'accept';
  }

  const ctrl = createManageDraftController<BookDetail, BookDetailsDraft>({
    guardScope: 'manage-book',
    getSlug: () => slug,
    fetchDetail: (s) => api.getBook(s),
    getEntitySlug: (d) => d.summary.slug,
    createDraft: (d) => draftFromBookConfig(d.config),
    rebaseDraft: (draft, prev, next) => rebaseBookDetailsDraft(draft, prev.config, next.config),
    isDirty: (d, draft) => isBookSettingsDirty(d.config, draft),
    loadErrorFallback: 'Couldn’t load book settings.',
    isLeaving: () => isTransitioningAway(),
    onFetched: (_res, reqSlug) => {
      api
        .listMatches(reqSlug)
        .then((res) => {
          if (!ctrl.destroyed && slug === reqSlug) {
            pendingMatches = res.matches || [];
          }
        })
        .catch(() => {});
    },
    onNotFound: () => {
      pendingMatches = [];
    },
    onResetForSlug: () => {
      pendingMatches = [];
      matchBusy = null;
      matchErrors = {};
      dismissMatchTarget = null;
      dismissMatchConfirmOpen = false;
      removingBook = false;
      matchDialogOpen = false;
      coverDialogOpen = false;
    },
    focusHeading: () => shellRef?.focusHeading(),
  });

  let detail = $derived(ctrl.detail);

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

  export async function reload(resetDraftState = false, forceAttempt = false) {
    await ctrl.reload(resetDraftState, forceAttempt);
  }

  async function handleSave() {
    if (!detail || !ctrl.draft || ctrl.saving) return;
    const reqSlug = slug;
    if (Object.keys(validateBookDetailsDraft(ctrl.draft, detail.config)).length > 0) {
      focusFirstInvalidField(shellRef?.getPageEl());
      return;
    }
    const patch = buildBookSettingsPatch(detail.config, ctrl.draft);
    if (Object.keys(patch).length === 0) return;
    ctrl.beginSave();
    try {
      const updated = await api.patchConfig(reqSlug, patch);
      if (ctrl.destroyed || slug !== reqSlug) return;
      ctrl.adoptDetail(updated, true, false);
      onOrganizationChanged?.();
      onNotify('Book settings saved.');
      void ctrl.restoreLostFocus();
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not save book settings.';
      ctrl.saveError = msg;
      onNotify(msg, true);
      void reload();
    } finally {
      ctrl.finishSave(reqSlug);
    }
  }

  function handleDetailUpdated(updated: BookDetail) {
    ctrl.adoptDetail(updated);
    onOrganizationChanged?.();
  }

  function handleMetadataOrCoverApplied(updated: BookDetail) {
    ctrl.adoptDetail(updated);
    coverVersionBump++;
    onOrganizationChanged?.();
  }

  async function applyShelfChange(clean: string, enabled: boolean) {
    if (!detail) return;
    const reqSlug = slug;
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
    const updated = await api.patchConfig(reqSlug, { tags: nextTags });
    if (ctrl.destroyed || slug !== reqSlug) return;
    ctrl.adoptDetail(updated);
    onOrganizationChanged?.();
    onNotify(enabled ? `Added to “${clean}”.` : `Removed from “${clean}”.`);
  }

  async function handleAcceptSuggestedMatch(m: MatchSuggestionRow, idx: number) {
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
      const res = await acceptSuggestedMatch(m, {
        isCancelled: () => ctrl.destroyed || slug !== reqSlug,
        onNotify,
        onJobCreated,
      });
      if (!res) return;
      pendingMatches = removeAcceptedMatch(pendingMatches, m);
      removed = true;
      onOrganizationChanged?.();
      if (res.epub_slug && res.epub_slug !== reqSlug) {
        ctrl.unregisterLeaveGuard();
        onOpenManageBook(res.epub_slug);
        return;
      }
      if (res.book) {
        ctrl.adoptDetail(res.book);
      } else {
        // reload() stands down while an accept is in flight; this one is over.
        matchBusy = null;
        void reload();
      }
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not link match.';
      matchErrors = { ...matchErrors, [m.id]: msg };
      onNotify(msg, true);
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) matchBusy = null;
    }
    if (removed) {
      await tick();
      if (pendingMatches.length > 0) {
        focusAfterRowRemoval(matchesSectionEl, '[data-focus-action="match-link"]', idx);
      } else {
        detailsRef?.focusHeading();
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
      if (ctrl.destroyed || slug !== reqSlug) return;
      pendingMatches = pendingMatches.filter((x) => x.id !== m.id);
      onOrganizationChanged?.();
      onNotify('Match dismissed.');
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) matchBusy = null;
    }
  }

  async function handleAfterDismissSuggestedMatch() {
    const target = dismissMatchTarget;
    dismissMatchTarget = null;
    if (!target || ctrl.destroyed) return;
    await tick();
    if (pendingMatches.length > 0) {
      focusAfterRowRemoval(matchesSectionEl, '[data-focus-action="match-dismiss"]', target.idx);
    } else {
      detailsRef?.focusHeading();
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
  loading={ctrl.loading}
  hasData={Boolean(detail && ctrl.draft)}
  notFound={ctrl.notFound}
  loadError={ctrl.loadError}
  hasBottomBar={ctrl.isDirty}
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

  {#if detail && ctrl.draft}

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
              onAccept={() => void handleAcceptSuggestedMatch(m, idx)}
              onDismiss={() => requestDismissSuggestedMatch(m, idx)}
            />
          {/each}
        </div>
      </section>
    {/if}

    <ManageDetails
      bind:this={detailsRef}
      {slug}
      {detail}
      bind:draft={ctrl.draft}
      {meta}
      {allSeries}
      allGenres={allGenres.length > 0 ? allGenres : meta?.all_genres || []}
      isOffline={offline.isOffline}
      saving={ctrl.saving}
      isDirty={ctrl.isDirty}
      onOpenMatchMetadata={() => (matchDialogOpen = true)}
      onOpenCover={() => (coverDialogOpen = true)}
      onSave={() => void handleSave()}
      onUpdated={handleDetailUpdated}
      {onNotify}
    />

    <section class="mb-section" aria-labelledby="mb-shelves-heading">
      <h2 id="mb-shelves-heading" class="mb-section-title">Shelves</h2>
      <p class="mb-hint">People limited to shelves see only the books on them.</p>
      <ShelfTagEditor
        selectedTags={detail.config.tags || []}
        allTags={meta?.all_tags || []}
        disabled={ctrl.saving}
        resetKey={slug}
        showInlineError
        onApply={applyShelfChange}
        {onNotify}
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
        ctrl.adoptDetail(updated);
        onOrganizationChanged?.();
      }}
      onRemovingChange={(active) => {
        removingBook = active;
      }}
      onRemoved={(msg) => {
        ctrl.unregisterLeaveGuard();
        onNotify(msg);
        onRemovedToLibrary();
        onOrganizationChanged?.();
      }}
      {onNotify}
    />

    {#if ctrl.isDirty}
      <SaveBar
        label="Unsaved changes"
        error={ctrl.saveError}
        secondaryLabel="Discard"
        primaryLabel={ctrl.saving ? 'Saving…' : 'Save'}
        primaryBusy={ctrl.saving}
        onSecondary={() => ctrl.discard()}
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
      canUseOnline={Boolean(meta?.discover_enabled) && !offline.isOffline}
      onApplied={handleMetadataOrCoverApplied}
      onOpenMatchMetadata={() => (matchDialogOpen = true)}
      {onNotify}
    />

    <MatchDismissConfirm
      bind:open={dismissMatchConfirmOpen}
      match={dismissMatchTarget?.match ?? null}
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
