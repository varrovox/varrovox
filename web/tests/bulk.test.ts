import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { BookSummary, CollectionSummary } from '../src/lib/api.ts';
import type { ShelfItem } from '../src/lib/shelf.ts';
import {
  areAllShowingChosen,
  buildBulkAddCollectionBody,
  buildBulkAuthorBody,
  buildBulkClearSeriesBody,
  buildBulkEnrichBody,
  buildBulkGenreBody,
  buildBulkSetSeriesBody,
  buildBulkTagsBody,
  buildEditableCollectionOptions,
  clearShowingSelection,
  computeBulkShelfCoverage,
  computeBulkSyncTargets,
  computeStackSelection,
  flattenShelfItemBooks,
  formatBulkRemoveSeriesConfirm,
  formatBulkSheetTitle,
  formatBulkSwapConfirmMessage,
  formatBulkSyncConfirmMessage,
  formatBulkSyncToast,
  formatChosenBarLabel,
  NEW_COLLECTION_OPTION,
  orderedChosenSlugs,
  pruneSelectionToBooks,
  selectAllShowing,
  toggleSlugSelection,
  toggleStackSelection,
} from '../src/lib/bulk.ts';

function makeBook(slug: string, overrides: Partial<BookSummary> = {}): BookSummary {
  return {
    slug,
    title: slug,
    author: 'Author',
    narrator: '',
    year: 2020,
    genre: '',
    series: '',
    series_index: 0,
    chapter_count: 10,
    rendered_chapters: 10,
    total_duration_ms: 3600000,
    tags: [],
    ...overrides,
  };
}

describe('bulk selection set and shelf ordering', () => {
  it('toggles single books and preserves hidden choices across filter changes', () => {
    let sel = new Set<string>();
    sel = toggleSlugSelection(sel, 'a');
    sel = toggleSlugSelection(sel, 'b');
    assert.deepEqual([...sel], ['a', 'b']);

    // Filter shows only ['b', 'c']; choosing all showing keeps hidden 'a'.
    assert.equal(areAllShowingChosen(sel, ['b', 'c']), false);
    sel = selectAllShowing(sel, ['b', 'c']);
    assert.deepEqual([...sel].sort(), ['a', 'b', 'c']);
    assert.equal(areAllShowingChosen(sel, ['b', 'c']), true);

    // Clearing showing removes 'b' and 'c' while preserving hidden 'a'.
    sel = clearShowingSelection(sel, ['b', 'c']);
    assert.deepEqual([...sel], ['a']);
    assert.equal(areAllShowingChosen(sel, ['b', 'c']), false);
    assert.equal(areAllShowingChosen(sel, []), false);

    // Prune drops slugs removed from the library.
    const pruned = pruneSelectionToBooks(new Set(['a', 'gone']), [makeBook('a'), makeBook('b')]);
    assert.deepEqual([...pruned], ['a']);
  });

  it('toggles whole stacks and computes partial vs full stack coverage', () => {
    const stack = ['s1', 's2', 's3', 's4'];
    let sel = new Set<string>(['other']);

    assert.deepEqual(computeStackSelection(sel, stack), {
      chosen: 0,
      total: 4,
      state: 'none',
      label: '',
    });

    // Partially chosen stack
    sel = toggleSlugSelection(sel, 's2');
    assert.deepEqual(computeStackSelection(sel, stack), {
      chosen: 1,
      total: 4,
      state: 'partial',
      label: '1 of 4 chosen',
    });

    // Tapping a partially chosen stack chooses all of its books
    sel = toggleStackSelection(sel, stack);
    assert.deepEqual(computeStackSelection(sel, stack), {
      chosen: 4,
      total: 4,
      state: 'all',
      label: '4 of 4 chosen',
    });
    assert.equal(sel.has('other'), true);

    // Tapping a fully chosen stack deselects all of its books, keeping others
    sel = toggleStackSelection(sel, stack);
    assert.deepEqual(computeStackSelection(sel, stack), {
      chosen: 0,
      total: 4,
      state: 'none',
      label: '',
    });
    assert.equal(sel.has('other'), true);
  });

  it('outputs chosen slugs in visible shelf order followed by hidden chosen books', () => {
    const b1 = makeBook('b1');
    const b2 = makeBook('b2');
    const b3 = makeBook('b3');
    const b4 = makeBook('b4');
    const items: ShelfItem[] = [
      { kind: 'book', key: 'bk:b3', book: b3 },
      {
        kind: 'series',
        key: 'ser:s',
        series: {
          id: 's',
          slug: 's',
          name: 'S',
          sort_name: 'S',
          book_count: 2,
          read_count: 0,
          in_progress_count: 0,
          total_duration_ms: 0,
          authors: [],
          sample_covers: [],
          sample_book_slugs: [],
          member_book_slugs: ['b1', 'b2'],
          tags: [],
        },
        books: [b1, b2],
      },
    ];
    const shelfOrder = flattenShelfItemBooks(items);
    const chosen = new Set(['b4', 'b2', 'b3']);
    assert.deepEqual(orderedChosenSlugs(chosen, shelfOrder, [b1, b2, b3, b4]), ['b3', 'b2', 'b4']);
  });
});

