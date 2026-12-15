import test from 'node:test';
import assert from 'node:assert/strict';

import type { AlignmentChapter } from '../src/lib/api.ts';
import {
  PLAYBACK_SPEED_KEY,
  PLAYER_SPEED_FINE_STEP,
  PLAYER_SPEED_KEY,
  SKIP_BACK_SECONDS,
  SKIP_FORWARD_SECONDS,
  SLEEP_MIN_VOLUME,
  chapterMatchesTrackFile,
  clampPlaybackRate,
  computeBookPlaybackProgress,
  computeSleepFadeVolume,
  formatSpeed,
  getChapterMsFromAudio,
  isAlignmentChapterSavedLocally,
  isAudioElementAtChapterEnd,
  loadSharedPlaybackSpeed,
  resolveChapterCompleteAction,
  resolveInitialPlaybackStart,
  resolveNextClipAtClipEnd,
  resolvePlayAction,
  resolveSkipTarget,
  resolveTrackPosition,
  saveSharedPlaybackSpeed,
  stepPlaybackRate,
} from '../src/lib/player.ts';

function makeSingleFileChapters(): AlignmentChapter[] {
  // Four chapters sharing one book.m4b file: [0..30s], [30..60s], [60..90s], [90..120s]
  return [0, 1, 2, 3].map((i) => ({
    index: i + 1,
    title: `Chapter ${i + 1}`,
    file: `0${i + 1}-ch.md`,
    stem: `0${i + 1}-ch`,
    audio: 'audio/book.m4b',
    duration_ms: 30_000,
    segments: [],
    clips: [
      {
        track_id: 'book',
        track_file: 'book.m4b',
        track_start_ms: i * 30_000,
        track_end_ms: (i + 1) * 30_000,
        chapter_offset_ms: 0,
      },
    ],
  }));
}

function makeClipLessPerFileChapters(): AlignmentChapter[] {
  return [0, 1, 2].map((i) => ({
    index: i + 1,
    title: `Part ${i + 1}`,
    file: `0${i + 1}-part.md`,
    stem: `0${i + 1}-part`,
    audio: `audio/0${i + 1}-part.m4a`,
    duration_ms: 30_000,
    segments: [],
  }));
}
function makePerFileChapters(): AlignmentChapter[] {
  return [0, 1, 2].map((i) => ({
    index: i + 1,
    title: `Part ${i + 1}`,
    file: `0${i + 1}-part.md`,
    stem: `0${i + 1}-part`,
    audio: `audio/0${i + 1}-part.m4a`,
    duration_ms: 30_000,
    segments: [],
    clips: [
      {
        track_id: `t${i + 1}`,
        track_file: `0${i + 1}-part.m4a`,
        track_start_ms: 0,
        track_end_ms: 30_000,
        chapter_offset_ms: 0,
      },
    ],
  }));
}

test('resolveTrackPosition stays in same chapter while inside active clip', () => {
  const chs = makeSingleFileChapters();
  const res = resolveTrackPosition(chs, 1, 'book.m4b', 42_500, 0);
  assert.deepEqual(res, {
    kind: 'same_chapter',
    chapterIdx: 1,
    clipIdx: 0,
    localMs: 12_500,
    seekRequired: false,
  });
});

test('resolveTrackPosition handles next clip in same file (contiguous without seek, non-contiguous with seek) and different file', () => {
  const contiguousChapter: AlignmentChapter = {
    index: 1,
    title: 'Multi-clip contiguous',
    file: '01-ch.md',
    stem: '01-ch',
    audio: 'audio/book.m4b',
    duration_ms: 25_000,
    segments: [],
    clips: [
      { track_id: 'b', track_file: 'book.m4b', track_start_ms: 0, track_end_ms: 10_000, chapter_offset_ms: 0 },
      { track_id: 'b', track_file: 'book.m4b', track_start_ms: 10_000, track_end_ms: 25_000, chapter_offset_ms: 10_000 },
    ],
  };

  // Already 1.2s into second contiguous clip on the same file: no seek needed!
  const resContig = resolveTrackPosition([contiguousChapter], 0, 'book.m4b', 11_200, 0);
  assert.deepEqual(resContig, {
    kind: 'next_clip',
    chapterIdx: 0,
    clipIdx: 1,
    localMs: 11_200,
    trackFile: 'book.m4b',
    trackMs: 11_200,
    seekRequired: false,
  });

  // Non-contiguous second clip in same file (gap between 10s and 15s): must seek.
  const gappedChapter: AlignmentChapter = {
    ...contiguousChapter,
    clips: [
      { track_id: 'b', track_file: 'book.m4b', track_start_ms: 0, track_end_ms: 10_000, chapter_offset_ms: 0 },
      { track_id: 'b', track_file: 'book.m4b', track_start_ms: 15_000, track_end_ms: 30_000, chapter_offset_ms: 10_000 },
    ],
  };
  const resGap = resolveTrackPosition([gappedChapter], 0, 'book.m4b', 10_000, 0);
  assert.deepEqual(resGap, {
    kind: 'next_clip',
    chapterIdx: 0,
    clipIdx: 1,
    localMs: 10_000,
    trackFile: 'book.m4b',
    trackMs: 15_000,
    seekRequired: true,
  });

  // Next clip in a different file: must switch track & seek.
  const crossFileChapter: AlignmentChapter = {
    ...contiguousChapter,
    clips: [
      { track_id: 'd1', track_file: 'disc1.mp3', track_start_ms: 0, track_end_ms: 10_000, chapter_offset_ms: 0 },
      { track_id: 'd2', track_file: 'disc2.mp3', track_start_ms: 0, track_end_ms: 15_000, chapter_offset_ms: 10_000 },
    ],
  };
  const resCross = resolveTrackPosition([crossFileChapter], 0, 'disc1.mp3', 10_000, 0);
  assert.deepEqual(resCross, {
    kind: 'next_clip',
    chapterIdx: 0,
    clipIdx: 1,
    localMs: 10_000,
    trackFile: 'disc2.mp3',
    trackMs: 0,
    seekRequired: true,
  });
});

