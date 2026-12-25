import * as cheerio from 'cheerio';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import vm from 'node:vm';
import dns from 'node:dns/promises';
import { BlockList, isIP } from 'node:net';
import { firstSrcsetUrl } from './srcset.mjs';
import { sourceCookie } from './cookie.mjs';

const undiciMod = await import('undici').catch(() => null);
const UndiciAgent = undiciMod?.Agent || null;

const blocked = new BlockList();
for (const cidr of ['0.0.0.0/8','10.0.0.0/8','100.64.0.0/10','127.0.0.0/8',
  '169.254.0.0/16','172.16.0.0/12','192.0.0.0/24','192.168.0.0/16',
  '198.18.0.0/15','224.0.0.0/3','2002::/16','2001::/32']) {
  const [addr, bits] = cidr.split('/');
  blocked.addSubnet(addr, Number(bits), isIP(addr) === 6 ? 'ipv6' : 'ipv4');
}
async function publicAddresses(host) {
  const addresses = await dns.lookup(host, {all:true});
  for (const {address, family} of addresses) {
    if ((family === 6 && !/^[23][0-9a-f]{3}:/i.test(address)) ||
        blocked.check(address, family === 6 ? 'ipv6' : 'ipv4')) throw new Error('Non-public destination');
  }
  return addresses;
}

