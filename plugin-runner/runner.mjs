import * as cheerio from 'cheerio';
import { AsyncLocalStorage } from 'node:async_hooks';
import crypto from 'node:crypto';
import dns from 'node:dns/promises';
import fs from 'node:fs';
import { BlockList, isIP } from 'node:net';
import path from 'node:path';
import readline from 'node:readline';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import { Agent as UndiciAgent } from 'undici';
import { isPublicSuffix, sourceCookie } from './cookie.mjs';
import { firstSrcsetUrl } from './srcset.mjs';

// Fail closed: never allow unpinned fetch() if undici Agent is unavailable.
if (typeof UndiciAgent !== 'function') {
  throw new Error('undici Agent is required for SSRF-safe fetching');
}

const blocked = new BlockList();
for (const cidr of [
  '0.0.0.0/8', '10.0.0.0/8', '100.64.0.0/10', '127.0.0.0/8',
  '169.254.0.0/16', '172.16.0.0/12', '192.0.0.0/24', '192.168.0.0/16',
  '198.18.0.0/15', '224.0.0.0/3', '2002::/16', '2001::/32', '64:ff9b::/96',
]) {
  const [addr, bits] = cidr.split('/');
  blocked.addSubnet(addr, Number(bits), isIP(addr) === 6 ? 'ipv6' : 'ipv4');
}

export async function publicAddresses(host) {
  const cleanHost = String(host || '').replace(/^\[|\]$/g, '');
  const addresses = await dns.lookup(cleanHost, { all: true });
  for (const { address, family } of addresses) {
    if ((family === 6 && !/^[23][0-9a-f]{3}:/i.test(address)) ||
        blocked.check(address, family === 6 ? 'ipv6' : 'ipv4')) {
      throw new Error('Non-public destination');
    }
  }
  return addresses;
}

// Validate the addresses actually used by the socket, including after DNS changes.
const dispatcher = new UndiciAgent({
  connect: {
    lookup(host, opts, cb) {
      publicAddresses(host).then(
        (rows) => (opts.all ? cb(null, rows) : cb(null, rows[0].address, rows[0].family)),
        cb,
      );
    },
  },
});

function getSetCookies(res) {
  if (typeof res.headers.getSetCookie === 'function') return res.headers.getSetCookie();
  const single = res.headers.get('set-cookie');
  return single ? [single] : [];
}

function mergeCookieStrings(...parts) {
  const map = new Map();
  for (const part of parts) {
    if (!part) continue;
    for (const seg of String(part).split(';')) {
      const s = seg.trim();
      const eq = s.indexOf('=');
      if (eq > 0) map.set(s.slice(0, eq).trim(), s.slice(eq + 1).trim());
    }
  }
  return Array.from(map.entries(), ([k, v]) => `${k}=${v}`).join('; ');
}

export async function publicFetch(input, options = {}, cookieJar = null, fetchImpl = fetch) {
  let url = new URL(input);
  let curOpts = { ...options };
  const headers = new Headers(curOpts.headers);
  let baseCookie = headers.get('cookie') || '';
  for (let hop = 0; hop <= 8; hop++) {
    if (!['http:', 'https:'].includes(url.protocol)) throw new Error('Invalid protocol');
    if (fetchImpl === fetch) await publicAddresses(url.hostname);
    if (cookieJar) {
      const merged = mergeCookieStrings(baseCookie, cookieJar.getHeader(url.href));
      if (merged) headers.set('cookie', merged);
      else headers.delete('cookie');
    }
    const reqOpts = { ...curOpts, headers, redirect: 'manual' };
    if (fetchImpl === fetch) reqOpts.dispatcher = dispatcher;
    const res = await fetchImpl(url, reqOpts);
    const setCookies = getSetCookies(res);
    if (cookieJar && setCookies.length > 0) cookieJar.setFromHeader(url.href, setCookies);

    const location = res.headers.get('location');
    if (!location || ![301, 302, 303, 307, 308].includes(res.status) || curOpts.redirect === 'manual') {
      return res;
    }
    await res.body?.cancel().catch(() => {});
    if (curOpts.redirect === 'error') throw new Error('Redirect blocked');
    const next = new URL(location, url);
    if (res.status === 303 || (res.status <= 302 && curOpts.method?.toUpperCase() === 'POST')) {
      curOpts = { ...curOpts, method: 'GET', body: undefined };
      headers.delete('content-type');
      headers.delete('content-length');
    }
    if (next.origin !== url.origin) {
      baseCookie = '';
      const allowed = new Set(['user-agent', 'accept', 'accept-language', 'accept-encoding', 'cache-control', 'pragma']);
      if (!['GET', 'HEAD'].includes((curOpts.method || 'GET').toUpperCase())) {
        allowed.add('content-type');
        allowed.add('content-length');
      }
      for (const key of [...headers.keys()]) {
        if (!allowed.has(key)) headers.delete(key);
      }
    }
    url = next;
  }
  throw new Error('Too many redirects');
}

const _cookieLogSeen = new Set();
function logCookieDecision(url, prefs, sent) {
  try {
    const host = new URL(url).hostname;
    const key = host + '|' + sent;
    if (_cookieLogSeen.has(key)) return;
    if (_cookieLogSeen.size >= 512) _cookieLogSeen.clear();
    _cookieLogSeen.add(key);
    console.error(`[runner] host=${host} cookieSent=${sent} uaCustom=${Boolean(prefs && prefs._userAgent)}`);
  } catch {}
}

export async function readBodyWithLimit(res, maxBytes = 8 * 1024 * 1024, controller) {
  if (!res.body) return Buffer.alloc(0);
  const reader = res.body.getReader();
  const chunks = [];
  let size = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > maxBytes) {
        await reader.cancel().catch(() => {});
        controller?.abort();
        throw new Error('Response too large');
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  return Buffer.concat(chunks, size);
}

const DEFAULT_UA =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

