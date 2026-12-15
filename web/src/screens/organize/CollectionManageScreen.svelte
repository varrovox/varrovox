<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    isNetworkError,
    type BookSummary,
    type CollectionDetailResponse,
    type SeriesSummary,
    type ServerMeta,
  } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { leaveGuard } from '../../lib/leaveGuard';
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
  import ShelfPicker from '../../shell/ShelfPicker.svelte';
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

  let detail = $state<CollectionDetailResponse | null>(null);
  let detailsDraft = $state<CollectionDetailsDraft | null>(null);

  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');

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

  let customShelf = $state('');
  let busyShelfTag = $state('');

  let deleteConfirmOpen = $state(false);
  let shellRef = $state<ManagePageShell | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  let deleting = false;
  let pendingDeleteMsg = '';
  const leaveGuardId = leaveGuard.createId('manage-collection');

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  let col = $derived(detail?.collection ?? null);
  let memberSeries = $derived(detail?.series ?? []);
  let memberDirectBooks = $derived(detail?.books ?? []);

  let isDirty = $derived(
    Boolean(col && detailsDraft && isCollectionDetailsDirty(col, detailsDraft))
  );

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty && !deleting);
  });

  let kindOptions = $derived(
    COLLECTION_KIND_OPTIONS.map((opt) => ({
      value: opt.value,
      label: opt.label,
      hint: opt.hint,
      disabled: saving,
    }))
  );

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of allBooks) map.set(b.slug, b);
    for (const b of memberDirectBooks) map.set(b.slug, b);
    return map;
  });

  function coverUrlForSlug(bookSlug?: string): string {
    if (!bookSlug) return '';
    const b = booksBySlug.get(bookSlug);
    if (b) return b.cover_path ? bookCoverUrl(b.slug, b.updated_at, b.cover_path) : '';
    return bookCoverUrl(bookSlug);
  }

  let heroCovers = $derived.by(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    const pushSlug = (s?: string) => {
      if (!s || seen.has(s) || out.length >= 2) return;
      const url = coverUrlForSlug(s);
      if (!url) return;
      seen.add(s);
      out.push(url);
    };
    for (const c of col?.sample_covers || []) pushSlug(c);
    for (const s of memberSeries) {
      for (const c of s.sample_covers || []) pushSlug(c);
    }
    for (const b of memberDirectBooks) {
      if (b.cover_path) pushSlug(b.slug);
    }
    return [out[0] || '', out[1] || ''] as const;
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
      const covers = (s.sample_covers || []).filter(Boolean);
      rows.push({
        key: `series:${s.slug}`,
        kind: 'series',
        slug: s.slug,
        title: s.name,
        subtitle: `Series · ${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`,
        primarySrc: coverUrlForSlug(covers[0]),
        secondarySrc: coverUrlForSlug(covers[1]),
      });
    }
    for (const b of memberDirectBooks) {
      rows.push({
        key: `book:${b.slug}`,
        kind: 'book',
        slug: b.slug,
        title: b.title,
        subtitle: b.author || 'Unknown author',
        primarySrc: b.cover_path ? bookCoverUrl(b.slug, b.updated_at, b.cover_path) : '',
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
      ...(detail?.collection.member_book_slugs ?? []),
      ...memberDirectBooks.map((b) => b.slug),
    ])
  );

  let addSeriesItems = $derived<SearchAddItem[]>(
    filterSeriesToAddToCollection(allSeries, existingSeriesSlugSet, addSeriesQuery).map((s) => {
      const covers = (s.sample_covers || []).filter(Boolean);
      return {
        slug: s.slug,
        title: s.name,
        subtitle: `${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`,
        kind: 'series',
        coverSrc: coverUrlForSlug(covers[0]),
        secondaryCoverSrc: coverUrlForSlug(covers[1]),
      };
    })
  );

  let addBookItems = $derived<SearchAddItem[]>(
    filterBooksToAddToCollection(allBooks, existingBookSlugSet, addBookQuery).map((b) => ({
      slug: b.slug,
      title: b.title,
      subtitle: b.author || 'Unknown author',
      kind: 'book',
      coverSrc: b.cover_path ? bookCoverUrl(b.slug, b.updated_at, b.cover_path) : '',
    }))
  );

  let resolvedMemberBooks = $derived(
    detail ? resolveCollectionMemberBooks(detail, allBooks) : []
  );
  let shelfCoverage = $derived(computeShelfCoverage(resolvedMemberBooks, meta?.all_tags || []));

  function adoptDetail(updated: CollectionDetailResponse, reset = false, fromReload = false) {
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const normalized: CollectionDetailResponse = {
      collection: updated.collection,
      series: Array.isArray(updated.series) ? updated.series : [],
      books: Array.isArray(updated.books) ? updated.books : [],
    };
    const prev = detail;
    const sameSlug = Boolean(prev && prev.collection.slug === normalized.collection.slug);
    detail = normalized;
    detailsDraft =
      !reset && sameSlug && prev && detailsDraft
        ? rebaseCollectionDetailsDraft(detailsDraft, prev.collection, normalized.collection)
        : draftFromCollection(normalized.collection);
    if (!isCollectionDetailsDirty(normalized.collection, detailsDraft)) {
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

    const sameCol = detail?.collection.slug === reqSlug;
    if (!sameCol || retryingFromError) {
      loading = true;
    }

    try {
      const res = await api.getCollection(reqSlug);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || deleting) return;
      offline.setServerReachable(true);
      if (!res.collection.can_edit) {
        onForbidden();
        return;
      }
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
        detail = null;
        detailsDraft = null;
        loadError = '';
        notFound = true;
        return;
      }
      if (isNetworkError(e)) {
        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
          offline.setServerReachable(false);
          return;
        }
        if (!detail || detail.collection.slug !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t load collection.';
      if (!detail || detail.collection.slug !== reqSlug) {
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
      if (detail && detail.collection.slug === currentSlug) return;
      detail = null;
      detailsDraft = null;
      loadError = '';
      notFound = false;
      saving = false;
      saveError = '';
      togglingCollapse = false;
      itemsExpanded = false;
      removingKey = '';
      addSeriesQuery = '';
      addBookQuery = '';
      addingKind = '';
      addingSlug = '';
      customShelf = '';
      busyShelfTag = '';
      deleteConfirmOpen = false;
      deleting = false;
      pendingDeleteMsg = '';
      void reload(true);
    });
  });

  function handleNameBlur() {
    if (detailsDraft && col && !detailsDraft.name.trim()) {
      detailsDraft.name = col.name;
    }
  }

  function handleKindChange(value: string) {
    if (!detailsDraft) return;
    if (value === 'manual' || value === 'universe' || value === 'catalog') {
      detailsDraft.kind = value as CollectionKind;
    }
  }

  function handleDiscard() {
    if (!col || saving) return;
    detailsDraft = draftFromCollection(col);
    saveError = '';
    void restoreLostFocus();
  }

  async function handleSave() {
    if (!detail || !col || !detailsDraft || saving) return;
    const reqSlug = slug;
    const patch = buildCollectionDetailsPatch(col, detailsDraft);
    if (Object.keys(patch).length === 0) return;

    saving = true;
    saveError = '';
    reloadSeq++;
    loading = false;

    let nextSlug = reqSlug;
    try {
      const updated = await api.updateCollection(col.slug, patch);
      if (destroyed || slug !== reqSlug) return;
      nextSlug = updated.slug || col.slug;
      adoptDetail({ ...detail, collection: { ...col, ...updated } }, true, false);
      onOrganizationChanged?.();
      onNotify('Collection saved.');
      if (nextSlug !== reqSlug) {
        saving = false;
        onSlugChanged(nextSlug);
      }
      void restoreLostFocus();
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t save collection.';
      saveError = msg;
      onNotify(msg, true);
    } finally {
      if (!destroyed && (slug === reqSlug || slug === nextSlug)) {
        saving = false;
      }
    }
  }

  async function handleToggleCollapse(next: boolean) {
    if (!detail || !col || togglingCollapse || saving) return;
    const reqSlug = slug;
    togglingCollapse = true;
    try {
      const updated = await api.updateCollection(col.slug, { collapse_on_shelf: next });
      if (destroyed || slug !== reqSlug) return;
      adoptDetail({ ...detail, collection: { ...col, ...updated } }, false, false);
      onOrganizationChanged?.();
      onNotify(
        next
          ? 'Collection will show as one stack on the Library shelf.'
          : 'Collection will not collapse on the Library shelf.'
      );
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not update Library shelf setting.',
        true
      );
    } finally {
      if (!destroyed && slug === reqSlug) {
        togglingCollapse = false;
      }
    }
  }

  async function handleRemoveMember(row: MemberRow, visibleIdx: number) {
    if (!col || removingKey || saving) return;
    const reqSlug = slug;
    removingKey = row.key;
    try {
      await api.removeCollectionItems(
        col.slug,
        row.kind === 'series' ? { series: [row.slug] } : { books: [row.slug] }
      );
      if (destroyed || slug !== reqSlug) return;
      onNotify(`Removed “${row.title}” from ${col.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (destroyed || slug !== reqSlug) return;
      removingKey = '';
      await tick();
      if (
        memberRows.length === 0 ||
        !focusAfterRowRemoval(itemsListEl, '[data-focus-action="col-remove"]', visibleIdx)
      ) {
        itemsHeadingEl?.focus({ preventScroll: true });
      }
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not remove item.', true);
    } finally {
      if (!destroyed && slug === reqSlug) {
        removingKey = '';
      }
    }
  }

  async function handleAddItem(kind: 'series' | 'book', item: SearchAddItem) {
    if (!col || addingSlug || saving) return;
    const reqSlug = slug;
    addingKind = kind;
    addingSlug = item.slug;
    try {
      await api.addCollectionItems(
        col.slug,
        kind === 'series' ? { series: [item.slug] } : { books: [item.slug] }
      );
      if (destroyed || slug !== reqSlug) return;
      if (kind === 'series') addSeriesQuery = '';
      else addBookQuery = '';
      onNotify(`Added “${item.title}” to ${col.name}.`);
      onOrganizationChanged?.();
      await reload(false, true);
      if (destroyed || slug !== reqSlug) return;
      addingKind = '';
      addingSlug = '';
      await tick();
      if (focusIsLost()) {
        if (kind === 'series') addSeriesRef?.focusSearch();
        else addBookRef?.focusSearch();
      }
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not add item.', true);
    } finally {
      if (!destroyed && slug === reqSlug) {
        addingKind = '';
        addingSlug = '';
      }
    }
  }

  async function applyShelfChange(tag: string, remove: boolean, busyKey: string) {
    if (!col || busyShelfTag) return;
    const t = tag.trim().toLowerCase();
    if (!t) return;
    const reqSlug = slug;
    busyShelfTag = busyKey;
    try {
      const res = await api.bulkTagCollection(
        col.slug,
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

  async function confirmDeleteCollection() {
    if (!col) return;
    const name = col.name;
    deleting = true;
    try {
      await api.deleteCollection(col.slug);
      leaveGuard.unregister(leaveGuardId);
      pendingDeleteMsg = `Deleted collection “${name}”.`;
    } catch (e: unknown) {
      deleting = false;
      throw e;
    }
  }

  function handleAfterDeleteCollection() {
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
  {loading}
  hasData={Boolean(col && detailsDraft)}
  {notFound}
  {loadError}
  hasBottomBar={isDirty}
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

  {#if col && detailsDraft}
    <section class="cm-section" aria-labelledby="cm-details-heading">
      <h2 id="cm-details-heading" class="cm-section-title">Details</h2>
      <div class="cm-fields">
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
          placeholder="Optional notes about this collection…"
          readonly={saving}
          bind:value={detailsDraft.description}
        />
        <RadioList
          legend="Kind"
          options={kindOptions}
          value={detailsDraft.kind}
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
          disabled={saving}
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
                  disabled={saving || (Boolean(removingKey) && removingKey !== row.key)}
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
          disabled={saving || (Boolean(addingSlug) && addingKind !== 'series')}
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
          disabled={saving || (Boolean(addingSlug) && addingKind !== 'book')}
          emptyPrefix="No books match"
          onAdd={(item) => void handleAddItem('book', item)}
        />
      </div>
    </section>

    {#if isAdmin && resolvedMemberBooks.length > 0}
      <section class="cm-section" aria-labelledby="cm-shelves-heading">
        <h2 id="cm-shelves-heading" class="cm-section-title">Shelves</h2>
        <p class="cm-hint">Put every book in this collection on a shelf, or take them off.</p>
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

    <ConfirmDialog
      bind:open={deleteConfirmOpen}
      title={`Delete “${col.name}”?`}
      message={`Delete “${col.name}”? The books and series in it stay in your library.`}
      confirmLabel="Delete collection"
      tone="danger"
      onconfirm={confirmDeleteCollection}
      onafterconfirm={handleAfterDeleteCollection}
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
