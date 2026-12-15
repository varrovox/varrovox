import type { AlignmentChapter, AlignmentClip } from './api';

export const PLAYBACK_SPEED_KEY = 'varrovox_playback_speed_v1';
export const PLAYER_SPEED_KEY = 'varrovox_audio_player_speed_v1';
export const LEGACY_PLAYER_SPEED_KEY = 'e2a_audio_player_speed_v1';
export const PLAYER_SPEED_MIN = 0.5;
export const PLAYER_SPEED_MAX = 2.5;
export const PLAYER_SPEED_FINE_STEP = 0.05;
export const PLAYER_SPEED_STEPS = [0.85, 1.0, 1.15, 1.25, 1.5, 1.75, 2.0] as const;
export const SKIP_BACK_SECONDS = 15;
export const SKIP_FORWARD_SECONDS = 30;
export const SLEEP_TIMER_MINUTES = [10, 15, 30, 45, 60] as const;
export const SLEEP_FADE_WINDOW_MS = 5000;
export const SLEEP_MIN_VOLUME = 0.05;
export const PROGRESS_SAVE_INTERVAL_MS = 4000;
export const PLAY_BUSY_DELAY_MS = 400;

/** Tolerance (ms) for treating a clip start as contiguous with current playback. */
const CONTIGUOUS_TOLERANCE_MS = 60;
/** Margin (ms) matching audioClips.ts clip-end detection. */
const CLIP_END_MARGIN_MS = 40;

export type SleepMode = 'off' | 'timed' | 'chapter';

export interface BookPlaybackProgress {
  pct: number;
  remainingMS: number;
  doneMS: number;
  totalMS: number;
}

export type TrackPositionResolution =
  | {
      kind: 'same_chapter';
      chapterIdx: number;
      clipIdx: number;
      localMs: number;
      seekRequired: false;
    }
  | {
      kind: 'next_clip';
      chapterIdx: number;
      clipIdx: number;
      localMs: number;
      trackFile: string;
      trackMs: number;
      seekRequired: boolean;
    }
  | {
      kind: 'next_chapter';
      chapterIdx: number;
      clipIdx: number;
      localMs: number;
      trackFile: string;
      trackMs: number;
      seekRequired: boolean;
      crossedChapters: number[];
    }
  | {
      kind: 'sleep_chapter_end';
      chapterIdx: number;
      clipIdx: number;
      localMs: number;
      seekRequired: false;
    }
  | {
      kind: 'end_of_book';
      chapterIdx: number;
      clipIdx: number;
      localMs: number;
      seekRequired: false;
      crossedChapters: number[];
    };

export function clampPlaybackRate(rate: number): number {
  return Number.isFinite(rate) && rate >= PLAYER_SPEED_MIN && rate <= PLAYER_SPEED_MAX
    ? Math.round(rate * 100) / 100
    : 1.0;
}

export function stepPlaybackRate(rate: number, delta: number): number {
  const base = clampPlaybackRate(rate);
  const next = Math.round((base + delta) * 100) / 100;
  return Math.max(PLAYER_SPEED_MIN, Math.min(PLAYER_SPEED_MAX, next));
}

const READER_PREFS_FALLBACK_KEYS = ['varrovox_reader_prefs_v1', 'e2a_reader_prefs_v1'] as const;

export function loadSharedPlaybackSpeed(
  storage: Pick<Storage, 'getItem'> | null = typeof localStorage !== 'undefined' ? localStorage : null
): number {
  if (!storage) return 1.0;
  try {
    for (const key of [PLAYBACK_SPEED_KEY, PLAYER_SPEED_KEY, LEGACY_PLAYER_SPEED_KEY]) {
      const raw = storage.getItem(key);
      if (raw !== null && raw !== '') {
        const parsed = Number(raw);
        if (Number.isFinite(parsed) && parsed >= PLAYER_SPEED_MIN && parsed <= PLAYER_SPEED_MAX) {
          return clampPlaybackRate(parsed);
        }
      }
    }
    for (const key of READER_PREFS_FALLBACK_KEYS) {
      const raw = storage.getItem(key);
      if (!raw) continue;
      const obj = JSON.parse(raw) as { playbackRate?: unknown } | null;
      if (
        obj &&
        typeof obj.playbackRate === 'number' &&
        Number.isFinite(obj.playbackRate) &&
        obj.playbackRate >= PLAYER_SPEED_MIN &&
        obj.playbackRate <= PLAYER_SPEED_MAX
      ) {
        return clampPlaybackRate(obj.playbackRate);
      }
    }
  } catch {}
  return 1.0;
}

