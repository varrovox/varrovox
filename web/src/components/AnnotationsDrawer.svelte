<script lang="ts">
  import { type AnnotationRow, type ChapterStatus } from '../lib/api';
  import { pushBackLayer } from '../lib/backStack';
  import { offline } from '../lib/offline.svelte';
  import { Button, ConfirmDialog, Dialog, Field, Icon, IconButton, Tabs, type TabItem } from '../lib/ui';

  let {
    open = $bindable(false),
    slug,
    annotations,
    chapters = [],
    isAdmin = false,
    isImported = false,
    hasAudio = true,
    currentUserId = 'default',
    onJump,
    onFixFlag,
    onChanged,
    onNotify,
  }: {
    open: boolean;
    slug: string;
    annotations: AnnotationRow[];
    chapters?: readonly ChapterStatus[];
    isAdmin?: boolean;
    isImported?: boolean;
    hasAudio?: boolean;
    currentUserId?: string;
    onJump: (a: AnnotationRow) => void;
    onFixFlag: (a: AnnotationRow) => void;
    onChanged: () => Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  } = $props();

  type FilterKind = 'all' | 'highlight' | 'bookmark' | 'pronunciation_flag';

  let filter = $state<FilterKind>('all');
  let editingId = $state<string | null>(null);
  let editNote = $state('');
  let pendingDelete = $state<AnnotationRow | null>(null);
  let deleteConfirmOpen = $state(false);
  let handedOff = false;

  $effect(() => {
    if (!open) {
      editingId = null;
      pendingDelete = null;
      deleteConfirmOpen = false;
      return;
    }
    handedOff = false;
    const release = pushBackLayer(() => (open = false));
    return () => release({ orphan: handedOff });
  });

  let chapterByFile = $derived.by(() => {
    const map = new Map<string, ChapterStatus>();
    for (const ch of chapters) map.set(ch.file, ch);
    return map;
  });

  let highlightsCount = $derived(annotations.filter((a) => a.kind === 'highlight').length);
  let bookmarksCount = $derived(annotations.filter((a) => a.kind === 'bookmark').length);
  let flagsCount = $derived(annotations.filter((a) => a.kind === 'pronunciation_flag').length);
  let showFlagsTab = $derived((!isImported && hasAudio) || flagsCount > 0);

  $effect(() => {
    if (!showFlagsTab && filter === 'pronunciation_flag') {
      filter = 'all';
    }
  });

  let tabItems = $derived.by<readonly TabItem[]>(() => {
    const items: TabItem[] = [
      { id: 'all', label: 'All', count: annotations.length },
      { id: 'highlight', label: 'Highlights', count: highlightsCount },
      { id: 'bookmark', label: 'Bookmarks', count: bookmarksCount },
    ];
    if (showFlagsTab) {
      items.push({ id: 'pronunciation_flag', label: 'Flags', count: flagsCount });
    }
    return items;
  });

  let filtered = $derived(
    annotations.filter((a) => (filter === 'all' ? true : a.kind === filter))
  );

  let subtitle = $derived(
    annotations.length > 0
      ? `${annotations.length} ${annotations.length === 1 ? 'saved item' : 'saved items'}`
      : undefined
  );

  let emptyCopy = $derived.by(() => {
    if (filter === 'highlight') {
      return 'No highlights yet. Tap any sentence while reading and pick a color to highlight it.';
    }
    if (filter === 'bookmark') {
      return 'No bookmarks yet. Tap any sentence and choose Bookmark to save your place.';
    }
    if (filter === 'pronunciation_flag') {
      return isAdmin
        ? 'No pronunciation flags yet. Tap a sentence while listening to fix or flag an awkward word.'
        : 'No pronunciation flags yet. Tap Flag on any sentence to mark an awkward word for review.';
    }
    if (!isImported && hasAudio) {
      return isAdmin
        ? 'Nothing saved yet. Tap any sentence while reading to highlight, bookmark, add a note, or fix pronunciation.'
        : 'Nothing saved yet. Tap any sentence while reading to highlight, bookmark, add a note, or flag pronunciation.';
    }
    return 'Nothing saved yet. Tap any sentence while reading to highlight, bookmark, or add a note.';
  });

  function locationLabel(a: AnnotationRow): string {
    const ch = chapterByFile.get(a.chapter_file);
    if (ch) {
      const title = (ch.title || '').trim();
      return title ? `Ch. ${ch.index} · ${title}` : `Chapter ${ch.index}`;
    }
    return 'In book';
  }

  async function saveNote(a: AnnotationRow) {
    try {
      const res = await offline.updateAnnotation(slug, a.id, { note: editNote });
      editingId = null;
      await onChanged();
      onNotify(res.offlineQueued ? 'Saved note (will sync when online)' : 'Saved note');
    } catch (e: any) {
      onNotify(e.message || 'Update failed', true);
    }
  }

  async function toggleResolved(a: AnnotationRow) {
    try {
      await offline.updateAnnotation(slug, a.id, { resolved: !a.resolved });
      await onChanged();
    } catch (e: any) {
      onNotify(e.message || 'Update failed', true);
    }
  }

  function requestRemove(a: AnnotationRow) {
    pendingDelete = a;
    deleteConfirmOpen = true;
  }

  async function confirmRemove() {
    const target = pendingDelete;
    if (!target) return;
    pendingDelete = null;
    try {
      const res = await offline.deleteAnnotation(slug, target.id);
      await onChanged();
      onNotify(res.offlineQueued ? 'Removed item (will sync when online)' : 'Removed item');
    } catch (e: any) {
      onNotify(e.message || 'Delete failed', true);
    }
  }

  function downloadOfflineMarkdown() {
    const lines: string[] = [`# Notes & Highlights (${slug})`, ''];
    for (const a of annotations) {
      const label = kindLabel(a.kind);
      lines.push(`- **${label}** (${locationLabel(a)}): “${a.quote_text || locationLabel(a)}”`);
      if (a.note) lines.push(`  - Note: ${a.note}`);
    }
    const blob = new Blob([lines.join('\n') + '\n'], { type: 'text/markdown;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `${slug}-annotations.md`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  function kindLabel(k: AnnotationRow['kind']) {
    if (k === 'highlight') return 'Highlight';
    if (k === 'bookmark') return 'Bookmark';
    return 'Flag';
  }

  function highlightSwatchClass(color?: string) {
    if (color === 'green') return 'ann-swatch-green';
    if (color === 'blue') return 'ann-swatch-blue';
    return 'ann-swatch-yellow';
  }
</script>

<Dialog bind:open title="Notes" {subtitle} placement="end" manageBackLayer={false}>
  <div class="ann-tabs-wrap">
    <Tabs
      items={tabItems}
      bind:value={filter}
      label="Filter notes"
      idPrefix="ann"
    />
  </div>

  <div
    role="tabpanel"
    id={`ann-panel-${filter}`}
    aria-labelledby={`ann-tab-${filter}`}
  >
    {#if filtered.length === 0}
      <p class="ann-empty">{emptyCopy}</p>
    {:else}
      <div class="ann-list">
        {#each filtered as a (a.id)}
          {@const loc = locationLabel(a)}
          <article class={['ann-item', { 'is-resolved': a.kind === 'pronunciation_flag' && a.resolved }]}>
            <div class="ann-top">
              <div class="ann-meta">
                <span class="ann-kind">
                  {#if a.kind === 'highlight'}
                    <span class={['ann-swatch', highlightSwatchClass(a.color)]} aria-hidden="true"></span>
                  {:else if a.kind === 'bookmark'}
                    <Icon name="bookmark-filled" size="sm" />
                  {:else}
                    <Icon name={a.resolved ? 'check' : 'flag'} size="sm" />
                  {/if}
                  <span>
                    {kindLabel(a.kind)}{a.kind === 'pronunciation_flag' && a.resolved ? ' · Resolved' : ''}
                  </span>
                </span>
                <span class="ann-sep" aria-hidden="true">·</span>
                <span class="ann-loc" title={loc}>{loc}</span>
                {#if isAdmin && a.kind === 'pronunciation_flag' && a.user_id && a.user_id !== currentUserId}
                  <span class="ann-sep" aria-hidden="true">·</span>
                  <span class="ann-owner" title={`Flagged by ${a.user_id}`}>{a.user_id.split('@')[0]}</span>
                {/if}
              </div>
              <IconButton
                icon="trash"
                label={`Remove ${kindLabel(a.kind).toLowerCase()}`}
                onclick={() => requestRemove(a)}
              />
            </div>

            <button
              type="button"
              class="ann-quote"
              onclick={() => {
                onJump(a);
                open = false;
              }}
            >
              “{a.quote_text || loc}”
            </button>

            {#if editingId === a.id}
              <div class="ann-edit">
                <Field
                  as="textarea"
                  label="Note"
                  hideLabel
                  rows={3}
                  placeholder="Add a note…"
                  autofocus
                  bind:value={editNote}
                />
                <div class="ann-actions">
                  <Button variant="primary" onclick={() => saveNote(a)}>Save</Button>
                  <Button variant="ghost" onclick={() => (editingId = null)}>Cancel</Button>
                </div>
              </div>
            {:else}
              {#if a.note}
                <p class="ann-note">{a.note}</p>
              {/if}
              <div class="ann-actions">
                <Button
                  variant="ghost"
                  onclick={() => {
                    onJump(a);
                    open = false;
                  }}
                >
                  Jump
                </Button>
                <Button
                  variant="ghost"
                  onclick={() => {
                    editingId = a.id;
                    editNote = a.note || '';
                  }}
                >
                  {a.note ? 'Edit note' : 'Add note'}
                </Button>
                {#if isAdmin && a.kind === 'pronunciation_flag'}
                  <Button variant="ghost" onclick={() => toggleResolved(a)}>
                    {a.resolved ? 'Reopen' : 'Resolve'}
                  </Button>
                {/if}
              </div>
              {#if isAdmin && !isImported && a.kind === 'pronunciation_flag' && !a.resolved}
                <div class="ann-flag-fix">
                  <Button
                    variant="secondary"
                    icon="pencil"
                    disabled={offline.isOffline}
                    title={offline.isOffline ? 'Reconnect to server to edit pronunciation' : 'Fix pronunciation now'}
                    onclick={() => {
                      handedOff = true;
                      open = false;
                      onFixFlag(a);
                    }}
                  >
                    Fix pronunciation
                  </Button>
                </div>
              {/if}
            {/if}
          </article>
        {/each}
      </div>
    {/if}
  </div>

  {#snippet footer()}
    {#if offline.isOffline}
      <Button
        variant="secondary"
        icon="download"
        disabled={annotations.length === 0}
        onclick={downloadOfflineMarkdown}
        title={annotations.length === 0 ? 'Nothing to export yet' : 'Export cached highlights and notes as Markdown'}
      >
        Export .md
      </Button>
    {:else}
      <Button
        variant="secondary"
        icon="download"
        disabled={annotations.length === 0}
        href={annotations.length > 0 ? `/api/books/${encodeURIComponent(slug)}/annotations.md` : undefined}
        title={annotations.length === 0 ? 'Nothing to export yet' : 'Export highlights and notes as Markdown'}
      >
        Export .md
      </Button>
    {/if}
  {/snippet}
</Dialog>

<ConfirmDialog
  bind:open={deleteConfirmOpen}
  title={pendingDelete ? `Remove ${kindLabel(pendingDelete.kind).toLowerCase()}?` : 'Remove item?'}
  message={pendingDelete?.note
    ? 'This will remove the saved item and its note. You cannot undo this.'
    : 'This will remove the saved item from your notes.'}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemove}
/>

<style>
  .ann-tabs-wrap {
    margin-bottom: var(--space-3);
  }

  .ann-tabs-wrap :global(.vv-tabs) {
    gap: var(--space-3);
  }

  .ann-empty {
    margin: 0;
    padding: var(--space-4) 0;
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .ann-list {
    display: flex;
    flex-direction: column;
  }

  .ann-item {
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    min-width: 0;
  }

  .ann-item:last-child {
    border-bottom: 0;
  }

  .ann-item.is-resolved {
    opacity: var(--opacity-press);
  }

  .ann-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    min-width: 0;
  }

  .ann-meta {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    flex-wrap: nowrap;
    min-width: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .ann-kind {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .ann-swatch {
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    border: var(--border-hairline) solid var(--color-line-strong);
    display: inline-block;
    flex-shrink: 0;
  }

  .ann-swatch-yellow {
    background: var(--color-hl-yellow-swatch);
  }

  .ann-swatch-green {
    background: var(--color-hl-green-swatch);
  }

  .ann-swatch-blue {
    background: var(--color-hl-blue-swatch);
  }

  .ann-sep {
    color: var(--color-ink-tertiary);
    flex-shrink: 0;
  }

  .ann-loc {
    color: var(--color-ink-tertiary);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .ann-owner {
    color: var(--color-ink-secondary);
    flex-shrink: 0;
  }

  .ann-quote {
    display: block;
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-1) 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    text-align: left;
    overflow-wrap: break-word;
    cursor: pointer;
    touch-action: manipulation;
    transition: background var(--duration-press) var(--ease-out);
  }

  .ann-quote:active {
    background: var(--color-surface-subtle);
  }

  .ann-quote:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .ann-note {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .ann-edit {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .ann-actions {
    display: flex;
    align-items: center;
    gap: var(--space-1);
    flex-wrap: wrap;
  }

  .ann-flag-fix {
    display: flex;
    align-items: center;
  }

  @media (hover: hover) and (pointer: fine) {
    .ann-quote:hover {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .ann-quote {
      transition-duration: 0.01ms;
    }
  }
</style>
