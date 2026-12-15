import test from 'node:test';
import assert from 'node:assert/strict';

import type { AuthorSummary, BookSummary, CollectionSummary, SeriesSummary } from '../src/lib/api.ts';
import {
  UNCATEGORIZED_GENRE,
  buildShelfItems,
  computeAvailableGenres,
  computeAvailableTags,
  computeBookTileStatus,
  computeCollectionTileInfo,
  computeFormatCounts,
  computeReadCounts,
  computeSeriesTileInfo,
  computeStackTileInfo,
  countActiveFilters,
  describeActiveFilters,
  displayBookTitle,
  splitDisplayTitle,
  filterAndSortAuthors,
  filterAndSortBooks,
  filterAndSortCollections,
  filterAndSortSeries,
  findResumeBook,
  findSearchEntityMatches,
  findUpNextSeries,
  formatAuthorSubtitle,
  formatEntityCountLine,
  isAIGeneratedBook,
  isAudiobookOnlyBook,
  isEbookOnlyBook,
  isReadBook,
  isReadyToSyncBook,
  isSyncedBook,
  peelTrailingTitleGroups,
  pickSampleCovers,
  splitCollectionsBySharing,
  splitSubtitleOutsideBrackets,
  splitTitle,
  stripLeadingSeriesPrefix,
  type ShelfFilters,
} from '../src/lib/shelf.ts';

function makeBook(overrides: Partial<BookSummary> = {}): BookSummary {
  return {
    slug: 'sample-book',
    title: 'Sample Book',
    subtitle: '',
    author: 'Jane Doe',
    year: 2020,
    genre: 'Fiction',
    isbn: '',
    voice: 'bm_lewis',
    lang: 'en',
    speed: 1.0,
    cover_path: 'cover.jpg',
    has_epub: true,
    is_legacy: false,
    has_scan: false,
    has_alignment: false,
    has_m4b: false,
    has_readaloud: false,
    chapter_count: 10,
    rendered_chapters: 0,
    total_duration_ms: 0,
    scan_unknowns: 0,
    tags: [],
    added_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    progress: null,
    ...overrides,
  };
}

function defaultFilters(overrides: Partial<ShelfFilters> = {}): ShelfFilters {
  return {
    query: '',
    formatFilter: 'all',
    readFilter: 'all',
    offlineOnly: false,
    activeGenre: '',
    activeTag: '',
    activeAuthor: '',
    activeSeries: '',
    ...overrides,
  };
}

test('format predicates and computeFormatCounts match legacy rules including showBar', () => {
  const syncedTts = makeBook({
    slug: 'synced-tts',
    has_alignment: true,
    rendered_chapters: 10,
    audio_source: 'tts',
  });
  const syncedImported = makeBook({
    slug: 'synced-imp',
    has_alignment: true,
    rendered_chapters: 10,
    audio_source: 'imported',
  });
  const ready = makeBook({
    slug: 'ready',
    has_epub: true,
    has_external_audio: true,
    has_alignment: false,
  });
  const ebook = makeBook({
    slug: 'ebook',
    has_epub: true,
    has_alignment: false,
    rendered_chapters: 0,
    has_external_audio: false,
  });
  const audioOnly = makeBook({
    slug: 'audio-only',
    has_epub: false,
    audio_source: 'imported',
    is_legacy: false,
  });
  const legacyAudio = makeBook({
    slug: 'legacy-audio',
    is_legacy: true,
  });

  assert.equal(isSyncedBook(syncedTts), true);
  assert.equal(isAIGeneratedBook(syncedTts), true);
  assert.equal(isSyncedBook(syncedImported), true);
  assert.equal(isAIGeneratedBook(syncedImported), false);
  assert.equal(isReadyToSyncBook(ready), true);
  assert.equal(isEbookOnlyBook(ready), false);
  assert.equal(isEbookOnlyBook(ebook), true);
  assert.equal(isAudiobookOnlyBook(audioOnly), true);
  assert.equal(isAudiobookOnlyBook(legacyAudio), true);

  const mixed = computeFormatCounts([syncedTts, syncedImported, ready, ebook, audioOnly, legacyAudio]);
  assert.deepEqual(mixed, {
    synced: 2,
    ready: 1,
    ebooks: 1,
    audiobooks: 2,
    ai: 1,
    showBar: true,
  });

  // Single kind, no ready, all AI -> showBar false
  const allSame = computeFormatCounts([syncedTts, makeBook({ ...syncedTts, slug: 'synced-tts-2' })]);
  assert.equal(allSame.showBar, false);

  // Single kind (synced), mix of AI and human imported -> showBar true because 0 < ai < books.length
  const mixedVoice = computeFormatCounts([syncedTts, syncedImported]);
  assert.equal(mixedVoice.showBar, true);

  // Single kind but ready > 0 -> showBar true
  const onlyReady = computeFormatCounts([ready]);
  assert.equal(onlyReady.showBar, true);
});

test('read counts, tag frequency sorting, and active filter summaries', () => {
  const b1 = makeBook({
    slug: 'b1',
    tags: ['sci-fi', 'favorites'],
    progress: {
      chapter_file: '01',
      chapter_index: 10,
      chapter_title: 'End',
      position_ms: 0,
      percent: 100,
      finished_at: '2026-02-01T00:00:00Z',
      updated_at: '2026-02-01T00:00:00Z',
    },
  });
  const b2 = makeBook({ slug: 'b2', tags: ['sci-fi', 'alpha'] });
  const b3 = makeBook({ slug: 'b3', tags: ['alpha'] });

  assert.equal(isReadBook(b1), true);
  assert.equal(isReadBook(b2), false);
  assert.deepEqual(computeReadCounts([b1, b2, b3]), { read: 1, unread: 2 });
  // Ties broken alphabetically: alpha (2), sci-fi (2), favorites (1)
  assert.deepEqual(computeAvailableTags([b1, b2, b3]), ['alpha', 'sci-fi', 'favorites']);

  const f = {
    formatFilter: 'synced' as const,
    readFilter: 'unread' as const,
    offlineOnly: true,
    activeGenre: 'sci-fi',
    activeTag: 'kids',
    activeAuthor: '',
    activeSeries: 'Cradle',
  };
  const genres = computeAvailableGenres([makeBook({ genre: 'Sci-Fi' })]);
  assert.equal(countActiveFilters(f), 6);
  assert.deepEqual(describeActiveFilters(f, genres), [
    'Synced',
    'Unread',
    'Saved offline',
    'Genre: Sci-Fi',
    'kids',
    'Series: Cradle',
  ]);
  assert.deepEqual(
    describeActiveFilters({ ...f, activeGenre: UNCATEGORIZED_GENRE }, genres),
    ['Synced', 'Unread', 'Saved offline', 'No genre', 'kids', 'Series: Cradle']
  );
});

