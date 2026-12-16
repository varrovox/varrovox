import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type {
  AuthorSummary,
  BookSummary,
  CollectionDetailResponse,
  CollectionSummary,
  JobRow,
  SeriesBookEntry,
  SeriesOrderPreview,
  SeriesSummary,
} from '../src/lib/api';
import {
  applySyncPreviewToOrderDraft,
  autoNumberOrderDraft,
  buildAuthorDetailsPatch,
  buildCollectionDetailsPatch,
  buildSeriesDetailsPatch,
  buildSeriesOrderPayload,
  computeShelfCoverage,
  draftFromAuthor,
  draftFromCollection,
  draftFromSeries,
  filterBooksToAddToCollection,
  filterBooksToAddToSeries,
  filterSeriesToAddToCollection,
  findActiveSeriesEnrichJob,
  formatOrderNumberDisplay,
  formatSwapNarratorConfirmMessage,
  isAuthorDetailsDirty,
  isCollectionDetailsDirty,
  isSeriesDetailsDirty,
  isSeriesOrderDirty,
  moveOrderDraftItem,
  pruneIgnoredCleanupIds,
  readIgnoredCleanupIds,
  writeIgnoredCleanupIds,
  type MinimalStorage,
  orderDraftFromSeriesBooks,
  parseOrderSequenceDraft,
  rebaseAuthorDetailsDraft,
  rebaseCollectionDetailsDraft,
  rebaseSeriesDetailsDraft,
  rebaseSeriesOrderDraft,
  removeOrderDraftItem,
  resolveCollectionMemberBooks,
  sortAndNumberOrderDraftByYear,
  syncPreviewHasActionableChanges,
  syncPreviewMatchesCurrent,
  validateSeriesOrderDraft,
} from '../src/lib/organize.ts';

function makeBook(overrides: Partial<BookSummary> = {}): BookSummary {
  return {
    slug: 'unsouled',
    title: 'Unsouled',
    author: 'Will Wight',
    series: 'Cradle',
    series_index: 1,
    year: 2016,
    audio_source: 'tts',
    origin: 'managed',
    voice: 'bm_lewis',
    lang: 'b',
    speed: 1.0,
    cover_path: 'cover.jpg',
    has_epub: true,
    epub_extracted: true,
    has_external_audio: false,
    is_legacy: false,
    has_scan: true,
    has_alignment: true,
    has_m4b: false,
    has_readaloud: false,
    chapter_count: 20,
    rendered_chapters: 20,
    total_duration_ms: 3600000,
    scan_unknowns: 0,
    tags: [],
    added_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-02T00:00:00Z',
    ...overrides,
  };
}

function makeEntry(
  slug: string,
  title: string,
  sequence: number,
  year = 0,
  opts: { label?: string; tags?: string[] } = {}
): SeriesBookEntry {
  return {
    book: makeBook({ slug, title, year, tags: opts.tags || [] }),
    sequence,
    sequence_label: opts.label,
    is_primary: true,
  };
}

describe('parseOrderSequenceDraft & formatters', () => {
  it('reads empty as 0, valid numbers and decimals cleanly, and refuses junk', () => {
    assert.equal(parseOrderSequenceDraft(''), 0);
    assert.equal(parseOrderSequenceDraft('   '), 0);
    assert.equal(parseOrderSequenceDraft('1'), 1);
    assert.equal(parseOrderSequenceDraft('2.5'), 2.5);
    assert.equal(parseOrderSequenceDraft('2,5'), 2.5);
    assert.equal(parseOrderSequenceDraft('2.'), 2);
    assert.equal(parseOrderSequenceDraft('12.75'), 12.75);
    assert.equal(parseOrderSequenceDraft('abc'), null);
    assert.equal(parseOrderSequenceDraft('-1'), null);
    assert.equal(parseOrderSequenceDraft('1.234'), null);
    assert.equal(parseOrderSequenceDraft('12345'), null);
    assert.equal(parseOrderSequenceDraft('1a'), null);
  });

  it('formats order numbers for display cleanly', () => {
    assert.equal(formatOrderNumberDisplay(0), '—');
    assert.equal(formatOrderNumberDisplay(2), '#2');
    assert.equal(formatOrderNumberDisplay(2.5), '#2.5');
    assert.equal(formatOrderNumberDisplay(2.50001), '#2.5');
  });
});