test('resolveTrackPosition follows next chapter on same file without seeking even >500ms past boundary', () => {
  const chs = makeSingleFileChapters();
  // Audio played 2.5s past the 30s chapter boundary (e.g., locked screen timeupdate)
  const res = resolveTrackPosition(chs, 0, 'book.m4b', 32_500, 0);
  assert.deepEqual(res, {
    kind: 'next_chapter',
    chapterIdx: 1,
    clipIdx: 0,
    localMs: 2_500,
    trackFile: 'book.m4b',
    trackMs: 32_500,
    seekRequired: false,
    crossedChapters: [0],
  });
});

test('resolveTrackPosition switches to next chapter in another file with seekRequired', () => {
  const chs = makePerFileChapters();
  const res = resolveTrackPosition(chs, 0, '01-part.m4a', 29_970, 0);
  assert.deepEqual(res, {
    kind: 'next_chapter',
    chapterIdx: 1,
    clipIdx: 0,
    localMs: 0,
    trackFile: '02-part.m4a',
    trackMs: 0,
    seekRequired: true,
    crossedChapters: [0],
  });
});

test('resolveTrackPosition jumps several chapters ahead on same file without seeking', () => {
  const chs = makeSingleFileChapters();
  // Active chapter was 0 [0..30s], timeupdate wakes up at 96.4s inside chapter 3 [90..120s]
  const res = resolveTrackPosition(chs, 0, 'book.m4b', 96_400, 0);
  assert.deepEqual(res, {
    kind: 'next_chapter',
    chapterIdx: 3,
    clipIdx: 0,
    localMs: 6_400,
    trackFile: 'book.m4b',
    trackMs: 96_400,
    seekRequired: false,
    crossedChapters: [0, 1, 2],
  });
});

test('resolveTrackPosition detects end of book and end-of-chapter sleep', () => {
  const chs = makeSingleFileChapters();

  // Sleep at end of chapter stops at chapter 0 even if audio ran 3s into chapter 1
  const sleepRes = resolveTrackPosition(chs, 0, 'book.m4b', 33_000, 0, { sleepAtChapterEnd: true });
  assert.deepEqual(sleepRes, {
    kind: 'sleep_chapter_end',
    chapterIdx: 0,
    clipIdx: 0,
    localMs: 30_000,
    seekRequired: false,
  });

  // End of last chapter directly (even when sleepAtChapterEnd is armed: B1)
  const endDirect = resolveTrackPosition(chs, 3, 'book.m4b', 120_000, 0);
  assert.deepEqual(endDirect, {
    kind: 'end_of_book',
    chapterIdx: 3,
    clipIdx: 0,
    localMs: 30_000,
    seekRequired: false,
    crossedChapters: [3],
  });

  const endWithSleep = resolveTrackPosition(chs, 3, 'book.m4b', 120_000, 0, {
    sleepAtChapterEnd: true,
  });
  assert.deepEqual(endWithSleep, {
    kind: 'end_of_book',
    chapterIdx: 3,
    clipIdx: 0,
    localMs: 30_000,
    seekRequired: false,
    crossedChapters: [3],
  });

  // Audio ran past several remaining chapters to the very end of the shared file
  const endOvershoot = resolveTrackPosition(chs, 1, 'book.m4b', 121_000, 0);
  assert.deepEqual(endOvershoot, {
    kind: 'end_of_book',
    chapterIdx: 3,
    clipIdx: 0,
    localMs: 30_000,
    seekRequired: false,
    crossedChapters: [1, 2, 3],
  });
});

