import test from 'node:test';
import assert from 'node:assert/strict';

import {
  HIGHLIGHT_LEAD_MS,
  findSegmentAtTime,
  formatRemainingClock,
  readingSentenceId,
  resolveReaderTogglePlay,
  sanitizeExternalLinkUrl,
  seekStartMSForSeg,
} from '../src/lib/readerSync.ts';
import { parseRouteHash } from '../src/lib/router.ts';
import type { AlignmentChapter, AlignmentSegment } from '../src/lib/api.ts';

function makeChapter(starts: number[]): AlignmentChapter {
  const segments: AlignmentSegment[] = starts.map((s, i) => ({
    id: `p001-s${String(i + 1).padStart(4, '0')}`,
    kind: 'sentence',
    start_ms: s,
    end_ms: i + 1 < starts.length ? starts[i + 1] - 50 : s + 2000,
  }));
  return {
    index: 1,
    title: 'Chapter 1',
    file: '01-ch1.md',
    stem: '01-ch1',
    audio: 'audio/01-ch1.m4a',
    duration_ms: segments.length ? segments[segments.length - 1].end_ms : 0,
    segments,
  };
}

test('parseRouteHash parses shelf, organization, book, studio, read, and listen routes', () => {
  assert.deepEqual(parseRouteHash(''), { name: 'shelf', tab: 'library' });
  assert.deepEqual(parseRouteHash('#/'), { name: 'shelf', tab: 'library' });
  assert.deepEqual(parseRouteHash('#/series'), { name: 'shelf', tab: 'series' });
  assert.deepEqual(parseRouteHash('#/series/the-horus-heresy'), { name: 'series', slug: 'the-horus-heresy' });
  assert.deepEqual(parseRouteHash('#/series/the-horus-heresy/manage'), {
    name: 'series',
    slug: 'the-horus-heresy',
    manage: true,
  });
  assert.deepEqual(parseRouteHash('#/collections'), { name: 'shelf', tab: 'collections' });
  assert.deepEqual(parseRouteHash('#/collections/warhammer-40000'), { name: 'collection', slug: 'warhammer-40000' });
  assert.deepEqual(parseRouteHash('#/collections/warhammer-40000/manage'), {
    name: 'collection',
    slug: 'warhammer-40000',
    manage: true,
  });
  assert.deepEqual(parseRouteHash('#/authors'), { name: 'shelf', tab: 'authors' });
  assert.deepEqual(parseRouteHash('#/authors/dan-abnett'), { name: 'author', slug: 'dan-abnett' });
  assert.deepEqual(parseRouteHash('#/authors/dan-abnett/manage'), {
    name: 'author',
    slug: 'dan-abnett',
    manage: true,
  });
  assert.deepEqual(parseRouteHash('#/books/my-book'), { name: 'book', slug: 'my-book' });
  assert.deepEqual(parseRouteHash('#/books/my-book/manage'), {
    name: 'book',
    slug: 'my-book',
    manage: true,
  });
  assert.deepEqual(parseRouteHash('#/books/my%20book/studio'), { name: 'studio', slug: 'my book' });
  assert.deepEqual(parseRouteHash('#/books/my-book/read/01-ch1.md'), {
    name: 'read',
    slug: 'my-book',
    file: '01-ch1.md',
  });
  assert.deepEqual(parseRouteHash('#/books/my-book/listen'), {
    name: 'read',
    slug: 'my-book',
    file: '',
  });
  assert.deepEqual(parseRouteHash('#/books/my-book/player'), {
    name: 'read',
    slug: 'my-book',
    file: '',
    mode: 'player',
  });
  assert.deepEqual(parseRouteHash('#/books/my-book/player/02-ch2.md'), {
    name: 'read',
    slug: 'my-book',
    file: '02-ch2.md',
    mode: 'player',
  });
  assert.deepEqual(parseRouteHash('#/unknown/path'), {
    name: 'shelf',
    tab: 'library',
  });
  assert.deepEqual(parseRouteHash('#/?q=dune&format=synced&tag=sci-fi'), {
    name: 'shelf',
    tab: 'library',
  });
  assert.deepEqual(parseRouteHash('#?q=dune'), {
    name: 'shelf',
    tab: 'library',
  });
  assert.deepEqual(parseRouteHash('#/series?q=cradle&sort=count'), {
    name: 'shelf',
    tab: 'series',
  });
  assert.deepEqual(parseRouteHash('#/authors?q=wight&sort=name'), {
    name: 'shelf',
    tab: 'authors',
  });
  assert.deepEqual(parseRouteHash('#/collections?q=40k&sort=recent'), {
    name: 'shelf',
    tab: 'collections',
  });
  assert.deepEqual(parseRouteHash('#/books/my-book?from=search'), {
    name: 'book',
    slug: 'my-book',
  });
});

