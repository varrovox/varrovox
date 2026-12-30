<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type BookSummary,
    type CollectionDetailResponse,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { covers } from '../../lib/covers.svelte';
  import { collectHeroCoverSlugs, seriesCoverSlugs } from '../../lib/detail';
  import { isIMEComposing } from '../../lib/format';
  import {
    createBulkShelfUpdater,
    createDeleteAndExitAction,
    createManageDraftController,
  } from '../../lib/manageDraft.svelte';
  import { offline } from '../../lib/offline.svelte';
  import {
    buildCollectionDetailsPatch,
    COLLECTION_KIND_OPTIONS,
    computeShelfCoverage,
    DEFAULT_ORGANIZE_LIST_LIMIT,
    draftFromCollection,
    filterBooksToAddToCollection,
    filterSeriesToAddToCollection,
    isCollectionDetailsDirty,
    rebaseCollectionDetailsDraft,
    resolveCollectionMemberBooks,
    type CollectionDetailsDraft,
    type CollectionKind,
  } from '../../lib/organize';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Field,
    RadioList,
    StackCover,
    ToggleRow,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import ShelfTagEditor from '../../components/ShelfTagEditor.svelte';
  import SearchAddList, { type SearchAddItem } from './SearchAddList.svelte';

  interface Props {
    slug: string;
    isAdmin?: boolean;
    meta: ServerMeta | null;
    allBooks?: readonly BookSummary[];
    allSeries?: readonly SeriesSummary[];
    onBack: () => void;
    onOpenCollection: (slug: string) => void;
    onSlugChanged: (nextSlug: string) => void;
    onDeletedToList: () => void;
    onForbidden: () => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    isAdmin = false,
    meta,
    allBooks = [],
    allSeries = [],
    onBack,
    onOpenCollection,
    onSlugChanged,
    onDeletedToList,
    onForbidden,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let togglingCollapse = $state(false);

  let itemsExpanded = $state(false);
  let removingKey = $state('');
  let itemsHeadingEl = $state<HTMLHeadingElement | null>(null);
  let itemsListEl = $state<HTMLDivElement | null>(null);

  let addSeriesQuery = $state('');
  let addBookQuery = $state('');
  let addingKind = $state<'' | 'series' | 'book'>('');
  let addingSlug = $state('');
  let addSeriesRef = $state<SearchAddList | null>(null);
  let addBookRef = $state<SearchAddList | null>(null);

  let deleteConfirmOpen = $state(false);
  let shellRef = $state<ManagePageShell | null>(null);

  const exitAction = createDeleteAndExitAction({
    unregisterLeaveGuard: () => ctrl.unregisterLeaveGuard(),
    onOrganizationChanged: () => onOrganizationChanged?.(),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
    onExit: () => onDeletedToList(),
  });

  const ctrl = createManageDraftController<CollectionDetailResponse, CollectionDetailsDraft>({
    guardScope: 'manage-collection',
    getSlug: () => slug,
    fetchDetail: (s) => api.getCollection(s),
    normalizeDetail: (res) => ({
      collection: res.collection,
      series: Array.isArray(res.series) ? res.series : [],
      books: Array.isArray(res.books) ? res.books : [],
    }),
    getEntitySlug: (d) => d.collection.slug,
    createDraft: (d) => draftFromCollection(d.collection),
    rebaseDraft: (draft, prev, next) =>
      rebaseCollectionDetailsDraft(draft, prev.collection, next.collection),
    isDirty: (d, draft) => isCollectionDetailsDirty(d.collection, draft),
    loadErrorFallback: 'Couldn’t load collection.',
    isLeaving: () => exitAction.isLeaving,
    onFetched: (res) => {
      if (!res.collection.can_edit) {
        onForbidden();
        return true;
      }
    },
    onResetForSlug: () => {
      togglingCollapse = false;
      itemsExpanded = false;
      removingKey = '';
      addSeriesQuery = '';
      addBookQuery = '';
      addingKind = '';
      addingSlug = '';
      deleteConfirmOpen = false;
      exitAction.reset();
    },
    focusHeading: () => shellRef?.focusHeading(),
  });

  let col = $derived(ctrl.detail?.collection ?? null);
  let memberSeries = $derived(ctrl.detail?.series ?? []);
  let memberDirectBooks = $derived(ctrl.detail?.books ?? []);

  let kindOptions = $derived(
    COLLECTION_KIND_OPTIONS.map((opt) => ({
      value: opt.value,
      label: opt.label,
      hint: opt.hint,
      disabled: ctrl.saving,
    }))
  );

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of allBooks) map.set(b.slug, b);
    for (const b of memberDirectBooks) map.set(b.slug, b);
    return map;
  });

  let heroCovers = $derived.by(() => {
    const slugs = collectHeroCoverSlugs(
      [
        col?.sample_covers,
        memberSeries.flatMap((s) => s.sample_covers || []),
        memberDirectBooks.filter((b) => Boolean(b.cover_path)).map((b) => b.slug),
      ],
      6
    );
    const urls = slugs.map((s) => covers.forSlug(s, booksBySlug)).filter((u): u is string => Boolean(u));
    return [urls[0] || '', urls[1] || ''] as const;
  });

  let itemMeta = $derived.by(() => {
    if (!col) return '';
    const parts: string[] = [];
    if (col.series_count > 0) parts.push(`${col.series_count} series`);
    parts.push(`${col.book_count} ${col.book_count === 1 ? 'book' : 'books'}`);
    return parts.join(' · ');
  });

  interface MemberRow {
    key: string;
    kind: 'series' | 'book';
    slug: string;
    title: string;
    subtitle: string;
    primarySrc: string;
    secondarySrc: string;
  }

  let memberRows = $derived.by<MemberRow[]>(() => {
    const rows: MemberRow[] = [];
    for (const s of memberSeries) {
      const [c1, c2] = seriesCoverSlugs(s);
      rows.push({
        key: `series:${s.slug}`,
        kind: 'series',
        slug: s.slug,
        title: s.name,
        subtitle: `Series · ${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`,
        primarySrc: covers.forSlug(c1, booksBySlug) || '',
        secondarySrc: covers.forSlug(c2, booksBySlug) || '',
      });
    }
    for (const b of memberDirectBooks) {
      rows.push({
        key: `book:${b.slug}`,
        kind: 'book',
        slug: b.slug,
        title: b.title,
        subtitle: b.author || 'Unknown author',
        primarySrc: covers.forBook(b) || '',
        secondarySrc: '',
      });
    }
    return rows;
  });

  let visibleMemberRows = $derived(
    itemsExpanded || memberRows.length <= DEFAULT_ORGANIZE_LIST_LIMIT
      ? memberRows
      : memberRows.slice(0, DEFAULT_ORGANIZE_LIST_LIMIT)
  );
  let hasMoreMembers = $derived(!itemsExpanded && memberRows.length > DEFAULT_ORGANIZE_LIST_LIMIT);

  let existingSeriesSlugSet = $derived(new Set(memberSeries.map((s) => s.slug)));
  // Books that arrive through a member series count too: adding one again changes nothing you can see.
  let existingBookSlugSet = $derived(
    new Set([
      ...(ctrl.detail?.collection.member_book_slugs ?? []),
      ...memberDirectBooks.map((b) => b.slug),
    ])
  );

  let addSeriesItems = $derived<SearchAddItem[]>(
    filterSeriesToAddToCollection(allSeries, existingSeriesSlugSet, addSeriesQuery).map((s) => {
      const [c1, c2] = seriesCoverSlugs(s);
      return {
        slug: s.slug,
        title: s.name,
        subtitle: `${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`,
        kind: 'series',
        coverSrc: covers.forSlug(c1, booksBySlug) || '',
        secondaryCoverSrc: covers.forSlug(c2, booksBySlug) || '',
      };
    })
  );

  let addBookItems = $derived<SearchAddItem[]>(
    filterBooksToAddToCollection(allBooks, existingBookSlugSet, addBookQuery).map((b) => ({
      slug: b.slug,
      title: b.title,
      subtitle: b.author || 'Unknown author',
      kind: 'book',
      coverSrc: covers.forBook(b) || '',
    }))
  );

  let resolvedMemberBooks = $derived(
    ctrl.detail ? resolveCollectionMemberBooks(ctrl.detail, allBooks) : []
  );
  let shelfCoverage = $derived(computeShelfCoverage(resolvedMemberBooks, meta?.all_tags || []));

  export async function reload(resetDraftState = false, forceAttempt = false) {
    await ctrl.reload(resetDraftState, forceAttempt);
  }

  function handleNameBlur() {
    if (ctrl.draft && col && !ctrl.draft.name.trim()) {
      ctrl.draft.name = col.name;
    }
  }

  function handleKindChange(value: string) {
    if (!ctrl.draft) return;
    if (value === 'manual' || value === 'universe' || value === 'catalog') {
      ctrl.draft.kind = value as CollectionKind;
    }
  }

  async function handleSave() {
    if (!ctrl.detail || !col || !ctrl.draft || ctrl.saving) return;
    const reqSlug = slug;
    const patch = buildCollectionDetailsPatch(col, ctrl.draft);
    if (Object.keys(patch).length === 0) return;

    ctrl.beginSave();
    let nextSlug = reqSlug;
    try {
      const updated = await api.updateCollection(col.slug, patch);
      if (ctrl.destroyed || slug !== reqSlug) return;
      nextSlug = updated.slug || col.slug;
      ctrl.adoptDetail({ ...ctrl.detail, collection: { ...col, ...updated } }, true, false);
      onOrganizationChanged?.();
      onNotify('Collection saved.');
      if (nextSlug !== reqSlug) {
        ctrl.saving = false;
        onSlugChanged(nextSlug);
      }
      void ctrl.restoreLostFocus();
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t save collection.';
      ctrl.saveError = msg;
      onNotify(msg, true);
    } finally {
      ctrl.finishSave(reqSlug, nextSlug);
    }
  }

  async function handleToggleCollapse(next: boolean) {
    if (!ctrl.detail || !col || togglingCollapse || ctrl.saving) return;
    const reqSlug = slug;
    togglingCollapse = true;
    try {
      const updated = await api.updateCollection(col.slug, { collapse_on_shelf: next });
      if (ctrl.destroyed || slug !== reqSlug) return;
      ctrl.adoptDetail({ ...ctrl.detail, collection: { ...col, ...updated } }, false, false);
      onOrganizationChanged?.();
      onNotify(
        next
          ? 'Collection will show as one stack on the Library shelf.'
          : 'Collection will not collapse on the Library shelf.'
      );
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not update Library shelf setting.',
        true
      );
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        togglingCollapse = false;
      }
    }
  }

  async function handleRemoveMember(row: MemberRow, visibleIdx: number) {
    if (!col || removingKey || ctrl.saving) return;
    const reqSlug = slug;
    removingKey = row.key;
    try {
      await api.removeCollectionItems(
        col.slug,
        row.kind === 'series' ? { series: [row.slug] } : { books: [row.slug] }
      );
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(`Removed “${row.title}” from ${col.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (ctrl.destroyed || slug !== reqSlug) return;
      removingKey = '';
      await tick();
      if (
        memberRows.length === 0 ||
        !focusAfterRowRemoval(itemsListEl, '[data-focus-action="col-remove"]', visibleIdx)
      ) {
        itemsHeadingEl?.focus({ preventScroll: true });
      }
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not remove item.', true);
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        removingKey = '';
      }
    }
  }

  async function handleAddItem(kind: 'series' | 'book', item: SearchAddItem) {
    if (!col || addingSlug || ctrl.saving) return;
    const reqSlug = slug;
    addingKind = kind;
    addingSlug = item.slug;
    try {
      await api.addCollectionItems(
        col.slug,
        kind === 'series' ? { series: [item.slug] } : { books: [item.slug] }
      );
      if (ctrl.destroyed || slug !== reqSlug) return;
      if (kind === 'series') addSeriesQuery = '';
      else addBookQuery = '';
      onNotify(`Added “${item.title}” to ${col.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (ctrl.destroyed || slug !== reqSlug) return;
      addingKind = '';
      addingSlug = '';
      await tick();
      if (focusIsLost()) {
        if (kind === 'series') addSeriesRef?.focusSearch();
        else addBookRef?.focusSearch();
      }
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add item.', true);
    } finally {
      if (!ctrl.destroyed && slug === reqSlug) {
        addingKind = '';
        addingSlug = '';
      }
    }
  }

  const applyShelfChange = createBulkShelfUpdater({
    getSlug: () => slug,
    getEntitySlug: () => col?.slug,
    isDestroyed: () => ctrl.destroyed,
    tagEntity: (s, body) => api.bulkTagCollection(s, body),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
    onOrganizationChanged: () => onOrganizationChanged?.(),
    reload: () => reload(false, true),
  });

  function confirmDeleteCollection() {
    if (!col) return;
    const name = col.name;
    const targetSlug = col.slug;
    return exitAction.confirm(async () => {
      await api.deleteCollection(targetSlug);
      return `Deleted collection “${name}”.`;
    });
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title="Edit collection"
  backLabel="Collection"
  offlineMessage="You’re offline. Organizing needs the server."
  loadingLabel="Loading collection settings"
  notFoundTitle="Collection not found"
  notFoundMessage="This collection is no longer in your library."
  notFoundBackLabel="Back to collections"
  notFoundIcon="collections"
  errorTitle="Couldn’t load collection"
  errorBackLabel="Back to collections"
  isOffline={offline.isOffline}
  loading={ctrl.loading}
  hasData={Boolean(col && ctrl.draft)}
  notFound={ctrl.notFound}
  loadError={ctrl.loadError}
  hasBottomBar={ctrl.isDirty}
  itemHref={`#/collections/${encodeURIComponent(slug)}`}
  itemTitle={col?.name || ''}
  {itemMeta}
  {onBack}
  onNotFoundBack={onDeletedToList}
  onRetry={() => void reload(true, true)}
  onOpenItem={() => onOpenCollection(slug)}
>
  {#snippet itemMedia()}
    {#if col}
      <div class="cm-thumb">
        <StackCover
          primarySrc={heroCovers[0]}
          secondarySrc={heroCovers[1]}
          title={col.name}
          kind="collection"
          decorative
        />
      </div>
    {/if}
  {/snippet}

  {#if col && ctrl.draft}
    <section class="cm-section" aria-labelledby="cm-details-heading">
      <h2 id="cm-details-heading" class="cm-section-title">Details</h2>
      <div class="cm-fields">
        <div onfocusout={handleNameBlur}>
          <Field
            label="Name"
            required
            readonly={ctrl.saving}
            bind:value={ctrl.draft.name}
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
          placeholder="Optional notes about this collection…"
          readonly={ctrl.saving}
          bind:value={ctrl.draft.description}
        />
        <RadioList
          legend="Kind"
          options={kindOptions}
          value={ctrl.draft.kind}
          onchange={handleKindChange}
        />
      </div>
    </section>

    <section class="cm-section" aria-labelledby="cm-shelf-heading">
      <h2 id="cm-shelf-heading" class="cm-section-title">On the Library shelf</h2>
      <div class="cm-toggle-list">
        <ToggleRow
          label="Show as one stack on the Library shelf"
          hint="Group this collection’s books and series into one stack when the Library shelf is collapsed."
          checked={Boolean(col.collapse_on_shelf)}
          controlled
          busy={togglingCollapse}
          disabled={ctrl.saving}
          onchange={(next) => void handleToggleCollapse(next)}
        />
      </div>
    </section>

    <section class="cm-section" aria-labelledby="cm-items-heading">
      <div class="cm-head">
        <h2 id="cm-items-heading" class="cm-section-title" tabindex="-1" bind:this={itemsHeadingEl}>
          In this collection
        </h2>
        <span class="cm-count">{memberRows.length}</span>
      </div>

      {#if memberRows.length === 0}
        <p class="cm-hint">Nothing in this collection yet. Add a series or a book below.</p>
      {:else}
        <div class="cm-list" bind:this={itemsListEl}>
          {#each visibleMemberRows as row, idx (row.key)}
            <div class="cm-row">
              <div class="cm-row-main">
                {#if row.kind === 'series'}
                  <div class="cm-row-thumb">
                    <StackCover
                      primarySrc={row.primarySrc}
                      secondarySrc={row.secondarySrc}
                      title={row.title}
                      kind="series"
                      decorative
                    />
                  </div>
                {:else}
                  <Cover src={row.primarySrc} title={row.title} size="thumb" decorative />
                {/if}
                <div class="cm-row-copy">
                  <span class="cm-row-title">{row.title}</span>
                  <span class="cm-row-sub">{row.subtitle}</span>
                </div>
              </div>
              <div class="cm-row-action" data-focus-action="col-remove">
                <Button
                  variant="ghost"
                  busy={removingKey === row.key}
                  disabled={ctrl.saving || (Boolean(removingKey) && removingKey !== row.key)}
                  ariaLabel={`Remove ${row.title} from collection`}
                  onclick={() => void handleRemoveMember(row, idx)}
                >
                  {removingKey === row.key ? 'Removing…' : 'Remove'}
                </Button>
              </div>
            </div>
          {/each}
        </div>

        {#if hasMoreMembers}
          <div class="cm-more">
            <Button variant="secondary" onclick={() => (itemsExpanded = true)}>
              Show all {memberRows.length}
            </Button>
          </div>
        {/if}

        <p class="cm-hint">
          Removing takes it out of the collection. It stays in your library.
        </p>
      {/if}
    </section>

    <section class="cm-section" aria-labelledby="cm-add-heading">
      <h2 id="cm-add-heading" class="cm-section-title">Add</h2>
      <div class="cm-add-stack">
        <SearchAddList
          bind:this={addSeriesRef}
          label="Add a series"
          placeholder="Search series…"
          bind:query={addSeriesQuery}
          items={addSeriesItems}
          addingSlug={addingKind === 'series' ? addingSlug : ''}
          disabled={ctrl.saving || (Boolean(addingSlug) && addingKind !== 'series')}
          emptyPrefix="No series match"
          onAdd={(item) => void handleAddItem('series', item)}
        />
        <SearchAddList
          bind:this={addBookRef}
          label="Add a book"
          placeholder="Search library books…"
          bind:query={addBookQuery}
          items={addBookItems}
          addingSlug={addingKind === 'book' ? addingSlug : ''}
          disabled={ctrl.saving || (Boolean(addingSlug) && addingKind !== 'book')}
          emptyPrefix="No books match"
          onAdd={(item) => void handleAddItem('book', item)}
        />
      </div>
    </section>

    {#if isAdmin && resolvedMemberBooks.length > 0}
      <section class="cm-section" aria-labelledby="cm-shelves-heading">
        <h2 id="cm-shelves-heading" class="cm-section-title">Shelves</h2>
        <p class="cm-hint">Put every book in this collection on a shelf, or take them off.</p>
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

    <section class="cm-section" aria-labelledby="cm-delete-heading">
      <h2 id="cm-delete-heading" class="cm-section-title">Delete</h2>
      <p class="cm-hint">
        Removes the collection. The books and series in it stay in your library.
      </p>
      <div class="cm-action-row">
        <Button variant="danger" onclick={() => (deleteConfirmOpen = true)}>
          Delete collection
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

    <ConfirmDialog
      bind:open={deleteConfirmOpen}
      title={`Delete “${col.name}”?`}
      message={`Delete “${col.name}”? The books and series in it stay in your library.`}
      confirmLabel="Delete collection"
      tone="danger"
      onconfirm={confirmDeleteCollection}
      onafterconfirm={() => exitAction.afterConfirm()}
    />
  {/if}
</ManagePageShell>

<style>
  .cm-thumb,
  .cm-row-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .cm-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .cm-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .cm-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .cm-section-title:focus {
    outline: none;
  }

  .cm-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .cm-fields {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .cm-toggle-list {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .cm-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .cm-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .cm-row-main {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    flex: 1 1 auto;
    min-width: 0;
  }

  .cm-row-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .cm-row-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .cm-row-sub {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .cm-row-action {
    flex-shrink: 0;
  }

  .cm-more {
    display: flex;
    align-items: center;
  }

  .cm-add-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  .cm-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .cm-action-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }
</style>
