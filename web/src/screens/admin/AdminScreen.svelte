<script lang="ts">
  import { onMount, tick } from 'svelte';
  import type {
    ActiveImportState,
    BookSummary,
    ClearableJobStatus,
    JobRow,
    RemoteWorkerInfo,
    SeriesSummary,
    ServerMeta,
  } from '../../lib/api';
  import { handleNavLink, type AdminTab } from '../../lib/router';
  import { getRouteSignals } from '../../lib/routeSignals';
  import { Button, Icon, Tabs, type IconName, type TabItem } from '../../lib/ui';
  import AdminOverview from './AdminOverview.svelte';
  import AdminPeople from './AdminPeople.svelte';
  import AdminLibraries, { type ScanProgressEvent } from './AdminLibraries.svelte';
  import AdminOrganize from './AdminOrganize.svelte';
  import AdminJobs from './AdminJobs.svelte';
  import AdminSystem from './AdminSystem.svelte';

  interface Props {
    tab: AdminTab;
    isOffline: boolean;
    authExpired: boolean;
    meta: ServerMeta | null;
    jobs: JobRow[];
    books: BookSummary[];
    seriesList: SeriesSummary[];
    currentUserId: string;
    failedJobsCount: number;
    activeJobsCount: number;
    activeEnrichJob: JobRow | null;
    pendingRequests: number;
    pendingMatches: number;
    unresolvedFlags: number;
    remoteWorkers: readonly RemoteWorkerInfo[];
    rescanning: boolean;
    activeGutenbergImports: Record<number, ActiveImportState>;
    activeRequestImports: Record<string, ActiveImportState>;
    onSwitchTab: (tab: AdminTab) => void;
    onSelectTab: (tab: AdminTab) => void;
    onNavigate: (path: string) => void;
    onOpenAddBook: () => void;
    onRescan: () => void;
    onReconnect: () => void;
    onImportGutenberg: (req: {
      gutenberg_id: number;
      title?: string;
      author?: string;
      request_id?: string;
    }) => Promise<boolean>;
    onJobCreated: (job: JobRow) => void;
    onJobRemoved: (id: string) => void;
    onJobsCleared: (statuses: readonly ClearableJobStatus[]) => void;
    onQueuedCancelled: () => void;
    onMatchesChanged: (count: number) => void;
    onRequestsCountChange: (count: number) => void;
    onFlagsCountChange: (count: number) => void;
    onLibraryChanged: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    tab,
    isOffline,
    authExpired,
    meta,
    jobs,
    books,
    seriesList,
    currentUserId,
    failedJobsCount,
    activeJobsCount,
    activeEnrichJob,
    pendingRequests,
    pendingMatches,
    unresolvedFlags,
    remoteWorkers,
    rescanning,
    activeGutenbergImports,
    activeRequestImports,
    onSwitchTab,
    onSelectTab,
    onNavigate,
    onOpenAddBook,
    onRescan,
    onReconnect,
    onImportGutenberg,
    onJobCreated,
    onJobRemoved,
    onJobsCleared,
    onQueuedCancelled,
    onMatchesChanged,
    onRequestsCountChange,
    onFlagsCountChange,
    onLibraryChanged,
    onNotify,
  }: Props = $props();

  interface AdminSectionMeta {
    id: AdminTab;
    label: string;
    icon: IconName;
    href: string;
  }

  const SECTIONS: readonly AdminSectionMeta[] = [
    { id: 'overview', label: 'Overview', icon: 'gauge', href: '#/admin' },
    { id: 'people', label: 'People', icon: 'authors', href: '#/admin/people' },
    { id: 'libraries', label: 'Libraries', icon: 'folder', href: '#/admin/libraries' },
    { id: 'organize', label: 'Organize', icon: 'organize', href: '#/admin/organize' },
    { id: 'jobs', label: 'Jobs', icon: 'activity', href: '#/admin/jobs' },
    { id: 'system', label: 'System', icon: 'server', href: '#/admin/system' },
  ];

  let overviewRef = $state<AdminOverview | null>(null);
  let peopleRef = $state<AdminPeople | null>(null);
  let librariesRef = $state<AdminLibraries | null>(null);
  let organizeRef = $state<AdminOrganize | null>(null);

  const routeSignals = getRouteSignals();

  onMount(() => {
    void tick().then(() => routeSignals?.reportReady());
  });

  function badgeFor(id: AdminTab): { count: number; danger: boolean } | null {
    if (id === 'overview' && unresolvedFlags > 0) {
      return { count: unresolvedFlags, danger: false };
    }
    if (id === 'people' && pendingRequests > 0) {
      return { count: pendingRequests, danger: false };
    }
    if (id === 'libraries' && pendingMatches > 0) {
      return { count: pendingMatches, danger: false };
    }
    if (id === 'jobs') {
      if (failedJobsCount > 0) return { count: failedJobsCount, danger: true };
      if (activeJobsCount > 0) return { count: activeJobsCount, danger: false };
    }
    return null;
  }

  let mobileTabItems = $derived<TabItem[]>(
    SECTIONS.map((s) => {
      const b = badgeFor(s.id);
      return {
        id: s.id,
        label: s.label,
        count: b ? b.count : undefined,
        danger: b?.danger || undefined,
      };
    })
  );

  let currentTitle = $derived(SECTIONS.find((s) => s.id === tab)?.label ?? 'Admin');

  export function reloadOverview(silent = true) {
    void overviewRef?.reload(silent);
  }

  export function reloadPeople(silent = true) {
    void peopleRef?.reload(silent);
  }

  export function reloadLibraries(silent = true) {
    void librariesRef?.reload(silent);
  }

  export function reloadOrganize(silent = true) {
    void organizeRef?.reload(silent);
  }

  export function handleScanProgress(ev: ScanProgressEvent) {
    librariesRef?.handleScanProgress(ev);
  }
