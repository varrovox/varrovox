import type { BookDetail, ChapterStatus } from './api';
import { parseGenres } from './genre.ts';
import type { IconName } from './ui/icons';

export type ChapterFilter = 'all' | 'rendered' | 'unrendered';

export interface BookFlags {
  isImported: boolean;
  hasEPUB: boolean;
  isAudioOnly: boolean;
  isFinished: boolean;
  isExternal: boolean;
  needsExtract: boolean;
  hasExternalAudio: boolean;
  isReadyToSync: boolean;
  isZeroCopySynced: boolean;
  isLegacy: boolean;
  unrenderedCount: number;
  renderPct: number;
}

export interface HeroStatusInfo {
  icon: IconName;
  text: string;
}

export interface BookPositionInfo {
  percent: number | null;
  chapter: ChapterStatus | null;
  chapterIndex: number;
  totalChapters: number;
  positionMs: number;
  chapterDurationMs: number;
  chapterProgressPct: number;
  heroSummary: string;
  heroClock: string;
  chapterStateLine: string;
}

export interface ChapterAvailability {
  savedLocally: boolean;
  canListen: boolean;
  canOpen: boolean;
  audioUnavailableOffline: boolean;
}

export interface ReaderDownloadRow {
  id: 'readaloud' | 'm4b' | 'original';
  title: string;
  subtitle: string;
  href: string;
}

export function formatBookDuration(ms: number): string {
  if (!ms || ms <= 0) return '0m';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function formatChapterClock(ms: number, round = false): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0:00';
  const total = round ? Math.round(ms / 1000) : Math.floor(ms / 1000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

export function formatFinishedRelative(iso?: string, nowMs = Date.now()): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.round((nowMs - ts) / 1000));
  if (diffSec < 60) return 'just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay === 1) return 'yesterday';
  if (diffDay < 7) return `${diffDay} days ago`;
  const d = new Date(ts);
  const now = new Date(nowMs);
  const sameYear = d.getFullYear() === now.getFullYear();
  const formatted = d.toLocaleDateString(
    undefined,
    sameYear
      ? { month: 'short', day: 'numeric' }
      : { month: 'short', day: 'numeric', year: 'numeric' }
  );
  return `on ${formatted}`;
}

/**
 * Strip raw BISAC subject prefixes ("BUS050000 BUSINESS & ECONOMICS / Personal Finance / General")
 * and placeholders ("Audiobook", "#genre") to yield clean human-readable genre labels.
 */
export function prettyGenre(raw?: string): string {
  return parseGenres(raw).join(', ');
}

/**
 * Authoritative finished predicate matching legacy BookDetail.svelte:
 * relies strictly on `detail.progress?.finished_at` (never a potentially stale summary copy).
 */
export function isFinishedBook(detail: BookDetail | null): boolean {
  return Boolean(detail?.progress?.finished_at);
}

/**
 * Compute book-kind flags identically to legacy BookDetail.svelte (lines 97–100, 632–638).
 */
