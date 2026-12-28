// Registrable-domain (eTLD+1) approximation for cookie scoping.
// tw.linovelib.com / www.linovelib.com / m.linovelib.com all map to linovelib.com.
const SECOND_LEVEL = new Set(['com', 'net', 'org', 'co', 'ac', 'gov', 'edu', 'mil', 'ne', 'or', 'go', 'ad', 'ed', 'gr', 'lg', 'me', 'idv', 'game', 'ebiz', 'club', 'info', 'biz', 'name', 'pro']);

const SHARED = new Set(('github.io gitlab.io pages.dev workers.dev vercel.app netlify.app ' +
  'herokuapp.com onrender.com appspot.com cloudfront.net amazonaws.com azurewebsites.net ' +
  'blogspot.com wordpress.com tumblr.com fly.dev railway.app ts.net googleusercontent.com ' +
  'githubusercontent.com firebaseapp.com web.app').split(' '));

export function isPublicSuffix(domain) {
  const host = String(domain || '').toLowerCase().replace(/^\.|\.$/g, '');
  if (!host || host.includes(':')) return false;
  const labels = host.split('.');
  return labels.length === 1 || SHARED.has(host) ||
    (labels.length === 2 && labels[1].length === 2 && SECOND_LEVEL.has(labels[0]));
}

export function registrableDomain(hostname) {
  const host = String(hostname || '').toLowerCase().replace(/\.$/, '');
  if (!host) return '';
  // IP literals: exact match only.
  if (/^\d+\.\d+\.\d+\.\d+$/.test(host) || host.includes(':')) return host;
  const labels = host.split('.').filter(Boolean);
  if (labels.length <= 2) return labels.join('.');
  return labels.slice(isPublicSuffix(labels.slice(-2).join('.')) ? -3 : -2).join('.');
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
