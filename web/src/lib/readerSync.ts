import type { AlignmentChapter, AlignmentSegment } from './api';

// Acoustic onset in Kokoro's ISTFTNet vocoder starts ~20-100ms before the nominal
// pred_dur boundary (preceded by ~500ms of trailing silence), and browser/iOS audio
// decoders add ~80-120ms of seek ramp when jumping mid-playback.
// Imported human audiobooks use exact CTC onset boundaries with shorter inter-sentence
// pauses, so a tighter pre-roll avoids catching the trailing syllable of the prior sentence.
export const SEEK_PREROLL_MS = 180;
export const IMPORTED_SEEK_PREROLL_MS = 65;
export const HIGHLIGHT_LEAD_MS = 60;

export type ShelfTab = 'library' | 'series' | 'authors' | 'collections';

export type AppRoute =
  | { name: 'shelf'; tab: ShelfTab }
  | { name: 'series'; slug: string; manage?: boolean }
  | { name: 'collection'; slug: string; manage?: boolean }
  | { name: 'author'; slug: string; manage?: boolean }
  | { name: 'book'; slug: string; manage?: boolean }
  | { name: 'studio'; slug: string }
  | { name: 'read'; slug: string; file: string; mode?: 'player' };

export function parseRouteHash(hash: string): AppRoute {
  const raw = (hash || '').replace(/^#/, '') || '/';
  const qIdx = raw.indexOf('?');
  const pathOnly = (qIdx >= 0 ? raw.slice(0, qIdx) : raw) || '/';
  const parts = pathOnly
    .split('/')
    .filter(Boolean)
    .map((p) => {
      try {
        return decodeURIComponent(p);
      } catch {
        return p;
      }
    });
  if (parts[0] === 'books' && parts[1]) {
    if (parts[2] === 'manage') return { name: 'book', slug: parts[1], manage: true };
    if (parts[2] === 'studio') return { name: 'studio', slug: parts[1] };
    if (parts[2] === 'player') {
      return { name: 'read', slug: parts[1], file: parts[3] || '', mode: 'player' };
    }
    if (parts[2] === 'read' || parts[2] === 'listen') {
      return { name: 'read', slug: parts[1], file: parts[3] || '' };
    }
    return { name: 'book', slug: parts[1] };
  }
  if (parts[0] === 'series') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'series', slug: parts[1], manage: true };
      return { name: 'series', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'series' };
  }
  if (parts[0] === 'collections') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'collection', slug: parts[1], manage: true };
      return { name: 'collection', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'collections' };
  }
  if (parts[0] === 'authors') {
    if (parts[1]) {
      if (parts[2] === 'manage') return { name: 'author', slug: parts[1], manage: true };
      return { name: 'author', slug: parts[1] };
    }
    return { name: 'shelf', tab: 'authors' };
  }
  return { name: 'shelf', tab: 'library' };
}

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
