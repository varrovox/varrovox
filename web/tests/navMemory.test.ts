import test from 'node:test';
import assert from 'node:assert/strict';

import {
  BoundedCache,
  NAV_STATE_KEY,
  NavMemory,
  bookBackLabelForPath,
  detailBackLabelForPath,
  evictAllDetailCache,
  evictDetailCacheForBook,
  navPathname,
  normalizeNavPath,
  readNavStamp,
  resolveAudioReturnTarget,
  resolveStudioReturnTarget,
} from '../src/lib/navMemory.ts';

test('normalizeNavPath, readNavStamp, and back label helpers handle all routes', () => {
  assert.equal(normalizeNavPath(''), '/');
  assert.equal(normalizeNavPath('#/'), '/');
  assert.equal(normalizeNavPath('#/?'), '/');
  assert.equal(normalizeNavPath('#?q=dune'), '/?q=dune');
  assert.equal(normalizeNavPath('#/?q=dune&format=synced'), '/?q=dune&format=synced');
  assert.equal(normalizeNavPath('#/?q=a/b/'), '/?q=a/b/');
  assert.equal(normalizeNavPath('#/series/?q=cradle'), '/series?q=cradle');
  assert.equal(normalizeNavPath('#/books/foo/'), '/books/foo');
  assert.equal(normalizeNavPath('series/cradle'), '/series/cradle');

  assert.equal(navPathname('#/?q=dune'), '/');
  assert.equal(navPathname('#/series/?q=cradle&sort=count'), '/series');
  assert.equal(navPathname('#/books/foo/?ref=1'), '/books/foo');

  assert.equal(readNavStamp(null), null);
  assert.equal(readNavStamp({}), null);
  assert.equal(readNavStamp({ [NAV_STATE_KEY]: 0 }), null);
  assert.equal(readNavStamp({ [NAV_STATE_KEY]: 1.5 }), null);
  assert.equal(readNavStamp({ [NAV_STATE_KEY]: 4 }), 4);

  assert.equal(bookBackLabelForPath('/'), 'Library');
  assert.equal(bookBackLabelForPath('/?q=dune&format=synced'), 'Library');
  assert.equal(bookBackLabelForPath(''), 'Library');
  assert.equal(bookBackLabelForPath('/series/cradle'), 'Series');
  assert.equal(bookBackLabelForPath('/series'), 'Series');
  assert.equal(bookBackLabelForPath('/series?q=cradle'), 'Series');
  assert.equal(bookBackLabelForPath('/authors/will-wight'), 'Author');
  assert.equal(bookBackLabelForPath('/authors?q=wight'), 'Author');
  assert.equal(bookBackLabelForPath('/collections/world-of-reading'), 'Collection');
  assert.equal(bookBackLabelForPath('/collections?q=40k'), 'Collection');

  assert.equal(detailBackLabelForPath('/collections/world', 'Series'), 'Collection');
  assert.equal(detailBackLabelForPath('/collections?q=40k', 'Collections'), 'Collections');
  assert.equal(detailBackLabelForPath('/series', 'Series'), 'Series');
  assert.equal(detailBackLabelForPath('/series?q=cradle', 'Series'), 'Series');
  assert.equal(detailBackLabelForPath('/authors', 'Authors'), 'Authors');
  assert.equal(detailBackLabelForPath('/authors?q=plutarch', 'Authors'), 'Authors');
  assert.equal(detailBackLabelForPath('/authors/plutarch', 'Series'), 'Author');
  assert.equal(detailBackLabelForPath('/books/putting', 'Authors'), 'Book');
  assert.equal(detailBackLabelForPath('/', 'Series'), 'Library');
  assert.equal(detailBackLabelForPath('/?q=cradle', 'Series'), 'Library');
});

