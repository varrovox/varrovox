import test from 'node:test';
import assert from 'node:assert/strict';

import type { BookSummary, SeriesBookEntry, SeriesSummary } from '../src/lib/api.ts';
import { displayBookTitle } from '../src/lib/shelf.ts';
import {
  classifyDetailError,
  computeSeriesNextUp,
  computeSeriesYearRange,
  formatAuthorFacts,
  formatAuthorLine,
  formatCollectionFacts,
  formatCollectionKind,
  formatDetailDuration,
  formatSequenceLabel,
  formatSeriesFacts,
  groupAuthorBooks,
  sortSeriesBooks,
} from '../src/lib/detail.ts';

function makeBook(overrides: Partial<BookSummary> = {}): BookSummary {
  return {
    slug: 'book-a',
    title: 'Book A',
    subtitle: '',
    author: 'Author A',
    year: 0,
    genre: '',
    isbn: '',
    voice: '',
    lang: 'en',
    speed: 1,
    cover_path: '',
    is_legacy: false,
    has_scan: false,
    has_alignment: false,
    has_m4b: false,
    has_readaloud: false,
    chapter_count: 10,
    rendered_chapters: 10,
    total_duration_ms: 0,
    scan_unknowns: 0,
    tags: [],
    added_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

function makeEntry(
  slug: string,
  title: string | null | undefined,
  sequence: number,
  year = 0,
  sequence_label?: string
): SeriesBookEntry {
  return {
    book: makeBook({ slug, title: title as string, year }),
    sequence,
    sequence_label,
    is_primary: true,
  };
}

function makeSeries(overrides: Partial<SeriesSummary> = {}): SeriesSummary {
  return {
    id: 's1',
    slug: 'cradle',
    name: 'Cradle',
    sort_name: 'cradle',
    book_count: 3,
    read_count: 0,
    in_progress_count: 0,
    total_duration_ms: 0,
    authors: ['Will Wight'],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: [],
    ...overrides,
  };
}

test('sortSeriesBooks preserves sequence order and matches legacy year & title sorts with null-safe titles', () => {
  const entries = [
    makeEntry('b1', 'Book 10', 1, 2020),
    makeEntry('b2', 'Book 2', 2, 0),
    makeEntry('b3', 'Alpha', 3, 2018),
    makeEntry('b4', null, 4, 2020),
    makeEntry('b5', 'Beta', 0, 2020),
  ];

  // Sequence preserves input order without mutating input array
  const seqSorted = sortSeriesBooks(entries, 'sequence');
  assert.deepEqual(
    seqSorted.map((e) => e.book.slug),
    ['b1', 'b2', 'b3', 'b4', 'b5']
  );
  assert.notEqual(seqSorted, entries);

  // Year: dated books asc before undated (0), then sequence (0 treated as 99999), then title
  const yearSorted = sortSeriesBooks(entries, 'year');
  assert.deepEqual(
    yearSorted.map((e) => e.book.slug),
    ['b3', 'b1', 'b4', 'b5', 'b2']
  );

  // Title: natural numeric collation, null title safely ordered without throwing
  const titleSorted = sortSeriesBooks(entries, 'title');
  assert.deepEqual(
    titleSorted.map((e) => e.book.slug),
    ['b4', 'b3', 'b5', 'b2', 'b1']
  );

  // Null/undefined input returns empty array
  assert.deepEqual(sortSeriesBooks(null, 'year'), []);
  assert.deepEqual(sortSeriesBooks(undefined, 'title'), []);
});

test('computeSeriesYearRange ignores pre-1400/missing years and formats single or range', () => {
  assert.equal(computeSeriesYearRange(null), '');
  assert.equal(computeSeriesYearRange([]), '');
  assert.equal(computeSeriesYearRange([makeEntry('a', 'A', 1, 0), makeEntry('b', 'B', 2, 1200)]), '');
  assert.equal(computeSeriesYearRange([makeEntry('a', 'A', 1, 2016)]), '2016');
  assert.equal(
    computeSeriesYearRange([makeEntry('a', 'A', 1, 2016), makeEntry('b', 'B', 2, 2016)]),
    '2016'
  );
  assert.equal(
    computeSeriesYearRange([
      makeEntry('a', 'A', 1, 2023),
      makeEntry('b', 'B', 2, 0),
      makeEntry('c', 'C', 3, 2016),
    ]),
    '2016–2023'
  );
});

test('formatAuthorLine handles 0, 1, 2, 3+ authors and filters null/blank entries', () => {
  assert.equal(formatAuthorLine(null), '');
  assert.equal(formatAuthorLine([]), '');
  assert.equal(formatAuthorLine([null, undefined, '  ']), '');
  assert.equal(formatAuthorLine(['Will Wight']), 'Will Wight');
  assert.equal(formatAuthorLine(['Dan Abnett', 'Graham McNeill']), 'Dan Abnett · Graham McNeill');
  assert.equal(
    formatAuthorLine(['Dan Abnett', null, 'Graham McNeill', 'Ben Counter', '  ']),
    'Dan Abnett, Graham McNeill & 1 more'
  );
  assert.equal(
    formatAuthorLine(['A', 'B', 'C', 'D']),
    'A, B & 2 more'
  );
});

test('formatSequenceLabel prefixes plain numeric custom labels with #, keeps prose labels, and returns empty when unnumbered', () => {
  assert.equal(formatSequenceLabel(3), '#3');
  assert.equal(formatSequenceLabel(1.5), '#1.5');
  assert.equal(formatSequenceLabel(2.25), '#2.25');
  assert.equal(formatSequenceLabel(2.0), '#2');
  assert.equal(formatSequenceLabel(2.5, '2.5'), '#2.5');
  assert.equal(formatSequenceLabel(0, ' 2.50 '), '#2.5');
  assert.equal(formatSequenceLabel(3, '3'), '#3');
  assert.equal(formatSequenceLabel(3, '  Book 0.5  '), 'Book 0.5');
  assert.equal(formatSequenceLabel(0, 'Prologue'), 'Prologue');
  assert.equal(formatSequenceLabel(0), '');
  assert.equal(formatSequenceLabel(-1), '');
  assert.equal(formatSequenceLabel(null, null), '');
  assert.equal(formatSequenceLabel(Number.NaN, '   '), '');
});

test('formatDetailDuration formats exact hours cleanly and retains minutes/seconds when non-zero', () => {
  assert.equal(formatDetailDuration(0), '');
  assert.equal(formatDetailDuration(null), '');
  assert.equal(formatDetailDuration(62 * 3600 * 1000), '62h');
  assert.equal(formatDetailDuration((19 * 3600 + 12 * 60) * 1000), '19h 12m');
  assert.equal(formatDetailDuration(45 * 60 * 1000), '45m');
  assert.equal(formatDetailDuration((4 * 60 + 30) * 1000), '4m 30s');
  assert.equal(formatDetailDuration(30 * 1000), '30s');
});

test('hero facts lines format series, author, and collection facts accurately', () => {
  assert.equal(
    formatSeriesFacts({ book_count: 7, total_duration_ms: 62 * 3600 * 1000, read_count: 3 }),
    '7 books · 62h · 3 of 7 finished'
  );
  assert.equal(
    formatSeriesFacts({ book_count: 2, total_duration_ms: (7 * 3600 + 37 * 60) * 1000, read_count: 0 }, '2001–2011'),
    '2 books · 7h 37m · 2001–2011'
  );
  assert.equal(
    formatSeriesFacts({ book_count: 3, total_duration_ms: 15 * 3600 * 1000, read_count: 1 }, '2001–2025'),
    '3 books · 15h · 2001–2025 · 1 of 3 finished'
  );
  assert.equal(
    formatSeriesFacts({ book_count: 1, total_duration_ms: 0, read_count: 0 }),
    '1 book'
  );
  assert.equal(
    formatSeriesFacts({ book_count: 0, total_duration_ms: 0, read_count: 0 }),
    '0 books'
  );

  assert.equal(
    formatAuthorFacts({
      book_count: 24,
      series_count: 5,
      total_duration_ms: 310 * 3600 * 1000,
      read_count: 12,
    }),
    '24 books · 5 series · 310h · 12 finished'
  );
  assert.equal(
    formatAuthorFacts({ book_count: 1, series_count: 0, total_duration_ms: 0, read_count: 0 }),
    '1 book'
  );

  assert.equal(
    formatCollectionFacts({
      series_count: 3,
      book_count: 18,
      total_duration_ms: 120 * 3600 * 1000,
      read_count: 5,
    }),
    '3 series · 18 books · 120h · 5 finished'
  );
  assert.equal(
    formatCollectionFacts({ series_count: 0, book_count: 1, total_duration_ms: 0, read_count: 0 }),
    '1 book'
  );
  assert.equal(
    formatCollectionFacts({ series_count: 0, book_count: 0, total_duration_ms: 0, read_count: 0 }),
    '0 books'
  );
});

test('computeSeriesNextUp produces Continue/Start labels, Book N captions, subtitle stripping, and null-safety', () => {
  assert.equal(computeSeriesNextUp(null), null);
  assert.equal(computeSeriesNextUp(makeSeries({ next_book_slug: '' })), null);

  // In progress with sequence and subtitle
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        next_book_slug: 'flight',
        next_book_title: 'Flight of the Eisenstein: The Horus Heresy, Book 4',
        next_book_sequence: 4,
        next_book_in_progress: true,
      }),
      null,
      displayBookTitle
    ),
    {
      slug: 'flight',
      buttonLabel: 'Continue',
      caption: 'Book 4 · Flight of the Eisenstein',
    }
  );

  // Not started, null next_book_title falls back to book entry title
  const entries = [makeEntry('bk2', 'Soulsmith: Cradle Book 2', 2, 2016)];
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        next_book_slug: 'bk2',
        next_book_title: null as unknown as string,
        next_book_sequence: 2,
        next_book_in_progress: false,
      }),
      entries,
      displayBookTitle
    ),
    {
      slug: 'bk2',
      buttonLabel: 'Start',
      caption: 'Book 2 · Soulsmith',
    }
  );

  // Custom prose sequence label stays unchanged; numeric custom label gets "Book N"
  const customEntries = [
    makeEntry('bk0', 'Threshold', 0, 2024, 'Prologue'),
    makeEntry('bk25', 'Greek Lives', 2.5, 2020, '2.5'),
  ];
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        next_book_slug: 'bk0',
        next_book_title: 'Threshold',
        next_book_sequence: 0,
        next_book_in_progress: false,
      }),
      customEntries,
      displayBookTitle
    ),
    {
      slug: 'bk0',
      buttonLabel: 'Start',
      caption: 'Prologue · Threshold',
    }
  );
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        next_book_slug: 'bk25',
        next_book_title: 'Greek Lives',
        next_book_sequence: 2.5,
        next_book_in_progress: true,
      }),
      customEntries,
      displayBookTitle
    ),
    {
      slug: 'bk25',
      buttonLabel: 'Continue',
      caption: 'Book 2.5 · Greek Lives',
    }
  );

  // Titles starting with the series name show the part after the separator, and the page's
  // series name wins over book.series when a book belongs to multiple series.
  const multiSeriesEntry = makeEntry('tfe', 'Mistborn: The Final Empire', 1, 2006);
  multiSeriesEntry.book.series = 'Cosmere';
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        name: 'Mistborn',
        next_book_slug: 'tfe',
        next_book_title: 'Mistborn: The Final Empire',
        next_book_sequence: 1,
        next_book_in_progress: false,
      }),
      [multiSeriesEntry],
      displayBookTitle
    ),
    {
      slug: 'tfe',
      buttonLabel: 'Start',
      caption: 'Book 1 · The Final Empire',
    }
  );
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        name: 'The Stormlight Archive',
        next_book_slug: 'wok',
        next_book_title: 'Stormlight Archive: The Way of Kings',
        next_book_sequence: 1,
        next_book_in_progress: true,
      }),
      null,
      displayBookTitle
    ),
    {
      slug: 'wok',
      buttonLabel: 'Continue',
      caption: 'Book 1 · The Way of Kings',
    }
  );
  // Descriptor-only remainders stay unstripped
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        name: 'It',
        next_book_slug: 'it',
        next_book_title: 'It: A Novel',
        next_book_sequence: 1,
        next_book_in_progress: false,
      }),
      null,
      displayBookTitle
    ),
    {
      slug: 'it',
      buttonLabel: 'Start',
      caption: 'Book 1 · It',
    }
  );

  // Missing title and missing sequence stays null-safe without throwing
  assert.deepEqual(
    computeSeriesNextUp(
      makeSeries({
        next_book_slug: 'mystery',
        next_book_title: undefined,
        next_book_sequence: 0,
      })
    ),
    {
      slug: 'mystery',
      buttonLabel: 'Start',
      caption: '',
    }
  );
});