// --- Bounded per-host Cookie Jar with RFC 6265 host-only vs Domain scoping ---
export class CookieJar {
  constructor(maxHosts = 128, maxCookiesPerHost = 64) {
    this.hosts = new Map();
    this.maxHosts = maxHosts;
    this.maxCookiesPerHost = maxCookiesPerHost;
  }
  setFromHeader(urlStr, setCookieList) {
    if (!setCookieList || setCookieList.length === 0) return;
    let host, url;
    try {
      url = new URL(urlStr);
      host = url.hostname;
    } catch {
      return;
    }
    if (!host) return;
    cookies: for (const raw of setCookieList) {
      const parts = String(raw).split(';');
      const pair = parts[0];
      const eq = pair.indexOf('=');
      if (eq <= 0) continue;
      const name = pair.slice(0, eq).trim();
      const val = pair.slice(eq + 1).trim();
      if (!name) continue;

      let scopeKey = host; // host-only by default (exact hostname match only)
      let expired = false;
      let secure = false;
      let path = url.pathname.slice(0, url.pathname.lastIndexOf('/')) || '/';
      for (let i = 1; i < parts.length; i++) {
        const attr = parts[i].trim();
        const aeq = attr.indexOf('=');
        const ak = (aeq > 0 ? attr.slice(0, aeq) : attr).trim().toLowerCase();
        const av = aeq > 0 ? attr.slice(aeq + 1).trim() : '';
        if (ak === 'domain' && av) {
          const dom = av.replace(/^\.+/, '').toLowerCase();
          if (isPublicSuffix(dom)) continue cookies;
          if (dom && (host === dom || host.endsWith('.' + dom))) {
            scopeKey = '.' + dom; // leading dot marks Domain cookie
          }
        } else if (ak === 'secure') {
          secure = true;
        } else if (ak === 'path' && av.startsWith('/')) {
          path = av;
        } else if (ak === 'max-age') {
          const secs = Number(av);
          if (Number.isFinite(secs) && secs <= 0) expired = true;
        } else if (ak === 'expires') {
          const ts = Date.parse(av);
          if (Number.isFinite(ts) && ts <= Date.now()) expired = true;
        }
      }

      const key = JSON.stringify([name, path]);
      if (expired) {
        const existing = this.hosts.get(scopeKey);
        if (existing) {
          existing.delete(key);
          if (existing.size === 0) this.hosts.delete(scopeKey);
        }
        continue;
      }

      let map = this.hosts.get(scopeKey);
      if (!map) {
        if (this.hosts.size >= this.maxHosts) {
          this.hosts.delete(this.hosts.keys().next().value);
        }
        map = new Map();
        this.hosts.set(scopeKey, map);
      }
      if (!map.has(key) && map.size >= this.maxCookiesPerHost) {
        map.delete(map.keys().next().value);
      }
      map.set(key, { name, val, secure, path });
    }
  }
  getHeader(urlStr) {
    let host, url;
    try {
      url = new URL(urlStr);
      host = url.hostname;
    } catch {
      return '';
    }
    const merged = new Map();
    for (const [scopeKey, map] of this.hosts.entries()) {
      const match = scopeKey.startsWith('.')
        ? (host === scopeKey.slice(1) || host.endsWith(scopeKey))
        : (host === scopeKey);
      if (match) {
        for (const cookie of map.values()) {
          const { name, secure, path } = cookie;
          if (secure && url.protocol !== 'https:') continue;
          if (url.pathname !== path && !url.pathname.startsWith(path.endsWith('/') ? path : path + '/')) continue;
          if ((merged.get(name)?.path.length || 0) <= path.length) merged.set(name, cookie);
        }
      }
    }
    return Array.from(merged.entries(), ([k, v]) => `${k}=${v.val}`).join('; ');
  }
}

function buildRequestHeaders(prefsMap, baseUrl, urlStr, extra = {}) {
  const merged = {};
  for (const [k, v] of Object.entries(extra || {})) {
    if (v !== undefined && v !== null) merged[k] = String(v);
  }
  if (!Object.keys(merged).some((k) => k.toLowerCase() === 'user-agent')) {
    merged['User-Agent'] = (prefsMap && prefsMap._userAgent) || DEFAULT_UA;
  }
  const customCookie = sourceCookie(prefsMap, baseUrl, urlStr);
  logCookieDecision(urlStr, prefsMap, Boolean(customCookie));
  const ckKey = Object.keys(merged).find((k) => k.toLowerCase() === 'cookie');
  const combined = mergeCookieStrings(customCookie, ckKey ? merged[ckKey] : '');
  if (combined) merged[ckKey || 'Cookie'] = combined;
  return merged;
}

function normalizeCharset(cs) {
  const c = String(cs || 'utf-8').trim().toLowerCase();
  if (c === 'gb2312' || c === 'gbk' || c === 'gb18030') return 'gb18030';
  if (c === 'big5' || c === 'big-5') return 'big5';
  return c;
}

function detectCharset(contentType, buf) {
  const m = /charset\s*=\s*["']?([a-zA-Z0-9._-]+)/i.exec(contentType || '');
  if (m) return normalizeCharset(m[1]);
  const head = buf.subarray(0, Math.min(buf.length, 2048)).toString('latin1');
  const m2 = /charset\s*=\s*["']?([a-zA-Z0-9._-]+)/i.exec(head);
  return m2 ? normalizeCharset(m2[1]) : 'utf-8';
}

const decoderCache = new Map();
function decodeBody(buf, contentType) {
  const cs = detectCharset(contentType, buf);
  try {
    let dec = decoderCache.get(cs);
    if (!dec) {
      dec = new TextDecoder(cs, { fatal: false });
      if (decoderCache.size < 16) decoderCache.set(cs, dec);
    }
    return dec.decode(buf);
  } catch {
    return buf.toString('utf8');
  }
}

// --- String prototype extensions expected by Mangayomi JS plugins ---
function installStringHelpers(proto) {
  const defs = {
    substringBefore(delim) {
      const i = this.indexOf(delim);
      return i === -1 ? String(this) : this.slice(0, i);
    },
    substringAfter(delim) {
      const i = this.indexOf(delim);
      return i === -1 ? '' : this.slice(i + delim.length);
    },
    substringBeforeLast(delim) {
      const i = this.lastIndexOf(delim);
      return i === -1 ? String(this) : this.slice(0, i);
    },
    substringAfterLast(delim) {
      const i = this.lastIndexOf(delim);
      return i === -1 ? '' : this.slice(i + delim.length);
    },
    substringBetween(left, right) {
      const i = this.indexOf(left);
      if (i === -1) return '';
      const start = i + left.length;
      const j = this.indexOf(right, start);
      return j === -1 ? '' : this.slice(start, j);
    },
  };
  for (const [name, fn] of Object.entries(defs)) {
    if (!proto[name]) Object.defineProperty(proto, name, { value: fn, configurable: true });
  }
}

// --- Dean Edwards packer & crypto helpers ---
function unpackJs(packed) {
  const s = String(packed || '');
  const m = /}\('(.*)',\s*(\d+),\s*(\d+),\s*'([^']*)'\.split\('\|'\)/s.exec(s);
  if (!m) return '';
  let [, p, aStr, cStr, kStr] = m;
  const a = parseInt(aStr, 10);
  let c = parseInt(cStr, 10);
  if (!Number.isFinite(a) || a < 2 || a > 62 || c > 20000) return '';
  const k = kStr.split('|');
  const e = (n) => (n < a ? '' : e(parseInt(n / a, 10))) + ((n = n % a) > 35 ? String.fromCharCode(n + 29) : n.toString(36));
  while (c--) {
    if (k[c]) p = p.replace(new RegExp('\\b' + e(c) + '\\b', 'g'), k[c]);
  }
  return p;
}

function decryptAESCryptoJS(encryptedBase64, passphrase) {
  const data = Buffer.from(String(encryptedBase64), 'base64');
  if (data.subarray(0, 8).toString('ascii') !== 'Salted__') return '';
  const salt = data.subarray(8, 16);
  const ciphertext = data.subarray(16);
  const pass = Buffer.from(String(passphrase), 'utf8');
  let derived = Buffer.alloc(0);
  let prev = Buffer.alloc(0);
  while (derived.length < 48) {
    prev = crypto.createHash('md5').update(Buffer.concat([prev, pass, salt])).digest();
    derived = Buffer.concat([derived, prev]);
  }
  const decipher = crypto.createDecipheriv('aes-256-cbc', derived.subarray(0, 32), derived.subarray(32, 48));
  return Buffer.concat([decipher.update(ciphertext), decipher.final()]).toString('utf8');
}

