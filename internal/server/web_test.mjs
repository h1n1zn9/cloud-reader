import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const read = file => readFileSync(new URL('./web/' + file, import.meta.url), 'utf8');
const app = read('app.js');
// Exercise the actual IIFE helpers without booting the reader UI.
function helpers(names, globals = {}) {
  const context = vm.createContext({ TextEncoder, encoder: new TextEncoder(), ...globals });
  for (const name of names) {
    const start = app.indexOf('function ' + name + '(');
    assert.ok(start >= 0);
    vm.runInContext(app.slice(app.slice(start - 6, start) === 'async ' ? start - 6 : start, app.indexOf('\n  }', start) + 4), context);
  }
  return context;
}

test('positions keep only the current chapter', () => {
  const { trimChapterPositions } = helpers(['trimChapterPositions']);
  const positions = Object.fromEntries(Array.from({ length: 1001 }, (_, i) => [i, i]));
  const result = trimChapterPositions(positions, 0);
  assert.equal(Object.keys(result).length, 1);
  assert.equal(result[0], 0);
  assert.equal(result[1000], undefined);
  assert.equal(result[701], undefined);
});

test('progress limits UTF-8 bytes and reports 401', async () => {
  let body, login, warning;
  const { sendProgress } = helpers(['trimChapterPositions', 'sendProgress'], {
    CSRF_HEADER: {}, console: { warn: (_, status) => warning = status },
    handleUnauthorized: () => login = 'login-view',
    fetch: async (_, options) => { body = options.body; return { ok: false, status: 401 }; },
  });
  const chapterPositions = Object.fromEntries(Array.from({ length: 300 }, (_, i) => [i, '書'.repeat(60)]));
  sendProgress({ chapter: 2, bookId: '書'.repeat(3000), chapterPositions }, false);
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(Buffer.byteLength(body) <= 60000);
  assert.equal(JSON.parse(body).chapterPositions[2], chapterPositions[2]);
  assert.equal(warning, 401);
  assert.equal(login, 'login-view');
});

test('reader removes overlay classes while preserving image alt', () => {
  const img = {
    localName: 'img', namespaceURI: 'http://www.w3.org/1999/xhtml',
    attributes: [{ name: 'class', value: 'overlay toast lightbox tabbar' }, { name: 'alt' }],
    removeAttributeNode(attr) { this.attributes.splice(this.attributes.indexOf(attr), 1); },
  };
  const body = { childNodes: [img], querySelectorAll: () => [img] };
  const { sanitizeReaderHtml } = helpers(['sanitizeReaderHtml'], {
    DOMParser: class { parseFromString() { return { body, querySelectorAll: () => [] }; } },
    document: { createDocumentFragment: () => ({ append() {} }) },
  });
  sanitizeReaderHtml('<img class="overlay" alt="">');
  assert.deepEqual(img.attributes, [{ name: 'alt' }]);
});

function worker(fetch) {
  const context = vm.createContext({ self: { addEventListener() {} }, fetch, Response, Headers });
  vm.runInContext(read('sw.js'), context);
  return context;
}
function mockCache() {
  const data = new Map();
  return {
    keys: async () => [...data.keys()], match: async key => data.get(key)?.clone(),
    put: async (key, value) => data.set(key, value), delete: async key => data.delete(key),
  };
}

test('cache evicts oldest by count and bytes and rejects oversized items', async () => {
  const { trimCacheIfNeeded, storeResponse } = worker();
  const cache = mockCache();
  for (const key of ['a', 'b', 'c']) await cache.put(key, new Response('123'));
  await trimCacheIfNeeded(cache, { maxEntries: 2, maxBytes: 10 });
  assert.deepEqual(await cache.keys(), ['b', 'c']);
  await trimCacheIfNeeded(cache, { maxEntries: 2, maxBytes: 5 });
  await storeResponse('cr-offline-v1', cache, 'd', new Response('', { headers: { 'Content-Length': '10485761' } }));
  assert.deepEqual(await cache.keys(), ['c']);
});

