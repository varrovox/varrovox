import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  findUnresolvedFailedJobs,
  needsCancelConfirmation,
  partitionActivityJobs,
  resolveJobTarget,
  resolveJobTitle,
  upsertJobList,
  type ActivityBookSummary,
} from '../src/lib/activity.ts';
import type { JobRow } from '../src/lib/api.ts';
import { SlugRenames } from '../src/lib/slugRenames.ts';

function makeJob(overrides: Partial<JobRow> = {}): JobRow {
  return {
    id: 'job-1',
    book_slug: 'the-histories',
    kind: 'render',
    status: 'done',
    params_json: '',
    progress_pct: 100,
    progress_msg: '',
    result_json: '',
    error: '',
    created_at: '2026-12-14T10:00:00Z',
    started_at: '2026-12-14T10:00:01Z',
    finished_at: '2026-12-14T10:05:00Z',
    ...overrides,
  };
}

describe('resolveJobTarget', () => {
  const knownBookSlugs = new Set([
    'the-histories',
    'galaxy-in-flames',
    'harry-potter',
    'book with spaces',
    'library',
  ]);
  const knownSeriesSlugs = new Set(['the-expanse', 'horus-heresy']);

  it('routes admin jobs to the matching page for each job kind', () => {
    const cases: Array<[string, string]> = [
      ['render', '/books/the-histories/manage/audio'],
      ['align', '/books/the-histories/manage/audio'],
      ['scan', '/books/the-histories/studio'],
      ['prep_ai', '/books/the-histories/studio'],
      ['package', '/books/the-histories/manage'],
      ['extract', '/books/the-histories'],
      ['import_audio', '/books/the-histories'],
      ['future_kind', '/books/the-histories'],
    ];

    for (const [kind, expectedPath] of cases) {
      const target = resolveJobTarget(makeJob({ kind }), {
        isAdmin: true,
        knownBookSlugs,
        knownSeriesSlugs,
      });
      assert.equal(target?.path, expectedPath);
      assert.equal(target?.href, `#${expectedPath}`);
      assert.ok(target?.destinationLabel);
    }
  });

  it('always routes non-admin jobs to the reader book page', () => {
    for (const kind of ['render', 'align', 'scan', 'prep_ai', 'package', 'extract', 'import_audio']) {
      const target = resolveJobTarget(makeJob({ kind }), {
        isAdmin: false,
        knownBookSlugs,
        knownSeriesSlugs,
      });
      assert.equal(target?.path, '/books/the-histories');
      assert.equal(target?.href, '#/books/the-histories');
    }
  });

  it('percent-encodes book slugs in path and href', () => {
    const target = resolveJobTarget(makeJob({ book_slug: 'book with spaces', kind: 'scan' }), {
      isAdmin: true,
      knownBookSlugs,
    });
    assert.equal(target?.path, '/books/book%20with%20spaces/studio');
    assert.equal(target?.href, '#/books/book%20with%20spaces/studio');
  });

  it('returns null for missing slugs or books no longer in the library', () => {
    assert.equal(
      resolveJobTarget(makeJob({ book_slug: '', kind: 'extract' }), {
        isAdmin: true,
        knownBookSlugs,
      }),
      null
    );
    assert.equal(
      resolveJobTarget(makeJob({ book_slug: 'deleted-book', kind: 'render' }), {
        isAdmin: true,
        knownBookSlugs,
      }),
      null
    );
  });

  it('routes enrich_metadata jobs by scope (series, single book, multi-book, library-wide)', () => {
    // Series metadata enrich -> series page (trims whitespace in series_slug/source_title)
    const seriesTarget = resolveJobTarget(
      makeJob({
        kind: 'enrich_metadata',
        book_slug: 'the-expanse',
        params_json: JSON.stringify({
          series_slug: ' the-expanse ',
          scope: 'missing_any',
          source_title: '  The Expanse  ',
        }),
      }),
      { isAdmin: true, knownBookSlugs, knownSeriesSlugs }
    );
    assert.equal(seriesTarget?.path, '/series/the-expanse');
    assert.equal(seriesTarget?.href, '#/series/the-expanse');

    // Deleted series -> null
    assert.equal(
      resolveJobTarget(
        makeJob({
          kind: 'enrich_metadata',
          book_slug: 'gone-series',
          params_json: JSON.stringify({ series_slug: 'gone-series', source_title: 'Gone' }),
        }),
        { isAdmin: true, knownBookSlugs, knownSeriesSlugs }
      ),
      null
    );

    // Single-book metadata enrich -> ignores empty/non-string entries in slugs
    const singleBookJob = makeJob({
      kind: 'enrich_metadata',
      book_slug: 'the-histories',
      params_json: JSON.stringify({ slugs: [' the-histories ', '', 42], source_title: '  The Histories  ' }),
    });
    assert.equal(
      resolveJobTarget(singleBookJob, { isAdmin: true, knownBookSlugs })?.path,
      '/books/the-histories/manage'
    );
    assert.equal(
      resolveJobTarget(singleBookJob, { isAdmin: false, knownBookSlugs })?.path,
      '/books/the-histories'
    );

    // Library-wide enrich stays non-clickable even if a book happens to be slugged 'library'
    assert.equal(
      resolveJobTarget(
        makeJob({
          kind: 'enrich_metadata',
          book_slug: 'library',
          params_json: JSON.stringify({ scope: 'missing_cover', source_title: 'Missing book covers' }),
        }),
        { isAdmin: true, knownBookSlugs }
      ),
      null
    );

    // Multi-book enrich stays non-clickable
    assert.equal(
      resolveJobTarget(
        makeJob({
          kind: 'enrich_metadata',
          book_slug: 'library',
          params_json: JSON.stringify({
            slugs: ['the-histories', 'galaxy-in-flames'],
            source_title: '2 selected books',
          }),
        }),
        { isAdmin: true, knownBookSlugs }
      ),
      null
    );

    // Non-admin with stripped params_json links single book and ignores 'library'
    assert.equal(
      resolveJobTarget(
        makeJob({ kind: 'enrich_metadata', book_slug: 'the-histories', params_json: '' }),
        { isAdmin: false, knownBookSlugs }
      )?.path,
      '/books/the-histories'
    );
    assert.equal(
      resolveJobTarget(
        makeJob({ kind: 'enrich_metadata', book_slug: 'library', params_json: '' }),
        { isAdmin: false, knownBookSlugs }
      ),
      null
    );
    // Malformed params_json falls back cleanly without throwing
    assert.equal(
      resolveJobTarget(
        makeJob({ kind: 'enrich_metadata', book_slug: 'the-histories', params_json: '{bad' }),
        { isAdmin: false, knownBookSlugs }
      )?.path,
      '/books/the-histories'
    );
  });

  it('follows in-session series slug renames for series metadata jobs', () => {
    const renames = new SlugRenames();
    renames.record('series', 'old-expanse', 'the-expanse');

    const target = resolveJobTarget(
      makeJob({
        kind: 'enrich_metadata',
        book_slug: 'old-expanse',
        params_json: JSON.stringify({ series_slug: 'old-expanse', source_title: 'Old Expanse' }),
      }),
      {
        isAdmin: true,
        knownBookSlugs,
        knownSeriesSlugs,
        resolveRenamedSeriesPath: (p) => renames.resolve(p, (_, s) => knownSeriesSlugs.has(s)),
      }
    );

    assert.equal(target?.path, '/series/the-expanse');
    assert.equal(target?.href, '#/series/the-expanse');
  });
});

