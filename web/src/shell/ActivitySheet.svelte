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
  } from '../lib/activity';
  import {
    api,
    fmtRelativeTime,
    jobKindLabel,
    type BookSummary,
    type ClearableJobStatus,
    type JobRow,
    type RemoteWorkerInfo,
    type SeriesSummary,
  } from '../lib/api';
  import { displayBookTitle } from '../lib/shelf';
  import { slugRenames } from '../lib/slugRenames';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    Icon,
    ProgressBar,
    RadioList,
    focusAfterRowRemoval,
    focusIsLost,
    type RadioOption,
  } from '../lib/ui';

  interface Props {
    open?: boolean;
    jobs: JobRow[];
    books?: BookSummary[];
    seriesList?: SeriesSummary[];
    isAdmin?: boolean;
    remoteWorkers?: RemoteWorkerInfo[];
    onNavigate?: (path: string) => void;
    onJobRemoved?: (id: string) => void;
    onJobsCleared?: (statuses: readonly ClearableJobStatus[]) => void;
    onQueuedCancelled?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    jobs,
    books = [],
    seriesList = [],
    isAdmin = false,
    remoteWorkers = [],
    onNavigate,
    onJobRemoved,
    onJobsCleared,
    onQueuedCancelled,
    onNotify,
  }: Props = $props();

  const ACTIVE_WAITING_LIMIT = 12;
  const RECENT_LIMIT = 6;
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
  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let pendingCancelFocus = $state<{
    id: string;
    idx: number;
    triggerEl: HTMLElement | null;
  } | null>(null);
  let cancelConfirmOpen = $state(false);
  let cancelConfirmJob = $state<JobRow | null>(null);
  let cancelConfirmCtx = $state<{ idx: number; triggerEl: HTMLElement | null } | null>(null);

  $effect(() => {
    if (!open) {
      showAllActive = false;
      showAll = false;
      recentFilter = 'all';
      pendingCancelFocus = null;
      cancelConfirmOpen = false;
      cancelConfirmJob = null;
      cancelConfirmCtx = null;
      cancelQueuedConfirmOpen = false;
      clearConfirmOpen = false;
      clearConfirmScope = 'all';
    }
  });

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
  let effectiveFilter = $derived<'all' | 'failed'>(
    showRecentFilter ? recentFilter : 'all'
  );
  let filteredRecentGroups = $derived(
    effectiveFilter === 'failed' ? recentFailedGroups : recentGroups
  );
  let visibleGroups = $derived(
    showAll ? filteredRecentGroups : filteredRecentGroups.slice(0, RECENT_LIMIT)
  );
  let hiddenRecentCount = $derived(
    Math.max(0, filteredRecentGroups.length - RECENT_LIMIT)
  );
  let filterOptions = $derived<RadioOption[]>([
    { value: 'all', label: 'All', count: recentGroups.length },
    { value: 'failed', label: 'Failed', count: recentFailedGroups.length },
  ]);

  let hasWorkers = $derived(isAdmin && remoteWorkers.length > 0);
  let anyMutationBusy = $derived(
    Boolean(busyJobId) || Boolean(clearingScope) || cancellingQueued
  );
  let cancelCopy = $derived(
    cancelConfirmJob
      ? cancelConfirmCopy(cancelConfirmJob, titleFor(cancelConfirmJob))
      : {
          title: 'Stop this job?',
          message: 'You can retry it later from Activity.',
          confirmLabel: 'Stop job',
          cancelLabel: 'Keep running',
        }
  );
  let cancelQueuedCopy = $derived(
    cancelQueuedConfirmCopy(queuedJobs.length, runningJobs.length)
  );
  let clearCopy = $derived(
    clearJobsConfirmCopy(clearConfirmScope, { active: active.length, failed: failedCount })
  );

  // Close the cancel confirmation if the job finishes before the user confirms.
  $effect(() => {
    if (!cancelConfirmOpen || !cancelConfirmJob) return;
    if (!active.some((j) => j.id === cancelConfirmJob!.id)) {
      cancelConfirmOpen = false;
      cancelConfirmJob = null;
      cancelConfirmCtx = null;
    }
  });

  // Close the cancel-waiting confirmation if waiting jobs already drained.
  $effect(() => {
    if (!cancelQueuedConfirmOpen || cancellingQueued) return;
    if (queuedJobs.length === 0) {
      cancelQueuedConfirmOpen = false;
    }
  });

  // Close the clear confirmation if another tab already cleared the matching jobs.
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
      isAdmin,
      knownBookSlugs,
      knownSeriesSlugs,
      resolveRenamedSeriesPath,
    });
  }

  function handleJobClick(e: MouseEvent, path: string) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    if (!onNavigate) return;
    e.preventDefault();
    open = false;
    onNavigate(path);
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
    const ae = document.activeElement;
    if (!ae || ae === document.body || ae === document.documentElement) return true;
    if (triggerEl && (ae === triggerEl || triggerEl.contains(ae))) return true;
    return false;
  }

  $effect(() => {
    const pending = pendingCancelFocus;
    if (!pending || !open) return;
    if (!active.some((j) => j.id === pending.id)) {
      pendingCancelFocus = null;
      if (shouldRestoreCancelFocus(pending.triggerEl)) {
        void tick().then(() => {
          if (shouldRestoreCancelFocus(pending.triggerEl)) {
            focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cancel-job"]', pending.idx);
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
      if (open) {
        if (!active.some((j) => j.id === id)) {
          await tick();
          if (shouldRestoreCancelFocus(triggerEl)) {
            focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cancel-job"]', idx);
          }
        } else {
          pendingCancelFocus = { id, idx, triggerEl };
        }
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
    if (!job || !ctx || !open) return;
    if (!active.some((j) => j.id === job.id)) {
      void tick().then(() => {
        focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cancel-job"]', ctx.idx);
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
      if (open) {
        await tick();
        if (shouldRestoreCancelFocus(triggerEl)) {
          focusAfterRowRemoval(
            sheetScopeEl,
            section === 'attention'
              ? '[data-focus-action="remove-attention"]'
              : '[data-focus-action="remove-recent"]',
            focusIdx
          );
        }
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

  function handleAfterClearConfirm() {
    if (!open) return;
    void tick().then(() => {
      if (focusIsLost()) {
        const heading =
          sheetScopeEl?.querySelector<HTMLElement>('.vv-dialog-title[tabindex="-1"]') ??
          sheetScopeEl?.querySelector<HTMLElement>('dialog[open]');
        heading?.focus({ preventScroll: true });
      }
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
  <div class="act-row">
    {#if target}
      <a
        class="act-job-link"
        href={target.href}
        title={`Open ${target.destinationLabel}`}
        onclick={(e) => handleJobClick(e, target.path)}
      >
        <span class="act-top">
          <span class="act-text">
            <span class="act-item-title">{title}</span>
            <span class="act-item-meta act-tabular">{metaText}</span>
          </span>
          <span class="act-trailing">
            <span class={['act-status', { 'act-status-danger': isFailed }]}>
              {#if job.status === 'done'}
                <Icon name="check" size="sm" />
              {/if}
              <span>{statusLabel(job.status)}</span>
            </span>
            <span class="act-chevron" aria-hidden="true">
              <Icon name="chevron-right" size="sm" />
            </span>
          </span>
        </span>
        <span class="act-sr-only">{` — open ${target.destinationLabel}`}</span>
      </a>
    {:else}
      <div class="act-top">
        <div class="act-text">
          <p class="act-item-title">{title}</p>
          <p class="act-item-meta act-tabular">{metaText}</p>
        </div>
        <span class="act-trailing">
          <span class={['act-status', { 'act-status-danger': isFailed }]}>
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
        <p class={['act-item-msg', { 'act-msg-danger': isFailed }]}>{job.error}</p>
      {/if}
      {#if isAdmin}
        <div class="act-actions">
          <span class="act-item-meta act-tabular">Stopped at {job.progress_pct}%</span>
          <div class="act-action-buttons">
            <span
              class="act-focus-slot"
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
    {/if}
  </div>
{/snippet}

<div class="act-sheet-scope" bind:this={sheetScopeEl}>
  <Dialog bind:open title="Activity and jobs" placement="end">
    {#snippet headerAction()}
      {#if isAdmin && finishedCount > 0}
        <Button
          variant="ghost"
          busy={clearingScope === 'all'}
          disabled={Boolean(busyJobId) || cancellingQueued || (Boolean(clearingScope) && clearingScope !== 'all')}
          onclick={() => requestClear('all')}
        >
          {clearingScope === 'all' ? 'Clearing…' : 'Clear'}
        </Button>
      {/if}
    {/snippet}
    {#if hasWorkers}
      <section class="act-section" aria-labelledby="act-workers-heading">
        <div class="act-section-head">
          <h3 id="act-workers-heading" class="act-section-title">Remote workers</h3>
          <span class="act-section-count">{remoteWorkers.length}</span>
        </div>
        <div class="act-list">
          {#each remoteWorkers as rw (rw.worker_id)}
            <div class="act-row act-worker-row">
              <p class="act-item-title">{rw.name}</p>
              <p class="act-item-meta act-tabular">{workerStatusText(rw)}</p>
            </div>
          {/each}
        </div>
      </section>
    {/if}

    {#if jobs.length === 0}
      <p class="act-empty" class:act-empty-spaced={hasWorkers}>
        Nothing yet. Imports and audio generation show up here.
      </p>
    {:else}
      {#if active.length > 0}
        <section
          class="act-section"
          class:act-section-divided={hasWorkers}
          aria-labelledby="act-progress-heading"
        >
          <div class="act-section-head">
            <div class="act-section-heading">
              <h3 id="act-progress-heading" class="act-section-title">In progress</h3>
              {#if isAdmin && queuedJobs.length > 1}
                <span class="act-section-count">{active.length}</span>
              {/if}
            </div>
            {#if isAdmin && queuedJobs.length > 1}
              <Button
                variant="ghost"
                busy={cancellingQueued}
                disabled={Boolean(busyJobId) || Boolean(clearingScope)}
                onclick={requestCancelQueued}
              >
                {cancellingQueued ? 'Cancelling…' : 'Cancel waiting'}
              </Button>
            {:else}
              <span class="act-section-count">{active.length}</span>
            {/if}
          </div>
          <div class="act-list">
            {#each visibleActive as job (job.id)}
              {@const title = titleFor(job)}
              {@const target = targetFor(job)}
              <div class="act-row">
                {#if target}
                  <a
                    class="act-job-link"
                    href={target.href}
                    title={`Open ${target.destinationLabel}`}
                    onclick={(e) => handleJobClick(e, target.path)}
                  >
                    <span class="act-top">
                      <span class="act-text">
                        <span class="act-item-title">{title}</span>
                        <span class="act-item-meta">
                          {jobKindLabel(job.kind, true)} · {statusLabel(job.status)}
                        </span>
                      </span>
                      <span class="act-trailing" aria-hidden="true">
                        <span class="act-chevron">
                          <Icon name="chevron-right" size="sm" />
                        </span>
                      </span>
                    </span>
                    {#if job.progress_msg}
                      <span class="act-item-msg">{job.progress_msg}</span>
                    {/if}
                    <span class="act-sr-only">{` — open ${target.destinationLabel}`}</span>
                  </a>
                {:else}
                  <div class="act-top">
                    <div class="act-text">
                      <p class="act-item-title">{title}</p>
                      <p class="act-item-meta">
                        {jobKindLabel(job.kind, true)} · {statusLabel(job.status)}
                      </p>
                    </div>
                  </div>
                  {#if job.progress_msg}
                    <p class="act-item-msg">{job.progress_msg}</p>
                  {/if}
                {/if}
                <div class="act-bar">
                  <ProgressBar
                    value={job.progress_pct}
                    label={`${title} progress`}
                    tone="neutral"
                  />
                </div>
                <div class="act-actions">
                  <span class="act-item-meta act-tabular">{job.progress_pct}%</span>
                  {#if isAdmin}
                    {@const cancelBusy = busyJobId === job.id && busyJobAction === 'cancel'}
                    <span class="act-focus-slot" data-focus-action="cancel-job">
                      <Button
                        variant="ghost"
                        busy={cancelBusy}
                        disabled={Boolean(clearingScope) || cancellingQueued || (Boolean(busyJobId) && !cancelBusy)}
                        onclick={(e) => requestCancel(job, e)}
                      >
                        {cancelBusy ? 'Cancelling…' : 'Cancel'}
                      </Button>
                    </span>
                  {/if}
                </div>
              </div>
            {/each}
          </div>
          {#if hiddenWaitingCount > 0}
            <div class="act-more">
              <Button variant="ghost" onclick={() => (showAllActive = !showAllActive)}>
                {showAllActive ? 'Show fewer' : `Show all waiting (${hiddenWaitingCount} more)`}
              </Button>
            </div>
          {/if}
        </section>
      {/if}

      {#if unresolvedFailed.length > 0}
        <section
          class="act-section"
          class:act-section-divided={hasWorkers || active.length > 0}
          aria-labelledby="act-attention-heading"
        >
          <div class="act-section-head">
            <div class="act-section-heading">
              <h3 id="act-attention-heading" class="act-section-title">Needs attention</h3>
              {#if isAdmin && unresolvedFailed.length > 1}
                <span class="act-section-count act-section-count-danger">
                  {unresolvedFailed.length}
                </span>
              {/if}
            </div>
            {#if isAdmin && unresolvedFailed.length > 1}
              <Button
                variant="ghost"
                busy={clearingScope === 'failed'}
                disabled={Boolean(busyJobId) || cancellingQueued || (Boolean(clearingScope) && clearingScope !== 'failed')}
                onclick={() => requestClear('failed')}
              >
                {clearingScope === 'failed' ? 'Clearing…' : 'Clear failed'}
              </Button>
            {:else}
              <span class="act-section-count act-section-count-danger">
                {unresolvedFailed.length}
              </span>
            {/if}
          </div>
          <div class="act-list">
            {#each unresolvedFailed as job (job.id)}
              {@render finishedJobRow(job, 1, 'attention')}
            {/each}
          </div>
        </section>
      {/if}

      {#if recentGroups.length > 0}
        <section
          class="act-section"
          class:act-section-divided={hasWorkers || active.length > 0 || unresolvedFailed.length > 0}
          aria-labelledby="act-recent-heading"
        >
          <div class="act-section-head">
            <h3 id="act-recent-heading" class="act-section-title">Recent</h3>
            <span class="act-section-count">{filteredRecentGroups.length}</span>
          </div>

          {#if showRecentFilter}
            <div class="act-filter">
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

          <div class="act-list">
            {#each visibleGroups as { job, count } (job.id)}
              {@render finishedJobRow(job, count, 'recent')}
            {/each}
          </div>

          {#if filteredRecentGroups.length > RECENT_LIMIT}
            <div class="act-more">
              <Button variant="ghost" onclick={() => (showAll = !showAll)}>
                {showAll ? 'Show fewer' : `Show older (${hiddenRecentCount} more)`}
              </Button>
            </div>
          {/if}
        </section>
      {/if}
    {/if}
  </Dialog>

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
    onafterconfirm={handleAfterClearConfirm}
  />

  <ConfirmDialog
    bind:open={clearConfirmOpen}
    title={clearCopy.title}
    message={clearCopy.message}
    confirmLabel={clearCopy.confirmLabel}
    cancelLabel={clearCopy.cancelLabel}
    tone="danger"
    onconfirm={confirmClearJobs}
    onafterconfirm={handleAfterClearConfirm}
  />
</div>

<style>
  .act-sheet-scope {
    display: contents;
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .act-focus-slot {
    display: contents;
  }

  .act-sr-only {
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

  .act-section-divided {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .act-section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    margin-bottom: var(--space-2);
  }

  .act-section-heading {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
    min-width: 0;
  }

  .act-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .act-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .act-section-count-danger {
    font-weight: var(--weight-medium);
    color: var(--color-danger);
  }

  .act-filter {
    margin-bottom: var(--space-2);
  }

  .act-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .act-empty-spaced {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .act-list {
    display: flex;
    flex-direction: column;
  }

  .act-row {
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    min-width: 0;
  }

  .act-row:first-child {
    padding-top: var(--space-2);
  }

  .act-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .act-worker-row {
    gap: var(--space-1);
  }

  .act-job-link {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    width: 100%;
    min-width: 0;
    min-height: var(--tap-min);
    margin: calc(var(--space-1) * -1) 0;
    padding: var(--space-1) 0;
    border-radius: var(--radius-sm);
    color: inherit;
    text-decoration: none;
    cursor: pointer;
    touch-action: manipulation;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .act-job-link:active {
    opacity: var(--opacity-press);
  }

  .act-job-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .act-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
    min-width: 0;
    width: 100%;
  }

  .act-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
    min-height: calc(var(--text-base) * var(--leading-snug));
  }

  .act-chevron {
    display: inline-flex;
    align-items: center;
    color: var(--color-ink-tertiary);
    transition: color var(--duration-press) var(--ease-out);
  }

  .act-text {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1;
  }

  .act-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .act-item-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .act-item-msg {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .act-msg-danger {
    color: var(--color-danger);
  }

  .act-status {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .act-status-danger {
    color: var(--color-danger);
  }

  .act-bar {
    padding: var(--space-1) 0;
  }

  .act-actions {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2) var(--space-3);
    flex-wrap: wrap;
  }

  .act-action-buttons {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  .act-more {
    margin-top: var(--space-3);
    display: flex;
    justify-content: center;
  }

  .act-tabular {
    font-variant-numeric: tabular-nums;
  }

  @media (hover: hover) and (pointer: fine) {
    .act-job-link:hover .act-item-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }

    .act-job-link:hover .act-chevron {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .act-job-link,
    .act-chevron {
      transition-duration: 0.01ms;
    }
  }
</style>