test('offline hit returns immediately and survives failed refresh', async () => {
  const cache = mockCache();
  let pending, resolve;
  const event = { request: 'book', waitUntil: task => pending = task };
  const sw = worker(() => new Promise(done => resolve = done));
  const hit = new Response('old');
  assert.equal(sw.staleWhileRevalidate(event, 'cr-offline-v1', cache, hit), hit);
  resolve(new Response('new'));
  await pending;
  sw.fetch = async () => { throw Error('offline'); };
  sw.staleWhileRevalidate(event, 'cr-offline-v1', cache, await cache.match('book'));
  await pending;
  assert.equal(await (await cache.match('book')).text(), 'new');
});

test('login clears password before request and after either result', async () => {
  for (const fail of [true, false]) {
    const field = { value: 'secret' };
    let submit, sent, visible;
    const start = app.indexOf("on('login-form'");
    vm.runInNewContext(app.slice(start, app.indexOf('const searchWithOpenCC', start)), {
      on: (_, __, fn) => submit = fn, $: id => id === 'login-password' ? field : {},
      show: (id, value) => { if (id === 'login-view') visible = value; },
      loadAll() {}, unauthorizedCleanup: null,
      postJson: async (_, body) => {
        sent = [body.password, field.value];
        field.value = 'refilled';
        if (fail) throw Error('denied');
      },
    });
    await submit({ preventDefault() {} });
    assert.deepEqual(sent, ['secret', '']);
    assert.equal(field.value, '');
    assert.equal(visible, fail ? undefined : false);
  }
});

test('401 and logout close private UI and coalesce cleanup', async () => {
  for (const route of ['api', 'progress', 'logout']) {
    const elements = {}, visibility = {};
    const $ = id => elements[id] ??= { value: 'secret', src: 'image', text: 'private',
      replaceChildren() { this.text = ''; }, removeAttribute(key) { delete this[key]; } };
    let stops = 0, wipes = 0;
    const ctx = helpers(['api', 'logout', 'handleUnauthorized', 'resetPrivateUI', 'sendProgress', 'trimChapterPositions'], {
      $, show: (id, value) => visibility[id] = value, state: {}, initialState: () => ({}),
      unauthorizedCleanup: null, clearPrivateSwCaches: async () => { wipes++; },
      audioState: { book: {} }, stopAndCloseAudio() { stops++; }, document: { querySelectorAll: () => [] },
      loads: new Map(), pendingProgressPayload: new Map(), preflightOpenMap: new Map(),
      archiveDoneHandledKeys: new Set(), archiveActiveSeenBooks: new Set(),
      rebuildBookIndex() {}, rebuildFavIndex() {}, rebuildSourceIndex() {}, revokeMangaBlobURLs() {},
      progressSaveTimer: null, localMirrorTimer: null, setTimeout, clearTimeout, Headers, AbortController,
      CSRF_HEADER: {}, toast() {}, fetch: async () => route === 'logout'
        ? { ok: true, text: async () => '{}' } : { status: 401 },
    });
    if (route === 'api') await assert.rejects(ctx.api('/api/books'), /unauthorized/);
    if (route === 'logout') await ctx.logout();
    if (route === 'progress') {
      ctx.sendProgress({ bookId: 'b' }, false);
      await new Promise(resolve => setImmediate(resolve));
    }
    assert.equal(visibility['login-view'], true);
    for (const id of ['novel-toc-drawer', 'novel-vol-drawer', 'novel-settings-sheet', 'modal-overlay',
      'lightbox', 'novel-reader', 'manga-reader', 'online-detail', 'novel-home', 'audio-mini-bar'])
      assert.equal(visibility[id], false, id);
    assert.equal($('login-password').value, '');
    assert.equal($('modal-body').text, '');
    assert.equal($('lightbox-img').src, undefined);
    await ctx.handleUnauthorized();
    assert.deepEqual([stops, wipes], [1, 1]);
  }
});