test('filterAndSortBooks handles every filter and all six flat sort orders', () => {
  const books: BookSummary[] = [
    makeBook({
      slug: 'alpha-10',
      title: 'Book 10',
      author: 'Zed',
      series: 'Cradle',
      series_index: 2,
      genre: 'Fantasy',
      tags: ['magic'],
      total_duration_ms: 3_600_000,
      added_at: '2026-01-05T00:00:00Z',
      has_alignment: true,
    }),
    makeBook({
      slug: 'alpha-2',
      title: 'Book 2',
      author: 'Alice',
      series: 'Cradle',
      series_index: 1,
      genre: 'Fantasy',
      tags: ['magic'],
      total_duration_ms: 7_200_000,
      added_at: '2026-01-01T00:00:00Z',
      has_alignment: true,
      progress: {
        chapter_file: '02',
        chapter_index: 2,
        chapter_title: 'Two',
        position_ms: 1000,
        percent: 25,
        updated_at: '2026-03-01T00:00:00Z',
      },
    }),
    makeBook({
      slug: 'finished-recent',
      title: 'Zebra',
      author: '',
      total_duration_ms: 1_800_000,
      added_at: '2026-01-10T00:00:00Z',
      progress: {
        chapter_file: '10',
        chapter_index: 10,
        chapter_title: 'End',
        position_ms: 0,
        percent: 100,
        finished_at: '2026-04-01T00:00:00Z',
        updated_at: '2026-04-01T00:00:00Z',
      },
    }),
  ];

  // Recent: active unread in-progress first, then by progress updated_at desc, then added_at desc
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'recent').map((b) => b.slug),
    ['alpha-2', 'finished-recent', 'alpha-10']
  );

  // Added: newest added_at first
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'added').map((b) => b.slug),
    ['finished-recent', 'alpha-10', 'alpha-2']
  );

  // Title: numeric collation ("Book 2" before "Book 10")
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'title').map((b) => b.slug),
    ['alpha-2', 'alpha-10', 'finished-recent']
  );

  // Author: non-empty authors A-Z, blank authors last
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'author').map((b) => b.slug),
    ['alpha-2', 'alpha-10', 'finished-recent']
  );

  // Series: books in a series first ordered by series name + index, then standalones
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'series').map((b) => b.slug),
    ['alpha-2', 'alpha-10', 'finished-recent']
  );

  // Duration: longest first
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters(), 'duration').map((b) => b.slug),
    ['alpha-2', 'alpha-10', 'finished-recent']
  );

  // Filters: query matches genre/tag/slug, offlineOnly checks savedSlugs, readFilter splits read/unread
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters({ query: 'fantasy' }), 'title').map((b) => b.slug),
    ['alpha-2', 'alpha-10']
  );
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters({ offlineOnly: true }), 'title', { 'alpha-10': true }).map((b) => b.slug),
    ['alpha-10']
  );
  assert.deepEqual(
    filterAndSortBooks(books, defaultFilters({ readFilter: 'read' }), 'title').map((b) => b.slug),
    ['finished-recent']
  );

  // Genre filter: multi-genre, BISAC cleanup, case-insensitive match, and uncategorized sentinel
  const genreBooks: BookSummary[] = [
    makeBook({ slug: 'g1', title: 'G1', genre: 'Science Fiction, Space Opera' }),
    makeBook({ slug: 'g2', title: 'G2', genre: 'BUS050000 BUSINESS & ECONOMICS / Personal Finance / General' }),
    makeBook({ slug: 'g3', title: 'G3', genre: 'Audiobook' }),
    makeBook({ slug: 'g4', title: 'G4', genre: '#genre' }),
  ];
  assert.deepEqual(
    filterAndSortBooks(genreBooks, defaultFilters({ activeGenre: 'space opera' }), 'title').map((b) => b.slug),
    ['g1']
  );
  assert.deepEqual(
    filterAndSortBooks(genreBooks, defaultFilters({ activeGenre: 'Personal Finance' }), 'title').map((b) => b.slug),
    ['g2']
  );
  assert.deepEqual(
    filterAndSortBooks(genreBooks, defaultFilters({ activeGenre: UNCATEGORIZED_GENRE }), 'title').map((b) => b.slug),
    ['g3', 'g4']
  );
  assert.deepEqual(
    filterAndSortBooks(genreBooks, defaultFilters({ query: 'personal finance' }), 'title').map((b) => b.slug),
    ['g2']
  );
});

test('buildShelfItems collapses collections and series >=2 and sorts collapsed stacks identically', () => {
  const colBook1 = makeBook({ slug: 'c1', title: 'Course 1', total_duration_ms: 5_000_000, added_at: '2026-01-01T00:00:00Z' });
  const colBook2 = makeBook({ slug: 'c2', title: 'Course 2', total_duration_ms: 5_000_000, added_at: '2026-01-02T00:00:00Z' });
  const serBook1 = makeBook({
    slug: 's1',
    title: 'Unsouled',
    author: 'Will Wight',
    series: 'Cradle',
    series_slug: 'cradle',
    series_index: 1,
    total_duration_ms: 3_000_000,
    progress: {
      chapter_file: '01',
      chapter_index: 1,
      chapter_title: 'One',
      position_ms: 500,
      percent: 15,
      updated_at: '2026-05-01T00:00:00Z',
    },
  });
  const serBook2 = makeBook({
    slug: 's2',
    title: 'Soulsmith',
    author: 'Will Wight',
    series: 'Cradle',
    series_slug: 'cradle',
    series_index: 2,
    total_duration_ms: 4_000_000,
  });
  const soloSeries = makeBook({
    slug: 'solo-ser',
    title: 'Only One Here',
    series: 'Singleton',
    series_slug: 'singleton',
    series_index: 1,
    total_duration_ms: 1_000_000,
  });

  const seriesList: SeriesSummary[] = [
    {
      id: 'ser-1',
      slug: 'cradle',
      name: 'Cradle',
      sort_name: 'Cradle',
      book_count: 2,
      read_count: 0,
      in_progress_count: 1,
      total_duration_ms: 7_000_000,
      authors: ['Will Wight'],
      sample_covers: ['s1', 's2'],
      sample_book_slugs: ['s1', 's2'],
      member_book_slugs: ['s1', 's2'],
      tags: [],
    },
  ];
  const collectionsList: CollectionSummary[] = [
    {
      id: 'col-1',
      slug: 'great-courses',
      name: 'Great Courses',
      sort_name: 'Great Courses',
      kind: 'catalog',
      collapse_on_shelf: true,
      is_shared: true,
      can_edit: true,
      book_count: 2,
      direct_book_count: 2,
      series_count: 0,
      read_count: 0,
      total_duration_ms: 10_000_000,
      sample_covers: ['c1', 'c2'],
      member_book_slugs: ['c1', 'c2'],
      member_series_slugs: [],
      tags: [],
    },
  ];

  const all = [colBook1, colBook2, serBook1, serBook2, soloSeries];

  // Uncollapsed returns all 5 books flat
  assert.equal(
    buildShelfItems(all, { collapse: false, seriesList, collectionsList, sortBy: 'recent' }).length,
    5
  );

  // Collapsed recent: active series stack first, then collection stack, then singleton book
  const byRecent = buildShelfItems(all, { collapse: true, seriesList, collectionsList, sortBy: 'recent' });
  assert.deepEqual(
    byRecent.map((it) => it.key),
    ['ser:cradle', 'col:great-courses', 'bk:solo-ser']
  );

  // Collapsed duration: Great Courses (10M) > Cradle (7M) > solo (1M)
  const byDuration = buildShelfItems(all, { collapse: true, seriesList, collectionsList, sortBy: 'duration' });
  assert.deepEqual(
    byDuration.map((it) => it.key),
    ['col:great-courses', 'ser:cradle', 'bk:solo-ser']
  );

  // Collapsed series sort: groups (Cradle, Great Courses) ahead of standalones
  const bySeries = buildShelfItems(all, { collapse: true, seriesList, collectionsList, sortBy: 'series' });
  assert.deepEqual(
    bySeries.map((it) => it.key),
    ['ser:cradle', 'col:great-courses', 'bk:solo-ser']
  );

  // pickSampleCovers prefers preferred slugs present in memberBooks and fills up to 3
  assert.deepEqual(pickSampleCovers(['missing', 's2'], [serBook1, serBook2]), ['s2', 's1']);
});

