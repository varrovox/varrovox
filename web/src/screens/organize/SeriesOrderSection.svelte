<script lang="ts">
  import { tick } from 'svelte';
  import { bookCoverUrl } from '../../lib/api';
  import { isIMEComposing } from '../../lib/format';
  import {
    autoNumberOrderDraft,
    DEFAULT_ORGANIZE_LIST_LIMIT,
    formatOrderNumberDisplay,
    moveOrderDraftItem,
    parseOrderSequenceDraft,
    removeOrderDraftItem,
    sortAndNumberOrderDraftByYear,
    validateSeriesOrderDraft,
    type SeriesOrderDraftItem,
  } from '../../lib/organize';
  import { Button, Cover, Field, IconButton, focusAfterRowRemoval } from '../../lib/ui';

  interface Props {
    draft: SeriesOrderDraftItem[];
    saving?: boolean;
    canCheckOnline?: boolean;
    checkingOnline?: boolean;
    onCheckOnline: () => void;
    onSave: () => void;
  }

  let {
    draft = $bindable(),
    saving = false,
    canCheckOnline = false,
    checkingOnline = false,
    onCheckOnline,
    onSave,
  }: Props = $props();

  let expanded = $state(false);
  let headingEl = $state<HTMLHeadingElement | null>(null);
  let listEl = $state<HTMLDivElement | null>(null);

  let errors = $derived(validateSeriesOrderDraft(draft));
  let visibleItems = $derived(
    expanded || draft.length <= DEFAULT_ORGANIZE_LIST_LIMIT
      ? draft
      : draft.slice(0, DEFAULT_ORGANIZE_LIST_LIMIT)
  );
  let hasMore = $derived(!expanded && draft.length > DEFAULT_ORGANIZE_LIST_LIMIT);

  function handleAutoNumber() {
    if (saving || draft.length === 0) return;
    draft = autoNumberOrderDraft(draft);
  }

  function handleSortByYear() {
    if (saving || draft.length < 2) return;
    draft = sortAndNumberOrderDraftByYear(draft);
  }

  async function handleMove(index: number, delta: -1 | 1, bookSlug: string) {
    if (saving) return;
    const { items, nextIndex } = moveOrderDraftItem(draft, index, delta);
    if (nextIndex === index) return;
    if (nextIndex >= DEFAULT_ORGANIZE_LIST_LIMIT && !expanded) {
      expanded = true;
    }
    draft = items;
    await tick();
    // Keep keyboard focus on the moved row's button (or the opposite direction if it hit the edge).
    const sameDirAttr = delta === -1 ? 'data-move-up' : 'data-move-down';
    const altDirAttr = delta === -1 ? 'data-move-down' : 'data-move-up';
    const selSlug = CSS.escape(bookSlug);
    const sameBtn = listEl?.querySelector<HTMLButtonElement>(
      `[${sameDirAttr}="${selSlug}"] button:not(:disabled)`
    );
    if (sameBtn) {
      sameBtn.focus({ preventScroll: true });
      return;
    }
    const altBtn = listEl?.querySelector<HTMLButtonElement>(
      `[${altDirAttr}="${selSlug}"] button:not(:disabled)`
    );
    if (altBtn) {
      altBtn.focus({ preventScroll: true });
      return;
    }
    listEl?.querySelector<HTMLElement>(`[data-order-row="${selSlug}"] input`)?.focus({
      preventScroll: true,
    });
  }

  async function handleRemove(bookSlug: string, visibleIdx: number) {
    if (saving) return;
    draft = removeOrderDraftItem(draft, bookSlug);
    await tick();
    if (draft.length > 0) {
      focusAfterRowRemoval(listEl, '[data-focus-action="order-remove"]', visibleIdx);
    } else {
      headingEl?.focus({ preventScroll: true });
    }
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !isIMEComposing(e)) {
      e.preventDefault();
      onSave();
    }
  }
</script>