describe('Series details draft, patch, and rebase', () => {
  const saved: Pick<SeriesSummary, 'name' | 'description'> = {
    name: 'Cradle',
    description: 'Sacred arts progression fantasy.',
  };

  it('returns empty patch when unchanged or whitespace-only', () => {
    const d = draftFromSeries(saved);
    assert.deepEqual(buildSeriesDetailsPatch(saved, d), {});
    assert.equal(isSeriesDetailsDirty(saved, d), false);
    assert.deepEqual(
      buildSeriesDetailsPatch(saved, { name: '  Cradle  ', description: ' Sacred arts progression fantasy. ' }),
      {}
    );
  });

  it('emits only changed keys and ignores emptied name', () => {
    assert.deepEqual(
      buildSeriesDetailsPatch(saved, { name: 'Cradle', description: 'Updated note' }),
      { description: 'Updated note' }
    );
    assert.deepEqual(
      buildSeriesDetailsPatch(saved, { name: 'Cradle Cycle', description: saved.description || '' }),
      { name: 'Cradle Cycle' }
    );
    assert.deepEqual(
      buildSeriesDetailsPatch(saved, { name: '   ', description: saved.description || '' }),
      {}
    );
  });

  it('rebases untouched fields while preserving edited fields', () => {
    const prev = { name: 'Cradle', description: 'Old desc' };
    const next = { name: 'Cradle', description: 'Server desc' };
    const draft = { name: 'Cradle Edited', description: 'Old desc' };
    assert.deepEqual(rebaseSeriesDetailsDraft(draft, prev, next), {
      name: 'Cradle Edited',
      description: 'Server desc',
    });
    // Keeps trailing space while typing when server value has not changed
    assert.equal(
      rebaseSeriesDetailsDraft({ name: 'Cradle ', description: 'Old desc' }, prev, prev).name,
      'Cradle '
    );
  });
});