test('computeBookPlaybackProgress computes percent and speed-adjusted time left', () => {
  const chs = makePerFileChapters(); // 3 x 30s = 90s total
  const at1x = computeBookPlaybackProgress(chs, 1, 15, 1.0);
  assert.equal(at1x.doneMS, 45_000);
  assert.equal(at1x.totalMS, 90_000);
  assert.equal(at1x.pct, 50);
  assert.equal(at1x.remainingMS, 45_000);

  // At 1.5x speed, 45s of content left takes 30s wall-clock time
  const at15x = computeBookPlaybackProgress(chs, 1, 15, 1.5);
  assert.equal(at15x.pct, 50);
  assert.equal(at15x.remainingMS, 30_000);

  // Empty chapters / out-of-range index returns zeroes
  assert.deepEqual(computeBookPlaybackProgress([], 0, 5, 1), {
    pct: 0,
    remainingMS: 0,
    doneMS: 0,
    totalMS: 0,
  });
});

test('computeSleepFadeVolume, formatSpeed, getChapterMsFromAudio, and offline chapter checks', () => {
  assert.equal(computeSleepFadeVolume(10_000), 1);
  assert.equal(computeSleepFadeVolume(5_000), 1);
  assert.equal(computeSleepFadeVolume(2_500), 0.5);
  assert.equal(computeSleepFadeVolume(100), SLEEP_MIN_VOLUME);
  assert.equal(computeSleepFadeVolume(0), SLEEP_MIN_VOLUME);

  assert.equal(formatSpeed(1.0), '1×');
  assert.equal(formatSpeed(1.25), '1.25×');
  assert.equal(formatSpeed(0.85), '0.85×');
  assert.equal(formatSpeed(2.0), '2×');
  assert.equal(clampPlaybackRate(Number.NaN), 1.0);
  assert.equal(clampPlaybackRate(99), 1.0);

  const chs = makeSingleFileChapters();
  assert.equal(getChapterMsFromAudio(chs[1], 'book.m4b', 36.8, 0, 0), 6800);
  assert.equal(getChapterMsFromAudio(null, '', null, 0, 4.2), 4200);

  const saved = new Set(['01-part.m4a']);
  const perFile = makePerFileChapters();
  assert.equal(isAlignmentChapterSavedLocally(perFile[0], saved), true);
  assert.equal(isAlignmentChapterSavedLocally(perFile[1], saved), false);

  // Initial playback start honors explicit initialChapterFile, resumes unfinished progress, restarts finished book
  const resume = resolveInitialPlaybackStart(perFile, '', {
    chapter_file: '02-part.md',
    position_ms: 12_000,
  });
  assert.equal(resume?.chapter.file, '02-part.md');
  assert.equal(resume?.startMs, 12_000);

  const explicit = resolveInitialPlaybackStart(perFile, '03-part.md', {
    chapter_file: '02-part.md',
    position_ms: 12_000,
  });
  assert.equal(explicit?.chapter.file, '03-part.md');
  assert.equal(explicit?.startMs, 0);

  const finished = resolveInitialPlaybackStart(perFile, '', {
    chapter_file: '03-part.md',
    position_ms: 30_000,
    finished_at: '2026-06-01T00:00:00Z',
  });
  assert.equal(finished?.chapter.file, '01-part.md');
  assert.equal(finished?.startMs, 0);
});

test('chapters without clips do not truncate past nominal duration_ms', () => {
  const legacyPerFile: AlignmentChapter[] = [
    {
      index: 1,
      title: 'Chapter 1',
      file: '01-ch.md',
      stem: '01-ch',
      audio: 'audio/01-ch.m4a',
      duration_ms: 30_000,
      segments: [],
    },
    {
      index: 2,
      title: 'Chapter 2',
      file: '02-ch.md',
      stem: '02-ch',
      audio: 'audio/02-ch.m4a',
      duration_ms: 30_000,
      segments: [],
    },
  ];

  // Audio plays slightly past nominal duration_ms (e.g., 30.25s tail): stays in chapter 1 until `ended`.
  const nearEnd = resolveTrackPosition(legacyPerFile, 0, '01-ch.m4a', 29_980, 0);
  assert.deepEqual(nearEnd, {
    kind: 'same_chapter',
    chapterIdx: 0,
    clipIdx: 0,
    localMs: 29_980,
    seekRequired: false,
  });

  const tail = resolveTrackPosition(legacyPerFile, 0, '01-ch.m4a', 30_250, 0);
  assert.deepEqual(tail, {
    kind: 'same_chapter',
    chapterIdx: 0,
    clipIdx: 0,
    localMs: 30_250,
    seekRequired: false,
  });

  // Mismatched track returns null (never advances or saves another file's time under ch 1).
  assert.equal(resolveTrackPosition(legacyPerFile, 0, '02-ch.m4a', 5_000, 0), null);
});

