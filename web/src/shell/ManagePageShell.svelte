<script lang="ts">
  import { tick, type Snippet } from 'svelte';
  import { parseRouteHash } from '../lib/readerSync';
  import { getRouteSignals } from '../lib/routeSignals';
  import { routeEntityKey } from '../lib/routeTitle';
  import { Icon, Skeleton } from '../lib/ui';
  import type { IconName } from '../lib/ui/icons';
  import DetailState from '../screens/detail/DetailState.svelte';

  interface Props {
    title: string;
    backLabel: string;
    offlineMessage: string;
    loadingLabel: string;
    notFoundTitle: string;
    notFoundMessage: string;
    notFoundBackLabel: string;
    notFoundIcon?: IconName;
    errorTitle: string;
    errorBackLabel?: string;
    isOffline?: boolean;
    loading?: boolean;
    hasData?: boolean;
    notFound?: boolean;
    loadError?: string;
    hasBottomBar?: boolean;
    itemHref?: string;
    itemTitle?: string;
    itemSubtitle?: string;
    itemMeta?: string;
    onBack: () => void;
    onNotFoundBack?: () => void;
    onRetry: () => void;
    onOpenItem?: () => void;
    itemMedia?: Snippet;
    children?: Snippet;
  }

  let {
    title,
    backLabel,
    offlineMessage,
    loadingLabel,
    notFoundTitle,
    notFoundMessage,
    notFoundBackLabel,
    notFoundIcon = 'library',
    errorTitle,
    errorBackLabel,
    isOffline = false,
    loading = false,
    hasData = false,
    notFound = false,
    loadError = '',
    hasBottomBar = false,
    itemHref = '',
    itemTitle = '',
    itemSubtitle = '',
    itemMeta = '',
    onBack,
    onNotFoundBack,
    onRetry,
    onOpenItem,
    itemMedia,
    children,
  }: Props = $props();

  let pageEl = $state<HTMLDivElement | null>(null);
  let headingEl = $state<HTMLHeadingElement | null>(null);
  const routeSignals = getRouteSignals();

  $effect(() => {
    const ready = (isOffline && !loadError) || notFound || (Boolean(loadError) && !hasData) || hasData;
    if (!ready) return;
    void tick().then(() => routeSignals?.reportReady());
  });

  $effect(() => {
    if (!hasData || !itemHref || !itemTitle.trim()) return;
    const key = routeEntityKey(parseRouteHash(itemHref));
    if (key) {
      routeSignals?.reportTitle(key, itemTitle.trim());
    }
  });

  export function focusHeading() {
    headingEl?.focus({ preventScroll: true });
  }

  export function getPageEl(): HTMLDivElement | null {
    return pageEl;
  }

  function handleItemClick(e: MouseEvent) {
    if (!onOpenItem) return;
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenItem();
  }
</script>

<div class={['mp-page', { 'mp-page-bar': hasBottomBar }]} bind:this={pageEl}>
  <div class="mp-desktop-back-row">
    <button type="button" class="mp-desktop-back" onclick={onBack}>
      <Icon name="arrow-left" size="sm" />
      <span>{backLabel}</span>
    </button>
  </div>

  {#if isOffline && !loadError}
    <header class="mp-head">
      <h1 class="mp-title" tabindex="-1" bind:this={headingEl}>{title}</h1>
    </header>
    <p class="mp-offline">{offlineMessage}</p>
  {:else if loading && !hasData && !loadError}
    <div class="mp-loading" role="status" aria-busy="true">
      <span class="mp-sr-only">{loadingLabel}</span>
      <Skeleton variant="line" width="title" size="md" />
      <div class="mp-sk-item">
        <div class="mp-sk-thumb">
          <Skeleton variant="cover" />
        </div>
        <div class="mp-sk-lines">
          <Skeleton variant="line" width="title" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
      <div class="mp-sk-fields">
        <Skeleton variant="line" width="full" size="md" />
        <Skeleton variant="line" width="full" size="md" />
        <Skeleton variant="line" width="title" size="md" />
      </div>
    </div>
  {:else if notFound}
    <DetailState
      icon={notFoundIcon}
      title={notFoundTitle}
      message={notFoundMessage}
      backLabel={notFoundBackLabel}
      onBack={onNotFoundBack ?? onBack}
    />
  {:else if loadError && !hasData}
    <DetailState
      icon="server"
      role="alert"
      title={errorTitle}
      message={loadError}
      backLabel={errorBackLabel ?? `Back to ${backLabel}`}
      retrying={loading}
      {onBack}
      {onRetry}
    />
  {:else if hasData}
    <header class="mp-head">
      <h1 class="mp-title" tabindex="-1" bind:this={headingEl}>{title}</h1>
      {#if itemTitle && itemHref}
        <a class="mp-item-row" href={itemHref} onclick={handleItemClick}>
          {#if itemMedia}
            {@render itemMedia()}
          {/if}
          <span class="mp-item-copy">
            <span class="mp-item-title">{itemTitle}</span>
            {#if itemSubtitle}
              <span class="mp-item-sub">{itemSubtitle}</span>
            {/if}
            {#if itemMeta}
              <span class="mp-item-meta">{itemMeta}</span>
            {/if}
          </span>
        </a>
      {/if}
    </header>

    {#if children}
      {@render children()}
    {/if}
  {/if}
</div>

<style>
  .mp-page {
    max-width: var(--prose-max);
    padding: var(--space-4) 0 var(--space-10);
    display: flex;
    flex-direction: column;
  }

  .mp-page-bar {
    padding-bottom: calc(var(--space-14) + var(--space-14));
  }

  .mp-page :global(input),
  .mp-page :global(select),
  .mp-page :global(textarea),
  .mp-page :global(button),
  .mp-page :global(a) {
    scroll-margin-bottom: calc(var(--tabbar-height) + var(--space-14) + var(--space-8));
  }

  .mp-desktop-back-row {
    display: none;
  }

  .mp-desktop-back {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    margin-left: calc(var(--space-2) * -1);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out);
  }

  .mp-desktop-back:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .mp-head {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    padding-bottom: var(--space-5);
  }

  .mp-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .mp-item-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-1) 0;
    color: var(--color-ink);
    text-decoration: none;
    border-radius: var(--radius-sm);
    touch-action: manipulation;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .mp-item-row:active {
    opacity: var(--opacity-press);
  }

  .mp-item-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .mp-item-copy {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .mp-item-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .mp-item-sub {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .mp-item-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .mp-offline {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .mp-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
    padding: var(--space-2) 0;
  }

  .mp-sr-only {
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

  .mp-sk-item {
    display: flex;
    align-items: center;
    gap: var(--space-3);
  }

  .mp-sk-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .mp-sk-lines {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .mp-sk-fields {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  @media (min-width: 960px) {
    .mp-page {
      padding-top: var(--space-6);
    }

    .mp-page :global(input),
    .mp-page :global(select),
    .mp-page :global(textarea),
    .mp-page :global(button),
    .mp-page :global(a) {
      scroll-margin-bottom: calc(var(--space-14) + var(--space-8));
    }

    .mp-desktop-back-row {
      display: flex;
      margin-bottom: var(--space-2);
    }

    .mp-title {
      font-size: var(--text-xl);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .mp-desktop-back:hover {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }

    .mp-item-row:hover .mp-item-title {
      text-decoration: underline;
      text-decoration-color: var(--color-line-strong);
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .mp-desktop-back,
    .mp-item-row {
      transition-duration: 0.01ms;
    }
  }
</style>