export function computeBookFlags(detail: BookDetail | null): BookFlags {
  if (!detail) {
    return {
      isImported: false,
      hasEPUB: false,
      isAudioOnly: false,
      isFinished: false,
      isExternal: false,
      needsExtract: false,
      hasExternalAudio: false,
      isReadyToSync: false,
      isZeroCopySynced: false,
      isLegacy: false,
      unrenderedCount: 0,
      renderPct: 0,
    };
  }
  const s = detail.summary;
  const chapters = detail.chapters || [];
  const isImported = s.audio_source === 'imported' || detail.config?.audio_source === 'imported';
  const isLegacy = Boolean(s.is_legacy);
  const hasEPUB = Boolean(s.has_epub !== false && !isLegacy);
  const isAudioOnly = Boolean(s.has_epub === false && !isLegacy && s.audio_source === 'imported');
  const isFinished = isFinishedBook(detail);
  const isExternal = s.origin === 'external';
  const needsExtract = Boolean(s.has_epub && s.epub_extracted === false);
  const hasExternalAudio = Boolean(s.has_external_audio || (detail.external_audio_tracks || 0) > 0);
  const isReadyToSync = Boolean(hasEPUB && hasExternalAudio && !s.has_alignment);
  const isZeroCopySynced = Boolean(hasEPUB && detail.zero_copy_aligned && s.has_alignment);
  const unrenderedCount = chapters.filter((c) => !c.rendered).length;
  const renderPct =
    chapters.length > 0 ? Math.round((s.rendered_chapters / chapters.length) * 100) : 0;

  return {
    isImported,
    hasEPUB,
    isAudioOnly,
    isFinished,
    isExternal,
    needsExtract,
    hasExternalAudio,
    isReadyToSync,
    isZeroCopySynced,
    isLegacy,
    unrenderedCount,
    renderPct,
  };
}

/**
 * Primary CTA label chain in sentence case (matches legacy BookDetail.svelte:1419–1434).
 * Returns null for legacy-format books (which have no primary action).
 */
export function primaryBookActionLabel(detail: BookDetail): string | null {
  const flags = computeBookFlags(detail);
  if (flags.isLegacy) return null;
  if (flags.isFinished) {
    return flags.isAudioOnly ? 'Listen again' : 'Read again';
  }
  if (detail.progress) {
    return 'Continue';
  }
  if (flags.isAudioOnly) {
    return 'Listen';
  }
  if (detail.summary.rendered_chapters > 0) {
    return 'Read and listen';
  }
  return 'Start reading';
}

/**
 * Duration · chapters facts line without genre (so BookScreen can render genres as links).
 */
export function buildHeroMetaFacts(detail: BookDetail): string[] {
  const flags = computeBookFlags(detail);
  const facts: string[] = [];
  if (detail.summary.total_duration_ms > 0) {
    facts.push(formatBookDuration(detail.summary.total_duration_ms));
  }
  const chapters = detail.chapters || [];
  const n = chapters.length;
  if (flags.isImported && flags.hasEPUB && flags.unrenderedCount > 0 && detail.summary.rendered_chapters > 0) {
    const r = detail.summary.rendered_chapters;
    facts.push(`${r} synced chapter${r === 1 ? '' : 's'}`);
  } else if (n > 0) {
    facts.push(`${n} chapter${n === 1 ? '' : 's'}`);
  }
  return facts;
}

/**
 * Duration · chapters · genre facts line (matches legacy BookDetail.svelte:1214–1227).
 */
export function buildHeroFacts(detail: BookDetail): string[] {
  const facts = buildHeroMetaFacts(detail);
  const genre = prettyGenre(detail.summary.genre);
  if (genre) facts.push(genre);
  return facts;
}

/**
 * Monochrome status line for the book hero.
 */
export function computeHeroStatus(detail: BookDetail, nowMs = Date.now()): HeroStatusInfo | null {
  const flags = computeBookFlags(detail);
  const s = detail.summary;
  const chapters = detail.chapters || [];

  if (s.missing) {
    return { icon: 'folder', text: 'File missing from library' };
  }

  if (flags.isFinished) {
    const rel = formatFinishedRelative(detail.progress?.finished_at, nowMs);
    return {
      icon: 'check',
      text: rel ? `Finished ${rel}` : 'Finished',
    };
  }

  if (!flags.isImported && chapters.length > 0 && s.rendered_chapters > 0 && s.rendered_chapters < chapters.length) {
    return {
      icon: 'headphones',
      text: `Audio for ${s.rendered_chapters} of ${chapters.length} chapters`,
    };
  }

  if (flags.isLegacy || flags.isAudioOnly) {
    return { icon: 'headphones', text: 'Audio only' };
  }

  if (flags.isReadyToSync) {
    return { icon: 'refresh', text: 'Ready to sync' };
  }

  if (
    flags.hasEPUB &&
    (flags.isZeroCopySynced ||
      flags.isImported ||
      s.has_alignment ||
      (chapters.length > 0 && s.rendered_chapters >= chapters.length))
  ) {
    return { icon: 'headphones', text: 'Synced' };
  }

  if (flags.hasEPUB) {
    return { icon: 'library', text: 'Text only' };
  }

  return null;
}