describe('bulk request body builders and strict start-at parsing', () => {
  it('builds set_series body and refuses blank name or invalid start_index', () => {
    assert.equal(buildBulkSetSeriesBody(['a'], '   ', true, '1').ok, false);
    for (const bad of ['0', '-1', '2x', '1.2.3']) {
      assert.equal(buildBulkSetSeriesBody(['a'], 'Cradle', true, bad).ok, false, bad);
    }

    // Blank start_index defaults to 1; comma decimals parse as decimal.
    assert.deepEqual(buildBulkSetSeriesBody(['a'], 'Cradle', true, ''), {
      ok: true,
      body: { slugs: ['a'], action: 'set_series', series_name: 'Cradle', auto_number: true, start_index: 1 },
    });
    assert.deepEqual(buildBulkSetSeriesBody(['a'], 'Cradle', true, ' 2,5 '), {
      ok: true,
      body: { slugs: ['a'], action: 'set_series', series_name: 'Cradle', auto_number: true, start_index: 2.5 },
    });

    // When numbering is off, invalid start text is ignored and start_index defaults to 1.
    const noNum = buildBulkSetSeriesBody(['a', 'b'], 'Cradle', false, 'bad');
    assert.deepEqual(noNum, {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'set_series',
        series_name: 'Cradle',
        auto_number: false,
        start_index: 1,
      },
    });

    const numbered = buildBulkSetSeriesBody(['a', 'b'], ' Cradle ', true, '2.5');
    assert.deepEqual(numbered, {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'set_series',
        series_name: 'Cradle',
        auto_number: true,
        start_index: 2.5,
      },
    });
  });

  it('builds add_collection body for existing slug or new name', () => {
    const existing = buildBulkAddCollectionBody(['a', 'b'], 'weekend', '');
    assert.deepEqual(existing, {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'add_collection', collection_slug: 'weekend' },
    });

    assert.equal(buildBulkAddCollectionBody(['a'], NEW_COLLECTION_OPTION, '  ').ok, false);

    const created = buildBulkAddCollectionBody(['a', 'b'], NEW_COLLECTION_OPTION, ' Summer Reads ');
    assert.deepEqual(created, {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'add_collection', collection_name: 'Summer Reads' },
    });

    const opts = buildEditableCollectionOptions([
      { id: '1', slug: 'mine', name: 'Mine', can_edit: true } as CollectionSummary,
      { id: '2', slug: 'ro', name: 'Readonly', can_edit: false } as CollectionSummary,
    ]);
    assert.deepEqual(opts, [
      { value: 'mine', label: 'Mine' },
      { value: NEW_COLLECTION_OPTION, label: 'New collection…' },
    ]);
  });

  it('builds set_author and swap_author_narrator bodies identically to classic shelf', () => {
    assert.equal(buildBulkAuthorBody(['a'], 'set', '  ', 'Travis').ok, false);

    assert.deepEqual(buildBulkAuthorBody(['a', 'b'], 'set', 'Will Wight', ''), {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'set_author', author: 'Will Wight' },
    });

    assert.deepEqual(buildBulkAuthorBody(['a', 'b'], 'set', 'Will Wight', 'Travis Baldree'), {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'set_author',
        author: 'Will Wight',
        narrator: 'Travis Baldree',
      },
    });

    assert.deepEqual(buildBulkAuthorBody(['a', 'b'], 'swap', '', ''), {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'swap_author_narrator' },
    });

    assert.deepEqual(buildBulkAuthorBody(['a', 'b'], 'swap', 'Homer', 'ignored'), {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'swap_author_narrator', author: 'Homer' },
    });
  });

  it('builds set_genre, add_genres, and clear_genre bodies cleanly', () => {
    assert.equal(buildBulkGenreBody([], 'add', 'Fantasy').ok, false);
    assert.equal(buildBulkGenreBody(['a'], 'add', '  #genre, Audiobook ').ok, false);
    assert.equal(buildBulkGenreBody(['a'], 'replace', '   ').ok, false);

    assert.deepEqual(buildBulkGenreBody(['a', 'b'], 'add', 'Science Fiction, Space Opera, science fiction'), {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'add_genres',
        genres: ['Science Fiction', 'Space Opera'],
      },
    });
    assert.deepEqual(buildBulkGenreBody(['a', 'b'], 'replace', '  Fantasy , Adventure '), {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'set_genre',
        genre: 'Fantasy, Adventure',
      },
    });
    assert.deepEqual(buildBulkGenreBody(['a', 'b'], 'clear', ''), {
      ok: true,
      body: {
        slugs: ['a', 'b'],
        action: 'clear_genre',
      },
    });
  });

  it('builds add_tags, remove_tags, clear_series, and enrich bodies', () => {
    assert.deepEqual(buildBulkTagsBody(['a', 'b'], 'add_tags', [' Kids ', 'kids']), {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'add_tags', tags: ['kids'] },
    });
    assert.deepEqual(buildBulkTagsBody(['a'], 'remove_tags', ['family']), {
      ok: true,
      body: { slugs: ['a'], action: 'remove_tags', tags: ['family'] },
    });
    assert.deepEqual(buildBulkClearSeriesBody(['a', 'b']), {
      ok: true,
      body: { slugs: ['a', 'b'], action: 'clear_series' },
    });
    assert.deepEqual(buildBulkEnrichBody(['a', 'b']), {
      ok: true,
      body: { slugs: ['a', 'b'], scope: 'missing_any' },
    });
  });

  it('computes shelf coverage hints and copy helpers', () => {
    const cov = computeBulkShelfCoverage(
      [
        makeBook('a', { tags: ['kids', 'family'] }),
        makeBook('b', { tags: ['family', 'scifi'] }),
        makeBook('c', { tags: ['family'] }),
      ],
      ['classics']
    );
    assert.deepEqual(cov.allOnTags, ['family']);
    assert.deepEqual(cov.hints, {
      kids: '1 of 3 books',
      scifi: '1 of 3 books',
    });
    assert.equal(cov.choices.includes('classics'), true);
    assert.equal(cov.choices.includes('scifi'), true);

    assert.equal(formatChosenBarLabel(0), 'Choose books');
    assert.equal(formatChosenBarLabel(3), '3 chosen');
    assert.equal(formatBulkSheetTitle(1), '1 book');
    assert.equal(formatBulkSheetTitle(3), '3 books');
    assert.equal(
      formatBulkRemoveSeriesConfirm(3),
      'Remove 3 books from their series? The books stay in your library.'
    );
    assert.equal(
      formatBulkSwapConfirmMessage(3, 'Homer'),
      'Move the current author to Narrator and set Author to “Homer” on all 3 books?'
    );
    assert.equal(
      formatBulkSwapConfirmMessage(1, ''),
      'Swap Author and Narrator on this book? Each author moves to Narrator, and each narrator to Author.'
    );
  });

  it('computes bulk sync targets and confirmation/toast copy', () => {
    const books: BookSummary[] = [
      makeBook('ready-1', { has_epub: true, has_external_audio: true, has_alignment: false }),
      makeBook('ready-active', { has_epub: true, has_external_audio: true, has_alignment: false }),
      makeBook('already-synced', { has_epub: true, has_external_audio: true, has_alignment: true }),
      makeBook('ebook-only', { has_epub: true, has_external_audio: false, has_alignment: false }),
      makeBook('ready-1', { has_epub: true, has_external_audio: true, has_alignment: false }),
    ];
    const targets = computeBulkSyncTargets(books, new Set(['ready-active']));
    assert.deepEqual(targets.readySlugs, ['ready-1', 'ready-active']);
    assert.deepEqual(targets.queueableSlugs, ['ready-1']);
    assert.equal(targets.alreadyActiveCount, 1);

    assert.match(formatBulkSyncConfirmMessage(12, 2), /Sync 12 audiobooks/);
    assert.match(formatBulkSyncConfirmMessage(12, 2), /2 other books are already syncing/);
    assert.equal(formatBulkSyncConfirmMessage(1, 0), 'Sync 1 audiobook in the background?');

    assert.equal(
      formatBulkSyncToast({ queued: 10, already_active: 2, already_synced: 0, skipped: 0 }),
      'Queued 10 audiobooks to sync (2 already syncing).'
    );
    assert.equal(
      formatBulkSyncToast({ queued: 1, already_active: 0, already_synced: 0, skipped: 0 }),
      'Queued 1 audiobook to sync.'
    );
    assert.equal(
      formatBulkSyncToast({ queued: 0, already_active: 3, already_synced: 0, skipped: 0 }),
      'Those audiobooks are already syncing.'
    );
  });
});
