import type { AdminActivityEntry, AdminPopularBook } from './api/types.ts';

export function formatDeviceLabel(device?: string | null): string {
  const clean = (device || '').trim();
  if (!clean || clean.toLowerCase() === 'varrovox') return 'Varrovox';
  return clean;
}

export function formatActivityProgress(
  entry: Pick<AdminActivityEntry, 'finished_at' | 'percent' | 'chapter_title' | 'chapter_index' | 'mode'>,
  includeMode = false
): string {
  if (entry.finished_at) return 'Finished';
  const parts: string[] = [];
  if (includeMode && entry.mode) {
    parts.push(entry.mode === 'listening' ? 'Listening' : 'Reading');
  }
  if (entry.chapter_title) {
    parts.push(entry.chapter_title);
  } else if (entry.chapter_index > 0) {
    parts.push(`Ch. ${entry.chapter_index}`);
  }
  if (entry.percent > 0) {
    parts.push(`${entry.percent}%`);
  }
  return parts.length > 0 ? parts.join(' · ') : 'Started';
}

export function formatPopularReaders(
  book: Pick<AdminPopularBook, 'total_readers' | 'active_readers' | 'finished_readers'>
): string {
  const total = book.total_readers;
  const base = `${total} ${total === 1 ? 'reader' : 'readers'}`;
  const detail: string[] = [];
  if (book.active_readers > 0) detail.push(`${book.active_readers} reading`);
  if (book.finished_readers > 0) detail.push(`${book.finished_readers} finished`);
  return detail.length > 0 ? `${base} · ${detail.join(', ')}` : base;
}

export function formatAuthModeLabel(mode?: string | null): string {
  if (mode === 'local') return 'Built-in accounts';
  if (mode === 'cloudflare') return 'Cloudflare Access';
  if (mode === 'proxy') return 'Reverse proxy header';
  return 'Local mode · no sign-in';
}

export function totalAdminAttentionCount(counts: {
  failedJobs: number;
  pendingRequests: number;
  pendingMatches: number;
  unresolvedFlags: number;
}): number {
  return (
    Math.max(0, counts.failedJobs) +
    Math.max(0, counts.pendingRequests) +
    Math.max(0, counts.pendingMatches) +
    Math.max(0, counts.unresolvedFlags)
  );
}