test('getChapterMsFromAudio guards unready metadata and mismatched track files', () => {
  const single = makeSingleFileChapters();
  const perFileNoClips: AlignmentChapter = {
    index: 1,
    title: 'Chapter 1',
    file: '01-ch.md',
    stem: '01-ch',
    audio: 'audio/01-ch.m4a',
    duration_ms: 90_000,
    segments: [],
  };

  assert.equal(chapterMatchesTrackFile(single[1], 'book.m4b'), true);
  assert.equal(chapterMatchesTrackFile(single[1], 'other.m4b'), false);
  assert.equal(chapterMatchesTrackFile(perFileNoClips, '01-ch.m4a'), true);
  assert.equal(chapterMatchesTrackFile(perFileNoClips, '02-ch.m4a'), false);

  // Audio not ready yet (e.g., right after opening at 1:23:00 while element currentTime is 0):
  // MUST use fallbackSec (4980s) instead of 0.
  assert.equal(getChapterMsFromAudio(single[1], 'book.m4b', 0, 0, 4980, false), 4_980_000);

  // Clip chapter whose loaded track matches NO clip: MUST use fallbackSec, not raw track time.
  assert.equal(getChapterMsFromAudio(single[1], 'wrong.m4b', 42.5, 0, 12.0, true), 12_000);

  // Per-file chapter whose loaded track doesn't match: MUST use fallbackSec.
  assert.equal(getChapterMsFromAudio(perFileNoClips, '02-ch.m4a', 5.0, 0, 45.0, true), 45_000);
});

test('sleep at end of chapter works across a multi-clip chapter', () => {
  const multiClip: AlignmentChapter[] = [
    {
      index: 1,
      title: 'Two-disc chapter',
      file: '01-ch.md',
      stem: '01-ch',
      audio: 'audio/disc1.mp3',
      duration_ms: 25_000,
      segments: [],
      clips: [
        { track_id: 'd1', track_file: 'disc1.mp3', track_start_ms: 0, track_end_ms: 10_000, chapter_offset_ms: 0 },
        { track_id: 'd2', track_file: 'disc2.mp3', track_start_ms: 0, track_end_ms: 15_000, chapter_offset_ms: 10_000 },
      ],
    },
    {
      index: 2,
      title: 'Next chapter',
      file: '02-ch.md',
      stem: '02-ch',
      audio: 'audio/disc2.mp3',
      duration_ms: 20_000,
      segments: [],
      clips: [
        { track_id: 'd2', track_file: 'disc2.mp3', track_start_ms: 15_000, track_end_ms: 35_000, chapter_offset_ms: 0 },
      ],
    },
  ];

  // End of clip 0 (mid-chapter) still advances to clip 1 even when sleep-at-chapter-end is armed.
  const mid = resolveTrackPosition(multiClip, 0, 'disc1.mp3', 10_000, 0, { sleepAtChapterEnd: true });
  assert.deepEqual(mid, {
    kind: 'next_clip',
    chapterIdx: 0,
    clipIdx: 1,
    localMs: 10_000,
    trackFile: 'disc2.mp3',
    trackMs: 0,
    seekRequired: true,
  });

  // End of clip 1 (true chapter end) stops for sleep instead of entering chapter 2.
  const end = resolveTrackPosition(multiClip, 0, 'disc2.mp3', 16_500, 1, { sleepAtChapterEnd: true });
  assert.deepEqual(end, {
    kind: 'sleep_chapter_end',
    chapterIdx: 0,
    clipIdx: 1,
    localMs: 25_000,
    seekRequired: false,
  });
});

test('resolveSkipTarget crosses chapter boundaries forward and backward and clamps cleanly at book ends', () => {
  const chs = makePerFileChapters(); // 3 x 30s

  // Back 15s at 0:05 in Chapter 2 -> 0:20 (10s before end) of Chapter 1
  const backCross = resolveSkipTarget(chs, 1, 5_000, -15_000);
  assert.equal(backCross?.chapterIdx, 0);
  assert.equal(backCross?.offsetMs, 20_000);
  assert.equal(backCross?.crossedChapter, true);
  assert.equal(backCross?.clampedAtStart, false);

  // Back 15s at 0:05 in Chapter 1 -> clamped at 0:00 of Chapter 1
  const backClamp = resolveSkipTarget(chs, 0, 5_000, -15_000);
  assert.equal(backClamp?.chapterIdx, 0);
  assert.equal(backClamp?.offsetMs, 0);
  assert.equal(backClamp?.crossedChapter, false);
  assert.equal(backClamp?.clampedAtStart, true);

  // Forward 30s at 0:20 in Chapter 1 -> 0:20 of Chapter 2
  const fwdCross = resolveSkipTarget(chs, 0, 20_000, 30_000);
  assert.equal(fwdCross?.chapterIdx, 1);
  assert.equal(fwdCross?.offsetMs, 20_000);
  assert.equal(fwdCross?.crossedChapter, true);
  assert.equal(fwdCross?.clampedAtEnd, false);

  // Forward 30s at 0:00 of a 30s Chapter 1 -> 0:00 of Chapter 2
  const fwdExact = resolveSkipTarget(chs, 0, 0, 30_000);
  assert.equal(fwdExact?.chapterIdx, 1);
  assert.equal(fwdExact?.offsetMs, 0);
  assert.equal(fwdExact?.crossedChapter, true);

  // Forward 30s near end of final chapter -> clamped at 0:30 of Chapter 3 (never marks finished)
  const fwdClamp = resolveSkipTarget(chs, 2, 20_000, 30_000);
  assert.equal(fwdClamp?.chapterIdx, 2);
  assert.equal(fwdClamp?.offsetMs, 30_000);
  assert.equal(fwdClamp?.crossedChapter, false);
  assert.equal(fwdClamp?.clampedAtEnd, true);

  // Multi-chapter skip over a short 5s interlude
  const withShort: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 30_000 },
    { ...chs[1], duration_ms: 5_000 },
    { ...chs[2], duration_ms: 30_000 },
  ];
  const fwdMulti = resolveSkipTarget(withShort, 0, 25_000, 30_000);
  assert.equal(fwdMulti?.chapterIdx, 2);
  assert.equal(fwdMulti?.offsetMs, 20_000);

  const backMulti = resolveSkipTarget(withShort, 2, 2_000, -15_000);
  assert.equal(backMulti?.chapterIdx, 0);
  assert.equal(backMulti?.offsetMs, 22_000);
});

