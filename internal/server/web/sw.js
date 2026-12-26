const SHELL_CACHE = 'cr-shell-v37';
const APP_VERSION = '51';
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

let trimRunning = false, mediaWrites = 0;
async function trimMediaCacheIfNeeded(cache) {
  if (++mediaWrites < 15 || trimRunning) return;
  mediaWrites = 0;
  trimRunning = true;
  try {
    const keys = await cache.keys();
    if (keys.length > 400) {
      const drop = keys.slice(0, keys.length - 320);
      await Promise.all(drop.map((k) => cache.delete(k)));
    }
  } catch (_) {}
  finally { trimRunning = false; }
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
      if (hit) return hit;
      const response = await fetch(req);
      if (response.ok) await cache.put(req, response.clone()).catch(() => {});
      return response;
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

  // 3. Drive Covers, Book Assets & Chapters: Cache-First in cr-offline-v1 / cr-media-v1 (<5ms!)
  if (isAutoCacheableBookMedia(url.pathname)) {
    event.respondWith(
      (async () => {
        const offCache = await caches.open(OFFLINE_CACHE);
        const offHit = await offCache.match(req);
        if (offHit) return offHit;

        const mediaCache = await caches.open(MEDIA_CACHE);
        const mediaHit = await mediaCache.match(req);
        if (mediaHit) return mediaHit;

        const resp = await fetch(req);
        if (resp && resp.ok) {
          event.waitUntil(mediaCache.put(req, resp.clone()).then(() => trimMediaCacheIfNeeded(mediaCache)).catch(() => {}));
        }
        return resp;
      })()
    );
    return;
  }

  // 4. Other offline-cached APIs (online chapters, img-proxy, novel/meta, novel/open)
  if (isOfflineReadableAPI(url.pathname)) {
    event.respondWith(
      caches.open(OFFLINE_CACHE).then(async (cache) => {
        const cached = await cache.match(req);
        if (cached) return cached;
        return fetch(req);
      })
    );
    return;
  }
});