export function saveSharedPlaybackSpeed(
  rate: number,
  storage: Pick<Storage, 'setItem'> | null = typeof localStorage !== 'undefined' ? localStorage : null
): number {
  const safe = clampPlaybackRate(rate);
  if (!storage) return safe;
  try {
    storage.setItem(PLAYBACK_SPEED_KEY, String(safe));
    storage.setItem(PLAYER_SPEED_KEY, String(safe));
  } catch {}
  return safe;
}

export function formatSpeed(rate: number): string {
  return `${Number(clampPlaybackRate(rate).toFixed(2))}×`;
}

/**
 * Linear volume fade curve over the last `fadeWindowMs` of a timed sleep timer,
 * clamped to `[SLEEP_MIN_VOLUME, 1]`.
 */
export function computeSleepFadeVolume(
  remainingMs: number,
  fadeWindowMs = SLEEP_FADE_WINDOW_MS
): number {
  if (!Number.isFinite(remainingMs) || fadeWindowMs <= 0 || remainingMs >= fadeWindowMs) {
    return 1;
  }
  if (remainingMs <= 0) {
    return SLEEP_MIN_VOLUME;
  }
  return Math.max(SLEEP_MIN_VOLUME, Math.min(1, remainingMs / fadeWindowMs));
}

/**
 * Compute overall book playback percentage and speed-adjusted time remaining
 * (matches legacy AudioPlayer.svelte:108–120).
 */
export function computeBookPlaybackProgress(
  chapters: readonly AlignmentChapter[],
  activeIdx: number,
  currentSec: number,
  playbackRate: number
): BookPlaybackProgress {
  let totalMS = 0;
  for (const ch of chapters) {
    totalMS += Math.max(0, ch.duration_ms || 0);
  }
  if (!totalMS || activeIdx < 0 || activeIdx >= chapters.length) {
    return { pct: 0, remainingMS: 0, doneMS: 0, totalMS };
  }
  let beforeMS = 0;
  for (let i = 0; i < activeIdx; i++) {
    beforeMS += Math.max(0, chapters[i].duration_ms || 0);
  }
  const curDur = Math.max(0, chapters[activeIdx].duration_ms || 0);
  const rawCurMS = Number.isFinite(currentSec) ? Math.max(0, Math.round(currentSec * 1000)) : 0;
  const curMS = curDur > 0 ? Math.min(curDur, rawCurMS) : rawCurMS;
  const doneMS = Math.min(totalMS, beforeMS + curMS);
  const rate = Math.max(0.5, clampPlaybackRate(playbackRate));
  return {
    pct: Math.min(100, Math.round((doneMS / totalMS) * 100)),
    remainingMS: Math.max(0, Math.round((totalMS - doneMS) / rate)),
    doneMS,
    totalMS,
  };
}

export interface SkipTargetResolution {
  chapterIdx: number;
  chapter: AlignmentChapter;
  offsetMs: number;
  crossedChapter: boolean;
  clampedAtStart: boolean;
  clampedAtEnd: boolean;
}

/**
 * True only when the chapter defines explicit clip offsets (e.g., single-file M4B/MP3
 * or multi-track spanned chapters). Legacy per-file chapters rely on the `<audio>`
 * element's `ended` event rather than synthetic duration cutoffs.
 */
function hasExplicitClips(ch: AlignmentChapter | null | undefined): boolean {
  return Boolean(ch?.clips && ch.clips.length > 0);
}

/**
 * Normalize an AlignmentChapter (v1 per-file or v2 clip-offset) into its ordered clips.
 * Mirrors audioClips.ts so player.ts stays dependency-free under Node's native test runner.
 */
function clipsForChapter(ch: AlignmentChapter | null | undefined): AlignmentClip[] {
  if (!ch) return [];
  if (ch.clips && ch.clips.length > 0) return ch.clips;
  const fname = (ch.audio || '').split('/').pop() || '';
  if (!fname) return [];
  const dur = Math.max(0, ch.duration_ms || 0);
  return [
    {
      track_id: ch.stem || fname,
      track_file: fname,
      track_start_ms: 0,
      track_end_ms: dur,
      chapter_offset_ms: 0,
    },
  ];
}