test('C1 replay 1: reload on B then browser Back to S resets mirror so S never calls history.back() into external page', () => {
  // Real browser history before reload: [other.example, /series/S (stamp 1), /books/B (stamp 2)]
  // Page reloads on /books/B with initialStamp = 2.
  const nav = new NavMemory('/books/B', { initialStamp: 2 });
  assert.equal(nav.initialNeedsStamp, false);
  assert.equal(nav.currentPos(), 2);
  assert.equal(nav.canGoBackTo('/series/S'), false);
  assert.equal(nav.resolveBookReturnPath(), '/');

  // Browser Back lands on /series/S (stamp 1 < 2, below everything the mirror recorded)
  const arrival = nav.recordArrival('/series/S', 1);
  assert.deepEqual(arrival, {
    kind: 'history',
    direction: 'back',
    pos: 1,
    path: '/series/S',
    needsStamp: false,
  });

  // Mirror restarted from S: it must NOT think B is behind S, and canGoBackTo must be false!
  assert.deepEqual(nav.snapshot(), {
    entries: [{ pos: 1, path: '/series/S' }],
    index: 0,
    nextPos: 3, // stays strictly above previously seen stamp 2
  });
  assert.equal(nav.previousEntry(), null);
  assert.equal(nav.canGoBackTo('/books/B'), false);
  assert.equal(nav.canGoBackTo('/series'), false);
  assert.equal(nav.resolveDetailReturnPath('/series'), '/series');

  // Tapping on-screen "← Series" navigates forward with a unique higher stamp (3 > 1)
  const pushed = nav.recordPush('/series');
  assert.deepEqual(pushed, { kind: 'push', pos: 3, path: '/series' });
  assert.equal(nav.canGoBackTo('/series/S'), true);
});

test('C1 replay 2: duplicate paths [/, /series, /] then Back, Back, Forward, Forward track by stamp and preserve independent scroll', () => {
  const nav = new NavMemory('/', { initialStamp: null });
  assert.equal(nav.initialNeedsStamp, true);
  assert.equal(nav.currentPos(), 1);
  nav.saveScroll(1, 277);

  const p2 = nav.recordPush('/series');
  assert.deepEqual(p2, { kind: 'push', pos: 2, path: '/series' });
  nav.saveScroll(2, 410);

  const p3 = nav.recordPush('/');
  assert.deepEqual(p3, { kind: 'push', pos: 3, path: '/' });
  nav.saveScroll(3, 95);

  // Back -> /series (stamp 2)
  assert.deepEqual(nav.recordArrival('/series', 2), {
    kind: 'history',
    direction: 'back',
    pos: 2,
    path: '/series',
    needsStamp: false,
  });
  assert.equal(nav.snapshot().index, 1);
  assert.equal(nav.getScroll(2), 410);

  // Back -> / (stamp 1)
  assert.deepEqual(nav.recordArrival('/', 1), {
    kind: 'history',
    direction: 'back',
    pos: 1,
    path: '/',
    needsStamp: false,
  });
  assert.equal(nav.snapshot().index, 0);
  assert.equal(nav.getScroll(1), 277);

  // Forward -> /series (stamp 2)
  assert.deepEqual(nav.recordArrival('/series', 2), {
    kind: 'history',
    direction: 'forward',
    pos: 2,
    path: '/series',
    needsStamp: false,
  });
  assert.equal(nav.snapshot().index, 1);
  assert.equal(nav.getScroll(2), 410);

  // Forward -> / (stamp 3) — NOT stuck at index 0 and NOT treated as a push!
  assert.deepEqual(nav.recordArrival('/', 3), {
    kind: 'history',
    direction: 'forward',
    pos: 3,
    path: '/',
    needsStamp: false,
  });
  assert.equal(nav.snapshot().index, 2);
  assert.equal(nav.getScroll(3), 95);
  assert.equal(nav.canGoBackTo('/series'), true);
});

