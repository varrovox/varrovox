import type { BookSummary, JobRow, SeriesSummary } from './api';

export interface ActivityJobParams {
  hasParams: boolean;
  sourceTitle: string;
  seriesSlug: string;
  slugs: string[];
}

export interface JobTarget {
  /** In-app route path starting with '/'. */
  path: string;
  /** Hash href suitable for <a href={...}>. */
  href: string;
  /** Plain-language destination name for assistive text and tooltips. */
  destinationLabel: string;
}

export interface JobTargetContext {
  isAdmin: boolean;
  knownBookSlugs: ReadonlySet<string>;
  knownSeriesSlugs?: ReadonlySet<string>;
  resolveRenamedSeriesPath?: (path: string) => string | null;
}

export type ActivityBookSummary = Pick<BookSummary, 'slug' | 'title' | 'subtitle' | 'series'>;

export interface JobTitleContext {
  booksBySlug: ReadonlyMap<string, ActivityBookSummary>;
  seriesBySlug?: ReadonlyMap<string, Pick<SeriesSummary, 'slug' | 'name'>>;
  resolveRenamedSeriesPath?: (path: string) => string | null;
  formatBookTitle?: (book: ActivityBookSummary) => string;
}

/**
 * Extract the routing/display fields from a job's `params_json`.
 * Non-admin `/api/jobs` responses strip `params_json` to avoid leaking filesystem paths.
 */
export function parseActivityJobParams(job: Pick<JobRow, 'params_json'>): ActivityJobParams {
  if (!job.params_json) {
    return { hasParams: false, sourceTitle: '', seriesSlug: '', slugs: [] };
  }
  try {
    const raw = JSON.parse(job.params_json);
    if (!raw || typeof raw !== 'object') {
      return { hasParams: false, sourceTitle: '', seriesSlug: '', slugs: [] };
    }
    const sourceTitle = typeof raw.source_title === 'string' ? raw.source_title.trim() : '';
    const seriesSlug = typeof raw.series_slug === 'string' ? raw.series_slug.trim() : '';
    const slugs = Array.isArray(raw.slugs)
      ? raw.slugs
          .filter((s: unknown): s is string => typeof s === 'string' && s.trim().length > 0)
          .map((s: string) => s.trim())
      : [];
    return { hasParams: true, sourceTitle, seriesSlug, slugs };
  } catch {
    return { hasParams: false, sourceTitle: '', seriesSlug: '', slugs: [] };
  }
}

function decodeSlugFromSeriesPath(path: string): string | null {
  const m = /^\/series\/([^/]+)$/.exec(path);
  if (!m) return null;
  try {
    return decodeURIComponent(m[1]);
  } catch {
    return m[1];
  }
}

function resolveCurrentSeriesSlug(
  seriesSlug: string,
  knownSeriesSlugs?: ReadonlySet<string>,
  resolveRenamedSeriesPath?: (path: string) => string | null
): string | null {
  const clean = seriesSlug.trim();
  if (!clean) return null;
  const rawPath = `/series/${encodeURIComponent(clean)}`;
  const movedPath = resolveRenamedSeriesPath?.(rawPath) ?? null;
  const candidate = (movedPath ? decodeSlugFromSeriesPath(movedPath) : null) || clean;
  if (knownSeriesSlugs && !knownSeriesSlugs.has(candidate)) {
    return null;
  }
  return candidate;
}

function bookTargetForKind(slug: string, kind: string, isAdmin: boolean): JobTarget {
  const enc = encodeURIComponent(slug);
  if (!isAdmin) {
    const path = `/books/${enc}`;
    return { path, href: `#${path}`, destinationLabel: 'book' };
  }
  switch (kind) {
    case 'render':
    case 'align': {
      const path = `/books/${enc}/manage/audio`;
      return { path, href: `#${path}`, destinationLabel: 'Narration and audio' };
    }
    case 'scan':
    case 'prep_ai': {
      const path = `/books/${enc}/studio`;
      return { path, href: `#${path}`, destinationLabel: 'Narration studio' };
    }
    case 'package':
    case 'enrich_metadata': {
      const path = `/books/${enc}/manage`;
      return { path, href: `#${path}`, destinationLabel: 'Book settings' };
    }
    case 'extract':
    case 'import_audio':
    default: {
      const path = `/books/${enc}`;
      return { path, href: `#${path}`, destinationLabel: 'book' };
    }
  }
}

