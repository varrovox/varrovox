<script lang="ts">
  import type { BookSummary } from '../../lib/api';
  import { displayBookTitle, type ShelfDensity, type TileStatus } from '../../lib/shelf';
  import { Cover, Icon, StatusLine } from '../../lib/ui';

  interface Props {
    book: BookSummary;
    coverSrc: string | null;
    status: TileStatus;
    density: ShelfDensity;
    /** Optional quiet sequence caption shown on Series detail pages (e.g. "#3", "Prologue"). */
    sequenceLabel?: string;
    /** Optional enclosing series name fallback for series-prefix title stripping. */
    seriesName?: string;
    choosing?: boolean;
    chosen?: boolean;
    onOpenBook: (slug: string) => void;
    onToggleChoose?: (slug: string) => void;
    onCoverError: (slug: string) => void;
  }

  let {
    book,
    coverSrc,
    status,
    density,
    sequenceLabel = '',
    seriesName = '',
    choosing = false,
    chosen = false,
    onOpenBook,
    onToggleChoose,
    onCoverError,
  }: Props = $props();

  let href = $derived(`#/books/${encodeURIComponent(book.slug)}`);
  let mainTitle = $derived(displayBookTitle(book.title, book.subtitle, seriesName || book.series));
  let authorText = $derived((book.author || '').trim());
  let ariaLabel = $derived(
    choosing
      ? [sequenceLabel, mainTitle, authorText].filter(Boolean).join(', ')
      : [sequenceLabel, mainTitle, authorText, status.text, status.savedOffline ? 'Saved offline' : '']
          .filter(Boolean)
          .join(', ')
  );

  function handleClick(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenBook(book.slug);
  }
</script>

{#snippet tileInner()}
  <span class="book-tile-cover" aria-hidden="true">
    <Cover
      src={coverSrc}
      title={mainTitle}
      author={authorText}
      size="fluid"
      decorative
      hoverZoom={!choosing}
      onerror={() => onCoverError(book.slug)}
    />
    {#if choosing}
      <!-- An empty box on every tile says the shelf is in choosing mode before anything is chosen. -->
      <span class="book-tile-check">
        {#if chosen}<Icon name="check" size="sm" />{/if}
      </span>
    {/if}
  </span>

  {#if sequenceLabel}
    <span class="book-tile-seq" aria-hidden="true">{sequenceLabel}</span>
  {/if}

  <span
    class={['book-tile-title', { 'book-tile-title-tight': Boolean(sequenceLabel) }]}
    aria-hidden="true"
  >
    {mainTitle}
  </span>

  {#if authorText}
    <span class="book-tile-author" aria-hidden="true">{authorText}</span>
  {/if}

  <span class="book-tile-meta" aria-hidden="true">
    <span class="book-tile-status-compact">
      <StatusLine
        icon={status.icon}
        text={status.text}
        compactText={status.compactText}
        compact
      />
    </span>
    <span class="book-tile-status-full">
      <StatusLine icon={status.icon} text={status.text} />
    </span>
    {#if status.savedOffline}
      <span class="book-tile-offline" title="Saved offline">
        <Icon name="download" size="sm" />
      </span>
    {/if}
  </span>
{/snippet}

{#if choosing}
  <button
    type="button"
    role="checkbox"
    aria-checked={chosen}
    class={[
      'book-tile',
      'book-tile-choosing',
      { 'book-tile-comfortable': density === 'comfortable' },
    ]}
    aria-label={ariaLabel}
    onclick={() => onToggleChoose?.(book.slug)}
  >
    {@render tileInner()}
  </button>
{:else}
  <a
    {href}
    class={['book-tile', { 'book-tile-comfortable': density === 'comfortable' }]}
    aria-label={ariaLabel}
    onclick={handleClick}
  >
    {@render tileInner()}
  </a>
{/if}

<style>
  .book-tile {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    min-width: 0;
    width: 100%;
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    text-align: left;
    text-decoration: none;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .book-tile-choosing {
    scroll-margin-top: calc(var(--topbar-height) + var(--space-4));
    scroll-margin-bottom: calc(
      var(--tabbar-height) + var(--space-14) + var(--space-8) + env(safe-area-inset-bottom, 0px)
    );
  }

  .book-tile:active {
    opacity: var(--opacity-press);
  }

  .book-tile:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .book-tile-cover {
    position: relative;
    display: block;
    width: 100%;
  }

  .book-tile-check {
    position: absolute;
    top: var(--space-2);
    right: var(--space-2);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: var(--space-6);
    height: var(--space-6);
    border-radius: var(--radius-sm);
    background: var(--color-surface);
    color: var(--color-ink);
    border: var(--border-hairline) solid var(--color-line-strong);
    box-shadow: var(--shadow-overlay);
    pointer-events: none;
  }

  .book-tile-seq {
    margin: var(--space-2) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .book-tile-title {
    margin: var(--space-2) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .book-tile-title-tight {
    margin-top: var(--space-1);
  }

  .book-tile-comfortable .book-tile-title {
    font-size: var(--text-sm);
  }

  .book-tile-author {
    display: none;
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .book-tile-comfortable .book-tile-author {
    display: block;
  }

  .book-tile-meta {
    margin: var(--space-1) 0 0;
    display: flex;
    align-items: center;
    gap: var(--space-1);
    min-width: 0;
  }

  .book-tile-status-compact {
    display: inline-flex;
    min-width: 0;
    flex: 1 1 auto;
  }

  .book-tile-status-full {
    display: none;
    min-width: 0;
    flex: 1 1 auto;
  }

  .book-tile-comfortable .book-tile-status-compact {
    display: none;
  }

  .book-tile-comfortable .book-tile-status-full {
    display: inline-flex;
  }

  .book-tile-offline {
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
    color: var(--color-ink-tertiary);
  }

  @media (min-width: 640px) {
    .book-tile-title {
      font-size: var(--text-sm);
    }

    .book-tile-author {
      display: block;
    }

    .book-tile-status-compact {
      display: none;
    }

    .book-tile-status-full {
      display: inline-flex;
    }
  }

  @media (min-width: 960px) {
    .book-tile-choosing {
      scroll-margin-bottom: calc(
        var(--space-14) + var(--space-8) + env(safe-area-inset-bottom, 0px)
      );
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .book-tile:hover .book-tile-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .book-tile {
      transition-duration: 0.01ms;
    }
  }
</style>
