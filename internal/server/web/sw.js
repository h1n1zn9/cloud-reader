const SHELL_CACHE = 'cr-shell-v44';
const APP_VERSION = '57';
const VENDOR_CACHE = 'cr-vendor-v1';
const MEDIA_CACHE = 'cr-media-v1';
const OFFLINE_CACHE = 'cr-offline-v1';
const SHELL_NET_TIMEOUT_MS = 1500;

function clearPrivateCaches() {
  return Promise.allSettled([caches.delete(MEDIA_CACHE), caches.delete(OFFLINE_CACHE)]);
}

const PRECACHE_ASSETS = [
  '/',
  `/app.css?v=${APP_VERSION}`,
  `/app.js?v=${APP_VERSION}`,
  '/apple-touch-icon.png',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(SHELL_CACHE)
      .then((cache) => Promise.allSettled(PRECACHE_ASSETS.map((u) => {
        const req = u === '/' ? new Request(u, { cache: 'no-cache' }) : u;
        return cache.add(req);
      })))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('message', (event) => {
  const data = event.data;
  if (!data || typeof data !== 'object') return;
  if (data.type === 'SKIP_WAITING') {
    self.skipWaiting();
    return;
  }
  if (data.type === 'CLEAR_PRIVATE_CACHES') {
    event.waitUntil(
      clearPrivateCaches().then(() => {
        const reply = { type: 'PRIVATE_CACHES_CLEARED', ok: true };
        if (event.ports && event.ports[0]) event.ports[0].postMessage(reply);
        else if (event.source && typeof event.source.postMessage === 'function') event.source.postMessage(reply);
      })
    );
    return;
  }
  if (data.type === 'GET_VERSION') {
    const reply = { type: 'VERSION', version: APP_VERSION, cache: SHELL_CACHE };
    if (event.ports && event.ports[0]) {
      event.ports[0].postMessage(reply);
    } else if (event.source && typeof event.source.postMessage === 'function') {
      event.source.postMessage(reply);
    }
  }
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(
        keys
          .filter((k) => k.startsWith('cr-shell-') && k !== SHELL_CACHE)
          .map((k) => caches.delete(k))
      ))
      .then(() => self.clients.claim())
  );
});

function isImmutableStatic(url) {
  const p = url.pathname;
  if (p.startsWith('/vendor/') || p === '/apple-touch-icon.png') return true;
  // Versioned ?v=XX app bundles are immutable by URL -> instant 0ms Cache-First!
  if ((p === '/app.js' || p === '/app.css') && url.searchParams.has('v')) return true;
  return false;
}

function isAutoCacheableBookMedia(pathname) {
  if (!pathname.startsWith('/api/books/')) return false;
  return (
    pathname.endsWith('/cover') ||
    pathname.includes('/epub-asset/') ||
    pathname.includes('/md-asset/') ||
    pathname.includes('/manga/page/') ||
    pathname.includes('/audio/timing/') ||
    pathname.includes('/novel/chapter/')
  );
}

function isOfflineReadableAPI(pathname) {
  if (pathname === '/api/img-proxy') return true;
  if (pathname.startsWith('/api/books/')) {
    return (
      pathname.includes('/manga/page/') ||
      pathname.endsWith('/manga/pages') ||
      pathname.endsWith('/novel/meta') ||
      pathname.includes('/audio/timing/') ||
      pathname.endsWith('/novel/open') ||
      pathname.includes('/novel/chapter/') ||
      pathname.includes('/epub-asset/') ||
      pathname.includes('/md-asset/') ||
      pathname.endsWith('/cover')
    );
  }
  if (pathname.startsWith('/api/sources/')) {
    return pathname.endsWith('/chapter-html') || pathname.endsWith('/pages');
  }
  return false;
}

const CACHE_LIMITS = {
  [MEDIA_CACHE]: { maxEntries: 300, maxBytes: 40 * 1024 * 1024 },
  [OFFLINE_CACHE]: { maxEntries: 150, maxBytes: 60 * 1024 * 1024 },
  [VENDOR_CACHE]: { maxEntries: 8, maxBytes: 20 * 1024 * 1024 },
};

async function responseSize(response) {
  const bytes = Number(response.headers.get('x-cr-cache-bytes')) || Number(response.headers.get('content-length'));
  if (bytes || response.headers.get('x-cr-cache-bytes') === '0') return bytes;
  return (await response.blob()).size;
}

async function prepareCacheResponse(response) {
  if (response.headers.get('content-length')) return response;
  const blob = await response.blob();
  const headers = new Headers(response.headers);
  headers.set('X-CR-Cache-Bytes', String(blob.size));
  return new Response(blob, { status: response.status, statusText: response.statusText, headers });
}

async function trimCacheIfNeeded(cache, { maxEntries, maxBytes }) {
  const keys = await cache.keys();
  let bytes = 0, first = keys.length;
  // Cache.keys() is insertion ordered. Keep the newest suffix that fits.
  while (first > 0 && keys.length - first < maxEntries) {
    const response = await cache.match(keys[first - 1]);
    if (response) bytes += await responseSize(response);
    if (bytes > maxBytes) break;
    first--;
  }
  await Promise.all(keys.slice(0, first).map(key => cache.delete(key)));
}

