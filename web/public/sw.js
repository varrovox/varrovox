// App-shell precaching Service Worker for Varrovox PWA.
// CRITICAL INVARIANT: /api/*, cross-origin requests, and non-GET requests are NEVER
// intercepted or cached so Cloudflare Access cookies, Range 206 audio streaming, and
// SSE /api/events pass straight through to the network untouched.
// Offline book content (segmented EPUB, alignment, audio chapters, covers, annotations)
// is stored in IndexedDB directly by the app.

const CACHE_VERSION = '__VARROVOX_CACHE_VERSION__';
const CACHE_NAME = `varrovox-shell-${CACHE_VERSION}`;
const ASSETS_CACHE = 'varrovox-assets-v1';
const PRECACHE_URLS = /*__VARROVOX_PRECACHE_URLS__*/ [];

function expectedContentTypeForPath(pathname) {
  const lower = (pathname || '').toLowerCase();
  if (lower === '/' || lower === '/index.html') return 'text/html';
  if (lower === '/legal/license' || lower === '/legal/notices') return 'text/plain';
  if (lower.endsWith('.js') || lower.endsWith('.mjs')) return 'javascript';
  if (lower.endsWith('.css')) return 'text/css';
  if (lower.endsWith('.svg')) return 'image/svg';
  if (lower.endsWith('.png')) return 'image/png';
  if (lower.endsWith('.ico')) return 'icon';
  if (lower.endsWith('.webmanifest')) return 'json';
  return undefined;
}

function isSafeSameOriginResponse(res, expectedContentType, pathname) {
  if (!res || !res.ok || res.type !== 'basic' || res.redirected) return false;
  let resPath = pathname;
  try {
    const parsed = new URL(res.url);
    if (parsed.origin !== self.location.origin) return false;
    if (!resPath) resPath = parsed.pathname;
  } catch {
    return false;
  }
  const ct = (res.headers.get('content-type') || '').toLowerCase();
  const want = expectedContentType || expectedContentTypeForPath(resPath);
  if (want) {
    if (!ct.includes(want)) return false;
    if (want === 'text/html' && res.headers.get('x-varrovox-shell') !== '1') {
      return false;
    }
  } else if (resPath && resPath.startsWith('/assets/') && ct.includes('text/html')) {
    return false;
  }
  return true;
}

const MAX_EXTRA_ASSETS_CACHE = 24;

