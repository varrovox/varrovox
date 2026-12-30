import type { AlignmentChapter, BookDetail, ChapterStatus } from './api';
import { isAlignmentChapterSavedLocally } from './audioClips.ts';
import {
  fmtClockMs,
  fmtDuration,
  fmtFinishedRelative,
  isAudioOnlyBook,
  isImportedBook,
  isReadyToSyncBook,
} from './format.ts';
import type { IconName } from './ui/icons';

export { fmtClockMs as formatChapterClock };

export type ChapterFilter = 'all' | 'rendered' | 'unrendered';

export interface BookFlags {
  isImported: boolean;
  hasEPUB: boolean;
  isAudioOnly: boolean;
  isFinished: boolean;
  needsExtract: boolean;
  isReadyToSync: boolean;
  isZeroCopySynced: boolean;
  isLegacy: boolean;
  unrenderedCount: number;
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

export interface BookEPUBDownloadState {
  visible: boolean;
  disabled: boolean;
  href: string;
  title: string;
}

function isFinishedBook(detail: BookDetail | null): boolean {
  return Boolean(detail?.progress?.finished_at);
}

export function computeBookFlags(detail: BookDetail | null): BookFlags {
  if (!detail) {
    return {
      isImported: false,
      hasEPUB: false,
      isAudioOnly: false,
      isFinished: false,
      needsExtract: false,
      isReadyToSync: false,
      isZeroCopySynced: false,
      isLegacy: false,
      unrenderedCount: 0,
    };
  }
  const s = detail.summary;
  const chapters = detail.chapters || [];
  const isImported = isImportedBook(s) || isImportedBook(detail.config);
  const isLegacy = Boolean(s.is_legacy);
  const hasEPUB = Boolean(s.has_epub !== false && !isLegacy);
  const isAudioOnly = isAudioOnlyBook(s);
  const isFinished = isFinishedBook(detail);
  const needsExtract = Boolean(s.has_epub && s.epub_extracted === false);
  const hasExternalAudio = Boolean(s.has_external_audio || (detail.external_audio_tracks || 0) > 0);
  const isReadyToSync = isReadyToSyncBook({
    has_epub: hasEPUB,
    has_external_audio: hasExternalAudio,
    has_alignment: s.has_alignment,
  });
  const isZeroCopySynced = Boolean(hasEPUB && detail.zero_copy_aligned && s.has_alignment);
  const unrenderedCount = chapters.filter((c) => !c.rendered).length;

  return {
    isImported,
    hasEPUB,
    isAudioOnly,
    isFinished,
    needsExtract,
    isReadyToSync,
    isZeroCopySynced,
    isLegacy,
    unrenderedCount,
  };
}

/**
 * Primary CTA label chain in sentence case.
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
    facts.push(fmtDuration(detail.summary.total_duration_ms));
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
    const rel = fmtFinishedRelative(detail.progress?.finished_at, nowMs);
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
    const posStr = fmtClockMs(positionMs, false);
    const durStr = fmtClockMs(chapterDurationMs, true);
    heroClock = `${posStr} of ${durStr}`;
    chapterStateLine = `Paused at ${posStr} of ${durStr}`;
  } else if (chapter?.rendered && positionMs > 0) {
    const posStr = fmtClockMs(positionMs, false);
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

function isChapterSavedLocally(
  audioFile: string | undefined,
  hasOfflineRecord: boolean,
  savedAudioFiles: ReadonlySet<string>,
  alignmentChapter?: AlignmentChapter | null
): boolean {
  if (!hasOfflineRecord) return false;
  if (alignmentChapter) {
    return isAlignmentChapterSavedLocally(alignmentChapter, savedAudioFiles);
  }
  if (!audioFile) return false;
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
    alignmentChapter?: AlignmentChapter | null;
  }
): ChapterAvailability {
  const savedLocally = isChapterSavedLocally(
    ch.audio_file,
    opts.hasOfflineRecord,
    opts.savedAudioFiles,
    opts.alignmentChapter
  );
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

export function bookEPUBDownloadHref(slug: string): string {
  return `/api/books/${encodeURIComponent(slug)}/exports/original`;
}

export function computeBookEPUBDownload(
  detail: BookDetail | null,
  isOffline = false
): BookEPUBDownloadState {
  if (!detail) {
    return { visible: false, disabled: true, href: '', title: '' };
  }
  const flags = computeBookFlags(detail);
  if (!flags.hasEPUB) {
    return { visible: false, disabled: true, href: '', title: '' };
  }
  const missing = Boolean(detail.summary.missing);
  const disabled = isOffline || missing;
  const title = missing
    ? 'Ebook file is missing from the library'
    : isOffline
      ? 'Reconnect to download this ebook'
      : 'Download EPUB to this device';
  return {
    visible: true,
    disabled,
    href: bookEPUBDownloadHref(detail.summary.slug),
    title,
  };
}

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

  if (flags.hasEPUB && !detail.summary.missing) {
    rows.push({
      id: 'original',
      title: 'Original EPUB',
      subtitle: 'Standard ebook file for any reader app',
      href: bookEPUBDownloadHref(detail.summary.slug),
    });
  }

  return rows;
}
