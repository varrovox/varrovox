import test from 'node:test';
import assert from 'node:assert/strict';

import type { BookDetail, ChapterStatus } from '../src/lib/api.ts';
import {
  buildHeroFacts,
  buildHeroMetaFacts,
  computeBookFlags,
  computeBookPosition,
  computeChapterAvailability,
  computeHeroStatus,
  computeReaderDownloads,
  filterBookChapters,
  formatBookDuration,
  formatChapterClock,
  formatFinishedRelative,
  isCurrentChapter,
  isEarlierChapter,
  isFinishedBook,
  prettyGenre,
  primaryBookActionLabel,
} from '../src/lib/book.ts';

function makeChapter(overrides: Partial<ChapterStatus> = {}): ChapterStatus {
  return {
    index: 1,
    title: 'Chapter One',
    file: '01-one.md',
    stem: '01-one',
    enabled: true,
    rendered: true,
    audio_file: 'audio/01-one.m4a',
    duration_ms: 1055000, // 17:35
    segments: 42,
    ...overrides,
  };
}

function makeDetail(overrides: {
  summary?: Partial<BookDetail['summary']>;
  config?: Partial<BookDetail['config']>;
  chapters?: ChapterStatus[];
  progress?: BookDetail['progress'];
  extra?: Partial<BookDetail>;
} = {}): BookDetail {
  const chapters = overrides.chapters ?? [
    makeChapter({ index: 1, title: 'Opening', file: '01-open.md', audio_file: 'audio/01.m4a' }),
    makeChapter({ index: 2, title: 'Middle', file: '02-mid.md', audio_file: 'audio/02.m4a' }),
    makeChapter({ index: 3, title: 'Ending', file: '03-end.md', audio_file: 'audio/03.m4a' }),
  ];
  return {
    summary: {
      slug: 'sample-book',
      title: 'Sample Book',
      subtitle: '',
      author: 'Jane Doe',
      year: 2020,
      genre: 'FIC000000 FICTION / Science Fiction / General',
      isbn: '',
      voice: 'bm_lewis',
      lang: 'b',
      speed: 1,
      has_epub: true,
      is_legacy: false,
      audio_source: 'tts',
      has_alignment: true,
      chapter_count: chapters.length,
      rendered_chapters: chapters.filter((c) => c.rendered).length,
      total_duration_ms: 3600000 * 8 + 49 * 60000,
      scan_unknowns: 0,
      tags: [],
      added_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
      ...(overrides.summary || {}),
    },
    config: {
      title: 'Sample Book',
      subtitle: '',
      author: 'Jane Doe',
      audio_source: 'tts',
      year: 2020,
      genre: 'FIC000000 FICTION / Science Fiction / General',
      language: 'en',
      isbn: '',
      identifiers: [],
      description: '',
      cover: '',
      voice: 'bm_lewis',
      lang: 'b',
      speed: 1,
      lexicons: [],
      tags: [],
      pauses: { heading: 0.5, subheading: 0.4, paragraph: 0.4, section: 1.0, chapter_start: 1.0, chapter_end: 1.5 },
      chapters: [],
      ...(overrides.config || {}),
    },
    chapters,
    all_scripts: [],
    progress: overrides.progress ?? null,
    ...(overrides.extra || {}),
  };
}

test('computeBookFlags mirrors legacy book-kind predicates', () => {
  const synced = computeBookFlags(makeDetail());
  assert.equal(synced.hasEPUB, true);
  assert.equal(synced.isImported, false);
  assert.equal(synced.isAudioOnly, false);
  assert.equal(synced.isReadyToSync, false);
  assert.equal(synced.renderPct, 100);

  const audioOnly = computeBookFlags(
    makeDetail({
      summary: { has_epub: false, audio_source: 'imported', is_legacy: false },
      config: { audio_source: 'imported' },
    })
  );
  assert.equal(audioOnly.hasEPUB, false);
  assert.equal(audioOnly.isImported, true);
  assert.equal(audioOnly.isAudioOnly, true);

  const readyToSync = computeBookFlags(
    makeDetail({
      summary: { has_epub: true, has_external_audio: true, has_alignment: false, origin: 'external', epub_extracted: false },
      extra: { external_audio_tracks: 12 },
    })
  );
  assert.equal(readyToSync.isExternal, true);
  assert.equal(readyToSync.needsExtract, true);
  assert.equal(readyToSync.hasExternalAudio, true);
  assert.equal(readyToSync.isReadyToSync, true);

  const zeroCopy = computeBookFlags(
    makeDetail({
      summary: { has_epub: true, has_alignment: true, audio_source: 'imported' },
      extra: { zero_copy_aligned: true },
    })
  );
  assert.equal(zeroCopy.isZeroCopySynced, true);
});