/**
 * Resolve the in-app URL a job row in Activity and jobs should navigate to, or null
 * when the job is library-wide, multi-book, not yet associated with a book, or refers
 * to an entity no longer in the library.
 */
export function resolveJobTarget(
  job: Pick<JobRow, 'kind' | 'book_slug' | 'params_json'>,
  ctx: JobTargetContext
): JobTarget | null {
  const params = parseActivityJobParams(job);
  const rawSlug = (job.book_slug || '').trim();

  if (job.kind === 'enrich_metadata') {
    if (params.seriesSlug) {
      const resolvedSeries = resolveCurrentSeriesSlug(
        params.seriesSlug,
        ctx.knownSeriesSlugs,
        ctx.resolveRenamedSeriesPath
      );
      if (!resolvedSeries) return null;
      const path = `/series/${encodeURIComponent(resolvedSeries)}`;
      return { path, href: `#${path}`, destinationLabel: 'series' };
    }
    if (params.hasParams) {
      if (params.slugs.length === 1) {
        const bookSlug = params.slugs[0];
        if (!ctx.knownBookSlugs.has(bookSlug)) return null;
        return bookTargetForKind(bookSlug, job.kind, ctx.isAdmin);
      }
      // Library-wide or multi-book metadata enrichment has no single book destination.
      return null;
    }
    // Non-admin responses strip params_json; only link when a real book matches.
    if (!rawSlug || rawSlug === 'library' || !ctx.knownBookSlugs.has(rawSlug)) {
      return null;
    }
    return bookTargetForKind(rawSlug, job.kind, ctx.isAdmin);
  }

  if (!rawSlug || !ctx.knownBookSlugs.has(rawSlug)) {
    return null;
  }
  return bookTargetForKind(rawSlug, job.kind, ctx.isAdmin);
}

/**
 * Resolve the display title for a job row in Activity and jobs.
 */
export function resolveJobTitle(
  job: Pick<JobRow, 'kind' | 'book_slug' | 'params_json'>,
  ctx: JobTitleContext
): string {
  const params = parseActivityJobParams(job);
  const rawSlug = (job.book_slug || '').trim();

  if (job.kind === 'enrich_metadata') {
    if (params.seriesSlug) {
      const seriesSlugs = ctx.seriesBySlug ? new Set(ctx.seriesBySlug.keys()) : undefined;
      const resolved = resolveCurrentSeriesSlug(
        params.seriesSlug,
        seriesSlugs,
        ctx.resolveRenamedSeriesPath
      );
      if (resolved && ctx.seriesBySlug?.has(resolved)) {
        const s = ctx.seriesBySlug.get(resolved)!;
        if (s.name) return s.name;
      }
      return params.sourceTitle || params.seriesSlug || 'Library';
    }
    if (params.hasParams && params.slugs.length !== 1) {
      return params.sourceTitle || 'Library';
    }
  }

  const bookSlug =
    job.kind === 'enrich_metadata' && params.slugs.length === 1 ? params.slugs[0] : rawSlug;
  if (bookSlug && ctx.booksBySlug.has(bookSlug)) {
    const b = ctx.booksBySlug.get(bookSlug)!;
    return ctx.formatBookTitle?.(b) || b.title;
  }
  return params.sourceTitle || rawSlug || 'Library';
}

export interface ActivityJobGroup {
  job: JobRow;
  count: number;
}

export interface PartitionedActivityJobs {
  active: JobRow[];
  unresolvedFailed: JobRow[];
  recentGroups: ActivityJobGroup[];
  recentFailedGroups: ActivityJobGroup[];
  finishedCount: number;
  failedCount: number;
}

/**
 * Unresolved failed jobs: failures that have not been superseded by any newer
 * job of the same kind on the same book (so a retry that succeeds, is running,
 * or fails again replaces the older failure). Shared by TopBar/ManageSheet
 * badges and ActivitySheet.
 */