const MAX_CACHE_ITEM_BYTES = 10 * 1024 * 1024;
const trimStats = new Map();
const trimQueues = new Map();
async function storeResponse(name, cache, req, response) {
  response = await prepareCacheResponse(response);
  const bytes = await responseSize(response);
  if (bytes > MAX_CACHE_ITEM_BYTES) return;
  await cache.put(req, response);
  const stats = trimStats.get(name) || { writes: 0, bytes: 0, last: 0 };
  stats.bytes += bytes;
  if (++stats.writes < 16 && stats.bytes < 5 * 1024 * 1024 && Date.now() - stats.last < 5000) return;
  trimStats.set(name, { writes: 0, bytes: 0, last: Date.now() });
  const trim = (trimQueues.get(name) || Promise.resolve()).catch(() => {})
    .then(() => trimCacheIfNeeded(cache, CACHE_LIMITS[name]));
  trimQueues.set(name, trim);
  try { await trim; }
  finally { if (trimQueues.get(name) === trim) trimQueues.delete(name); }
}

function staleWhileRevalidate(event, name, cache, hit) {
  const req = event.request;
  const network = fetch(req, { cache: 'no-cache' });
  // Register the clone before the page can start consuming a cache miss.
  const forCache = hit ? network : network.then(response => {
    if (!response.ok) return response;
    if (Number(response.headers.get('content-length')) > MAX_CACHE_ITEM_BYTES) return null;
    return response.clone();
  });
  event.waitUntil(forCache.then(async response => {
    if (!response) return;
    if (response.status === 401) {
      await clearPrivateCaches();
      const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
      for (const client of windows) client.postMessage({ type: 'UNAUTHORIZED' });
      return;
    }
    if (response.ok) return storeResponse(name, cache, req, response);
  }).catch(() => {}));
  return hit || network;
}

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.headers.has('range')) return; // audio/video Range streaming: native handling, never SW cache

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.method === 'POST' && url.pathname === '/api/auth/logout') {
    event.respondWith(
      fetch(req).then((resp) => {
        if (resp && resp.ok) event.waitUntil(clearPrivateCaches());
        return resp;
      })
    );
    return;
  }
  if (req.method !== 'GET') return;
  if (url.pathname.includes('/audio/stream/')) return;
  if (url.pathname === '/vendor/opencc.js') {
    event.respondWith((async () => {
      const cache = await caches.open(VENDOR_CACHE);
      const hit = await cache.match(req);
      return staleWhileRevalidate(event, VENDOR_CACHE, cache, hit);
    })());
    return;
  }

  // 1. Versioned JS/CSS & Vendor bundles: Instant Cache-First (<3ms, 0 network RTT!)
  if (isImmutableStatic(url)) {
    event.respondWith(
      caches.open(SHELL_CACHE).then(async (cache) => {
        const cached = await cache.match(req);
        if (cached) return cached;
        const resp = await fetch(req);
        if (resp && resp.ok) {
          cache.put(req, resp.clone()).catch(() => {});
        }
        return resp;
      })
    );
    return;
  }

  // 2. HTML App Shell ('/' or '/index.html'): Network-First with fast 1.5s timeout fallback
  // Ensures iOS PWA / WebClip receives updated HTML + ?v=XX bundles on the very first launch,
  // while falling back immediately to cached shell when offline or when network exceeds 1.5s.
  if (url.pathname === '/' || url.pathname === '/index.html') {
    event.respondWith(
      caches.open(SHELL_CACHE).then(async (cache) => {
        const cached = await cache.match('/');
        let rawResp = null;
        const netPromise = fetch(req, { cache: 'no-cache' })
          .then((resp) => {
            rawResp = resp;
            const ct = resp && resp.headers ? (resp.headers.get('content-type') || '') : '';
            if (resp && resp.ok && ct.includes('text/html')) {
              cache.put('/', resp.clone()).catch(() => {});
              return resp;
            }
            return null;
          })
          .catch(() => null);

        if (cached) {
          let timerId = null;
          const timeoutPromise = new Promise((resolve) => {
            timerId = setTimeout(() => resolve(null), SHELL_NET_TIMEOUT_MS);
          });
          const fresh = await Promise.race([netPromise, timeoutPromise]);
          if (timerId !== null) clearTimeout(timerId);
          if (fresh) return fresh;
          event.waitUntil(netPromise);
          return cached;
        }

        const fresh = await netPromise;
        return fresh || rawResp || new Response('Offline', { status: 503 });
      })
    );
    return;
  }

  // 3. Refresh the cache that served the hit, preferring explicit downloads.
  if (isAutoCacheableBookMedia(url.pathname)) {
    event.respondWith((async () => {
      const offline = await caches.open(OFFLINE_CACHE);
      const hit = await offline.match(req);
      if (hit) return staleWhileRevalidate(event, OFFLINE_CACHE, offline, hit);
      const media = await caches.open(MEDIA_CACHE);
      return staleWhileRevalidate(event, MEDIA_CACHE, media, await media.match(req));
    })());
    return;
  }

  // 4. Other offline-cached APIs (online chapters, img-proxy, novel/meta, novel/open)
  if (isOfflineReadableAPI(url.pathname)) {
    event.respondWith(
      caches.open(OFFLINE_CACHE).then(async (cache) => {
        const cached = await cache.match(req);
        if (cached) return staleWhileRevalidate(event, OFFLINE_CACHE, cache, cached);
        return fetch(req);
      })
    );
    return;
  }
});
