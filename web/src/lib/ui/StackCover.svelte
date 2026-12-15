<script lang="ts">
  import Icon from './Icon.svelte';
  import { coverImageAttrs, evictLoadedCover, markCoverLoaded } from '../coverCache';

  interface Props {
    primarySrc?: string | null;
    secondarySrc?: string | null;
    /** Required stack name used for accessible alt text and missing-cover fallback. */
    title: string;
    kind?: 'series' | 'collection';
    decorative?: boolean;
    hoverZoom?: boolean;
    loading?: 'lazy' | 'eager';
    onerrorPrimary?: () => void;
    onerrorSecondary?: () => void;
  }

  let {
    primarySrc,
    secondarySrc,
    title,
    kind = 'series',
    decorative = false,
    hoverZoom = false,
    loading = 'lazy',
    onerrorPrimary,
    onerrorSecondary,
  }: Props = $props();

  let failedPrimary = $state<string | null>(null);
  let failedSecondary = $state<string | null>(null);
  let showPrimary = $derived(Boolean(primarySrc) && failedPrimary !== primarySrc);
  let showSecondary = $derived(Boolean(secondarySrc) && failedSecondary !== secondarySrc);
  let primaryAttrs = $derived(coverImageAttrs(primarySrc, loading));
  let secondaryAttrs = $derived(coverImageAttrs(secondarySrc, loading));
</script>

<div class={['vv-stack-cover', { 'vv-stack-zoom': hoverZoom }]}>
  <span class="vv-stack-plate vv-stack-plate-back" aria-hidden="true"></span>
  <span class="vv-stack-plate vv-stack-plate-mid" aria-hidden="true">
    {#if showSecondary && secondarySrc}
      <img
        class="vv-stack-mid-img"
        src={secondarySrc}
        alt=""
        loading={secondaryAttrs.loading}
        decoding={secondaryAttrs.decoding}
        onload={() => markCoverLoaded(secondarySrc)}
        onerror={() => {
          evictLoadedCover(secondarySrc);
          failedSecondary = secondarySrc;
          onerrorSecondary?.();
        }}
      />
    {/if}
  </span>
  <div class="vv-stack-front">
    {#if showPrimary && primarySrc}
      <img
        class="vv-stack-img"
        src={primarySrc}
        alt={decorative ? '' : title}
        loading={primaryAttrs.loading}
        decoding={primaryAttrs.decoding}
        onload={() => markCoverLoaded(primarySrc)}
        onerror={() => {
          evictLoadedCover(primarySrc);
          failedPrimary = primarySrc;
          onerrorPrimary?.();
        }}
      />
    {:else}
      <div
        class="vv-stack-fallback"
        role={decorative ? undefined : 'img'}
        aria-label={decorative ? undefined : title}
        aria-hidden={decorative ? 'true' : undefined}
      >
        <span class="vv-stack-fallback-icon" aria-hidden="true">
          <Icon name={kind === 'collection' ? 'collections' : 'series'} size="md" />
        </span>
        <span class="vv-stack-fallback-title">{title}</span>
      </div>
    {/if}
  </div>
</div>

<style>
  /* Exact 2:3 footprint matching sibling Cover tiles, with two flat stepped book edges above. */
  .vv-stack-cover {
    position: relative;
    width: 100%;
    aspect-ratio: 2 / 3;
    flex-shrink: 0;
  }

  .vv-stack-plate {
    position: absolute;
    border-radius: var(--radius-sm) var(--radius-sm) 0 0;
    background: var(--color-surface-subtle);
    border-bottom: 0;
    overflow: hidden;
    pointer-events: none;
    transition: transform var(--duration-ui) var(--ease-out);
  }

  .vv-stack-plate-back {
    top: 0;
    left: var(--space-4);
    right: var(--space-4);
    height: var(--space-3);
    border: var(--border-hairline) solid var(--color-line);
    border-bottom: 0;
  }

  .vv-stack-plate-mid {
    top: var(--space-1);
    left: var(--space-2);
    right: var(--space-2);
    height: var(--space-4);
    border: var(--border-hairline) solid var(--color-line-strong);
    border-bottom: 0;
  }

  .vv-stack-mid-img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    opacity: var(--opacity-disabled);
  }

  .vv-stack-front {
    position: absolute;
    inset: var(--space-2) 0 0 0;
    border-radius: var(--radius-sm);
    overflow: hidden;
    background: var(--color-surface-subtle);
    border: var(--border-hairline) solid var(--color-line-cover);
  }

  .vv-stack-img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    transition: transform var(--duration-ui) var(--ease-out);
  }

  .vv-stack-fallback {
    width: 100%;
    height: 100%;
    padding: var(--space-2);
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    gap: var(--space-1);
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    text-align: left;
  }

  .vv-stack-fallback-icon {
    color: var(--color-ink-tertiary);
    margin-bottom: auto;
    display: inline-flex;
  }

  .vv-stack-fallback-title {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 3;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-stack-zoom:hover .vv-stack-img {
      transform: scale(var(--hover-cover-scale));
    }

    .vv-stack-zoom:hover .vv-stack-plate-back {
      transform: translateY(calc(var(--border-indicator) * -1));
    }

    .vv-stack-zoom:hover .vv-stack-plate-mid {
      transform: translateY(calc(var(--border-hairline) * -1));
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-stack-plate,
    .vv-stack-img,
    .vv-stack-zoom:hover .vv-stack-img,
    .vv-stack-zoom:hover .vv-stack-plate-back,
    .vv-stack-zoom:hover .vv-stack-plate-mid {
      transition-duration: 0.01ms;
      transform: none;
    }
  }
</style>