export function findUnresolvedFailedJobs(jobs: readonly JobRow[]): JobRow[] {
  return jobs.filter(
    (j, i) =>
      j.status === 'failed' &&
      !jobs.slice(0, i).some((n) => n.kind === j.kind && n.book_slug === j.book_slug)
  );
}

/**
 * Collapse back-to-back successful runs of the same job kind on the same book
 * into a single grouped row while keeping failures and cancellations distinct.
 */
export function groupFinishedJobs(finished: readonly JobRow[]): ActivityJobGroup[] {
  const out: ActivityJobGroup[] = [];
  for (const job of finished) {
    const last = out[out.length - 1];
    if (
      last &&
      job.status === 'done' &&
      last.job.status === 'done' &&
      last.job.kind === job.kind &&
      last.job.book_slug === job.book_slug
    ) {
      last.count++;
    } else {
      out.push({ job, count: 1 });
    }
  }
  return out;
}

/**
 * Split the job list into active jobs, unresolved failures (pinned to Needs attention),
 * and remaining recent history (with its historical-failures subset for filtering).
 */
export function partitionActivityJobs(jobs: readonly JobRow[]): PartitionedActivityJobs {
  const active = jobs.filter((j) => j.status === 'running' || j.status === 'queued');
  const unresolvedFailed = findUnresolvedFailedJobs(jobs);
  const unresolvedIds = new Set(unresolvedFailed.map((j) => j.id));
  const recentFinished = jobs.filter(
    (j) => j.status !== 'running' && j.status !== 'queued' && !unresolvedIds.has(j.id)
  );
  const recentGroups = groupFinishedJobs(recentFinished);
  const recentFailedGroups = recentGroups.filter((g) => g.job.status === 'failed');
  const finishedCount = jobs.length - active.length;
  const failedCount = jobs.filter((j) => j.status === 'failed').length;
  return { active, unresolvedFailed, recentGroups, recentFailedGroups, finishedCount, failedCount };
}

/**
 * Confirm before cancelling an already-running render, audiobook sync, or any
 * running job that has made measurable progress, so a stray tap never kills
 * long-running work unexpectedly. Queued jobs cancel immediately.
 */
export function needsCancelConfirmation(
  job: Pick<JobRow, 'kind' | 'status' | 'progress_pct'>
): boolean {
  if (job.status !== 'running') return false;
  return job.kind === 'render' || job.kind === 'align' || (job.progress_pct || 0) > 0;
}

export interface CancelConfirmCopy {
  title: string;
  message: string;
  confirmLabel: string;
  cancelLabel: string;
}

export function cancelConfirmCopy(
  job: Pick<JobRow, 'kind' | 'progress_pct'>,
  title: string
): CancelConfirmCopy {
  const cleanTitle = title.trim();
  if (job.kind === 'render') {
    return {
      title: 'Stop generating audio?',
      message: cleanTitle
        ? `Stop audio generation for “${cleanTitle}”? Completed chapters stay saved, and you can retry later to resume.`
        : 'Completed chapters stay saved, and you can retry later to resume.',
      confirmLabel: 'Stop job',
      cancelLabel: 'Keep running',
    };
  }
  if (job.kind === 'align') {
    return {
      title: 'Stop syncing audiobook?',
      message: cleanTitle
        ? `Stop syncing “${cleanTitle}”? You can retry later to finish alignment.`
        : 'You can retry later to finish alignment.',
      confirmLabel: 'Stop job',
      cancelLabel: 'Keep running',
    };
  }
  return {
    title: 'Stop this job?',
    message: cleanTitle
      ? `Stop the running job for “${cleanTitle}”? You can retry it later from Activity.`
      : 'You can retry it later from Activity.',
    confirmLabel: 'Stop job',
    cancelLabel: 'Keep running',
  };
}

export type ClearJobsScope = 'all' | 'failed';

export interface ClearJobsConfirmCopy {
  title: string;
  message: string;
  confirmLabel: string;
  cancelLabel: string;
}