function cryptoHandler(text, ivHex, keyHex, encrypt) {
  const key = Buffer.from(String(keyHex), 'utf8');
  const iv = Buffer.from(String(ivHex), 'utf8');
  const algo = key.length === 16 ? 'aes-128-cbc' : key.length === 24 ? 'aes-192-cbc' : 'aes-256-cbc';
  if (encrypt) {
    const cipher = crypto.createCipheriv(algo, key, iv);
    return Buffer.concat([cipher.update(String(text), 'utf8'), cipher.final()]).toString('base64');
  }
  const decipher = crypto.createDecipheriv(algo, key, iv);
  return Buffer.concat([decipher.update(String(text), 'base64'), decipher.final()]).toString('utf8');
}

// Per-request preference storage prevents concurrent handleRequest() calls from clobbering each other.
const reqPrefsStore = new AsyncLocalStorage();
function isReservedPrefKey(key) {
  return typeof key === 'string' && key.startsWith('_');
}

const BLOCKED_BRIDGE_KEYS = new Set(['__proto__', 'constructor', 'prototype', 'process', 'globalThis', 'require', 'module', 'exports', 'child_process']);

function createHostDispatcher(table) {
  const success = value => JSON.stringify({ ok: true, value });
  const failure = err => {
    try { return JSON.stringify({ ok: false, error: String(err?.message ?? err) }); }
    catch { return '{"ok":false,"error":"Bridge failed"}'; }
  };
  const call = (key, reply, ...args) => {
    try {
      if (typeof key !== 'string' || BLOCKED_BRIDGE_KEYS.has(key) || !Object.hasOwn(table, key)) {
        throw new Error('Blocked bridge call');
      }
      const value = table[key](...args);
      if (!reply) return success(value);
      Promise.resolve(value).then(success).catch(failure).then(reply);
    } catch (err) {
      if (reply) reply(failure(err));
      else return failure(err);
    }
  };
  Object.setPrototypeOf(call, null);
  return call;
}

function registerDOMBridge(table, docMap) {
  const getDoc = (token) => docMap.get(token);
  const allocNode = (st, el) => {
    if (!el) return -1;
    let id = st.elIds.get(el);
    if (id === undefined) {
      id = st.nodes.length;
      st.nodes.push(el);
      st.elIds.set(el, id);
    }
    return id;
  };
  const getNode = (st, id) => (st && id >= 0 ? st.nodes[id] : null);
  const attrOf = (st, el, name) => {
    if (!el) return null;
    const v = st.$(el).attr(String(name));
    return v === undefined ? null : String(v);
  };
  const getSrcOf = (st, el) =>
    attrOf(st, el, 'data-original') || attrOf(st, el, 'data-src') || attrOf(st, el, 'data-lazy-src') ||
    attrOf(st, el, 'src') || firstSrcsetUrl(attrOf(st, el, 'data-srcset') || attrOf(st, el, 'srcset')) || '';

  table['dom.create'] = (docKey, html) => {
    const $ = cheerio.load(String(html || ''));
    docMap.set(docKey, { $, nodes: [], elIds: new WeakMap() });
    return true;
  };
  table['dom.rootText'] = (k) => { const st = getDoc(k); return st ? st.$.root().text() : ''; };
  table['dom.outerHtml'] = (k) => { const st = getDoc(k); return st ? st.$.html() : ''; };
  table['dom.title'] = (k) => { const st = getDoc(k); return st ? st.$('title').text() || '' : ''; };
  table['dom.part'] = (k, kind) => {
    const st = getDoc(k);
    if (!st) return -1;
    const el = kind === 'body' ? (st.$('body')[0] || st.$.root()[0])
      : kind === 'head' ? st.$('head')[0]
      : (st.$('html')[0] || st.$.root()[0]);
    return allocNode(st, el);
  };
  table['dom.select'] = (k, sel, all) => {
    const st = getDoc(k);
    if (!st || !sel) return all ? '[]' : -1;
    try {
      if (!all) return allocNode(st, st.$(sel)[0]);
      const ids = [];
      st.$(sel).each((_, n) => ids.push(allocNode(st, n)));
      return JSON.stringify(ids);
    } catch { return all ? '[]' : -1; }
  };
  table['el.prop'] = (k, id, prop) => {
    const st = getDoc(k);
    const el = getNode(st, id);
    if (!el) return '';
    switch (prop) {
      case 'text': return st.$(el).text();
      case 'innerHtml': return st.$(el).html() || '';
      case 'outerHtml': return st.$.html(el) || '';
      case 'localName': return el.name ? String(el.name) : '';
      case 'tagName': return el.name ? String(el.name).toUpperCase() : '';
      case 'className': return attrOf(st, el, 'class') || '';
      case 'getSrc': return getSrcOf(st, el);
      case 'getDataSrc': return attrOf(st, el, 'data-src') || getSrcOf(st, el);
      case 'getImg': {
        if (String(el.name || '').toLowerCase() === 'img') return getSrcOf(st, el);
        const img = st.$(el).find('img')[0];
        return img ? getSrcOf(st, img) : '';
      }
      case 'getHref': {
        const h = attrOf(st, el, 'href');
        if (h) return h;
        const a = st.$(el).find('a')[0];
        return a ? (attrOf(st, a, 'href') || '') : '';
      }
      case 'attributes':
        return JSON.stringify(Object.entries(el.attribs || {}).map(([name, value]) => ({ name, value: String(value ?? '') })));
      default: return '';
    }
  };
  table['el.setProp'] = (k, id, prop, val) => {
    const st = getDoc(k);
    const el = getNode(st, id);
    if (!el) return;
    if (prop === 'text') st.$(el).text(String(val ?? ''));
    else if (prop === 'innerHtml') st.$(el).html(String(val ?? ''));
  };
  table['el.attr'] = (k, id, name) => attrOf(getDoc(k), getNode(getDoc(k), id), name);
  table['el.setAttr'] = (k, id, name, val) => { const st = getDoc(k); const el = getNode(st, id); if (el) st.$(el).attr(String(name), String(val)); };
  table['el.rmAttr'] = (k, id, name) => { const st = getDoc(k); const el = getNode(st, id); if (el) st.$(el).removeAttr(String(name)); };
  table['el.remove'] = (k, id) => { const st = getDoc(k); const el = getNode(st, id); if (el) st.$(el).remove(); };
  table['el.rel'] = (k, id, kind, sel) => {
    const st = getDoc(k);
    const el = getNode(st, id);
    if (!el) return (kind === 'children' || kind === 'select') ? '[]' : -1;
    try {
      if (kind === 'next') return allocNode(st, st.$(el).next()[0]);
      if (kind === 'prev') return allocNode(st, st.$(el).prev()[0]);
      if (kind === 'first') return allocNode(st, st.$(el).find(sel)[0]);
      if (kind === 'closest') return allocNode(st, st.$(el).closest(sel)[0]);
      const ids = [];
      const col = kind === 'children' ? st.$(el).children() : st.$(el).find(sel);
      col.each((_, n) => ids.push(allocNode(st, n)));
      return JSON.stringify(ids);
    } catch { return (kind === 'children' || kind === 'select') ? '[]' : -1; }
  };
  table['el.clone'] = (k, id, newDocKey) => {
    const st = getDoc(k);
    const el = getNode(st, id);
    if (!el) return -1;
    const $2 = cheerio.load(st.$.html(el), null, false);
    const st2 = { $: $2, nodes: [], elIds: new WeakMap() };
    docMap.set(newDocKey, st2);
    return allocNode(st2, $2.root().children()[0] || $2.root()[0]);
  };
}

