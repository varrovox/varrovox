// App-shell precaching Service Worker for Varrovox PWA.
// CRITICAL INVARIANT: /api/*, cross-origin requests, and non-GET requests are NEVER
// intercepted or cached so Cloudflare Access cookies, Range 206 audio streaming, and
// SSE /api/events pass straight through to the network untouched.
// Offline book content (segmented EPUB, alignment, audio chapters, covers, annotations)
// is stored in IndexedDB directly by the app.

const CACHE_VERSION = "840b32b68d27";
const CACHE_NAME = `varrovox-shell-${CACHE_VERSION}`;
const ASSETS_CACHE = 'varrovox-assets-v1';
const PRECACHE_URLS = [
  "/",
  "/assets/epub-CjyWgk_5.js",
  "/assets/index-DjGZA3tO.css",
  "/assets/index-FwjtP0bP.js",
  "/assets/paginator-sOM65Gn3.js",
  "/assets/search-DFtD2c8n.js",
  "/assets/zip-Y2spjjw9.js",
  "/icon-180.png",
  "/icon-192.png",
  "/icon-512.png",
  "/icon.svg",
  "/index.html",
  "/manifest.webmanifest"
];

function isSafeSameOriginResponse(res, expectedContentType) {
  if (!res || !res.ok || res.type !== 'basic') return false;
  try {
    if (new URL(res.url).origin !== self.location.origin) return false;
  } catch {
    return false;
  }
  if (expectedContentType) {
    const ct = (res.headers.get('content-type') || '').toLowerCase();
    if (!ct.includes(expectedContentType)) return false;
  }
  return true;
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
              if (isSafeSameOriginResponse(res, expectHtml ? 'text/html' : undefined)) {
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
    url.pathname.startsWith('/api/') ||
    url.pathname.startsWith('/opds') ||
    url.pathname.startsWith('/kosync') ||
    url.pathname.startsWith('/kobo') ||
    url.pathname === '/sw.js'
  ) {
    return;
  }

  // 1. Vite content-hashed immutable assets (/assets/*): cache-first in persistent assets cache
  // so tabs left open across a deploy never 404 when lazily importing older foliate-js chunks.
  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(
      (async () => {
        const cache = await caches.open(ASSETS_CACHE);
        const cached = (await cache.match(req)) || (await caches.match(req));
        if (cached) return cached;
        const res = await fetch(req);
        if (isSafeSameOriginResponse(res)) {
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
          if (isSafeSameOriginResponse(res, 'text/html')) {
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

  // 3. Static shell resources (manifest, icons): cache-first with background refresh.
  event.respondWith(
    (async () => {
      const cache = await caches.open(CACHE_NAME);
      const cached = await cache.match(req);
      const networkPromise = fetch(req)
        .then((res) => {
          if (isSafeSameOriginResponse(res)) {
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
