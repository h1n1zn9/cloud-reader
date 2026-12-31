(() => {
  const $ = (id) => document.getElementById(id);
  const isVis = (id) => { const el = $(id); return Boolean(el && !el.classList.contains('hidden')); };
  const show = (id, vis = true) => { const el = $(id); if (el) el.classList.toggle('hidden', !vis); };
  const on = (id, prop, fn) => { const el = $(id); if (el) el[prop] = fn; };
  const lsGet = (k, fb = '') => { try { return localStorage.getItem(k) ?? fb; } catch { return fb; } };
  const lsSet = (k, v) => { try { localStorage.setItem(k, v); } catch {} };
  const progressPct = (cur, total) => total > 0 ? Math.min(100, Math.round((cur / total) * 100)) : 0;
  const parseJsonSafe = (raw, fb) => { try { return JSON.parse(raw || '') ?? fb; } catch { return fb; } };

  const APP_ASSET_VERSION = '58';
  const encoder = new TextEncoder();
  const SW_RELOAD_GUARD_KEY = 'cr_sw_reload_guard_v1';
  const SW_UPDATE_CHECK_COOLDOWN_MS = 15000;
  const OFFLINE_CACHE_NAME = 'cr-offline-v1';
  const MEDIA_CACHE_NAME = 'cr-media-v1';
  const BOOT_SNAPSHOT_KEY = 'cr_boot_snapshot_v1';
  const AUDIO_RATE_KEY = 'cr_audio_rate';
  const AUDIO_LOCAL_PROG_PREFIX = 'cr_audio_prog_';
  const AUDIO_NEAR_END_SEC = 3;
  const AUDIO_LOCAL_SAVE_INTERVAL_MS = 5000;
  const AUDIO_REMOTE_DEBOUNCE_MS = 9000;
  const LOCAL_MIRROR_COALESCE_MS = 1200;
  const ALLOWED_SAME_ORIGIN_API_RE = /^\/api\/(?:img-proxy(?:\?|$)|books\/)/i;
  const CSRF_HEADER = { 'X-Requested-With': 'CloudReader' };
  const DEFAULT_CATS = ['追更中', '待看清單', '已看完'];
  const ARCHIVE_ACTIVE_STATUSES = new Set(['pending', 'queued', 'running', 'uploading']);
  const EXTRA_VOL_SRC = '前日譚[^_]*|SSS短篇集|SS短篇集|短篇集[^_]*|生賀短篇|外[傳传][^_]*|番外[^_]*|Web番外.*|Special book|特典[^_]*|單行本|Web版';
  const CN_NUM_SRC = '[0-9０-９零〇一二三四五六七八九十百兩两]+';
  const CN_TAG_NUM_SRC = '[\\d一二三四五六七八九十百千零〇兩两]+';
  const VOL_PREFIX_RE = new RegExp(`^(?:第\\s*${CN_NUM_SRC}(?:\\.[0-9０-９]+)?\\s*[卷巻冊册集部](?:[-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?|(?:Ep|Alter)\\.?\\s*[0-9０-９]+(?:\\.[0-9０-９]+)?|[0-9０-９]{1,2}\\.[0-9０-９]+(?:\\s*[-－]?\\s*(?:after|before|extra|ex|sp))?|前日[譚谭](?:[^\\n]*?(?:〈[上中下]〉|（[上中下]）|\\([上中下]\\)))?|(?:(?:DB|BD)特典\\s+\\S+\\s+)?[結新]\\s*[0-9０-９]+|SSS短篇集|SS短篇集|短篇集[0-9０-９零一二三四五六七八九十]*|生賀短篇|外[傳传][0-9０-９零一二三四五六七八九十]*|番外篇?[0-9０-９零一二三四五六七八九十]*|Web番外(?:\\s+\\S+)?|Special\\s+book|單行本|单行本)\\s+`, 'i');
  const DRIVE_VOL_RE = /^第(\d+(?:\.\d+)?)(卷|冊|集|部)([^_]*)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i;
  const DRIVE_FULL_VOL_RE = /^(.*?)_第(\d+(?:\.\d+)?)(卷|冊|集|部)([^_]*)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i;
  const DRIVE_EXTRA_ORDER_RE = new RegExp(`_(${EXTRA_VOL_SRC})(?:_(?:p(\\d+)|(\\d+)))?$`, 'i');
  const DRIVE_EXTRA_FULL_RE = new RegExp(`^(.*?)_(${EXTRA_VOL_SRC}|[結新]\\d+|文庫版|書籍版)(?:_(?:p(\\d+)|(\\d+)|ch(\\d+)-(\\d+)))?$`, 'i');
  const SENTENCE_SPLIT_RE = /[^。！？!?…\n]+(?:[。！？!?…]+[」』”’）】》"'\])]*|\n|$)|[。！？!?…]+[」』”’）】》"'\])]*/g;

  function novelPreferences(saved) {
    const p = { theme: 'dark', size: 18, lh: 1.9, font: 'sans', writing: 'horizontal', opencc: 'off',
      marginX: 20, paraGap: 1.0, indent: true, audioTapSeek: false, ...saved };
    if (![12, 16, 20, 24, 28, 32, 36].includes(p.marginX)) p.marginX = 20;
    if (![0.4, 0.6, 0.8, 1, 1.2, 1.4, 1.6, 1.8].includes(p.paraGap)) p.paraGap = 1;
    p.indent = p.indent !== false;
    p.audioTapSeek = p.audioTapSeek === true;
    return p;
  }
  const initialState = () => ({
    activeTab: 'shelf',
    books: [], progress: {}, stats: null, sources: [], repos: [], favorites: [], descriptions: {},
    categories: DEFAULT_CATS.slice(),
    shelfCat: '__all__', shelfType: 'all', shelfSort: lsGet('cr_shelf_sort', 'recent'), shelfSearch: '',
    sourceSubView: 'hub', sourceFilter: '',
    driveFolder: '', driveType: 'all', driveSearch: '', driveViewMode: lsGet('cr_drive_view', 'merged'),
    driveDetailSeries: null, driveDetailVariantIdx: 0,
    novelHomeSeries: null, novelHomeBook: null, novelHomeSeq: 0, novelHomeVolReversed: false, novelHomeOpenSeq: 0,
    activeSource: null, onlineMode: 'popular', onlineQuery: '', onlinePage: 1, onlineHasNext: false, onlineItems: [],
    detailSource: null, detailItem: null, detailData: null, detailReversed: false,
    mangaKind: 'drive', mangaBook: null, mangaOnlineCtx: null, mangaPages: [], mangaPageIdx: 0,
    mangaMode: lsGet('cr_manga_mode', 'webtoon'), mangaFit: lsGet('cr_manga_fit', 'fit-width'), mangaHudVisible: true,
    novelKind: 'drive', novelBook: null, novelSiblingBooks: [], novelSiblingIdx: -1, novelOnlineCtx: null,
    novelChapters: [], novelChapterIdx: 0, novelRawTitle: '', novelRawHtml: '',
    novelHudVisible: true, novelAudioMode: false, novelRestoring: false,
    novelPrefs: novelPreferences(parseJsonSafe(lsGet('cr_novel_prefs'), {})),
    mangaTapScroll: lsGet('cr_manga_tap_scroll', '0') === '1',
    globalSearchSeq: 0, globalSearchGroups: [],
    userId: '', profile: null, passwordRequired: false,
    updateStatus: null, backupStatus: null, offlineStats: null, offlineJobCancel: false,
  });
  const state = initialState();

  const prefetched = new Set();
  const offlinePrefetched = new Set();
  const novelMemCache = new Map();
  const novelMetaMemCache = new Map();
  const preflightOpenMap = new Map();
  const onlineDetailCache = new Map();
  const activeBlobURLs = new Set();
  const openccTradCache = new Map();
  const openccSimpCache = new Map();
  const pendingProgressPayload = new Map();
  const loads = new Map();
  const restoreTimers = new Set();
  const archiveDoneHandledKeys = new Set();
  const archiveActiveSeenBooks = new Set();
  const audioTimingCache = new Map();

  let bookById = new Map();
  let sourceById = new Map();
  let favByKey = new Map();
  let mangaStageImgs = [];
  let firstPaintMs = null, syncMs = null, toastTimer = null, progressSaveTimer = null;
  let localMirrorTimer = null, localMirrorDirty = false, updatePollTimer = null;
  let openccConverter = null, openccT2CN = null, openccLoadPromise = null;
  let loadSeq = 0, mergedMemo = null, activeTocItem = null;
  let swRegistration = null, lastSwUpdateCheckAt = 0, pendingSwReloadVer = null, swReloadTriggered = false;
  let autoPrefetchRunning = false, archivePollTimer = null, archiveLastRenderSig = '', archivePollSeq = 0;
  let bodyScrollLocked = false, savedBodyScrollY = 0, lockVisibility = '';

  const audioState = {
    trackLoaded: false,
    inited: false, book: null, meta: null, tracks: [], trackIdx: 0, rate: 1,
    pendingSeekSec: null, pendingStartPct: null, loadSeq: 0,
    lastLocalSaveAt: 0, remoteSaveTimer: null, timing: null,
  };
  const novelSentenceState = {
    spans: [], totalChars: 0, activeIdx: -1, lastAutoScrollAt: 0, manualScrollUntil: 0,
  };

  function remember(set, key, max = 500) {
    set.delete(key);
    set.add(key);
    while (set.size > max) set.delete(set.values().next().value);
  }
  function putBoundedMap(map, key, val, max) {
    if (map.has(key)) map.delete(key);
    else if (map.size >= max) map.delete(map.keys().next().value);
    map.set(key, val);
  }
  function rebuildBookIndex() { bookById = new Map(state.books.map((b) => [b.id, b])); }
  function rebuildSourceIndex() { sourceById = new Map(state.sources.map((s) => [s.id, s])); }
  function rebuildFavIndex() { favByKey = new Map(state.favorites.map((f) => [f.key, f])); }
  function revokeMangaBlobURLs() {
    mangaPull?.reset();
    nextChapterArmedUntil = 0;
    mangaObserver?.disconnect();
    mangaObserver = null;
    for (const timer of slowTimers.values()) clearTimeout(timer);
    slowTimers.clear();
    mangaStageImgs = [];
    for (const u of activeBlobURLs) { try { URL.revokeObjectURL(u); } catch {} }
    activeBlobURLs.clear();
  }
  function debounce(fn, delayMs) {
    let timer = null;
    return (...args) => { clearTimeout(timer); timer = setTimeout(() => fn(...args), delayMs); };
  }
  function escapeHtml(s) {
    return String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  const escapeAttr = escapeHtml;

  function toast(msg) {
    const el = $('toast');
    if (!el) return;
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 2400);
  }
  async function copyText(text, okMsg) {
    try { await navigator.clipboard.writeText(text); toast(okMsg); }
    catch { prompt('請長按複製：', text); }
  }
  function formatBytes(b) {
    if (!b) return '';
    return b < 1024 * 1024 ? (b / 1024).toFixed(0) + ' KB' : (b / (1024 * 1024)).toFixed(1) + ' MB';
  }
  function safeHttpUrl(value) {
    const raw = String(value || '').trim();
    if (!raw || /^[/\\]{2}|[\x00-\x1f\x7f]/.test(raw)) return '';
    if (/^(?:javascript|vbscript|data):/i.test(raw)) return '';
    try {
      const base = typeof location !== 'undefined' && location.href ? location.href : 'http://localhost/';
      const url = new URL(raw, base);
      if (url.protocol !== 'http:' && url.protocol !== 'https:') return '';
      if (url.origin === new URL(base).origin && url.pathname.startsWith('/api/') && !ALLOWED_SAME_ORIGIN_API_RE.test(url.pathname)) return '';
      return url.href;
    } catch { return ''; }
  }
  function safeCssBgUrl(value) {
    const raw = String(value || '').trim();
    if (!raw || /['"()\\<>\s\x00-\x1f\x7f]|javascript:|vbscript:|data:|expression\s*\(/i.test(raw)) return '';
    const safe = safeHttpUrl(raw);
    if (!safe || /['"()\\<>\s\x00-\x1f\x7f]|javascript:|vbscript:|data:|expression\s*\(/i.test(safe)) return '';
    return safe;
  }
  function bookCoverURL(bookOrId) {
    if (!bookOrId) return '';
    const isStr = typeof bookOrId === 'string';
    const id = isStr ? bookOrId : bookOrId.id;
    const b = isStr ? bookById.get(id) : bookOrId;
    const m = b && b.modifiedTime ? `?m=${encodeURIComponent(b.modifiedTime.slice(0, 19))}` : '';
    return `/api/books/${encodeURIComponent(id)}/cover${m}`;
  }
  function proxyImg(url, sourceId, referer) {
    if (!url) return '';
    if (/^\/\//.test(url)) return '';
    if (url.startsWith('/')) return ALLOWED_SAME_ORIGIN_API_RE.test(url) || !url.startsWith('/api/') ? url : '';
    if (url.startsWith('data:')) return /^data:image\/(?:png|jpe?g|webp|gif|avif);base64,/i.test(url) ? url : '';
    const p = new URLSearchParams({ url });
    if (sourceId) p.set('sourceId', String(sourceId));
    if (referer) p.set('referer', referer);
    return '/api/img-proxy?' + p.toString();
  }
  const onlineFavKey = (src, item) => `${src.id}:${item.link}`;
  const driveFavKey = (bookId) => `drive:${bookId}`;
  const favProgressKey = (fav) => fav.kind === 'drive' ? fav.bookId : `online:${fav.sourceId}:${fav.link}`;
  const currentBookRefer = (src) => src && src.baseUrl ? src.baseUrl + '/' : '';
  const favCoverImg = (fav) => fav.kind === 'drive' ? bookCoverURL(fav.bookId) : proxyImg(fav.imageUrl, fav.sourceId, currentBookRefer(sourceById.get(fav.sourceId)));

  function coverCardHtml({ cls = '', attrs = '', img = '', title = '', badgeCls = '', badgeText = '', extra = '', pct = 0, meta = '' }) {
    return `
      <div class="book-card ${cls}" role="button" tabindex="0" ${attrs}>
        <div class="cover-wrap">
          ${img ? `<img src="${escapeAttr(img)}" loading="lazy" decoding="async" onerror="this.style.display='none';this.nextElementSibling.style.display='block';" />` : ''}
          <div class="cover-fallback" style="${img ? 'display:none' : ''}">${escapeHtml(title)}</div>
          ${badgeText ? `<span class="badge ${badgeCls}">${escapeHtml(badgeText)}</span>` : ''}
          ${extra}
          ${pct > 0 ? `<div class="progress-bar"><div class="progress-fill" style="width:${pct}%"></div></div>` : ''}
        </div>
        <div class="book-title">${escapeHtml(title)}</div>
        ${meta ? `<div class="book-meta">${escapeHtml(meta)}</div>` : ''}
      </div>`;
  }

  function cancelLoad(key) {
    loads.get(key)?.controller.abort();
    loads.delete(key);
    if (key === 'chapter') {
      state.novelRawHtml = '';
      clearNovelAudioHighlight();
      novelSentenceState.spans = [];
      novelSentenceState.totalChars = 0;
      if (loads.has('sentence')) { syncMiniBarVisibility(); syncAudioTrackUI(); }
      restoreTimers.forEach((id) => clearTimeout(id));
      restoreTimers.clear();
      cancelLoad('render');
      cancelLoad('sentence');
    }
  }
  function beginLoad(key) {
    cancelLoad(key);
    const controller = new AbortController();
    const seq = ++loadSeq;
    loads.set(key, { seq, controller });
    return { signal: controller.signal, stale: () => loads.get(key)?.seq !== seq };
  }

  async function api(path, { signal, timeoutMs = /^\/api\/sources\/[^/]+\/chapter-html(?:\?|$)/.test(path) ? 40000 : 30000, ...opts } = {}) {
    const controller = new AbortController();
    const abort = () => controller.abort();
    if (signal?.aborted) abort();
    signal?.addEventListener('abort', abort, { once: true });
    const timer = setTimeout(abort, timeoutMs);
    const method = String(opts.method || 'GET').toUpperCase();
    const headers = new Headers(opts.headers || {});
    if (method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS') {
      headers.set('X-Requested-With', CSRF_HEADER['X-Requested-With']);
      if (typeof opts.body === 'string' && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json');
    }
    try {
      const res = await fetch(path, { ...opts, method, headers, signal: controller.signal });
      if (res.status === 401) {
        handleUnauthorized();
        throw new Error('unauthorized');
      }
      const text = await res.text();
      let data;
      try { data = JSON.parse(text); } catch { throw new Error(`HTTP ${res.status} (非 JSON 回應)`); }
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
  const postJson = (path, body, opts = {}) => api(path, { ...opts, method: 'POST', body: JSON.stringify(body) });

  // --- Service Worker, Private Cache Wipe & OpenCC ---
  function clearPrivateMemoryCaches() {
    audioTimingCache.clear();
    offlinePrefetched.clear();
    prefetched.clear();
    novelMemCache.clear();
    novelMetaMemCache.clear();
    onlineDetailCache.clear();
    mergedMemo = null;
    try {
      localStorage.removeItem(BOOT_SNAPSHOT_KEY);
      for (let i = localStorage.length - 1; i >= 0; --i) {
        const key = localStorage.key(i);
        if (key?.startsWith('cr_progress_') || key?.startsWith('cr_audio_prog_')) localStorage.removeItem(key);
      }
    } catch {}
  }
  async function postSwMessage(msg, timeoutMs = 600) {
    const ctrl = ('serviceWorker' in navigator) ? navigator.serviceWorker.controller : null;
    if (!ctrl) return null;
    if (typeof MessageChannel === 'undefined') { try { ctrl.postMessage(msg); } catch {} return null; }
    return new Promise((resolve) => {
      let done = false;
      const finish = (v) => { if (!done) { done = true; clearTimeout(t); resolve(v); } };
      const t = setTimeout(() => finish(null), timeoutMs);
      try {
        const ch = new MessageChannel();
        ch.port1.onmessage = (ev) => finish(ev?.data || null);
        ctrl.postMessage(msg, [ch.port2]);
      } catch { finish(null); }
    });
  }
  let unauthorizedCleanup = null;
  function handleUnauthorized() {
    if (!unauthorizedCleanup) {
      unauthorizedCleanup = clearPrivateSwCaches().catch(() => {});
      resetPrivateUI();
    }
    return unauthorizedCleanup;
  }
  function resetPrivateUI() {
    show('login-view', true);
    if ($('login-password')) $('login-password').value = '';
    if (audioState.book) stopAndCloseAudio();
    for (const key of loads.keys()) cancelLoad(key);
    revokeMangaBlobURLs();
    clearTimeout(progressSaveTimer);
    clearTimeout(localMirrorTimer);
    pendingProgressPayload.clear();
    for (const { controller } of preflightOpenMap.values()) controller.abort();
    preflightOpenMap.clear();
    archiveDoneHandledKeys.clear();
    archiveActiveSeenBooks.clear();
    Object.assign(state, initialState(), {
      activeTab: state.activeTab, passwordRequired: state.passwordRequired, offlineJobCancel: true,
      globalSearchSeq: state.globalSearchSeq + 1, novelHomeSeq: state.novelHomeSeq + 1,
      novelHomeOpenSeq: state.novelHomeOpenSeq + 1, novelAudiobook: null,
    });
    rebuildBookIndex(); rebuildFavIndex(); rebuildSourceIndex();
    ['online-detail', 'novel-home', 'manga-reader', 'novel-reader', 'novel-toc-drawer',
      'novel-vol-drawer', 'novel-settings-sheet', 'modal-overlay', 'lightbox', 'audio-mini-bar',
      'novel-audio-locate', 'global-search-panel'].forEach((id) => show(id, false));
    ['modal-title', 'modal-body', 'detail-body', 'novel-home-body', 'novel-content', 'manga-stage',
      'novel-toc-list', 'novel-vol-list', 'global-search-body', 'online-grid', 'settings-body',
      'shelf-grid', 'drive-folder-grid', 'drive-book-grid', 'audio-mini-title', 'audio-mini-track']
      .forEach((id) => $(id)?.replaceChildren());
    ['lightbox-img', 'audio-mini-cover'].forEach((id) => $(id)?.removeAttribute('src'));
    document.querySelectorAll('input[type=search]').forEach((input) => { input.value = ''; });
  }
  async function clearPrivateSwCaches() {
    clearPrivateMemoryCaches();
    await postSwMessage({ type: 'CLEAR_PRIVATE_CACHES' });
    if ('caches' in window) await Promise.allSettled([caches.delete(OFFLINE_CACHE_NAME), caches.delete(MEDIA_CACHE_NAME)]);
  }
  function isSafeToAutoReload() {
    const blocked = ['novel-reader', 'manga-reader', 'online-detail', 'novel-home', 'modal-overlay', 'lightbox', 'login-view'];
    return !blocked.some(isVis) && !isAudioActivelyPlaying();
  }
  async function queryControllerVersion(controller) {
    if (!controller || typeof MessageChannel === 'undefined') return null;
    return new Promise((resolve) => {
      let settled = false;
      const done = (v) => { if (!settled) { settled = true; clearTimeout(t); resolve(v); } };
      const t = setTimeout(() => done(null), 500);
      try {
        const ch = new MessageChannel();
        ch.port1.onmessage = (ev) => done(ev?.data?.version ? String(ev.data.version) : null);
        controller.postMessage({ type: 'GET_VERSION' }, [ch.port2]);
      } catch { done(null); }
    });
  }
  function triggerGuardedSwReload(targetVer) {
    if (swReloadTriggered || navigator.onLine === false) return false;
    const verKey = String(targetVer || 'unknown');
    try {
      const prev = parseJsonSafe(sessionStorage.getItem(SW_RELOAD_GUARD_KEY), null);
      if (prev && (prev.ver === verKey || (typeof prev.ts === 'number' && Date.now() - prev.ts < 30000))) return false;
      sessionStorage.setItem(SW_RELOAD_GUARD_KEY, JSON.stringify({ ver: verKey, ts: Date.now() }));
    } catch { return false; }
    swReloadTriggered = true;
    pendingSwReloadVer = null;
    try { flushPendingProgress(true); } catch {}
    window.location.reload();
    return true;
  }
  const maybeApplyPendingSwReload = () => Boolean(pendingSwReloadVer && isSafeToAutoReload() && triggerGuardedSwReload(pendingSwReloadVer));
  function checkServiceWorkerUpdate(force = false) {
    if (!swRegistration || navigator.onLine === false) return;
    const now = Date.now();
    if (!force && now - lastSwUpdateCheckAt < SW_UPDATE_CHECK_COOLDOWN_MS) return;
    lastSwUpdateCheckAt = now;
    swRegistration.update().catch(() => {});
  }
  function registerServiceWorker() {
    if (!('serviceWorker' in navigator)) return;
    navigator.serviceWorker.addEventListener('message', event => {
      if (event.data?.type === 'UNAUTHORIZED') handleUnauthorized();
    });
    let hadController = Boolean(navigator.serviceWorker.controller);
    navigator.serviceWorker.addEventListener('controllerchange', async () => {
      if (!hadController) { hadController = true; return; }
      const newVer = await queryControllerVersion(navigator.serviceWorker.controller);
      if (newVer && newVer === APP_ASSET_VERSION) return;
      const targetVer = newVer || 'unknown';
      if (!isSafeToAutoReload()) { pendingSwReloadVer = targetVer; return; }
      triggerGuardedSwReload(targetVer);
    });
    navigator.serviceWorker.register('/sw.js', { scope: '/', updateViaCache: 'none' }).then((reg) => {
      swRegistration = reg;
      lastSwUpdateCheckAt = Date.now();
      if (reg.waiting) try { reg.waiting.postMessage({ type: 'SKIP_WAITING' }); } catch {}
    }).catch(() => {});
    document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') checkServiceWorkerUpdate(); });
    window.addEventListener('focus', () => checkServiceWorkerUpdate());
    window.addEventListener('pageshow', (ev) => { if (ev?.persisted) checkServiceWorkerUpdate(true); });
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
          } else reject(new Error('OpenCC 未就緒'));
        } catch (err) { reject(err); }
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
  function convertCached(s, conv, cache) {
    const str = String(s || '');
    if (!str || !conv) return str;
    if (str.length <= 200) {
      const hit = cache.get(str);
      if (hit !== undefined) return hit;
      try {
        const res = conv(str);
        if (cache.size >= 1500) cache.clear();
        cache.set(str, res);
        return res;
      } catch { return str; }
    }
    try { return conv(str); } catch { return str; }
  }
  const toTrad = (s) => convertCached(s, openccConverter, openccTradCache);
  const toSimp = (s) => convertCached(s, openccT2CN, openccSimpCache);
  function matchBilingual(haystack, rawQuery) {
    return matchPreparedBilingual(haystack, prepareBilingualQuery(rawQuery));
  }
  function prepareBilingualQuery(rawQuery) {
    const q = String(rawQuery || '').trim().toLowerCase();
    return { q, qTrad: q && toTrad(q).toLowerCase(), qSimp: q && toSimp(q).toLowerCase() };
  }
  function matchPreparedBilingual(haystack, { q, qTrad, qSimp }) {
    if (!q) return true;
    const h = String(haystack || '').toLowerCase();
    if (h.includes(q)) return true;
    if (!openccConverter && !openccT2CN) return false;
    if (qTrad && toTrad(h).toLowerCase().includes(qTrad)) return true;
    return Boolean(qSimp && (h.includes(qSimp) || toSimp(h).toLowerCase().includes(qSimp)));
  }
  function sourcePrefersSimplified(src) {
    if (!src) return false;
    const id = String(src.id || ''), name = String(src.name || '').toLowerCase();
    const lang = String(src.lang || '').toLowerCase(), base = String(src.baseUrl || '').toLowerCase();
    if (id === '1827634460' || id === '999000001' || /linovelib|esjzone|kadokado/.test(base) || name.includes('繁') || /tw|hk|hant/.test(lang)) return false;
    return lang === 'zh' || /cn|hans/.test(lang) || /qidian|manhuaren|mangabz|lightnovel|8book|18comic/.test(base);
  }
  function convertElementTextNodes(rootEl, converter) {
    if (!rootEl || !converter) return;
    const walker = document.createTreeWalker(rootEl, NodeFilter.SHOW_TEXT, null);
    let node;
    while ((node = walker.nextNode())) if (node.nodeValue && node.nodeValue.trim() !== '') node.nodeValue = converter(node.nodeValue);
  }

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

  let offlineTrimTimer;
  async function cacheURLOffline(url) {
    if (!('caches' in window) || !url) return null;
    try {
      const abs = new URL(url, window.location.origin);
      if (abs.origin !== window.location.origin) return null;
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      const existing = await cache.match(abs.href);
      if (existing) return existing;
      const resp = await fetch(abs.href);
      if (resp?.ok) {
        const stored = await prepareCacheResponse(resp.clone());
        const bytes = await responseSize(stored);
        if (bytes > 10 * 1024 * 1024) return null;
        await cache.put(abs.href, stored);
        clearTimeout(offlineTrimTimer);
        offlineTrimTimer = setTimeout(() => inspectOfflineCache(cache, true).catch(() => {}), 1500);
        return resp;
      }
    } catch {}
    return null;
  }
  function extractSameOriginImgURLsFromHTML(htmlStr) {
    if (!htmlStr) return [];
    const doc = new DOMParser().parseFromString(htmlStr, 'text/html');
    const urls = [];
    const push = (s) => { if (s && (s.startsWith('/') || s.startsWith(window.location.origin))) urls.push(s); };
    doc.querySelectorAll('img[src]').forEach((im) => push(im.getAttribute('src')));
    doc.querySelectorAll('svg image').forEach((im) => push(im.getAttribute('xlink:href') || im.getAttribute('href')));
    return Array.from(new Set(urls));
  }
  async function cacheNovelChapterOffline(kind, bookOrCtx, chObj, idx) {
    if (!('caches' in window) || !chObj) return false;
    const url = kind === 'drive' && bookOrCtx
      ? `/api/books/${encodeURIComponent(bookOrCtx.id)}/novel/chapter/${idx}?m=${encodeURIComponent(bookOrCtx.modifiedTime || '')}`
      : kind === 'online' && bookOrCtx
        ? `/api/sources/${bookOrCtx.source.id}/chapter-html?` + new URLSearchParams({ url: chObj.url, name: chObj.title || chObj.name || '' })
        : '';
    if (!url) return false;
    const resp = await cacheURLOffline(url);
    if (!resp) return false;
    try {
      const data = await resp.clone().json();
      for (const imgUrl of extractSameOriginImgURLsFromHTML(data.html || '')) await cacheURLOffline(imgUrl);
      return true;
    } catch { return false; }
  }
  async function cacheOnlineMangaChapterOffline(src, ch) {
    if (!('caches' in window) || !src || !ch) return false;
    const resp = await cacheURLOffline(`/api/sources/${src.id}/pages?url=${encodeURIComponent(ch.url)}`);
    if (!resp) return false;
    try {
      const pages = (await resp.clone().json()).pages || [];
      for (const p of pages) if (p.proxyUrl) await cacheURLOffline(p.proxyUrl);
      return pages.length > 0;
    } catch { return false; }
  }
  async function autoPrefetchNextChapters(mode) {
    if (!('caches' in window) || autoPrefetchRunning) return;
    autoPrefetchRunning = true;
    try {
      if (mode === 'novel') {
        for (const i of [1, 2, 3].map((d) => state.novelChapterIdx + d).filter((i) => i >= 0 && i < state.novelChapters.length)) {
          const ch = state.novelChapters[i];
          const key = `n:${state.novelKind}:${state.novelKind === 'drive' ? state.novelBook?.id : state.novelOnlineCtx?.source?.id}:${ch?.url || i}`;
          if (offlinePrefetched.has(key)) continue;
          remember(offlinePrefetched, key);
          await cacheNovelChapterOffline(state.novelKind, state.novelKind === 'drive' ? state.novelBook : state.novelOnlineCtx, ch, i);
          await new Promise((r) => setTimeout(r, 900));
        }
      } else if (mode === 'manga' && state.mangaKind === 'online' && state.mangaOnlineCtx) {
        const ctx = state.mangaOnlineCtx;
        for (const i of [1, 2, 3].map((d) => ctx.chapterIdx - d).filter((i) => i >= 0 && i < ctx.chapters.length)) {
          const ch = ctx.chapters[i];
          const key = `m:${ctx.source.id}:${ch.url}`;
          if (offlinePrefetched.has(key)) continue;
          remember(offlinePrefetched, key);
          await cacheOnlineMangaChapterOffline(ctx.source, ch);
          await new Promise((r) => setTimeout(r, 900));
        }
      }
    } finally { autoPrefetchRunning = false; }
  }
  async function inspectOfflineCache(cache, trim = false) {
    const keys = await cache.keys();
    let bytes = 0, count = 0;
    keys.reverse();
    for (const [index, key] of keys.entries()) {
      const resp = await cache.match(key);
      if (!resp) continue;
      const size = await responseSize(resp);
      if (trim && (count >= 150 || bytes + size > 60 * 1024 * 1024)) {
        await Promise.all(keys.slice(index).map(old => cache.delete(old)));
        break;
      }
      bytes += size;
      count++;
    }
    return { supported: true, count, sizeMB: Number((bytes / (1024 * 1024)).toFixed(2)) };
  }
  async function computeOfflineCacheStats() {
    if (!('caches' in window)) return { supported: false, count: 0, sizeMB: 0 };
    try {
      const cache = await caches.open(OFFLINE_CACHE_NAME);
      return (state.offlineStats = await inspectOfflineCache(cache));
    } catch { return { supported: true, count: 0, sizeMB: 0 }; }
  }
  async function clearOfflineCache() {
    await clearPrivateSwCaches();
    state.offlineStats = { supported: true, count: 0, sizeMB: 0 };
    toast('已清除所有 iPhone 離線快取 🗑️');
    if (state.activeTab === 'settings') renderSettings();
  }
  async function batchOfflineCacheOnline(src, item, rawChapters, count = 10) {
    if (!('caches' in window)) { toast('此瀏覽器不支援離線快取'); return; }
    const saved = state.progress['online:' + onlineFavKey(src, item)];
    const startIdx = saved ? Math.min(saved.chapter || 0, rawChapters.length - 1) : rawChapters.length - 1;
    const toCache = [];
    for (let i = startIdx; i >= 0 && toCache.length < count; i--) toCache.push({ idx: i, ch: rawChapters[i] });
    if (!toCache.length) { toast('沒有可快取的章節'); return; }
    state.offlineJobCancel = false;
    const host = $('detail-archive-status');
    let ok = 0;
    for (let i = 0; i < toCache.length; i++) {
      if (state.offlineJobCancel) { toast(`已停止離線快取（已完成 ${ok} 章）`); break; }
      const { idx, ch } = toCache[i];
      const pct = Math.round(((i + 1) / toCache.length) * 100);
      if (host) host.innerHTML = `<div class="archive-job-card"><div style="display:flex;justify-content:space-between;align-items:center;gap:8px"><strong style="color:var(--accent-2)">📥 iPhone 離線快取中...</strong><span class="muted-xs">${i + 1} / ${toCache.length} (${pct}%)</span></div><div class="muted" style="margin-top:4px;font-size:0.8rem">正在快取：${escapeHtml(ch.name || '章節')}</div><div class="continue-bar" style="margin-top:7px"><div style="width:${pct}%"></div></div></div>`;
      const success = src.itemType === 0
        ? await cacheOnlineMangaChapterOffline(src, ch)
        : await cacheNovelChapterOffline('online', { source: src, item }, { title: ch.name, url: ch.url }, idx);
      if (success) ok++;
      if (i < toCache.length - 1) await new Promise((r) => setTimeout(r, src.id === 1827634460 ? 2200 : 800));
    }
    await computeOfflineCacheStats();
    if (host) host.innerHTML = `<div class="archive-job-card"><strong style="color:var(--ok)">✅ 已離線快取 ${ok} / ${toCache.length} 章（含插圖與漫畫頁）</strong><div class="muted" style="margin-top:4px;font-size:0.78rem">沒網路時也能直接點開閱讀；隨時可在「設定」查看容量或清除。</div></div>`;
    toast(`離線快取完成：${ok} 章 📥`);
  }

  // --- Boot Snapshot, Auth & Progress Persistence ---
  function readCookieValue(name) {
    try { const m = document.cookie.match(new RegExp('(?:^|;\\s*)' + name + '=([^;]*)')); return m ? decodeURIComponent(m[1]) : ''; }
    catch { return ''; }
  }
  function hydrateBootSnapshot() {
    const snap = parseJsonSafe(lsGet(BOOT_SNAPSHOT_KEY), null);
    if (!snap || typeof snap !== 'object') return false;
    if (snap.passwordRequired !== false) {
      state.passwordRequired = true;
      return false;
    }
    const cookieUid = readCookieValue('cr_uid');
    if (cookieUid && snap.userId && cookieUid !== snap.userId) return false;
    if (snap.appTitle) { if ($('login-title')) $('login-title').textContent = snap.appTitle; document.title = snap.appTitle; }
    state.userId = snap.userId || '';
    state.profile = snap.profile || null;
    state.books = Array.isArray(snap.books) ? snap.books : [];
    state.sources = Array.isArray(snap.sources) ? snap.sources : [];
    state.repos = Array.isArray(snap.repos) ? snap.repos : [];
    state.favorites = Array.isArray(snap.favorites) ? snap.favorites : [];
    if (Array.isArray(snap.categories) && snap.categories.length) state.categories = snap.categories;
    rebuildBookIndex(); rebuildSourceIndex(); rebuildFavIndex();
    state.progress = loadLocalProgressMirror(state.userId);
    if (snap.driveConfigured !== undefined) {
      state.stats = { ...(state.stats || {}), driveConfigured: snap.driveConfigured, driveUploadReady: snap.driveUploadReady, localConfigured: snap.localConfigured, bookCount: state.books.length, sourceCount: state.sources.length };
    }
    return true;
  }
  function saveBootSnapshot(data) {
    lsSet(BOOT_SNAPSHOT_KEY, JSON.stringify({
      passwordRequired: Boolean(data?.passwordRequired ?? state.passwordRequired),
      appTitle: data?.appTitle || document.title,
      userId: state.userId, profile: state.profile, books: state.books, sources: state.sources,
      descriptions: state.descriptions, repos: state.repos, favorites: state.favorites, categories: state.categories,
      driveConfigured: Boolean(data ? data.driveConfigured : state.stats?.driveConfigured),
      driveUploadReady: Boolean(data ? data.driveUploadReady : state.stats?.driveUploadReady),
      localConfigured: Boolean(data ? data.localConfigured : state.stats?.localConfigured),
      ts: Date.now(),
    }));
  }
  const syncBootSnapshotFromState = () => saveBootSnapshot(null);

  function applyBootstrapData(data) {
    if (data.appTitle) { if ($('login-title')) $('login-title').textContent = data.appTitle; document.title = data.appTitle; }
    if (data.passwordRequired !== undefined) state.passwordRequired = Boolean(data.passwordRequired);
    if (data.userId) state.userId = data.userId;
    if (data.profile) state.profile = data.profile;
    state.books = data.books || [];
    state.sources = data.sources || [];
    state.repos = data.repos || [];
    state.descriptions = data.descriptions || {};
    state.favorites = data.favorites || [];
    if (Array.isArray(data.categories) && data.categories.length) state.categories = data.categories;
    rebuildBookIndex(); rebuildSourceIndex(); rebuildFavIndex();
    mergedMemo = null;
    state.progress = mergeLocalAndServerProgress(data.progress || {}, loadLocalProgressMirror(state.userId));
    saveLocalProgressMirror(true, true);
    if (data.updateStatus) state.updateStatus = data.updateStatus;
    if (data.backupStatus) state.backupStatus = data.backupStatus;
    state.stats = {
      ...(state.stats || {}),
      driveConfigured: Boolean(data.driveConfigured), driveUploadReady: Boolean(data.driveUploadReady),
      localConfigured: Boolean(data.localConfigured), bookCount: state.books.length,
      sourceCount: state.sources.length, pluginRunnerActive: Boolean(data.runnerActive),
    };
    saveBootSnapshot(data);
  }
  async function init() {
    registerServiceWorker();
    const t0 = typeof window.__crBootT0 === 'number' ? window.__crBootT0 : performance.now();
    try {
      bindEvents();
      applyNovelPrefs();
      if ($('shelf-sort')) $('shelf-sort').value = state.shelfSort;
    } catch (e) { console.error('[CloudReader init UI]', e); }
    const hydrated = hydrateBootSnapshot();
    if (hydrated) { renderActiveTab(); firstPaintMs = Math.max(1, Math.round(performance.now() - t0)); }
    try {
      let bootResp = window.__crBootPromise ? await window.__crBootPromise : null;
      window.__crBootPromise = null;
      if (!bootResp) bootResp = await fetch('/api/bootstrap', { credentials: 'same-origin' });
      if (bootResp.status === 401) return handleUnauthorized();
      if (!bootResp.ok) throw new Error(`HTTP ${bootResp.status}`);
      const boot = await bootResp.json();
      if (boot.appTitle) { if ($('login-title')) $('login-title').textContent = boot.appTitle; document.title = boot.appTitle; }
      state.passwordRequired = Boolean(boot.passwordRequired);
      if (boot.passwordRequired && !boot.authenticated) {
        await handleUnauthorized();
        if ($('shelf-subtitle')) $('shelf-subtitle').textContent = '請先輸入密碼解鎖';
        return;
      }
      applyBootstrapData(boot);
      renderActiveTab();
      syncMs = Math.max(1, Math.round(performance.now() - t0));
      if (firstPaintMs === null) firstPaintMs = syncMs;
      if (state.novelPrefs.opencc === 'twp') ensureOpenCC().then(renderActiveTab).catch(() => {});
      setTimeout(refreshStats, 300);
    } catch (e) {
      if (state.passwordRequired) show('login-view', true);
      if (!hydrated) {
        if ($('shelf-subtitle')) $('shelf-subtitle').textContent = '連線失敗，請重新整理';
        toast('連線伺服器失敗：' + (e?.message || e));
      }
    }
  }
  async function logout() {
    try { await api('/api/auth/logout', { method: 'POST' }); } catch {}
    await handleUnauthorized();
    toast('已登出並清除裝置私密快取');
  }
  async function loadAll() {
    try {
      const data = await api('/api/bootstrap');
      if (data?.authenticated) { applyBootstrapData(data); renderActiveTab(); refreshStats(); return; }
    } catch {}
    await Promise.allSettled([refreshProfile(), refreshBooks(), refreshSources()]);
    renderActiveTab();
    Promise.allSettled([refreshStats(), refreshUpdateStatus(), refreshBackupStatus()]);
  }

  const localProgressStorageKey = (uid) => 'cr_progress_' + (uid || 'local');
  function writeLocalProgressNow() {
    localMirrorTimer = null;
    if (!localMirrorDirty || !state.userId) return;
    localMirrorDirty = false;
    lsSet(localProgressStorageKey(state.userId), JSON.stringify(state.progress || {}));
  }
  // Trailing coalesce timer: hundreds of scroll ticks become 1 JSON.stringify write;
  // immediate=true flushes synchronously on pagehide/visibilitychange/chapter switch.
  function saveLocalProgressMirror(immediate = false, force = false) {
    if (!state.userId) return;
    if (force || !immediate) localMirrorDirty = true;
    if (immediate) {
      if (localMirrorTimer) { clearTimeout(localMirrorTimer); localMirrorTimer = null; }
      writeLocalProgressNow();
      return;
    }
    if (!localMirrorTimer) localMirrorTimer = setTimeout(writeLocalProgressNow, LOCAL_MIRROR_COALESCE_MS);
  }
  const loadLocalProgressMirror = (uid) => uid ? parseJsonSafe(lsGet(localProgressStorageKey(uid), '{}'), {}) : {};

  function mergeLocalAndServerProgress(serverProg, localProg) {
    const out = { ...localProg };
    for (const [id, remote] of Object.entries(serverProg || {})) {
      const localTime = Date.parse(out[id]?.updatedAt) || 0;
      if (localTime <= (Date.parse(remote.updatedAt) || 0)) out[id] = remote;
    }
    for (const [id, p] of Object.entries(out)) {
      out[id] = { ...p, chapterPositions: trimChapterPositions(p.chapterPositions, p.chapter) };
    }
    return out;
  }
  function getSavedChapterPosition(bookId, chapterIdx) {
    const p = state.progress[bookId];
    if (!p || p.chapter !== chapterIdx) return 0;
    const key = String(chapterIdx);
    if (p.chapterPositions && typeof p.chapterPositions[key] === 'number' && !Number.isNaN(p.chapterPositions[key])) return p.chapterPositions[key];
    return typeof p.scrollPct === 'number' ? p.scrollPct : 0;
  }
  function getSavedMangaChapterPage(bookId, chapterIdx) {
    const p = state.progress[bookId];
    if (!p || p.chapter !== chapterIdx) return 0;
    return Math.max(0, Math.floor(p.chapterPositions?.[chapterIdx] ?? p.page ?? 0));
  }

  async function refreshProfile() {
    try {
      const prof = await api('/api/profile');
      state.profile = prof;
      if (prof?.userId) state.userId = prof.userId;
      if (state.activeTab === 'settings') renderSettings();
    } catch {}
  }
  async function applyProfileRes(res, resetOnEmpty = false) {
    if (res.userId) state.userId = res.userId;
    state.progress = resetOnEmpty
      ? (res.progress || {})
      : mergeLocalAndServerProgress(res.progress || {}, loadLocalProgressMirror(state.userId));
    if (Array.isArray(res.favorites)) { state.favorites = res.favorites; rebuildFavIndex(); }
    else if (resetOnEmpty) { state.favorites = []; rebuildFavIndex(); }
    state.categories = Array.isArray(res.categories) && res.categories.length ? res.categories : (resetOnEmpty ? DEFAULT_CATS.slice() : state.categories);
    mergedMemo = null;
    saveLocalProgressMirror(true, true);
    syncBootSnapshotFromState();
    await refreshProfile();
    renderActiveTab();
  }
  async function importLegacyProfileData() {
    try {
      const res = await api('/api/profile/import-legacy', { method: 'POST' });
      await applyProfileRes(res);
      const parts = [];
      if (res.importedFavorites) parts.push(`${res.importedFavorites} 部書架收藏`);
      if (res.imported) parts.push(`${res.imported} 本閱讀紀錄`);
      toast(parts.length ? `已匯入 ${parts.join('、')} 📥` : '舊版資料皆已存在於此身分 ✅');
    } catch (e) { toast('匯入失敗：' + e.message); }
  }
  async function refreshUpdateStatus() {
    try {
      state.updateStatus = await api('/api/updates/status');
      renderShelfUpdateBanner();
      if (state.updateStatus?.running) {
        clearTimeout(updatePollTimer);
        updatePollTimer = setTimeout(async () => {
          const prevRunning = state.updateStatus?.running;
          await refreshUpdateStatus();
          if (prevRunning && state.updateStatus && !state.updateStatus.running) {
            await refreshSources(); renderActiveTab();
            toast(`追更檢查完成！發現 ${state.updateStatus.newUpdates || 0} 部有未讀新章`);
          }
        }, 1800);
      }
      if (state.activeTab === 'settings') renderSettings();
    } catch {}
  }
  async function refreshBackupStatus() {
    try { state.backupStatus = await api('/api/backup/status'); if (state.activeTab === 'settings') renderSettings(); } catch {}
  }
  function renderShelfUpdateBanner() {
    const el = $('shelf-update-banner'), st = state.updateStatus;
    if (!el) return;
    if (!st?.running) { el.classList.add('hidden'); return; }
    const pct = progressPct(st.done, st.total);
    el.classList.remove('hidden');
    el.innerHTML = `<div style="display:flex;justify-content:space-between;align-items:center;gap:8px"><span>🔄 正在溫和檢查「${escapeHtml(st.category === '__all__' ? '全部收藏' : st.category)}」更新...</span><strong>${st.done} / ${st.total} (${pct}%)</strong></div>${st.currentTitle ? `<div class="muted" style="font-size:0.78rem;margin-top:3px">目前檢查：${escapeHtml(st.currentTitle)}（已發現 ${st.newUpdates || 0} 部新章）</div>` : ''}<div class="continue-bar" style="margin-top:6px"><div style="width:${pct}%"></div></div>`;
  }
  async function triggerUpdateCheck(category) {
    try {
      const cat = category || (state.shelfCat !== '__all__' && state.shelfCat !== '__uncat__' ? state.shelfCat : '追更中');
      let res = await postJson('/api/updates/check', { category: cat });
      if (res.status?.total === 0 && cat === '追更中') res = await postJson('/api/updates/check', { category: '__all__' });
      state.updateStatus = res.status;
      renderShelfUpdateBanner();
      if (state.updateStatus?.total === 0) toast('目前沒有可檢查更新的線上收藏');
      else { toast(`開始檢查 ${state.updateStatus.total} 部收藏的更新 🔄`); refreshUpdateStatus(); }
    } catch (e) { toast('啟動追更檢查失敗：' + e.message); }
  }
  async function refreshStats() {
    try {
      state.stats = await api('/api/stats');
      if (state.activeTab === 'settings') renderSettings();
      else if (state.activeTab === 'sources' && state.sourceSubView === 'hub') renderSourcesHub();
      else if (state.activeTab === 'sources' && state.sourceSubView === 'drive') renderDriveSetupBanner();
    } catch {}
  }
  async function refreshBooks(reportError = false) {
    try {
      const data = await api('/api/books');
      state.books = data.books || [];
      rebuildBookIndex();
      mergedMemo = null;
      if (data.userId) state.userId = data.userId;
      state.progress = mergeLocalAndServerProgress(data.progress || {}, loadLocalProgressMirror(state.userId));
      saveLocalProgressMirror(true, true);
    } catch (e) { if (reportError) throw e; }
  }
  async function refreshSources() {
    try {
      const data = await api('/api/sources');
      state.sources = data.sources || []; state.repos = data.repos || []; state.favorites = data.favorites || [];
      rebuildSourceIndex(); rebuildFavIndex();
      if (Array.isArray(data.categories) && data.categories.length) state.categories = data.categories;
      syncBootSnapshotFromState();
    } catch {}
  }
  function openDriveBook(b) {
    if (!b) return;
    if (b.type === 'manga') openDriveManga(b);
    else if (b.type === 'audiobook') openAudiobook(b);
    else openDriveNovel(b);
  }
  function refreshAfterOverlayClose() {
    if (maybeApplyPendingSwReload()) return;
    if (isVis('novel-home')) renderNovelHome();
    else if (isVis('online-detail')) {
      if (state.driveDetailSeries) renderDriveSeriesDetail();
      else if (state.detailData) renderOnlineDetail();
    } else renderActiveTab();
    refreshStats();
  }

  function switchTab(tab) {
    state.activeTab = tab;
    if (tab === 'settings') computeOfflineCacheStats().then(() => { if (state.activeTab === tab) renderSettings(); });
    document.querySelectorAll('.tabbar-btn').forEach((b) => b.classList.toggle('active', b.dataset.tab === tab));
    ['shelf', 'sources', 'settings'].forEach((t) => show('tab-' + t, tab === t));
    renderActiveTab();
  }
  function renderActiveTab() {
    if (state.activeTab === 'shelf') renderShelf();
    else if (state.activeTab === 'sources') renderSourcesSection();
    else if (state.activeTab === 'settings') renderSettings();
  }

  // ==================== TAB 1: 個人化收藏書櫃 ====================
  function renderShelf() {
    const pillHost = $('shelf-cat-pills');
    const counts = { __all__: state.favorites.length, __uncat__: 0 };
    state.categories.forEach((c) => { counts[c] = 0; });
    let mangaCnt = 0, novelCnt = 0, audioCnt = 0, unreadBooks = 0;
    state.favorites.forEach((f) => {
      if (f.itemType === 0) mangaCnt++;
      if (f.itemType === 2) novelCnt++;
      if (f.itemType === 3) audioCnt++;
      if (f.unreadCount > 0) unreadBooks++;
      const cs = f.categories || [];
      if (!cs.length) counts.__uncat__++;
      else cs.forEach((c) => { counts[c] = (counts[c] || 0) + 1; });
    });
    const pills = [{ id: '__all__', label: `全部 (${counts.__all__})` }, ...state.categories.map((c) => ({ id: c, label: `${c} (${counts[c] || 0})` }))];
    if (counts.__uncat__ > 0) pills.push({ id: '__uncat__', label: `未分類 (${counts.__uncat__})` });
    if (!pills.some((p) => p.id === state.shelfCat)) state.shelfCat = '__all__';
    pillHost.innerHTML = pills.map((p) => `<button class="chip ${p.id === state.shelfCat ? 'active' : ''}" data-cat="${escapeAttr(p.id)}" type="button">${escapeHtml(p.label)}</button>`).join('');
    pillHost.onclick = (event) => {
      const btn = event.target.closest('.chip');
      if (btn) { state.shelfCat = btn.dataset.cat; renderShelf(); }
    };
    $('shelf-subtitle').textContent = `${state.favorites.length} 部收藏 · ${mangaCnt} 漫畫 · ${novelCnt} 輕小說 · ${audioCnt} 有聲` + (unreadBooks > 0 ? ` · 🔴 ${unreadBooks} 部有新章` : '');
    renderShelfUpdateBanner();
    renderContinueStrip();

    const q = state.shelfSearch.trim().toLowerCase();
    const preparedQuery = prepareBilingualQuery(q);
    const typeMap = { manga: 0, novel: 2, audiobook: 3 };
    let list = state.favorites.filter((f) => {
      if (state.shelfCat === '__uncat__' && (f.categories || []).length > 0) return false;
      if (state.shelfCat !== '__all__' && state.shelfCat !== '__uncat__' && !(f.categories || []).includes(state.shelfCat)) return false;
      if (state.shelfType in typeMap && f.itemType !== typeMap[state.shelfType]) return false;
      return !q || matchPreparedBilingual(f.name, preparedQuery) || matchPreparedBilingual(f.sourceName, preparedQuery) || matchPreparedBilingual(f.note, preparedQuery);
    });
    const times = new Map();
    if (state.shelfSort !== 'name') {
      for (const f of list) {
        const progress = state.shelfSort === 'recent' && state.progress[favProgressKey(f)];
        times.set(f, { added: +new Date(f.addedAt || 0), updated: progress ? +new Date(progress.updatedAt) : 0 });
      }
    }
    list.sort((a, b) => {
      if (Boolean(a.pinned) !== Boolean(b.pinned)) return a.pinned ? -1 : 1;
      if (state.shelfSort === 'updated' && (b.unreadCount || 0) !== (a.unreadCount || 0)) return (b.unreadCount || 0) - (a.unreadCount || 0);
      if (state.shelfSort === 'rating' && (b.rating || 0) !== (a.rating || 0)) return (b.rating || 0) - (a.rating || 0);
      if (state.shelfSort === 'name') return (a.name || '').localeCompare(b.name || '', 'zh-Hant');
      if (state.shelfSort === 'recent') {
        const ta = times.get(a).updated;
        const tb = times.get(b).updated;
        if (tb !== ta) return tb - ta;
      }
      return times.get(b).added - times.get(a).added;
    });

    const grid = $('shelf-grid');
    if (!list.length) {
      grid.innerHTML = '';
      show('shelf-empty', true);
      $('shelf-empty-title').textContent = !state.favorites.length ? '書櫃還是空的' : '此分類目前沒有作品';
      $('shelf-empty-desc').textContent = !state.favorites.length
        ? '前往下方「來源」開啟 Google Drive 或線上腳本，把喜歡的作品點 ❤️ 收進個人化書櫃！'
        : '試試切換其他分類或清除搜尋條件。';
      show('btn-empty-import-legacy', !state.favorites.length && Boolean(state.profile?.hasLegacy));
      return;
    }
    show('shelf-empty', false);
    grid.innerHTML = list.map((f) => {
      const typeCls = f.itemType === 3 ? 'audiobook' : f.itemType === 0 ? 'manga' : 'novel';
      const prog = state.progress[favProgressKey(f)];
      let pct = 0, subText = f.sourceName || (f.kind === 'drive' ? 'Google Drive' : '線上');
      if (prog && prog.total > 0) {
        if (f.kind === 'drive' && f.itemType === 0) { pct = progressPct(prog.page + 1, prog.total); subText = `讀到 ${prog.page + 1}/${prog.total} 頁`; }
        else {
          const dCh = f.kind === 'online' ? Math.max(1, Math.min(prog.total, prog.total - (prog.chapter || 0))) : Math.max(1, Math.min(prog.total, (prog.chapter || 0) + 1));
          pct = progressPct(dCh, prog.total); subText = `第 ${dCh}/${prog.total} 章`;
        }
      }
      const unread = f.unreadCount || 0;
      return coverCardHtml({
        cls: 'shelf-card', attrs: `data-key="${escapeAttr(f.key)}"`, img: favCoverImg(f), title: f.name,
        badgeCls: typeCls, badgeText: f.itemType === 3 ? '有聲' : f.itemType === 0 ? '漫畫' : '小說',
        extra: `${unread > 0 ? `<span class="unread-badge">+${unread}</span>` : ''}${f.pinned ? `<span class="pin-badge ${unread > 0 ? 'below-unread' : ''}">📌</span>` : ''}${f.rating ? `<span class="rating-pill">★ ${f.rating}</span>` : ''}<button class="card-action-btn shelf-edit-btn" data-key="${escapeAttr(f.key)}" type="button" title="編輯分類／評分">⋯</button>`,
        pct, meta: unread > 0 && f.latestChapter ? '🆕 ' + f.latestChapter : subText,
      });
    }).join('');
    grid.onclick = (e) => {
      const editBtn = e.target.closest('.shelf-edit-btn');
      if (editBtn) { e.stopPropagation(); const fav = favByKey.get(editBtn.dataset.key); if (fav) openCollectionEditor(fav); return; }
      const card = e.target.closest('.shelf-card');
      if (card) { const fav = favByKey.get(card.dataset.key); if (fav) openFavoriteDetail(fav); }
    };
  }

  function continueWorkKey(item) {
    const b = item.kind === 'drive' ? bookById.get(item.bookId) : item.kind ? null : item;
    if (b) {
      const title = normTitle(toTrad(extractDriveBookMeta(b).seriesTitle));
      return title ? (b.type === 'audiobook' ? 'novel' : b.type) + ':' + title : b.id;
    }
    const title = normTitle(toTrad(item.name || ''));
    return title ? (item.itemType === 0 ? 'manga' : 'novel') + ':' + title : favProgressKey(item);
  }
  function dedupeContinueItems(items) {
    const seen = new Set();
    return [...items].sort((a, b) => b.updatedAt - a.updatedAt || Number(!!b.favorite) - Number(!!a.favorite)).filter(item => {
      const key = continueWorkKey(item.favorite || item.driveBook);
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    });
  }
  function renderContinueStrip() {
    if (state.shelfSearch.trim() !== '' || state.shelfCat !== '__all__') { show('continue-section', false); return; }
    const items = [];
    for (const f of state.favorites) {
      const pk = favProgressKey(f), p = state.progress[pk];
      if (!p) continue;
      const isDriveManga = f.kind === 'drive' && f.itemType === 0;
      const curNum = isDriveManga ? (p.page || 0) + 1 : f.kind === 'online' ? Math.max(1, Math.min(p.total || 1, (p.total || 1) - (p.chapter || 0))) : (p.chapter || 0) + 1;
      items.push({ favorite: f, updatedAt: Date.parse(p.updatedAt) || 0, name: f.name, img: favCoverImg(f), pct: progressPct(curNum, p.total), meta: isDriveManga ? `第 ${curNum}/${p.total} 頁` : `第 ${curNum}/${p.total} 章`, driveBook: f.kind === 'drive' ? bookById.get(f.bookId) : null, open: () => openFavoriteQuickResume(f) });
    }
    for (const b of state.books) {
      const p = state.progress[b.id];
      if (!p) continue;
      const cur = ((b.type === 'manga' ? p.page : p.chapter) || 0) + 1;
      items.push({ updatedAt: Date.parse(p.updatedAt) || 0, name: b.title, img: bookCoverURL(b), pct: progressPct(cur, p.total), meta: b.type === 'manga' ? `第 ${cur}/${p.total} 頁 · 雲端` : `第 ${cur}/${p.total} 章 · 雲端`, driveBook: b, open: () => openDriveBook(b) });
    }
    const top = dedupeContinueItems(items).slice(0, 8);
    if (!top.length) { show('continue-section', false); return; }
    show('continue-section', true);
    const strip = $('continue-strip');
    strip.innerHTML = top.map((it, i) => `<button class="continue-card" data-cidx="${i}" type="button"><img class="continue-thumb" src="${escapeAttr(it.img)}" decoding="async" onerror="this.style.visibility='hidden'" /><div class="continue-info"><div class="continue-title">${escapeHtml(it.name)}</div><div class="continue-meta">${escapeHtml(it.meta)}</div><div class="continue-bar"><div style="width:${it.pct}%"></div></div></div></button>`).join('');
    strip.onpointerdown = (e) => { const el = e.target.closest('.continue-card'); const it = el && top[Number(el.dataset.cidx)]; if (it?.driveBook?.type === 'novel') prefetchDriveNovelOpen(it.driveBook); };
    strip.onclick = (e) => { const el = e.target.closest('.continue-card'); const it = el && top[Number(el.dataset.cidx)]; if (it) it.open(); };
  }

  function openFavoriteQuickResume(fav) {
    const book = fav.kind === 'drive' && bookById.get(fav.bookId);
    return book ? openDriveBook(book) : openFavoriteDetail(fav);
  }
  function openFavoriteDetail(fav) {
    if (fav.kind === 'drive') {
      const b = bookById.get(fav.bookId);
      if (!b) { toast('找不到對應的雲端檔案，請到「來源 → Google Drive」重新掃描'); return; }
      const key = continueWorkKey(b);
      const ser = buildMergedDriveSeries(state.books).find(s => s.key === key || s.variants.some(v => v.books.some(entry => entry.book.id === b.id)))
        || buildMergedDriveSeries([b])[0];
      return ser.type === 'novel' && ser.primaryNovelBook ? openNovelHome(ser) : openDriveSeriesDetail(ser);
    }
    const src = sourceById.get(fav.sourceId);
    if (!src) { toast('找不到對應的腳本來源，請到「來源」點更新'); return; }
    openOnlineDetail(src, { name: fav.name, link: fav.link, imageUrl: fav.imageUrl });
  }

  function openCollectionEditor(fav) {
    const working = { ...fav, categories: (fav.categories || []).slice(), pinned: Boolean(fav.pinned), rating: fav.rating || 0, note: fav.note || '' };
    const renderBody = () => {
      $('modal-title').textContent = `收藏設定 · ${working.name}`;
      $('modal-body').innerHTML = `
        <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:14px"><span>📌 置頂在書櫃最前面</span><input id="edit-pin" type="checkbox" ${working.pinned ? 'checked' : ''} style="width:20px;height:20px;accent-color:var(--accent)" /></div>
        <div style="margin-bottom:14px"><div class="muted" style="margin-bottom:4px">個人評分</div><div class="star-picker">${[1, 2, 3, 4, 5].map((n) => `<button class="star-btn ${n <= working.rating ? 'lit' : ''}" data-star="${n}" type="button">★</button>`).join('')}</div></div>
        <div style="margin-bottom:14px"><div class="muted" style="margin-bottom:4px">加入分類書單（可多選）</div><div class="cat-check-grid">${state.categories.map((c) => { const sel = working.categories.includes(c); return `<button class="cat-toggle ${sel ? 'selected' : ''}" data-cat="${escapeAttr(c)}" type="button">${sel ? '✓ ' : ''}${escapeHtml(c)}</button>`; }).join('')}</div></div>
        <div style="margin-bottom:16px"><div class="muted" style="margin-bottom:4px">個人備註 / 短評</div><input id="edit-note" type="text" value="${escapeAttr(working.note)}" placeholder="例：神作、第 3 卷插圖超讚..." /></div>
        <div style="display:flex;gap:10px"><button id="btn-fav-remove" class="btn-danger" type="button">移出收藏</button><button id="btn-fav-save" class="btn-primary" style="flex:1" type="button">儲存設定</button></div>`;
      on('edit-pin', 'onchange', (e) => { working.pinned = e.target.checked; });
      on('edit-note', 'oninput', (e) => { working.note = e.target.value; });
      $('modal-body').querySelectorAll('.star-btn').forEach((b) => { b.onclick = () => { const v = Number(b.dataset.star); working.rating = working.rating === v ? 0 : v; renderBody(); }; });
      $('modal-body').querySelectorAll('.cat-toggle').forEach((b) => { b.onclick = () => { const c = b.dataset.cat; working.categories = working.categories.includes(c) ? working.categories.filter((x) => x !== c) : [...working.categories, c]; renderBody(); }; });
      on('btn-fav-save', 'onclick', async () => {
        try {
          state.favorites = (await postJson('/api/favorites', working)).favorites || [];
          rebuildFavIndex(); syncBootSnapshotFromState(); closeModal(); renderShelf();
          if (isVis('online-detail')) updateDetailFavButton();
          toast('收藏設定已儲存 ✨');
        } catch (err) { toast('儲存失敗：' + err.message); }
      });
      on('btn-fav-remove', 'onclick', async () => {
        try {
          state.favorites = (await api(`/api/favorites?key=${encodeURIComponent(working.key)}`, { method: 'DELETE' })).favorites || [];
          rebuildFavIndex(); syncBootSnapshotFromState(); closeModal(); renderActiveTab();
          if (isVis('online-detail')) updateDetailFavButton();
          toast('已移出收藏');
        } catch (err) { toast('操作失敗：' + err.message); }
      });
    };
    renderBody(); openModal();
  }

  function openCategoryManager() {
    const cats = state.categories.slice();
    const renderBody = () => {
      $('modal-title').textContent = '🏷 管理個人化書單分類';
      $('modal-body').innerHTML = `
        <p class="muted" style="margin-top:0">自訂你喜歡的分類標籤（例如：追更中、必看神作、異世界、深夜區）：</p>
        <div style="display:flex;gap:8px;margin-bottom:14px"><input id="new-cat-input" type="text" placeholder="輸入新分類名稱..." /><button id="btn-add-cat" class="btn-primary btn-compact" type="button">新增</button></div>
        <div class="source-list" style="margin-bottom:16px">${cats.map((c, i) => `<div class="source-row" style="padding:10px 14px"><div class="source-row-body"><strong>${escapeHtml(c)}</strong></div><button class="hud-btn small del-cat-btn" data-idx="${i}" type="button" style="color:var(--danger)">刪除</button></div>`).join('')}</div>
        <button id="btn-save-cats" class="btn-primary" style="width:100%" type="button">儲存分類設定</button>`;
      const addCat = () => { const v = $('new-cat-input').value.trim(); if (v && !cats.includes(v)) { cats.push(v); renderBody(); } };
      on('btn-add-cat', 'onclick', addCat);
      on('new-cat-input', 'onkeydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); addCat(); } });
      $('modal-body').querySelectorAll('.del-cat-btn').forEach((b) => { b.onclick = () => { cats.splice(Number(b.dataset.idx), 1); renderBody(); }; });
      on('btn-save-cats', 'onclick', async () => {
        try {
          state.categories = (await postJson('/api/categories', { categories: cats })).categories || cats;
          syncBootSnapshotFromState(); closeModal(); renderShelf(); toast('書單分類已更新 🏷');
        } catch (err) { toast('儲存失敗：' + err.message); }
      });
    };
    renderBody(); openModal();
  }

  // ==================== TAB 2: 來源（雲端＋腳本） ====================
  function renderSourcesSection() {
    if (state.sourceSubView !== 'online') cancelLoad('browse');
    show('sources-hub', state.sourceSubView === 'hub');
    show('drive-browser', state.sourceSubView === 'drive');
    show('online-browser', state.sourceSubView === 'online');
    if (state.sourceSubView === 'hub') renderSourcesHub();
    else if (state.sourceSubView === 'drive') renderDriveBrowser();
  }
  function renderSourcesHub() {
    const q = state.sourceFilter.trim().toLowerCase(), s = state.stats || {};
    const badge = $('drive-status-badge');
    const connected = Boolean(s.driveConfigured || s.localConfigured);
    badge.textContent = connected ? `已連線 · ${state.books.length} 本` : '未設定';
    badge.className = 'status-tag ' + (connected ? 'ok' : 'warn');
    $('cloud-source-list').innerHTML = `<button id="row-open-drive" class="source-row" type="button"><div class="source-row-icon cloud-icon">☁️</div><div class="source-row-body"><div class="source-row-name"><span>Google Drive 雲端書庫</span><span class="status-tag ok">零下載串流</span></div><div class="source-row-sub">${s.driveConfigured ? `共 ${state.books.length} 本（CBZ / 圖夾 / 插圖 EPUB / TXT）` : '尚未設定 GDRIVE_FOLDER_ID 或金鑰'}</div></div><span class="chevron">›</span></button>`;
    on('row-open-drive', 'onclick', () => { state.sourceSubView = 'drive'; renderSourcesSection(); });

    const matchFilter = (src) => !q || matchBilingual(src.name, q) || matchBilingual(src.baseUrl, q);
    const mangaSrcs = state.sources.filter((x) => x.itemType === 0 && matchFilter(x));
    const novelSrcs = state.sources.filter((x) => x.itemType === 2 && matchFilter(x));
    $('manga-src-count').textContent = `${mangaSrcs.length} 個來源`;
    $('novel-src-count').textContent = `${novelSrcs.length} 個來源`;
    const buildRows = (list) => !list.length
      ? '<div style="padding:18px;text-align:center" class="muted">無符合來源（可點右上角 ↻ 同步或 ＋ 倉庫）</div>'
      : list.map((src) => {
        const tag = String(src.sourceCodeUrl || '').startsWith('builtin://') ? '<span class="status-tag builtin">內建直通</span>'
          : src.hasCloudflare ? '<span class="status-tag warn">CF</span>' : '<span class="status-tag ok">直通</span>';
        return `<button class="source-row online-src-row" data-sid="${src.id}" type="button"><img class="source-row-icon" src="${escapeAttr(src.iconUrl || '/apple-touch-icon.png')}" onerror="this.src='/apple-touch-icon.png'" /><div class="source-row-body"><div class="source-row-name"><span>${escapeHtml(src.name)}</span>${tag}</div><div class="source-row-sub">${escapeHtml(src.baseUrl || '')} · v${escapeHtml(src.version || '1.0')}</div></div><span class="chevron">›</span></button>`;
      }).join('');
    $('manga-source-list').innerHTML = buildRows(mangaSrcs);
    $('novel-source-list').innerHTML = buildRows(novelSrcs);
    document.querySelectorAll('.online-src-row').forEach((row) => {
      row.onclick = () => { const src = state.sources.find((x) => String(x.id) === row.dataset.sid); if (src) enterOnlineSource(src); };
    });
  }

  async function runGlobalSearch(rawQuery) {
    const query = String(rawQuery || '').trim(), body = $('global-search-body'), titleEl = $('global-search-title');
    if (!query) { show('global-search-panel', false); return; }
    const seq = ++state.globalSearchSeq;
    state.globalSearchGroups = [];
    show('global-search-panel', true);
    if (titleEl) titleEl.textContent = `🔍 全站搜尋「${query}」中...`;
    if (body) body.innerHTML = '<div class="muted">正在同時搜尋 Google Drive 與主力線上來源...</div>';
    try { await ensureOpenCC(); } catch {}
    if (seq !== state.globalSearchSeq) return;

    const renderGroups = (doneCount, totalCount) => {
      if (seq !== state.globalSearchSeq || !body) return;
      if (titleEl) titleEl.textContent = doneCount < totalCount ? `🔍 搜尋「${query}」(${doneCount}/${totalCount})...` : `🔍 「${query}」全站搜尋結果`;
      if (!state.globalSearchGroups.length) {
        body.innerHTML = doneCount < totalCount ? '<div class="muted">正在等待線上來源回應...</div>' : '<div class="muted">找不到符合的作品（可嘗試簡短關鍵字）。</div>';
        return;
      }
      body.innerHTML = state.globalSearchGroups.map((g, gi) => g.kind === 'drive'
        ? `<div class="global-src-group"><div class="global-src-head"><span style="color:var(--ok)">⚡ Google Drive 雲端已有 (${g.series.length})</span><span class="status-tag ok">零延遲秒開</span></div><div class="global-strip">${g.series.map((ser, si) => coverCardHtml({ cls: 'g-drive-card', attrs: `data-gi="${gi}" data-si="${si}"`, img: bookCoverURL(ser.coverBookId), title: ser.title, badgeCls: ser.type, badgeText: '雲端' })).join('')}</div></div>`
        : `<div class="global-src-group"><div class="global-src-head"><span>${g.source.itemType === 0 ? '📖' : '📚'} ${escapeHtml(g.source.name)} (${g.items.length})</span><span class="muted-xs">${escapeHtml(g.usedQuery !== query ? '已轉 ' + g.usedQuery : '')}</span></div><div class="global-strip">${g.items.slice(0, 12).map((it, ii) => coverCardHtml({ cls: 'g-online-card', attrs: `data-gi="${gi}" data-ii="${ii}"`, img: proxyImg(it.imageUrl, g.source.id, currentBookRefer(g.source)), title: it.name, badgeCls: g.source.itemType === 0 ? 'manga' : 'novel', badgeText: g.source.itemType === 0 ? '漫畫' : '小說' })).join('')}</div></div>`
      ).join('');
      body.querySelectorAll('.g-drive-card').forEach((card) => { card.onclick = () => { const ser = state.globalSearchGroups[Number(card.dataset.gi)]?.series[Number(card.dataset.si)]; if (ser) openDriveSeriesDetail(ser); }; });
      body.querySelectorAll('.g-online-card').forEach((card) => { card.onclick = () => { const g = state.globalSearchGroups[Number(card.dataset.gi)]; const it = g?.items[Number(card.dataset.ii)]; if (g && it) openOnlineDetail(g.source, it); }; });
    };

    const driveSeries = buildMergedDriveSeries(state.books.filter((b) => matchBilingual(b.title, query) || matchBilingual(b.folderPath, query)));
    if (driveSeries.length) state.globalSearchGroups.push({ kind: 'drive', series: driveSeries });
    const priorityOrder = ['1827634460', '999000001'];
    const targets = state.sources.slice().sort((a, b) => {
      const pa = priorityOrder.indexOf(String(a.id)), pb = priorityOrder.indexOf(String(b.id));
      if (pa !== -1 || pb !== -1) return (pa === -1 ? 99 : pa) - (pb === -1 ? 99 : pb);
      return Boolean(a.hasCloudflare) !== Boolean(b.hasCloudflare) ? (a.hasCloudflare ? 1 : -1) : 0;
    }).slice(0, 6);
    let done = 0;
    renderGroups(0, targets.length);
    const queue = targets.slice();
    await Promise.all([0, 1].map(async () => {
      while (queue.length && seq === state.globalSearchSeq) {
        const src = queue.shift();
        if (!src) continue;
        const prefSimp = sourcePrefersSimplified(src), qTrad = toTrad(query), qSimp = toSimp(query);
        const primaryQ = prefSimp ? (qSimp || query) : (qTrad || query);
        const altQ = prefSimp ? (qTrad !== primaryQ ? qTrad : '') : (qSimp !== primaryQ ? qSimp : '');
        try {
          let res = await api(`/api/sources/${src.id}/browse?mode=search&page=1&q=${encodeURIComponent(primaryQ)}`, { timeoutMs: 40000 });
          let list = res.list || [], usedQ = primaryQ;
          if (!list.length && altQ && seq === state.globalSearchSeq) {
            const res2 = await api(`/api/sources/${src.id}/browse?mode=search&page=1&q=${encodeURIComponent(altQ)}`, { timeoutMs: 40000 });
            if ((res2.list || []).length) { list = res2.list; usedQ = altQ; }
          }
          if (seq === state.globalSearchSeq && list.length) state.globalSearchGroups.push({ kind: 'online', source: src, items: list, usedQuery: usedQ });
        } catch {}
        done++;
        renderGroups(done, targets.length);
      }
    }));
  }

  // --- Drive Browser & Volume Parsing ---
  function renderDriveSetupBanner() {
    const el = $('drive-setup-banner'), s = state.stats || {};
    if (s.driveConfigured || s.localConfigured) {
      if (s.lastError) { el.innerHTML = `<strong>⚠️ 掃描錯誤</strong><br><span class="error-text">${escapeHtml(s.lastError)}</span>`; el.classList.remove('hidden'); }
      else el.classList.add('hidden');
      return;
    }
    el.innerHTML = `<strong>🛠️ 尚未連接 Google Drive</strong><br>1. <code>service-account.json</code>：${s.driveHasKey ? '✅ 已載入' : '⬜ 未找到'}<br>2. <code>GDRIVE_FOLDER_ID</code>：${s.driveFolderID ? '✅ 已設定' : '⬜ 未填寫'}`;
    el.classList.remove('hidden');
  }
  const DRIVE_FMT_LABELS = { epub: '📕 EPUB', 'md-folder': '🗂️ MD 分章', md: '📝 MD 單檔', txt: '📄 TXT', cbz: '📖 CBZ', folder: '🖼️ 圖夾', 'audio-folder': '🎧 有聲書' };
  const formatLabelForDrive = (fmt) => DRIVE_FMT_LABELS[fmt] || String(fmt || '').toUpperCase();

  function parseDriveVolumeOrder(b) {
    const raw = b.title || '';
    const mVol = /_第(\d+(?:\.\d+)?)(卷|冊|集|部)([^_]*)(?:_(?:p(\d+)|(\d+)|ch(\d+)-(\d+)))?$/i.exec(raw);
    if (mVol) {
      const sub = (mVol[3] || '').trim();
      const subRank = sub === '' ? 0 : /上|前篇/.test(sub) ? 1 : sub === '中' ? 2 : /下|後篇/.test(sub) ? 3 : 4;
      const partNum = mVol[4] ? Number(mVol[4]) : mVol[5] ? Number(mVol[5]) : 0;
      return { group: 1, num: parseFloat(mVol[1]), subRank, sub, chStart: mVol[6] ? Number(mVol[6]) : partNum };
    }
    const mEp = /_(Ep|Alter)\.(\d+(?:\.\d+)?)(?:_(?:p(\d+)|(\d+)))?$/i.exec(raw);
    if (mEp) return { group: mEp[1].toLowerCase() === 'alter' ? 3 : 1, num: parseFloat(mEp[2]), subRank: mEp[3] ? Number(mEp[3]) : mEp[4] ? Number(mEp[4]) : 0, sub: mEp[1], chStart: 0 };
    const mShort = /_(結|新)(\d+)(?:_(\d+))?$/i.exec(raw);
    if (mShort) return { group: 3, num: (mShort[1] === '新' ? 100 : 0) + Number(mShort[2]), subRank: mShort[3] ? Number(mShort[3]) : 0, sub: mShort[1], chStart: 0 };
    const mCh = /_ch(\d+)-(\d+)$/i.exec(raw);
    if (mCh) return { group: 2, num: Number(mCh[1]), subRank: 0, sub: '', chStart: Number(mCh[1]) };
    const mExtra = DRIVE_EXTRA_ORDER_RE.exec(raw);
    if (mExtra) {
      const seq = mExtra[2] ? Number(mExtra[2]) : mExtra[3] ? Number(mExtra[3]) : 0;
      const partRank = /[〈（(]上[〉）)]/.test(mExtra[1]) ? 1 : /[〈（(]中[〉）)]/.test(mExtra[1]) ? 2 : /[〈（(]下[〉）)]/.test(mExtra[1]) ? 3 : 0;
      return { group: 3, num: 900, subRank: partRank * 1000 + seq, sub: mExtra[1], chStart: 0 };
    }
    return { group: 0, num: 0, subRank: 0, sub: raw, chStart: 0 };
  }
  function compareDriveVolumeBooks(a, b) {
    const oa = parseDriveVolumeOrder(a), ob = parseDriveVolumeOrder(b);
    return (oa.group - ob.group) || (oa.num - ob.num) || (oa.subRank - ob.subRank) || (oa.chStart - ob.chStart)
      || (a.title || '').localeCompare(b.title || '', 'zh-Hant', { numeric: true });
  }
  function extractDriveBookMeta(b) {
    const rawTitle = b.title || '未命名';
    let cleanTitle = rawTitle, chunkLabel = '';
    const volMatch = DRIVE_FULL_VOL_RE.exec(rawTitle);
    const epMatch = !volMatch && /^(.*?)_(Ep|Alter)\.(\d+(?:\.\d+)?)(?:_(?:p(\d+)|(\d+)))?$/i.exec(rawTitle);
    const extraVolMatch = !volMatch && !epMatch && DRIVE_EXTRA_FULL_RE.exec(rawTitle);
    const chunkMatch = !volMatch && !epMatch && !extraVolMatch && /^(.*?)_ch(\d+)-(\d+)$/i.exec(rawTitle);
    const fmtNum = (n) => n.includes('.') ? String(parseFloat(n)) : String(Number(n));
    if (volMatch) {
      cleanTitle = volMatch[1].trim();
      chunkLabel = `第 ${fmtNum(volMatch[2])} ${volMatch[3]}${(volMatch[4] || '').trim()}` + (volMatch[5] ? ` (Part ${Number(volMatch[5])})` : volMatch[6] ? ` (${Number(volMatch[6])})` : volMatch[7] && volMatch[8] ? `（第 ${Number(volMatch[7])} ~ ${Number(volMatch[8])} 章）` : '');
    } else if (epMatch) {
      cleanTitle = epMatch[1].trim();
      chunkLabel = `${epMatch[2]}.${fmtNum(epMatch[3])}` + (epMatch[4] ? ` (Part ${Number(epMatch[4])})` : epMatch[5] ? ` (${Number(epMatch[5])})` : '');
    } else if (extraVolMatch) {
      cleanTitle = extraVolMatch[1].trim();
      chunkLabel = extraVolMatch[2].trim().replace(/_/g, ' ') + (extraVolMatch[3] ? ` (Part ${Number(extraVolMatch[3])})` : extraVolMatch[4] ? ` ${Number(extraVolMatch[4])}` : extraVolMatch[5] && extraVolMatch[6] ? `（第 ${Number(extraVolMatch[5])} ~ ${Number(extraVolMatch[6])} 章）` : '');
    } else if (chunkMatch) {
      cleanTitle = chunkMatch[1].trim();
      chunkLabel = `第 ${Number(chunkMatch[2])} ~ ${Number(chunkMatch[3])} 章`;
    }
    const segs = (b.folderPath || '').split('/').filter(Boolean);
    const isRootCat = segs.length >= 2 && ['輕小說-EPUB', '輕小說-MD', '輕小說', '漫畫'].includes(segs[0]);
    let sourceLabel = segs.length ? segs[0] : 'Google Drive', seriesTitle = cleanTitle;
    if (isRootCat) { sourceLabel = segs[1]; if (segs.length >= 3) seriesTitle = segs[2]; }
    else if (segs.length >= 2 && b.type === 'manga') seriesTitle = segs[segs.length - 1];
    return { seriesTitle, sourceLabel, cleanTitle, chunkLabel };
  }

  function buildMergedDriveSeries(books) {
    if (books !== state.books) return computeMergedSeries(books);
    const mode = state.novelPrefs.opencc;
    if (mergedMemo?.books === books && mergedMemo.mode === mode && mergedMemo.converter === openccConverter) return mergedMemo.value;
    const value = computeMergedSeries(books);
    mergedMemo = { books, mode, converter: openccConverter, value };
    return value;
  }
  function latestBookProg(books) {
    let latestBook = null, latestProg = null, latestTs = -1;
    for (const b of books) {
      const p = state.progress[b.id];
      const ts = p ? new Date(p.updatedAt || 0).getTime() : -1;
      if (p && ts > latestTs) { latestTs = ts; latestProg = p; latestBook = b; }
    }
    return { latestBook, latestProg };
  }
  function computeMergedSeries(books) {
    const seriesMap = new Map();
    for (const b of books) {
      const meta = extractDriveBookMeta(b);
      const mergeGroup = b.type === 'audiobook' ? 'novel' : b.type;
      const normKey = mergeGroup + ':' + normTitle(toTrad(meta.seriesTitle));
      let ser = seriesMap.get(normKey);
      if (!ser) seriesMap.set(normKey, ser = { key: normKey, title: meta.seriesTitle, type: mergeGroup, coverBookId: b.id, variantsMap: new Map(), allBooks: [] });
      ser.allBooks.push(b);
      const vKey = `${meta.sourceLabel}|${b.format}`;
      let variant = ser.variantsMap.get(vKey);
      if (!variant) ser.variantsMap.set(vKey, variant = { key: vKey, source: meta.sourceLabel, format: b.format, formatLabel: formatLabelForDrive(b.format), books: [] });
      variant.books.push({ book: b, chunkLabel: meta.chunkLabel, cleanTitle: meta.cleanTitle });
    }
    const out = [];
    for (const ser of seriesMap.values()) {
      const variants = Array.from(ser.variantsMap.values());
      variants.forEach((v) => v.books.sort((a, b) => compareDriveVolumeBooks(a.book, b.book)));
      const { latestBook, latestProg } = latestBookProg(ser.allBooks);
      const novelBooks = ser.allBooks.filter((b) => b.type === 'novel').sort(compareDriveVolumeBooks);
      const { latestBook: latestNovelBook, latestProg: latestNovelProg } = latestBookProg(novelBooks);
      const seenVolIds = new Set(), novelVolumeEntries = [];
      for (const v of variants) for (const x of v.books) {
        if (!x.book || x.book.type !== 'novel' || seenVolIds.has(x.book.id)) continue;
        seenVolIds.add(x.book.id);
        novelVolumeEntries.push({ book: x.book, label: x.chunkLabel || x.book.title || '未命名' });
      }
      novelVolumeEntries.sort((a, b) => compareDriveVolumeBooks(a.book, b.book));
      const primaryNovelBook = novelBooks[0] || null;
      out.push({
        key: ser.key, title: ser.title, type: ser.type, hasNovel: novelBooks.length > 0,
        hasAudiobook: ser.allBooks.some((b) => b.type === 'audiobook'),
        novelBooks, novelVolumeEntries, latestNovelBook, latestNovelProg, primaryNovelBook,
        coverBookId: primaryNovelBook ? primaryNovelBook.id : ser.coverBookId,
        variants, totalFiles: ser.allBooks.length, latestProg, latestBook,
      });
    }
    return out.sort((a, b) => {
      const ta = a.latestProg ? new Date(a.latestProg.updatedAt || 0).getTime() : 0;
      const tb = b.latestProg ? new Date(b.latestProg.updatedAt || 0).getTime() : 0;
      return (tb - ta) || a.title.localeCompare(b.title, 'zh-Hant');
    });
  }

  function openDriveSeriesDetail(series, initialVariantIdx = 0) {
    cancelLoad('detail');
    state.detailSource = state.detailItem = state.detailData = null;
    state.driveDetailSeries = series;
    let vIdx = initialVariantIdx;
    if (initialVariantIdx === 0 && series.latestBook) {
      const found = series.variants.findIndex((v) => v.books.some((x) => x.book.id === series.latestBook.id));
      if (found >= 0) vIdx = found;
    }
    state.driveDetailVariantIdx = Math.max(0, Math.min(vIdx, series.variants.length - 1));
    show('online-detail', true);
    if ($('detail-body')) $('detail-body').scrollTop = 0;
    renderDriveSeriesDetail();
  }
  async function epubDescription(book, valid) {
    if (book?.format?.toLowerCase() !== 'epub') return '';
    const key = `${book.id}:${book.modifiedTime || ''}`;
    let meta = novelMetaMemCache.get(key);
    if (!meta) {
      try {
        const data = await api('/api/books/' + encodeURIComponent(book.id) + '/novel/meta');
        if (!valid()) return '';
        meta = { title: data.title, chapters: data.chapters, description: data.description || '' };
        putBoundedMap(novelMetaMemCache, key, meta, 16);
      } catch { return ''; }
    }
    return meta.description || '';
  }

  async function renderDescription(id, book, first, valid) {
    const root = $(id);
    if (!root || !book || !valid()) return;
    const key = 'book:' + (first?.id || book.id);
    const current = () => valid() && $(id) === root;
    let value = state.descriptions[key] || await epubDescription(book, current);
    if (!current()) return;
    if (!value && !state.descriptions[key] && first && first.id !== book.id) {
      value = await epubDescription(first, current);
    }
    if (!current()) return;
    value = state.descriptions[key] || value;
    root.observer?.disconnect();
    root.innerHTML = value ? `<p class="description-text collapsed">${escapeHtml(value)}</p>
      <button type="button" class="btn-secondary" aria-expanded="false" hidden>展開全文</button>` : '';
    const paragraph = root.querySelector('p');
    if (paragraph) {
      const toggle = root.querySelector('button');
      const measure = () => {
        if (paragraph.classList.contains('collapsed')) toggle.hidden = paragraph.scrollHeight <= paragraph.clientHeight;
      };
      toggle.onclick = () => {
        const folded = paragraph.classList.toggle('collapsed');
        toggle.textContent = folded ? '展開全文' : '收合';
        toggle.setAttribute('aria-expanded', String(!folded));
        measure();
      };
      measure();
      if (typeof ResizeObserver === 'function') {
        root.observer = new ResizeObserver(measure);
        root.observer.observe(paragraph);
      }
    }
    const edit = root.nextElementSibling;
    edit.textContent = value ? '✏️ 編輯說明' : '＋ 新增說明';
    edit.onclick = () => editDescription(key, value, () => renderDescription(id, book, first, current));
  }

  function editDescription(key, value, refresh) {
    $('modal-title').textContent = '編輯說明';
    $('modal-body').innerHTML = `<textarea id="desc-input" aria-label="書籍說明" class="pref-textarea" rows="8" maxlength="4000"></textarea>
      <div id="desc-count" class="muted"></div>
      <div class="detail-actions"><button class="btn-primary" id="desc-save">儲存</button>
      <button class="btn-secondary" id="desc-clear">清除自訂</button>
      <button class="btn-secondary" id="desc-cancel">取消</button></div>`;
    const input = $('desc-input'), save = $('desc-save'), clear = $('desc-clear');
    input.value = value;
    input.oninput = () => {
      $('desc-count').textContent = input.value.length + ' / 4000';
      save.disabled = input.value.length > 4000;
    };
    input.oninput();
    const submit = async description => {
      save.disabled = clear.disabled = input.disabled = true;
      const descriptions = state.descriptions;
      try {
        await api('/api/descriptions', { method: 'PUT', body: JSON.stringify({ key, description }) });
        if (descriptions !== state.descriptions) return;
        if (description) descriptions[key] = description;
        else delete descriptions[key];
        syncBootSnapshotFromState();
        if ($('desc-input') === input && isVis('modal-overlay')) closeModal();
        refresh();
      } catch (err) {
        clear.disabled = input.disabled = false;
        input.oninput();
        toast('儲存說明失敗：' + err.message);
      }
    };
    save.onclick = () => submit(input.value.trim());
    clear.onclick = () => submit('');
    $('desc-cancel').onclick = closeModal;
    openModal(input);
  }

  function renderDriveSeriesDetail() {
    const ser = state.driveDetailSeries;
    if (!ser) return;
    const variant = ser.variants[state.driveDetailVariantIdx] || ser.variants[0];
    const primaryBook = variant.books[0]?.book || null;
    const { latestBook, latestProg: resumeProg } = latestBookProg(variant.books.map((x) => x.book));
    const resumeBook = latestBook || primaryBook;
    const favBook = resumeBook || primaryBook;
    state.driveDetailFavBook = favBook;
    const favExists = Boolean(favBook && favByKey.has(driveFavKey(favBook.id)));
    $('detail-topbar-title').textContent = ser.title;
    const topFavBtn = $('detail-fav-btn');
    if (topFavBtn) { topFavBtn.textContent = favExists ? '♥ 已收藏' : '♡ 收藏'; topFavBtn.classList.toggle('favorited', favExists); }

    const variantPills = ser.variants.map((v, i) => `<button class="chip drive-var-pill ${i === state.driveDetailVariantIdx ? 'active' : ''}" data-vidx="${i}" type="button">${escapeHtml(v.formatLabel)} · ${escapeHtml(v.source)}${v.books.length > 1 ? ` (${v.books.length})` : ''}</button>`).join('');
    const volRows = variant.books.map((entry, idx) => {
      const b = entry.book, p = state.progress[b.id];
      const isLast = resumeBook && b.id === resumeBook.id && Boolean(p);
      const rightMeta = p && p.total > 0 ? (b.type === 'manga' ? `讀到 ${p.page + 1}/${p.total} 頁` : `第 ${p.chapter + 1}/${p.total} 章`) : formatBytes(b.size);
      const label = entry.chunkLabel || (normTitle(toTrad(b.title)) === normTitle(toTrad(ser.title)) ? (variant.books.length > 1 ? '全本合集' : `${variant.formatLabel} 整本`) : b.title);
      return `<button class="chapter-row drive-vol-row ${isLast ? 'last-read' : ''}" data-bidx="${idx}" type="button"><span>${escapeHtml(label)}</span><span class="chapter-date">${escapeHtml(rightMeta)}</span></button>`;
    }).join('');
    const startLabel = resumeBook?.type === 'audiobook' ? (resumeProg ? '🎧 繼續收聽' : '🎧 開始收聽') : (resumeProg ? '▶ 繼續閱讀' : '▶ 開始閱讀');
    $('detail-body').innerHTML = `
      <div class="detail-hero-wrap"><div class="detail-hero"><img class="detail-cover" src="${escapeAttr(bookCoverURL(primaryBook || ser.coverBookId))}" onerror="this.style.visibility='hidden'" /><div class="detail-info"><div class="detail-title">${escapeHtml(ser.title)}</div><div class="detail-author">☁️ Google Drive · ${ser.variants.length} 個來源／格式 · 共 ${ser.totalFiles} 個檔案</div><div class="detail-tags"><span class="detail-tag">${escapeHtml(variant.formatLabel)}</span><span class="detail-tag">${escapeHtml(variant.source)}</span></div></div></div></div>
      <div class="detail-inner">
        <div class="section-header" style="margin-bottom:6px"><span>切換來源／格式</span></div>
        <div class="chip-strip" style="margin-bottom:14px">${variantPills}</div>
        <div class="detail-actions">${resumeBook ? `<button id="btn-drive-detail-start" class="btn-primary" style="flex:1" type="button">${startLabel}</button>` : ''}<button id="btn-drive-detail-fav" class="btn-secondary" type="button">${favExists ? '🏷 管理收藏' : '♡ 加入收藏'}</button></div>
        <div id="drive-description"></div><button type="button" class="btn-secondary description-edit"></button>
        <div class="section-header"><span>${variant.books.length > 1 ? `分卷／章節檔（共 ${variant.books.length} 份）` : '檔案內容'}</span></div>
        <div class="chapter-list">${volRows}</div>
      </div>`;
    renderDescription('drive-description', resumeBook, primaryBook, () =>
      state.driveDetailSeries === ser && state.driveDetailFavBook === resumeBook);
    $('detail-body').querySelectorAll('.drive-var-pill').forEach((btn) => { btn.onclick = () => { state.driveDetailVariantIdx = Number(btn.dataset.vidx); renderDriveSeriesDetail(); }; });
    if (resumeBook?.type === 'novel') on('btn-drive-detail-start', 'onpointerdown', () => prefetchDriveNovelOpen(resumeBook));
    on('btn-drive-detail-start', 'onclick', () => openDriveBook(resumeBook));
    if (favBook) on('btn-drive-detail-fav', 'onclick', () => toggleDriveBookFavorite(favBook, ser.title));
    const volListEl = $('detail-body').querySelector('.chapter-list');
    if (volListEl) {
      volListEl.onpointerdown = (e) => { const btn = e.target.closest('.drive-vol-row'); const b = btn && variant.books[Number(btn.dataset.bidx)]?.book; if (b?.type === 'novel') prefetchDriveNovelOpen(b); };
      volListEl.onclick = (e) => { const btn = e.target.closest('.drive-vol-row'); const b = btn && variant.books[Number(btn.dataset.bidx)]?.book; if (b) openDriveBook(b); };
    }
  }

  async function toggleDriveBookFavorite(b, displayName = '') {
    const key = driveFavKey(b.id), existing = favByKey.get(key);
    if (existing) { openCollectionEditor(existing); return; }
    try {
      const res = await postJson('/api/favorites', {
        key, kind: 'drive', bookId: b.id, sourceName: 'Google Drive',
        itemType: b.type === 'manga' ? 0 : b.type === 'audiobook' ? 3 : 2,
        name: displayName || b.title, categories: state.categories.length ? [state.categories[0]] : [],
      });
      state.favorites = res.favorites || []; rebuildFavIndex(); syncBootSnapshotFromState();
      if (state.driveDetailSeries && isVis('online-detail')) renderDriveSeriesDetail();
      else renderDriveBrowser();
      toast('已加入「我的收藏」❤️');
    } catch (err) { toast('收藏失敗：' + err.message); }
  }

  function renderDriveBrowser() {
    renderDriveSetupBanner();
    if ($('btn-drive-view-mode')) $('btn-drive-view-mode').textContent = state.driveViewMode === 'merged' ? '📚 合併書庫' : '📁 資料夾';
    const q = state.driveSearch.trim(), isFiltering = q !== '' || state.driveType !== 'all';
    const list = state.books.filter((b) => {
      if (state.driveType === 'manga' && b.type !== 'manga') return false;
      if (state.driveType === 'novel' && b.type !== 'novel' && b.type !== 'audiobook') return false;
      if (state.driveType === 'audiobook' && b.type !== 'audiobook') return false;
      return !q || matchBilingual(b.title, q) || matchBilingual(b.folderPath, q);
    });
    const folderGrid = $('drive-folder-grid'), crumbs = $('drive-breadcrumbs'), grid = $('drive-book-grid');
    const shortFmt = (f) => f === 'folder' ? '圖夾' : f === 'md-folder' ? 'MD夾' : f.toUpperCase();

    if (state.driveViewMode === 'merged') {
      folderGrid.classList.add('hidden'); crumbs.classList.add('hidden');
      const seriesList = buildMergedDriveSeries(isFiltering ? list : state.books);
      if (!seriesList.length) { grid.innerHTML = ''; show('drive-empty', true); return; }
      show('drive-empty', false);
      grid.innerHTML = seriesList.map((ser, idx) => {
        const fmts = Array.from(new Set(ser.variants.map((v) => shortFmt(v.format))));
        const badgeLabel = ser.type === 'novel' && ser.hasNovel ? '小說' : ser.type === 'novel' && ser.hasAudiobook ? '🎧 有聲書' : fmts.slice(0, 2).join('·');
        let pct = 0, metaText = ser.type === 'novel' && ser.hasNovel ? ser.variants.find((v) => v.books.some((x) => x.book.type === 'novel')).source
          : ser.variants.length > 1 ? `${ser.variants.length} 個來源/格式 · ${ser.totalFiles} 檔` : ser.totalFiles > 1 ? `${ser.variants[0].source} · ${ser.totalFiles} 卷` : ser.variants[0].source;
        if (ser.latestProg?.total > 0 && ser.latestBook) {
          const p = ser.latestProg, cur = (ser.type === 'manga' ? p.page : p.chapter) + 1;
          pct = progressPct(cur, p.total);
          metaText = ser.type === 'manga' ? `${cur}/${p.total} 頁 · ${ser.variants.length > 1 ? ser.variants.length + '版本' : ser.variants[0].source}` : `第 ${cur}/${p.total} 章 · ${ser.totalFiles > 1 ? ser.totalFiles + '卷' : ser.variants[0].source}`;
        }
        return coverCardHtml({
          cls: 'drive-series-card', attrs: `data-sidx="${idx}"`, img: bookCoverURL(ser.coverBookId), title: ser.title,
          badgeCls: ser.type, badgeText: badgeLabel,
          extra: `${ser.type === 'novel' && ser.hasNovel && ser.hasAudiobook ? '<span class="audio-tag-badge">🎧 有聲書</span>' : ''}${ser.type === 'manga' && ser.variants.length > 1 ? `<span class="pin-badge" style="background:rgba(52,211,153,0.92);color:#042f2e">${ser.variants.length}版</span>` : ''}`,
          pct, meta: metaText,
        });
      }).join('');
      grid.onpointerdown = (e) => { const card = e.target.closest('.drive-series-card'); const ser = card && seriesList[Number(card.dataset.sidx)]; if (ser?.primaryNovelBook) prefetchDriveNovelOpen(ser.primaryNovelBook); };
      grid.onclick = (e) => { const card = e.target.closest('.drive-series-card'); const ser = card && seriesList[Number(card.dataset.sidx)]; if (ser) (ser.type === 'novel' && ser.primaryNovelBook ? openNovelHome(ser) : openDriveSeriesDetail(ser)); };
      return;
    }

    let visibleBooks = list;
    if (!isFiltering) {
      const subFolders = new Map(), prefix = state.driveFolder ? state.driveFolder + '/' : '';
      visibleBooks = [];
      for (const b of list) {
        const fp = b.folderPath || '';
        if (fp === state.driveFolder) visibleBooks.push(b);
        else if (!state.driveFolder && fp) { const top = fp.split('/')[0]; subFolders.set(top, (subFolders.get(top) || 0) + 1); }
        else if (state.driveFolder && fp.startsWith(prefix)) { const full = prefix + fp.slice(prefix.length).split('/')[0]; subFolders.set(full, (subFolders.get(full) || 0) + 1); }
      }
      if (state.driveFolder) {
        crumbs.classList.remove('hidden');
        let acc = '', html = '<button class="crumb-btn" data-path="">🏠 根目錄</button>';
        for (const p of state.driveFolder.split('/')) { acc = acc ? acc + '/' + p : p; html += `<span>/</span><button class="crumb-btn" data-path="${escapeAttr(acc)}">${escapeHtml(p)}</button>`; }
        crumbs.innerHTML = html;
        crumbs.querySelectorAll('.crumb-btn').forEach((btn) => { btn.onclick = () => { state.driveFolder = btn.dataset.path; renderDriveBrowser(); }; });
      } else crumbs.classList.add('hidden');
      if (subFolders.size) {
        folderGrid.classList.remove('hidden');
        folderGrid.innerHTML = Array.from(subFolders.entries()).map(([fp, count]) => `<button class="folder-card" data-path="${escapeAttr(fp)}" type="button"><span style="font-size:1.35rem">📁</span><div style="min-width:0"><div class="folder-name">${escapeHtml(fp.split('/').pop())}</div><div class="folder-count">${count} 本</div></div></button>`).join('');
        folderGrid.querySelectorAll('.folder-card').forEach((btn) => { btn.onclick = () => { state.driveFolder = btn.dataset.path; renderDriveBrowser(); }; });
      } else folderGrid.classList.add('hidden');
    } else { folderGrid.classList.add('hidden'); crumbs.classList.add('hidden'); }

    if (!visibleBooks.length && folderGrid.classList.contains('hidden')) { grid.innerHTML = ''; show('drive-empty', true); return; }
    show('drive-empty', false);
    grid.innerHTML = visibleBooks.map((b) => {
      const isFav = favByKey.has(driveFavKey(b.id)), prog = state.progress[b.id];
      let pct = 0, progText = formatBytes(b.size);
      if (prog?.total > 0) { const cur = (b.type === 'manga' ? prog.page : prog.chapter) + 1; pct = progressPct(cur, prog.total); progText = b.type === 'manga' ? `${cur}/${prog.total} 頁` : `第 ${cur}/${prog.total} 章`; }
      return coverCardHtml({ cls: 'drive-card', attrs: `data-id="${escapeAttr(b.id)}"`, img: bookCoverURL(b), title: b.title, badgeCls: b.type, badgeText: shortFmt(b.format), extra: `<button class="card-action-btn drive-fav-btn ${isFav ? 'favorited' : ''}" data-id="${escapeAttr(b.id)}" type="button" title="加入個人化收藏">${isFav ? '♥' : '♡'}</button>`, pct, meta: progText });
    }).join('');
    grid.onpointerdown = (e) => { const card = e.target.closest('.drive-card'); const b = card && bookById.get(card.dataset.id); if (b?.type === 'novel') prefetchDriveNovelOpen(b); };
    grid.onclick = (e) => {
      const favBtn = e.target.closest('.drive-fav-btn');
      if (favBtn) { e.stopPropagation(); const b = bookById.get(favBtn.dataset.id); if (b) toggleDriveBookFavorite(b); return; }
      const card = e.target.closest('.drive-card');
      if (card) openDriveBook(bookById.get(card.dataset.id));
    };
  }

  // --- Online Script Source Browser ---
  function enterOnlineSource(src) {
    state.activeSource = src; state.sourceSubView = 'online'; state.onlineMode = 'popular';
    state.onlineQuery = ''; state.onlinePage = 1; state.onlineItems = [];
    $('online-search-input').value = '';
    $('online-source-title').textContent = src.name;
    document.querySelectorAll('[data-omode]').forEach((b) => b.classList.toggle('active', b.dataset.omode === 'popular'));
    renderSourcesSection();
    loadOnlineBrowse(false);
  }
  const normTitle = (s) => String(s || '').toLowerCase().replace(/[\s\p{P}\p{S}_\-～~・·:：!！?？()（）【】\[\]《》「」]/gu, '');
  function findCloudMatch(bookName, itemType) {
    const target = normTitle(bookName);
    if (!target || target.length < 2) return null;
    const wantType = itemType === 0 ? 'manga' : 'novel';
    for (const b of state.books) {
      if (b.type !== wantType) continue;
      const bt = normTitle(b.title);
      if (bt && (bt === target || bt.includes(target) || target.includes(bt))) return { kind: 'book', book: b };
    }
    for (const b of state.books) {
      if (b.type === wantType && b.folderPath && normTitle(b.folderPath).includes(target)) return { kind: 'folder', folderPath: b.folderPath, firstBook: b };
    }
    return null;
  }
  function openCloudMatch(match) {
    if (!match) return;
    ['detail', 'manga', 'novel', 'chapter'].forEach(cancelLoad);
    clearTimeout(archivePollTimer);
    ['online-detail', 'manga-reader', 'novel-reader'].forEach((id) => show(id, false));
    if (match.kind === 'book') openDriveBook(match.book);
    else if (match.kind === 'folder') { switchTab('sources'); state.sourceSubView = 'drive'; state.driveFolder = match.folderPath; renderSourcesSection(); toast('已切換至雲端書庫資料夾 ☁️'); }
  }
  function renderVerifyActionCard(src, errMsg, targetUrl = '', bookName = '') {
    const openUrl = safeHttpUrl(targetUrl || src?.baseUrl || '');
    const cloudMatch = bookName ? findCloudMatch(bookName, src ? src.itemType : 2) : null;
    return `<div class="verify-card"><div class="error-text" style="font-weight:600">⚠️ ${escapeHtml(errMsg)}</div><div class="muted" style="margin-top:4px;font-size:0.8rem">${cloudMatch ? '偵測到你的雲端書庫裡已經有這本書，可直接轉接雲端高速閱讀！' : '可直接用瀏覽器開啟原網站驗證，或從詳情頁點「☁️ 爬進雲端」改走雲端高速來源。'}</div><div class="verify-actions">${cloudMatch ? '<button class="btn-emerald btn-switch-cloud" type="button">⚡ 轉接雲端書庫秒開</button>' : ''}${openUrl ? `<a class="btn-primary btn-compact btn-link" href="${escapeAttr(openUrl)}" target="_blank" rel="noopener noreferrer">🌐 開啟瀏覽器驗證</a>` : ''}<button class="btn-secondary btn-compact btn-open-verify-prefs" type="button">🔑 貼上 Cookie / 設定</button></div></div>`;
  }
  function bindVerifyCardHandlers(container, src, bookName = '') {
    const btn = container.querySelector('.btn-open-verify-prefs');
    if (btn) btn.onclick = () => openSourcePrefsModal(src);
    const sw = container.querySelector('.btn-switch-cloud');
    if (sw && bookName) sw.onclick = () => openCloudMatch(findCloudMatch(bookName, src ? src.itemType : 2));
  }
  async function loadOnlineBrowse(append = false) {
    const request = beginLoad('browse'), src = state.activeSource;
    if (!src) return;
    if (!append) { state.onlinePage = 1; state.onlineItems = []; $('online-grid').innerHTML = ''; show('btn-online-more', false); }
    $('online-status').textContent = `正在從 ${src.name} 載入第 ${state.onlinePage} 頁...`;
    try {
      let effectiveQuery = state.onlineQuery, altQuery = '', convertedHint = '';
      if (state.onlineMode === 'search' && state.onlineQuery) {
        try { await ensureOpenCC(); } catch {}
        if (request.stale()) return;
        const prefSimp = sourcePrefersSimplified(src), qTrad = toTrad(state.onlineQuery), qSimp = toSimp(state.onlineQuery);
        effectiveQuery = prefSimp ? (qSimp || state.onlineQuery) : (qTrad || state.onlineQuery);
        altQuery = prefSimp ? (qTrad !== effectiveQuery ? qTrad : '') : (qSimp !== effectiveQuery ? qSimp : '');
        if (effectiveQuery !== state.onlineQuery) convertedHint = `（已自動繁簡轉換搜尋：${effectiveQuery}）`;
      }
      const fetchBrowse = (qStr) => {
        const q = new URLSearchParams({ mode: state.onlineMode, page: String(state.onlinePage) });
        if (state.onlineMode === 'search') q.set('q', qStr);
        return api(`/api/sources/${src.id}/browse?` + q, { timeoutMs: 40000, signal: request.signal });
      };
      let res = await fetchBrowse(effectiveQuery);
      if (request.stale()) return;
      let list = res.list || [];
      if (state.onlineMode === 'search' && !append && !list.length && altQuery) {
        $('online-status').textContent = `嘗試以另一字體搜尋「${altQuery}」...`;
        try {
          const res2 = await fetchBrowse(altQuery);
          if (request.stale()) return;
          if ((res2.list || []).length) { res = res2; list = res2.list; convertedHint = `（已自動繁簡轉換搜尋：${altQuery}）`; }
        } catch {}
        if (request.stale()) return;
      }
      state.onlineHasNext = Boolean(res.hasNextPage);
      state.onlineItems = append ? state.onlineItems.concat(list) : list;
      $('online-status').textContent = state.onlineItems.length ? `${src.name} · 已載入 ${state.onlineItems.length} 部作品 ${convertedHint}` : `找不到作品 ${convertedHint}（若有驗證或登入需求，可點右上角 ⚙ 設定開啟原網站）`;
      renderOnlineGrid();
      show('btn-online-more', state.onlineHasNext);
      refreshStats();
    } catch (e) {
      if (request.stale()) return;
      $('online-status').innerHTML = renderVerifyActionCard(src, e.message);
      bindVerifyCardHandlers($('online-status'), src);
    }
  }
  function renderOnlineGrid() {
    const src = state.activeSource, grid = $('online-grid'), typeCls = src.itemType === 0 ? 'manga' : 'novel';
    grid.innerHTML = state.onlineItems.map((item, idx) => coverCardHtml({
      attrs: `data-idx="${idx}"`, img: proxyImg(item.imageUrl, src.id, currentBookRefer(src)), title: item.name,
      badgeCls: typeCls, badgeText: src.itemType === 0 ? '漫畫' : '小說',
      extra: favByKey.has(onlineFavKey(src, item)) ? '<span class="pin-badge" style="background:rgba(244,63,94,0.9);color:#fff">♥</span>' : '',
    })).join('');
    grid.onclick = (e) => { const card = e.target.closest('.book-card'); const item = card && state.onlineItems[Number(card.dataset.idx)]; if (item) openOnlineDetail(src, item); };
  }

  // ==================== TAB 3: 設定與效能儀表板 ====================
  function renderSettings() {
    const s = state.stats || {}, tun = s.tunnel || {};
    const defaultProfileUrl = tun.connected && tun.url ? tun.url : window.location.origin;
    const tunBadge = !tun.enabled ? '⚪ 未啟用' : tun.connected ? (tun.mode === 'funnel' ? '🌍 Funnel 公開 HTTPS' : tun.mode === 'tailnet-https' ? '🔒 Tailnet HTTPS' : '🟢 Tailnet HTTP') : tun.mode === 'error' ? '❌ ' + escapeHtml(tun.error || '') : '⏳ 連線中...';
    const safeTunUrl = safeHttpUrl(tun.url);
    const upd = state.updateStatus, bk = state.backupStatus;
    $('settings-body').innerHTML = `
      <div class="settings-version">CloudReader v${APP_ASSET_VERSION}</div>
      <div class="stat-grid">
        <div class="stat-box"><div class="stat-label">首屏載入 / 雲端同步</div><div class="stat-val" style="color:var(--ok)">${firstPaintMs !== null ? `${firstPaintMs} ms` : '--'} / ${syncMs !== null ? `${syncMs} ms` : '--'}</div></div>
        <div class="stat-box"><div class="stat-label">Go 記憶體 (Alloc / Sys)</div><div class="stat-val" style="color:var(--ok)">${s.allocMB ?? '--'} / ${s.sysMB ?? '--'} MB</div></div>
        <div class="stat-box"><div class="stat-label">JS 腳本引擎</div><div class="stat-val">${s.pluginRunnerActive ? '🟢 運行中' : '⚪ 休眠 (0 MB)'}</div></div>
        <div class="stat-box"><div class="stat-label">Drive Range / 收藏·雲端</div><div class="stat-val">${s.driveRangeCalls ?? 0} 次 · ${state.favorites.length}/${s.bookCount ?? 0}</div></div>
      </div>
      <div class="settings-card"><div style="font-weight:700;margin-bottom:6px">🛡️ Tailscale 穿透狀態</div><div style="font-size:0.9rem">${tunBadge}</div>${safeTunUrl ? `<div style="margin-top:6px;word-break:break-all"><a href="${escapeAttr(safeTunUrl)}" style="color:var(--accent-2)">${escapeHtml(tun.url)}</a></div>` : ''}</div>
      <div class="settings-card"><div style="font-weight:700;margin-bottom:6px">📲 安裝 iPhone 全螢幕描述檔（.mobileconfig）</div><p class="muted" style="margin:0 0 10px">用 iPhone Safari 下載後到「設定 → 已下載描述檔」安裝，無網址列、永不掉簽。</p><input id="profile-url-input" type="url" value="${escapeAttr(defaultProfileUrl)}" /><button id="btn-download-profile" class="btn-primary" style="width:100%;margin-top:10px" type="button">下載 CloudReader.mobileconfig</button></div>
      <div class="settings-card">
        <div class="settings-card-head"><div style="font-weight:700">👤 個人化書架與閱讀紀錄（Cookie 獨立不共用）</div><span class="status-tag ok">${state.favorites.length} 部收藏 · ${Object.keys(state.progress || {}).length} 本紀錄</span></div>
        <div class="muted" style="font-size:0.8rem">每個瀏覽器與裝置都有專屬 Cookie 識別碼（<code>cr_uid</code>），各自的收藏書架、書單分類與閱讀進度完全獨立互不覆蓋；想在自己的 iPhone 與電腦同步時，輸入同一組同步碼即可。</div>
        <div class="profile-code-box"><span id="profile-uid-text">${escapeHtml(state.userId || '載入中...')}</span><button id="btn-copy-uid" class="pill-btn" type="button">📋 複製</button></div>
        <div class="btn-row-grid"><button id="btn-switch-uid" class="btn-secondary btn-compact" type="button">🔄 綁定／切換同步碼</button><button id="btn-new-uid" class="btn-secondary btn-compact" type="button">✨ 產生全新身分</button></div>
        ${state.profile?.hasLegacy ? '<button id="btn-import-legacy" class="btn-primary btn-compact" style="width:100%;margin-top:8px" type="button">📥 匯入舊版共用書架與閱讀紀錄到此身分</button>' : ''}
        ${state.passwordRequired ? '<button id="btn-logout" class="btn-danger btn-compact" style="width:100%;margin-top:8px" type="button">🚪 登出並清除裝置快取</button>' : ''}
      </div>
      <div class="settings-card">
        <div class="settings-card-head"><div style="font-weight:700">🔄 追更排程與未讀檢查</div><button id="btn-toggle-autocheck" class="switch-pill ${upd?.autoEnabled ? 'on' : ''}" type="button">${upd?.autoEnabled ? `每 ${upd.intervalHours || 6} 小時自動開` : '自動檢查已關'}</button></div>
        <div class="muted" style="font-size:0.8rem">預設僅溫和檢查「追更中」分類（每本間隔 2 秒防限流，歸檔時自動讓路）。${upd?.lastRunAt ? `<br>上次檢查：${new Date(upd.lastRunAt).toLocaleString()}` : ''}</div>
        <div class="btn-row-grid"><button id="btn-set-check-tracking" class="btn-primary btn-compact" type="button">🔄 檢查「追更中」</button><button id="btn-set-check-all" class="btn-secondary btn-compact" type="button">📋 檢查全部收藏</button></div>
      </div>
      <div class="settings-card">
        <div class="settings-card-head"><div style="font-weight:700">📥 iPhone 離線快取 (PWA)</div><span class="status-tag ok">${state.offlineStats ? `${state.offlineStats.count} 項 · ${state.offlineStats.sizeMB} MB` : '計算中...'}</span></div>
        <div class="muted" style="font-size:0.8rem">閱讀時會自動預抓下 3 章，也可在作品頁點「📥 離線快取 (10章)」供沒網路時閱讀。</div>
        <div class="btn-row-grid"><button id="btn-offline-recalc" class="btn-secondary btn-compact" type="button">↻ 重新計算容量</button><button id="btn-offline-clear" class="btn-danger btn-compact" type="button">🗑️ 清除離線快取</button></div>
      </div>
      <div class="settings-card">
        <div class="settings-card-head"><div style="font-weight:700">💾 收藏與閱讀進度備份</div><span class="status-tag ${bk?.configured ? 'ok' : 'warn'}">${bk?.configured ? 'Drive 自動備份就緒' : '僅本機下載/還原'}</span></div>
        <div class="muted" style="font-size:0.8rem">只備份收藏、分類、閱讀進度、來源倉庫與歸檔紀錄（絕不含密碼或金鑰）。${bk?.lastBackupAt ? `<br>上次雲端備份：${new Date(bk.lastBackupAt).toLocaleString()} (${(bk.lastSizeKB || 0).toFixed(1)} KB)` : ''}</div>
        <div class="btn-row-grid"><button id="btn-backup-drive" class="btn-primary btn-compact" type="button">☁️ 立即備份至 Drive</button><button id="btn-backup-download" class="btn-secondary btn-compact" type="button">⬇️ 下載備份 JSON</button></div>
        <button id="btn-backup-restore" class="btn-secondary btn-compact" style="width:100%;margin-top:8px" type="button">⬆️ 選擇備份 JSON 檔案還原</button>
      </div>
      <div class="settings-card">
        <div style="font-weight:700;margin-bottom:6px">📲 iPhone「系統分享選單」一鍵丟給電腦下載</div>
        <div class="muted" style="font-size:0.8rem">在 iPhone「捷徑 (Shortcuts)」新建捷徑，開啟「顯示於分享表單」，加入 1 個動作「取得 URL 內容」：<br>方法選 <code>POST</code>、主體選 <code>JSON</code>，填入 <code>url = 捷徑輸入</code>、<code>format = epub</code>，並設 Header <code>X-Worker-Secret</code>。</div>
        <div class="profile-code-box" style="font-size:0.76rem"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${escapeHtml(defaultProfileUrl)}/api/pc-queue/shortcut</span><button id="btn-copy-shortcut-url" class="pill-btn" type="button">📋 複製網址</button></div>
      </div>
      <div class="source-list">
        <button id="set-manage-cats" class="source-row" type="button"><div class="source-row-icon">🏷</div><div class="source-row-body"><div class="source-row-name">管理個人化書單分類</div><div class="source-row-sub">${escapeHtml(state.categories.join(' · '))}</div></div><span class="chevron">›</span></button>
        <button id="set-manage-repos" class="source-row" type="button"><div class="source-row-icon">📦</div><div class="source-row-body"><div class="source-row-name">管理 Mangayomi JS 腳本倉庫</div><div class="source-row-sub">已設定 ${state.repos.length} 個倉庫網址</div></div><span class="chevron">›</span></button>
        <button id="set-pc-queue" class="source-row" type="button"><div class="source-row-icon">🖥️</div><div class="source-row-body"><div class="source-row-name">家用電腦下載派單佇列（POST 遠端抓書）</div><div class="source-row-sub">派給台灣家用電腦高速下載直傳 Google Drive，或貼網址直接派單</div></div><span class="chevron">›</span></button>
        <button id="set-archive-jobs" class="source-row" type="button"><div class="source-row-icon">📥</div><div class="source-row-body"><div class="source-row-name">查看「爬進雲端」歸檔任務</div><div class="source-row-sub">${s.driveUploadReady ? 'Google Drive 自動上傳橋接已就緒 ✅' : '目前歸檔至伺服器本地書庫（可設定 Apps Script 直傳 Drive）'}</div></div><span class="chevron">›</span></button>
        <button id="set-scan-drive" class="source-row" type="button"><div class="source-row-icon">☁️</div><div class="source-row-body"><div class="source-row-name">立即掃描 Google Drive 書庫</div><div class="source-row-sub">目前索引 ${s.bookCount ?? 0} 本書 · 快取 ${s.cacheSizeMB ?? 0} MB</div></div><span class="chevron">›</span></button>
      </div>`;

    on('btn-download-profile', 'onclick', () => { const u = $('profile-url-input').value.trim(); if (u) { window.location.href = `/api/mobileconfig?url=${encodeURIComponent(u)}`; toast('正在下載 iPhone 描述檔...'); } });
    on('btn-copy-uid', 'onclick', () => state.userId && copyText(state.userId, '已複製你的個人同步碼 📋'));
    on('btn-switch-uid', 'onclick', async () => {
      const nextId = prompt('輸入要綁定的個人同步碼（12~64 碼英數字、- 或 _，與另一台裝置填同一組即可同步）：', state.userId || '');
      if (!nextId?.trim()) return;
      try { const res = await postJson('/api/profile/switch', { userId: nextId.trim() }); await applyProfileRes(res); toast(`已切換至個人同步碼：${res.userId}（${state.favorites.length} 部收藏）✅`); }
      catch (e) { toast('切換失敗：' + e.message); }
    });
    on('btn-new-uid', 'onclick', async () => {
      if (!confirm('確定要產生一組全新的個人閱讀與書架識別碼嗎？（舊同步碼仍可隨時輸入切回）')) return;
      try { const res = await postJson('/api/profile/switch', { userId: '' }); await applyProfileRes(res, true); toast(`已建立全新獨立身分：${res.userId} ✨`); }
      catch (e) { toast('建立失敗：' + e.message); }
    });
    on('btn-import-legacy', 'onclick', importLegacyProfileData);
    on('btn-logout', 'onclick', logout);
    on('btn-toggle-autocheck', 'onclick', async () => {
      const cur = Boolean(state.updateStatus?.autoEnabled);
      try { state.updateStatus = (await postJson('/api/updates/config', { autoEnabled: !cur })).status; renderSettings(); toast(!cur ? '已開啟每 6 小時自動追更檢查 ✅' : '已關閉定時自動追更'); }
      catch (e) { toast('切換失敗：' + e.message); }
    });
    on('btn-set-check-tracking', 'onclick', () => triggerUpdateCheck('追更中'));
    on('btn-set-check-all', 'onclick', () => triggerUpdateCheck('__all__'));
    on('btn-offline-recalc', 'onclick', async () => { await computeOfflineCacheStats(); renderSettings(); toast('已重新計算離線快取容量'); });
    on('btn-offline-clear', 'onclick', () => { if (confirm('確定要清除所有 iPhone 離線快取章節與圖片嗎？')) clearOfflineCache(); });
    on('btn-backup-drive', 'onclick', async () => {
      toast('正在備份至 Google Drive (_Backup/)...');
      try { state.backupStatus = (await api('/api/backup/now', { timeoutMs: 55000, method: 'POST' })).status; renderSettings(); toast('✅ 已備份收藏與進度至 Google Drive！'); }
      catch (e) { toast('雲端備份失敗：' + e.message); }
    });
    on('btn-backup-download', 'onclick', () => { window.location.href = '/api/backup/download'; toast('正在下載備份 JSON...'); });
    on('btn-backup-restore', 'onclick', () => { const inp = $('backup-file-input'); inp.value = ''; inp.click(); });
    on('btn-copy-shortcut-url', 'onclick', () => copyText(defaultProfileUrl + '/api/pc-queue/shortcut', '已複製捷徑 Webhook 網址 📋'));
    on('set-manage-cats', 'onclick', openCategoryManager);
    on('set-manage-repos', 'onclick', openReposModal);
    on('set-pc-queue', 'onclick', openPCQueueModal);
    on('set-archive-jobs', 'onclick', openArchiveJobsModal);
    on('set-scan-drive', 'onclick', doDriveScan);
  }

  // ==================== Online Series Detail Overlay ====================
  async function openOnlineDetail(src, item) {
    const request = beginLoad('detail');
    state.driveDetailSeries = null;
    state.detailSource = src; state.detailItem = item; state.detailData = null; state.detailReversed = false;
    $('detail-topbar-title').textContent = item.name || '作品詳情';
    show('online-detail', true);
    if ($('detail-body')) $('detail-body').scrollTop = 0;
    updateDetailFavButton();
    const cacheKey = `${src.id}:${item.link}`, cached = onlineDetailCache.get(cacheKey);
    if (cached && Date.now() - cached.ts < 180000) {
      state.detailData = cached.data;
      if (cached.data.name && !item.name) item.name = cached.data.name;
      if (cached.data.imageUrl && !item.imageUrl) item.imageUrl = cached.data.imageUrl;
      renderOnlineDetail(); return;
    }
    $('detail-body').innerHTML = '<div class="manga-loading">載入作品資訊與章節目錄中...</div>';
    try {
      const data = await api(`/api/sources/${src.id}/detail?url=${encodeURIComponent(item.link)}`, { timeoutMs: 40000, signal: request.signal });
      if (request.stale()) return;
      putBoundedMap(onlineDetailCache, cacheKey, { data, ts: Date.now() }, 20);
      state.detailData = data;
      if (data.name && !item.name) item.name = data.name;
      if (data.imageUrl && !item.imageUrl) item.imageUrl = data.imageUrl;
      const favKey = onlineFavKey(src, item), favObj = favByKey.get(favKey), chList = data.chapters || [];
      if (favObj && chList.length && ((favObj.unreadCount || 0) > 0 || (favObj.totalChapters || 0) !== chList.length)) {
        postJson('/api/favorites/seen', { key: favKey, totalChapters: chList.length, latestChapter: chList[0].name || '' })
          .then((r) => { if (r?.favorites) { state.favorites = r.favorites; rebuildFavIndex(); syncBootSnapshotFromState(); } }).catch(() => {});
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
    const exists = favByKey.has(onlineFavKey(state.detailSource, state.detailItem));
    const btn = $('detail-fav-btn');
    btn.textContent = exists ? '♥ 已收藏' : '♡ 收藏';
    btn.classList.toggle('favorited', exists);
  }
  function renderOnlineDetail() {
    const src = state.detailSource, item = state.detailItem, d = state.detailData || {};
    const coverURL = proxyImg(d.imageUrl || item.imageUrl, src.id, currentBookRefer(src));
    const bgCoverURL = safeCssBgUrl(coverURL);
    const title = d.name || item.name || '未命名';
    const rawChapters = d.chapters || [], chapters = state.detailReversed ? rawChapters.slice().reverse() : rawChapters;
    const key = onlineFavKey(src, item), fav = favByKey.get(key), saved = state.progress['online:' + key];
    const cloudMatch = findCloudMatch(title, src.itemType), safeLink = safeHttpUrl(item.link);
    $('detail-topbar-title').textContent = title;
    $('detail-body').innerHTML = `
      <div class="detail-hero-wrap">
        ${bgCoverURL ? '<div class="detail-backdrop"></div>' : ''}
        <div class="detail-hero"><img class="detail-cover" src="${escapeAttr(coverURL)}" onerror="this.style.visibility='hidden'" /><div class="detail-info"><div class="detail-title">${escapeHtml(title)}</div><div class="detail-author">${escapeHtml(d.author || '未知作者')} · ${escapeHtml(src.name)}</div><div class="detail-tags">${(d.genre || []).map((g) => `<span class="detail-tag">${escapeHtml(g)}</span>`).join('')}</div></div></div>
      </div>
      <div class="detail-inner">
        ${cloudMatch ? '<div class="cloud-ready-card"><div><div style="font-weight:700;color:var(--ok)">☁️ 雲端書庫已有此書</div><div class="muted" style="font-size:0.78rem">不經過原站、零卡頓秒開閱讀</div></div><button id="btn-detail-cloud-open" class="btn-emerald" type="button">直接轉接雲端</button></div>' : ''}
        <div id="detail-archive-status"></div>
        <div class="detail-actions">
          ${rawChapters.length ? `<button id="btn-detail-start" class="btn-primary" style="flex:1;min-width:130px" type="button">${saved ? '▶ 繼續閱讀' : '▶ 開始閱讀'}</button><button id="btn-detail-offline" class="btn-secondary" type="button">📥 離線快取(10章)</button><button id="btn-detail-archive" class="btn-secondary" type="button">☁️ 爬進雲端</button>` : ''}
          <button id="btn-detail-cat" class="btn-secondary" type="button">${fav ? '🏷 分類' : '♡ 收藏'}</button>
          ${safeLink ? `<a class="btn-secondary" href="${escapeAttr(safeLink)}" target="_blank" rel="noopener noreferrer">原網站</a>` : ''}
        </div>
        ${fav?.note ? `<div class="setup-card" style="padding:10px 14px;margin-bottom:12px">📝 ${escapeHtml(fav.note)}</div>` : ''}
        ${d.description ? `<div class="detail-desc">${escapeHtml(d.description)}</div>` : ''}
        <div class="section-header"><span>章節目錄（共 ${rawChapters.length} 章）</span><button id="btn-detail-reverse" class="pill-btn" type="button">⇅ 正序/倒序</button></div>
        <div class="chapter-list">${chapters.map((ch, i) => { const origIdx = state.detailReversed ? rawChapters.length - 1 - i : i; const isLast = saved && saved.chapter === origIdx; return `<button class="chapter-row ${isLast ? 'last-read' : ''}" data-orig-idx="${origIdx}" type="button"><span>${escapeHtml(ch.name || '章節')}</span><span class="chapter-date">${isLast ? '上次看到' : ''}</span></button>`; }).join('')}</div>
      </div>`;
    // Assign background-image via DOM property (never inline HTML attribute interpolation).
    const backdrop = $('detail-body').querySelector('.detail-backdrop');
    if (backdrop && bgCoverURL) backdrop.style.backgroundImage = `url("${bgCoverURL}")`;
    const mergedItem = { ...item, name: title, imageUrl: d.imageUrl || item.imageUrl };
    on('btn-detail-reverse', 'onclick', () => { state.detailReversed = !state.detailReversed; renderOnlineDetail(); });
    on('btn-detail-cat', 'onclick', handleDetailFavClick);
    if (cloudMatch) on('btn-detail-cloud-open', 'onclick', () => openCloudMatch(cloudMatch));
    on('btn-detail-offline', 'onclick', () => batchOfflineCacheOnline(src, mergedItem, rawChapters, 10));
    on('btn-detail-archive', 'onclick', () => openArchiveModal(src, mergedItem, d.author || '', rawChapters));
    pollDetailArchiveJob(title);
    on('btn-detail-start', 'onclick', () => openOnlineChapter(src, mergedItem, rawChapters, saved ? Math.min(saved.chapter || 0, rawChapters.length - 1) : rawChapters.length - 1));
    const chListEl = $('detail-body').querySelector('.chapter-list');
    if (chListEl) chListEl.onclick = (e) => { const btn = e.target.closest('.chapter-row'); if (btn) openOnlineChapter(src, mergedItem, rawChapters, Number(btn.dataset.origIdx)); };
  }
  async function handleDetailFavClick() {
    if (!state.detailSource || !state.detailItem) return;
    const src = state.detailSource, item = state.detailItem, key = onlineFavKey(src, item), existing = favByKey.get(key);
    if (existing) { openCollectionEditor(existing); return; }
    try {
      const res = await postJson('/api/favorites', {
        key, kind: 'online', sourceId: src.id, sourceName: src.name, itemType: src.itemType,
        name: state.detailData?.name || item.name, link: item.link, imageUrl: state.detailData?.imageUrl || item.imageUrl,
        categories: state.categories.length ? [state.categories[0]] : [],
      });
      state.favorites = res.favorites || []; rebuildFavIndex(); syncBootSnapshotFromState();
      updateDetailFavButton(); renderOnlineDetail(); toast('已加入「我的收藏」❤️');
    } catch (e) { toast('收藏失敗：' + e.message); }
  }
  const openOnlineChapter = (src, item, chapters, chapterIdx) => src.itemType === 0 ? openOnlineMangaChapter(src, item, chapters, chapterIdx) : openOnlineNovel(src, item, chapters, chapterIdx);

  // ==================== Manga Reader ====================
  const readerControl = '.hud, button, a, input, select, textarea, [contenteditable], [role="slider"], .manga-retry-btn';
  function attachPullToNext(scrollEl, { isAtEnd, isEnabled, getAxis, threshold = 72, onProgress, onTrigger }) {
    let start, armed = false;
    function reset() {
      start = null;
      armed = false;
      onProgress(0, false);
    }
    function touchstart(e) {
      if (start) reset();
      const ctrl = e.target.closest(readerControl);
      if (e.touches.length !== 1 || (ctrl && !ctrl.classList.contains('pull-next-bar')) || !isEnabled() || !isAtEnd()) return;
      const t = e.touches[0];
      start = { x: t.clientX, y: t.clientY, axis: getAxis() };
    }
    function touchmove(e) {
      if (!start) return;
      if (e.touches.length !== 1 || !isEnabled() || start.axis !== getAxis()) return reset();
      const t = e.touches[0];
      const pull = start.axis === 'x' ? t.clientX - start.x : start.y - t.clientY;
      armed = pull >= threshold;
      onProgress(Math.max(0, Math.min(1, pull / threshold)), armed);
    }
    function finish() {
      if (!start) return;
      const trigger = armed && isEnabled() && start.axis === getAxis();
      reset();
      if (trigger) onTrigger();
    }
    const handlers = { touchstart, touchmove, touchend: finish, touchcancel: finish };
    for (const [type, fn] of Object.entries(handlers)) scrollEl.addEventListener(type, fn, { passive: true });
    return { reset, destroy() {
      reset();
      for (const [type, fn] of Object.entries(handlers)) scrollEl.removeEventListener(type, fn);
    } };
  }
  function pullProgress(bar, ratio, armed) {
    if (!bar) return;
    bar.style.setProperty('--pull', ratio);
    bar.classList.toggle('armed', armed);
    const label = armed ? '放開立即切換' + bar.dataset.next : bar.dataset.label;
    if (bar.firstElementChild.textContent !== label) bar.firstElementChild.textContent = label;
  }

  let mangaPull, mangaObserver, mangaChapterSwitching = false;
  let suppressMangaClickUntil = 0, nextChapterArmedUntil = 0;
  const slowTimers = new Map();
  function mangaPageSlot(p, index) {
    const url = safeHttpUrl(p.url) ? escapeAttr(p.url) : '';
    return `<div class="manga-page-slot is-loading">
      <div class="manga-page-state"><strong>P${index + 1}</strong><span>載入中...</span>
        <button class="manga-retry-btn btn-secondary hidden" type="button">重試</button></div>
      <img data-idx="${index}" data-strips="${Number(p.strips) || 0}" data-url="${url}" decoding="async" alt="P${index + 1}">
    </div>`;
  }
  function loadMangaImage(im) {
    const slot = im.parentElement, retry = slot.querySelector('button');
    let attempt = 0;
    function status(name, message) {
      slot.className = 'manga-page-slot is-' + name;
      slot.querySelector('span').textContent = message;
      retry.classList.toggle('hidden', name !== 'slow' && name !== 'error');
      if (name === 'error' || name === 'ready') {
        clearTimeout(slowTimers.get(im));
        slowTimers.delete(im);
      }
    }
    function load() {
      clearTimeout(slowTimers.get(im));
      if (im.dataset.blobUrl) {
        try { URL.revokeObjectURL(im.dataset.blobUrl); } catch {}
        activeBlobURLs.delete(im.dataset.blobUrl);
        delete im.dataset.blobUrl;
      }
      const url = safeHttpUrl(im.dataset.url);
      if (!url) return status('error', '圖片載入失敗');
      const src = new URL(url);
      if (attempt) src.searchParams.set('cr_retry', String(attempt));
      delete im.dataset.unscrambled;
      status('loading', '載入中...');
      const timer = setTimeout(() => status('slow', '網路較慢，仍在載入...'), 3500);
      slowTimers.set(im, timer);
      const current = () => im.isConnected && slowTimers.get(im) === timer;
      im.onerror = () => { if (current()) status('error', '圖片載入失敗'); };
      im.onload = () => {
        if (!current()) return;
        const strips = Number(im.dataset.strips);
        if (strips > 1 && im.dataset.unscrambled !== '1') {
          try { unscrambleStrips(im, strips, current); } catch { im.onerror(); }
        } else status('ready', '');
      };
      im.src = src.href;
    }
    retry.onclick = (e) => { e.stopPropagation(); attempt++; load(); };
    load();
  }
  async function openDriveManga(book) {
    const request = beginLoad('manga');
    revokeMangaBlobURLs();
    flushPendingProgress();
    state.mangaKind = 'drive'; state.mangaBook = book; state.mangaOnlineCtx = null; state.mangaPages = []; state.mangaHudVisible = true;
    $('manga-title').textContent = book.title;
    $('manga-stage').innerHTML = '<div class="manga-loading">載入漫畫中（Google Drive Range 零下載串流）...</div>';
    show('manga-reader', true); updateMangaHudVisibility(); updateMangaModeLabel();
    try {
      const data = await api(`/api/books/${encodeURIComponent(book.id)}/manga/pages`, { signal: request.signal });
      if (request.stale()) return;
      state.mangaPages = (data.pages || []).map((p) => ({ index: p.index, url: `/api/books/${encodeURIComponent(book.id)}/manga/page/${p.index}`, strips: 0 }));
      if (!state.mangaPages.length) { $('manga-stage').innerHTML = '<div class="manga-loading">沒有可讀取的圖片</div>'; return; }
      state.mangaPageIdx = Math.min(getSavedMangaChapterPage(book.id, 0), state.mangaPages.length - 1);
      $('manga-slider').max = String(state.mangaPages.length - 1);
      renderMangaStage(); updateMangaPrevNextButtons();
    } catch (e) { if (!request.stale()) $('manga-stage').innerHTML = `<div class="manga-loading error-text">載入失敗：${escapeHtml(e.message)}</div>`; }
  }
  async function openOnlineMangaChapter(src, item, chapters, chapterIdx) {
    const request = beginLoad('manga');
    revokeMangaBlobURLs();
    flushPendingProgress();
    chapterIdx = Math.max(0, Math.min(chapterIdx, chapters.length - 1));
    const ch = chapters[chapterIdx];
    state.mangaKind = 'online'; state.mangaBook = null; state.mangaOnlineCtx = { source: src, item, chapters, chapterIdx }; state.mangaPages = []; state.mangaHudVisible = true;
    $('manga-title').textContent = `${item.name} - ${ch.name}`;
    $('manga-stage').innerHTML = '<div class="manga-loading">正在載入線上漫畫頁...</div>';
    show('manga-reader', true); updateMangaHudVisibility(); updateMangaModeLabel();
    try {
      const data = await api(`/api/sources/${src.id}/pages?url=${encodeURIComponent(ch.url)}`, { timeoutMs: 70000, signal: request.signal });
      if (request.stale()) return;
      state.mangaPages = (data.pages || []).map((p, i) => ({ index: i, url: p.proxyUrl, strips: p.strips || 0 }));
      if (!state.mangaPages.length) { $('manga-stage').innerHTML = '<div class="manga-loading">本章節未解析到圖片</div>'; return; }
      state.mangaPageIdx = Math.min(getSavedMangaChapterPage('online:' + onlineFavKey(src, item), chapterIdx), state.mangaPages.length - 1);
      $('manga-slider').max = String(state.mangaPages.length - 1);
      renderMangaStage(); updateMangaPrevNextButtons(); saveCurrentMangaProgress(state.mangaPageIdx); autoPrefetchNextChapters('manga');
    } catch (e) {
      if (request.stale()) return;
      $('manga-stage').innerHTML = `<div style="padding:80px 18px 24px;max-width:520px;margin:0 auto">${renderVerifyActionCard(src, e.message, ch.url, item.name)}</div>`;
      bindVerifyCardHandlers($('manga-stage'), src, item.name);
    }
  }
  function unscrambleStrips(imgEl, strips, current) {
    if (!strips || strips <= 1 || imgEl.dataset.unscrambled === '1') return;
    imgEl.dataset.unscrambled = '1';
    const w = imgEl.naturalWidth, h = imgEl.naturalHeight;
    if (!w || !h || !Number.isSafeInteger(strips) || strips > h) return imgEl.onerror();
    const canvas = document.createElement('canvas');
    canvas.width = w; canvas.height = h;
    const ctx = canvas.getContext('2d'), rem = h % strips, baseH = Math.floor(h / strips);
    let dstY = 0;
    for (let i = 0; i < strips; i++) { const sh = i === 0 ? baseH + rem : baseH; ctx.drawImage(imgEl, 0, h - dstY - sh, w, sh, 0, dstY, w, sh); dstY += sh; }
    canvas.toBlob((blob) => {
      canvas.width = canvas.height = 0;
      if (!current()) return;
      if (!blob) return imgEl.onerror();
      const objURL = URL.createObjectURL(blob);
      if (!imgEl.isConnected) { URL.revokeObjectURL(objURL); return; }
      if (imgEl.dataset.blobUrl) {
        try { URL.revokeObjectURL(imgEl.dataset.blobUrl); } catch {}
        activeBlobURLs.delete(imgEl.dataset.blobUrl);
      }
      imgEl.dataset.blobUrl = objURL;
      activeBlobURLs.add(objURL); imgEl.src = objURL;
    }, 'image/jpeg', 0.92);
  }
  function prefetchManga(startIdx) {
    for (let i = startIdx + 1; i <= Math.min(startIdx + 3, state.mangaPages.length - 1); i++) {
      const url = state.mangaPages[i]?.url;
      if (safeHttpUrl(url) && !prefetched.has(url)) { remember(prefetched, url); const im = new Image(); im.src = url; }
    }
  }
  function renderMangaStage() {
    revokeMangaBlobURLs();
    const stage = $('manga-stage');
    stage.className = 'manga-stage ' + (state.mangaMode === 'webtoon' ? 'webtoon ' : 'paged ') + state.mangaFit;
    if (!state.mangaPages.length) return;
    if (state.mangaMode === 'webtoon') {
      stage.innerHTML = state.mangaPages.map(mangaPageSlot).join('') +
        '<button type="button" class="pull-next-bar" id="manga-bottom-next"><span></span><i></i></button>';
      const bar = $('manga-bottom-next');
      bar.disabled = !mangaHasNeighbor(1);
      bar.dataset.next = '下一話';
      bar.dataset.label = bar.disabled ? '已讀至最新話' : '繼續上滑接續下一話';
      pullProgress(bar, 0, false);
      bar.onclick = () => stepManga(1);
      mangaStageImgs = Array.from(stage.querySelectorAll('img[data-idx]'));
      // Start the slow timer only when a lazy page approaches the viewport.
      if ('IntersectionObserver' in window) {
        mangaObserver = new IntersectionObserver((entries, observer) => {
          for (const entry of entries) {
            if (!entry.isIntersecting || !entry.target.isConnected || observer !== mangaObserver) continue;
            observer.unobserve(entry.target);
            loadMangaImage(entry.target.querySelector('img'));
          }
        }, { root: stage, rootMargin: '1200px 0px' });
        mangaStageImgs.forEach(im => mangaObserver.observe(im.parentElement));
      } else mangaStageImgs.forEach(loadMangaImage);
      const target = mangaStageImgs[state.mangaPageIdx] || stage.querySelector(`img[data-idx="${state.mangaPageIdx}"]`);
      if (target) target.parentElement.scrollIntoView({ behavior: 'instant' });
      updateMangaPageUI(state.mangaPageIdx);
    } else { mangaStageImgs = []; showSingleMangaPage(state.mangaPageIdx); }
  }
  function saveCurrentMangaProgress(idx) {
    if (state.mangaKind === 'drive' && state.mangaBook) scheduleSaveProgress({ bookId: state.mangaBook.id, chapter: 0, page: idx, total: state.mangaPages.length, chapterPositions: { '0': idx } });
    else if (state.mangaKind === 'online' && state.mangaOnlineCtx) {
      const ctx = state.mangaOnlineCtx;
      scheduleSaveProgress({ bookId: 'online:' + onlineFavKey(ctx.source, ctx.item), chapter: ctx.chapterIdx, page: idx, total: ctx.chapters.length, chapterPositions: { [String(ctx.chapterIdx)]: idx } });
    }
  }
  function showSingleMangaPage(idx) {
    idx = Math.max(0, Math.min(idx, state.mangaPages.length - 1));
    state.mangaPageIdx = idx;
    const p = state.mangaPages[idx] || {}, stage = $('manga-stage');
    revokeMangaBlobURLs();
    if (!state.mangaPages.length) return;
    stage.innerHTML = mangaPageSlot(p, idx);
    loadMangaImage(stage.querySelector('img'));
    stage.scrollTop = 0; updateMangaPageUI(idx); prefetchManga(idx); saveCurrentMangaProgress(idx);
  }
  function updateMangaPageUI(idx) { state.mangaPageIdx = idx; $('manga-page-label').textContent = `${idx + 1} / ${state.mangaPages.length}`; $('manga-slider').value = String(idx); }
  function updateMangaModeLabel() {
    $('manga-mode-btn').textContent = ({ webtoon: '長條', rtl: '右翻', ltr: '左翻' })[state.mangaMode];
    $('manga-fit-btn').textContent = state.mangaFit === 'fit-width' ? '寬度適應' : '整頁適應';
    show('manga-tap-scroll-btn', state.mangaMode === 'webtoon');
    updateReaderToggle('manga-tap-scroll-btn', '點下翻屏', state.mangaTapScroll);
  }
  function updateReaderToggle(id, label, enabled) {
    $(id).textContent = label + (enabled ? ' 開' : ' 關');
    $(id).setAttribute('aria-pressed', String(enabled));
  }
  function updateMangaHudVisibility() { $('manga-hud-top').classList.toggle('hud-hidden-top', !state.mangaHudVisible); $('manga-hud-bottom').classList.toggle('hud-hidden-bottom', !state.mangaHudVisible); }
  const siblingBooks = (book) => state.books.filter((b) => b.type === book.type && (b.folderPath || '') === (book.folderPath || ''));
  function mangaHasNeighbor(dir) {
    if (state.mangaKind === 'drive' && state.mangaBook) {
      const books = siblingBooks(state.mangaBook), i = books.findIndex(b => b.id === state.mangaBook.id);
      return i >= 0 && !!books[i + dir];
    }
    const ctx = state.mangaOnlineCtx;
    return !!ctx?.chapters[ctx.chapterIdx - dir];
  }
  function updateMangaPrevNextButtons() {
    $('manga-prev-book').disabled = !mangaHasNeighbor(-1);
    $('manga-next-book').disabled = !mangaHasNeighbor(1);
  }
  async function stepManga(dir) {
    if (mangaChapterSwitching || !mangaHasNeighbor(dir)) return;
    mangaChapterSwitching = true;
    try {
      if (state.mangaKind === 'drive') {
        const books = siblingBooks(state.mangaBook);
        await openDriveManga(books[books.findIndex(b => b.id === state.mangaBook.id) + dir]);
      } else {
        const ctx = state.mangaOnlineCtx;
        await openOnlineMangaChapter(ctx.source, ctx.item, ctx.chapters, ctx.chapterIdx - dir);
      }
    } finally { mangaChapterSwitching = false; }
  }
  function turnMangaPaged(delta) {
    if (!state.mangaPages.length || mangaChapterSwitching) return;
    if (delta > 0 && state.mangaPageIdx >= state.mangaPages.length - 1) {
      if (!mangaHasNeighbor(1)) return toast('已經是最後一話了');
      if (Date.now() < nextChapterArmedUntil) {
        nextChapterArmedUntil = 0;
        return stepManga(1);
      }
      nextChapterArmedUntil = Date.now() + 3500;
      return toast('已到末頁，再翻一次切換下一章');
    }
    nextChapterArmedUntil = 0;
    if (state.mangaPageIdx + delta >= 0) showSingleMangaPage(state.mangaPageIdx + delta);
  }


  // ==================== Light Novel Reader ====================
  const currentNovelBookId = () => state.novelKind === 'drive' && state.novelBook ? state.novelBook.id : (state.novelKind === 'online' && state.novelOnlineCtx ? 'online:' + onlineFavKey(state.novelOnlineCtx.source, state.novelOnlineCtx.item) : '');
  const novelNeighborIdx = (dir) => state.novelChapterIdx + (state.novelKind === 'online' ? -dir : dir);
  let novelChapterSwitching = false, novelPull, suppressNovelClickUntil = 0;
  function updateNovelBottomNextBar() {
    const bar = $('novel-bottom-next'), next = state.novelChapters[novelNeighborIdx(1)];
    const hasNext = state.novelChapters.length && hasNovelNeighbor(1);
    const title = next?.title || state.novelSiblingBooks[state.novelSiblingIdx + 1]?.title || '';
    bar.dataset.next = next ? '下一章' : '下一卷';
    const action = state.novelPrefs.writing === 'vertical' ? '繼續右拉' : '繼續上滑';
    const displayTitle = state.novelPrefs.opencc === 'twp' ? toTrad(title) : title;
    bar.dataset.label = hasNext ? action + '接續' + bar.dataset.next + (displayTitle ? ' · ' + displayTitle : '') : '已讀至最新章節';
    bar.disabled = !hasNext || novelChapterSwitching;
    pullProgress(bar, 0, false);
  }
  function openNovelChapterAt(targetIdx) {
    flushPendingProgress();
    const bid = currentNovelBookId();
    loadNovelChapter(targetIdx, bid ? getSavedChapterPosition(bid, targetIdx) : 0);
  }
  function getSiblingNovelVolumes(book) {
    if (!book || book.type !== 'novel' || !book.folderPath) return [];
    const key = normTitle(toTrad(extractDriveBookMeta(book).seriesTitle));
    return state.books.filter((b) => b.type === 'novel' && b.format === book.format && (b.folderPath || '') === book.folderPath && normTitle(toTrad(extractDriveBookMeta(b).seriesTitle)) === key).sort(compareDriveVolumeBooks);
  }
  function hasNovelNeighbor(dir) {
    const next = novelNeighborIdx(dir);
    if (next >= 0 && next < state.novelChapters.length) return true;
    return state.novelKind === 'drive' && state.novelSiblingBooks.length > 1 && state.novelSiblingIdx >= 0 && state.novelSiblingIdx + dir >= 0 && state.novelSiblingIdx + dir < state.novelSiblingBooks.length;
  }
  function stepNovelChapter(dir) {
    if (novelChapterSwitching || !hasNovelNeighbor(dir)) return;
    const targetIdx = novelNeighborIdx(dir);
    if (targetIdx >= 0 && targetIdx < state.novelChapters.length) { openNovelChapterAt(targetIdx); return; }
    if (state.novelKind === 'drive' && state.novelSiblingBooks.length > 1 && state.novelSiblingIdx >= 0) {
      const nextBook = state.novelSiblingBooks[state.novelSiblingIdx + dir];
      if (!nextBook) return;
      flushPendingProgress();
      toast(dir > 0 ? `自動接續下一卷：${nextBook.title} 📖` : `自動切回上一卷：${nextBook.title} 📖`);
      openDriveNovel(nextBook, dir > 0 ? 'first' : 'last');
    }
  }
  function novelChapterRequestURL(idx) {
    const chObj = state.novelChapters[idx];
    if (!chObj) return '';
    if (state.novelKind === 'drive' && state.novelBook) return `/api/books/${encodeURIComponent(state.novelBook.id)}/novel/chapter/${idx}?m=${encodeURIComponent(state.novelBook.modifiedTime || '')}`;
    if (state.novelKind === 'online' && state.novelOnlineCtx) return `/api/sources/${state.novelOnlineCtx.source.id}/chapter-html?` + new URLSearchParams({ url: chObj.url, name: chObj.title });
    return '';
  }
  const putNovelMemCache = (url, html) => { if (url && html) putBoundedMap(novelMemCache, url, html, 10); };
  function preloadNextNovelInMemory() {
    const nextIdx = novelNeighborIdx(1);
    if (nextIdx < 0 || nextIdx >= state.novelChapters.length) return;
    const url = novelChapterRequestURL(nextIdx);
    if (!url || novelMemCache.has(url)) return;
    const chObj = state.novelChapters[nextIdx], kind = state.novelKind;
    api(url).then((res) => {
      const html = kind === 'online' ? composeOnlineChapterHTML(chObj.title, res.html || '') : (res.html || '');
      if (!html) return;
      putNovelMemCache(url, html);
      extractSameOriginImgURLsFromHTML(html).slice(0, 6).forEach((imgUrl) => {
        if (!prefetched.has(imgUrl)) { remember(prefetched, imgUrl); const im = new Image(); im.decoding = 'async'; im.src = imgUrl; }
      });
    }).catch(() => {});
  }
  function readNovelScrollPct() {
    const sc = $('novel-scroll');
    if (!sc) return 0;
    return state.novelPrefs.writing === 'vertical'
      ? Math.min(1, Math.max(0, Math.abs(sc.scrollLeft) / Math.max(1, sc.scrollWidth - sc.clientWidth)))
      : Math.min(1, Math.max(0, sc.scrollTop / Math.max(1, sc.scrollHeight - sc.clientHeight)));
  }
  function applyNovelScrollPct(pct) {
    const sc = $('novel-scroll');
    if (!sc) return;
    const clamped = Math.min(1, Math.max(0, Number(pct) || 0));
    if (state.novelPrefs.writing === 'vertical') sc.scrollLeft = -Math.round(Math.max(0, sc.scrollWidth - sc.clientWidth) * clamped);
    else sc.scrollTop = Math.round(Math.max(0, sc.scrollHeight - sc.clientHeight) * clamped);
    updateNovelHudPct(clamped);
  }
  let novelSliderDragging = false;
  function updateNovelHudPct(pct) {
    const clamped = Math.min(1, Math.max(0, Number(pct) || 0));
    const el = $('novel-hud-pct'), slider = $('novel-ch-slider');
    if (el) el.textContent = Math.round(clamped * 100) + '%';
    if (slider && !novelSliderDragging) {
      slider.max = '1000';
      slider.value = String(Math.round(clamped * 1000));
    }
  }
  function updateNovelNavButtons() {
    updateNovelBottomNextBar();
    const hasPrev = hasNovelNeighbor(-1), hasNext = hasNovelNeighbor(1);
    const isNextVol = state.novelKind === 'drive' && state.novelChapterIdx >= state.novelChapters.length - 1 && hasNext;
    const isPrevVol = state.novelKind === 'drive' && state.novelChapterIdx <= 0 && hasPrev;
    ['novel-prev-ch', 'novel-hud-prev'].forEach((id) => { const b = $(id); if (b) { b.disabled = !hasPrev; b.textContent = isPrevVol ? '← 上一卷' : '← 上一章'; } });
    ['novel-next-ch', 'novel-hud-next'].forEach((id) => { const b = $(id); if (b) { b.disabled = !hasNext; b.textContent = isNextVol ? '下一卷 →' : '下一章 →'; } });
    const total = state.novelChapters.length, chObj = state.novelChapters[state.novelChapterIdx];
    const displayNo = state.novelKind === 'online' ? total - state.novelChapterIdx : state.novelChapterIdx + 1;
    const chName = chObj ? (state.novelPrefs.opencc === 'twp' ? toTrad(chObj.title) : chObj.title) : '';
    if ($('novel-hud-ch-info')) $('novel-hud-ch-info').textContent = chName ? `第 ${displayNo}/${total} 章 · ${chName}` : `第 ${displayNo}/${total} 章`;
    if (!novelSliderDragging) updateNovelHudPct(readNovelScrollPct());
  }
  function novelOpenRequestURL(book, startOverride = '') {
    let chParam = 'auto';
    if (startOverride === 'first' || startOverride === 'last') chParam = startOverride;
    else if (startOverride && typeof startOverride === 'object' && Number.isFinite(Number(startOverride.chapterIdx))) chParam = String(Math.max(0, Math.floor(Number(startOverride.chapterIdx))));
    else if (typeof state.progress[book.id]?.chapter === 'number' && state.progress[book.id].chapter >= 0) chParam = String(state.progress[book.id].chapter);
    return `/api/books/${encodeURIComponent(book.id)}/novel/open?chapter=${encodeURIComponent(chParam)}&m=${encodeURIComponent(book.modifiedTime || '')}`;
  }
  function prefetchDriveNovelOpen(book, startOverride = '') {
    if (!book || book.type !== 'novel') return;
    const url = novelOpenRequestURL(book, startOverride);
    if (preflightOpenMap.has(url)) return;
    const controller = new AbortController(), promise = api(url, { signal: controller.signal }).catch(() => null);
    preflightOpenMap.set(url, { controller, promise });
    setTimeout(() => { if (preflightOpenMap.get(url)?.promise === promise) preflightOpenMap.delete(url); }, 15000);
  }
  function prepareNovelReaderShell(rawTitle) {
    state.novelHudVisible = false;
    state.novelRawTitle = rawTitle;
    $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(rawTitle) : rawTitle;
    ['novel-settings-sheet', 'novel-toc-drawer', 'novel-vol-drawer'].forEach((id) => show(id, false));
    show('novel-reader', true);
    novelPull?.reset();
    updateNovelBottomNextBar();
    updateNovelHudVisibility();
  }
  async function openDriveNovel(book, startOverride = '') {
    const request = beginLoad('novel');
    novelChapterSwitching = true;
    cancelLoad('chapter');
    state.novelRestoring = true; state.novelKind = 'drive'; state.novelBook = book;
    if (state.novelHomeSeries) {
      const homeBooks = state.novelHomeSeries.novelBooks?.length ? state.novelHomeSeries.novelBooks : (state.novelHomeSeries.novelVolumeEntries || []).map((x) => x?.book).filter(Boolean);
      if (homeBooks.some((b) => b?.id === book.id)) state.novelHomeBook = book;
    }
    state.novelSiblingBooks = getSiblingNovelVolumes(book);
    state.novelSiblingIdx = state.novelSiblingBooks.findIndex((b) => b.id === book.id);
    state.novelOnlineCtx = null; state.novelChapters = [];
    prepareNovelReaderShell(book.title); syncNovelAudioButton();

    const metaKey = `${book.id}:${book.modifiedTime || ''}`, memMeta = novelMetaMemCache.get(metaKey);
    if (memMeta?.chapters?.length) {
      state.novelChapters = memMeta.chapters;
      if (memMeta.title) { state.novelRawTitle = memMeta.title; $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(memMeta.title) : memMeta.title; }
      const saved = state.progress[book.id];
      let startCh = saved ? Math.min(saved.chapter || 0, state.novelChapters.length - 1) : 0;
      let startScroll = getSavedChapterPosition(book.id, startCh);
      if (startOverride === 'first') { startCh = 0; startScroll = 0; }
      else if (startOverride === 'last') { startCh = state.novelChapters.length - 1; startScroll = 0; }
      else if (startOverride && typeof startOverride === 'object') {
        const r = resolveAudioNovelStart(startOverride, state.novelChapters);
        if (r.chapterIdx >= 0) startCh = r.chapterIdx;
        startScroll = r.scrollPct ?? getSavedChapterPosition(book.id, startCh);
      }
      const chURL = novelChapterRequestURL(startCh);
      if (chURL && novelMemCache.has(chURL)) { renderNovelTOC(); return loadNovelChapter(startCh, startScroll); }
    }
    $('novel-content').innerHTML = '<div class="manga-loading">極速載入中...</div>';
    try {
      const openURL = novelOpenRequestURL(book, startOverride);
      let opened = null;
      const pending = preflightOpenMap.get(openURL);
      if (pending) {
        preflightOpenMap.delete(openURL);
        request.signal.addEventListener('abort', () => pending.controller.abort(), { once: true });
        opened = await pending.promise;
        if (request.stale()) return;
      }
      if (!opened) { opened = await api(openURL, { signal: request.signal }); if (request.stale()) return; }
      state.novelChapters = opened.chapters || [];
      if (opened.title) { state.novelRawTitle = opened.title; $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(opened.title) : opened.title; }
      putBoundedMap(novelMetaMemCache, metaKey, { description: opened.description || '', title: opened.title || book.title, chapters: state.novelChapters }, 16);
      if (!state.novelChapters.length) { $('novel-content').innerHTML = '<div class="manga-loading">找不到可讀章節</div>'; return; }
      let startCh = typeof opened.chapter?.index === 'number' ? Math.max(0, Math.min(opened.chapter.index, state.novelChapters.length - 1)) : 0;
      if (startOverride && typeof startOverride === 'object') {
        const r = resolveAudioNovelStart(startOverride, state.novelChapters);
        if (r.chapterIdx >= 0 && r.chapterIdx !== startCh) { startCh = r.chapterIdx; if (opened.chapter) opened.chapter.html = null; }
      }
      const startScroll = (startOverride === 'first' || startOverride === 'last') ? 0
        : (startOverride && typeof startOverride === 'object' && startOverride.scrollPct != null ? Math.max(0, Math.min(1, Number(startOverride.scrollPct) || 0)) : getSavedChapterPosition(book.id, startCh));
      if (typeof opened.chapter?.html === 'string') { const chURL = novelChapterRequestURL(startCh); if (chURL) putNovelMemCache(chURL, opened.chapter.html); }
      renderNovelTOC();
      return loadNovelChapter(startCh, startScroll);
    } catch (e) { if (!request.stale()) $('novel-content').innerHTML = `<div class="manga-loading error-text">載入失敗：${escapeHtml(e.message)}</div>`; }
    finally { if (!request.stale() && !loads.get('chapter')) novelChapterSwitching = false; }
  }
  async function openOnlineNovel(src, item, rawChapters, startIdx) {
    cancelLoad('chapter'); cancelLoad('novel');
    state.novelKind = 'online'; state.novelBook = null; state.novelAudioMode = false;
    state.novelSiblingBooks = []; state.novelSiblingIdx = -1;
    state.novelOnlineCtx = { source: src, item };
    state.novelChapters = rawChapters.map((c, i) => ({ index: i, title: c.name || `第 ${i + 1} 章`, url: c.url }));
    prepareNovelReaderShell(item.name || '輕小說'); syncNovelAudioButton(); renderNovelTOC();
    const bid = currentNovelBookId();
    return loadNovelChapter(startIdx, bid ? getSavedChapterPosition(bid, startIdx) : 0);
  }

  function detectOnlineChapterVolLabel(name) {
    const s = String(name || '').replace(/^\s*\d+\s*[|｜]\s*/, '').trim();
    const m1 = new RegExp(`^第\\s*(${CN_NUM_SRC}(?:\\.[0-9０-９]+)?)\\s*([卷巻冊册集部])([-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?(?:\\s|$|[：:·\\-—_【（(\\[])`, 'i').exec(s);
    if (m1) return `第${m1[1]}${m1[2].replace('巻', '卷').replace('册', '冊')}${(m1[3] || '').replace(/\s+/g, '')}`;
    const m2 = new RegExp(`^(?:卷|巻)\\s*(${CN_NUM_SRC}(?:\\.[0-9０-９]+)?)\\s*(上|中|下)?(?:\\s|$|[：:·\\-—_【（(\\[])`).exec(s);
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
    return m8 ? m8[1] : '';
  }
  function groupChaptersByVolume(orderedChapters) {
    const rawLabels = orderedChapters.map((c) => detectOnlineChapterVolLabel(c.title || c.name));
    const firstLbl = rawLabels.find(Boolean) || '';
    if (!firstLbl) return [];
    const groups = [];
    let cur = firstLbl;
    rawLabels.forEach((lbl, i) => {
      if (lbl) cur = lbl;
      const prev = groups[groups.length - 1];
      if (!prev || prev.label !== cur) groups.push({ label: cur, start: i + 1, end: i + 1, count: 1, posList: [i] });
      else { prev.end = i + 1; prev.count++; prev.posList.push(i); }
    });
    return groups;
  }
  function centerItemInScrollContainer(listEl, activeEl) {
    if (!listEl || !activeEl) return;
    requestAnimationFrame(() => { if (listEl.clientHeight > 0) listEl.scrollTop = Math.max(0, Math.round(activeEl.offsetTop - listEl.clientHeight / 2 + activeEl.offsetHeight / 2)); });
  }
  function renderNovelVolumeDrawer() {
    const list = $('novel-vol-list');
    if (!list) return;
    const useTrad = state.novelPrefs.opencc === 'twp';
    if (state.novelKind === 'drive') {
      const vols = state.novelSiblingBooks.length ? state.novelSiblingBooks : (state.novelBook ? [state.novelBook] : []);
      if (!vols.length) { list.innerHTML = '<div class="muted" style="padding:20px 16px">目前無可切換的卷次</div>'; list.onclick = null; return; }
      list.innerHTML = vols.map((b, idx) => {
        const rawLabel = extractDriveBookMeta(b).chunkLabel || (vols.length === 1 ? '整本' : b.title);
        const p = state.progress[b.id];
        const sub = p?.total > 0 ? `${p.chapter + 1}/${p.total} 章` : formatBytes(b.size);
        return `<button class="toc-item ${state.novelBook?.id === b.id ? 'active' : ''}" data-vidx="${idx}" type="button"><span>${escapeHtml(useTrad ? toTrad(rawLabel) : rawLabel)}</span><span class="toc-item-sub">${escapeHtml(sub)}</span></button>`;
      }).join('');
      list.onclick = (e) => {
        const btn = e.target.closest('.toc-item');
        if (!btn) return;
        const target = vols[Number(btn.dataset.vidx)];
        show('novel-vol-drawer', false);
        if (target && state.novelBook?.id !== target.id) { flushPendingProgress(); openDriveNovel(target); }
      };
      return;
    }
    const ordered = state.novelChapters.slice().reverse(), total = state.novelChapters.length;
    const rawGroups = groupChaptersByVolume(ordered);
    if (!rawGroups.length) {
      list.innerHTML = '<div class="muted" style="padding:18px 16px;line-height:1.6">此線上作品為連續章節（無分卷標記），請使用底部「📑 目錄」切換章節。<div style="margin-top:12px"><button id="vol-fallback-toc" class="btn-secondary" style="width:100%" type="button">開啟章節目錄</button></div></div>';
      list.onclick = (e) => { if (e.target.closest('#vol-fallback-toc')) { show('novel-vol-drawer', false); show('novel-toc-drawer', true); } };
      return;
    }
    const groups = rawGroups.map((g) => ({
      label: g.label, count: g.count, firstOrigIdx: total - 1 - g.posList[0],
      containsCurrent: g.posList.some((pos) => total - 1 - pos === state.novelChapterIdx),
    }));
    list.innerHTML = groups.map((g, gi) => `<button class="toc-item ${g.containsCurrent ? 'active' : ''}" data-gidx="${gi}" type="button"><span>${escapeHtml(useTrad ? toTrad(g.label) : g.label)}</span><span class="toc-item-sub">${g.count} 章</span></button>`).join('');
    list.onclick = (e) => {
      const btn = e.target.closest('.toc-item'), g = btn && groups[Number(btn.dataset.gidx)];
      show('novel-vol-drawer', false);
      if (g) openNovelChapterAt(g.firstOrigIdx);
    };
  }
  function updateNovelTOCActive(idx) {
    activeTocItem?.classList.remove('active');
    activeTocItem = $('novel-toc-list').children[idx];
    activeTocItem?.classList.add('active');
  }
  function renderNovelTOC() {
    const list = $('novel-toc-list'), useTrad = state.novelPrefs.opencc === 'twp';
    list.innerHTML = state.novelChapters.map((ch) => `<button class="toc-item ${ch.index === state.novelChapterIdx ? 'active' : ''}" data-idx="${ch.index}" type="button">${escapeHtml(useTrad ? toTrad(ch.title) : ch.title)}</button>`).join('');
    activeTocItem = list.querySelector('.active');
    list.onclick = (e) => { const btn = e.target.closest('.toc-item'); if (btn) { show('novel-toc-drawer', false); openNovelChapterAt(Number(btn.dataset.idx)); } };
  }
  async function loadNovelChapter(idx, restoreScrollPct = 0) {
    const request = beginLoad('chapter');
    novelChapterSwitching = true;
    novelSliderDragging = false;
    novelPull?.reset();
    clearTimeout(manualScrollTimer);
    novelSentenceState.manualScrollUntil = 0;
    idx = Math.max(0, Math.min(idx, state.novelChapters.length - 1));
    state.novelChapterIdx = idx; state.novelRestoring = true;
    const chObj = state.novelChapters[idx], reqURL = novelChapterRequestURL(idx);
    let html = reqURL ? novelMemCache.get(reqURL) || '' : '';
    if (!html) $('novel-content').innerHTML = '<div class="manga-loading">讀取章節與正文插圖中...</div>';
    updateNovelTOCActive(idx); updateNovelNavButtons();
    try {
      if (state.novelKind === 'online' && state.novelOnlineCtx) {
        const rawT = `${state.novelOnlineCtx.item.name} · ${chObj.title}`;
        state.novelRawTitle = rawT; $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(rawT) : rawT;
      }
      if (!html) {
        const res = await api(reqURL, { signal: request.signal });
        if (request.stale()) return;
        html = state.novelKind === 'online' ? composeOnlineChapterHTML(chObj.title, res.html || '') : (res.html || '');
        putNovelMemCache(reqURL, html);
      }
      state.novelRawHtml = html;
      await renderNovelContentWithOpenCC();
      if (request.stale()) return;
      const targetPct = Math.min(1, Math.max(0, Number(restoreScrollPct) || 0));
      applyNovelScrollPct(targetPct);
      restoreTimers.add(setTimeout(() => { applyNovelScrollPct(targetPct); state.novelRestoring = false; }, 120));
      if (targetPct > 0.02) restoreTimers.add(setTimeout(() => { if (state.novelChapterIdx === idx && Math.abs(readNovelScrollPct() - targetPct) > 0.05) applyNovelScrollPct(targetPct); }, 450));
      updateNovelNavButtons(); saveCurrentNovelProgress(idx, targetPct);
      preloadNextNovelInMemory(); autoPrefetchNextChapters('novel');
    } catch (e) {
      if (request.stale()) return;
      state.novelRestoring = false;
      if (state.novelKind === 'online' && state.novelOnlineCtx) {
        const ctx = state.novelOnlineCtx;
        $('novel-content').innerHTML = renderVerifyActionCard(ctx.source, e.message, chObj ? chObj.url : ctx.source.baseUrl, ctx.item?.name || '');
        bindVerifyCardHandlers($('novel-content'), ctx.source, ctx.item?.name || '');
      } else $('novel-content').innerHTML = `<div class="manga-loading error-text">章節載入失敗：${escapeHtml(e.message)}</div>`;
    } finally {
      if (!request.stale()) {
        novelChapterSwitching = false;
        updateNovelBottomNextBar();
      }
    }
  }
  function saveCurrentNovelProgress(chapterIdx, scrollPct) {
    const bid = currentNovelBookId();
    if (!bid) return;
    const pct = Number(Math.min(1, Math.max(0, Number(scrollPct) || 0)).toFixed(3));
    scheduleSaveProgress({ bookId: bid, chapter: chapterIdx, total: state.novelChapters.length, scrollPct: pct, chapterPositions: { [String(chapterIdx)]: pct } });
  }
  const normalizeHeadingText = (s) => String(s || '').replace(/^\s*\d+\s*[|｜]\s*/, '').replace(/[\s|｜:：\-－—_·•「」『』【】()（）\[\].,，。、!！?？]+/g, '').toLowerCase();
  const stripVolumeFromTitle = (s) => String(s || '').replace(/^\s*\d+\s*[|｜]\s*/, '').replace(VOL_PREFIX_RE, '').trim();
  const decodeBasicEntities = (s) => String(s || '').replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;|&#x27;|&apos;/gi, "'").replace(/&nbsp;/gi, ' ');
  function isDuplicateHeading(a, b) {
    const ka = normalizeHeadingText(a), kb = normalizeHeadingText(b);
    if (!ka || !kb) return false;
    if (ka === kb) return true;
    const sa = normalizeHeadingText(stripVolumeFromTitle(a)), sb = normalizeHeadingText(stripVolumeFromTitle(b));
    if (sa && sb && sa === sb && Math.min(sa.length, sb.length) >= 2) return true;
    if (sa && kb && (kb === sa || kb.endsWith(sa) || sa.endsWith(kb)) && Math.min(sa.length, kb.length) >= 2) return true;
    return Boolean(sb && ka && (ka === sb || ka.endsWith(sb) || sb.endsWith(ka)) && Math.min(sb.length, ka.length) >= 2);
  }
  function composeOnlineChapterHTML(title, rawHtml) {
    const body = String(rawHtml || '');
    const m = /^\s*(?:<(?:article|section|div|header)\b[^>]*>\s*)*<h[1-6]\b[^>]*>([\s\S]*?)<\/h[1-6]>/i.exec(body);
    if (m && isDuplicateHeading(decodeBasicEntities(m[1].replace(/<[^>]+>/g, '')).trim(), title)) return body;
    return `<h2>${escapeHtml(title)}</h2>` + body;
  }
  function dedupeLeadingChapterHeadings(rootEl) {
    const blocks = [];
    const walk = (node) => {
      for (const child of Array.from(node.children || [])) {
        if (blocks.length >= 4) return;
        const tag = (child.tagName || '').toUpperCase();
        if (['ARTICLE', 'SECTION', 'DIV', 'HEADER'].includes(tag) && child.children?.length) walk(child);
        else if ((child.textContent || '').trim() || child.querySelector?.('img, svg')) blocks.push(child);
      }
    };
    walk(rootEl);
    if (blocks.length < 2 || !/^H[1-6]$/.test((blocks[0].tagName || '').toUpperCase())) return;
    const firstText = (blocks[0].textContent || '').trim();
    if (!firstText) return;
    for (let i = 1; i < Math.min(blocks.length, 3); i++) {
      const cand = blocks[i], cTag = (cand.tagName || '').toUpperCase(), cText = (cand.textContent || '').trim();
      if (cand.querySelector?.('img, svg')) break;
      if (!cText) continue;
      if ((/^H[1-6]$/.test(cTag) || ((cTag === 'P' || cTag === 'DIV') && cText.length <= 100)) && isDuplicateHeading(cText, firstText)) cand.remove();
      else break;
    }
  }
  function sanitizeReaderHtml(rawHtml) {
    const doc = new DOMParser().parseFromString(rawHtml || '', 'text/html');
    const allowed = new Set('p div span br hr h1 h2 h3 h4 h5 h6 img figure figcaption blockquote em strong b i u s sub sup ruby rt rp ul ol li table thead tbody tfoot tr th td a pre code section article'.split(' '));
    doc.querySelectorAll('script,style,iframe,object,embed,form,input,button,svg,math,link,meta,template,noscript').forEach((el) => el.remove());
    for (const el of doc.body.querySelectorAll('*')) {
      const tag = el.localName;
      if (!allowed.has(tag) || el.namespaceURI !== 'http://www.w3.org/1999/xhtml') { el.replaceWith(...el.childNodes); continue; }
      for (const attr of [...el.attributes]) {
        const name = attr.name;
        if (tag === 'img' && ['alt', 'loading', 'decoding'].includes(name)) continue;
        if ((tag === 'img' && name === 'src') || (tag === 'a' && name === 'href')) {
          const url = safeHttpUrl(attr.value);
          if (url) { el.setAttribute(name, url); if (tag === 'a') { el.setAttribute('target', '_blank'); el.setAttribute('rel', 'noopener noreferrer'); } continue; }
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
      } catch (e) { if (render.stale()) return; toast('OpenCC 簡轉繁載入失敗：' + e.message); }
    }
    if (state.novelAudioMode && state.novelAudiobook) wrapNovelSentencesForAudio(contentEl);
    contentEl.querySelectorAll('img').forEach((img) => { if (!img.loading) img.loading = 'eager'; img.onclick = (ev) => { ev.stopPropagation(); openLightbox(img.src); }; });
    $('novel-content').replaceChildren(contentEl);
    syncNovelAudioSentenceHighlight();
  }
  function applyNovelPrefs() {
    state.novelPrefs = novelPreferences(state.novelPrefs);
    const p = state.novelPrefs;
    if (!p.opencc) p.opencc = 'off';
    const reader = $('novel-reader'), content = $('novel-content');
    reader.style.setProperty('--nr-mx', p.marginX + 'px');
    reader.style.setProperty('--nr-pgap', p.paraGap.toFixed(1) + 'em');
    reader.style.setProperty('--nr-indent', p.indent ? '2em' : '0');
    $('novel-mx').value = p.marginX;
    $('novel-gap').value = p.paraGap;
    $('novel-mx-val').textContent = p.marginX + 'px';
    $('novel-gap-val').textContent = p.paraGap.toFixed(1) + 'em';
    document.querySelectorAll('[data-indent]').forEach(b => {
      const active = b.dataset.indent === String(p.indent);
      b.classList.toggle('active', active);
      b.setAttribute('aria-pressed', String(active));
    });
    updateReaderToggle('novel-tap-seek', '點句跳轉', p.audioTapSeek);
    updateNovelBottomNextBar();
    reader.classList.remove('novel-theme-dark', 'novel-theme-sepia', 'novel-theme-light', 'novel-theme-green');
    reader.classList.add('novel-theme-' + (p.theme || 'dark'));
    content.style.setProperty('--nr-size', (p.size || 18) + 'px');
    content.style.setProperty('--nr-lh', String(p.lh || 1.9));
    content.classList.toggle('font-serif', p.font === 'serif');
    $('novel-scroll').classList.toggle('vertical-mode', p.writing === 'vertical');
    $('font-size-val').textContent = (p.size || 18) + 'px';
    $('line-height-val').textContent = String(p.lh || 1.9);
    $('line-height-slider').value = String(p.lh || 1.9);
    document.querySelectorAll('.theme-dot').forEach((el) => el.classList.toggle('active', el.dataset.theme === p.theme));
    [['[data-font]', 'font'], ['[data-writing]', 'writing'], ['[data-opencc]', 'opencc']].forEach(([sel, key]) => {
      document.querySelectorAll(sel).forEach((el) => el.classList.toggle('active', el.dataset[key] === p[key]));
    });
    lsSet('cr_novel_prefs', JSON.stringify(p));
  }
  function updateNovelHudVisibility() {
    document.body.classList.toggle('novel-hud-open', Boolean(state.novelHudVisible));
    $('novel-hud-top').classList.toggle('hud-hidden-top', !state.novelHudVisible);
    if ($('novel-hud-bottom')) $('novel-hud-bottom').classList.toggle('hud-hidden-bottom', !state.novelHudVisible);
  }
  function openLightbox(src) { if (src && (safeHttpUrl(src) || src.startsWith('blob:'))) { $('lightbox-img').src = src; show('lightbox', true); } }

  function trimChapterPositions(positions, currentChapter) {
    const key = String(currentChapter);
    return Object.hasOwn(positions || {}, key) ? { [key]: positions[key] } : {};
  }

  function scheduleSaveProgress(p) {
    const prev = state.progress[p.bookId] || {};
    const changedBookOrCh = !prev.updatedAt || prev.chapter !== p.chapter || prev.total !== p.total;
    const full = { ...p, updatedAt: new Date().toISOString() };
    full.chapterPositions = trimChapterPositions(full.chapterPositions, full.chapter);
    state.progress[p.bookId] = full;
    if (changedBookOrCh) mergedMemo = null;
    saveLocalProgressMirror(false);
    pendingProgressPayload.set(p.bookId, full);
    clearTimeout(progressSaveTimer);
    progressSaveTimer = setTimeout(() => flushPendingProgress(), 350);
  }
  function flushPendingProgress(useBeacon = false) {
    clearTimeout(progressSaveTimer);
    const hadPending = pendingProgressPayload.size > 0;
    if (hadPending || localMirrorDirty) mergedMemo = null;
    saveLocalProgressMirror(true);
    for (const payload of pendingProgressPayload.values()) sendProgress(payload, useBeacon);
    pendingProgressPayload.clear();
  }
  function sendProgress(payload, useBeacon, keepalive = true) {
    const body = JSON.stringify({ ...payload, chapterPositions: trimChapterPositions(payload.chapterPositions, payload.chapter) });
    const size = body.length <= 20000 ? 0 : encoder.encode(body).length;
    if (size > 65536) {
      console.warn('[progress] sync failed: payload exceeds 64 KiB');
      return;
    }
    if (useBeacon && navigator.sendBeacon) {
      try { if (navigator.sendBeacon('/api/progress', new Blob([body], { type: 'application/json' }))) return; } catch {}
    }
    fetch('/api/progress', { method: 'POST', headers: { 'Content-Type': 'application/json', ...CSRF_HEADER }, body, keepalive })
      .then(res => {
        if (!res.ok) console.warn('[progress] sync failed:', res.status);
        if (res.status === 401) handleUnauthorized();
      })
      .catch(err => console.warn('[progress] sync failed:', err));
  }

  // --- Drive Scan, Cloud Archive, PC Queue & Source Prefs Modals ---
  let driveScanPending = false;
  async function doDriveScan() {
    if (driveScanPending) return;
    driveScanPending = true;
    $('btn-drive-scan')?.classList.add('spinning');
    try {
      const res = await api('/api/scan?async=1', { method: 'POST' });
      const targetSeq = Number(res?.scanSeq || 0);
      const deadline = Date.now() + 180000;
      toast('正在背景掃描書庫…');
      let waitMs = 400;
      do {
        await new Promise(resolve => setTimeout(resolve, Math.min(waitMs, deadline - Date.now())));
        waitMs = Math.min(2000, waitMs + 400);
        const remaining = deadline - Date.now();
        if (remaining <= 0) return toast('掃描等待逾時，請稍後重新整理書庫');
        state.stats = await api('/api/stats', { timeoutMs: Math.min(30000, remaining) });
      } while (state.stats.scanning || state.stats.scanPending ||
        (targetSeq > 0 && state.stats.completedScanSeq !== undefined && !(Number(state.stats.completedScanSeq) >= targetSeq)));
      const error = state.stats.lastError;
      await refreshBooks(true);
      renderActiveTab();
      toast(error ? '掃描發生錯誤：' + error : '掃描完成，共 ' + state.books.length + ' 本');
    } catch (e) { toast('掃描或刷新失敗：' + e.message); }
    finally {
      driveScanPending = false;
      $('btn-drive-scan')?.classList.remove('spinning');
    }
  }
  async function openArchiveModal(src, item, author, rawChapters) {
    const isManga = src.itemType === 0, uploadReady = Boolean(state.stats?.driveUploadReady);
    const ordered = rawChapters.slice().reverse(), total = ordered.length;
    let selectedFormat = isManga ? 'cbz' : 'epub', hist = { archivedUrls: {} }, pcStatus = { workerOnline: false };
    try {
      const q = new URLSearchParams({ sourceId: String(src.id), bookLink: item.link || '', bookName: item.name || '' });
      const [hRes, pcRes] = await Promise.allSettled([api('/api/archive/history?' + q), api('/api/pc-queue/list')]);
      if (hRes.status === 'fulfilled' && hRes.value) hist = hRes.value;
      if (pcRes.status === 'fulfilled' && pcRes.value) pcStatus = pcRes.value;
    } catch {}
    const archivedUrls = hist.archivedUrls || {}, archivedCount = ordered.filter((c) => archivedUrls[c.url]).length, newCount = total - archivedCount;
    const defaultStart = Math.min(total, archivedCount + 1), defaultEnd = Math.min(total, defaultStart + (isManga ? 19 : 39));
    const detectedVolumes = isManga ? [] : groupChaptersByVolume(ordered);

    const submitArchive = async (endpoint, extraOpts, okMsg) => {
      try {
        const res = await postJson(endpoint, {
          sourceId: src.id, itemType: src.itemType, format: selectedFormat, bookName: item.name, bookLink: item.link,
          coverUrl: item.imageUrl || '', author: author || '',
          chapters: ordered.map((c, idx) => ({ index: idx + 1, name: c.name, url: c.url })), ...extraOpts,
        });
        closeModal();
        toast(typeof okMsg === 'function' ? okMsg(res) : okMsg);
        pollDetailArchiveJob(item.name, false, true);
      } catch (err) { toast('操作失敗：' + err.message); }
    };
    const renderBody = () => {
      const presets = isManga ? [{ label: '前 5 話打包 CBZ（快速）', limit: 5 }, { label: '前 20 話打包 CBZ', limit: 20 }]
        : [{ label: '從第 1 章抓取前 20 章（較快）', limit: 20 }, { label: '從第 1 章抓取最多 80 章', limit: 80 }];
      const folderPreview = isManga ? `漫畫/${src.name}/${item.name}/`
        : selectedFormat === 'epub' ? (detectedVolumes.length > 1 ? `輕小說-EPUB/${src.name}/${item.name}/${item.name}_第01卷.epub …（共 ${detectedVolumes.length} 卷，一集一集分）` : `輕小說-EPUB/${src.name}/${item.name}/${item.name}.epub`)
        : selectedFormat === 'md-single' ? (detectedVolumes.length > 1 ? `輕小說-MD/${src.name}/${item.name}/${item.name}_第01卷.md …（共 ${detectedVolumes.length} 卷）` : `輕小說-MD/${src.name}/${item.name}/${item.name}.md`)
        : `輕小說-MD/${src.name}/${item.name}/001_章名.md + images/`;
      $('modal-title').textContent = `☁️ 爬進雲端 · ${item.name}`;
      $('modal-body').innerHTML = `
        ${!isManga ? `<div style="margin-bottom:12px"><div class="muted" style="margin-bottom:6px">選擇雲端儲存格式（EPUB 與 MD 自動分開資料夾存放）：</div><div class="cat-check-grid">${[['epub', '📕 EPUB 單檔（含插圖）'], ['md-single', '📝 MD 整本單檔'], ['md-chapters', '🗂️ MD 分章＋插圖夾']].map(([f, lbl]) => `<button class="cat-toggle fmt-btn ${selectedFormat === f ? 'selected' : ''}" data-fmt="${f}" type="button">${lbl}</button>`).join('')}</div></div>` : ''}
        <div class="setup-card" style="padding:10px 14px;margin-bottom:12px;font-size:0.82rem"><div style="margin-bottom:4px">📂 儲存路徑：<code>${escapeHtml(folderPreview)}</code></div><div style="margin-bottom:4px">📊 增量紀錄：已歸檔 <strong>${archivedCount}</strong> / ${total} 章（未歸檔 <strong>${newCount}</strong> 章）</div><div class="muted" style="font-size:0.78rem">${uploadReady ? '✅ Google Drive 自動上傳橋接已就緒（傳完自動清理暫存）' : '💾 尚未設 GDRIVE_UPLOAD_URL：將先存入伺服器歸檔書庫立即閱讀'}</div></div>
        <div class="setup-card" style="padding:12px 14px;margin-bottom:12px;border-color:rgba(52,211,153,0.4)"><div style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-bottom:6px"><strong style="font-size:0.9rem">🖥️ 派給家裡電腦高速下載（推薦）</strong><span class="status-tag ${pcStatus.workerOnline ? 'ok' : 'warn'}">${pcStatus.workerOnline ? '🟢 電腦待命中' : '⚪ 電腦未連線'}</span></div><div class="muted" style="font-size:0.78rem;margin-bottom:10px">使用家裡電腦台灣 IP 抓取，不怕美國機房限流，抓完自動整理進 Google Drive 並同步到手機。</div><div class="btn-row-grid" style="margin-top:0"><button id="btn-pc-all" class="btn-emerald" type="button">🖥️ 電腦整本全抓 (${total} 章)</button><button id="btn-pc-range" class="btn-secondary btn-compact" type="button">🎯 電腦抓下方自訂範圍</button></div></div>
        ${newCount > 0 && archivedCount > 0 ? `<button id="btn-arch-incremental" class="btn-emerald" style="width:100%;margin-bottom:12px" type="button">⚡ 伺服器補抓最新未歸檔章節（剩餘 ${newCount} 章，單次上限 ${isManga ? 20 : 80}）</button>` : ''}
        <div class="setup-card" style="padding:12px 14px;margin-bottom:12px">
          <div style="font-weight:700;font-size:0.88rem">🎯 自訂章節範圍（1 ~ ${total}）</div>
          ${detectedVolumes.length > 1 ? `<div style="margin-top:8px"><div class="muted" style="font-size:0.78rem;margin-bottom:5px">📚 快速選單卷（已偵測 ${detectedVolumes.length} 卷，整本全抓會自動一集一集分卷）：</div><select id="arch-vol-select" class="pref-select" style="font-size:0.84rem;padding:7px 10px"><option value="">— 點此選取指定單卷自動帶入章節範圍 —</option>${detectedVolumes.map((v) => `<option value="${v.start}-${v.end}">${escapeHtml(v.label)}（第 ${v.start} ~ ${v.end} 章，共 ${v.count} 章）</option>`).join('')}</select></div>` : ''}
          <div class="range-row"><span>第</span><input id="arch-start-input" type="number" min="1" max="${total}" value="${defaultStart}" /><span>到</span><input id="arch-end-input" type="number" min="1" max="${total}" value="${defaultEnd}" /><span>章</span></div>
          <label style="display:flex;align-items:center;gap:8px;margin-top:10px;font-size:0.82rem"><input id="arch-inc-check" type="checkbox" checked /><span>自動跳過已歸檔過的章節</span></label>
          <button id="btn-arch-range" class="btn-primary" style="width:100%;margin-top:10px" type="button">用伺服器抓取自訂範圍</button>
        </div>
        <div class="muted" style="margin-bottom:8px;font-size:0.82rem">或使用快速預設：</div>
        <div style="display:flex;flex-direction:column;gap:8px">${presets.map((p) => `<button class="btn-secondary arch-preset-btn" data-limit="${p.limit}" type="button">${escapeHtml(p.label)}</button>`).join('')}</div>`;
      $('modal-body').querySelectorAll('.fmt-btn').forEach((b) => { b.onclick = () => { selectedFormat = b.dataset.fmt; renderBody(); }; });
      on('arch-vol-select', 'onchange', (e) => { const p = (e.target.value || '').split('-'); if (p.length === 2) { $('arch-start-input').value = p[0]; $('arch-end-input').value = p[1]; } });
      const getRange = () => { const sVal = Math.max(1, Number($('arch-start-input').value) || 1); return { startFrom: sVal, endAt: Math.max(sVal, Math.min(total, Number($('arch-end-input').value) || total)) }; };
      const pcMsg = (r) => r.workerOnline ? '🖥️ 已派單給家裡電腦高速下載！' : '🖥️ 已加入電腦下載佇列（電腦啟動 worker 後自動接單）';
      on('btn-pc-all', 'onclick', () => submitArchive('/api/pc-queue/enqueue', { startFrom: 1, endAt: total, limit: 0 }, pcMsg));
      on('btn-pc-range', 'onclick', () => submitArchive('/api/pc-queue/enqueue', { ...getRange(), limit: 0 }, pcMsg));
      on('btn-arch-incremental', 'onclick', () => submitArchive('/api/archive/start', { incrementalOnly: true, limit: isManga ? 20 : 80 }, '已加入背景爬進雲端佇列 ☁️'));
      on('btn-arch-range', 'onclick', () => submitArchive('/api/archive/start', { ...getRange(), incrementalOnly: Boolean($('arch-inc-check').checked), limit: isManga ? 20 : 80 }, '已加入背景爬進雲端佇列 ☁️'));
      $('modal-body').querySelectorAll('.arch-preset-btn').forEach((btn) => { btn.onclick = () => submitArchive('/api/archive/start', { limit: Number(btn.dataset.limit), incrementalOnly: false }, '已加入背景爬進雲端佇列 ☁️'); });
    };
    renderBody(); openModal();
  }

  function extractArchiveJobs(payload) {
    if (!payload) return [];
    if (Array.isArray(payload)) return payload;
    for (const k of ['tasks', 'jobs', 'items', 'queue', 'list']) if (Array.isArray(payload[k])) return payload[k];
    return [];
  }
  const archiveJobKey = (job, isPC) => (isPC ? 'pc:' : 'srv:') + (job.id ? String(job.id) : [job.bookName || '', job.updatedAt || '', job.done || 0, job.total || 0].join(':'));
  function renderArchiveCard(host, kind, headLabel, job) {
    const pct = job.total > 0 ? progressPct(job.done, job.total) : 0;
    const msg = kind === 'error' ? (job.error || job.message || '') : (job.message || '');
    const sig = [kind, headLabel, job.done, job.total, pct, msg].join('|');
    if (sig === archiveLastRenderSig && host.innerHTML) return;
    archiveLastRenderSig = sig;
    host.innerHTML = kind === 'active'
      ? `<div class="archive-job-card"><div style="display:flex;justify-content:space-between;align-items:center;gap:8px"><strong style="color:var(--accent-2)">${headLabel}</strong><span class="muted-xs">${job.done || 0} / ${job.total || 0} (${pct}%)</span></div><div class="muted" style="margin-top:4px;font-size:0.8rem">${escapeHtml(msg)}</div><div class="continue-bar" style="margin-top:7px"><div style="width:${pct}%"></div></div></div>`
      : `<div class="archive-job-card"><strong style="color:var(--danger)">${headLabel}</strong><div class="muted" style="margin-top:4px;font-size:0.8rem">${escapeHtml(msg)}</div></div>`;
  }
  async function pollDetailArchiveJob(bookName, isTick = false, expectNew = false) {
    clearTimeout(archivePollTimer);
    const host = $('detail-archive-status');
    if (!host || !isVis('online-detail')) return;
    const bookKey = normTitle(bookName);
    if (expectNew) remember(archiveActiveSeenBooks, bookKey, 200);
    else if (!isTick) { archiveActiveSeenBooks.delete(bookKey); archiveLastRenderSig = ''; }
    const seq = ++archivePollSeq;
    try {
      const [archRes, pcRes] = await Promise.allSettled([api('/api/archive/jobs'), api('/api/pc-queue/list')]);
      if (seq !== archivePollSeq || !host.isConnected || !isVis('online-detail')) return;
      const matches = (t) => t && normTitle(t.bookName) === bookKey;
      const srvJob = archRes.status === 'fulfilled' ? extractArchiveJobs(archRes.value).find(matches) : null;
      const pcJob = pcRes.status === 'fulfilled' ? extractArchiveJobs(pcRes.value).find(matches) : null;
      const isPC = Boolean(pcJob && (!srvJob || new Date(pcJob.updatedAt).getTime() >= new Date(srvJob.updatedAt).getTime()));
      const job = isPC ? pcJob : srvJob;
      if (!job) { if (host.innerHTML) host.innerHTML = ''; archiveLastRenderSig = ''; return; }
      if (ARCHIVE_ACTIVE_STATUSES.has(job.status)) {
        remember(archiveActiveSeenBooks, bookKey, 200);
        renderArchiveCard(host, 'active', isPC ? (job.status === 'pending' ? '🖥️ 等待家裡電腦接單...' : '🖥️ 家裡電腦高速下載中...') : '⏳ 背景爬進雲端中...', job);
        archivePollTimer = setTimeout(() => pollDetailArchiveJob(bookName, true), 2500);
        return;
      }
      if (job.status === 'error') { renderArchiveCard(host, 'error', isPC ? '❌ 電腦下載失敗' : '❌ 歸檔失敗', job); return; }
      if (job.status === 'done') {
        if (host.innerHTML) host.innerHTML = '';
        archiveLastRenderSig = '';
        const key = archiveJobKey(job, isPC);
        if (archiveActiveSeenBooks.has(bookKey) && !archiveDoneHandledKeys.has(key)) {
          // Guard BEFORE awaiting so overlapping polls/re-renders never loop.
          remember(archiveDoneHandledKeys, key, 200);
          archiveActiveSeenBooks.delete(bookKey);
          await refreshBooks();
          if (isVis('online-detail') && state.detailData) renderOnlineDetail();
        }
      }
    } catch {}
  }

  async function openPCQueueModal() {
    $('modal-title').textContent = '🖥️ 家用電腦下載派單佇列';
    $('modal-body').innerHTML = '<div class="muted">載入中...</div>';
    openModal();
    const renderQueue = async () => {
      try {
        const data = await api('/api/pc-queue/list'), tasks = data.tasks || [];
        $('modal-body').innerHTML = `
          <div class="setup-card" style="padding:12px 14px;margin-bottom:12px">
            <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:8px"><strong>電腦 Worker 狀態</strong><span class="status-tag ${data.workerOnline ? 'ok' : 'warn'}">${data.workerOnline ? `🟢 線上待命 (${escapeHtml(data.workerName || 'PC')})` : '⚪ 離線（電腦點 start-pc-worker.bat 即接單）'}</span></div>
            <div style="font-size:0.8rem" class="muted">貼上作品網址（例如嗶哩輕小說 <code>https://tw.linovelib.com/novel/2979.html</code>），直接 POST 派給電腦抓進雲端：</div>
            <input id="pc-quick-url" type="url" placeholder="貼上小說或漫畫作品網址..." style="margin-top:8px" />
            <div class="btn-row-grid"><select id="pc-quick-fmt" class="pref-select"><option value="epub">📕 EPUB 單檔（含插圖）</option><option value="md-chapters">🗂️ MD 分章＋插圖夾</option><option value="md-single">📝 MD 整本單檔</option><option value="cbz">📖 漫畫 CBZ</option></select><button id="btn-pc-quick-send" class="btn-emerald" type="button">📤 派單給電腦</button></div>
          </div>
          <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:8px"><span class="muted-xs">最近派單紀錄 (${tasks.length})</span><button id="btn-pc-refresh" class="pill-btn" type="button">↻ 重新整理</button></div>
          ${!tasks.length ? '<div class="muted">目前沒有派單任務。</div>' : tasks.map((t) => `<div class="archive-job-card"><div style="display:flex;justify-content:space-between;align-items:center;gap:8px"><strong>${escapeHtml(t.bookName || t.bookLink)}</strong><button class="pill-btn pc-del-btn" data-id="${escapeAttr(t.id)}" type="button">✕</button></div><div class="muted-xs" style="margin-top:3px">${escapeHtml(t.format)} · ${escapeHtml(t.status)} · ${t.done}/${t.total} (${progressPct(t.done, t.total)}%)</div><div class="muted" style="font-size:0.78rem;margin-top:4px">${escapeHtml(t.error || t.message || '')}</div></div>`).join('')}`;
        on('btn-pc-refresh', 'onclick', renderQueue);
        on('btn-pc-quick-send', 'onclick', async () => {
          const u = $('pc-quick-url').value.trim();
          if (!u) { toast('請先貼上作品網址'); return; }
          try { await postJson('/api/pc-queue/enqueue', { url: u, format: $('pc-quick-fmt').value }); toast('已派單給家裡電腦 🖥️'); renderQueue(); }
          catch (e) { toast('派單失敗：' + e.message); }
        });
        $('modal-body').querySelectorAll('.pc-del-btn').forEach((btn) => { btn.onclick = async () => { await api('/api/pc-queue/delete?id=' + encodeURIComponent(btn.dataset.id), { method: 'DELETE' }); renderQueue(); }; });
      } catch (e) { $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`; }
    };
    renderQueue();
  }
  async function openArchiveJobsModal() {
    $('modal-title').textContent = '☁️ 雲端歸檔任務紀錄';
    $('modal-body').innerHTML = '<div class="muted">載入中...</div>';
    openModal();
    try {
      const jobs = (await api('/api/archive/jobs')).jobs || [];
      $('modal-body').innerHTML = !jobs.length
        ? '<div class="muted">目前還沒有歸檔任務。在任意線上作品詳情頁點「☁️ 爬進雲端」即可開始。</div>'
        : jobs.map((j) => `<div class="archive-job-card"><div style="display:flex;justify-content:space-between"><strong>${escapeHtml(j.bookName)}</strong><span class="muted-xs">${escapeHtml(j.status)} · ${j.done}/${j.total} (${progressPct(j.done, j.total)}%)</span></div><div class="muted" style="font-size:0.8rem;margin-top:4px">${escapeHtml(j.error || j.message || '')}</div></div>`).join('');
    } catch (e) { $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`; }
  }
  async function openSourcePrefsModal(src) {
    const openedFromDetail = isVis('online-detail') && state.detailSource?.id === src.id && Boolean(state.detailItem);
    const openedFromBrowse = state.sourceSubView === 'online' && state.activeSource?.id === src.id && !isVis('online-detail') && !isVis('novel-reader') && !isVis('manga-reader');
    $('modal-title').textContent = `⚙ ${src.name} — 設定 & Cookie`;
    $('modal-body').innerHTML = '<div class="muted">載入設定中...</div>';
    openModal();
    try {
      const data = await api(`/api/sources/${src.id}/prefs`);
      const saved = data.saved || {}, defs = data.definitions || [], safeBase = safeHttpUrl(src.baseUrl);
      let html = `
        <div class="verify-card" style="margin-top:0"><div style="font-weight:700;margin-bottom:4px">🌐 瀏覽器手動驗證 / 登入</div><div class="muted" style="font-size:0.8rem">點下方按鈕直接用瀏覽器開啟 <code>${escapeHtml(src.baseUrl || '')}</code> 完成登入或驗證後，把 Cookie 貼到下方儲存。</div><div class="verify-actions">${safeBase ? `<a class="btn-primary btn-compact btn-link" href="${escapeAttr(safeBase)}" target="_blank" rel="noopener noreferrer">🌐 直接開啟原網站</a>` : ''}<button id="btn-fill-ua" class="btn-secondary btn-compact" type="button">📱 填入本機 UA</button></div></div>
        <div style="margin-bottom:14px"><label class="muted" style="display:block;margin-bottom:4px"><strong>自訂 Cookie（登入 / 驗證後貼上）</strong></label><textarea id="pref-cookie" class="pref-textarea" placeholder="例：session=xxx; cf_clearance=yyy">${escapeHtml(saved._cookie || '')}</textarea></div>
        <div style="margin-bottom:14px"><label class="muted" style="display:block;margin-bottom:4px">自訂 User-Agent（選填，建議與驗證瀏覽器一致）</label><input id="pref-ua" type="text" value="${escapeAttr(saved._userAgent || '')}" placeholder="留空使用預設桌面瀏覽器 UA" /></div>`;
      for (const d of defs) {
        if (!d?.key) continue;
        if (d.editTextPreference) html += `<div style="margin-bottom:12px"><label class="muted" style="display:block;margin-bottom:4px">${escapeHtml(d.editTextPreference.title || d.key)}</label><input class="plugin-pref-input" data-key="${escapeAttr(d.key)}" type="text" value="${escapeAttr(saved[d.key] ?? d.editTextPreference.value ?? '')}" /></div>`;
        else if (d.switchPreferenceCompat) html += `<label style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px"><span>${escapeHtml(d.switchPreferenceCompat.title || d.key)}</span><input class="plugin-pref-switch" data-key="${escapeAttr(d.key)}" type="checkbox" ${(saved[d.key] !== undefined ? Boolean(saved[d.key]) : Boolean(d.switchPreferenceCompat.value)) ? 'checked' : ''} /></label>`;
        else if (d.listPreference && Array.isArray(d.listPreference.entries)) {
          const curVal = saved[d.key] ?? d.listPreference.entryValues?.[d.listPreference.valueIndex || 0] ?? '';
          html += `<div style="margin-bottom:12px"><label class="muted" style="display:block;margin-bottom:4px">${escapeHtml(d.listPreference.title || d.key)}</label><select class="plugin-pref-select pref-select" data-key="${escapeAttr(d.key)}">${d.listPreference.entries.map((lbl, i) => { const v = d.listPreference.entryValues?.[i] ?? lbl; return `<option value="${escapeAttr(v)}" ${String(v) === String(curVal) ? 'selected' : ''}>${escapeHtml(lbl)}</option>`; }).join('')}</select></div>`;
        }
      }
      html += `<button id="btn-save-source-prefs" class="btn-primary" style="width:100%;margin-top:8px" type="button">${(openedFromBrowse || openedFromDetail) ? '儲存設定並重新載入' : '儲存設定'}</button>`;
      $('modal-body').innerHTML = html;
      on('btn-fill-ua', 'onclick', () => { $('pref-ua').value = navigator.userAgent; toast('已填入目前瀏覽器 User-Agent'); });
      on('btn-save-source-prefs', 'onclick', async () => {
        const payload = { _cookie: $('pref-cookie').value.trim(), _userAgent: $('pref-ua').value.trim() };
        $('modal-body').querySelectorAll('.plugin-pref-input').forEach((el) => { payload[el.dataset.key] = el.value; });
        $('modal-body').querySelectorAll('.plugin-pref-switch').forEach((el) => { payload[el.dataset.key] = el.checked; });
        $('modal-body').querySelectorAll('.plugin-pref-select').forEach((el) => { payload[el.dataset.key] = el.value; });
        try {
          await postJson(`/api/sources/${src.id}/prefs`, payload);
          closeModal();
          toast('來源設定已儲存！');
          if (openedFromDetail && state.detailItem) {
            onlineDetailCache.delete(`${src.id}:${state.detailItem.link}`);
            openOnlineDetail(state.detailSource, state.detailItem);
          } else if (openedFromBrowse) loadOnlineBrowse(false);
        } catch (err) { toast('儲存失敗：' + err.message); }
      });
    } catch (e) { $('modal-body').innerHTML = `<div class="error-text">${escapeHtml(e.message)}</div>`; }
  }
  function openReposModal() {
    $('modal-title').textContent = '📦 管理 Mangayomi 腳本倉庫';
    $('modal-body').innerHTML = `<p class="muted" style="margin-top:0">每行貼一個 Mangayomi 的 <code>index.json</code> / <code>novel_index.json</code>（僅載入 JS 漫畫與輕小說插件）：</p><textarea id="repos-textarea" class="pref-textarea" style="min-height:130px">${escapeHtml((state.repos || []).join('\n'))}</textarea><button id="btn-save-repos" class="btn-primary" style="width:100%;margin-top:12px" type="button">儲存並更新來源</button>`;
    on('btn-save-repos', 'onclick', async () => {
      const repos = $('repos-textarea').value.split('\n').map((s) => s.trim()).filter(Boolean);
      toast('正在更新來源倉庫...');
      try {
        const res = await postJson('/api/sources/repos', { repos });
        state.repos = res.repos || repos; state.sources = res.sources || []; rebuildSourceIndex();
        closeModal(); renderActiveTab(); toast(`已載入 ${res.count} 個來源！`);
      } catch (e) { toast('更新失敗：' + e.message); }
    });
    openModal();
  }

  // --- Events & Scroll Lock ---
  let modalTrigger = null;
  function openModal(initial = $('modal-close')) {
    if (!isVis('modal-overlay')) modalTrigger = document.activeElement;
    show('modal-overlay', true);
    initial.focus();
  }
  function closeModal() {
    show('modal-overlay', false);
    modalTrigger?.focus?.();
    modalTrigger = null;
    maybeApplyPendingSwReload();
  }
  function handleReaderKey(e) {
    if (isVis('modal-overlay')) {
      if (e.key === 'Escape') closeModal();
      if (e.key === 'Tab') {
        const dialog = $('modal-overlay');
        const items = [...dialog.querySelectorAll('button, a[href], input, textarea, select, [tabindex]')]
          .filter(x => !x.disabled && x.tabIndex >= 0 && x.getClientRects().length);
        const i = items.indexOf(document.activeElement);
        if (i < 0 || (e.shiftKey ? i === 0 : i === items.length - 1)) {
          e.preventDefault();
          (items[e.shiftKey ? items.length - 1 : 0] || dialog).focus();
        }
      }
      return true;
    }
    if (e.key !== 'Enter' && e.key !== ' ') return false;
    const card = e.target.closest?.('.book-card');
    if (!card || e.target.closest('button,a,input,textarea,select')) return false;
    e.preventDefault();
    if (!e.repeat) card.click();
    return true;
  }

  function bindEvents() {
    document.querySelectorAll('.tabbar-btn').forEach((btn) => { btn.onclick = () => switchTab(btn.dataset.tab); });
    on('login-form', 'onsubmit', async (e) => {
      e.preventDefault(); show('login-error', false);
      const password = $('login-password').value;
      $('login-password').value = '';
      try {
        await postJson('/api/auth/login', { password });
        await unauthorizedCleanup;
        unauthorizedCleanup = null;
        show('login-view', false);
        await loadAll();
      }
      catch (err) { $('login-error').textContent = err.message; show('login-error', true); }
      finally { $('login-password').value = ''; }
    });
    const searchWithOpenCC = (query, render) => { render(); if (query.trim() && !openccConverter) ensureOpenCC().then(render).catch(() => {}); };
    const debouncedShelf = debounce(renderShelf, 120), debouncedHub = debounce(renderSourcesHub, 120), debouncedDrive = debounce(renderDriveBrowser, 120);
    on('shelf-search', 'oninput', (e) => { state.shelfSearch = e.target.value; searchWithOpenCC(state.shelfSearch, debouncedShelf); });
    on('shelf-sort', 'onchange', (e) => { state.shelfSort = e.target.value; lsSet('cr_shelf_sort', state.shelfSort); renderShelf(); });
    const bindSeg = (attr, prop, fn) => {
      document.querySelectorAll(`[data-${attr}]`).forEach((btn) => {
        btn.onclick = () => { document.querySelectorAll(`[data-${attr}]`).forEach((b) => b.classList.toggle('active', b === btn)); state[prop] = btn.dataset[attr]; fn(); };
      });
    };
    bindSeg('stype', 'shelfType', renderShelf);
    bindSeg('dtype', 'driveType', renderDriveBrowser);
    bindSeg('omode', 'onlineMode', () => loadOnlineBrowse(false));
    on('btn-check-updates', 'onclick', () => triggerUpdateCheck());
    on('btn-manage-cats', 'onclick', openCategoryManager);
    on('btn-go-sources', 'onclick', () => switchTab('sources'));
    on('btn-empty-import-legacy', 'onclick', importLegacyProfileData);
    on('backup-file-input', 'onchange', async (e) => {
      const file = e.target.files?.[0];
      if (!file) return;
      try {
        toast('正在還原備份資料...');
        const res = await api('/api/backup/restore', { timeoutMs: 65000, method: 'POST', headers: { 'Content-Type': 'application/json' }, body: await file.text() });
        await loadAll(); toast(`✅ 已成功還原 ${res.restoredFiles} 個資料檔！`);
      } catch (err) { toast('還原失敗：' + err.message); }
    });
    on('global-search-form', 'onsubmit', (e) => { e.preventDefault(); runGlobalSearch($('global-search-input')?.value || ''); });
    on('btn-global-search-clear', 'onclick', () => { state.globalSearchSeq++; if ($('global-search-input')) $('global-search-input').value = ''; show('global-search-panel', false); });
    on('source-filter-input', 'oninput', (e) => { state.sourceFilter = e.target.value; searchWithOpenCC(state.sourceFilter, debouncedHub); });
    on('btn-sources-repos', 'onclick', openReposModal);
    on('btn-sources-refresh', 'onclick', async () => {
      $('btn-sources-refresh').classList.add('spinning'); toast('正在更新腳本來源...');
      try { const res = await api('/api/sources/refresh', { timeoutMs: 55000, method: 'POST' }); state.sources = res.sources || []; rebuildSourceIndex(); renderSourcesHub(); toast(`已同步 ${res.count} 個來源！`); }
      catch (e) { toast('更新失敗：' + e.message); }
      finally { $('btn-sources-refresh').classList.remove('spinning'); }
    });
    on('btn-drive-back', 'onclick', () => { state.sourceSubView = 'hub'; renderSourcesSection(); });
    on('btn-drive-view-mode', 'onclick', () => { state.driveViewMode = state.driveViewMode === 'merged' ? 'folder' : 'merged'; lsSet('cr_drive_view', state.driveViewMode); renderDriveBrowser(); });
    on('btn-drive-scan', 'onclick', doDriveScan);
    on('btn-drive-empty-scan', 'onclick', doDriveScan);
    on('drive-search', 'oninput', (e) => { state.driveSearch = e.target.value; searchWithOpenCC(state.driveSearch, debouncedDrive); });
    on('btn-online-back', 'onclick', () => { cancelLoad('browse'); state.sourceSubView = 'hub'; state.activeSource = null; renderSourcesSection(); });
    on('btn-online-prefs', 'onclick', () => state.activeSource && openSourcePrefsModal(state.activeSource));
    on('online-search-form', 'onsubmit', (e) => {
      e.preventDefault();
      const q = $('online-search-input').value.trim();
      if (!q) return;
      state.onlineMode = 'search'; state.onlineQuery = q;
      document.querySelectorAll('[data-omode]').forEach((b) => b.classList.remove('active'));
      loadOnlineBrowse(false);
    });
    on('btn-online-more', 'onclick', () => { state.onlinePage += 1; loadOnlineBrowse(true); });
    on('btn-settings-refresh', 'onclick', async () => { $('btn-settings-refresh').classList.add('spinning'); await refreshStats(); $('btn-settings-refresh').classList.remove('spinning'); toast('已更新伺服器狀態'); });
    on('novel-home-close', 'onclick', closeNovelHome);
    on('detail-close', 'onclick', () => { clearTimeout(archivePollTimer); cancelLoad('detail'); state.offlineJobCancel = true; state.driveDetailSeries = null; show('online-detail', false); if (!maybeApplyPendingSwReload()) renderActiveTab(); });
    on('detail-fav-btn', 'onclick', () => {
      if (state.driveDetailSeries) {
        const v = state.driveDetailSeries.variants[state.driveDetailVariantIdx] || state.driveDetailSeries.variants[0];
        const favBook = state.driveDetailFavBook || v.books[0]?.book;
        if (favBook) toggleDriveBookFavorite(favBook, state.driveDetailSeries.title);
      } else handleDetailFavClick();
    });
    on('modal-close', 'onclick', closeModal);
    on('modal-overlay', 'onclick', (e) => { if (e.target === $('modal-overlay')) closeModal(); });

    // Manga controls
    on('manga-close', 'onclick', () => {
      cancelLoad('manga'); flushPendingProgress(); revokeMangaBlobURLs();
      mangaStageImgs = []; $('manga-stage').innerHTML = ''; show('manga-reader', false);
      refreshAfterOverlayClose();
    });
    on('manga-mode-btn', 'onclick', () => {
      const order = ['webtoon', 'rtl', 'ltr'];
      state.mangaMode = order[(order.indexOf(state.mangaMode) + 1) % order.length];
      lsSet('cr_manga_mode', state.mangaMode); updateMangaModeLabel(); renderMangaStage();
      toast('閱讀模式：' + $('manga-mode-btn').textContent);
    });
    on('manga-fit-btn', 'onclick', () => { state.mangaFit = state.mangaFit === 'fit-width' ? 'fit-screen' : 'fit-width'; lsSet('cr_manga_fit', state.mangaFit); updateMangaModeLabel(); renderMangaStage(); });
    on('manga-slider', 'oninput', (e) => {
      const idx = Number(e.target.value); updateMangaPageUI(idx);
      if (state.mangaMode === 'webtoon') mangaStageImgs[idx]?.parentElement.scrollIntoView({ behavior: 'instant' });
      else showSingleMangaPage(idx);
    });
    const stage = $('manga-stage');
    on('manga-tap-scroll-btn', 'onclick', () => {
      state.mangaTapScroll = !state.mangaTapScroll;
      lsSet('cr_manga_tap_scroll', state.mangaTapScroll ? '1' : '0');
      updateMangaModeLabel();
    });
    mangaPull = attachPullToNext(stage, {
      isEnabled: () => state.mangaMode === 'webtoon' && !mangaChapterSwitching && !!state.mangaPages.length && mangaHasNeighbor(1),
      isAtEnd: () => stage.scrollHeight - stage.clientHeight - stage.scrollTop <= 24,
      getAxis: () => 'y',
      onProgress: (ratio, armed) => pullProgress($('manga-bottom-next'), ratio, armed),
      onTrigger: () => stepManga(1)
    });
    let swipe;
    stage.addEventListener('touchstart', e => {
      swipe = null;
      if (state.mangaMode === 'webtoon' || e.touches.length !== 1 || e.target.closest(readerControl)) return;
      const t = e.touches[0];
      swipe = { x: t.clientX, y: t.clientY, time: Date.now(), pages: state.mangaPages, mode: state.mangaMode };
    }, { passive: true });
    stage.addEventListener('touchcancel', () => { swipe = null; }, { passive: true });
    stage.addEventListener('touchend', e => {
      const start = swipe;
      swipe = null;
      if (!start || e.touches.length || start.pages !== state.mangaPages || start.mode !== state.mangaMode || Date.now() - start.time > 650) return;
      const t = e.changedTouches[0], dx = t.clientX - start.x, dy = t.clientY - start.y;
      if (Math.abs(dx) < 48 || Math.abs(dx) <= Math.abs(dy) * 1.4) return;
      suppressMangaClickUntil = Date.now() + 350;
      turnMangaPaged(Math.sign(dx) * (state.mangaMode === 'rtl' ? 1 : -1));
    }, { passive: true });
    on('manga-stage', 'onclick', (e) => {
      if (Date.now() < suppressMangaClickUntil || e.target.closest(readerControl)) return;
      const rect = stage.getBoundingClientRect();
      if (state.mangaMode !== 'webtoon') {
        const x = (e.clientX - rect.left) / rect.width;
        if (x < 0.3) return turnMangaPaged(state.mangaMode === 'rtl' ? 1 : -1);
        if (x > 0.7) return turnMangaPaged(state.mangaMode === 'rtl' ? -1 : 1);
      } else if (state.mangaTapScroll && (e.clientY - rect.top) / rect.height >= 0.6) {
        const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        stage.scrollBy({ top: Math.round(stage.clientHeight * 0.82), behavior: reduced ? 'instant' : 'smooth' });
        return;
      }
      state.mangaHudVisible = !state.mangaHudVisible; updateMangaHudVisibility();
    });
    let scrollTick = false;
    $('manga-stage').addEventListener('scroll', () => {
      if (state.mangaMode !== 'webtoon' || scrollTick || !mangaStageImgs.length) return;
      scrollTick = true;
      requestAnimationFrame(() => {
        scrollTick = false;
        const imgs = mangaStageImgs, mid = window.innerHeight * 0.4;
        let lo = 0, hi = imgs.length - 1, ans = hi;
        while (lo <= hi) { const m = (lo + hi) >> 1; if (imgs[m].parentElement.getBoundingClientRect().bottom > mid) { ans = m; hi = m - 1; } else lo = m + 1; }
        const idx = imgs[ans] ? Number(imgs[ans].dataset.idx) : state.mangaPageIdx;
        if (idx !== state.mangaPageIdx) { updateMangaPageUI(idx); saveCurrentMangaProgress(idx); }
      });
    }, { passive: true });

    on('manga-prev-book', 'onclick', () => stepManga(-1));
    on('manga-next-book', 'onclick', () => stepManga(1));

    // Novel controls
    on('novel-close', 'onclick', () => {
      cancelLoad('chapter'); cancelLoad('novel'); flushPendingProgress();
      novelPull.reset();
      novelChapterSwitching = false;
      novelSliderDragging = false;
      clearTimeout(manualScrollTimer);
      novelSentenceState.manualScrollUntil = 0;
      $('novel-ch-preview').hidden = true;
      if (state.novelAudioMode) { state.novelAudioMode = false; stopAndCloseAudio(); unwrapNovelSentencesForAudio($('novel-content')); syncNovelAudioButton(); }
      ['novel-reader', 'novel-settings-sheet', 'novel-toc-drawer', 'novel-vol-drawer'].forEach((id) => show(id, false));
      refreshAfterOverlayClose();
    });
    const openDrawer = (drawerId, listId, beforeFn) => {
      ['novel-settings-sheet', 'novel-toc-drawer', 'novel-vol-drawer'].forEach((id) => { if (id !== drawerId) show(id, false); });
      if (beforeFn) beforeFn();
      show(drawerId, true);
      const listEl = $(listId);
      centerItemInScrollContainer(listEl, listEl?.querySelector('.toc-item.active'));
    };
    on('novel-hud-toc', 'onclick', () => openDrawer('novel-toc-drawer', 'novel-toc-list'));
    on('novel-vol-btn', 'onclick', () => openDrawer('novel-vol-drawer', 'novel-vol-list', renderNovelVolumeDrawer));
    ['novel-vol', 'novel-toc'].forEach((k) => {
      on(`${k}-close`, 'onclick', () => show(`${k}-drawer`, false));
      const bg = $(`${k}-drawer`)?.querySelector('.drawer-backdrop');
      if (bg) bg.onclick = () => show(`${k}-drawer`, false);
    });
    on('novel-settings-btn', 'onclick', () => {
      $('novel-settings-sheet').classList.toggle('hidden');
      updateNovelAudioLocateBtn();
    });
    on('novel-mx', 'oninput', e => { state.novelPrefs.marginX = Number(e.target.value); applyNovelPrefs(); });
    on('novel-gap', 'oninput', e => { state.novelPrefs.paraGap = Number(e.target.value); applyNovelPrefs(); });
    document.querySelectorAll('[data-indent]').forEach(b => {
      b.onclick = () => { state.novelPrefs.indent = b.dataset.indent === 'true'; applyNovelPrefs(); };
    });
    on('novel-tap-seek', 'onclick', () => {
      state.novelPrefs.audioTapSeek = !state.novelPrefs.audioTapSeek;
      applyNovelPrefs();
      toast(state.novelPrefs.audioTapSeek ? '已開啟點句跳轉' : '已關閉點句跳轉');
    });
    on('novel-audio-locate', 'onclick', () => {
      novelSentenceState.manualScrollUntil = 0;
      syncNovelAudioSentenceHighlight(true);
      updateNovelAudioLocateBtn();
    });
    on('novel-scroll', 'onclick', e => {
      if (Date.now() < suppressNovelClickUntil || e.target.closest(readerControl + ', img') || novelHasSelection()) return;
      if (isVis('novel-settings-sheet')) {
        show('novel-settings-sheet', false);
        updateNovelAudioLocateBtn();
        return;
      }
      const listening = state.novelAudioMode && state.novelAudiobook;
      if (listening && state.novelPrefs.audioTapSeek) {
        const sent = novelSentenceAt(e);
        if (sent) return handleNovelSentenceClick(sent);
      }
      const rect = $('novel-scroll').getBoundingClientRect(), relY = (e.clientY - rect.top) / Math.max(1, rect.height);
      if (listening || (relY >= 0.12 && relY <= 0.88)) { state.novelHudVisible = !state.novelHudVisible; updateNovelHudVisibility(); }
    });
    let novelScrollTick = false;
    const ns = $('novel-scroll');
    if (ns) {
      bindNovelAudioLongPress(ns);
      on('novel-bottom-next', 'onclick', () => stepNovelChapter(1));
      novelPull = attachPullToNext(ns, {
        isEnabled: () => !novelChapterSwitching && !state.novelRestoring && !isVis('novel-settings-sheet') && hasNovelNeighbor(1),
        getAxis: () => state.novelPrefs.writing === 'vertical' ? 'x' : 'y',
        isAtEnd: () => state.novelPrefs.writing === 'vertical'
          ? ns.scrollWidth - ns.clientWidth + ns.scrollLeft <= 24
          : ns.scrollHeight - ns.clientHeight - ns.scrollTop <= 24,
        onProgress: (ratio, armed) => pullProgress($('novel-bottom-next'), ratio, armed),
        onTrigger: () => stepNovelChapter(1)
      });
      ns.addEventListener('wheel', markNovelManualScroll, { passive: true });
      ns.addEventListener('touchmove', markNovelManualScroll, { passive: true });
      ns.addEventListener('scroll', () => {
        if (novelSliderDragging || novelScrollTick || state.novelRestoring || !state.novelChapters.length || (!state.novelBook && !state.novelOnlineCtx)) return;
        novelScrollTick = true;
        const chapterLoad = loads.get('chapter');
        requestAnimationFrame(() => {
          novelScrollTick = false;
          updateNovelAudioLocateBtn();
          if (novelSliderDragging || !chapterLoad || chapterLoad !== loads.get('chapter') || state.novelRestoring) return;
          const pct = readNovelScrollPct();
          updateNovelHudPct(pct); saveCurrentNovelProgress(state.novelChapterIdx, pct);
        });
      }, { passive: true });
    }
    ['novel-prev-ch', 'novel-hud-prev'].forEach((id) => on(id, 'onclick', () => stepNovelChapter(-1)));
    ['novel-next-ch', 'novel-hud-next'].forEach((id) => on(id, 'onclick', () => stepNovelChapter(1)));
    const slider = $('novel-ch-slider'), preview = $('novel-ch-preview');
    slider.oninput = () => {
      if (!state.novelChapters.length) return;
      novelSliderDragging = true;
      restoreTimers.forEach(id => clearTimeout(id));
      restoreTimers.clear();
      state.novelRestoring = false;
      const pct = Number(slider.value) / 1000;
      applyNovelScrollPct(pct);
      preview.textContent = '本章進度 ' + Math.round(pct * 100) + '%';
      preview.hidden = false;
    };
    slider.onchange = () => {
      preview.hidden = true;
      novelSliderDragging = false;
      if (state.novelChapters.length) saveCurrentNovelProgress(state.novelChapterIdx, Number(slider.value) / 1000);
    };
    const finishDrag = () => { if (novelSliderDragging) slider.onchange(); };
    slider.addEventListener('blur', finishDrag);
    for (const type of ['pointerup', 'pointercancel', 'touchend', 'touchcancel']) window.addEventListener(type, finishDrag, { passive: true });
    document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') flushPendingProgress(true); });
    window.addEventListener('pagehide', () => flushPendingProgress(true));
    document.querySelectorAll('.theme-dot').forEach((b) => { b.onclick = () => { state.novelPrefs.theme = b.dataset.theme; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-font]').forEach((b) => { b.onclick = () => { state.novelPrefs.font = b.dataset.font; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-writing]').forEach((b) => { b.onclick = () => { state.novelPrefs.writing = b.dataset.writing; applyNovelPrefs(); }; });
    document.querySelectorAll('[data-opencc]').forEach((b) => {
      b.onclick = async () => {
        state.novelPrefs.opencc = b.dataset.opencc; applyNovelPrefs();
        if (!state.novelRawHtml) return;
        toast(state.novelPrefs.opencc === 'twp' ? '已開啟 OpenCC 台灣繁體轉換' : '已切回原文');
        await renderNovelContentWithOpenCC();
        if (!loads.has('chapter')) return;
        if (state.novelRawTitle) $('novel-title').textContent = state.novelPrefs.opencc === 'twp' ? toTrad(state.novelRawTitle) : state.novelRawTitle;
        renderNovelTOC(); updateNovelNavButtons();
      };
    });
    on('font-dec', 'onclick', () => { state.novelPrefs.size = Math.max(14, (state.novelPrefs.size || 18) - 1); applyNovelPrefs(); });
    on('font-inc', 'onclick', () => { state.novelPrefs.size = Math.min(28, (state.novelPrefs.size || 18) + 1); applyNovelPrefs(); });
    on('line-height-slider', 'oninput', (e) => { state.novelPrefs.lh = Number(e.target.value); applyNovelPrefs(); });

    let lastTouchEnd = 0, lastTouchX = 0, lastTouchY = 0, touchMoved = false;
    document.addEventListener('touchstart', (e) => { touchMoved = false; if (e.touches?.length === 1) { lastTouchX = e.touches[0].clientX; lastTouchY = e.touches[0].clientY; } }, { passive: true });
    document.addEventListener('touchmove', (e) => { if (e.touches?.length === 1 && (Math.abs(e.touches[0].clientX - lastTouchX) > 10 || Math.abs(e.touches[0].clientY - lastTouchY) > 10)) touchMoved = true; }, { passive: true });
    document.addEventListener('touchend', (e) => {
      if (touchMoved || e.changedTouches?.length !== 1 || e.target?.closest('button, a, input, textarea, select, label, .manga-stage')) return;
      const t = e.changedTouches[0], now = Date.now();
      if (now - lastTouchEnd <= 300 && Math.abs(t.clientX - lastTouchX) < 24 && Math.abs(t.clientY - lastTouchY) < 24) e.preventDefault();
      lastTouchEnd = now;
    }, { passive: false });
    document.addEventListener('dblclick', (e) => { if (!e.target?.closest('button, a, input, textarea, select, label')) e.preventDefault(); }, { passive: false });
    on('lightbox-close', 'onclick', () => show('lightbox', false));
    on('lightbox', 'onclick', (e) => { if (e.target === $('lightbox')) show('lightbox', false); });
    window.addEventListener('keydown', (e) => {
      if (handleReaderKey(e)) return;
      if (isVis('manga-reader') && state.mangaMode !== 'webtoon') {
        if (e.key === 'ArrowRight' && !e.repeat && e.target !== $('manga-slider')) turnMangaPaged(state.mangaMode === 'rtl' ? -1 : 1);
        if (e.key === 'ArrowLeft' && !e.repeat && e.target !== $('manga-slider')) turnMangaPaged(state.mangaMode === 'rtl' ? 1 : -1);
      }
      if (e.key === 'Escape') {
        ['lightbox', 'novel-toc-drawer', 'novel-vol-drawer', 'novel-settings-sheet'].forEach((id) => show(id, false));
        updateNovelAudioLocateBtn();
      }
    });
  }

  function syncScrollLock() {
    const lightboxOn = isVis('lightbox'), loginOn = isVis('login-view'), modalOn = isVis('modal-overlay');
    const tocOn = isVis('novel-toc-drawer'), volOn = isVis('novel-vol-drawer'), novelOn = isVis('novel-reader');
    const mangaOn = isVis('manga-reader'), detailOn = isVis('online-detail'), homeOn = isVis('novel-home');
    const visibility = [lightboxOn, loginOn, modalOn, tocOn, volOn, novelOn, mangaOn, detailOn, homeOn].join();
    if (visibility === lockVisibility) return;
    lockVisibility = visibility;
    document.body.classList.toggle('novel-reader-open', novelOn);
    const anyOverlay = lightboxOn || loginOn || modalOn || tocOn || volOn || novelOn || mangaOn || detailOn || homeOn;
    const shell = $('app-shell');
    if (anyOverlay && !bodyScrollLocked) {
      savedBodyScrollY = window.scrollY || document.documentElement.scrollTop || 0;
      bodyScrollLocked = true; document.documentElement.classList.add('scroll-locked');
      if (shell) shell.style.marginTop = savedBodyScrollY ? `-${savedBodyScrollY}px` : '';
    } else if (!anyOverlay && bodyScrollLocked) {
      bodyScrollLocked = false; document.documentElement.classList.remove('scroll-locked');
      if (shell) shell.style.marginTop = '';
      if (savedBodyScrollY > 0) window.scrollTo(0, savedBodyScrollY);
    }
    const lockEl = (id, locked) => $(id)?.classList.toggle('scroll-locked-el', Boolean(locked));
    lockEl('detail-body', detailOn && (novelOn || mangaOn || modalOn || loginOn || lightboxOn));
    lockEl('manga-stage', mangaOn && (modalOn || loginOn || lightboxOn));
    lockEl('novel-scroll', novelOn && (tocOn || volOn || modalOn || loginOn || lightboxOn));
    lockEl('novel-toc-list', tocOn && (modalOn || loginOn || lightboxOn));
    lockEl('novel-vol-list', volOn && (modalOn || loginOn || lightboxOn));
    lockEl('modal-body', modalOn && (loginOn || lightboxOn));
  }
  function installScrollLockObserver() {
    const obs = new MutationObserver(syncScrollLock);
    ['online-detail', 'novel-home', 'manga-reader', 'novel-reader', 'novel-toc-drawer', 'novel-vol-drawer', 'modal-overlay', 'lightbox', 'login-view'].forEach((id) => { const el = $(id); if (el) obs.observe(el, { attributes: true, attributeFilter: ['class'] }); });
    syncScrollLock();
  }
  function syncIosStatusClearance() {
    const shield = $('ios-status-shield');
    const isStandalone = Boolean(window.navigator.standalone || window.matchMedia?.('(display-mode: standalone)').matches);
    const isIOS = /iPhone|iPad|iPod/i.test(navigator.userAgent || '') || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
    document.documentElement.classList.toggle('ios-translucent-pwa', Boolean(isIOS && isStandalone && (shield?.getBoundingClientRect().height || 0) > 0));
  }

  installScrollLockObserver();
  syncIosStatusClearance();
  requestAnimationFrame(syncIosStatusClearance);
  window.addEventListener('resize', syncIosStatusClearance, { passive: true });
  window.addEventListener('orientationchange', syncIosStatusClearance, { passive: true });

  // ==================== Audiobook Module (v50 3-Stage Matching & Mini Player) ====================
  const audioNormText = (s) => { const raw = String(s || '').trim(); return raw ? normTitle(raw) : ''; };
  const getAudioEl = () => $('cr-audio-el');
  const isAudioActivelyPlaying = () => { const el = getAudioEl(); return Boolean(el && !el.paused && !el.ended && el.src); };
  function formatAudioTime(sec) {
    if (!Number.isFinite(sec) || sec < 0) sec = 0;
    const t = Math.floor(sec), h = Math.floor(t / 3600), m = Math.floor((t % 3600) / 60), s = t % 60;
    return (h > 0 ? `${h}:` : '') + `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  }
  const getAudioBookCoverUrl = (bookId) => `/api/books/${encodeURIComponent(bookId)}/cover?m=${encodeURIComponent(bookById.get(bookId)?.modifiedTime || '')}`;
  const audioLocalProgressKey = (bookId) => AUDIO_LOCAL_PROG_PREFIX + (state?.userId ? state.userId + '_' : '') + bookId;
  const readLocalAudioProgress = (bookId) => parseJsonSafe(lsGet(audioLocalProgressKey(bookId)), null);
  function writeLocalAudioProgress(bookId, prog, immediate = false) {
    state.progress[bookId] = prog;
    saveLocalProgressMirror(immediate);
    lsSet(audioLocalProgressKey(bookId), JSON.stringify(prog));
  }
  function getMergedAudioProgress(bookId) {
    const remote = state.progress?.[bookId] || null, local = readLocalAudioProgress(bookId);
    return mergeLocalAndServerProgress(remote && { [bookId]: remote }, local && { [bookId]: local })[bookId] || null;
  }
  function setAudioCoverImages(coverUrl) {
    const img = $('audio-mini-cover'), fb = $('audio-mini-cover-fb');
    if (!img || !fb) return;
    if (!coverUrl) { img.classList.add('hidden'); img.removeAttribute('src'); fb.classList.remove('hidden'); return; }
    img.onload = () => { img.classList.remove('hidden'); fb.classList.add('hidden'); };
    img.onerror = () => { img.classList.add('hidden'); fb.classList.remove('hidden'); };
    img.src = coverUrl;
  }
  function syncMiniBarVisibility() {
    const shouldShow = Boolean(audioState.book);
    show('audio-mini-bar', shouldShow);
    document.body.classList.toggle('has-audio-mini', shouldShow);
  }
  function syncAudioPlayButtons() {
    const el = getAudioEl(), playing = Boolean(el && !el.paused && !el.ended);
    if ($('audio-mini-play')) $('audio-mini-play').textContent = playing ? '⏸' : '▶';
    if ('mediaSession' in navigator) try { navigator.mediaSession.playbackState = playing ? 'playing' : 'paused'; } catch {}
  }
  function syncAudioTrackUI() {
    const book = audioState.book, track = audioState.tracks[audioState.trackIdx];
    if (!book || !track) return;
    if ($('audio-mini-title')) $('audio-mini-title').textContent = book.title;
    if ($('audio-mini-track')) $('audio-mini-track').textContent = `第 ${audioState.trackIdx + 1} / ${audioState.tracks.length} 章 · ${track.title || track.name}`;
    updateMediaSessionMetadata();
  }
  function syncAudioTimeUI(curSec, durSec) {
    const cur = Number.isFinite(curSec) && curSec >= 0 ? curSec : 0, dur = Number.isFinite(durSec) && durSec > 0 ? durSec : 0;
    if ($('audio-mini-time')) $('audio-mini-time').textContent = `${formatAudioTime(cur)} / ${formatAudioTime(dur)}`;
    if ($('audio-mini-progress')) $('audio-mini-progress').style.width = `${(dur > 0 ? Math.min(100, Math.max(0, (cur / dur) * 100)) : 0).toFixed(2)}%`;
  }
  async function openAudiobook(book, opts = {}) {
    if (!book?.id) return;
    if (!opts.meta) cancelLoad('sentence');
    const seq = ++audioState.loadSeq;
    if (audioState.book && audioState.book.id !== book.id) saveAudioProgressNow({ beacon: false });
    if (audioState.book?.id === book.id && audioState.tracks.length && opts.trackIndex == null) { syncAudioTrackUI(); syncMiniBarVisibility(); return; }
    let meta;
    try { meta = opts.meta || await api(`/api/books/${encodeURIComponent(book.id)}/audio/meta`); }
    catch (err) { if (seq === audioState.loadSeq) toast('無法載入有聲書資訊：' + (err?.message || err)); return; }
    if (seq !== audioState.loadSeq) return;
    const tracks = Array.isArray(meta?.tracks) ? meta.tracks : [];
    if (!tracks.length) { toast('此有聲書沒有可播放的音檔'); return; }
    audioState.book = book; audioState.meta = meta; audioState.tracks = tracks;
    setAudioCoverImages(getAudioBookCoverUrl(book.id)); syncMiniBarVisibility();
    let startIdx = 0, startSec = 0;
    if (typeof opts.trackIndex === 'number') { startIdx = Math.max(0, Math.min(tracks.length - 1, opts.trackIndex)); startSec = Math.max(0, Number(opts.startSec) || 0); }
    else {
      const prog = getMergedAudioProgress(book.id);
      if (prog) {
        state.progress[book.id] = prog;
        startIdx = Math.max(0, Math.min(tracks.length - 1, Number(prog.chapter) || 0));
        const savedSec = Math.max(0, Number(prog.audioSec) || 0), savedDur = Math.max(0, Number(prog.audioDuration) || 0);
        if (savedDur > 0 && savedDur - savedSec <= AUDIO_NEAR_END_SEC) { startIdx = startIdx + 1 < tracks.length ? startIdx + 1 : startIdx; startSec = 0; }
        else startSec = savedSec;
      }
    }
    loadAudioTrack(startIdx, { startSec, startPct: opts.startPct, autoplay: opts.autoplay !== false });
  }
  function loadTrackTiming(track, nextIdx) {
    const bookId = audioState.book.id;
    audioState.timing = null; clearNovelAudioHighlight();
    if (track.timingUrl) fetchTimingByUrl(track.timingUrl).then((data) => {
      if (audioState.book?.id === bookId && audioState.trackIdx === nextIdx && audioState.tracks[nextIdx] === track) audioState.timing = data;
    });
  }
  function loadAudioTrack(idx, { startSec = 0, startPct = null, autoplay = true } = {}) {
    const el = getAudioEl(), track = audioState.tracks[idx];
    if (!el || !track) return;
    audioState.trackLoaded = false;
    audioState.trackIdx = idx; loadTrackTiming(track, idx);
    audioState.pendingSeekSec = startSec > 0 ? startSec : null;
    audioState.pendingStartPct = startSec > 0 || startPct == null ? null : Math.max(0, Math.min(1, Number(startPct) || 0));
    syncAudioTrackUI(); syncAudioTimeUI(startSec, 0);
    if (track.mime && typeof el.canPlayType === 'function' && el.canPlayType(track.mime) === '') {
      el.pause(); el.removeAttribute('src'); el.load();
      syncAudioPlayButtons(); toast('此瀏覽器不支援此音訊格式');
      return;
    }
    el.src = track.streamUrl; el.playbackRate = audioState.rate; el.load();
    if (autoplay) el.play()?.catch?.(syncAudioPlayButtons);
    syncAudioPlayButtons();
  }
  function switchAudioTrack(nextIdx, { autoplay = true } = {}) {
    if (nextIdx < 0 || nextIdx >= audioState.tracks.length) return;
    if (audioState.trackLoaded) saveAudioProgressNow({ beacon: false });
    loadAudioTrack(nextIdx, { startSec: 0, autoplay });

  }
  function toggleAudioPlay() {
    const el = getAudioEl();
    if (!el || !audioState.book) return;
    if (el.paused || el.ended) { el.playbackRate = audioState.rate; el.play()?.catch?.(() => toast('無法開始播放，請再試一次')); }
    else el.pause();
  }
  function seekAudioBy(deltaSec) {
    const el = getAudioEl();
    if (!el || !audioState.book) return;
    const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : Infinity;
    el.currentTime = Math.max(0, Math.min(dur, (el.currentTime || 0) + deltaSec));
    syncAudioTimeUI(el.currentTime, el.duration); updateMediaSessionPosition(); saveAudioProgressNow({ beacon: false });
  }
  function updateMediaSessionMetadata() {
    if (!('mediaSession' in navigator) || typeof MediaMetadata === 'undefined') return;
    const book = audioState.book, track = audioState.tracks[audioState.trackIdx];
    if (!book || !track) return;
    try { navigator.mediaSession.metadata = new MediaMetadata({ title: track.title || track.name, artist: book.title, album: 'CloudReader 有聲書', artwork: [{ src: new URL(getAudioBookCoverUrl(book.id), window.location.origin).href, sizes: '360x512', type: 'image/jpeg' }] }); } catch {}
  }
  function updateMediaSessionPosition() {
    if (!('mediaSession' in navigator) || typeof navigator.mediaSession.setPositionState !== 'function') return;
    const el = getAudioEl();
    if (!el || !Number.isFinite(el.duration) || el.duration <= 0) return;
    try { navigator.mediaSession.setPositionState({ duration: el.duration, playbackRate: Number(el.playbackRate) || audioState.rate || 1, position: Math.max(0, Math.min(el.duration, Number(el.currentTime) || 0)) }); } catch {}
  }
  function bindMediaSessionHandlers() {
    if (!('mediaSession' in navigator)) return;
    const set = (action, fn) => { try { navigator.mediaSession.setActionHandler(action, fn); } catch {} };
    set('play', () => { const el = getAudioEl(); if (el && audioState.book) { el.playbackRate = audioState.rate; el.play()?.catch(() => {}); } });
    set('pause', () => getAudioEl()?.pause());
    set('seekbackward', (d) => seekAudioBy(-(d?.seekOffset || 15)));
    set('seekforward', (d) => seekAudioBy(d?.seekOffset || 15));
    set('previoustrack', () => { if (audioState.trackIdx > 0) switchAudioTrack(audioState.trackIdx - 1); });
    set('nexttrack', () => { if (audioState.trackIdx + 1 < audioState.tracks.length) switchAudioTrack(audioState.trackIdx + 1); });
    set('seekto', (d) => {
      const el = getAudioEl();
      if (!el || !Number.isFinite(d?.seekTime)) return;
      if (d.fastSeek && typeof el.fastSeek === 'function') el.fastSeek(d.seekTime); else el.currentTime = d.seekTime;
      syncAudioTimeUI(el.currentTime, el.duration); updateMediaSessionPosition(); saveAudioProgressNow({ beacon: false });
    });
  }

  function buildAudioProgressPayload() {
    const book = audioState.book, el = getAudioEl();
    if (!book || !el) return null;
    const total = Math.max(1, audioState.tracks.length || Number(book.pageCount) || 1);
    const chapter = audioState.trackIdx;
    const sec = Number.isFinite(el.currentTime) && el.currentTime >= 0 ? Math.round(el.currentTime * 10) / 10 : 0;
    const dur = Number.isFinite(el.duration) && el.duration > 0 ? Math.round(el.duration * 10) / 10 : 0;
    const chapterPositions = { [chapter]: Math.floor(sec) };
    return { bookId: book.id, chapter, page: 0, total, scrollPct: dur > 0 ? Math.min(1, Math.max(0, sec / dur)) : 0, audioSec: sec, audioDuration: dur, chapterPositions, updatedAt: new Date().toISOString() };
  }
  function sendAudioProgressRemote(payload, { beacon = false } = {}) {
    if (!payload) return;
    sendProgress(payload, beacon, Boolean(beacon));
  }
  function scheduleAudioProgressSave() {
    if (!audioState.trackLoaded) return;
    if (!audioState.book) return;
    const now = Date.now(), payload = buildAudioProgressPayload();
    if (!payload) return;
    state.progress[payload.bookId] = payload;
    if (now - audioState.lastLocalSaveAt >= AUDIO_LOCAL_SAVE_INTERVAL_MS) {
      audioState.lastLocalSaveAt = now;
      writeLocalAudioProgress(payload.bookId, payload, false);
    }
    if (!audioState.remoteSaveTimer) {
      audioState.remoteSaveTimer = setTimeout(() => {
        audioState.remoteSaveTimer = null;
        if (!audioState.trackLoaded) return;
        const latest = buildAudioProgressPayload();
        if (!latest) return;
        writeLocalAudioProgress(latest.bookId, latest, false);
        audioState.lastLocalSaveAt = Date.now();
        sendAudioProgressRemote(latest, { beacon: false });
      }, AUDIO_REMOTE_DEBOUNCE_MS);
    }
  }
  function saveAudioProgressNow({ beacon = false } = {}) {
    if (!audioState.trackLoaded) return;
    if (audioState.remoteSaveTimer) { clearTimeout(audioState.remoteSaveTimer); audioState.remoteSaveTimer = null; }
    const payload = buildAudioProgressPayload();
    if (!payload) return;
    mergedMemo = null;
    writeLocalAudioProgress(payload.bookId, payload, true);
    audioState.lastLocalSaveAt = Date.now();
    sendAudioProgressRemote(payload, { beacon });
  }

  // --- v50 3-Stage Audiobook Chapter Matching ---
  const audioStripFilePrefix = (v) => { const t = String(v || '').trim(); return t.replace(/^(?:(?:v|vol\.?)\s*\d+[_\s.\-、:：]+)?(?:\d{1,3}[_\s.\-、:：]+|\d+[_\-、:：]+)(?=\S)/i, '') || t; };
  const audioChapterFullNorm = (v) => audioNormText(audioStripFilePrefix(v));
  function audioParseCnNum(raw) {
    const s = String(raw || '').trim();
    if (!s) return null;
    if (/^\d+$/.test(s)) return parseInt(s, 10);
    const digits = { '零': 0, '〇': 0, '一': 1, '二': 2, '兩': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9 };
    const units = { '十': 10, '百': 100, '千': 1000 };
    if (!/[十百千]/.test(s)) { let out = 0; for (const ch of s) { if (!(ch in digits)) return null; out = out * 10 + digits[ch]; } return out; }
    let total = 0, num = 0, hasNum = false;
    for (const ch of s) {
      if (ch in digits) { num = digits[ch]; hasNum = true; }
      else if (ch in units) { total += (hasNum ? num : 1) * units[ch]; num = 0; hasNum = false; }
      else return null;
    }
    return total + (hasNum ? num : 0);
  }
  const AUDIO_SPECIAL_MAP = {
    '序章': ['序章', false], '序幕': ['序幕', false], '楔子': ['楔子', false],
    '最終章': ['終章', false], '最终章': ['終章', false], '終章': ['終章', false], '终章': ['終章', false],
    '尾聲': ['尾聲', false], '尾声': ['尾聲', false], '後記': ['後記', false], '后记': ['後記', false],
    '特典': ['特典', true], '番外': ['番外', true], '幕間': ['幕間', true], '幕间': ['幕間', true], '間章': ['間章', true], '间章': ['間章', true],
  };
  function parseAudioSpecial(nameKey, tail, hasPrefix) {
    const [stdName, repeatable] = AUDIO_SPECIAL_MAP[nameKey];
    let restTail = tail || '', num = null;
    if (repeatable) {
      const nm = restTail.match(new RegExp(`^\\s*(?:(\\d+)|(${CN_TAG_NUM_SRC})(?=$|[】\\]」』〉》)）_\\s.\\-、:：〈《「『（(]))(.*)$`));
      if (nm) { num = audioParseCnNum(nm[1] || nm[2]); restTail = nm[3] || ''; }
    }
    const bare = hasPrefix ? false : !audioNormText(restTail.replace(/^[】\]」』〉》)）_\s.\-、:：]+/, ''));
    return num !== null ? { key: `special:${stdName}:${num}`, bare, repeatable: false } : { key: `special:${stdName}`, bare, repeatable };
  }
  function audioChapterTag(v) {
    let t = audioStripFilePrefix(v);
    if (!t) return null;
    t = t.replace(/^[【\[「『〈《(（]+\s*/, '');
    const withoutVol = t.replace(new RegExp(`^(?:(?:v|vol\\.?)\\s*\\d+|第\\s*${CN_TAG_NUM_SRC}\\s*卷)[】\\]」』〉》)）_\\s.\\-、:：]+`, 'i'), '');
    if (withoutVol !== t && /^(?:第\s*[\d一二三四五六七八九十百千零〇兩两]+\s*[章節节回話话幕部篇集]|序章|序幕|楔子|最終章|最终章|終章|终章|尾聲|尾声|後記|后记|特典|番外|幕間|幕间|間章|间章|chapter|ch\.?|ep\.?|episode|prologue|epilogue|afterword)/i.test(withoutVol)) t = withoutVol;
    let m = t.match(new RegExp(`^第\\s*(${CN_TAG_NUM_SRC})\\s*([章節节回話话卷幕部篇集])[】\\]」』〉》)）_\\s.\\-、:：]*(.*)$`));
    if (m) { const num = audioParseCnNum(m[1]); if (num !== null) return { key: `num:${num}:${m[2].replace('节', '節').replace('话', '話')}`, bare: !audioNormText(m[3]), repeatable: false }; }
    m = t.match(/^(?:chapter|ch\.?|ep\.?|episode)\s*(\d+)[】\]」』〉》)）_\s.\-、:：]*(.*)$/i);
    if (m) return { key: `en:${parseInt(m[1], 10)}`, bare: !audioNormText(m[2]), repeatable: false };
    m = t.match(/^(prologue|epilogue|afterword)(?=$|[】\]」』〉》)）_\s.\-、:：])[】\]」』〉》)）_\s.\-、:：]*(.*)$/i);
    if (m) return { key: 'special:' + ({ prologue: '序章', epilogue: '終章', afterword: '後記' })[m[1].toLowerCase()], bare: !audioNormText(m[2]), repeatable: false };
    m = t.match(/^(序章|序幕|楔子|最終章|最终章|終章|终章|尾聲|尾声|後記|后记|特典|番外|幕間|幕间|間章|间章)(?:篇)?(.*)$/);
    if (m) return parseAudioSpecial(m[1], m[2], false);
    m = t.match(/^(.+?)(序章|最終章|最终章|終章|终章|後記|后记|特典|番外|幕間|幕间|間章|间章)(?:篇)?(?=$|[】\]」』〉》)）_\s.\-、:：〈《「『（(])(.*)$/);
    return m ? parseAudioSpecial(m[2], m[3], true) : null;
  }
  const audioTagsMatch = (a, b) => Boolean(a && b && a.key === b.key && !(a.repeatable && !a.bare && !b.bare));
  const audioIsNonAudioChapter = (v) => {
    const t = audioStripFilePrefix(v).replace(/^[【\[「『〈《(（\s]+|[】\]」』〉》)）\s]+$/g, '');
    return Boolean(t && /^(?:插[圖图畫画]|彩[頁页插圖图]|封[面底]|書封|书封|扉[頁页]|書名[頁页]|书名[頁页]|目[錄录次]|版[權权](?:[頁页]|資[訊讯]|信[息息]|[聲声]明)?|著作[權权]|出版(?:資[訊讯]|信[息息])|(?:製|制)作(?:資[訊讯]|信[息息])|(?:人物|角色)介[紹绍]|登[場场]人物|(?:[內内]容|作品|作者)?[簡简]介|cover|toc|table\s*of\s*contents|copyright|illustrations?|title\s*page|colophon)(?:\s*[\d一二三四五六七八九十百零〇]+)?$/i.test(t));
  };
  const audioIsExtraChapter = (v) => {
    const t = audioStripFilePrefix(v).replace(/^[【\[「『〈《(（\s]+/, '');
    return Boolean(t && /^(?:短篇|附[錄录]|小劇[場场]|小剧场|特別篇|特别篇|外[傳传]|ss(?=$|[\s_\-.:：〈《「『（(])|bonus(?=$|[\s_\-.:：])|extra(?=$|[\s_\-.:：]))/i.test(t));
  };
  const audioChapterNorm = (v) => audioNormText(String(v || '').trim().replace(/^(?:(?:(?:v|vol\.?|c|ch\.?|ep\.?)\s*\d+|\d+)[_\s.\-、:：]*){1,3}/i, '').replace(/^(?:第\s*[\d一二三四五六七八九十百千零〇兩两]+\s*[章節节回話话卷幕部篇集])\s*[_\s.\-、:：]*/, ''));
  function audioFindTitleMatch(queryTitle, items) {
    if (!Array.isArray(items) || !items.length) return -1;
    const wantedFull = audioChapterFullNorm(queryTitle);
    if (wantedFull) { const i = items.findIndex((it) => audioChapterFullNorm(it?.title) === wantedFull); if (i >= 0) return i; }
    const wantedTag = audioChapterTag(queryTitle);
    if (wantedTag) { const i = items.findIndex((it) => audioTagsMatch(wantedTag, audioChapterTag(it?.title))); if (i >= 0) return i; }
    const wantedSub = audioChapterNorm(queryTitle);
    if (wantedSub) {
      const okTag = (it) => { const tg = audioChapterTag(it?.title); return !wantedTag || !tg || wantedTag.key === tg.key; };
      const exact = items.findIndex((it) => okTag(it) && audioChapterNorm(it?.title) === wantedSub);
      if (exact >= 0) return exact;
      return items.findIndex((it) => { if (!okTag(it)) return false; const t = audioChapterNorm(it?.title); return t && Math.min(t.length, wantedSub.length) >= 2 && (t.includes(wantedSub) || wantedSub.includes(t)); });
    }
    return -1;
  }
  function findMatchingAudiobookForNovel() {
    const norm = (v) => audioNormText(String(v || '')).replace(/(有聲書|有声书|audiobook)$/i, '');
    const wanted = [state.novelBook?.title, state.novelRawTitle].map(norm).filter(Boolean);
    if (!wanted.length) return null;
    const cands = (state.books || []).filter((b) => b?.type === 'audiobook');
    return cands.find((b) => wanted.includes(norm(b.title))) || cands.find((b) => { const t = norm(b.title); return t && wanted.some((w) => t.includes(w) || w.includes(t)); }) || null;
  }
  function syncNovelAudioButton() {
    const btn = $('novel-audiobook');
    if (!btn) return;
    const matched = state.novelKind === 'drive' ? findMatchingAudiobookForNovel() : null;
    state.novelAudiobook = matched;
    if (!matched) state.novelAudioMode = false;
    show('novel-tap-seek', !!matched);
    updateNovelAudioLocateBtn();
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
    state.novelAudiobook = audioBook; state.novelAudioMode = !state.novelAudioMode; syncNovelAudioButton();
    if (state.novelAudioMode) { wrapNovelSentencesForAudio($('novel-content')); toast('🎧 有聲書模式已開啟（長按句子或開啟「點句跳轉」即可跳播）'); }
    else { stopAndCloseAudio(); unwrapNovelSentencesForAudio($('novel-content')); toast('已關閉有聲書模式'); }
  }

  // --- Novel Home & Volume Selector (v43-v45) ---
  async function openNovelHome(series) {
    if (!series?.primaryNovelBook || series.primaryNovelBook.type !== 'novel') return;
    state.novelHomeSeries = series;
    const latestNovel = series.latestNovelBook?.type === 'novel' ? series.latestNovelBook : (series.latestBook?.type === 'novel' ? series.latestBook : null);
    state.novelHomeBook = latestNovel || series.primaryNovelBook;
    state.novelHomeVolReversed = false;
    show('novel-home', true);
    if ($('novel-home-body')) $('novel-home-body').scrollTop = 0;
    await renderNovelHome();
  }
  function closeNovelHome() {
    state.novelHomeSeq++; state.novelHomeSeries = state.novelHomeBook = null;
    show('novel-home', false);
    if (!maybeApplyPendingSwReload()) renderActiveTab();
  }
  async function renderNovelHome() {
    const ser = state.novelHomeSeries, book = state.novelHomeBook, body = $('novel-home-body');
    if (!ser || !book || book.type !== 'novel' || !body) return;
    const seq = ++state.novelHomeSeq;
    let volumeEntries = Array.isArray(ser.novelVolumeEntries) ? ser.novelVolumeEntries.filter((x) => x?.book?.type === 'novel') : [];
    if (!volumeEntries.length && ser.novelBooks?.length) volumeEntries = ser.novelBooks.filter((b) => b?.type === 'novel').map((b) => ({ book: b, label: b.title || '未命名' }));
    if (!volumeEntries.length) {
      const seen = new Set();
      for (const v of ser.variants || []) for (const x of v.books || []) {
        if (!x.book || x.book.type !== 'novel' || seen.has(x.book.id)) continue;
        seen.add(x.book.id); volumeEntries.push({ book: x.book, label: x.chunkLabel || x.book.title || '未命名' });
      }
      volumeEntries.sort((a, b) => compareDriveVolumeBooks(a.book, b.book));
    }
    if (!volumeEntries.length) volumeEntries = [{ book, label: book.title || '未命名' }];
    const volLabel = volumeEntries.length > 1 ? (volumeEntries.find((x) => x.book.id === book.id)?.label || '') : '';
    const favBook = volumeEntries.map((x) => x.book).find((b) => favByKey.has(driveFavKey(b.id))) || null;
    const isFav = Boolean(favBook) || state.favorites.some((f) => f.name === ser.title);
    const prog = state.progress[book.id] || null, hasProg = Boolean(prog?.total > 0);
    if ($('novel-home-topbar-title')) $('novel-home-topbar-title').textContent = ser.title;
    const metaKey = `${book.id}:${book.modifiedTime || ''}`, cached = novelMetaMemCache.get(metaKey);
    let chapters = Array.isArray(cached?.chapters) ? cached.chapters : null;
    const chHtml = (list) => !list ? '<div class="manga-loading">載入章節目錄中...</div>' : list.map((ch, idx) => `<button class="chapter-row novel-home-ch-row ${prog?.chapter === idx ? 'last-read' : ''}" data-ch-idx="${idx}" type="button"><span>${escapeHtml(ch.title || `第 ${idx + 1} 章`)}</span><span class="chapter-date">${prog?.chapter === idx ? '上次看到' : ''}</span></button>`).join('');
    const volListOrdered = state.novelHomeVolReversed ? [...volumeEntries].reverse() : volumeEntries;
    body.innerHTML = `
      <div class="detail-hero-wrap"><div class="detail-hero"><img class="detail-cover" src="${escapeAttr(bookCoverURL(book))}" onerror="this.style.visibility='hidden'" /><div class="detail-info"><div class="detail-title">${escapeHtml(ser.title)}</div><div class="detail-author" id="novel-home-author">${hasProg ? `${volLabel ? escapeHtml(volLabel) + ' · ' : ''}讀到第 ${(prog.chapter || 0) + 1} / ${prog.total} 章` : (chapters ? `${volLabel ? escapeHtml(volLabel) + ' · ' : ''}共 ${chapters.length} 章` : '載入章節中...')}</div><div class="detail-tags"><span class="detail-tag">小說</span>${ser.hasAudiobook ? '<span class="novel-home-audio-tag">🎧 有聲書</span>' : ''}</div></div></div></div>
      <div class="detail-inner">
        <div class="detail-actions"><button id="btn-novel-home-continue" class="btn-primary" style="flex:1" type="button">${hasProg ? '▶ 繼續閱讀' : '▶ 開始閱讀'}</button><button id="btn-novel-home-fav" class="btn-secondary" type="button">${isFav ? '♥ 已收藏' : '♡ 收藏'}</button></div>
        <div id="novel-description"></div><button type="button" class="btn-secondary description-edit"></button>
        ${volumeEntries.length > 1 ? `<div class="novel-home-volume-head"><span>卷</span><button id="btn-novel-home-vol-reverse" class="btn-secondary novel-home-vol-reverse" type="button">${state.novelHomeVolReversed ? '正排' : '倒排'}</button></div><div id="novel-home-volume-list" class="novel-home-volume-list">${volListOrdered.map((x) => `<button class="novel-home-volume-btn ${x.book.id === book.id ? 'active' : ''}" data-vol-id="${escapeAttr(x.book.id)}" type="button"${x.book.id === book.id ? ' aria-current="true"' : ''} title="${escapeAttr(x.label)}">${escapeHtml(x.label)}</button>`).join('')}</div>` : ''}
        <div class="section-header"><span id="novel-home-ch-heading">章節目錄${volLabel ? `（${escapeHtml(volLabel)}${chapters ? `，共 ${chapters.length} 章` : ''}）` : (chapters ? `（共 ${chapters.length} 章）` : '')}</span></div>
        <div id="novel-home-ch-list" class="chapter-list">${chHtml(chapters)}</div>
      </div>`;
    const openFromHome = async (target, override) => {
      const openSeq = ++state.novelHomeOpenSeq;
      body.querySelectorAll('.novel-home-volume-btn, #btn-novel-home-continue, .novel-home-ch-row').forEach((b) => { b.disabled = true; });
      try { await openDriveNovel(target, override); }
      finally { if (openSeq === state.novelHomeOpenSeq) body.querySelectorAll('.novel-home-volume-btn, #btn-novel-home-continue, .novel-home-ch-row').forEach((b) => { b.disabled = false; }); }
    };
    on('novel-home-volume-list', 'onclick', (e) => {
      const btn = e.target.closest('.novel-home-volume-btn');
      if (!btn || btn.disabled) return;
      const next = volumeEntries.find((x) => x.book.id === btn.dataset.volId);
      if (next) { state.novelHomeBook = next.book; openFromHome(next.book); }
    });
    on('btn-novel-home-vol-reverse', 'onclick', () => { state.novelHomeVolReversed = !state.novelHomeVolReversed; renderNovelHome(); });
    on('btn-novel-home-continue', 'onclick', () => openFromHome(book));
    on('btn-novel-home-fav', 'onclick', async () => { await toggleDriveBookFavorite(favBook || book, ser.title); if (seq === state.novelHomeSeq) renderNovelHome(); });
    on('novel-home-ch-list', 'onclick', (e) => { const row = e.target.closest('.novel-home-ch-row'); if (row) { const idx = Number(row.dataset.chIdx); openFromHome(book, { chapterIdx: idx, scrollPct: getSavedChapterPosition(book.id, idx) }); } });
    if (!chapters) {
      try {
        const opened = await api(novelOpenRequestURL(book));
        if (seq !== state.novelHomeSeq || state.novelHomeBook?.id !== book.id) return;
        chapters = opened.chapters || [];
        putBoundedMap(novelMetaMemCache, metaKey, { description: opened.description || '', title: opened.title || book.title, chapters }, 16);
        if ($('novel-home-ch-heading')) $('novel-home-ch-heading').textContent = `章節目錄（${volLabel ? volLabel + '，' : ''}共 ${chapters.length} 章）`;
        if ($('novel-home-author') && !hasProg) $('novel-home-author').textContent = `${volLabel ? volLabel + ' · ' : ''}共 ${chapters.length} 章`;
        if ($('novel-home-ch-list')) $('novel-home-ch-list').innerHTML = chHtml(chapters);
      } catch (e) { if (seq === state.novelHomeSeq && state.novelHomeBook?.id === book.id && $('novel-home-ch-list')) $('novel-home-ch-list').innerHTML = `<div class="manga-loading">章節載入失敗：${escapeHtml(e.message)}</div>`; }
    }
    await renderDescription('novel-description', book, volumeEntries[0]?.book, () =>
      seq === state.novelHomeSeq && state.novelHomeBook?.id === book.id);
  }

  function matchChapterToTrack(chapterTitle, chapterIdx, tracks) {
    if (!Array.isArray(tracks) || !tracks.length) return -1;
    const matched = audioFindTitleMatch(chapterTitle, tracks);
    if (matched >= 0) return matched;
    if (audioIsNonAudioChapter(chapterTitle)) return -1;
    const taggedTracks = tracks.filter((t) => audioChapterTag(t?.title)).length;
    const tracksHaveTags = taggedTracks * 2 >= tracks.length;
    const idx = chapterIdx != null && chapterIdx !== '' && Number.isFinite(Number(chapterIdx)) ? Math.floor(Number(chapterIdx)) : 0;
    if (tracksHaveTags && (audioChapterTag(chapterTitle) || audioIsExtraChapter(chapterTitle) || idx < 0 || idx >= tracks.length)) return -1;
    if (!tracksHaveTags && taggedTracks > 0 && audioIsExtraChapter(chapterTitle) && (idx < 0 || idx >= tracks.length)) return -1;
    return Math.max(0, Math.min(tracks.length - 1, idx));
  }
  function resolveAudioNovelStart(override, chapters) {
    const ov = override || {};
    let chapterIdx = audioFindTitleMatch(ov.chapterTitle, chapters);
    if (chapterIdx < 0 && Array.isArray(chapters) && chapters.length && ov.chapterIdx != null && ov.chapterIdx !== '' && Number.isFinite(Number(ov.chapterIdx))) {
      chapterIdx = Math.max(0, Math.min(chapters.length - 1, Math.floor(Number(ov.chapterIdx))));
    }
    return { chapterIdx, scrollPct: ov.scrollPct != null ? Math.max(0, Math.min(1, Number(ov.scrollPct) || 0)) : null };
  }
  function showAudioLoadingMini() {
    show('audio-mini-bar', true); document.body.classList.add('has-audio-mini');
    if ($('audio-mini-track')) $('audio-mini-track').textContent = '載入有聲書中...';
  }

  // --- Sentence Tap-to-Seek & Read-Along Highlight ---
  function novelHasSelection() {
    const sel = window.getSelection?.();
    return sel && !sel.isCollapsed && String(sel.toString() || '').trim().length > 2;
  }
  function novelSentenceAt(e) {
    const selector = '.audio-sent[data-char-start]';
    const sent = e.target.closest(selector);
    if (sent) return sent;
    const content = $('novel-content');
    if (!content.contains(e.target)) return null;
    if (!content.querySelector(selector)) wrapNovelSentencesForAudio(content);
    return document.elementFromPoint(e.clientX, e.clientY)?.closest(selector);
  }
  function bindNovelAudioLongPress(scrollEl) {
    let timer, start;
    function cancel() {
      clearTimeout(timer);
      start = null;
    }
    scrollEl.addEventListener('pointerdown', e => {
      cancel();
      if (!e.isPrimary || e.button !== 0 || !state.novelAudioMode || !state.novelAudiobook ||
          e.target.closest(readerControl) || novelHasSelection() || isVis('novel-settings-sheet')) return;
      const sent = novelSentenceAt(e);
      if (!sent) return;
      start = { x: e.clientX, y: e.clientY, id: e.pointerId };
      timer = setTimeout(() => {
        if (!sent.isConnected || !state.novelAudioMode || !state.novelAudiobook || novelHasSelection() || isVis('novel-settings-sheet')) return;
        start.fired = true;
        suppressNovelClickUntil = Date.now() + 400;
        sent.classList.add('seek-feedback');
        setTimeout(() => sent.classList.remove('seek-feedback'), 350);
        handleNovelSentenceClick(sent);
      }, 520);
    });
    window.addEventListener('pointermove', e => {
      if (start && (start.id !== e.pointerId || Math.hypot(e.clientX - start.x, e.clientY - start.y) >= 10)) cancel();
    }, { passive: true });
    window.addEventListener('pointerup', e => {
      if (!start || e.pointerId !== start.id) return;
      if (start.fired) suppressNovelClickUntil = Date.now() + 400;
      cancel();
    });
    window.addEventListener('pointercancel', e => {
      if (start && e.pointerId === start.id) cancel();
    });
  }
  function updateNovelAudioLocateBtn() {
    const active = novelSentenceState.spans[novelSentenceState.activeIdx]?.el;
    let visible = false;
    if (state.novelAudioMode && state.novelAudiobook && active?.isConnected && !isVis('novel-settings-sheet')) {
      const rect = active.getBoundingClientRect(), sc = $('novel-scroll').getBoundingClientRect();
      visible = Date.now() < novelSentenceState.manualScrollUntil ||
        rect.bottom <= sc.top || rect.top >= sc.bottom || rect.right <= sc.left || rect.left >= sc.right;
    }
    show('novel-audio-locate', visible);
  }
  let manualScrollTimer;
  function markNovelManualScroll() {
    if (!state.novelAudioMode) return;
    novelSentenceState.manualScrollUntil = Date.now() + 10000;
    clearTimeout(manualScrollTimer);
    manualScrollTimer = setTimeout(updateNovelAudioLocateBtn, 10010);
  }
  function clearNovelAudioHighlight() {
    const prev = novelSentenceState.spans[novelSentenceState.activeIdx];
    if (prev) prev.el.classList.remove('audio-sent-active');
    novelSentenceState.activeIdx = -1;
    updateNovelAudioLocateBtn();
  }
  function wrapNovelSentencesForAudio(rootEl) {
    clearNovelAudioHighlight(); novelSentenceState.spans = []; novelSentenceState.totalChars = 0;
    const skip = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'SVG', 'AUDIO', 'VIDEO', 'BUTTON', 'A', 'CODE', 'PRE']);
    const nodes = [], walker = document.createTreeWalker(rootEl, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        if (!node.nodeValue?.trim()) return NodeFilter.FILTER_REJECT;
        for (let cur = node.parentElement; cur && cur !== rootEl; cur = cur.parentElement) {
          if (skip.has(cur.tagName) || cur.classList.contains('audio-sent')) return NodeFilter.FILTER_REJECT;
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
        const clean = seg.replace(/\s+/g, '');
        if (!clean.length) { frag.appendChild(document.createTextNode(seg)); continue; }
        const sp = document.createElement('span');
        sp.className = 'audio-sent'; sp.dataset.charStart = String(offset); sp.dataset.charEnd = String(offset + clean.length); sp.textContent = seg;
        frag.appendChild(sp); spans.push({ el: sp, start: offset, end: offset + clean.length, text: clean }); offset += clean.length;
      }
      node.parentNode?.replaceChild(frag, node);
    }
    novelSentenceState.spans = spans; novelSentenceState.totalChars = offset;
  }
  function timingFloor(rows, key, value) {
    let lo = 0, hi = rows.length;
    while (lo < hi) { const mid = (lo + hi) >>> 1; if (rows[mid][key] <= value) lo = mid + 1; else hi = mid; }
    return rows[Math.max(0, lo - 1)];
  }
  const timingSentenceByTime = (timing, sec) => timingFloor(timing.sentences, 'start', sec);
  const timingSentenceByChar = (timing, pos) => timingFloor(timing.sentences, 'charStart', pos);
  function timingSentenceByText(timing, text) {
    const want = String(text || '').replace(/\s+/g, '');
    if (!want) return null;
    return timing.sentences.find((x) => String(x.text || '').replace(/\s+/g, '') === want)
      || timing.sentences.find((x) => { const t = String(x.text || '').replace(/\s+/g, ''); return t && (t.startsWith(want) || want.startsWith(t)); }) || null;
  }
  function syncNovelAudioSentenceHighlight(forceScroll = false) {
    const el = getAudioEl();
    if (!state.novelAudioMode || !el || !isVis('novel-reader') || !state.novelAudiobook || audioState.book?.id !== state.novelAudiobook.id || !Number.isFinite(el.duration) || el.duration <= 0 || novelSentenceState.totalChars <= 0) {
      clearNovelAudioHighlight(); return;
    }
    const ch = state.novelChapters[state.novelChapterIdx] || null, cache = novelSentenceState;
    if (cache.chapter !== ch || cache.tracks !== audioState.tracks || cache.chapterIdx !== state.novelChapterIdx) {
      cache.chapter = ch; cache.chapterIdx = state.novelChapterIdx; cache.tracks = audioState.tracks;
      cache.matchedTrackIdx = matchChapterToTrack(ch?.title || '', cache.chapterIdx, cache.tracks);
    }
    if (cache.matchedTrackIdx < 0 || cache.matchedTrackIdx !== audioState.trackIdx) { clearNovelAudioHighlight(); return; }
    const spans = novelSentenceState.spans;
    let idx = -1;
    if (audioState.timing) {
      const ts = timingSentenceByTime(audioState.timing, el.currentTime), tTotal = Number(audioState.timing.totalChars) || 0;
      if (tTotal > 0 && Number.isFinite(ts.charStart)) {
        const target = ts.charStart + Math.max(0, novelSentenceState.totalChars - tTotal);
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
      let lo = 0, hi = spans.length - 1; idx = hi;
      while (lo <= hi) { const mid = (lo + hi) >> 1; if (spans[mid].end > charPos) { idx = mid; hi = mid - 1; } else lo = mid + 1; }
    }
    if (idx < 0 || (!forceScroll && idx === novelSentenceState.activeIdx)) return;
    if (novelSentenceState.activeIdx !== idx) { clearNovelAudioHighlight(); spans[idx].el.classList.add('audio-sent-active'); novelSentenceState.activeIdx = idx; }
    const now = Date.now(), sc = $('novel-scroll');
    if (sc && (forceScroll || (!el.paused && !el.ended && now >= novelSentenceState.manualScrollUntil && now - novelSentenceState.lastAutoScrollAt >= 900))) {
      const scRect = sc.getBoundingClientRect(), elRect = spans[idx].el.getBoundingClientRect();
      if (forceScroll || elRect.right < scRect.left || elRect.left > scRect.right || elRect.top < scRect.top + scRect.height * 0.2 || elRect.bottom > scRect.bottom - scRect.height * 0.28) {
        novelSentenceState.lastAutoScrollAt = now;
        try { spans[idx].el.scrollIntoView({ behavior: forceScroll ? 'instant' : 'smooth', block: 'center', inline: 'center' }); } catch {}
      }
    }
    updateNovelAudioLocateBtn();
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
      let tracks = audioState.tracks, meta = audioState.meta;
      if (audioState.book?.id !== audioBook.id || !tracks.length) {
        meta = await api(`/api/books/${encodeURIComponent(audioBook.id)}/audio/meta`, { signal: request.signal });
        if (request.stale()) return;
        tracks = meta?.tracks || [];
        if (!tracks.length) { toast('有聲書沒有可播放的音軌'); syncMiniBarVisibility(); return; }
      }
      const trackIndex = matchChapterToTrack(chapter?.title || '', state.novelChapterIdx, tracks);
      if (trackIndex < 0) { toast('這一章沒有有聲書'); syncAudioTrackUI(); syncMiniBarVisibility(); return; }
      const timing = tracks[trackIndex]?.timingUrl ? await fetchTimingByUrl(tracks[trackIndex].timingUrl, request.signal, audioBook) : null;
      if (request.stale()) return;
      if (timing) {
        const tTotal = Number(timing.totalChars) || 0;
        let sent = tTotal > 0 && total > 0 ? timingSentenceByChar(timing, Math.max(0, (Number(sentEl.dataset.charStart) || 0) - Math.max(0, total - tTotal))) : null;
        if (!sent) sent = timingSentenceByText(timing, sentEl.textContent) || timingSentenceByChar(timing, Number(sentEl.dataset.charStart) || 0);
        return openAudiobook(audioBook, { meta, trackIndex, startSec: sent.start, autoplay: true });
      }
      return openAudiobook(audioBook, { meta, trackIndex, startPct: pct, autoplay: true });
    } catch (err) { if (!request.stale()) { toast('開啟有聲書失敗：' + (err?.message || err)); syncMiniBarVisibility(); } }
  }
  function stopAndCloseAudio() {
    cancelLoad('sentence'); ++audioState.loadSeq; audioState.timing = null;
    if (!unauthorizedCleanup) saveAudioProgressNow({ beacon: false });
    else clearTimeout(audioState.remoteSaveTimer);
    clearNovelAudioHighlight();
    const el = getAudioEl();
    if (el) { el.pause(); el.removeAttribute('src'); el.load(); }
    audioState.trackLoaded = false;
    audioState.book = audioState.meta = audioState.pendingSeekSec = audioState.pendingStartPct = null; audioState.tracks = [];
    syncMiniBarVisibility(); syncAudioPlayButtons();
    if ('mediaSession' in navigator) try { navigator.mediaSession.playbackState = 'none'; navigator.mediaSession.metadata = null; } catch {}
  }
  async function fetchTimingByUrl(url, signal, book = audioState.book) {
    if (!url) return null;
    const target = new URL(url, location.href);
    target.searchParams.set('m', book?.modifiedTime || '');
    const key = target.href;
    if (audioTimingCache.has(key)) { const hit = audioTimingCache.get(key); putBoundedMap(audioTimingCache, key, hit, 12); return hit; }
    try {
      const data = await api(key, { signal });
      if (!Array.isArray(data?.sentences) || !data.sentences.length) return null;
      putBoundedMap(audioTimingCache, key, data, 12);
      return data;
    } catch { return null; }
  }
  function initAudioModule() {
    if (audioState.inited) return;
    audioState.inited = true;
    const el = getAudioEl();
    if (!el) return;
    const savedRate = parseFloat(lsGet(AUDIO_RATE_KEY));
    audioState.rate = [0.75, 1, 1.25, 1.5, 1.75, 2].includes(savedRate) ? savedRate : 1;
    el.playbackRate = audioState.rate;
    bindMediaSessionHandlers();
    $('novel-audiobook')?.addEventListener('click', toggleNovelAudioMode);
    $('audio-mini-play')?.addEventListener('click', toggleAudioPlay);
    $('audio-mini-rw15')?.addEventListener('click', () => seekAudioBy(-15));
    $('audio-mini-close')?.addEventListener('click', stopAndCloseAudio);
    el.addEventListener('loadedmetadata', () => {
      if (!audioState.book || !el.src || el.error || el.readyState === 0) return;
      el.playbackRate = audioState.rate;
      if (audioState.pendingSeekSec != null && Number.isFinite(el.duration) && el.duration > 0) { el.currentTime = Math.max(0, Math.min(Math.max(0, el.duration - 0.5), audioState.pendingSeekSec)); audioState.pendingSeekSec = null; }
      else if (audioState.pendingStartPct != null && Number.isFinite(el.duration) && el.duration > 0) { el.currentTime = Math.max(0, Math.min(el.duration - 0.25, audioState.pendingStartPct * el.duration)); audioState.pendingStartPct = null; }
      audioState.trackLoaded = true;
      saveAudioProgressNow({ beacon: false });
      syncAudioTimeUI(el.currentTime, el.duration); updateMediaSessionPosition();
    });
    el.addEventListener('play', () => { el.playbackRate = audioState.rate; syncAudioPlayButtons(); updateMediaSessionPosition(); });
    el.addEventListener('pause', () => { syncAudioPlayButtons(); updateMediaSessionPosition(); if (audioState.book) saveAudioProgressNow({ beacon: false }); });
    el.addEventListener('timeupdate', () => {
      if (!audioState.book) return;
      syncAudioTimeUI(el.currentTime, el.duration);
      if (!el.paused && !el.ended) { syncNovelAudioSentenceHighlight(); scheduleAudioProgressSave(); }
    });
    el.addEventListener('ended', () => {
      if (!audioState.trackLoaded || !audioState.book) return;
      saveAudioProgressNow({ beacon: false });
      if (audioState.trackIdx + 1 < audioState.tracks.length) {
        const nextIdx = audioState.trackIdx + 1;
        loadAudioTrack(nextIdx, { startSec: 0, autoplay: true });
      } else { syncAudioPlayButtons(); toast('已播放至最後一章'); }
    });
    el.addEventListener('error', () => { if (audioState.book && el.src) { audioState.trackLoaded = false; syncAudioPlayButtons(); toast([3, 4].includes(el.error?.code) ? '此瀏覽器不支援此音訊格式' : '音訊載入失敗，請檢查網路或重試'); } });
    document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden' && audioState.book) saveAudioProgressNow({ beacon: false }); });
    window.addEventListener('pagehide', () => { if (audioState.book) saveAudioProgressNow({ beacon: true }); });
  }

  initAudioModule();
  init();
})();