test('groupAuthorBooks switches cleanly between books-only, by-series, and all-books', () => {
  const b1 = makeBook({ slug: 'b1', title: 'Standalone' });
  const b2 = makeBook({ slug: 'b2', title: 'Series Book 1' });
  const s1 = makeSeries({ slug: 's1', name: 'Series One' });

  // No series -> books-only regardless of showFlatAll
  assert.deepEqual(groupAuthorBooks([], [b1], [b1], false), {
    mode: 'books-only',
    series: [],
    books: [b1],
  });
  assert.deepEqual(groupAuthorBooks(null, null, [b1], true), {
    mode: 'books-only',
    series: [],
    books: [b1],
  });

  // With series, grouped mode -> series + standalone
  assert.deepEqual(groupAuthorBooks([s1], [b1], [b1, b2], false), {
    mode: 'by-series',
    series: [s1],
    books: [b1],
  });

  // With series, flat mode -> all books
  assert.deepEqual(groupAuthorBooks([s1], [b1], [b1, b2], true), {
    mode: 'all-books',
    series: [],
    books: [b1, b2],
  });
});

test('formatCollectionKind maps universe, catalog, and default/unknown values', () => {
  assert.equal(formatCollectionKind('universe'), 'Universe');
  assert.equal(formatCollectionKind('catalog'), 'Catalog');
  assert.equal(formatCollectionKind('manual'), 'Collection');
  assert.equal(formatCollectionKind(''), 'Collection');
  assert.equal(formatCollectionKind(null), 'Collection');
});

