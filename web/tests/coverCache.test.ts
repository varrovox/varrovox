import test from 'node:test';
import assert from 'node:assert/strict';

import {
  clearLoadedCovers,
  coverImageAttrs,
  evictLoadedCover,
  isCoverLoaded,
  markCoverLoaded,
} from '../src/lib/coverCache.ts';

test('coverCache tracks loaded cover URLs for eager synchronous remount painting', () => {
  clearLoadedCovers();
  const url = '/api/books/dune/cover?v=2026-12-10T10%3A00%3A00Z%7Ccover.jpg';

  assert.equal(isCoverLoaded(url), false);
  assert.deepEqual(coverImageAttrs(url), { loading: 'lazy', decoding: 'async' });
  assert.deepEqual(coverImageAttrs(url, 'eager'), { loading: 'eager', decoding: 'async' });

  markCoverLoaded(url);
  assert.equal(isCoverLoaded(url), true);
  assert.deepEqual(coverImageAttrs(url), { loading: 'eager', decoding: 'sync' });

  evictLoadedCover(url);
  assert.equal(isCoverLoaded(url), false);
  assert.deepEqual(coverImageAttrs(url), { loading: 'lazy', decoding: 'async' });
});

test('coverCache ignores empty and transient blob URLs', () => {
  clearLoadedCovers();
  markCoverLoaded('');
  markCoverLoaded(null);
  markCoverLoaded('blob:https://books.example.com/1234');

  assert.equal(isCoverLoaded(''), false);
  assert.equal(isCoverLoaded(null), false);
  assert.equal(isCoverLoaded('blob:https://books.example.com/1234'), false);
  assert.deepEqual(coverImageAttrs('blob:https://books.example.com/1234'), {
    loading: 'lazy',
    decoding: 'async',
  });
});
