<script lang="ts">
  import { tick } from 'svelte';
  import {
    cancelConfirmCopy,
    cancelQueuedConfirmCopy,
    clearJobsConfirmCopy,
    formatCancelQueuedToast,
    formatClearJobsToast,
    needsCancelConfirmation,
    partitionActivityJobs,
    resolveJobTarget,
    resolveJobTitle,
    type ClearJobsScope,
    type JobTarget,
  } from '../../lib/activity';
  import {
    api,
    jobKindLabel,
    type BookSummary,
    type ClearableJobStatus,
    type JobRow,
    type RemoteWorkerInfo,
    type SeriesSummary,
  } from '../../lib/api';
  import { displayBookTitle, fmtRelativeTime } from '../../lib/format';
  import { handleNavLink } from '../../lib/router';
  import { slugRenames } from '../../lib/slugRenames';
  import {
    Button,
    ConfirmDialog,
    Icon,
    ProgressBar,
    RadioList,
    focusAfterRowRemoval,
    focusIsLost,
    type RadioOption,
  } from '../../lib/ui';

  interface Props {
    jobs: JobRow[];
    books?: BookSummary[];
    seriesList?: SeriesSummary[];
    remoteWorkers?: readonly RemoteWorkerInfo[];
    onNavigate?: (path: string) => void;
    onJobRemoved?: (id: string) => void;
    onJobsCleared?: (statuses: readonly ClearableJobStatus[]) => void;
    onQueuedCancelled?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    jobs,
    books = [],
    seriesList = [],
    remoteWorkers = [],
    onNavigate,
    onJobRemoved,
    onJobsCleared,
    onQueuedCancelled,
    onNotify,
  }: Props = $props();

  const ACTIVE_WAITING_LIMIT = 12;
  const RECENT_LIMIT = 10;
  let showAllActive = $state(false);
  let showAll = $state(false);
  let recentFilter = $state<'all' | 'failed'>('all');
  let busyJobId = $state('');
  let busyJobAction = $state<'' | 'cancel' | 'retry' | 'remove'>('');
  let clearingScope = $state<ClearJobsScope | null>(null);
  let cancellingQueued = $state(false);
  let cancelQueuedConfirmOpen = $state(false);
  let clearConfirmOpen = $state(false);
  let clearConfirmScope = $state<ClearJobsScope>('all');
  let scopeEl = $state<HTMLDivElement | null>(null);
  let pendingCancelFocus = $state<{
    id: string;
    idx: number;
    triggerEl: HTMLElement | null;
  } | null>(null);
  let cancelConfirmOpen = $state(false);
  let cancelConfirmJob = $state<JobRow | null>(null);
  let cancelConfirmCtx = $state<{ idx: number; triggerEl: HTMLElement | null } | null>(null);

  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));
  let knownBookSlugs = $derived(new Set(booksBySlug.keys()));
  let seriesBySlug = $derived(new Map(seriesList.map((s) => [s.slug, s])));
  let knownSeriesSlugs = $derived(new Set(seriesBySlug.keys()));

  let partitioned = $derived(partitionActivityJobs(jobs));
  let active = $derived(partitioned.active);
  let runningJobs = $derived(active.filter((j) => j.status === 'running'));
  let queuedJobs = $derived(active.filter((j) => j.status === 'queued'));
  let visibleActive = $derived(
    showAllActive || queuedJobs.length <= ACTIVE_WAITING_LIMIT
      ? active
      : [...runningJobs, ...queuedJobs.slice(0, ACTIVE_WAITING_LIMIT)]
  );
  let hiddenWaitingCount = $derived(Math.max(0, queuedJobs.length - ACTIVE_WAITING_LIMIT));
  let unresolvedFailed = $derived(partitioned.unresolvedFailed);
  let recentGroups = $derived(partitioned.recentGroups);
  let recentFailedGroups = $derived(partitioned.recentFailedGroups);
  let finishedCount = $derived(partitioned.finishedCount);
  let failedCount = $derived(partitioned.failedCount);

  let showRecentFilter = $derived(recentFailedGroups.length > 0);
  let effectiveFilter = $derived<'all' | 'failed'>(showRecentFilter ? recentFilter : 'all');
  let filteredRecentGroups = $derived(
    effectiveFilter === 'failed' ? recentFailedGroups : recentGroups
  );
  let visibleGroups = $derived(
    showAll ? filteredRecentGroups : filteredRecentGroups.slice(0, RECENT_LIMIT)
  );
  let hiddenRecentCount = $derived(Math.max(0, filteredRecentGroups.length - RECENT_LIMIT));
  let filterOptions = $derived<RadioOption[]>([
    { value: 'all', label: 'All', count: recentGroups.length },
    { value: 'failed', label: 'Failed', count: recentFailedGroups.length },
  ]);

  let hasWorkers = $derived(remoteWorkers.length > 0);
  let anyMutationBusy = $derived(
    Boolean(busyJobId) || Boolean(clearingScope) || cancellingQueued
  );
  let cancelCopy = $derived(
    cancelConfirmJob
      ? cancelConfirmCopy(cancelConfirmJob, titleFor(cancelConfirmJob))
      : {
          title: 'Stop this job?',
          message: 'You can retry it later from Jobs.',
          confirmLabel: 'Stop job',
          cancelLabel: 'Keep running',
        }
  );
  let cancelQueuedCopy = $derived(cancelQueuedConfirmCopy(queuedJobs.length, runningJobs.length));
  let clearCopy = $derived(
    clearJobsConfirmCopy(clearConfirmScope, { active: active.length, failed: failedCount })
  );

  $effect(() => {
    if (!cancelConfirmOpen || !cancelConfirmJob) return;
    if (!active.some((j) => j.id === cancelConfirmJob!.id)) {
      cancelConfirmOpen = false;
      cancelConfirmJob = null;
      cancelConfirmCtx = null;
    }
  });

  $effect(() => {
    if (!cancelQueuedConfirmOpen || cancellingQueued) return;
    if (queuedJobs.length === 0) {
      cancelQueuedConfirmOpen = false;
    }
  });

  $effect(() => {
    if (!clearConfirmOpen || clearingScope) return;
    const empty = clearConfirmScope === 'failed' ? failedCount === 0 : finishedCount === 0;
    if (empty) {
      clearConfirmOpen = false;
    }
  });

  function resolveRenamedSeriesPath(path: string): string | null {
    return slugRenames.resolve(path, (_, s) => seriesBySlug.has(s));
  }

  function formatBookTitle(b: Pick<BookSummary, 'title' | 'subtitle' | 'series'>): string {
    return displayBookTitle(b.title, b.subtitle, b.series) || b.title;
  }

  function bookTitleForSlug(slug: string): string {
    const b = booksBySlug.get(slug);
    if (!b) return slug;
    return formatBookTitle(b);
  }

  function titleFor(job: JobRow): string {
    return resolveJobTitle(job, {
      booksBySlug,
      seriesBySlug,
      resolveRenamedSeriesPath,
      formatBookTitle,
    });
  }

  function targetFor(job: JobRow): JobTarget | null {
    return resolveJobTarget(job, {
      isAdmin: true,
      knownBookSlugs,
      knownSeriesSlugs,
      resolveRenamedSeriesPath,
    });
  }

  function handleJobClick(e: MouseEvent, path: string) {
    if (!onNavigate) return;
    handleNavLink(e, () => onNavigate(path));
  }

  function workerStatusText(rw: RemoteWorkerInfo): string {
    if (rw.state !== 'busy') return 'Ready';
    const base = rw.active_chapter ? `Rendering chapter ${rw.active_chapter}` : 'Rendering';
    if (rw.active_slug) {
      return `${base} · ${bookTitleForSlug(rw.active_slug)}`;
    }
    return base;
  }

  function statusLabel(status: JobRow['status']): string {
    if (status === 'done') return 'Done';
    if (status === 'failed') return 'Failed';
    if (status === 'cancelled') return 'Cancelled';
    if (status === 'queued') return 'Waiting';
    return 'Running';
  }

  function shouldRestoreCancelFocus(triggerEl: HTMLElement | null): boolean {
    if (focusIsLost()) return true;
    const ae = document.activeElement;
    if (triggerEl && ae && (ae === triggerEl || triggerEl.contains(ae))) return true;
    return false;
  }

  $effect(() => {
    const pending = pendingCancelFocus;
    if (!pending) return;
    if (!active.some((j) => j.id === pending.id)) {
      pendingCancelFocus = null;
      if (shouldRestoreCancelFocus(pending.triggerEl)) {
        void tick().then(() => {
          if (shouldRestoreCancelFocus(pending.triggerEl)) {
            focusAfterRowRemoval(scopeEl, '[data-focus-action="cancel-job"]', pending.idx, '#aj-progress-heading');
          }
        });
      }
    }
  });

  function requestCancel(job: JobRow, e?: MouseEvent) {
    if (anyMutationBusy) return;
    const idx = Math.max(
      0,
      active.findIndex((j) => j.id === job.id)
    );
    const triggerEl =
      (e?.currentTarget instanceof HTMLElement ? e.currentTarget : null) ??
      (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    if (needsCancelConfirmation(job)) {
      cancelConfirmJob = job;
      cancelConfirmCtx = { idx, triggerEl };
      cancelConfirmOpen = true;
      return;
    }
    void executeCancel(job.id, idx, triggerEl);
  }

  async function executeCancel(id: string, idx: number, triggerEl: HTMLElement | null) {
    if (anyMutationBusy) return;
    busyJobId = id;
    busyJobAction = 'cancel';
    try {
      await api.cancelJob(id);
      onNotify('Cancelling…');
      if (!active.some((j) => j.id === id)) {
        await tick();
        if (shouldRestoreCancelFocus(triggerEl)) {
          focusAfterRowRemoval(scopeEl, '[data-focus-action="cancel-job"]', idx, '#aj-progress-heading');
        }
      } else {
        pendingCancelFocus = { id, idx, triggerEl };
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error && err.message ? err.message : 'Cancel failed', true);
    } finally {
      if (busyJobId === id) {
        busyJobId = '';
        busyJobAction = '';
      }
    }
  }

  async function confirmCancelJob() {
    const job = cancelConfirmJob;
    if (!job) return;
    busyJobId = job.id;
    busyJobAction = 'cancel';
    try {
      await api.cancelJob(job.id);
      onNotify('Cancelling…');
    } finally {
      if (busyJobId === job.id) {
        busyJobId = '';
        busyJobAction = '';
      }
    }
  }

  function handleAfterCancelConfirm() {
    const job = cancelConfirmJob;
    const ctx = cancelConfirmCtx;
    cancelConfirmJob = null;
    cancelConfirmCtx = null;
    if (!job || !ctx) return;
    if (!active.some((j) => j.id === job.id)) {
      void tick().then(() => {
        focusAfterRowRemoval(scopeEl, '[data-focus-action="cancel-job"]', ctx.idx, '#aj-progress-heading');
      });
    } else {
      pendingCancelFocus = { id: job.id, idx: ctx.idx, triggerEl: ctx.triggerEl };
    }
  }

  async function retry(id: string) {
    if (anyMutationBusy) return;
    busyJobId = id;
    busyJobAction = 'retry';
    try {
      await api.retryJob(id);
      onNotify('Retrying — picks up where it stopped');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Retry failed', true);
    } finally {
      if (busyJobId === id) {
        busyJobId = '';
        busyJobAction = '';
      }
    }
  }

  async function removeJob(job: JobRow, section: 'attention' | 'recent', e?: MouseEvent) {
    if (anyMutationBusy) return;
    const triggerEl =
      (e?.currentTarget instanceof HTMLElement ? e.currentTarget : null) ??
      (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    const focusIdx =
      section === 'attention'
        ? Math.max(
            0,
            unresolvedFailed.findIndex((j) => j.id === job.id)
          )
        : Math.max(
            0,
            visibleGroups
              .filter((g) => g.job.status === 'failed' || g.job.status === 'cancelled')
              .findIndex((g) => g.job.id === job.id)
          );
    busyJobId = job.id;
    busyJobAction = 'remove';
    try {
      await api.removeJob(job.id);
      onJobRemoved?.(job.id);
      onNotify(job.status === 'failed' ? 'Removed failed job' : 'Removed from activity');
      await tick();
      if (shouldRestoreCancelFocus(triggerEl)) {
        focusAfterRowRemoval(
          scopeEl,
          section === 'attention'
            ? '[data-focus-action="remove-attention"]'
            : '[data-focus-action="remove-recent"]',
          focusIdx,
          section === 'attention' ? '#aj-attention-heading' : '#aj-recent-heading'
        );
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error && err.message ? err.message : 'Could not remove job', true);
    } finally {
      if (busyJobId === job.id) {
        busyJobId = '';
        busyJobAction = '';
      }
    }
  }

  function requestCancelQueued() {
    if (anyMutationBusy || queuedJobs.length === 0) return;
    cancelQueuedConfirmOpen = true;
  }

  async function confirmCancelQueued() {
    cancellingQueued = true;
    try {
      const res = await api.cancelQueuedJobs();
      onQueuedCancelled?.();
      onNotify(formatCancelQueuedToast(res.cancelled));
    } finally {
      cancellingQueued = false;
    }
  }

  function requestClear(scope: ClearJobsScope) {
    if (anyMutationBusy) return;
    clearConfirmScope = scope;
    clearConfirmOpen = true;
  }

  async function confirmClearJobs() {
    const scope = clearConfirmScope;
    const statuses: readonly ClearableJobStatus[] =
      scope === 'failed' ? ['failed'] : ['done', 'failed', 'cancelled'];
    clearingScope = scope;
    try {
      const res = await api.clearJobs(scope === 'failed' ? ['failed'] : undefined);
      onJobsCleared?.(statuses);
      onNotify(formatClearJobsToast(scope, res.removed));
    } finally {
      clearingScope = null;
    }
  }

  function handleAfterBulkConfirm() {
    void tick().then(() => {
      if (!focusIsLost()) return;
      const target =
        scopeEl?.querySelector<HTMLElement>('#aj-progress-heading, #aj-attention-heading, #aj-recent-heading') ??
        scopeEl?.closest('main')?.querySelector<HTMLElement>('h1[tabindex="-1"]');
      target?.focus({ preventScroll: true });
    });
  }
</script>

{#snippet finishedJobRow(job: JobRow, count: number, section: 'attention' | 'recent')}
  {@const title = titleFor(job)}
  {@const target = targetFor(job)}
  {@const retryable = job.status === 'failed' || job.status === 'cancelled'}
  {@const isFailed = job.status === 'failed'}
  {@const retryBusy = busyJobId === job.id && busyJobAction === 'retry'}
  {@const removeBusy = busyJobId === job.id && busyJobAction === 'remove'}
  {@const rowBlocked =
    Boolean(clearingScope) || cancellingQueued || (Boolean(busyJobId) && busyJobId !== job.id)}
  {@const metaText = [
    jobKindLabel(job.kind),
    count > 1 ? `${count} runs` : '',
    fmtRelativeTime(job.finished_at || job.created_at),
  ]
    .filter(Boolean)
    .join(' · ')}
  <div class="aj-row">
    {#if target}
      <a
        class="aj-job-link"
        href={target.href}
        title={`Open ${target.destinationLabel}`}
        onclick={(e) => handleJobClick(e, target.path)}
      >
        <span class="aj-top">
          <span class="aj-text">
            <span class="aj-item-title">{title}</span>
            <span class="aj-item-meta aj-tabular">{metaText}</span>
          </span>
          <span class="aj-trailing">
            <span class={['aj-status', { 'aj-status-danger': isFailed }]}>
              {#if job.status === 'done'}
                <Icon name="check" size="sm" />
              {/if}
              <span>{statusLabel(job.status)}</span>
            </span>
            <span class="aj-chevron" aria-hidden="true">
              <Icon name="chevron-right" size="sm" />
            </span>
          </span>
        </span>
        <span class="sr-only">{` — open ${target.destinationLabel}`}</span>
      </a>
    {:else}
      <div class="aj-top">
        <div class="aj-text">
          <p class="aj-item-title">{title}</p>
          <p class="aj-item-meta aj-tabular">{metaText}</p>
        </div>
        <span class="aj-trailing">
          <span class={['aj-status', { 'aj-status-danger': isFailed }]}>
            {#if job.status === 'done'}
              <Icon name="check" size="sm" />
            {/if}
            <span>{statusLabel(job.status)}</span>
          </span>
        </span>
      </div>
    {/if}

    {#if retryable}
      {#if job.error}
        <p class={['aj-item-msg', { 'aj-msg-danger': isFailed }]}>{job.error}</p>
      {/if}
      <div class="aj-actions">
        <span class="aj-item-meta aj-tabular">Stopped at {job.progress_pct}%</span>
        <div class="aj-action-buttons">
          <span
            class="aj-focus-slot"
            data-focus-action={section === 'attention' ? 'remove-attention' : 'remove-recent'}
          >
            <Button
              variant="ghost"
              busy={removeBusy}
              disabled={rowBlocked || retryBusy}
              ariaLabel={removeBusy ? `Removing ${title}` : `Remove ${title}`}
              onclick={(e) => void removeJob(job, section, e)}
            >
              {removeBusy ? 'Removing…' : 'Remove'}
            </Button>
          </span>
          <Button
            variant="secondary"
            busy={retryBusy}
            disabled={rowBlocked || removeBusy}
            onclick={() => void retry(job.id)}
          >
            {retryBusy ? 'Retrying…' : 'Retry'}
          </Button>
        </div>
      </div>
    {/if}
  </div>
{/snippet}

<div class="aj-scope" bind:this={scopeEl}>
  <div class="aj-stack">
    {#if hasWorkers}
      <section class="aj-section" aria-labelledby="aj-workers-heading">
        <div class="aj-head">
          <div class="aj-head-line">
            <h2 id="aj-workers-heading" class="aj-title">Remote workers</h2>
            <span class="aj-count">{remoteWorkers.length}</span>
          </div>
        </div>
        <div class="aj-list">
          {#each remoteWorkers as rw (rw.worker_id)}
            <div class="aj-row">
              <p class="aj-item-title">{rw.name}</p>
              <p class="aj-item-meta aj-tabular">{workerStatusText(rw)}</p>
            </div>
          {/each}
        </div>
      </section>
    {/if}

    {#if jobs.length === 0}
      <p class="aj-empty">Nothing yet. Imports, alignment, and audio generation show up here.</p>
    {:else}
      {#if active.length > 0}
        <section class="aj-section" aria-labelledby="aj-progress-heading">
          <div class="aj-head">
            <div class="aj-head-line">
              <h2 id="aj-progress-heading" class="aj-title" tabindex="-1">In progress</h2>
              <span class="aj-count">{active.length}</span>
            </div>
            {#if queuedJobs.length > 1}
              <Button
                variant="ghost"
                busy={cancellingQueued}
                disabled={Boolean(busyJobId) || Boolean(clearingScope)}
                onclick={requestCancelQueued}
              >
                {cancellingQueued ? 'Cancelling…' : 'Cancel waiting'}
              </Button>
            {/if}
          </div>

          <div class="aj-list">
            {#each visibleActive as job (job.id)}
              {@const title = titleFor(job)}
              {@const target = targetFor(job)}
              {@const cancelBusy = busyJobId === job.id && busyJobAction === 'cancel'}
              <div class="aj-row">
                {#if target}
                  <a
                    class="aj-job-link"
                    href={target.href}
                    title={`Open ${target.destinationLabel}`}
                    onclick={(e) => handleJobClick(e, target.path)}
                  >
                    <span class="aj-top">
                      <span class="aj-text">
                        <span class="aj-item-title">{title}</span>
                        <span class="aj-item-meta">
                          {jobKindLabel(job.kind, true)} · {statusLabel(job.status)}
                        </span>
                      </span>
                      <span class="aj-chevron" aria-hidden="true">
                        <Icon name="chevron-right" size="sm" />
                      </span>
                    </span>
                    {#if job.progress_msg}
                      <span class="aj-item-msg">{job.progress_msg}</span>
                    {/if}
                    <span class="sr-only">{` — open ${target.destinationLabel}`}</span>
                  </a>
                {:else}
                  <div class="aj-top">
                    <div class="aj-text">
                      <p class="aj-item-title">{title}</p>
                      <p class="aj-item-meta">
                        {jobKindLabel(job.kind, true)} · {statusLabel(job.status)}
                      </p>
                    </div>
                  </div>
                  {#if job.progress_msg}
                    <p class="aj-item-msg">{job.progress_msg}</p>
                  {/if}
                {/if}
                <div class="aj-bar">
                  <ProgressBar value={job.progress_pct} label={`${title} progress`} tone="neutral" />
                </div>
                <div class="aj-actions">
                  <span class="aj-item-meta aj-tabular">{job.progress_pct}%</span>
                  <span class="aj-focus-slot" data-focus-action="cancel-job">
                    <Button
                      variant="ghost"
                      busy={cancelBusy}
                      disabled={Boolean(clearingScope) ||
                        cancellingQueued ||
                        (Boolean(busyJobId) && !cancelBusy)}
                      onclick={(e) => requestCancel(job, e)}
                    >
                      {cancelBusy ? 'Cancelling…' : 'Cancel'}
                    </Button>
                  </span>
                </div>
              </div>
            {/each}
          </div>

          {#if hiddenWaitingCount > 0}
            <div class="aj-more">
              <Button variant="ghost" onclick={() => (showAllActive = !showAllActive)}>
                {showAllActive ? 'Show fewer' : `Show all waiting (${hiddenWaitingCount} more)`}
              </Button>
            </div>
          {/if}
        </section>
      {/if}

      {#if unresolvedFailed.length > 0}
        <section class="aj-section" aria-labelledby="aj-attention-heading">
          <div class="aj-head">
            <div class="aj-head-line">
              <h2 id="aj-attention-heading" class="aj-title" tabindex="-1">Needs attention</h2>
              <span class="aj-count aj-count-danger">{unresolvedFailed.length}</span>
            </div>
            {#if unresolvedFailed.length > 1}
              <Button
                variant="ghost"
                busy={clearingScope === 'failed'}
                disabled={Boolean(busyJobId) ||
                  cancellingQueued ||
                  (Boolean(clearingScope) && clearingScope !== 'failed')}
                onclick={() => requestClear('failed')}
              >
                {clearingScope === 'failed' ? 'Clearing…' : 'Clear failed'}
              </Button>
            {/if}
          </div>
          <div class="aj-list">
            {#each unresolvedFailed as job (job.id)}
              {@render finishedJobRow(job, 1, 'attention')}
            {/each}
          </div>
        </section>
      {/if}

      {#if recentGroups.length > 0}
        <section class="aj-section" aria-labelledby="aj-recent-heading">
          <div class="aj-head">
            <div class="aj-head-line">
              <h2 id="aj-recent-heading" class="aj-title" tabindex="-1">Recent jobs</h2>
              <span class="aj-count">{filteredRecentGroups.length}</span>
            </div>
            {#if finishedCount > 0}
              <Button
                variant="ghost"
                busy={clearingScope === 'all'}
                disabled={Boolean(busyJobId) ||
                  cancellingQueued ||
                  (Boolean(clearingScope) && clearingScope !== 'all')}
                onclick={() => requestClear('all')}
              >
                {clearingScope === 'all' ? 'Clearing…' : 'Clear history'}
              </Button>
            {/if}
          </div>

          {#if showRecentFilter}
            <div class="aj-filter">
              <RadioList
                legend="Filter recent jobs"
                hideLegend
                layout="inline"
                options={filterOptions}
                value={effectiveFilter}
                onchange={(v) => {
                  recentFilter = v === 'failed' ? 'failed' : 'all';
                  showAll = false;
                }}
              />
            </div>
          {/if}

          <div class="aj-list">
            {#each visibleGroups as { job, count } (job.id)}
              {@render finishedJobRow(job, count, 'recent')}
            {/each}
          </div>

          {#if filteredRecentGroups.length > RECENT_LIMIT}
            <div class="aj-more">
              <Button variant="ghost" onclick={() => (showAll = !showAll)}>
                {showAll ? 'Show fewer' : `Show older (${hiddenRecentCount} more)`}
              </Button>
            </div>
          {/if}
        </section>
      {/if}
    {/if}
  </div>
</div>

<ConfirmDialog
  bind:open={cancelConfirmOpen}
  title={cancelCopy.title}
  message={cancelCopy.message}
  confirmLabel={cancelCopy.confirmLabel}
  cancelLabel={cancelCopy.cancelLabel}
  tone="danger"
  onconfirm={confirmCancelJob}
  onafterconfirm={handleAfterCancelConfirm}
  oncancel={() => {
    cancelConfirmJob = null;
    cancelConfirmCtx = null;
  }}
/>

<ConfirmDialog
  bind:open={cancelQueuedConfirmOpen}
  title={cancelQueuedCopy.title}
  message={cancelQueuedCopy.message}
  confirmLabel={cancelQueuedCopy.confirmLabel}
  cancelLabel={cancelQueuedCopy.cancelLabel}
  tone="danger"
  onconfirm={confirmCancelQueued}
  onafterconfirm={handleAfterBulkConfirm}
/>

<ConfirmDialog
  bind:open={clearConfirmOpen}
  title={clearCopy.title}
  message={clearCopy.message}
  confirmLabel={clearCopy.confirmLabel}
  cancelLabel={clearCopy.cancelLabel}
  tone="danger"
  onconfirm={confirmClearJobs}
  onafterconfirm={handleAfterBulkConfirm}
/>

<style>
  .aj-scope,
  .aj-focus-slot {
    display: contents;
  }

  .aj-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .aj-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .aj-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .aj-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .aj-head-line {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .aj-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .aj-title:focus {
    outline: none;
  }

  .aj-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .aj-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .aj-count-danger {
    color: var(--color-danger);
    font-weight: var(--weight-medium);
  }

  .aj-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .aj-list {
    display: flex;
    flex-direction: column;
  }

  .aj-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .aj-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .aj-job-link {
    display: flex;
    flex-direction: column;
    justify-content: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    color: inherit;
    text-decoration: none;
    touch-action: manipulation;
  }

  .aj-job-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .aj-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .aj-text {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1 1 auto;
  }

  .aj-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .aj-item-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .aj-item-msg {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
    max-width: var(--prose-max);
  }

  .aj-msg-danger {
    color: var(--color-danger);
  }

  .aj-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  .aj-status {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    white-space: nowrap;
  }

  .aj-status-danger {
    color: var(--color-danger);
    font-weight: var(--weight-medium);
  }

  .aj-chevron {
    color: var(--color-ink-tertiary);
    display: inline-flex;
    align-items: center;
  }

  .aj-bar {
    max-width: var(--prose-max);
  }

  .aj-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .aj-action-buttons {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .aj-filter {
    max-width: var(--search-desktop-w);
  }

  .aj-more {
    margin-top: var(--space-1);
  }

  .aj-tabular {
    font-variant-numeric: tabular-nums;
  }

  @media (hover: hover) and (pointer: fine) {
    .aj-job-link:hover .aj-item-title {
      text-decoration: underline;
      text-decoration-color: var(--color-line-strong);
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