test('classifyDetailError separates 404, 401/403 eviction, browser-offline, unreachable-server, and server errors', () => {
  assert.deepEqual(
    classifyDetailError({ status: 404, message: 'series not found' }, 'series', false),
    { kind: 'not-found', message: 'Series not found.', replaceLoaded: true }
  );
  assert.deepEqual(
    classifyDetailError({ status: 404 }, 'author', false),
    { kind: 'not-found', message: 'Author not found.', replaceLoaded: true }
  );
  assert.deepEqual(
    classifyDetailError({ status: 401 }, 'series', false),
    { kind: 'error', message: 'Sign in again to load this series.', replaceLoaded: true }
  );
  assert.deepEqual(
    classifyDetailError({ status: 403 }, 'collection', false),
    { kind: 'error', message: 'You don’t have access to this collection.', replaceLoaded: true }
  );
  assert.deepEqual(
    classifyDetailError(Object.assign(new Error('Forbidden shelf'), { status: 403 }), 'series', false),
    { kind: 'error', message: 'Forbidden shelf', replaceLoaded: true }
  );
  // Online network failure says couldn't reach server, never "You're offline"
  assert.deepEqual(
    classifyDetailError({ isNetwork: true, message: 'Network unavailable' }, 'collection', false),
    { kind: 'error', message: 'Couldn’t reach the server. Check your connection and try again.' }
  );
  assert.deepEqual(
    classifyDetailError(new Error('Failed to fetch'), 'series', false),
    { kind: 'error', message: 'Couldn’t reach the server. Check your connection and try again.' }
  );
  // Real server error stays verbatim
  assert.deepEqual(
    classifyDetailError(new Error('Database temporarily unavailable'), 'series', false),
    { kind: 'error', message: 'Database temporarily unavailable' }
  );
  // Actually offline browser says offline
  assert.deepEqual(
    classifyDetailError(new TypeError('Failed to fetch'), 'author', true),
    { kind: 'error', message: 'You’re offline. Reconnect to load this author.' }
  );
});