test('parseRouteHash handles malformed URI percent-encoding without throwing', () => {
  const route = parseRouteHash('#/books/100%-bad/read/ch%ZZ.md');
  assert.deepEqual(route, { name: 'read', slug: '100%-bad', file: 'ch%ZZ.md' });
});

test('seekStartMSForSeg applies preroll before nominal start, never negative, and clamps inside short gaps', () => {
  const ch = makeChapter([0, 1000, 1150, 3000]);

  // First segment at 0 never goes negative
  assert.equal(seekStartMSForSeg(ch, ch.segments[0]), 0);

  // Normal preceding sentence: lands strictly before nominal start without crossing into previous start
  const normalSeek = seekStartMSForSeg(ch, ch.segments[1]);
  assert.ok(normalSeek >= ch.segments[0].start_ms && normalSeek < ch.segments[1].start_ms);
  const fullPreroll = ch.segments[1].start_ms - normalSeek;
  assert.ok(fullPreroll > 0);

  // Very short preceding sentence (150ms): clamped inside the previous segment's span (tighter than full preroll)
  const shortGapSeek = seekStartMSForSeg(ch, ch.segments[2]);
  assert.ok(shortGapSeek > ch.segments[1].start_ms && shortGapSeek < ch.segments[2].start_ms);
  assert.ok(ch.segments[2].start_ms - shortGapSeek < fullPreroll);

  // Normal sentence after a short one recovers full preroll without stepping before the short sentence
  const afterShortSeek = seekStartMSForSeg(ch, ch.segments[3]);
  assert.equal(ch.segments[3].start_ms - afterShortSeek, fullPreroll);
  assert.ok(afterShortSeek > ch.segments[2].start_ms);

  // Imported human audio uses a tighter preroll and never backs up past prev.end_ms
  const importedChapter: AlignmentChapter = {
    ...ch,
    segments: [
      { id: 's1', kind: 'sentence', start_ms: 0, end_ms: 950 },
      { id: 's2', kind: 'sentence', start_ms: 1000, end_ms: 1900 },
      { id: 's3', kind: 'sentence', start_ms: 2100, end_ms: 3000 },
    ],
  };
  const importedTight = seekStartMSForSeg(importedChapter, importedChapter.segments[1], true);
  assert.ok(importedTight >= importedChapter.segments[0].end_ms);
  assert.ok(importedTight <= importedChapter.segments[1].start_ms);

  const importedOpenGap = seekStartMSForSeg(importedChapter, importedChapter.segments[2], true);
  const ttsOpenGap = seekStartMSForSeg(importedChapter, importedChapter.segments[2], false);
  assert.ok(importedOpenGap >= importedChapter.segments[1].end_ms);
  assert.ok(importedOpenGap < importedChapter.segments[2].start_ms);
  assert.ok(importedOpenGap > ttsOpenGap);
});