describe('Series book order draft, validation, transforms, and online preview', () => {
  const entries = [
    makeEntry('b1', 'Soulsmith', 2, 2016),
    makeEntry('b2', 'Unsouled', 1, 2016),
    makeEntry('b3', 'Threshold', 0, 2025, { label: 'Side stories' }),
  ];

  it('tracks clean vs dirty state, strict validation, and builds exact payload', () => {
    const draft = orderDraftFromSeriesBooks([
      ...entries,
      { ...entries[0], book_slug: 'b4', sequence: 2.50001 },
    ]);
    assert.equal(draft[3].sequence, '2.5');
    draft.pop();
    assert.equal(isSeriesOrderDirty(entries, draft), false);
    assert.deepEqual(validateSeriesOrderDraft(draft), {});

    const bad = draft.map((x, i) => (i === 0 ? { ...x, sequence: '2x' } : x));
    assert.deepEqual(validateSeriesOrderDraft(bad), { b1: 'Enter a number, like 2 or 2.5' });
    assert.equal(isSeriesOrderDirty(entries, bad), true);

    const decimal = draft.map((x, i) => (i === 2 ? { ...x, sequence: '2.5' } : x));
    assert.deepEqual(validateSeriesOrderDraft(decimal), {});
    assert.equal(isSeriesOrderDirty(entries, decimal), true);

    const payload = buildSeriesOrderPayload(decimal);
    assert.equal(payload.yearUpdates, 0);
    assert.deepEqual(payload.books, [
      { book_slug: 'b1', sequence: 2 },
      { book_slug: 'b2', sequence: 1 },
      { book_slug: 'b3', sequence: 2.5, sequence_label: 'Side stories' },
    ]);

    // Changing sequence clears a stale numeric sequence_label while preserving prose labels.
    const numLabelEntries = [
      makeEntry('n1', 'Novella', 2.5, 2018, { label: '2.5' }),
      makeEntry('n2', 'Prologue', 0.5, 2015, { label: 'Prologue' }),
    ];
    const numDraft = orderDraftFromSeriesBooks(numLabelEntries).map((x) => ({
      ...x,
      sequence: x.book_slug === 'n1' ? '3' : '1',
    }));
    assert.deepEqual(buildSeriesOrderPayload(numDraft).books, [
      { book_slug: 'n1', sequence: 3 },
      { book_slug: 'n2', sequence: 1, sequence_label: 'Prologue' },
    ]);
  });

  it('moves, auto-numbers, sorts by year, and removes rows purely', () => {
    const draft = orderDraftFromSeriesBooks(entries);
    // Rows as the server sends them: numbered books in order, then the unnumbered one.
    const inOrder = [entries[1], entries[0], entries[2]];
    const inOrderDraft = orderDraftFromSeriesBooks(inOrder);
    const moved = moveOrderDraftItem(inOrderDraft, 1, -1);
    assert.equal(moved.nextIndex, 0);
    assert.deepEqual(
      moved.items.map((x) => [x.book_slug, x.sequence]),
      [
        ['b1', '1'],
        ['b2', '2'],
        ['b3', ''],
      ]
    );
    assert.equal(isSeriesOrderDirty(inOrder, moved.items), true);

    // Moving back restores both order and sequence cleanly.
    const movedBack = moveOrderDraftItem(moved.items, 0, 1);
    assert.equal(isSeriesOrderDirty(inOrder, movedBack.items), false);

    const clamped = moveOrderDraftItem(draft, 0, -1);
    assert.equal(clamped.nextIndex, 0);

    // An unnumbered book has no number to trade. Swapping would hand the blank to the neighbour
    // and the server would sort it back, so the moved book takes the next number, and only the
    // rows that must change do: gaps for missing books and the untouched tail are left alone.
    const gappy = orderDraftFromSeriesBooks([
      makeEntry('g1', 'One', 1, 2001),
      makeEntry('g2', 'Two', 2, 2002),
      makeEntry('g4', 'Four', 4, 2004),
      makeEntry('gx', 'Extra A', 0, 2005),
      makeEntry('gy', 'Extra B', 0, 2006),
    ]);
    const seqs = (items: { book_slug: string; sequence: string }[]) =>
      items.map((x) => [x.book_slug, x.sequence]);
    assert.deepEqual(seqs(moveOrderDraftItem(gappy, 4, -1).items), [
      ['g1', '1'],
      ['g2', '2'],
      ['g4', '4'],
      ['gy', '5'],
      ['gx', ''],
    ]);
    // Above a numbered book it takes the slot and pushes down only what collides.
    assert.deepEqual(seqs(moveOrderDraftItem(gappy, 3, -1).items), [
      ['g1', '1'],
      ['g2', '2'],
      ['gx', '3'],
      ['g4', '4'],
      ['gy', ''],
    ]);
    // Hand-typed numbers that disagree with the rows are settled from the move down.
    const typed = gappy.map((x) => (x.book_slug === 'g1' ? { ...x, sequence: '5' } : x));
    assert.deepEqual(seqs(moveOrderDraftItem(typed, 1, -1).items).slice(0, 3), [
      ['g2', '5'],
      ['g1', '6'],
      ['g4', '7'],
    ]);

    // An untouched row keeps its saved number exactly, even past two decimals.
    const fine = [makeEntry('f1', 'Fine', 1.125, 2001), makeEntry('f2', 'Next', 2, 2002)];
    const fineDraft = orderDraftFromSeriesBooks(fine);
    assert.equal(isSeriesOrderDirty(fine, fineDraft), false);
    assert.equal(buildSeriesOrderPayload(fineDraft).books[0].sequence, 1.125);

    const numbered = autoNumberOrderDraft(moved.items);
    assert.deepEqual(
      numbered.map((x) => x.sequence),
      ['1', '2', '3']
    );

    const byYear = sortAndNumberOrderDraftByYear(
      orderDraftFromSeriesBooks([
        makeEntry('y-none', 'Undated', 1, 0),
        makeEntry('y-2020', 'Later', 2, 2020),
        makeEntry('y-2016', 'Earlier', 5, 2016),
      ])
    );
    assert.deepEqual(
      byYear.map((x) => [x.book_slug, x.sequence]),
      [
        ['y-2016', '1'],
        ['y-2020', '2'],
        ['y-none', '3'],
      ]
    );

    const removed = removeOrderDraftItem(draft, 'b2');
    assert.deepEqual(
      removed.map((x) => x.book_slug),
      ['b1', 'b3']
    );
    assert.equal(isSeriesOrderDirty(entries, removed), true);
  });

  it('applies online sync preview with optional year updates, mismatch notes, and sorting', () => {
    const draft = orderDraftFromSeriesBooks([
      makeEntry('b1', 'Soulsmith', 2, 2017),
      makeEntry('b2', 'Unsouled', 0, 2016),
      makeEntry('b3', 'Spin-off', 3, 2020),
      makeEntry('b4', 'Unknown Book', 0, 0),
    ]);
    const preview: SeriesOrderPreview = {
      series_name: 'Cradle',
      matched_count: 2,
      changed_seq_count: 2,
      changed_year_count: 1,
      mismatch_count: 1,
      unmatched_count: 1,
      items: [
        {
          book_slug: 'b1',
          title: 'Soulsmith',
          author: 'Will Wight',
          current_sequence: 2,
          suggested_sequence: 2,
          current_year: 2017,
          suggested_year: 2016,
          status: 'year_only',
        },
        {
          book_slug: 'b2',
          title: 'Unsouled',
          author: 'Will Wight',
          current_sequence: 0,
          suggested_sequence: 1,
          current_year: 2016,
          suggested_year: 2016,
          status: 'matched',
        },
        {
          book_slug: 'b3',
          title: 'Spin-off',
          author: 'Will Wight',
          current_sequence: 3,
          matched_series: 'The Last Horizon',
          status: 'series_mismatch',
        },
        {
          book_slug: 'b4',
          title: 'Unknown Book',
          author: 'Will Wight',
          current_sequence: 0,
          status: 'unmatched',
        },
      ],
    };

    assert.equal(syncPreviewMatchesCurrent(preview), false);
    assert.equal(syncPreviewHasActionableChanges(preview, true), true);

    const appliedWithYears = applySyncPreviewToOrderDraft(draft, preview, true);
    assert.deepEqual(
      appliedWithYears.map((x) => [x.book_slug, x.sequence, x.year]),
      [
        ['b2', '1', 2016],
        ['b1', '2', 2016],
        ['b3', '3', 2020],
        ['b4', '', 0],
      ]
    );
    assert.equal(appliedWithYears[2].syncNote, 'Listed under The Last Horizon');
    const payload = buildSeriesOrderPayload(appliedWithYears);
    assert.equal(payload.yearUpdates, 1);
    assert.equal(payload.books[1].year, 2016);

    const appliedNoYears = applySyncPreviewToOrderDraft(draft, preview, false);
    assert.equal(appliedNoYears.find((x) => x.book_slug === 'b1')?.year, 2017);

    const allMatched: SeriesOrderPreview = {
      series_name: 'Cradle',
      items: [],
      matched_count: 2,
      changed_seq_count: 0,
      changed_year_count: 0,
      mismatch_count: 0,
      unmatched_count: 0,
    };
    assert.equal(syncPreviewMatchesCurrent(allMatched), true);
    assert.equal(syncPreviewHasActionableChanges(allMatched, true), false);
  });

  it('rebases dirty order draft when a book is added externally', () => {
    const prev = [makeEntry('b1', 'Book 1', 1, 2016), makeEntry('b2', 'Book 2', 2, 2017)];
    const dirty = moveOrderDraftItem(orderDraftFromSeriesBooks(prev), 1, -1).items;
    const next = [...prev, makeEntry('b3', 'Book 3', 3, 2018)];
    const rebased = rebaseSeriesOrderDraft(dirty, prev, next);
    assert.deepEqual(
      rebased.map((x) => x.book_slug),
      ['b2', 'b1', 'b3']
    );
  });
});