function registerUrlAndEncodingBridge(table) {
  table['url.parse'] = (input, base) => {
    const u = base !== undefined ? new URL(String(input), String(base)) : new URL(String(input));
    return JSON.stringify({
      href: u.href, origin: u.origin, protocol: u.protocol, hostname: u.hostname,
      host: u.host, port: u.port, pathname: u.pathname, search: u.search, hash: u.hash,
    });
  };
  table['usp.op'] = (init, opsJson) => {
    const p = new URLSearchParams(init !== undefined ? String(init) : undefined);
    for (const [op, k, v] of JSON.parse(opsJson || '[]')) {
      if (op === 'append') p.append(k, v);
      else if (op === 'set') p.set(k, v);
      else if (op === 'delete') p.delete(k);
    }
    return p.toString();
  };
  table['enc.b64enc'] = (s) => Buffer.from(String(s), 'binary').toString('base64');
  table['enc.b64dec'] = (s) => Buffer.from(String(s), 'base64').toString('binary');
  table['enc.utf8enc'] = (s) => JSON.stringify(Array.from(new TextEncoder().encode(String(s))));
  table['enc.utf8dec'] = (cs, arrJson) => new TextDecoder(String(cs || 'utf-8'), { fatal: false }).decode(Uint8Array.from(JSON.parse(arrJson)));
}