test('findResumeBook, findUpNextSeries, and findSearchEntityMatches respect limits and conditions', () => {
  const bOlder = makeBook({
    slug: 'older',
    progress: {
      chapter_file: '01',
      chapter_index: 1,
      chapter_title: 'Ch 1',
      position_ms: 0,
      percent: 10,
      updated_at: '2026-01-01T00:00:00Z',
    },
  });
  const bNewer = makeBook({
    slug: 'newer',
    progress: {
      chapter_file: '03',
      chapter_index: 3,
      chapter_title: 'Ch 3',
      position_ms: 0,
      percent: 40,
      updated_at: '2026-05-01T00:00:00Z',
    },
  });
  const bFinished = makeBook({
    slug: 'done',
    progress: {
      chapter_file: '10',
      chapter_index: 10,
      chapter_title: 'End',
      position_ms: 0,
      percent: 100,
      finished_at: '2026-06-01T00:00:00Z',
      updated_at: '2026-06-01T00:00:00Z',
    },
  });
  const resume = findResumeBook([bOlder, bNewer, bFinished]);
  assert.equal(resume?.slug, 'newer');

  const sList: SeriesSummary[] = [
    {
      id: 's1',
      slug: 's1',
      name: 'Matches Resume',
      sort_name: 'Matches Resume',
      book_count: 3,
      read_count: 1,
      in_progress_count: 0,
      total_duration_ms: 0,
      authors: [],
      sample_covers: [],
      sample_book_slugs: [],
      member_book_slugs: [],
      next_book_slug: 'newer',
      next_book_title: 'Book 2',
      last_read_at: '2026-06-01T00:00:00Z',
      tags: [],
    },
    {
      id: 's2',
      slug: 's2',
      name: 'Ready Up Next',
      sort_name: 'Ready Up Next',
      book_count: 4,
      read_count: 2,
      in_progress_count: 0,
      total_duration_ms: 0,
      authors: [],
      sample_covers: [],
      sample_book_slugs: [],
      member_book_slugs: [],
      next_book_slug: 'next-slug',
      next_book_title: 'Third Volume',
      next_book_sequence: 3,
      last_read_at: '2026-04-01T00:00:00Z',
      tags: [],
    },
  ];
  assert.equal(findUpNextSeries(sList, resume)?.slug, 's2');

  const manySeries = Array.from({ length: 8 }, (_, i) => ({ ...sList[1], id: `x${i}`, slug: `x${i}`, name: `Star ${i}` }));
  const manyCols: CollectionSummary[] = Array.from({ length: 6 }, (_, i) => ({
    id: `c${i}`,
    slug: `c${i}`,
    name: `Star Col ${i}`,
    sort_name: `Star Col ${i}`,
    kind: 'manual',
    collapse_on_shelf: false,
    is_shared: true,
    can_edit: true,
    book_count: 1,
    direct_book_count: 1,
    series_count: 0,
    read_count: 0,
    total_duration_ms: 0,
    sample_covers: [],
    member_book_slugs: [],
    member_series_slugs: [],
    tags: [],
  }));
  const manyAuthors: AuthorSummary[] = Array.from({ length: 7 }, (_, i) => ({
    id: `a${i}`,
    slug: `a${i}`,
    name: `Star Author ${i}`,
    sort_name: `Star Author ${i}`,
    book_count: 1,
    series_count: 0,
    read_count: 0,
    total_duration_ms: 0,
    series_names: [],
    series_slugs: [],
    sample_covers: [],
    member_book_slugs: [],
  }));
  const matches = findSearchEntityMatches('star', manySeries, manyCols, manyAuthors);
  assert.equal(matches.series.length, 5);
  assert.equal(matches.collections.length, 4);
  assert.equal(matches.authors.length, 5);
});

test('splitTitle splits on colon, middle dot, and em-dash without altering spelling', () => {
  assert.deepEqual(
    splitTitle('Mornings on Horseback: The Story of an Extraordinary Faimly'),
    { main: 'Mornings on Horseback', sub: 'The Story of an Extraordinary Faimly' }
  );
  assert.deepEqual(
    splitTitle('Mornings on Horseback · The Story of an Extraordinary Family'),
    { main: 'Mornings on Horseback', sub: 'The Story of an Extraordinary Family' }
  );
  assert.deepEqual(
    splitTitle('Plain Title', 'Explicit Subtitle'),
    { main: 'Plain Title', sub: 'Explicit Subtitle' }
  );
  assert.deepEqual(splitTitle('American Gods'), { main: 'American Gods', sub: '' });
});