describe('Collection and Author details patches and rebases', () => {
  it('emits only changed keys for collection details', () => {
    const saved: Pick<CollectionSummary, 'name' | 'description' | 'kind'> = {
      name: 'Cosmere',
      description: 'Shared world',
      kind: 'universe',
    };
    const draft = draftFromCollection(saved);
    assert.equal(isCollectionDetailsDirty(saved, draft), false);
    assert.deepEqual(
      buildCollectionDetailsPatch(saved, { ...draft, name: 'Cosmere Universe' }),
      { name: 'Cosmere Universe' }
    );
    assert.deepEqual(
      buildCollectionDetailsPatch(saved, { ...draft, kind: 'catalog' }),
      { kind: 'catalog' }
    );
    assert.deepEqual(
      buildCollectionDetailsPatch(saved, { ...draft, name: '   ' }),
      {}
    );
    assert.deepEqual(
      rebaseCollectionDetailsDraft(
        { name: 'Edited', description: 'Shared world', kind: 'universe' },
        saved,
        { name: 'Cosmere', description: 'Server desc', kind: 'catalog' }
      ),
      { name: 'Edited', description: 'Server desc', kind: 'catalog' }
    );
  });

  it('emits only changed keys for author details', () => {
    const saved: Pick<AuthorSummary, 'name' | 'bio'> = {
      name: 'Will Wight',
      bio: 'Author of Cradle.',
    };
    const draft = draftFromAuthor(saved);
    assert.equal(isAuthorDetailsDirty(saved, draft), false);
    assert.deepEqual(
      buildAuthorDetailsPatch(saved, { ...draft, bio: 'Updated bio' }),
      { bio: 'Updated bio' }
    );
    assert.deepEqual(
      buildAuthorDetailsPatch(saved, { ...draft, name: '' }),
      {}
    );
    assert.deepEqual(
      rebaseAuthorDetailsDraft(
        { name: 'Will Wight', bio: 'Local bio' },
        saved,
        { name: 'W. Wight', bio: 'Author of Cradle.' }
      ),
      { name: 'W. Wight', bio: 'Local bio' }
    );
  });
});