describe('resolveJobTitle', () => {
  const booksBySlug = new Map<string, ActivityBookSummary>([
    ['the-histories', { slug: 'the-histories', title: 'The Histories', subtitle: 'Penguin Classics', series: '' }],
    ['library', { slug: 'library', title: 'The Library Book', subtitle: '', series: '' }],
  ]);
  const seriesBySlug = new Map([
    ['the-expanse', { slug: 'the-expanse', name: 'The Expanse' }],
  ]);

  it('formats live book titles, series names, and library-wide enrich titles without collisions', () => {
    assert.equal(
      resolveJobTitle(makeJob({ book_slug: 'the-histories' }), {
        booksBySlug,
        seriesBySlug,
        formatBookTitle: (b) => b.title,
      }),
      'The Histories'
    );

    assert.equal(
      resolveJobTitle(
        makeJob({
          kind: 'enrich_metadata',
          book_slug: 'the-expanse',
          params_json: JSON.stringify({ series_slug: 'the-expanse', source_title: 'Stale Name' }),
        }),
        { booksBySlug, seriesBySlug }
      ),
      'The Expanse'
    );

    // Library-wide enrich must not pick up a book whose slug happens to be 'library'
    assert.equal(
      resolveJobTitle(
        makeJob({
          kind: 'enrich_metadata',
          book_slug: 'library',
          params_json: JSON.stringify({ scope: 'missing_cover', source_title: 'Missing book covers' }),
        }),
        { booksBySlug, seriesBySlug }
      ),
      'Missing book covers'
    );

    // In-progress import falls back to source_title before book exists
    assert.equal(
      resolveJobTitle(
        makeJob({
          kind: 'extract',
          book_slug: '',
          params_json: JSON.stringify({ source_title: 'Dune' }),
        }),
        { booksBySlug, seriesBySlug }
      ),
      'Dune'
    );
  });
});

