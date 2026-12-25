// Registrable-domain (eTLD+1) approximation for cookie scoping.
// tw.linovelib.com / www.linovelib.com / m.linovelib.com all map to linovelib.com.
const SECOND_LEVEL = new Set(['com', 'net', 'org', 'co', 'ac', 'gov', 'edu', 'mil', 'ne', 'or', 'go', 'ad', 'ed', 'gr', 'lg', 'me', 'idv', 'game', 'ebiz', 'club', 'info', 'biz', 'name', 'pro']);

export function registrableDomain(hostname) {
  const host = String(hostname || '').toLowerCase().replace(/\.$/, '');
  if (!host) return '';
  // IP literals: exact match only.
  if (/^\d+\.\d+\.\d+\.\d+$/.test(host) || host.includes(':')) return host;
  const labels = host.split('.').filter(Boolean);
  if (labels.length <= 2) return labels.join('.');
  const tld = labels[labels.length - 1];
  const sld = labels[labels.length - 2];
  if (tld.length === 2 && SECOND_LEVEL.has(sld) && labels.length >= 3) {
    return labels.slice(-3).join('.');
  }
  return labels.slice(-2).join('.');
}

export function sourceCookie(prefs, baseUrl, target) {
  if (!prefs || !prefs._cookie || !baseUrl) return '';
  try {
    const host = new URL(target).hostname;
    const base = new URL(baseUrl).hostname;
    if (!host || !base) return '';
    return registrableDomain(host) === registrableDomain(base) ? prefs._cookie : '';
  } catch { return ''; }
}