test('clip-less per-file chapters work across getChapterMsFromAudio and resolveSkipTarget edge cases', () => {
  const chs = makeClipLessPerFileChapters(); // 3 x 30s, no `clips` field

  // getChapterMsFromAudio on clip-less chapters
  assert.equal(getChapterMsFromAudio(chs[1], '02-part.m4a', 14.25, 0, 0, true), 14_250);
  assert.equal(getChapterMsFromAudio(chs[1], '01-part.m4a', 14.25, 0, 5.5, true), 5_500);
  assert.equal(getChapterMsFromAudio(chs[1], '02-part.m4a', 0, 0, 19.0, false), 19_000);

  // Backward skip across multiple clip-less chapters clamped at book start
  const backClampedMulti = resolveSkipTarget(chs, 2, 5_000, -120_000);
  assert.equal(backClampedMulti?.chapterIdx, 0);
  assert.equal(backClampedMulti?.offsetMs, 0);
  assert.equal(backClampedMulti?.crossedChapter, true);
  assert.equal(backClampedMulti?.clampedAtStart, true);
  assert.equal(backClampedMulti?.clampedAtEnd, false);

  // Landing exactly on chapter boundaries (forward & backward)
  const exactFwd = resolveSkipTarget(chs, 0, 0, 30_000);
  assert.equal(exactFwd?.chapterIdx, 1);
  assert.equal(exactFwd?.offsetMs, 0);
  assert.equal(exactFwd?.crossedChapter, true);

  const exactBackSame = resolveSkipTarget(chs, 1, 15_000, -15_000);
  assert.equal(exactBackSame?.chapterIdx, 1);
  assert.equal(exactBackSame?.offsetMs, 0);
  assert.equal(exactBackSame?.crossedChapter, false);
  assert.equal(exactBackSame?.clampedAtStart, false);

  const exactBackCross = resolveSkipTarget(chs, 2, 0, -30_000);
  assert.equal(exactBackCross?.chapterIdx, 1);
  assert.equal(exactBackCross?.offsetMs, 0);
  assert.equal(exactBackCross?.crossedChapter, true);
  assert.equal(exactBackCross?.clampedAtStart, false);

  // currentMs already past nominal chapter end (e.g., AAC tail or stale time)
  const pastEndFwdLast = resolveSkipTarget(chs, 2, 35_000, 30_000);
  assert.equal(pastEndFwdLast?.chapterIdx, 2);
  assert.equal(pastEndFwdLast?.offsetMs, 30_000);
  assert.equal(pastEndFwdLast?.clampedAtEnd, true);

  const pastEndBack = resolveSkipTarget(chs, 2, 35_000, -15_000);
  assert.equal(pastEndBack?.chapterIdx, 2);
  assert.equal(pastEndBack?.offsetMs, 15_000);
  assert.equal(pastEndBack?.clampedAtEnd, false);

  const pastEndBackCh0 = resolveSkipTarget(chs, 0, 32_000, -15_000);
  assert.equal(pastEndBackCh0?.chapterIdx, 0);
  assert.equal(pastEndBackCh0?.offsetMs, 15_000);

  // Zero or missing duration_ms: never infinite-loops or falsely clamps at end
  const zeroDurs: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 0 },
    { ...chs[1], duration_ms: undefined as unknown as number },
    { ...chs[2], duration_ms: 30_000 },
  ];
  const zeroFwd = resolveSkipTarget(zeroDurs, 0, 10_000, 30_000);
  assert.equal(zeroFwd?.chapterIdx, 0);
  assert.equal(zeroFwd?.offsetMs, 40_000);
  assert.equal(zeroFwd?.crossedChapter, false);
  assert.equal(zeroFwd?.clampedAtEnd, false);

  const zeroBackStart = resolveSkipTarget(zeroDurs, 0, 10_000, -15_000);
  assert.equal(zeroBackStart?.chapterIdx, 0);
  assert.equal(zeroBackStart?.offsetMs, 0);
  assert.equal(zeroBackStart?.clampedAtStart, true);

  const zeroBackAcrossMissing = resolveSkipTarget(zeroDurs, 2, 5_000, -15_000);
  assert.equal(zeroBackAcrossMissing?.chapterIdx, 0);
  assert.equal(zeroBackAcrossMissing?.offsetMs, 0);
  assert.equal(zeroBackAcrossMissing?.crossedChapter, true);
  assert.equal(zeroBackAcrossMissing?.clampedAtStart, true);

  const zeroMiddle: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 30_000 },
    { ...chs[1], duration_ms: 0 },
    { ...chs[2], duration_ms: 30_000 },
  ];
  const skipOverZeroMiddle = resolveSkipTarget(zeroMiddle, 2, 5_000, -15_000);
  assert.equal(skipOverZeroMiddle?.chapterIdx, 0);
  assert.equal(skipOverZeroMiddle?.offsetMs, 20_000);
  assert.equal(skipOverZeroMiddle?.crossedChapter, true);
  assert.equal(skipOverZeroMiddle?.clampedAtStart, false);

  // B11: back across a zero-duration previous chapter from 0:00 and when ch0 itself is 0ms
  const backZeroFromStart = resolveSkipTarget(zeroMiddle, 2, 0, -15_000);
  assert.equal(backZeroFromStart?.chapterIdx, 0);
  assert.equal(backZeroFromStart?.offsetMs, 15_000);
  assert.equal(backZeroFromStart?.crossedChapter, true);
  assert.equal(backZeroFromStart?.clampedAtStart, false);

  const leadingZero: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 0 },
    { ...chs[1], duration_ms: 30_000 },
  ];
  const backIntoLeadingZero = resolveSkipTarget(leadingZero, 1, 5_000, -15_000);
  assert.equal(backIntoLeadingZero?.chapterIdx, 0);
  assert.equal(backIntoLeadingZero?.offsetMs, 0);
  assert.equal(backIntoLeadingZero?.crossedChapter, true);
  assert.equal(backIntoLeadingZero?.clampedAtStart, true);

  // B11: pos === curDur exactly (last chapter, crossing into last chapter, crossing across middle chapter)
  const exactLastSame = resolveSkipTarget(chs, 2, 0, 30_000);
  assert.equal(exactLastSame?.chapterIdx, 2);
  assert.equal(exactLastSame?.offsetMs, 30_000);
  assert.equal(exactLastSame?.crossedChapter, false);
  assert.equal(exactLastSame?.clampedAtEnd, true);

  const twoChs: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 30_000 },
    { ...chs[1], duration_ms: 20_000 },
  ];
  const exactCrossIntoLastEnd = resolveSkipTarget(twoChs, 0, 20_000, 30_000);
  assert.equal(exactCrossIntoLastEnd?.chapterIdx, 1);
  assert.equal(exactCrossIntoLastEnd?.offsetMs, 20_000);
  assert.equal(exactCrossIntoLastEnd?.crossedChapter, true);
  assert.equal(exactCrossIntoLastEnd?.clampedAtEnd, true);

  const shortMid: AlignmentChapter[] = [
    { ...chs[0], duration_ms: 30_000 },
    { ...chs[1], duration_ms: 10_000 },
    { ...chs[2], duration_ms: 30_000 },
  ];
  const exactCrossMidEnd = resolveSkipTarget(shortMid, 0, 10_000, 30_000);
  assert.equal(exactCrossMidEnd?.chapterIdx, 2);
  assert.equal(exactCrossMidEnd?.offsetMs, 0);
  assert.equal(exactCrossMidEnd?.crossedChapter, true);
  assert.equal(exactCrossMidEnd?.clampedAtEnd, false);

  // B11: currentMs > activeDurationMs with a negative delta (both staying in chapter and crossing back)
  const pastActiveDurSame = resolveSkipTarget(chs, 1, 31_000, -15_000, 28_000);
  assert.equal(pastActiveDurSame?.chapterIdx, 1);
  assert.equal(pastActiveDurSame?.offsetMs, 13_000);
  assert.equal(pastActiveDurSame?.crossedChapter, false);

  const pastActiveDurCrossBack = resolveSkipTarget(chs, 1, 12_000, -15_000, 10_000);
  assert.equal(pastActiveDurCrossBack?.chapterIdx, 0);
  assert.equal(pastActiveDurCrossBack?.offsetMs, 25_000);
  assert.equal(pastActiveDurCrossBack?.crossedChapter, true);
});

