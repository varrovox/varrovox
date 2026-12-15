<script lang="ts">
  import Icon from './Icon.svelte';
  import { coverImageAttrs, evictLoadedCover, markCoverLoaded } from '../coverCache';

  interface Props {
    src?: string | null;
    /** Required book title used for accessible alt text and missing-cover fallback. */
    title: string;
    author?: string;
    size?: 'fluid' | 'continue' | 'hero' | 'thumb';
    decorative?: boolean;
    hoverZoom?: boolean;
    loading?: 'lazy' | 'eager';
    onerror?: () => void;
  }

  let {
    src,
    title,
    author,
    size = 'fluid',
    decorative = false,
    hoverZoom = false,
    loading = 'lazy',
    onerror,
  }: Props = $props();

  let failedSrc = $state<string | null>(null);
  let showImage = $derived(Boolean(src) && failedSrc !== src);
  let imgAttrs = $derived(coverImageAttrs(src, loading));
</script>

<div class={['vv-cover', `vv-cover-${size}`, { 'vv-cover-zoom': hoverZoom }]}>
  {#if showImage && src}
    <img
      class="vv-cover-img"
      {src}
      alt={decorative ? '' : title}
      loading={imgAttrs.loading}
      decoding={imgAttrs.decoding}
      onload={() => markCoverLoaded(src)}
      onerror={() => {
        evictLoadedCover(src);
        failedSrc = src;
        onerror?.();
      }}
    />
  {:else}
    <div
      class="vv-cover-fallback"
      role={decorative ? undefined : 'img'}
      aria-label={decorative ? undefined : title}
      aria-hidden={decorative ? 'true' : undefined}
    >
      <span class="vv-cover-fallback-icon" aria-hidden="true">
        <Icon name="library" size={size === 'thumb' ? 'sm' : 'md'} />
      </span>
      <span class="vv-cover-fallback-title">{title}</span>
      {#if author}
        <span class="vv-cover-fallback-author">{author}</span>
      {/if}
    </div>
  {/if}
</div>

<style>
  .vv-cover {
    aspect-ratio: 2 / 3;
    border-radius: var(--radius-sm);
    overflow: hidden;
    background: var(--color-surface-subtle);
    border: var(--border-hairline) solid var(--color-line-cover);
    flex-shrink: 0;
  }

  .vv-cover-fluid {
    width: 100%;
  }

  .vv-cover-thumb {
    width: var(--cover-thumb);
  }

  .vv-cover-continue {
    width: var(--cover-continue-sm);
  }

  .vv-cover-hero {
    width: var(--cover-hero-sm);
  }

  .vv-cover-img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    transition: transform var(--duration-ui) var(--ease-out);
  }

  .vv-cover-fallback {
    width: 100%;
    height: 100%;
    padding: var(--space-3);
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    gap: var(--space-1);
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    text-align: left;
  }

  .vv-cover-continue .vv-cover-fallback,
  .vv-cover-thumb .vv-cover-fallback {
    padding: var(--space-2);
    align-items: center;
    justify-content: center;
  }

  .vv-cover-continue .vv-cover-fallback-title,
  .vv-cover-continue .vv-cover-fallback-author,
  .vv-cover-thumb .vv-cover-fallback-title,
  .vv-cover-thumb .vv-cover-fallback-author {
    display: none;
  }

  .vv-cover-fallback-icon {
    color: var(--color-ink-tertiary);
    margin-bottom: auto;
    display: inline-flex;
  }

  .vv-cover-continue .vv-cover-fallback-icon,
  .vv-cover-thumb .vv-cover-fallback-icon {
    margin-bottom: 0;
  }

  .vv-cover-fallback-title {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 3;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .vv-cover-fallback-author {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  @media (min-width: 640px) {
    .vv-cover-continue {
      width: var(--cover-continue-lg);
    }
  }

  @media (min-width: 960px) {
    .vv-cover-hero {
      width: var(--cover-hero-lg);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-cover-zoom:hover .vv-cover-img {
      transform: scale(var(--hover-cover-scale));
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-cover-img,
    .vv-cover-zoom:hover .vv-cover-img {
      transition-duration: 0.01ms;
      transform: none;
    }
  }
</style>