test('primaryBookActionLabel follows exact legacy chain in sentence case', () => {
  // Legacy book -> no primary action
  assert.equal(primaryBookActionLabel(makeDetail({ summary: { is_legacy: true } })), null);

  // Unstarted text-only -> Start reading
  assert.equal(
    primaryBookActionLabel(
      makeDetail({
        summary: { rendered_chapters: 0, has_alignment: false },
        chapters: [makeChapter({ rendered: false })],
      })
    ),
    'Start reading'
  );

  // Unstarted with audio + EPUB -> Read and listen
  assert.equal(primaryBookActionLabel(makeDetail()), 'Read and listen');

  // Unstarted audio-only -> Listen
  assert.equal(
    primaryBookActionLabel(
      makeDetail({ summary: { has_epub: false, audio_source: 'imported' }, config: { audio_source: 'imported' } })
    ),
    'Listen'
  );

  // In progress -> Continue
  assert.equal(
    primaryBookActionLabel(
      makeDetail({
        progress: {
          book_slug: 'sample-book',
          chapter_file: '02-mid.md',
          sentence_id: 's1',
          position_ms: 120000,
          updated_at: '2026-06-01T00:00:00Z',
        },
      })
    ),
    'Continue'
  );

  // Finished EPUB -> Read again; Finished audio-only -> Listen again
  assert.equal(
    primaryBookActionLabel(
      makeDetail({
        progress: {
          book_slug: 'sample-book',
          chapter_file: '03-end.md',
          sentence_id: '',
          position_ms: 0,
          finished_at: '2026-06-01T00:00:00Z',
          updated_at: '2026-06-01T00:00:00Z',
        },
      })
    ),
    'Read again'
  );
  assert.equal(
    primaryBookActionLabel(
      makeDetail({
        summary: { has_epub: false, audio_source: 'imported' },
        config: { audio_source: 'imported' },
        progress: {
          book_slug: 'sample-book',
          chapter_file: '03-end.md',
          sentence_id: '',
          position_ms: 0,
          finished_at: '2026-06-01T00:00:00Z',
          updated_at: '2026-06-01T00:00:00Z',
        },
      })
    ),
    'Listen again'
  );
});

test('prettyGenre and buildHeroFacts match legacy logic', () => {
  assert.equal(prettyGenre('BUS050000 BUSINESS & ECONOMICS / Personal Finance / General'), 'Personal Finance');
  assert.equal(prettyGenre('FIC028000 FICTION / SCIENCE FICTION / GENERAL'), 'Science Fiction');
  assert.equal(prettyGenre('Science Fiction, Space Opera'), 'Science Fiction, Space Opera');
  assert.equal(prettyGenre('#genre'), '');
  assert.equal(prettyGenre('Audiobook'), '');
  assert.equal(prettyGenre(''), '');

  assert.deepEqual(buildHeroMetaFacts(makeDetail()), ['8h 49m', '3 chapters']);
  assert.deepEqual(buildHeroFacts(makeDetail()), ['8h 49m', '3 chapters', 'Science Fiction']);

  // Imported synced book with partial unrendered chapters shows "N synced chapters"
  const partialImported = makeDetail({
    summary: { audio_source: 'imported', rendered_chapters: 2, total_duration_ms: 3600000, genre: '' },
    config: { audio_source: 'imported' },
    chapters: [
      makeChapter({ index: 1, rendered: true }),
      makeChapter({ index: 2, rendered: true }),
      makeChapter({ index: 3, rendered: false }),
    ],
  });
  assert.deepEqual(buildHeroFacts(partialImported), ['1h 0m', '2 synced chapters']);
});