describe('findUnresolvedFailedJobs, groupFinishedJobs, and partitionActivityJobs', () => {
  it('surfaces unresolved failures and supersedes earlier failures on retry or success', () => {
    const jobs: JobRow[] = [
      // Book A: newer done job supersedes earlier failure
      makeJob({ id: 'a-done', book_slug: 'book-a', kind: 'render', status: 'done' }),
      makeJob({ id: 'a-fail', book_slug: 'book-a', kind: 'render', status: 'failed' }),
      // Book B: latest failure supersedes earlier failure of same kind+book
      makeJob({ id: 'b-fail-2', book_slug: 'book-b', kind: 'render', status: 'failed' }),
      makeJob({ id: 'b-fail-1', book_slug: 'book-b', kind: 'render', status: 'failed' }),
      // Book C: active running job supersedes earlier failure
      makeJob({ id: 'c-run', book_slug: 'book-c', kind: 'align', status: 'running', progress_pct: 40 }),
      makeJob({ id: 'c-fail', book_slug: 'book-c', kind: 'align', status: 'failed' }),
      // Book D: standalone unresolved failure even if older than many done jobs
      makeJob({ id: 'd-done-1', book_slug: 'book-d', kind: 'scan', status: 'done' }),
      makeJob({ id: 'd-done-2', book_slug: 'book-d', kind: 'scan', status: 'done' }),
      makeJob({ id: 'd-fail', book_slug: 'book-d', kind: 'render', status: 'failed' }),
    ];

    const unresolved = findUnresolvedFailedJobs(jobs);
    assert.deepEqual(
      unresolved.map((j) => j.id),
      ['b-fail-2', 'd-fail']
    );

    const partitioned = partitionActivityJobs(jobs);
    assert.deepEqual(
      partitioned.active.map((j) => j.id),
      ['c-run']
    );
    assert.deepEqual(
      partitioned.unresolvedFailed.map((j) => j.id),
      ['b-fail-2', 'd-fail']
    );
    // Unresolved failures are not duplicated in recentGroups; consecutive done runs collapse
    assert.deepEqual(
      partitioned.recentGroups.map((g) => [g.job.id, g.count]),
      [
        ['a-done', 1],
        ['a-fail', 1],
        ['b-fail-1', 1],
        ['c-fail', 1],
        ['d-done-1', 2],
      ]
    );
    // Historical superseded failures remain filterable in Recent
    assert.deepEqual(
      partitioned.recentFailedGroups.map((g) => g.job.id),
      ['a-fail', 'b-fail-1', 'c-fail']
    );
    assert.equal(partitioned.finishedCount, 8);
    assert.equal(partitioned.failedCount, 5);
  });

  it('partitionActivityJobs collapses only consecutive done jobs of matching kind and book', () => {
    const partitioned = partitionActivityJobs([
      makeJob({ id: '1', book_slug: 'b1', kind: 'render', status: 'done' }),
      makeJob({ id: '2', book_slug: 'b1', kind: 'render', status: 'done' }),
      makeJob({ id: '3', book_slug: 'b1', kind: 'scan', status: 'done' }),
      makeJob({ id: '4', book_slug: 'b1', kind: 'render', status: 'failed' }),
      makeJob({ id: '5', book_slug: 'b1', kind: 'render', status: 'failed' }),
    ]);
    assert.deepEqual(
      partitioned.recentGroups.map((g) => [g.job.id, g.count]),
      [
        ['1', 2],
        ['3', 1],
        ['4', 1],
        ['5', 1],
      ]
    );
  });
});

