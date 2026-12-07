import type { BridgeError, CheckResult, Studio } from '../../lib/api';

/** check has no warnings field today; a future fss may add it, and the screen already honours it. */
export type CheckView = CheckResult & { warnings?: string[] };

export type Verdict =
  | { kind: 'idle' }
  | { kind: 'typing' }
  | { kind: 'checking' }
  | { kind: 'supported'; url: string; scraper: string }
  | { kind: 'partial'; url: string; scraper: string; patterns: string[] }
  | { kind: 'tracked'; url: string; scraper: string; studio: Studio }
  | { kind: 'unsupported'; url: string }
  | { kind: 'retired'; url: string; name: string; date: string; reason: string }
  | { kind: 'error'; error: BridgeError; input: string };

export function looksLikeAddress(s: string): boolean {
  return /\S\.\S/.test(s);
}

export function verdictOf(res: CheckView, tracked: Studio | null): Verdict {
  if (res.retired) {
    return { kind: 'retired', url: res.url, name: res.retired.name, date: res.retired.date, reason: res.retired.reason };
  }
  if (!res.supported) return { kind: 'unsupported', url: res.url };
  const scraper = res.scraper ?? '';
  if (tracked) return { kind: 'tracked', url: res.url, scraper, studio: tracked };
  if (res.warnings?.length) return { kind: 'partial', url: res.url, scraper, patterns: res.patterns ?? [] };
  return { kind: 'supported', url: res.url, scraper };
}

const strip = (u: string) => u.trim().toLowerCase().replace(/^[a-z]+:\/\//, '').replace(/^www\./, '').replace(/[/?#]+$/, '');

export function sameStudio(a: string, b: string): boolean {
  return strip(a) === strip(b);
}

/** Patterns as people write addresses: placeholders in angle marks, no scheme. */
export function humanPattern(p: string): string {
  return p.replace(/\{([^}]+)\}/g, '‹$1›');
}

/** "2026-11-20" as "20 November 2026"; anything else is returned unchanged. */
export function prettyDate(d: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(d);
  if (!m) return d;
  return new Date(Date.UTC(+m[1], +m[2] - 1, +m[3])).toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' });
}

export function studioLabel(s: Studio): string {
  return s.name || s.siteId || s.url;
}

export function problemText(e: BridgeError): string {
  switch (e.kind) {
    case 'not_found': return 'The fss program could not be found, so this address could not be checked.';
    case 'timeout': return 'Checking took too long.';
    case 'busy': return 'fss is busy right now.';
    default: return 'This address could not be checked.';
  }
}

export function problemDetails(e: BridgeError): string {
  return [`${e.kind}${e.code ? ` / ${e.code}` : ''}`, e.message, e.detail].filter(Boolean).join('\n');
}

export function reportText(url: string, version: string): string {
  return `Address: ${url}\nfss version: ${version || 'unknown'}\nResult: not supported`;
}