// Validate the addresses actually used by the socket, including after DNS changes.
const dispatcher = UndiciAgent ? new UndiciAgent({ connect: {
  lookup(host, opts, cb) {
    publicAddresses(host).then(rows => opts.all ? cb(null, rows) : cb(null, rows[0].address, rows[0].family), cb);
  }
}}) : undefined;
async function publicFetch(input, options) {
  let url = new URL(input);
  const headers = new Headers(options.headers);
  for (let hop = 0; hop <= 8; hop++) {
    if (!['http:', 'https:'].includes(url.protocol)) throw new Error('Invalid protocol');
    await publicAddresses(url.hostname.replace(/^\[|\]$/g, ''));
    const res = await fetch(url, {...options, headers, dispatcher, redirect:'manual'});
    const location = res.headers.get('location');
    if (!location || ![301,302,303,307,308].includes(res.status) || options.redirect === 'manual') return res;
    await res.body?.cancel();
    if (options.redirect === 'error') throw new Error('Redirect blocked');
    const next = new URL(location, url);
    if (next.origin !== url.origin) {
      headers.delete('cookie');
      headers.delete('authorization');
    }
    if (res.status === 303 || (res.status <= 302 && options.method === 'POST')) {
      options = {...options, method:'GET', body:undefined};
      headers.delete('content-type');
      headers.delete('content-length');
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
    _cookieLogSeen.add(key);
    console.error(`[runner] host=${host} cookieSent=${sent} uaCustom=${Boolean(prefs && prefs._userAgent)}`);
  } catch {}
}

async function readBodyWithLimit(res, maxBytes = 8 * 1024 * 1024, controller) {
  const chunks = [];
  let size = 0;
  if (res.body) for await (const chunk of res.body) {
    size += chunk.byteLength;
    if (size > maxBytes) {
      controller?.abort();
      throw new Error('Response too large');
    }
    chunks.push(chunk);
  }
  return Buffer.concat(chunks, size);
}


const DEFAULT_UA =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

// --- String prototype extensions expected by Mangayomi JS plugins ---
function installStringHelpers(proto) {
  if (!proto.substringBefore) {
    Object.defineProperty(proto, 'substringBefore', {
      value(delim) {
        const i = this.indexOf(delim);
        return i === -1 ? String(this) : this.slice(0, i);
      },
      configurable: true,
    });
  }
  if (!proto.substringAfter) {
    Object.defineProperty(proto, 'substringAfter', {
      value(delim) {
        const i = this.indexOf(delim);
        return i === -1 ? '' : this.slice(i + delim.length);
      },
      configurable: true,
    });
  }
  if (!proto.substringBeforeLast) {
    Object.defineProperty(proto, 'substringBeforeLast', {
      value(delim) {
        const i = this.lastIndexOf(delim);
        return i === -1 ? String(this) : this.slice(0, i);
      },
      configurable: true,
    });
  }
  if (!proto.substringAfterLast) {
    Object.defineProperty(proto, 'substringAfterLast', {
      value(delim) {
        const i = this.lastIndexOf(delim);
        return i === -1 ? '' : this.slice(i + delim.length);
      },
      configurable: true,
    });
  }
  if (!proto.substringBetween) {
    Object.defineProperty(proto, 'substringBetween', {
      value(left, right) {
        const i = this.indexOf(left);
        if (i === -1) return '';
        const start = i + left.length;
        const j = this.indexOf(right, start);
        return j === -1 ? '' : this.slice(start, j);
      },
      configurable: true,
    });
  }
}

installStringHelpers(String.prototype);

// --- Mangayomi Document / Element DOM Bridge (backed by cheerio) ---

class MElement {
  constructor($, el) {
    this.$ = $;
    this.el = el;
  }
  get text() {
    return this.el ? this.$(this.el).text() : '';
  }
  get innerHtml() {
    return this.el ? this.$(this.el).html() || '' : '';
  }
  get outerHtml() {
    return this.el ? this.$.html(this.el) || '' : '';
  }
  get className() {
    return this.attr('class');
  }
  get localName() {
    return this.el && this.el.name ? String(this.el.name) : '';
  }
  get getSrc() {
    return this.attr('data-original') || this.attr('data-src') || this.attr('data-lazy-src') || this.attr('src') || firstSrcsetUrl(this.attr('data-srcset') || this.attr('srcset')) || '';
  }
  get getDataSrc() {
    return this.attr('data-src') || this.attr('data-original') || this.attr('data-lazy-src') || this.attr('src') || firstSrcsetUrl(this.attr('data-srcset') || this.attr('srcset')) || '';
  }
  get getImg() {
    if (!this.el) return '';
    if (this.localName.toLowerCase() === 'img') return this.getSrc;
    const img = this.selectFirst('img');
    return img ? img.getSrc : '';
  }
  get getHref() {
    if (!this.el) return '';
    const h = this.attr('href');
    if (h) return h;
    const a = this.selectFirst('a');
    return a ? a.attr('href') : '';
  }
  get children() {
    if (!this.el) return [];
    const out = [];
    this.$(this.el)
      .children()
      .each((_, c) => out.push(new MElement(this.$, c)));
    return out;
  }
  get nextElementSibling() {
    if (!this.el) return null;
    const n = this.$(this.el).next()[0];
    return n ? new MElement(this.$, n) : null;
  }
  get previousElementSibling() {
    if (!this.el) return null;
    const p = this.$(this.el).prev()[0];
    return p ? new MElement(this.$, p) : null;
  }
  attr(name) {
    if (!this.el) return '';
    const v = this.$(this.el).attr(name);
    return v == null ? '' : String(v);
  }
  hasAttr(name) {
    if (!this.el) return false;
    return this.$(this.el).attr(name) !== undefined;
  }
  select(selector) {
    if (!this.el || !selector) return [];
    try {
      const out = [];
      this.$(this.el)
        .find(selector)
        .each((_, node) => out.push(new MElement(this.$, node)));
      return out;
    } catch {
      return [];
    }
  }
  selectFirst(selector) {
    if (!this.el || !selector) return null;
    try {
      const found = this.$(this.el).find(selector)[0];
      return found ? new MElement(this.$, found) : null;
    } catch {
      return null;
    }
  }
}

class MDocument {
  constructor(html) {
    this.raw = String(html || '');
    this.$ = cheerio.load(this.raw);
  }
  get text() {
    return this.$.root().text();
  }
  get outerHtml() {
    return this.$.html();
  }
  get body() {
    const b = this.$('body')[0];
    return b ? new MElement(this.$, b) : new MElement(this.$, this.$.root()[0]);
  }
  get head() {
    const h = this.$('head')[0];
    return h ? new MElement(this.$, h) : null;
  }
  get documentElement() {
    const d = this.$('html')[0] || this.$.root()[0];
    return d ? new MElement(this.$, d) : null;
  }
  select(selector) {
    if (!selector) return [];
    try {
      const out = [];
      this.$(selector).each((_, node) => out.push(new MElement(this.$, node)));
      return out;
    } catch {
      return [];
    }
  }
  selectFirst(selector) {
    if (!selector) return null;
    try {
      const found = this.$(selector)[0];
      return found ? new MElement(this.$, found) : null;
    } catch {
      return null;
    }
  }
  attr(name) {
    return this.documentElement ? this.documentElement.attr(name) : '';
  }
  hasAttr(name) {
    return this.documentElement ? this.documentElement.hasAttr(name) : false;
  }
}

// --- Simple per-host Cookie Jar ---
class CookieJar {
  constructor() {
    this.hosts = new Map();
  }
  setFromHeader(urlStr, setCookieList) {
    if (!setCookieList || setCookieList.length === 0) return;
    let host;
    try {
      host = new URL(urlStr).hostname;
    } catch {
      return;
    }
    if (!this.hosts.has(host)) this.hosts.set(host, new Map());
    const map = this.hosts.get(host);
    for (const raw of setCookieList) {
      const pair = String(raw).split(';')[0];
      const eq = pair.indexOf('=');
      if (eq > 0) {
        map.set(pair.slice(0, eq).trim(), pair.slice(eq + 1).trim());
      }
    }
  }
  getHeader(urlStr) {
    let host;
    try {
      host = new URL(urlStr).hostname;
    } catch {
      return '';
    }
    const parts = [];
    for (const [h, map] of this.hosts.entries()) {
      if (host === h || host.endsWith('.' + h)) {
        for (const [k, v] of map.entries()) parts.push(`${k}=${v}`);
      }
    }
    return parts.join('; ');
  }
}

function detectCharset(contentType, buf) {
  const m = /charset\s*=\s*["']?([a-zA-Z0-9._-]+)/i.exec(contentType || '');
  if (m) return normalizeCharset(m[1]);
  // Peek first 2KB ASCII for <meta charset=...>
  const head = buf.subarray(0, Math.min(buf.length, 2048)).toString('latin1');
  const m2 = /charset\s*=\s*["']?([a-zA-Z0-9._-]+)/i.exec(head);
  if (m2) return normalizeCharset(m2[1]);
  return 'utf-8';
}

function normalizeCharset(cs) {
  const c = String(cs || 'utf-8').trim().toLowerCase();
  if (c === 'gb2312' || c === 'gbk' || c === 'gb18030') return 'gb18030';
  if (c === 'big5' || c === 'big-5') return 'big5';
  return c;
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

// --- Mangayomi HTTP Client Bridge ---
function createClientClass(cookieJar, prefsMap, baseUrl) {
  return class Client {
    constructor(reqcopyWith) {
      this.reqcopyWith = reqcopyWith || {};
    }
    async _req(method, url, headers = {}, body = undefined) {
      const merged = {};
      for (const [k, v] of Object.entries(headers || {})) {
        if (v !== undefined && v !== null) merged[k] = String(v);
      }
      const hasUA = Object.keys(merged).some((k) => k.toLowerCase() === 'user-agent');
      if (!hasUA) merged['User-Agent'] = prefsMap._userAgent || DEFAULT_UA;

      const jarCookie = cookieJar.getHeader(url);
      const cookieParts = [];
      const customCookie = sourceCookie(prefsMap, baseUrl, url);
      logCookieDecision(url, prefsMap, Boolean(customCookie));
      if (customCookie) cookieParts.push(customCookie);
      if (jarCookie) cookieParts.push(jarCookie);
      const existingKey = Object.keys(merged).find((k) => k.toLowerCase() === 'cookie');
      if (existingKey && merged[existingKey]) cookieParts.push(merged[existingKey]);
      if (cookieParts.length > 0) {
        merged[existingKey || 'Cookie'] = cookieParts.join('; ');
      }

      let reqBody = undefined;
      if (body !== undefined && body !== null && method !== 'GET' && method !== 'HEAD') {
        if (typeof body === 'string' || body instanceof Uint8Array || Buffer.isBuffer(body)) {
          reqBody = body;
        } else if (typeof body === 'object') {
          const ctKey = Object.keys(merged).find((k) => k.toLowerCase() === 'content-type');
          const ctVal = ctKey ? merged[ctKey].toLowerCase() : '';
          if (ctVal.includes('application/json')) {
            reqBody = JSON.stringify(body);
          } else {
            const params = new URLSearchParams();
            for (const [k, v] of Object.entries(body)) params.append(k, String(v ?? ''));
            reqBody = params.toString();
            if (!ctKey) merged['Content-Type'] = 'application/x-www-form-urlencoded';
          }
        }
      }

      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 25000);
      try {
        const res = await publicFetch(url, {
          method,
          headers: merged,
          body: reqBody,
          redirect: this.reqcopyWith.followRedirects === false ? 'manual' : 'follow',
          signal: controller.signal,
        });

        if (typeof res.headers.getSetCookie === 'function') {
          cookieJar.setFromHeader(res.url || url, res.headers.getSetCookie());
        } else if (res.headers.get('set-cookie')) {
          cookieJar.setFromHeader(res.url || url, [res.headers.get('set-cookie')]);
        }

        const buf = await readBodyWithLimit(res, undefined, controller);
        const ct = res.headers.get('content-type') || '';
        const text = decodeBody(buf, ct);

        const respHeaders = {};
        res.headers.forEach((v, k) => {
          respHeaders[k] = v;
        });

        return {
          body: text,
          statusCode: res.status,
          headers: respHeaders,
          request: { url: res.url || url, headers: merged },
        };
      } finally {
        clearTimeout(timeout);
      }
    }
    get(url, headers) {
      return this._req('GET', url, headers);
    }
    post(url, headers, body) {
      return this._req('POST', url, headers, body);
    }
    head(url, headers) {
      return this._req('HEAD', url, headers);
    }
    put(url, headers, body) {
      return this._req('PUT', url, headers, body);
    }
    delete(url, headers, body) {
      return this._req('DELETE', url, headers, body);
    }
  };
}

// --- Dean Edwards packer unpacker (commonly used by manga sites) ---
function unpackJs(packed) {
  const s = String(packed || '');
  const m = /}\('(.*)',\s*(\d+),\s*(\d+),\s*'([^']*)'\.split\('\|'\)/s.exec(s);
  if (!m) return '';
  let [, p, aStr, cStr, kStr] = m;
  const a = parseInt(aStr, 10);
  let c = parseInt(cStr, 10);
  if (!Number.isFinite(a) || a < 2 || a > 62 || c > 20000) return '';
  const k = kStr.split('|');
  const e = (n) =>
    (n < a ? '' : e(parseInt(n / a, 10))) +
    ((n = n % a) > 35 ? String.fromCharCode(n + 29) : n.toString(36));
  while (c--) {
    if (k[c]) {
      p = p.replace(new RegExp('\\b' + e(c) + '\\b', 'g'), k[c]);
    }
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
  const key = derived.subarray(0, 32);
  const iv = derived.subarray(32, 48);
  const decipher = crypto.createDecipheriv('aes-256-cbc', key, iv);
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

// --- Lightweight Pure-Node Virtual WebView Shim (0 MB Chromium!) ---
// Many Mangayomi-Plugins call evaluateJavascriptViaWebview(url, headers, scripts)
// to run same-origin fetch() + DOMParser / document.querySelector() and reply via
// window.flutter_inappwebview.callHandler("setResponse", json).
class VDomNode {
  constructor($, el) {
    this.$ = $;
    this.el = el;
  }
  get textContent() {
    return this.el ? this.$(this.el).text() : '';
  }
  set textContent(v) {
    if (this.el) this.$(this.el).text(String(v ?? ''));
  }
  get innerText() {
    return this.textContent;
  }
  get innerHTML() {
    return this.el ? this.$(this.el).html() || '' : '';
  }
  set innerHTML(v) {
    if (this.el) this.$(this.el).html(String(v ?? ''));
  }
  get outerHTML() {
    return this.el ? this.$.html(this.el) || '' : '';
  }
  get tagName() {
    return this.el && this.el.name ? String(this.el.name).toUpperCase() : '';
  }
  get children() {
    if (!this.el) return [];
    const out = [];
    this.$(this.el)
      .children()
      .each((_, c) => out.push(new VDomNode(this.$, c)));
    return out;
  }
  get attributes() {
    if (!this.el || !this.el.attribs) return [];
    return Object.entries(this.el.attribs).map(([name, value]) => ({ name, value: String(value ?? '') }));
  }
  getAttribute(name) {
    if (!this.el) return null;
    const v = this.$(this.el).attr(name);
    return v === undefined ? null : String(v);
  }
  setAttribute(name, val) {
    if (this.el) this.$(this.el).attr(name, String(val));
  }
  removeAttribute(name) {
    if (this.el) this.$(this.el).removeAttr(name);
  }
  hasAttribute(name) {
    return this.getAttribute(name) !== null;
  }
  querySelector(sel) {
    if (!this.el || !sel) return null;
    try {
      const found = this.$(this.el).find(sel)[0];
      return found ? new VDomNode(this.$, found) : null;
    } catch {
      return null;
    }
  }
  querySelectorAll(sel) {
    if (!this.el || !sel) return [];
    try {
      const out = [];
      this.$(this.el)
        .find(sel)
        .each((_, n) => out.push(new VDomNode(this.$, n)));
      return out;
    } catch {
      return [];
    }
  }
  closest(sel) {
    if (!this.el || !sel) return null;
    try {
      const found = this.$(this.el).closest(sel)[0];
      return found ? new VDomNode(this.$, found) : null;
    } catch {
      return null;
    }
  }
  cloneNode() {
    if (!this.el) return new VDomNode(this.$, null);
    const clonedHtml = this.$.html(this.el);
    const $2 = cheerio.load(clonedHtml, null, false);
    const root = $2.root().children()[0] || $2.root()[0];
    return new VDomNode($2, root);
  }
  remove() {
    if (this.el) this.$(this.el).remove();
  }
}

class VDomDocument {
  constructor(html) {
    this.$ = cheerio.load(String(html || ''));
    this.readyState = 'complete';
  }
  get documentElement() {
    const el = this.$('html')[0] || this.$.root()[0];
    return new VDomNode(this.$, el);
  }
  get body() {
    const el = this.$('body')[0] || this.$.root()[0];
    return new VDomNode(this.$, el);
  }
  get head() {
    const el = this.$('head')[0];
    return el ? new VDomNode(this.$, el) : null;
  }
  get title() {
    return this.$('title').text() || '';
  }
  querySelector(sel) {
    if (!sel) return null;
    try {
      const found = this.$(sel)[0];
      return found ? new VDomNode(this.$, found) : null;
    } catch {
      return null;
    }
  }
  querySelectorAll(sel) {
    if (!sel) return [];
    try {
      const out = [];
      this.$(sel).each((_, n) => out.push(new VDomNode(this.$, n)));
      return out;
    } catch {
      return [];
    }
  }
}

class VDOMParser {
  parseFromString(html) {
    return new VDomDocument(html);
  }
}

function createVirtualWebview(cookieJar, prefsMap, baseUrl) {
  return async function evaluateJavascriptViaWebview(targetUrl, headers = {}, scripts = [], timeoutSec = 25) {
    const ua = prefsMap._userAgent || DEFAULT_UA;
    const makeHeaders = (urlStr, extra = {}) => {
      const h = { 'User-Agent': ua };
      for (const [k, v] of Object.entries(extra || {})) {
        if (v !== undefined && v !== null) h[k] = String(v);
      }
      const jarCookie = cookieJar.getHeader(urlStr);
      const parts = [];
      const customCookie = sourceCookie(prefsMap, baseUrl, urlStr);
      logCookieDecision(urlStr, prefsMap, Boolean(customCookie));
      if (customCookie) parts.push(customCookie);
      if (jarCookie) parts.push(jarCookie);
      const ckKey = Object.keys(h).find((k) => k.toLowerCase() === 'cookie');
      if (ckKey && h[ckKey]) parts.push(h[ckKey]);
      if (parts.length > 0) h[ckKey || 'Cookie'] = parts.join('; ');
      return h;
    };

    const ctrl = new AbortController();
    const t0 = setTimeout(() => ctrl.abort(), Math.min(Number(timeoutSec) || 25, 30) * 1000);
    let pageHtml = '';
    let finalUrl = targetUrl;
    try {
      const res = await publicFetch(targetUrl, { headers: makeHeaders(targetUrl, headers), redirect: 'follow', signal: ctrl.signal });
      if (typeof res.headers.getSetCookie === 'function') {
        cookieJar.setFromHeader(res.url || targetUrl, res.headers.getSetCookie());
      }
      const buf = await readBodyWithLimit(res, undefined, ctrl);
      pageHtml = decodeBody(buf, res.headers.get('content-type') || '');
      finalUrl = res.url || targetUrl;
    } finally {
      clearTimeout(t0);
    }

    const timers = new Set();
    function schedule(repeat, fn, delay, ...args) {
      if (ctrl.signal.aborted) return;
      const timer = (repeat ? setInterval : setTimeout)(() => {
        if (!repeat) timers.delete(timer);
        fn(...args);
      }, delay);
      timers.add(timer);
      return timer;
    }
    function clear(timer) {
      if (timers.delete(timer)) clearTimeout(timer);
    }
    try {
      const parsedUrl = new URL(finalUrl);
      const vdoc = new VDomDocument(pageHtml);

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

      const vFetch = async (input, init = {}) => {
        const absUrl = new URL(String(input), finalUrl).href;
        const mergedHeaders = makeHeaders(absUrl, init.headers || {});
        if (!Object.keys(mergedHeaders).some((k) => k.toLowerCase() === 'referer')) {
          mergedHeaders['Referer'] = parsedUrl.origin + '/';
        }
        const res = await publicFetch(absUrl, { ...init, signal: AbortSignal.any([ctrl.signal, AbortSignal.timeout(15000), ...(init.signal ? [init.signal] : [])]), headers: mergedHeaders, redirect: init.redirect || 'follow' });
        if (typeof res.headers.getSetCookie === 'function') {
          cookieJar.setFromHeader(res.url || absUrl, res.headers.getSetCookie());
        }
        const buf = await readBodyWithLimit(res, undefined, ctrl);
      const copy = new Response(res.body ? buf : null, {headers:res.headers, status:res.status, statusText:res.statusText});
      Object.defineProperty(copy, 'url', {value:res.url});
      return copy;
      };

      const winObj = {
        location: {
          href: parsedUrl.href,
          origin: parsedUrl.origin,
          protocol: parsedUrl.protocol,
          hostname: parsedUrl.hostname,
          host: parsedUrl.host,
          pathname: parsedUrl.pathname,
          search: parsedUrl.search,
          hash: parsedUrl.hash,
        },
        navigator: {
          userAgent: ua,
          platform: 'Win32',
          language: 'zh-TW',
        },
        document: vdoc,
        DOMParser: VDOMParser,
        URL,
        URLSearchParams,
        AbortController,
        fetch: vFetch,
        setTimeout: schedule.bind(null, false),
      setInterval: schedule.bind(null, true),
      clearInterval: clear,
      clearTimeout: clear,
        atob: (s) => Buffer.from(String(s), 'base64').toString('binary'),
        btoa: (s) => Buffer.from(String(s), 'binary').toString('base64'),
        console: { log: () => {}, warn: () => {}, error: () => {} },
        flutter_inappwebview: {
          callHandler: (name, payload) => {
            if (name === 'setResponse') {
              resolveResp(typeof payload === 'string' ? payload : JSON.stringify(payload));
            }
            return Promise.resolve();
          },
        },
      };
      winObj.window = winObj;
      winObj.self = winObj;
      winObj.globalThis = winObj;

      const wCtx = vm.createContext(winObj);
      const scriptList = Array.isArray(scripts) ? scripts : [String(scripts || '')];
      for (const sc of scriptList) {
        if (!sc) continue;
        try {
          const ret = vm.runInContext(sc, wCtx, { timeout: 10000 });
          if (ret && typeof ret.then === 'function') {
            ret.catch(() => {});
          }
        } catch (_) {}
      }

      const waitMs = Math.min(Math.max(Number(timeoutSec) || 15, 5), 25) * 1000;
      let raceTimer;
      try {
        const out = await Promise.race([
          respPromise,
          new Promise((_, rej) => {
            raceTimer = setTimeout(
              () => rej(new Error('此來源觸發 Cloudflare / 瀏覽器驗證，請點 ⚙ Cookie 貼上瀏覽器 Cookie')),
              waitMs
            );
          }),
        ]);
        return String(out ?? '');
      } finally {
        clearTimeout(raceTimer);
      }
    } finally {
      ctrl.abort();
      timers.forEach(clear);
    }
  };
}

// --- Plugin Cache ---
const pluginCache = new Map(); // key = sourceId + ':' + version -> { ext, prefsMap, cookieJar, updatedAt }

function loadPlugin(sourceMeta, code, savedPrefs) {
  const prefsMap = { ...(savedPrefs || {}) };
  // Default 18comic mirror to working 18comic.ink unless user explicitly picked another domain
  if (String(sourceMeta.id) === '1827634465' && !prefsMap.domain) {
    prefsMap.domain = '18comic.ink';
  }
  const cookieJar = new CookieJar();

  const Client = createClientClass(cookieJar, prefsMap, sourceMeta.baseUrl);
  const virtualWebview = createVirtualWebview(cookieJar, prefsMap, sourceMeta.baseUrl);
  let defaultPrefLookup = null;

  class MProvider {
    constructor() {
      this.source = sourceMeta;
    }
    get supportsLatest() {
      return true;
    }
    getHeaders(url) {
      return {};
    }
    getSourcePreferences() {
      return [];
    }
    cleanHtmlContent(html) {
      return html;
    }
  }

  class SharedPreferences {
    get(key) {
      if (Object.prototype.hasOwnProperty.call(prefsMap, key)) {
        return prefsMap[key];
      }
      if (defaultPrefLookup && Object.prototype.hasOwnProperty.call(defaultPrefLookup, key)) {
        return defaultPrefLookup[key];
      }
      return '';
    }
    getString(key, defaultValue) {
      const v = this.get(key);
      return v === undefined || v === null || v === '' ? defaultValue : String(v);
    }
    setString(key, val) {
      prefsMap[key] = String(val);
    }
  }

  const sandbox = {
    console: {
      log: (...a) => console.error('[plugin]', ...a),
      warn: (...a) => console.error('[plugin:warn]', ...a),
      error: (...a) => console.error('[plugin:err]', ...a),
    },
    MProvider,
    Client,
    Document: MDocument,
    SharedPreferences,
    URL,
    URLSearchParams,
    Buffer,
    TextDecoder,
    TextEncoder,
    atob: (s) => Buffer.from(String(s), 'base64').toString('binary'),
    btoa: (s) => Buffer.from(String(s), 'binary').toString('base64'),
    setTimeout,
    clearTimeout,
    unpackJs,
    unpackJsAndCombine: unpackJs,
    decryptAESCryptoJS,
    cryptoHandler,
    parseDates: (list) => (Array.isArray(list) ? list.map((d) => String(Date.parse(d) || Date.now())) : []),
    evaluateJavascriptViaWebview: virtualWebview,
  };

  const context = vm.createContext(sandbox);
  vm.runInContext(
    `(${installStringHelpers.toString()})(String.prototype);`,
    context
  );

  // Evaluate plugin source & instantiate DefaultExtension
  vm.runInContext(
    `${code}\n;globalThis.__ext = new DefaultExtension();`,
    context,
    { filename: `${sourceMeta.name || 'plugin'}.js`, timeout: 8000 }
  );

  const ext = context.__ext;
  if (!ext) throw new Error('plugin did not define DefaultExtension');

  // Precompute default preference values from getSourcePreferences()
  defaultPrefLookup = {};
  try {
    const defs = ext.getSourcePreferences ? ext.getSourcePreferences() : [];
    for (const d of defs || []) {
      if (!d || !d.key) continue;
      if (d.listPreference && Array.isArray(d.listPreference.entryValues)) {
        const idx = d.listPreference.valueIndex || 0;
        defaultPrefLookup[d.key] = d.listPreference.entryValues[idx] ?? '';
      } else if (d.switchPreferenceCompat) {
        defaultPrefLookup[d.key] = Boolean(d.switchPreferenceCompat.value);
      } else if (d.editTextPreference) {
        defaultPrefLookup[d.key] = d.editTextPreference.value ?? '';
      } else if (d.multiSelectListPreference) {
        defaultPrefLookup[d.key] = d.multiSelectListPreference.values ?? [];
      }
    }
  } catch (_) {}

  return { ext, prefsMap, cookieJar };
}

// --- Linovelib (1827634460) Pure-HTTP Dual-Layer Search (Disk-cached 24h -> Instant!) ---
const LV_INDEX_FILE = path.resolve(process.env.DATA_DIR || 'data', 'linovelib_index.json');
let lvIndexCache = { fetchedAt: 0, items: [] };

async function loadLinovelibIndexFromDisk() {
  if (lvIndexCache.items.length > 0) return;
  try {
    const parsed = JSON.parse(await fs.promises.readFile(LV_INDEX_FILE, 'utf8'));
    if (parsed && Array.isArray(parsed.items) && parsed.items.length > 0) lvIndexCache = parsed;
  } catch (_) {}
}

let lvIndexInflight;
function getLinovelibHotIndex() {
  return lvIndexInflight ??= refreshHotIndex().finally(() => { lvIndexInflight = null; });
}
async function refreshHotIndex() {
  await loadLinovelibIndexFromDisk();
  const now = Date.now();
  // Keep disk-cached index fresh for 24 hours so searches stay instant across worker restarts!
  if (lvIndexCache.items.length > 0 && now - lvIndexCache.fetchedAt < 24 * 60 * 60 * 1000) {
    return lvIndexCache.items;
  }
  const urls = [
    'https://tw.linovelib.com/top/allvisit/1.html',
    'https://tw.linovelib.com/top/allvisit/2.html',
    'https://tw.linovelib.com/top/allvisit/3.html',
    'https://tw.linovelib.com/top/allvisit/4.html',
    'https://tw.linovelib.com/top/allvisit/5.html',
    'https://tw.linovelib.com/top/allvisit/6.html',
    'https://tw.linovelib.com/top/allvisit/7.html',
    'https://tw.linovelib.com/top/allvisit/8.html',
    'https://tw.linovelib.com/top/lastupdate/1.html',
    'https://tw.linovelib.com/top/lastupdate/2.html',
  ];
  const map = new Map();
  for (let i = 0; i < urls.length; i += 2) {
    if (i) await new Promise(resolve => setTimeout(resolve, 350));
    await Promise.all(urls.slice(i, i + 2).map(async (u) => {
      try {
        const res = await publicFetch(u, { headers: { 'User-Agent': DEFAULT_UA }, signal: AbortSignal.timeout(12000) });
        if (!res.ok) return res.body?.cancel();
        const html = (await readBodyWithLimit(res)).toString();
        const $ = cheerio.load(html);
        $('a[href*="/novel/"]').each((_, el) => {
          const href = $(el).attr('href') || '';
          const m = /\/novel\/(\d+)\.html$/.exec(href);
          if (!m) return;
          const id = m[1];
          const name = ($(el).find('h4, .book-title').text() || $(el).attr('title') || $(el).text() || '').trim();
          if (!name || name.length < 2 || map.has(id)) return;
          map.set(id, name);
        });
      } catch (_) {}
    }));
  }
  const items = Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  if (items.length > 0) {
    lvIndexCache = { fetchedAt: now, items };
    try {
      await fs.promises.mkdir(path.dirname(LV_INDEX_FILE), { recursive: true });
      const tmp = LV_INDEX_FILE + '.' + process.pid + '.tmp';
      await fs.promises.writeFile(tmp, JSON.stringify(lvIndexCache));
      await fs.promises.rename(tmp, LV_INDEX_FILE);
    } catch (_) {}
  }
  return lvIndexCache.items;
}

async function searchLinovelibPureHTTP(query, ext) {
  const q = String(query || '').trim();
  if (!q) return { list: [], hasNextPage: false };

  // 1. Direct numeric ID or book URL -> open immediately via plugin's getDetail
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
      .replace(/小說線上看.*$/i, '')
      .replace(/小说在线看.*$/i, '')
      .replace(/\s*[-_－|｜]\s*(?:嗶哩輕小說|哔哩轻小说|輕小說|轻小说|小說目錄|目录).*$/i, '')
      .trim();
    if (!cleanName) return;
    const num = Number(id);
    results.set(id, {
      name: cleanName,
      link: `https://tw.linovelib.com/novel/${id}.html`,
      imageUrl: `https://tw.linovelib.com/files/article/image/${Math.floor(num / 1000)}/${id}/${id}s.jpg`,
    });
  };

  // 2. Run site-wide DuckDuckGo search + cached top-400 Linovelib index in parallel
  const ddgTask = (async () => {
    try {
      const u = 'https://html.duckduckgo.com/html/?q=' + encodeURIComponent('site:linovelib.com/novel ' + q);
      const res = await publicFetch(u, {
        signal: AbortSignal.timeout(10000),
        headers: { 'User-Agent': DEFAULT_UA, 'Accept-Language': 'zh-TW,zh;q=0.9' },
      });
      if (res.status !== 200) return res.body?.cancel();
      const html = (await readBodyWithLimit(res)).toString();
      const $ = cheerio.load(html);
      $('a.result__a').each((_, el) => {
        let href = $(el).attr('href') || '';
        const uddg = /[?&]uddg=([^&]+)/.exec(href);
        if (uddg) {
          try { href = decodeURIComponent(uddg[1]); } catch (_) {}
        }
        const m = /linovelib\.com\/novel\/(\d+)(?:\.html|\/)/i.exec(href);
        if (!m) return;
        addItem(m[1], $(el).text());
      });
    } catch (_) {}
  })();

  const indexTask = (async () => {
    try {
      const items = await getLinovelibHotIndex();
      const tokens = q.toLowerCase().split(/\s+/).filter(Boolean);
      for (const it of items) {
        const lower = it.name.toLowerCase();
        if (tokens.every((tk) => lower.includes(tk))) {
          addItem(it.id, it.name);
        }
      }
    } catch (_) {}
  })();

  await Promise.all([ddgTask, indexTask]);
  return { list: Array.from(results.values()), hasNextPage: false };
}

async function handleRequest(req) {
  const { action, source, code, prefs, params } = req;
  // Key by source.id:version ONLY (mutating prefs in-place avoids recompiling >1MB VM contexts -> fixes 96MB OOM!)
  const cacheKey = `${source.id}:${source.version || ''}`;

  let entry = pluginCache.get(cacheKey);
  if (!entry) {
    if (!code) {
      throw new Error('CODE_REQUIRED');
    }
    const isHeavy = typeof code === 'string' && code.length > 400000;
    const maxCached = isHeavy ? 0 : 1;
    while (pluginCache.size > maxCached) {
      const firstKey = pluginCache.keys().next().value;
      pluginCache.delete(firstKey);
    }
    entry = loadPlugin(source, code, prefs);
    pluginCache.set(cacheKey, entry);
  } else {
    for (const key of Object.keys(entry.prefsMap)) {
      if (!Object.hasOwn(prefs || {}, key)) delete entry.prefsMap[key];
    }
    for (const [k, v] of Object.entries(prefs || {})) {
      entry.prefsMap[k] = v;
    }
    if (String(source.id) === '1827634465' && !entry.prefsMap.domain) entry.prefsMap.domain = '18comic.ink';
  }
  const { ext, prefsMap } = entry;

  switch (action) {
    case 'popular':
      return { data: await ext.getPopular(params.page || 1), prefs: prefsMap };
    case 'latest':
      if (typeof ext.getLatestUpdates === 'function') {
        return { data: await ext.getLatestUpdates(params.page || 1), prefs: prefsMap };
      }
      return { data: await ext.getPopular(params.page || 1), prefs: prefsMap };
    case 'search':
      if (String(source.id) === '1827634460') {
        return { data: await searchLinovelibPureHTTP(params.query || '', ext), prefs: prefsMap };
      }
      return { data: await ext.search(params.query || '', params.page || 1, params.filters || []), prefs: prefsMap };
    case 'detail':
      return { data: await ext.getDetail(params.url), prefs: prefsMap };
    case 'pages': {
      const raw = await ext.getPageList(params.url);
      const pages = (raw || []).map((item, idx) => {
        if (typeof item === 'string') return { index: idx, url: item, headers: ext.getHeaders ? ext.getHeaders(item) : {} };
        return {
          index: idx,
          url: item.url || '',
          headers: item.headers || (ext.getHeaders ? ext.getHeaders(item.url || '') : {}),
        };
      });
      return { data: pages, prefs: prefsMap };
    }
    case 'chapterHtml': {
      let html = await ext.getHtmlContent(params.name || '', params.url);
      if (typeof ext.cleanHtmlContent === 'function' && typeof html === 'string') {
        try {
          html = await ext.cleanHtmlContent(html);
        } catch (_) {}
      }
      const headers = ext.getHeaders ? ext.getHeaders(params.url) : {};
      return { data: { html: String(html || ''), headers }, prefs: prefsMap };
    }
    case 'prefs': {
      const defs = typeof ext.getSourcePreferences === 'function' ? ext.getSourcePreferences() : [];
      return { data: defs || [], prefs: prefsMap };
    }
    default:
      throw new Error(`unknown action: ${action}`);
  }
}

// NDJSON RPC loop over stdin/stdout
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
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
    process.stdout.write(
      JSON.stringify({ id: req.id, ok: false, error: e && e.message ? String(e.message) : String(e) }) + '\n'
    );
  }
}

const running = new Set();
for await (const line of rl) {
  if (running.size >= 3) await Promise.race(running);
  const task = processLine(line).finally(() => running.delete(task));
  running.add(task);
}
await Promise.all(running);
