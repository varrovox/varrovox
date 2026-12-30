import test from 'node:test';
import assert from 'node:assert/strict';

import { createBackStack } from '../src/lib/backStack.ts';
import { NAV_STATE_KEY, normalizeNavPath, readNavStamp } from '../src/lib/navMemory.ts';
import {
  configureRouteUrlSync,
  createRouteUrlSync,
  extractHashQuery,
  flushPendingRouteUrlSync,
  formatListPath,
  formatShelfPath,
  parseListQuery,
  parseShelfFiltersFromQuery,
  resyncActiveRouteUrl,
  type RouteUrlSync,
} from '../src/lib/shelfUrl.ts';
import type { ShelfFilters } from '../src/lib/shelf.ts';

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

interface FakeHistoryEntry {
  state: any;
  url: string;
}

function installFakeBrowser(initialUrl = 'http://localhost/', initialState: any = { [NAV_STATE_KEY]: 1 }) {
  const entries: FakeHistoryEntry[] = [{ state: structuredClone(initialState), url: initialUrl }];
  let index = 0;
  let replaceCount = 0;
  const listeners = new Map<string, Set<() => void>>();

  let nowMs = 0;
  let nextTimerId = 1;
  const timers = new Map<number, { dueAt: number; fn: () => void }>();

  const fakeSetTimeout = (fn: () => void, ms: number): ReturnType<typeof setTimeout> => {
    const id = nextTimerId++;
    timers.set(id, { dueAt: nowMs + Math.max(0, ms), fn });
    return id as unknown as ReturnType<typeof setTimeout>;
  };

  const fakeClearTimeout = (id: ReturnType<typeof setTimeout>) => {
    timers.delete(id as unknown as number);
  };

  const advanceTime = (ms: number) => {
    nowMs += ms;
    while (true) {
      let dueId: number | null = null;
      let dueAt = Infinity;
      for (const [id, entry] of timers.entries()) {
        if (entry.dueAt <= nowMs && entry.dueAt < dueAt) {
          dueAt = entry.dueAt;
          dueId = id;
        }
      }
      if (dueId === null) break;
      const entry = timers.get(dueId)!;
      timers.delete(dueId);
      entry.fn();
    }
  };

  const parseUrl = (raw: string) => {
    const u = new URL(raw, 'http://localhost/');
    return { href: u.href, pathname: u.pathname, search: u.search, hash: u.hash };
  };

  let curLoc = parseUrl(initialUrl);

  const syncLocation = (raw: string) => {
    curLoc = parseUrl(raw);
  };

  const emit = (type: string) => {
    for (const fn of [...(listeners.get(type) || [])]) {
      fn();
    }
  };

  const fakeWindow: any = {
    location: {
      get href() {
        return curLoc.href;
      },
      set href(v: string) {
        syncLocation(v);
      },
      get pathname() {
        return curLoc.pathname;
      },
      get search() {
        return curLoc.search;
      },
      get hash() {
        return curLoc.hash;
      },
    },
    history: {
      get state() {
        return entries[index]?.state ?? null;
      },
      get length() {
        return entries.length;
      },
      pushState(state: any, _title: string, url?: string) {
        entries.splice(index + 1);
        const nextUrl = url ? parseUrl(url).href : curLoc.href;
        entries.push({ state: state === undefined ? null : structuredClone(state), url: nextUrl });
        index = entries.length - 1;
        syncLocation(nextUrl);
      },
      replaceState(state: any, _title: string, url?: string) {
        replaceCount++;
        const nextUrl = url ? parseUrl(url).href : curLoc.href;
        entries[index] = { state: state === undefined ? null : structuredClone(state), url: nextUrl };
        syncLocation(nextUrl);
      },
      back() {
        if (index <= 0) return;
        index--;
        syncLocation(entries[index].url);
        emit('popstate');
      },
    },
    addEventListener(type: string, fn: () => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: () => void) {
      listeners.get(type)?.delete(fn);
    },
  };

  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = fakeWindow;

  const backStack = createBackStack();
  backStack.init();
  fakeWindow.addEventListener('popstate', () => {
    resyncActiveRouteUrl();
  });
  configureRouteUrlSync({
    isBackLayerOrphaned: backStack.isCurrentBackLayerOrphaned,
    readNavStamp,
    normalizePath: normalizeNavPath,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
  });

  const syncs: RouteUrlSync[] = [];

  return {
    backStack,
    get index() {
      return index;
    },
    get hash() {
      return fakeWindow.location.hash;
    },
    get href() {
      return fakeWindow.location.href;
    },
    get state() {
      return fakeWindow.history.state;
    },
    get replaceCount() {
      return replaceCount;
    },
    entry(i: number) {
      return entries[i];
    },
    createSync(opts: Parameters<typeof createRouteUrlSync>[0]) {
      const s = createRouteUrlSync(opts);
      syncs.push(s);
      return s;
    },
    advanceTime,
    pressBack() {
      fakeWindow.history.back();
    },
    emit(type: string) {
      emit(type);
    },
    navigate(hashUrl: string, stamp: number) {
      fakeWindow.history.pushState({ [NAV_STATE_KEY]: stamp }, '', `http://localhost/${hashUrl}`);
    },
    restore() {
      for (const s of syncs) s.destroy();
      syncs.length = 0;
      backStack.destroy();
      configureRouteUrlSync({
        isBackLayerOrphaned: () => false,
        readNavStamp,
        normalizePath: normalizeNavPath,
        setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
        clearTimeout: (id) => globalThis.clearTimeout(id),
      });
      if (prevWindow === undefined) delete (globalThis as any).window;
      else (globalThis as any).window = prevWindow;
    },
  };
}