/**
 * True when `trackFile` (basename) is one of the audio files belonging to `ch`.
 * Used to guarantee we never read or save another chapter's `<audio>` time under `ch`.
 */
export function chapterMatchesTrackFile(
  ch: AlignmentChapter | null | undefined,
  trackFile: string
): boolean {
  if (!ch || !trackFile) return false;
  const clips = clipsForChapter(ch);
  return clips.some((c) => c.track_file === trackFile);
}

function mapTrackPosInChapter(
  ch: AlignmentChapter | null | undefined,
  trackFile: string,
  trackMs: number,
  activeClipIdx = 0
): { localMs: number; clipIdx: number; pastClipEnd: boolean; pastChapterEnd: boolean } | null {
  const clips = clipsForChapter(ch);
  if (clips.length === 0) return null;

  let idx = activeClipIdx >= 0 && activeClipIdx < clips.length ? activeClipIdx : 0;
  if (clips[idx].track_file !== trackFile) {
    const found = clips.findIndex((c) => c.track_file === trackFile);
    if (found < 0) return null;
    idx = found;
  }

  // Per-file chapters without `clips` play all the way to the `<audio>` element's `ended`
  // event so a slightly longer audio tail is never cut off at nominal `duration_ms`.
  if (!hasExplicitClips(ch)) {
    return {
      localMs: Math.max(0, trackMs),
      clipIdx: 0,
      pastClipEnd: false,
      pastChapterEnd: false,
    };
  }

  const clip = clips[idx];
  const clipStart = clip.track_start_ms;
  const clipEnd = clip.track_end_ms;
  const hasExplicitEnd = clipEnd > clipStart;
  const clipLen = hasExplicitEnd ? clipEnd - clipStart : 0;
  const relInClip = Math.max(0, trackMs - clipStart);
  const clampedRel = hasExplicitEnd ? Math.min(relInClip, clipLen) : relInClip;
  const localMs = (clip.chapter_offset_ms || 0) + clampedRel;
  const pastClipEnd = hasExplicitEnd && trackMs >= clipEnd - CLIP_END_MARGIN_MS;
  const pastChapterEnd = pastClipEnd && idx === clips.length - 1;

  return { localMs, clipIdx: idx, pastClipEnd, pastChapterEnd };
}

export interface PlayActionInput {
  isFinished: boolean;
  sleepStopped: boolean;
  offlineStopped: boolean;
  parkedAtEnd: boolean;
  atNonLastClipEnd?: boolean;
  nextClipAvailable?: boolean;
  elementAtEnd: boolean;
  isLastChapter: boolean;
  firstAvailable: boolean;
  nextAvailable: boolean;
  activeAvailable: boolean;
  sourceLoadedForActive: boolean;
  isTransitioning: boolean;
}

export type PlayAction =
  | { kind: 'restart_book' }
  | { kind: 'advance_next' }
  | { kind: 'advance_next_clip' }
  | { kind: 'finish_book' }
  | { kind: 'notify_offline'; scope: 'first' | 'next' | 'active' | 'clip' }
  | { kind: 'play_during_transition' }
  | { kind: 'record_intent_during_transition' }
  | { kind: 'reload_active' }
  | { kind: 'resume_element' };

export interface ChapterCompleteInput {
  sleepMode: SleepMode;
  hasNext: boolean;
  nextAvailable: boolean;
  wantsToPlay: boolean;
}

export type ChapterCompleteAction =
  | 'finish'
  | 'sleep_stop'
  | 'offline_stop'
  | 'advance_playing'
  | 'advance_paused';

/**
 * Pure decision for what pressing Play does. Guarantees Play never invokes `audio.play()`
 * on an element sitting at the end of a chapter (which would restart the chapter at 0:00
 * and overwrite the saved end position) and never plays a stale previous-chapter source
 * during an in-flight transition.
 */