test('resolvePlayAction never calls play on an element at its end and guards transition/offline states', () => {
  const base = {
    isFinished: false,
    sleepStopped: false,
    offlineStopped: false,
    parkedAtEnd: false,
    elementAtEnd: false,
    isLastChapter: false,
    firstAvailable: true,
    nextAvailable: true,
    activeAvailable: true,
    sourceLoadedForActive: true,
    isTransitioning: false,
  };

  // Normal resume
  assert.deepEqual(resolvePlayAction(base), { kind: 'resume_element' });

  // Finished book restarts from chapter 1 or notifies offline
  assert.deepEqual(resolvePlayAction({ ...base, isFinished: true }), { kind: 'restart_book' });
  assert.deepEqual(
    resolvePlayAction({ ...base, isFinished: true, firstAvailable: false }),
    { kind: 'notify_offline', scope: 'first' }
  );

  // Sleep-stopped at end of middle chapter advances or notifies offline; last chapter finishes
  assert.deepEqual(resolvePlayAction({ ...base, sleepStopped: true }), { kind: 'advance_next' });
  assert.deepEqual(
    resolvePlayAction({ ...base, sleepStopped: true, nextAvailable: false }),
    { kind: 'notify_offline', scope: 'next' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, sleepStopped: true, isLastChapter: true }),
    { kind: 'finish_book' }
  );

  // Offline-stopped re-checks next chapter availability (never replays current ended chapter at 0:00)
  assert.deepEqual(
    resolvePlayAction({ ...base, offlineStopped: true, elementAtEnd: true, nextAvailable: false }),
    { kind: 'notify_offline', scope: 'next' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, offlineStopped: true, elementAtEnd: true, nextAvailable: true }),
    { kind: 'advance_next' }
  );

  // Parked at end (skip clamp) finishes on last chapter, advances on non-last
  assert.deepEqual(
    resolvePlayAction({ ...base, parkedAtEnd: true, isLastChapter: true, elementAtEnd: true }),
    { kind: 'finish_book' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, parkedAtEnd: true, isLastChapter: true, isTransitioning: true }),
    { kind: 'finish_book' }
  );

  // Element at end with no explicit flag explaining it: chapter is complete -> advance or finish
  assert.deepEqual(
    resolvePlayAction({ ...base, elementAtEnd: true, isLastChapter: false, nextAvailable: true }),
    { kind: 'advance_next' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, elementAtEnd: true, isLastChapter: false, nextAvailable: false }),
    { kind: 'notify_offline', scope: 'next' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, elementAtEnd: true, isLastChapter: true }),
    { kind: 'finish_book' }
  );

  // Transitioning: only call synchronous play() when loaded source belongs to active chapter
  assert.deepEqual(
    resolvePlayAction({ ...base, isTransitioning: true, sourceLoadedForActive: true }),
    { kind: 'play_during_transition' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, isTransitioning: true, sourceLoadedForActive: false }),
    { kind: 'record_intent_during_transition' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, isTransitioning: true, sourceLoadedForActive: true, elementAtEnd: true }),
    { kind: 'record_intent_during_transition' }
  );

  // Unloaded / mismatched source: reload if available, else refuse cleanly without setting intent
  assert.deepEqual(
    resolvePlayAction({ ...base, sourceLoadedForActive: false, activeAvailable: true }),
    { kind: 'reload_active' }
  );
  assert.deepEqual(
    resolvePlayAction({ ...base, sourceLoadedForActive: false, activeAvailable: false }),
    { kind: 'notify_offline', scope: 'active' }
  );
});