async function pruneAssetsCache() {
  const cache = await caches.open(ASSETS_CACHE);
  const precacheSet = new Set(Array.isArray(PRECACHE_URLS) ? PRECACHE_URLS : []);
  const requests = await cache.keys();
  const extras = [];
  for (const req of requests) {
    let pathname = '';
    try {
      pathname = new URL(req.url).pathname;
    } catch {
      await cache.delete(req);
      continue;
    }
    const resp = await cache.match(req);
    if (!isSafeSameOriginResponse(resp, undefined, pathname)) {
      await cache.delete(req);
      continue;
    }
    if (!precacheSet.has(pathname)) {
      extras.push(req);
    }
  }
  if (extras.length > MAX_EXTRA_ASSETS_CACHE) {
    const stale = extras.slice(0, extras.length - MAX_EXTRA_ASSETS_CACHE);
    await Promise.all(stale.map((r) => cache.delete(r)));
  }
}

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      if (Array.isArray(PRECACHE_URLS) && PRECACHE_URLS.length > 0) {
        const shellCache = await caches.open(CACHE_NAME);
        const assetCache = await caches.open(ASSETS_CACHE);
        await Promise.allSettled(
          PRECACHE_URLS.map(async (url) => {
            try {
              const targetCache = url.startsWith('/assets/') ? assetCache : shellCache;
              if (url.startsWith('/assets/') && (await assetCache.match(url))) return;
              const res = await fetch(new Request(url, { cache: 'reload' }));
              const expectHtml = url === '/' || url === '/index.html';
              if (isSafeSameOriginResponse(res, expectHtml ? 'text/html' : undefined, url)) {
                await targetCache.put(url, res);
              }
            } catch {
              // Ignore transient precache errors when installing on a flaky connection.
            }
          })
        );
      }
      await self.skipWaiting();
    })()
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys
          .filter(
            (k) =>
              (k.startsWith('varrovox-shell-') && k !== CACHE_NAME) ||
              k.startsWith('e2a-shell-') ||
              k === 'e2a-assets-v1'
          )
          .map((k) => caches.delete(k))
      );
      await pruneAssetsCache().catch(() => {});
      await self.clients.claim();
    })()
  );
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;

  // In Vite dev mode (no injected precache manifest), pass everything through untouched.
  if (!Array.isArray(PRECACHE_URLS) || PRECACHE_URLS.length === 0) return;

  const url = new URL(req.url);
  if (
    url.origin !== self.location.origin ||
    url.pathname === '/api' ||
    url.pathname.startsWith('/api/') ||
    url.pathname.startsWith('/cdn-cgi/') ||
    url.pathname.startsWith('/worker/') ||
    url.pathname === '/worker' ||
    url.pathname.startsWith('/opds') ||
    url.pathname.startsWith('/kosync') ||
    url.pathname.startsWith('/kobo') ||
    url.pathname === '/sw.js'
  ) {
    return;
  }

  // Offline-capable public legal documents (/legal/license, /legal/notices):
  // network-first with strict text/plain check so auth redirects can never poison the cache.
  if (url.pathname === '/legal/license' || url.pathname === '/legal/notices') {
    event.respondWith(
      (async () => {
        const cache = await caches.open(CACHE_NAME);
        try {
          const res = await fetch(req);
          if (isSafeSameOriginResponse(res, 'text/plain', url.pathname)) {
            cache.put(req, res.clone()).catch(() => {});
          }
          return res;
        } catch {
          const fallback = await cache.match(req);
          if (fallback && isSafeSameOriginResponse(fallback, 'text/plain', url.pathname)) {
            return fallback;
          }
          throw new Error('Offline and legal notice not cached');
        }
      })()
    );
    return;
  }
  if (url.pathname.startsWith('/legal/')) {
    return;
  }

  // 1. Vite content-hashed immutable assets (/assets/*): cache-first in persistent assets cache
  // so tabs left open across a deploy never 404 when lazily importing older foliate-js chunks.
  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(
      (async () => {
        const cache = await caches.open(ASSETS_CACHE);
        const cached = (await cache.match(req)) || (await caches.match(req));
        if (cached && isSafeSameOriginResponse(cached, undefined, url.pathname)) return cached;
        const res = await fetch(req);
        if (isSafeSameOriginResponse(res, undefined, url.pathname)) {
          cache.put(req, res.clone()).catch(() => {});
        }
        return res;
      })()
    );
    return;
  }

  // 2. HTML navigations (/ or /index.html): network-first with cached shell fallback.
  if (req.mode === 'navigate' || url.pathname === '/' || url.pathname === '/index.html') {
    event.respondWith(
      (async () => {
        const cache = await caches.open(CACHE_NAME);
        try {
          const res = await fetch(req);
          if (
            (url.pathname === '/' || url.pathname === '/index.html') &&
            isSafeSameOriginResponse(res, 'text/html', url.pathname)
          ) {
            cache.put('/index.html', res.clone()).catch(() => {});
            cache.put('/', res.clone()).catch(() => {});
          }
          return res;
        } catch {
          const fallback = (await cache.match('/index.html')) || (await cache.match('/'));
          if (fallback) return fallback;
          throw new Error('Offline and app shell not cached');
        }
      })()
    );
    return;
  }

  // 3. Known precached static shell resources (manifest, icons): cache-first with background refresh.
  // Any other same-origin path passes straight through to the network untouched.
  if (!PRECACHE_URLS.includes(url.pathname)) {
    return;
  }
  event.respondWith(
    (async () => {
      const cache = await caches.open(CACHE_NAME);
      const cached = await cache.match(req);
      const networkPromise = fetch(req)
        .then((res) => {
          if (isSafeSameOriginResponse(res, undefined, url.pathname)) {
            cache.put(req, res.clone()).catch(() => {});
          }
          return res;
        })
        .catch(() => null);
      if (cached) {
        event.waitUntil(networkPromise);
        return cached;
      }
      const res = await networkPromise;
      if (res) return res;
      throw new Error('Offline');
    })()
  );
});
