<script lang="ts">
  import { tick, untrack } from 'svelte';
  import {
    api,
    type AdminActivityEntry,
    type AdminDashboardResponse,
    type AdminPronunciationFlag,
    type BookSummary,
    type JobRow,
    type RemoteWorkerInfo,
    type UserRow,
  } from '../../lib/api';
  import {
    formatActivityProgress,
    formatDeviceLabel,
    formatPopularReaders,
  } from '../../lib/admin';
  import { covers } from '../../lib/covers.svelte';
  import { displayBookTitle, fmtDurationCompact, fmtRelativeTime } from '../../lib/format';
  import { handleNavLink, type AdminTab } from '../../lib/router';
  import {
    Button,
    Cover,
    Field,
    Icon,
    ProgressBar,
    Skeleton,
    focusAfterRowRemoval,
    type FieldOption,
  } from '../../lib/ui';

  interface Props {
    jobs: JobRow[];
    books: BookSummary[];
    failedJobsCount: number;
    activeJobsCount: number;
    pendingRequests: number;
    pendingMatches: number;
    remoteWorkers: readonly RemoteWorkerInfo[];
    rescanning: boolean;
    watchDirEnabled: boolean;
    onNavigate: (path: string) => void;
    onSelectTab: (tab: AdminTab) => void;
    onOpenAddBook: () => void;
    onRescan: () => void;
    onFlagsCountChange: (count: number) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    jobs,
    books,
    failedJobsCount,
    activeJobsCount,
    pendingRequests,
    pendingMatches,
    remoteWorkers,
    rescanning,
    watchDirEnabled,
    onNavigate,
    onSelectTab,
    onOpenAddBook,
    onRescan,
    onFlagsCountChange,
    onNotify,
  }: Props = $props();

  let data = $state<AdminDashboardResponse | null>(null);
  let users = $state<UserRow[]>([]);
  let loading = $state(false);
  let loadError = $state('');
  let userFilter = $state('');
  let resolvingFlagId = $state('');
  let scopeEl = $state<HTMLDivElement | null>(null);
  let loadSeq = 0;

  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  let activeNow = $derived(data?.active_now ?? []);
  let recentActivity = $derived(data?.recent_activity ?? []);
  let popularBooks = $derived(data?.popular_books ?? []);
  let unresolvedFlags = $derived(data?.unresolved_flags ?? []);
  let unresolvedFlagsCount = $derived(data?.unresolved_flags_count ?? 0);
  let stats = $derived(data?.library_stats ?? null);

  let userFilterOptions = $derived.by<FieldOption[]>(() => {
    const seen = new Map<string, string>();
    for (const u of users) {
      seen.set(u.id, u.display_name || u.id);
    }
    for (const item of recentActivity) {
      if (!seen.has(item.user_id)) {
        seen.set(item.user_id, item.user_name || item.user_id);
      }
    }
    const opts: FieldOption[] = [{ value: '', label: 'Everyone' }];
    for (const [id, name] of seen.entries()) {
      opts.push({ value: id, label: name });
    }
    return opts;
  });

  let showUserFilter = $derived(userFilterOptions.length > 2 || Boolean(userFilter));

  let attentionItemsCount = $derived(
    failedJobsCount + pendingRequests + pendingMatches + unresolvedFlagsCount
  );

  let runningJobs = $derived(jobs.filter((j) => j.status === 'running' || j.status === 'queued'));

  export async function reload(silent = false, filterOverride?: string) {
    const seq = ++loadSeq;
    const activeFilter = filterOverride !== undefined ? filterOverride : userFilter;
    if (!silent) {
      loading = true;
      loadError = '';
    }
    try {
      const [res, usersRes] = await Promise.all([
        api.getAdminDashboard({ user_id: activeFilter || undefined, limit: 40 }),
        api.listUsers().catch(() => null),
      ]);
      if (seq !== loadSeq) return;
      data = res;
      if (usersRes?.users) {
        users = usersRes.users;
        if (
          activeFilter &&
          !usersRes.users.some((u) => u.id === activeFilter) &&
          !res.recent_activity.some((a) => a.user_id === activeFilter)
        ) {
          userFilter = '';
          return;
        }
      }
      loadError = '';
      onFlagsCountChange(res.unresolved_flags_count ?? 0);
    } catch (e: unknown) {
      if (seq === loadSeq) {
        const msg = e instanceof Error && e.message ? e.message : 'Failed to load dashboard';
        if (!data) {
          loadError = msg;
        } else if (!silent) {
          onNotify(msg, true);
        }
      }
    } finally {
      if (seq === loadSeq) loading = false;
    }
  }

  $effect(() => {
    const currentFilter = userFilter;
    void reload(untrack(() => Boolean(data)), currentFilter);
  });

  function formatEntryTitle(entry: Pick<AdminActivityEntry, 'book_title' | 'book_subtitle' | 'book_series'>): string {
    return displayBookTitle(entry.book_title, entry.book_subtitle, entry.book_series) || entry.book_title;
  }

  function coverForEntry(slug: string, coverPath: string, updatedAt: string): string | null {
    const known = booksBySlug.get(slug);
    if (known) return covers.forBook(known);
    return covers.forBook({ slug, cover_path: coverPath, updated_at: updatedAt });
  }

  async function resolveFlag(flag: AdminPronunciationFlag, idx: number) {
    if (resolvingFlagId) return;
    resolvingFlagId = flag.id;
    let resolved = false;
    try {
      await api.updateAnnotation(flag.book_slug, flag.id, { resolved: true });
      if (data) {
        const nextFlags = data.unresolved_flags.filter((f) => f.id !== flag.id);
        const nextCount = Math.max(0, (data.unresolved_flags_count || 1) - 1);
        data = {
          ...data,
          unresolved_flags: nextFlags,
          unresolved_flags_count: nextCount,
        };
        onFlagsCountChange(nextCount);
      }
      resolved = true;
      onNotify('Pronunciation flag resolved');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not resolve flag', true);
    } finally {
      resolvingFlagId = '';
    }
    if (resolved) {
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="resolve-flag"]', idx, '#ao-attention-heading');
    }
  }

  function workerSummaryText(rw: RemoteWorkerInfo): string {
    if (rw.state !== 'busy') return 'Ready';
    const b = rw.active_slug ? booksBySlug.get(rw.active_slug) : null;
    const title = b ? displayBookTitle(b.title, b.subtitle, b.series) || b.title : rw.active_slug || '';
    const ch = rw.active_chapter ? `Ch. ${rw.active_chapter}` : 'Rendering';
    return title ? `${ch} · ${title}` : ch;
  }