test('resolveChapterCompleteAction honors last chapter, sleep mode, offline availability, and listener intent', () => {
  // Final chapter always finishes regardless of sleep mode or wantsToPlay (B1 + B3)
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'off', hasNext: false, nextAvailable: false, wantsToPlay: true }),
    'finish'
  );
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'chapter', hasNext: false, nextAvailable: false, wantsToPlay: true }),
    'finish'
  );
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'timed', hasNext: false, nextAvailable: false, wantsToPlay: false }),
    'finish'
  );

  // Middle chapter with end-of-chapter sleep stops at chapter end
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'chapter', hasNext: true, nextAvailable: true, wantsToPlay: true }),
    'sleep_stop'
  );

  // Middle chapter with next unavailable offline stops with offline notice
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'off', hasNext: true, nextAvailable: false, wantsToPlay: true }),
    'offline_stop'
  );

  // Middle chapter with next available respects listener intent (B3)
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'off', hasNext: true, nextAvailable: true, wantsToPlay: true }),
    'advance_playing'
  );
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'off', hasNext: true, nextAvailable: true, wantsToPlay: false }),
    'advance_paused'
  );
  assert.equal(
    resolveChapterCompleteAction({ sleepMode: 'timed', hasNext: true, nextAvailable: true, wantsToPlay: false }),
    'advance_paused'
  );
});