test('login covers reader overlays', () => {
  const css = read('app.css');
  const z = selector => Number(css.split(selector + ' {')[1].split('}')[0].match(/z-index:\s*(\d+)/)[1]);
  for (const selector of ['.lightbox', '.overlay', '.drawer', '.sheet']) assert.ok(z('#login-view') > z(selector));
});

test('shell and asset versions agree', () => {
  const sw = read('sw.js'), html = read('index.html');
  const version = app.match(/APP_ASSET_VERSION = '(\d+)'/)[1];
  assert.equal(sw.match(/APP_VERSION = '(\d+)'/)[1], version);
  assert.equal(html.match(/app\.css\?v=(\d+)/)[1], version);
  assert.equal(html.match(/app\.js\?v=(\d+)/)[1], version);
  assert.equal(version, '58');
  assert.ok(sw.includes('cr-shell-v' + version));
});

test('CI covers development branches and checks both scripts', () => {
  const ci = readFileSync(new URL('../../.github/workflows/ci.yml', import.meta.url), 'utf8');
  assert.match(ci, /branches: .*main.*test\/\*\*/);
  for (const file of ['app.js', 'sw.js']) assert.ok(ci.includes('node --check internal/server/web/' + file));
  for (const step of ['timeout-minutes: 15', 'cancel-in-progress: true', 'py_compile', 'github.ref'])
    assert.ok(ci.includes(step));
});

test('both cache writers persist byte counts without rereading bodies', async () => {
  for (const ctx of [worker(), helpers(['responseSize', 'prepareCacheResponse', 'cacheURLOffline'], {
    URL, Headers, Response, window: { caches: {}, location: { origin: 'https://book.test' } },
    OFFLINE_CACHE_NAME: 'offline', offlineTrimTimer: null, clearTimeout() {}, setTimeout() {},
    fetch: async () => new Response('彩頁'),
  })]) {
    const cache = mockCache();
    const key = 'https://book.test/book';
    ctx.caches = { open: async () => cache };
    if (ctx.storeResponse) await ctx.storeResponse('cr-media-v1', cache, key, new Response('彩頁'));
    else await ctx.cacheURLOffline(key);
    const hit = await cache.match(key);
    assert.equal(hit.headers.get('X-CR-Cache-Bytes'), '6');
    hit.blob = () => assert.fail('body reread');
    assert.equal(await ctx.responseSize(hit), 6);
  }
});

test('cache miss without Content-Length preserves both bodies and records UTF-8 bytes', async () => {
  const body = '彩頁📖';
  const sw = worker(async () => new Response(body));
  const cache = mockCache();
  let pending;
  const event = { request: 'book', waitUntil: p => pending = p };
  const page = await sw.staleWhileRevalidate(event, 'cr-media-v1', cache, null);
  assert.equal(page.headers.has('Content-Length'), false);
  assert.equal(await page.text(), body);
  await pending;
  const cached = await cache.match('book');
  assert.equal(cached.headers.get('X-CR-Cache-Bytes'), String(Buffer.byteLength(body)));
  assert.equal(await cached.text(), body);
});

test('401 on cache miss reaches the page, clears private caches and warns every window', async () => {
  const response = new Response('expired', { status: 401 });
  const sw = worker(async () => response);
  const deleted = [], messages = [];
  sw.caches = { delete: async key => deleted.push(key) };
  sw.self.clients = { matchAll: async () => [1, 2].map(id => ({
    postMessage: msg => messages.push([id, msg.type]),
  })) };
  let pending;
  const event = { request: 'book', waitUntil: p => pending = p };
  const page = await sw.staleWhileRevalidate(event, 'cr-media-v1', mockCache(), null);
  await pending;
  assert.equal(page.status, 401);
  assert.equal(await page.text(), 'expired');
  assert.deepEqual(deleted.sort(), ['cr-media-v1', 'cr-offline-v1']);
  assert.deepEqual(messages, [[1, 'UNAUTHORIZED'], [2, 'UNAUTHORIZED']]);
});