test('extractHashQuery extracts raw query strings from hashes and paths', () => {
  assert.equal(extractHashQuery(''), '');
  assert.equal(extractHashQuery('#/'), '');
  assert.equal(extractHashQuery('#/books/dune'), '');
  assert.equal(extractHashQuery('#/?q=dune&format=synced'), 'q=dune&format=synced');
  assert.equal(extractHashQuery('#?q=dune'), 'q=dune');
  assert.equal(extractHashQuery('/series?q=cradle&sort=count'), 'q=cradle&sort=count');
});

test('parseShelfFiltersFromQuery and formatShelfPath round-trip all library filters and omit defaults', () => {
  assert.deepEqual(parseShelfFiltersFromQuery(''), defaultFilters());
  assert.equal(formatShelfPath(defaultFilters()), '/');

  const full: ShelfFilters = {
    query: 'C++ & Dune / Part 1',
    formatFilter: 'synced',
    readFilter: 'unread',
    offlineOnly: true,
    activeGenre: 'Science Fiction',
    activeTag: 'sci-fi',
    activeAuthor: 'Frank Herbert',
    activeSeries: 'Dune Chronicles',
  };
  const path = formatShelfPath(full);
  assert.ok(path.startsWith('/?'));
  assert.deepEqual(parseShelfFiltersFromQuery(extractHashQuery(path)), full);

  // Canonical order regardless of input parameter ordering
  const reversed = parseShelfFiltersFromQuery(
    'series=Cradle&tag=fantasy&genre=Progression+Fantasy&offline=true&read=READ&format=EBOOKS&q=%20unsouled%20'
  );
  assert.deepEqual(reversed, {
    query: 'unsouled',
    formatFilter: 'ebooks',
    readFilter: 'read',
    offlineOnly: true,
    activeGenre: 'Progression Fantasy',
    activeTag: 'fantasy',
    activeAuthor: '',
    activeSeries: 'Cradle',
  });
  assert.equal(
    formatShelfPath(reversed),
    '/?q=unsouled&format=ebooks&read=read&offline=1&genre=Progression+Fantasy&tag=fantasy&series=Cradle'
  );

  // Uncategorized genre sentinel round-trips cleanly
  assert.equal(parseShelfFiltersFromQuery('genre=__none__').activeGenre, '__none__');
  assert.equal(formatShelfPath(defaultFilters({ activeGenre: '__none__' })), '/?genre=__none__');

  // Invalid, unknown, or whitespace-only params fall back cleanly to defaults
  assert.deepEqual(
    parseShelfFiltersFromQuery('q=%20%20&format=bogus&read=maybe&offline=0&foo=bar'),
    defaultFilters()
  );

  // Every valid format value is accepted
  for (const fmt of ['synced', 'ready', 'ebooks', 'audiobooks', 'ai'] as const) {
    assert.equal(parseShelfFiltersFromQuery(`format=${fmt}`).formatFilter, fmt);
    assert.equal(formatShelfPath(defaultFilters({ formatFilter: fmt })), `/?format=${fmt}`);
  }
});