// Pure VM-realm bootstrap source: captures hostCall in closure, deletes global reference,
// and exposes VM-owned classes/functions so .constructor.constructor cannot reach host Function.
const VM_BOOTSTRAP_SRC = `
(() => {
  const dispatch = globalThis.__hostCall;
  function unwrap(raw) {
    const res = parse(raw);
    if (!res.ok) throw new Error(res.error);
    return res.value;
  }
  const __call = (key, ...args) => unwrap(dispatch(key, null, ...args));
  const __asyncCall = async (key, ...args) =>
    unwrap(await new Promise(resolve => dispatch(key, resolve, ...args)));
  delete globalThis.__hostCall;
  const parse = JSON.parse;
  const strfy = JSON.stringify;

  globalThis.console = Object.assign(Object.create(null), {
    log: (...a) => __call('console', 'log', a.map(String).join(' ')),
    warn: (...a) => __call('console', 'warn', a.map(String).join(' ')),
    error: (...a) => __call('console', 'error', a.map(String).join(' ')),
  });
  globalThis.atob = (s) => __call('enc.b64dec', s);
  globalThis.btoa = (s) => __call('enc.b64enc', s);

  class URLSearchParams {
    constructor(init) {
      this._ops = [];
      this._init = init === undefined ? '' : typeof init === 'string' ? init
        : Array.isArray(init) ? init.map(([k, v]) => encodeURIComponent(k) + '=' + encodeURIComponent(v)).join('&')
        : Object.entries(init || {}).map(([k, v]) => encodeURIComponent(k) + '=' + encodeURIComponent(v)).join('&');
    }
    append(k, v) { this._ops.push(['append', String(k), String(v)]); }
    set(k, v) { this._ops.push(['set', String(k), String(v)]); }
    delete(k) { this._ops.push(['delete', String(k), '']); }
    toString() { return __call('usp.op', this._init, strfy(this._ops)); }
  }
  class URL {
    constructor(input, base) {
      const o = parse(__call('url.parse', input, base));
      Object.assign(this, o);
      this.searchParams = new URLSearchParams(o.search);
    }
    toString() { return this.href; }
    toJSON() { return this.href; }
  }
  class TextEncoder {
    encode(s) { return Uint8Array.from(parse(__call('enc.utf8enc', s ?? ''))); }
  }
  class TextDecoder {
    constructor(label = 'utf-8') { this.encoding = String(label || 'utf-8'); }
    decode(buf) { return __call('enc.utf8dec', this.encoding, strfy(Array.from(buf ? new Uint8Array(buf.buffer || buf, buf.byteOffset || 0, buf.byteLength || buf.length || 0) : []))); }
  }
  globalThis.URL = URL;
  globalThis.URLSearchParams = URLSearchParams;
  globalThis.TextEncoder = TextEncoder;
  globalThis.TextDecoder = TextDecoder;

  class VNodeBase {
    constructor(doc, id) { this._d = doc; this._i = id; }
    _wrap(id) { return id >= 0 ? new this.constructor(this._d, id) : null; }
    _wrapList(json) { return parse(json).map((id) => new this.constructor(this._d, id)); }
  }
  class MElement extends VNodeBase {
    get text() { return __call('el.prop', this._d, this._i, 'text'); }
    get innerHtml() { return __call('el.prop', this._d, this._i, 'innerHtml'); }
    get outerHtml() { return __call('el.prop', this._d, this._i, 'outerHtml'); }
    get className() { return __call('el.prop', this._d, this._i, 'className'); }
    get localName() { return __call('el.prop', this._d, this._i, 'localName'); }
    get getSrc() { return __call('el.prop', this._d, this._i, 'getSrc'); }
    get getDataSrc() { return __call('el.prop', this._d, this._i, 'getDataSrc'); }
    get getImg() { return __call('el.prop', this._d, this._i, 'getImg'); }
    get getHref() { return __call('el.prop', this._d, this._i, 'getHref'); }
    get children() { return this._wrapList(__call('el.rel', this._d, this._i, 'children', '')); }
    get nextElementSibling() { return this._wrap(__call('el.rel', this._d, this._i, 'next', '')); }
    get previousElementSibling() { return this._wrap(__call('el.rel', this._d, this._i, 'prev', '')); }
    attr(n) { const v = __call('el.attr', this._d, this._i, n); return v === null ? '' : v; }
    hasAttr(n) { return __call('el.attr', this._d, this._i, n) !== null; }
    select(s) { return s ? this._wrapList(__call('el.rel', this._d, this._i, 'select', s)) : []; }
    selectFirst(s) { return s ? this._wrap(__call('el.rel', this._d, this._i, 'first', s)) : null; }
  }
  class MDocument {
    constructor(html) { this.raw = String(html || ''); __call('dom.create', this, this.raw); }
    get text() { return __call('dom.rootText', this); }
    get outerHtml() { return __call('dom.outerHtml', this); }
    get body() { const id = __call('dom.part', this, 'body'); return id >= 0 ? new MElement(this, id) : null; }
    get head() { const id = __call('dom.part', this, 'head'); return id >= 0 ? new MElement(this, id) : null; }
    get documentElement() { const id = __call('dom.part', this, 'root'); return id >= 0 ? new MElement(this, id) : null; }
    select(s) { return s ? parse(__call('dom.select', this, s, true)).map((id) => new MElement(this, id)) : []; }
    selectFirst(s) { const id = s ? __call('dom.select', this, s, false) : -1; return id >= 0 ? new MElement(this, id) : null; }
    attr(n) { const d = this.documentElement; return d ? d.attr(n) : ''; }
    hasAttr(n) { const d = this.documentElement; return d ? d.hasAttr(n) : false; }
  }
  class VDomNode extends VNodeBase {
    get textContent() { return __call('el.prop', this._d, this._i, 'text'); }
    set textContent(v) { __call('el.setProp', this._d, this._i, 'text', v); }
    get innerText() { return this.textContent; }
    get innerHTML() { return __call('el.prop', this._d, this._i, 'innerHtml'); }
    set innerHTML(v) { __call('el.setProp', this._d, this._i, 'innerHtml', v); }
    get outerHTML() { return __call('el.prop', this._d, this._i, 'outerHtml'); }
    get tagName() { return __call('el.prop', this._d, this._i, 'tagName'); }
    get children() { return this._wrapList(__call('el.rel', this._d, this._i, 'children', '')); }
    get attributes() { return parse(__call('el.prop', this._d, this._i, 'attributes')); }
    getAttribute(n) { return __call('el.attr', this._d, this._i, n); }
    setAttribute(n, v) { __call('el.setAttr', this._d, this._i, n, v); }
    removeAttribute(n) { __call('el.rmAttr', this._d, this._i, n); }
    hasAttribute(n) { return this.getAttribute(n) !== null; }
    querySelector(s) { return s ? this._wrap(__call('el.rel', this._d, this._i, 'first', s)) : null; }
    querySelectorAll(s) { return s ? this._wrapList(__call('el.rel', this._d, this._i, 'select', s)) : []; }
    closest(s) { return s ? this._wrap(__call('el.rel', this._d, this._i, 'closest', s)) : null; }
    cloneNode() { const nd = {}; const id = __call('el.clone', this._d, this._i, nd); return new VDomNode(nd, id); }
    remove() { __call('el.remove', this._d, this._i); }
  }
  class VDomDocument {
    constructor(html) { this.readyState = 'complete'; __call('dom.create', this, String(html || '')); }
    get documentElement() { return new VDomNode(this, __call('dom.part', this, 'root')); }
    get body() { return new VDomNode(this, __call('dom.part', this, 'body')); }
    get head() { const id = __call('dom.part', this, 'head'); return id >= 0 ? new VDomNode(this, id) : null; }
    get title() { return __call('dom.title', this); }
    querySelector(s) { const id = s ? __call('dom.select', this, s, false) : -1; return id >= 0 ? new VDomNode(this, id) : null; }
    querySelectorAll(s) { return s ? parse(__call('dom.select', this, s, true)).map((id) => new VDomNode(this, id)) : []; }
  }
  globalThis.__crInstallPlugin = () => {
    class MProvider {
      constructor() { this.source = parse(__call('source.meta')); }
      get supportsLatest() { return true; }
      getHeaders() { return {}; }
      getSourcePreferences() { return []; }
      cleanHtmlContent(h) { return h; }
    }
    class SharedPreferences {
      get(k) { const r = __call('prefs.get', String(k)); return r === undefined ? '' : parse(r); }
      getString(k, d) { const v = this.get(k); return v === undefined || v === null || v === '' ? d : String(v); }
      setString(k, v) { __call('prefs.set', String(k), String(v)); }
    }
    class Client {
      constructor(reqcopyWith) { this.reqcopyWith = reqcopyWith || {}; }
      async _req(method, url, headers = {}, body = undefined) {
        const resJson = await __asyncCall('http.req', strfy({
          method, url: String(url), headers: headers || {}, body,
          followRedirects: this.reqcopyWith.followRedirects !== false,
        }));
        return parse(resJson);
      }
      get(u, h) { return this._req('GET', u, h); }
      post(u, h, b) { return this._req('POST', u, h, b); }
      head(u, h) { return this._req('HEAD', u, h); }
      put(u, h, b) { return this._req('PUT', u, h, b); }
      delete(u, h, b) { return this._req('DELETE', u, h, b); }
    }
    globalThis.MProvider = MProvider;
    globalThis.Client = Client;
    globalThis.Document = MDocument;
    globalThis.SharedPreferences = SharedPreferences;
    globalThis.setTimeout = (fn, ms, ...a) => __call('timer.set', false, fn, ms, a);
    globalThis.clearTimeout = (id) => __call('timer.clear', id);
    globalThis.unpackJs = (s) => __call('util.unpack', s);
    globalThis.unpackJsAndCombine = (s) => __call('util.unpack', s);
    globalThis.decryptAESCryptoJS = (e, p) => __call('util.aes', e, p);
    globalThis.cryptoHandler = (t, iv, k, enc) => __call('util.crypto', t, iv, k, Boolean(enc));
    globalThis.parseDates = (list) => parse(__call('util.dates', strfy(Array.isArray(list) ? list : [])));
    globalThis.evaluateJavascriptViaWebview = async (u, h, s, t) => __asyncCall('wv.eval', String(u), strfy(h || {}), strfy(s || []), t);
  };
  globalThis.__crInstallWebview = (locJson, ua) => {
    class DOMParser { parseFromString(html) { return new VDomDocument(html); } }
    const makeResp = (o) => {
      const hdrs = Object.create(null);
      for (const [k, v] of Object.entries(o.headers || {})) hdrs[k.toLowerCase()] = v;
      return {
        ok: o.status >= 200 && o.status < 300, status: o.status, statusText: o.statusText || '', url: o.url || '',
        headers: { get: (n) => hdrs[String(n || '').toLowerCase()] ?? null },
        text: async () => o.text || '',
        json: async () => parse(o.text || 'null'),
      };
    };
    const winObj = Object.create(null);
    Object.assign(winObj, {
      location: Object.assign(Object.create(null), parse(locJson)),
      navigator: Object.assign(Object.create(null), { userAgent: ua, platform: 'Win32', language: 'zh-TW' }),
      document: new VDomDocument(__call('wv.html')),
      DOMParser,
      fetch: async (input, init = {}) => makeResp(parse(await __asyncCall('wv.fetch', String(input), strfy({
        method: init.method, headers: init.headers || {}, body: init.body, redirect: init.redirect,
      })))),
      setTimeout: (fn, ms, ...a) => __call('timer.set', false, fn, ms, a),
      setInterval: (fn, ms, ...a) => __call('timer.set', true, fn, ms, a),
      clearTimeout: (id) => __call('timer.clear', id),
      clearInterval: (id) => __call('timer.clear', id),
      console: globalThis.console,
      flutter_inappwebview: Object.assign(Object.create(null), {
        callHandler: (name, payload) => { __call('wv.reply', String(name), typeof payload === 'string' ? payload : strfy(payload)); return Promise.resolve(); },
      }),
    });
    Object.assign(globalThis, winObj);
    globalThis.window = globalThis;
    globalThis.self = globalThis;
  };
})();
`;