describe('computeShelfCoverage & resolveCollectionMemberBooks', () => {
  it('marks a shelf on only when every book has it, and hints partial counts', () => {
    const books = [
      { tags: ['fiction', 'family'] },
      { tags: ['fiction', 'kids'] },
      { tags: ['fiction'] },
    ];
    const cov = computeShelfCoverage(books, ['history']);
    assert.equal(cov.total, 3);
    assert.deepEqual(cov.allOnTags, ['fiction']);
    assert.deepEqual(cov.hints, {
      family: '1 of 3 books',
      kids: '1 of 3 books',
    });
    assert.ok(cov.choices.includes('history'));
    assert.ok(cov.choices.includes('nonfiction'));
  });

  it('handles empty book lists cleanly', () => {
    const cov = computeShelfCoverage([], ['sci-fi']);
    assert.equal(cov.total, 0);
    assert.deepEqual(cov.allOnTags, []);
    assert.deepEqual(cov.hints, {});
  });

  it('resolves member books across series and direct items for a collection', () => {
    const b1 = makeBook({ slug: 'b1', tags: ['fiction', 'family'] });
    const b2 = makeBook({ slug: 'b2', tags: ['fiction'] });
    const detail = {
      collection: {
        id: 'c1',
        slug: 'my-col',
        name: 'My Col',
        sort_name: 'My Col',
        kind: 'manual',
        collapse_on_shelf: false,
        is_shared: true,
        can_edit: true,
        book_count: 2,
        direct_book_count: 1,
        series_count: 1,
        read_count: 0,
        total_duration_ms: 0,
        sample_covers: [],
        member_book_slugs: ['b1', 'b2'],
        member_series_slugs: ['s1'],
        tags: ['fiction', 'family'],
      },
      series: [],
      books: [b2],
    } as CollectionDetailResponse;

    const resolved = resolveCollectionMemberBooks(detail, [b1, b2]);
    assert.deepEqual(
      resolved.map((b) => b.slug),
      ['b1', 'b2']
    );
    const cov = computeShelfCoverage(resolved, []);
    assert.deepEqual(cov.allOnTags, ['fiction']);
    assert.deepEqual(cov.hints, { family: '1 of 2 books' });
  });
});

