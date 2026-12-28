import { test } from 'node:test';
import assert from 'node:assert/strict';
import { isPublicSuffix, registrableDomain, sourceCookie } from './cookie.mjs';

test('registrableDomain collapses subdomains', () => {
  assert.equal(registrableDomain('tw.linovelib.com'), 'linovelib.com');
  assert.equal(registrableDomain('www.linovelib.com'), 'linovelib.com');
  assert.equal(registrableDomain('m.linovelib.com'), 'linovelib.com');
  assert.equal(registrableDomain('linovelib.com'), 'linovelib.com');
  assert.equal(registrableDomain('a.b.example.com.tw'), 'example.com.tw');
  assert.equal(registrableDomain('www.example.co.uk'), 'example.co.uk');
  assert.equal(registrableDomain('127.0.0.1'), '127.0.0.1');
});

test('sourceCookie sends across tw/www/m but not other sites', () => {
  const prefs = { _cookie: 'cf_clearance=SECRET' };
  const base = 'https://tw.linovelib.com';
  assert.equal(sourceCookie(prefs, base, 'https://www.linovelib.com/novel/1/2.html'), 'cf_clearance=SECRET');
  assert.equal(sourceCookie(prefs, base, 'https://m.linovelib.com/novel/1/2.html'), 'cf_clearance=SECRET');
  assert.equal(sourceCookie(prefs, base, 'https://tw.linovelib.com/novel/1.html'), 'cf_clearance=SECRET');
  assert.equal(sourceCookie(prefs, base, 'https://evil-linovelib.com/'), '');
  assert.equal(sourceCookie(prefs, base, 'https://linovelib.com.evil.com/'), '');
  assert.equal(sourceCookie(prefs, base, 'https://img3.readpai.com/x.jpg'), '');
  assert.equal(sourceCookie({}, base, 'https://www.linovelib.com/'), '');
  assert.equal(sourceCookie(prefs, '', 'https://www.linovelib.com/'), '');
  assert.equal(sourceCookie(prefs, base, 'not a url'), '');
});

test('public suffixes isolate hosted tenants', () => {
  for (const suffix of ['com', 'co.uk', 'com.tw', 'github.io', 'pages.dev', 'ts.net', 'amazonaws.com']) {
    assert.ok(isPublicSuffix(suffix));
    const alice = 'alice.' + suffix;
    assert.equal(isPublicSuffix(alice), false);
    assert.equal(registrableDomain('www.' + alice), alice);
    assert.equal(sourceCookie({ _cookie: 'secret' }, 'https://' + alice, 'https://bob.' + suffix), '');
  }
});
