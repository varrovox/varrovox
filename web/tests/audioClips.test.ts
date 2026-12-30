import test from 'node:test';
import assert from 'node:assert/strict';

import type { AlignmentChapter } from '../src/lib/api.ts';
import {
  buildAudioStreamUrl,
  chapterMsToClipPos,
  chapterUsesClipOffsets,
  getChapterClips,
  needsCompatAAC,
  trackPosToChapterMs,
} from '../src/lib/audioClips.ts';

const singleFileM4BChapter: AlignmentChapter = {
  index: 2,
  title: 'Chapter 2',
  file: '02-chapter-2.clip',
  stem: '02-chapter-2',
  audio: 'tracks/t000.m4b',
  duration_ms: 120_000,
  clips: [
    {
      track_id: 't000',
      track_file: 't000.m4b',
      track_start_ms: 60_000,
      track_end_ms: 180_000,
      chapter_offset_ms: 0,
    },
  ],
  segments: [],
};

const multiTrackChapter: AlignmentChapter = {
  index: 5,
  title: 'Chapter 5',
  file: '05-chapter-5.md',
  stem: '05-chapter-5',
  audio: 'tracks/t001.mp3',
  duration_ms: 150_000,
  clips: [
    {
      track_id: 't001',
      track_file: 't001.mp3',
      track_start_ms: 40_000,
      track_end_ms: 100_000,
      chapter_offset_ms: 0,
    },
    {
      track_id: 't002',
      track_file: 't002.mp3',
      track_start_ms: 0,
      track_end_ms: 90_000,
      chapter_offset_ms: 60_000,
    },
  ],
  segments: [],
};

const legacyChapter: AlignmentChapter = {
  index: 1,
  title: 'Chapter 1',
  file: '01-ch1.md',
  stem: '01-ch1',
  audio: 'audio/01-ch1.m4a',
  duration_ms: 45_000,
  segments: [],
};

test('getChapterClips normalizes legacy v1 chapter without clips', () => {
  assert.equal(chapterUsesClipOffsets(legacyChapter), false);
  const clips = getChapterClips(legacyChapter);
  assert.equal(clips.length, 1);
  assert.equal(clips[0].track_file, '01-ch1.m4a');
  assert.deepEqual(chapterMsToClipPos(legacyChapter, 12_500), {
    clip: clips[0],
    clipIdx: 0,
    trackMs: 12_500,
  });
});

test('single-file M4B chapter offsets map cleanly and detect chapter boundary', () => {
  assert.equal(chapterUsesClipOffsets(singleFileM4BChapter), true);
  const pos = chapterMsToClipPos(singleFileM4BChapter, 30_000);
  assert.equal(pos?.trackMs, 90_000);
  assert.equal(pos?.clip.track_file, 't000.m4b');

  assert.deepEqual(trackPosToChapterMs(singleFileM4BChapter, 't000.m4b', 90_000, 0), {
    localMs: 30_000,
    clipIdx: 0,
    pastClipEnd: false,
    pastChapterEnd: false,
  });

  const end = trackPosToChapterMs(singleFileM4BChapter, 't000.m4b', 179_980, 0);
  assert.equal(end?.pastClipEnd, true);
  assert.equal(end?.pastChapterEnd, true);
});

test('multi-track-spanning chapter clips map cleanly across track boundaries', () => {
  const firstHalf = chapterMsToClipPos(multiTrackChapter, 25_000);
  assert.equal(firstHalf?.clipIdx, 0);
  assert.equal(firstHalf?.clip.track_file, 't001.mp3');
  assert.equal(firstHalf?.trackMs, 65_000);

  const secondHalf = chapterMsToClipPos(multiTrackChapter, 75_000);
  assert.equal(secondHalf?.clipIdx, 1);
  assert.equal(secondHalf?.clip.track_file, 't002.mp3');
  assert.equal(secondHalf?.trackMs, 15_000);

  const clipBoundary = trackPosToChapterMs(multiTrackChapter, 't001.mp3', 99_990, 0);
  assert.equal(clipBoundary?.pastClipEnd, true);
  assert.equal(clipBoundary?.pastChapterEnd, false);

  const secondMapped = trackPosToChapterMs(multiTrackChapter, 't002.mp3', 15_000, 1);
  assert.equal(secondMapped?.localMs, 75_000);
  assert.equal(secondMapped?.clipIdx, 1);
});

test('needsCompatAAC detects .wma, Safari .ogg, and server-flagged tracks', () => {
  assert.equal(needsCompatAAC('t000.wma', null, false), true);
  assert.equal(needsCompatAAC('t000.ogg', null, true), true);
  assert.equal(needsCompatAAC('t000.ogg', null, false), false);
  assert.equal(
    needsCompatAAC('t000.mp3', { id: 't000', file: 't000.mp3', duration_ms: 1000, needs_transcode: true }, false),
    true
  );
  assert.equal(
    buildAudioStreamUrl('my-book', 't000.wma', 42, true),
    '/api/books/my-book/audio/t000.wma?v=42&compat=aac'
  );
});
