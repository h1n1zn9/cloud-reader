import assert from 'node:assert/strict';
import test from 'node:test';
import { CookieJar, handleRequest, loadPlugin, publicAddresses, publicFetch, readBodyWithLimit } from './runner.mjs';

test('CookieJar enforces host-only vs Domain scoping and bounds size', () => {
  const jar = new CookieJar(2, 2);
  jar.setFromHeader('https://a.example.com/login', ['sid=HOSTONLY; Path=/', 'shared=DOM; Domain=.example.com; Path=/']);
  assert.equal(jar.getHeader('https://a.example.com/'), 'sid=HOSTONLY; shared=DOM');
  assert.equal(jar.getHeader('https://b.example.com/'), 'shared=DOM');
  assert.equal(jar.getHeader('https://evil-example.com/'), '');

  // Cross-domain injection must be ignored (stored as host-only on victim.org instead, evicting oldest key a.example.com)
  jar.setFromHeader('https://victim.org/', ['bad=1; Domain=.example.com']);
  assert.equal(jar.getHeader('https://a.example.com/'), 'shared=DOM');
  assert.equal(jar.getHeader('https://victim.org/'), 'bad=1');

  // Max-Age=0 deletes cookie
  jar.setFromHeader('https://victim.org/', ['bad=; Max-Age=0']);
  assert.equal(jar.getHeader('https://victim.org/'), '');
});

test('publicFetch preserves Set-Cookie across 3xx redirect hops and strips secrets cross-origin', async () => {
  const jar = new CookieJar();
  const seen = [];
  const fakeFetch = async (url, opts) => {
    seen.push({ url: url.href, cookie: opts.headers.get('cookie'), auth: opts.headers.get('authorization') });
    if (url.href === 'https://a.example.com/start') {
      return new Response(null, { status: 302, headers: { location: '/next', 'set-cookie': 'step1=ok; Path=/' } });
    }
    if (url.href === 'https://a.example.com/next') {
      return new Response(null, { status: 302, headers: { location: 'https://other.example.net/final', 'set-cookie': 'step2=yes; Path=/' } });
    }
    return new Response('done', { status: 200 });
  };
  const res = await publicFetch('https://a.example.com/start', { headers: { Authorization: 'Bearer secret' } }, jar, fakeFetch);
  assert.equal(await res.text(), 'done');
  assert.equal(seen[1].cookie, 'step1=ok');
  assert.equal(seen[2].cookie, null);
  assert.equal(seen[2].auth, null);
});

test('readBodyWithLimit cancels stream and aborts controller when over limit', async () => {
  let cancelled = false;
  let aborted = false;
  const stream = new ReadableStream({
    pull(c) { c.enqueue(new Uint8Array(64)); },
    cancel() { cancelled = true; },
  });
  const ctrl = { abort() { aborted = true; } };
  await assert.rejects(() => readBodyWithLimit(new Response(stream), 32, ctrl), /Response too large/);
  assert.equal(cancelled, true);
  assert.equal(aborted, true);
});

test('publicAddresses blocks NAT64 and private/benchmark ranges', async () => {
  for (const ip of ['198.18.0.1', '192.0.0.1', '100.64.0.1', '64:ff9b::1', '::1', '127.0.0.1']) {
    await assert.rejects(() => publicAddresses(ip), /Non-public destination/);
  }
});

test('VM sandbox blocks host constructor breakout while supporting Mangayomi APIs', async () => {
  const code = `
    class DefaultExtension extends MProvider {
      async getPopular() {
        const doc = new Document('<div><a href="https://example.org/b1">Book 1</a></div>');
        const link = doc.selectFirst('a');
        const checks = {
          fn: (() => {}).constructor.constructor('return typeof process')(),
          atob: atob.constructor.constructor('return typeof process')(),
          con: console.log.constructor.constructor('return typeof process')(),
          doc: doc.selectFirst.constructor.constructor('return typeof process')(),
          el: link.attr.constructor.constructor('return typeof process')(),
          cli: new Client().get.constructor.constructor('return typeof process')(),
          url: new URL('https://example.org/x').toString(),
          name: link.text,
          href: link.getHref,
          b64: atob(btoa('ok')),
          sub: 'hello:world'.substringAfter(':'),
        };
        return { list: [checks], hasNextPage: false };
      }
    }
  `;
  const { ext } = loadPlugin({ id: 1, name: 'Test', baseUrl: 'https://example.org' }, code, {});
  const out = await ext.getPopular(1);
  const c = out.list[0];
  for (const k of ['fn', 'atob', 'con', 'doc', 'el', 'cli']) assert.equal(c[k], 'undefined', `sandbox leak via ${k}`);
  assert.equal(c.url, 'https://example.org/x');
  assert.equal(c.name, 'Book 1');
  assert.equal(c.href, 'https://example.org/b1');
  assert.equal(c.b64, 'ok');
  assert.equal(c.sub, 'world');
});

test('handleRequest isolates prefs across concurrent awaited calls', async () => {
  const code = `
    class DefaultExtension extends MProvider {
      async getPopular(page) {
        const sp = new SharedPreferences();
        const before = sp.getString('tag', '');
        await new Promise((r) => setTimeout(r, page === 1 ? 40 : 10));
        sp.setString('seen', before);
        return { list: [{ before, after: sp.getString('tag', '') }], hasNextPage: false };
      }
    }
  `;
  const src = { id: 42, version: '1.0', name: 'Concurrent', baseUrl: 'https://example.org' };
  const [r1, r2] = await Promise.all([
    handleRequest({ action: 'popular', source: src, code, prefs: { tag: 'A' }, params: { page: 1 } }),
    handleRequest({ action: 'popular', source: src, code, prefs: { tag: 'B' }, params: { page: 2 } }),
  ]);
  assert.deepEqual({ ...r1.data.list[0] }, { before: 'A', after: 'A' });
  assert.deepEqual({ ...r2.data.list[0] }, { before: 'B', after: 'B' });
  assert.equal(r1.prefs.seen, 'A');
  assert.equal(r2.prefs.seen, 'B');
});