test('displayBookTitle strips series prefix when leading segment matches book series (ignoring case and leading article)', () => {
  assert.equal(displayBookTitle('Mistborn: The Final Empire', '', 'Mistborn'), 'The Final Empire');
  assert.equal(
    displayBookTitle('Mistborn: The Well of Ascension', '', 'mistborn'),
    'The Well of Ascension'
  );
  assert.equal(
    displayBookTitle('The Mistborn: The Hero of Ages', '', 'Mistborn'),
    'The Hero of Ages'
  );
  assert.equal(
    displayBookTitle('Stormlight Archive — The Way of Kings', '', 'The Stormlight Archive'),
    'The Way of Kings'
  );
  assert.equal(
    displayBookTitle('A Song of Ice and Fire · A Game of Thrones', '', 'Song of Ice and Fire'),
    'A Game of Thrones'
  );
  assert.equal(
    displayBookTitle('Mistborn: The Final Empire', '10th Anniversary Edition', 'Mistborn'),
    'The Final Empire'
  );
  assert.deepEqual(
    splitDisplayTitle('Putting: Unconscious Putting', '', 'Putting'),
    { main: 'Unconscious Putting', sub: '' }
  );
  assert.deepEqual(
    splitDisplayTitle('Putting: Unconscious Putting', "Dave Stockton's Guide", 'Putting'),
    { main: 'Unconscious Putting', sub: "Dave Stockton's Guide" }
  );
  // Do not strip when remainder equals explicit subtitle or is only a descriptor
  assert.equal(displayBookTitle('It: A Novel', '', 'It'), 'It');
  assert.deepEqual(splitDisplayTitle('It: A Novel', '', 'It'), { main: 'It', sub: 'A Novel' });
  assert.equal(displayBookTitle('Dune: Book 2', '', 'Dune'), 'Dune');
  assert.equal(displayBookTitle('Dune: Volume One', '', 'Dune'), 'Dune');
  assert.equal(displayBookTitle('Dune: Part 1', '', 'Dune'), 'Dune');
  assert.equal(displayBookTitle('Dune: Vol. 3', '', 'Dune'), 'Dune');
  assert.equal(displayBookTitle('Dune: A Novella', '', 'Dune'), 'Dune');
  assert.equal(
    displayBookTitle('Putting: The Mental Game', 'The Mental Game', 'Putting'),
    'Putting'
  );
  assert.deepEqual(
    splitDisplayTitle('Putting: The Mental Game', 'The Mental Game', 'Putting'),
    { main: 'Putting', sub: 'The Mental Game' }
  );
  // Without a separator, explicit subtitle never replaces the main title
  assert.equal(displayBookTitle('Mistborn', 'The Final Empire', 'Mistborn'), 'Mistborn');
  // Nested colon after stripped series prefix splits cleanly, unless nested main is descriptor-only
  assert.deepEqual(
    splitDisplayTitle('Mistborn: The Final Empire: A Novel', '', 'Mistborn'),
    { main: 'The Final Empire', sub: 'A Novel' }
  );
  assert.deepEqual(
    splitDisplayTitle('Series: Part One: The Real Title', '', 'Series'),
    { main: 'Part One: The Real Title', sub: '' }
  );
  // Leading part matching series name's own first segment is stripped
  assert.equal(
    displayBookTitle('Mistborn: The Final Empire', '', 'Mistborn: The Original Trilogy'),
    'The Final Empire'
  );
  // Title equal to series name stays whole
  assert.deepEqual(
    splitDisplayTitle('Star Wars: Thrawn', '', 'Star Wars: Thrawn'),
    { main: 'Star Wars: Thrawn', sub: '' }
  );
  // Words starting like descriptor tokens are NOT treated as descriptors (whitespace required)
  assert.equal(displayBookTitle('Series: Epic', '', 'Series'), 'Epic');
  assert.equal(displayBookTitle('Series: Nox', '', 'Series'), 'Nox');
  assert.equal(displayBookTitle('Series: Novi', '', 'Series'), 'Novi');
  assert.equal(displayBookTitle('Series: Parti', '', 'Series'), 'Parti');
  // Trailing parenthetical/bracket naming the series is dropped everywhere
  assert.deepEqual(splitDisplayTitle('Unsouled (Cradle Book 1)', '', 'Cradle'), {
    main: 'Unsouled',
    sub: '',
  });
  assert.deepEqual(splitDisplayTitle('Unsouled (Cradle #1)', '', 'Cradle'), {
    main: 'Unsouled',
    sub: '',
  });
  assert.deepEqual(splitDisplayTitle('Unsouled (Cradle, Book 1)', '', 'Cradle'), {
    main: 'Unsouled',
    sub: '',
  });
  assert.deepEqual(splitDisplayTitle('Unsouled [Cradle 1]', '', 'Cradle'), {
    main: 'Unsouled',
    sub: '',
  });
  assert.deepEqual(
    splitDisplayTitle('The Final Empire (Mistborn: The Original Trilogy, Book 1)', '', 'Mistborn: The Original Trilogy'),
    { main: 'The Final Empire', sub: '' }
  );
  // Non-series trailing parenthetical/bracket behaves like a subtitle after a colon
  assert.deepEqual(
    splitDisplayTitle('The Simple Path to Wealth (Revised & Expanded 2025 Edition)', '', ''),
    { main: 'The Simple Path to Wealth', sub: 'Revised & Expanded 2025 Edition' }
  );
  assert.deepEqual(
    splitDisplayTitle(
      'The Simple Path to Wealth (Revised & Expanded 2025 Edition)',
      'Your Road Map to Financial Independence',
      ''
    ),
    { main: 'The Simple Path to Wealth', sub: 'Your Road Map to Financial Independence' }
  );
  // Descriptor guard applies to non-series trailing groups
  assert.deepEqual(splitDisplayTitle('Title (Part 1)', '', ''), {
    main: 'Title (Part 1)',
    sub: '',
  });
  assert.deepEqual(splitDisplayTitle('Title (Book 2)', '', ''), {
    main: 'Title (Book 2)',
    sub: '',
  });
  assert.deepEqual(splitDisplayTitle('Title (Book 2)', '', 'Other Series'), {
    main: 'Title (Book 2)',
    sub: '',
  });
  // Non-matching prefix keeps normal main title before separator
  assert.equal(
    displayBookTitle('Mornings on Horseback: The Story of an Extraordinary Faimly', '', ''),
    'Mornings on Horseback'
  );
  assert.equal(
    displayBookTitle('The Way of Kings: Book One of the Stormlight Archive', '', 'The Stormlight Archive'),
    'The Way of Kings'
  );
  assert.equal(displayBookTitle(null, '', 'Mistborn'), '');
});

test('peelTrailingTitleGroups handles series groups, subtitles, multiple groups, and numbered parts', () => {
  assert.deepEqual(peelTrailingTitleGroups('Thrawn (Star Wars: Thrawn)', 'Star Wars'), {
    text: 'Thrawn',
    trailingSub: '',
    trailingRaw: '',
  });
  assert.deepEqual(
    peelTrailingTitleGroups("The Wise Man's Fear (Kingkiller Chronicle: Day Two)", 'Kingkiller Chronicle'),
    { text: "The Wise Man's Fear", trailingSub: '', trailingRaw: '' }
  );
  assert.deepEqual(peelTrailingTitleGroups('Mort (Discworld 4) (Unabridged)', 'Discworld'), {
    text: 'Mort',
    trailingSub: 'Unabridged',
    trailingRaw: '(Unabridged)',
  });
  assert.deepEqual(peelTrailingTitleGroups('Mort (Discworld #4) [Unabridged]', 'Discworld'), {
    text: 'Mort',
    trailingSub: 'Unabridged',
    trailingRaw: '[Unabridged]',
  });
  assert.deepEqual(peelTrailingTitleGroups('Title (Series Name 2nd Book)', 'Series Name'), {
    text: 'Title',
    trailingSub: '',
    trailingRaw: '',
  });
  assert.deepEqual(peelTrailingTitleGroups('Title (First) (Second)', ''), {
    text: 'Title (First)',
    trailingSub: 'Second',
    trailingRaw: '(Second)',
  });
  assert.deepEqual(peelTrailingTitleGroups('Title (With: Inner Colon)', ''), {
    text: 'Title',
    trailingSub: 'With: Inner Colon',
    trailingRaw: '(With: Inner Colon)',
  });
  assert.deepEqual(peelTrailingTitleGroups('What If? (2)', ''), {
    text: 'What If? (2)',
    trailingSub: '',
    trailingRaw: '',
  });
  assert.deepEqual(peelTrailingTitleGroups('Dune (1965)', ''), {
    text: 'Dune',
    trailingSub: '1965',
    trailingRaw: '(1965)',
  });
  assert.deepEqual(peelTrailingTitleGroups('Project Hail Mary (A Novel)', ''), {
    text: 'Project Hail Mary',
    trailingSub: 'A Novel',
    trailingRaw: '(A Novel)',
  });
  assert.deepEqual(peelTrailingTitleGroups('Moby Dick (Unabridged)', ''), {
    text: 'Moby Dick',
    trailingSub: 'Unabridged',
    trailingRaw: '(Unabridged)',
  });
  assert.deepEqual(peelTrailingTitleGroups('(Sic)', ''), {
    text: '(Sic)',
    trailingSub: '',
    trailingRaw: '',
  });
  assert.deepEqual(peelTrailingTitleGroups('Title (with (nested) parens)', ''), {
    text: 'Title (with (nested) parens)',
    trailingSub: '',
    trailingRaw: '',
  });
});