test('oversized cache miss returns the original response without cloning or storing it', async () => {
  const response = new Response('large', { headers: { 'Content-Length': '10485761' } });
  let clones = 0;
  response.clone = () => { clones++; return Response.prototype.clone.call(response); };
  const sw = worker(async () => response);
  const cache = mockCache();
  let pending;
  const event = { request: 'book', waitUntil: p => pending = p };
  const page = await sw.staleWhileRevalidate(event, 'cr-media-v1', cache, null);
  assert.equal(page, response);
  assert.equal(await page.text(), 'large');
  await pending;
  assert.equal(clones, 0);
  assert.deepEqual(await cache.keys(), []);
});

test('background 401 clears both caches and warns every window', async () => {
  const sw = worker(async () => new Response(null, { status: 401 }));
  const deleted = [], messages = [];
  sw.caches = { delete: async key => deleted.push(key) };
  sw.self.clients = { matchAll: async () => [1, 2].map(() => ({ postMessage: msg => messages.push(msg.type) })) };
  let pending;
  sw.staleWhileRevalidate({ request: 'book', waitUntil: p => pending = p }, 'cr-media-v1', mockCache(), new Response('old'));
  await pending;
  assert.deepEqual(deleted.sort(), ['cr-media-v1', 'cr-offline-v1']);
  assert.deepEqual(messages, ['UNAUTHORIZED', 'UNAUTHORIZED']);
});

test('protected snapshots and legacy snapshots cannot hydrate the shelf', () => {
  for (const passwordRequired of [true, undefined]) {
    const ctx = helpers(['hydrateBootSnapshot'], { state: {}, BOOT_SNAPSHOT_KEY: 'boot',
      lsGet: () => JSON.stringify({ passwordRequired, books: ['private'] }), parseJsonSafe: JSON.parse });
    assert.equal(ctx.hydrateBootSnapshot(), false);
    assert.equal(ctx.state.books, undefined);
  }
});

test('logout removes every user progress key and preserves unrelated settings', () => {
  const keys = ['boot', 'cr_progress_a', 'cr_audio_prog_a', 'theme', 'cr_progress_b', 'cr_audio_prog_b'];
  const globals = {
    localStorage: {
      get length() { return keys.length; },
      key: i => keys[i],
      removeItem(key) { keys.splice(keys.indexOf(key), 1); },
    },
    BOOT_SNAPSHOT_KEY: 'boot', mergedMemo: null,
  };
  for (const key of ['audioTimingCache', 'offlinePrefetched', 'prefetched', 'novelMemCache', 'novelMetaMemCache', 'onlineDetailCache']) {
    globals[key] = new Map();
  }
  helpers(['clearPrivateMemoryCaches'], globals).clearPrivateMemoryCaches();
  assert.deepEqual(keys, ['theme']);
});

test('a burst of small SW writes shares cache scans', async () => {
  const sw = worker();
  const cache = mockCache();
  const keys = cache.keys;
  let scans = 0;
  cache.keys = () => { scans++; return keys(); };
  for (let i = 0; i < 32; i++) await sw.storeResponse('cr-media-v1', cache, i, new Response('x'));
  assert.ok(scans > 0 && scans <= 3);
});

