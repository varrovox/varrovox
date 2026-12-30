import test from 'node:test';
import assert from 'node:assert/strict';

import {
  coverImageAttrs,
  evictLoadedCover,
  markCoverLoaded,
} from '../src/lib/coverCache.ts';

test('coverCache tracks loaded cover URLs for eager synchronous remount painting', () => {
  const url = '/api/books/dune/cover?v=2026-12-10T10%3A00%3A00Z%7Ccover.jpg';

  assert.deepEqual(coverImageAttrs(url), { loading: 'lazy', decoding: 'async' });
  assert.deepEqual(coverImageAttrs(url, 'eager'), { loading: 'eager', decoding: 'async' });

  markCoverLoaded(url);
  assert.deepEqual(coverImageAttrs(url), { loading: 'eager', decoding: 'sync' });

  evictLoadedCover(url);
  assert.deepEqual(coverImageAttrs(url), { loading: 'lazy', decoding: 'async' });
});

test('coverCache ignores empty and transient blob URLs', () => {
  markCoverLoaded('');
  markCoverLoaded(null);
  markCoverLoaded('blob:https://books.example.com/1234');

  assert.deepEqual(coverImageAttrs(''), { loading: 'lazy', decoding: 'async' });
  assert.deepEqual(coverImageAttrs(null), { loading: 'lazy', decoding: 'async' });
  assert.deepEqual(coverImageAttrs('blob:https://books.example.com/1234'), {
    loading: 'lazy',
    decoding: 'async',
  });
});