test('computeHeroStatus covers all book kinds and finished timestamps', () => {
  const now = Date.parse('2026-06-10T12:00:00Z');
  assert.equal(computeHeroStatus(makeDetail(), now)?.text, 'Synced');

  const textOnly = makeDetail({
    summary: { rendered_chapters: 0, has_alignment: false },
    chapters: [makeChapter({ rendered: false })],
  });
  assert.equal(computeHeroStatus(textOnly, now)?.text, 'Text only');

  const audioOnly = makeDetail({
    summary: { has_epub: false, audio_source: 'imported' },
    config: { audio_source: 'imported' },
  });
  assert.equal(computeHeroStatus(audioOnly, now)?.text, 'Audio only');

  const missingFile = makeDetail({
    summary: { has_epub: false, audio_source: 'imported', missing: true },
    config: { audio_source: 'imported' },
  });
  assert.equal(computeHeroStatus(missingFile, now)?.text, 'File missing from library');

  const readyToSync = makeDetail({
    summary: { has_epub: true, has_external_audio: true, has_alignment: false, rendered_chapters: 0 },
    chapters: [makeChapter({ rendered: false })],
  });
  assert.equal(computeHeroStatus(readyToSync, now)?.text, 'Ready to sync');

  const midRender = makeDetail({
    summary: { audio_source: 'tts', rendered_chapters: 1, has_alignment: false },
    chapters: [
      makeChapter({ index: 1, rendered: true }),
      makeChapter({ index: 2, rendered: false }),
      makeChapter({ index: 3, rendered: false }),
    ],
  });
  assert.equal(computeHeroStatus(midRender, now)?.text, 'Audio for 1 of 3 chapters');

  const finished = makeDetail({
    progress: {
      book_slug: 'sample-book',
      chapter_file: '03-end.md',
      sentence_id: '',
      position_ms: 0,
      finished_at: '2026-06-07T12:00:00Z',
      updated_at: '2026-06-07T12:00:00Z',
    },
  });
  assert.equal(computeHeroStatus(finished, now)?.text, 'Finished 3 days ago');
  assert.equal(formatFinishedRelative('2026-06-09T12:00:00Z', now), 'yesterday');
  assert.equal(formatBookDuration(95000), '1m 35s');
  assert.equal(formatChapterClock(760000), '12:40');
});

test('filterBookChapters, isCurrentChapter, isEarlierChapter, computeBookPosition, and availability', () => {
  const chapters = [
    makeChapter({ index: 1, title: 'Prologue', file: '01-pro.md', audio_file: 'audio/01.m4a', rendered: true }),
    makeChapter({ index: 2, title: 'The Journey', file: '02-jour.md', audio_file: 'audio/02.m4a', rendered: true, duration_ms: 1055000 }),
    makeChapter({ index: 10, title: 'Afterword', file: '10-aft.md', audio_file: '', rendered: false, duration_ms: 0 }),
  ];

  assert.deepEqual(
    filterBookChapters(chapters, '', 'rendered').map((c) => c.index),
    [1, 2]
  );
  assert.deepEqual(
    filterBookChapters(chapters, '', 'unrendered').map((c) => c.index),
    [10]
  );
  assert.deepEqual(
    filterBookChapters(chapters, '02', 'all').map((c) => c.index),
    [2]
  );
  assert.deepEqual(
    filterBookChapters(chapters, 'jour', 'all').map((c) => c.index),
    [2]
  );

  const detail = makeDetail({
    chapters,
    summary: {
      chapter_count: 3,
      progress: {
        chapter_file: '02-jour.md',
        chapter_index: 2,
        chapter_title: 'The Journey',
        position_ms: 760000,
        percent: 42,
        updated_at: '2026-06-01T00:00:00Z',
      },
    },
    progress: {
      book_slug: 'sample-book',
      chapter_file: '02-jour.md',
      sentence_id: 's10',
      position_ms: 760000, // 12:40
      updated_at: '2026-06-01T00:00:00Z',
    },
  });

  assert.equal(isCurrentChapter(detail, chapters[1]), true);
  assert.equal(isCurrentChapter(detail, chapters[0]), false);
  assert.equal(isEarlierChapter(detail, chapters[0]), true);
  assert.equal(isEarlierChapter(detail, chapters[1]), false);
  assert.equal(isEarlierChapter(detail, chapters[2]), false);

  const pos = computeBookPosition(detail);
  assert.ok(pos);
  assert.equal(pos.heroSummary, 'Ch. 2 of 3 · 42%');
  assert.equal(pos.heroClock, '12:40 of 17:35');
  assert.equal(pos.chapterStateLine, 'Paused at 12:40 of 17:35');
  assert.equal(pos.chapterProgressPct, 72);

  // Per-chapter offline/online availability
  const savedSet = new Set(['01.m4a']);
  const ch1Off = computeChapterAvailability(chapters[0], {
    isOffline: true,
    isLegacy: false,
    hasEPUB: true,
    hasOfflineRecord: true,
    savedAudioFiles: savedSet,
  });
  assert.equal(ch1Off.savedLocally, true);
  assert.equal(ch1Off.canListen, true);
  assert.equal(ch1Off.audioUnavailableOffline, false);

  const ch2Off = computeChapterAvailability(chapters[1], {
    isOffline: true,
    isLegacy: false,
    hasEPUB: false,
    hasOfflineRecord: true,
    savedAudioFiles: savedSet,
  });
  assert.equal(ch2Off.savedLocally, false);
  assert.equal(ch2Off.canListen, false);
  assert.equal(ch2Off.audioUnavailableOffline, true);
  assert.equal(ch2Off.canOpen, false);

  const ch2EpubOff = computeChapterAvailability(chapters[1], {
    isOffline: true,
    isLegacy: false,
    hasEPUB: true,
    hasOfflineRecord: true,
    savedAudioFiles: savedSet,
  });
  assert.equal(ch2EpubOff.audioUnavailableOffline, true);
  assert.equal(ch2EpubOff.canOpen, true); // EPUB text can still open offline
});

