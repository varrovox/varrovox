<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    isNetworkError,
    type BookSummary,
    type CollectionSummary,
    type JobRow,
    type SeriesDetailResponse,
    type SeriesOrderPreview,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { slugRenames } from '../../lib/slugRenames';
  import { leaveGuard } from '../../lib/leaveGuard';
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
    ProgressBar,
    Select,
    StackCover,
    focusIsLost,
  } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import ShelfPicker from '../../shell/ShelfPicker.svelte';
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

  let detail = $state<SeriesDetailResponse | null>(null);
  let detailsDraft = $state<SeriesDetailsDraft | null>(null);
  let orderDraft = $state<SeriesOrderDraftItem[]>([]);

  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');

  let checkingOnline = $state(false);
  let syncPreview = $state<SeriesOrderPreview | null>(null);
  let syncDialogOpen = $state(false);

  let addBookQuery = $state('');
  let addingBookSlug = $state('');
  let addBookRef = $state<SearchAddList | null>(null);

  let customShelf = $state('');
  let busyShelfTag = $state('');

  let addToColSlug = $state('');
  let addingToCol = $state(false);

  let startingEnrich = $state(false);
  let cancellingEnrich = $state(false);
  let enrichHeadingEl = $state<HTMLHeadingElement | null>(null);

  let mergeSourceSlug = $state('');
  let mergeConfirmOpen = $state(false);
  let deleteConfirmOpen = $state(false);

  let shellRef = $state<ManagePageShell | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  let deleting = false;
  let pendingDeleteMsg = '';
  let prevEnrichRunning = false;
  const leaveGuardId = leaveGuard.createId('manage-series');

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  let series = $derived(detail?.series ?? null);
  let savedBooks = $derived(detail?.books ?? []);

  let isDetailsDirty = $derived(
    Boolean(series && detailsDraft && isSeriesDetailsDirty(series, detailsDraft))
  );
  let isOrderDirty = $derived(Boolean(detail && isSeriesOrderDirty(savedBooks, orderDraft)));
  let isDirty = $derived(isDetailsDirty || isOrderDirty);

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty && !deleting);
  });

  let heroCovers = $derived.by(() => {
    const covers = series?.sample_covers || [];
    const bySlug = new Map(allBooks.map((b) => [b.slug, b]));
    const urlFor = (s?: string) => {
      if (!s) return '';
      const b = bySlug.get(s);
      return bookCoverUrl(s, b?.updated_at, b?.cover_path);
    };
    return [urlFor(covers[0]), urlFor(covers[1])] as const;
  });

  let memberSlugSet = $derived(new Set(savedBooks.map((e) => e.book.slug)));
  let addBookItems = $derived<SearchAddItem[]>(
    filterBooksToAddToSeries(allBooks, memberSlugSet, addBookQuery).map((b) => ({
      slug: b.slug,
      title: b.title,
      subtitle: b.author || 'Unknown author',
      kind: 'book',
      coverSrc: b.cover_path ? bookCoverUrl(b.slug, b.updated_at, b.cover_path) : '',
    }))
  );

  let shelfCoverage = $derived(
    computeShelfCoverage(
      savedBooks.map((e) => e.book),
      meta?.all_tags || []
    )
  );

  let existingColSlugSet = $derived(new Set((detail?.collections || []).map((c) => c.slug)));
  let colOptions = $derived([
    { value: '', label: 'Select a collection…' },
    ...allCollections
      .filter((c) => c.can_edit && !existingColSlugSet.has(c.slug))
      .map((c) => ({ value: c.slug, label: c.name })),
  ]);

  let mergeCandidates = $derived(allSeries.filter((s) => s.slug !== slug));
  let mergeOptions = $derived([
    { value: '', label: 'Select a series…' },
    ...mergeCandidates.map((s) => ({
      value: s.slug,
      label: `${s.name} (${s.book_count})`,
    })),
  ]);
  let selectedMergeSource = $derived(
    mergeCandidates.find((s) => s.slug === mergeSourceSlug) ?? null
  );

  let enrichJobState = $derived(findActiveSeriesEnrichJob(jobs, slug));
  let canUseOnline = $derived(Boolean(meta?.discover_enabled && !offline.isOffline));

  $effect(() => {
    const running = Boolean(enrichJobState.forThisSeries);
    if (prevEnrichRunning && !running) {
      void restoreLostFocus(enrichHeadingEl);
      void reload(false);
    }
    prevEnrichRunning = running;
  });

  function adoptDetail(updated: SeriesDetailResponse, reset = false, fromReload = false) {
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const normalized: SeriesDetailResponse = {
      ...updated,
      books: updated.books ?? [],
      collections: updated.collections ?? [],
    };
    const prev = detail;
    const sameSlug = Boolean(prev && prev.series.slug === normalized.series.slug);
    detail = normalized;
    detailsDraft =
      !reset && sameSlug && prev && detailsDraft
        ? rebaseSeriesDetailsDraft(detailsDraft, prev.series, normalized.series)
        : draftFromSeries(normalized.series);
    orderDraft =
      !reset && sameSlug && prev
        ? rebaseSeriesOrderDraft(orderDraft, prev.books ?? [], normalized.books)
        : orderDraftFromSeriesBooks(normalized.books);
    if (
      !isSeriesDetailsDirty(normalized.series, detailsDraft) &&
      !isSeriesOrderDirty(normalized.books, orderDraft)
    ) {
      saveError = '';
    }
  }

  async function restoreLostFocus(target?: HTMLElement | null) {
    await tick();
    if (!focusIsLost()) return;
    if (target) target.focus({ preventScroll: true });
    else shellRef?.focusHeading();
  }

  export async function reload(resetDraftState = false, forceAttempt = false) {
    if (deleting) return;
    const reqSlug = slug;
    const seq = ++reloadSeq;
    const retryingFromError = Boolean(loadError && !detail);

    if (!forceAttempt && typeof navigator !== 'undefined' && navigator.onLine === false) {
      loading = false;
      return;
    }

    const sameSeries = detail?.series.slug === reqSlug;
    if (!sameSeries || retryingFromError) {
      loading = true;
    }

    try {
      const res = await api.getSeries(reqSlug);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || deleting) return;
      offline.setServerReachable(true);
      adoptDetail(res, resetDraftState, true);
      loadError = '';
      notFound = false;

      if (retryingFromError) {
        await tick();
        shellRef?.focusHeading();
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || deleting) return;
      if (e instanceof ApiError && e.status === 404) {
        // A rename in flight moves the series to a new address before the route follows it.
        if (saving) return;
        detail = null;
        detailsDraft = null;
        orderDraft = [];
        loadError = '';
        notFound = true;
        return;
      }
      if (isNetworkError(e)) {
        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
          offline.setServerReachable(false);
          return;
        }
        if (!detail || detail.series.slug !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t load series.';
      if (!detail || detail.series.slug !== reqSlug) {
        loadError = msg;
      }
    } finally {
      if (!destroyed && seq === reloadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const currentSlug = slug;
    untrack(() => {
      if (detail && detail.series.slug === currentSlug) return;
      detail = null;
      detailsDraft = null;
      orderDraft = [];
      loadError = '';
      notFound = false;
      saving = false;
      saveError = '';
      checkingOnline = false;
      syncPreview = null;
      syncDialogOpen = false;
      addBookQuery = '';
      addingBookSlug = '';
      customShelf = '';
      busyShelfTag = '';
      addToColSlug = '';
      addingToCol = false;
      mergeSourceSlug = '';
      mergeConfirmOpen = false;
      deleteConfirmOpen = false;
      deleting = false;
      pendingDeleteMsg = '';
      void reload(true);
    });
  });

  function handleNameBlur() {
    if (detailsDraft && series && !detailsDraft.name.trim()) {
      detailsDraft.name = series.name;
    }
  }

  function handleDiscard() {
    if (!detail || saving) return;
    detailsDraft = draftFromSeries(detail.series);
    orderDraft = orderDraftFromSeriesBooks(detail.books ?? []);
    saveError = '';
    void restoreLostFocus();
  }

  async function handleSave() {
    // An add in flight is not in the draft yet, and Save replaces the whole list.
    if (!detail || !detailsDraft || saving || addingBookSlug) return;
    const reqSlug = slug;

    const orderErrs = validateSeriesOrderDraft(orderDraft);
    if (Object.keys(orderErrs).length > 0) {
      shellRef?.getPageEl()?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
      return;
    }

    const detailsPatch = buildSeriesDetailsPatch(detail.series, detailsDraft);
    const hasDetailsChange = Object.keys(detailsPatch).length > 0;
    const hasOrderChange = isSeriesOrderDirty(detail.books ?? [], orderDraft);
    if (!hasDetailsChange && !hasOrderChange) return;

    saving = true;
    saveError = '';
    reloadSeq++;
    loading = false;

    let activeSlug = detail.series.slug;
    let detailsSucceeded = false;

    try {
      if (hasDetailsChange) {
        const updated = await api.updateSeries(activeSlug, detailsPatch);
        if (destroyed || slug !== reqSlug) return;
        activeSlug = updated.slug || activeSlug;
        detailsSucceeded = true;
        // Reflect saved details immediately so a failure in step 2 does not re-send or lose them.
        detail = {
          ...detail,
          series: {
            ...detail.series,
            slug: activeSlug,
            name: updated.name || detailsPatch.name || detail.series.name,
            description:
              detailsPatch.description !== undefined
                ? detailsPatch.description
                : detail.series.description,
          },
        };
        detailsDraft = draftFromSeries(detail.series);
      }

      let yearUpdates = 0;
      if (hasOrderChange) {
        const payload = buildSeriesOrderPayload(orderDraft);
        yearUpdates = payload.yearUpdates;
        await api.setSeriesBooks(activeSlug, payload.books, true);
        if (destroyed || slug !== reqSlug) return;
      }

      onOrganizationChanged?.();
      const fresh = await api.getSeries(activeSlug).catch(() => null);
      if (destroyed || slug !== reqSlug) return;
      if (fresh) {
        adoptDetail(fresh, true, false);
      }
      onNotify(
        yearUpdates > 0
          ? `Saved series order and ${yearUpdates} publication ${yearUpdates === 1 ? 'year' : 'years'}.`
          : 'Series saved.'
      );
      if (activeSlug !== reqSlug) {
        saving = false;
        onSlugChanged(activeSlug);
        if (!fresh) void reload(true, true);
        void restoreLostFocus();
      } else {
        void restoreLostFocus();
      }
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const rawMsg = e instanceof Error && e.message ? e.message : 'Couldn’t save series.';
      if (detailsSucceeded) {
        saveError = `Details saved, but the book order could not be saved: ${rawMsg}`;
        onOrganizationChanged?.();
        if (activeSlug !== reqSlug) {
          saving = false;
          onSlugChanged(activeSlug);
        }
      } else {
        saveError = rawMsg;
      }
      onNotify(saveError, true);
    } finally {
      if (!destroyed && (slug === reqSlug || slug === activeSlug)) {
        saving = false;
      }
    }
  }

  async function handleCheckOrderOnline() {
    if (!series || checkingOnline || saving) return;
    const reqSlug = slug;
    checkingOnline = true;
    try {
      const preview = await api.syncSeriesOrder(series.slug);
      if (destroyed || slug !== reqSlug) return;
      if (syncPreviewMatchesCurrent(preview)) {
        onNotify('The order online matches yours.');
        return;
      }
      syncPreview = preview;
      syncDialogOpen = true;
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not check series order online.',
        true
      );
    } finally {
      if (!destroyed && slug === reqSlug) {
        checkingOnline = false;
      }
    }
  }

  function handleApplySyncPreview(applyYears: boolean) {
    if (!syncPreview) return;
    orderDraft = applySyncPreviewToOrderDraft(orderDraft, syncPreview, applyYears);
    syncPreview = null;
    onNotify('Order applied to the list. Save to keep it.');
  }

  async function handleAddBook(item: SearchAddItem) {
    if (!series || addingBookSlug || saving) return;
    const reqSlug = slug;
    addingBookSlug = item.slug;
    try {
      const maxSeq = savedBooks.reduce((m, e) => (e.sequence > m ? e.sequence : m), 0);
      const nextSeq = maxSeq > 0 ? Math.floor(maxSeq) + 1 : savedBooks.length + 1;
      await api.setSeriesBooks(series.slug, [{ book_slug: item.slug, sequence: nextSeq }], false);
      if (destroyed || slug !== reqSlug) return;
      addBookQuery = '';
      onNotify(`Added “${item.title}” to ${series.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (destroyed || slug !== reqSlug) return;
      addingBookSlug = '';
      await tick();
      if (focusIsLost()) addBookRef?.focusSearch();
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add book.', true);
    } finally {
      if (!destroyed && slug === reqSlug) {
        addingBookSlug = '';
      }
    }
  }

  async function applyShelfChange(tag: string, remove: boolean, busyKey: string) {
    if (!series || busyShelfTag) return;
    const t = tag.trim().toLowerCase();
    if (!t) return;
    const reqSlug = slug;
    busyShelfTag = busyKey;
    try {
      const res = await api.bulkTagSeries(
        series.slug,
        remove ? { remove_tags: [t] } : { add_tags: [t] }
      );
      if (destroyed || slug !== reqSlug) return;
      onNotify(
        remove
          ? `Removed “${t}” from ${res.updated} ${res.updated === 1 ? 'book' : 'books'}.`
          : `Put ${res.updated} ${res.updated === 1 ? 'book' : 'books'} on “${t}”.`
      );
      onOrganizationChanged?.();
      await reload(false, true);
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      if (busyKey === '__custom__') customShelf = t;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not update shelves.', true);
    } finally {
      if (!destroyed && slug === reqSlug) {
        busyShelfTag = '';
      }
    }
  }

  async function handleAddToCollection() {
    if (!series || !addToColSlug || addingToCol) return;
    const reqSlug = slug;
    const targetCol = allCollections.find((c) => c.slug === addToColSlug);
    addingToCol = true;
    try {
      await api.addCollectionItems(addToColSlug, { series: [series.slug] });
      if (destroyed || slug !== reqSlug) return;
      addToColSlug = '';
      onNotify(
        targetCol
          ? `Added “${series.name}” to ${targetCol.name}.`
          : `Added “${series.name}” to collection.`
      );
      onOrganizationChanged?.();
      await reload(false, true);
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add to collection.', true);
    } finally {
      if (!destroyed && slug === reqSlug) {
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
      if (destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify(`Filling missing covers and details for “${series.name}”.`);
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not start metadata fill.',
        true
      );
    } finally {
      if (!destroyed && slug === reqSlug) {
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

  async function confirmMergeSeries() {
    if (!series || !mergeSourceSlug) return;
    const reqSlug = slug;
    const srcName = selectedMergeSource?.name || mergeSourceSlug;
    await api.mergeSeries(series.slug, mergeSourceSlug);
    slugRenames.record('series', mergeSourceSlug, series.slug);
    if (destroyed || slug !== reqSlug) return;
    mergeSourceSlug = '';
    onNotify(`Merged “${srcName}” into “${series.name}”.`);
    onOrganizationChanged?.();
    await reload(false, true);
  }

  async function confirmDeleteSeries() {
    if (!series) return;
    const name = series.name;
    deleting = true;
    try {
      await api.deleteSeries(series.slug);
      leaveGuard.unregister(leaveGuardId);
      pendingDeleteMsg = `Deleted series “${name}”.`;
    } catch (e: unknown) {
      deleting = false;
      throw e;
    }
  }

  function handleAfterDeleteSeries() {
    const msg = pendingDeleteMsg;
    pendingDeleteMsg = '';
    if (!msg) {
      deleting = false;
      return;
    }
    onOrganizationChanged?.();
    onNotify(msg);
    onDeletedToList();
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
  {loading}
  hasData={Boolean(series && detailsDraft)}
  {notFound}
  {loadError}
  hasBottomBar={isDirty}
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

  {#if series && detailsDraft}
    <section class="sm-section" aria-labelledby="sm-details-heading">
      <h2 id="sm-details-heading" class="sm-section-title">Details</h2>
      <div class="sm-fields">
        <div onfocusout={handleNameBlur}>
          <Field
            label="Name"
            required
            readonly={saving}
            bind:value={detailsDraft.name}
            onkeydown={(e) => {
              if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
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
          readonly={saving}
          bind:value={detailsDraft.description}
        />
      </div>
    </section>

    <SeriesOrderSection
      bind:draft={orderDraft}
      {saving}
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
        disabled={saving}
        emptyPrefix="No books match"
        onAdd={(item) => void handleAddBook(item)}
      />
    </section>

    {#if savedBooks.length > 0}
      <section class="sm-section" aria-labelledby="sm-shelves-heading">
        <h2 id="sm-shelves-heading" class="sm-section-title">Shelves</h2>
        <p class="sm-hint">Put every book in this series on a shelf, or take them off.</p>
        <ShelfPicker
          selectedTags={shelfCoverage.allOnTags}
          allTags={shelfCoverage.choices}
          tagHints={shelfCoverage.hints}
          bind:customTag={customShelf}
          busyTag={busyShelfTag}
          onToggleTag={(tag, enabled) => void applyShelfChange(tag, !enabled, tag)}
          onAddTag={(tag) => void applyShelfChange(tag, false, '__custom__')}
        />
      </section>
    {/if}

    <section class="sm-section" aria-labelledby="sm-cols-heading">
      <h2 id="sm-cols-heading" class="sm-section-title">Collections</h2>
      {#if (detail?.collections || []).length > 0}
        <p class="sm-plain-list">
          In: {(detail?.collections || []).map((c) => c.name).join(', ')}
        </p>
      {/if}
      {#if colOptions.length > 1}
        <div class="sm-inline-action">
          <div class="sm-select-grow">
            <Select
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
      {:else if (detail?.collections || []).length === 0}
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
          {@const job = enrichJobState.forThisSeries}
          {@const isQueued = job.status === 'queued'}
          {@const pct = Math.max(0, Math.min(100, job.progress_pct || 0))}
          <div class="sm-live">
            <p class="sm-live-msg">
              {isQueued ? 'Queued' : job.progress_msg || 'Filling missing details…'}
            </p>
            <ProgressBar
              value={pct}
              indeterminate={isQueued}
              label="Series metadata fill progress"
              tone="neutral"
            />
            <div class="sm-live-foot">
              <span class="sm-live-pct">{isQueued ? 'Waiting' : `${pct}%`}</span>
              <Button
                variant="ghost"
                busy={cancellingEnrich}
                onclick={() => void handleCancelEnrich()}
              >
                {cancellingEnrich ? 'Stopping…' : 'Stop'}
              </Button>
            </div>
          </div>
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

    {#if mergeCandidates.length > 0}
      <section class="sm-section" aria-labelledby="sm-merge-heading">
        <h2 id="sm-merge-heading" class="sm-section-title">Merge</h2>
        <div class="sm-inline-action">
          <div class="sm-select-grow">
            <Select
              label="Merge another series into this one"
              options={mergeOptions}
              bind:value={mergeSourceSlug}
            />
          </div>
          <Button
            variant="secondary"
            disabled={!mergeSourceSlug || saving}
            onclick={() => (mergeConfirmOpen = true)}
          >
            Merge
          </Button>
        </div>
      </section>
    {/if}

    <section class="sm-section" aria-labelledby="sm-delete-heading">
      <h2 id="sm-delete-heading" class="sm-section-title">Delete</h2>
      <p class="sm-hint">
        Removes the series grouping. The books stay in your library and no files on disk are touched.
      </p>
      <div class="sm-action-row">
        <Button variant="danger" disabled={saving} onclick={() => (deleteConfirmOpen = true)}>
          Delete series
        </Button>
      </div>
    </section>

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

    <SeriesOrderSyncDialog
      bind:open={syncDialogOpen}
      seriesName={series.name}
      preview={syncPreview}
      onApply={handleApplySyncPreview}
    />

    <ConfirmDialog
      bind:open={mergeConfirmOpen}
      title="Merge series?"
      message={`Merge “${selectedMergeSource?.name || mergeSourceSlug}” into “${series.name}”? Its books move here and the other series is removed.`}
      confirmLabel="Merge"
      onconfirm={confirmMergeSeries}
      onafterconfirm={() => void restoreLostFocus()}
    />

    <ConfirmDialog
      bind:open={deleteConfirmOpen}
      title={`Delete “${series.name}”?`}
      message="This removes the series grouping and takes it out of any collections. The books stay in your library as standalone titles, and no files on disk are changed."
      confirmLabel="Delete series"
      tone="danger"
      onconfirm={confirmDeleteSeries}
      onafterconfirm={handleAfterDeleteSeries}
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

  .sm-live {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .sm-live-msg {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .sm-live-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .sm-live-pct {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }
</style>
