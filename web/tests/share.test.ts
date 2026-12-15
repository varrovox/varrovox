import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildBookSharePayload,
  buildEntitySharePayload,
  buildShareUrl,
  buildShelfSharePayload,
  preferNativeShare,
  sanitizeShareShelfPath,
  shareActionIcon,
  shareActionLabel,
  shareLink,
} from '../src/lib/share.ts';

const LOC = { origin: 'https://books.example.com', pathname: '/' };

test('buildShareUrl normalizes hash paths cleanly', () => {
  assert.equal(buildShareUrl('/', LOC), 'https://books.example.com/#/');
  assert.equal(buildShareUrl('#/books/unsouled/', LOC), 'https://books.example.com/#/books/unsouled');
  assert.equal(
    buildShareUrl('/?q=dune&format=synced', LOC),
    'https://books.example.com/#/?q=dune&format=synced'
  );
  assert.equal(
    buildShareUrl('/series/?q=cradle&sort=count', LOC),
    'https://books.example.com/#/series?q=cradle&sort=count'
  );
});

test('sanitizeShareShelfPath drops device-local offline=1 when paired with other filters but keeps it when alone', () => {
  assert.deepEqual(sanitizeShareShelfPath('/?q=dune&offline=1&tag=sci-fi'), {
    path: '/?q=dune&tag=sci-fi',
    strippedOffline: true,
  });
  assert.deepEqual(sanitizeShareShelfPath('/?offline=1'), {
    path: '/?offline=1',
    strippedOffline: false,
  });
  assert.deepEqual(sanitizeShareShelfPath('/?format=synced&tag=fantasy'), {
    path: '/?format=synced&tag=fantasy',
    strippedOffline: false,
  });
  assert.deepEqual(sanitizeShareShelfPath('/series?q=cradle'), {
    path: '/series?q=cradle',
    strippedOffline: false,
  });
});

test('buildBookSharePayload builds clean book and chapter share payloads', () => {
  assert.deepEqual(
    buildBookSharePayload({ slug: 'unsouled', title: 'Unsouled', author: 'Will Wight' }, LOC),
    {
      title: 'Unsouled by Will Wight · Varrovox',
      url: 'https://books.example.com/#/books/unsouled',
    }
  );

  assert.deepEqual(
    buildBookSharePayload({ slug: 'my book', title: 'My Book' }, LOC),
    {
      title: 'My Book · Varrovox',
      url: 'https://books.example.com/#/books/my%20book',
    }
  );

  assert.deepEqual(
    buildBookSharePayload(
      {
        slug: 'unsouled',
        title: 'Unsouled',
        author: 'Will Wight',
        chapterFile: '04-ch4.md',
        chapterTitle: 'Chapter 4',
      },
      LOC
    ),
    {
      title: 'Unsouled — Chapter 4 · Varrovox',
      url: 'https://books.example.com/#/books/unsouled/listen/04-ch4.md',
    }
  );
});

test('buildEntitySharePayload and buildShelfSharePayload format descriptive titles and URLs', () => {
  assert.deepEqual(
    buildEntitySharePayload('series', { slug: 'cradle', name: 'Cradle' }, LOC),
    {
      title: 'Cradle · Varrovox',
      url: 'https://books.example.com/#/series/cradle',
    }
  );
  assert.deepEqual(
    buildEntitySharePayload('authors', { slug: 'will-wight', name: 'Will Wight' }, LOC),
    {
      title: 'Will Wight · Varrovox',
      url: 'https://books.example.com/#/authors/will-wight',
    }
  );
  assert.deepEqual(
    buildEntitySharePayload('collections', { slug: 'warhammer-40000', name: 'Warhammer 40,000' }, LOC),
    {
      title: 'Warhammer 40,000 · Varrovox',
      url: 'https://books.example.com/#/collections/warhammer-40000',
    }
  );

  // Library filtered share strips offline=1 and omits 'Saved offline' from title
  assert.deepEqual(
    buildShelfSharePayload(
      {
        path: '/?q=dune&format=synced&offline=1&tag=sci-fi',
        query: 'dune',
        filterLabels: ['Synced', 'Saved offline', 'sci-fi'],
      },
      LOC
    ),
    {
      title: 'dune · Synced · sci-fi · Varrovox',
      url: 'https://books.example.com/#/?q=dune&format=synced&tag=sci-fi',
    }
  );

  // Offline-only keeps Saved offline in URL and title
  assert.deepEqual(
    buildShelfSharePayload(
      {
        path: '/?offline=1',
        query: '',
        filterLabels: ['Saved offline'],
      },
      LOC
    ),
    {
      title: 'Saved offline · Varrovox',
      url: 'https://books.example.com/#/?offline=1',
    }
  );

  // Secondary tab share title
  assert.deepEqual(
    buildShelfSharePayload(
      {
        path: '/series?q=cradle&sort=count',
        query: 'cradle',
        tabLabel: 'Series',
      },
      LOC
    ),
    {
      title: 'Series: cradle · Varrovox',
      url: 'https://books.example.com/#/series?q=cradle&sort=count',
    }
  );
});

