<script module lang="ts">
  import type { IconName } from '../lib/ui';
  import { handleNavLink, navPathname, type AppRoute, type ShelfTab } from '../lib/router';

  export interface NavSection {
    id: ShelfTab;
    label: string;
    href: string;
    path: string;
    icon: IconName;
  }

  export const NAV_SECTIONS: readonly NavSection[] = [
    { id: 'library', label: 'Library', href: '#/', path: '/', icon: 'library' },
    { id: 'series', label: 'Series', href: '#/series', path: '/series', icon: 'series' },
    { id: 'authors', label: 'Authors', href: '#/authors', path: '/authors', icon: 'authors' },
    { id: 'collections', label: 'Collections', href: '#/collections', path: '/collections', icon: 'collections' },
  ] as const;

  /**
   * Resolve which primary section owns aria-current="page".
   * Shelf -> its tab; series/author/collection detail -> its section;
   * book page -> the section it was opened from (lastBookReturnPath), Library by default;
   * admin routes -> null (Admin link owns aria-current="page" on desktop).
   */
  export function resolveActiveSection(route: AppRoute, lastBookReturnPath: string): ShelfTab | null {
    if (route.name === 'shelf') return route.tab;
    if (route.name === 'series') return 'series';
    if (route.name === 'author') return 'authors';
    if (route.name === 'collection') return 'collections';
    if (route.name === 'book') {
      const p = navPathname(lastBookReturnPath);
      if (p === '/admin' || p.startsWith('/admin/')) return null;
      if (p === '/series' || p.startsWith('/series/')) return 'series';
      if (p === '/authors' || p.startsWith('/authors/')) return 'authors';
      if (p === '/collections' || p.startsWith('/collections/')) return 'collections';
      return 'library';
    }
    return null;
  }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import BrandMark from '../components/BrandMark.svelte';
  import { Icon } from '../lib/ui';
  import StatusIndicators from './StatusIndicators.svelte';

  interface Props {
    activeSection: ShelfTab | null;
    isAdmin: boolean;
    isAdminRoute?: boolean;
    isDesktop?: boolean;
    authExpired?: boolean;
    manageOpen: boolean;
    failedJobs: number;
    pendingRequests: number;
    pendingMatches: number;
    unresolvedFlags?: number;
    showOfflineStatus: boolean;
    isOffline: boolean;
    hasActiveDownload: boolean;
    savingCompleted?: number;
    savingTotal?: number;
    hasActiveJob: boolean;
    activeJobLabel?: string;
    activeJobPct?: number;
    onNavigate: (path: string) => void;
    onOpenOffline: () => void;
    onOpenJobs: () => void;
    onOpenManage: () => void;
    leading?: Snippet;
    trailing?: Snippet;
  }

  let {
    activeSection,
    isAdmin,
    isAdminRoute = false,
    isDesktop = false,
    authExpired = false,
    manageOpen,
    failedJobs,
    pendingRequests,
    pendingMatches,
    unresolvedFlags = 0,
    showOfflineStatus,
    isOffline,
    hasActiveDownload,
    savingCompleted = 0,
    savingTotal = 0,
    hasActiveJob,
    activeJobLabel = '',
    activeJobPct = 0,
    onNavigate,
    onOpenOffline,
    onOpenJobs,
    onOpenManage,
    leading,
    trailing,
  }: Props = $props();

  const uid = $props.id();
  const attentionDescId = `${uid}-attention`;

  let showDesktopAdmin = $derived(isAdmin && !isOffline && !authExpired);

  let attentionKind = $derived<'danger' | 'neutral' | null>(
    !isAdmin || isOffline || authExpired
      ? null
      : failedJobs > 0
        ? 'danger'
        : pendingRequests > 0 || pendingMatches > 0 || unresolvedFlags > 0
          ? 'neutral'
          : null
  );

  let attentionDescription = $derived.by(() => {
    if (!isAdmin || isOffline || authExpired) return '';
    const parts: string[] = [];
    if (failedJobs > 0) {
      parts.push(`${failedJobs} failed job${failedJobs === 1 ? '' : 's'}`);
    }
    if (pendingRequests > 0) {
      parts.push(`${pendingRequests} pending request${pendingRequests === 1 ? '' : 's'}`);
    }
    if (pendingMatches > 0) {
      parts.push(`${pendingMatches} metadata match${pendingMatches === 1 ? '' : 'es'}`);
    }
    if (unresolvedFlags > 0) {
      parts.push(`${unresolvedFlags} pronunciation flag${unresolvedFlags === 1 ? '' : 's'}`);
    }
    return parts.join(', ');
  });