test('stripLeadingSeriesPrefix matches whole series first, then first segment, with Roman 1..39 guard', () => {
  assert.deepEqual(
    stripLeadingSeriesPrefix('Star Wars: Thrawn Ascendancy: Chaos Rising', 'Star Wars: Thrawn Ascendancy'),
    { text: 'Chaos Rising' }
  );
  assert.deepEqual(
    stripLeadingSeriesPrefix('Star Wars: Thrawn Ascendancy - Chaos Rising', 'Star Wars: Thrawn Ascendancy'),
    { text: 'Chaos Rising' }
  );
  assert.deepEqual(
    stripLeadingSeriesPrefix('Star Wars: Thrawn Ascendancy: Book 1', 'Star Wars: Thrawn Ascendancy'),
    {
      text: 'Star Wars: Thrawn Ascendancy: Book 1',
      blockedSplit: { main: 'Star Wars: Thrawn Ascendancy', sub: 'Book 1' },
    }
  );
  assert.deepEqual(stripLeadingSeriesPrefix('Series: Part Mid', 'Series'), { text: 'Part Mid' });
  assert.deepEqual(stripLeadingSeriesPrefix('Series: Book Mix', 'Series'), { text: 'Book Mix' });
  assert.deepEqual(stripLeadingSeriesPrefix('Series: Chapter Civil', 'Series'), {
    text: 'Chapter Civil',
  });
  assert.deepEqual(stripLeadingSeriesPrefix('Series: Book IV', 'Series'), {
    text: 'Series: Book IV',
    blockedSplit: { main: 'Series', sub: 'Book IV' },
  });
});

test('splitSubtitleOutsideBrackets ignores separators inside parentheses and brackets', () => {
  assert.deepEqual(splitSubtitleOutsideBrackets('Thrawn (Star Wars: Thrawn)'), null);
  assert.deepEqual(splitSubtitleOutsideBrackets('Title [A: B]: Real Sub'), {
    main: 'Title [A: B]',
    sub: 'Real Sub',
  });
  assert.deepEqual(splitSubtitleOutsideBrackets('Dune: Messiah'), {
    main: 'Dune',
    sub: 'Messiah',
  });
});

test('splitDisplayTitle passes every director table and rtest4 case', () => {
  const cases: Array<[string, string, string, { main: string; sub: string }]> = [
    ['Thrawn (Star Wars: Thrawn)', '', 'Star Wars', { main: 'Thrawn', sub: '' }],
    [
      "The Wise Man's Fear (Kingkiller Chronicle: Day Two)",
      '',
      'Kingkiller Chronicle',
      { main: "The Wise Man's Fear", sub: '' },
    ],
    [
      'Star Wars: Thrawn Ascendancy: Chaos Rising',
      '',
      'Star Wars: Thrawn Ascendancy',
      { main: 'Chaos Rising', sub: '' },
    ],
    [
      'Star Wars: Thrawn Ascendancy - Chaos Rising',
      '',
      'Star Wars: Thrawn Ascendancy',
      { main: 'Chaos Rising', sub: '' },
    ],
    ['Mort (Discworld 4) (Unabridged)', '', 'Discworld', { main: 'Mort', sub: 'Unabridged' }],
    ['Mort (Discworld #4) [Unabridged]', '', 'Discworld', { main: 'Mort', sub: 'Unabridged' }],
    ['Moby Dick (Unabridged)', '', '', { main: 'Moby Dick', sub: 'Unabridged' }],
    ['Moby Dick (Dramatized)', '', '', { main: 'Moby Dick', sub: 'Dramatized' }],
    ['Project Hail Mary (A Novel)', '', '', { main: 'Project Hail Mary', sub: 'A Novel' }],
    ['What If? (2)', '', '', { main: 'What If? (2)', sub: '' }],
    ['Dune (1965)', '', '', { main: 'Dune', sub: '1965' }],
    ['Series: Part Mid', '', 'Series', { main: 'Part Mid', sub: '' }],
    ['Series: Book Mix', '', 'Series', { main: 'Book Mix', sub: '' }],
    ['Series: Book IV', '', 'Series', { main: 'Series', sub: 'Book IV' }],
    ['Thrawn (Star Wars: Thrawn, Book 1)', '', 'Star Wars: Thrawn', { main: 'Thrawn', sub: '' }],
    ['Title (Series Name 2nd Book)', '', 'Series Name', { main: 'Title', sub: '' }],
    ['Unsouled (Cradle Book 1)', '', 'Cradle', { main: 'Unsouled', sub: '' }],
    ['Unsouled (Cradle Book 1)', '', '', { main: 'Unsouled', sub: 'Cradle Book 1' }],
    [
      "Harry Potter and the Sorcerer's Stone (Harry Potter, Book 1)",
      '',
      'Harry Potter',
      { main: "Harry Potter and the Sorcerer's Stone", sub: '' },
    ],
    [
      'The Final Empire: Mistborn Book 1',
      '',
      'Mistborn',
      { main: 'The Final Empire', sub: 'Mistborn Book 1' },
    ],
    ['Mistborn: The Final Empire (Mistborn, #1)', '', 'Mistborn', { main: 'The Final Empire', sub: '' }],
    ['Dune: Messiah (Dune Chronicles #2)', '', 'Dune Chronicles', { main: 'Dune', sub: 'Messiah' }],
    ['1984 (Signet Classics)', '', '', { main: '1984', sub: 'Signet Classics' }],
    ['Leviathan Wakes (The Expanse Book 1)', '', 'The Expanse', { main: 'Leviathan Wakes', sub: '' }],
    ['Leviathan Wakes (Expanse 1)', '', 'The Expanse', { main: 'Leviathan Wakes', sub: '' }],
    ['三体 (地球往事 1)', '', '地球往事', { main: '三体', sub: '' }],
    ['Война и мир (Том 1)', '', '', { main: 'Война и мир', sub: 'Том 1' }],
    ['Title (with (nested) parens)', '', '', { main: 'Title (with (nested) parens)', sub: '' }],
    ['(Sic)', '', '', { main: '(Sic)', sub: '' }],
    ['Title [Dramatized Adaptation]', '', '', { main: 'Title', sub: 'Dramatized Adaptation' }],
    ['Title: Subtitle (Series 3)', 'Explicit Sub', 'Series', { main: 'Title', sub: 'Explicit Sub' }],
    [
      'A Court of Thorns and Roses (A Court of Thorns and Roses, 1)',
      '',
      'A Court of Thorns and Roses',
      { main: 'A Court of Thorns and Roses', sub: '' },
    ],
    [
      'The Hobbit: There and Back Again (Abridged)',
      '',
      '',
      { main: 'The Hobbit', sub: 'There and Back Again (Abridged)' },
    ],
    [
      'The Hobbit: There and Back Again [Unabridged]',
      '',
      '',
      { main: 'The Hobbit', sub: 'There and Back Again [Unabridged]' },
    ],
    ['The Hobbit (Abridged)', '', '', { main: 'The Hobbit', sub: 'Abridged' }],
    [
      'The Lord of the Rings: The Two Towers (Dramatized)',
      '',
      'The Lord of the Rings',
      { main: 'The Two Towers', sub: 'Dramatized' },
    ],
    [
      'Series: Book 1 (Unabridged)',
      '',
      'Series',
      { main: 'Series', sub: 'Book 1 (Unabridged)' },
    ],
    ['300: Rise of an Empire', '', '', { main: '300', sub: 'Rise of an Empire' }],
    ['1000: A Year', '', '', { main: '1000', sub: 'A Year' }],
    ['1984: A Novel', '', '', { main: '1984', sub: 'A Novel' }],
    ['300 (Unabridged)', '', '', { main: '300', sub: 'Unabridged' }],
    ['4: A New Hope', '', 'Star Wars', { main: '4: A New Hope', sub: '' }],
    ['IV: A New Hope', '', '', { main: 'IV: A New Hope', sub: '' }],
    ['01: Origins', '', '', { main: '01: Origins', sub: '' }],
    ['2.5: The Interlude', '', '', { main: '2.5: The Interlude', sub: '' }],
    ['Part Two: The Real Title', '', '', { main: 'Part Two: The Real Title', sub: '' }],
  ];
  for (const [title, sub, series, expected] of cases) {
    assert.deepEqual(
      splitDisplayTitle(title, sub, series),
      expected,
      `${title} [${series || '-'}]`
    );
  }
});