test('findSegmentAtTime matches linear scan across hint, sequential, backward, and 1000-segment seeks', () => {
  const starts: number[] = [];
  for (let i = 0; i < 1000; i++) {
    starts.push(500 + i * 1200);
  }
  const ch = makeChapter(starts);

  // Before first segment -> index 0
  assert.equal(findSegmentAtTime(ch, 0)?.index, 0);

  // Sequential playback with hint fast path
  let hint = -1;
  for (let i = 0; i < 20; i++) {
    const ms = starts[i] + 100;
    const hit = findSegmentAtTime(ch, ms, hint);
    assert.ok(hit);
    assert.equal(hit.index, i);
    hint = hit.index;
  }

  // Highlight lead advances the boundary before nominal start_ms
  assert.ok(HIGHLIGHT_LEAD_MS > 0);
  const justBeforeNext = starts[10] - HIGHLIGHT_LEAD_MS;
  assert.equal(findSegmentAtTime(ch, justBeforeNext, 9)?.index, 10);
  assert.equal(findSegmentAtTime(ch, justBeforeNext - 1, 9)?.index, 9);

  // Large forward jump & backward seek
  assert.equal(findSegmentAtTime(ch, starts[875] + 250, 10)?.index, 875);
  assert.equal(findSegmentAtTime(ch, starts[42] + 10, 875)?.index, 42);
  assert.equal(findSegmentAtTime(ch, starts[999] + 5000, 0)?.index, 999);

  // Empty chapter returns null
  assert.equal(findSegmentAtTime(makeChapter([]), 500), null);
});

function parseClockSeconds(text: string): number {
  const clean = text.replace(/^\u2212/, '');
  const parts = clean.split(':').map(Number);
  return parts.length === 3 ? parts[0] * 3600 + parts[1] * 60 + parts[2] : parts[0] * 60 + parts[1];
}