describe('Search filters, active enrich job matching, and swap confirm copy', () => {
  it('filters non-member books and series accurately', () => {
    const books = [
      makeBook({ slug: 'b1', title: 'Unsouled', author: 'Will Wight', series: 'Cradle' }),
      makeBook({ slug: 'b2', title: 'Soulsmith', author: 'Will Wight', series: 'Cradle' }),
      makeBook({ slug: 'b3', title: 'Greek Lives', author: 'Plutarch', series: '' }),
    ];
    assert.deepEqual(
      filterBooksToAddToSeries(books, new Set(['b1']), 'wight').map((b) => b.slug),
      ['b2']
    );
    assert.deepEqual(
      filterBooksToAddToSeries(books, new Set(['b1']), '').map((b) => b.slug),
      []
    );
    assert.deepEqual(
      filterBooksToAddToCollection(books, new Set(['b3']), 'greek').map((b) => b.slug),
      []
    );
    assert.deepEqual(
      filterBooksToAddToCollection(books, new Set(['b1']), 'plutarch').map((b) => b.slug),
      ['b3']
    );

    const seriesList: SeriesSummary[] = [
      {
        id: 's1',
        slug: 'cradle',
        name: 'Cradle',
        sort_name: 'Cradle',
        book_count: 2,
        read_count: 0,
        in_progress_count: 0,
        total_duration_ms: 0,
        authors: ['Will Wight'],
        sample_covers: [],
        sample_book_slugs: [],
        member_book_slugs: [],
        tags: [],
      },
      {
        id: 's2',
        slug: 'horus-heresy',
        name: 'The Horus Heresy',
        sort_name: 'Horus Heresy',
        book_count: 1,
        read_count: 0,
        in_progress_count: 0,
        total_duration_ms: 0,
        authors: ['Ben Counter'],
        sample_covers: [],
        sample_book_slugs: [],
        member_book_slugs: [],
        tags: [],
      },
    ];
    assert.deepEqual(
      filterSeriesToAddToCollection(seriesList, new Set(['cradle']), 'horus').map((s) => s.slug),
      ['horus-heresy']
    );
  });

  it('distinguishes this-series enrich jobs from other running enrich jobs', () => {
    const job = (slug: string, status: JobRow['status']): JobRow => ({
      id: 'j1',
      book_slug: slug,
      kind: 'enrich_metadata',
      status,
      progress_pct: 40,
      progress_msg: 'Checking…',
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    });
    assert.equal(findActiveSeriesEnrichJob([job('cradle', 'running')], 'cradle').forThisSeries?.id, 'j1');
    assert.equal(findActiveSeriesEnrichJob([job('library', 'running')], 'cradle').otherRunning?.id, 'j1');
    assert.equal(findActiveSeriesEnrichJob([job('cradle', 'done')], 'cradle').forThisSeries, null);
  });

  it('formats swap-to-narrator confirm messages in sentence case', () => {
    assert.equal(
      formatSwapNarratorConfirmMessage('Travis Baldree', 3, 'Will Wight'),
      'Move “Travis Baldree” to Narrator and set Author to “Will Wight” on all 3 books?'
    );
    assert.equal(
      formatSwapNarratorConfirmMessage('Travis Baldree', 1, ''),
      'Move “Travis Baldree” to Narrator and clear Author on this book?'
    );
  });
});

describe('Persisted ignored cleanup suggestions', () => {
  function makeStorage(): MinimalStorage & { map: Map<string, string> } {
    const map = new Map<string, string>();
    return {
      map,
      getItem: (k) => map.get(k) ?? null,
      setItem: (k, v) => {
        map.set(k, v);
      },
      removeItem: (k) => {
        map.delete(k);
      },
    };
  }

  it('reads, writes, clears, and handles corrupted storage safely', () => {
    const storage = makeStorage();
    assert.deepEqual(Array.from(readIgnoredCleanupIds(storage)), []);

    writeIgnoredCleanupIds(new Set(['s1', 's2', '  ']), storage);
    assert.deepEqual(Array.from(readIgnoredCleanupIds(storage)), ['s1', 's2']);
    const [storedKey] = Array.from(storage.map.keys());
    assert.ok(storedKey);

    // Clearing removes the storage key completely
    writeIgnoredCleanupIds(new Set(), storage);
    assert.equal(storage.map.size, 0);

    // Malformed JSON or non-array payloads fail softly to empty set
    storage.setItem(storedKey, '{bad json');
    assert.deepEqual(Array.from(readIgnoredCleanupIds(storage)), []);
    storage.setItem(storedKey, JSON.stringify({ nope: true }));
    assert.deepEqual(Array.from(readIgnoredCleanupIds(storage)), []);
  });

  it('prunes resolved suggestion IDs while retaining still-active ignores', () => {
    const pruned = pruneIgnoredCleanupIds(new Set(['s1', 's2', 's3']), ['s2', 's4']);
    assert.deepEqual(Array.from(pruned), ['s2']);
  });
});