export function resolvePlayAction(input: PlayActionInput): PlayAction {
  if (input.isFinished) {
    return input.firstAvailable
      ? { kind: 'restart_book' }
      : { kind: 'notify_offline', scope: 'first' };
  }

  if (input.sleepStopped || input.offlineStopped || input.parkedAtEnd) {
    if (input.isLastChapter) return { kind: 'finish_book' };
    return input.nextAvailable
      ? { kind: 'advance_next' }
      : { kind: 'notify_offline', scope: 'next' };
  }

  if (input.isTransitioning) {
    if (input.sourceLoadedForActive && !input.elementAtEnd && !input.atNonLastClipEnd) {
      return { kind: 'play_during_transition' };
    }
    return { kind: 'record_intent_during_transition' };
  }

  // Element sits at the end of a non-last clip inside a multi-file chapter:
  // load the next clip (or notify if that clip isn't saved offline) rather than finishing/skipping.
  if (input.atNonLastClipEnd) {
    return input.nextClipAvailable
      ? { kind: 'advance_next_clip' }
      : { kind: 'notify_offline', scope: 'clip' };
  }

  // Element sits at the end of the active chapter and none of the flags above explain it:
  // treat the chapter as complete — advance, or finish on the last chapter.
  if (input.elementAtEnd) {
    if (input.isLastChapter) return { kind: 'finish_book' };
    return input.nextAvailable
      ? { kind: 'advance_next' }
      : { kind: 'notify_offline', scope: 'next' };
  }

  if (!input.sourceLoadedForActive) {
    if (!input.activeAvailable) {
      return { kind: 'notify_offline', scope: 'active' };
    }
    return { kind: 'reload_active' };
  }

  return { kind: 'resume_element' };
}

/**
 * Pure decision when a chapter reaches its natural end (`ended` or clip-end boundary).
 * Reaching the end of the final chapter always finishes the book regardless of sleep mode;
 * if the listener paused or timed sleep expired before `ended`, loads the next chapter paused.
 */
export function resolveChapterCompleteAction(
  input: ChapterCompleteInput
): ChapterCompleteAction {
  if (!input.hasNext) return 'finish';
  if (input.sleepMode === 'chapter') return 'sleep_stop';
  if (!input.nextAvailable) return 'offline_stop';
  return input.wantsToPlay ? 'advance_playing' : 'advance_paused';
}

/**
 * True when the `<audio>` element currently loaded for `ch` is sitting at the end of `ch`
 * (without explicit clips: `audio.ended` or within 50ms of duration; with explicit clips:
 * only when on the last clip and either `audio.ended` or past that clip's end margin).
 */
export function isAudioElementAtChapterEnd(
  ch: AlignmentChapter | null | undefined,
  trackFile: string,
  audioCurrentTimeSec: number | null | undefined,
  audioDurationSec: number | null | undefined,
  audioEnded: boolean,
  audioReady: boolean,
  activeClipIdx = 0
): boolean {
  if (!ch || !audioReady || !chapterMatchesTrackFile(ch, trackFile)) return false;
  if (hasExplicitClips(ch)) {
    const clips = clipsForChapter(ch);
    let idx = activeClipIdx >= 0 && activeClipIdx < clips.length ? activeClipIdx : 0;
    if (clips[idx]?.track_file !== trackFile) {
      idx = clips.findIndex((c) => c.track_file === trackFile);
      if (idx < 0) return false;
    }
    if (idx !== clips.length - 1) return false;
    if (audioEnded) return true;
    if (typeof audioCurrentTimeSec !== 'number' || !Number.isFinite(audioCurrentTimeSec)) {
      return false;
    }
    const mapped = mapTrackPosInChapter(ch, trackFile, audioCurrentTimeSec * 1000, idx);
    return Boolean(mapped?.pastChapterEnd);
  }
  if (audioEnded) return true;
  if (typeof audioCurrentTimeSec !== 'number' || !Number.isFinite(audioCurrentTimeSec)) {
    return false;
  }
  return (
    typeof audioDurationSec === 'number' &&
    Number.isFinite(audioDurationSec) &&
    audioDurationSec > 0 &&
    audioCurrentTimeSec >= audioDurationSec - 0.05
  );
}

/**
 * When a multi-clip chapter's `<audio>` element is sitting at the end of a non-last clip,
 * returns the next clip and its chapter offset (ms) so Play loads the next clip instead of
 * replaying the finished clip or skipping to the next chapter.
 */
