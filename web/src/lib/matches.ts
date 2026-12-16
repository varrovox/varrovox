import { api, type BookDetail, type JobRow, type MatchSuggestionRow } from './api';
import { displayBookTitle } from './format';

export function removeAcceptedMatch(
  matches: readonly MatchSuggestionRow[],
  accepted: MatchSuggestionRow
): MatchSuggestionRow[] {
  return matches.filter(
    (x) =>
      x.id !== accepted.id &&
      x.epub_slug !== accepted.epub_slug &&
      x.audio_slug !== accepted.audio_slug
  );
}

export function formatMatchDismissMessage(m: MatchSuggestionRow | null | undefined): string {
  if (!m) return '';
  const epubTitle = m.epub_book
    ? displayBookTitle(m.epub_book.title, m.epub_book.subtitle, m.epub_book.series) ||
      m.epub_book.title ||
      m.epub_slug
    : m.epub_slug;
  const audioTitle = m.audio_book
    ? displayBookTitle(m.audio_book.title, m.audio_book.subtitle, m.audio_book.series) ||
      m.audio_book.title ||
      m.audio_slug
    : m.audio_slug;
  return `“${epubTitle}” and “${audioTitle}” will not be suggested as a pair again. You can still link them manually later from Narration and audio.`;
}

export interface AcceptMatchResult {
  ok: boolean;
  epub_slug: string;
  audio_slug: string;
  book?: BookDetail;
  job?: JobRow;
  sync_error?: string;
}

export async function acceptSuggestedMatch(
  m: MatchSuggestionRow,
  opts: {
    isCancelled?: () => boolean;
    onNotify: (msg: string, isErr?: boolean) => void;
    onJobCreated?: (job: JobRow) => void;
  }
): Promise<AcceptMatchResult | null> {
  const res = await api.acceptMatch(m.id, { sync: true });
  if (opts.isCancelled?.()) return null;
  if (res.job) opts.onJobCreated?.(res.job);
  if (res.sync_error) {
    opts.onNotify(`Linked, but sync could not start: ${res.sync_error}`, true);
  } else if (res.job) {
    opts.onNotify('Linked and syncing audiobook in the background.');
  } else {
    opts.onNotify('Linked. Ready to sync.');
  }
  return res;
}
