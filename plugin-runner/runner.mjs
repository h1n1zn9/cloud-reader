import * as cheerio from 'cheerio';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import vm from 'node:vm';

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
    return this.attr('src') || this.attr('data-src') || this.attr('data-original') || this.attr('data-lazy-src') || '';
  }
  get getDataSrc() {
    return this.attr('data-src') || this.attr('data-original') || this.attr('src') || '';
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
function createClientClass(cookieJar, customCookie, customUA) {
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
      if (!hasUA) merged['User-Agent'] = customUA || DEFAULT_UA;

      const jarCookie = cookieJar.getHeader(url);
      const cookieParts = [];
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
        const res = await fetch(url, {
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

        const arrBuf = await res.arrayBuffer();
        const buf = Buffer.from(arrBuf);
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

function createVirtualWebview(cookieJar, customCookie, customUA) {
  return async function evaluateJavascriptViaWebview(targetUrl, headers = {}, scripts = [], timeoutSec = 25) {
    const ua = customUA || DEFAULT_UA;
    const makeHeaders = (urlStr, extra = {}) => {
      const h = { 'User-Agent': ua };
      for (const [k, v] of Object.entries(extra || {})) {
        if (v !== undefined && v !== null) h[k] = String(v);
      }
      const jarCookie = cookieJar.getHeader(urlStr);
      const parts = [];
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
      const res = await fetch(targetUrl, { headers: makeHeaders(targetUrl, headers), redirect: 'follow', signal: ctrl.signal });
      if (typeof res.headers.getSetCookie === 'function') {
        cookieJar.setFromHeader(res.url || targetUrl, res.headers.getSetCookie());
      }
      const buf = Buffer.from(await res.arrayBuffer());
      pageHtml = decodeBody(buf, res.headers.get('content-type') || '');
      finalUrl = res.url || targetUrl;
    } finally {
      clearTimeout(t0);
    }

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
      const res = await fetch(absUrl, { ...init, headers: mergedHeaders, redirect: init.redirect || 'follow' });
      if (typeof res.headers.getSetCookie === 'function') {
        cookieJar.setFromHeader(res.url || absUrl, res.headers.getSetCookie());
      }
      return res;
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
      setTimeout,
      clearTimeout,
      setInterval,
      clearInterval,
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
  const customCookie = prefsMap._cookie || '';
  const customUA = prefsMap._userAgent || '';

  const Client = createClientClass(cookieJar, customCookie, customUA);
  const virtualWebview = createVirtualWebview(cookieJar, customCookie, customUA);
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

function loadLinovelibIndexFromDisk() {
  if (lvIndexCache.items.length > 0) return;
  try {
    if (fs.existsSync(LV_INDEX_FILE)) {
      const parsed = JSON.parse(fs.readFileSync(LV_INDEX_FILE, 'utf8'));
      if (parsed && Array.isArray(parsed.items) && parsed.items.length > 0) {
        lvIndexCache = parsed;
      }
    }
  } catch (_) {}
}

async function getLinovelibHotIndex() {
  loadLinovelibIndexFromDisk();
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
  await Promise.all(
    urls.map(async (u) => {
      try {
        const ctrl = new AbortController();
        const t = setTimeout(() => ctrl.abort(), 12000);
        const res = await fetch(u, { headers: { 'User-Agent': DEFAULT_UA }, signal: ctrl.signal });
        clearTimeout(t);
        if (!res.ok) return;
        const html = await res.text();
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
    })
  );
  const items = Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  if (items.length > 0) {
    lvIndexCache = { fetchedAt: now, items };
    try {
      fs.mkdirSync(path.dirname(LV_INDEX_FILE), { recursive: true });
      fs.writeFileSync(LV_INDEX_FILE, JSON.stringify(lvIndexCache), 'utf8');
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
      const res = await fetch(u, {
        headers: { 'User-Agent': DEFAULT_UA, 'Accept-Language': 'zh-TW,zh;q=0.9' },
      });
      if (res.status !== 200) return;
      const html = await res.text();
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
  } else if (prefs && typeof prefs === 'object') {
    for (const [k, v] of Object.entries(prefs)) {
      entry.prefsMap[k] = v;
    }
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
rl.on('line', async (line) => {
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
});
