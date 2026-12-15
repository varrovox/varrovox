import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import {
  APP_TITLE,
  formatPageTitle,
  resolveKnownEntityTitle,
  routeEntityKey,
} from '../src/lib/routeTitle.ts';
import type { AuthorSummary, BookSummary, CollectionSummary, SeriesSummary } from '../src/lib/api.ts';
import { displayBookTitle } from '../src/lib/shelf.ts';

describe('routeTitle helpers', () => {
  it('formats top-level shelf routes cleanly', () => {
    assert.equal(formatPageTitle({ name: 'shelf', tab: 'library' }), APP_TITLE);
    assert.equal(formatPageTitle({ name: 'shelf', tab: 'series' }), 'Series · Varrovox');
    assert.equal(formatPageTitle({ name: 'shelf', tab: 'authors' }), 'Authors · Varrovox');
    assert.equal(formatPageTitle({ name: 'shelf', tab: 'collections' }), 'Collections · Varrovox');
  });

  it('formats entity, reader, player, manage, and studio titles with section fallbacks', () => {
    assert.equal(formatPageTitle({ name: 'book', slug: 'unsouled' }), 'Book · Varrovox');
    assert.equal(
      formatPageTitle({ name: 'book', slug: 'unsouled' }, { entityName: 'Unsouled' }),
      'Unsouled · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'book', slug: 'unsouled', manage: true }),
      'Book settings · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'book', slug: 'unsouled', manage: true },
        { entityName: 'Unsouled' }
      ),
      'Book settings: Unsouled · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'book', slug: 'unsouled', manage: true },
        { isBookManageAudio: true }
      ),
      'Narration and audio · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'book', slug: 'unsouled', manage: true },
        { isBookManageAudio: true, entityName: 'Unsouled' }
      ),
      'Narration and audio: Unsouled · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'studio', slug: 'unsouled' }),
      'Narration studio · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'studio', slug: 'unsouled' }, { entityName: 'Unsouled' }),
      'Narration studio: Unsouled · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'read', slug: 'unsouled', file: '' }, { isAudioOnly: false }),
      'Read · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'read', slug: 'unsouled', file: '' }, { isAudioOnly: true }),
      'Listen · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'read', slug: 'unsouled', file: '' },
        { isAudioOnly: false, entityName: 'Unsouled' }
      ),
      'Unsouled · Varrovox'
    );
    assert.equal(formatPageTitle({ name: 'series', slug: 'cradle' }), 'Series · Varrovox');
    assert.equal(
      formatPageTitle({ name: 'series', slug: 'cradle' }, { entityName: 'Cradle' }),
      'Cradle · Varrovox'
    );
    assert.equal(
      formatPageTitle({ name: 'series', slug: 'cradle', manage: true }, { entityName: 'Cradle' }),
      'Organize series: Cradle · Varrovox'
    );
    assert.equal(formatPageTitle({ name: 'author', slug: 'will-wight' }), 'Author · Varrovox');
    assert.equal(
      formatPageTitle({ name: 'author', slug: 'will-wight' }, { entityName: 'Will Wight' }),
      'Will Wight · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'author', slug: 'will-wight', manage: true },
        { entityName: 'Will Wight' }
      ),
      'Edit author: Will Wight · Varrovox'
    );
    assert.equal(formatPageTitle({ name: 'collection', slug: 'favorites' }), 'Collection · Varrovox');
    assert.equal(
      formatPageTitle({ name: 'collection', slug: 'favorites' }, { entityName: 'Favorites' }),
      'Favorites · Varrovox'
    );
    assert.equal(
      formatPageTitle(
        { name: 'collection', slug: 'favorites', manage: true },
        { entityName: 'Favorites' }
      ),
      'Edit collection: Favorites · Varrovox'
    );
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