<section class="so-section" aria-labelledby="so-heading">
  <div class="so-head">
    <h2 id="so-heading" class="so-title" tabindex="-1" bind:this={headingEl}>Book order</h2>
    <span class="so-count">{draft.length}</span>
  </div>

  {#if draft.length === 0}
    <p class="so-empty">No books in this series yet. Add one below.</p>
  {:else}
    <div class="so-toolbar">
      <Button
        variant="ghost"
        disabled={saving || checkingOnline}
        onclick={handleAutoNumber}
      >
        Number in this order
      </Button>
      <Button
        variant="ghost"
        disabled={saving || checkingOnline || draft.length < 2}
        onclick={handleSortByYear}
      >
        Sort by year and number
      </Button>
      {#if canCheckOnline}
        <Button
          variant="secondary"
          busy={checkingOnline}
          disabled={saving}
          onclick={onCheckOnline}
        >
          {checkingOnline ? 'Checking…' : 'Check order online'}
        </Button>
      {/if}
    </div>

    <div class="so-list" bind:this={listEl}>
      {#each visibleItems as item, idx (item.book_slug)}
        {@const parsed = parseOrderSequenceDraft(item.sequence)}
        {@const seqChanged = parsed !== null && Math.abs(parsed - item.origSeq) > 0.001}
        {@const yrChanged = item.year >= 1000 && item.year <= 2100 && item.year !== item.origYear}
        {@const coverSrc = item.cover_path
          ? bookCoverUrl(item.book_slug, item.updated_at, item.cover_path)
          : ''}
        <div class="so-row" data-order-row={item.book_slug}>
          <div class="so-book">
            <Cover src={coverSrc} title={item.title} size="thumb" decorative />
            <div class="so-meta">
              <span class="so-book-title">{item.title}</span>
              <span class="so-book-sub">
                {#if yrChanged}
                  <span>{item.origYear || '—'} → {item.year}</span>
                {:else if item.year > 0}
                  <span>{item.year}</span>
                {:else}
                  <span>Year unknown</span>
                {/if}
                {#if seqChanged && item.origSeq > 0}
                  <span> · was {formatOrderNumberDisplay(item.origSeq)}</span>
                {/if}
                {#if item.syncNote}
                  <span> · {item.syncNote}</span>
                {/if}
              </span>
            </div>
          </div>

          <div class="so-controls">
            <div class="so-num">
              <Field
                label={`Number for ${item.title}`}
                hideLabel
                type="text"
                inputmode="decimal"
                placeholder="#"
                readonly={saving}
                error={errors[item.book_slug]}
                bind:value={item.sequence}
                onkeydown={handleKeydown}
              />
            </div>

            <div class="so-move">
              <span data-move-up={item.book_slug}>
                <IconButton
                  icon="arrow-up"
                  label={`Move ${item.title} up`}
                  variant="secondary"
                  size="sm"
                  disabled={saving || idx === 0}
                  onclick={() => void handleMove(idx, -1, item.book_slug)}
                />
              </span>
              <span data-move-down={item.book_slug}>
                <IconButton
                  icon="arrow-down"
                  label={`Move ${item.title} down`}
                  variant="secondary"
                  size="sm"
                  disabled={saving || idx === draft.length - 1}
                  onclick={() => void handleMove(idx, 1, item.book_slug)}
                />
              </span>
            </div>

            <div class="so-remove" data-focus-action="order-remove">
              <Button
                variant="ghost"
                disabled={saving}
                ariaLabel={`Remove ${item.title} from series`}
                onclick={() => void handleRemove(item.book_slug, idx)}
              >
                Remove
              </Button>
            </div>
          </div>
        </div>
      {/each}
    </div>

    {#if hasMore}
      <div class="so-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {draft.length}
        </Button>
      </div>
    {/if}

    <p class="so-hint">
      Removing a book takes it out of the series. The book stays in your library.
    </p>
  {/if}
</section>

<style>
  .so-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .so-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .so-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .so-title:focus {
    outline: none;
  }

  .so-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .so-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .so-toolbar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .so-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .so-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .so-book {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-width: 0;
  }

  .so-meta {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .so-book-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .so-book-sub {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    overflow-wrap: break-word;
  }

  .so-controls {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    gap: var(--space-2);
  }

  .so-num {
    flex: 1 1 calc(var(--space-14) + var(--space-6));
    min-width: calc(var(--space-14) + var(--space-4));
    max-width: calc(var(--space-14) + var(--space-14));
  }

  .so-move {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
  }

  .so-remove {
    flex-shrink: 0;
  }

  .so-more {
    display: flex;
    align-items: center;
  }

  .so-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  @media (min-width: 640px) {
    .so-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .so-book {
      flex: 1 1 auto;
    }

    .so-controls {
      flex-wrap: nowrap;
      flex-shrink: 0;
    }

    .so-num {
      flex: 0 0 calc(var(--space-14) + var(--space-8));
      width: calc(var(--space-14) + var(--space-8));
    }
  }
</style>
