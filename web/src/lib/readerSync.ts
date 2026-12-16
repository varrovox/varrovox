import type { AlignmentChapter, AlignmentSegment } from './api';

// Acoustic onset in Kokoro's ISTFTNet vocoder starts ~20-100ms before the nominal
// pred_dur boundary (preceded by ~500ms of trailing silence), and browser/iOS audio
// decoders add ~80-120ms of seek ramp when jumping mid-playback.
// Imported human audiobooks use exact CTC onset boundaries with shorter inter-sentence
// pauses, so a tighter pre-roll avoids catching the trailing syllable of the prior sentence.
const SEEK_PREROLL_MS = 180;
const IMPORTED_SEEK_PREROLL_MS = 65;
export const HIGHLIGHT_LEAD_MS = 60;

export function seekStartMSForSeg(chapter: AlignmentChapter, seg: AlignmentSegment, isImported = false): number {
  const raw = seg.start_ms;
  if (raw <= 0) return 0;
  const preroll = isImported ? IMPORTED_SEEK_PREROLL_MS : SEEK_PREROLL_MS;
  const segs = chapter.segments;
  const idx = segs.indexOf(seg);
  let minBound = 0;
  if (idx > 0) {
    const prev = segs[idx - 1];
    const prevDur = Math.max(0, raw - prev.start_ms);
    // Never step back into a very short preceding sentence, while granting the full
    // silence lead-in for normal sentences.
    minBound = prev.start_ms + Math.min(270, Math.round(prevDur * 0.6));
    if (isImported && prev.end_ms > minBound && prev.end_ms <= raw) {
      minBound = prev.end_ms;
    }
  }
  return Math.max(minBound, raw - preroll);
}

/**
 * Find the active alignment segment at playback time `ms` (applying HIGHLIGHT_LEAD_MS).
 * Uses an O(1) hint check followed by O(log N) binary search so 60 fps ticks stay fast
 * even in long chapters.
 */
export function findSegmentAtTime(
  chapter: AlignmentChapter,
  ms: number,
  hintIdx = -1
): { seg: AlignmentSegment; index: number } | null {
  const segs = chapter.segments;
  const n = segs.length;
  if (!n) return null;
  const probe = ms + HIGHLIGHT_LEAD_MS;
  if (probe < segs[0].start_ms) return { seg: segs[0], index: 0 };

  // Fast path: check cached index and its immediate successor (covers ~99% of ticks)
  if (hintIdx >= 0 && hintIdx < n) {
    const nextStart = hintIdx + 1 < n ? segs[hintIdx + 1].start_ms : Infinity;
    if (probe >= segs[hintIdx].start_ms && probe < nextStart) {
      return { seg: segs[hintIdx], index: hintIdx };
    }
    if (hintIdx + 1 < n) {
      const nextNext = hintIdx + 2 < n ? segs[hintIdx + 2].start_ms : Infinity;
      if (probe >= segs[hintIdx + 1].start_ms && probe < nextNext) {
        return { seg: segs[hintIdx + 1], index: hintIdx + 1 };
      }
    }
  }

  // Binary search for largest i with segs[i].start_ms <= probe
  let lo = 0;
  let hi = n - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (segs[mid].start_ms <= probe) {
      lo = mid;
    } else {
      hi = mid - 1;
    }
  }
  return { seg: segs[lo], index: lo };
}

export function formatRemainingClock(currentSec: number, durationSec: number, playbackRate = 1.0): string {
  if (!Number.isFinite(durationSec) || durationSec <= 0) return '0:00';
  const rate = Number.isFinite(playbackRate) && playbackRate > 0 ? playbackRate : 1.0;
  // Derive from the same whole-second floor that `fmtClock` displays so
  // displayed elapsed + displayed remaining === displayed total at 1×.
  const totalWhole = Math.floor(durationSec);
  const clampedCur = Number.isFinite(currentSec) ? Math.max(0, Math.min(currentSec, durationSec)) : 0;
  const elapsedWhole = Math.min(totalWhole, Math.floor(clampedCur));
  const rawRemWhole = Math.max(0, totalWhole - elapsedWhole);
  const remSec = rate === 1 ? rawRemWhole : Math.max(0, Math.round(rawRemWhole / rate));
  if (remSec <= 0) return '0:00';
  const h = Math.floor(remSec / 3600);
  const m = Math.floor((remSec % 3600) / 60);
  const s = remSec % 60;
  const pad = (v: number) => String(v).padStart(2, '0');
  return h > 0 ? `\u2212${h}:${pad(m)}:${pad(s)}` : `\u2212${m}:${pad(s)}`;
}

/**
 * The sentence a reader-side action such as "Bookmark sentence" applies to: the narrated
 * sentence while audio plays, otherwise the one on screen. A paused narration position can be
 * chapters away from the page being read, and its text is not loaded there.
 */
