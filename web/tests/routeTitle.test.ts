import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import {
  formatAuthPageTitle,
  formatPageTitle,
  resolveKnownEntityTitle,
  routeEntityKey,
} from '../src/lib/routeTitle.ts';
import type { AuthorSummary, BookSummary, CollectionSummary, SeriesSummary } from '../src/lib/api.ts';
import { displayBookTitle } from '../src/lib/format.ts';

describe('routeTitle helpers', () => {
  it('formats page titles cleanly without empty prefixes and distinguishes views from manage/audio subroutes', () => {
    // Home shelf renders bare app title without separator; other tabs include section prefix
    const home = formatPageTitle({ name: 'shelf', tab: 'library' });
    assert.equal(home, 'Varrovox');
    assert.notEqual(formatPageTitle({ name: 'shelf', tab: 'series' }), home);

    // Entity routes include entity name when known and fall back cleanly when missing
    const unnamedBook = formatPageTitle({ name: 'book', slug: 'unsouled' });
    const namedBook = formatPageTitle({ name: 'book', slug: 'unsouled' }, { entityName: 'Unsouled' });
    assert.ok(namedBook.includes('Unsouled') && namedBook.includes(home));
    assert.ok(!unnamedBook.startsWith('·') && unnamedBook.includes(home));

    // Manage, audio-manage, and studio subroutes stay distinct from the reader view and from each other
    const manageBook = formatPageTitle({ name: 'book', slug: 'unsouled', manage: true }, { entityName: 'Unsouled' });
    const manageAudio = formatPageTitle(
      { name: 'book', slug: 'unsouled', manage: true },
      { isBookManageAudio: true, entityName: 'Unsouled' }
    );
    const studio = formatPageTitle({ name: 'studio', slug: 'unsouled' }, { entityName: 'Unsouled' });
    assert.equal(new Set([namedBook, manageBook, manageAudio, studio]).size, 4);
    for (const t of [manageBook, manageAudio, studio]) {
      assert.ok(t.includes('Unsouled') && t.includes(home));
    }

    // Unnamed read route distinguishes audio-only vs text; named read route uses entity name
    assert.notEqual(
      formatPageTitle({ name: 'read', slug: 'unsouled', file: '' }, { isAudioOnly: false }),
      formatPageTitle({ name: 'read', slug: 'unsouled', file: '' }, { isAudioOnly: true })
    );
    assert.equal(
      formatPageTitle({ name: 'read', slug: 'unsouled', file: '' }, { isAudioOnly: false, entityName: 'Unsouled' }),
      namedBook
    );

    // Admin routes have clear distinct page titles
    assert.equal(formatPageTitle({ name: 'admin', tab: 'overview' }), 'Admin · Varrovox');
    assert.equal(formatPageTitle({ name: 'admin', tab: 'people' }), 'Admin: People · Varrovox');
    assert.equal(formatPageTitle({ name: 'admin', tab: 'libraries' }), 'Admin: Libraries · Varrovox');
    assert.equal(formatPageTitle({ name: 'admin', tab: 'organize' }), 'Admin: Organize · Varrovox');
    assert.equal(formatPageTitle({ name: 'admin', tab: 'jobs' }), 'Admin: Jobs · Varrovox');
    assert.equal(formatPageTitle({ name: 'admin', tab: 'system' }), 'Admin: System · Varrovox');
    assert.equal(formatPageTitle({ name: 'invite', token: 'vvi_123' }), 'Accept invitation · Varrovox');

    // Auth gate titles
    assert.equal(formatAuthPageTitle('loading'), 'Varrovox');
    assert.equal(formatAuthPageTitle('setup'), 'Set up · Varrovox');
    assert.equal(formatAuthPageTitle('login'), 'Sign in · Varrovox');
    assert.equal(formatAuthPageTitle('recovery'), 'Account recovery · Varrovox');
    assert.equal(formatAuthPageTitle('invite', 'invite'), 'Accept invitation · Varrovox');
    assert.equal(formatAuthPageTitle('invite', 'reset'), 'Reset password · Varrovox');
  });

  it('resolves entity titles preferring loaded detail over summary lists and splitting subtitles', () => {
    const books = [
      {
        slug: 'putting',
        title: 'Putting: Putting Out of Your Mind',
        subtitle: '',
        series: '',
      } as BookSummary,
    ];
    const seriesList = [{ slug: 'cradle', name: 'Cradle' } as SeriesSummary];
    const authorsList = [{ slug: 'will-wight', name: 'Will Wight' } as AuthorSummary];
    const collectionsList = [{ slug: 'golf', name: 'Golf Classics' } as CollectionSummary];

    assert.equal(routeEntityKey({ name: 'shelf', tab: 'library' }), '');
    assert.equal(routeEntityKey({ name: 'book', slug: 'putting' }), 'book:putting');
    assert.equal(routeEntityKey({ name: 'studio', slug: 'putting' }), 'book:putting');

    assert.equal(
      resolveKnownEntityTitle(
        { name: 'book', slug: 'putting' },
        {
          books,
          formatBookTitle: (b) => displayBookTitle(b.title, b.subtitle, b.series),
        }
      ),
      'Putting'
    );
    assert.equal(
      resolveKnownEntityTitle(
        { name: 'book', slug: 'putting' },
        { books, loadedEntity: { key: 'book:putting', name: 'Putting Out of Your Mind' } }
      ),
      'Putting Out of Your Mind'
    );
    // Stale loadedEntity from another route is ignored
    assert.equal(
      resolveKnownEntityTitle(
        { name: 'series', slug: 'cradle' },
        {
          seriesList,
          loadedEntity: { key: 'book:putting', name: 'Putting Out of Your Mind' },
        }
      ),
      'Cradle'
    );
    assert.equal(
      resolveKnownEntityTitle({ name: 'author', slug: 'will-wight' }, { authorsList }),
      'Will Wight'
    );
    assert.equal(
      resolveKnownEntityTitle({ name: 'collection', slug: 'golf' }, { collectionsList }),
      'Golf Classics'
    );
  });
});