test('computeBookTileStatus follows exact priority and Compact formatting', () => {
  const base = makeBook({
    has_alignment: true,
    rendered_chapters: 24,
    chapter_count: 24,
    total_duration_ms: (19 * 3600 + 12 * 60) * 1000,
  });

  // 1. Saving offline wins over everything (even in-progress)
  const saving = computeBookTileStatus(
    {
      ...base,
      progress: {
        chapter_file: '01',
        chapter_index: 1,
        chapter_title: 'One',
        position_ms: 0,
        percent: 21,
        updated_at: '2026-01-01T00:00:00Z',
      },
    },
    { activeDownload: { completedChapters: 5, totalChapters: 12 }, savedOffline: false }
  );
  assert.equal(saving.text, 'Saving 42%');
  assert.equal(saving.icon, 'download');

  // 2. In progress
  const inProg = computeBookTileStatus(
    {
      ...base,
      progress: {
        chapter_file: '02',
        chapter_index: 2,
        chapter_title: 'Two',
        position_ms: 0,
        percent: 21,
        updated_at: '2026-01-01T00:00:00Z',
      },
    },
    { savedOffline: true }
  );
  assert.equal(inProg.text, 'In progress · 21%');
  assert.equal(inProg.compactText, '21%');
  assert.equal(inProg.savedOffline, true);

  // 3. Finished
  const done = computeBookTileStatus({
    ...base,
    progress: {
      chapter_file: '24',
      chapter_index: 24,
      chapter_title: 'End',
      position_ms: 0,
      percent: 100,
      finished_at: '2026-02-01T00:00:00Z',
      updated_at: '2026-02-01T00:00:00Z',
    },
  });
  assert.equal(done.text, 'Finished');
  assert.equal(done.icon, 'check');

  // 4. Rendering (partial TTS render)
  const rendering = computeBookTileStatus(
    makeBook({ rendered_chapters: 6, chapter_count: 24, audio_source: 'tts' })
  );
  assert.equal(rendering.text, 'Rendering · 6 of 24');
  assert.equal(rendering.compactText, 'Audio 6/24');
  assert.equal(rendering.icon, 'clock');

  // 5. Ready to sync
  const ready = computeBookTileStatus(
    makeBook({ has_epub: true, has_external_audio: true, has_alignment: false, rendered_chapters: 0 })
  );
  assert.equal(ready.text, 'Ready to sync');

  // 6. Synced
  const synced = computeBookTileStatus(base);
  assert.equal(synced.text, 'Synced · 19h 12m');
  assert.equal(synced.compactText, '19h 12m');

  // 7. Audiobook only
  const audioOnly = computeBookTileStatus(
    makeBook({ has_epub: false, audio_source: 'imported', chapter_count: 11, total_duration_ms: 0 })
  );
  assert.equal(audioOnly.text, 'Audio · 11 chapters');
  assert.equal(audioOnly.compactText, '11 ch');

  // 8. Text only (unrendered EPUB with 24 chapters must NOT misreport as Rendering)
  const textOnly = computeBookTileStatus(makeBook({ chapter_count: 24, rendered_chapters: 0 }));
  assert.equal(textOnly.text, 'Text only');
  assert.equal(textOnly.icon, 'library');
});

test('computeStackTileInfo formats Series and Collection stack metadata and progress', () => {
  const b1 = makeBook({
    slug: 'b1',
    progress: {
      chapter_file: '01',
      chapter_index: 1,
      chapter_title: 'End',
      position_ms: 0,
      percent: 100,
      finished_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    },
  });
  const b2 = makeBook({ slug: 'b2' });
  const serInfo = computeStackTileInfo({
    kind: 'series',
    key: 'ser:cradle',
    series: {
      id: '1',
      slug: 'cradle',
      name: 'Cradle',
      sort_name: 'Cradle',
      book_count: 2,
      read_count: 1,
      in_progress_count: 0,
      total_duration_ms: 0,
      authors: ['Will Wight'],
      sample_covers: [],
      sample_book_slugs: [],
      member_book_slugs: ['b1', 'b2'],
      next_book_slug: 'b2',
      next_book_sequence: 2,
      tags: [],
    },
    books: [b1, b2],
  });
  assert.equal(serInfo.countMeta, 'Series · 2 books');
  assert.equal(serInfo.statusText, 'Next #2');

  const colInfo = computeStackTileInfo({
    kind: 'collection',
    key: 'col:fav',
    collection: {
      id: 'c1',
      slug: 'fav',
      name: 'Favorites',
      sort_name: 'Favorites',
      kind: 'manual',
      collapse_on_shelf: true,
      is_shared: true,
      can_edit: true,
      book_count: 2,
      direct_book_count: 2,
      series_count: 0,
      read_count: 1,
      total_duration_ms: 0,
      sample_covers: [],
      member_book_slugs: ['b1', 'b2'],
      member_series_slugs: [],
      tags: [],
    },
    books: [b1, b2],
  });
  assert.equal(colInfo.countMeta, 'Collection · 2 books');
  assert.equal(colInfo.statusText, '1 of 2 finished');

  const colAllDone = computeStackTileInfo({
    kind: 'collection',
    key: 'col:done',
    collection: {
      id: 'c2',
      slug: 'done',
      name: 'Done',
      sort_name: 'Done',
      kind: 'manual',
      collapse_on_shelf: true,
      is_shared: true,
      can_edit: true,
      book_count: 1,
      direct_book_count: 1,
      series_count: 0,
      read_count: 1,
      total_duration_ms: 0,
      sample_covers: [],
      member_book_slugs: ['b1'],
      member_series_slugs: [],
      tags: [],
    },
    books: [b1],
  });
  assert.equal(colAllDone.statusText, 'Finished');
  assert.equal(colAllDone.statusIcon, 'check');
});