export function resolveNextClipAtClipEnd(
  ch: AlignmentChapter | null | undefined,
  trackFile: string,
  audioCurrentTimeSec: number | null | undefined,
  audioDurationSec: number | null | undefined,
  audioEnded: boolean,
  audioReady: boolean,
  activeClipIdx = 0
): { nextClipIdx: number; nextClip: AlignmentClip; offsetMs: number } | null {
  if (!ch || !audioReady || !hasExplicitClips(ch) || !chapterMatchesTrackFile(ch, trackFile)) {
    return null;
  }
  const clips = clipsForChapter(ch);
  let idx = activeClipIdx >= 0 && activeClipIdx < clips.length ? activeClipIdx : 0;
  if (clips[idx]?.track_file !== trackFile) {
    idx = clips.findIndex((c) => c.track_file === trackFile);
    if (idx < 0) return null;
  }
  if (idx + 1 >= clips.length) return null;

  const atClipEnd =
    audioEnded ||
    (typeof audioCurrentTimeSec === 'number' &&
      Number.isFinite(audioCurrentTimeSec) &&
      (Boolean(mapTrackPosInChapter(ch, trackFile, audioCurrentTimeSec * 1000, idx)?.pastClipEnd) ||
        (typeof audioDurationSec === 'number' &&
          Number.isFinite(audioDurationSec) &&
          audioDurationSec > 0 &&
          audioCurrentTimeSec >= audioDurationSec - 0.05)));
  if (!atClipEnd) return null;

  const nextClip = clips[idx + 1];
  return {
    nextClipIdx: idx + 1,
    nextClip,
    offsetMs: Math.max(0, Math.round(nextClip.chapter_offset_ms || 0)),
  };
}

/**
 * Read the authoritative chapter-relative position (ms) directly from an `<audio>` element's
 * currentTime, falling back to `fallbackSec` when metadata is not yet ready or the element's
 * loaded track does not belong to `ch`.
 */
export function getChapterMsFromAudio(
  ch: AlignmentChapter | null | undefined,
  trackFile: string,
  audioCurrentTimeSec: number | null | undefined,
  activeClipIdx = 0,
  fallbackSec = 0,
  audioReady = true
): number {
  const fallbackMs = Math.max(0, Math.round((Number.isFinite(fallbackSec) ? fallbackSec : 0) * 1000));
  if (!audioReady || !ch || typeof audioCurrentTimeSec !== 'number' || !Number.isFinite(audioCurrentTimeSec)) {
    return fallbackMs;
  }
  if (!chapterMatchesTrackFile(ch, trackFile)) {
    return fallbackMs;
  }
  if (hasExplicitClips(ch)) {
    const mapped = mapTrackPosInChapter(ch, trackFile, audioCurrentTimeSec * 1000, activeClipIdx);
    return mapped ? Math.max(0, Math.round(mapped.localMs)) : fallbackMs;
  }
  return Math.max(0, Math.round(audioCurrentTimeSec * 1000));
}

/**
 * Resolve a relative skip (`deltaMs`, e.g., -15000 or +30000) across chapter boundaries,
 * clamping cleanly at the start of the first chapter and the end of the final chapter
 * without marking the book finished.
 */