function createTimerRegistry(signal) {
  const timers = new Map();
  let seq = 1;
  return {
    set(repeat, fn, delay, args = []) {
      if (signal?.aborted || typeof fn !== 'function') return 0;
      const id = seq++;
      const t = (repeat ? setInterval : setTimeout)(() => {
        if (!repeat) timers.delete(id);
        try { fn(...args); } catch {}
      }, Math.max(0, Number(delay) || 0));
      timers.set(id, { t, repeat });
      return id;
    },
    clear(id) {
      const ent = timers.get(id);
      if (!ent) return;
      timers.delete(id);
      (ent.repeat ? clearInterval : clearTimeout)(ent.t);
    },
    clearAll() {
      for (const { t, repeat } of timers.values()) (repeat ? clearInterval : clearTimeout)(t);
      timers.clear();
    },
  };
}

function createVirtualWebview(cookieJar, fallbackPrefs, baseUrl, fetchImpl = fetch) {
  return async function evaluateJavascriptViaWebview(targetUrl, headers = {}, scripts = [], timeoutSec = 25) {
    const prefsMap = reqPrefsStore.getStore()?.prefs || fallbackPrefs || {};
    const ua = prefsMap._userAgent || DEFAULT_UA;
    const ctrl = new AbortController();
    const t0 = setTimeout(() => ctrl.abort(), Math.min(Number(timeoutSec) || 25, 30) * 1000);
    let pageHtml = '';
    let finalUrl = targetUrl;
    try {
      const res = await publicFetch(
        targetUrl,
        { headers: buildRequestHeaders(prefsMap, baseUrl, targetUrl, headers), redirect: 'follow', signal: ctrl.signal },
        cookieJar,
        fetchImpl,
      );
      const buf = await readBodyWithLimit(res, undefined, ctrl);
      pageHtml = decodeBody(buf, res.headers.get('content-type') || '');
      finalUrl = res.url || targetUrl;
    } finally {
      clearTimeout(t0);
    }

    const timerReg = createTimerRegistry(ctrl.signal);
    try {
      const parsedUrl = new URL(finalUrl);
      let resolved = false;
      let resolveResp;
      const respPromise = new Promise((res) => {
        resolveResp = (val) => {
          if (!resolved) {
            resolved = true;
            res(val);
          }
        };
      });

      const table = Object.create(null);
      const docMap = new WeakMap();
      registerDOMBridge(table, docMap);
      registerUrlAndEncodingBridge(table);
      table['console'] = () => {};
      table['wv.html'] = () => pageHtml;
      table['wv.reply'] = (name, payload) => {
        if (name === 'setResponse') resolveResp(payload);
      };
      table['timer.set'] = (repeat, fn, ms, args) => timerReg.set(repeat, fn, ms, args);
      table['timer.clear'] = (id) => timerReg.clear(id);
      table['wv.fetch'] = async (input, initJson) => {
        const init = JSON.parse(initJson || '{}');
        const absUrl = new URL(input, finalUrl).href;
        const mergedHeaders = buildRequestHeaders(prefsMap, baseUrl, absUrl, init.headers || {});
        if (!Object.keys(mergedHeaders).some((k) => k.toLowerCase() === 'referer')) {
          mergedHeaders['Referer'] = parsedUrl.origin + '/';
        }
        const res = await publicFetch(
          absUrl,
          {
            method: init.method || 'GET',
            body: init.body,
            headers: mergedHeaders,
            redirect: init.redirect || 'follow',
            signal: AbortSignal.any([ctrl.signal, AbortSignal.timeout(15000)]),
          },
          cookieJar,
          fetchImpl,
        );
        const buf = await readBodyWithLimit(res, undefined, ctrl);
        const outHeaders = {};
        res.headers.forEach((v, k) => {
          if (k.toLowerCase() !== 'set-cookie') outHeaders[k] = v;
        });
        return JSON.stringify({
          status: res.status,
          statusText: res.statusText,
          url: res.url || absUrl,
          headers: outHeaders,
          text: decodeBody(buf, res.headers.get('content-type') || ''),
        });
      };

      const sandbox = Object.create(null);
      sandbox.__hostCall = createHostDispatcher(table);
      const wCtx = vm.createContext(sandbox);
      vm.runInContext(VM_BOOTSTRAP_SRC, wCtx, { timeout: 3000 });
      const locJson = JSON.stringify({
        href: parsedUrl.href, origin: parsedUrl.origin, protocol: parsedUrl.protocol,
        hostname: parsedUrl.hostname, host: parsedUrl.host, pathname: parsedUrl.pathname,
        search: parsedUrl.search, hash: parsedUrl.hash,
      });
      vm.runInContext(`globalThis.__crInstallWebview(${JSON.stringify(locJson)}, ${JSON.stringify(ua)}); delete globalThis.__crInstallPlugin; delete globalThis.__crInstallWebview;`, wCtx, { timeout: 2000 });

      const scriptList = Array.isArray(scripts) ? scripts : [String(scripts || '')];
      for (const sc of scriptList) {
        if (!sc) continue;
        try {
          const ret = vm.runInContext(sc, wCtx, { timeout: 10000 });
          if (ret && typeof ret.then === 'function') ret.catch(() => {});
        } catch {}
      }

      const waitMs = Math.min(Math.max(Number(timeoutSec) || 15, 5), 25) * 1000;
      let raceTimer;
      try {
        const out = await Promise.race([
          respPromise,
          new Promise((_, rej) => {
            raceTimer = setTimeout(
              () => rej(new Error('此來源觸發 Cloudflare / 瀏覽器驗證，請點 ⚙ Cookie 貼上瀏覽器 Cookie')),
              waitMs,
            );
          }),
        ]);
        return String(out ?? '');
      } finally {
        clearTimeout(raceTimer);
      }
    } finally {
      ctrl.abort();
      timerReg.clearAll();
    }
  };
}

// --- Plugin Cache ---
const pluginCache = new Map();

function normalizePrefsForSource(sourceMeta, prefs) {
  const copy = { ...(prefs || {}) };
  if (String(sourceMeta.id) === '1827634465' && !copy.domain) copy.domain = '18comic.ink';
  return copy;
}

