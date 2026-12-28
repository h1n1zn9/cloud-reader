import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const read = file => readFileSync(new URL('./web/' + file, import.meta.url), 'utf8');
const app = read('app.js');
// Exercise the actual IIFE helpers without booting the reader UI.
function helpers(names, globals = {}) {
  const context = vm.createContext({ TextEncoder, ...globals });
  for (const name of names) {
    const start = app.indexOf('function ' + name + '(');
    assert.ok(start >= 0);
    vm.runInContext(app.slice(start, app.indexOf('\n  }', start) + 4), context);
  }
  return context;
}

test('positions keep current and numerically highest chapters', () => {
  const { trimChapterPositions } = helpers(['trimChapterPositions']);
  const positions = Object.fromEntries(Array.from({ length: 1001 }, (_, i) => [i, i]));
  const result = trimChapterPositions(positions, 0);
  assert.equal(Object.keys(result).length, 300);
  assert.equal(result[0], 0);
  assert.equal(result[1000], 1000);
  assert.equal(result[701], undefined);
});

test('progress limits UTF-8 bytes and reports 401', async () => {
  let body, login, warning;
  const { sendProgress } = helpers(['trimChapterPositions', 'sendProgress'], {
    CSRF_HEADER: {}, console: { warn: (_, status) => warning = status },
    show: (id, visible) => login = visible && id,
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
  const context = vm.createContext({ self: { addEventListener() {} }, fetch });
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