test('filterAndSortSeries matches name/authors/tags and handles all 4 sorts', () => {
  const s1: SeriesSummary = {
    id: '1',
    slug: 'cradle',
    name: 'Cradle',
    sort_name: 'Cradle',
    book_count: 12,
    read_count: 4,
    in_progress_count: 1,
    total_duration_ms: 120 * 3600 * 1000,
    authors: ['Will Wight'],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    last_read_at: '2026-06-01T00:00:00Z',
    tags: ['progression'],
  };
  const s2: SeriesSummary = {
    id: '2',
    slug: 'horus-heresy',
    name: 'The Horus Heresy',
    sort_name: 'Horus Heresy',
    book_count: 3,
    read_count: 0,
    in_progress_count: 0,
    total_duration_ms: 300 * 3600 * 1000,
    authors: ['Ben Counter'],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    last_read_at: '2026-06-05T00:00:00Z',
    tags: ['sci-fi'],
  };
  const s3: SeriesSummary = {
    id: '3',
    slug: 'ancient-lives',
    name: 'Ancient Lives',
    sort_name: 'Ancient Lives',
    book_count: 5,
    read_count: 0,
    in_progress_count: 0,
    total_duration_ms: 50 * 3600 * 1000,
    authors: ['Plutarch'],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: ['history'],
  };

  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], 'wight', 'name').map((s) => s.slug),
    ['cradle']
  );
  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], 'history', 'name').map((s) => s.slug),
    ['ancient-lives']
  );
  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], '', 'recent').map((s) => s.slug),
    ['horus-heresy', 'cradle', 'ancient-lives']
  );
  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], '', 'name').map((s) => s.slug),
    ['ancient-lives', 'cradle', 'horus-heresy']
  );
  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], '', 'count').map((s) => s.slug),
    ['cradle', 'ancient-lives', 'horus-heresy']
  );
  assert.deepEqual(
    filterAndSortSeries([s1, s2, s3], '', 'duration').map((s) => s.slug),
    ['horus-heresy', 'cradle', 'ancient-lives']
  );
});

test('filterAndSortAuthors matches name/series and handles all 3 sorts', () => {
  const a1: AuthorSummary = {
    id: 'a1',
    slug: 'will-wight',
    name: 'Will Wight',
    sort_name: 'Wight, Will',
    book_count: 12,
    series_count: 3,
    read_count: 4,
    total_duration_ms: 40 * 3600 * 1000,
    series_names: ['Cradle', "Traveler's Gate", 'Elder Empire'],
    series_slugs: ['cradle', 'travelers-gate', 'elder-empire'],
    sample_covers: ['unsouled'],
    member_book_slugs: ['unsouled'],
  };
  const a2: AuthorSummary = {
    id: 'a2',
    slug: 'neil-gaiman',
    name: 'Neil Gaiman',
    sort_name: 'Gaiman, Neil',
    book_count: 2,
    series_count: 0,
    read_count: 1,
    total_duration_ms: 90 * 3600 * 1000,
    series_names: [],
    series_slugs: [],
    sample_covers: ['american-gods'],
    member_book_slugs: ['american-gods'],
  };
  const a3: AuthorSummary = {
    id: 'a3',
    slug: 'ben-counter',
    name: 'Ben Counter',
    sort_name: 'Counter, Ben',
    book_count: 2,
    series_count: 1,
    read_count: 0,
    total_duration_ms: 20 * 3600 * 1000,
    series_names: ['The Horus Heresy'],
    series_slugs: ['horus-heresy'],
    sample_covers: ['galaxy-in-flames'],
    member_book_slugs: ['galaxy-in-flames'],
  };

  assert.deepEqual(
    filterAndSortAuthors([a1, a2, a3], 'horus', 'count').map((a) => a.slug),
    ['ben-counter']
  );
  assert.deepEqual(
    filterAndSortAuthors([a1, a2, a3], '', 'count').map((a) => a.slug),
    ['will-wight', 'ben-counter', 'neil-gaiman']
  );
  assert.deepEqual(
    filterAndSortAuthors([a1, a2, a3], '', 'name').map((a) => a.slug),
    ['ben-counter', 'neil-gaiman', 'will-wight']
  );
  assert.deepEqual(
    filterAndSortAuthors([a1, a2, a3], '', 'duration').map((a) => a.slug),
    ['neil-gaiman', 'will-wight', 'ben-counter']
  );

  assert.equal(formatAuthorSubtitle(a1), "12 books · Cradle, Traveler's Gate +1");
  assert.equal(formatAuthorSubtitle(a2), '2 books');
  assert.equal(formatAuthorSubtitle({ ...a3, book_count: 1 }), '1 book · The Horus Heresy');
});