test('NavMemory handles multi-level chains, replaceCurrent, unstamped manual hash edits, and same-stamp backStack pops', () => {
  const nav = new NavMemory('/collections/world');
  const sPos = nav.recordPush('/series/golf').pos;
  const bPos = nav.recordPush('/books/putting').pos;
  assert.equal(nav.canGoBackTo('/series/golf'), true);
  assert.equal(nav.resolveBookReturnPath(), '/series/golf');

  // Book -> Player -> one-shot chapter URL normalization preserves stamp
  const pPos = nav.recordPush('/books/putting/listen/04-ch.md').pos;
  nav.replaceCurrent('/books/putting/listen');
  assert.equal(nav.currentPos(), pPos);
  assert.equal(nav.canGoBackTo('/books/putting'), true);

  // Sheet pop shares the same stamp -> kind 'same', index unchanged
  assert.deepEqual(nav.recordArrival('/books/putting/listen', pPos), {
    kind: 'same',
    direction: 'none',
    pos: pPos,
    path: '/books/putting/listen',
    needsStamp: false,
  });

  // Back to Book -> still knows its return path is Series
  assert.equal(nav.recordArrival('/books/putting', bPos).kind, 'history');
  assert.equal(nav.resolveBookReturnPath(), '/series/golf');
  assert.equal(nav.canGoBackTo('/series/golf'), true);

  // Back to Series -> previous is Collection
  assert.equal(nav.recordArrival('/series/golf', sPos).kind, 'history');
  assert.equal(nav.canGoBackTo('/collections/world'), true);
  assert.equal(nav.resolveDetailReturnPath('/series'), '/collections/world');

  // Unstamped arrival (manual hash edit) pushes a new stamped entry and truncates forward entries
  const manual = nav.recordArrival('/authors/plutarch', null);
  assert.equal(manual.kind, 'push');
  assert.equal(manual.direction, 'push');
  assert.equal(manual.needsStamp, true);
  assert.equal(manual.pos > pPos, true);
  assert.equal(nav.canGoBackTo('/series/golf'), true);
});

test('NavMemory scroll/view-state LRU caps and C5 detail cache eviction by book slug', () => {
  const nav = new NavMemory('/', { maxScrollEntries: 2, maxViewStateEntries: 2 });
  nav.saveScroll(1, 263);
  nav.saveScroll(2, 741);
  assert.equal(nav.getScroll(1), 263); // refreshes 1
  nav.saveScroll(3, 120); // evicts 2
  assert.equal(nav.getScroll(2), 0);
  assert.equal(nav.getScroll(1), 263);
  assert.equal(nav.getScroll(3), 120);

  nav.saveViewState(1, { sortBy: 'year', descExpanded: true });
  assert.deepEqual(nav.getViewState(1), { sortBy: 'year', descExpanded: true });
  nav.clearViewState(1);
  assert.equal(nav.getViewState(1), undefined);

  // C5: Evict only detail cache entries referencing a book; leave unrelated ones intact
  const cache = new BoundedCache<string, unknown>(24);
  cache.set('series:golf', {
    series: { slug: 'golf', next_book_slug: 'putting', member_book_slugs: ['putting', 'chipping'] },
    books: [{ book: { slug: 'putting' } }],
  });
  cache.set('series:other', {
    series: { slug: 'other', next_book_slug: 'dune', member_book_slugs: ['dune'] },
    books: [{ book: { slug: 'dune' } }],
  });
  cache.set('author:bob', {
    author: { slug: 'bob', member_book_slugs: ['putting'] },
    all_books: [{ slug: 'putting' }],
    standalone_books: [],
    series: [],
  });
  cache.set('collection:world', {
    collection: { slug: 'world', member_book_slugs: [] },
    series: [{ slug: 'golf', member_book_slugs: ['putting'] }],
    books: [],
  });

  const removed = evictDetailCacheForBook('putting', cache);
  assert.equal(removed, 3);
  assert.equal(cache.get('series:golf'), undefined);
  assert.equal(cache.get('author:bob'), undefined);
  assert.equal(cache.get('collection:world'), undefined);
  assert.notEqual(cache.get('series:other'), undefined);

  evictAllDetailCache(cache);
  assert.equal(cache.size, 0);
});

