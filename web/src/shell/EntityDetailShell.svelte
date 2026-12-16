<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { DetailLoadError } from '../lib/detail';
  import { isBrowserOffline } from '../lib/detailLoader.svelte';
  import type { ShelfDensity } from '../lib/format';
  import { Button, Skeleton, type IconName } from '../lib/ui';
  import DetailState from './DetailState.svelte';
  import ClampedDescription from '../components/ClampedDescription.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;

  interface Props {
    icon: IconName;
    loadingLabel: string;
    notFoundTitle: string;
    notFoundMessage: string;
    errorTitle: string;
    errorFallbackMessage: string;
    backLabel: string;
    heroAriaLabel: string;
    loading: boolean;
    retrying: boolean;
    loadError: DetailLoadError | null;
    hasEntity: boolean;
    density: ShelfDensity;
    title: string;
    eyebrow?: string;
    subtitle?: string;
    factsLine?: string;
    statusLine?: string;
    canShare?: boolean;
    shareIcon?: IconName;
    shareLabel?: string;
    copied?: boolean;
    canManage?: boolean;
    manageIcon?: IconName;
    manageLabel?: string;
    description?: string;
    descExpanded?: boolean;
    descInitialOverflows?: boolean;
    descResetKey?: string;
    hasCover?: boolean;
    hasNextUpSlot?: boolean;
    onBack: () => void;
    onRetry: () => void;
    onShare?: () => void;
    onManage?: () => void;
    onToggleDesc?: (expanded: boolean) => void;
    onDescOverflowChange?: (overflows: boolean) => void;
    cover?: Snippet;
    nextUp?: Snippet;
    aboutExtra?: Snippet;
    children: Snippet;
  }

  let {
    icon,
    loadingLabel,
    notFoundTitle,
    notFoundMessage,
    errorTitle,
    errorFallbackMessage,
    backLabel,
    heroAriaLabel,
    loading,
    retrying,
    loadError,
    hasEntity,
    density,
    title,
    eyebrow = '',
    subtitle = '',
    factsLine = '',
    statusLine = '',
    canShare = false,
    shareIcon = 'share',
    shareLabel = 'Share',
    copied = false,
    canManage = false,
    manageIcon = 'pencil',
    manageLabel = 'Edit',
    description = '',
    descExpanded = $bindable(false),
    descInitialOverflows = false,
    descResetKey,
    hasCover = true,
    hasNextUpSlot = false,
    onBack,
    onRetry,
    onShare,
    onManage,
    onToggleDesc,
    onDescOverflowChange,
    cover,
    nextUp,
    aboutExtra,
    children,
  }: Props = $props();

  let headingEl = $state<HTMLHeadingElement | null>(null);
  let errorStateRef = $state<DetailState | null>(null);

  export function focusHeading() {
    headingEl?.focus({ preventScroll: true });
  }

  export function focusRetry() {
    errorStateRef?.focusRetry();
  }
</script>