</script>

{#if loading && !data && !loadError}
  <div class="ao-loading" role="status" aria-busy="true">
    <span class="sr-only">Loading overview</span>
    <div class="ao-sk-grid">
      <Skeleton width="short" size="md" />
      <Skeleton width="short" size="md" />
      <Skeleton width="short" size="md" />
      <Skeleton width="short" size="md" />
    </div>
    <div class="ao-sk-list">
      <Skeleton width="title" />
      <Skeleton width="full" size="sm" />
      <Skeleton width="title" />
      <Skeleton width="full" size="sm" />
    </div>
  </div>
{:else if loadError && !data}
  <div class="ao-error" role="alert">
    <p class="ao-error-text">{loadError}</p>
    <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
      {loading ? 'Trying again…' : 'Try again'}
    </Button>
  </div>
{:else if data}
  <div class="ao-stack" bind:this={scopeEl}>
    <!-- Top summary strip -->
    <section class="ao-metrics" aria-label="Library summary">
      <div class="ao-metric">
        <span class="ao-metric-value">{stats?.total_books ?? books.length}</span>
        <span class="ao-metric-label">Books</span>
      </div>
      <div class="ao-metric">
        <span class="ao-metric-value">{stats?.synced_books ?? 0}</span>
        <span class="ao-metric-label">Synced</span>
      </div>
      <div class="ao-metric">
        <span class="ao-metric-value">{data.users_count}</span>
        <span class="ao-metric-label">{data.users_count === 1 ? 'Person' : 'People'}</span>
      </div>
      <div class="ao-metric">
        <span class="ao-metric-value">{activeNow.length}</span>
        <span class="ao-metric-label">Active now</span>
      </div>
      <div class="ao-metric">
        <span class={['ao-metric-value', { 'ao-metric-danger': failedJobsCount > 0 }]}>
          {attentionItemsCount}
        </span>
        <span class="ao-metric-label">Needs attention</span>
      </div>
    </section>

    <!-- Active now -->
    {#if activeNow.length > 0}
      <section class="ao-section" aria-labelledby="ao-active-heading">
        <div class="ao-head">
          <div class="ao-head-left">
            <h2 id="ao-active-heading" class="ao-title">Active now</h2>
            <span class="ao-count">{activeNow.length}</span>
          </div>
        </div>
        <div class="ao-list">
          {#each activeNow as item (`${item.user_id}:${item.book_slug}`)}
            {@const title = formatEntryTitle(item)}
            {@const coverSrc = coverForEntry(item.book_slug, item.cover_path, item.book_updated_at)}
            {@const href = `#/books/${encodeURIComponent(item.book_slug)}`}
            <a
              class="ao-book-row"
              {href}
              onclick={(e) => handleNavLink(e, () => onNavigate(`/books/${encodeURIComponent(item.book_slug)}`))}
            >
              <Cover
                size="thumb"
                src={coverSrc}
                {title}
                decorative
                onerror={() => covers.markFailed(item.book_slug, coverSrc)}
              />
              <div class="ao-book-body">
                <div class="ao-row-top">
                  <span class="ao-item-title">{title}</span>
                  <span class="ao-time">{fmtRelativeTime(item.updated_at)}</span>
                </div>
                <p class="ao-meta">
                  <span class="ao-who">{item.user_name}</span>
                  <span aria-hidden="true">·</span>
                  <span>{formatActivityProgress(item, true)}</span>
                  <span aria-hidden="true">·</span>
                  <span>{formatDeviceLabel(item.device)}</span>
                </p>
                <div class="ao-bar">
                  <ProgressBar
                    value={item.percent}
                    label={`${title} progress`}
                    tone="narrator"
                  />
                </div>
              </div>
              <span class="ao-chevron" aria-hidden="true">
                <Icon name="chevron-right" size="sm" />
              </span>
            </a>
          {/each}
        </div>
      </section>
    {/if}

    <!-- Needs attention (unified operator inbox) -->
    {#if attentionItemsCount > 0}
      <section class="ao-section" aria-labelledby="ao-attention-heading">
        <div class="ao-head">
          <div class="ao-head-left">
            <h2 id="ao-attention-heading" class="ao-title" tabindex="-1">Needs attention</h2>
            <span class={['ao-count', { 'ao-count-danger': failedJobsCount > 0 }]}>
              {attentionItemsCount}
            </span>
          </div>
        </div>

        <div class="ao-attention-list">
          {#if failedJobsCount > 0}
            <button
              type="button"
              class="ao-attention-row"
              onclick={() => onSelectTab('jobs')}
            >
              <span class="ao-attention-lead ao-attention-danger">
                <Icon name="activity" size="md" />
              </span>
              <span class="ao-attention-text">
                <span class="ao-item-title">
                  {failedJobsCount} failed {failedJobsCount === 1 ? 'job' : 'jobs'}
                </span>
                <span class="ao-meta">Review errors and retry from Jobs</span>
              </span>
              <span class="ao-chevron" aria-hidden="true">
                <Icon name="chevron-right" size="sm" />
              </span>
            </button>
          {/if}

          {#if pendingRequests > 0}
            <button
              type="button"
              class="ao-attention-row"
              onclick={() => onSelectTab('people')}
            >
              <span class="ao-attention-lead">
                <Icon name="request" size="md" />
              </span>
              <span class="ao-attention-text">
                <span class="ao-item-title">
                  {pendingRequests} pending book {pendingRequests === 1 ? 'request' : 'requests'}
                </span>
                <span class="ao-meta">Import or upload requested books in People</span>
              </span>
              <span class="ao-chevron" aria-hidden="true">
                <Icon name="chevron-right" size="sm" />
              </span>
            </button>
          {/if}

          {#if pendingMatches > 0}
            <button
              type="button"
              class="ao-attention-row"
              onclick={() => onSelectTab('libraries')}
            >
              <span class="ao-attention-lead">
                <Icon name="folder" size="md" />
              </span>
              <span class="ao-attention-text">
                <span class="ao-item-title">
                  {pendingMatches} audiobook {pendingMatches === 1 ? 'match' : 'matches'} to review
                </span>
                <span class="ao-meta">Confirm or dismiss EPUB and audiobook pairs in Libraries</span>
              </span>
              <span class="ao-chevron" aria-hidden="true">
                <Icon name="chevron-right" size="sm" />
              </span>
            </button>
          {/if}
        </div>

        {#if unresolvedFlags.length > 0}
          <div class="ao-flags-block">
            <div class="ao-subhead">
              <h3 class="ao-subtitle">Flagged pronunciations</h3>
              <span class="ao-count">{unresolvedFlagsCount}</span>
            </div>
            <div class="ao-list">
              {#each unresolvedFlags as flag, idx (flag.id)}
                {@const bookTitle =
                  displayBookTitle(flag.book_title, flag.book_subtitle, flag.book_series) ||
                  flag.book_title}
                {@const studioPath = `/books/${encodeURIComponent(flag.book_slug)}/studio`}
                <div class="ao-flag-row">
                  <div class="ao-flag-body">
                    <div class="ao-row-top">
                      <p class="ao-item-title ao-flag-title">{bookTitle}</p>
                      <span class="ao-time">{fmtRelativeTime(flag.created_at)}</span>
                    </div>
                    <p class="ao-meta">
                      <span>{flag.user_name}</span>
                      {#if flag.chapter_title}
                        <span aria-hidden="true">·</span>
                        <span>{flag.chapter_title}</span>
                      {/if}
                    </p>
                    {#if flag.quote_text}
                      <p class="ao-flag-quote">“{flag.quote_text}”</p>
                    {/if}
                    {#if flag.note}
                      <p class="ao-flag-note">{flag.note}</p>
                    {/if}
                  </div>
                  <div class="ao-flag-actions">
                    <Button
                      variant="secondary"
                      onclick={() => onNavigate(studioPath)}
                    >
                      Open studio
                    </Button>
                    <span class="ao-focus-slot" data-focus-action="resolve-flag">
                      <Button
                        variant="ghost"
                        busy={resolvingFlagId === flag.id}
                        disabled={Boolean(resolvingFlagId) && resolvingFlagId !== flag.id}
                        onclick={() => void resolveFlag(flag, idx)}
                      >
                        {resolvingFlagId === flag.id ? 'Resolving…' : 'Resolve'}
                      </Button>
                    </span>
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/if}
      </section>
    {/if}

    <!-- Recent reading & listening -->
    <section class="ao-section" aria-labelledby="ao-recent-heading">
      <div class="ao-head">
        <div class="ao-head-left">
          <h2 id="ao-recent-heading" class="ao-title">Recent reading and listening</h2>
          <span class="ao-count">{recentActivity.length}</span>
        </div>
        {#if showUserFilter}
          <div class="ao-filter">
            <Field
              as="select"
              label="Filter by person"
              hideLabel
              options={userFilterOptions}
              bind:value={userFilter}
            />
          </div>
        {/if}
      </div>

      {#if recentActivity.length === 0}
        <p class="ao-empty">
          {userFilter
            ? 'No reading or listening activity for this person yet.'
            : 'No reading or listening activity yet. Books opened in Varrovox, Kobo, or KOReader appear here.'}
        </p>
      {:else}
        <div class="ao-list">
          {#each recentActivity as item (`${item.user_id}:${item.book_slug}`)}
            {@const title = formatEntryTitle(item)}
            {@const coverSrc = coverForEntry(item.book_slug, item.cover_path, item.book_updated_at)}
            {@const href = `#/books/${encodeURIComponent(item.book_slug)}`}
            <a
              class="ao-book-row"
              {href}
              onclick={(e) => handleNavLink(e, () => onNavigate(`/books/${encodeURIComponent(item.book_slug)}`))}
            >
              <Cover
                size="thumb"
                src={coverSrc}
                {title}
                decorative
                onerror={() => covers.markFailed(item.book_slug, coverSrc)}
              />
              <div class="ao-book-body">
                <div class="ao-row-top">
                  <span class="ao-item-title">{title}</span>
                  <span class="ao-time">{fmtRelativeTime(item.updated_at)}</span>
                </div>
                <p class="ao-meta">
                  <span class="ao-who">{item.user_name}</span>
                  <span aria-hidden="true">·</span>
                  <span>{formatActivityProgress(item)}</span>
                  <span aria-hidden="true">·</span>
                  <span>{formatDeviceLabel(item.device)}</span>
                </p>
                {#if !item.finished_at && item.percent > 0}
                  <div class="ao-bar">
                    <ProgressBar
                      value={item.percent}
                      label={`${title} progress`}
                      tone="narrator"
                    />
                  </div>
                {/if}
              </div>
              <span class="ao-chevron" aria-hidden="true">
                <Icon name="chevron-right" size="sm" />
              </span>
            </a>
          {/each}
        </div>
      {/if}
    </section>

    <!-- Popular books -->
    {#if popularBooks.length > 0}
      <section class="ao-section" aria-labelledby="ao-popular-heading">
        <div class="ao-head">
          <div class="ao-head-left">
            <h2 id="ao-popular-heading" class="ao-title">Popular books</h2>
            <span class="ao-count">{popularBooks.length}</span>
          </div>
        </div>
        <div class="ao-popular-grid">
          {#each popularBooks as b (b.book_slug)}
            {@const title = displayBookTitle(b.title, b.subtitle, b.series) || b.title}
            {@const coverSrc = coverForEntry(b.book_slug, b.cover_path, b.updated_at)}
            {@const href = `#/books/${encodeURIComponent(b.book_slug)}`}
            <a
              class="ao-popular-row"
              {href}
              onclick={(e) => handleNavLink(e, () => onNavigate(`/books/${encodeURIComponent(b.book_slug)}`))}
            >
              <Cover
                size="thumb"
                src={coverSrc}
                {title}
                decorative
                onerror={() => covers.markFailed(b.book_slug, coverSrc)}
              />
              <div class="ao-book-body">
                <span class="ao-item-title">{title}</span>
                {#if b.author}
                  <p class="ao-meta">{b.author}</p>
                {/if}
                <p class="ao-meta ao-tabular">{formatPopularReaders(b)}</p>
              </div>
            </a>
          {/each}
        </div>
      </section>
    {/if}

    <!-- Library & server snapshot -->
    <section class="ao-section" aria-labelledby="ao-library-heading">
      <div class="ao-head">
        <h2 id="ao-library-heading" class="ao-title">Library and server</h2>
        <div class="ao-head-actions">
          <Button variant="secondary" onclick={onOpenAddBook}>Add book</Button>
          <Button variant="ghost" busy={rescanning} disabled={rescanning} onclick={onRescan}>
            {rescanning ? 'Rescanning…' : 'Rescan library'}
          </Button>
        </div>
      </div>

      <dl class="ao-ledger">
        {#if stats}
          <div class="ao-ledger-row">
            <dt>Formats</dt>
            <dd class="ao-tabular">
              {[
                `${stats.synced_books} synced`,
                stats.ready_to_sync_books > 0 ? `${stats.ready_to_sync_books} paired` : '',
                `${stats.ebook_only_books} ebook-only`,
                `${stats.audio_only_books} audio-only`,
              ]
                .filter(Boolean)
                .join(' · ')}
            </dd>
          </div>
          <div class="ao-ledger-row">
            <dt>Organization</dt>
            <dd class="ao-tabular">
              {stats.series_count} series · {stats.authors_count} authors · {stats.collections_count} shared collections
            </dd>
          </div>
          {#if stats.total_duration_ms > 0}
            <div class="ao-ledger-row">
              <dt>Audio length</dt>
              <dd class="ao-tabular">{fmtDurationCompact(stats.total_duration_ms)}</dd>
            </div>
          {/if}
          {#if stats.missing_books > 0 || stats.hidden_books > 0}
            <div class="ao-ledger-row">
              <dt>Missing and hidden</dt>
              <dd class="ao-tabular">
                <button type="button" class="ao-inline-link" onclick={() => onSelectTab('libraries')}>
                  {stats.missing_books} missing · {stats.hidden_books} hidden
                </button>
              </dd>
            </div>
          {/if}
        {/if}

        <div class="ao-ledger-row">
          <dt>Jobs</dt>
          <dd class="ao-tabular">
            <button type="button" class="ao-inline-link" onclick={() => onSelectTab('jobs')}>
              {#if activeJobsCount > 0}
                {activeJobsCount} active{failedJobsCount > 0 ? ` · ${failedJobsCount} failed` : ''}
              {:else if failedJobsCount > 0}
                {failedJobsCount} failed
              {:else}
                Idle
              {/if}
            </button>
          </dd>
        </div>

        {#if remoteWorkers.length > 0}
          {#each remoteWorkers as rw (rw.worker_id)}
            <div class="ao-ledger-row">
              <dt>{rw.name}</dt>
              <dd class="ao-tabular">{workerSummaryText(rw)}</dd>
            </div>
          {/each}
        {/if}

        <div class="ao-ledger-row">
          <dt>Watch folder</dt>
          <dd>{watchDirEnabled ? 'Auto-import on' : 'Not configured'}</dd>
        </div>
      </dl>

      {#if runningJobs.length > 0}
        <div class="ao-jobs-preview">
          <button type="button" class="ao-inline-link" onclick={() => onSelectTab('jobs')}>
            View {runningJobs.length} running {runningJobs.length === 1 ? 'job' : 'jobs'} in Jobs →
          </button>
        </div>
      {/if}
    </section>
  </div>
{/if}

<style>
  .ao-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .ao-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-6);
  }

  .ao-sk-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-4);
  }

  .ao-sk-list {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .ao-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .ao-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }

  .ao-metrics {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-4);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ao-metric {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .ao-metric-value {
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink);
  }

  .ao-metric-danger {
    color: var(--color-danger);
  }

  .ao-metric-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .ao-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ao-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ao-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ao-head-left {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .ao-head-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .ao-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .ao-subtitle {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .ao-subhead {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
    margin-top: var(--space-3);
    margin-bottom: var(--space-1);
  }

  .ao-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .ao-count-danger {
    color: var(--color-danger);
    font-weight: var(--weight-medium);
  }

  .ao-filter {
    min-width: var(--cover-min-w);
  }

  .ao-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ao-list {
    display: flex;
    flex-direction: column;
  }

  .ao-book-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    color: inherit;
    text-decoration: none;
    touch-action: manipulation;
  }

  .ao-book-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ao-book-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ao-book-body {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ao-row-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ao-item-title {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .ao-who {
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .ao-meta {
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .ao-time {
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    white-space: nowrap;
  }

  .ao-bar {
    margin-top: var(--space-1);
    max-width: var(--search-desktop-w);
  }

  .ao-chevron {
    flex-shrink: 0;
    color: var(--color-ink-tertiary);
    display: inline-flex;
    align-items: center;
  }

  .ao-attention-list {
    display: flex;
    flex-direction: column;
  }

  .ao-attention-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: inherit;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
  }

  .ao-attention-row:last-child {
    border-bottom: 0;
  }

  .ao-attention-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ao-attention-lead {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    color: var(--color-ink-secondary);
  }

  .ao-attention-danger {
    color: var(--color-danger);
  }

  .ao-attention-text {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ao-flags-block {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ao-flag-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ao-flag-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ao-flag-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .ao-title:focus {
    outline: none;
  }

  .ao-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ao-focus-slot {
    display: contents;
  }

  .ao-flag-title {
    margin: 0;
  }

  .ao-flag-quote {
    margin: var(--space-1) 0 0;
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    max-width: var(--prose-max);
  }

  .ao-flag-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ao-flag-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .ao-popular-grid {
    display: grid;
    grid-template-columns: 1fr;
    gap: 0 var(--space-6);
  }

  .ao-popular-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    color: inherit;
    text-decoration: none;
    touch-action: manipulation;
  }

  .ao-popular-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ao-ledger {
    margin: 0;
    display: flex;
    flex-direction: column;
  }

  .ao-ledger-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2) var(--space-4);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
  }

  .ao-ledger-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ao-ledger-row dt {
    color: var(--color-ink-secondary);
    font-weight: var(--weight-medium);
  }

  .ao-ledger-row dd {
    margin: 0;
    color: var(--color-ink);
  }

  .ao-inline-link {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    cursor: pointer;
    touch-action: manipulation;
  }

  .ao-inline-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ao-jobs-preview {
    margin-top: var(--space-1);
  }

  .ao-tabular {
    font-variant-numeric: tabular-nums;
  }

  @media (min-width: 640px) {
    .ao-metrics {
      grid-template-columns: repeat(5, minmax(0, 1fr));
    }

    .ao-popular-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .ao-flag-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .ao-flag-actions {
      flex-shrink: 0;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .ao-book-row:hover .ao-item-title,
    .ao-popular-row:hover .ao-item-title,
    .ao-attention-row:hover .ao-item-title {
      text-decoration: underline;
      text-decoration-color: var(--color-line-strong);
      text-underline-offset: var(--underline-offset);
    }

    .ao-inline-link:hover {
      text-decoration-color: var(--color-ink);
    }
  }
</style>
