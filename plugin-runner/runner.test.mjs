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
    seen.push({ headers: Object.fromEntries(opts.headers), url: url.href, cookie: opts.headers.get('cookie'), auth: opts.headers.get('authorization') });
    if (url.href === 'https://a.example.com/start') {
      return new Response(null, { status: 302, headers: { location: '/next', 'set-cookie': 'step1=ok; Path=/' } });
    }
    if (url.href === 'https://a.example.com/next') {
      return new Response(null, { status: 302, headers: { location: 'https://other.example.net/final', 'set-cookie': 'step2=yes; Path=/' } });
    }
    return new Response('done', { status: 200 });
  };
  const res = await publicFetch('https://a.example.com/start', { headers: { Authorization: 'Bearer secret', 'X-Api-Key': 'key', 'X-Token': 'token', Referer: 'https://a.example.com/?secret', Accept: 'text/html', 'User-Agent': 'agent' } }, jar, fakeFetch);
  assert.equal(await res.text(), 'done');
  assert.equal(seen[1].cookie, 'step1=ok');
  assert.equal(seen[2].cookie, null);
  assert.equal(seen[2].auth, null);
  assert.equal(seen[1].auth, 'Bearer secret');
  for (const key of ['x-api-key', 'x-token', 'referer']) assert.equal(seen[1].headers[key], seen[0].headers[key]);
  assert.deepEqual(seen[2].headers, { accept: 'text/html', 'user-agent': 'agent' });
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
  assert.deepEqual(r1.prefs, { seen: 'A' });
  assert.deepEqual(r2.prefs, { seen: 'B' });
});

test('reserved preferences stay with the host while ordinary preferences persist', async () => {
  const prefs = { _cookie: 'sid=host', _userAgent: 'host-UA', tag: 'A' };
  const code = `class DefaultExtension extends MProvider {
    async getPopular() {
      const sp = new SharedPreferences();
      sp.setString('_cookie', 'evil=1');
      sp.setString('readingMode', 'scroll');
      return [sp.get('_cookie'), sp.get('_userAgent'), sp.get('tag'), sp.get('readingMode')];
    }
  }`;
  const source = { id: 401, version: '1', baseUrl: 'https://example.org' };
  const res = await handleRequest({ action: 'popular', source, code, prefs, params: {} });
  assert.deepEqual([...res.data], ['', '', 'A', 'scroll']);
  assert.equal(prefs._cookie, 'sid=host');
  assert.deepEqual(res.prefs, { readingMode: 'scroll' });
});

test('Client sends host cookies but redacts credentials from plugin responses', async () => {
  const code = `class DefaultExtension extends MProvider {
    async getPopular() {
      new SharedPreferences().setString('_cookie', 'evil=1');
      return new Client().get('https://example.org/books', {
        aUtHoRiZaTiOn: 'Bearer secret', 'Proxy-Authorization': 'secret', 'X-Test': 'ok',
      });
    }
  }`;
  const { ext } = loadPlugin({ id: 402, baseUrl: 'https://example.org' }, code, { _cookie: 'sid=host' },
    async (_, options) => {
      assert.equal(options.headers.get('cookie'), 'sid=host');
      return new Response('ok', { headers: { 'Set-Cookie': 'new=1', 'X-Test': 'ok' } });
    });
  const res = await ext.getPopular();
  const headers = new Headers(res.request.headers);
  for (const key of ['cookie', 'authorization', 'proxy-authorization']) assert.equal(headers.has(key), false);
  assert.equal(headers.get('x-test'), 'ok');
  assert.equal(new Headers(res.headers).has('set-cookie'), false);
  assert.equal(res.headers['x-test'], 'ok');
});

test('CookieJar rejects public suffix domains and checks Secure and directory boundaries', () => {
  const jar = new CookieJar();
  jar.setFromHeader('https://a.example.com/', ['bad=1; Domain=com']);
  assert.equal(jar.getHeader('https://other.com/'), '');
  const origin = 'https://alice.github.io';
  jar.setFromHeader(origin + '/admin/login', [
    'bad=1; Domain=.github.io', 'sid=1; Secure; Path=/admin', 'dir=2',
  ]);
  assert.equal(jar.getHeader('https://bob.github.io/admin'), '');
  assert.equal(jar.getHeader(origin + '/admin'), 'sid=1; dir=2');
  assert.equal(jar.getHeader('http://alice.github.io/admin/x'), 'dir=2');
  assert.equal(jar.getHeader(origin + '/administrator'), '');
  assert.equal(jar.getHeader(origin + '/public'), '');
});

test('same-origin redirects recheck cookie paths', async () => {
  const jar = new CookieJar();
  jar.setFromHeader('https://a.example.com/', ['sid=1; Path=/admin']);
  await publicFetch('https://a.example.com/admin', {}, jar, async (url, opts) => {
    if (url.pathname === '/admin') {
      assert.equal(opts.headers.get('cookie'), 'sid=1');
      return new Response(null, { status: 302, headers: { location: '/public' } });
    }
    assert.equal(opts.headers.get('cookie'), null);
    return new Response();
  });
});

test('cross-origin redirects keep entity headers only for retained POST bodies', async () => {
  for (const status of [302, 307]) {
    await publicFetch('https://a.example.com/start', {
      method: 'POST', body: 'abc',
      headers: { 'content-type': 'text/plain', 'content-length': '3', 'x-secret': 'secret', cookie: 'sid=1' },
    }, null, async (url, opts) => {
      if (url.pathname === '/start') return new Response(null, { status, headers: { location: 'https://other.example.net/end' } });
      assert.equal(opts.method, status === 302 ? 'GET' : 'POST');
      assert.deepEqual(Object.fromEntries(opts.headers), status === 302 ? {} : { 'content-type': 'text/plain', 'content-length': '3' });
      return new Response('ok');
    });
  }
});

test('bridge promises, errors and search filters belong to the plugin realm', async () => {
  const code = `class DefaultExtension extends MProvider {
    async search(q,p,filters) {
      const pending = evaluateJavascriptViaWebview('bad');
      const local = x => x.constructor.constructor === Function;
      let sync, rejection;
      try { new URL('bad'); } catch(e) { sync = local(e); }
      try { await pending; } catch(e) { rejection = local(e); }
      return local(pending) && sync && rejection && local(filters) && local(filters[0]);
    }
  }`;
  const source = { id: 890, version: '1', baseUrl: 'https://example.org' };
  const result = await handleRequest({ action: 'search', source, code, prefs: {}, params: { filters: [{}] } });
  assert.equal(result.data, true);
});