test('computeReaderDownloads returns only reader-available downloads under legacy conditions', () => {
  const full = makeDetail({
    extra: { readaloud_path: '/a.epub', m4b_path: '/b.m4b' },
  });
  assert.deepEqual(
    computeReaderDownloads(full).map((r) => r.id),
    ['readaloud', 'm4b', 'original']
  );

  const epubOnly = makeDetail();
  assert.deepEqual(
    computeReaderDownloads(epubOnly).map((r) => r.id),
    ['original']
  );

  const audioOnly = makeDetail({
    summary: { has_epub: false, audio_source: 'imported' },
    config: { audio_source: 'imported' },
    extra: { m4b_path: '/b.m4b', published_m4b: true },
  });
  const rows = computeReaderDownloads(audioOnly);
  assert.deepEqual(
    rows.map((r) => r.id),
    ['m4b']
  );
  assert.equal(rows[0].subtitle, 'Published to external library');
});

test('finished status and percent trust detail.progress over stale summary.progress copies', () => {
  const chapters = [
    makeChapter({ index: 1, title: 'Opening', file: '01-open.md', duration_ms: 600000 }),
    makeChapter({ index: 2, title: 'Middle', file: '02-mid.md', duration_ms: 600000 }),
    makeChapter({ index: 3, title: 'Ending', file: '03-end.md', duration_ms: 600000 }),
  ];

  // Book finished earlier (stale summary.progress), then reopened & read offline (detail.progress updated, no finished_at)
  const rereadOffline = makeDetail({
    chapters,
    summary: {
      chapter_count: 3,
      progress: {
        chapter_file: '03-end.md',
        chapter_index: 3,
        chapter_title: 'Ending',
        position_ms: 600000,
        percent: 100,
        finished_at: '2026-06-01T00:00:00Z',
        updated_at: '2026-06-01T00:00:00Z',
      },
    },
    progress: {
      book_slug: 'sample-book',
      chapter_file: '02-mid.md',
      sentence_id: 's5',
      position_ms: 120000,
      updated_at: '2026-06-05T12:00:00Z',
    },
  });

  assert.equal(isFinishedBook(rereadOffline), false);
  assert.equal(computeBookFlags(rereadOffline).isFinished, false);
  assert.equal(primaryBookActionLabel(rereadOffline), 'Continue');
  assert.equal(computeHeroStatus(rereadOffline)?.text, 'Synced');

  // Stale summary percent (100%) is ignored; without detail.progress.percentage we show chapter position without percent.
  const posNoPct = computeBookPosition(rereadOffline);
  assert.ok(posNoPct);
  assert.equal(posNoPct.percent, null);
  assert.equal(posNoPct.heroSummary, 'Ch. 2 of 3');

  // When updated_at differs but detail.progress.percentage is present, use detail.progress.percentage.
  const rereadWithPct = makeDetail({
    chapters,
    summary: rereadOffline.summary,
    progress: {
      ...rereadOffline.progress!,
      percentage: 0.46,
    },
  });
  const posDetailPct = computeBookPosition(rereadWithPct);
  assert.ok(posDetailPct);
  assert.equal(posDetailPct.percent, 46);
  assert.equal(posDetailPct.heroSummary, 'Ch. 2 of 3 · 46%');

  // When updated_at matches, summary.progress.percent is used.
  const syncedTs = makeDetail({
    chapters,
    summary: {
      chapter_count: 3,
      progress: {
        chapter_file: '02-mid.md',
        chapter_index: 2,
        chapter_title: 'Middle',
        position_ms: 120000,
        percent: 51,
        updated_at: '2026-06-05T12:00:00Z',
      },
    },
    progress: {
      book_slug: 'sample-book',
      chapter_file: '02-mid.md',
      sentence_id: 's5',
      position_ms: 120000,
      updated_at: '2026-06-05T12:00:00Z',
    },
  });
  const posMatched = computeBookPosition(syncedTs);
  assert.ok(posMatched);
  assert.equal(posMatched.percent, 51);
  assert.equal(posMatched.heroSummary, 'Ch. 2 of 3 · 51%');
});