export function resolveSkipTarget(
  chapters: readonly AlignmentChapter[],
  activeIdx: number,
  currentMs: number,
  deltaMs: number,
  activeDurationMs?: number
): SkipTargetResolution | null {
  if (chapters.length === 0 || activeIdx < 0 || activeIdx >= chapters.length) {
    return null;
  }
  const durOf = (idx: number): number => {
    if (idx === activeIdx && typeof activeDurationMs === 'number' && Number.isFinite(activeDurationMs) && activeDurationMs > 0) {
      return Math.round(activeDurationMs);
    }
    return Math.max(0, Math.round(chapters[idx]?.duration_ms || 0));
  };

  const startDur = durOf(activeIdx);
  const rawCurrentMs = Math.max(0, Math.round(Number.isFinite(currentMs) ? currentMs : 0));
  const baseMs = startDur > 0 ? Math.min(rawCurrentMs, startDur) : rawCurrentMs;

  let idx = activeIdx;
  let pos = baseMs + Math.round(Number.isFinite(deltaMs) ? deltaMs : 0);

  if (pos < 0) {
    while (pos < 0 && idx > 0) {
      idx--;
      pos += durOf(idx);
    }
    if (pos < 0) {
      return {
        chapterIdx: 0,
        chapter: chapters[0],
        offsetMs: 0,
        crossedChapter: activeIdx !== 0,
        clampedAtStart: true,
        clampedAtEnd: false,
      };
    }
    return {
      chapterIdx: idx,
      chapter: chapters[idx],
      offsetMs: pos,
      crossedChapter: idx !== activeIdx,
      clampedAtStart: false,
      clampedAtEnd: false,
    };
  }

  while (idx < chapters.length - 1) {
    const curDur = durOf(idx);
    if (curDur > 0 && pos >= curDur) {
      pos -= curDur;
      idx++;
    } else {
      break;
    }
  }

  const endDur = durOf(idx);
  if (idx === chapters.length - 1 && endDur > 0 && pos >= endDur) {
    return {
      chapterIdx: idx,
      chapter: chapters[idx],
      offsetMs: endDur,
      crossedChapter: idx !== activeIdx,
      clampedAtStart: false,
      clampedAtEnd: true,
    };
  }

  return {
    chapterIdx: idx,
    chapter: chapters[idx],
    offsetMs: Math.max(0, pos),
    crossedChapter: idx !== activeIdx,
    clampedAtStart: false,
    clampedAtEnd: false,
  };
}

/**
 * Resolve a raw `<audio>` track position (`trackFile`, `trackMs`) into the active chapter/clip
 * state or boundary transition.
 *
 * When multiple clips or chapters share one audio file (e.g., single-file M4B/MP3) and playback
 * has already moved past a boundary (including while backgrounded or screen-locked), this follows
 * the audio into the matching clip/chapter with `seekRequired: false` instead of seeking back.
 * It only requests a seek/reload when the next clip is in another file or non-contiguous.
 */