/**
 * Filter chapters by audio availability and search query (matches BookDetail.svelte:457–470).
 */
export function filterBookChapters(
  chapters: readonly ChapterStatus[],
  query: string,
  filter: ChapterFilter
): ChapterStatus[] {
  const q = query.trim().toLowerCase();
  return chapters.filter((ch) => {
    if (filter === 'rendered' && !ch.rendered) return false;
    if (filter === 'unrendered' && ch.rendered) return false;
    if (!q) return true;
    return (
      ch.title.toLowerCase().includes(q) ||
      String(ch.index).padStart(2, '0').includes(q) ||
      String(ch.index).includes(q)
    );
  });
}

/**
 * Current chapter predicate (matches BookDetail.svelte:1848).
 */
export function isCurrentChapter(detail: BookDetail | null, ch: ChapterStatus): boolean {
  if (!detail || !detail.progress) return false;
  const flags = computeBookFlags(detail);
  if (flags.isFinished) return false;
  return Boolean(detail.progress.chapter_file && detail.progress.chapter_file === ch.file);
}

/**
 * Whether a chapter precedes the current active chapter (steps down ink in the chapter index).
 */
export function isEarlierChapter(detail: BookDetail | null, ch: ChapterStatus): boolean {
  if (!detail || !detail.progress) return false;
  const flags = computeBookFlags(detail);
  if (flags.isFinished) return false;
  const cur = (detail.chapters || []).find((c) => c.file === detail.progress?.chapter_file);
  if (!cur) return false;
  return ch.index < cur.index;
}

/**
 * Compute reader position summary for the hero bar and active chapter row.
 * Returns null when there is no active in-progress reading position.
 */
export function computeBookPosition(detail: BookDetail | null): BookPositionInfo | null {
  if (!detail || !detail.progress) return null;
  const flags = computeBookFlags(detail);
  if (flags.isFinished) return null;

  const chapters = detail.chapters || [];
  const p = detail.progress;
  const chapter = p.chapter_file ? chapters.find((c) => c.file === p.chapter_file) ?? null : null;
  const totalChapters = chapters.length || detail.summary.chapter_count || 0;
  const summaryMatches = Boolean(
    p.updated_at &&
      detail.summary.progress?.updated_at &&
      detail.summary.progress.updated_at === p.updated_at
  );
  const chapterIndex =
    chapter?.index || (summaryMatches ? detail.summary.progress?.chapter_index || 0 : 0);

  let percent: number | null = null;
  if (summaryMatches && typeof detail.summary.progress?.percent === 'number') {
    percent = Math.max(0, Math.min(100, Math.round(detail.summary.progress.percent)));
  } else if (typeof p.percentage === 'number' && Number.isFinite(p.percentage)) {
    const rawPct = p.percentage <= 1 ? p.percentage * 100 : p.percentage;
    percent = Math.max(0, Math.min(100, Math.round(rawPct)));
  }

  const positionMs = Math.max(0, p.position_ms || 0);
  const chapterDurationMs = Math.max(0, chapter?.duration_ms || 0);
  const chapterProgressPct =
    chapterDurationMs > 0
      ? Math.max(0, Math.min(100, Math.round((positionMs / chapterDurationMs) * 100)))
      : 0;

  let heroSummary = '';
  if (chapterIndex > 0 && totalChapters > 0) {
    heroSummary =
      percent !== null
        ? `Ch. ${chapterIndex} of ${totalChapters} · ${percent}%`
        : `Ch. ${chapterIndex} of ${totalChapters}`;
  } else if (chapterIndex > 0) {
    heroSummary = percent !== null ? `Ch. ${chapterIndex} · ${percent}%` : `Ch. ${chapterIndex}`;
  } else if (percent !== null) {
    heroSummary = `${percent}%`;
  }

  let heroClock = '';
  let chapterStateLine = 'Current chapter';
  if (chapter?.rendered && positionMs > 0 && chapterDurationMs > 0) {
    const posStr = formatChapterClock(positionMs, false);
    const durStr = formatChapterClock(chapterDurationMs, true);
    heroClock = `${posStr} of ${durStr}`;
    chapterStateLine = `Paused at ${posStr} of ${durStr}`;
  } else if (chapter?.rendered && positionMs > 0) {
    const posStr = formatChapterClock(positionMs, false);
    heroClock = posStr;
    chapterStateLine = `Paused at ${posStr}`;
  }

  return {
    percent,
    chapter,
    chapterIndex,
    totalChapters,
    positionMs,
    chapterDurationMs,
    chapterProgressPct,
    heroSummary,
    heroClock,
    chapterStateLine,
  };
}