export function readingSentenceId(playing: boolean, activeSegId: string, visibleSegId: string): string {
  return playing ? activeSegId || visibleSegId : visibleSegId || activeSegId;
}

export type ReaderTogglePlayDecision =
  | 'restart-book'
  | 'advance-next-chapter'
  | 'jump-to-visible-segment'
  | 'resume-current'
  | 'play-from-visible';

/**
 * Decide what pressing Play from a paused state in `EpubReader` should do:
 * - If the book finished (or the final chapter ended) and the reader is still at the end,
 *   restart from the first playable chapter.
 * - If the current chapter ended (e.g. via end-of-chapter sleep) and a next playable chapter
 *   exists, advance to that chapter instead of replaying the ended chapter from 0:00.
 * - Otherwise preserve the 12-second same-chapter resume heuristic, or play from the visible sentence.
 */
export function resolveReaderTogglePlay(opts: {
  isBookFinished: boolean;
  chapterEndedAwaitingNext: boolean;
  audioEnded: boolean;
  hasActiveAudioOnVisibleChapter: boolean;
  currentSec: number;
  durationSec: number;
  visibleSegStartMS: number | null;
  hasNextPlayableChapter: boolean;
}): ReaderTogglePlayDecision {
  const movedAwayOnSameChapter =
    opts.visibleSegStartMS !== null && Math.abs(opts.visibleSegStartMS - opts.currentSec * 1000) > 12000;

  if (opts.isBookFinished) {
    if (!opts.hasActiveAudioOnVisibleChapter) return 'play-from-visible';
    if (movedAwayOnSameChapter) return 'jump-to-visible-segment';
    return 'restart-book';
  }

  const atChapterEnd =
    opts.chapterEndedAwaitingNext ||
    opts.audioEnded ||
    (opts.durationSec > 0 && opts.currentSec >= opts.durationSec - 0.15);

  if (atChapterEnd && opts.hasActiveAudioOnVisibleChapter && !movedAwayOnSameChapter) {
    return opts.hasNextPlayableChapter ? 'advance-next-chapter' : 'restart-book';
  }

  if (opts.hasActiveAudioOnVisibleChapter && opts.currentSec > 0) {
    return movedAwayOnSameChapter ? 'jump-to-visible-segment' : 'resume-current';
  }

  return 'play-from-visible';
}

/**
 * Given the client rects of an active sentence span in foliate-js's multi-column
 * paginated layout, compute the 1-based page for the current playback progress
 * within the sentence.
 *
 * When a sentence wraps across a page break, each page is weighted by the total
 * inline width of its line boxes so the page turns right as playback reaches the
 * continuation on the next page rather than waiting for the next sentence.
 */
export function targetPageForWrappedSpan(
  rects: ReadonlyArray<{ left: number; width: number; height: number }>,
  pageSize: number,
  progress: number
): { firstPage: number; targetPage: number; spansMultiplePages: boolean } {
  if (!(pageSize > 0) || !rects.length) {
    return { firstPage: -1, targetPage: -1, spansMultiplePages: false };
  }
  const widthByPage = new Map<number, number>();
  let totalWidth = 0;
  for (const r of rects) {
    if (!(r.width > 0 && r.height > 0)) continue;
    const page = Math.floor(r.left / pageSize) + 1;
    widthByPage.set(page, (widthByPage.get(page) || 0) + r.width);
    totalWidth += r.width;
  }
  if (widthByPage.size === 0 || !(totalWidth > 0)) {
    return { firstPage: -1, targetPage: -1, spansMultiplePages: false };
  }
  const pages = Array.from(widthByPage.keys()).sort((a, b) => a - b);
  const firstPage = pages[0];
  if (pages.length === 1) {
    return { firstPage, targetPage: firstPage, spansMultiplePages: false };
  }
  const p = Math.min(1, Math.max(0, Number.isFinite(progress) ? progress : 0));
  let cumWidth = 0;
  for (let i = 0; i < pages.length; i++) {
    const page = pages[i];
    cumWidth += widthByPage.get(page) || 0;
    if (i === pages.length - 1 || p < cumWidth / totalWidth) {
      return { firstPage, targetPage: page, spansMultiplePages: true };
    }
  }
  return { firstPage, targetPage: pages[pages.length - 1], spansMultiplePages: true };
}

const ALLOWED_EXTERNAL_LINK_PROTOCOLS = new Set(['https:', 'http:', 'mailto:']);

/**
 * Validate an external link href emitted by foliate-js before opening it.
 * Blocks non-web URI schemes (e.g. file:, javascript:, smb:, tel:) from untrusted EPUBs.
 */
export function sanitizeExternalLinkUrl(rawHref: unknown): string | null {
  if (typeof rawHref !== 'string') return null;
  const trimmed = rawHref.trim();
  if (!trimmed) return null;
  try {
    const parsed = new URL(trimmed);
    if (!ALLOWED_EXTERNAL_LINK_PROTOCOLS.has(parsed.protocol)) {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}