export function resolveTrackPosition(
  chapters: readonly AlignmentChapter[],
  activeIdx: number,
  trackFile: string,
  trackMs: number,
  activeClipIdx = 0,
  options?: { sleepAtChapterEnd?: boolean }
): TrackPositionResolution | null {
  if (activeIdx < 0 || activeIdx >= chapters.length || !Number.isFinite(trackMs)) {
    return null;
  }
  const ch = chapters[activeIdx];
  const clips = clipsForChapter(ch);
  if (clips.length === 0) return null;

  const mapped = mapTrackPosInChapter(ch, trackFile, trackMs, activeClipIdx);
  if (!mapped) return null;

  // Still inside the current clip.
  if (!mapped.pastClipEnd) {
    return {
      kind: 'same_chapter',
      chapterIdx: activeIdx,
      clipIdx: mapped.clipIdx,
      localMs: Math.round(mapped.localMs),
      seekRequired: false,
    };
  }

  // Crossed a clip boundary within the same chapter.
  if (mapped.clipIdx + 1 < clips.length) {
    for (let ci = mapped.clipIdx + 1; ci < clips.length; ci++) {
      const clip = clips[ci];
      if (clip.track_file !== trackFile || trackMs < clip.track_start_ms - CONTIGUOUS_TOLERANCE_MS) {
        return {
          kind: 'next_clip',
          chapterIdx: activeIdx,
          clipIdx: ci,
          localMs: Math.round(clip.chapter_offset_ms || 0),
          trackFile: clip.track_file,
          trackMs: clip.track_start_ms,
          seekRequired: true,
        };
      }
      const hasExplicitEnd = clip.track_end_ms > clip.track_start_ms;
      if (!hasExplicitEnd || trackMs < clip.track_end_ms - CLIP_END_MARGIN_MS) {
        const rel = Math.max(0, trackMs - clip.track_start_ms);
        return {
          kind: 'next_clip',
          chapterIdx: activeIdx,
          clipIdx: ci,
          localMs: Math.round((clip.chapter_offset_ms || 0) + rel),
          trackFile,
          trackMs,
          seekRequired: false,
        };
      }
    }
    // Audio played past every remaining clip in this chapter as well — fall through to chapter end.
  }

  // Reached or passed the end of the active chapter.
  // The end of the final chapter is always end-of-book, whatever the sleep mode.
  if (activeIdx + 1 >= chapters.length) {
    return {
      kind: 'end_of_book',
      chapterIdx: activeIdx,
      clipIdx: clips.length - 1,
      localMs: Math.round(ch.duration_ms || mapped.localMs),
      seekRequired: false,
      crossedChapters: [activeIdx],
    };
  }

  if (options?.sleepAtChapterEnd) {
    return {
      kind: 'sleep_chapter_end',
      chapterIdx: activeIdx,
      clipIdx: clips.length - 1,
      localMs: Math.round(ch.duration_ms || mapped.localMs),
      seekRequired: false,
    };
  }

  // Walk forward across subsequent chapters (handles single-file M4B where audio may already be
  // 1 or several chapters ahead while locked, as well as switching to a new track file).
  const crossedChapters: number[] = [activeIdx];
  for (let idx = activeIdx + 1; idx < chapters.length; idx++) {
    const nextCh = chapters[idx];
    const nextClips = clipsForChapter(nextCh);
    if (nextClips.length === 0) {
      crossedChapters.push(idx);
      continue;
    }

    for (let ci = 0; ci < nextClips.length; ci++) {
      const clip = nextClips[ci];
      if (clip.track_file !== trackFile || trackMs < clip.track_start_ms - CONTIGUOUS_TOLERANCE_MS) {
        return {
          kind: 'next_chapter',
          chapterIdx: idx,
          clipIdx: ci,
          localMs: Math.round(clip.chapter_offset_ms || 0),
          trackFile: clip.track_file,
          trackMs: clip.track_start_ms,
          seekRequired: true,
          crossedChapters,
        };
      }
      const hasExplicitEnd = clip.track_end_ms > clip.track_start_ms;
      if (!hasExplicitEnd || trackMs < clip.track_end_ms - CLIP_END_MARGIN_MS) {
        const rel = Math.max(0, trackMs - clip.track_start_ms);
        return {
          kind: 'next_chapter',
          chapterIdx: idx,
          clipIdx: ci,
          localMs: Math.round((clip.chapter_offset_ms || 0) + rel),
          trackFile,
          trackMs,
          seekRequired: false,
          crossedChapters,
        };
      }
    }

    crossedChapters.push(idx);
  }

  // Played past the end of the final chapter on the shared track file.
  const lastIdx = chapters.length - 1;
  const lastCh = chapters[lastIdx];
  const lastClips = clipsForChapter(lastCh);
  return {
    kind: 'end_of_book',
    chapterIdx: lastIdx,
    clipIdx: Math.max(0, lastClips.length - 1),
    localMs: Math.round(lastCh.duration_ms || 0),
    seekRequired: false,
    crossedChapters,
  };
}

/**
 * Determine whether all underlying audio track(s) for an alignment chapter are saved locally
 * for offline playback.
 */
export function isAlignmentChapterSavedLocally(
  ch: AlignmentChapter | null | undefined,
  savedAudioFiles: ReadonlySet<string>
): boolean {
  if (!ch || savedAudioFiles.size === 0) return false;
  const clips = clipsForChapter(ch);
  if (clips.length === 0) return false;
  return clips.every((clip) => {
    const fname = (clip.track_file || '').split('/').pop() || '';
    return Boolean(fname && savedAudioFiles.has(fname));
  });
}

/**
 * Resolve the initial chapter and starting offset (ms) when opening a book in the player
 * (matches legacy AudioPlayer.svelte:518–526).
 */
export function resolveInitialPlaybackStart(
  chapters: readonly AlignmentChapter[],
  initialChapterFile: string,
  progress: { chapter_file?: string; position_ms?: number; finished_at?: string } | null | undefined
): { chapter: AlignmentChapter; startMs: number } | null {
  if (chapters.length === 0) return null;
  const resumeProg = progress && !progress.finished_at ? progress : null;
  const startCh =
    (initialChapterFile ? chapters.find((c) => c.file === initialChapterFile) : null) ||
    (resumeProg?.chapter_file ? chapters.find((c) => c.file === resumeProg.chapter_file) : null) ||
    chapters[0];
  const startMs =
    !initialChapterFile && resumeProg && resumeProg.chapter_file === startCh.file
      ? Math.max(0, resumeProg.position_ms || 0)
      : 0;
  return { chapter: startCh, startMs };
}