test('parseListQuery and formatListPath round-trip query and non-default sort for Series, Authors, Collections', () => {
  const seriesSorts = ['recent', 'name', 'count', 'duration'] as const;
  assert.deepEqual(parseListQuery('', seriesSorts, 'recent'), { query: '', sortBy: 'recent' });
  assert.equal(formatListPath('/series', { query: '', sortBy: 'recent' }, 'recent'), '/series');
  assert.equal(
    formatListPath('/series', { query: '  cradle ', sortBy: 'count' }, 'recent'),
    '/series?q=cradle&sort=count'
  );
  assert.deepEqual(parseListQuery('q=cradle&sort=count', seriesSorts, 'recent'), {
    query: 'cradle',
    sortBy: 'count',
  });
  assert.deepEqual(parseListQuery('q=cradle&sort=invalid', seriesSorts, 'recent'), {
    query: 'cradle',
    sortBy: 'recent',
  });

  const authorSorts = ['count', 'name', 'duration'] as const;
  assert.equal(formatListPath('/authors', { query: '', sortBy: 'count' }, 'count'), '/authors');
  assert.equal(
    formatListPath('/authors', { query: 'wight', sortBy: 'name' }, 'count'),
    '/authors?q=wight&sort=name'
  );
  assert.deepEqual(parseListQuery('q=wight&sort=name', authorSorts, 'count'), {
    query: 'wight',
    sortBy: 'name',
  });

  const colSorts = ['name', 'count', 'recent'] as const;
  assert.equal(
    formatListPath('/collections', { query: '', sortBy: 'name' }, 'name'),
    '/collections'
  );
  assert.equal(
    formatListPath('/collections', { query: '40k', sortBy: 'recent' }, 'name'),
    '/collections?q=40k&sort=recent'
  );
  assert.deepEqual(parseListQuery('q=40k&sort=recent', colSorts, 'name'), {
    query: '40k',
    sortBy: 'recent',
  });
});

test('createRouteUrlSync leaves empty home hash untouched, debounces typing, and flushes on navigate or unload', () => {
  const env = installFakeBrowser('http://localhost/');
  try {
    let filters = defaultFilters();
    const syncedPaths: string[] = [];
    const urlSync = env.createSync({
      navPos: 1,
      debounceMs: 30,
      getPath: () => formatShelfPath(filters),
      onSynced: (p) => syncedPaths.push(p),
    });

    // Initial unfiltered sync on bare http://localhost/ does NOT rewrite "" to "#/"
    urlSync.sync({ immediate: true });
    assert.equal(env.href, 'http://localhost/');
    assert.equal(env.replaceCount, 0);

    // Debounced typing waits before calling replaceState and resets on subsequent keystrokes
    filters = defaultFilters({ query: 'dun' });
    urlSync.sync({ immediate: false });
    env.advanceTime(20);
    assert.equal(env.replaceCount, 0);

    filters = defaultFilters({ query: 'dune' });
    urlSync.sync({ immediate: false });
    env.advanceTime(20);
    assert.equal(env.replaceCount, 0);

    // Flushing before navigation immediately writes the complete query
    flushPendingRouteUrlSync();
    assert.equal(env.hash, '#/?q=dune');
    assert.equal(env.replaceCount, 1);
    assert.deepEqual(syncedPaths, ['/?q=dune']);

    // Another debounced edit flushes on beforeunload (page refresh)
    filters = defaultFilters({ query: 'dune messiah' });
    urlSync.sync({ immediate: false });
    assert.equal(env.hash, '#/?q=dune');
    env.emit('beforeunload');
    assert.equal(env.hash, '#/?q=dune+messiah');
    assert.equal(env.replaceCount, 2);

    // Debounced edit fires automatically once debounceMs has elapsed
    filters = defaultFilters({ query: 'children of dune' });
    urlSync.sync({ immediate: false });
    env.advanceTime(29);
    assert.equal(env.replaceCount, 2);
    env.advanceTime(1);
    assert.equal(env.hash, '#/?q=children+of+dune');
    assert.equal(env.replaceCount, 3);

    urlSync.destroy();
  } finally {
    env.restore();
  }
});

