<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type BookSummary,
    type CollectionSummary,
    type JobRow,
    type SeriesDetailResponse,
    type SeriesOrderPreview,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { covers } from '../../lib/covers.svelte';
  import { seriesCoverSlugs } from '../../lib/detail';
  import { isIMEComposing } from '../../lib/format';
  import {
    createBulkShelfUpdater,
    createDeleteAndExitAction,
    createManageDraftController,
  } from '../../lib/manageDraft.svelte';
  import { offline } from '../../lib/offline.svelte';
  import { slugRenames } from '../../lib/slugRenames';
  import {
    applySyncPreviewToOrderDraft,
    buildSeriesDetailsPatch,
    buildSeriesOrderPayload,
    computeShelfCoverage,
    draftFromSeries,
    filterBooksToAddToSeries,
    findActiveSeriesEnrichJob,
    isSeriesDetailsDirty,
    isSeriesOrderDirty,
    orderDraftFromSeriesBooks,
    rebaseSeriesDetailsDraft,
    rebaseSeriesOrderDraft,
    syncPreviewMatchesCurrent,
    validateSeriesOrderDraft,
    type SeriesDetailsDraft,
    type SeriesOrderDraftItem,
  } from '../../lib/organize';
  import {
    Button,
    ConfirmDialog,
    Field,
    StackCover,
    focusFirstInvalidField,
    focusIsLost,
  } from '../../lib/ui';
  import JobProgressCard from '../../components/JobProgressCard.svelte';
  import MergeEntitySection from '../../components/MergeEntitySection.svelte';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import ShelfTagEditor from '../../components/ShelfTagEditor.svelte';
  import SearchAddList, { type SearchAddItem } from './SearchAddList.svelte';
  import SeriesOrderSection from './SeriesOrderSection.svelte';
  import SeriesOrderSyncDialog from './SeriesOrderSyncDialog.svelte';

  interface Props {
    slug: string;
    meta: ServerMeta | null;
    allBooks?: readonly BookSummary[];
    allSeries?: readonly SeriesSummary[];
    allCollections?: readonly CollectionSummary[];
    jobs?: readonly JobRow[];
    onBack: () => void;
    onOpenSeries: (slug: string) => void;
    onSlugChanged: (nextSlug: string) => void;
    onDeletedToList: () => void;
    onJobCreated?: (job: JobRow) => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    meta,
    allBooks = [],
    allSeries = [],
    allCollections = [],
    jobs = [],
    onBack,
    onOpenSeries,
    onSlugChanged,
    onDeletedToList,
    onJobCreated,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  interface SeriesCombinedDraft {
    details: SeriesDetailsDraft;
    order: SeriesOrderDraftItem[];
  }

  let checkingOnline = $state(false);
  let syncPreview = $state<SeriesOrderPreview | null>(null);
  let syncDialogOpen = $state(false);

  let addBookQuery = $state('');
  let addingBookSlug = $state('');
  let addBookRef = $state<SearchAddList | null>(null);

  let addToColSlug = $state('');
  let addingToCol = $state(false);

  let startingEnrich = $state(false);
  let cancellingEnrich = $state(false);
  let enrichHeadingEl = $state<HTMLHeadingElement | null>(null);

  let deleteConfirmOpen = $state(false);
  let shellRef = $state<ManagePageShell | null>(null);

  let prevEnrichRunning = false;

  const exitAction = createDeleteAndExitAction({
    unregisterLeaveGuard: () => ctrl.unregisterLeaveGuard(),
    onOrganizationChanged: () => onOrganizationChanged?.(),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
    onExit: () => onDeletedToList(),
  });

  const ctrl = createManageDraftController<SeriesDetailResponse, SeriesCombinedDraft>({
    guardScope: 'manage-series',
    getSlug: () => slug,
    fetchDetail: (s) => api.getSeries(s),
    normalizeDetail: (res) => ({
      ...res,
      books: res.books ?? [],
      collections: res.collections ?? [],
    }),
    getEntitySlug: (d) => d.series.slug,
    createDraft: (d) => ({
      details: draftFromSeries(d.series),
      order: orderDraftFromSeriesBooks(d.books ?? []),
    }),
    rebaseDraft: (draft, prev, next) => ({
      details: rebaseSeriesDetailsDraft(draft.details, prev.series, next.series),
      order: rebaseSeriesOrderDraft(draft.order, prev.books ?? [], next.books ?? []),
    }),
    isDirty: (d, draft) =>
      isSeriesDetailsDirty(d.series, draft.details) || isSeriesOrderDirty(d.books ?? [], draft.order),
    loadErrorFallback: 'Couldn’t load series.',
    isLeaving: () => exitAction.isLeaving,
    onResetForSlug: () => {
      checkingOnline = false;
      syncPreview = null;
      syncDialogOpen = false;
      addBookQuery = '';
      addingBookSlug = '';
      addToColSlug = '';
      addingToCol = false;
      deleteConfirmOpen = false;
      exitAction.reset();
    },
    focusHeading: () => shellRef?.focusHeading(),
  });

  let series = $derived(ctrl.detail?.series ?? null);
  let savedBooks = $derived(ctrl.detail?.books ?? []);

  let booksBySlug = $derived(new Map(allBooks.map((b) => [b.slug, b])));
  let heroCovers = $derived.by(() => {
    const [c1, c2] = seriesCoverSlugs(series);
    return [
      covers.forSlug(c1, booksBySlug) || '',
      covers.forSlug(c2, booksBySlug) || '',
    ] as const;
  });

  let memberSlugSet = $derived(new Set(savedBooks.map((e) => e.book.slug)));
  let addBookItems = $derived<SearchAddItem[]>(
    filterBooksToAddToSeries(allBooks, memberSlugSet, addBookQuery).map((b) => ({
      slug: b.slug,
      title: b.title,
      subtitle: b.author || 'Unknown author',
      kind: 'book',
      coverSrc: covers.forBook(b) || '',
    }))
  );

  let shelfCoverage = $derived(
    computeShelfCoverage(
      savedBooks.map((e) => e.book),
      meta?.all_tags || []
    )
  );

  let existingColSlugSet = $derived(new Set((ctrl.detail?.collections || []).map((c) => c.slug)));
  let colOptions = $derived([
    { value: '', label: 'Select a collection…' },
    ...allCollections
      .filter((c) => c.can_edit && !existingColSlugSet.has(c.slug))
      .map((c) => ({ value: c.slug, label: c.name })),
  ]);

  let mergeCandidates = $derived(allSeries.filter((s) => s.slug !== slug));

  let enrichJobState = $derived(findActiveSeriesEnrichJob(jobs, slug));
  let canUseOnline = $derived(Boolean(meta?.discover_enabled && !offline.isOffline));

  $effect(() => {
    const running = Boolean(enrichJobState.forThisSeries);
    if (prevEnrichRunning && !running) {
      void ctrl.restoreLostFocus(enrichHeadingEl);
      void reload(false);
    }
    prevEnrichRunning = running;
  });

  export async function reload(resetDraftState = false, forceAttempt = false) {
    await ctrl.reload(resetDraftState, forceAttempt);
  }

  function handleNameBlur() {
    if (ctrl.draft && series && !ctrl.draft.details.name.trim()) {
      ctrl.draft.details.name = series.name;
    }
  }

  async function handleSave() {
    // An add in flight is not in the draft yet, and Save replaces the whole list.
    if (!ctrl.detail || !ctrl.draft || ctrl.saving || addingBookSlug) return;
    const reqSlug = slug;

    const orderErrs = validateSeriesOrderDraft(ctrl.draft.order);
    if (Object.keys(orderErrs).length > 0) {
      focusFirstInvalidField(shellRef?.getPageEl());
      return;
    }

    const detailsPatch = buildSeriesDetailsPatch(ctrl.detail.series, ctrl.draft.details);
    const hasDetailsChange = Object.keys(detailsPatch).length > 0;
    const hasOrderChange = isSeriesOrderDirty(ctrl.detail.books ?? [], ctrl.draft.order);
    if (!hasDetailsChange && !hasOrderChange) return;

    ctrl.beginSave();
    let activeSlug = ctrl.detail.series.slug;
    let detailsSucceeded = false;

    try {
      if (hasDetailsChange) {
        const updated = await api.updateSeries(activeSlug, detailsPatch);
        if (ctrl.destroyed || slug !== reqSlug) return;
        activeSlug = updated.slug || activeSlug;
        detailsSucceeded = true;
        // Reflect saved details immediately so a failure in step 2 does not re-send or lose them.
        const nextSeries = {
          ...ctrl.detail.series,
          slug: activeSlug,
          name: updated.name || detailsPatch.name || ctrl.detail.series.name,
          description:
            detailsPatch.description !== undefined
              ? detailsPatch.description
              : ctrl.detail.series.description,
        };
        ctrl.detail = { ...ctrl.detail, series: nextSeries };
        ctrl.draft.details = draftFromSeries(nextSeries);
      }

      let yearUpdates = 0;
      if (hasOrderChange) {
        const payload = buildSeriesOrderPayload(ctrl.draft.order);
        yearUpdates = payload.yearUpdates;
        await api.setSeriesBooks(activeSlug, payload.books, true);
        if (ctrl.destroyed || slug !== reqSlug) return;
      }

      onOrganizationChanged?.();
      const fresh = await api.getSeries(activeSlug).catch(() => null);
      if (ctrl.destroyed || slug !== reqSlug) return;
      if (fresh) {
        ctrl.adoptDetail(fresh, true, false);
      }
      onNotify(
        yearUpdates > 0
          ? `Saved series order and ${yearUpdates} publication ${yearUpdates === 1 ? 'year' : 'years'}.`
          : 'Series saved.'
      );
      if (activeSlug !== reqSlug) {
        ctrl.saving = false;
        onSlugChanged(activeSlug);
        if (!fresh) void reload(true, true);
        void ctrl.restoreLostFocus();
      } else {
        void ctrl.restoreLostFocus();
      }
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      const rawMsg = e instanceof Error && e.message ? e.message : 'Couldn’t save series.';
      if (detailsSucceeded) {
        ctrl.saveError = `Details saved, but the book order could not be saved: ${rawMsg}`;
        onOrganizationChanged?.();
        if (activeSlug !== reqSlug) {
          ctrl.saving = false;
          onSlugChanged(activeSlug);
        }
      } else {
        ctrl.saveError = rawMsg;
      }
      onNotify(ctrl.saveError, true);
    } finally {
      ctrl.finishSave(reqSlug, activeSlug);
    }
  }

  async function handleCheckOrderOnline() {
    if (!series || checkingOnline || ctrl.saving) return;
    const reqSlug = slug;
    checkingOnline = true;
    try {
      const preview = await api.syncSeriesOrder(series.slug);
      if (ctrl.destroyed || slug !== reqSlug) return;
      if (syncPreviewMatchesCurrent(preview)) {
        onNotify('The order online matches yours.');
        return;
      }
      syncPreview = preview;
      syncDialogOpen = true;
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not check series order online.',
        true
      );
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        checkingOnline = false;
      }
    }
  }

  function handleApplySyncPreview(applyYears: boolean) {
    if (!syncPreview || !ctrl.draft) return;
    ctrl.draft.order = applySyncPreviewToOrderDraft(ctrl.draft.order, syncPreview, applyYears);
    syncPreview = null;
    onNotify('Order applied to the list. Save to keep it.');
  }

  async function handleAddBook(item: SearchAddItem) {
    if (!series || addingBookSlug || ctrl.saving) return;
    const reqSlug = slug;
    addingBookSlug = item.slug;
    try {
      const maxSeq = savedBooks.reduce((m, e) => (e.sequence > m ? e.sequence : m), 0);
      const nextSeq = maxSeq > 0 ? Math.floor(maxSeq) + 1 : savedBooks.length + 1;
      await api.setSeriesBooks(series.slug, [{ book_slug: item.slug, sequence: nextSeq }], false);
      if (ctrl.destroyed || slug !== reqSlug) return;
      addBookQuery = '';
      onNotify(`Added “${item.title}” to ${series.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (ctrl.destroyed || slug !== reqSlug) return;
      addingBookSlug = '';
      await tick();
      if (focusIsLost()) addBookRef?.focusSearch();
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add book.', true);
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        addingBookSlug = '';
      }
    }
  }

  const applyShelfChange = createBulkShelfUpdater({
    getSlug: () => slug,
    getEntitySlug: () => series?.slug,
    isDestroyed: () => ctrl.destroyed,
    tagEntity: (s, body) => api.bulkTagSeries(s, body),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
    onOrganizationChanged: () => onOrganizationChanged?.(),
    reload: () => reload(false, true),
  });

  async function handleAddToCollection() {
    if (!series || !addToColSlug || addingToCol) return;
    const reqSlug = slug;
    const targetCol = allCollections.find((c) => c.slug === addToColSlug);
    addingToCol = true;
    try {
      await api.addCollectionItems(addToColSlug, { series: [series.slug] });
      if (ctrl.destroyed || slug !== reqSlug) return;
      addToColSlug = '';
      onNotify(
        targetCol
          ? `Added “${series.name}” to ${targetCol.name}.`
          : `Added “${series.name}” to collection.`
      );
      onOrganizationChanged?.();
      await reload(false, true);
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add to collection.', true);
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        addingToCol = false;
      }
    }
  }

  async function handleStartEnrich() {
    if (!series || startingEnrich || enrichJobState.forThisSeries || enrichJobState.otherRunning) {
      return;
    }
    const reqSlug = slug;
    startingEnrich = true;
    try {
      const job = await api.startMetadataEnrich({
        series_slug: series.slug,
        scope: 'missing_any',
      });
      if (ctrl.destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify(`Filling missing covers and details for “${series.name}”.`);
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not start metadata fill.',
        true
      );
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        startingEnrich = false;
      }
    }
  }

  async function handleCancelEnrich() {
    const job = enrichJobState.forThisSeries;
    if (!job || cancellingEnrich) return;
    cancellingEnrich = true;
    try {
      await api.cancelJob(job.id);
      onNotify('Stopping the fill.');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not stop fill.', true);
    } finally {
      cancellingEnrich = false;
    }
  }

  async function handleMergeSeries(sourceSlug: string, srcName: string) {
    if (!series) return;
    const reqSlug = slug;
    await api.mergeSeries(series.slug, sourceSlug);
    slugRenames.record('series', sourceSlug, series.slug);
    if (ctrl.destroyed || slug !== reqSlug) return;
    onNotify(`Merged “${srcName}” into “${series.name}”.`);
    onOrganizationChanged?.();
    await reload(false, true);
  }

  function confirmDeleteSeries() {
    if (!series) return;
    const name = series.name;
    const targetSlug = series.slug;
    return exitAction.confirm(async () => {
      await api.deleteSeries(targetSlug);
      return `Deleted series “${name}”.`;
    });
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title="Organize series"
  backLabel="Series"
  offlineMessage="You’re offline. Organizing needs the server."
  loadingLabel="Loading series settings"
  notFoundTitle="Series not found"
  notFoundMessage="This series is no longer in your library."
  notFoundBackLabel="Back to series"
  notFoundIcon="series"
  errorTitle="Couldn’t load series"
  errorBackLabel="Back to series"
  isOffline={offline.isOffline}
  loading={ctrl.loading}
  hasData={Boolean(series && ctrl.draft)}
  notFound={ctrl.notFound}
  loadError={ctrl.loadError}
  hasBottomBar={ctrl.isDirty}
  itemHref={`#/series/${encodeURIComponent(slug)}`}
  itemTitle={series?.name || ''}
  itemMeta={series ? `${series.book_count} ${series.book_count === 1 ? 'book' : 'books'}` : ''}
  {onBack}
  onNotFoundBack={onDeletedToList}
  onRetry={() => void reload(true, true)}
  onOpenItem={() => onOpenSeries(slug)}
>
  {#snippet itemMedia()}
    {#if series}
      <div class="sm-thumb">
        <StackCover
          primarySrc={heroCovers[0]}
          secondarySrc={heroCovers[1]}
          title={series.name}
          kind="series"
          decorative
        />
      </div>
    {/if}
  {/snippet}

  {#if series && ctrl.draft}
    <section class="sm-section" aria-labelledby="sm-details-heading">
      <h2 id="sm-details-heading" class="sm-section-title">Details</h2>
      <div class="sm-fields">
        <div onfocusout={handleNameBlur}>
          <Field
            label="Name"
            required
            readonly={ctrl.saving}
            bind:value={ctrl.draft.details.name}
            onkeydown={(e) => {
              if (e.key === 'Enter' && !isIMEComposing(e)) {
                e.preventDefault();
                void handleSave();
              }
            }}
          />
        </div>
        <Field
          label="Description"
          as="textarea"
          rows={3}
          placeholder="Optional notes about this series…"
          readonly={ctrl.saving}
          bind:value={ctrl.draft.details.description}
        />
      </div>
    </section>

    <SeriesOrderSection
      bind:draft={ctrl.draft.order}
      saving={ctrl.saving}
      canCheckOnline={canUseOnline}
      {checkingOnline}
      onCheckOnline={() => void handleCheckOrderOnline()}
      onSave={() => void handleSave()}
    />

    <section class="sm-section" aria-labelledby="sm-add-heading">
      <h2 id="sm-add-heading" class="sm-section-title">Add a book</h2>
      <SearchAddList
        bind:this={addBookRef}
        label="Search library books"
        placeholder="Title, author or series…"
        bind:query={addBookQuery}
        items={addBookItems}
        addingSlug={addingBookSlug}
        disabled={ctrl.saving}
        emptyPrefix="No books match"
        onAdd={(item) => void handleAddBook(item)}
      />
    </section>

    {#if savedBooks.length > 0}
      <section class="sm-section" aria-labelledby="sm-shelves-heading">
        <h2 id="sm-shelves-heading" class="sm-section-title">Shelves</h2>
        <p class="sm-hint">Put every book in this series on a shelf, or take them off.</p>
        <ShelfTagEditor
          selectedTags={shelfCoverage.allOnTags}
          allTags={shelfCoverage.choices}
          tagHints={shelfCoverage.hints}
          resetKey={slug}
          onApply={applyShelfChange}
          {onNotify}
        />
      </section>
    {/if}

    <section class="sm-section" aria-labelledby="sm-cols-heading">
      <h2 id="sm-cols-heading" class="sm-section-title">Collections</h2>
      {#if (ctrl.detail?.collections || []).length > 0}
        <p class="sm-plain-list">
          In: {(ctrl.detail?.collections || []).map((c) => c.name).join(', ')}
        </p>
      {/if}
      {#if colOptions.length > 1}
        <div class="sm-inline-action">
          <div class="sm-select-grow">
            <Field
              as="select"
              label="Add this series to a collection"
              options={colOptions}
              disabled={addingToCol}
              bind:value={addToColSlug}
            />
          </div>
          <Button
            variant="secondary"
            busy={addingToCol}
            disabled={!addToColSlug}
            onclick={() => void handleAddToCollection()}
          >
            {addingToCol ? 'Adding…' : 'Add'}
          </Button>
        </div>
      {:else if (ctrl.detail?.collections || []).length === 0}
        <p class="sm-hint">No collections yet.</p>
      {/if}
    </section>

    {#if canUseOnline && savedBooks.length > 0}
      <section class="sm-section" aria-labelledby="sm-enrich-heading">
        <h2 id="sm-enrich-heading" class="sm-section-title" tabindex="-1" bind:this={enrichHeadingEl}>
          Missing details
        </h2>
        <p class="sm-hint">
          Looks up missing covers, authors, narrators and descriptions without overwriting edited fields.
        </p>
        {#if enrichJobState.forThisSeries}
          <JobProgressCard
            job={enrichJobState.forThisSeries}
            fallbackMessage="Filling missing details…"
            queuedMessage="Queued"
            label="Series metadata fill progress"
          >
            {#snippet actions()}
              <Button
                variant="ghost"
                busy={cancellingEnrich}
                onclick={() => void handleCancelEnrich()}
              >
                {cancellingEnrich ? 'Stopping…' : 'Stop'}
              </Button>
            {/snippet}
          </JobProgressCard>
        {:else if enrichJobState.otherRunning}
          <p class="sm-hint">Another metadata fill is already running. Check Activity.</p>
        {:else}
          <div class="sm-action-row">
            <Button
              variant="secondary"
              busy={startingEnrich}
              onclick={() => void handleStartEnrich()}
            >
              {startingEnrich ? 'Starting…' : 'Fill missing covers and details'}
            </Button>
          </div>
        {/if}
      </section>
    {/if}

    <MergeEntitySection
      headingId="sm-merge-heading"
      selectLabel="Merge another series into this one"
      placeholder="Select a series…"
      confirmTitle="Merge series?"
      targetName={series.name}
      candidates={mergeCandidates}
      disabled={ctrl.saving}
      resetKey={slug}
      buildConfirmMessage={(src, dst) =>
        `Merge “${src}” into “${dst}”? Its books move here and the other series is removed.`}
      onMerge={handleMergeSeries}
      onAfterMerge={() => void ctrl.restoreLostFocus()}
    />

    <section class="sm-section" aria-labelledby="sm-delete-heading">
      <h2 id="sm-delete-heading" class="sm-section-title">Delete</h2>
      <p class="sm-hint">
        Removes the series grouping. The books stay in your library and no files on disk are touched.
      </p>
      <div class="sm-action-row">
        <Button variant="danger" disabled={ctrl.saving} onclick={() => (deleteConfirmOpen = true)}>
          Delete series
        </Button>
      </div>
    </section>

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

    <SeriesOrderSyncDialog
      bind:open={syncDialogOpen}
      seriesName={series.name}
      preview={syncPreview}
      onApply={handleApplySyncPreview}
    />

    <ConfirmDialog
      bind:open={deleteConfirmOpen}
      title={`Delete “${series.name}”?`}
      message="This removes the series grouping and takes it out of any collections. The books stay in your library as standalone titles, and no files on disk are changed."
      confirmLabel="Delete series"
      tone="danger"
      onconfirm={confirmDeleteSeries}
      onafterconfirm={() => exitAction.afterConfirm()}
    />
  {/if}
</ManagePageShell>

<style>
  .sm-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .sm-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sm-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .sm-section-title:focus {
    outline: none;
  }

  .sm-fields {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .sm-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .sm-plain-list {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }

  .sm-inline-action {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .sm-select-grow {
    flex: 1 1 calc(var(--space-14) * 3);
    min-width: 0;
  }

  .sm-action-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }
</style>