test('NavMemory defaults to maxHistory 40 so oldest retained entry has no phantom below it (0.5)', () => {
  const nav = new NavMemory('/');
  for (let i = 1; i <= 55; i++) {
    nav.recordPush(`/books/b-${i}`);
  }
  // Oldest retained entry is pos 17 (/books/b-16), current is pos 56 (/books/b-55): 40 entries total.
  assert.equal(nav.currentPos(), 56);
  // Step back 39 times to reach the oldest entry retained by the mirror.
  for (let pos = 55; pos >= 17; pos--) {
    const out = nav.recordArrival(`/books/b-${pos - 1}`, pos);
    assert.equal(out.kind, 'history');
    assert.equal(out.direction, 'back');
  }
  assert.equal(nav.currentPos(), 17);
  assert.equal(nav.previousPath(), null);
  assert.equal(nav.canGoBackTo('/books/b-15'), false);
});

test('resolveAudioReturnTarget and resolveStudioReturnTarget keep context-aware Back links', () => {
  // Narration and audio
  assert.deepEqual(resolveAudioReturnTarget('/books/unsouled', 'unsouled'), {
    path: '/books/unsouled',
    label: 'Book',
  });
  assert.deepEqual(resolveAudioReturnTarget('/books/unsouled/studio', 'unsouled'), {
    path: '/books/unsouled/studio',
    label: 'Narration studio',
  });
  assert.deepEqual(resolveAudioReturnTarget('/books/unsouled/manage', 'unsouled'), {
    path: '/books/unsouled/manage',
    label: 'Book settings',
  });
  assert.deepEqual(resolveAudioReturnTarget('/books/other-book', 'unsouled'), {
    path: '/books/unsouled/manage',
    label: 'Book settings',
  });
  assert.deepEqual(resolveAudioReturnTarget(null, 'unsouled'), {
    path: '/books/unsouled/manage',
    label: 'Book settings',
  });
  // Encoded slug matching
  assert.deepEqual(resolveAudioReturnTarget('/books/a%20b/studio', 'a b'), {
    path: '/books/a%20b/studio',
    label: 'Narration studio',
  });

  // Narration studio
  assert.deepEqual(resolveStudioReturnTarget('/books/unsouled', 'unsouled'), {
    path: '/books/unsouled',
    label: 'Book',
  });
  assert.deepEqual(resolveStudioReturnTarget('/books/unsouled/manage', 'unsouled'), {
    path: '/books/unsouled/manage',
    label: 'Book settings',
  });
  assert.deepEqual(resolveStudioReturnTarget('/books/unsouled/manage/audio', 'unsouled'), {
    path: '/books/unsouled/manage/audio',
    label: 'Narration and audio',
  });
  assert.deepEqual(resolveStudioReturnTarget('/', 'unsouled'), {
    path: '/books/unsouled/manage/audio',
    label: 'Narration and audio',
  });
  assert.deepEqual(resolveStudioReturnTarget(undefined, 'a b'), {
    path: '/books/a%20b/manage/audio',
    label: 'Narration and audio',
  });
});

test('NavMemory preserves shelf query strings as book and detail return targets', () => {
  const nav = new NavMemory('/?q=dune&format=synced');
  nav.recordPush('/books/dune');
  assert.equal(nav.resolveBookReturnPath(), '/?q=dune&format=synced');
  assert.equal(nav.canGoBackTo('/?q=dune&format=synced'), true);
  assert.equal(bookBackLabelForPath(nav.resolveBookReturnPath()), 'Library');

  // Book -> another book still remembers the searched library as its return path
  nav.recordPush('/books/dune-messiah');
  assert.equal(nav.resolveBookReturnPath(), '/?q=dune&format=synced');
  assert.equal(nav.canGoBackTo('/?q=dune&format=synced'), false);

  // Opening a series from a searched Series tab preserves its query string too
  const seriesNav = new NavMemory('/series?q=cradle&sort=count');
  seriesNav.recordPush('/series/cradle');
  assert.equal(seriesNav.resolveDetailReturnPath('/series'), '/series?q=cradle&sort=count');
  assert.equal(seriesNav.canGoBackTo('/series?q=cradle&sort=count'), true);
  assert.equal(detailBackLabelForPath(seriesNav.resolveDetailReturnPath('/series'), 'Series'), 'Series');
});
