<script lang="ts">
  import {
    api,
    bookCoverUrl,
    type AuthorDetailResponse,
    type AuthorSummary,
  } from '../../lib/api';
  import { isIMEComposing } from '../../lib/format';
  import {
    createDeleteAndExitAction,
    createManageDraftController,
  } from '../../lib/manageDraft.svelte';
  import { offline } from '../../lib/offline.svelte';
  import {
    buildAuthorDetailsPatch,
    draftFromAuthor,
    formatSwapNarratorConfirmMessage,
    isAuthorDetailsDirty,
    rebaseAuthorDetailsDraft,
    type AuthorDetailsDraft,
  } from '../../lib/organize';
  import { slugRenames } from '../../lib/slugRenames';
  import { Button, ConfirmDialog, Cover, Field } from '../../lib/ui';
  import MergeEntitySection from '../../components/MergeEntitySection.svelte';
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

  let replacementAuthor = $state('');
  let swapConfirmOpen = $state(false);
  let shellRef = $state<ManagePageShell | null>(null);

  const exitAction = createDeleteAndExitAction({
    unregisterLeaveGuard: () => ctrl.unregisterLeaveGuard(),
    onOrganizationChanged: () => onOrganizationChanged?.(),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
    onExit: () => onDeletedToList(),
  });

  const ctrl = createManageDraftController<AuthorDetailResponse, AuthorDetailsDraft>({
    guardScope: 'manage-author',
    getSlug: () => slug,
    fetchDetail: (s) => api.getAuthor(s),
    normalizeDetail: (res) => ({
      author: res.author,
      series: Array.isArray(res.series) ? res.series : [],
      standalone_books: Array.isArray(res.standalone_books) ? res.standalone_books : [],
      all_books: Array.isArray(res.all_books) ? res.all_books : [],
    }),
    getEntitySlug: (d) => d.author.slug,
    createDraft: (d) => draftFromAuthor(d.author),
    rebaseDraft: (draft, prev, next) => rebaseAuthorDetailsDraft(draft, prev.author, next.author),
    isDirty: (d, draft) => isAuthorDetailsDirty(d.author, draft),
    loadErrorFallback: 'Couldn’t load author.',
    isLeaving: () => exitAction.isLeaving,
    onResetForSlug: () => {
      replacementAuthor = '';
      swapConfirmOpen = false;
      exitAction.reset();
    },
    focusHeading: () => shellRef?.focusHeading(),
  });

  let author = $derived(ctrl.detail?.author ?? null);
  let authorBooks = $derived(ctrl.detail?.all_books ?? []);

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

  export async function reload(resetDraftState = false, forceAttempt = false) {
    await ctrl.reload(resetDraftState, forceAttempt);
  }

  function handleNameBlur() {
    if (ctrl.draft && author && !ctrl.draft.name.trim()) {
      ctrl.draft.name = author.name;
    }
  }

  async function handleSave() {
    if (!ctrl.detail || !author || !ctrl.draft || ctrl.saving) return;
    const reqSlug = slug;
    const patch = buildAuthorDetailsPatch(author, ctrl.draft);
    if (Object.keys(patch).length === 0) return;

    ctrl.beginSave();
    let nextSlug = reqSlug;
    try {
      const updated = await api.updateAuthor(author.slug, patch);
      if (ctrl.destroyed || slug !== reqSlug) return;
      nextSlug = updated.slug || author.slug;
      const nextAuthor: AuthorSummary = {
        ...author,
        slug: nextSlug,
        name: updated.name || patch.name || author.name,
        bio: patch.bio !== undefined ? patch.bio : author.bio,
      };
      ctrl.adoptDetail({ ...ctrl.detail, author: nextAuthor }, true, false);
      onOrganizationChanged?.();
      onNotify('Author saved.');
      if (nextSlug !== reqSlug) {
        ctrl.saving = false;
        onSlugChanged(nextSlug);
      }
      void ctrl.restoreLostFocus();
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Couldn’t save author.';
      ctrl.saveError = msg;
      onNotify(msg, true);
    } finally {
      ctrl.finishSave(reqSlug, nextSlug);
    }
  }

  async function handleMergeAuthor(sourceSlug: string, srcName: string) {
    if (!author) return;
    const reqSlug = slug;
    await api.mergeAuthor(author.slug, sourceSlug);
    slugRenames.record('authors', sourceSlug, author.slug);
    if (ctrl.destroyed || slug !== reqSlug) return;
    onNotify(`Merged “${srcName}” into “${author.name}”.`);
    onOrganizationChanged?.();
    await ctrl.reload(false, true);
  }

  function confirmSwapToNarrator() {
    if (!author) return;
    const name = author.name;
    const targetSlug = author.slug;
    const replacement = replacementAuthor.trim();
    return exitAction.confirm(async () => {
      const res = await api.swapAuthorToNarrator(targetSlug, replacement);
      return `Moved “${name}” to narrator on ${res.updated} ${res.updated === 1 ? 'book' : 'books'}.`;
    });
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
  loading={ctrl.loading}
  hasData={Boolean(author && ctrl.draft)}
  notFound={ctrl.notFound}
  loadError={ctrl.loadError}
  hasBottomBar={ctrl.isDirty}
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

  {#if author && ctrl.draft}
    <section class="am-section" aria-labelledby="am-details-heading">
      <h2 id="am-details-heading" class="am-section-title">Details</h2>
      <div class="am-fields">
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
          label="About"
          as="textarea"
          rows={4}
          placeholder="Optional bio or notes…"
          readonly={ctrl.saving}
          bind:value={ctrl.draft.bio}
        />
      </div>
    </section>

    <MergeEntitySection
      headingId="am-merge-heading"
      selectLabel="Merge another author into this one"
      placeholder="Select an author…"
      confirmTitle="Merge author?"
      targetName={author.name}
      candidates={mergeCandidates}
      disabled={ctrl.saving}
      resetKey={slug}
      buildConfirmMessage={(src, dst) =>
        `Merge “${src}” into “${dst}”? All their books will move to “${dst}” and the other author will be removed.`}
      onMerge={handleMergeAuthor}
      onAfterMerge={() => void ctrl.restoreLostFocus()}
    />

    <section class="am-section" aria-labelledby="am-narrator-heading">
      <h2 id="am-narrator-heading" class="am-section-title">Not an author</h2>
      <p class="am-hint">
        If this is a narrator filed as the author, move the name to Narrator on every book.
      </p>
      <div class="am-fields">
        <Field
          label="Real author (optional)"
          placeholder="e.g. Homer"
          readonly={ctrl.saving}
          bind:value={replacementAuthor}
        />
        <div class="am-action-row">
          <Button
            variant="secondary"
            disabled={ctrl.saving}
            onclick={() => (swapConfirmOpen = true)}
          >
            Move to narrator
          </Button>
        </div>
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
      bind:open={swapConfirmOpen}
      title="Move to narrator?"
      message={formatSwapNarratorConfirmMessage(author.name, author.book_count, replacementAuthor)}
      confirmLabel="Move to narrator"
      onconfirm={confirmSwapToNarrator}
      onafterconfirm={() => exitAction.afterConfirm()}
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

  .am-action-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }
</style>
