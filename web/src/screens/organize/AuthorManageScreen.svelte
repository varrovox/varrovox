<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    isNetworkError,
    type AuthorDetailResponse,
    type AuthorSummary,
  } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { slugRenames } from '../../lib/slugRenames';
  import { leaveGuard } from '../../lib/leaveGuard';
  import {
    buildAuthorDetailsPatch,
    draftFromAuthor,
    formatSwapNarratorConfirmMessage,
    isAuthorDetailsDirty,
    rebaseAuthorDetailsDraft,
    type AuthorDetailsDraft,
  } from '../../lib/organize';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Field,
    Select,
    focusIsLost,
  } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';

  interface Props {
    slug: string;
    allAuthors?: readonly AuthorSummary[];
    onBack: () => void;
    onOpenAuthor: (slug: string) => void;
    onSlugChanged: (nextSlug: string) => void;
    onDeletedToList: () => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    allAuthors = [],
    onBack,
    onOpenAuthor,
    onSlugChanged,
    onDeletedToList,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let detail = $state<AuthorDetailResponse | null>(null);
  let detailsDraft = $state<AuthorDetailsDraft | null>(null);

  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');

  let mergeSourceSlug = $state('');
  let mergeConfirmOpen = $state(false);

  let replacementAuthor = $state('');
  let swapConfirmOpen = $state(false);

  let shellRef = $state<ManagePageShell | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  let leaving = false;
  let pendingSwapMsg = '';
  const leaveGuardId = leaveGuard.createId('manage-author');

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  let author = $derived(detail?.author ?? null);
  let authorBooks = $derived(detail?.all_books ?? []);

  let isDirty = $derived(
    Boolean(author && detailsDraft && isAuthorDetailsDirty(author, detailsDraft))
  );

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty && !leaving);
  });

  let primaryCoverSrc = $derived.by(() => {
    const withCover = authorBooks.find((b) => Boolean(b.cover_path));
    if (withCover) return bookCoverUrl(withCover.slug, withCover.updated_at, withCover.cover_path);
    const sample = author?.sample_covers?.find(Boolean);
    return sample ? bookCoverUrl(sample) : '';
  });

  let itemMeta = $derived.by(() => {
    if (!author) return '';
    const parts = [`${author.book_count} ${author.book_count === 1 ? 'book' : 'books'}`];
    if (author.series_count > 0) parts.push(`${author.series_count} series`);
    return parts.join(' · ');
  });

  let mergeCandidates = $derived(allAuthors.filter((a) => a.slug !== slug));
  let mergeOptions = $derived([
    { value: '', label: 'Select an author…' },
    ...mergeCandidates.map((a) => ({
      value: a.slug,
      label: `${a.name} (${a.book_count})`,
    })),
  ]);
  let selectedMergeSource = $derived(
    mergeCandidates.find((a) => a.slug === mergeSourceSlug) ?? null
  );

  function adoptDetail(updated: AuthorDetailResponse, reset = false, fromReload = false) {
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const normalized: AuthorDetailResponse = {
      author: updated.author,
      series: Array.isArray(updated.series) ? updated.series : [],
      standalone_books: Array.isArray(updated.standalone_books) ? updated.standalone_books : [],
      all_books: Array.isArray(updated.all_books) ? updated.all_books : [],
    };
    const prev = detail;
    const sameSlug = Boolean(prev && prev.author.slug === normalized.author.slug);
    detail = normalized;
    detailsDraft =
      !reset && sameSlug && prev && detailsDraft
        ? rebaseAuthorDetailsDraft(detailsDraft, prev.author, normalized.author)
        : draftFromAuthor(normalized.author);
    if (!isAuthorDetailsDirty(normalized.author, detailsDraft)) {
      saveError = '';
    }
  }

  async function restoreLostFocus() {
    await tick();
    if (focusIsLost()) {
      shellRef?.focusHeading();
    }
  }

  export async function reload(resetDraftState = false, forceAttempt = false) {
    if (leaving) return;
    const reqSlug = slug;
    const seq = ++reloadSeq;
    const retryingFromError = Boolean(loadError && !detail);

    if (!forceAttempt && typeof navigator !== 'undefined' && navigator.onLine === false) {
      loading = false;
      return;
    }

    const sameAuthor = detail?.author.slug === reqSlug;
    if (!sameAuthor || retryingFromError) {
      loading = true;
    }

    try {
      const res = await api.getAuthor(reqSlug);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || leaving) return;
      offline.setServerReachable(true);
      adoptDetail(res, resetDraftState, true);
      loadError = '';
      notFound = false;

      if (retryingFromError) {
        await tick();
        shellRef?.focusHeading();
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || slug !== reqSlug || leaving) return;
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
        if (!detail || detail.author.slug !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t load author.';
      if (!detail || detail.author.slug !== reqSlug) {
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
      if (detail && detail.author.slug === currentSlug) return;
      detail = null;
      detailsDraft = null;
      loadError = '';
      notFound = false;
      saving = false;
      saveError = '';
      mergeSourceSlug = '';
      mergeConfirmOpen = false;
      replacementAuthor = '';
      swapConfirmOpen = false;
      leaving = false;
      pendingSwapMsg = '';
      void reload(true);
    });
  });

  function handleNameBlur() {
    if (detailsDraft && author && !detailsDraft.name.trim()) {
      detailsDraft.name = author.name;
    }
  }

  function handleDiscard() {
    if (!author || saving) return;
    detailsDraft = draftFromAuthor(author);
    saveError = '';
    void restoreLostFocus();
  }

  async function handleSave() {
    if (!detail || !author || !detailsDraft || saving) return;
    const reqSlug = slug;
    const patch = buildAuthorDetailsPatch(author, detailsDraft);
    if (Object.keys(patch).length === 0) return;

    saving = true;
    saveError = '';
    reloadSeq++;
    loading = false;

    let nextSlug = reqSlug;
    try {
      const updated = await api.updateAuthor(author.slug, patch);
      if (destroyed || slug !== reqSlug) return;
      nextSlug = updated.slug || author.slug;
      const nextAuthor: AuthorSummary = {
        ...author,
        slug: nextSlug,
        name: updated.name || patch.name || author.name,
        bio: patch.bio !== undefined ? patch.bio : author.bio,
      };
      adoptDetail({ ...detail, author: nextAuthor }, true, false);
      onOrganizationChanged?.();
      onNotify('Author saved.');
      if (nextSlug !== reqSlug) {
        saving = false;
        onSlugChanged(nextSlug);
      }
      void restoreLostFocus();
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t save author.';
      saveError = msg;
      onNotify(msg, true);
    } finally {
      if (!destroyed && (slug === reqSlug || slug === nextSlug)) {
        saving = false;
      }
    }
  }

  async function confirmMergeAuthor() {
    if (!author || !mergeSourceSlug) return;
    const reqSlug = slug;
    const srcName = selectedMergeSource?.name || mergeSourceSlug;
    await api.mergeAuthor(author.slug, mergeSourceSlug);
    slugRenames.record('authors', mergeSourceSlug, author.slug);
    if (destroyed || slug !== reqSlug) return;
    mergeSourceSlug = '';
    onNotify(`Merged “${srcName}” into “${author.name}”.`);
    onOrganizationChanged?.();
    await reload(false, true);
  }

  async function confirmSwapToNarrator() {
    if (!author) return;
    const name = author.name;
    const replacement = replacementAuthor.trim();
    leaving = true;
    try {
      const res = await api.swapAuthorToNarrator(author.slug, replacement);
      leaveGuard.unregister(leaveGuardId);
      pendingSwapMsg = `Moved “${name}” to narrator on ${res.updated} ${res.updated === 1 ? 'book' : 'books'}.`;
    } catch (e: unknown) {
      leaving = false;
      throw e;
    }
  }

  function handleAfterSwapToNarrator() {
    const msg = pendingSwapMsg;
    pendingSwapMsg = '';
    if (!msg) {
      leaving = false;
      return;
    }
    onOrganizationChanged?.();
    onNotify(msg);
    onDeletedToList();
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title="Edit author"
  backLabel="Author"
  offlineMessage="You’re offline. Organizing needs the server."
  loadingLabel="Loading author settings"
  notFoundTitle="Author not found"
  notFoundMessage="This author is no longer in your library."
  notFoundBackLabel="Back to authors"
  notFoundIcon="authors"
  errorTitle="Couldn’t load author"
  errorBackLabel="Back to authors"
  isOffline={offline.isOffline}
  {loading}
  hasData={Boolean(author && detailsDraft)}
  {notFound}
  {loadError}
  hasBottomBar={isDirty}
  itemHref={`#/authors/${encodeURIComponent(slug)}`}
  itemTitle={author?.name || ''}
  {itemMeta}
  {onBack}
  onNotFoundBack={onDeletedToList}
  onRetry={() => void reload(true, true)}
  onOpenItem={() => onOpenAuthor(slug)}
>
  {#snippet itemMedia()}
    {#if author}
      <Cover src={primaryCoverSrc} title={author.name} size="thumb" decorative />
    {/if}
  {/snippet}

  {#if author && detailsDraft}
    <section class="am-section" aria-labelledby="am-details-heading">
      <h2 id="am-details-heading" class="am-section-title">Details</h2>
      <div class="am-fields">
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
          label="About"
          as="textarea"
          rows={4}
          placeholder="Optional bio or notes…"
          readonly={saving}
          bind:value={detailsDraft.bio}
        />
      </div>
    </section>

    {#if mergeCandidates.length > 0}
      <section class="am-section" aria-labelledby="am-merge-heading">
        <h2 id="am-merge-heading" class="am-section-title">Merge</h2>
        <div class="am-inline-action">
          <div class="am-select-grow">
            <Select
              label="Merge another author into this one"
              options={mergeOptions}
              disabled={saving}
              bind:value={mergeSourceSlug}
            />
          </div>
          <Button
            variant="secondary"
            disabled={saving || !mergeSourceSlug}
            onclick={() => (mergeConfirmOpen = true)}
          >
            Merge
          </Button>
        </div>
      </section>
    {/if}

    <section class="am-section" aria-labelledby="am-narrator-heading">
      <h2 id="am-narrator-heading" class="am-section-title">Not an author</h2>
      <p class="am-hint">
        If this is a narrator filed as the author, move the name to Narrator on every book.
      </p>
      <div class="am-fields">
        <Field
          label="Real author (optional)"
          placeholder="e.g. Homer"
          readonly={saving}
          bind:value={replacementAuthor}
        />
        <div class="am-action-row">
          <Button
            variant="secondary"
            disabled={saving}
            onclick={() => (swapConfirmOpen = true)}
          >
            Move to narrator
          </Button>
        </div>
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
      bind:open={mergeConfirmOpen}
      title="Merge author?"
      message={`Merge “${selectedMergeSource?.name || mergeSourceSlug}” into “${author.name}”? All their books will move to “${author.name}” and the other author will be removed.`}
      confirmLabel="Merge"
      onconfirm={confirmMergeAuthor}
      onafterconfirm={() => void restoreLostFocus()}
    />

    <ConfirmDialog
      bind:open={swapConfirmOpen}
      title="Move to narrator?"
      message={formatSwapNarratorConfirmMessage(author.name, author.book_count, replacementAuthor)}
      confirmLabel="Move to narrator"
      onconfirm={confirmSwapToNarrator}
      onafterconfirm={handleAfterSwapToNarrator}
    />
  {/if}
</ManagePageShell>

<style>
  .am-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .am-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .am-fields {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .am-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .am-inline-action {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .am-select-grow {
    flex: 1 1 calc(var(--space-14) * 3);
    min-width: 0;
  }

  .am-action-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }
</style>
