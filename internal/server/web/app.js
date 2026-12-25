(() => {
  const $ = (id) => document.getElementById(id);

  const state = {
    activeTab: 'shelf', // 'shelf' | 'sources' | 'settings'
    // Data from server
    books: [],
    progress: {},
    stats: null,
    sources: [],
    repos: [],
    favorites: [],
    categories: ['追更中', '待看清單', '已看完'],
    // Shelf filters
    shelfCat: '__all__',
    shelfType: 'all', // 'all' | 'manga' | 'novel'
    shelfSort: localStorage.getItem('cr_shelf_sort') || 'recent',
    shelfSearch: '',
    // Sources hub & sub-browsers
    sourceSubView: 'hub', // 'hub' | 'drive' | 'online'
    sourceFilter: '',
    // Drive browser
    driveFolder: '',
    driveType: 'all',
    driveSearch: '',
    driveViewMode: localStorage.getItem('cr_drive_view') || 'merged', // 'merged' | 'folder'
    driveDetailSeries: null,
    driveDetailVariantIdx: 0,
    novelHomeSeries: null, novelHomeBook: null, novelHomeSeq: 0, novelHomeVolReversed: false, novelHomeOpenSeq: 0,
    // Online browser
    activeSource: null,
    onlineMode: 'popular',
    onlineQuery: '',
    onlinePage: 1,
    onlineHasNext: false,
    onlineItems: [],
    // Online detail
    detailSource: null,
    detailItem: null,
    detailData: null,
    detailReversed: false,
    // Manga reader
    mangaKind: 'drive',
    mangaBook: null,
    mangaOnlineCtx: null,
    mangaPages: [],
    mangaPageIdx: 0,
    mangaMode: localStorage.getItem('cr_manga_mode') || 'webtoon',
    mangaFit: localStorage.getItem('cr_manga_fit') || 'fit-width',
    mangaHudVisible: true,
    // Novel reader
    novelKind: 'drive',
    novelBook: null,
    novelSiblingBooks: [],
    novelSiblingIdx: -1,
    novelOnlineCtx: null,
    novelChapters: [],
    novelChapterIdx: 0,
    novelRawTitle: '',
    novelRawHtml: '',
    novelHudVisible: true,
    novelAudioMode: false,
    novelRestoring: false,
    novelPrefs: JSON.parse(localStorage.getItem('cr_novel_prefs') || '{"theme":"dark","size":18,"lh":1.9,"font":"sans","writing":"horizontal","opencc":"off"}'),
    // Global multi-source search
    globalSearchSeq: 0,
    globalSearchGroups: [],
    // Personal cookie profile (cr_uid)
    userId: '',
    profile: null,
    // v2: Update checker, Backup & Offline Cache state
    updateStatus: null,
    backupStatus: null,
    offlineStats: null,
    offlineJobCancel: false,
  };

  const OFFLINE_CACHE_NAME = 'cr-offline-v1';
  const MEDIA_CACHE_NAME = 'cr-media-v1';
  const BOOT_SNAPSHOT_KEY = 'cr_boot_snapshot_v1';
  const prefetched = new Set();
  const offlinePrefetched = new Set();
  function remember(set, key) {
    set.add(key);
    if (set.size > 500) set.delete(set.values().next().value);
  }
  const novelMemCache = new Map(); // 0ms instant chapter switching cache (max 10 chapters)
  const novelMetaMemCache = new Map(); // 0ms instant repeat book open cache (max 16 books)
  const preflightOpenMap = new Map(); // pointerdown speculative prefetch promises
  const onlineDetailCache = new Map(); // 3-min client cache for online detail pages (max 20)
  const activeBlobURLs = new Set(); // Track unscrambled manga blob URLs so Safari never leaks memory
  const openccTradCache = new Map(); // Bounded memoization for short titles/queries (max 1500)
  const openccSimpCache = new Map();
  let bookById = new Map();
  let sourceById = new Map();
  let favByKey = new Map();
  let mangaStageImgs = [];
  let firstPaintMs = null;
  let syncMs = null;
  let toastTimer = null;
  let progressSaveTimer = null;
  let localMirrorTimer = null;
  const pendingProgressPayload = new Map();
  let updatePollTimer = null;
  let openccConverter = null; // cn -> twp
  let openccT2CN = null;      // tw -> cn
  let openccLoadPromise = null;

  function rebuildBookIndex() {
    bookById = new Map();
    for (const b of state.books) bookById.set(b.id, b);
  }
  function rebuildSourceIndex() {
    sourceById = new Map();
    for (const s of state.sources) sourceById.set(s.id, s);
  }
  function rebuildFavIndex() {
    favByKey = new Map();
    for (const f of state.favorites) favByKey.set(f.key, f);
  }
  function revokeMangaBlobURLs() {
    for (const u of activeBlobURLs) {
      try { URL.revokeObjectURL(u); } catch (_) {}
    }
    activeBlobURLs.clear();
  }
  function debounce(fn, delayMs) {
    let timer = null;
    return (...args) => {
      clearTimeout(timer);
      timer = setTimeout(() => fn(...args), delayMs);
    };
  }

  function toast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 2400);
  }

  function formatBytes(b) {
    if (!b) return '';
    if (b < 1024 * 1024) return (b / 1024).toFixed(0) + ' KB';
    return (b / (1024 * 1024)).toFixed(1) + ' MB';
  }

  function bookCoverURL(bookOrId) {
    if (!bookOrId) return '';
    if (typeof bookOrId === 'string') {
      const b = bookById.get(bookOrId);
      const m = b && b.modifiedTime ? `?m=${encodeURIComponent(b.modifiedTime.slice(0, 19))}` : '';
      return `/api/books/${encodeURIComponent(bookOrId)}/cover${m}`;
    }
    const m = bookOrId.modifiedTime ? `?m=${encodeURIComponent(bookOrId.modifiedTime.slice(0, 19))}` : '';
    return `/api/books/${encodeURIComponent(bookOrId.id)}/cover${m}`;
  }

  function proxyImg(url, sourceId, referer) {
    if (!url) return '';
    if (url.startsWith('/') || url.startsWith('data:')) return url;
    const p = new URLSearchParams();
    p.set('url', url);
    if (sourceId) p.set('sourceId', String(sourceId));
    if (referer) p.set('referer', referer);
    return '/api/img-proxy?' + p.toString();
  }

  function onlineFavKey(src, item) {
    return `${src.id}:${item.link}`;
  }

  function driveFavKey(bookId) {
    return `drive:${bookId}`;
  }

  function favProgressKey(fav) {
    return fav.kind === 'drive' ? fav.bookId : `online:${fav.sourceId}:${fav.link}`;
  }

  const loads = new Map();
  let loadSeq = 0;
  const restoreTimers = new Set();
  function cancelLoad(key) {
    loads.get(key)?.controller.abort();
    loads.delete(key);
    if (key === 'chapter') {
      state.novelRawHtml = '';
      clearNovelAudioHighlight();
      novelSentenceState.spans = [];
      novelSentenceState.totalChars = 0;
      if (loads.has('sentence')) {
        syncMiniBarVisibility();
        syncAudioTrackUI();
      }
      restoreTimers.forEach(id => clearTimeout(id));
      restoreTimers.clear();
      cancelLoad('render');
      cancelLoad('sentence');
    }
  }
  function beginLoad(key) {
    cancelLoad(key);
    const controller = new AbortController();
    const seq = ++loadSeq;
    loads.set(key, {seq, controller});
    return {signal: controller.signal, stale: () => loads.get(key)?.seq !== seq};
  }

  async function api(path, {signal, timeoutMs = 30000, ...opts} = {}) {
    const controller = new AbortController();
    const abort = () => controller.abort();
    if (signal?.aborted) abort();
    signal?.addEventListener('abort', abort, {once:true});
    const timer = setTimeout(abort, timeoutMs);
    try {
      const res = await fetch(path, {...opts, signal: controller.signal});
      if (res.status === 401) {
        $('login-view').classList.remove('hidden');
        throw new Error('unauthorized');
      }
      const text = await res.text();
      let data;
      try { data = JSON.parse(text); }
      catch { throw new Error(`HTTP ${res.status} (非 JSON 回應)`); }
      if (!res.ok) throw new Error(data?.error || `HTTP ${res.status}`);
      return data;
    } catch (err) {
      if (controller.signal.aborted && !signal?.aborted) throw new Error('請求逾時');
      throw err;
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener('abort', abort);
    }
  }

  const APP_ASSET_VERSION = '51';
  const SW_RELOAD_GUARD_KEY = 'cr_sw_reload_guard_v1';
  const SW_UPDATE_CHECK_COOLDOWN_MS = 15000;
  let swRegistration = null;
  let lastSwUpdateCheckAt = 0;
  let pendingSwReloadVer = null;
  let swReloadTriggered = false;

  // --- Service Worker, Offline Cache & OpenCC (v2) ---
  function isSafeToAutoReload() {
    const isVis = (id) => {
      const el = $(id);
      return Boolean(el && !el.classList.contains('hidden'));
    };
    if (isVis('novel-reader') || isVis('manga-reader')) return false;
    if (isVis('online-detail') || isVis('novel-home') || isVis('modal-overlay') || isVis('lightbox') || isVis('login-view')) return false;
    if (typeof isAudioActivelyPlaying === 'function' && isAudioActivelyPlaying()) return false;
    return true;
  }

  function queryControllerVersion(controller) {
    return new Promise((resolve) => {
      if (!controller || typeof MessageChannel === 'undefined') {
        resolve(null);
        return;
      }
      let settled = false;
      const done = (val) => {
        if (settled) return;
        settled = true;
        resolve(val);
      };
      const timer = setTimeout(() => done(null), 500);
      try {
        const ch = new MessageChannel();
        ch.port1.onmessage = (ev) => {
          clearTimeout(timer);
          const v = ev && ev.data && ev.data.version ? String(ev.data.version) : null;
          done(v);
        };
        controller.postMessage({ type: 'GET_VERSION' }, [ch.port2]);
      } catch (_) {
        clearTimeout(timer);
        done(null);
      }
    });
  }

  function triggerGuardedSwReload(targetVer) {
    if (swReloadTriggered || navigator.onLine === false) return false;
    const verKey = String(targetVer || 'unknown');
    try {
      const raw = sessionStorage.getItem(SW_RELOAD_GUARD_KEY);
      if (raw) {
        const prev = JSON.parse(raw);
        if (prev && prev.ver === verKey) return false;
        if (prev && typeof prev.ts === 'number' && Date.now() - prev.ts < 30000) return false;
      }
      sessionStorage.setItem(SW_RELOAD_GUARD_KEY, JSON.stringify({ ver: verKey, ts: Date.now() }));
    } catch (_) {
      // If sessionStorage is unavailable, skip auto-reload to guarantee no reload loop.
      return false;
    }
    swReloadTriggered = true;
    pendingSwReloadVer = null;
    try { flushPendingProgress(true); } catch (_) {}
    window.location.reload();
    return true;
  }

  function maybeApplyPendingSwReload() {
    if (!pendingSwReloadVer || !isSafeToAutoReload()) return false;
    return triggerGuardedSwReload(pendingSwReloadVer);
  }

  function checkServiceWorkerUpdate(force = false) {
    if (!swRegistration || navigator.onLine === false) return;
    const now = Date.now();
    if (!force && now - lastSwUpdateCheckAt < SW_UPDATE_CHECK_COOLDOWN_MS) return;
    lastSwUpdateCheckAt = now;
    swRegistration.update().catch(() => {});
  }

  function registerServiceWorker() {
    if (!('serviceWorker' in navigator)) return;
    // Track whether a SW already controlled this page so first-ever install never triggers a reload.
    let hadController = Boolean(navigator.serviceWorker.controller);

    navigator.serviceWorker.addEventListener('controllerchange', async () => {
      if (!hadController) {
        hadController = true;
        return;
      }
      const ctrl = navigator.serviceWorker.controller;
      const newVer = await queryControllerVersion(ctrl);
      // Cold launch with Network-First already served matching HTML/JS -> skip redundant reload.
      if (newVer && newVer === APP_ASSET_VERSION) return;
      const targetVer = newVer || 'unknown';
      if (!isSafeToAutoReload()) {
        pendingSwReloadVer = targetVer;
        return;
      }
      triggerGuardedSwReload(targetVer);
    });

    navigator.serviceWorker
      .register('/sw.js', { scope: '/', updateViaCache: 'none' })
      .then((reg) => {
        swRegistration = reg;
        lastSwUpdateCheckAt = Date.now();
        if (reg.waiting) {
          try { reg.waiting.postMessage({ type: 'SKIP_WAITING' }); } catch (_) {}
        }
      })
      .catch(() => {});

    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') {
        checkServiceWorkerUpdate();
      }
    });
    window.addEventListener('focus', () => checkServiceWorkerUpdate());
    window.addEventListener('pageshow', (ev) => {
      if (ev && ev.persisted) checkServiceWorkerUpdate(true);
    });
  }

  function ensureOpenCC() {
    if (openccConverter && openccT2CN) return Promise.resolve(openccConverter);
    if (openccLoadPromise) return openccLoadPromise;
    openccLoadPromise = new Promise((resolve, reject) => {
      const initConv = () => {
        try {
          if (window.OpenCC && typeof window.OpenCC.Converter === 'function') {
            openccConverter = window.OpenCC.Converter({ from: 'cn', to: 'twp' });
            openccT2CN = window.OpenCC.Converter({ from: 'tw', to: 'cn' });
            resolve(openccConverter);
          } else {
            reject(new Error('OpenCC 未就緒'));
          }
        } catch (err) {
          reject(err);
        }
      };
      if (window.OpenCC) { initConv(); return; }
      const sc = document.createElement('script');
      sc.src = '/vendor/opencc.js';
      sc.async = true;
      sc.onload = initConv;
      sc.onerror = () => { openccLoadPromise = null; reject(new Error('載入 OpenCC 詞庫失敗')); };
      document.head.appendChild(sc);
    });
    return openccLoadPromise;
  }

  function toTrad(s) {
    const str = String(s || '');
    if (!str || !openccConverter) return str;
    if (str.length <= 200) {
      const hit = openccTradCache.get(str);
      if (hit !== undefined) return hit;
      try {
        const res = openccConverter(str);
        if (openccTradCache.size >= 1500) openccTradCache.clear();
        openccTradCache.set(str, res);
        return res;
      } catch (_) { return str; }
    }
    try { return openccConverter(str); } catch (_) { return str; }
  }

  function toSimp(s) {
    const str = String(s || '');
    if (!str || !openccT2CN) return str;
    if (str.length <= 200) {
      const hit = openccSimpCache.get(str);
      if (hit !== undefined) return hit;
      try {
        const res = openccT2CN(str);
        if (openccSimpCache.size >= 1500) openccSimpCache.clear();
        openccSimpCache.set(str, res);
        return res;
      } catch (_) { return str; }
    }
    try { return openccT2CN(str); } catch (_) { return str; }
  }

  // Bidirectional Traditional/Simplified search matcher (works for bookshelf, Drive, and sources)
  function matchBilingual(haystack, rawQuery) {
    const q = String(rawQuery || '').trim().toLowerCase();
    if (!q) return true;
    const h = String(haystack || '').toLowerCase();
    if (h.includes(q)) return true;
    if (!openccConverter && !openccT2CN) return false;
    const hTrad = toTrad(h).toLowerCase();
    const qTrad = toTrad(q).toLowerCase();
    if (qTrad && hTrad.includes(qTrad)) return true;
    const qSimp = toSimp(q).toLowerCase();
    if (qSimp && (h.includes(qSimp) || toSimp(h).toLowerCase().includes(qSimp))) return true;
    return false;
  }

  function sourcePrefersSimplified(src) {
    if (!src) return false;
    const id = String(src.id || '');
    const name = String(src.name || '').toLowerCase();
    const lang = String(src.lang || '').toLowerCase();
    const base = String(src.baseUrl || '').toLowerCase();
    // Explicit Traditional Chinese sites
    if (id === '1827634460' || id === '999000001' || base.includes('linovelib') || base.includes('esjzone') || base.includes('kadokado') || name.includes('繁') || lang.includes('tw') || lang.includes('hk') || lang.includes('hant')) {
      return false;
    }
    // Simplified Chinese sites
    if (lang === 'zh' || lang.includes('cn') || lang.includes('hans') || base.includes('qidian') || base.includes('manhuaren') || base.includes('mangabz') || base.includes('lightnovel') || base.includes('8book') || base.includes('18comic')) {
      return true;
    }
    return false;
  }

  function convertElementTextNodes(rootEl, converter) {
    if (!rootEl || !converter) return;
    const walker = document.createTreeWalker(rootEl, NodeFilter.SHOW_TEXT, null);
    let node;
    while ((node = walker.nextNode())) {
      if (node.nodeValue && node.nodeValue.trim() !== '') {
        node.nodeValue = converter(node.nodeValue);
      }
    }
  }

  async function cacheURLOffline(url) {
    if (!('caches' in window) || !url) return null;
    try {
      const abs = new URL(url, window.location.origin);
      if (abs.origin !== window.location.origin) return null;
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const existing = await cache.match(abs.href);
      if (existing) return existing;
      const resp = await fetch(abs.href);
      if (resp && resp.ok) {
        await cache.put(abs.href, resp.clone());
        return resp;
      }
    } catch (_) {}
    return null;
  }

  function extractSameOriginImgURLsFromHTML(htmlStr) {
    if (!htmlStr) return [];
    const doc = new DOMParser().parseFromString(htmlStr, 'text/html');
    const urls = [];
    doc.querySelectorAll('img[src]').forEach((im) => {
      const s = im.getAttribute('src');
      if (s && (s.startsWith('/') || s.startsWith(window.location.origin))) urls.push(s);
    });
    doc.querySelectorAll('svg image').forEach((im) => {
      const s = im.getAttribute('xlink:href') || im.getAttribute('href');
      if (s && (s.startsWith('/') || s.startsWith(window.location.origin))) urls.push(s);
    });
    return Array.from(new Set(urls));
  }

  async function cacheNovelChapterOffline(kind, bookOrCtx, chObj, idx) {
    if (!('caches' in window) || !chObj) return false;
    let url = '';
    if (kind === 'drive' && bookOrCtx) {
      url = `/api/books/${encodeURIComponent(bookOrCtx.id)}/novel/chapter/${idx}?m=${encodeURIComponent(bookOrCtx?.modifiedTime || '')}`;
    } else if (kind === 'online' && bookOrCtx) {
      const q = new URLSearchParams({ url: chObj.url, name: chObj.title || chObj.name || '' });
      url = `/api/sources/${bookOrCtx.source.id}/chapter-html?` + q.toString();
    }
    if (!url) return false;
    const resp = await cacheURLOffline(url);
    if (!resp) return false;
    try {
      const data = await resp.clone().json();
      const imgs = extractSameOriginImgURLsFromHTML(data.html || '');
      for (const imgUrl of imgs) {
        await cacheURLOffline(imgUrl);
      }
      return true;
    } catch (_) {
      return false;
    }
  }

  async function cacheOnlineMangaChapterOffline(src, ch) {
    if (!('caches' in window) || !src || !ch) return false;
    const url = `/api/sources/${src.id}/pages?url=${encodeURIComponent(ch.url)}`;
    const resp = await cacheURLOffline(url);
    if (!resp) return false;
    try {
      const data = await resp.clone().json();
      const pages = data.pages || [];
      for (const p of pages) {
        if (p.proxyUrl) await cacheURLOffline(p.proxyUrl);
      }
      return pages.length > 0;
    } catch (_) {
      return false;
    }
  }

  let autoPrefetchRunning = false;
  async function autoPrefetchNextChapters(mode) {
    if (!('caches' in window) || autoPrefetchRunning) return;
    autoPrefetchRunning = true;
    try {
      if (mode === 'novel') {
        const start = state.novelChapterIdx;
        const targets = [start + 1, start + 2, start + 3].filter((i) => i >= 0 && i < state.novelChapters.length);
        for (const i of targets) {
          const ch = state.novelChapters[i];
          const key = `n:${state.novelKind}:${state.novelKind === 'drive' ? state.novelBook?.id : state.novelOnlineCtx?.source?.id}:${ch?.url || i}`;
          if (offlinePrefetched.has(key)) continue;
          remember(offlinePrefetched, key);
          await cacheNovelChapterOffline(state.novelKind, state.novelKind === 'drive' ? state.novelBook : state.novelOnlineCtx, ch, i);
          await new Promise((r) => setTimeout(r, 900));
        }
      } else if (mode === 'manga' && state.mangaKind === 'online' && state.mangaOnlineCtx) {
        const ctx = state.mangaOnlineCtx;
        // Online chapter lists are newest-first, so "next" reading chapter is chapterIdx - 1, -2, -3
        const targets = [ctx.chapterIdx - 1, ctx.chapterIdx - 2, ctx.chapterIdx - 3].filter((i) => i >= 0 && i < ctx.chapters.length);
        for (const i of targets) {
          const ch = ctx.chapters[i];
          const key = `m:${ctx.source.id}:${ch.url}`;
          if (offlinePrefetched.has(key)) continue;
          remember(offlinePrefetched, key);
          await cacheOnlineMangaChapterOffline(ctx.source, ch);
          await new Promise((r) => setTimeout(r, 900));
        }
      }
    } finally {
      autoPrefetchRunning = false;
    }
  }

  async function computeOfflineCacheStats() {
    if (!('caches' in window)) return { supported: false, count: 0, sizeMB: 0 };
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const keys = await cache.keys();
      let bytes = 0;
      for (const req of keys) {
        const resp = await cache.match(req);
        if (!resp) continue;
        const cl = resp.headers.get('content-length');
        if (cl && !Number.isNaN(Number(cl))) {
          bytes += Number(cl);
        } else {
          try { bytes += (await resp.clone().blob()).size; } catch (_) {}
        }
      }
      const res = { supported: true, count: keys.length, sizeMB: Number((bytes / (1024 * 1024)).toFixed(2)) };
      state.offlineStats = res;
      return res;
    } catch (_) {
      return { supported: true, count: 0, sizeMB: 0 };
    }
  }

  async function clearOfflineCache() {
    audioTimingCache.clear();
    if (!('caches' in window)) return;
    await Promise.allSettled([caches.delete(OFFLINE_CACHE_NAME), caches.delete(MEDIA_CACHE_NAME)]);
    offlinePrefetched.clear();
    prefetched.clear();
    novelMemCache.clear();
    novelMetaMemCache.clear();
    state.offlineStats = { supported: true, count: 0, sizeMB: 0 };
    toast('已清除所有 iPhone 離線快取 🗑️');
    if (state.activeTab === 'settings') renderSettings();
  }

  async function batchOfflineCacheOnline(src, item, rawChapters, count = 10) {
    if (!('caches' in window)) {
      toast('此瀏覽器不支援離線快取');
      return;
    }
    const key = onlineFavKey(src, item);
    const saved = state.progress['online:' + key];
    // rawChapters is newest-first; reading forward goes from startIdx downwards (towards 0)
    const startIdx = saved ? Math.min(saved.chapter || 0, rawChapters.length - 1) : rawChapters.length - 1;
    const toCache = [];
    for (let i = startIdx; i >= 0 && toCache.length < count; i--) {
      toCache.push({ idx: i, ch: rawChapters[i] });
    }
    if (toCache.length === 0) {
      toast('沒有可快取的章節');
      return;
    }
    state.offlineJobCancel = false;
    const host = $('detail-archive-status');
    let ok = 0;
    for (let i = 0; i < toCache.length; i++) {
      if (state.offlineJobCancel) {
        toast(`已停止離線快取（已完成 ${ok} 章）`);
        break;
      }
      const { idx, ch } = toCache[i];
      const pct = Math.round(((i + 1) / toCache.length) * 100);
      if (host) {
        host.innerHTML = `
          <div class="archive-job-card">
            <div style="display:flex;justify-content:space-between;align-items:center;gap:8px">
              <strong style="color:var(--accent-2)">📥 iPhone 離線快取中...</strong>
              <span class="muted-xs">${i + 1} / ${toCache.length} (${pct}%)</span>
            </div>
            <div class="muted" style="margin-top:4px;font-size:0.8rem">正在快取：${escapeHtml(ch.name || '章節')}</div>
            <div class="continue-bar" style="margin-top:7px"><div style="width:${pct}%"></div></div>
          </div>`;
      }
      const success = src.itemType === 0
        ? await cacheOnlineMangaChapterOffline(src, ch)
        : await cacheNovelChapterOffline('online', { source: src, item }, { title: ch.name, url: ch.url }, idx);
      if (success) ok++;
      if (i < toCache.length - 1) {
        await new Promise((r) => setTimeout(r, src.id === 1827634460 ? 2200 : 800));
      }
    }
    await computeOfflineCacheStats();
    if (host) {
      host.innerHTML = `
        <div class="archive-job-card">
          <strong style="color:var(--ok)">✅ 已離線快取 ${ok} / ${toCache.length} 章（含插圖與漫畫頁）</strong>
          <div class="muted" style="margin-top:4px;font-size:0.78rem">沒網路時也能直接點開閱讀；隨時可在「設定」查看容量或清除。</div>
        </div>`;
    }
    toast(`離線快取完成：${ok} 章 📥`);
  }

  // --- Instant 0ms Boot Snapshot & Single-RTT Bootstrap ---
  function readCookieValue(name) {
    try {
      const m = document.cookie.match(new RegExp('(?:^|;\\s*)' + name + '=([^;]*)'));
      return m ? decodeURIComponent(m[1]) : '';
    } catch (_) {
      return '';
    }
  }

  function hydrateBootSnapshot() {
    try {
      const raw = localStorage.getItem(BOOT_SNAPSHOT_KEY);
      if (!raw) return false;
      const snap = JSON.parse(raw);
      if (!snap || typeof snap !== 'object') return false;
      const cookieUid = readCookieValue('cr_uid');
      if (cookieUid && snap.userId && cookieUid !== snap.userId) return false;
      if (snap.appTitle) {
        if ($('login-title')) $('login-title').textContent = snap.appTitle;
        document.title = snap.appTitle;
      }
      state.userId = snap.userId || '';
      state.profile = snap.profile || null;
      state.books = Array.isArray(snap.books) ? snap.books : [];
      state.sources = Array.isArray(snap.sources) ? snap.sources : [];
      state.repos = Array.isArray(snap.repos) ? snap.repos : [];
      state.favorites = Array.isArray(snap.favorites) ? snap.favorites : [];
      if (Array.isArray(snap.categories) && snap.categories.length > 0) {
        state.categories = snap.categories;
      }
      rebuildBookIndex();
      rebuildSourceIndex();
      rebuildFavIndex();
      state.progress = loadLocalProgressMirror(state.userId);
      if (snap.driveConfigured !== undefined) {
        state.stats = {
          ...(state.stats || {}),
          driveConfigured: snap.driveConfigured,
          driveUploadReady: snap.driveUploadReady,
          localConfigured: snap.localConfigured,
          bookCount: state.books.length,
          sourceCount: state.sources.length,
        };
      }
      return true;
    } catch (_) {
      return false;
    }
  }

  function saveBootSnapshot(data) {
    try {
      const snap = {
        appTitle: (data && data.appTitle) || document.title,
        userId: state.userId,
        profile: state.profile,
        books: state.books,
        sources: state.sources,
        repos: state.repos,
        favorites: state.favorites,
        categories: state.categories,
        driveConfigured: Boolean(data ? data.driveConfigured : (state.stats && state.stats.driveConfigured)),
        driveUploadReady: Boolean(data ? data.driveUploadReady : (state.stats && state.stats.driveUploadReady)),
        localConfigured: Boolean(data ? data.localConfigured : (state.stats && state.stats.localConfigured)),
        ts: Date.now(),
      };
      localStorage.setItem(BOOT_SNAPSHOT_KEY, JSON.stringify(snap));
    } catch (_) {}
  }

  function syncBootSnapshotFromState() {
    saveBootSnapshot(null);
  }

  function applyBootstrapData(data) {
    if (data.appTitle) {
      if ($('login-title')) $('login-title').textContent = data.appTitle;
      document.title = data.appTitle;
    }
    if (data.userId) state.userId = data.userId;
    if (data.profile) state.profile = data.profile;
    state.books = data.books || [];
    state.sources = data.sources || [];
    state.repos = data.repos || [];
    state.favorites = data.favorites || [];
    if (Array.isArray(data.categories) && data.categories.length > 0) {
      state.categories = data.categories;
    }
    rebuildBookIndex();
    rebuildSourceIndex();
    rebuildFavIndex();
    const localMirror = loadLocalProgressMirror(state.userId);
    state.progress = mergeLocalAndServerProgress(data.progress || {}, localMirror);
    saveLocalProgressMirror(true);
    if (data.updateStatus) state.updateStatus = data.updateStatus;
    if (data.backupStatus) state.backupStatus = data.backupStatus;
    state.stats = {
      ...(state.stats || {}),
      driveConfigured: Boolean(data.driveConfigured),
      driveUploadReady: Boolean(data.driveUploadReady),
      localConfigured: Boolean(data.localConfigured),
      bookCount: state.books.length,
      sourceCount: state.sources.length,
      pluginRunnerActive: Boolean(data.runnerActive),
    };
    saveBootSnapshot(data);
  }

  // --- Boot & Auth ---
  async function init() {
    registerServiceWorker();
    const t0 = typeof window.__crBootT0 === 'number' ? window.__crBootT0 : performance.now();
    try {
      bindEvents();
      applyNovelPrefs();
      if ($('shelf-sort')) $('shelf-sort').value = state.shelfSort;
    } catch (e) {
      console.error('[CloudReader init UI]', e);
    }

    // 1. Instant 0ms paint from local snapshot BEFORE waiting for any network RTT!
    const hydrated = hydrateBootSnapshot();
    if (hydrated) {
      renderActiveTab();
      firstPaintMs = Math.max(1, Math.round(performance.now() - t0));
      console.info(`[CloudReader] Instant hydrated paint in ${firstPaintMs} ms`);
    }

    // 2. Consume pre-flight /api/bootstrap (started in <head> before JS even parsed!)
    try {
      let bootResp = window.__crBootPromise ? await window.__crBootPromise : null;
      window.__crBootPromise = null;
      if (!bootResp) {
        bootResp = await fetch('/api/bootstrap', { credentials: 'same-origin' });
      }
      if (!bootResp.ok) throw new Error(`HTTP ${bootResp.status}`);
      const boot = await bootResp.json();
      if (boot.appTitle) {
        if ($('login-title')) $('login-title').textContent = boot.appTitle;
        document.title = boot.appTitle;
      }
      if (boot.passwordRequired && !boot.authenticated) {
        try { localStorage.removeItem(BOOT_SNAPSHOT_KEY); } catch (_) {}
        $('login-view').classList.remove('hidden');
        if ($('shelf-subtitle')) $('shelf-subtitle').textContent = '請先輸入密碼解鎖';
        return;
      }
      applyBootstrapData(boot);
      renderActiveTab();
      syncMs = Math.max(1, Math.round(performance.now() - t0));
      if (firstPaintMs === null) firstPaintMs = syncMs;
      if (state.novelPrefs.opencc === 'twp') ensureOpenCC().then(renderActiveTab).catch(() => {});
      console.info(`[CloudReader] Bootstrap synced in ${syncMs} ms (first paint: ${firstPaintMs} ms)`);
      // Refresh secondary stats & offline cache size asynchronously without blocking UI
      setTimeout(() => {
        refreshStats();
      }, 300);
    } catch (e) {
      if (!hydrated) {
        if ($('shelf-subtitle')) $('shelf-subtitle').textContent = '連線失敗，請重新整理';
        toast('連線伺服器失敗：' + (e && e.message ? e.message : e));
      }
    }
  }

  async function loadAll() {
    try {
      const data = await api('/api/bootstrap');
      if (data && data.authenticated) {
        applyBootstrapData(data);
        renderActiveTab();
        refreshStats();
        return;
      }
    } catch (_) {}
    await Promise.allSettled([refreshProfile(), refreshBooks(), refreshSources()]);
    renderActiveTab();
    Promise.allSettled([refreshStats(), refreshUpdateStatus(), refreshBackupStatus()]);
  }

  function localProgressStorageKey(uid) {
    return 'cr_progress_' + (uid || 'local');
  }

  function saveLocalProgressMirror(immediate = false) {
    mergedMemo = null;
    if (!state.userId) return;
    const write = () => {
      try {
        localStorage.setItem(localProgressStorageKey(state.userId), JSON.stringify(state.progress || {}));
      } catch (_) {}
    };
    clearTimeout(localMirrorTimer);
    if (immediate) {
      write();
    } else {
      localMirrorTimer = setTimeout(write, 400);
    }
  }

  function loadLocalProgressMirror(uid) {
    if (!uid) return {};
    try {
      return JSON.parse(localStorage.getItem(localProgressStorageKey(uid)) || '{}') || {};
    } catch (_) {
      return {};
    }
  }

  function mergeLocalAndServerProgress(serverProg, localProg) {
    const out = { ...(localProg || {}) };
    for (const [bookId, sp] of Object.entries(serverProg || {})) {
      const lp = out[bookId];
      if (!lp) {
        out[bookId] = sp;
        continue;
      }
      const st = new Date(sp.updatedAt || 0).getTime();
      const lt = new Date(lp.updatedAt || 0).getTime();
      const mergedPositions = { ...(lp.chapterPositions || {}), ...(sp.chapterPositions || {}) };
      if (lt > st) {
        out[bookId] = { ...lp, chapterPositions: { ...(sp.chapterPositions || {}), ...(lp.chapterPositions || {}) } };
      } else {
        out[bookId] = { ...sp, chapterPositions: mergedPositions };
      }
    }
    return out;
  }

  function getSavedChapterPosition(bookId, chapterIdx) {
    const p = state.progress[bookId];
    if (!p) return 0;
    const key = String(chapterIdx);
    if (p.chapterPositions && typeof p.chapterPositions[key] === 'number' && !Number.isNaN(p.chapterPositions[key])) {
      return p.chapterPositions[key];
    }
    if (p.chapter === chapterIdx) {
      return typeof p.scrollPct === 'number' ? p.scrollPct : 0;
    }
    return 0;
  }

  function getSavedMangaChapterPage(bookId, chapterIdx) {
    const p = state.progress[bookId];
    if (!p) return 0;
    const key = String(chapterIdx);
    if (p.chapterPositions && typeof p.chapterPositions[key] === 'number' && !Number.isNaN(p.chapterPositions[key])) {
      return Math.max(0, Math.floor(p.chapterPositions[key]));
    }
    if (p.chapter === chapterIdx && typeof p.page === 'number') {
      return Math.max(0, Math.floor(p.page));
    }
    return 0;
  }

  async function refreshProfile() {
    try {
      const prof = await api('/api/profile');
      state.profile = prof;
      if (prof && prof.userId) state.userId = prof.userId;
      if (state.activeTab === 'settings') renderSettings();
    } catch (_) {}
  }

  async function importLegacyProfileData() {
    try {
      const res = await api('/api/profile/import-legacy', { method: 'POST' });
      state.progress = mergeLocalAndServerProgress(res.progress || {}, state.progress);
      if (Array.isArray(res.favorites)) {
        state.favorites = res.favorites;
        rebuildFavIndex();
      }
      if (Array.isArray(res.categories) && res.categories.length > 0) {
        state.categories = res.categories;
      }
      saveLocalProgressMirror(true);
      syncBootSnapshotFromState();
      await refreshProfile();
      renderActiveTab();
      const parts = [];
      if (res.importedFavorites) parts.push(`${res.importedFavorites} 部書架收藏`);
      if (res.imported) parts.push(`${res.imported} 本閱讀紀錄`);
      toast(parts.length ? `已匯入 ${parts.join('、')} 📥` : '舊版資料皆已存在於此身分 ✅');
    } catch (e) {
      toast('匯入失敗：' + e.message);
    }
  }

  async function refreshUpdateStatus() {
    try {
      state.updateStatus = await api('/api/updates/status');
      renderShelfUpdateBanner();
      if (state.updateStatus && state.updateStatus.running) {
        clearTimeout(updatePollTimer);
        updatePollTimer = setTimeout(async () => {
          const prevRunning = state.updateStatus && state.updateStatus.running;
          await refreshUpdateStatus();
          if (prevRunning && state.updateStatus && !state.updateStatus.running) {
            await refreshSources();
            renderActiveTab();
            toast(`追更檢查完成！發現 ${state.updateStatus.newUpdates || 0} 部有未讀新章`);
          }
        }, 1800);
      }
      if (state.activeTab === 'settings') renderSettings();
    } catch (_) {}
  }

  async function refreshBackupStatus() {
    try {
      state.backupStatus = await api('/api/backup/status');
      if (state.activeTab === 'settings') renderSettings();
    } catch (_) {}
  }

  function renderShelfUpdateBanner() {
    const el = $('shelf-update-banner');
    if (!el) return;
    const st = state.updateStatus;
    if (!st || !st.running) {
      el.classList.add('hidden');
      return;
    }
    const pct = st.total > 0 ? Math.round((st.done / st.total) * 100) : 0;
    el.classList.remove('hidden');
    el.innerHTML = `
      <div style="display:flex;justify-content:space-between;align-items:center;gap:8px">
        <span>🔄 正在溫和檢查「${escapeHtml(st.category === '__all__' ? '全部收藏' : st.category)}」更新...</span>
        <strong>${st.done} / ${st.total} (${pct}%)</strong>
      </div>
      ${st.currentTitle ? `<div class="muted" style="font-size:0.78rem;margin-top:3px">目前檢查：${escapeHtml(st.currentTitle)}（已發現 ${st.newUpdates || 0} 部新章）</div>` : ''}
      <div class="continue-bar" style="margin-top:6px"><div style="width:${pct}%"></div></div>
    `;
  }

  async function triggerUpdateCheck(category) {
    try {
      const cat = category || (state.shelfCat !== '__all__' && state.shelfCat !== '__uncat__' ? state.shelfCat : '追更中');
      const res = await api('/api/updates/check', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ category: cat }),
      });
      state.updateStatus = res.status;
      if (res.status && res.status.total === 0 && cat === '追更中') {
        // Fallback: if no favorites are in 追更中, check all online favorites!
        const res2 = await api('/api/updates/check', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ category: '__all__' }),
        });
        state.updateStatus = res2.status;
      }
      renderShelfUpdateBanner();
      if (state.updateStatus && state.updateStatus.total === 0) {
        toast('目前沒有可檢查更新的線上收藏');
      } else {
        toast(`開始檢查 ${state.updateStatus.total} 部收藏的更新 🔄`);
        refreshUpdateStatus();
      }
    } catch (e) {
      toast('啟動追更檢查失敗：' + e.message);
    }
  }

  async function refreshStats() {
    try {
      state.stats = await api('/api/stats');
      if (state.activeTab === 'settings') renderSettings();
      if (state.activeTab === 'sources' && state.sourceSubView === 'hub') renderSourcesHub();
      if (state.activeTab === 'sources' && state.sourceSubView === 'drive') renderDriveSetupBanner();
    } catch (_) {}
  }

  async function refreshBooks() {
    try {
      const data = await api('/api/books');
      state.books = data.books || [];
      rebuildBookIndex();
      if (data.userId) state.userId = data.userId;
      const localMirror = loadLocalProgressMirror(state.userId);
      state.progress = mergeLocalAndServerProgress(data.progress || {}, localMirror);
      saveLocalProgressMirror(true);
    } catch (_) {}
  }

  async function refreshSources() {
    try {
      const data = await api('/api/sources');
      state.sources = data.sources || [];
      state.repos = data.repos || [];
      state.favorites = data.favorites || [];
      rebuildSourceIndex();
      rebuildFavIndex();
      if (Array.isArray(data.categories) && data.categories.length > 0) {
        state.categories = data.categories;
      }
      syncBootSnapshotFromState();
    } catch (_) {}
  }

  // --- Top-level Tab Switching ---
  function switchTab(tab) {
    state.activeTab = tab;
    if (tab === 'settings') computeOfflineCacheStats().then(() => { if (state.activeTab === tab) renderSettings(); });
    document.querySelectorAll('.tabbar-btn').forEach((b) => b.classList.toggle('active', b.dataset.tab === tab));
    $('tab-shelf').classList.toggle('hidden', tab !== 'shelf');
    $('tab-sources').classList.toggle('hidden', tab !== 'sources');
    $('tab-settings').classList.toggle('hidden', tab !== 'settings');
    renderActiveTab();
  }

  function renderActiveTab() {
    if (state.activeTab === 'shelf') renderShelf();
    else if (state.activeTab === 'sources') renderSourcesSection();
    else if (state.activeTab === 'settings') renderSettings();
  }

  // ==================== TAB 1: 個人化收藏書櫃 ====================
  function renderShelf() {
    // 1. Category Pills
    const pillHost = $('shelf-cat-pills');
    const counts = { __all__: state.favorites.length, __uncat__: 0 };
    for (const c of state.categories) counts[c] = 0;
    for (const f of state.favorites) {
      const cs = f.categories || [];
      if (cs.length === 0) counts.__uncat__++;
      else cs.forEach((c) => { counts[c] = (counts[c] || 0) + 1; });
    }
    const pills = [
      { id: '__all__', label: `全部 (${counts.__all__})` },
      ...state.categories.map((c) => ({ id: c, label: `${c} (${counts[c] || 0})` })),
    ];
    if (counts.__uncat__ > 0) pills.push({ id: '__uncat__', label: `未分類 (${counts.__uncat__})` });

    if (!pills.some((p) => p.id === state.shelfCat)) state.shelfCat = '__all__';

    pillHost.innerHTML = pills
      .map((p) => `<button class="chip ${p.id === state.shelfCat ? 'active' : ''}" data-cat="${escapeAttr(p.id)}" type="button">${escapeHtml(p.label)}</button>`)
      .join('');
    pillHost.querySelectorAll('.chip').forEach((btn) => {
      btn.onclick = () => {
        state.shelfCat = btn.dataset.cat;
        renderShelf();
      };
    });

    // Subtitle
    const mangaCnt = state.favorites.filter((f) => f.itemType === 0).length;
    const novelCnt = state.favorites.filter((f) => f.itemType === 2).length;
    const audioCnt = state.favorites.filter(f => f.itemType === 3).length;
    const unreadBooks = state.favorites.filter((f) => (f.unreadCount || 0) > 0).length;
    $('shelf-subtitle').textContent =
      `${state.favorites.length} 部收藏 · ${mangaCnt} 漫畫 · ${novelCnt} 輕小說 · ${audioCnt} 有聲` +
      (unreadBooks > 0 ? ` · 🔴 ${unreadBooks} 部有新章` : '');
    renderShelfUpdateBanner();

    // 2. Continue Reading Strip (any collected or Drive book with progress)
    renderContinueStrip();

    // 3. Filter & Sort Favorites
    const q = state.shelfSearch.trim().toLowerCase();
    let list = state.favorites.slice();

    if (state.shelfCat === '__uncat__') {
      list = list.filter((f) => !(f.categories && f.categories.length > 0));
    } else if (state.shelfCat !== '__all__') {
      list = list.filter((f) => (f.categories || []).includes(state.shelfCat));
    }

    if (state.shelfType === 'manga') list = list.filter((f) => f.itemType === 0);
    if (state.shelfType === 'novel') list = list.filter((f) => f.itemType === 2);
    if (state.shelfType === 'audiobook') list = list.filter((f) => f.itemType === 3);
    if (q) {
      list = list.filter((f) =>
        matchBilingual(f.name, q) ||
        matchBilingual(f.sourceName, q) ||
        matchBilingual(f.note, q)
      );
    }

    list.sort((a, b) => {
      if (Boolean(a.pinned) !== Boolean(b.pinned)) return a.pinned ? -1 : 1;
      if (state.shelfSort === 'updated') {
        const ua = a.unreadCount || 0;
        const ub = b.unreadCount || 0;
        if (ub !== ua) return ub - ua;
      }
      if (state.shelfSort === 'rating') {
        if ((b.rating || 0) !== (a.rating || 0)) return (b.rating || 0) - (a.rating || 0);
      } else if (state.shelfSort === 'name') {
        return (a.name || '').localeCompare(b.name || '', 'zh-Hant');
      } else if (state.shelfSort === 'recent') {
        const pa = state.progress[favProgressKey(a)];
        const pb = state.progress[favProgressKey(b)];
        const ta = pa ? new Date(pa.updatedAt).getTime() : 0;
        const tb = pb ? new Date(pb.updatedAt).getTime() : 0;
        if (tb !== ta) return tb - ta;
      }
      return new Date(b.addedAt || 0).getTime() - new Date(a.addedAt || 0).getTime();
    });

    const grid = $('shelf-grid');
    if (list.length === 0) {
      grid.innerHTML = '';
      $('shelf-empty').classList.remove('hidden');
      $('shelf-empty-title').textContent = state.favorites.length === 0 ? '書櫃還是空的' : '此分類目前沒有作品';
      $('shelf-empty-desc').textContent =
        state.favorites.length === 0
          ? '前往下方「來源」開啟 Google Drive 或線上腳本，把喜歡的作品點 ❤️ 收進個人化書櫃！'
          : '試試切換其他分類或清除搜尋條件。';
      const legEmptyBtn = $('btn-empty-import-legacy');
      if (legEmptyBtn) {
        legEmptyBtn.classList.toggle('hidden', !(state.favorites.length === 0 && state.profile && state.profile.hasLegacy));
      }
      return;
    }

    $('shelf-empty').classList.add('hidden');
    grid.innerHTML = list
      .map((f) => {
        const src = f.kind === 'online' ? sourceById.get(f.sourceId) : null;
        const imgSrc =
          f.kind === 'drive'
            ? bookCoverURL(f.bookId)
            : proxyImg(f.imageUrl, f.sourceId, src ? src.baseUrl + '/' : '');
        const typeCls = f.itemType === 3 ? 'audiobook' : f.itemType === 0 ? 'manga' : 'novel';
        const prog = state.progress[favProgressKey(f)];
        let pct = 0;
        let subText = f.sourceName || (f.kind === 'drive' ? 'Google Drive' : '線上');
        if (prog && prog.total > 0) {
          if (f.kind === 'drive' && f.itemType === 0) {
            pct = Math.min(100, Math.round(((prog.page + 1) / prog.total) * 100));
            subText = `讀到 ${prog.page + 1}/${prog.total} 頁`;
          } else {
            const displayCh = f.kind === 'online'
              ? Math.max(1, Math.min(prog.total, prog.total - (prog.chapter || 0)))
              : Math.max(1, Math.min(prog.total, (prog.chapter || 0) + 1));
            pct = Math.min(100, Math.round((displayCh / prog.total) * 100));
            subText = `第 ${displayCh}/${prog.total} 章`;
          }
        }
        return `
          <div class="book-card shelf-card" data-key="${escapeAttr(f.key)}">
            <div class="cover-wrap">
              ${imgSrc ? `<img src="${escapeAttr(imgSrc)}" loading="lazy" decoding="async" onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />` : ''}
              <div class="cover-fallback" style="${imgSrc ? 'display:none' : ''}">${escapeHtml(f.name)}</div>
              <span class="badge ${typeCls}">${f.itemType === 3 ? '有聲' : f.itemType === 0 ? '漫畫' : '小說'}</span>
              ${(f.unreadCount || 0) > 0 ? `<span class="unread-badge">+${f.unreadCount}</span>` : ''}
              ${f.pinned ? `<span class="pin-badge ${(f.unreadCount || 0) > 0 ? 'below-unread' : ''}">📌</span>` : ''}
              ${f.rating ? `<span class="rating-pill">★ ${f.rating}</span>` : ''}
              <button class="card-action-btn shelf-edit-btn" data-key="${escapeAttr(f.key)}" type="button" title="編輯分類／評分">⋯</button>
              ${pct > 0 ? `<div class="progress-bar"><div class="progress-fill" style="width:${pct}%"></div></div>` : ''}
            </div>
            <div class="book-title">${escapeHtml(f.name)}</div>
            <div class="book-meta">${escapeHtml((f.unreadCount || 0) > 0 && f.latestChapter ? '🆕 ' + f.latestChapter : subText)}</div>
          </div>`;
      })
      .join('');

    grid.onpointerdown = (e) => {
      const card = e.target.closest('.shelf-card');
      if (!card) return;
      const fav = favByKey.get(card.dataset.key);
      if (fav && fav.kind === 'drive') {
        const b = bookById.get(fav.bookId);
        if (b && b.type === 'novel') prefetchDriveNovelOpen(b);
      }
    };
    grid.onclick = (e) => {
      const editBtn = e.target.closest('.shelf-edit-btn');
      if (editBtn) {
        e.stopPropagation();
        const fav = favByKey.get(editBtn.dataset.key);
        if (fav) openCollectionEditor(fav);
        return;
      }
      const card = e.target.closest('.shelf-card');
      if (card) {
        const fav = favByKey.get(card.dataset.key);
        if (fav) openFavorite(fav);
      }
    };
  }

  function renderContinueStrip() {
    const sec = $('continue-section');
    const strip = $('continue-strip');
    if (state.shelfSearch.trim() !== '' || state.shelfCat !== '__all__') {
      sec.classList.add('hidden');
      return;
    }

    const items = [];
    const seen = new Set();

    // Recent from favorites
    for (const f of state.favorites) {
      const pk = favProgressKey(f);
      const p = state.progress[pk];
      if (!p) continue;
      seen.add(pk);
      const src = f.kind === 'online' ? sourceById.get(f.sourceId) : null;
      const img = f.kind === 'drive'
        ? bookCoverURL(f.bookId)
        : proxyImg(f.imageUrl, f.sourceId, src ? src.baseUrl + '/' : '');
      const isDriveManga = f.kind === 'drive' && f.itemType === 0;
      const curNum = isDriveManga
        ? (p.page || 0) + 1
        : f.kind === 'online'
          ? Math.max(1, Math.min(p.total || 1, (p.total || 1) - (p.chapter || 0)))
          : (p.chapter || 0) + 1;
      items.push({
        updatedAt: new Date(p.updatedAt).getTime(),
        name: f.name,
        img,
        pct: p.total > 0 ? Math.min(100, Math.round((curNum / p.total) * 100)) : 0,
        meta: isDriveManga ? `第 ${curNum}/${p.total} 頁` : `第 ${curNum}/${p.total} 章`,
        driveBook: f.kind === 'drive' ? bookById.get(f.bookId) : null,
        open: () => openFavorite(f),
      });
    }

    // Also include recently read Drive books even if not starred yet
    for (const b of state.books) {
      const p = state.progress[b.id];
      if (!p || seen.has(b.id)) continue;
      items.push({
        updatedAt: new Date(p.updatedAt).getTime(),
        name: b.title,
        img: bookCoverURL(b),
        pct: p.total > 0 ? Math.min(100, Math.round((((b.type === 'manga' ? p.page : p.chapter) + 1) / p.total) * 100)) : 0,
        meta: b.type === 'manga' ? `第 ${p.page + 1}/${p.total} 頁 · 雲端` : `第 ${p.chapter + 1}/${p.total} 章 · 雲端`,
        driveBook: b,
        open: () => (b.type === 'manga' ? openDriveManga(b) : b.type === 'audiobook' ? openAudiobook(b) : openDriveNovel(b)),
      });
    }

    items.sort((a, b) => b.updatedAt - a.updatedAt);
    const top = items.slice(0, 8);
    if (top.length === 0) {
      sec.classList.add('hidden');
      return;
    }

    sec.classList.remove('hidden');
    strip.innerHTML = top
      .map(
        (it, i) => `
          <button class="continue-card" data-cidx="${i}" type="button">
            <img class="continue-thumb" src="${escapeAttr(it.img)}" decoding="async" onerror="this.style.visibility='hidden'" />
            <div class="continue-info">
              <div class="continue-title">${escapeHtml(it.name)}</div>
              <div class="continue-meta">${escapeHtml(it.meta)}</div>
              <div class="continue-bar"><div style="width:${it.pct}%"></div></div>
            </div>
          </button>`
      )
      .join('');
    strip.onpointerdown = (e) => {
      const el = e.target.closest('.continue-card');
      if (!el) return;
      const it = top[Number(el.dataset.cidx)];
      if (it && it.driveBook && it.driveBook.type === 'novel') prefetchDriveNovelOpen(it.driveBook);
    };
    strip.onclick = (e) => {
      const el = e.target.closest('.continue-card');
      if (!el) return;
      const it = top[Number(el.dataset.cidx)];
      if (it) it.open();
    };
  }

  function openFavorite(fav) {
    if (fav.kind === 'drive') {
      const b = bookById.get(fav.bookId);
      if (!b) {
        toast('找不到對應的雲端檔案，請到「來源 → Google Drive」重新掃描');
        return;
      }
      if (b.type === 'manga') openDriveManga(b);
      else if (b.type === 'audiobook') openAudiobook(b);
      else openDriveNovel(b);
      return;
    }
    const src = sourceById.get(fav.sourceId);
    if (!src) {
      toast('找不到對應的腳本來源，請到「來源」點更新');
      return;
    }
    openOnlineDetail(src, { name: fav.name, link: fav.link, imageUrl: fav.imageUrl });
  }

  // --- Personalized Collection Editor Modal ---
  function openCollectionEditor(fav) {
    const working = {
      ...fav,
      categories: (fav.categories || []).slice(),
      pinned: Boolean(fav.pinned),
      rating: fav.rating || 0,
      note: fav.note || '',
    };

    const renderBody = () => {
      const stars = [1, 2, 3, 4, 5]
        .map((n) => `<button class="star-btn ${n <= working.rating ? 'lit' : ''}" data-star="${n}" type="button">★</button>`)
        .join('');
      const cats = state.categories
        .map((c) => {
          const sel = working.categories.includes(c);
          return `<button class="cat-toggle ${sel ? 'selected' : ''}" data-cat="${escapeAttr(c)}" type="button">${sel ? '✓ ' : ''}${escapeHtml(c)}</button>`;
        })
        .join('');

      $('modal-title').textContent = `收藏設定 · ${working.name}`;
      $('modal-body').innerHTML = `
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:14px">
          <span>📌 置頂在書櫃最前面</span>
          <input id="edit-pin" type="checkbox" ${working.pinned ? 'checked' : ''} style="width:20px;height:20px;accent-color:var(--accent)" />
        </div>
        <div style="margin-bottom:14px">
          <div class="muted" style="margin-bottom:4px">個人評分</div>
          <div class="star-picker">${stars}</div>
        </div>
        <div style="margin-bottom:14px">
          <div class="muted" style="margin-bottom:4px">加入分類書單（可多選）</div>
          <div class="cat-check-grid">${cats}</div>
        </div>
        <div style="margin-bottom:16px">
          <div class="muted" style="margin-bottom:4px">個人備註 / 短評</div>
          <input id="edit-note" type="text" value="${escapeAttr(working.note)}" placeholder="例：神作、第 3 卷插圖超讚..." />
        </div>
        <div style="display:flex;gap:10px">
          <button id="btn-fav-remove" class="btn-danger" type="button">移出收藏</button>
          <button id="btn-fav-save" class="btn-primary" style="flex:1" type="button">儲存設定</button>
        </div>
      `;

      $('edit-pin').onchange = (e) => { working.pinned = e.target.checked; };
      $('edit-note').oninput = (e) => { working.note = e.target.value; };
      $('modal-body').querySelectorAll('.star-btn').forEach((b) => {
        b.onclick = () => {
          const v = Number(b.dataset.star);
          working.rating = working.rating === v ? 0 : v;
          renderBody();
        };
      });
      $('modal-body').querySelectorAll('.cat-toggle').forEach((b) => {
        b.onclick = () => {
          const c = b.dataset.cat;
          if (working.categories.includes(c)) working.categories = working.categories.filter((x) => x !== c);
          else working.categories.push(c);
          renderBody();
        };
      });

      $('btn-fav-save').onclick = async () => {
        try {
          const res = await api('/api/favorites', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(working),
          });
          state.favorites = res.favorites || [];
          rebuildFavIndex();
          syncBootSnapshotFromState();
          $('modal-overlay').classList.add('hidden');
          renderShelf();
          if (!$('online-detail').classList.contains('hidden')) updateDetailFavButton();
          toast('收藏設定已儲存 ✨');
        } catch (err) {
          toast('儲存失敗：' + err.message);
        }
      };

      $('btn-fav-remove').onclick = async () => {
        try {
          const res = await api(`/api/favorites?key=${encodeURIComponent(working.key)}`, { method: 'DELETE' });
          state.favorites = res.favorites || [];
          rebuildFavIndex();
          syncBootSnapshotFromState();
          $('modal-overlay').classList.add('hidden');
          renderActiveTab();
          if (!$('online-detail').classList.contains('hidden')) updateDetailFavButton();
          toast('已移出收藏');
        } catch (err) {
          toast('操作失敗：' + err.message);
        }
      };
    };

    renderBody();
    $('modal-overlay').classList.remove('hidden');
  }

  function openCategoryManager() {
    let cats = state.categories.slice();
    const renderBody = () => {
      $('modal-title').textContent = '🏷 管理個人化書單分類';
      $('modal-body').innerHTML = `
        <p class="muted" style="margin-top:0">自訂你喜歡的分類標籤（例如：追更中、必看神作、異世界、深夜區）：</p>
        <div style="display:flex;gap:8px;margin-bottom:14px">
          <input id="new-cat-input" type="text" placeholder="輸入新分類名稱..." />
          <button id="btn-add-cat" class="btn-primary btn-compact" type="button">新增</button>
        </div>
        <div class="source-list" style="margin-bottom:16px">
          ${cats
            .map(
              (c, i) => `
                <div class="source-row" style="padding:10px 14px">
                  <div class="source-row-body"><strong>${escapeHtml(c)}</strong></div>
                  <button class="hud-btn small del-cat-btn" data-idx="${i}" type="button" style="color:var(--danger)">刪除</button>
                </div>`
            )
            .join('')}
        </div>
        <button id="btn-save-cats" class="btn-primary" style="width:100%" type="button">儲存分類設定</button>
      `;

      const addCat = () => {
        const v = $('new-cat-input').value.trim();
        if (!v || cats.includes(v)) return;
        cats.push(v);
        renderBody();
      };
      $('btn-add-cat').onclick = addCat;
      $('new-cat-input').onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); addCat(); } };
      $('modal-body').querySelectorAll('.del-cat-btn').forEach((b) => {
        b.onclick = () => {
          cats.splice(Number(b.dataset.idx), 1);
          renderBody();
        };
      });
      $('btn-save-cats').onclick = async () => {
        try {
          const res = await api('/api/categories', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ categories: cats }),
          });
          state.categories = res.categories || cats;
          syncBootSnapshotFromState();
          $('modal-overlay').classList.add('hidden');
          renderShelf();
          toast('書單分類已更新 🏷');
        } catch (err) {
          toast('儲存失敗：' + err.message);
        }
      };
    };
    renderBody();
    $('modal-overlay').classList.remove('hidden');
  }

  // ==================== TAB 2: 來源（雲端＋腳本，獨立於書櫃） ====================
  function renderSourcesSection() {
    if (state.sourceSubView !== 'online') cancelLoad('browse');
    $('sources-hub').classList.toggle('hidden', state.sourceSubView !== 'hub');
    $('drive-browser').classList.toggle('hidden', state.sourceSubView !== 'drive');
    $('online-browser').classList.toggle('hidden', state.sourceSubView !== 'online');

    if (state.sourceSubView === 'hub') renderSourcesHub();
    else if (state.sourceSubView === 'drive') renderDriveBrowser();
  }

  function renderSourcesHub() {
    const q = state.sourceFilter.trim().toLowerCase();
    const s = state.stats || {};

    // 1. Cloud Storage Source Row
    const badge = $('drive-status-badge');
    if (s.driveConfigured || s.localConfigured) {
      badge.textContent = `已連線 · ${state.books.length} 本`;
      badge.className = 'status-tag ok';
    } else {
      badge.textContent = '未設定';
      badge.className = 'status-tag warn';
    }

    $('cloud-source-list').innerHTML = `
      <button id="row-open-drive" class="source-row" type="button">
        <div class="source-row-icon cloud-icon">☁️</div>
        <div class="source-row-body">
          <div class="source-row-name">
            <span>Google Drive 雲端書庫</span>
            <span class="status-tag ok">零下載串流</span>
          </div>
          <div class="source-row-sub">${
            s.driveConfigured
              ? `共 ${state.books.length} 本（CBZ / 圖夾 / 插圖 EPUB / TXT）`
              : '尚未設定 GDRIVE_FOLDER_ID 或金鑰'
          }</div>
        </div>
        <span class="chevron">›</span>
      </button>
    `;
    $('row-open-drive').onclick = () => {
      state.sourceSubView = 'drive';
      renderSourcesSection();
    };

    // 2. Manga & Novel Script Sources
    const matchFilter = (src) => !q || matchBilingual(src.name, q) || matchBilingual(src.baseUrl, q);
    const mangaSrcs = state.sources.filter((x) => x.itemType === 0 && matchFilter(x));
    const novelSrcs = state.sources.filter((x) => x.itemType === 2 && matchFilter(x));

    $('manga-src-count').textContent = `${mangaSrcs.length} 個來源`;
    $('novel-src-count').textContent = `${novelSrcs.length} 個來源`;

    const buildRows = (list) => {
      if (list.length === 0) {
        return `<div style="padding:18px;text-align:center" class="muted">無符合來源（可點右上角 ↻ 同步或 ＋ 倉庫）</div>`;
      }
      return list
        .map((src) => {
          const isBuiltin = String(src.sourceCodeUrl || '').startsWith('builtin://');
          const tag = isBuiltin
            ? '<span class="status-tag builtin">內建直通</span>'
            : src.hasCloudflare
              ? '<span class="status-tag warn">CF</span>'
              : '<span class="status-tag ok">直通</span>';
          return `
            <button class="source-row online-src-row" data-sid="${src.id}" type="button">
              <img class="source-row-icon" src="${escapeAttr(src.iconUrl || '/apple-touch-icon.png')}" onerror="this.src='/apple-touch-icon.png'" />
              <div class="source-row-body">
                <div class="source-row-name"><span>${escapeHtml(src.name)}</span>${tag}</div>
                <div class="source-row-sub">${escapeHtml(src.baseUrl || '')} · v${escapeHtml(src.version || '1.0')}</div>
              </div>
              <span class="chevron">›</span>
            </button>`;
        })
        .join('');
    };

    $('manga-source-list').innerHTML = buildRows(mangaSrcs);
    $('novel-source-list').innerHTML = buildRows(novelSrcs);

    document.querySelectorAll('.online-src-row').forEach((row) => {
      row.onclick = () => {
        const src = state.sources.find((x) => String(x.id) === row.dataset.sid);
        if (src) enterOnlineSource(src);
      };
    });
  }

  // --- Global Multi-Source Search (Drive pinned first + top Online sources, auto Trad/Simp) ---
  async function runGlobalSearch(rawQuery) {
    const query = String(rawQuery || '').trim();
    const panel = $('global-search-panel');
    const body = $('global-search-body');
    const titleEl = $('global-search-title');
    if (!query) {
      if (panel) panel.classList.add('hidden');
      return;
    }
    const seq = ++state.globalSearchSeq;
    state.globalSearchGroups = [];
    if (panel) panel.classList.remove('hidden');
    if (titleEl) titleEl.textContent = `🔍 全站搜尋「${query}」中...`;
    if (body) body.innerHTML = '<div class="muted">正在同時搜尋 Google Drive 與主力線上來源...</div>';

    try { await ensureOpenCC(); } catch (_) {}
    if (seq !== state.globalSearchSeq) return;

    const renderGroups = (doneCount, totalCount) => {
      if (seq !== state.globalSearchSeq || !body) return;
      if (titleEl) {
        titleEl.textContent = doneCount < totalCount
          ? `🔍 搜尋「${query}」(${doneCount}/${totalCount})...`
          : `🔍 「${query}」全站搜尋結果`;
      }
      if (state.globalSearchGroups.length === 0) {
        body.innerHTML = doneCount < totalCount
          ? '<div class="muted">正在等待線上來源回應...</div>'
          : '<div class="muted">找不到符合的作品（可嘗試簡短關鍵字）。</div>';
        return;
      }
      body.innerHTML = state.globalSearchGroups
        .map((g, gi) => {
          if (g.kind === 'drive') {
            return `
              <div class="global-src-group">
                <div class="global-src-head">
                  <span style="color:var(--ok)">⚡ Google Drive 雲端已有 (${g.series.length})</span>
                  <span class="status-tag ok">零延遲秒開</span>
                </div>
                <div class="global-strip">
                  ${g.series.map((ser, si) => `
                    <div class="book-card g-drive-card" data-gi="${gi}" data-si="${si}">
                      <div class="cover-wrap">
                        <img src="${escapeAttr(bookCoverURL(ser.coverBookId))}" loading="lazy" decoding="async" onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />
                        <div class="cover-fallback" style="display:none">${escapeHtml(ser.title)}</div>
                        <span class="badge ${ser.type}">雲端</span>
                      </div>
                      <div class="book-title">${escapeHtml(ser.title)}</div>
                    </div>`).join('')}
                </div>
              </div>`;
          }
          return `
            <div class="global-src-group">
              <div class="global-src-head">
                <span>${g.source.itemType === 0 ? '📖' : '📚'} ${escapeHtml(g.source.name)} (${g.items.length})</span>
                <span class="muted-xs">${escapeHtml(g.usedQuery !== query ? '已轉 ' + g.usedQuery : '')}</span>
              </div>
              <div class="global-strip">
                ${g.items.slice(0, 12).map((it, ii) => {
                  const imgSrc = proxyImg(it.imageUrl, g.source.id, g.source.baseUrl ? g.source.baseUrl + '/' : '');
                  return `
                    <div class="book-card g-online-card" data-gi="${gi}" data-ii="${ii}">
                      <div class="cover-wrap">
                        ${imgSrc ? `<img src="${escapeAttr(imgSrc)}" loading="lazy" onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />` : ''}
                        <div class="cover-fallback" style="${imgSrc ? 'display:none' : ''}">${escapeHtml(it.name)}</div>
                        <span class="badge ${g.source.itemType === 0 ? 'manga' : 'novel'}">${g.source.itemType === 0 ? '漫畫' : '小說'}</span>
                      </div>
                      <div class="book-title">${escapeHtml(it.name)}</div>
                    </div>`;
                }).join('')}
              </div>
            </div>`;
        })
        .join('');

      body.querySelectorAll('.g-drive-card').forEach((card) => {
        card.onclick = () => {
          const g = state.globalSearchGroups[Number(card.dataset.gi)];
          const ser = g && g.series[Number(card.dataset.si)];
          if (ser) openDriveSeriesDetail(ser);
        };
      });
      body.querySelectorAll('.g-online-card').forEach((card) => {
        card.onclick = () => {
          const g = state.globalSearchGroups[Number(card.dataset.gi)];
          const it = g && g.items[Number(card.dataset.ii)];
          if (g && it) openOnlineDetail(g.source, it);
        };
      });
    };

    // 1. Instant Google Drive search (merged series!)
    const matchedDriveBooks = state.books.filter((b) => matchBilingual(b.title, query) || matchBilingual(b.folderPath, query));
    const driveSeries = buildMergedDriveSeries(matchedDriveBooks);
    if (driveSeries.length > 0) {
      state.globalSearchGroups.push({ kind: 'drive', series: driveSeries });
    }

    // 2. Pick top reliable online sources (cap to 6, concurrency 2 to protect 256MB RAM)
    const priorityOrder = ['1827634460', '999000001'];
    const sortedSources = state.sources.slice().sort((a, b) => {
      const pa = priorityOrder.indexOf(String(a.id));
      const pb = priorityOrder.indexOf(String(b.id));
      if (pa !== -1 || pb !== -1) return (pa === -1 ? 99 : pa) - (pb === -1 ? 99 : pb);
      if (Boolean(a.hasCloudflare) !== Boolean(b.hasCloudflare)) return a.hasCloudflare ? 1 : -1;
      return 0;
    });
    const targets = sortedSources.slice(0, 6);
    let done = 0;
    renderGroups(0, targets.length);

    const searchOneSource = async (src) => {
      const prefSimp = sourcePrefersSimplified(src);
      const qTrad = toTrad(query);
      const qSimp = toSimp(query);
      const primaryQ = prefSimp ? (qSimp || query) : (qTrad || query);
      const altQ = prefSimp ? (qTrad !== primaryQ ? qTrad : '') : (qSimp !== primaryQ ? qSimp : '');
      try {
        const res = await api(`/api/sources/${src.id}/browse?mode=search&page=1&q=${encodeURIComponent(primaryQ)}`);
        let list = res.list || [];
        let usedQ = primaryQ;
        if (list.length === 0 && altQ && seq === state.globalSearchSeq) {
          const res2 = await api(`/api/sources/${src.id}/browse?mode=search&page=1&q=${encodeURIComponent(altQ)}`);
          if ((res2.list || []).length > 0) {
            list = res2.list;
            usedQ = altQ;
          }
        }
        if (seq === state.globalSearchSeq && list.length > 0) {
          state.globalSearchGroups.push({ kind: 'online', source: src, items: list, usedQuery: usedQ });
        }
      } catch (_) {}
      done++;
      renderGroups(done, targets.length);
    };

    // Run with concurrency 2
    const queue = targets.slice();
    const workers = [0, 1].map(async () => {
      while (queue.length > 0 && seq === state.globalSearchSeq) {
        const src = queue.shift();
        if (src) await searchOneSource(src);
      }
    });
    await Promise.all(workers);
  }

  // --- 2B. Drive Source Browser ---
  function renderDriveSetupBanner() {
    const el = $('drive-setup-banner');
    const s = state.stats || {};
    if (s.driveConfigured || s.localConfigured) {
      if (s.lastError) {
        el.innerHTML = `<strong>⚠️ 掃描錯誤</strong><br><span class="error-text">${escapeHtml(s.lastError)}</span>`;
        el.classList.remove('hidden');
      } else {
        el.classList.add('hidden');
      }
      return;
    }
    el.innerHTML = `
      <strong>🛠️ 尚未連接 Google Drive</strong><br>
      1. <code>service-account.json</code>：${s.driveHasKey ? '✅ 已載入' : '⬜ 未找到'}<br>
      2. <code>GDRIVE_FOLDER_ID</code>：${s.driveFolderID ? '✅ 已設定' : '⬜ 未填寫'}
    `;
    el.classList.remove('hidden');
  }

  function formatLabelForDrive(fmt) {
    switch (fmt) {
      case 'epub': return '📕 EPUB';
      case 'md-folder': return '🗂️ MD 分章';
      case 'md': return '📝 MD 單檔';
      case 'txt': return '📄 TXT';
      case 'cbz': return '📖 CBZ';
      case 'folder': return '🖼️ 圖夾';
      case 'audio-folder': return '🎧 有聲書';
      default: return String(fmt || '').toUpperCase();
    }
  }

  function parseDriveVolumeOrder(b) {
    const raw = b.title || '';
    const mVol = /_第(\d+(?:\.\d+)?)(卷|冊|集|部)([^_]*)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i.exec(raw);
    if (mVol) {
      const num = parseFloat(mVol[1]);
      const sub = (mVol[3] || '').trim();
      const subRank = sub === '' ? 0 : sub === '上' || sub === '前篇' ? 1 : sub === '中' ? 2 : sub === '下' || sub === '後篇' ? 3 : 4;
      const partNum = mVol[4] ? Number(mVol[4]) : mVol[5] ? Number(mVol[5]) : 0;
      const chStart = mVol[6] ? Number(mVol[6]) : partNum;
      return { group: 1, num, subRank, sub, chStart };
    }
    const mEp = /_(Ep|Alter)\.(\d+(?:\.\d+)?)(?:_(?:p(\d+)|(\d+)))?$/i.exec(raw);
    if (mEp) {
      const isAlter = mEp[1].toLowerCase() === 'alter';
      const partNum = mEp[3] ? Number(mEp[3]) : mEp[4] ? Number(mEp[4]) : 0;
      return { group: isAlter ? 3 : 1, num: parseFloat(mEp[2]), subRank: partNum, sub: mEp[1], chStart: 0 };
    }
    const mShort = /_(結|新)(\d+)(?:_(\d+))?$/i.exec(raw);
    if (mShort) {
      return { group: 3, num: (mShort[1] === '新' ? 100 : 0) + Number(mShort[2]), subRank: mShort[3] ? Number(mShort[3]) : 0, sub: mShort[1], chStart: 0 };
    }
    const mCh = /_ch(\d+)-(\d+)$/i.exec(raw);
    if (mCh) {
      return { group: 2, num: Number(mCh[1]), subRank: 0, sub: '', chStart: Number(mCh[1]) };
    }
    const mExtra = /_(前日譚[^_]*|SSS短篇集|SS短篇集|短篇集[^_]*|生賀短篇|外[傳传][^_]*|番外[^_]*|Web番外.*|Special book|特典[^_]*|單行本|Web版)(?:_(?:p(\d+)|(\d+)))?$/i.exec(raw);
    if (mExtra) {
      const seq = mExtra[2] ? Number(mExtra[2]) : mExtra[3] ? Number(mExtra[3]) : 0;
      const partRank = /〈上〉|（上）|\(上\)/.test(mExtra[1]) ? 1 : /〈中〉|（中）|\(中\)/.test(mExtra[1]) ? 2 : /〈下〉|（下）|\(下\)/.test(mExtra[1]) ? 3 : 0;
      return { group: 3, num: 900, subRank: partRank * 1000 + seq, sub: mExtra[1], chStart: 0 };
    }
    return { group: 0, num: 0, subRank: 0, sub: raw, chStart: 0 };
  }

  function compareDriveVolumeBooks(a, b) {
    const oa = parseDriveVolumeOrder(a);
    const ob = parseDriveVolumeOrder(b);
    if (oa.group !== ob.group) return oa.group - ob.group;
    if (oa.num !== ob.num) return oa.num - ob.num;
    if (oa.subRank !== ob.subRank) return oa.subRank - ob.subRank;
    if (oa.chStart !== ob.chStart) return oa.chStart - ob.chStart;
    return (a.title || '').localeCompare(b.title || '', 'zh-Hant', { numeric: true });
  }

  function extractDriveBookMeta(b) {
    const rawTitle = b.title || '未命名';
    let cleanTitle = rawTitle;
    let chunkLabel = '';

    const volMatch = /^(.*?)_第(\d+(?:\.\d+)?)(卷|冊|集|部)([^_]*)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i.exec(rawTitle);
    const epMatch = !volMatch && /^(.*?)_(Ep|Alter)\.(\d+(?:\.\d+)?)(?:_(?:p(\d+)|(\d+)))?$/i.exec(rawTitle);
    const extraVolMatch = !volMatch && !epMatch && /^(.*?)_(前日譚[^_]*|SSS短篇集|SS短篇集|短篇集[^_]*|生賀短篇|外[傳传][^_]*|番外[^_]*|Web番外.*|Special book|特典[^_]*|單行本|[結新]\d+|Web版|文庫版|書籍版)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i.exec(rawTitle);
    const chunkMatch = !volMatch && !epMatch && !extraVolMatch && /^(.*?)_ch(\d+)-(\d+)$/i.exec(rawTitle);

    if (volMatch) {
      cleanTitle = volMatch[1].trim();
      const numStr = volMatch[2].includes('.') ? String(parseFloat(volMatch[2])) : String(Number(volMatch[2]));
      const sub = (volMatch[4] || '').trim();
      chunkLabel = `第 ${numStr} ${volMatch[3]}${sub}`;
      if (volMatch[5]) chunkLabel += ` (Part ${Number(volMatch[5])})`;
      else if (volMatch[6]) chunkLabel += ` (${Number(volMatch[6])})`;
      else if (volMatch[7] && volMatch[8]) chunkLabel += `（第 ${Number(volMatch[7])} ~ ${Number(volMatch[8])} 章）`;
    } else if (epMatch) {
      cleanTitle = epMatch[1].trim();
      const numStr = epMatch[3].includes('.') ? String(parseFloat(epMatch[3])) : String(Number(epMatch[3]));
      const part = epMatch[4] ? ` (Part ${Number(epMatch[4])})` : epMatch[5] ? ` (${Number(epMatch[5])})` : '';
      chunkLabel = `${epMatch[2]}.${numStr}${part}`;
    } else if (extraVolMatch) {
      cleanTitle = extraVolMatch[1].trim();
      chunkLabel = extraVolMatch[2].trim().replace(/_/g, ' ');
      if (extraVolMatch[3]) chunkLabel += ` (Part ${Number(extraVolMatch[3])})`;
      else if (extraVolMatch[4]) chunkLabel += ` ${Number(extraVolMatch[4])}`;
      else if (extraVolMatch[5] && extraVolMatch[6]) chunkLabel += `（第 ${Number(extraVolMatch[5])} ~ ${Number(extraVolMatch[6])} 章）`;
    } else if (chunkMatch) {
      cleanTitle = chunkMatch[1].trim();
      chunkLabel = `第 ${Number(chunkMatch[2])} ~ ${Number(chunkMatch[3])} 章`;
    }

    const segs = (b.folderPath || '').split('/').filter(Boolean);

    let sourceLabel = 'Google Drive';
    let seriesTitle = cleanTitle;

    if (segs.length >= 3 && (segs[0] === '輕小說-EPUB' || segs[0] === '輕小說-MD' || segs[0] === '輕小說' || segs[0] === '漫畫')) {
      sourceLabel = segs[1];
      seriesTitle = segs[2];
    } else if (segs.length === 2 && (segs[0] === '輕小說-EPUB' || segs[0] === '輕小說-MD' || segs[0] === '輕小說' || segs[0] === '漫畫')) {
      sourceLabel = segs[1];
      seriesTitle = cleanTitle;
    } else if (segs.length >= 1) {
      sourceLabel = segs[0];
      if (b.type === 'manga' && segs.length >= 2) seriesTitle = segs[segs.length - 1];
    }
    return { seriesTitle, sourceLabel, cleanTitle, chunkLabel };
  }

  let mergedMemo;
  function buildMergedDriveSeries(books) {
    if (books !== state.books) return computeMergedSeries(books);
    const mode = state.novelPrefs.opencc;
    if (mergedMemo?.books === books && mergedMemo.mode === mode && mergedMemo.converter === openccConverter) return mergedMemo.value;
    const value = computeMergedSeries(books);
    mergedMemo = {books, mode, converter: openccConverter, value};
    return value;
  }
  function computeMergedSeries(books) {
    const seriesMap = new Map();
    for (const b of books) {
      const meta = extractDriveBookMeta(b);
      const mergeGroup = b.type === 'audiobook' ? 'novel' : b.type;
      const normKey = mergeGroup + ':' + normTitle(toTrad(meta.seriesTitle));
      let ser = seriesMap.get(normKey);
      if (!ser) {
        ser = {
          key: normKey,
          title: meta.seriesTitle,
          type: mergeGroup,
          coverBookId: b.id,
          variantsMap: new Map(),
          allBooks: [],
        };
        seriesMap.set(normKey, ser);
      }
      ser.allBooks.push(b);
      const vKey = `${meta.sourceLabel}|${b.format}`;
      let variant = ser.variantsMap.get(vKey);
      if (!variant) {
        variant = {
          key: vKey,
          source: meta.sourceLabel,
          format: b.format,
          formatLabel: formatLabelForDrive(b.format),
          books: [],
        };
        ser.variantsMap.set(vKey, variant);
      }
      variant.books.push({ book: b, chunkLabel: meta.chunkLabel, cleanTitle: meta.cleanTitle });
    }

    const out = [];
    for (const ser of seriesMap.values()) {
      const variants = Array.from(ser.variantsMap.values());
      for (const v of variants) {
        v.books.sort((a, b) => compareDriveVolumeBooks(a.book, b.book));
      }
      let latestProg = null;
      let latestBook = null;
      for (const b of ser.allBooks) {
        const p = state.progress[b.id];
        if (p && (!latestProg || new Date(p.updatedAt || 0).getTime() > new Date(latestProg.updatedAt || 0).getTime())) {
          latestProg = p;
          latestBook = b;
        }
      }
      const novelBooks = ser.allBooks.filter((b) => b.type === 'novel');
      const hasNovel = novelBooks.length > 0;
      const hasAudiobook = ser.allBooks.some((b) => b.type === 'audiobook');
      const sortedNovelBooks = [...novelBooks].sort(compareDriveVolumeBooks);
      const primaryNovelBook = hasNovel ? sortedNovelBooks[0] : null;
      // Latest-progress novel volume only (latestBook may be manga/audiobook).
      let latestNovelBook = null;
      let latestNovelProg = null;
      for (const b of novelBooks) {
        const p = state.progress[b.id];
        if (p && (!latestNovelProg || new Date(p.updatedAt || 0).getTime() > new Date(latestNovelProg.updatedAt || 0).getTime())) {
          latestNovelProg = p;
          latestNovelBook = b;
        }
      }
      // Sorted, deduped novel volume entries shared by home/volume selector.
      const novelVolumeEntries = [];
      const seenVolIds = new Set();
      for (const v of variants) for (const x of (v.books || [])) {
        if (!x.book || x.book.type !== 'novel' || seenVolIds.has(x.book.id)) continue;
        seenVolIds.add(x.book.id);
        novelVolumeEntries.push({ book: x.book, label: x.chunkLabel || x.book.title || '未命名' });
      }
      novelVolumeEntries.sort((a, b) => compareDriveVolumeBooks(a.book, b.book));
      out.push({
        key: ser.key,
        title: ser.title,
        type: ser.type,
        hasNovel,
        hasAudiobook,
        novelBooks: sortedNovelBooks,
        novelVolumeEntries,
        latestNovelBook,
        latestNovelProg,
        primaryNovelBook,
        coverBookId: primaryNovelBook ? primaryNovelBook.id : ser.coverBookId,
        variants,
        totalFiles: ser.allBooks.length,
        latestProg,
        latestBook,
      });
    }
    out.sort((a, b) => {
      const ta = a.latestProg ? new Date(a.latestProg.updatedAt || 0).getTime() : 0;
      const tb = b.latestProg ? new Date(b.latestProg.updatedAt || 0).getTime() : 0;
      if (tb !== ta) return tb - ta;
      return a.title.localeCompare(b.title, 'zh-Hant');
    });
    return out;
  }

  function openDriveSeriesDetail(series, initialVariantIdx = 0) {
    cancelLoad('detail');
    state.detailSource = null;
    state.detailItem = null;
    state.detailData = null;
    state.driveDetailSeries = series;
    let vIdx = initialVariantIdx;
    if (initialVariantIdx === 0 && series.latestBook) {
      const found = series.variants.findIndex((v) => v.books.some((x) => x.book.id === series.latestBook.id));
      if (found >= 0) vIdx = found;
    }
    state.driveDetailVariantIdx = Math.max(0, Math.min(vIdx, series.variants.length - 1));
    $('online-detail').classList.remove('hidden');
    if ($('detail-body')) $('detail-body').scrollTop = 0;
    renderDriveSeriesDetail();
  }

  function renderDriveSeriesDetail() {
    const ser = state.driveDetailSeries;
    if (!ser) return;
    const variant = ser.variants[state.driveDetailVariantIdx] || ser.variants[0];
    const primaryBook = (variant.books[0] && variant.books[0].book) || null;
    const coverURL = bookCoverURL(primaryBook ? primaryBook : ser.coverBookId);

    let resumeBook = primaryBook;
    let resumeProg = null;
    for (const entry of variant.books) {
      const p = state.progress[entry.book.id];
      if (p && (!resumeProg || new Date(p.updatedAt || 0).getTime() > new Date(resumeProg.updatedAt || 0).getTime())) {
        resumeProg = p;
        resumeBook = entry.book;
      }
    }

    const favBook = resumeBook || primaryBook;
    const favExists = favBook && favByKey.has(driveFavKey(favBook.id));
    $('detail-topbar-title').textContent = ser.title;
    const topFavBtn = $('detail-fav-btn');
    if (topFavBtn) {
      topFavBtn.textContent = favExists ? '♥ 已收藏' : '♡ 收藏';
      topFavBtn.classList.toggle('favorited', Boolean(favExists));
    }

    const variantPills = ser.variants
      .map((v, i) => `
        <button class="chip drive-var-pill ${i === state.driveDetailVariantIdx ? 'active' : ''}" data-vidx="${i}" type="button">
          ${escapeHtml(v.formatLabel)} · ${escapeHtml(v.source)}${v.books.length > 1 ? ` (${v.books.length})` : ''}
        </button>`)
      .join('');

    const volRows = variant.books
      .map((entry, idx) => {
        const b = entry.book;
        const p = state.progress[b.id];
        const isLast = resumeBook && b.id === resumeBook.id && Boolean(p);
        let rightMeta = formatBytes(b.size);
        if (p && p.total > 0) {
          rightMeta = b.type === 'manga' ? `讀到 ${p.page + 1}/${p.total} 頁` : `第 ${p.chapter + 1}/${p.total} 章`;
        }
        let label = entry.chunkLabel || b.title;
        if (!entry.chunkLabel && normTitle(toTrad(b.title)) === normTitle(toTrad(ser.title))) {
          label = variant.books.length > 1 ? '全本合集' : `${variant.formatLabel} 整本`;
        }
        return `
          <button class="chapter-row drive-vol-row ${isLast ? 'last-read' : ''}" data-bidx="${idx}" type="button">
            <span>${escapeHtml(label)}</span>
            <span class="chapter-date">${escapeHtml(rightMeta)}</span>
          </button>`;
      })
      .join('');

    $('detail-body').innerHTML = `
      <div class="detail-hero-wrap">
        <div class="detail-hero">
          <img class="detail-cover" src="${escapeAttr(coverURL)}" onerror="this.style.visibility='hidden'" />
          <div class="detail-info">
            <div class="detail-title">${escapeHtml(ser.title)}</div>
            <div class="detail-author">☁️ Google Drive · ${ser.variants.length} 個來源／格式 · 共 ${ser.totalFiles} 個檔案</div>
            <div class="detail-tags">
              <span class="detail-tag">${escapeHtml(variant.formatLabel)}</span>
              <span class="detail-tag">${escapeHtml(variant.source)}</span>
            </div>
          </div>
        </div>
      </div>
      <div class="detail-inner">
        <div class="section-header" style="margin-bottom:6px">
          <span>切換來源／格式</span>
        </div>
        <div class="chip-strip" style="margin-bottom:14px">${variantPills}</div>
        <div class="detail-actions">
          ${resumeBook ? `<button id="btn-drive-detail-start" class="btn-primary" style="flex:1" type="button">${resumeBook && resumeBook.type === 'audiobook' ? (resumeProg ? '🎧 繼續收聽' : '🎧 開始收聽') : (resumeProg ? '▶ 繼續閱讀' : '▶ 開始閱讀')}</button>` : ''}
          <button id="btn-drive-detail-fav" class="btn-secondary" type="button">${favExists ? '🏷 管理收藏' : '♡ 加入收藏'}</button>
        </div>
        <div class="section-header">
          <span>${variant.books.length > 1 ? `分卷／章節檔（共 ${variant.books.length} 份）` : '檔案內容'}</span>
        </div>
        <div class="chapter-list">${volRows}</div>
      </div>
    `;

    $('detail-body').querySelectorAll('.drive-var-pill').forEach((btn) => {
      btn.onclick = () => {
        state.driveDetailVariantIdx = Number(btn.dataset.vidx);
        renderDriveSeriesDetail();
      };
    });

    const openDriveBookItem = (b) => {
      if (!b) return;
      if (b.type === 'manga') openDriveManga(b);
      else if (b.type === 'audiobook') openAudiobook(b);
      else openDriveNovel(b);
    };

    const startBtn = $('btn-drive-detail-start');
    if (startBtn) {
      if (resumeBook && resumeBook.type === 'novel') {
        startBtn.onpointerdown = () => prefetchDriveNovelOpen(resumeBook);
      }
      startBtn.onclick = () => openDriveBookItem(resumeBook);
    }

    const favBtn = $('btn-drive-detail-fav');
    if (favBtn && favBook) {
      favBtn.onclick = () => toggleDriveBookFavorite(favBook, ser.title);
    }

    const volListEl = $('detail-body').querySelector('.chapter-list');
    if (volListEl) {
      volListEl.onpointerdown = (e) => {
        const btn = e.target.closest('.drive-vol-row');
        if (!btn) return;
        const entry = variant.books[Number(btn.dataset.bidx)];
        if (entry && entry.book && entry.book.type === 'novel') prefetchDriveNovelOpen(entry.book);
      };
      volListEl.onclick = (e) => {
        const btn = e.target.closest('.drive-vol-row');
        if (!btn) return;
        const entry = variant.books[Number(btn.dataset.bidx)];
        if (entry) openDriveBookItem(entry.book);
      };
    }
  }

  async function toggleDriveBookFavorite(b, displayName = '') {
    const key = driveFavKey(b.id);
    const existing = favByKey.get(key);
    if (existing) {
      openCollectionEditor(existing);
      return;
    }
    const fav = {
      key,
      kind: 'drive',
      bookId: b.id,
      sourceName: 'Google Drive',
      itemType: b.type === 'manga' ? 0 : b.type === 'audiobook' ? 3 : 2,
      name: displayName || b.title,
      categories: state.categories.length > 0 ? [state.categories[0]] : [],
    };
    try {
      const res = await api('/api/favorites', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(fav),
      });
      state.favorites = res.favorites || [];
      rebuildFavIndex();
      syncBootSnapshotFromState();
      if (state.driveDetailSeries && !$('online-detail').classList.contains('hidden')) {
        renderDriveSeriesDetail();
      } else {
        renderDriveBrowser();
      }
      toast('已加入「我的收藏」❤️');
    } catch (err) {
      toast('收藏失敗：' + err.message);
    }
  }

  function renderDriveBrowser() {
    renderDriveSetupBanner();
    const viewBtn = $('btn-drive-view-mode');
    if (viewBtn) {
      viewBtn.textContent = state.driveViewMode === 'merged' ? '📚 合併書庫' : '📁 資料夾';
    }

    const q = state.driveSearch.trim();
    const isFiltering = q !== '' || state.driveType !== 'all';

    let list = state.books.slice();
    if (state.driveType === 'manga') list = list.filter((b) => b.type === 'manga');
    if (state.driveType === 'novel') list = list.filter((b) => b.type === 'novel' || b.type === 'audiobook');
    if (state.driveType === 'audiobook') list = list.filter((b) => b.type === 'audiobook');
    if (q) {
      list = list.filter((b) => matchBilingual(b.title, q) || matchBilingual(b.folderPath, q));
    }

    const folderGrid = $('drive-folder-grid');
    const crumbs = $('drive-breadcrumbs');
    const grid = $('drive-book-grid');

    // Default Merged Series Mode: same book across sources/formats/batches shows as ONE card!
    if (state.driveViewMode === 'merged') {
      folderGrid.classList.add('hidden');
      crumbs.classList.add('hidden');
      const seriesList = buildMergedDriveSeries(isFiltering ? list : state.books);
      if (seriesList.length === 0) {
        grid.innerHTML = '';
        $('drive-empty').classList.remove('hidden');
        return;
      }
      $('drive-empty').classList.add('hidden');
      grid.innerHTML = seriesList
        .map((ser, idx) => {
          const fmts = Array.from(new Set(ser.variants.map((v) =>
            v.format === 'folder' ? '圖夾' : v.format === 'md-folder' ? 'MD夾' : v.format.toUpperCase()
          )));
          const badgeLabel = ser.type === 'novel' && ser.hasNovel ? '小說'
            : ser.type === 'novel' && ser.hasAudiobook ? '🎧 有聲書'
            : fmts.slice(0, 2).join('·');
          let pct = 0;
          let metaText = ser.type === 'novel' && ser.hasNovel
            ? ser.variants.find((v) => v.books.some((x) => x.book.type === 'novel')).source
            : ser.variants.length > 1
            ? `${ser.variants.length} 個來源/格式 · ${ser.totalFiles} 檔`
            : ser.totalFiles > 1
              ? `${ser.variants[0].source} · ${ser.totalFiles} 卷`
              : ser.variants[0].source;
          if (ser.latestProg && ser.latestProg.total > 0 && ser.latestBook) {
            const p = ser.latestProg;
            pct = Math.min(100, Math.round((((ser.type === 'manga' ? p.page : p.chapter) + 1) / p.total) * 100));
            metaText = ser.type === 'manga'
              ? `${p.page + 1}/${p.total} 頁 · ${ser.variants.length > 1 ? ser.variants.length + '版本' : ser.variants[0].source}`
              : `第 ${p.chapter + 1}/${p.total} 章 · ${ser.totalFiles > 1 ? ser.totalFiles + '卷' : ser.variants[0].source}`;
          }
          return `
            <div class="book-card drive-series-card" data-sidx="${idx}">
              <div class="cover-wrap">
                <img src="${escapeAttr(bookCoverURL(ser.coverBookId))}" loading="lazy" decoding="async"
                     onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />
                <div class="cover-fallback" style="display:none">${escapeHtml(ser.title)}</div>
                <span class="badge ${ser.type}">${escapeHtml(badgeLabel)}</span>
                ${ser.type === 'novel' && ser.hasNovel && ser.hasAudiobook ? '<span class="audio-tag-badge">🎧 有聲書</span>' : ''}
                ${ser.type === 'manga' && ser.variants.length > 1 ? `<span class="pin-badge" style="background:rgba(52,211,153,0.92);color:#042f2e">${ser.variants.length}版</span>` : ''}
                ${pct > 0 ? `<div class="progress-bar"><div class="progress-fill" style="width:${pct}%"></div></div>` : ''}
              </div>
              <div class="book-title">${escapeHtml(ser.title)}</div>
              <div class="book-meta">${escapeHtml(metaText)}</div>
            </div>`;
        })
        .join('');

      grid.onpointerdown = (e) => {
        const card = e.target.closest('.drive-series-card');
        const ser = card && seriesList[Number(card.dataset.sidx)];
        if (ser?.primaryNovelBook) prefetchDriveNovelOpen(ser.primaryNovelBook);
    };
    grid.onclick = (e) => {
        const card = e.target.closest('.drive-series-card');
        if (!card) return;
        const ser = seriesList[Number(card.dataset.sidx)];
        if (!ser) return;
        if (ser.type === 'novel' && ser.primaryNovelBook) openNovelHome(ser);
        else openDriveSeriesDetail(ser);
      };
      return;
    }

    let visibleBooks = list;

    if (!isFiltering) {
      const subFolders = new Map();
      visibleBooks = [];
      const prefix = state.driveFolder ? state.driveFolder + '/' : '';
      for (const b of list) {
        const fp = b.folderPath || '';
        if (fp === state.driveFolder) {
          visibleBooks.push(b);
        } else if (state.driveFolder === '' && fp !== '') {
          const top = fp.split('/')[0];
          subFolders.set(top, (subFolders.get(top) || 0) + 1);
        } else if (state.driveFolder !== '' && fp.startsWith(prefix)) {
          const next = fp.slice(prefix.length).split('/')[0];
          const fullNext = prefix + next;
          subFolders.set(fullNext, (subFolders.get(fullNext) || 0) + 1);
        }
      }

      if (state.driveFolder) {
        crumbs.classList.remove('hidden');
        const parts = state.driveFolder.split('/');
        let html = `<button class="crumb-btn" data-path="">🏠 根目錄</button>`;
        let acc = '';
        for (const p of parts) {
          acc = acc ? acc + '/' + p : p;
          html += `<span>/</span><button class="crumb-btn" data-path="${escapeAttr(acc)}">${escapeHtml(p)}</button>`;
        }
        crumbs.innerHTML = html;
        crumbs.querySelectorAll('.crumb-btn').forEach((btn) => {
          btn.onclick = () => { state.driveFolder = btn.dataset.path; renderDriveBrowser(); };
        });
      } else {
        crumbs.classList.add('hidden');
      }

      if (subFolders.size > 0) {
        folderGrid.classList.remove('hidden');
        folderGrid.innerHTML = Array.from(subFolders.entries())
          .map(([fullPath, count]) => `
            <button class="folder-card" data-path="${escapeAttr(fullPath)}" type="button">
              <span style="font-size:1.35rem">📁</span>
              <div style="min-width:0">
                <div class="folder-name">${escapeHtml(fullPath.split('/').pop())}</div>
                <div class="folder-count">${count} 本</div>
              </div>
            </button>`)
          .join('');
        folderGrid.querySelectorAll('.folder-card').forEach((btn) => {
          btn.onclick = () => { state.driveFolder = btn.dataset.path; renderDriveBrowser(); };
        });
      } else {
        folderGrid.classList.add('hidden');
      }
    } else {
      folderGrid.classList.add('hidden');
      crumbs.classList.add('hidden');
    }

    if (visibleBooks.length === 0 && folderGrid.classList.contains('hidden')) {
      grid.innerHTML = '';
      $('drive-empty').classList.remove('hidden');
      return;
    }

    $('drive-empty').classList.add('hidden');
    grid.innerHTML = visibleBooks
      .map((b) => {
        const isFav = favByKey.has(driveFavKey(b.id));
        const prog = state.progress[b.id];
        let pct = 0;
        let progText = formatBytes(b.size);
        if (prog && prog.total > 0) {
          pct = Math.min(100, Math.round((((b.type === 'manga' ? prog.page : prog.chapter) + 1) / prog.total) * 100));
          progText = b.type === 'manga' ? `${prog.page + 1}/${prog.total} 頁` : `第 ${prog.chapter + 1}/${prog.total} 章`;
        }
        const badgeLabel =
          b.format === 'folder' ? '圖夾' : b.format === 'md-folder' ? 'MD夾' : b.format.toUpperCase();
        return `
          <div class="book-card drive-card" data-id="${escapeAttr(b.id)}">
            <div class="cover-wrap">
              <img src="${escapeAttr(bookCoverURL(b))}" loading="lazy" decoding="async"
                   onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />
              <div class="cover-fallback" style="display:none">${escapeHtml(b.title)}</div>
              <span class="badge ${b.type}">${badgeLabel}</span>
              <button class="card-action-btn drive-fav-btn ${isFav ? 'favorited' : ''}" data-id="${escapeAttr(b.id)}" type="button" title="加入個人化收藏">${isFav ? '♥' : '♡'}</button>
              ${pct > 0 ? `<div class="progress-bar"><div class="progress-fill" style="width:${pct}%"></div></div>` : ''}
            </div>
            <div class="book-title">${escapeHtml(b.title)}</div>
            <div class="book-meta">${escapeHtml(progText)}</div>
          </div>`;
      })
      .join('');

    grid.onpointerdown = (e) => {
      const card = e.target.closest('.drive-card');
      if (!card) return;
      const b = bookById.get(card.dataset.id);
      if (b && b.type === 'novel') prefetchDriveNovelOpen(b);
    };
    grid.onclick = (e) => {
      const favBtn = e.target.closest('.drive-fav-btn');
      if (favBtn) {
        e.stopPropagation();
        const b = bookById.get(favBtn.dataset.id);
        if (b) toggleDriveBookFavorite(b);
        return;
      }
      const card = e.target.closest('.drive-card');
      if (card) {
        const b = bookById.get(card.dataset.id);
        if (!b) return;
        if (b.type === 'manga') openDriveManga(b);
        else if (b.type === 'audiobook') openAudiobook(b);
        else openDriveNovel(b);
      }
    };
  }

  // --- 2C. Online Script Source Browser ---
  function enterOnlineSource(src) {
    state.activeSource = src;
    state.sourceSubView = 'online';
    state.onlineMode = 'popular';
    state.onlineQuery = '';
    state.onlinePage = 1;
    state.onlineItems = [];
    $('online-search-input').value = '';
    $('online-source-title').textContent = src.name;
    document.querySelectorAll('[data-omode]').forEach((b) => b.classList.toggle('active', b.dataset.omode === 'popular'));
    renderSourcesSection();
    loadOnlineBrowse(false);
  }

  function normTitle(s) {
    return String(s || '')
      .toLowerCase()
      .replace(/[\s\p{P}\p{S}_\-～~・·:：!！?？()（）【】\[\]《》「」]/gu, '');
  }

  // Finds a matching book (or archived series folder) in Google Drive / Local Archived library
  function findCloudMatch(bookName, itemType) {
    const target = normTitle(bookName);
    if (!target || target.length < 2) return null;
    const wantType = itemType === 0 ? 'manga' : 'novel';
    // 1. Exact or substring match on book title
    for (const b of state.books) {
      if (b.type !== wantType) continue;
      const bt = normTitle(b.title);
      if (bt && (bt === target || bt.includes(target) || target.includes(bt))) {
        return { kind: 'book', book: b };
      }
    }
    // 2. Folder path match (e.g. Archived/漫畫/<bookName>/001.cbz)
    for (const b of state.books) {
      if (b.type !== wantType || !b.folderPath) continue;
      const fp = normTitle(b.folderPath);
      if (fp && fp.includes(target)) {
        return { kind: 'folder', folderPath: b.folderPath, firstBook: b };
      }
    }
    return null;
  }

  function openCloudMatch(match) {
    if (!match) return;
    ['detail', 'manga', 'novel', 'chapter'].forEach(cancelLoad);
    clearTimeout(archivePollTimer);
    $('online-detail').classList.add('hidden');
    $('manga-reader').classList.add('hidden');
    $('novel-reader').classList.add('hidden');
    if (match.kind === 'book') {
      if (match.book.type === 'manga') openDriveManga(match.book);
      else openDriveNovel(match.book);
    } else if (match.kind === 'folder') {
      switchTab('sources');
      state.sourceSubView = 'drive';
      state.driveFolder = match.folderPath;
      renderSourcesSection();
      toast('已切換至雲端書庫資料夾 ☁️');
    }
  }

  function renderVerifyActionCard(src, errMsg, targetUrl = '', bookName = '') {
    const openUrl = targetUrl || (src && src.baseUrl) || '';
    const cloudMatch = bookName ? findCloudMatch(bookName, src ? src.itemType : 2) : null;
    return `
      <div class="verify-card">
        <div class="error-text" style="font-weight:600">⚠️ ${escapeHtml(errMsg)}</div>
        <div class="muted" style="margin-top:4px;font-size:0.8rem">
          ${cloudMatch
            ? '偵測到你的雲端書庫裡已經有這本書，可直接轉接雲端高速閱讀！'
            : '可直接用瀏覽器開啟原網站驗證，或從詳情頁點「☁️ 爬進雲端」改走雲端高速來源。'}
        </div>
        <div class="verify-actions">
          ${cloudMatch ? `<button class="btn-emerald btn-switch-cloud" type="button">⚡ 轉接雲端書庫秒開</button>` : ''}
          ${safeHttpUrl(openUrl) ? `<a class="btn-primary btn-compact btn-link" href="${escapeAttr(safeHttpUrl(openUrl))}" target="_blank" rel="noopener noreferrer">🌐 開啟瀏覽器驗證</a>` : ''}
          <button class="btn-secondary btn-compact btn-open-verify-prefs" type="button">🔑 貼上 Cookie / 設定</button>
        </div>
      </div>`;
  }

  function bindVerifyCardHandlers(container, src, bookName = '') {
    const btn = container.querySelector('.btn-open-verify-prefs');
    if (btn) btn.onclick = () => openSourcePrefsModal(src);
    const sw = container.querySelector('.btn-switch-cloud');
    if (sw && bookName) {
      sw.onclick = () => {
        const m = findCloudMatch(bookName, src ? src.itemType : 2);
        if (m) openCloudMatch(m);
      };
    }
  }

  async function loadOnlineBrowse(append = false) {
    const request = beginLoad('browse');
    const src = state.activeSource;
    if (!src) return;
    if (!append) {
      state.onlinePage = 1;
      state.onlineItems = [];
      $('online-grid').innerHTML = '';
      $('btn-online-more').classList.add('hidden');
    }
    $('online-status').textContent = `正在從 ${src.name} 載入第 ${state.onlinePage} 頁...`;

    try {
      let effectiveQuery = state.onlineQuery;
      let altQuery = '';
      let convertedHint = '';
      if (state.onlineMode === 'search' && state.onlineQuery) {
        try { await ensureOpenCC(); } catch (_) {}
        if (request.stale()) return;
        const prefSimp = sourcePrefersSimplified(src);
        const qTrad = toTrad(state.onlineQuery);
        const qSimp = toSimp(state.onlineQuery);
        if (prefSimp) {
          effectiveQuery = qSimp || state.onlineQuery;
          altQuery = qTrad !== effectiveQuery ? qTrad : '';
        } else {
          effectiveQuery = qTrad || state.onlineQuery;
          altQuery = qSimp !== effectiveQuery ? qSimp : '';
        }
        if (effectiveQuery !== state.onlineQuery) {
          convertedHint = `（已自動繁簡轉換搜尋：${effectiveQuery}）`;
        }
      }

      const fetchBrowse = async (queryStr) => {
        const q = new URLSearchParams({ mode: state.onlineMode, page: String(state.onlinePage) });
        if (state.onlineMode === 'search') q.set('q', queryStr);
        return api(`/api/sources/${src.id}/browse?` + q.toString(), { signal: request.signal });
      };

      let res = await fetchBrowse(effectiveQuery);
      if (request.stale()) return;
      let list = res.list || [];

      // Automatic fallback to opposite script (Trad <-> Simp) if primary search returned 0 results on page 1
      if (state.onlineMode === 'search' && !append && list.length === 0 && altQuery) {
        $('online-status').textContent = `嘗試以另一字體搜尋「${altQuery}」...`;
        try {
          const res2 = await fetchBrowse(altQuery);
          if (request.stale()) return;
          if ((res2.list || []).length > 0) {
            res = res2;
            list = res2.list || [];
            convertedHint = `（已自動繁簡轉換搜尋：${altQuery}）`;
          }
        } catch (_) {}
        if (request.stale()) return;
      }

      state.onlineHasNext = Boolean(res.hasNextPage);
      state.onlineItems = append ? state.onlineItems.concat(list) : list;

      $('online-status').textContent =
        state.onlineItems.length > 0
          ? `${src.name} · 已載入 ${state.onlineItems.length} 部作品 ${convertedHint}`
          : `找不到作品 ${convertedHint}（若有驗證或登入需求，可點右上角 ⚙ 設定開啟原網站）`;

      renderOnlineGrid();
      $('btn-online-more').classList.toggle('hidden', !state.onlineHasNext);
      refreshStats();
    } catch (e) {
      if (request.stale()) return;
      $('online-status').innerHTML = renderVerifyActionCard(src, e.message);
      const btn = $('online-status').querySelector('.btn-open-verify-prefs');
      if (btn) btn.onclick = () => openSourcePrefsModal(src);
    }
  }

  function renderOnlineGrid() {
    const src = state.activeSource;
    const grid = $('online-grid');
    const typeCls = src.itemType === 0 ? 'manga' : 'novel';
    grid.innerHTML = state.onlineItems
      .map((item, idx) => {
        const imgSrc = proxyImg(item.imageUrl, src.id, src.baseUrl ? src.baseUrl + '/' : '');
        const isFav = favByKey.has(onlineFavKey(src, item));
        return `
          <div class="book-card" data-idx="${idx}">
            <div class="cover-wrap">
              ${imgSrc ? `<img src="${escapeAttr(imgSrc)}" loading="lazy" decoding="async" onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />` : ''}
              <div class="cover-fallback" style="${imgSrc ? 'display:none' : ''}">${escapeHtml(item.name)}</div>
              <span class="badge ${typeCls}">${src.itemType === 0 ? '漫畫' : '小說'}</span>
              ${isFav ? '<span class="pin-badge" style="background:rgba(244,63,94,0.9);color:#fff">♥</span>' : ''}
            </div>
            <div class="book-title">${escapeHtml(item.name)}</div>
          </div>`;
      })
      .join('');

    grid.onclick = (e) => {
      const card = e.target.closest('.book-card');
      if (!card) return;
      const item = state.onlineItems[Number(card.dataset.idx)];
      if (item) openOnlineDetail(src, item);
    };
  }

  // ==================== TAB 3: 設定與效能儀表板 ====================
  function renderSettings() {
    const s = state.stats || {};
    const tun = s.tunnel || {};
    const defaultProfileUrl = (tun.connected && tun.url) ? tun.url : window.location.origin;

    const tunBadge = !tun.enabled
      ? '⚪ 未啟用'
      : tun.connected
        ? (tun.mode === 'funnel' ? '🌍 Funnel 公開 HTTPS' : tun.mode === 'tailnet-https' ? '🔒 Tailnet HTTPS' : '🟢 Tailnet HTTP')
        : tun.mode === 'error'
          ? '❌ ' + escapeHtml(tun.error || '')
          : '⏳ 連線中...';

    $('settings-body').innerHTML = `
      <div class="settings-version">CloudReader v${APP_ASSET_VERSION}</div>
      <div class="stat-grid">
        <div class="stat-box">
          <div class="stat-label">首屏載入 / 雲端同步</div>
          <div class="stat-val" style="color:var(--ok)">${firstPaintMs !== null ? `${firstPaintMs} ms` : '--'} / ${syncMs !== null ? `${syncMs} ms` : '--'}</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">Go 記憶體 (Alloc / Sys)</div>
          <div class="stat-val" style="color:var(--ok)">${s.allocMB ?? '--'} / ${s.sysMB ?? '--'} MB</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">JS 腳本引擎</div>
          <div class="stat-val">${s.pluginRunnerActive ? '🟢 運行中' : '⚪ 休眠 (0 MB)'}</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">Drive Range / 收藏·雲端</div>
          <div class="stat-val">${s.driveRangeCalls ?? 0} 次 · ${state.favorites.length}/${s.bookCount ?? 0}</div>
        </div>
      </div>

      <div class="settings-card">
        <div style="font-weight:700;margin-bottom:6px">🛡️ Tailscale 穿透狀態</div>
        <div style="font-size:0.9rem">${tunBadge}</div>
        ${safeHttpUrl(tun.url) ? `<div style="margin-top:6px;word-break:break-all"><a href="${escapeAttr(safeHttpUrl(tun.url))}" style="color:var(--accent-2)">${escapeHtml(tun.url)}</a></div>` : ''}
      </div>

      <div class="settings-card">
        <div style="font-weight:700;margin-bottom:6px">📲 安裝 iPhone 全螢幕描述檔（.mobileconfig）</div>
        <p class="muted" style="margin:0 0 10px">用 iPhone Safari 下載後到「設定 → 已下載描述檔」安裝，無網址列、永不掉簽。</p>
        <input id="profile-url-input" type="url" value="${escapeAttr(defaultProfileUrl)}" />
        <button id="btn-download-profile" class="btn-primary" style="width:100%;margin-top:10px" type="button">下載 CloudReader.mobileconfig</button>
      </div>

      <div class="settings-card">
        <div class="settings-card-head">
          <div style="font-weight:700">👤 個人化書架與閱讀紀錄（Cookie 獨立不共用）</div>
          <span class="status-tag ok">${state.favorites.length} 部收藏 · ${Object.keys(state.progress || {}).length} 本紀錄</span>
        </div>
        <div class="muted" style="font-size:0.8rem">
          每個瀏覽器與裝置都有專屬 Cookie 識別碼（<code>cr_uid</code>），各自的收藏書架、書單分類與閱讀進度完全獨立互不覆蓋；想在自己的 iPhone 與電腦同步時，輸入同一組同步碼即可。
        </div>
        <div class="profile-code-box">
          <span id="profile-uid-text">${escapeHtml(state.userId || '載入中...')}</span>
          <button id="btn-copy-uid" class="pill-btn" type="button">📋 複製</button>
        </div>
        <div class="btn-row-grid">
          <button id="btn-switch-uid" class="btn-secondary btn-compact" type="button">🔄 綁定／切換同步碼</button>
          <button id="btn-new-uid" class="btn-secondary btn-compact" type="button">✨ 產生全新身分</button>
        </div>
        ${state.profile && state.profile.hasLegacy ? `
          <button id="btn-import-legacy" class="btn-primary btn-compact" style="width:100%;margin-top:8px" type="button">📥 匯入舊版共用書架與閱讀紀錄到此身分</button>` : ''}
      </div>

      <div class="settings-card">
        <div class="settings-card-head">
          <div style="font-weight:700">🔄 追更排程與未讀檢查</div>
          <button id="btn-toggle-autocheck" class="switch-pill ${state.updateStatus && state.updateStatus.autoEnabled ? 'on' : ''}" type="button">
            ${state.updateStatus && state.updateStatus.autoEnabled ? `每 ${state.updateStatus.intervalHours || 6} 小時自動開` : '自動檢查已關'}
          </button>
        </div>
        <div class="muted" style="font-size:0.8rem">
          預設僅溫和檢查「追更中」分類（每本間隔 2 秒防限流，歸檔時自動讓路）。
          ${state.updateStatus && state.updateStatus.lastRunAt ? `<br>上次檢查：${new Date(state.updateStatus.lastRunAt).toLocaleString()}` : ''}
        </div>
        <div class="btn-row-grid">
          <button id="btn-set-check-tracking" class="btn-primary btn-compact" type="button">🔄 檢查「追更中」</button>
          <button id="btn-set-check-all" class="btn-secondary btn-compact" type="button">📋 檢查全部收藏</button>
        </div>
      </div>

      <div class="settings-card">
        <div class="settings-card-head">
          <div style="font-weight:700">📥 iPhone 離線快取 (PWA)</div>
          <span class="status-tag ok">${state.offlineStats ? `${state.offlineStats.count} 項 · ${state.offlineStats.sizeMB} MB` : '計算中...'}</span>
        </div>
        <div class="muted" style="font-size:0.8rem">閱讀時會自動預抓下 3 章，也可在作品頁點「📥 離線快取 (10章)」供沒網路時閱讀。</div>
        <div class="btn-row-grid">
          <button id="btn-offline-recalc" class="btn-secondary btn-compact" type="button">↻ 重新計算容量</button>
          <button id="btn-offline-clear" class="btn-danger btn-compact" type="button">🗑️ 清除離線快取</button>
        </div>
      </div>

      <div class="settings-card">
        <div class="settings-card-head">
          <div style="font-weight:700">💾 收藏與閱讀進度備份</div>
          <span class="status-tag ${state.backupStatus && state.backupStatus.configured ? 'ok' : 'warn'}">${state.backupStatus && state.backupStatus.configured ? 'Drive 自動備份就緒' : '僅本機下載/還原'}</span>
        </div>
        <div class="muted" style="font-size:0.8rem">
          只備份收藏、分類、閱讀進度、來源倉庫與歸檔紀錄（絕不含密碼或金鑰）。
          ${state.backupStatus && state.backupStatus.lastBackupAt ? `<br>上次雲端備份：${new Date(state.backupStatus.lastBackupAt).toLocaleString()} (${(state.backupStatus.lastSizeKB || 0).toFixed(1)} KB)` : ''}
        </div>
        <div class="btn-row-grid">
          <button id="btn-backup-drive" class="btn-primary btn-compact" type="button">☁️ 立即備份至 Drive</button>
          <button id="btn-backup-download" class="btn-secondary btn-compact" type="button">⬇️ 下載備份 JSON</button>
        </div>
        <button id="btn-backup-restore" class="btn-secondary btn-compact" style="width:100%;margin-top:8px" type="button">⬆️ 選擇備份 JSON 檔案還原</button>
      </div>

      <div class="settings-card">
        <div style="font-weight:700;margin-bottom:6px">📲 iPhone「系統分享選單」一鍵丟給電腦下載</div>
        <div class="muted" style="font-size:0.8rem">
          在 iPhone「捷徑 (Shortcuts)」新建捷徑，開啟「顯示於分享表單」，加入 1 個動作「取得 URL 內容」：<br>
          方法選 <code>POST</code>、主體選 <code>JSON</code>，填入 <code>url = 捷徑輸入</code>、<code>format = epub</code>，並設 Header <code>X-Worker-Secret</code>。
        </div>
        <div class="profile-code-box" style="font-size:0.76rem">
          <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${escapeHtml(defaultProfileUrl)}/api/pc-queue/shortcut</span>
          <button id="btn-copy-shortcut-url" class="pill-btn" type="button">📋 複製網址</button>
        </div>
      </div>

      <div class="source-list">
        <button id="set-manage-cats" class="source-row" type="button">
          <div class="source-row-icon">🏷</div>
          <div class="source-row-body">
            <div class="source-row-name">管理個人化書單分類</div>
            <div class="source-row-sub">${escapeHtml(state.categories.join(' · '))}</div>
          </div>
          <span class="chevron">›</span>
        </button>
        <button id="set-manage-repos" class="source-row" type="button">
          <div class="source-row-icon">📦</div>
          <div class="source-row-body">
            <div class="source-row-name">管理 Mangayomi JS 腳本倉庫</div>
            <div class="source-row-sub">已設定 ${state.repos.length} 個倉庫網址</div>
          </div>
          <span class="chevron">›</span>
        </button>
        <button id="set-pc-queue" class="source-row" type="button">
          <div class="source-row-icon">🖥️</div>
          <div class="source-row-body">
            <div class="source-row-name">家用電腦下載派單佇列（POST 遠端抓書）</div>
            <div class="source-row-sub">派給台灣家用電腦高速下載直傳 Google Drive，或貼網址直接派單</div>
          </div>
          <span class="chevron">›</span>
        </button>
        <button id="set-archive-jobs" class="source-row" type="button">
          <div class="source-row-icon">📥</div>
          <div class="source-row-body">
            <div class="source-row-name">查看「爬進雲端」歸檔任務</div>
            <div class="source-row-sub">${s.driveUploadReady ? 'Google Drive 自動上傳橋接已就緒 ✅' : '目前歸檔至伺服器本地書庫（可設定 Apps Script 直傳 Drive）'}</div>
          </div>
          <span class="chevron">›</span>
        </button>
        <button id="set-scan-drive" class="source-row" type="button">
          <div class="source-row-icon">☁️</div>
          <div class="source-row-body">
            <div class="source-row-name">立即掃描 Google Drive 書庫</div>
            <div class="source-row-sub">目前索引 ${s.bookCount ?? 0} 本書 · 快取 ${s.cacheSizeMB ?? 0} MB</div>
          </div>
          <span class="chevron">›</span>
        </button>
      </div>
    `;

    $('btn-download-profile').onclick = () => {
      const u = $('profile-url-input').value.trim();
      if (!u) return;
      window.location.href = `/api/mobileconfig?url=${encodeURIComponent(u)}`;
      toast('正在下載 iPhone 描述檔...');
    };
    const copyUidBtn = $('btn-copy-uid');
    if (copyUidBtn) {
      copyUidBtn.onclick = async () => {
        if (!state.userId) return;
        try {
          await navigator.clipboard.writeText(state.userId);
          toast('已複製你的個人同步碼 📋');
        } catch (_) {
          prompt('請長按複製你的個人同步碼：', state.userId);
        }
      };
    }
    const switchUidBtn = $('btn-switch-uid');
    if (switchUidBtn) {
      switchUidBtn.onclick = async () => {
        const nextId = prompt('輸入要綁定的個人同步碼（6~36 碼英數字、- 或 _，與另一台裝置填同一組即可同步）：', state.userId || '');
        if (!nextId || !nextId.trim()) return;
        try {
          const res = await api('/api/profile/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ userId: nextId.trim() }),
          });
          state.userId = res.userId;
          state.progress = mergeLocalAndServerProgress(res.progress || {}, loadLocalProgressMirror(state.userId));
          if (Array.isArray(res.favorites)) {
            state.favorites = res.favorites;
            rebuildFavIndex();
          }
          if (Array.isArray(res.categories) && res.categories.length > 0) {
            state.categories = res.categories;
          }
          saveLocalProgressMirror(true);
          syncBootSnapshotFromState();
          await refreshProfile();
          renderActiveTab();
          toast(`已切換至個人同步碼：${res.userId}（${state.favorites.length} 部收藏）✅`);
        } catch (e) { toast('切換失敗：' + e.message); }
      };
    }
    const newUidBtn = $('btn-new-uid');
    if (newUidBtn) {
      newUidBtn.onclick = async () => {
        if (!confirm('確定要產生一組全新的個人閱讀與書架識別碼嗎？（舊同步碼仍可隨時輸入切回）')) return;
        try {
          const res = await api('/api/profile/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ userId: '' }),
          });
          state.userId = res.userId;
          state.progress = res.progress || {};
          state.favorites = Array.isArray(res.favorites) ? res.favorites : [];
          rebuildFavIndex();
          state.categories = (Array.isArray(res.categories) && res.categories.length > 0)
            ? res.categories
            : ['追更中', '待看清單', '已看完'];
          saveLocalProgressMirror(true);
          syncBootSnapshotFromState();
          await refreshProfile();
          renderActiveTab();
          toast(`已建立全新獨立身分：${res.userId} ✨`);
        } catch (e) { toast('建立失敗：' + e.message); }
      };
    }
    const impLegBtn = $('btn-import-legacy');
    if (impLegBtn) {
      impLegBtn.onclick = importLegacyProfileData;
    }
    $('btn-toggle-autocheck').onclick = async () => {
      const cur = Boolean(state.updateStatus && state.updateStatus.autoEnabled);
      try {
        const res = await api('/api/updates/config', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ autoEnabled: !cur }),
        });
        state.updateStatus = res.status;
        renderSettings();
        toast(!cur ? '已開啟每 6 小時自動追更檢查 ✅' : '已關閉定時自動追更');
      } catch (e) { toast('切換失敗：' + e.message); }
    };
    $('btn-set-check-tracking').onclick = () => triggerUpdateCheck('追更中');
    $('btn-set-check-all').onclick = () => triggerUpdateCheck('__all__');
    $('btn-offline-recalc').onclick = async () => {
      await computeOfflineCacheStats();
      renderSettings();
      toast('已重新計算離線快取容量');
    };
    $('btn-offline-clear').onclick = () => {
      if (confirm('確定要清除所有 iPhone 離線快取章節與圖片嗎？')) clearOfflineCache();
    };
    $('btn-backup-drive').onclick = async () => {
      toast('正在備份至 Google Drive (_Backup/)...');
      try {
        const res = await api('/api/backup/now', { method: 'POST' });
        state.backupStatus = res.status;
        renderSettings();
        toast('✅ 已備份收藏與進度至 Google Drive！');
      } catch (e) { toast('雲端備份失敗：' + e.message); }
    };
    $('btn-backup-download').onclick = () => {
      window.location.href = '/api/backup/download';
      toast('正在下載備份 JSON...');
    };
    $('btn-backup-restore').onclick = () => {
      const inp = $('backup-file-input');
      inp.value = '';
      inp.click();
    };
    if ($('btn-copy-shortcut-url')) {
      $('btn-copy-shortcut-url').onclick = async () => {
        const u = defaultProfileUrl + '/api/pc-queue/shortcut';
        try { await navigator.clipboard.writeText(u); toast('已複製捷徑 Webhook 網址 📋'); }
        catch (_) { prompt('請複製網址：', u); }
      };
    }
    $('set-manage-cats').onclick = openCategoryManager;
    $('set-manage-repos').onclick = openReposModal;
    if ($('set-pc-queue')) $('set-pc-queue').onclick = openPCQueueModal;
    $('set-archive-jobs').onclick = openArchiveJobsModal;
    $('set-scan-drive').onclick = doDriveScan;
  }

  // ==================== Online Series Detail Overlay ====================
  async function openOnlineDetail(src, item) {
    const request = beginLoad('detail');
    state.detailSource = src;
    state.detailItem = item;
    state.detailData = null;
    state.detailReversed = false;
    $('detail-topbar-title').textContent = item.name || '作品詳情';
    $('online-detail').classList.remove('hidden');
    if ($('detail-body')) $('detail-body').scrollTop = 0;
    updateDetailFavButton();

    const cacheKey = `${src.id}:${item.link}`;
    const cached = onlineDetailCache.get(cacheKey);
    if (cached && Date.now() - cached.ts < 180000) {
      state.detailData = cached.data;
      if (cached.data.name && !item.name) item.name = cached.data.name;
      if (cached.data.imageUrl && !item.imageUrl) item.imageUrl = cached.data.imageUrl;
      renderOnlineDetail();
      return;
    }

    $('detail-body').innerHTML = `<div class="manga-loading">載入作品資訊與章節目錄中...</div>`;

    try {
      const data = await api(`/api/sources/${src.id}/detail?url=${encodeURIComponent(item.link)}`, { signal: request.signal });
      if (request.stale()) return;
      if (onlineDetailCache.size >= 20) {
        onlineDetailCache.delete(onlineDetailCache.keys().next().value);
      }
      onlineDetailCache.set(cacheKey, { data, ts: Date.now() });
      state.detailData = data;
      if (data.name && !item.name) item.name = data.name;
      if (data.imageUrl && !item.imageUrl) item.imageUrl = data.imageUrl;
      // Clear unread red badge & update chapter baseline if this series is in favorites
      const favKey = onlineFavKey(src, item);
      const favObj = state.favorites.find((f) => f.key === favKey);
      const chList = data.chapters || [];
      if (favObj && chList.length > 0 && ((favObj.unreadCount || 0) > 0 || (favObj.totalChapters || 0) !== chList.length)) {
        api('/api/favorites/seen', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ key: favKey, totalChapters: chList.length, latestChapter: chList[0].name || '' }),
        }).then((r) => { if (r && r.favorites) { state.favorites = r.favorites; rebuildFavIndex(); syncBootSnapshotFromState(); } }).catch(() => {});
      }
      renderOnlineDetail();
    } catch (e) {
      if (request.stale()) return;
      $('detail-body').innerHTML = `<div class="detail-inner" style="padding-top:16px">${renderVerifyActionCard(src, e.message, item.link, item.name)}</div>`;
      bindVerifyCardHandlers($('detail-body'), src, item.name);
    }
  }

  function updateDetailFavButton() {
    if (!state.detailSource || !state.detailItem) return;
    const key = onlineFavKey(state.detailSource, state.detailItem);
    const exists = favByKey.has(key);
    const btn = $('detail-fav-btn');
    btn.textContent = exists ? '♥ 已收藏' : '♡ 收藏';
    btn.classList.toggle('favorited', exists);
  }

  function renderOnlineDetail() {
    const src = state.detailSource;
    const item = state.detailItem;
    const d = state.detailData || {};
    const coverURL = proxyImg(d.imageUrl || item.imageUrl, src.id, src.baseUrl ? src.baseUrl + '/' : '');
    const title = d.name || item.name || '未命名';
    const rawChapters = d.chapters || [];
    const chapters = state.detailReversed ? rawChapters.slice().reverse() : rawChapters;
    const key = onlineFavKey(src, item);
    const fav = favByKey.get(key);
    const saved = state.progress['online:' + key];
    const cloudMatch = findCloudMatch(title, src.itemType);

    const genres = (d.genre || []).map((g) => `<span class="detail-tag">${escapeHtml(g)}</span>`).join('');
    $('detail-topbar-title').textContent = title;

    $('detail-body').innerHTML = `
      <div class="detail-hero-wrap">
        ${coverURL ? `<div class="detail-backdrop" style="background-image:url('${escapeAttr(coverURL)}')"></div>` : ''}
        <div class="detail-hero">
          <img class="detail-cover" src="${escapeAttr(coverURL)}" onerror="this.style.visibility='hidden'" />
          <div class="detail-info">
            <div class="detail-title">${escapeHtml(title)}</div>
            <div class="detail-author">${escapeHtml(d.author || '未知作者')} · ${escapeHtml(src.name)}</div>
            <div class="detail-tags">${genres}</div>
          </div>
        </div>
      </div>
      <div class="detail-inner">
        ${cloudMatch ? `
          <div class="cloud-ready-card">
            <div>
              <div style="font-weight:700;color:var(--ok)">☁️ 雲端書庫已有此書</div>
              <div class="muted" style="font-size:0.78rem">不經過原站、零卡頓秒開閱讀</div>
            </div>
            <button id="btn-detail-cloud-open" class="btn-emerald" type="button">直接轉接雲端</button>
          </div>` : ''}
        <div id="detail-archive-status"></div>
        <div class="detail-actions">
          ${rawChapters.length > 0 ? `<button id="btn-detail-start" class="btn-primary" style="flex:1;min-width:130px" type="button">${saved ? '▶ 繼續閱讀' : '▶ 開始閱讀'}</button>` : ''}
          ${rawChapters.length > 0 ? `<button id="btn-detail-offline" class="btn-secondary" type="button">📥 離線快取(10章)</button>` : ''}
          ${rawChapters.length > 0 ? `<button id="btn-detail-archive" class="btn-secondary" type="button">☁️ 爬進雲端</button>` : ''}
          <button id="btn-detail-cat" class="btn-secondary" type="button">${fav ? '🏷 分類' : '♡ 收藏'}</button>
          ${safeHttpUrl(item.link) ? `<a class="btn-secondary" href="${escapeAttr(safeHttpUrl(item.link))}" target="_blank" rel="noopener noreferrer">原網站</a>` : ''}
        </div>
        ${fav && fav.note ? `<div class="setup-card" style="padding:10px 14px;margin-bottom:12px">📝 ${escapeHtml(fav.note)}</div>` : ''}
        ${d.description ? `<div class="detail-desc">${escapeHtml(d.description)}</div>` : ''}
        <div class="section-header">
          <span>章節目錄（共 ${rawChapters.length} 章）</span>
          <button id="btn-detail-reverse" class="pill-btn" type="button">⇅ 正序/倒序</button>
        </div>
        <div class="chapter-list">
          ${chapters
            .map((ch, i) => {
              const origIdx = state.detailReversed ? (rawChapters.length - 1 - i) : i;
              const isLast = saved && saved.chapter === origIdx;
              return `
                <button class="chapter-row ${isLast ? 'last-read' : ''}" data-orig-idx="${origIdx}" type="button">
                  <span>${escapeHtml(ch.name || '章節')}</span>
                  <span class="chapter-date">${isLast ? '上次看到' : ''}</span>
                </button>`;
            })
            .join('')}
        </div>
      </div>
    `;

    $('btn-detail-reverse').onclick = () => {
      state.detailReversed = !state.detailReversed;
      renderOnlineDetail();
    };
    $('btn-detail-cat').onclick = () => handleDetailFavClick();

    const cloudOpenBtn = $('btn-detail-cloud-open');
    if (cloudOpenBtn && cloudMatch) {
      cloudOpenBtn.onclick = () => openCloudMatch(cloudMatch);
    }

    const offlineBtn = $('btn-detail-offline');
    if (offlineBtn) {
      offlineBtn.onclick = () => batchOfflineCacheOnline(src, { ...item, name: title, imageUrl: d.imageUrl || item.imageUrl }, rawChapters, 10);
    }

    const archBtn = $('btn-detail-archive');
    if (archBtn) {
      archBtn.onclick = () => openArchiveModal(src, { ...item, name: title, imageUrl: d.imageUrl || item.imageUrl }, d.author || '', rawChapters);
    }
    pollDetailArchiveJob(title);

    const startBtn = $('btn-detail-start');
    if (startBtn) {
      startBtn.onclick = () => {
        const idx = saved ? Math.min(saved.chapter || 0, rawChapters.length - 1) : rawChapters.length - 1;
        openOnlineChapter(src, { ...item, name: title, imageUrl: d.imageUrl || item.imageUrl }, rawChapters, idx);
      };
    }

    const chListEl = $('detail-body').querySelector('.chapter-list');
    if (chListEl) {
      chListEl.onclick = (e) => {
        const btn = e.target.closest('.chapter-row');
        if (!btn) return;
        const idx = Number(btn.dataset.origIdx);
        openOnlineChapter(src, { ...item, name: title, imageUrl: d.imageUrl || item.imageUrl }, rawChapters, idx);
      };
    }
  }

  async function handleDetailFavClick() {
    if (!state.detailSource || !state.detailItem) return;
    const src = state.detailSource;
    const item = state.detailItem;
    const key = onlineFavKey(src, item);
    const existing = state.favorites.find((f) => f.key === key);
    if (existing) {
      openCollectionEditor(existing);
      return;
    }
    try {
      const fav = {
        key,
        kind: 'online',
        sourceId: src.id,
        sourceName: src.name,
        itemType: src.itemType,
        name: (state.detailData && state.detailData.name) || item.name,
        link: item.link,
        imageUrl: (state.detailData && state.detailData.imageUrl) || item.imageUrl,
        categories: state.categories.length > 0 ? [state.categories[0]] : [],
      };
      const res = await api('/api/favorites', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(fav),
      });
      state.favorites = res.favorites || [];
      rebuildFavIndex();
      syncBootSnapshotFromState();
      updateDetailFavButton();
      renderOnlineDetail();
      toast('已加入「我的收藏」❤️');
    } catch (e) {
      toast('收藏失敗：' + e.message);
    }
  }

  function openOnlineChapter(src, item, chapters, chapterIdx) {
    if (src.itemType === 0) openOnlineMangaChapter(src, item, chapters, chapterIdx);
    else openOnlineNovel(src, item, chapters, chapterIdx);
  }

  // ==================== Manga Reader (Drive + Online + Unscrambler) ====================
  async function openDriveManga(book) {
    const request = beginLoad('manga');
    flushPendingProgress();
    state.mangaKind = 'drive';
    state.mangaBook = book;
    state.mangaOnlineCtx = null;
    state.mangaPages = [];
    state.mangaHudVisible = true;
    $('manga-title').textContent = book.title;
    $('manga-stage').innerHTML = '<div class="manga-loading">載入漫畫中（Google Drive Range 零下載串流）...</div>';
    $('manga-reader').classList.remove('hidden');
    updateMangaHudVisibility();
    updateMangaModeLabel();

    try {
      const data = await api(`/api/books/${encodeURIComponent(book.id)}/manga/pages`, { signal: request.signal });
      if (request.stale()) return;
      state.mangaPages = (data.pages || []).map((p) => ({
        index: p.index,
        url: `/api/books/${encodeURIComponent(book.id)}/manga/page/${p.index}`,
        strips: 0,
      }));
      if (state.mangaPages.length === 0) {
        $('manga-stage').innerHTML = '<div class="manga-loading">沒有可讀取的圖片</div>';
        return;
      }
      const saved = state.progress[book.id];
      state.mangaPageIdx = saved ? Math.min(saved.page || 0, state.mangaPages.length - 1) : 0;
      $('manga-slider').max = String(state.mangaPages.length - 1);
      renderMangaStage();
      updateMangaPrevNextButtons();
    } catch (e) {
      if (request.stale()) return;
      $('manga-stage').innerHTML = `<div class="manga-loading error-text">載入失敗：${escapeHtml(e.message)}</div>`;
    }
  }

  async function openOnlineMangaChapter(src, item, chapters, chapterIdx) {
    const request = beginLoad('manga');
    flushPendingProgress();
    chapterIdx = Math.max(0, Math.min(chapterIdx, chapters.length - 1));
    const ch = chapters[chapterIdx];
    state.mangaKind = 'online';
    state.mangaBook = null;
    state.mangaOnlineCtx = { source: src, item, chapters, chapterIdx };
    state.mangaPages = [];
    state.mangaHudVisible = true;
    $('manga-title').textContent = `${item.name} - ${ch.name}`;
    $('manga-stage').innerHTML = '<div class="manga-loading">正在載入線上漫畫頁...</div>';
    $('manga-reader').classList.remove('hidden');
    updateMangaHudVisibility();
    updateMangaModeLabel();

    try {
      const data = await api(`/api/sources/${src.id}/pages?url=${encodeURIComponent(ch.url)}`, { signal: request.signal });
      if (request.stale()) return;
      state.mangaPages = (data.pages || []).map((p, i) => ({ index: i, url: p.proxyUrl, strips: p.strips || 0 }));
      if (state.mangaPages.length === 0) {
        $('manga-stage').innerHTML = '<div class="manga-loading">本章節未解析到圖片</div>';
        return;
      }
      const bookKey = 'online:' + onlineFavKey(src, item);
      const savedPage = getSavedMangaChapterPage(bookKey, chapterIdx);
      state.mangaPageIdx = Math.min(savedPage, state.mangaPages.length - 1);
      $('manga-slider').max = String(state.mangaPages.length - 1);
      renderMangaStage();
      updateMangaPrevNextButtons();
      saveCurrentMangaProgress(state.mangaPageIdx);
      // Background auto-prefetch next 3 manga chapters into PWA offline cache
      autoPrefetchNextChapters('manga');
    } catch (e) {
      if (request.stale()) return;
      $('manga-stage').innerHTML = `<div style="padding:80px 18px 24px;max-width:520px;margin:0 auto">${renderVerifyActionCard(src, e.message, ch.url, item.name)}</div>`;
      bindVerifyCardHandlers($('manga-stage'), src, item.name);
    }
  }

  function unscrambleStrips(imgEl, strips) {
    if (!strips || strips <= 1 || imgEl.dataset.unscrambled) return;
    imgEl.dataset.unscrambled = '1';
    const w = imgEl.naturalWidth;
    const h = imgEl.naturalHeight;
    if (!w || !h) return;
    const canvas = document.createElement('canvas');
    canvas.width = w;
    canvas.height = h;
    const ctx = canvas.getContext('2d');
    const rem = h % strips;
    const baseH = Math.floor(h / strips);
    let dstY = 0;
    for (let i = 0; i < strips; i++) {
      const sh = i === 0 ? baseH + rem : baseH;
      const srcY = h - dstY - sh;
      ctx.drawImage(imgEl, 0, srcY, w, sh, 0, dstY, w, sh);
      dstY += sh;
    }
    canvas.toBlob((blob) => {
      canvas.width = 0; canvas.height = 0;
      if (blob) {
        const objURL = URL.createObjectURL(blob);
        if (!imgEl.isConnected) { URL.revokeObjectURL(objURL); return; }
        activeBlobURLs.add(objURL);
        imgEl.src = objURL;
      }
    }, 'image/jpeg', 0.92);
  }

  function mangaPageURL(idx) { return state.mangaPages[idx] ? state.mangaPages[idx].url : ''; }

  function prefetchManga(startIdx) {
    for (let i = startIdx + 1; i <= Math.min(startIdx + 3, state.mangaPages.length - 1); i++) {
      const url = mangaPageURL(i);
      if (!url || prefetched.has(url)) continue;
      remember(prefetched, url);
      const im = new Image();
      im.src = url;
    }
  }

  function renderMangaStage() {
    revokeMangaBlobURLs();
    const stage = $('manga-stage');
    stage.className = 'manga-stage ' + (state.mangaMode === 'webtoon' ? 'webtoon ' : 'paged ') + state.mangaFit;
    if (state.mangaMode === 'webtoon') {
      stage.innerHTML = state.mangaPages
        .map((p) => `<img data-idx="${p.index}" data-strips="${p.strips || 0}" src="${escapeAttr(p.url)}" loading="lazy" decoding="async" alt="P${p.index + 1}" />`)
        .join('');
      mangaStageImgs = Array.from(stage.querySelectorAll('img[data-idx]'));
      for (const im of mangaStageImgs) {
        const st = Number(im.dataset.strips || 0);
        if (st > 1) im.onload = () => unscrambleStrips(im, st);
      }
      const target = mangaStageImgs[state.mangaPageIdx] || stage.querySelector(`img[data-idx="${state.mangaPageIdx}"]`);
      if (target) setTimeout(() => target.scrollIntoView({ behavior: 'instant' }), 40);
      updateMangaPageUI(state.mangaPageIdx);
    } else {
      mangaStageImgs = [];
      showSingleMangaPage(state.mangaPageIdx);
    }
  }

  function saveCurrentMangaProgress(idx) {
    if (state.mangaKind === 'drive' && state.mangaBook) {
      scheduleSaveProgress({
        bookId: state.mangaBook.id,
        chapter: 0,
        page: idx,
        total: state.mangaPages.length,
        chapterPositions: { '0': idx },
      });
    } else if (state.mangaKind === 'online' && state.mangaOnlineCtx) {
      const ctx = state.mangaOnlineCtx;
      scheduleSaveProgress({
        bookId: 'online:' + onlineFavKey(ctx.source, ctx.item),
        chapter: ctx.chapterIdx,
        page: idx,
        total: ctx.chapters.length,
        chapterPositions: { [String(ctx.chapterIdx)]: idx },
      });
    }
  }

  function showSingleMangaPage(idx) {
    idx = Math.max(0, Math.min(idx, state.mangaPages.length - 1));
    state.mangaPageIdx = idx;
    const p = state.mangaPages[idx] || {};
    const stage = $('manga-stage');
    stage.innerHTML = `<img src="${escapeAttr(p.url || '')}" alt="Page ${idx + 1}" />`;
    const im = stage.querySelector('img');
    if (im && p.strips > 1) im.onload = () => unscrambleStrips(im, p.strips);
    stage.scrollTop = 0;
    updateMangaPageUI(idx);
    prefetchManga(idx);
    saveCurrentMangaProgress(idx);
  }

  function updateMangaPageUI(idx) {
    state.mangaPageIdx = idx;
    $('manga-page-label').textContent = `${idx + 1} / ${state.mangaPages.length}`;
    $('manga-slider').value = String(idx);
  }

  function updateMangaModeLabel() {
    const labels = { webtoon: '長條', rtl: '右翻', ltr: '左翻' };
    $('manga-mode-btn').textContent = labels[state.mangaMode] || '長條';
    $('manga-fit-btn').textContent = state.mangaFit === 'fit-width' ? '寬度適應' : '整頁適應';
  }

  function updateMangaHudVisibility() {
    $('manga-hud-top').classList.toggle('hud-hidden-top', !state.mangaHudVisible);
    $('manga-hud-bottom').classList.toggle('hud-hidden-bottom', !state.mangaHudVisible);
  }

  function siblingBooks(book) {
    return state.books.filter((b) => b.type === book.type && (b.folderPath || '') === (book.folderPath || ''));
  }

  function updateMangaPrevNextButtons() {
    let hasPrev = false, hasNext = false;
    if (state.mangaKind === 'drive' && state.mangaBook) {
      const sibs = siblingBooks(state.mangaBook);
      const i = sibs.findIndex((b) => b.id === state.mangaBook.id);
      hasPrev = i > 0;
      hasNext = i >= 0 && i < sibs.length - 1;
    } else if (state.mangaKind === 'online' && state.mangaOnlineCtx) {
      const ctx = state.mangaOnlineCtx;
      hasPrev = ctx.chapterIdx < ctx.chapters.length - 1;
      hasNext = ctx.chapterIdx > 0;
    }
    $('manga-prev-book').disabled = !hasPrev;
    $('manga-next-book').disabled = !hasNext;
    $('manga-prev-book').style.opacity = hasPrev ? 1 : 0.4;
    $('manga-next-book').style.opacity = hasNext ? 1 : 0.4;
  }

  // ==================== Light Novel Reader ====================
  function currentNovelBookId() {
    if (state.novelKind === 'drive' && state.novelBook) return state.novelBook.id;
    if (state.novelKind === 'online' && state.novelOnlineCtx) {
      return 'online:' + onlineFavKey(state.novelOnlineCtx.source, state.novelOnlineCtx.item);
    }
    return '';
  }

  // Online novel chapter lists are newest-first (index N-1 = ch1, index 0 = latest),
  // whereas Drive novel chapters are oldest-first (index 0 = ch1, index N-1 = latest).
  function novelNeighborIdx(dir) {
    // dir = -1 (上一章 / previous), +1 (下一章 / next)
    const step = state.novelKind === 'online' ? -dir : dir;
    return state.novelChapterIdx + step;
  }

  function getSiblingNovelVolumes(book) {
    if (!book || book.type !== 'novel') return [];
    const meta = extractDriveBookMeta(book);
    const key = normTitle(toTrad(meta.seriesTitle));
    return state.books
      .filter((b) => {
        if (b.type !== 'novel' || b.format !== book.format) return false;
        if ((b.folderPath || '') === (book.folderPath || '') && (book.folderPath || '') !== '') {
          const m = extractDriveBookMeta(b);
          return normTitle(toTrad(m.seriesTitle)) === key;
        }
        return false;
      })
      .sort(compareDriveVolumeBooks);
  }

  function hasNovelNeighbor(dir) {
    const next = novelNeighborIdx(dir);
    if (next >= 0 && next < state.novelChapters.length) return true;
    // Cross-volume seamless chaining for batched Drive EPUB/MD books!
    if (state.novelKind === 'drive' && state.novelSiblingBooks.length > 1 && state.novelSiblingIdx >= 0) {
      const nextVol = state.novelSiblingIdx + dir;
      return nextVol >= 0 && nextVol < state.novelSiblingBooks.length;
    }
    return false;
  }

  function stepNovelChapter(dir) {
    const targetIdx = novelNeighborIdx(dir);
    if (targetIdx >= 0 && targetIdx < state.novelChapters.length) {
      flushPendingProgress();
      const bid = currentNovelBookId();
      const savedPos = bid ? getSavedChapterPosition(bid, targetIdx) : 0;
      loadNovelChapter(targetIdx, savedPos);
      return;
    }
    // Seamless cross-volume jump!
    if (state.novelKind === 'drive' && state.novelSiblingBooks.length > 1 && state.novelSiblingIdx >= 0) {
      const nextVolIdx = state.novelSiblingIdx + dir;
      if (nextVolIdx >= 0 && nextVolIdx < state.novelSiblingBooks.length) {
        flushPendingProgress();
        const nextBook = state.novelSiblingBooks[nextVolIdx];
        toast(dir > 0 ? `自動接續下一卷：${nextBook.title} 📖` : `自動切回上一卷：${nextBook.title} 📖`);
        openDriveNovel(nextBook, dir > 0 ? 'first' : 'last');
      }
    }
  }

  function novelChapterRequestURL(idx) {
    const chObj = state.novelChapters[idx];
    if (!chObj) return '';
    if (state.novelKind === 'drive' && state.novelBook) {
      return `/api/books/${encodeURIComponent(state.novelBook.id)}/novel/chapter/${idx}?m=${encodeURIComponent(state.novelBook?.modifiedTime || '')}`;
    }
    if (state.novelKind === 'online' && state.novelOnlineCtx) {
      const q = new URLSearchParams({ url: chObj.url, name: chObj.title });
      return `/api/sources/${state.novelOnlineCtx.source.id}/chapter-html?` + q.toString();
    }
    return '';
  }

  function putNovelMemCache(url, html) {
    if (!url || !html) return;
    if (novelMemCache.has(url)) {
      novelMemCache.delete(url);
    } else if (novelMemCache.size >= 10) {
      const first = novelMemCache.keys().next().value;
      novelMemCache.delete(first);
    }
    novelMemCache.set(url, html);
  }

  function preloadNextNovelInMemory() {
    const nextIdx = novelNeighborIdx(1);
    if (nextIdx < 0 || nextIdx >= state.novelChapters.length) return;
    const url = novelChapterRequestURL(nextIdx);
    if (!url || novelMemCache.has(url)) return;
    const chObj = state.novelChapters[nextIdx];
    const kind = state.novelKind;
    api(url)
      .then((res) => {
        const html = kind === 'online' ? composeOnlineChapterHTML(chObj.title, res.html || '') : (res.html || '');
        if (html) {
          putNovelMemCache(url, html);
          // Warm-load next chapter's inline illustrations in browser image cache for 0ms visual flip!
          const imgs = extractSameOriginImgURLsFromHTML(html);
          for (const imgUrl of imgs.slice(0, 6)) {
            if (!prefetched.has(imgUrl)) {
              remember(prefetched, imgUrl);
              const im = new Image();
              im.decoding = 'async';
              im.src = imgUrl;
            }
          }
        }
      })
      .catch(() => {});
  }

  function readNovelScrollPct() {
    const sc = $('novel-scroll');
    if (!sc) return 0;
    if (state.novelPrefs.writing === 'vertical') {
      const maxX = Math.max(1, sc.scrollWidth - sc.clientWidth);
      return Math.min(1, Math.max(0, Math.abs(sc.scrollLeft) / maxX));
    }
    const maxY = Math.max(1, sc.scrollHeight - sc.clientHeight);
    return Math.min(1, Math.max(0, sc.scrollTop / maxY));
  }

  function applyNovelScrollPct(pct) {
    const sc = $('novel-scroll');
    if (!sc) return;
    const clamped = Math.min(1, Math.max(0, Number(pct) || 0));
    if (state.novelPrefs.writing === 'vertical') {
      const maxX = Math.max(0, sc.scrollWidth - sc.clientWidth);
      // vertical-rl scrolls toward negative scrollLeft in WebKit/Blink
      sc.scrollLeft = -Math.round(maxX * clamped);
    } else {
      const maxY = Math.max(0, sc.scrollHeight - sc.clientHeight);
      sc.scrollTop = Math.round(maxY * clamped);
    }
    updateNovelHudPct(clamped);
  }

  function updateNovelHudPct(pct) {
    const el = $('novel-hud-pct');
    if (el) el.textContent = `${Math.round(Math.min(1, Math.max(0, pct || 0)) * 100)}%`;
  }

  function updateNovelNavButtons() {
    const hasPrev = hasNovelNeighbor(-1);
    const hasNext = hasNovelNeighbor(1);
    const isNextVol = state.novelKind === 'drive' && state.novelChapterIdx >= state.novelChapters.length - 1 && hasNext;
    const isPrevVol = state.novelKind === 'drive' && state.novelChapterIdx <= 0 && hasPrev;

    for (const id of ['novel-prev-ch', 'novel-hud-prev']) {
      const b = $(id);
      if (b) {
        b.disabled = !hasPrev;
        b.textContent = isPrevVol ? '← 上一卷' : '← 上一章';
      }
    }
    for (const id of ['novel-next-ch', 'novel-hud-next']) {
      const b = $(id);
      if (b) {
        b.disabled = !hasNext;
        b.textContent = isNextVol ? '下一卷 →' : '下一章 →';
      }
    }
    const total = state.novelChapters.length;
    const chObj = state.novelChapters[state.novelChapterIdx];
    const displayNo = state.novelKind === 'online' ? (total - state.novelChapterIdx) : (state.novelChapterIdx + 1);
    const chName = chObj ? (state.novelPrefs.opencc === 'twp' ? toTrad(chObj.title) : chObj.title) : '';
    const infoEl = $('novel-hud-ch-info');
    if (infoEl) {
      infoEl.textContent = chName ? `第 ${displayNo}/${total} 章 · ${chName}` : `第 ${displayNo}/${total} 章`;
    }
    const slider = $('novel-ch-slider');
    if (slider && total > 0) {
      slider.max = String(total - 1);
      slider.value = String(Math.max(0, Math.min(total - 1, displayNo - 1)));
    }
  }

  function novelOpenRequestURL(book, startOverride = '') {
    let chParam = 'auto';
    if (startOverride === 'first') chParam = 'first';
    else if (startOverride === 'last') chParam = 'last';
    else if (startOverride && typeof startOverride === 'object' && Number.isFinite(Number(startOverride.chapterIdx))) {
      chParam = String(Math.max(0, Math.floor(Number(startOverride.chapterIdx))));
    }
    else {
      const saved = state.progress[book.id];
      if (saved && typeof saved.chapter === 'number' && saved.chapter >= 0) {
        chParam = String(saved.chapter);
      }
    }
    return `/api/books/${encodeURIComponent(book.id)}/novel/open?chapter=${encodeURIComponent(chParam)}&m=${encodeURIComponent(book?.modifiedTime || '')}`;
  }

  // Speculative finger-down prefetch (~120ms head start before click fires!)
  function prefetchDriveNovelOpen(book, startOverride = '') {
    if (!book || book.type !== 'novel') return;
    const url = novelOpenRequestURL(book, startOverride);
    if (preflightOpenMap.has(url)) return;
    const controller = new AbortController();
    const promise = api(url, {signal: controller.signal}).catch(() => null);
    preflightOpenMap.set(url, {controller, promise});
    setTimeout(() => {
      if (preflightOpenMap.get(url)?.promise === promise) preflightOpenMap.delete(url);
    }, 15000);
  }

  async function openDriveNovel(book, startOverride = '') {
    const request = beginLoad('novel');
    cancelLoad('chapter');
    state.novelRestoring = true;
    state.novelKind = 'drive';
    state.novelBook = book;
    // Keep book-home highlight/catalog in sync when chaining across volumes
    // inside the reader, so returning home shows the volume last read.
    if (state.novelHomeSeries) {
      const homeBooks = (state.novelHomeSeries.novelBooks && state.novelHomeSeries.novelBooks.length)
        ? state.novelHomeSeries.novelBooks
        : (state.novelHomeSeries.novelVolumeEntries || []).map((x) => x && x.book).filter(Boolean);
      if (homeBooks.some((b) => b && b.id === book.id)) state.novelHomeBook = book;
    }
    state.novelSiblingBooks = getSiblingNovelVolumes(book);
    state.novelSiblingIdx = state.novelSiblingBooks.findIndex((b) => b.id === book.id);
    state.novelOnlineCtx = null;
    state.novelChapters = [];
    state.novelHudVisible = false;
    state.novelRawTitle = book.title;
    $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(book.title) : book.title;
    $('novel-reader').classList.remove('hidden');
    $('novel-settings-sheet').classList.add('hidden');
    if ($('novel-toc-drawer')) $('novel-toc-drawer').classList.add('hidden');
    if ($('novel-vol-drawer')) $('novel-vol-drawer').classList.add('hidden');
    updateNovelHudVisibility();
    syncNovelAudioButton();

    // 0ms instant path: if book meta + target chapter are already warm in memory!
    const metaKey = `${book.id}:${book.modifiedTime || ''}`;
    const memMeta = novelMetaMemCache.get(metaKey);
    if (memMeta && Array.isArray(memMeta.chapters) && memMeta.chapters.length > 0) {
      state.novelChapters = memMeta.chapters;
      if (memMeta.title) {
        state.novelRawTitle = memMeta.title;
        $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(memMeta.title) : memMeta.title;
      }
      const saved = state.progress[book.id];
      let startCh = saved ? Math.min(saved.chapter || 0, state.novelChapters.length - 1) : 0;
      let startScroll = getSavedChapterPosition(book.id, startCh);
      if (startOverride === 'first') { startCh = 0; startScroll = 0; }
      else if (startOverride === 'last') { startCh = state.novelChapters.length - 1; startScroll = 0; }
      else if (startOverride && typeof startOverride === 'object') {
        const r = resolveAudioNovelStart(startOverride, state.novelChapters);
        if (r.chapterIdx >= 0) startCh = r.chapterIdx;
        if (r.scrollPct != null) startScroll = r.scrollPct;
      }
      const chURL = novelChapterRequestURL(startCh);
      if (chURL && novelMemCache.has(chURL)) {
        renderNovelTOC();
        return loadNovelChapter(startCh, startScroll);
      }
    }

    $('novel-content').innerHTML = '<div class="manga-loading">極速載入中...</div>';

    try {
      // 1-RTT combined meta + initial chapter endpoint (reusing pointerdown speculative fetch if ready!)
      const openURL = novelOpenRequestURL(book, startOverride);
      let opened = null;
      const pending = preflightOpenMap.get(openURL);
      if (pending) {
        preflightOpenMap.delete(openURL);
        request.signal.addEventListener('abort', () => pending.controller.abort(), {once:true});
        opened = await pending.promise;
        if (request.stale()) return;
      }
      if (!opened) {
        opened = await api(openURL, { signal: request.signal });
        if (request.stale()) return;
      }
      state.novelChapters = opened.chapters || [];
      if (opened.title) {
        state.novelRawTitle = opened.title;
        $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(opened.title) : opened.title;
      }
      if (novelMetaMemCache.size >= 16) {
        novelMetaMemCache.delete(novelMetaMemCache.keys().next().value);
      }
      novelMetaMemCache.set(metaKey, { title: opened.title || book.title, chapters: state.novelChapters });

      if (state.novelChapters.length === 0) {
        $('novel-content').innerHTML = '<div class="manga-loading">找不到可讀章節</div>';
        return;
      }
      let startCh = opened.chapter && typeof opened.chapter.index === 'number'
        ? Math.max(0, Math.min(opened.chapter.index, state.novelChapters.length - 1))
        : 0;
      if (startOverride && typeof startOverride === 'object') {
        const r = resolveAudioNovelStart(startOverride, state.novelChapters);
        if (r.chapterIdx >= 0 && r.chapterIdx !== startCh) {
          startCh = r.chapterIdx;
          if (opened.chapter) opened.chapter.html = null;
        }
      }
      let startScroll = getSavedChapterPosition(book.id, startCh);
      if (startOverride === 'first' || startOverride === 'last') startScroll = 0;
      if (startOverride && typeof startOverride === 'object' && startOverride.scrollPct != null) {
        startScroll = Math.max(0, Math.min(1, Number(startOverride.scrollPct) || 0));
      }

      // Prime chapter memory cache directly from the 1-RTT payload -> ZERO extra chapter HTTP request!
      if (opened.chapter && typeof opened.chapter.html === 'string') {
        const chURL = novelChapterRequestURL(startCh);
        if (chURL) putNovelMemCache(chURL, opened.chapter.html);
      }

      renderNovelTOC();
      return loadNovelChapter(startCh, startScroll);
    } catch (e) {
      if (request.stale()) return;
      $('novel-content').innerHTML = `<div class="manga-loading error-text">載入失敗：${escapeHtml(e.message)}</div>`;
    }
  }

  async function openOnlineNovel(src, item, rawChapters, startIdx) {
    cancelLoad('chapter');
    cancelLoad('novel');
    state.novelKind = 'online';
    state.novelBook = null;
    state.novelAudioMode = false;
    syncNovelAudioButton();
    state.novelSiblingBooks = [];
    state.novelSiblingIdx = -1;
    state.novelOnlineCtx = { source: src, item };
    state.novelChapters = rawChapters.map((c, i) => ({ index: i, title: c.name || `第 ${i + 1} 章`, url: c.url }));
    state.novelHudVisible = false;
    state.novelRawTitle = item.name || '輕小說';
    $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(state.novelRawTitle) : state.novelRawTitle;
    $('novel-reader').classList.remove('hidden');
    $('novel-settings-sheet').classList.add('hidden');
    if ($('novel-toc-drawer')) $('novel-toc-drawer').classList.add('hidden');
    if ($('novel-vol-drawer')) $('novel-vol-drawer').classList.add('hidden');
    updateNovelHudVisibility();
    renderNovelTOC();
    const bid = currentNovelBookId();
    const startScroll = bid ? getSavedChapterPosition(bid, startIdx) : 0;
    return loadNovelChapter(startIdx, startScroll);
  }

  function detectOnlineChapterVolLabel(name) {
    const s = String(name || '').replace(/^\s*\d+\s*[|｜]\s*/, '').trim();
    const m1 = /^第\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*([卷巻冊册集部])([-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?(?:\s|$|[：:·\-—_【（(\[])/i.exec(s);
    if (m1) return `第${m1[1]}${m1[2].replace('巻', '卷').replace('册', '冊')}${(m1[3] || '').replace(/\s+/g, '')}`;
    const m2 = /^(?:卷|巻)\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*(上|中|下)?(?:\s|$|[：:·\-—_【（(\[])/.exec(s);
    if (m2) return `第${m2[1]}卷${m2[2] || ''}`;
    const m3 = /^(?:vol\.?|volume)\s*([0-9０-９]+(?:\.[0-9０-９]+)?)\s*(上|中|下|after|before|extra|ex|sp)?(?:\s|$|[：:·\-—_【（(\[])/i.exec(s);
    if (m3) return `第${m3[1]}卷${m3[2] || ''}`;
    const m4 = /^([0-9０-９]{1,2}\.[0-9０-９]+)\s+\S+/.exec(s);
    if (m4) return `第${m4[1]}卷`;
    const m5 = /^(Ep|Alter)\.?\s*([0-9０-９]+(?:\.[0-9０-９]+)?)(?:\s|$)/i.exec(s);
    if (m5) return `${/^alter$/i.test(m5[1]) ? 'Alter.' : 'Ep.'}${m5[2]}`;
    const m6 = /^(前日[譚谭])(?:[^\n]*?(〈[上中下]〉|（[上中下]）|\([上中下]\)))?\s+\S+/.exec(s);
    if (m6) return `前日譚${m6[2] || ''}`;
    const m7 = /^(?:(?:DB|BD)特典\s+\S+\s+)?(結|新)\s*([0-9０-９]+)\s+\S+/.exec(s);
    if (m7) return `${m7[1]}${m7[2]}`;
    const m8 = /^(SSS短篇集|SS短篇集|短篇集[0-9０-９零一二三四五六七八九十]*|生賀短篇|外[傳传][0-9０-９零一二三四五六七八九十]*|番外篇?[0-9０-９零一二三四五六七八九十]*|Web番外(?:\s+\S+)?|Special\s+book|特典集?[0-9０-９零一二三四五六七八九十]*|單行本|单行本|Web版|文[庫库]版|書[籍书]版)\s+\S+/i.exec(s);
    if (m8) return m8[1];
    return '';
  }

  function centerItemInScrollContainer(listEl, activeEl) {
    if (!listEl || !activeEl) return;
    requestAnimationFrame(() => {
      if (listEl.clientHeight <= 0) return;
      const target = activeEl.offsetTop - (listEl.clientHeight / 2) + (activeEl.offsetHeight / 2);
      listEl.scrollTop = Math.max(0, Math.round(target));
    });
  }

  function renderNovelVolumeDrawer() {
    const list = $('novel-vol-list');
    if (!list) return;
    const useTrad = state.novelPrefs.opencc === 'twp';

    if (state.novelKind === 'drive') {
      const vols = state.novelSiblingBooks.length > 0
        ? state.novelSiblingBooks
        : (state.novelBook ? [state.novelBook] : []);
      if (vols.length === 0) {
        list.innerHTML = '<div class="muted" style="padding:20px 16px">目前無可切換的卷次</div>';
        list.onclick = null;
        return;
      }
      list.innerHTML = vols
        .map((b, idx) => {
          const meta = extractDriveBookMeta(b);
          const rawLabel = meta.chunkLabel || (vols.length === 1 ? '整本' : b.title);
          const label = useTrad ? toTrad(rawLabel) : rawLabel;
          const isCur = state.novelBook && b.id === state.novelBook.id;
          const p = state.progress[b.id];
          let sub = formatBytes(b.size);
          if (p && p.total > 0) sub = `${p.chapter + 1}/${p.total} 章`;
          return `<button class="toc-item ${isCur ? 'active' : ''}" data-vidx="${idx}" type="button"><span>${escapeHtml(label)}</span><span class="toc-item-sub">${escapeHtml(sub)}</span></button>`;
        })
        .join('');
      list.onclick = (e) => {
        const btn = e.target.closest('.toc-item');
        if (!btn) return;
        const vIdx = Number(btn.dataset.vidx);
        const target = vols[vIdx];
        $('novel-vol-drawer').classList.add('hidden');
        if (!target || (state.novelBook && target.id === state.novelBook.id)) return;
        flushPendingProgress();
        openDriveNovel(target);
      };
      return;
    }

    // Online novel: group chapters into volumes in oldest-first reading order
    const ordered = state.novelChapters.slice().reverse(); // index in state.novelChapters = total - 1 - pos
    const total = state.novelChapters.length;
    const rawLabels = ordered.map((ch) => detectOnlineChapterVolLabel(ch.title));
    const firstLbl = rawLabels.find(Boolean) || '';
    if (!firstLbl) {
      list.innerHTML = `
        <div class="muted" style="padding:18px 16px;line-height:1.6">
          此線上作品為連續章節（無分卷標記），請使用底部「📑 目錄」切換章節。
          <div style="margin-top:12px">
            <button id="vol-fallback-toc" class="btn-secondary" style="width:100%" type="button">開啟章節目錄</button>
          </div>
        </div>`;
      list.onclick = (e) => {
        if (e.target.closest('#vol-fallback-toc')) {
          $('novel-vol-drawer').classList.add('hidden');
          $('novel-toc-drawer').classList.remove('hidden');
        }
      };
      return;
    }

    const groups = [];
    let cur = firstLbl;
    rawLabels.forEach((lbl, pos) => {
      if (lbl) cur = lbl;
      const origIdx = total - 1 - pos;
      const prev = groups[groups.length - 1];
      if (!prev || prev.label !== cur) {
        groups.push({ label: cur, firstOrigIdx: origIdx, count: 1, containsCurrent: origIdx === state.novelChapterIdx });
      } else {
        prev.count++;
        if (origIdx === state.novelChapterIdx) prev.containsCurrent = true;
      }
    });

    list.innerHTML = groups
      .map((g, gi) => {
        const label = useTrad ? toTrad(g.label) : g.label;
        return `<button class="toc-item ${g.containsCurrent ? 'active' : ''}" data-gidx="${gi}" type="button"><span>${escapeHtml(label)}</span><span class="toc-item-sub">${g.count} 章</span></button>`;
      })
      .join('');
    list.onclick = (e) => {
      const btn = e.target.closest('.toc-item');
      if (!btn) return;
      const g = groups[Number(btn.dataset.gidx)];
      $('novel-vol-drawer').classList.add('hidden');
      if (!g) return;
      flushPendingProgress();
      const bid = currentNovelBookId();
      const savedPos = bid ? getSavedChapterPosition(bid, g.firstOrigIdx) : 0;
      loadNovelChapter(g.firstOrigIdx, savedPos);
    };
  }

  let activeTocItem;
  function updateNovelTOCActive(idx) {
    activeTocItem?.classList.remove('active');
    activeTocItem = $('novel-toc-list').children[idx];
    activeTocItem?.classList.add('active');
  }
  function renderNovelTOC() {
    const list = $('novel-toc-list');
    const useTrad = state.novelPrefs.opencc === 'twp';
    list.innerHTML = state.novelChapters
      .map((ch) => {
        const label = useTrad ? toTrad(ch.title) : ch.title;
        return `<button class="toc-item ${ch.index === state.novelChapterIdx ? 'active' : ''}" data-idx="${ch.index}" type="button">${escapeHtml(label)}</button>`;
      })
      .join('');
    activeTocItem = list.querySelector('.active');
    list.onclick = (e) => {
      const btn = e.target.closest('.toc-item');
      if (!btn) return;
      $('novel-toc-drawer').classList.add('hidden');
      flushPendingProgress();
      const targetIdx = Number(btn.dataset.idx);
      const bid = currentNovelBookId();
      const savedPos = bid ? getSavedChapterPosition(bid, targetIdx) : 0;
      loadNovelChapter(targetIdx, savedPos);
    };
  }

  async function loadNovelChapter(idx, restoreScrollPct = 0) {
    const request = beginLoad('chapter');
    idx = Math.max(0, Math.min(idx, state.novelChapters.length - 1));
    state.novelChapterIdx = idx;
    state.novelRestoring = true;
    const chObj = state.novelChapters[idx];
    const reqURL = novelChapterRequestURL(idx);
    const cachedHtml = reqURL ? novelMemCache.get(reqURL) : null;

    if (!cachedHtml) {
      $('novel-content').innerHTML = '<div class="manga-loading">讀取章節與正文插圖中...</div>';
    }
    updateNovelTOCActive(idx);
    updateNovelNavButtons();

    try {
      let html = cachedHtml || '';
      if (state.novelKind === 'online' && state.novelOnlineCtx) {
        const rawT = `${state.novelOnlineCtx.item.name} · ${chObj.title}`;
        state.novelRawTitle = rawT;
        $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(rawT) : rawT;
      }
      if (!html) {
        const res = await api(reqURL, { signal: request.signal });
        if (request.stale()) return;
        html = state.novelKind === 'online'
          ? composeOnlineChapterHTML(chObj.title, res.html || '')
          : (res.html || '');
        putNovelMemCache(reqURL, html);
      }

      state.novelRawHtml = html;
      await renderNovelContentWithOpenCC();
      if (request.stale()) return;

      // Restore exact last reading position of this chapter without triggering overwrite
      const targetPct = Math.min(1, Math.max(0, Number(restoreScrollPct) || 0));
      applyNovelScrollPct(targetPct);
      restoreTimers.add(setTimeout(() => {
        applyNovelScrollPct(targetPct);
        state.novelRestoring = false;
      }, 120));
      if (targetPct > 0.02) {
        restoreTimers.add(setTimeout(() => {
          if (state.novelChapterIdx === idx && Math.abs(readNovelScrollPct() - targetPct) > 0.05) {
            applyNovelScrollPct(targetPct);
          }
        }, 450));
      }

      updateNovelNavButtons();
      saveCurrentNovelProgress(idx, targetPct);
      // 0ms instant preload for next chapter + offline PWA cache for next 3 chapters
      preloadNextNovelInMemory();
      autoPrefetchNextChapters('novel');
    } catch (e) {
      if (request.stale()) return;
      state.novelRestoring = false;
      if (state.novelKind === 'online' && state.novelOnlineCtx) {
        const ctx = state.novelOnlineCtx;
        $('novel-content').innerHTML = renderVerifyActionCard(ctx.source, e.message, chObj ? chObj.url : ctx.source.baseUrl, ctx.item ? ctx.item.name : '');
        bindVerifyCardHandlers($('novel-content'), ctx.source, ctx.item ? ctx.item.name : '');
      } else {
        $('novel-content').innerHTML = `<div class="manga-loading error-text">章節載入失敗：${escapeHtml(e.message)}</div>`;
      }
    }
  }

  function saveCurrentNovelProgress(chapterIdx, scrollPct) {
    const bid = currentNovelBookId();
    if (!bid) return;
    const pct = Number(Math.min(1, Math.max(0, Number(scrollPct) || 0)).toFixed(3));
    scheduleSaveProgress({
      bookId: bid,
      chapter: chapterIdx,
      total: state.novelChapters.length,
      scrollPct: pct,
      chapterPositions: { [String(chapterIdx)]: pct },
    });
  }

  function normalizeHeadingText(s) {
    return String(s || '')
      .replace(/^\s*\d+\s*[|｜]\s*/, '')
      .replace(/[\s|｜:：\-－—_·•「」『』【】()（）\[\].,，。、!！?？]+/g, '')
      .toLowerCase();
  }

  function stripVolumeFromTitle(s) {
    return String(s || '')
      .replace(/^\s*\d+\s*[|｜]\s*/, '')
      .replace(/^(?:第\s*[0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?\s*[卷巻冊册集部](?:[-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?|(?:Ep|Alter)\.?\s*[0-9０-９]+(?:\.[0-9０-９]+)?|[0-9０-９]{1,2}\.[0-9０-９]+(?:\s*[-－]?\s*(?:after|before|extra|ex|sp))?|前日[譚谭](?:[^\n]*?(?:〈[上中下]〉|（[上中下]）|\([上中下]\)))?|(?:(?:DB|BD)特典\s+\S+\s+)?[結新]\s*[0-9０-９]+|SSS短篇集|SS短篇集|短篇集[0-9０-９零一二三四五六七八九十]*|生賀短篇|外[傳传][0-9０-９零一二三四五六七八九十]*|番外篇?[0-9０-９零一二三四五六七八九十]*|Web番外(?:\s+\S+)?|Special\s+book|單行本|单行本)\s+/i, '')
      .trim();
  }

  function decodeBasicEntities(s) {
    return String(s || '')
      .replace(/&amp;/g, '&')
      .replace(/&lt;/g, '<')
      .replace(/&gt;/g, '>')
      .replace(/&quot;/g, '"')
      .replace(/&#39;|&#x27;|&apos;/gi, "'")
      .replace(/&nbsp;/gi, ' ');
  }

  function isDuplicateHeading(a, b) {
    const ka = normalizeHeadingText(a);
    const kb = normalizeHeadingText(b);
    if (!ka || !kb) return false;
    if (ka === kb) return true;
    const sa = normalizeHeadingText(stripVolumeFromTitle(a));
    const sb = normalizeHeadingText(stripVolumeFromTitle(b));
    if (sa && sb && sa === sb && Math.min(sa.length, sb.length) >= 2) return true;
    if (sa && kb && (kb === sa || kb.endsWith(sa) || sa.endsWith(kb)) && Math.min(sa.length, kb.length) >= 2) return true;
    if (sb && ka && (ka === sb || ka.endsWith(sb) || sb.endsWith(ka)) && Math.min(sb.length, ka.length) >= 2) return true;
    return false;
  }

  function composeOnlineChapterHTML(title, rawHtml) {
    const body = String(rawHtml || '');
    const m = /^\s*(?:<(?:article|section|div|header)\b[^>]*>\s*)*<h[1-6]\b[^>]*>([\s\S]*?)<\/h[1-6]>/i.exec(body);
    if (m) {
      const plain = decodeBasicEntities(m[1].replace(/<[^>]+>/g, '')).trim();
      if (isDuplicateHeading(plain, title)) {
        return body;
      }
    }
    return `<h2>${escapeHtml(title)}</h2>` + body;
  }

  function collectLeadingBlocks(rootEl, maxCount = 4) {
    const out = [];
    const walk = (node) => {
      for (const child of Array.from(node.children || [])) {
        if (out.length >= maxCount) return;
        const tag = (child.tagName || '').toUpperCase();
        if ((tag === 'ARTICLE' || tag === 'SECTION' || tag === 'DIV' || tag === 'HEADER') && child.children && child.children.length > 0) {
          walk(child);
        } else {
          const txt = (child.textContent || '').trim();
          const hasImg = Boolean(child.querySelector && child.querySelector('img, svg'));
          if (txt || hasImg) out.push(child);
        }
      }
    };
    walk(rootEl);
    return out;
  }

  function dedupeLeadingChapterHeadings(rootEl) {
    const blocks = collectLeadingBlocks(rootEl, 4);
    if (blocks.length < 2) return;
    const first = blocks[0];
    const firstTag = (first.tagName || '').toUpperCase();
    if (!/^H[1-6]$/.test(firstTag)) return;
    const firstText = (first.textContent || '').trim();
    if (!firstText) return;
    for (let i = 1; i < Math.min(blocks.length, 3); i++) {
      const cand = blocks[i];
      const cTag = (cand.tagName || '').toUpperCase();
      if (cand.querySelector && cand.querySelector('img, svg')) break;
      const cText = (cand.textContent || '').trim();
      if (!cText) continue;
      if ((/^H[1-6]$/.test(cTag) || ((cTag === 'P' || cTag === 'DIV') && cText.length <= 100)) && isDuplicateHeading(cText, firstText)) {
        cand.remove();
      } else {
        break;
      }
    }
  }

  function safeHttpUrl(value) {
    if (!value) return '';
    try {
      const url = new URL(value, location.href);
      return ['http:', 'https:'].includes(url.protocol) ? url.href : '';
    } catch { return ''; }
  }

  function sanitizeReaderHtml(rawHtml) {
    const doc = new DOMParser().parseFromString(rawHtml || '', 'text/html');
    const allowed = new Set('p div span br hr h1 h2 h3 h4 h5 h6 img figure figcaption blockquote em strong b i u s sub sup ruby rt rp ul ol li table thead tbody tfoot tr th td a pre code section article'.split(' '));
    doc.querySelectorAll('script,style,iframe,object,embed,form,input,button,svg,math,link,meta,template,noscript').forEach(el => el.remove());
    for (const el of doc.body.querySelectorAll('*')) {
      const tag = el.localName;
      if (!allowed.has(tag) || el.namespaceURI !== 'http://www.w3.org/1999/xhtml') {
        el.replaceWith(...el.childNodes);
        continue;
      }
      for (const attr of [...el.attributes]) {
        const name = attr.name;
        if (name === 'class' || (tag === 'img' && ['alt','loading','decoding'].includes(name))) continue;
        if ((tag === 'img' && name === 'src') || (tag === 'a' && name === 'href')) {
          const url = safeHttpUrl(attr.value);
          if (url) { el.setAttribute(name, url); continue; }
        }
        el.removeAttributeNode(attr);
      }
    }
    const fragment = document.createDocumentFragment();
    fragment.append(...doc.body.childNodes);
    return fragment;
  }
  async function renderNovelContentWithOpenCC() {
    const render = beginLoad('render');
    const contentEl = sanitizeReaderHtml(state.novelRawHtml);
    dedupeLeadingChapterHeadings(contentEl);

    if (state.novelPrefs.opencc === 'twp') {
      try {
        const conv = await ensureOpenCC();
        if (render.stale()) return;
        convertElementTextNodes(contentEl, conv);
        dedupeLeadingChapterHeadings(contentEl);
      } catch (e) {
        if (render.stale()) return;
        toast('OpenCC 簡轉繁載入失敗：' + e.message);
      }
    }

    if (state.novelAudioMode && state.novelAudiobook && typeof wrapNovelSentencesForAudio === 'function') {
      wrapNovelSentencesForAudio(contentEl);
    }
    contentEl.querySelectorAll('img').forEach((img) => {
      if (!img.loading) img.loading = 'eager';
      img.onclick = (ev) => { ev.stopPropagation(); openLightbox(img.src); };
    });
    $('novel-content').replaceChildren(contentEl);
    syncNovelAudioSentenceHighlight();
  }

  function applyNovelPrefs() {
    const p = state.novelPrefs;
    if (!p.opencc) p.opencc = 'off';
    const reader = $('novel-reader');
    reader.classList.remove('novel-theme-dark', 'novel-theme-sepia', 'novel-theme-light', 'novel-theme-green');
    reader.classList.add('novel-theme-' + (p.theme || 'dark'));
    const content = $('novel-content');
    content.style.setProperty('--nr-size', (p.size || 18) + 'px');
    content.style.setProperty('--nr-lh', String(p.lh || 1.9));
    content.classList.toggle('font-serif', p.font === 'serif');
    $('novel-scroll').classList.toggle('vertical-mode', p.writing === 'vertical');
    $('font-size-val').textContent = (p.size || 18) + 'px';
    $('line-height-val').textContent = String(p.lh || 1.9);
    $('line-height-slider').value = String(p.lh || 1.9);
    document.querySelectorAll('.theme-dot').forEach((el) => el.classList.toggle('active', el.dataset.theme === p.theme));
    document.querySelectorAll('[data-font]').forEach((el) => el.classList.toggle('active', el.dataset.font === p.font));
    document.querySelectorAll('[data-writing]').forEach((el) => el.classList.toggle('active', el.dataset.writing === p.writing));
    document.querySelectorAll('[data-opencc]').forEach((el) => el.classList.toggle('active', el.dataset.opencc === p.opencc));
    localStorage.setItem('cr_novel_prefs', JSON.stringify(p));
  }

  function updateNovelHudVisibility() {
    document.body.classList.toggle('novel-hud-open', Boolean(state.novelHudVisible));
    $('novel-hud-top').classList.toggle('hud-hidden-top', !state.novelHudVisible);
    const bot = $('novel-hud-bottom');
    if (bot) bot.classList.toggle('hud-hidden-bottom', !state.novelHudVisible);
  }
  function openLightbox(src) { $('lightbox-img').src = src; $('lightbox').classList.remove('hidden'); }

  function scheduleSaveProgress(p) {
    const prev = state.progress[p.bookId] || {};
    const mergedPositions = { ...(prev.chapterPositions || {}), ...(p.chapterPositions || {}) };
    const full = { ...prev, ...p, chapterPositions: mergedPositions, updatedAt: new Date().toISOString() };
    state.progress[p.bookId] = full;
    saveLocalProgressMirror();
    pendingProgressPayload.set(p.bookId, full);
    clearTimeout(progressSaveTimer);
    progressSaveTimer = setTimeout(() => flushPendingProgress(), 350);
  }

  function flushPendingProgress(useBeacon = false) {
    clearTimeout(progressSaveTimer);
    saveLocalProgressMirror(true);
    for (const payload of pendingProgressPayload.values()) sendProgress(payload, useBeacon);
    pendingProgressPayload.clear();
  }

  function sendProgress(payload, useBeacon) {
    const body = JSON.stringify(payload);
    if (useBeacon && navigator.sendBeacon) {
      try {
        const blob = new Blob([body], { type: 'application/json' });
        navigator.sendBeacon('/api/progress', blob);
        return;
      } catch (_) {}
    }
    fetch('/api/progress', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
      keepalive: true,
    }).catch(() => {});
  }

  // --- Shared Actions & Source Prefs / Repos Modals ---
  async function doDriveScan() {
    $('btn-drive-scan').classList.add('spinning');
    toast('正在掃描 Google Drive...');
    try {
      const res = await api('/api/scan', { method: 'POST' });
      await loadAll();
      toast(`掃描完成！共找到 ${res.count} 本`);
    } catch (e) {
      toast('掃描失敗：' + e.message);
      await refreshStats();
    } finally {
      $('btn-drive-scan').classList.remove('spinning');
    }
  }

  let archivePollTimer = null;

  async function openArchiveModal(src, item, author, rawChapters) {
    const isManga = src.itemType === 0;
    const uploadReady = Boolean(state.stats && state.stats.driveUploadReady);
    const ordered = rawChapters.slice().reverse();
    const total = ordered.length;
    let selectedFormat = isManga ? 'cbz' : 'epub';
    let hist = { count: 0, archivedUrls: {} };
    let pcStatus = { workerOnline: false, workerName: '' };

    try {
      const q = new URLSearchParams({ sourceId: String(src.id), bookLink: item.link || '', bookName: item.name || '' });
      const [hRes, pcRes] = await Promise.allSettled([
        api('/api/archive/history?' + q.toString()),
        api('/api/pc-queue/list'),
      ]);
      if (hRes.status === 'fulfilled' && hRes.value) hist = hRes.value;
      if (pcRes.status === 'fulfilled' && pcRes.value) pcStatus = pcRes.value;
    } catch (_) {}

    const archivedUrls = hist.archivedUrls || {};
    const archivedCount = ordered.filter((c) => archivedUrls[c.url]).length;
    const newCount = total - archivedCount;
    const defaultStart = Math.min(total, archivedCount + 1);
    const defaultEnd = Math.min(total, defaultStart + (isManga ? 19 : 39));

    // Detect per-volume ranges using our canonical light-novel volume parser
    const detectedVolumes = [];
    if (!isManga) {
      const rawLabels = ordered.map((c) => detectOnlineChapterVolLabel(c.name));
      const firstLbl = rawLabels.find(Boolean) || '';
      if (firstLbl) {
        let cur = firstLbl;
        rawLabels.forEach((lbl, i) => {
          if (lbl) cur = lbl;
          const prev = detectedVolumes[detectedVolumes.length - 1];
          if (!prev || prev.label !== cur) {
            detectedVolumes.push({ label: cur, start: i + 1, end: i + 1 });
          } else {
            prev.end = i + 1;
          }
        });
      }
    }

    const sendToPC = async (extraOpts) => {
      try {
        const res = await api('/api/pc-queue/enqueue', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            sourceId: src.id,
            itemType: src.itemType,
            format: selectedFormat,
            bookName: item.name,
            bookLink: item.link,
            coverUrl: item.imageUrl || '',
            author: author || '',
            chapters: ordered.map((c, idx) => ({ index: idx + 1, name: c.name, url: c.url })),
            ...extraOpts,
          }),
        });
        $('modal-overlay').classList.add('hidden');
        toast(res.workerOnline ? '🖥️ 已派單給家裡電腦高速下載！' : '🖥️ 已加入電腦下載佇列（電腦啟動 worker 後自動接單）');
        pollDetailArchiveJob(item.name);
      } catch (err) {
        toast('派單失敗：' + err.message);
      }
    };

    const startJob = async (extraOpts) => {
      try {
        await api('/api/archive/start', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            sourceId: src.id,
            itemType: src.itemType,
            format: selectedFormat,
            bookName: item.name,
            bookLink: item.link,
            coverUrl: item.imageUrl || '',
            author: author || '',
            chapters: ordered.map((c, idx) => ({ index: idx + 1, name: c.name, url: c.url })),
            ...extraOpts,
          }),
        });
        $('modal-overlay').classList.add('hidden');
        toast('已加入背景爬進雲端佇列 ☁️');
        pollDetailArchiveJob(item.name);
      } catch (err) {
        toast('啟動失敗：' + err.message);
      }
    };

    const renderBody = () => {
      const presets = isManga
        ? [
            { label: `前 5 話打包 CBZ（快速）`, limit: 5 },
            { label: `前 20 話打包 CBZ`, limit: 20 },
          ]
        : [
            { label: `從第 1 章抓取前 20 章（較快）`, limit: 20 },
            { label: `從第 1 章抓取最多 80 章`, limit: 80 },
          ];

      const folderPreview = isManga
        ? `漫畫/${src.name}/${item.name}/`
        : selectedFormat === 'epub'
          ? (detectedVolumes.length > 1
            ? `輕小說-EPUB/${src.name}/${item.name}/${item.name}_第01卷.epub …（共 ${detectedVolumes.length} 卷，一集一集分）`
            : `輕小說-EPUB/${src.name}/${item.name}/${item.name}.epub`)
          : selectedFormat === 'md-single'
            ? (detectedVolumes.length > 1
              ? `輕小說-MD/${src.name}/${item.name}/${item.name}_第01卷.md …（共 ${detectedVolumes.length} 卷）`
              : `輕小說-MD/${src.name}/${item.name}/${item.name}.md`)
            : `輕小說-MD/${src.name}/${item.name}/001_章名.md + images/`;

      $('modal-title').textContent = `☁️ 爬進雲端 · ${item.name}`;
      $('modal-body').innerHTML = `
        ${!isManga ? `
          <div style="margin-bottom:12px">
            <div class="muted" style="margin-bottom:6px">選擇雲端儲存格式（EPUB 與 MD 自動分開資料夾存放）：</div>
            <div class="cat-check-grid">
              <button class="cat-toggle fmt-btn ${selectedFormat === 'epub' ? 'selected' : ''}" data-fmt="epub" type="button">📕 EPUB 單檔（含插圖）</button>
              <button class="cat-toggle fmt-btn ${selectedFormat === 'md-single' ? 'selected' : ''}" data-fmt="md-single" type="button">📝 MD 整本單檔</button>
              <button class="cat-toggle fmt-btn ${selectedFormat === 'md-chapters' ? 'selected' : ''}" data-fmt="md-chapters" type="button">🗂️ MD 分章＋插圖夾</button>
            </div>
          </div>` : ''}
        <div class="setup-card" style="padding:10px 14px;margin-bottom:12px;font-size:0.82rem">
          <div style="margin-bottom:4px">📂 儲存路徑：<code>${escapeHtml(folderPreview)}</code></div>
          <div style="margin-bottom:4px">📊 增量紀錄：已歸檔 <strong>${archivedCount}</strong> / ${total} 章（未歸檔 <strong>${newCount}</strong> 章）</div>
          <div class="muted" style="font-size:0.78rem">${uploadReady
            ? '✅ Google Drive 自動上傳橋接已就緒（傳完自動清理暫存）'
            : '💾 尚未設 GDRIVE_UPLOAD_URL：將先存入伺服器歸檔書庫立即閱讀'}</div>
        </div>
        <div class="setup-card" style="padding:12px 14px;margin-bottom:12px;border-color:rgba(52,211,153,0.4)">
          <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-bottom:6px">
            <strong style="font-size:0.9rem">🖥️ 派給家裡電腦高速下載（推薦）</strong>
            <span class="status-tag ${pcStatus.workerOnline ? 'ok' : 'warn'}">${pcStatus.workerOnline ? '🟢 電腦待命中' : '⚪ 電腦未連線'}</span>
          </div>
          <div class="muted" style="font-size:0.78rem;margin-bottom:10px">使用家裡電腦台灣 IP 抓取，不怕美國機房限流，抓完自動整理進 Google Drive 並同步到手機。</div>
          <div class="btn-row-grid" style="margin-top:0">
            <button id="btn-pc-all" class="btn-emerald" type="button">🖥️ 電腦整本全抓 (${total} 章)</button>
            <button id="btn-pc-range" class="btn-secondary btn-compact" type="button">🎯 電腦抓下方自訂範圍</button>
          </div>
        </div>
        ${newCount > 0 && archivedCount > 0 ? `
          <button id="btn-arch-incremental" class="btn-emerald" style="width:100%;margin-bottom:12px" type="button">
            ⚡ 伺服器補抓最新未歸檔章節（剩餘 ${newCount} 章，單次上限 ${isManga ? 20 : 80}）
          </button>` : ''}
        <div class="setup-card" style="padding:12px 14px;margin-bottom:12px">
          <div style="font-weight:700;font-size:0.88rem">🎯 自訂章節範圍（1 ~ ${total}）</div>
          ${detectedVolumes.length > 1 ? `
            <div style="margin-top:8px">
              <div class="muted" style="font-size:0.78rem;margin-bottom:5px">📚 快速選單卷（已偵測 ${detectedVolumes.length} 卷，整本全抓會自動一集一集分卷）：</div>
              <select id="arch-vol-select" class="pref-select" style="font-size:0.84rem;padding:7px 10px">
                <option value="">— 點此選取指定單卷自動帶入章節範圍 —</option>
                ${detectedVolumes.map((v) => `<option value="${v.start}-${v.end}">${escapeHtml(v.label)}（第 ${v.start} ~ ${v.end} 章，共 ${v.end - v.start + 1} 章）</option>`).join('')}
              </select>
            </div>` : ''}
          <div class="range-row">
            <span>第</span>
            <input id="arch-start-input" type="number" min="1" max="${total}" value="${defaultStart}" />
            <span>到</span>
            <input id="arch-end-input" type="number" min="1" max="${total}" value="${defaultEnd}" />
            <span>章</span>
          </div>
          <label style="display:flex;align-items:center;gap:8px;margin-top:10px;font-size:0.82rem">
            <input id="arch-inc-check" type="checkbox" checked />
            <span>自動跳過已歸檔過的章節</span>
          </label>
          <button id="btn-arch-range" class="btn-primary" style="width:100%;margin-top:10px" type="button">用伺服器抓取自訂範圍</button>
        </div>
        <div class="muted" style="margin-bottom:8px;font-size:0.82rem">或使用快速預設：</div>
        <div style="display:flex;flex-direction:column;gap:8px">
          ${presets.map((p) => `<button class="btn-secondary arch-preset-btn" data-limit="${p.limit}" type="button">${escapeHtml(p.label)}</button>`).join('')}
        </div>
      `;

      $('modal-body').querySelectorAll('.fmt-btn').forEach((b) => {
        b.onclick = () => {
          selectedFormat = b.dataset.fmt;
          renderBody();
        };
      });

      const volSel = $('arch-vol-select');
      if (volSel) {
        volSel.onchange = () => {
          const val = volSel.value || '';
          const parts = val.split('-');
          if (parts.length === 2) {
            $('arch-start-input').value = parts[0];
            $('arch-end-input').value = parts[1];
          }
        };
      }

      $('btn-pc-all').onclick = () => sendToPC({ startFrom: 1, endAt: total, limit: 0 });
      $('btn-pc-range').onclick = () => {
        const sVal = Math.max(1, Number($('arch-start-input').value) || 1);
        const eVal = Math.max(sVal, Math.min(total, Number($('arch-end-input').value) || total));
        sendToPC({ startFrom: sVal, endAt: eVal, limit: 0 });
      };

      const incBtn = $('btn-arch-incremental');
      if (incBtn) {
        incBtn.onclick = () => startJob({ incrementalOnly: true, limit: isManga ? 20 : 80 });
      }

      $('btn-arch-range').onclick = () => {
        const sVal = Math.max(1, Number($('arch-start-input').value) || 1);
        const eVal = Math.max(sVal, Math.min(total, Number($('arch-end-input').value) || total));
        const incOnly = Boolean($('arch-inc-check').checked);
        startJob({ startFrom: sVal, endAt: eVal, incrementalOnly: incOnly, limit: isManga ? 20 : 80 });
      };

      $('modal-body').querySelectorAll('.arch-preset-btn').forEach((btn) => {
        btn.onclick = () => startJob({ limit: Number(btn.dataset.limit), incrementalOnly: false });
      });
    };

    renderBody();
    $('modal-overlay').classList.remove('hidden');
  }

  const ARCHIVE_ACTIVE_STATUSES = new Set(['pending', 'queued', 'running', 'uploading']);
  const archiveDoneHandledKeys = new Set();
  const archiveActiveSeenBooks = new Set();
  let archiveLastRenderSig = '';
  let archivePollSeq = 0;

  function extractArchiveJobs(payload) {
    if (!payload) return [];
    if (Array.isArray(payload)) return payload;
    for (const key of ['tasks', 'jobs', 'items', 'queue', 'list']) {
      if (Array.isArray(payload[key])) return payload[key];
    }
    return [];
  }

  function archiveJobKey(job, isPC) {
    return [isPC ? 'pc' : 'srv', job.id || '', job.bookName || '', job.updatedAt || '', job.done || 0, job.total || 0].join(':');
  }

  function renderArchiveActiveCard(host, job, isPC) {
    const pct = job.total > 0 ? Math.min(100, Math.round((job.done / job.total) * 100)) : 0;
    const headLabel = isPC
      ? (job.status === 'pending' ? '🖥️ 等待家裡電腦接單...' : '🖥️ 家裡電腦高速下載中...')
      : '⏳ 背景爬進雲端中...';
    const sig = ['active', headLabel, job.done, job.total, pct, job.message || ''].join('|');
    if (sig === archiveLastRenderSig && host.innerHTML) return;
    archiveLastRenderSig = sig;
    host.innerHTML = `
        <div class="archive-job-card">
          <div style="display:flex;justify-content:space-between;align-items:center;gap:8px">
            <strong style="color:var(--accent-2)">${headLabel}</strong>
            <span class="muted-xs">${job.done || 0} / ${job.total || 0} (${pct}%)</span>
          </div>
          <div class="muted" style="margin-top:4px;font-size:0.8rem">${escapeHtml(job.message || '')}</div>
          <div class="continue-bar" style="margin-top:7px"><div style="width:${pct}%"></div></div>
        </div>`;
  }

  function renderArchiveErrorCard(host, job, isPC) {
    const headLabel = isPC ? '❌ 電腦下載失敗' : '❌ 歸檔失敗';
    const sig = ['error', headLabel, job.error || job.message || ''].join('|');
    if (sig === archiveLastRenderSig && host.innerHTML) return;
    archiveLastRenderSig = sig;
    host.innerHTML = `
        <div class="archive-job-card">
          <strong style="color:var(--danger)">${headLabel}</strong>
          <div class="muted" style="margin-top:4px;font-size:0.8rem">${escapeHtml(job.error || job.message || '')}</div>
        </div>`;
  }

  async function pollDetailArchiveJob(bookName, isTick = false) {
    clearTimeout(archivePollTimer);
    const host = $('detail-archive-status');
    if (!host || $('online-detail').classList.contains('hidden')) return;
    const bookKey = normTitle(bookName);
    if (!isTick) {
      // Fresh render recreated the host; allow repaint. Active jobs re-register
      // below, and already-handled done jobs stay handled, so no refresh loop.
      archiveActiveSeenBooks.delete(bookKey);
      archiveLastRenderSig = '';
    }
    const seq = ++archivePollSeq;
    try {
      const [archRes, pcRes] = await Promise.allSettled([api('/api/archive/jobs'), api('/api/pc-queue/list')]);
      if (seq !== archivePollSeq) return;
      if (!host.isConnected || $('online-detail').classList.contains('hidden')) return;
      const jobs = archRes.status === 'fulfilled' ? extractArchiveJobs(archRes.value) : [];
      const pcTasks = pcRes.status === 'fulfilled' ? extractArchiveJobs(pcRes.value) : [];
      const matches = (t) => t && normTitle(t.bookName) === bookKey;
      const pcJob = pcTasks.find(matches);
      const srvJob = jobs.find(matches);
      let job = srvJob;
      let isPC = false;
      if (pcJob && (!srvJob || new Date(pcJob.updatedAt).getTime() >= new Date(srvJob.updatedAt).getTime())) {
        job = pcJob;
        isPC = true;
      }
      if (!job) {
        if (host.innerHTML) host.innerHTML = '';
        archiveLastRenderSig = '';
        return;
      }
      if (ARCHIVE_ACTIVE_STATUSES.has(job.status)) {
        archiveActiveSeenBooks.add(bookKey);
        renderArchiveActiveCard(host, job, isPC);
        archivePollTimer = setTimeout(() => pollDetailArchiveJob(bookName, true), 2500);
        return;
      }
      if (job.status === 'error') {
        renderArchiveErrorCard(host, job, isPC);
        return;
      }
      if (job.status === 'done') {
        // Cloud presence comes from Drive scan state (findCloudMatch badge),
        // not from stale done records. Only a job seen active in this session
        // triggers one refresh+render; old done records just clear silently.
        if (host.innerHTML) host.innerHTML = '';
        archiveLastRenderSig = '';
        const key = archiveJobKey(job, isPC);
        if (archiveActiveSeenBooks.has(bookKey) && !archiveDoneHandledKeys.has(key)) {
          archiveDoneHandledKeys.add(key);
          archiveActiveSeenBooks.delete(bookKey);
          await refreshBooks();
          if (!$('online-detail').classList.contains('hidden') && state.detailData) {
            renderOnlineDetail();
          }
        }
      }
    } catch (_) {}
  }

  async function openPCQueueModal() {
    $('modal-title').textContent = '🖥️ 家用電腦下載派單佇列';
    $('modal-body').innerHTML = '<div class="muted">載入中...</div>';
    $('modal-overlay').classList.remove('hidden');

    const renderQueue = async () => {
      try {
        const data = await api('/api/pc-queue/list');
        const tasks = data.tasks || [];
        $('modal-body').innerHTML = `
          <div class="setup-card" style="padding:12px 14px;margin-bottom:12px">
            <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:8px">
              <strong>電腦 Worker 狀態</strong>
              <span class="status-tag ${data.workerOnline ? 'ok' : 'warn'}">${data.workerOnline ? `🟢 線上待命 (${escapeHtml(data.workerName || 'PC')})` : '⚪ 離線（電腦點 start-pc-worker.bat 即接單）'}</span>
            </div>
            <div style="font-size:0.8rem" class="muted">貼上作品網址（例如嗶哩輕小說 <code>https://tw.linovelib.com/novel/2979.html</code>），直接 POST 派給電腦抓進雲端：</div>
            <input id="pc-quick-url" type="url" placeholder="貼上小說或漫畫作品網址..." style="margin-top:8px" />
            <div class="btn-row-grid">
              <select id="pc-quick-fmt" class="pref-select">
                <option value="epub">📕 EPUB 單檔（含插圖）</option>
                <option value="md-chapters">🗂️ MD 分章＋插圖夾</option>
                <option value="md-single">📝 MD 整本單檔</option>
                <option value="cbz">📖 漫畫 CBZ</option>
              </select>
              <button id="btn-pc-quick-send" class="btn-emerald" type="button">📤 派單給電腦</button>
            </div>
          </div>
          <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:8px">
            <span class="muted-xs">最近派單紀錄 (${tasks.length})</span>
            <button id="btn-pc-refresh" class="pill-btn" type="button">↻ 重新整理</button>
          </div>
          ${tasks.length === 0
            ? '<div class="muted">目前沒有派單任務。</div>'
            : tasks.map((t) => {
                const pct = t.total > 0 ? Math.round((t.done / t.total) * 100) : 0;
                return `
                  <div class="archive-job-card">
                    <div style="display:flex;justify-content:space-between;align-items:center;gap:8px">
                      <strong>${escapeHtml(t.bookName || t.bookLink)}</strong>
                      <button class="pill-btn pc-del-btn" data-id="${escapeAttr(t.id)}" type="button">✕</button>
                    </div>
                    <div class="muted-xs" style="margin-top:3px">${escapeHtml(t.format)} · ${escapeHtml(t.status)} · ${t.done}/${t.total} (${pct}%)</div>
                    <div class="muted" style="font-size:0.78rem;margin-top:4px">${escapeHtml(t.error || t.message || '')}</div>
                  </div>`;
              }).join('')}
        `;

        $('btn-pc-refresh').onclick = renderQueue;
        $('btn-pc-quick-send').onclick = async () => {
          const u = $('pc-quick-url').value.trim();
          const fmt = $('pc-quick-fmt').value;
          if (!u) { toast('請先貼上作品網址'); return; }
          try {
            await api('/api/pc-queue/enqueue', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ url: u, format: fmt }),
            });
            toast('已派單給家裡電腦 🖥️');
            renderQueue();
          } catch (e) { toast('派單失敗：' + e.message); }
        };
        $('modal-body').querySelectorAll('.pc-del-btn').forEach((btn) => {
          btn.onclick = async () => {
            await api('/api/pc-queue/delete?id=' + encodeURIComponent(btn.dataset.id), { method: 'DELETE' });
            renderQueue();
          };
        });
      } catch (e) {
        $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`;
      }
    };
    renderQueue();
  }

  async function openArchiveJobsModal() {
    $('modal-title').textContent = '☁️ 雲端歸檔任務紀錄';
    $('modal-body').innerHTML = '<div class="muted">載入中...</div>';
    $('modal-overlay').classList.remove('hidden');
    try {
      const data = await api('/api/archive/jobs');
      const jobs = data.jobs || [];
      if (jobs.length === 0) {
        $('modal-body').innerHTML = '<div class="muted">目前還沒有歸檔任務。在任意線上作品詳情頁點「☁️ 爬進雲端」即可開始。</div>';
        return;
      }
      $('modal-body').innerHTML = jobs
        .map((j) => {
          const pct = j.total > 0 ? Math.round((j.done / j.total) * 100) : 0;
          return `
            <div class="archive-job-card">
              <div style="display:flex;justify-content:space-between">
                <strong>${escapeHtml(j.bookName)}</strong>
                <span class="muted-xs">${escapeHtml(j.status)} · ${j.done}/${j.total} (${pct}%)</span>
              </div>
              <div class="muted" style="font-size:0.8rem;margin-top:4px">${escapeHtml(j.error || j.message || '')}</div>
            </div>`;
        })
        .join('');
    } catch (e) {
      $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`;
    }
  }

  async function openSourcePrefsModal(src) {
    $('modal-title').textContent = `⚙ ${src.name} — 設定 & Cookie`;
    $('modal-body').innerHTML = `<div class="muted">載入設定中...</div>`;
    $('modal-overlay').classList.remove('hidden');
    try {
      const data = await api(`/api/sources/${src.id}/prefs`);
      const saved = data.saved || {};
      const defs = data.definitions || [];
      let html = `
        <div class="verify-card" style="margin-top:0">
          <div style="font-weight:700;margin-bottom:4px">🌐 瀏覽器手動驗證 / 登入</div>
          <div class="muted" style="font-size:0.8rem">
            點下方按鈕直接用瀏覽器開啟 <code>${escapeHtml(src.baseUrl || '')}</code> 完成登入或驗證後，把 Cookie 貼到下方儲存。
          </div>
          <div class="verify-actions">
            ${safeHttpUrl(src.baseUrl) ? `<a class="btn-primary btn-compact btn-link" href="${escapeAttr(safeHttpUrl(src.baseUrl))}" target="_blank" rel="noopener noreferrer">🌐 直接開啟原網站</a>` : ''}
            <button id="btn-fill-ua" class="btn-secondary btn-compact" type="button">📱 填入本機 UA</button>
          </div>
        </div>
        <div style="margin-bottom:14px">
          <label class="muted" style="display:block;margin-bottom:4px"><strong>自訂 Cookie（登入 / 驗證後貼上）</strong></label>
          <textarea id="pref-cookie" class="pref-textarea" placeholder="例：session=xxx; cf_clearance=yyy">${escapeHtml(saved._cookie || '')}</textarea>
        </div>
        <div style="margin-bottom:14px">
          <label class="muted" style="display:block;margin-bottom:4px">自訂 User-Agent（選填，建議與驗證瀏覽器一致）</label>
          <input id="pref-ua" type="text" value="${escapeAttr(saved._userAgent || '')}" placeholder="留空使用預設桌面瀏覽器 UA" />
        </div>`;

      for (const d of defs) {
        if (!d || !d.key) continue;
        if (d.editTextPreference) {
          const val = saved[d.key] ?? d.editTextPreference.value ?? '';
          html += `<div style="margin-bottom:12px"><label class="muted" style="display:block;margin-bottom:4px">${escapeHtml(d.editTextPreference.title || d.key)}</label><input class="plugin-pref-input" data-key="${escapeAttr(d.key)}" type="text" value="${escapeAttr(val)}" /></div>`;
        } else if (d.switchPreferenceCompat) {
          const checked = saved[d.key] !== undefined ? Boolean(saved[d.key]) : Boolean(d.switchPreferenceCompat.value);
          html += `<label style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px"><span>${escapeHtml(d.switchPreferenceCompat.title || d.key)}</span><input class="plugin-pref-switch" data-key="${escapeAttr(d.key)}" type="checkbox" ${checked ? 'checked' : ''} /></label>`;
        } else if (d.listPreference && Array.isArray(d.listPreference.entries)) {
          const curVal = saved[d.key] ?? d.listPreference.entryValues?.[d.listPreference.valueIndex || 0] ?? '';
          const opts = d.listPreference.entries.map((lbl, i) => {
            const v = d.listPreference.entryValues?.[i] ?? lbl;
            return `<option value="${escapeAttr(v)}" ${String(v) === String(curVal) ? 'selected' : ''}>${escapeHtml(lbl)}</option>`;
          }).join('');
          html += `<div style="margin-bottom:12px"><label class="muted" style="display:block;margin-bottom:4px">${escapeHtml(d.listPreference.title || d.key)}</label><select class="plugin-pref-select pref-select" data-key="${escapeAttr(d.key)}">${opts}</select></div>`;
        }
      }
      html += `<button id="btn-save-source-prefs" class="btn-primary" style="width:100%;margin-top:8px" type="button">儲存設定並重新載入</button>`;
      $('modal-body').innerHTML = html;

      const fillUaBtn = $('btn-fill-ua');
      if (fillUaBtn) {
        fillUaBtn.onclick = () => {
          $('pref-ua').value = navigator.userAgent;
          toast('已填入目前瀏覽器 User-Agent');
        };
      }

      $('btn-save-source-prefs').onclick = async () => {
        const payload = { _cookie: $('pref-cookie').value.trim(), _userAgent: $('pref-ua').value.trim() };
        $('modal-body').querySelectorAll('.plugin-pref-input').forEach((el) => { payload[el.dataset.key] = el.value; });
        $('modal-body').querySelectorAll('.plugin-pref-switch').forEach((el) => { payload[el.dataset.key] = el.checked; });
        $('modal-body').querySelectorAll('.plugin-pref-select').forEach((el) => { payload[el.dataset.key] = el.value; });
        try {
          await api(`/api/sources/${src.id}/prefs`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
          });
          $('modal-overlay').classList.add('hidden');
          toast('來源設定已儲存！');
          loadOnlineBrowse(false);
        } catch (err) {
          toast('儲存失敗：' + err.message);
        }
      };
    } catch (e) {
      $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`;
    }
  }

  function openReposModal() {
    $('modal-title').textContent = '📦 管理 Mangayomi 腳本倉庫';
    $('modal-body').innerHTML = `
      <p class="muted" style="margin-top:0">每行貼一個 Mangayomi 的 <code>index.json</code> / <code>novel_index.json</code>（僅載入 JS 漫畫與輕小說插件）：</p>
      <textarea id="repos-textarea" class="pref-textarea" style="min-height:130px">${escapeHtml((state.repos || []).join('\n'))}</textarea>
      <button id="btn-save-repos" class="btn-primary" style="width:100%;margin-top:12px" type="button">儲存並更新來源</button>
    `;
    $('btn-save-repos').onclick = async () => {
      const repos = $('repos-textarea').value.split('\n').map((s) => s.trim()).filter(Boolean);
      toast('正在更新來源倉庫...');
      try {
        const res = await api('/api/sources/repos', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ repos }),
        });
        state.repos = res.repos || repos;
        state.sources = res.sources || [];
        rebuildSourceIndex();
        $('modal-overlay').classList.add('hidden');
        renderActiveTab();
        toast(`已載入 ${res.count} 個來源！`);
      } catch (e) {
        toast('更新失敗：' + e.message);
      }
    };
    $('modal-overlay').classList.remove('hidden');
  }

  // --- Events ---
  function bindEvents() {
    const on = (id, prop, fn) => { const el = $(id); if (el) el[prop] = fn; };
    document.querySelectorAll('.tabbar-btn').forEach((btn) => {
      btn.onclick = () => switchTab(btn.dataset.tab);
    });

    on('login-form', 'onsubmit', async (e) => {
      e.preventDefault();
      $('login-error').classList.add('hidden');
      try {
        await api('/api/auth/login', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ password: $('login-password').value }),
        });
        $('login-view').classList.add('hidden');
        await loadAll();
      } catch (err) {
        $('login-error').textContent = err.message;
        $('login-error').classList.remove('hidden');
      }
    });

    // Shelf events (debounced search for smooth IME typing)
    function searchWithOpenCC(query, render) {
      render();
      if (query.trim() && !openccConverter) ensureOpenCC().then(() => render()).catch(() => {});
    }
    const debouncedRenderShelf = debounce(() => renderShelf(), 120);
    on('shelf-search', 'oninput', (e) => { state.shelfSearch = e.target.value; searchWithOpenCC(state.shelfSearch, debouncedRenderShelf); });
    on('shelf-sort', 'onchange', (e) => {
      state.shelfSort = e.target.value;
      localStorage.setItem('cr_shelf_sort', state.shelfSort);
      renderShelf();
    });
    document.querySelectorAll('[data-stype]').forEach((btn) => {
      btn.onclick = () => {
        document.querySelectorAll('[data-stype]').forEach((b) => b.classList.remove('active'));
        btn.classList.add('active');
        state.shelfType = btn.dataset.stype;
        renderShelf();
      };
    });
    on('btn-check-updates', 'onclick', () => triggerUpdateCheck());
    on('btn-manage-cats', 'onclick', openCategoryManager);
    on('btn-go-sources', 'onclick', () => switchTab('sources'));
    on('btn-empty-import-legacy', 'onclick', importLegacyProfileData);

    // Backup restore file input
    on('backup-file-input', 'onchange', async (e) => {
      const file = e.target.files && e.target.files[0];
      if (!file) return;
      try {
        const text = await file.text();
        toast('正在還原備份資料...');
        const res = await api('/api/backup/restore', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: text,
        });
        await loadAll();
        toast(`✅ 已成功還原 ${res.restoredFiles} 個資料檔！`);
      } catch (err) {
        toast('還原失敗：' + err.message);
      }
    });

    // Sources Hub events
    on('global-search-form', 'onsubmit', (e) => {
      e.preventDefault();
      runGlobalSearch($('global-search-input') ? $('global-search-input').value : '');
    });
    on('btn-global-search-clear', 'onclick', () => {
      state.globalSearchSeq++;
      if ($('global-search-input')) $('global-search-input').value = '';
      if ($('global-search-panel')) $('global-search-panel').classList.add('hidden');
    });
    const debouncedRenderHub = debounce(() => renderSourcesHub(), 120);
    on('source-filter-input', 'oninput', (e) => { state.sourceFilter = e.target.value; searchWithOpenCC(state.sourceFilter, debouncedRenderHub); });
    $('btn-sources-repos').onclick = openReposModal;
    $('btn-sources-refresh').onclick = async () => {
      $('btn-sources-refresh').classList.add('spinning');
      toast('正在更新腳本來源...');
      try {
        const res = await api('/api/sources/refresh', { method: 'POST' });
        state.sources = res.sources || [];
        rebuildSourceIndex();
        renderSourcesHub();
        toast(`已同步 ${res.count} 個來源！`);
      } catch (e) {
        toast('更新失敗：' + e.message);
      } finally {
        $('btn-sources-refresh').classList.remove('spinning');
      }
    };

    // Drive Browser events
    on('btn-drive-back', 'onclick', () => { state.sourceSubView = 'hub'; renderSourcesSection(); });
    on('btn-drive-view-mode', 'onclick', () => {
      state.driveViewMode = state.driveViewMode === 'merged' ? 'folder' : 'merged';
      localStorage.setItem('cr_drive_view', state.driveViewMode);
      renderDriveBrowser();
    });
    on('btn-drive-scan', 'onclick', doDriveScan);
    on('btn-drive-empty-scan', 'onclick', doDriveScan);
    const debouncedRenderDrive = debounce(() => renderDriveBrowser(), 120);
    on('drive-search', 'oninput', (e) => { state.driveSearch = e.target.value; searchWithOpenCC(state.driveSearch, debouncedRenderDrive); });
    document.querySelectorAll('[data-dtype]').forEach((btn) => {
      btn.onclick = () => {
        document.querySelectorAll('[data-dtype]').forEach((b) => b.classList.remove('active'));
        btn.classList.add('active');
        state.driveType = btn.dataset.dtype;
        renderDriveBrowser();
      };
    });

    // Online Browser events
    $('btn-online-back').onclick = () => { cancelLoad('browse'); state.sourceSubView = 'hub'; state.activeSource = null; renderSourcesSection(); };
    $('btn-online-prefs').onclick = () => state.activeSource && openSourcePrefsModal(state.activeSource);
    $('online-search-form').onsubmit = (e) => {
      e.preventDefault();
      const q = $('online-search-input').value.trim();
      if (!q) return;
      state.onlineMode = 'search';
      state.onlineQuery = q;
      document.querySelectorAll('[data-omode]').forEach((b) => b.classList.remove('active'));
      loadOnlineBrowse(false);
    };
    document.querySelectorAll('[data-omode]').forEach((btn) => {
      btn.onclick = () => {
        document.querySelectorAll('[data-omode]').forEach((b) => b.classList.remove('active'));
        btn.classList.add('active');
        state.onlineMode = btn.dataset.omode;
        loadOnlineBrowse(false);
      };
    });
    $('btn-online-more').onclick = () => { state.onlinePage += 1; loadOnlineBrowse(true); };

    // Settings refresh
    $('btn-settings-refresh').onclick = async () => {
      $('btn-settings-refresh').classList.add('spinning');
      await refreshStats();
      $('btn-settings-refresh').classList.remove('spinning');
      toast('已更新伺服器狀態');
    };

    // Detail & Modal events
    on('novel-home-close', 'onclick', closeNovelHome);
    on('detail-close', 'onclick', () => {
      clearTimeout(archivePollTimer);
      cancelLoad('detail');
      state.offlineJobCancel = true;
      state.driveDetailSeries = null;
      $('online-detail').classList.add('hidden');
      if (maybeApplyPendingSwReload()) return;
      renderActiveTab();
    });
    on('detail-fav-btn', 'onclick', () => {
      if (state.driveDetailSeries) {
        const v = state.driveDetailSeries.variants[state.driveDetailVariantIdx] || state.driveDetailSeries.variants[0];
        const b = v && v.books[0] ? v.books[0].book : null;
        if (b) toggleDriveBookFavorite(b, state.driveDetailSeries.title);
      } else {
        handleDetailFavClick();
      }
    });
    $('modal-close').onclick = () => {
      $('modal-overlay').classList.add('hidden');
      maybeApplyPendingSwReload();
    };
    $('modal-overlay').onclick = (e) => {
      if (e.target === $('modal-overlay')) {
        $('modal-overlay').classList.add('hidden');
        maybeApplyPendingSwReload();
      }
    };

    // Manga controls
    $('manga-close').onclick = () => {
      cancelLoad('manga');
      flushPendingProgress();
      revokeMangaBlobURLs();
      mangaStageImgs = [];
      $('manga-stage').innerHTML = '';
      $('manga-reader').classList.add('hidden');
      if (maybeApplyPendingSwReload()) return;
      if ($('novel-home') && !$('novel-home').classList.contains('hidden')) renderNovelHome();
      else if (!$('online-detail').classList.contains('hidden')) {
        if (state.driveDetailSeries) renderDriveSeriesDetail();
        else if (state.detailData) renderOnlineDetail();
      } else renderActiveTab();
      refreshStats();
    };
    $('manga-mode-btn').onclick = () => {
      const order = ['webtoon', 'rtl', 'ltr'];
      state.mangaMode = order[(order.indexOf(state.mangaMode) + 1) % order.length];
      localStorage.setItem('cr_manga_mode', state.mangaMode);
      updateMangaModeLabel();
      renderMangaStage();
      toast('閱讀模式：' + $('manga-mode-btn').textContent);
    };
    $('manga-fit-btn').onclick = () => {
      state.mangaFit = state.mangaFit === 'fit-width' ? 'fit-screen' : 'fit-width';
      localStorage.setItem('cr_manga_fit', state.mangaFit);
      updateMangaModeLabel();
      renderMangaStage();
    };
    $('manga-slider').oninput = (e) => {
      const idx = Number(e.target.value);
      updateMangaPageUI(idx);
      if (state.mangaMode === 'webtoon') {
        const target = $('manga-stage').querySelector(`img[data-idx="${idx}"]`);
        if (target) target.scrollIntoView({ behavior: 'instant' });
      } else showSingleMangaPage(idx);
    };
    $('manga-stage').onclick = (e) => {
      const w = window.innerWidth, x = e.clientX;
      if (state.mangaMode !== 'webtoon') {
        if (x < w * 0.3) { showSingleMangaPage(state.mangaMode === 'rtl' ? state.mangaPageIdx + 1 : state.mangaPageIdx - 1); return; }
        if (x > w * 0.7) { showSingleMangaPage(state.mangaMode === 'rtl' ? state.mangaPageIdx - 1 : state.mangaPageIdx + 1); return; }
      }
      state.mangaHudVisible = !state.mangaHudVisible;
      updateMangaHudVisibility();
    };
    let scrollTick = false;
    $('manga-stage').addEventListener('scroll', () => {
      if (state.mangaMode !== 'webtoon' || scrollTick || mangaStageImgs.length === 0) return;
      scrollTick = true;
      requestAnimationFrame(() => {
        scrollTick = false;
        const imgs = mangaStageImgs;
        const mid = window.innerHeight * 0.4;
        // Binary search on vertically stacked webtoon images: O(log N) instead of O(N) layout queries!
        let lo = 0, hi = imgs.length - 1, ans = imgs.length - 1;
        while (lo <= hi) {
          const m = (lo + hi) >> 1;
          if (imgs[m].getBoundingClientRect().bottom > mid) {
            ans = m;
            hi = m - 1;
          } else {
            lo = m + 1;
          }
        }
        const im = imgs[ans];
        if (im) {
          const idx = Number(im.dataset.idx);
          if (idx !== state.mangaPageIdx) { updateMangaPageUI(idx); saveCurrentMangaProgress(idx); }
        }
      });
    }, { passive: true });
    $('manga-prev-book').onclick = () => {
      if (state.mangaKind === 'drive' && state.mangaBook) {
        const sibs = siblingBooks(state.mangaBook);
        const i = sibs.findIndex((b) => b.id === state.mangaBook.id);
        if (i > 0) openDriveManga(sibs[i - 1]);
      } else if (state.mangaKind === 'online' && state.mangaOnlineCtx) {
        const ctx = state.mangaOnlineCtx;
        if (ctx.chapterIdx < ctx.chapters.length - 1) openOnlineMangaChapter(ctx.source, ctx.item, ctx.chapters, ctx.chapterIdx + 1);
      }
    };
    $('manga-next-book').onclick = () => {
      if (state.mangaKind === 'drive' && state.mangaBook) {
        const sibs = siblingBooks(state.mangaBook);
        const i = sibs.findIndex((b) => b.id === state.mangaBook.id);
        if (i >= 0 && i < sibs.length - 1) openDriveManga(sibs[i + 1]);
      } else if (state.mangaKind === 'online' && state.mangaOnlineCtx) {
        const ctx = state.mangaOnlineCtx;
        if (ctx.chapterIdx > 0) openOnlineMangaChapter(ctx.source, ctx.item, ctx.chapters, ctx.chapterIdx - 1);
      }
    };

    // Novel controls
    on('novel-close', 'onclick', () => {
    cancelLoad('chapter');
    cancelLoad('novel');
      flushPendingProgress();
      if (state.novelAudioMode) { state.novelAudioMode = false; stopAndCloseAudio(); unwrapNovelSentencesForAudio($('novel-content')); syncNovelAudioButton(); }
      $('novel-reader').classList.add('hidden');
      $('novel-settings-sheet').classList.add('hidden');
      if ($('novel-toc-drawer')) $('novel-toc-drawer').classList.add('hidden');
      if ($('novel-vol-drawer')) $('novel-vol-drawer').classList.add('hidden');
      if (!$('novel-home').classList.contains('hidden')) renderNovelHome();
      if (maybeApplyPendingSwReload()) return;
      if (!$('online-detail').classList.contains('hidden')) {
        if (state.driveDetailSeries) renderDriveSeriesDetail();
        else if (state.detailData) renderOnlineDetail();
      } else renderActiveTab();
      refreshStats();
    });
    const openNovelTOC = () => {
      $('novel-settings-sheet').classList.add('hidden');
      if ($('novel-vol-drawer')) $('novel-vol-drawer').classList.add('hidden');
      $('novel-toc-drawer').classList.remove('hidden');
      const listEl = $('novel-toc-list');
      const act = listEl && listEl.querySelector('.toc-item.active');
      centerItemInScrollContainer(listEl, act);
    };
    const openNovelVolumes = () => {
      $('novel-settings-sheet').classList.add('hidden');
      if ($('novel-toc-drawer')) $('novel-toc-drawer').classList.add('hidden');
      renderNovelVolumeDrawer();
      $('novel-vol-drawer').classList.remove('hidden');
      const listEl = $('novel-vol-list');
      const act = listEl && listEl.querySelector('.toc-item.active');
      centerItemInScrollContainer(listEl, act);
    };
    on('novel-vol-btn', 'onclick', openNovelVolumes);
    on('novel-vol-close', 'onclick', () => $('novel-vol-drawer').classList.add('hidden'));
    const volBg = $('novel-vol-drawer') && $('novel-vol-drawer').querySelector('.drawer-backdrop');
    if (volBg) volBg.onclick = () => $('novel-vol-drawer').classList.add('hidden');
    on('novel-hud-toc', 'onclick', openNovelTOC);
    on('novel-toc-close', 'onclick', () => $('novel-toc-drawer').classList.add('hidden'));
    const tocBg = $('novel-toc-drawer') && $('novel-toc-drawer').querySelector('.drawer-backdrop');
    if (tocBg) tocBg.onclick = () => $('novel-toc-drawer').classList.add('hidden');
    on('novel-settings-btn', 'onclick', () => $('novel-settings-sheet').classList.toggle('hidden'));
    on('novel-scroll', 'onclick', (e) => {
      if (e.target.closest('button') || e.target.closest('a') || e.target.closest('img')) return;
      const sel = window.getSelection ? window.getSelection() : null;
      if (sel && !sel.isCollapsed && String(sel.toString() || '').trim().length > 2) return;
      let sentEl = state.novelAudioMode ? e.target.closest('.audio-sent[data-char-start]') : null;
      if (!sentEl && state.novelAudioMode && state.novelAudiobook && typeof wrapNovelSentencesForAudio === 'function') {
        wrapNovelSentencesForAudio($('novel-content'));
        const elAt = document.elementFromPoint(e.clientX, e.clientY);
        sentEl = elAt && elAt.closest ? elAt.closest('.audio-sent[data-char-start]') : null;
      }
      if (sentEl && state.novelAudioMode && state.novelAudiobook && typeof handleNovelSentenceClick === 'function') {
        handleNovelSentenceClick(sentEl);
        return;
      }
      if (!$('novel-settings-sheet').classList.contains('hidden')) { $('novel-settings-sheet').classList.add('hidden'); return; }
      // Tap middle area toggles both top HUD & bottom prev/next chapter bar
      const rect = $('novel-scroll').getBoundingClientRect();
      const relY = (e.clientY - rect.top) / Math.max(1, rect.height);
      if (relY >= 0.12 && relY <= 0.88) {
        state.novelHudVisible = !state.novelHudVisible;
        updateNovelHudVisibility();
      }
    });
    let novelScrollTick = false;
    if ($('novel-scroll')) {
      $('novel-scroll').addEventListener('wheel', () => { if (typeof markNovelManualScroll === 'function') markNovelManualScroll(); }, { passive: true });
      $('novel-scroll').addEventListener('touchmove', () => { if (typeof markNovelManualScroll === 'function') markNovelManualScroll(); }, { passive: true });
    }
    if ($('novel-scroll')) $('novel-scroll').addEventListener('scroll', () => {
      if (novelScrollTick || state.novelRestoring || state.novelChapters.length === 0 || (!state.novelBook && !state.novelOnlineCtx)) return;
      novelScrollTick = true;
      const chapterLoad = loads.get('chapter');
      requestAnimationFrame(() => {
        novelScrollTick = false;
        if (!chapterLoad || chapterLoad !== loads.get('chapter')) return;
        if (state.novelRestoring) return;
        const pct = readNovelScrollPct();
        updateNovelHudPct(pct);
        saveCurrentNovelProgress(state.novelChapterIdx, pct);
      });
    }, { passive: true });
    on('novel-prev-ch', 'onclick', () => stepNovelChapter(-1));
    on('novel-next-ch', 'onclick', () => stepNovelChapter(1));
    on('novel-hud-prev', 'onclick', () => stepNovelChapter(-1));
    on('novel-hud-next', 'onclick', () => stepNovelChapter(1));
    on('novel-ch-slider', 'onchange', (e) => {
      const total = state.novelChapters.length;
      if (total <= 0) return;
      const sliderPos = Number(e.target.value);
      const targetIdx = state.novelKind === 'online' ? Math.max(0, total - 1 - sliderPos) : sliderPos;
      if (targetIdx !== state.novelChapterIdx) {
        flushPendingProgress();
        const bid = currentNovelBookId();
        const savedPos = bid ? getSavedChapterPosition(bid, targetIdx) : 0;
        loadNovelChapter(targetIdx, savedPos);
      }
    });
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') flushPendingProgress(true);
    });
    window.addEventListener('pagehide', () => flushPendingProgress(true));
    document.querySelectorAll('.theme-dot').forEach((b) => { b.onclick = () => { state.novelPrefs.theme = b.dataset.theme; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-font]').forEach((b) => { b.onclick = () => { state.novelPrefs.font = b.dataset.font; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-writing]').forEach((b) => { b.onclick = () => { state.novelPrefs.writing = b.dataset.writing; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-opencc]').forEach((b) => {
      b.onclick = async () => {
        state.novelPrefs.opencc = b.dataset.opencc;
        applyNovelPrefs();
        if (state.novelRawHtml) {
          toast(state.novelPrefs.opencc === 'twp' ? '已開啟 OpenCC 台灣繁體轉換' : '已切回原文');
          await renderNovelContentWithOpenCC();
          if (!loads.has('chapter')) return;
          if (state.novelRawTitle) {
            $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(state.novelRawTitle) : state.novelRawTitle;
          }
          renderNovelTOC();
          updateNovelNavButtons();
        }
      };
    });
    $('font-dec').onclick = () => { state.novelPrefs.size = Math.max(14, (state.novelPrefs.size || 18) - 1); applyNovelPrefs(); };
    $('font-inc').onclick = () => { state.novelPrefs.size = Math.min(28, (state.novelPrefs.size || 18) + 1); applyNovelPrefs(); };
    $('line-height-slider').oninput = (e) => { state.novelPrefs.lh = Number(e.target.value); applyNovelPrefs(); };

    // Prevent iOS Safari double-tap zoom on non-interactive text without breaking rapid button clicks or scrolling
    let lastTouchEnd = 0;
    let lastTouchX = 0;
    let lastTouchY = 0;
    let touchMoved = false;
    document.addEventListener('touchstart', (e) => {
      touchMoved = false;
      if (e.touches && e.touches.length === 1) {
        lastTouchX = e.touches[0].clientX;
        lastTouchY = e.touches[0].clientY;
      }
    }, { passive: true });
    document.addEventListener('touchmove', (e) => {
      if (e.touches && e.touches.length === 1) {
        const dx = Math.abs(e.touches[0].clientX - lastTouchX);
        const dy = Math.abs(e.touches[0].clientY - lastTouchY);
        if (dx > 10 || dy > 10) touchMoved = true;
      }
    }, { passive: true });
    document.addEventListener('touchend', (e) => {
      if (touchMoved || !e.changedTouches || e.changedTouches.length !== 1) return;
      if (e.target && e.target.closest('button, a, input, textarea, select, label, .manga-stage')) return;
      const t = e.changedTouches[0];
      const now = Date.now();
      const closeEnough = Math.abs(t.clientX - lastTouchX) < 24 && Math.abs(t.clientY - lastTouchY) < 24;
      if (now - lastTouchEnd <= 300 && closeEnough) {
        e.preventDefault();
      }
      lastTouchEnd = now;
    }, { passive: false });
    document.addEventListener('dblclick', (e) => {
      if (e.target && e.target.closest('button, a, input, textarea, select, label')) return;
      e.preventDefault();
    }, { passive: false });

    // Lightbox & Keyboard
    $('lightbox-close').onclick = () => $('lightbox').classList.add('hidden');
    $('lightbox').onclick = (e) => { if (e.target === $('lightbox')) $('lightbox').classList.add('hidden'); };
    window.addEventListener('keydown', (e) => {
      if (!$('manga-reader').classList.contains('hidden') && state.mangaMode !== 'webtoon') {
        if (e.key === 'ArrowRight') showSingleMangaPage(state.mangaMode === 'rtl' ? state.mangaPageIdx - 1 : state.mangaPageIdx + 1);
        if (e.key === 'ArrowLeft') showSingleMangaPage(state.mangaMode === 'rtl' ? state.mangaPageIdx + 1 : state.mangaPageIdx - 1);
      }
      if (e.key === 'Escape') {
        $('lightbox').classList.add('hidden');
        $('modal-overlay').classList.add('hidden');
        if ($('novel-toc-drawer')) $('novel-toc-drawer').classList.add('hidden');
        if ($('novel-vol-drawer')) $('novel-vol-drawer').classList.add('hidden');
        if ($('novel-settings-sheet')) $('novel-settings-sheet').classList.add('hidden');
      }
    });
  }

  let bodyScrollLocked = false;
  let savedBodyScrollY = 0;

  // Guarantee that at most ONE vertical scroll container is active at any moment,
  // preventing iOS WebKit from chaining gestures into hidden background scrollers.
  let lockVisibility = '';
  function syncScrollLock() {
    const isVis = (id) => {
      const el = $(id);
      return Boolean(el && !el.classList.contains('hidden'));
    };
    const lightboxOn = isVis('lightbox');
    const loginOn = isVis('login-view');
    const modalOn = isVis('modal-overlay');
    const tocOn = isVis('novel-toc-drawer');
    const volOn = isVis('novel-vol-drawer');
    const novelOn = isVis('novel-reader');
    const mangaOn = isVis('manga-reader');
    const detailOn = isVis('online-detail');
    const visibility = [lightboxOn, loginOn, modalOn, tocOn, volOn, novelOn, mangaOn, detailOn, isVis('novel-home')].join();
    if (visibility === lockVisibility) return;
    lockVisibility = visibility;
    document.body.classList.toggle('novel-reader-open', isVis('novel-reader'));

    const anyOverlay = lightboxOn || loginOn || modalOn || tocOn || volOn || novelOn || mangaOn || detailOn || isVis('novel-home');
    const shell = $('app-shell');

    if (anyOverlay && !bodyScrollLocked) {
      savedBodyScrollY = window.scrollY || document.documentElement.scrollTop || 0;
      bodyScrollLocked = true;
      document.documentElement.classList.add('scroll-locked');
      if (shell) shell.style.marginTop = savedBodyScrollY ? `-${savedBodyScrollY}px` : '';
    } else if (!anyOverlay && bodyScrollLocked) {
      bodyScrollLocked = false;
      document.documentElement.classList.remove('scroll-locked');
      if (shell) shell.style.marginTop = '';
      if (savedBodyScrollY > 0) window.scrollTo(0, savedBodyScrollY);
    }

    // Lock ONLY the individual background scroll containers (never parent wrappers that contain child drawers!)
    const lockEl = (id, locked) => {
      const el = $(id);
      if (el) el.classList.toggle('scroll-locked-el', Boolean(locked));
    };
    lockEl('detail-body', detailOn && (novelOn || mangaOn || modalOn || loginOn || lightboxOn));
    lockEl('manga-stage', mangaOn && (modalOn || loginOn || lightboxOn));
    lockEl('novel-scroll', novelOn && (tocOn || volOn || modalOn || loginOn || lightboxOn));
    lockEl('novel-toc-list', tocOn && (modalOn || loginOn || lightboxOn));
    lockEl('novel-vol-list', volOn && (modalOn || loginOn || lightboxOn));
    lockEl('modal-body', modalOn && (loginOn || lightboxOn));
  }

  function installScrollLockObserver() {
    const ids = ['online-detail', 'novel-home', 'manga-reader', 'novel-reader', 'novel-toc-drawer', 'novel-vol-drawer', 'modal-overlay', 'lightbox', 'login-view'];
    const obs = new MutationObserver(() => syncScrollLock());
    for (const id of ids) {
      const el = $(id);
      if (el) obs.observe(el, { attributes: true, attributeFilter: ['class'] });
    }
    syncScrollLock();
  }

  function syncIosStatusClearance() {
    const shield = $('ios-status-shield');
    const isStandalone = Boolean(
      window.navigator.standalone ||
      (window.matchMedia && window.matchMedia('(display-mode: standalone)').matches)
    );
    const isIOS = /iPhone|iPad|iPod/i.test(navigator.userAgent || '') ||
      (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
    const safeTop = shield ? shield.getBoundingClientRect().height : 0;
    document.documentElement.classList.toggle('ios-translucent-pwa', Boolean(isIOS && isStandalone && safeTop > 0));
  }

  function escapeHtml(s) {
    return String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  function escapeAttr(s) { return escapeHtml(s); }

  installScrollLockObserver();
  syncIosStatusClearance();
  requestAnimationFrame(syncIosStatusClearance);
  window.addEventListener('resize', syncIosStatusClearance, { passive: true });
  window.addEventListener('orientationchange', syncIosStatusClearance, { passive: true });

// ==================== Audiobook Module (Tab, Player, Media Session, Progress) ====================

const AUDIO_RATE_KEY = 'cr_audio_rate';
const AUDIO_LOCAL_PROG_PREFIX = 'cr_audio_prog_';
const AUDIO_RATES = [0.75, 1, 1.25, 1.5, 1.75, 2];
const AUDIO_SLEEP_MODES = [0, 15, 30, 60, 'chapter']; // 0=關, 數字=分鐘, 'chapter'=本章結束
const AUDIO_NEAR_END_SEC = 3;
const AUDIO_LOCAL_SAVE_INTERVAL_MS = 5000;
const AUDIO_REMOTE_DEBOUNCE_MS = 9000;

const audioState = {
  inited: false,
  book: null,           // 當前有聲書 Book
  meta: null,           // GET /api/books/{id}/audio/meta 回傳
  tracks: [],
  trackIdx: 0,
  rate: 1,
  sleepModeIdx: 0,
  sleepEndAt: 0,        // 分鐘倒數結束時間戳 (ms)
  sleepTickTimer: null,
  pendingSeekSec: null,
  pendingStartPct: null,
  loadSeq: 0,
  lastLocalSaveAt: 0,
  remoteSaveTimer: null,
  dirtyProgress: false,
  matchedNovel: null,
};

function audioNormText(s) {
  const raw = String(s || '').trim();
  if (!raw) return '';
  if (typeof normTitle === 'function') return normTitle(raw);
  if (typeof toTrad === 'function') return toTrad(raw).toLowerCase();
  return raw.toLowerCase();
}

function audioToast(msg) {
  if (typeof toast === 'function') {
    toast(msg);
    return;
  }
  const el = $('toast');
  if (!el) return;
  el.textContent = msg;
  el.classList.remove('hidden');
  clearTimeout(el.__t);
  el.__t = setTimeout(() => el.classList.add('hidden'), 2200);
}

function getAudioEl() {
  return $('cr-audio-el');
}

function isAudioActivelyPlaying() {
  const el = getAudioEl();
  return Boolean(el && !el.paused && !el.ended && el.src);
}

function formatAudioTime(sec) {
  if (!Number.isFinite(sec) || sec < 0) sec = 0;
  const total = Math.floor(sec);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const mm = String(m).padStart(2, '0');
  const ss = String(s).padStart(2, '0');
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

function getAudioBookCoverUrl(bookId) {
  return `/api/books/${encodeURIComponent(bookId)}/cover?m=${encodeURIComponent(bookById.get(bookId)?.modifiedTime || '')}`;
}

function audioLocalProgressKey(bookId) {
  const uid = (state && state.userId) ? state.userId + '_' : '';
  return AUDIO_LOCAL_PROG_PREFIX + uid + bookId;
}

function readLocalAudioProgress(bookId) {
  try {
    const raw = localStorage.getItem(audioLocalProgressKey(bookId));
    return raw ? JSON.parse(raw) : null;
  } catch (_) {
    return null;
  }
}

function writeLocalAudioProgress(bookId, prog) {
  state.progress[bookId] = prog;
  saveLocalProgressMirror();
  try {
    localStorage.setItem(audioLocalProgressKey(bookId), JSON.stringify(prog));
  } catch (_) {}
}

// 取伺服器 state.progress 與 localStorage 中較新的一份
function getMergedAudioProgress(bookId) {
  const remote = (state.progress && state.progress[bookId]) || null;
  const local = readLocalAudioProgress(bookId);
  if (!remote) return local;
  if (!local) return remote;
  const rt = Date.parse(remote.updatedAt || '') || 0;
  const lt = Date.parse(local.updatedAt || '') || 0;
  return lt > rt ? local : remote;
}


function loadSavedAudioRate() {
  try {
    const v = parseFloat(localStorage.getItem(AUDIO_RATE_KEY));
    if (AUDIO_RATES.includes(v)) return v;
  } catch (_) {}
  return 1;
}

function saveAudioRate(rate) {
  audioState.rate = rate;
  try {
    localStorage.setItem(AUDIO_RATE_KEY, String(rate));
  } catch (_) {}
  const el = getAudioEl();
  if (el) el.playbackRate = rate;
  updateMediaSessionPosition();
}

function findMatchingNovelBook(audioBook) {
  if (!audioBook || !Array.isArray(state.books)) return null;
  const target = audioNormText(audioBook.title);
  if (!target) return null;
  return state.books.find((b) =>
    b.type === 'novel' && audioNormText(b.title) === target
  ) || null;
}

function setAudioCoverImages(coverUrl) {
  const pairs = [
    [$('audio-mini-cover'), $('audio-mini-cover-fb')],
  ];
  pairs.forEach(([img, fb]) => {
    if (!img || !fb) return;
    if (!coverUrl) {
      img.classList.add('hidden');
      img.removeAttribute('src');
      fb.classList.remove('hidden');
      return;
    }
    img.onload = () => {
      img.classList.remove('hidden');
      fb.classList.add('hidden');
    };
    img.onerror = () => {
      img.classList.add('hidden');
      fb.classList.remove('hidden');
    };
    img.src = coverUrl;
  });
}

function syncMiniBarVisibility() {
  const mini = $('audio-mini-bar');
  if (!mini) return;
  const shouldShow = Boolean(audioState.book);
  mini.classList.toggle('hidden', !shouldShow);
  document.body.classList.toggle('has-audio-mini', shouldShow);
}

function syncAudioPlayButtons() {
  const el = getAudioEl();
  const playing = Boolean(el && !el.paused && !el.ended);
  const icon = playing ? '⏸' : '▶';
  const miniPlayBtn = $('audio-mini-play');
  if (miniPlayBtn) miniPlayBtn.textContent = icon;
  if ('mediaSession' in navigator) {
    try {
      navigator.mediaSession.playbackState = playing ? 'playing' : 'paused';
    } catch (_) {}
  }
}

function syncAudioTrackUI() {
  const book = audioState.book;
  const track = audioState.tracks[audioState.trackIdx];
  if (!book || !track) return;

  const total = audioState.tracks.length;
  const numText = `第 ${audioState.trackIdx + 1} / ${total} 章`;
  const titleText = track.title || track.name;

  if ($('audio-mini-title')) $('audio-mini-title').textContent = book.title;
  if ($('audio-mini-track')) $('audio-mini-track').textContent = `${numText} · ${titleText}`;

  updateMediaSessionMetadata();
}

function syncAudioTimeUI(curSec, durSec) {
  const cur = Number.isFinite(curSec) && curSec >= 0 ? curSec : 0;
  const dur = Number.isFinite(durSec) && durSec > 0 ? durSec : 0;

  if ($('audio-mini-time')) $('audio-mini-time').textContent = `${formatAudioTime(cur)} / ${formatAudioTime(dur)}`;
  const pct = dur > 0 ? Math.min(100, Math.max(0, (cur / dur) * 100)) : 0;
  const miniProg = $('audio-mini-progress');
  if (miniProg) miniProg.style.width = `${pct.toFixed(2)}%`;
}

async function openAudiobook(book, opts = {}) {
  if (!book || !book.id) return;
  if (!opts.meta) cancelLoad('sentence');
  const seq = ++audioState.loadSeq;

  // 若先前已在聽別本書，先立刻保存舊書進度
  if (audioState.book && audioState.book.id !== book.id) {
    saveAudioProgressNow({ beacon: false });
  }

  // 若點擊的是當前已載入的同一本書，直接展開播放器即可
  if (audioState.book && audioState.book.id === book.id && audioState.tracks.length > 0 && opts.trackIndex == null) {
    syncAudioTrackUI();
    syncMiniBarVisibility();
    return;
  }

  let meta;
  try {
    meta = opts.meta || await api(`/api/books/${encodeURIComponent(book.id)}/audio/meta`);
  } catch (err) {
    if (seq !== audioState.loadSeq) return;
    audioToast('無法載入有聲書資訊：' + (err && err.message ? err.message : err));
    return;
  }
  if (seq !== audioState.loadSeq) return;

  const tracks = Array.isArray(meta && meta.tracks) ? meta.tracks : [];
  if (tracks.length === 0) {
    audioToast('此有聲書沒有可播放的音檔');
    return;
  }

  audioState.book = book;
  audioState.meta = meta;
  audioState.tracks = tracks;
  audioState.matchedNovel = findMatchingNovelBook(book);
  setAudioCoverImages(getAudioBookCoverUrl(book.id));
  syncMiniBarVisibility();

  // 依進度恢復章節與秒數（距結尾 <= 3 秒自動跳下一章）
  let startIdx = 0;
  let startSec = 0;
  if (typeof opts.trackIndex === 'number') {
    startIdx = Math.max(0, Math.min(tracks.length - 1, opts.trackIndex));
    startSec = Math.max(0, Number(opts.startSec) || 0);
  } else {
    const prog = getMergedAudioProgress(book.id);
    if (prog) state.progress[book.id] = prog;
    if (prog) {
      startIdx = Math.max(0, Math.min(tracks.length - 1, Number(prog.chapter) || 0));
      const savedSec = Math.max(0, Number(prog.audioSec) || 0);
      const savedDur = Math.max(0, Number(prog.audioDuration) || 0);
      if (savedDur > 0 && savedDur - savedSec <= AUDIO_NEAR_END_SEC) {
        if (startIdx + 1 < tracks.length) {
          startIdx += 1;
          startSec = 0;
        } else {
          startSec = 0;
        }
      } else {
        startSec = savedSec;
      }
    }
  }

  loadAudioTrack(startIdx, { startSec, startPct: opts.startPct, autoplay: opts.autoplay !== false });
}

function loadTrackTiming(track, nextIdx) {
  const bookId = audioState.book.id;
  audioState.timing = null;
  clearNovelAudioHighlight();
  if (track.timingUrl) fetchTimingByUrl(track.timingUrl).then(data => {
    if (audioState.book?.id === bookId && audioState.trackIdx === nextIdx && audioState.tracks[nextIdx] === track) audioState.timing = data;
  });
}

function loadAudioTrack(idx, { startSec = 0, startPct = null, autoplay = true } = {}) {
  const el = getAudioEl();
  const track = audioState.tracks[idx];
  if (!el || !track) return;

  audioState.trackIdx = idx;
  loadTrackTiming(track, idx);
  audioState.pendingSeekSec = startSec > 0 ? startSec : null;
  audioState.pendingStartPct = (startSec > 0 || startPct == null) ? null : Math.max(0, Math.min(1, Number(startPct) || 0));
  audioState.dirtyProgress = true;

  syncAudioTrackUI();
  syncAudioTimeUI(startSec, 0);

  // 同一個持久 <audio> 元素直接換 src 並 play，確保 iOS 背景連播不中斷
  el.src = track.streamUrl;
  el.playbackRate = audioState.rate;
  el.load();

  if (autoplay) {
    const p = el.play();
    if (p && typeof p.catch === 'function') {
      p.catch(() => {
        // 瀏覽器阻擋自動播放時退回暫停狀態，等使用者點擊
        syncAudioPlayButtons();
      });
    }
  }
  syncAudioPlayButtons();
}

function switchAudioTrack(nextIdx, { autoplay = true } = {}) {
  if (nextIdx < 0 || nextIdx >= audioState.tracks.length) return;
  saveAudioProgressNow({ beacon: false });
  const prog = audioState.book ? getMergedAudioProgress(audioState.book.id) : null;
  const savedChPos = prog && prog.chapterPositions ? Number(prog.chapterPositions[String(nextIdx)]) : 0;
  const startSec = Number.isFinite(savedChPos) && savedChPos > 0 ? savedChPos : 0;
  loadAudioTrack(nextIdx, { startSec, autoplay });
}

function toggleAudioPlay() {
  const el = getAudioEl();
  if (!el || !audioState.book) return;
  if (el.paused || el.ended) {
    el.playbackRate = audioState.rate;
    const p = el.play();
    if (p && typeof p.catch === 'function') {
      p.catch(() => audioToast('無法開始播放，請再試一次'));
    }
  } else {
    el.pause();
  }
}

function seekAudioBy(deltaSec) {
  const el = getAudioEl();
  if (!el || !audioState.book) return;
  const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : Infinity;
  const next = Math.max(0, Math.min(dur, (el.currentTime || 0) + deltaSec));
  el.currentTime = next;
  syncAudioTimeUI(next, el.duration);
  updateMediaSessionPosition();
  saveAudioProgressNow({ beacon: false });
}

// --- 睡眠定時（關 / 15 / 30 / 60 / 本章結束） ---
function clearSleepTimer() {
  audioState.sleepModeIdx = 0;
  audioState.sleepEndAt = 0;
  if (audioState.sleepTickTimer) {
    clearInterval(audioState.sleepTickTimer);
    audioState.sleepTickTimer = null;
  }
}

function updateMediaSessionMetadata() {
  if (!('mediaSession' in navigator) || typeof MediaMetadata === 'undefined') return;
  const book = audioState.book;
  const track = audioState.tracks[audioState.trackIdx];
  if (!book || !track) return;

  const coverRel = getAudioBookCoverUrl(book.id);
  const coverAbs = new URL(coverRel, window.location.origin).href;

  try {
    navigator.mediaSession.metadata = new MediaMetadata({
      title: track.title || track.name,
      artist: book.title,
      album: 'CloudReader 有聲書',
      artwork: [
        { src: coverAbs, sizes: '360x512', type: 'image/jpeg' },
      ],
    });
  } catch (_) {}
}

function updateMediaSessionPosition() {
  if (!('mediaSession' in navigator) || typeof navigator.mediaSession.setPositionState !== 'function') return;
  const el = getAudioEl();
  if (!el || !Number.isFinite(el.duration) || el.duration <= 0) return;
  const pos = Math.max(0, Math.min(el.duration, Number(el.currentTime) || 0));
  const rate = Number(el.playbackRate) || audioState.rate || 1;
  try {
    navigator.mediaSession.setPositionState({
      duration: el.duration,
      playbackRate: rate,
      position: pos,
    });
  } catch (_) {}
}

function bindMediaSessionHandlers() {
  if (!('mediaSession' in navigator)) return;
  const setHandler = (action, fn) => {
    try {
      navigator.mediaSession.setActionHandler(action, fn);
    } catch (_) {}
  };

  setHandler('play', () => {
    const el = getAudioEl();
    if (el && audioState.book) {
      el.playbackRate = audioState.rate;
      el.play().catch(() => {});
    }
  });
  setHandler('pause', () => {
    const el = getAudioEl();
    if (el) el.pause();
  });
  setHandler('seekbackward', (details) => {
    seekAudioBy(-(details && details.seekOffset ? details.seekOffset : 15));
  });
  setHandler('seekforward', (details) => {
    seekAudioBy(details && details.seekOffset ? details.seekOffset : 15);
  });
  setHandler('previoustrack', () => {
    if (audioState.trackIdx > 0) switchAudioTrack(audioState.trackIdx - 1);
  });
  setHandler('nexttrack', () => {
    if (audioState.trackIdx + 1 < audioState.tracks.length) switchAudioTrack(audioState.trackIdx + 1);
  });
  setHandler('seekto', (details) => {
    const el = getAudioEl();
    if (!el || !details || !Number.isFinite(details.seekTime)) return;
    if (details.fastSeek && typeof el.fastSeek === 'function') {
      el.fastSeek(details.seekTime);
    } else {
      el.currentTime = details.seekTime;
    }
    syncAudioTimeUI(el.currentTime, el.duration);
    updateMediaSessionPosition();
    saveAudioProgressNow({ beacon: false });
  });
}

// ==================== 4) 進度儲存（localStorage 5s + 防抖 9s + sendBeacon 兜底） ====================

function buildAudioProgressPayload() {
  const book = audioState.book;
  const el = getAudioEl();
  if (!book || !el) return null;

  const total = Math.max(1, audioState.tracks.length || Number(book.pageCount) || 1);
  const chapter = audioState.trackIdx;
  const sec = Number.isFinite(el.currentTime) && el.currentTime >= 0 ? Math.round(el.currentTime * 10) / 10 : 0;
  const dur = Number.isFinite(el.duration) && el.duration > 0 ? Math.round(el.duration * 10) / 10 : 0;
  const scrollPct = dur > 0 ? Math.min(1, Math.max(0, sec / dur)) : 0;

  const prev = state.progress[book.id];
  const chapterPositions = prev?.chapterPositions || {};
  chapterPositions[String(chapter)] = Math.floor(sec);

  return {
    bookId: book.id,
    chapter,
    page: 0,
    total,
    scrollPct,
    audioSec: sec,
    audioDuration: dur,
    chapterPositions,
    updatedAt: new Date().toISOString(),
  };
}

function sendAudioProgressRemote(payload, { beacon = false } = {}) {
  if (!payload) return;

  if (beacon && typeof navigator.sendBeacon === 'function') {
    try {
      const blob = new Blob([JSON.stringify(payload)], { type: 'application/json' });
      if (navigator.sendBeacon('/api/progress', blob)) return;
    } catch (_) {}
  }

  fetch('/api/progress', {
    method: 'POST',
    credentials: 'same-origin',
    keepalive: Boolean(beacon),
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  }).catch(() => {});
}

function scheduleAudioProgressSave() {
  if (!audioState.book) return;
  const now = Date.now();
  const payload = buildAudioProgressPayload();
  if (!payload) return;

  if (!state.progress) state.progress = {};
  state.progress[payload.bookId] = payload;
  mergedMemo = null;
  audioState.dirtyProgress = true;

  // 播放中每 5 秒寫入 localStorage
  if (now - audioState.lastLocalSaveAt >= AUDIO_LOCAL_SAVE_INTERVAL_MS) {
    audioState.lastLocalSaveAt = now;
    writeLocalAudioProgress(payload.bookId, payload);
  }

  // 防抖 9 秒（8–10 秒區間）批次 POST /api/progress
  if (!audioState.remoteSaveTimer) {
    audioState.remoteSaveTimer = setTimeout(() => {
      audioState.remoteSaveTimer = null;
      const latest = buildAudioProgressPayload();
      if (!latest) return;
      state.progress[latest.bookId] = latest;
      writeLocalAudioProgress(latest.bookId, latest);
      audioState.lastLocalSaveAt = Date.now();
      audioState.dirtyProgress = false;
      sendAudioProgressRemote(latest, { beacon: false });
    }, AUDIO_REMOTE_DEBOUNCE_MS);
  }
}

function saveAudioProgressNow({ beacon = false } = {}) {
  if (audioState.remoteSaveTimer) {
    clearTimeout(audioState.remoteSaveTimer);
    audioState.remoteSaveTimer = null;
  }
  const payload = buildAudioProgressPayload();
  if (!payload) return;

  if (!state.progress) state.progress = {};
  state.progress[payload.bookId] = payload;
  mergedMemo = null;
  writeLocalAudioProgress(payload.bookId, payload);
  audioState.lastLocalSaveAt = Date.now();
  audioState.dirtyProgress = false;

  sendAudioProgressRemote(payload, { beacon });
}



// --- 閱讀↔有聲書位置同步（Gemini 規劃，Muse 對照現有程式調整） ---
function audioStripFilePrefix(v) {
  const t = String(v || '').trim();
  const stripped = t.replace(/^(?:(?:v|vol\.?)\s*\d+[_\s.\-、:：]+)?(?:\d{1,3}[_\s.\-、:：]+|\d+[_\-、:：]+)(?=\S)/i, '');
  return stripped || t;
}

function audioChapterFullNorm(v) {
  return audioNormText(audioStripFilePrefix(v));
}

function audioParseCnNum(raw) {
  const s = String(raw || '').trim();
  if (!s) return null;
  if (/^\d+$/.test(s)) return parseInt(s, 10);
  const digits = { '零': 0, '〇': 0, '一': 1, '二': 2, '兩': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9 };
  const units = { '十': 10, '百': 100, '千': 1000 };
  if (!/[十百千]/.test(s)) {
    let out = 0;
    for (const ch of s) {
      if (!(ch in digits)) return null;
      out = out * 10 + digits[ch];
    }
    return out;
  }
  let total = 0;
  let num = 0;
  let hasNum = false;
  for (const ch of s) {
    if (ch in digits) {
      num = digits[ch];
      hasNum = true;
    } else if (ch in units) {
      total += (hasNum ? num : 1) * units[ch];
      num = 0;
      hasNum = false;
    } else {
      return null;
    }
  }
  return total + (hasNum ? num : 0);
}

function audioChapterTag(v) {
  let t = audioStripFilePrefix(v);
  if (!t) return null;
  t = t.replace(/^[【\[「『〈《(（]+\s*/, '');
  const withoutVol = t.replace(/^(?:(?:v|vol\.?)\s*\d+|第\s*[\d一二三四五六七八九十百千零〇兩两]+\s*卷)[】\]」』〉》)）_\s.\-、:：]+/i, '');
  if (withoutVol !== t && /^(?:第\s*[\d一二三四五六七八九十百千零〇兩两]+\s*[章節节回話话幕部篇集]|序章|序幕|楔子|最終章|最终章|終章|终章|尾聲|尾声|後記|后记|特典|番外|幕間|幕间|間章|间章|chapter|ch\.?|ep\.?|episode|prologue|epilogue|afterword)/i.test(withoutVol)) {
    t = withoutVol;
  }
  let m = t.match(/^第\s*([\d一二三四五六七八九十百千零〇兩两]+)\s*([章節节回話话卷幕部篇集])[】\]」』〉》)）_\s.\-、:：]*(.*)$/);
  if (m) {
    const num = audioParseCnNum(m[1]);
    if (num !== null) {
      const unit = m[2].replace('节', '節').replace('话', '話');
      const rest = audioNormText(m[3]);
      return { key: 'num:' + num + ':' + unit, bare: !rest, repeatable: false };
    }
  }
  m = t.match(/^(?:chapter|ch\.?|ep\.?|episode)\s*(\d+)[】\]」』〉》)）_\s.\-、:：]*(.*)$/i);
  if (m) {
    const num = parseInt(m[1], 10);
    const rest = audioNormText(m[2]);
    return { key: 'en:' + num, bare: !rest, repeatable: false };
  }
  const specialMap = {
    '序章': { name: '序章', repeatable: false },
    '序幕': { name: '序幕', repeatable: false },
    '楔子': { name: '楔子', repeatable: false },
    '最終章': { name: '終章', repeatable: false },
    '最终章': { name: '終章', repeatable: false },
    '終章': { name: '終章', repeatable: false },
    '终章': { name: '終章', repeatable: false },
    '尾聲': { name: '尾聲', repeatable: false },
    '尾声': { name: '尾聲', repeatable: false },
    '後記': { name: '後記', repeatable: false },
    '后记': { name: '後記', repeatable: false },
    '特典': { name: '特典', repeatable: true },
    '番外': { name: '番外', repeatable: true },
    '幕間': { name: '幕間', repeatable: true },
    '幕间': { name: '幕間', repeatable: true },
    '間章': { name: '間章', repeatable: true },
    '间章': { name: '間章', repeatable: true },
  };
  m = t.match(/^(prologue|epilogue|afterword)(?=$|[】\]」』〉》)）_\s.\-、:：])[】\]」』〉》)）_\s.\-、:：]*(.*)$/i);
  if (m) {
    const enMap = { prologue: '序章', epilogue: '終章', afterword: '後記' };
    const rest = audioNormText(m[2]);
    return { key: 'special:' + enMap[m[1].toLowerCase()], bare: !rest, repeatable: false };
  }
  m = t.match(/^(序章|序幕|楔子|最終章|最终章|終章|终章|尾聲|尾声|後記|后记|特典|番外|幕間|幕间|間章|间章)(?:篇)?(.*)$/);
  if (m) {
    const info = specialMap[m[1]];
    let tail = m[2] || '';
    let num = null;
    if (info.repeatable) {
      const nm = tail.match(/^\s*(?:(\d+)|([\d一二三四五六七八九十百千零〇兩两]+)(?=$|[】\]」』〉》)）_\s.\-、:：〈《「『（(]))(.*)$/);
      if (nm) {
        num = audioParseCnNum(nm[1] || nm[2]);
        tail = nm[3] || '';
      }
    }
    const rest = audioNormText(tail.replace(/^[】\]」』〉》)）_\s.\-、:：]+/, ''));
    if (num !== null) {
      return { key: 'special:' + info.name + ':' + num, bare: !rest, repeatable: false };
    }
    return { key: 'special:' + info.name, bare: !rest, repeatable: info.repeatable };
  }
  m = t.match(/^(.+?)(序章|最終章|最终章|終章|终章|後記|后记|特典|番外|幕間|幕间|間章|间章)(?:篇)?(?=$|[】\]」』〉》)）_\s.\-、:：〈《「『（(])(.*)$/);
  if (m) {
    const info = specialMap[m[2]];
    let tail = m[3] || '';
    let num = null;
    if (info.repeatable) {
      const nm = tail.match(/^\s*(?:(\d+)|([\d一二三四五六七八九十百千零〇兩两]+)(?=$|[】\]」』〉》)）_\s.\-、:：〈《「『（(]))(.*)$/);
      if (nm) {
        num = audioParseCnNum(nm[1] || nm[2]);
        tail = nm[3] || '';
      }
    }
    if (num !== null) {
      return { key: 'special:' + info.name + ':' + num, bare: false, repeatable: false };
    }
    return { key: 'special:' + info.name, bare: false, repeatable: info.repeatable };
  }
  return null;
}

function audioTagsMatch(tagA, tagB) {
  if (!tagA || !tagB || tagA.key !== tagB.key) return false;
  if (tagA.repeatable && !tagA.bare && !tagB.bare) return false;
  return true;
}

function audioIsNonAudioChapter(v) {
  let t = audioStripFilePrefix(v);
  t = t.replace(/^[【\[「『〈《(（\s]+|[】\]」』〉》)）\s]+$/g, '');
  if (!t) return false;
  return /^(?:插[圖图畫画]|彩[頁页插圖图]|封[面底]|書封|书封|扉[頁页]|書名[頁页]|书名[頁页]|目[錄录次]|版[權权](?:[頁页]|資[訊讯]|信[息息]|[聲声]明)?|著作[權权]|出版(?:資[訊讯]|信[息息])|(?:製|制)作(?:資[訊讯]|信[息息])|(?:人物|角色)介[紹绍]|登[場场]人物|(?:[內内]容|作品|作者)?[簡简]介|cover|toc|table\s*of\s*contents|copyright|illustrations?|title\s*page|colophon)(?:\s*[\d一二三四五六七八九十百零〇]+)?$/i.test(t);
}

function audioIsExtraChapter(v) {
  let t = audioStripFilePrefix(v);
  t = t.replace(/^[【\[「『〈《(（\s]+/, '');
  if (!t) return false;
  return /^(?:短篇|附[錄录]|小劇[場场]|小剧场|特別篇|特别篇|外[傳传]|ss(?=$|[\s_\-.:：〈《「『（(])|bonus(?=$|[\s_\-.:：])|extra(?=$|[\s_\-.:：]))/i.test(t);
}

function audioFindTitleMatch(queryTitle, items) {
  if (!Array.isArray(items) || !items.length) return -1;
  const wantedFull = audioChapterFullNorm(queryTitle);
  if (wantedFull) {
    for (let i = 0; i < items.length; i++) {
      if (audioChapterFullNorm(items[i] && items[i].title) === wantedFull) return i;
    }
  }
  const wantedTag = audioChapterTag(queryTitle);
  if (wantedTag) {
    for (let i = 0; i < items.length; i++) {
      if (audioTagsMatch(wantedTag, audioChapterTag(items[i] && items[i].title))) return i;
    }
  }
  const wantedSub = audioChapterNorm(queryTitle);
  if (wantedSub) {
    for (let i = 0; i < items.length; i++) {
      const itemTitle = items[i] && items[i].title;
      const itemTag = audioChapterTag(itemTitle);
      if (wantedTag && itemTag && wantedTag.key !== itemTag.key) continue;
      if (audioChapterNorm(itemTitle) === wantedSub) return i;
    }
    for (let i = 0; i < items.length; i++) {
      const itemTitle = items[i] && items[i].title;
      const itemTag = audioChapterTag(itemTitle);
      if (wantedTag && itemTag && wantedTag.key !== itemTag.key) continue;
      const t = audioChapterNorm(itemTitle);
      if (t && Math.min(t.length, wantedSub.length) >= 2 && (t.includes(wantedSub) || wantedSub.includes(t))) {
        return i;
      }
    }
  }
  return -1;
}

function audioChapterNorm(v) {
  let t = String(v || '').trim();
  t = t.replace(/^(?:(?:(?:v|vol\.?|c|ch\.?|ep\.?)\s*\d+|\d+)[_\s.\-、:：]*){1,3}/i, '');
  t = t.replace(/^(?:第\s*[\d一二三四五六七八九十百千零〇兩两]+\s*[章節节回話话卷幕部篇集])\s*[_\s.\-、:：]*/, '');
  return audioNormText(t);
}


function findMatchingAudiobookForNovel() {
  const norm = (v) => audioNormText(String(v || '')).replace(/(有聲書|有声书|audiobook)$/i, '');
  const wanted = [state.novelBook && state.novelBook.title, state.novelRawTitle].map(norm).filter(Boolean);
  if (!wanted.length) return null;
  const candidates = (state.books || []).filter((b) => b && b.type === 'audiobook');
  for (const b of candidates) { const t = norm(b.title); if (t && wanted.includes(t)) return b; }
  for (const b of candidates) {
    const t = norm(b.title);
    if (t && wanted.some((w) => t.includes(w) || w.includes(t))) return b;
  }
  return null;
}

function syncNovelAudioButton() {
  const btn = $('novel-audiobook');
  if (!btn) return;
  const matched = state.novelKind === 'drive' ? findMatchingAudiobookForNovel() : null;
  state.novelAudiobook = matched;
  if (!matched) state.novelAudioMode = false;
  btn.classList.toggle('hidden', !matched);
  btn.classList.toggle('active', Boolean(matched && state.novelAudioMode));
}
function unwrapNovelSentencesForAudio(rootEl) {
  clearNovelAudioHighlight(); novelSentenceState.spans = []; novelSentenceState.totalChars = 0;
  if (!rootEl) return;
  rootEl.querySelectorAll('span.audio-sent').forEach((sp) => sp.replaceWith(document.createTextNode(sp.textContent || '')));
  rootEl.normalize();
}
function toggleNovelAudioMode() {
  const audioBook = state.novelAudiobook || findMatchingAudiobookForNovel();
  if (!audioBook) { toast('找不到對應的有聲書'); return; }
  state.novelAudiobook = audioBook;
  state.novelAudioMode = !state.novelAudioMode;
  syncNovelAudioButton();
  if (state.novelAudioMode) {
    wrapNovelSentencesForAudio($('novel-content'));
    toast('🎧 有聲書模式已開啟，點擊句子即可播放');
  } else {
    stopAndCloseAudio();
    unwrapNovelSentencesForAudio($('novel-content'));
    toast('已關閉有聲書模式');
  }
}
async function openNovelHome(series) {
  if (!series || !series.primaryNovelBook || series.primaryNovelBook.type !== 'novel') return;
  state.novelHomeSeries = series;
  const latestNovel = (series.latestNovelBook && series.latestNovelBook.type === 'novel') ? series.latestNovelBook
    : (series.latestBook && series.latestBook.type === 'novel') ? series.latestBook : null;
  state.novelHomeBook = latestNovel || series.primaryNovelBook;
  state.novelHomeVolReversed = false;
  $('novel-home').classList.remove('hidden');
  if ($('novel-home-body')) $('novel-home-body').scrollTop = 0;
  await renderNovelHome();
}
function closeNovelHome() {
  state.novelHomeSeq++; state.novelHomeSeries = null; state.novelHomeBook = null;
  if ($('novel-home')) $('novel-home').classList.add('hidden');
  if (maybeApplyPendingSwReload()) return;
  renderActiveTab();
}
async function renderNovelHome() {
  const ser = state.novelHomeSeries; const book = state.novelHomeBook;
  const body = $('novel-home-body');
  if (!ser || !book || book.type !== 'novel' || !body) return;
  const seq = ++state.novelHomeSeq;
  let volumeEntries = Array.isArray(ser.novelVolumeEntries) ? ser.novelVolumeEntries.filter((x) => x && x.book && x.book.type === 'novel') : [];
  if (!volumeEntries.length && Array.isArray(ser.novelBooks) && ser.novelBooks.length) {
    volumeEntries = ser.novelBooks.filter((b) => b && b.type === 'novel').map((b) => ({ book: b, label: b.title || '未命名' }));
  }
  if (!volumeEntries.length) {
    const seenVolIds = new Set();
    for (const v of (ser.variants || [])) for (const x of (v.books || [])) {
      if (!x.book || x.book.type !== 'novel' || seenVolIds.has(x.book.id)) continue;
      seenVolIds.add(x.book.id);
      volumeEntries.push({ book: x.book, label: x.chunkLabel || x.book.title || '未命名' });
    }
    volumeEntries.sort((a, b) => compareDriveVolumeBooks(a.book, b.book));
  }
  if (!volumeEntries.length) volumeEntries = [{ book, label: book.title || '未命名' }];
  const currentVol = volumeEntries.find((x) => x.book.id === book.id);
  const volLabel = volumeEntries.length > 1 && currentVol ? currentVol.label : '';
  const seriesBooks = volumeEntries.map((x) => x.book);
  const favBook = seriesBooks.find((b) => favByKey.has(driveFavKey(b.id))) || null;
  const isFav = Boolean(favBook) || state.favorites.some((f) => f.name === ser.title);
  const prog = state.progress[book.id] || null;
  const hasProg = Boolean(prog && prog.total > 0);
  if ($('novel-home-topbar-title')) $('novel-home-topbar-title').textContent = ser.title;
  const metaKey = `${book.id}:${book.modifiedTime || ''}`;
  const cached = novelMetaMemCache.get(metaKey);
  let chapters = cached && Array.isArray(cached.chapters) ? cached.chapters : null;
  const chHtml = (list) => !list ? '<div class="manga-loading">載入章節目錄中...</div>'
    : list.map((ch, idx) => `<button class="chapter-row novel-home-ch-row ${prog && prog.chapter === idx ? 'last-read' : ''}" data-ch-idx="${idx}" type="button"><span>${escapeHtml(ch.title || `第 ${idx + 1} 章`)}</span><span class="chapter-date">${prog && prog.chapter === idx ? '上次看到' : ''}</span></button>`).join('');
  body.innerHTML = `
    <div class="detail-hero-wrap"><div class="detail-hero">
      <img class="detail-cover" src="${escapeAttr(bookCoverURL(book))}" onerror="this.style.visibility='hidden'" />
      <div class="detail-info"><div class="detail-title">${escapeHtml(ser.title)}</div>
      <div class="detail-author" id="novel-home-author">${hasProg ? `${volLabel ? escapeHtml(volLabel) + ' · ' : ''}讀到第 ${(prog.chapter || 0) + 1} / ${prog.total} 章` : (chapters ? `${volLabel ? escapeHtml(volLabel) + ' · ' : ''}共 ${chapters.length} 章` : '載入章節中...')}</div>
      <div class="detail-tags"><span class="detail-tag">小說</span>${ser.hasAudiobook ? '<span class="novel-home-audio-tag">🎧 有聲書</span>' : ''}</div></div>
    </div></div>
    <div class="detail-inner">
      <div class="detail-actions"><button id="btn-novel-home-continue" class="btn-primary" style="flex:1" type="button">${hasProg ? '▶ 繼續閱讀' : '▶ 開始閱讀'}</button><button id="btn-novel-home-fav" class="btn-secondary" type="button">${isFav ? '♥ 已收藏' : '♡ 收藏'}</button></div>
      ${volumeEntries.length > 1 ? `<div class="novel-home-volume-head"><span>卷</span><button id="btn-novel-home-vol-reverse" class="btn-secondary novel-home-vol-reverse" type="button">${state.novelHomeVolReversed ? '正排' : '倒排'}</button></div><div id="novel-home-volume-list" class="novel-home-volume-list">${(state.novelHomeVolReversed ? [...volumeEntries].reverse() : volumeEntries).map((x) => `<button class="novel-home-volume-btn ${x.book.id === book.id ? 'active' : ''}" data-vol-id="${escapeAttr(x.book.id)}" type="button"${x.book.id === book.id ? ' aria-current="true"' : ''} title="${escapeAttr(x.label)}">${escapeHtml(x.label)}</button>`).join('')}</div>` : ''}
      <div class="section-header"><span id="novel-home-ch-heading">章節目錄${volLabel ? `（${escapeHtml(volLabel)}${chapters ? `，共 ${chapters.length} 章` : ''}）` : (chapters ? `（共 ${chapters.length} 章）` : '')}</span></div>
      <div id="novel-home-ch-list" class="chapter-list">${chHtml(chapters)}</div>
    </div>`;
  // Guard against double-taps: disable home entry points while a volume is
  // opening; only the latest click's completion re-enables them.
  const openFromHome = async (target, override) => {
    const openSeq = ++state.novelHomeOpenSeq;
    const entryBtns = body.querySelectorAll('.novel-home-volume-btn, #btn-novel-home-continue, .novel-home-ch-row');
    entryBtns.forEach((b) => { b.disabled = true; });
    try {
      await openDriveNovel(target, override);
    } finally {
      if (openSeq === state.novelHomeOpenSeq) {
        body.querySelectorAll('.novel-home-volume-btn, #btn-novel-home-continue, .novel-home-ch-row')
          .forEach((b) => { b.disabled = false; });
      }
    }
  };
  const volList = $('novel-home-volume-list');
  if (volList) volList.onclick = (e) => {
    const btn = e.target.closest('.novel-home-volume-btn'); if (!btn || btn.disabled) return;
    const next = volumeEntries.find((x) => x.book.id === btn.dataset.volId);
    if (!next) return;
    state.novelHomeBook = next.book;
    openFromHome(next.book);
  };
  const volReverseBtn = $('btn-novel-home-vol-reverse');
  if (volReverseBtn) volReverseBtn.onclick = () => {
    state.novelHomeVolReversed = !state.novelHomeVolReversed;
    renderNovelHome();
  };
  $('btn-novel-home-continue').onclick = () => openFromHome(book);
  $('btn-novel-home-fav').onclick = async () => { await toggleDriveBookFavorite(favBook || book, ser.title); if (seq === state.novelHomeSeq) renderNovelHome(); };
  $('novel-home-ch-list').onclick = (e) => {
    const row = e.target.closest('.novel-home-ch-row'); if (!row) return;
    const idx = Number(row.dataset.chIdx);
    openFromHome(book, { chapterIdx: idx, scrollPct: getSavedChapterPosition(book.id, idx) });
  };
  if (!chapters) {
    try {
      const opened = await api(novelOpenRequestURL(book));
      if (seq !== state.novelHomeSeq || !state.novelHomeBook || state.novelHomeBook.id !== book.id) return;
      chapters = opened.chapters || [];
      novelMetaMemCache.set(metaKey, { title: opened.title || book.title, chapters });
      if ($('novel-home-ch-heading')) $('novel-home-ch-heading').textContent = `章節目錄（${volLabel ? volLabel + '，' : ''}共 ${chapters.length} 章）`;
      if ($('novel-home-author') && !hasProg) $('novel-home-author').textContent = `${volLabel ? volLabel + ' · ' : ''}共 ${chapters.length} 章`;
      if ($('novel-home-ch-list')) $('novel-home-ch-list').innerHTML = chHtml(chapters);
    } catch (e) {
      if (seq === state.novelHomeSeq && state.novelHomeBook && state.novelHomeBook.id === book.id && $('novel-home-ch-list')) $('novel-home-ch-list').innerHTML = `<div class="manga-loading">章節載入失敗：${escapeHtml(e.message)}</div>`;
    }
  }
}

function matchChapterToTrack(chapterTitle, chapterIdx, tracks) {
  if (!Array.isArray(tracks) || !tracks.length) return -1;
  const matched = audioFindTitleMatch(chapterTitle, tracks);
  if (matched >= 0) return matched;
  if (audioIsNonAudioChapter(chapterTitle)) return -1;
  let taggedTracks = 0;
  for (let i = 0; i < tracks.length; i++) {
    if (audioChapterTag(tracks[i] && tracks[i].title)) taggedTracks++;
  }
  const tracksHaveTags = taggedTracks * 2 >= tracks.length;
  const idx = (chapterIdx != null && chapterIdx !== '' && Number.isFinite(Number(chapterIdx)))
    ? Math.floor(Number(chapterIdx))
    : 0;
  if (tracksHaveTags) {
    if (audioChapterTag(chapterTitle) || audioIsExtraChapter(chapterTitle)) return -1;
    if (idx < 0 || idx >= tracks.length) return -1;
  } else if (taggedTracks > 0 && audioIsExtraChapter(chapterTitle) && (idx < 0 || idx >= tracks.length)) {
    return -1;
  }
  return Math.max(0, Math.min(tracks.length - 1, idx));
}

function resolveAudioNovelStart(override, chapters) {
  const ov = override || {};
  let chapterIdx = audioFindTitleMatch(ov.chapterTitle, chapters);
  if (
    chapterIdx < 0 &&
    Array.isArray(chapters) &&
    chapters.length > 0 &&
    ov.chapterIdx != null &&
    ov.chapterIdx !== '' &&
    Number.isFinite(Number(ov.chapterIdx))
  ) {
    chapterIdx = Math.max(0, Math.min(chapters.length - 1, Math.floor(Number(ov.chapterIdx))));
  }
  return {
    chapterIdx,
    scrollPct: ov.scrollPct != null ? Math.max(0, Math.min(1, Number(ov.scrollPct) || 0)) : null,
  };
}

function showAudioLoadingMini() {
  const mini = $('audio-mini-bar');
  if (mini) mini.classList.remove('hidden');
  document.body.classList.add('has-audio-mini');
  if ($('audio-mini-track')) $('audio-mini-track').textContent = '載入有聲書中...';
}
async function openAudiobookFromNovel() {
  const request = beginLoad('sentence');
  showAudioLoadingMini();
  const audioBook = state.novelAudiobook || findMatchingAudiobookForNovel();
  if (!audioBook) { toast('找不到對應的有聲書'); syncMiniBarVisibility(); syncNovelAudioButton(); return; }
  const sc = $('novel-scroll');
  const max = sc ? sc.scrollHeight - sc.clientHeight : 0;
  const scrollPct = sc && max > 0 ? Math.max(0, Math.min(1, sc.scrollTop / max)) : 0;
  const chapter = state.novelChapters[state.novelChapterIdx] || null;
  try {
    const meta = (audioState.book?.id === audioBook.id && audioState.meta) || await api(`/api/books/${encodeURIComponent(audioBook.id)}/audio/meta`, { signal: request.signal });
    if (request.stale()) return;
    const tracks = (meta && meta.tracks) || [];
    if (!tracks.length) { toast('有聲書沒有可播放的音軌'); syncMiniBarVisibility(); return; }
    const trackIndex = matchChapterToTrack(chapter ? chapter.title : '', state.novelChapterIdx, tracks);
    if (trackIndex < 0) { toast('這一章沒有有聲書'); syncAudioTrackUI(); syncMiniBarVisibility(); return; }
    return openAudiobook(audioBook, { meta, trackIndex, startPct: scrollPct, autoplay: true });
  } catch (err) {
    if (request.stale()) return;
    toast('開啟有聲書失敗：' + ((err && err.message) || err)); syncMiniBarVisibility();
  }
}


// --- v28 點句跳轉 + 跟讀高亮（Gemini 規劃，Muse 調整） ---
const novelSentenceState = { spans: [], totalChars: 0, activeIdx: -1, lastAutoScrollAt: 0, manualScrollUntil: 0 };
const SENTENCE_SPLIT_RE = /[^。！？!?…\n]+(?:[。！？!?…]+[」』”’）】》"'\])]*|\n|$)|[。！？!?…]+[」』”’）】》"'\])]*/g;
function markNovelManualScroll() { novelSentenceState.manualScrollUntil = Date.now() + 10000; }
function clearNovelAudioHighlight() {
  const prev = novelSentenceState.spans[novelSentenceState.activeIdx];
  if (prev) prev.el.classList.remove('audio-sent-active');
  novelSentenceState.activeIdx = -1;
}
function wrapNovelSentencesForAudio(rootEl) {
  clearNovelAudioHighlight();
  novelSentenceState.spans = []; novelSentenceState.totalChars = 0;
  const skip = new Set(['SCRIPT','STYLE','NOSCRIPT','SVG','AUDIO','VIDEO','BUTTON','A','CODE','PRE']);
  const nodes = [];
  const walker = document.createTreeWalker(rootEl, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
      let cur = node.parentElement;
      while (cur && cur !== rootEl) {
        if (skip.has(cur.tagName) || cur.classList.contains('audio-sent')) return NodeFilter.FILTER_REJECT;
        cur = cur.parentElement;
      }
      return NodeFilter.FILTER_ACCEPT;
    },
  });
  let tn; while ((tn = walker.nextNode())) nodes.push(tn);
  let offset = 0; const spans = [];
  for (const node of nodes) {
    const matches = (node.nodeValue || '').match(SENTENCE_SPLIT_RE);
    if (!matches) continue;
    const frag = document.createDocumentFragment();
    for (const seg of matches) {
      const len = seg.replace(/\s+/g, '').length;
      if (!len) { frag.appendChild(document.createTextNode(seg)); continue; }
      const sp = document.createElement('span');
      sp.className = 'audio-sent';
      sp.dataset.charStart = String(offset);
      sp.dataset.charEnd = String(offset + len);
      sp.textContent = seg;
      frag.appendChild(sp);
      spans.push({ el: sp, start: offset, end: offset + len, text: seg.replace(/\s+/g, '') });
      offset += len;
    }
    if (node.parentNode) node.parentNode.replaceChild(frag, node);
  }
  novelSentenceState.spans = spans;
  novelSentenceState.totalChars = offset;
}
function syncNovelAudioSentenceHighlight({ forceScroll = false } = {}) {
  const el = getAudioEl();
  const reader = $('novel-reader');
  if (!state.novelAudioMode || !el || !reader || reader.classList.contains('hidden') || !state.novelAudiobook || !audioState.book ||
      audioState.book.id !== state.novelAudiobook.id || !Number.isFinite(el.duration) || el.duration <= 0 ||
      novelSentenceState.totalChars <= 0) { clearNovelAudioHighlight(); return; }
  const ch = state.novelChapters[state.novelChapterIdx] || null;
  const cache = novelSentenceState;
  if (cache.chapter !== ch || cache.tracks !== audioState.tracks || cache.chapterIdx !== state.novelChapterIdx) {
    cache.chapter = ch;
    cache.chapterIdx = state.novelChapterIdx;
    cache.tracks = audioState.tracks;
    cache.matchedTrackIdx = matchChapterToTrack(ch?.title || '', cache.chapterIdx, cache.tracks);
  }
  if (cache.matchedTrackIdx < 0 || cache.matchedTrackIdx !== audioState.trackIdx) {
    clearNovelAudioHighlight(); return;
  }
  const spans = novelSentenceState.spans;
  let idx = -1;
  if (audioState.timing) {
    const ts = timingSentenceByTime(audioState.timing, el.currentTime);
    // v40: 用字元位置對位，不靠文字比對（OpenCC 轉換/重複句會讓文字比對失敗）。
    // 閱讀器字數含章節標題等 timing 沒有的前綴，用總字數差估 offset。
    const tTotal = Number(audioState.timing.totalChars) || 0;
    if (tTotal > 0 && Number.isFinite(ts.charStart)) {
      const offset = Math.max(0, novelSentenceState.totalChars - tTotal);
      const target = ts.charStart + offset;
      let lo = 0, hi = spans.length - 1; idx = 0;
      while (lo <= hi) { const mid = (lo + hi) >> 1; if (spans[mid].start <= target) { idx = mid; lo = mid + 1; } else hi = mid - 1; }
    } else {
      const want = String(ts.text || '').replace(/\s+/g, '');
      idx = spans.findIndex((x) => x.text === want);
      if (idx < 0) idx = spans.findIndex((x) => want && (x.text.startsWith(want) || want.startsWith(x.text)));
    }
  }
  if (idx < 0) {
    const charPos = Math.max(0, Math.min(1, el.currentTime / el.duration)) * novelSentenceState.totalChars;
    let lo = 0, hi = spans.length - 1; idx = spans.length - 1;
    while (lo <= hi) { const mid = (lo + hi) >> 1; if (spans[mid].end > charPos) { idx = mid; hi = mid - 1; } else lo = mid + 1; }
  }
  if (idx < 0) return;
  if (!forceScroll && idx === novelSentenceState.activeIdx) return;
  if (novelSentenceState.activeIdx !== idx) {
    clearNovelAudioHighlight();
    spans[idx].el.classList.add('audio-sent-active');
    novelSentenceState.activeIdx = idx;
  }
  const now = Date.now();
  if (el.paused || el.ended) return;
  if (!forceScroll && (now < novelSentenceState.manualScrollUntil || now - novelSentenceState.lastAutoScrollAt < 900)) return;
  const sc = $('novel-scroll'); if (!sc) return;
  const scRect = sc.getBoundingClientRect();
  const elRect = spans[idx].el.getBoundingClientRect();
  if (forceScroll || elRect.top < scRect.top + scRect.height * 0.2 || elRect.bottom > scRect.bottom - scRect.height * 0.28) {
    novelSentenceState.lastAutoScrollAt = now;
    try { spans[idx].el.scrollIntoView({ behavior: 'smooth', block: 'center' }); } catch (_) {}
  }
}
async function handleNovelSentenceClick(sentEl) {
  const request = beginLoad('sentence');
  showAudioLoadingMini();
  const total = novelSentenceState.totalChars;
  const pct = total > 0 ? Math.max(0, Math.min(0.995, Number(sentEl.dataset.charStart) / total)) : 0;
  novelSentenceState.manualScrollUntil = 0;
  const audioBook = state.novelAudiobook || findMatchingAudiobookForNovel();
  if (!audioBook) { syncMiniBarVisibility(); return; }
  const chapter = state.novelChapters[state.novelChapterIdx] || null;
  try {
    let tracks = audioState.tracks;
    let meta = audioState.meta;
    if (!audioState.book || audioState.book.id !== audioBook.id || !tracks.length) {
      meta = await api(`/api/books/${encodeURIComponent(audioBook.id)}/audio/meta`, { signal: request.signal });
      if (request.stale()) return;
      tracks = (meta && meta.tracks) || [];
      if (!tracks.length) { toast('有聲書沒有可播放的音軌'); syncMiniBarVisibility(); return; }
    }
    const trackIndex = matchChapterToTrack(chapter ? chapter.title : '', state.novelChapterIdx, tracks);
    if (trackIndex < 0) { toast('這一章沒有有聲書'); syncAudioTrackUI(); syncMiniBarVisibility(); return; }
    const timingUrl = tracks[trackIndex]?.timingUrl;
    const timing = timingUrl ? await fetchTimingByUrl(timingUrl, request.signal, audioBook) : null;
    if (request.stale()) return;
    if (timing) {
      // v40: 優先用字元位置對位（扣掉標題等前綴 offset），文字比對作備援
      const tTotal = Number(timing.totalChars) || 0;
      let sent = null;
      if (tTotal > 0 && total > 0) {
        const offset = Math.max(0, total - tTotal);
        sent = timingSentenceByChar(timing, Math.max(0, (Number(sentEl.dataset.charStart) || 0) - offset));
      }
      if (!sent) sent = timingSentenceByText(timing, sentEl.textContent) || timingSentenceByChar(timing, Number(sentEl.dataset.charStart) || 0);
      return openAudiobook(audioBook, { meta, trackIndex, startSec: sent.start, autoplay: true });
    } else {
      return openAudiobook(audioBook, { meta, trackIndex, startPct: pct, autoplay: true });
    }
  } catch (err) { if (request.stale()) return; toast('開啟有聲書失敗：' + ((err && err.message) || err)); syncMiniBarVisibility(); }
}
function stopAndCloseAudio() {
  cancelLoad('sentence');
  ++audioState.loadSeq;
  clearSleepTimer();
  audioState.matchedNovel = null;
  audioState.timing = null;
  const el = getAudioEl();
  saveAudioProgressNow({ beacon: false });
  clearNovelAudioHighlight();
  if (el) { el.pause(); el.removeAttribute('src'); el.load(); }
  audioState.book = null; audioState.meta = null; audioState.tracks = [];
  audioState.pendingSeekSec = null; audioState.pendingStartPct = null;
  syncMiniBarVisibility(); syncAudioPlayButtons();
  if ('mediaSession' in navigator) {
    try { navigator.mediaSession.playbackState = 'none'; navigator.mediaSession.metadata = null; } catch (_) {}
  }
}


const audioTimingCache = new Map();
async function fetchTimingByUrl(url, signal, book = audioState.book) {
  if (!url) return null;
  const target = new URL(url, location.href);
  target.searchParams.set('m', book?.modifiedTime || '');
  url = target.href;
  if (audioTimingCache.has(url)) {
    const hit = audioTimingCache.get(url);
    audioTimingCache.delete(url);
    audioTimingCache.set(url, hit);
    return hit;
  }
  try {
    const data = await api(url, {signal});
    if (!data || !Array.isArray(data.sentences) || !data.sentences.length) return null;
    audioTimingCache.set(url, data);
    if (audioTimingCache.size > 12) audioTimingCache.delete(audioTimingCache.keys().next().value);
    return data;
  } catch (_) { return null; }
}
function timingSentenceByTime(timing, sec) {
  return timingFloor(timing.sentences, 'start', sec);
}
function timingFloor(rows, key, value) {
  let lo = 0, hi = rows.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (rows[mid][key] <= value) lo = mid + 1;
    else hi = mid;
  }
  return rows[Math.max(0, lo - 1)];
}
function timingSentenceByText(timing, text) {
  const want = String(text || '').replace(/\s+/g, '');
  if (!want) return null;
  return timing.sentences.find((x) => String(x.text || '').replace(/\s+/g, '') === want)
    || timing.sentences.find((x) => { const t = String(x.text || '').replace(/\s+/g, ''); return t && (t.startsWith(want) || want.startsWith(t)); })
    || null;
}
function timingSentenceByChar(timing, pos) {
  return timingFloor(timing.sentences, 'charStart', pos);
}

function initAudioModule() {
  if (audioState.inited) return;
  audioState.inited = true;

  const el = getAudioEl();
  if (!el) return;
  if ($('novel-audiobook')) $('novel-audiobook').addEventListener('click', toggleNovelAudioMode);

  saveAudioRate(loadSavedAudioRate());
  bindMediaSessionHandlers();

  if ($('audio-mini-play')) $('audio-mini-play').addEventListener('click', toggleAudioPlay);
  if ($('audio-mini-rw15')) $('audio-mini-rw15').addEventListener('click', () => seekAudioBy(-15));
  if ($('audio-mini-close')) $('audio-mini-close').addEventListener('click', stopAndCloseAudio);

  el.addEventListener('loadedmetadata', () => {
    el.playbackRate = audioState.rate;
    if (audioState.pendingSeekSec != null && Number.isFinite(el.duration) && el.duration > 0) {
      const target = Math.max(0, Math.min(Math.max(0, el.duration - 0.5), audioState.pendingSeekSec));
      audioState.pendingSeekSec = null;
      el.currentTime = target;
    } else if (audioState.pendingStartPct != null && Number.isFinite(el.duration) && el.duration > 0) {
      el.currentTime = Math.max(0, Math.min(el.duration - 0.25, audioState.pendingStartPct * el.duration));
      audioState.pendingStartPct = null;
    }
    syncAudioTimeUI(el.currentTime, el.duration);
    updateMediaSessionPosition();
  });

  el.addEventListener('play', () => {
    el.playbackRate = audioState.rate; // iOS Safari 切軌後有時會重設倍速，播放時再保險套用一次
    syncAudioPlayButtons();
    updateMediaSessionPosition();
  });

  el.addEventListener('pause', () => {
    syncAudioPlayButtons();
    updateMediaSessionPosition();
    if (audioState.book) saveAudioProgressNow({ beacon: false });
  });

  el.addEventListener('timeupdate', () => {
    if (!audioState.book) return;
    syncAudioTimeUI(el.currentTime, el.duration);
    if (!el.paused && !el.ended) {
      syncNovelAudioSentenceHighlight({ forceScroll: false });
      scheduleAudioProgressSave();
    }
  });

  el.addEventListener('ended', () => {
    if (!audioState.book) return;
    // 先記錄本章已完聽
    saveAudioProgressNow({ beacon: false });

    const sleepMode = AUDIO_SLEEP_MODES[audioState.sleepModeIdx];
    if (sleepMode === 'chapter') {
      clearSleepTimer();
      syncAudioPlayButtons();
      audioToast('本章結束，已依睡眠定時暫停');
      return;
    }

    // 同一持久 <audio> 元素直接換 src 並同步呼叫 play()，確保 iOS 鎖屏自動連播下一章
    if (audioState.trackIdx + 1 < audioState.tracks.length) {
      const nextIdx = audioState.trackIdx + 1;
      const nextTrack = audioState.tracks[nextIdx];
      audioState.trackIdx = nextIdx;
      audioState.pendingSeekSec = null;
      audioState.pendingStartPct = null;
      loadTrackTiming(nextTrack, nextIdx);
      syncAudioTrackUI();
      syncAudioTimeUI(0, 0);
      el.src = nextTrack.streamUrl;
      el.playbackRate = audioState.rate;
      const p = el.play();
      if (p && typeof p.catch === 'function') p.catch(() => syncAudioPlayButtons());
      saveAudioProgressNow({ beacon: false });
    } else {
      syncAudioPlayButtons();
      audioToast('已播放至最後一章');
    }
  });

  el.addEventListener('error', () => {
    if (!audioState.book || !el.src) return;
    syncAudioPlayButtons();
    audioToast('音訊載入失敗，請檢查網路或重試');
  });

  // 頁面切入背景 / 關閉時立即存檔（pagehide 使用 sendBeacon 兜底）
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden' && audioState.book) {
      saveAudioProgressNow({ beacon: false });
    }
  });
  window.addEventListener('pagehide', () => {
    if (audioState.book) {
      saveAudioProgressNow({ beacon: true });
    }
  });
}

  initAudioModule();
  init();
})();