test('filterAndSortCollections, splitCollectionsBySharing, count lines, and tile infos', () => {
  const c1: CollectionSummary = {
    id: 'c1',
    slug: 'warhammer',
    name: 'Warhammer 40,000',
    sort_name: 'Warhammer 40,000',
    description: 'Grimdark universe',
    kind: 'universe',
    collapse_on_shelf: true,
    is_shared: true,
    can_edit: true,
    book_count: 8,
    direct_book_count: 2,
    series_count: 2,
    read_count: 2,
    total_duration_ms: 80 * 3600 * 1000,
    sample_covers: [],
    member_book_slugs: [],
    member_series_slugs: [],
    last_read_at: '2026-06-03T00:00:00Z',
    tags: [],
  };
  const c2: CollectionSummary = {
    id: 'c2',
    slug: 'golf-study',
    name: 'Golf Study',
    sort_name: 'Golf Study',
    description: 'Putting mechanics',
    kind: 'catalog',
    collapse_on_shelf: false,
    is_shared: true,
    can_edit: true,
    book_count: 3,
    direct_book_count: 3,
    series_count: 0,
    read_count: 0,
    total_duration_ms: 10 * 3600 * 1000,
    sample_covers: [],
    member_book_slugs: [],
    member_series_slugs: [],
    latest_added_at: '2026-06-06T00:00:00Z',
    tags: [],
  };
  const c3: CollectionSummary = {
    id: 'c3',
    slug: 'weekend',
    name: 'Weekend Reads',
    sort_name: 'Weekend Reads',
    kind: 'manual',
    collapse_on_shelf: false,
    is_shared: false,
    can_edit: true,
    book_count: 1,
    direct_book_count: 1,
    series_count: 0,
    read_count: 0,
    total_duration_ms: 0,
    sample_covers: [],
    member_book_slugs: [],
    member_series_slugs: [],
    tags: [],
  };

  assert.deepEqual(
    filterAndSortCollections([c1, c2, c3], 'universe', 'name').map((c) => c.slug),
    ['warhammer']
  );
  assert.deepEqual(
    filterAndSortCollections([c1, c2, c3], 'putting', 'name').map((c) => c.slug),
    ['golf-study']
  );
  assert.deepEqual(
    filterAndSortCollections([c1, c2, c3], '', 'name').map((c) => c.slug),
    ['golf-study', 'warhammer', 'weekend']
  );
  assert.deepEqual(
    filterAndSortCollections([c1, c2, c3], '', 'count').map((c) => c.slug),
    ['warhammer', 'golf-study', 'weekend']
  );
  assert.deepEqual(
    filterAndSortCollections([c1, c2, c3], '', 'recent').map((c) => c.slug),
    ['golf-study', 'warhammer', 'weekend']
  );

  const split = splitCollectionsBySharing([c1, c2, c3]);
  assert.deepEqual(split.shared.map((c) => c.slug), ['warhammer', 'golf-study']);
  assert.deepEqual(split.personal.map((c) => c.slug), ['weekend']);

  assert.equal(formatEntityCountLine('series', 12, 12, false), '12 series');
  assert.equal(formatEntityCountLine('series', 3, 12, true), '3 of 12 series');
  assert.equal(formatEntityCountLine('authors', 1, 1, false), '1 author');
  assert.equal(formatEntityCountLine('authors', 1, 9, true), '1 of 9 authors');
  assert.equal(formatEntityCountLine('collections', 1, 1, false), '1 collection');
  assert.equal(formatEntityCountLine('collections', 0, 4, true), '0 of 4 collections');

  const serInProg = computeSeriesTileInfo({
    id: '1',
    slug: 'cradle',
    name: 'Cradle',
    sort_name: 'Cradle',
    book_count: 5,
    read_count: 2,
    in_progress_count: 1,
    total_duration_ms: 48 * 3600 * 1000,
    authors: ['Will Wight'],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    next_book_slug: 'blackflame',
    next_book_sequence: 3,
    next_book_in_progress: true,
    tags: [],
  });
  assert.equal(serInProg.countMeta, '5 books');
  assert.equal(serInProg.statusText, 'On book 3');

  const serInProgNoSeq = computeSeriesTileInfo({
    ...serInProg,
    id: '1b',
    slug: 'cradle-no-seq',
    name: 'Cradle No Seq',
    sort_name: 'Cradle No Seq',
    book_count: 5,
    read_count: 2,
    in_progress_count: 1,
    total_duration_ms: 0,
    authors: [],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    next_book_slug: 'blackflame',
    next_book_sequence: 0,
    next_book_in_progress: true,
    tags: [],
  });
  assert.equal(serInProgNoSeq.statusText, 'In progress');

  const serPartialRead = computeSeriesTileInfo({
    id: '2a',
    slug: 'heptalogy',
    name: 'Heptalogy',
    sort_name: 'Heptalogy',
    book_count: 7,
    read_count: 2,
    in_progress_count: 0,
    total_duration_ms: 0,
    authors: [],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: [],
  });
  assert.equal(serPartialRead.statusText, '2 of 7 finished');
  assert.equal(serPartialRead.statusIcon, 'series');

  const serRead = computeSeriesTileInfo({
    id: '2',
    slug: 'duology',
    name: 'Duology',
    sort_name: 'Duology',
    book_count: 2,
    read_count: 2,
    in_progress_count: 0,
    total_duration_ms: 20 * 3600 * 1000,
    authors: [],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: [],
  });
  assert.equal(serRead.statusText, 'Finished');
  assert.equal(serRead.statusIcon, 'check');

  const serDur = computeSeriesTileInfo({
    id: '3',
    slug: 'unread',
    name: 'Unread',
    sort_name: 'Unread',
    book_count: 1,
    read_count: 0,
    in_progress_count: 0,
    total_duration_ms: 9 * 3600 * 1000 + 30 * 60 * 1000,
    authors: [],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: [],
  });
  assert.equal(serDur.countMeta, '1 book');
  assert.equal(serDur.statusText, '9h 30m');

  const colUniv = computeCollectionTileInfo(c1);
  assert.equal(colUniv.countMeta, 'Universe · 8 books');
  assert.equal(colUniv.compactCountMeta, 'Universe · 8');
  assert.equal(colUniv.statusText, '2 of 8 finished');

  const colUnivDone = computeCollectionTileInfo({ ...c1, read_count: 8 });
  assert.equal(colUnivDone.statusText, 'Finished');
  assert.equal(colUnivDone.statusIcon, 'check');

  const colCat = computeCollectionTileInfo(c2);
  assert.equal(colCat.countMeta, 'Catalog · 3 books');
  assert.equal(colCat.statusText, '10h 0m');

  const colEmpty = computeCollectionTileInfo(c3);
  assert.equal(colEmpty.countMeta, 'Collection · 1 book');
  assert.equal(colEmpty.statusText, '');

  const colZero = computeCollectionTileInfo({ ...c1, book_count: 0, read_count: 0, total_duration_ms: 0 });
  assert.equal(colZero.countMeta, 'Universe · empty');
  assert.equal(colZero.compactCountMeta, 'Universe · empty');

  const serZero = computeSeriesTileInfo({
    id: '4',
    slug: 'empty-ser',
    name: 'Empty Series',
    sort_name: 'Empty Series',
    book_count: 0,
    read_count: 0,
    in_progress_count: 0,
    total_duration_ms: 0,
    authors: [],
    sample_covers: [],
    sample_book_slugs: [],
    member_book_slugs: [],
    tags: [],
  });
  assert.equal(serZero.countMeta, 'Empty');
  assert.equal(serZero.compactCountMeta, 'Empty');

  const stackZero = computeStackTileInfo({
    kind: 'series',
    key: 'ser:empty',
    series: {
      id: '4',
      slug: 'empty-ser',
      name: 'Empty Series',
      sort_name: 'Empty Series',
      book_count: 0,
      read_count: 0,
      in_progress_count: 0,
      total_duration_ms: 0,
      authors: [],
      sample_covers: [],
      sample_book_slugs: [],
      member_book_slugs: [],
      tags: [],
    },
    books: [],
  });
  assert.equal(stackZero.countMeta, 'Series · empty');
  assert.equal(stackZero.compactCountMeta, 'Series · empty');
});
