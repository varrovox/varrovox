<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import { api, bookCoverUrl, fmtDuration, type BookDetail, type BookSummary, type JobRow } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { filterLinkCandidates } from '../../lib/manageAudio';
  import { Button, Cover, Dialog, Field, Skeleton } from '../../lib/ui';
  import { focusIsLost } from '../../lib/ui/focus';

  interface LinkResult {
    ok: boolean;
    epub_slug: string;
    audio_slug: string;
    book?: BookDetail;
    job?: JobRow;
    sync_error?: string;
  }

  interface Props {
    open?: boolean;
    slug: string;
    bookTitle: string;
    mode: 'add-audio' | 'add-epub';
    onLinked: (res: LinkResult) => void;
  }

  let {
    open = $bindable(false),
    slug,
    bookTitle,
    mode,
    onLinked,
  }: Props = $props();

  let allBooks = $state<BookSummary[]>([]);
  let query = $state('');
  let loading = $state(false);
  let loadError = $state('');
  let linkError = $state('');
  let linkingSlug = $state('');
  let bodyEl = $state<HTMLDivElement | null>(null);

  let destroyed = false;
  let loadSeq = 0;
  let wasOpen = false;
  let backTick = $state(0);

  onDestroy(() => {
    destroyed = true;
    loadSeq++;
  });

  let dialogTitle = $derived(mode === 'add-epub' ? 'Link an ebook' : 'Link an audiobook');
  let searchPlaceholder = $derived(
    mode === 'add-epub'
      ? 'Filter ebooks by title or author…'
      : 'Filter audiobooks by title or author…'
  );
  let totalEligible = $derived(filterLinkCandidates(allBooks, slug, mode, '').length);
  let candidates = $derived(filterLinkCandidates(allBooks, slug, mode, query));

  function fullTitle(b: BookSummary): string {
    const t = (b.title || '').trim();
    const s = (b.subtitle || '').trim();
    if (!t) return s || b.slug;
    if (s && !t.toLowerCase().includes(s.toLowerCase())) {
      return `${t}: ${s}`;
    }
    return t;
  }

  async function loadCandidates(moveFocusToList = false) {
    const reqSlug = slug;
    const seq = ++loadSeq;
    loading = true;
    if (!moveFocusToList) {
      loadError = '';
    }
    linkError = '';
    try {
      const res = await api.listBooks();
      if (destroyed || seq !== loadSeq || slug !== reqSlug || !open) return;
      allBooks = res.books || [];
      loadError = '';
      if (moveFocusToList) {
        await tick();
        if (open && focusIsLost()) {
          bodyEl?.querySelector<HTMLElement>('input, button')?.focus({ preventScroll: true });
        }
      }
    } catch (e: unknown) {
      if (destroyed || seq !== loadSeq || slug !== reqSlug || !open) return;
      loadError =
        e instanceof Error && e.message
          ? e.message
          : 'Could not load library books. Check your connection and try again.';
    } finally {
      if (!destroyed && seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    if (open && !wasOpen) {
      wasOpen = true;
      untrack(() => {
        query = bookTitle || '';
        allBooks = [];
        loadError = '';
        linkError = '';
        linkingSlug = '';
        void loadCandidates();
      });
    } else if (!open && wasOpen) {
      wasOpen = false;
      loadSeq++;
      loading = false;
    }
  });

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (linkingSlug) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  async function handleLink(cand: BookSummary) {
    if (linkingSlug) return;
    const reqSlug = slug;
    linkingSlug = cand.slug;
    linkError = '';
    try {
      const body =
        mode === 'add-epub'
          ? { epub_slug: cand.slug, sync: true }
          : { audio_slug: cand.slug, sync: true };
      const res = await api.linkBook(reqSlug, body);
      if (destroyed || slug !== reqSlug) return;
      linkingSlug = '';
      open = false;
      onLinked(res);
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not link books.';
      linkError = msg;
    } finally {
      if (!destroyed && slug === reqSlug) {
        linkingSlug = '';
      }
    }
  }

  function handleSearchKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && (e.isComposing || e.keyCode === 229)) return;
  }
</script>

<div class="lb-sheet-scope">
  <Dialog
    bind:open
    title={dialogTitle}
    subtitle={bookTitle}
    placement="end"
    dismissible={!linkingSlug}
  >
  <div class="lb-body" bind:this={bodyEl}>
    <Field
      type="text"
      inputmode="search"
      leadingIcon="search"
      label="Search library"
      hideLabel
      placeholder={searchPlaceholder}
      readonly={Boolean(linkingSlug)}
      autofocus
      bind:value={query}
      onkeydown={handleSearchKeydown}
    />

    {#if linkError}
      <p class="lb-error" role="alert">{linkError}</p>
    {/if}

    {#if loading && allBooks.length === 0 && !loadError}
      <div class="lb-loading" role="status" aria-busy="true">
        <span class="lb-sr-only">Loading library books</span>
        {#each [1, 2, 3, 4] as n (n)}
          <div class="lb-sk-row">
            <div class="lb-sk-thumb"><Skeleton variant="cover" /></div>
            <div class="lb-sk-lines">
              <Skeleton variant="line" width="title" />
              <Skeleton variant="line" width="short" size="sm" />
            </div>
          </div>
        {/each}
      </div>
    {:else if loadError}
      <div class="lb-state" role="alert">
        <p class="lb-error">{loadError}</p>
        <Button
          variant="secondary"
          busy={loading}
          onclick={() => void loadCandidates(true)}
        >
          {loading ? 'Trying again…' : 'Try again'}
        </Button>
      </div>
    {:else if totalEligible === 0}
      <p class="lb-empty">
        {mode === 'add-epub'
          ? 'No unmatched ebooks found in your library.'
          : 'No unmatched external audiobooks found in your library.'}
      </p>
    {:else if candidates.length === 0}
      <div class="lb-state">
        <p class="lb-empty">No matches for “{query.trim()}”.</p>
        <Button variant="ghost" onclick={() => (query = '')}>Clear search</Button>
      </div>
    {:else}
      <div class="lb-list">
        {#each candidates as cand (cand.slug)}
          {@const title = fullTitle(cand)}
          {@const isLinking = linkingSlug === cand.slug}
          {@const metaLine = [
            cand.author || 'Unknown author',
            cand.narrator ? `Narrated by ${cand.narrator}` : '',
            cand.total_duration_ms ? fmtDuration(cand.total_duration_ms) : '',
          ]
            .filter(Boolean)
            .join(' · ')}
          <div class="lb-row">
            <Cover
              src={cand.cover_path ? bookCoverUrl(cand.slug, cand.updated_at, cand.cover_path) : ''}
              {title}
              size="thumb"
              decorative
            />
            <div class="lb-info">
              <span class="lb-title">{title}</span>
              <span class="lb-meta">{metaLine}</span>
            </div>
            <div class="lb-action">
              <Button
                variant="secondary"
                busy={isLinking}
                disabled={Boolean(linkingSlug) && !isLinking}
                ariaLabel={`Link and sync ${title}`}
                onclick={() => void handleLink(cand)}
              >
                {isLinking ? 'Linking…' : 'Link & sync'}
              </Button>
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </div>
  </Dialog>
</div>

<style>
  .lb-sheet-scope {
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .lb-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .lb-sr-only {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }

  .lb-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .lb-sk-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
  }

  .lb-sk-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .lb-sk-lines {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .lb-state {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-2) 0;
  }

  .lb-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .lb-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .lb-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .lb-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .lb-row:last-child {
    border-bottom: 0;
  }

  .lb-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .lb-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .lb-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .lb-action {
    flex-shrink: 0;
  }
</style>