test('returning from chapter 4 to chapter 3 starts at zero, including legacy data', () => {
  const old = { chapter: 2, updatedAt: '2026-01-01', chapterPositions: { 2: 0.75 } };
  const latest = { chapter: 3, updatedAt: '2026-01-02', chapterPositions: { 2: 0.75, 3: 1 }, page: 12 };
  const ctx = helpers(['trimChapterPositions', 'mergeLocalAndServerProgress', 'getSavedChapterPosition',
    'getSavedMangaChapterPage', 'getMergedAudioProgress', 'buildAudioProgressPayload'], {
    state: { progress: { b: latest } }, readLocalAudioProgress: () => old,
    audioState: { book: { id: 'b' }, tracks: [1, 2, 3], trackIdx: 2 }, getAudioEl: () => ({ currentTime: 0 }),
  });
  assert.equal(ctx.getSavedChapterPosition('b', 2), 0);
  assert.equal(ctx.getSavedMangaChapterPage('b', 2), 0);
  assert.equal(ctx.getSavedChapterPosition('b', 3), 1);
  for (const [remote, local] of [[old, latest], [latest, old], [latest, undefined]]) {
    const result = ctx.mergeLocalAndServerProgress({ b: remote }, local && { b: local });
    assert.deepEqual({ ...result.b.chapterPositions }, { 3: 1 });
  }
  assert.deepEqual({ ...ctx.getMergedAudioProgress('b').chapterPositions }, { 3: 1 });
  assert.deepEqual({ ...ctx.buildAudioProgressPayload().chapterPositions }, { 2: 0 });
});

test('continue keeps the latest volume and favors a favorite on ties', () => {
  const first = { id: '1', type: 'novel', title: '貓娘同居日常_第1卷' };
  const extra = { id: '2', type: 'novel', title: '貓娘同居日常_番外篇4' };
  const ctx = helpers(['extractDriveBookMeta', 'continueWorkKey', 'dedupeContinueItems'], {
    bookById: new Map([['1', first]]), toTrad: s => s,
  });
  vm.runInContext(app.split('\n').filter(l => /^  const (normTitle|EXTRA_VOL_SRC|DRIVE_FULL_VOL_RE|DRIVE_EXTRA_FULL_RE) =/.test(l)).join('\n'), ctx);
  const newest = { driveBook: extra, updatedAt: 5 };
  const items = [newest, { favorite: { kind: 'drive', bookId: '1' }, updatedAt: 2 },
    { driveBook: { ...first, type: 'audiobook' }, updatedAt: 3 },
    { driveBook: { ...first, type: 'manga' }, updatedAt: 1 }];
  const result = ctx.dedupeContinueItems(items);
  assert.equal(result.length, 2);
  assert.equal(result[0], newest);
  const online = { favorite: { kind: 'online', name: '貓娘同居日常', itemType: 1 }, updatedAt: 5 };
  assert.equal(ctx.dedupeContinueItems([...items, online])[0], online);
});

test('chapter slider tracks vertical and horizontal scroll without overriding a drag', () => {
  const scroll = { scrollWidth: 1200, clientWidth: 200, scrollHeight: 800, clientHeight: 200 };
  const slider = {}, hud = {}, state = { novelPrefs: {} };
  const ctx = helpers(['applyNovelScrollPct', 'updateNovelHudPct'], { state, novelSliderDragging: false,
    $: id => ({ 'novel-scroll': scroll, 'novel-ch-slider': slider, 'novel-hud-pct': hud })[id] });
  ctx.applyNovelScrollPct(0.25);
  assert.equal(slider.value, '250');
  assert.equal(scroll.scrollTop, 150);
  state.novelPrefs.writing = 'vertical';
  ctx.novelSliderDragging = true;
  ctx.applyNovelScrollPct(0.7);
  assert.equal(scroll.scrollLeft, -700);
  assert.equal(hud.textContent, '70%');
  assert.equal(slider.value, '250');
});

test('shelf opens details and continue resumes the exact Drive book', () => {
  const b = { id: 'b', type: 'novel' }, fav = { kind: 'drive', bookId: 'b' };
  const ctx = helpers(['openFavoriteQuickResume', 'openFavoriteDetail', 'computeMergedSeries', 'latestBookProg'], {
    state: { books: [b], progress: {} }, bookById: new Map([['b', b]]),
    extractDriveBookMeta: () => ({ seriesTitle: 'title' }), formatLabelForDrive: () => '',
    normTitle: s => s, toTrad: s => s, compareDriveVolumeBooks: () => 0, continueWorkKey: () => 'different',
    openNovelHome: () => 'home', openDriveSeriesDetail: () => 'detail', openDriveBook: book => book,
  });
  ctx.buildMergedDriveSeries = ctx.computeMergedSeries;
  assert.equal(ctx.openFavoriteDetail(fav), 'home');
  b.type = 'audiobook';
  assert.equal(ctx.openFavoriteDetail(fav), 'detail');
  b.type = 'manga';
  assert.equal(ctx.openFavoriteDetail(fav), 'detail');
  assert.equal(ctx.openFavoriteQuickResume(fav), b);
});

