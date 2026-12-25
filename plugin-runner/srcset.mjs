// WHATWG "parse a srcset attribute" implementation shared by runner.mjs.
// Commas inside a URL (e.g. data: URLs) do not split candidates; a URL
// ending in a comma has no descriptors; candidates with invalid,
// duplicated, zero/negative, or conflicting (w+x, h without w)
// descriptors are dropped.
export function parseSrcsetCandidates(srcset) {
  const input = String(srcset || '');
  const out = [];
  const isSpace = (c) => c === ' ' || c === '\t' || c === '\n' || c === '\f' || c === '\r';
  let pos = 0;
  const n = input.length;
  while (pos < n) {
    while (pos < n && (isSpace(input[pos]) || input[pos] === ',')) pos++;
    if (pos >= n) break;
    const start = pos;
    while (pos < n && !isSpace(input[pos])) pos++;
    let url = input.slice(start, pos);
    if (url.endsWith(',')) {
      url = url.replace(/,+$/, '');
      if (url) out.push({ url, width: 0, height: 0, density: 0 });
      continue;
    }
    const descriptors = [];
    while (pos < n) {
      while (pos < n && isSpace(input[pos])) pos++;
      if (pos >= n) break;
      if (input[pos] === ',') { pos++; break; }
      const dstart = pos;
      let depth = 0;
      while (pos < n) {
        const c = input[pos];
        if (depth === 0 && (isSpace(c) || c === ',')) break;
        if (c === '(') depth++;
        else if (c === ')' && depth > 0) depth--;
        pos++;
      }
      const tok = input.slice(dstart, pos);
      if (tok) descriptors.push(tok);
    }
    const cand = validateDescriptors(url, descriptors);
    if (cand) out.push(cand);
  }
  return out;
}

function validateDescriptors(url, descriptors) {
  const cand = { url, width: 0, height: 0, density: 0 };
  const seen = new Set();
  for (const d of descriptors) {
    if (d.length < 2) return null;
    const kind = d[d.length - 1];
    const num = d.slice(0, -1);
    if (seen.has(kind)) return null;
    seen.add(kind);
    if (kind === 'w' || kind === 'h') {
      if (!/^\d+$/.test(num)) return null;
      const v = Number(num);
      if (!(v > 0)) return null;
      if (kind === 'w') cand.width = v; else cand.height = v;
    } else if (kind === 'x') {
      const v = Number(num);
      if (!Number.isFinite(v) || !(v > 0)) return null;
      cand.density = v;
    } else {
      return null;
    }
  }
  if (cand.density > 0 && cand.width > 0) return null;
  if (cand.height > 0 && cand.width === 0) return null;
  return cand;
}

export function parseSrcset(srcset) {
  const score = (c) => (c.width > 0 ? c.width : c.density > 0 ? c.density * 1000 : 1);
  const cands = parseSrcsetCandidates(srcset).sort((a, b) => score(b) - score(a));
  const seen = new Set();
  const out = [];
  for (const c of cands) {
    if (!seen.has(c.url)) { seen.add(c.url); out.push(c.url); }
  }
  return out;
}

export function firstSrcsetUrl(srcset) {
  return parseSrcset(srcset)[0] || '';
}