/**
 * Basename check against the locally cached offline audio file set (BookDetail.svelte:902–906).
 */
export function isChapterSavedLocally(
  audioFile: string | undefined,
  hasOfflineRecord: boolean,
  savedAudioFiles: ReadonlySet<string>
): boolean {
  if (!audioFile || !hasOfflineRecord) return false;
  const fname = audioFile.split('/').pop() || '';
  return Boolean(fname && savedAudioFiles.has(fname));
}

/**
 * Per-chapter listen/read availability: rendered and either online or saved locally.
 */
export function computeChapterAvailability(
  ch: ChapterStatus,
  opts: {
    isOffline: boolean;
    isLegacy: boolean;
    hasEPUB: boolean;
    hasOfflineRecord: boolean;
    savedAudioFiles: ReadonlySet<string>;
  }
): ChapterAvailability {
  const savedLocally = isChapterSavedLocally(ch.audio_file, opts.hasOfflineRecord, opts.savedAudioFiles);
  const canListen = Boolean(ch.rendered && (!opts.isOffline || savedLocally));
  const audioUnavailableOffline = Boolean(opts.isOffline && ch.rendered && !savedLocally);
  const canOpen = !opts.isLegacy && (opts.hasEPUB || !audioUnavailableOffline);
  return {
    savedLocally,
    canListen,
    canOpen,
    audioUnavailableOffline,
  };
}

/**
 * Reader-visible downloads matching legacy BookDetail.svelte (lines 2626–2729).
 */
export function computeReaderDownloads(detail: BookDetail): ReaderDownloadRow[] {
  const flags = computeBookFlags(detail);
  const slug = encodeURIComponent(detail.summary.slug);
  const rows: ReaderDownloadRow[] = [];

  if (flags.hasEPUB && detail.readaloud_path) {
    rows.push({
      id: 'readaloud',
      title: 'Read-along EPUB',
      subtitle: 'Text with synced audio',
      href: `/api/books/${slug}/exports/readaloud`,
    });
  }

  if (detail.m4b_path) {
    rows.push({
      id: 'm4b',
      title: 'Audiobook (M4B)',
      subtitle: detail.published_m4b_stale
        ? 'Audio updated — library copy is refreshing'
        : detail.published_m4b
          ? 'Published to external library'
          : 'For Audiobookshelf, Plex, Apple Books',
      href: `/api/books/${slug}/exports/m4b`,
    });
  }

  if (flags.hasEPUB) {
    rows.push({
      id: 'original',
      title: 'Original EPUB',
      subtitle: 'The file you added, unchanged',
      href: `/api/books/${slug}/exports/original`,
    });
  }

  return rows;
}