{#if loading && !hasEntity && !loadError}
  <div class="detail-page" role="status" aria-busy="true">
    <span class="sr-only">{loadingLabel}</span>
    <section class="detail-hero">
      {#if hasCover}
        <div class={['detail-hero-grid', { 'detail-hero-grid-3row': hasNextUpSlot }]}>
          <div class="detail-cover-slot">
            <Skeleton variant="cover" />
          </div>
          <div class="detail-hero-skeleton">
            <Skeleton variant="line" width="full" size="md" />
            <Skeleton variant="line" width="title" size="sm" />
            <Skeleton variant="line" width="short" size="sm" />
          </div>
        </div>
      {:else}
        <div class="detail-hero-skeleton detail-hero-skeleton-flat">
          <Skeleton variant="line" width="title" size="md" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      {/if}
    </section>

    <section class="detail-section">
      <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
        {#each SKELETON_SLOTS as slot (slot)}
          <div class="skeleton-tile" aria-hidden="true">
            <Skeleton variant="cover" />
            <div class="skeleton-meta">
              <Skeleton variant="line" width="title" size="md" />
              <Skeleton variant="line" width="short" size="sm" />
            </div>
          </div>
        {/each}
      </div>
    </section>
  </div>
{:else if loadError?.kind === 'not-found'}
  <DetailState
    {icon}
    title={notFoundTitle}
    message={notFoundMessage}
    {backLabel}
    {onBack}
  />
{:else if loadError || !hasEntity}
  <DetailState
    bind:this={errorStateRef}
    role="alert"
    icon={isBrowserOffline() ? 'wifi-off' : icon}
    title={errorTitle}
    message={loadError?.message || errorFallbackMessage}
    {backLabel}
    {retrying}
    {onBack}
    {onRetry}
  />
{:else}
  <div class="detail-page">
    <section class="detail-hero" aria-label={heroAriaLabel}>
      {#if hasCover}
        <div class={['detail-hero-grid', { 'detail-hero-grid-3row': hasNextUpSlot }]}>
          {#if cover}
            <div class="detail-cover-slot">
              {@render cover()}
            </div>
          {/if}

          <div class="detail-hero-info">
            {#if eyebrow}
              <p class="detail-eyebrow">{eyebrow}</p>
            {/if}

            <div class="detail-title-row">
              <h1 bind:this={headingEl} tabindex="-1" class="detail-title">{title}</h1>
              {#if canShare || canManage}
                <div class="detail-desktop-action">
                  {#if canShare && onShare}
                    <Button
                      variant="ghost"
                      icon={copied ? 'check' : shareIcon}
                      onclick={onShare}
                    >
                      {copied ? 'Copied' : shareLabel}
                    </Button>
                  {/if}
                  {#if canManage && onManage}
                    <Button variant="ghost" icon={manageIcon} onclick={onManage}>
                      {manageLabel}
                    </Button>
                  {/if}
                </div>
              {/if}
            </div>

            {#if subtitle}
              <p class="detail-subtitle">{subtitle}</p>
            {/if}

            {#if factsLine}
              <p class={['detail-facts', { 'detail-facts-spaced': !subtitle }]}>{factsLine}</p>
            {/if}

            {#if statusLine}
              <p class="detail-status-plain">{statusLine}</p>
            {/if}
          </div>

          {#if nextUp}
            <div class="detail-next-up">
              {@render nextUp()}
            </div>
          {/if}

          {#if description || aboutExtra}
            <div class={['detail-about', { 'detail-about-row3': hasNextUpSlot }]}>
              {#if description}
                <ClampedDescription
                  text={description}
                  lines={3}
                  variant="compact"
                  bind:expanded={descExpanded}
                  initialOverflows={descInitialOverflows}
                  resetKey={descResetKey}
                  onToggle={onToggleDesc}
                  onOverflowChange={onDescOverflowChange}
                />
              {/if}
              {#if aboutExtra}
                {@render aboutExtra()}
              {/if}
            </div>
          {/if}
        </div>
      {:else}
        <div class="detail-title-row">
          <h1 bind:this={headingEl} tabindex="-1" class="detail-title">{title}</h1>
          {#if canShare || canManage}
            <div class="detail-desktop-action">
              {#if canShare && onShare}
                <Button
                  variant="ghost"
                  icon={copied ? 'check' : shareIcon}
                  onclick={onShare}
                >
                  {copied ? 'Copied' : shareLabel}
                </Button>
              {/if}
              {#if canManage && onManage}
                <Button variant="ghost" icon={manageIcon} onclick={onManage}>
                  {manageLabel}
                </Button>
              {/if}
            </div>
          {/if}
        </div>

        {#if factsLine}
          <p class="detail-facts detail-facts-spaced">{factsLine}</p>
        {/if}

        {#if description || aboutExtra}
          <div class="detail-about detail-about-flat">
            {#if description}
              <ClampedDescription
                text={description}
                lines={3}
                variant="compact"
                bind:expanded={descExpanded}
                initialOverflows={descInitialOverflows}
                resetKey={descResetKey}
                onToggle={onToggleDesc}
                onOverflowChange={onDescOverflowChange}
              />
            {/if}
            {#if aboutExtra}
              {@render aboutExtra()}
            {/if}
          </div>
        {/if}
      {/if}
    </section>

    {@render children()}
  </div>
{/if}

<style>
  .detail-page {
    padding-top: var(--space-4);
    padding-bottom: var(--space-10);
  }

  .detail-hero {
    padding-bottom: var(--space-5);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .detail-hero-grid {
    display: grid;
    grid-template-columns: var(--cover-hero-sm) minmax(0, 1fr);
    column-gap: var(--space-4);
    align-items: start;
  }

  .detail-cover-slot {
    grid-column: 1;
    grid-row: 1;
    width: 100%;
  }

  .detail-hero-skeleton {
    grid-column: 2;
    grid-row: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .detail-hero-skeleton-flat {
    grid-column: auto;
    grid-row: auto;
    padding-top: 0;
    max-width: var(--prose-max);
  }

  .detail-hero-info {
    grid-column: 2;
    grid-row: 1;
    min-width: 0;
  }

  .detail-eyebrow {
    margin: 0 0 var(--space-1);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .detail-title-row {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-4);
  }

  .detail-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    text-wrap: balance;
    overflow-wrap: anywhere;
    min-width: 0;
  }

  .detail-title:focus {
    outline: none;
  }

  .detail-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .detail-desktop-action {
    display: none;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
  }

  .detail-subtitle {
    margin: var(--space-2) 0 0;
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-facts {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .detail-facts-spaced {
    margin-top: var(--space-2);
  }

  .detail-status-plain {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-next-up {
    grid-column: 1 / -1;
    grid-row: 2;
    margin-top: var(--space-4);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-3);
  }

  .detail-about {
    grid-column: 1 / -1;
    grid-row: 2;
    margin-top: var(--space-4);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    max-width: var(--prose-max);
  }

  .detail-about-row3 {
    grid-row: 3;
  }

  .detail-about-flat {
    grid-column: auto;
    grid-row: auto;
    margin-top: var(--space-3);
  }

  .detail-page :global(.detail-tabs-wrap) {
    padding-top: var(--space-2);
  }

  .detail-page :global(.detail-section-bar) {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    margin-bottom: var(--space-3);
  }

  .detail-section,
  .detail-page :global(.detail-section) {
    padding-top: var(--space-4);
  }

  .detail-page :global(.detail-section-divider) {
    margin-top: var(--space-8);
    padding-top: var(--space-6);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .detail-page :global(.detail-group-head) {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
    margin-bottom: var(--space-3);
  }

  .detail-page :global(.detail-group-heading) {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-page :global(.detail-group-count) {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .detail-grid,
  .detail-page :global(.detail-grid) {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    column-gap: var(--space-3);
    row-gap: var(--space-5);
  }

  .detail-grid-comfortable,
  .detail-page :global(.detail-grid-comfortable) {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    column-gap: var(--space-4);
    row-gap: var(--space-6);
  }

  .skeleton-tile {
    display: flex;
    flex-direction: column;
  }

  .skeleton-meta {
    margin-top: var(--space-2);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .detail-page :global(.detail-empty) {
    padding: var(--space-6) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .detail-page :global(.detail-empty-copy) {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  @media (min-width: 640px) {
    .detail-hero-grid {
      grid-template-columns: var(--cover-min-w) minmax(0, 1fr);
      grid-template-rows: auto 1fr;
      column-gap: var(--space-6);
    }

    .detail-hero-grid-3row {
      grid-template-rows: auto auto 1fr;
    }

    .detail-cover-slot {
      grid-row: 1 / span 2;
    }

    .detail-hero-grid-3row .detail-cover-slot {
      grid-row: 1 / span 3;
    }

    .detail-next-up,
    .detail-about:not(.detail-about-flat) {
      grid-column: 2;
    }

    .detail-grid,
    .detail-grid-comfortable,
    .detail-page :global(.detail-grid),
    .detail-page :global(.detail-grid-comfortable) {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      column-gap: var(--space-5);
      row-gap: var(--space-7);
    }
  }

  @media (min-width: 960px) {
    .detail-page {
      padding-top: var(--space-8);
    }

    .detail-hero {
      padding-bottom: var(--space-6);
    }

    .detail-title {
      font-size: var(--text-xl);
    }

    .detail-subtitle {
      font-size: var(--text-base);
    }

    .detail-desktop-action {
      display: inline-flex;
    }

    .detail-section,
    .detail-page :global(.detail-section) {
      padding-top: var(--space-6);
    }

    .detail-grid,
    .detail-grid-comfortable,
    .detail-page :global(.detail-grid),
    .detail-page :global(.detail-grid-comfortable) {
      column-gap: var(--space-6);
      row-gap: var(--space-8);
    }
  }
</style>
