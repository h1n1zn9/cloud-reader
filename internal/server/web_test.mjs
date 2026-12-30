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
  assert.ok(Number(version) >= 54 && Number(sw.match(/cr-shell-v(\d+)/)[1]) >= 41);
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
