<script lang="ts">
  import { fmtDuration, type BookSummary, type MatchSuggestionRow } from '../lib/api';
  import { Button, Icon } from '../lib/ui';

  interface Props {
    match: MatchSuggestionRow;
    acceptBusy?: boolean;
    dismissBusy?: boolean;
    otherBusy?: boolean;
    error?: string;
    onOpenBook: (slug: string) => void;
    onAccept: () => void;
    onDismiss: () => void;
  }

  let {
    match,
    acceptBusy = false,
    dismissBusy = false,
    otherBusy = false,
    error = '',
    onOpenBook,
    onAccept,
    onDismiss,
  }: Props = $props();

  function fullTitle(b?: BookSummary, fallback = ''): string {
    if (!b) return fallback;
    const title = (b.title || '').trim();
    const sub = (b.subtitle || '').trim();
    if (!title) return sub || fallback;
    if (sub && !title.toLowerCase().includes(sub.toLowerCase())) {
      return `${title}: ${sub}`;
    }
    return title;
  }

  let epubTitle = $derived(fullTitle(match.epub_book, match.epub_slug));
  let audioTitle = $derived(fullTitle(match.audio_book, match.audio_slug));
  let audioMeta = $derived(
    [
      match.audio_book?.author || 'Unknown author',
      match.audio_book?.narrator ? `Narrated by ${match.audio_book.narrator}` : '',
      match.audio_book?.total_duration_ms ? fmtDuration(match.audio_book.total_duration_ms) : '',
    ]
      .filter(Boolean)
      .join(' · ')
  );

  function handleBookClick(e: MouseEvent, slug: string) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenBook(slug);
  }
</script>

<div class="mr-row">
  <div class="mr-head">
    <a
      class="mr-book-link"
      href={`#/books/${encodeURIComponent(match.epub_slug)}`}
      aria-label={`Ebook: ${epubTitle}`}
      onclick={(e) => handleBookClick(e, match.epub_slug)}
    >
      {epubTitle}
    </a>
    <span class="mr-score">{Math.round(match.score * 100)}% match</span>
  </div>
  <p class="mr-meta">
    EPUB · {match.epub_book?.author || 'Unknown author'}
  </p>

  <a
    class="mr-book-link mr-book-link-audio"
    href={`#/books/${encodeURIComponent(match.audio_slug)}`}
    aria-label={`Audiobook: ${audioTitle}`}
    onclick={(e) => handleBookClick(e, match.audio_slug)}
  >
    <span class="mr-audio-icon" aria-hidden="true">
      <Icon name="headphones" size="sm" />
    </span>
    <span>{audioTitle}</span>
  </a>
  <p class="mr-meta">{audioMeta}</p>

  {#if match.reason}
    <p class="mr-reason">{match.reason}</p>
  {/if}

  {#if error}
    <p class="mr-error" role="alert">{error}</p>
  {/if}

  <div class="mr-actions">
    <span class="mr-focus-slot" data-focus-action="match-link">
      <Button
        variant="secondary"
        busy={acceptBusy}
        disabled={otherBusy && !acceptBusy}
        ariaLabel={acceptBusy ? `Linking ${epubTitle}` : `Link and sync ${epubTitle}`}
        onclick={onAccept}
      >
        {acceptBusy ? 'Linking…' : 'Link & sync'}
      </Button>
    </span>
    <span class="mr-focus-slot" data-focus-action="match-dismiss">
      <Button
        variant="ghost"
        busy={dismissBusy}
        disabled={otherBusy && !dismissBusy}
        ariaLabel={
          dismissBusy ? `Dismissing match: ${epubTitle}` : `Dismiss match: ${epubTitle}`
        }
        onclick={onDismiss}
      >
        {dismissBusy ? 'Dismissing…' : 'Dismiss'}
      </Button>
    </span>
  </div>
</div>

<style>
  .mr-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .mr-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .mr-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    min-width: 0;
  }

  .mr-book-link {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    margin: calc(var(--space-2) * -1) 0;
    padding: var(--space-2) 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    overflow-wrap: break-word;
    touch-action: manipulation;
  }

  .mr-book-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .mr-book-link-audio {
    margin-top: 0;
    align-self: flex-start;
  }

  .mr-audio-icon {
    display: inline-flex;
    flex-shrink: 0;
    color: var(--color-ink-secondary);
  }

  .mr-score {
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .mr-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .mr-reason {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .mr-error {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .mr-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-top: var(--space-2);
  }

  .mr-focus-slot {
    display: inline-flex;
  }

  @media (hover: hover) and (pointer: fine) {
    .mr-book-link:hover {
      text-decoration-color: var(--color-ink);
    }
  }
</style>