function fmtElapsed(sec: number): string {
  const total = Math.floor(Math.max(0, sec));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, '0')}`;
}

test('formatRemainingClock derives from displayed whole seconds, pairs cleanly with elapsed, and omits sign at zero', () => {
  assert.equal(formatRemainingClock(0, 0), '0:00');
  assert.equal(formatRemainingClock(0, 30.022, 1.0), '−0:30');
  assert.equal(formatRemainingClock(5, 30.022, 1.0), '−0:25');
  assert.equal(formatRemainingClock(29.6, 30.022, 1.0), '−0:01');
  assert.equal(formatRemainingClock(30.0, 30.022, 1.0), '0:00');
  assert.equal(formatRemainingClock(30.022, 30.022, 1.0), '0:00');
  assert.equal(formatRemainingClock(0, 20.04, 1.0), '−0:20');
  assert.equal(formatRemainingClock(10, 70, 1.0), '−1:00');
  assert.equal(formatRemainingClock(10, 70, 2.0), '−0:30');
  assert.equal(formatRemainingClock(0, 7200, 1.5), '−1:20:00');
  assert.equal(formatRemainingClock(100, 60, 1.0), '0:00');

  // Pair with displayed elapsed over both a 30.02s and a 30.6s chapter:
  // at 1×, displayed elapsed + displayed remaining === displayed total (30s) at every point,
  // and zero never carries a minus sign.
  for (const dur of [30.02, 30.6]) {
    const expectedTotal = Math.floor(dur);
    for (const t of [0, 0.4, 0.9, 5, 15.5, 29.0, 29.6, 30.0, dur]) {
      const elapsed = fmtElapsed(Math.min(t, dur));
      const rem = formatRemainingClock(t, dur, 1.0);
      assert.equal(
        parseClockSeconds(elapsed) + parseClockSeconds(rem),
        expectedTotal,
        `dur=${dur} t=${t}: ${elapsed} + ${rem} !== ${expectedTotal}s`
      );
      if (parseClockSeconds(rem) === 0) {
        assert.equal(rem, '0:00', `zero remaining must have no minus sign (dur=${dur}, t=${t})`);
      } else {
        assert.ok(rem.startsWith('\u2212'), `non-zero remaining must start with U+2212 (got ${rem})`);
      }
    }
  }
});

test('sanitizeExternalLinkUrl allows only http(s) and mailto URLs', () => {
  assert.equal(sanitizeExternalLinkUrl('https://varrovox.com/docs'), 'https://varrovox.com/docs');
  assert.equal(sanitizeExternalLinkUrl('http://example.com/page'), 'http://example.com/page');
  assert.equal(sanitizeExternalLinkUrl('mailto:hello@example.com'), 'mailto:hello@example.com');
  assert.equal(sanitizeExternalLinkUrl('javascript:alert(1)'), null);
  assert.equal(sanitizeExternalLinkUrl('file:///etc/passwd'), null);
  assert.equal(sanitizeExternalLinkUrl('smb://nas/share'), null);
  assert.equal(sanitizeExternalLinkUrl('tel:+15551234567'), null);
  assert.equal(sanitizeExternalLinkUrl('data:text/html,<script>alert(1)</script>'), null);
  assert.equal(sanitizeExternalLinkUrl(''), null);
  assert.equal(sanitizeExternalLinkUrl(null), null);
});

test('readingSentenceId follows narration while playing and the page while paused', () => {
  // Paused in chapter 15 while reading chapter 5: a bookmark belongs to the page on screen.
  assert.equal(readingSentenceId(false, 'p015-s0040', 'p005-s0002'), 'p005-s0002');
  assert.equal(readingSentenceId(true, 'p015-s0040', 'p005-s0002'), 'p015-s0040');
  assert.equal(readingSentenceId(false, 'p015-s0040', ''), 'p015-s0040');
  assert.equal(readingSentenceId(true, '', 'p005-s0002'), 'p005-s0002');
});

test('resolveReaderTogglePlay restarts finished books, advances after end-of-chapter sleep, and preserves 12s resume heuristic', () => {
  // Finished book at end -> restart from chapter 1
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: true,
      chapterEndedAwaitingNext: false,
      audioEnded: true,
      hasActiveAudioOnVisibleChapter: true,
      currentSec: 120,
      durationSec: 120,
      visibleSegStartMS: 118000,
      hasNextPlayableChapter: false,
    }),
    'restart-book'
  );
  // Finished book where user navigated back to an earlier chapter -> play from visible
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: true,
      chapterEndedAwaitingNext: false,
      audioEnded: true,
      hasActiveAudioOnVisibleChapter: false,
      currentSec: 120,
      durationSec: 120,
      visibleSegStartMS: null,
      hasNextPlayableChapter: false,
    }),
    'play-from-visible'
  );
  // Stopped at end of chapter (e.g. end-of-chapter sleep) with next chapter ready -> advance
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: false,
      chapterEndedAwaitingNext: true,
      audioEnded: true,
      hasActiveAudioOnVisibleChapter: true,
      currentSec: 60,
      durationSec: 60,
      visibleSegStartMS: 58000,
      hasNextPlayableChapter: true,
    }),
    'advance-next-chapter'
  );
  // Stopped at end of final chapter without next -> restart book
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: false,
      chapterEndedAwaitingNext: true,
      audioEnded: true,
      hasActiveAudioOnVisibleChapter: true,
      currentSec: 60,
      durationSec: 60,
      visibleSegStartMS: 58000,
      hasNextPlayableChapter: false,
    }),
    'restart-book'
  );
  // Paused mid-chapter near current time -> resume current
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: false,
      chapterEndedAwaitingNext: false,
      audioEnded: false,
      hasActiveAudioOnVisibleChapter: true,
      currentSec: 30,
      durationSec: 120,
      visibleSegStartMS: 32000,
      hasNextPlayableChapter: true,
    }),
    'resume-current'
  );
  // Paused mid-chapter but paged >12s away -> jump to visible segment
  assert.equal(
    resolveReaderTogglePlay({
      isBookFinished: false,
      chapterEndedAwaitingNext: false,
      audioEnded: false,
      hasActiveAudioOnVisibleChapter: true,
      currentSec: 30,
      durationSec: 120,
      visibleSegStartMS: 65000,
      hasNextPlayableChapter: true,
    }),
    'jump-to-visible-segment'
  );
});