test('isAudioElementAtChapterEnd detects ended and boundary positions for per-file and clip chapters', () => {
  const perFile = makeClipLessPerFileChapters();
  const single = makeSingleFileChapters();

  // Per-file: ended flag or within 50ms of duration
  assert.equal(isAudioElementAtChapterEnd(perFile[0], '01-part.m4a', 10, 30, true, true, 0), true);
  assert.equal(isAudioElementAtChapterEnd(perFile[0], '01-part.m4a', 29.96, 30, false, true, 0), true);
  assert.equal(isAudioElementAtChapterEnd(perFile[0], '01-part.m4a', 29.5, 30, false, true, 0), false);
  // Mismatched track or unready metadata -> false
  assert.equal(isAudioElementAtChapterEnd(perFile[0], '02-part.m4a', 30, 30, true, true, 0), false);
  assert.equal(isAudioElementAtChapterEnd(perFile[0], '01-part.m4a', 30, 30, true, false, 0), false);

  // Clip chapter: past chapter's clip end margin
  assert.equal(isAudioElementAtChapterEnd(single[0], 'book.m4b', 29.97, 120, false, true, 0), true);
  assert.equal(isAudioElementAtChapterEnd(single[0], 'book.m4b', 15.0, 120, false, true, 0), false);
  assert.equal(isAudioElementAtChapterEnd(single[1], 'book.m4b', 60.0, 120, false, true, 0), true);

  // 0.2: Multi-file chapter — `ended` on a non-last clip is NOT chapter end; resolves next clip instead
  const multiFileChapter: AlignmentChapter = {
    index: 1,
    title: 'Two-file chapter',
    file: '01-ch.md',
    stem: '01-ch',
    audio: 'audio/disc1.mp3',
    duration_ms: 25_000,
    segments: [],
    clips: [
      { track_id: 'd1', track_file: 'disc1.mp3', track_start_ms: 0, track_end_ms: 10_000, chapter_offset_ms: 0 },
      { track_id: 'd2', track_file: 'disc2.mp3', track_start_ms: 0, track_end_ms: 15_000, chapter_offset_ms: 10_000 },
    ],
  };
  assert.equal(
    isAudioElementAtChapterEnd(multiFileChapter, 'disc1.mp3', 10, 10, true, true, 0),
    false,
    'ended on clip 0 of a 2-clip chapter must not count as chapter end'
  );
  const nextClip = resolveNextClipAtClipEnd(multiFileChapter, 'disc1.mp3', 10, 10, true, true, 0);
  assert.equal(nextClip?.nextClipIdx, 1);
  assert.equal(nextClip?.nextClip.track_file, 'disc2.mp3');
  assert.equal(nextClip?.offsetMs, 10_000);

  // On the last clip, `ended` DOES count as chapter end and resolveNextClipAtClipEnd returns null
  assert.equal(isAudioElementAtChapterEnd(multiFileChapter, 'disc2.mp3', 15, 15, true, true, 1), true);
  assert.equal(resolveNextClipAtClipEnd(multiFileChapter, 'disc2.mp3', 15, 15, true, true, 1), null);

  // Play action at non-last clip end loads next clip when available, or notifies 'clip' offline
  const playBase = {
    isFinished: false,
    sleepStopped: false,
    offlineStopped: false,
    parkedAtEnd: false,
    atNonLastClipEnd: true,
    nextClipAvailable: true,
    elementAtEnd: false,
    isLastChapter: true,
    firstAvailable: true,
    nextAvailable: false,
    activeAvailable: true,
    sourceLoadedForActive: true,
    isTransitioning: false,
  };
  assert.deepEqual(resolvePlayAction(playBase), { kind: 'advance_next_clip' });
  assert.deepEqual(resolvePlayAction({ ...playBase, nextClipAvailable: false }), {
    kind: 'notify_offline',
    scope: 'clip',
  });
});

test('shared playback speed migrates legacy keys, saves canonically, and steps in 0.05x bounds', () => {
  assert.equal(SKIP_BACK_SECONDS, 15);
  assert.equal(SKIP_FORWARD_SECONDS, 30);

  const backing = new Map<string, string>();
  const storage = {
    getItem: (k: string) => backing.get(k) ?? null,
    setItem: (k: string, v: string) => {
      backing.set(k, v);
    },
  };

  assert.equal(loadSharedPlaybackSpeed(storage), 1.0);

  // Falls back to reader prefs JSON when no dedicated speed key exists yet
  backing.set('varrovox_reader_prefs_v1', JSON.stringify({ playbackRate: 1.35 }));
  assert.equal(loadSharedPlaybackSpeed(storage), 1.35);

  // Legacy player key takes precedence over reader prefs fallback
  backing.set(PLAYER_SPEED_KEY, '1.25');
  assert.equal(loadSharedPlaybackSpeed(storage), 1.25);

  // Canonical write populates both canonical and legacy player speed keys
  const saved = saveSharedPlaybackSpeed(1.4, storage);
  assert.equal(saved, 1.4);
  assert.equal(backing.get(PLAYBACK_SPEED_KEY), '1.4');
  assert.equal(backing.get(PLAYER_SPEED_KEY), '1.4');
  assert.equal(loadSharedPlaybackSpeed(storage), 1.4);

  // Fine stepper rounds cleanly and clamps to [0.5, 2.5]
  assert.equal(stepPlaybackRate(1.0, PLAYER_SPEED_FINE_STEP), 1.05);
  assert.equal(stepPlaybackRate(1.15, -PLAYER_SPEED_FINE_STEP), 1.1);
  assert.equal(stepPlaybackRate(0.5, -PLAYER_SPEED_FINE_STEP), 0.5);
  assert.equal(stepPlaybackRate(2.5, PLAYER_SPEED_FINE_STEP), 2.5);
});
