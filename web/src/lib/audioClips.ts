import type { AlignmentChapter, AlignmentClip, AlignmentTrack } from './api';

export interface ResolvedClipPos {
  clip: AlignmentClip;
  clipIdx: number;
  trackMs: number;
}

export interface TrackToChapterResult {
  localMs: number;
  clipIdx: number;
  pastClipEnd: boolean;
  pastChapterEnd: boolean;
}

/**
 * Normalize any AlignmentChapter (legacy v1 per-file or v2 clip-offset) into an ordered list of clips.
 */
export function getChapterClips(ch: AlignmentChapter | null | undefined): AlignmentClip[] {
  if (!ch) return [];
  if (ch.clips && ch.clips.length > 0) {
    return ch.clips;
  }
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
 * True when this chapter plays a sub-range (or multiple clips) of one or more underlying audio files,
 * so the browser `<audio>` element's `duration` represents the whole track rather than this chapter.
 */
export function chapterUsesClipOffsets(ch: AlignmentChapter | null | undefined): boolean {
  return Boolean(ch?.clips && ch.clips.length > 0);
}

/**
 * Map a chapter-relative timestamp (0..duration_ms) into the exact source track file + millisecond offset.
 */
export function chapterMsToClipPos(ch: AlignmentChapter | null | undefined, localMs: number): ResolvedClipPos | null {
  const clips = getChapterClips(ch);
  if (clips.length === 0) return null;
  const maxDur = Math.max(0, ch?.duration_ms || 0);
  const clamped = maxDur > 0 ? Math.max(0, Math.min(localMs, maxDur)) : Math.max(0, localMs);

  for (let i = 0; i < clips.length; i++) {
    const clip = clips[i];
    const clipLen = Math.max(0, clip.track_end_ms - clip.track_start_ms);
    const clipStart = clip.chapter_offset_ms || 0;
    const clipEnd = clipStart + clipLen;
    if (clamped < clipEnd || i === clips.length - 1) {
      const within = Math.max(0, Math.min(clamped - clipStart, clipLen || Math.max(0, clamped - clipStart)));
      return {
        clip,
        clipIdx: i,
        trackMs: clip.track_start_ms + within,
      };
    }
  }
  const last = clips[clips.length - 1];
  return {
    clip: last,
    clipIdx: clips.length - 1,
    trackMs: last.track_end_ms,
  };
}

/**
 * Map raw `<audio>.currentTime * 1000` on `trackFile` back to chapter-relative milliseconds and detect
 * when playback has reached the end of the active clip or chapter (for gapless single-file M4B transitions).
 */
export function trackPosToChapterMs(
  ch: AlignmentChapter | null | undefined,
  trackFile: string,
  trackMs: number,
  activeClipIdx = 0
): TrackToChapterResult | null {
  const clips = getChapterClips(ch);
  if (clips.length === 0) return null;

  let idx = activeClipIdx >= 0 && activeClipIdx < clips.length ? activeClipIdx : 0;
  if (clips[idx].track_file !== trackFile) {
    const found = clips.findIndex((c) => c.track_file === trackFile);
    if (found < 0) return null;
    idx = found;
  }

  const clip = clips[idx];
  const clipStart = clip.track_start_ms;
  const clipEnd = clip.track_end_ms;
  const hasExplicitEnd = clipEnd > clipStart;
  const clipLen = hasExplicitEnd ? clipEnd - clipStart : 0;
  const relInClip = Math.max(0, trackMs - clipStart);
  const clampedRel = hasExplicitEnd ? Math.min(relInClip, clipLen) : relInClip;
  const localMs = (clip.chapter_offset_ms || 0) + clampedRel;

  // Trigger boundary transition slightly before exact float jitter only when track_end_ms is explicit
  const pastClipEnd = hasExplicitEnd && trackMs >= clipEnd - 40;
  const pastChapterEnd = pastClipEnd && idx === clips.length - 1;

  return {
    localMs,
    clipIdx: idx,
    pastClipEnd,
    pastChapterEnd,
  };
}

function isSafariBrowser(): boolean {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent || '';
  return /Safari/i.test(ua) && !/Chrome|Chromium|CriOS|FxiOS|EdgiOS|Android/i.test(ua);
}

/**
 * Determine whether a source track needs the server's lazy AAC transcode cache (`?compat=aac`).
 */
export function needsCompatAAC(trackFile: string, trackMeta?: AlignmentTrack | null, forceSafari?: boolean): boolean {
  if (trackMeta?.needs_transcode) return true;
  const lower = (trackFile || '').toLowerCase();
  if (lower.endsWith('.wma')) return true;
  const safari = forceSafari !== undefined ? forceSafari : isSafariBrowser();
  if (safari && (lower.endsWith('.ogg') || lower.endsWith('.oga'))) return true;
  return false;
}

export function buildAudioStreamUrl(slug: string, trackFile: string, audioRev: number, compatAAC = false): string {
  const base = `/api/books/${encodeURIComponent(slug)}/audio/${encodeURIComponent(trackFile)}?v=${audioRev}`;
  return compatAAC ? `${base}&compat=aac` : base;
}