test('background scan shares polling and refreshes only books when finished', async () => {
  const calls = [];
  const ctx = helpers(['doDriveScan'], {
    driveScanPending: false, $: () => ({ classList: { add() {}, remove() {} } }),
    state: { books: [] }, setTimeout: fn => fn(), toast() {},
    api: async path => { calls.push(path); return { scanning: calls.length < 3 }; },
    refreshBooks: () => calls.push('books'), renderActiveTab: () => calls.push('render'),
  });
  await Promise.all([ctx.doDriveScan(), ctx.doDriveScan()]);
  assert.deepEqual(calls, ['/api/scan?async=1', '/api/stats', '/api/stats', 'books', 'render']);
});

test('zoom, keyboard cards and modal focus cycle', () => {
  const html = read('index.html');
  assert.doesNotMatch(html, /maximum-scale|user-scalable/);
  assert.match(html, /id="modal-overlay" role="dialog" aria-modal="true" aria-labelledby="modal-title"/);
  assert.match(html, /id="modal-close" aria-label="關閉"/);
  const document = {};
  const control = () => ({ tabIndex: 0, getClientRects: () => [1], focus() { document.activeElement = this; } });
  const first = control(), last = control(), trigger = control();
  let shown = false, clicks = 0, prevented = 0;
  const c = helpers(['escapeHtml','coverCardHtml','handleReaderKey','openModal','closeModal'], {
    document, modalTrigger: null, show: (_, v) => shown = v, isVis: () => shown,
    $: id => id === 'modal-close' ? first : { querySelectorAll: () => [first,last] }, maybeApplyPendingSwReload() {},
  });
  assert.match(c.coverCardHtml({}), /role="button" tabindex="0"/);
  const card = { click() { clicks++; }, closest: s => s === '.book-card' ? card : null };
  const key = (key, shiftKey = false, target = card) => c.handleReaderKey({ key, shiftKey, target, preventDefault() { prevented++; } });
  key(' '); assert.equal(prevented, 1);
  key('Enter'); key('Enter', false, { closest: () => card });
  assert.equal(clicks, 2);
  trigger.focus(); c.openModal(); assert.equal(document.activeElement, first);
  key('Tab', true); assert.equal(document.activeElement, last);
  key('Tab'); assert.equal(document.activeElement, first);
  key('Escape'); assert.equal(document.activeElement, trigger);
  assert.equal(shown, false);
});

test('scan waits for target and pending work, releases lock at deadline', async () => {
  let now = 0, refreshed = 0, message;
  const results = [{ completedScanSeq: 8 }, { completedScanSeq: 9, scanPending: true }, { completedScanSeq: 9 }];
  const c = helpers(['doDriveScan'], {
    driveScanPending: false, $: () => null, state: { books: [] }, Date: { now: () => now },
    setTimeout(fn, ms) { now += ms; fn(); }, toast: m => message = m,
    api: async path => path.includes('scan?') ? { scanSeq: 9 } : results.shift() || { scanning: true },
    refreshBooks() { refreshed++; }, renderActiveTab() {},
  });
  await c.doDriveScan();
  assert.equal(results.length, 0);
  now = 0; await c.doDriveScan();
  assert.equal(now, 180000); assert.match(message, /逾時/);
  assert.equal(c.driveScanPending, false); assert.equal(refreshed, 1);
});