describe('needsCancelConfirmation and upsertJobList', () => {
  it('requires confirmation for running render/align or progressed jobs, not queued jobs', () => {
    assert.equal(needsCancelConfirmation(makeJob({ kind: 'render', status: 'running', progress_pct: 0 })), true);
    assert.equal(needsCancelConfirmation(makeJob({ kind: 'align', status: 'running', progress_pct: 0 })), true);
    assert.equal(needsCancelConfirmation(makeJob({ kind: 'scan', status: 'running', progress_pct: 35 })), true);
    assert.equal(needsCancelConfirmation(makeJob({ kind: 'scan', status: 'running', progress_pct: 0 })), false);
    assert.equal(needsCancelConfirmation(makeJob({ kind: 'render', status: 'queued', progress_pct: 0 })), false);
  });

  it('never drops running or queued jobs even when >50 jobs are queued', () => {
    let list: JobRow[] = [
      makeJob({
        id: 'run-1',
        book_slug: 'book-0',
        kind: 'align',
        status: 'running',
        created_at: '2026-12-15T10:00:00Z',
      }),
    ];
    const batch: JobRow[] = [];
    for (let i = 1; i <= 75; i++) {
      batch.push(
        makeJob({
          id: `q-${String(i).padStart(3, '0')}`,
          book_slug: `book-${i}`,
          kind: 'align',
          status: 'queued',
          created_at: `2026-12-15T10:${String(Math.floor(i / 60)).padStart(2, '0')}:${String(i % 60).padStart(2, '0')}Z`,
        })
      );
    }
    const finished: JobRow[] = [];
    for (let i = 1; i <= 60; i++) {
      finished.push(
        makeJob({
          id: `done-${String(i).padStart(3, '0')}`,
          book_slug: `old-${i}`,
          kind: 'align',
          status: 'done',
          created_at: `2026-12-14T10:${String(Math.floor(i / 60)).padStart(2, '0')}:${String(i % 60).padStart(2, '0')}Z`,
        })
      );
    }

    list = upsertJobList(list, [...batch, ...finished], 10);
    assert.equal(list.length, 1 + 75 + 10);
    assert.equal(list[0].id, 'run-1');
    assert.equal(list[1].id, 'q-001');
    assert.equal(list[75].id, 'q-075');
    // Finished rows keep the 10 newest
    assert.equal(list[76].id, 'done-060');
    assert.equal(list[85].id, 'done-051');

    // Updating a running job to done moves it into finished and promotes nothing out of active
    list = upsertJobList(list, makeJob({ id: 'run-1', book_slug: 'book-0', kind: 'align', status: 'done', created_at: '2026-12-15T10:00:00Z' }), 10);
    assert.equal(list[0].id, 'q-001');
    assert.equal(list[75].id, 'run-1');
  });
});