</script>

<div class="adm-page">
  <header class="adm-header">
    <div class="adm-header-copy">
      <h1 class="adm-title" tabindex="-1">Admin</h1>
      <span class="adm-section-crumb" aria-hidden="true">{currentTitle}</span>
    </div>
    {#if !isOffline && !authExpired}
      <div class="adm-header-actions">
        <Button variant="primary" icon="plus" onclick={onOpenAddBook}>Add book</Button>
      </div>
    {/if}
  </header>

  {#if isOffline}
    <div class="adm-offline">
      <p class="adm-offline-copy">
        Admin tools require a connection to your Varrovox server. Reconnect to view activity, manage people, or update libraries.
      </p>
      <Button variant="secondary" onclick={onReconnect}>Reconnect</Button>
    </div>
  {:else if authExpired}
    <div class="adm-offline">
      <p class="adm-offline-copy">Your session has expired. Reload to sign back in.</p>
      <Button variant="primary" onclick={() => window.location.reload()}>Reload to sign in</Button>
    </div>
  {:else}
    <div class="adm-mobile-tabs">
      <Tabs
        items={mobileTabItems}
        value={tab}
        label="Admin sections"
        idPrefix="adm"
        onchange={(id) => onSwitchTab(id as AdminTab)}
      />
    </div>

    <div class="adm-layout">
      <nav class="adm-rail" aria-label="Admin sections">
        {#each SECTIONS as section (section.id)}
          {@const active = tab === section.id}
          {@const badge = badgeFor(section.id)}
          <a
            href={section.href}
            class={['adm-rail-link', { 'adm-rail-active': active }]}
            aria-current={active ? 'page' : undefined}
            onclick={(e) =>
              handleNavLink(e, () => {
                onSwitchTab(section.id);
                window.scrollTo(0, 0);
              })}
          >
            <span class="adm-rail-icon">
              <Icon name={section.icon} size="md" />
            </span>
            <span class="adm-rail-label">{section.label}</span>
            {#if badge}
              <span class={['adm-rail-count', { 'adm-rail-count-danger': badge.danger }]}>
                {badge.count}
              </span>
            {/if}
          </a>
        {/each}
      </nav>

      <div
        class="adm-content"
        id={`adm-panel-${tab}`}
        role="tabpanel"
        aria-labelledby={`adm-tab-${tab}`}
      >
        {#if tab === 'overview'}
          <AdminOverview
            bind:this={overviewRef}
            {jobs}
            {books}
            {failedJobsCount}
            {activeJobsCount}
            {pendingRequests}
            {pendingMatches}
            {remoteWorkers}
            {rescanning}
            watchDirEnabled={Boolean(meta?.watch_dir_enabled)}
            {onNavigate}
            {onSelectTab}
            {onOpenAddBook}
            {onRescan}
            {onFlagsCountChange}
            {onNotify}
          />
        {:else if tab === 'people'}
          <AdminPeople
            bind:this={peopleRef}
            {currentUserId}
            {books}
            {activeGutenbergImports}
            {activeRequestImports}
            {onImportGutenberg}
            {onJobCreated}
            onOpenBook={(slug) => onNavigate(`/books/${encodeURIComponent(slug)}`)}
            {onRequestsCountChange}
            {onNotify}
          />
        {:else if tab === 'libraries'}
          <AdminLibraries
            bind:this={librariesRef}
            {rescanning}
            watchDirEnabled={Boolean(meta?.watch_dir_enabled)}
            onOpenBook={(slug) => onNavigate(`/books/${encodeURIComponent(slug)}`)}
            {onRescan}
            {onMatchesChanged}
            {onLibraryChanged}
            {onNotify}
          />
        {:else if tab === 'organize'}
          <AdminOrganize
            bind:this={organizeRef}
            {activeEnrichJob}
            discoverEnabled={Boolean(meta?.discover_enabled)}
            {onLibraryChanged}
            {onJobCreated}
            {onNotify}
          />
        {:else if tab === 'jobs'}
          <AdminJobs
            {jobs}
            {books}
            {seriesList}
            {remoteWorkers}
            {onNavigate}
            {onJobRemoved}
            {onJobsCleared}
            {onQueuedCancelled}
            {onNotify}
          />
        {:else if tab === 'system'}
          <AdminSystem
            {meta}
            {remoteWorkers}
            {onNotify}
          />
        {/if}
      </div>
    </div>
  {/if}
</div>

<style>
  .adm-page {
    padding: var(--space-4) 0 var(--space-10);
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .adm-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-4);
  }

  .adm-header-copy {
    display: flex;
    align-items: baseline;
    gap: var(--space-3);
    min-width: 0;
  }

  .adm-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .adm-title:focus {
    outline: none;
  }

  .adm-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .adm-section-crumb {
    display: none;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-ink-tertiary);
  }

  .adm-header-actions {
    flex-shrink: 0;
  }

  .adm-offline {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding-top: var(--space-2);
  }

  .adm-offline-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .adm-mobile-tabs {
    display: block;
  }

  .adm-layout {
    display: flex;
    flex-direction: column;
    gap: var(--space-6);
  }

  .adm-rail {
    display: none;
  }

  .adm-content {
    min-width: 0;
    flex: 1 1 auto;
  }

  @media (min-width: 960px) {
    .adm-page {
      padding-top: var(--space-6);
      gap: var(--space-6);
    }

    .adm-title {
      font-size: var(--text-xl);
    }

    .adm-section-crumb {
      display: inline;
    }

    .adm-mobile-tabs {
      display: none;
    }

    .adm-layout {
      flex-direction: row;
      align-items: flex-start;
      gap: var(--space-10);
    }

    .adm-rail {
      display: flex;
      flex-direction: column;
      gap: var(--space-1);
      flex: 0 0 var(--filter-width);
      width: var(--filter-width);
      position: sticky;
      top: calc(var(--topbar-height) + var(--space-6));
      padding-right: var(--space-4);
      border-right: var(--border-hairline) solid var(--color-line);
    }

    .adm-rail-link {
      display: flex;
      align-items: center;
      gap: var(--space-3);
      min-height: var(--tap-min);
      padding: 0 var(--space-3);
      border-radius: var(--radius-md);
      color: var(--color-ink-secondary);
      font-family: var(--font-sans);
      font-size: var(--text-sm);
      font-weight: var(--weight-medium);
      line-height: var(--leading-tight);
      text-decoration: none;
      touch-action: manipulation;
      transition:
        color var(--duration-press) var(--ease-out),
        background var(--duration-press) var(--ease-out);
    }

    .adm-rail-active {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
      font-weight: var(--weight-semibold);
    }

    .adm-rail-link:focus-visible {
      outline: var(--border-indicator) solid var(--color-ink);
      outline-offset: var(--focus-offset);
    }

    .adm-rail-icon {
      display: inline-flex;
      align-items: center;
      flex-shrink: 0;
    }

    .adm-rail-label {
      flex: 1 1 auto;
      min-width: 0;
    }

    .adm-rail-count {
      font-size: var(--text-xs);
      font-variant-numeric: tabular-nums;
      color: var(--color-ink-tertiary);
    }

    .adm-rail-active .adm-rail-count {
      color: var(--color-ink-secondary);
    }

    .adm-rail-count-danger,
    .adm-rail-active .adm-rail-count-danger {
      color: var(--color-danger);
      font-weight: var(--weight-semibold);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .adm-rail-link:hover:not(.adm-rail-active) {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .adm-rail-link {
      transition-duration: 0.01ms;
    }
  }
</style>