test('audio saves confirmed chapters only, including ended and unsupported formats', () => {
  const events = {}, saved = [], messages = [];
  const el = { addEventListener(name, fn) { events[name] = fn; }, duration: 90, currentTime: 44,
    src: 'a', load() { this.currentTime = 0; }, play() {}, pause() {}, removeAttribute() { this.src = ''; }, canPlayType: () => '' };
  const audioState = { book: { id: 'b' }, tracks: ['a','b','c'].map(streamUrl => ({ streamUrl })), trackIdx: 0, trackLoaded: true };
  const c = helpers(['initAudioModule','switchAudioTrack','loadAudioTrack','saveAudioProgressNow','scheduleAudioProgressSave','buildAudioProgressPayload'], {
    audioState, document: el, window: el, getAudioEl: () => el, $: () => null, lsGet() {}, AUDIO_RATE_KEY: '',
    bindMediaSessionHandlers() {}, loadTrackTiming() {}, syncAudioTrackUI() {}, syncAudioTimeUI() {},
    syncAudioPlayButtons() {}, updateMediaSessionPosition() {}, writeLocalAudioProgress() {},
    sendAudioProgressRemote: p => saved.push([p.chapter,p.audioSec]), toast: m => messages.push(m),
  });
  c.initAudioModule(); c.switchAudioTrack(1);
  el.error = { code: 3 }; events.error(); events.pause(); events.pagehide(); c.scheduleAudioProgressSave();
  assert.deepEqual(saved, [[0,44]]);
  el.error = null; c.loadAudioTrack(1, { startSec: 22 }); events.loadedmetadata();
  el.currentTime = 90; events.ended();
  assert.equal(el.src, 'c'); assert.equal(el.currentTime, 0);
  assert.deepEqual(saved, [[0,44],[1,22],[1,90]]);
  events.loadedmetadata(); assert.deepEqual(saved.at(-1), [2,0]);
  audioState.tracks[0].mime = 'audio/ogg'; c.switchAudioTrack(0);
  assert.deepEqual(messages, Array(2).fill('此瀏覽器不支援此音訊格式'));
});

test('description uses stable first volume, escapes text and restores cached EPUB after clear', async () => {
  const nodes = { root: { nextElementSibling: {}, querySelector: () => null } };
  const state = { descriptions: { 'book:first': '<custom>' } }, calls = [];
  const c = helpers(['escapeHtml','epubDescription','renderDescription','editDescription'], {
    state, $: id => nodes[id] ||= {}, novelMetaMemCache: new Map(), putBoundedMap: (m,k,v) => m.set(k,v),
    openModal() {}, closeModal() {}, isVis: () => true, syncBootSnapshotFromState() {},
    api: async (path, opts) => {
      calls.push(opts ? JSON.parse(opts.body) : path);
      return { description: path.includes('/first/') ? '<epub>' : '' };
    },
  });
  const render = () => c.renderDescription('root', { id:'second', format:'epub' }, { id:'first', format:'epub' }, () => true);
  await render(); assert.match(nodes.root.innerHTML, /&lt;custom&gt;/); assert.equal(calls.length, 0);
  nodes.root.nextElementSibling.onclick();
  assert.equal(nodes['desc-count'].textContent, '8 / 4000');
  await nodes['desc-clear'].onclick(); await new Promise(resolve => setImmediate(resolve));
  await render();
  assert.deepEqual(calls, [{ key:'book:first', description:'' }, '/api/books/second/novel/meta','/api/books/first/novel/meta']);
  assert.match(nodes.root.innerHTML, /&lt;epub&gt;/);
  nodes.root.nextElementSibling.onclick(); nodes['desc-input'].value = '更新';
  await nodes['desc-save'].onclick(); assert.equal(state.descriptions['book:first'], '更新');
  assert.match(nodes.root.innerHTML, /更新/);
});

test('both Drive favorites use resume volume and sync prompt matches server', () => {
  assert.match(app, /state\.driveDetailFavBook = favBook;/);
  assert.ok(app.includes('state.driveDetailFavBook || v.books[0]?.book'));
  assert.match(app, /同步碼（12~64 碼/);
});