export function loadPlugin(sourceMeta, code, savedPrefs, fetchImpl = fetch) {
  const fallbackPrefs = normalizePrefsForSource(sourceMeta, savedPrefs);
  const cookieJar = new CookieJar();
  const virtualWebview = createVirtualWebview(cookieJar, fallbackPrefs, sourceMeta.baseUrl, fetchImpl);
  const timerReg = createTimerRegistry(null);
  let defaultPrefLookup = null;

  const table = Object.create(null);
  const docMap = new WeakMap();
  registerDOMBridge(table, docMap);
  registerUrlAndEncodingBridge(table);

  table['console'] = (level, msg) => {
    const pfx = level === 'warn' ? '[plugin:warn]' : level === 'error' ? '[plugin:err]' : '[plugin]';
    console.error(pfx, msg);
  };
  table['source.meta'] = () => JSON.stringify(sourceMeta);
  table['prefs.get'] = (key) => {
    if (isReservedPrefKey(key)) return undefined;
    const activePrefs = reqPrefsStore.getStore()?.prefs || fallbackPrefs;
    if (Object.hasOwn(activePrefs, key)) return JSON.stringify(activePrefs[key]);
    if (defaultPrefLookup && Object.hasOwn(defaultPrefLookup, key)) return JSON.stringify(defaultPrefLookup[key]);
    return undefined;
  };
  table['prefs.set'] = (key, val) => {
    if (BLOCKED_BRIDGE_KEYS.has(key) || isReservedPrefKey(key)) return;
    const activePrefs = reqPrefsStore.getStore()?.prefs || fallbackPrefs;
    activePrefs[key] = String(val);
    reqPrefsStore.getStore()?.dirty.add(key);
  };
  table['timer.set'] = (repeat, fn, ms, args) => timerReg.set(repeat, fn, ms, args);
  table['timer.clear'] = (id) => timerReg.clear(id);
  table['util.unpack'] = unpackJs;
  table['util.aes'] = decryptAESCryptoJS;
  table['util.crypto'] = cryptoHandler;
  table['util.dates'] = (listJson) => {
    const list = JSON.parse(listJson || '[]');
    return JSON.stringify(Array.isArray(list) ? list.map((d) => String(Date.parse(d) || Date.now())) : []);
  };
  table['wv.eval'] = (u, hJson, sJson, t) => virtualWebview(u, JSON.parse(hJson || '{}'), JSON.parse(sJson || '[]'), t);
  table['http.req'] = async (reqJson) => {
    const activePrefs = reqPrefsStore.getStore()?.prefs || fallbackPrefs;
    const { method, url, headers, body, followRedirects } = JSON.parse(reqJson);
    const merged = buildRequestHeaders(activePrefs, sourceMeta.baseUrl, url, headers || {});
    let reqBody;
    if (body !== undefined && body !== null && method !== 'GET' && method !== 'HEAD') {
      if (typeof body === 'string') {
        reqBody = body;
      } else if (typeof body === 'object') {
        const ctKey = Object.keys(merged).find((k) => k.toLowerCase() === 'content-type');
        const ctVal = ctKey ? merged[ctKey].toLowerCase() : '';
        if (ctVal.includes('application/json')) {
          reqBody = JSON.stringify(body);
        } else {
          const sp = new URLSearchParams();
          for (const [k, v] of Object.entries(body)) sp.append(k, String(v ?? ''));
          reqBody = sp.toString();
          if (!ctKey) merged['Content-Type'] = 'application/x-www-form-urlencoded';
        }
      }
    }
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 25000);
    try {
      const res = await publicFetch(
        url,
        { method, headers: merged, body: reqBody, redirect: followRedirects === false ? 'manual' : 'follow', signal: controller.signal },
        cookieJar,
        fetchImpl,
      );
      const buf = await readBodyWithLimit(res, undefined, controller);
      const respHeaders = {};
      res.headers.forEach((v, k) => {
        if (k.toLowerCase() !== 'set-cookie') respHeaders[k] = v;
      });
      const visibleHeaders = Object.fromEntries(Object.entries(merged).filter(
        ([k]) => !['cookie', 'authorization', 'proxy-authorization'].includes(k.toLowerCase()),
      ));
      return JSON.stringify({
        body: decodeBody(buf, res.headers.get('content-type') || ''),
        statusCode: res.status,
        headers: respHeaders,
        request: { url: res.url || url, headers: visibleHeaders },
      });
    } finally {
      clearTimeout(timeout);
    }
  };

  const sandbox = Object.create(null);
  sandbox.__hostCall = createHostDispatcher(table);
  const context = vm.createContext(sandbox);
  const parseParams = vm.runInContext("JSON.parse", context);
  vm.runInContext(VM_BOOTSTRAP_SRC, context, { timeout: 3000 });
  vm.runInContext(
    `globalThis.__crInstallPlugin(); delete globalThis.__crInstallPlugin; delete globalThis.__crInstallWebview; (${installStringHelpers.toString()})(String.prototype);`,
    context,
    { timeout: 3000 },
  );
  vm.runInContext(`${code}\n;globalThis.__ext = new DefaultExtension();`, context, {
    filename: `${sourceMeta.name || 'plugin'}.js`,
    timeout: 8000,
  });

  const ext = context.__ext;
  if (!ext) throw new Error('plugin did not define DefaultExtension');

  defaultPrefLookup = {};
  try {
    const defs = ext.getSourcePreferences ? ext.getSourcePreferences() : [];
    for (const d of defs || []) {
      if (!d || !d.key) continue;
      if (d.listPreference && Array.isArray(d.listPreference.entryValues)) {
        defaultPrefLookup[d.key] = d.listPreference.entryValues[d.listPreference.valueIndex || 0] ?? '';
      } else if (d.switchPreferenceCompat) {
        defaultPrefLookup[d.key] = Boolean(d.switchPreferenceCompat.value);
      } else if (d.editTextPreference) {
        defaultPrefLookup[d.key] = d.editTextPreference.value ?? '';
      } else if (d.multiSelectListPreference) {
        defaultPrefLookup[d.key] = d.multiSelectListPreference.values ?? [];
      }
    }
  } catch {}

  return { ext, cookieJar, parseParams };
}

// --- Linovelib (1827634460) Pure-HTTP Dual-Layer Search (Disk-cached 24h) ---
const LV_INDEX_FILE = path.resolve(process.env.DATA_DIR || 'data', 'linovelib_index.json');
let lvIndexCache = { fetchedAt: 0, items: [] };
let lvIndexInflight;

async function loadLinovelibIndexFromDisk() {
  if (lvIndexCache.items.length > 0) return;
  try {
    const parsed = JSON.parse(await fs.promises.readFile(LV_INDEX_FILE, 'utf8'));
    if (parsed && Array.isArray(parsed.items) && parsed.items.length > 0) lvIndexCache = parsed;
  } catch {}
}

function getLinovelibHotIndex() {
  return (lvIndexInflight ??= refreshHotIndex().finally(() => { lvIndexInflight = null; }));
}

async function refreshHotIndex() {
  await loadLinovelibIndexFromDisk();
  const now = Date.now();
  if (lvIndexCache.items.length > 0 && now - lvIndexCache.fetchedAt < 24 * 60 * 60 * 1000) {
    return lvIndexCache.items;
  }
  const urls = [
    ...Array.from({ length: 8 }, (_, i) => `https://tw.linovelib.com/top/allvisit/${i + 1}.html`),
    'https://tw.linovelib.com/top/lastupdate/1.html',
    'https://tw.linovelib.com/top/lastupdate/2.html',
  ];
  const map = new Map();
  for (let i = 0; i < urls.length; i += 2) {
    if (i) await new Promise((r) => setTimeout(r, 350));
    await Promise.all(urls.slice(i, i + 2).map(async (u) => {
      try {
        const res = await publicFetch(u, { headers: { 'User-Agent': DEFAULT_UA }, signal: AbortSignal.timeout(12000) });
        if (!res.ok) return res.body?.cancel();
        const $ = cheerio.load((await readBodyWithLimit(res)).toString());
        $('a[href*="/novel/"]').each((_, el) => {
          const m = /\/novel\/(\d+)\.html$/.exec($(el).attr('href') || '');
          if (!m || map.has(m[1])) return;
          const name = ($(el).find('h4, .book-title').text() || $(el).attr('title') || $(el).text() || '').trim();
          if (name && name.length >= 2) map.set(m[1], name);
        });
      } catch {}
    }));
  }
  const items = Array.from(map.entries(), ([id, name]) => ({ id, name }));
  if (items.length > 0) {
    lvIndexCache = { fetchedAt: now, items };
    try {
      await fs.promises.mkdir(path.dirname(LV_INDEX_FILE), { recursive: true });
      const tmp = LV_INDEX_FILE + '.' + process.pid + '.tmp';
      await fs.promises.writeFile(tmp, JSON.stringify(lvIndexCache));
      await fs.promises.rename(tmp, LV_INDEX_FILE);
    } catch {}
  }
  return lvIndexCache.items;
}