</script>

<header class="qs-topbar">
  <div class="qs-topbar-inner">
    <div class="qs-topbar-left">
      {#if leading}
        {@render leading()}
      {:else}
        <button
          type="button"
          class="qs-brand"
          aria-label="Varrovox library"
          onclick={() => onNavigate('/')}
        >
          <span class="qs-brand-mark">
            <BrandMark size={22} />
          </span>
          <span class="qs-brand-name">Varrovox</span>
        </button>
      {/if}

      <nav class="qs-desktop-nav" aria-label="Primary">
        {#each NAV_SECTIONS as section (section.id)}
          <a
            href={section.href}
            class="qs-nav-link"
            aria-current={activeSection === section.id ? 'page' : undefined}
            onclick={(e) => handleNavLink(e, () => onNavigate(section.path))}
          >
            {section.label}
          </a>
        {/each}
      </nav>
    </div>

    <div class="qs-topbar-right">
      <StatusIndicators
        {showOfflineStatus}
        {isOffline}
        {hasActiveDownload}
        {savingCompleted}
        {savingTotal}
        {hasActiveJob}
        {activeJobLabel}
        {activeJobPct}
        {onOpenOffline}
        {onOpenJobs}
      />

      {#if trailing}
        {@render trailing()}
      {:else}
        {#if showDesktopAdmin}
          <a
            href="#/admin"
            class="qs-admin-link"
            aria-current={isAdminRoute ? 'page' : undefined}
            aria-describedby={isDesktop && attentionDescription ? attentionDescId : undefined}
            onclick={(e) => handleNavLink(e, () => onNavigate('/admin'))}
          >
            <span class="qs-manage-icon">
              <Icon name="sliders" size="md" />
              {#if attentionKind === 'danger'}
                <span class="qs-attention-dot qs-attention-danger" aria-hidden="true"></span>
              {:else if attentionKind === 'neutral'}
                <span class="qs-attention-dot qs-attention-neutral" aria-hidden="true"></span>
              {/if}
            </span>
            <span>Admin</span>
          </a>
        {/if}

        <button
          type="button"
          class={['qs-manage-btn', { 'qs-manage-btn-split': showDesktopAdmin }]}
          aria-haspopup="dialog"
          aria-expanded={manageOpen}
          aria-describedby={!isDesktop && attentionDescription ? attentionDescId : undefined}
          onclick={onOpenManage}
        >
          {#if showDesktopAdmin}
            <span class="qs-manage-icon qs-mobile-only">
              <Icon name="sliders" size="md" />
              {#if attentionKind === 'danger'}
                <span class="qs-attention-dot qs-attention-danger" aria-hidden="true"></span>
              {:else if attentionKind === 'neutral'}
                <span class="qs-attention-dot qs-attention-neutral" aria-hidden="true"></span>
              {/if}
            </span>
            <span class="qs-mobile-only">Manage</span>
            <span class="qs-manage-icon qs-desktop-only">
              <Icon name="more" size="md" />
            </span>
            <span class="qs-desktop-only">More</span>
          {:else}
            <span class="qs-manage-icon">
              <Icon name={isAdmin ? 'sliders' : 'more'} size="md" />
            </span>
            <span>{isAdmin ? 'Manage' : 'More'}</span>
          {/if}
        </button>

        {#if attentionDescription}
          <span id={attentionDescId} class="sr-only">{attentionDescription}</span>
        {/if}
      {/if}
    </div>
  </div>
</header>

<style>
  .qs-topbar {
    position: fixed;
    top: 0;
    left: 0;
    right: 0;
    z-index: var(--z-chrome);
    height: calc(var(--topbar-height) + var(--border-hairline) + var(--safe-top));
    padding-top: var(--safe-top);
    padding-left: env(safe-area-inset-left, 0px);
    padding-right: env(safe-area-inset-right, 0px);
    background: var(--color-bg);
    border-bottom: var(--border-hairline) solid var(--color-line);
    color: var(--color-ink);
  }

  .qs-topbar-inner {
    max-width: var(--container-max);
    margin: 0 auto;
    height: var(--topbar-height);
    padding: 0 var(--space-4);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .qs-topbar-left {
    display: flex;
    align-items: center;
    gap: var(--space-6);
    min-width: 0;
    height: 100%;
  }

  .qs-brand {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .qs-brand:active {
    opacity: var(--opacity-press);
  }

  .qs-brand:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .qs-brand-mark {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .qs-brand-name {
    white-space: nowrap;
  }

  .qs-desktop-nav {
    display: none;
    align-items: center;
    gap: var(--space-1);
    height: 100%;
  }

  .qs-nav-link {
    position: relative;
    display: inline-flex;
    align-items: center;
    height: 100%;
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    text-decoration: none;
    white-space: nowrap;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .qs-nav-link[aria-current='page'] {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  /* Inside-bar marker: sits strictly inside the top bar above the bottom hairline. */
  .qs-nav-link[aria-current='page']::after {
    content: '';
    position: absolute;
    left: var(--space-3);
    right: var(--space-3);
    bottom: 0;
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .qs-nav-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  .qs-topbar-right {
    display: flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    height: 100%;
  }

  .qs-admin-link {
    --icon-cutout: var(--color-bg);
    position: relative;
    display: none;
    align-items: center;
    gap: var(--space-2);
    height: 100%;
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    text-decoration: none;
    white-space: nowrap;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .qs-admin-link[aria-current='page'] {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .qs-admin-link[aria-current='page']::after {
    content: '';
    position: absolute;
    left: var(--space-3);
    right: var(--space-3);
    bottom: 0;
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .qs-admin-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  .qs-manage-btn {
    --icon-cutout: var(--color-bg);
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    margin-right: calc(var(--space-2) * -1);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .qs-manage-btn:active {
    --icon-cutout: var(--color-surface-subtle);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    transform: scale(var(--press-scale));
  }

  .qs-manage-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .qs-manage-icon {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .qs-desktop-only {
    display: none;
  }

  .qs-attention-dot {
    position: absolute;
    top: calc(var(--space-1) * -1);
    right: calc(var(--space-1) * -1);
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    border: var(--border-indicator) solid var(--color-bg);
  }

  .qs-attention-danger {
    background: var(--color-danger);
  }

  .qs-attention-neutral {
    background: var(--color-ink);
  }

  @media (min-width: 640px) {
    .qs-topbar-inner {
      padding: 0 var(--space-6);
      gap: var(--space-4);
    }

    .qs-topbar-right {
      gap: var(--space-2);
    }
  }

  @media (min-width: 960px) {
    .qs-topbar-inner {
      padding: 0 var(--space-8);
    }

    .qs-desktop-nav {
      display: flex;
    }

    .qs-admin-link {
      display: inline-flex;
    }

    .qs-mobile-only {
      display: none;
    }

    .qs-desktop-only {
      display: inline-flex;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-nav-link:hover,
    .qs-admin-link:hover {
      color: var(--color-ink);
    }

    .qs-manage-btn:hover {
      --icon-cutout: var(--color-surface-subtle);
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qs-brand,
    .qs-nav-link,
    .qs-admin-link,
    .qs-manage-btn {
      transition-duration: 0.01ms;
    }

    .qs-manage-btn:active {
      transform: none;
    }
  }
</style>