test('createRouteUrlSync guards against writing onto another navPos entry', () => {
  const env = installFakeBrowser('http://localhost/#/');
  try {
    let filters = defaultFilters({ query: 'dune' });
    const urlSync = env.createSync({
      navPos: 1,
      debounceMs: 10,
      getPath: () => formatShelfPath(filters),
    });

    // Navigate to a different entry (navPos 2) before flush
    env.navigate('#/books/dune', 2);
    urlSync.sync({ immediate: true });
    assert.equal(env.hash, '#/books/dune');
    assert.equal(env.replaceCount, 0);

    urlSync.destroy();
  } finally {
    env.restore();
  }
});

test('closing ViewOptionsSheet and popping search backLayer resync the base entry URL cleanly', () => {
  const env = installFakeBrowser('http://localhost/#/');
  try {
    let filters = defaultFilters();
    const syncedPaths: string[] = [];
    const urlSync = env.createSync({
      navPos: 1,
      getPath: () => formatShelfPath(filters),
      onSynced: (p) => syncedPaths.push(p),
    });

    // 1. Type search query: search layer pushes [1], URL sync writes ?q=dune onto [1]
    const releaseSearch = env.backStack.pushBackLayer(() => {
      filters = { ...filters, query: '' };
    });
    filters = { ...filters, query: 'dune' };
    urlSync.sync({ immediate: true });
    assert.equal(env.index, 1);
    assert.equal(env.entry(0).url, 'http://localhost/#/');
    assert.equal(env.hash, '#/?q=dune');

    // 2. Open ViewOptionsSheet ([2]), select format=synced & tag=sci-fi
    const releaseViewOpts = env.backStack.pushBackLayer(() => {});
    filters = { ...filters, formatFilter: 'synced', activeTag: 'sci-fi' };
    urlSync.sync({ immediate: true });
    assert.equal(env.index, 2);
    assert.equal(env.hash, '#/?q=dune&format=synced&tag=sci-fi');

    // 3. Tap "Done" on ViewOptionsSheet -> pops [2] back to [1]; resync updates [1] with new filters
    releaseViewOpts();
    assert.equal(env.index, 1);
    assert.equal(env.hash, '#/?q=dune&format=synced&tag=sci-fi');
    assert.equal(env.entry(1).url, 'http://localhost/#/?q=dune&format=synced&tag=sci-fi');

    // 4. Press Back to clear search -> pops [1] back to [0]; onPop clears query, resync keeps filters on [0]
    env.pressBack();
    assert.equal(env.index, 0);
    assert.equal(filters.query, '');
    assert.equal(env.hash, '#/?format=synced&tag=sci-fi');
    assert.equal(env.entry(0).url, 'http://localhost/#/?format=synced&tag=sci-fi');

    releaseSearch();
    urlSync.destroy();
    assert.equal(syncedPaths[syncedPaths.length - 1], '/?format=synced&tag=sci-fi');
  } finally {
    env.restore();
  }
});

test('opening a shared search link and clearing search updates the base entry URL to #/', () => {
  const env = installFakeBrowser('http://localhost/#/?q=foundation');
  try {
    let filters = parseShelfFiltersFromQuery(extractHashQuery(env.hash));
    assert.equal(filters.query, 'foundation');

    const urlSync = env.createSync({
      navPos: 1,
      getPath: () => formatShelfPath(filters),
    });

    // Shared link has active search on mount -> search layer pushes [1] with same URL
    const releaseSearch = env.backStack.pushBackLayer(() => {
      filters = { ...filters, query: '' };
    });
    urlSync.sync({ immediate: true });
    assert.equal(env.index, 1);
    assert.equal(env.entry(0).url, 'http://localhost/#/?q=foundation');
    assert.equal(env.entry(1).url, 'http://localhost/#/?q=foundation');

    // User clicks Clear search (X) -> state clears and search layer releases back to [0]
    filters = { ...filters, query: '' };
    releaseSearch();
    assert.equal(env.index, 0);
    // Post-popstate resync rewrote [0] from #/?q=foundation to #/
    assert.equal(env.hash, '#/');
    assert.equal(env.entry(0).url, 'http://localhost/#/');

    urlSync.destroy();
  } finally {
    env.restore();
  }
});