async function searchLinovelibPureHTTP(query, ext) {
  const q = String(query || '').trim();
  if (!q) return { list: [], hasNextPage: false };
  const directMatch = /^\d+$/.test(q) ? q : (/linovelib\.com\/novel\/(\d+)/i.exec(q) || [])[1];
  if (directMatch) {
    const link = `https://tw.linovelib.com/novel/${directMatch}.html`;
    const detail = await ext.getDetail(link);
    return { list: [{ name: detail.name, link, imageUrl: detail.imageUrl }], hasNextPage: false };
  }
  const results = new Map();
  const addItem = (id, rawName) => {
    if (!id || results.has(id)) return;
    const cleanName = String(rawName || '')
      .replace(/小說線上看.*$/i, '').replace(/小说在线看.*$/i, '')
      .replace(/\s*[-_－|｜]\s*(?:嗶哩輕小說|哔哩轻小说|輕小說|轻小说|小說目錄|目录).*$/i, '').trim();
    if (!cleanName) return;
    results.set(id, {
      name: cleanName,
      link: `https://tw.linovelib.com/novel/${id}.html`,
      imageUrl: `https://tw.linovelib.com/files/article/image/${Math.floor(Number(id) / 1000)}/${id}/${id}s.jpg`,
    });
  };

  await Promise.all([
    (async () => {
      try {
        const u = 'https://html.duckduckgo.com/html/?q=' + encodeURIComponent('site:linovelib.com/novel ' + q);
        const res = await publicFetch(u, { signal: AbortSignal.timeout(10000), headers: { 'User-Agent': DEFAULT_UA, 'Accept-Language': 'zh-TW,zh;q=0.9' } });
        if (res.status !== 200) return res.body?.cancel();
        const $ = cheerio.load((await readBodyWithLimit(res)).toString());
        $('a.result__a').each((_, el) => {
          let href = $(el).attr('href') || '';
          const uddg = /[?&]uddg=([^&]+)/.exec(href);
          if (uddg) try { href = decodeURIComponent(uddg[1]); } catch {}
          const m = /linovelib\.com\/novel\/(\d+)(?:\.html|\/)/i.exec(href);
          if (m) addItem(m[1], $(el).text());
        });
      } catch {}
    })(),
    (async () => {
      try {
        const tokens = q.toLowerCase().split(/\s+/).filter(Boolean);
        for (const it of await getLinovelibHotIndex()) {
          const lower = it.name.toLowerCase();
          if (tokens.every((tk) => lower.includes(tk))) addItem(it.id, it.name);
        }
      } catch {}
    })(),
  ]);
  return { list: Array.from(results.values()), hasNextPage: false };
}

export async function handleRequest(req) {
  const { action, source, code, prefs } = req;
  const cacheKey = `${source.id}:${source.version || ''}`;
  let entry = pluginCache.get(cacheKey);
  if (!entry) {
    if (!code) throw new Error('CODE_REQUIRED');
    const maxCached = typeof code === 'string' && code.length > 400000 ? 0 : 1;
    while (pluginCache.size > maxCached) {
      pluginCache.delete(pluginCache.keys().next().value);
    }
    entry = loadPlugin(source, code, prefs);
    pluginCache.set(cacheKey, entry);
  }
  const { ext, parseParams } = entry;
  const params = parseParams(JSON.stringify(req.params || {}));
  if (!params.filters) params.filters = parseParams('[]');
  // Isolate prefs per request via AsyncLocalStorage so concurrent calls never race on shared state.
  const reqPrefs = normalizePrefsForSource(source, prefs);
  const dirty = new Set();
  const visiblePrefs = () => Object.fromEntries(Array.from(dirty, key => [key, reqPrefs[key]]));

  return reqPrefsStore.run({ prefs: reqPrefs, dirty }, async () => {
    switch (action) {
      case 'popular':
        return { data: await ext.getPopular(params.page || 1), prefs: visiblePrefs() };
      case 'latest':
        return {
          data: typeof ext.getLatestUpdates === 'function'
            ? await ext.getLatestUpdates(params.page || 1)
            : await ext.getPopular(params.page || 1),
          prefs: visiblePrefs(),
        };
      case 'search':
        return {
          data: String(source.id) === '1827634460'
            ? await searchLinovelibPureHTTP(params.query || '', ext)
            : await ext.search(params.query || '', params.page || 1, params.filters),
          prefs: visiblePrefs(),
        };
      case 'detail':
        return { data: await ext.getDetail(params.url), prefs: visiblePrefs() };
      case 'pages': {
        const raw = await ext.getPageList(params.url);
        const pages = (raw || []).map((item, idx) => (typeof item === 'string'
          ? { index: idx, url: item, headers: ext.getHeaders ? ext.getHeaders(item) : {} }
          : { index: idx, url: item.url || '', headers: item.headers || (ext.getHeaders ? ext.getHeaders(item.url || '') : {}) }));
        return { data: pages, prefs: visiblePrefs() };
      }
      case 'chapterHtml': {
        let html = await ext.getHtmlContent(params.name || '', params.url);
        if (typeof ext.cleanHtmlContent === 'function' && typeof html === 'string') {
          try { html = await ext.cleanHtmlContent(html); } catch {}
        }
        return { data: { html: String(html || ''), headers: ext.getHeaders ? ext.getHeaders(params.url) : {} }, prefs: visiblePrefs() };
      }
      case 'prefs':
        return { data: (typeof ext.getSourcePreferences === 'function' ? ext.getSourcePreferences() : []) || [], prefs: visiblePrefs() };
      default:
        throw new Error(`unknown action: ${action}`);
    }
  });
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  const running = new Set();
  async function processLine(line) {
    if (!line.trim()) return;
    let req;
    try {
      req = JSON.parse(line);
    } catch (e) {
      process.stdout.write(JSON.stringify({ id: 0, error: 'invalid json: ' + e.message }) + '\n');
      return;
    }
    try {
      const res = await handleRequest(req);
      process.stdout.write(JSON.stringify({ id: req.id, ok: true, ...res }) + '\n');
    } catch (e) {
      process.stdout.write(JSON.stringify({ id: req.id, ok: false, error: e && e.message ? String(e.message) : String(e) }) + '\n');
    }
  }
  for await (const line of rl) {
    if (running.size >= 3) await Promise.race(running);
    const task = processLine(line).finally(() => running.delete(task));
    running.add(task);
  }
  await Promise.all(running);
}
