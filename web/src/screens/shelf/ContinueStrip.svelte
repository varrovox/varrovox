<script lang="ts">
  import type { BookSummary } from '../../lib/api';
  import { displayBookTitle } from '../../lib/shelf';
  import { Button, Cover, ProgressBar } from '../../lib/ui';

  interface Props {
    book: BookSummary;
    coverSrc: string | null;
    onOpenBook: (slug: string) => void;
    onResumeBook: (slug: string) => void;
    onCoverError: (slug: string) => void;
  }

  let { book, coverSrc, onOpenBook, onResumeBook, onCoverError }: Props = $props();

  let href = $derived(`#/books/${encodeURIComponent(book.slug)}`);
  let mainTitle = $derived(displayBookTitle(book.title, book.subtitle, book.series));
  let progress = $derived(book.progress);
  let pct = $derived(Math.max(0, Math.min(100, Math.round(progress?.percent ?? 0))));

  let compactPosLine = $derived.by(() => {
    const chIdx = progress?.chapter_index || 0;
    if (chIdx > 0 && book.chapter_count > 0) {
      return `Ch ${chIdx} of ${book.chapter_count} · ${pct}%`;
    }
    if (chIdx > 0) {
      return `Ch ${chIdx} · ${pct}%`;
    }
    return `${pct}% complete`;
  });

  let fullPosLine = $derived.by(() => {
    const parts: string[] = [];
    const chIdx = progress?.chapter_index || 0;
    const chTitle = (progress?.chapter_title || '').trim();
    if (chIdx > 0 && chTitle) {
      parts.push(`Ch ${chIdx} · ${chTitle}`);
    } else if (chIdx > 0 && book.chapter_count > 0) {
      parts.push(`Ch ${chIdx} of ${book.chapter_count}`);
    } else if (chIdx > 0) {
      parts.push(`Ch ${chIdx}`);
    } else if (chTitle) {
      parts.push(chTitle);
    }
    parts.push(`${pct}%`);
    return parts.join(' · ');
  });

  function handleOpen(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenBook(book.slug);
  }
</script>

<section class="continue-block" aria-label="Continue reading">
  <div class="continue-row">
    <a {href} class="continue-book-link" onclick={handleOpen}>
      <Cover
        src={coverSrc}
        title={mainTitle}
        author={book.author}
        size="continue"
        decorative
        loading="eager"
        onerror={() => onCoverError(book.slug)}
      />

      <span class="continue-meta">
        <span class="continue-title">{mainTitle}</span>
        <span class="continue-pos continue-pos-compact">{compactPosLine}</span>
        <span class="continue-pos continue-pos-full">{fullPosLine}</span>
        <span class="continue-progress">
          <ProgressBar value={pct} label={`Narrator progress in ${mainTitle}: ${pct}%`} />
        </span>
      </span>
    </a>

    <div class="continue-action">
      <Button variant="primary" icon="play" onclick={() => onResumeBook(book.slug)}>
        Continue
      </Button>
    </div>
  </div>
</section>

<style>
  .continue-block {
    padding: var(--space-1) 0 var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .continue-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
  }

  .continue-book-link {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    flex: 1;
    min-width: 0;
    padding: 0;
    color: inherit;
    text-decoration: none;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .continue-book-link:active {
    opacity: var(--opacity-press);
  }

  .continue-book-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .continue-meta {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .continue-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .continue-pos {
    margin: var(--space-1) 0 var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .continue-pos-compact {
    display: block;
  }

  .continue-pos-full {
    display: none;
  }

  .continue-progress {
    display: block;
    max-width: var(--sidebar-width);
  }

  .continue-action {
    flex-shrink: 0;
  }

  @media (min-width: 640px) {
    .continue-pos-compact {
      display: none;
    }

    .continue-pos-full {
      display: block;
    }
  }

  @media (min-width: 960px) {
    .continue-block {
      padding: var(--space-5) 0;
    }

    .continue-row {
      gap: var(--space-5);
    }

    .continue-book-link {
      gap: var(--space-4);
    }

    .continue-title {
      font-size: var(--text-md);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .continue-book-link:hover .continue-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .continue-book-link {
      transition-duration: 0.01ms;
    }
  }
</style>