test('preferNativeShare selects native share only on coarse-pointer devices with navigator.share', () => {
  const withShare = { share: async () => {} };
  const coarse = (q: string) => ({ matches: q === '(pointer: coarse)' });
  const fine = () => ({ matches: false });

  assert.equal(preferNativeShare({ navigator: withShare, matchMedia: coarse }), true);
  assert.equal(preferNativeShare({ navigator: withShare, matchMedia: fine }), false);
  assert.equal(preferNativeShare({ navigator: {}, matchMedia: coarse }), false);

  assert.equal(shareActionLabel(true), 'Share');
  assert.equal(shareActionLabel(false), 'Copy link');
  assert.equal(shareActionIcon(true), 'share');
  assert.equal(shareActionIcon(false), 'copy');
});

test('shareLink handles native share, user cancel, clipboard copy, legacy fallback, and errors', async () => {
  const payload = { title: 'Unsouled · Varrovox', url: 'https://books.example.com/#/books/unsouled' };

  // 1. Touch native share succeeds
  let sharedArgs: any = null;
  const resNative = await shareLink(payload, {
    preferNative: true,
    env: {
      navigator: {
        share: async (data) => {
          sharedArgs = data;
        },
      },
    },
  });
  assert.deepEqual(resNative, { outcome: 'shared' });
  assert.deepEqual(sharedArgs, payload);

  // 2. Native share cancel (AbortError) returns cancelled without copying
  let copiedOnCancel = false;
  const resCancel = await shareLink(payload, {
    preferNative: true,
    env: {
      navigator: {
        share: async () => {
          const err = new Error('cancelled');
          err.name = 'AbortError';
          throw err;
        },
        clipboard: {
          writeText: async () => {
            copiedOnCancel = true;
          },
        },
      },
    },
  });
  assert.deepEqual(resCancel, { outcome: 'cancelled' });
  assert.equal(copiedOnCancel, false);

  // 3. Unexpected native share error falls back cleanly to clipboard copy
  let copiedFallback = '';
  const resFallback = await shareLink(payload, {
    preferNative: true,
    env: {
      navigator: {
        share: async () => {
          throw new Error('NotAllowedError');
        },
        clipboard: {
          writeText: async (text) => {
            copiedFallback = text;
          },
        },
      },
    },
  });
  assert.deepEqual(resFallback, { outcome: 'copied' });
  assert.equal(copiedFallback, payload.url);

  // 4. Desktop one-click copy writes directly to clipboard even when navigator.share exists
  let desktopShareCalled = false;
  let desktopCopied = '';
  const resDesktop = await shareLink(payload, {
    preferNative: false,
    env: {
      navigator: {
        share: async () => {
          desktopShareCalled = true;
        },
        clipboard: {
          writeText: async (text) => {
            desktopCopied = text;
          },
        },
      },
    },
  });
  assert.deepEqual(resDesktop, { outcome: 'copied' });
  assert.equal(desktopShareCalled, false);
  assert.equal(desktopCopied, payload.url);

  // 5. Missing navigator.clipboard (e.g. non-HTTPS LAN) falls back to execCopy
  let legacyCopied = '';
  const resLegacy = await shareLink(payload, {
    preferNative: false,
    env: {
      navigator: {},
      execCopy: (text) => {
        legacyCopied = text;
        return true;
      },
    },
  });
  assert.deepEqual(resLegacy, { outcome: 'copied' });
  assert.equal(legacyCopied, payload.url);

  // 6. All mechanisms failing returns error
  const resErr = await shareLink(payload, {
    preferNative: false,
    env: {
      navigator: {
        clipboard: {
          writeText: async () => {
            throw new Error('denied');
          },
        },
      },
      execCopy: () => false,
    },
  });
  assert.equal(resErr.outcome, 'error');
  assert.ok(resErr.error);
});