export function clearJobsConfirmCopy(
  scope: ClearJobsScope,
  counts: { active: number; failed: number }
): ClearJobsConfirmCopy {
  const keepActive = counts.active > 0;
  if (scope === 'failed') {
    return {
      title: 'Clear failed jobs?',
      message: keepActive
        ? 'Removes all failed jobs from activity. Running and queued jobs stay as they are, and your books and audio are not affected.'
        : 'Removes all failed jobs from activity. Your books and audio are not affected.',
      confirmLabel: 'Clear failed',
      cancelLabel: 'Keep',
    };
  }
  const subject = counts.failed > 0 ? 'finished and failed jobs' : 'finished jobs';
  return {
    title: 'Clear activity?',
    message: keepActive
      ? `Removes all ${subject} from activity. Running and queued jobs stay as they are, and your books and audio are not affected.`
      : `Removes all ${subject} from activity. Your books and audio are not affected.`,
    confirmLabel: 'Clear activity',
    cancelLabel: 'Keep',
  };
}

export function formatClearJobsToast(scope: ClearJobsScope, removed: number): string {
  if (removed <= 0) return 'Nothing to clear';
  if (scope === 'failed') {
    return removed === 1 ? 'Cleared 1 failed job' : `Cleared ${removed} failed jobs`;
  }
  return removed === 1 ? 'Cleared 1 job' : `Cleared ${removed} jobs`;
}

export function cancelQueuedConfirmCopy(
  queuedCount: number,
  runningCount: number
): ClearJobsConfirmCopy {
  const subject = queuedCount === 1 ? '1 waiting job' : `${queuedCount} waiting jobs`;
  const runningNote =
    runningCount > 0
      ? ' Any currently running job keeps going, and your books and audio are not affected.'
      : ' Your books and audio are not affected.';
  return {
    title: queuedCount === 1 ? 'Cancel waiting job?' : `Cancel ${queuedCount} waiting jobs?`,
    message: `Stops ${subject} from starting.${runningNote}`,
    confirmLabel: 'Cancel waiting',
    cancelLabel: 'Keep waiting',
  };
}

export function formatCancelQueuedToast(cancelled: number): string {
  if (cancelled <= 0) return 'No waiting jobs to cancel';
  return cancelled === 1 ? 'Cancelled 1 waiting job' : `Cancelled ${cancelled} waiting jobs`;
}

function isActiveJobStatus(status: JobRow['status']): boolean {
  return status === 'running' || status === 'queued';
}

function cmpActiveJobOrder(a: JobRow, b: JobRow): number {
  const aRun = a.status === 'running' ? 0 : 1;
  const bRun = b.status === 'running' ? 0 : 1;
  if (aRun !== bRun) return aRun - bRun;
  const aPrio = a.priority ? 1 : 0;
  const bPrio = b.priority ? 1 : 0;
  if (aPrio !== bPrio) return bPrio - aPrio;
  if (a.created_at !== b.created_at) return a.created_at < b.created_at ? -1 : 1;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}

function cmpFinishedJobOrder(a: JobRow, b: JobRow): number {
  if (a.created_at !== b.created_at) return a.created_at > b.created_at ? -1 : 1;
  return a.id > b.id ? -1 : a.id < b.id ? 1 : 0;
}

/**
 * Merge one or more updated jobs into the client job list without ever dropping
 * active (running or queued) jobs when large batches (>50) are queued. Active jobs
 * stay ordered (running first, then queued in priority/FIFO order) ahead of up to
 * `maxFinished` most recent completed/failed/cancelled jobs.
 */
export function upsertJobList(
  jobs: readonly JobRow[],
  incoming: JobRow | readonly JobRow[],
  maxFinished = 50
): JobRow[] {
  const items = Array.isArray(incoming) ? incoming : [incoming];
  if (items.length === 0) return [...jobs];
  const byId = new Map<string, JobRow>();
  for (const j of jobs) byId.set(j.id, j);
  for (const j of items) byId.set(j.id, j);

  const active: JobRow[] = [];
  const finished: JobRow[] = [];
  for (const j of byId.values()) {
    if (isActiveJobStatus(j.status)) active.push(j);
    else finished.push(j);
  }
  active.sort(cmpActiveJobOrder);
  finished.sort(cmpFinishedJobOrder);
  return [...active, ...finished.slice(0, Math.max(0, maxFinished))];
}
